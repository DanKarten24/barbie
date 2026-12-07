package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type dialogProfileJob struct {
	tenantID                  int64
	accountID, conversationID string
}

type umnicoLeadProfile struct {
	ID       int64
	Customer struct {
		Name, Avatar string
	}
	SocialAccount struct {
		Type string
	}
}

func runDialogProfiles(ctx context.Context, db *sql.DB, credentials credentialStore) {
	client := providerHTTPClient()
	timer := time.NewTicker(10 * time.Second)
	defer timer.Stop()
	for {
		for range 4 {
			err := refreshDialogProfile(ctx, db, credentials, client)
			if errors.Is(err, sql.ErrNoRows) || ctx.Err() != nil {
				break
			}
			if err != nil {
				log.Print("Could not refresh a dialog profile")
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func refreshDialogProfile(ctx context.Context, db *sql.DB, credentials credentialStore, client *http.Client) error {
	var job dialogProfileJob
	// Claim an eligible profile before calling the external API, so multiple workers cannot refresh it together.
	err := db.QueryRowContext(ctx, `
		WITH next AS (
			SELECT p.tenant_id, p.account_id, p.conversation_id
			FROM dialog_profiles p
			JOIN messaging_webhooks w USING (tenant_id, provider, account_id)
			WHERE p.provider = 'umnico' AND p.next_refresh_at <= now()
			ORDER BY p.next_refresh_at, p.tenant_id, p.conversation_id
			LIMIT 1 FOR UPDATE OF p SKIP LOCKED
		)
		UPDATE dialog_profiles p SET next_refresh_at = now() + interval '10 minutes'
		FROM next n WHERE p.tenant_id = n.tenant_id AND p.provider = 'umnico'
			AND p.account_id = n.account_id AND p.conversation_id = n.conversation_id
		RETURNING p.tenant_id, p.account_id, p.conversation_id
	`).Scan(&job.tenantID, &job.accountID, &job.conversationID)
	if err != nil {
		return err
	}
	token, err := credentials.load(ctx, job.tenantID, umnicoToken)
	if err != nil {
		return err
	}
	api := umnicoMessaging{client: client, baseURL: umnicoBaseURL, token: token}
	var identity struct {
		Account struct{ ID int64 }
	}
	if err := api.requestWithResponse(ctx, http.MethodGet, "/account/me", nil, &identity); err != nil {
		return err
	}
	if strconv.FormatInt(identity.Account.ID, 10) != job.accountID {
		return errors.New("Umnico account does not match the dialog profile")
	}
	var profiles []umnicoLeadProfile
	if err := api.requestWithResponse(ctx, http.MethodGet, "/leads?id="+url.QueryEscape(job.conversationID), nil, &profiles); err != nil {
		return err
	}
	for _, profile := range profiles {
		if strconv.FormatInt(profile.ID, 10) != job.conversationID {
			continue
		}
		_, err := db.ExecContext(ctx, `
			UPDATE dialog_profiles SET display_name = $4, avatar_url = $5, source_type = $6,
				next_refresh_at = now() + interval '1 day'
			WHERE tenant_id = $1 AND provider = 'umnico' AND account_id = $2 AND conversation_id = $3
		`, job.tenantID, job.accountID, job.conversationID,
			strings.TrimSpace(strings.ReplaceAll(profile.Customer.Name, "\x00", "")),
			safeAvatarURL(profile.Customer.Avatar), strings.ToLower(strings.TrimSpace(strings.ReplaceAll(profile.SocialAccount.Type, "\x00", ""))))
		return err
	}
	return nil
}

func safeAvatarURL(raw string) string {
	address, err := url.Parse(raw)
	if err != nil || address.Scheme != "https" || address.User != nil || address.Port() != "" {
		return ""
	}
	host := strings.ToLower(address.Hostname())
	for _, suffix := range []string{"selstorage.ru", "umnico.com", "umnico-cdn.com"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return address.String()
		}
	}
	return ""
}

const maxDialogAvatarBytes = 2 << 20

func dialogAvatarPath(key dialogKey, storedURL string) string {
	if safeAvatarURL(storedURL) == "" {
		return ""
	}
	version := sha256.Sum256([]byte(storedURL))
	return fmt.Sprintf("/dialogs/%s/%s/%s/avatar?v=%x",
		url.PathEscape(key.Provider), url.PathEscape(key.AccountID), url.PathEscape(key.ConversationID), version[:8])
}

func showDialogAvatar(db *sql.DB, client *http.Client) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, _ account) {
		var storedURL string
		err := db.QueryRowContext(r.Context(), `
			SELECT avatar_url FROM dialog_profiles
			WHERE tenant_id = $1 AND provider = $2 AND account_id = $3 AND conversation_id = $4
		`, current.ID, r.PathValue("provider"), r.PathValue("account"), r.PathValue("conversation")).Scan(&storedURL)
		if errors.Is(err, sql.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, "avatar unavailable", http.StatusServiceUnavailable)
			return
		}
		address := safeAvatarURL(storedURL)
		if address == "" {
			http.NotFound(w, r)
			return
		}
		serveAvatarImage(w, r, client, address)
	}
}

func serveAvatarImage(w http.ResponseWriter, r *http.Request, client *http.Client, address string) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, address, nil)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	response, err := client.Do(req)
	if err != nil {
		http.Error(w, "avatar unavailable", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		http.Error(w, "avatar unavailable", http.StatusBadGateway)
		return
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxDialogAvatarBytes+1))
	if err != nil || len(data) > maxDialogAvatarBytes {
		http.Error(w, "avatar unavailable", http.StatusBadGateway)
		return
	}
	contentType := http.DetectContentType(data)
	switch contentType {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "private, max-age=3600")
		w.Header().Add("Vary", "Cookie")
		_, _ = w.Write(data)
	default:
		http.Error(w, "unsupported avatar format", http.StatusBadGateway)
	}
}

type sourceBadge struct {
	File, Label string
}

func channelBadge(source string) sourceBadge {
	switch strings.ToLower(source) {
	case "telegram", "telebot", "telegram_bot":
		return sourceBadge{"telegram", "Telegram"}
	case "max", "maxbot", "max_bot":
		return sourceBadge{"max", "MAX"}
	case "whatsapp", "whatsapp2", "waba", "whatsapp_business":
		return sourceBadge{"whatsapp", "WhatsApp"}
	case "vk", "vk_group", "vk_personal":
		return sourceBadge{"vk", "ВКонтакте"}
	case "instagram", "instagramv3", "igram", "instagram_direct", "instagram_comments":
		return sourceBadge{"instagram", "Instagram"}
	case "widget":
		return sourceBadge{"widget", "Чат на сайте"}
	case "avito":
		return sourceBadge{"avito", "Авито"}
	case "email", "mail":
		return sourceBadge{"email", "Email"}
	case "ok", "ok_group", "odnoklassniki":
		return sourceBadge{"ok", "Одноклассники"}
	case "viber", "viberbot", "viber_bot":
		return sourceBadge{"viber", "Viber"}
	default:
		return sourceBadge{}
	}
}
