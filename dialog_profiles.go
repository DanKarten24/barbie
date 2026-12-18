package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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
		ID, Phone    json.RawMessage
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
		if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
			recordAlert(db, 0, "Профили", "Не удалось получить задание обновления")
		}
		return err
	}
	err = updateDialogProfile(ctx, db, credentials, client, job)
	if err != nil {
		writeTraceAlert(db, job.tenantID, "Umnico", profileErrorDetail(err), caller(0), "")
	}
	return err
}

var errProfileMismatch = errors.New("Umnico account or lead mismatch")

func profileErrorDetail(err error) string {
	if errors.Is(err, errProfileMismatch) {
		return "Профиль Umnico · не совпадает аккаунт или отсутствует диалог"
	}
	return "Не удалось обновить профиль Umnico · " + safeCause(err)
}

func (api umnicoMessaging) dialogProfile(ctx context.Context, job dialogProfileJob) (umnicoLeadProfile, error) {
	var identity struct {
		Account struct{ ID int64 }
	}
	if err := api.requestWithResponse(ctx, http.MethodGet, "/account/me", nil, &identity); err != nil {
		return umnicoLeadProfile{}, err
	}
	if identity.Account.ID <= 0 || strconv.FormatInt(identity.Account.ID, 10) != job.accountID {
		return umnicoLeadProfile{}, errProfileMismatch
	}
	var profiles []umnicoLeadProfile
	if err := api.requestWithResponse(ctx, http.MethodGet, "/leads?id="+url.QueryEscape(job.conversationID), nil, &profiles); err != nil {
		return umnicoLeadProfile{}, err
	}
	for _, profile := range profiles {
		if profile.ID > 0 && strconv.FormatInt(profile.ID, 10) == job.conversationID {
			return profile, nil
		}
	}
	return umnicoLeadProfile{}, errProfileMismatch
}

func (profile umnicoLeadProfile) customerPhone() string {
	value := strings.TrimSpace(umnicoID(profile.Customer.Phone))
	if value == "" || modelPhone.FindString(value) != value {
		return ""
	}
	return bookingPhone(value)
}

func updateDialogProfile(ctx context.Context, db *sql.DB, credentials credentialStore, client *http.Client, job dialogProfileJob) error {
	token, err := credentials.load(ctx, job.tenantID, umnicoToken)
	if err != nil {
		return err
	}
	api := umnicoMessaging{client: client, baseURL: umnicoBaseURL, token: token}
	started := time.Now()
	profile, err := api.dialogProfile(ctx, job)
	if err != nil {
		return err
	}
	customerID := strings.TrimSpace(umnicoID(profile.Customer.ID))
	if customerID == "0" {
		customerID = ""
	}
	// A slower background response must not overwrite a newer on-demand refresh.
	// Retain a confirmed phone only while the same customer owns the lead.
	_, err = db.ExecContext(ctx, `
		UPDATE dialog_profiles SET display_name = $4, avatar_url = $5, source_type = $6,
			next_refresh_at = now() + interval '1 day',
			manual_phone = CASE WHEN umnico_customer_id=$7 AND $8='' THEN manual_phone ELSE '' END,
			manual_phone_by = CASE WHEN umnico_customer_id=$7 AND $8='' THEN manual_phone_by ELSE '' END,
			manual_phone_at = CASE WHEN umnico_customer_id=$7 AND $8='' THEN manual_phone_at END,
			umnico_customer_id = $7, umnico_phone = $8, phone_updated_at = $9,
			phone = CASE WHEN umnico_customer_id = $7 AND $7 <> '' AND phone_confirmed_at IS NOT NULL
				THEN phone ELSE $8 END,
			phone_source = CASE WHEN umnico_customer_id = $7 AND $7 <> '' AND phone_confirmed_at IS NOT NULL
				THEN 'confirmed' WHEN $8 <> '' THEN 'umnico' ELSE '' END,
			phone_confirmed_at = CASE WHEN umnico_customer_id = $7 AND $7 <> '' THEN phone_confirmed_at END
		WHERE tenant_id = $1 AND provider = 'umnico' AND account_id = $2 AND conversation_id = $3
			AND (phone_updated_at IS NULL OR phone_updated_at <= $9)
	`, job.tenantID, job.accountID, job.conversationID,
		strings.TrimSpace(strings.ReplaceAll(profile.Customer.Name, "\x00", "")),
		safeAvatarURL(profile.Customer.Avatar), strings.ToLower(strings.TrimSpace(strings.ReplaceAll(profile.SocialAccount.Type, "\x00", ""))),
		customerID, profile.customerPhone(), started)
	return err
}

type dialogPhone struct {
	current, confirmed string
	fresh              bool
}

func (p dialogPhone) resolve() (string, string) {
	switch {
	case p.confirmed != "" && p.current != "" && p.confirmed != p.current:
		return "", "conflict"
	case p.confirmed != "":
		return p.confirmed, "confirmed"
	case p.current != "":
		return p.current, "umnico"
	default:
		return "", ""
	}
}

func (job dialogProfileJob) readPhone(ctx context.Context, db *sql.DB) (dialogPhone, error) {
	var p dialogPhone
	err := db.QueryRowContext(ctx, `
		SELECT d.umnico_phone, COALESCE((
			SELECT c.phone FROM dialog_profiles c
			WHERE c.tenant_id = d.tenant_id AND c.provider = d.provider AND c.account_id = d.account_id
				AND c.umnico_customer_id = d.umnico_customer_id AND c.umnico_customer_id <> ''
				AND c.phone_confirmed_at IS NOT NULL
			ORDER BY c.phone_confirmed_at DESC LIMIT 1
		), ''), COALESCE(d.phone_updated_at > now() - interval '1 day', false)
		FROM dialog_profiles d JOIN messaging_webhooks w USING (tenant_id, provider, account_id)
		WHERE d.tenant_id = $1 AND d.provider = 'umnico' AND d.account_id = $2 AND d.conversation_id = $3
	`, job.tenantID, job.accountID, job.conversationID).Scan(&p.current, &p.confirmed, &p.fresh)
	p.current, p.confirmed = bookingPhone(p.current), bookingPhone(p.confirmed)
	return p, err
}

func resolveUmnicoPhone(ctx context.Context, db *sql.DB, credentials credentialStore, tenantID int64, key dialogKey, trace string) (phone, source string) {
	if key.Provider != "umnico" || tenantID <= 0 {
		return "", ""
	}
	job := dialogProfileJob{tenantID: tenantID, accountID: key.AccountID, conversationID: key.ConversationID}
	cached, err := job.readPhone(ctx, db)
	if err != nil {
		writeTraceAlert(db, tenantID, "Umnico", "Чтение телефона профиля · "+safeCause(err), caller(0), trace)
		return "", ""
	}
	if cached.fresh && (cached.current != "" || cached.confirmed != "") {
		return cached.resolve()
	}
	refreshCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := updateDialogProfile(refreshCtx, db, credentials, providerHTTPClient(), job); err != nil {
		writeTraceAlert(db, tenantID, "Umnico", profileErrorDetail(err), caller(0), trace)
		if errors.Is(err, errProfileMismatch) {
			return "", ""
		}
		return cached.resolve()
	}
	updated, err := job.readPhone(ctx, db)
	if err != nil {
		writeTraceAlert(db, tenantID, "Umnico", "Чтение обновлённого телефона · "+safeCause(err), caller(0), trace)
		return "", ""
	}
	return updated.resolve()
}

func safeAvatarURL(raw string) string {
	address, err := url.Parse(raw)
	if err != nil || address.Scheme != "https" || address.User != nil || address.Port() != "" {
		return ""
	}
	host := strings.ToLower(address.Hostname())
	for _, suffix := range []string{"selstorage.ru", "umnico.com", "umnico-cdn.com", "storage.googleapis.com", "vkuserphoto.ru", "userapi.com", "cdninstagram.com", "i.oneme.ru", "pps.whatsapp.net"} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return address.String()
		}
	}
	return ""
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
