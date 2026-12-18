package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/crypto/bcrypt"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "validate-spec-bundle" {
		if len(os.Args) != 3 {
			log.Fatal("usage: barbie validate-spec-bundle PATH")
		}
		bundle, err := loadSpecBundle(os.Args[2])
		if err != nil {
			log.Fatalf("validate spec bundle: %v", err)
		}
		log.Printf("valid spec bundle: %s (%d specs)", bundle.SHA256, len(bundle.Sources))
		return
	}

	password := os.Getenv("POSTGRES_PASSWORD")
	if password == "" {
		log.Fatal("POSTGRES_PASSWORD is required")
	}
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(os.Getenv("POSTGRES_USER"), password),
		Host:     os.Getenv("POSTGRES_HOST"),
		Path:     "/" + os.Getenv("POSTGRES_DB"),
		RawQuery: "sslmode=disable",
	}
	db, err := sql.Open("pgx", dsn.String())
	if err != nil {
		log.Fatal("invalid PostgreSQL connection configuration")
	}
	defer db.Close()

	if len(os.Args) > 1 {
		timeout := 30 * time.Second
		if os.Args[1] == "booking-check" {
			timeout = 12 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		switch os.Args[1] {
		case "migrate":
			if len(os.Args) != 2 {
				log.Fatal("usage: barbie migrate")
			}
			err = migrate(ctx, db)
		case "account":
			err = provisionAccount(ctx, db, os.Args[2:])
		case "booking-check":
			if len(os.Args) < 3 {
				log.Fatal("usage: barbie booking-check TENANT [COMPANY_ID SERVICE_ID DATE]")
			}
			err = checkBookingCLI(ctx, db, os.Args[2], os.Args[3:])
		case "messaging-check":
			if len(os.Args) != 3 {
				log.Fatal("usage: barbie messaging-check TENANT")
			}
			err = checkTenantMessaging(ctx, db, os.Args[2])
			if err == nil {
				log.Print("messaging connection is available")
			}
		case "umnico-webhook":
			if len(os.Args) != 3 {
				log.Fatal("usage: barbie umnico-webhook TENANT")
			}
			err = registerUmnicoWebhook(ctx, db, os.Args[2], normalizeDomain(os.Getenv("BASE_DOMAIN")))
			if err == nil {
				log.Print("Umnico webhook is active")
			}
		default:
			log.Fatal("usage: barbie [migrate|account|booking-check|messaging-check|umnico-webhook|validate-spec-bundle]")
		}
		if err != nil {
			log.Fatal(err)
		}
		return
	}

	if path := os.Getenv("SPEC_BUNDLE_PATH"); path == "" {
		log.Fatal("SPEC_BUNDLE_PATH is required")
	} else {
		activeSpecBundle, err = loadSpecBundle(path)
		if err != nil {
			log.Fatalf("load spec bundle: %v", err)
		}
		log.Printf("spec bundle loaded: %s (%d specs)", activeSpecBundle.SHA256, len(activeSpecBundle.Sources))
	}
	domain := normalizeDomain(os.Getenv("BASE_DOMAIN"))
	if !validDomain(domain) {
		log.Fatal("BASE_DOMAIN must be a DNS name")
	}

	mux := http.NewServeMux()
	dummyHash, err := bcrypt.GenerateFromPassword([]byte("dummy password for unknown accounts"), passwordCost)
	if err != nil {
		log.Fatal(err)
	}
	credentials, err := openCredentialStore(db, credentialKeyPath)
	if err != nil {
		log.Fatal(err)
	}
	registerPanel(mux, db, domain, dummyHash, credentials)
	mux.Handle("POST /webhooks/{provider}/{secret}", incomingWebhook(db, domain, credentials.webhookKey,
		map[string]incomingDecoder{"umnico": decodeUmnicoIncoming}))
	mux.Handle("GET /api/tenant", requireAccount(db, domain, false, false, showTenant))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := db.PingContext(ctx); err != nil {
			recordAlert(db, 0, "Проверка состояния", "База данных недоступна")
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})

	server := &http.Server{
		Addr:              ":8080",
		Handler:           http.NewCrossOriginProtection().Handler(mux),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for range activeSpecBundle.modelLimits.DraftWorkers {
		go runDraftWorker(ctx, db, credentials)
	}
	go runManualOutbox(ctx, db, credentials)
	go runDialogProfiles(ctx, db, credentials)
	go runHistorySync(ctx, db, credentials)
	go runBotDebugCleanup(ctx, db)
	go runPopularity(ctx, credentials)
	result := make(chan error, 1)
	go func() { result <- server.ListenAndServe() }()

	select {
	case err := <-result:
		if !errors.Is(err, http.ErrServerClosed) {
			recordAlert(db, 0, "HTTP", "Ошибка сервера · "+safeCause(err))
			log.Fatal(err)
		}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			recordAlert(db, 0, "HTTP", "Ошибка остановки · "+safeCause(err))
			log.Fatal(err)
		}
	}
}
