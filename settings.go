package main

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"
)

const maxTokenBytes = 8192

type credentialField struct {
	Name       credentialName
	Label      string
	Configured bool
}

type integrationForm struct {
	Slug   string
	Label  string
	Fields []credentialField
}

func integrationForms() []integrationForm {
	return []integrationForm{
		{Slug: "umnico", Label: "Umnico", Fields: []credentialField{
			{Name: umnicoToken, Label: "API-токен"},
		}},
		{Slug: "yclients", Label: "YCLIENTS", Fields: []credentialField{
			{Name: yclientsPartner, Label: "Partner Token"},
			{Name: yclientsUser, Label: "User Token"},
		}},
	}
}

func (s credentialStore) renderSettings(w http.ResponseWriter, r *http.Request, current tenant, user account, status int, page panelPage) {
	configured, err := s.configured(r.Context(), current.ID)
	if err != nil {
		panelError(w, "Настройки недоступны", http.StatusServiceUnavailable)
		return
	}
	model, err := s.modelConfig(r.Context(), current.ID)
	if err != nil {
		panelError(w, "Настройки моделей недоступны", http.StatusServiceUnavailable)
		return
	}
	model.KeyConfigured = configured[polzaToken]
	page.LLM = model
	if err = dbMode(r.Context(), s.db, current.ID, dialogKey{}, &page.DialogMode); err != nil {
		panelError(w, "Режим чатов недоступен", http.StatusServiceUnavailable, err)
		return
	}
	if err = s.db.QueryRowContext(r.Context(), "SELECT coalesce(draft_delay_minutes,$2) FROM tenants WHERE id=$1", current.ID, activeSpecBundle.modelLimits.DraftDelay).Scan(&page.DraftDelay); err != nil {
		panelError(w, "Интервал бота недоступен", http.StatusServiceUnavailable, err)
		return
	}
	page.BotDebug, err = botDebugEnabled(r.Context(), s.db, current.ID)
	if err != nil {
		panelError(w, "Настройки Debug недоступны", http.StatusServiceUnavailable)
		return
	}
	forms := integrationForms()
	for i := range forms {
		for j := range forms[i].Fields {
			field := &forms[i].Fields[j]
			field.Configured = configured[field.Name]
		}
	}
	page.Login = user.Login
	page.Admin = true
	page.ManageDiagnostics = canManageDiagnostics(user)
	page.Settings = true
	page.Timezones = newTimezoneSettings(r, user.Timezone)
	page.Integrations = forms
	if configured[umnicoToken] {
		page.Sender, err = s.senderSettings(r.Context(), current.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			page.Sender = senderSettings{Unavailable: true}
			recordAlert(s.db, current.ID, "Umnico", "Получение отправителей · "+manualReason(err))
		}
	}
	renderPanel(w, "panel.html", status, page)
}

func (s credentialStore) showSettings(w http.ResponseWriter, r *http.Request, current tenant, user account) {
	page := panelPage{Saved: r.URL.Query().Get("saved") == "1"}
	token, err := s.load(r.Context(), current.ID, polzaToken)
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		defer cancel()
		page.PolzaBalance, err = readPolzaBalance(ctx, providerHTTPClient(), token)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		recordAlert(s.db, current.ID, "Polza.ai", "Не удалось получить баланс")
		page.PolzaBalance = "недоступен"
	}
	catalogCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	page.ModelCatalog = readPolzaModelCatalog(catalogCtx, providerHTTPClient())
	if page.ModelCatalog == nil {
		recordAlert(s.db, current.ID, "Polza.ai", "Недоступен каталог моделей")
	}
	s.renderSettings(w, r, current, user, http.StatusOK, page)
}

func (s credentialStore) saveSettings(w http.ResponseWriter, r *http.Request, current tenant, user account) {
	for _, form := range integrationForms() {
		if form.Slug != r.PathValue("provider") {
			continue
		}
		r.Body = http.MaxBytesReader(w, r.Body, 2*maxTokenBytes*3+1024)
		if err := r.ParseForm(); err != nil {
			s.renderSettings(w, r, current, user, http.StatusBadRequest, panelPage{Error: "Не удалось прочитать форму"})
			return
		}
		var updates []credentialUpdate
		for _, field := range form.Fields {
			value := strings.TrimSpace(r.PostForm.Get(string(field.Name)))
			if len(value) > maxTokenBytes || strings.ContainsAny(value, "\r\n\x00") {
				s.renderSettings(w, r, current, user, http.StatusBadRequest, panelPage{Error: "Некорректный формат токена"})
				return
			}
			if value != "" {
				updates = append(updates, credentialUpdate{name: field.Name, value: value})
			}
		}
		if len(updates) == 0 {
			s.renderSettings(w, r, current, user, http.StatusBadRequest, panelPage{Error: "Введите хотя бы один новый токен"})
			return
		}
		if err := s.save(r.Context(), current.ID, updates); err != nil {
			s.renderSettings(w, r, current, user, http.StatusServiceUnavailable, panelPage{Error: "Не удалось сохранить токены"})
			return
		}
		http.Redirect(w, r, "/settings?saved=1", http.StatusSeeOther)
		return
	}
	http.NotFound(w, r)
}
