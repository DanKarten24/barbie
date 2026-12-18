package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/base64"
	"errors"
	"html/template"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

//go:embed web/*.html web/panel.css web/panel.js web/trace.js web/composer.js web/emoji.js web/icons/*.svg
var panelFiles embed.FS

var panelTemplates = template.Must(template.ParseFS(panelFiles, "web/*.html"))

const passwordCost = 12

type panelPage struct {
	DraftDelay        int
	DialogMode        dialogMode
	Sandbox           bool
	Timezones timezoneSettings
	Alerts            bool
	Logs              bool
	SingleLog         bool
	Groups            []logGroup
	TraceFilter       string
	Rows              []alertRow
	Next              int
	Login             string
	Admin             bool
	ManageDiagnostics bool
	BotDebug        bool
	LLM               botModelConfig
	PolzaBalance      string
	ModelCatalog      map[string]bool
	Settings          bool
	Error             string
	Saved             bool
	Integrations      []integrationForm
	Sender            senderSettings
	CheckedProvider   string
	ConnectionMessage string
	ConnectionOK      bool
	Dialogs           []dialogSummary
	Queue             chatQueue
	DialogThrough     int64
	MoreDialogs       bool
	SelectedDialog    *dialogSummary
	Messages          []dialogMessage
	DialogReplay      bool
}

func renderPanel(w http.ResponseWriter, name string, status int, page panelPage) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if out, ok := w.(*statusWriter); ok && status >= 400 {
		out.message = page.Error
		out.location = caller(1)
	}
	w.WriteHeader(status)
	renderChecked(w, name, page)
}

func registerPanel(mux *http.ServeMux, db *sql.DB, domain string, dummyHash []byte, credentials credentialStore) {
	assets, err := fs.Sub(panelFiles, "web")
	if err != nil {
		panic(err)
	}
	for _, name := range []string{"panel.css", "panel.js", "trace.js", "composer.js", "emoji.js"} {
		mux.HandleFunc("GET /assets/"+name, func(w http.ResponseWriter, r *http.Request) {
			http.ServeFileFS(w, r, assets, name)
		})
	}
	mux.HandleFunc("GET /assets/icons/{icon}", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("icon")
		if !strings.HasSuffix(name, ".svg") || strings.ContainsAny(name, "/\\") {
			http.NotFound(w, r)
			return
		}
		http.ServeFileFS(w, r, assets, "icons/"+name)
	})
	mux.Handle("GET /login", withTenant(db, domain, func(w http.ResponseWriter, _ *http.Request, _ tenant) {
		renderPanel(w, "login.html", http.StatusOK, panelPage{})
	}))
	mux.Handle("POST /login", withTenant(db, domain, signIn(db, domain, dummyHash)))
	mux.Handle("GET /{$}", requireAccount(db, domain, true, false, showDialogs(db, credentials)))
	mux.Handle("GET /dialogs/{provider}/{account}/{conversation}", requireAccount(db, domain, true, false, showDialogs(db, credentials)))
	mux.Handle("POST /dialogs/{provider}/{account}/{conversation}/phone", requireAccount(db, domain, true, false, addChatPhone(db)))
	mux.Handle("POST /dialogs/{provider}/{account}/{conversation}/queue", requireAccount(db, domain, true, false, updateChatQueue(db)))
	mux.Handle("POST /dialogs/{provider}/{account}/{conversation}/draft", requireAccount(db, domain, true, false, requestDraft(db)))
	for _, method := range []string{"GET", "POST"} {
		mux.Handle(method+" /dialogs/umnico/{account}/{conversation}/outbox", requireAccount(db, domain, false, false, manualOutbox(db)))
	}
	mux.Handle("POST /dialogs/{provider}/{account}/{conversation}/mode", requireAccount(db, domain, true, false, saveDialogMode(db)))
	mux.Handle("POST /settings/dialog-mode", requireAccount(db, domain, true, true, saveDialogMode(db)))
	sandbox := requireAccount(db, domain, true, true, showSandbox(db, credentials))
	mux.Handle("GET /sandbox", sandbox)
	mux.Handle("POST /sandbox", sandbox)
	bot := requireAccount(db, domain, true, true, showBot(db, credentials))
	bookingCheck := requireAccount(db, domain, true, true, showBookingCheck(credentials))
	mux.Handle("GET /bot", bot)
	mux.Handle("POST /bot", bot)
	debugPayload := requireAccount(db, domain, false, true, showBotPayload(db))
	mux.Handle("GET /bot/debug", debugPayload)
	// Existing bookmarks and already open tabs.
	mux.Handle("GET /pilot", bot)
	mux.Handle("POST /pilot", bot)
	mux.Handle("GET /pilot/debug", debugPayload)
	mux.Handle("GET /booking-check", bookingCheck)
	mux.Handle("POST /booking-check", bookingCheck)
	diagnostics := requireAccount(db, domain, true, true, showDiagnostics(db))
	mux.Handle("GET /diagnostics", diagnostics)
	mux.Handle("GET /quality", requireAccount(db, domain, true, true, showQuality(db)))
	mux.Handle("GET /bot/judge", requireAccount(db, domain, false, true, showJudge(db)))
	mux.Handle("POST /diagnostics", diagnostics)
	mux.Handle("GET /logs", requireAccount(db, domain, true, true, showAlerts(db)))
	mux.Handle("GET /alerts/unread", requireAccount(db, domain, false, true, alertStatus(db)))
	mux.Handle("POST /alerts/read", requireAccount(db, domain, false, true, alertStatus(db)))
	mux.Handle("GET /alerts", requireAccount(db, domain, true, true, showAlerts(db)))
	popularity := requireAccount(db, domain, true, true, showPopularity(db))
	mux.Handle("GET /popularity", popularity)
	mux.Handle("GET /settings", requireAccount(db, domain, true, true, credentials.showSettings))
	mux.Handle("POST /settings/timezone", requireAccount(db, domain, true, true, saveOrganizationTimezone(db)))
	mux.Handle("POST /profile/timezone", requireAccount(db, domain, true, false, saveViewerTimezone(db)))
	mux.Handle("POST /settings/debug", requireAccount(db, domain, true, true, saveBotDebugSetting(db)))
	mux.Handle("POST /settings/llm", requireAccount(db, domain, true, true, credentials.saveLLMSettings))
	mux.Handle("POST /settings/umnico-sender", requireAccount(db, domain, true, true, credentials.saveSender))
	mux.Handle("POST /settings/{provider}", requireAccount(db, domain, true, true, credentials.saveSettings))
	mux.Handle("POST /settings/{provider}/test", requireAccount(db, domain, true, true,
		credentials.testConnection(umnicoFactory(credentials), providerHTTPClient())))
}

func signIn(db *sql.DB, domain string, dummyHash []byte) func(http.ResponseWriter, *http.Request, tenant) {
	checks := make(chan struct{}, 4)
	return func(w http.ResponseWriter, r *http.Request, current tenant) {
		select {
		case checks <- struct{}{}:
			defer func() { <-checks }()
		default:
			w.Header().Set("Retry-After", "1")
			panelError(w, "Повторите попытку", http.StatusTooManyRequests)
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		if err := r.ParseForm(); err != nil {
			panelError(w, "Некорректная форма", http.StatusBadRequest)
			return
		}
		login := strings.ToLower(strings.TrimSpace(r.PostForm.Get("login")))
		password := []byte(r.PostForm.Get("password"))
		invalid := func() {
			renderPanel(w, "login.html", http.StatusUnauthorized, panelPage{Login: login, Error: "Неверный логин или пароль"})
		}
		if login == "" || len(login) > 254 || len(password) == 0 || len(password) > 72 {
			invalid()
			return
		}

		var userID int64
		var passwordHash string
		err := db.QueryRowContext(r.Context(), `
			SELECT u.id, u.password_hash
			FROM users u
			JOIN memberships m ON m.user_id = u.id
			WHERE u.email = $1 AND m.tenant_id = $2
				AND m.role IN ('operator', 'admin') AND u.password_hash IS NOT NULL
		`, login, current.ID).Scan(&userID, &passwordHash)
		if errors.Is(err, sql.ErrNoRows) {
			_ = bcrypt.CompareHashAndPassword(dummyHash, password)
			invalid()
			return
		}
		if err != nil {
			panelError(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		if bcrypt.CompareHashAndPassword([]byte(passwordHash), password) != nil {
			invalid()
			return
		}

		var token [32]byte
		if _, err := rand.Read(token[:]); err != nil {
			panelError(w, "session unavailable", http.StatusInternalServerError)
			return
		}
		hash := sha256.Sum256(token[:])
		expires := time.Now().Add(12 * time.Hour)
		if _, err := db.ExecContext(r.Context(), `
			INSERT INTO sessions (token_hash, tenant_id, user_id, expires_at) VALUES ($1, $2, $3, $4)
		`, hash[:], current.ID, userID, expires); err != nil {
			panelError(w, "session unavailable", http.StatusServiceUnavailable)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name: sessionCookieName(domain), Value: base64.RawURLEncoding.EncodeToString(token[:]),
			Path: "/", Expires: expires, HttpOnly: true, Secure: domain != "localhost", SameSite: http.SameSiteLaxMode,
		})
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}
