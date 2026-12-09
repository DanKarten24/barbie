package main

import (
	"context"
	"database/sql"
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

func refreshDialogProfile(ctx context.Context, db *sql.DB, credentials credentialStore, client *http.Client) (failure error) {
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
	defer func() {
		if failure != nil {
			recordAlert(db, job.tenantID, "Umnico", "Не удалось обновить профиль диалога · "+safeCause(failure))
		}
	}()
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
