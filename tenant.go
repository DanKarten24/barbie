package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strings"
)

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type tenant struct {
	ID   int64  `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type account struct {
	Timezone, OrganizationZone string
	Login string
	Role  string
}

func normalizeDomain(domain string) string {
	return strings.TrimSuffix(strings.ToLower(domain), ".")
}

func validDomain(domain string) bool {
	if len(domain) > 253 {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if !dnsLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func tenantSlug(host, domain string) string {
	if name, _, err := net.SplitHostPort(host); err == nil {
		host = name
	}
	slug, ok := strings.CutSuffix(normalizeDomain(host), "."+domain)
	if !ok || !dnsLabel.MatchString(slug) {
		return ""
	}
	return slug
}

func withTenant(db *sql.DB, domain string, next func(http.ResponseWriter, *http.Request, tenant)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		slug := tenantSlug(r.Host, domain)
		if slug == "" {
			http.NotFound(w, r)
			return
		}
		var current tenant
		err := db.QueryRowContext(r.Context(),
			"SELECT id, slug, name FROM tenants WHERE slug = $1", slug,
		).Scan(&current.ID, &current.Slug, &current.Name)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			recordAlert(db, 0, "Доступ", "Ошибка определения организации в базе данных")
			panelError(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		watchTenant(db, current.ID, w, r, func(out http.ResponseWriter) { next(out, r, current) })
	}
}

func sessionCookieName(domain string) string {
	if domain == "localhost" {
		return "barbie_local_session"
	}
	return "__Host-barbie_session"
}

func sessionAccount(ctx context.Context, db *sql.DB, current tenant, cookie *http.Cookie) (account, error) {
	token, err := base64.RawURLEncoding.Strict().DecodeString(cookie.Value)
	if err != nil || len(token) != 32 {
		return account{}, sql.ErrNoRows
	}

	hash := sha256.Sum256(token)
	var user account
	err = db.QueryRowContext(ctx, `
		SELECT u.email, m.role, u.timezone, t.timezone
		FROM sessions s
		JOIN memberships m USING (tenant_id, user_id)
		JOIN users u ON u.id = s.user_id
		JOIN tenants t ON t.id = s.tenant_id
		WHERE s.token_hash = $1 AND s.tenant_id = $2 AND s.expires_at > now()
	`, hash[:], current.ID).Scan(&user.Login, &user.Role, &user.Timezone, &user.OrganizationZone)
	return user, err
}

func requireAccount(db *sql.DB, domain string, page, adminOnly bool, next func(http.ResponseWriter, *http.Request, tenant, account)) http.HandlerFunc {
	return withTenant(db, domain, func(w http.ResponseWriter, r *http.Request, current tenant) {
		cookie, cookieErr := r.Cookie(sessionCookieName(domain))
		user, err := account{}, sql.ErrNoRows
		if cookieErr == nil {
			user, err = sessionAccount(r.Context(), db, current, cookie)
		}
		if errors.Is(err, sql.ErrNoRows) {
			if page {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
			} else {
				panelError(w, "authentication required", http.StatusUnauthorized)
			}
			return
		}
		if err != nil {
			panelError(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		if user.Role != "admin" && (adminOnly || user.Role != "operator") {
			panelError(w, "Доступ запрещён", http.StatusForbidden)
			return
		}
		zoned, err := withRequestZones(r, user.OrganizationZone, user.Timezone)
		if err != nil {
			panelError(w, "Не удалось определить часовой пояс панели", http.StatusServiceUnavailable, err)
			return
		}
		next(w, zoned, current, user)
	})
}

func showTenant(w http.ResponseWriter, _ *http.Request, current tenant, _ account) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(current)
}
