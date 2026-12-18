package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"
)

type senderSettings struct {
	Account     string
	Selected    int64
	Choices     []manualManager
	Unavailable bool
}

type manualManager struct {
	ID        int64
	Name      string
	Confirmed bool
}

type manualFailure string

func (e manualFailure) Error() string { return string(e) }

func manualReason(err error) string {
	var failure manualFailure
	if errors.As(err, &failure) {
		return failure.Error()
	}
	return safeCause(err)
}

func (api umnicoMessaging) senders(ctx context.Context, account string) ([]manualManager, error) {
	var me struct{ Account, User struct{ ID json.Number } }
	if err := api.requestWithResponse(ctx, "GET", "/account/me", nil, &me); err != nil {
		return nil, err
	}
	if account == "" || me.Account.ID.String() != account {
		return nil, manualFailure("Аккаунт Umnico не совпадает с подключением")
	}
	if me.User.ID != "" {
		id, err := me.User.ID.Int64()
		if err != nil || id <= 0 {
			return nil, manualFailure("Неверный ID пользователя Umnico")
		}
		return []manualManager{{ID: id, Name: "Пользователь токена", Confirmed: true}}, nil
	}
	var managers []manualManager
	if err := api.requestWithResponse(ctx, "GET", "/managers", nil, &managers); err != nil {
		return nil, err
	}
	choices := managers[:0]
	for _, m := range managers {
		if m.Confirmed && m.ID > 0 {
			choices = append(choices, m)
		}
	}
	if len(choices) == 0 {
		return nil, manualFailure("Нет подтверждённых сотрудников Umnico")
	}
	return choices, nil
}

func (s senderSettings) sender() (int64, error) {
	for _, m := range s.Choices {
		if m.ID == s.Selected || s.Selected == 0 && len(s.Choices) == 1 {
			return m.ID, nil
		}
	}
	return 0, manualFailure("Выберите отправителя в настройках Umnico")
}

func (s credentialStore) senderSettings(ctx context.Context, tenantID int64) (senderSettings, error) {
	var result senderSettings
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := s.db.QueryRowContext(ctx, "SELECT account_id,sender_id FROM messaging_webhooks WHERE tenant_id=$1 AND provider='umnico'", tenantID).Scan(&result.Account, &result.Selected)
	if err != nil {
		return result, err
	}
	token, err := s.load(ctx, tenantID, umnicoToken)
	if err != nil {
		return result, err
	}
	api := umnicoMessaging{client: providerHTTPClient(), token: token, baseURL: umnicoBaseURL}
	result.Choices, err = api.senders(ctx, result.Account)
	return result, err
}

func (s credentialStore) saveSender(w http.ResponseWriter, r *http.Request, org tenant, user account) {
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	id, err := strconv.ParseInt(r.PostFormValue("sender"), 10, 64)
	if err != nil || id <= 0 {
		panelError(w, "Выберите отправителя", 400)
		return
	}
	cfg, err := s.senderSettings(r.Context(), org.ID)
	if err != nil {
		panelError(w, "Не удалось проверить отправителя Umnico", 503, err)
		return
	}
	cfg.Selected = id
	if _, err = cfg.sender(); err != nil {
		panelError(w, "Сотрудник Umnico недоступен", 409)
		return
	}
	err = s.db.QueryRowContext(r.Context(), "UPDATE messaging_webhooks SET sender_id=$3 WHERE tenant_id=$1 AND provider='umnico' AND account_id=$2 RETURNING sender_id", org.ID, cfg.Account, id).Scan(&id)
	if err != nil {
		panelError(w, "Не удалось сохранить отправителя Umnico", 503, err)
		return
	}
	http.Redirect(w, r, "/settings?saved=1", http.StatusSeeOther)
}
