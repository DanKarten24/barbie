package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const dialogPageSize = 50

type dialogKey struct {
	Provider, AccountID, ConversationID string
}

type dialogSummary struct {
	DraftStatus, DraftToken string
	CanDraft bool
	HeadID int64
	Unread, Waiting bool
	ManualPhone bool
	Original string
	Phone    string
	Mode     dialogMode
	TimeHint string
	dialogKey
	Name, Initials, Avatar, Date, Timestamp, Text string
	Source                                        sourceBadge
	HasAttachments, Selected                      bool
}

type dialogMessage struct {
	LocalDay string
	TimeHint string
	ID, Channel, Local, Sender string
	Outgoing                   bool
	Text, Time, Timestamp, Day string
	HasAttachments             bool
	files                      []chatFile
	Files                      []chatFileLink `json:",omitempty"`
}

func manualChatPhone(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 40 || modelPhone.FindString(value) != value {
		return ""
	}
	digits := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(value)
	if strings.HasPrefix(digits, "+") {
		digits = digits[1:]
		if len(digits) < 10 || len(digits) > 15 || digits[0] == '0' || (digits[0] == '7' && len(digits) != 11) {
			return ""
		}
		return digits
	}
	if len(digits) == 10 && digits[0] == '9' || len(digits) == 11 && (digits[0] == '7' || digits[0] == '8') {
		return bookingPhone(digits)
	}
	return ""
}

func addChatPhone(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, user account) {
		w.Header().Set("Cache-Control", "no-store")
		if user.Role != "operator" && user.Role != "admin" {
			panelError(w, "Нет доступа к чату", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1024)
		if err := r.ParseForm(); err != nil {
			panelError(w, "Не удалось прочитать номер телефона", http.StatusBadRequest, err)
			return
		}
		phone := manualChatPhone(r.PostForm.Get("phone"))
		if phone == "" {
			panelError(w, "Проверьте номер и код страны", http.StatusBadRequest)
			return
		}
		var stored string
		err := db.QueryRowContext(r.Context(), `UPDATE dialog_profiles p SET manual_phone=$5,
			manual_phone_by=CASE WHEN manual_phone='' THEN $6 ELSE manual_phone_by END,
			manual_phone_at=COALESCE(manual_phone_at,now())
			WHERE p.tenant_id=$1 AND p.provider=$2 AND p.account_id=$3 AND p.conversation_id=$4
			AND p.phone='' AND p.umnico_phone='' AND p.manual_phone IN ('',$5)
			AND EXISTS (SELECT 1 FROM messages m WHERE m.tenant_id=p.tenant_id AND m.provider=p.provider
				AND m.account_id=p.account_id AND m.conversation_id=p.conversation_id)
			RETURNING manual_phone`, current.ID, r.PathValue("provider"), r.PathValue("account"), r.PathValue("conversation"), phone, user.Login).Scan(&stored)
		if errors.Is(err, sql.ErrNoRows) {
			panelError(w, "Чат недоступен или номер уже добавлен. Обновите страницу.", http.StatusConflict)
			return
		}
		if err != nil {
			panelError(w, "Не удалось сохранить номер в чате", http.StatusServiceUnavailable, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, "+", stored)
	}
}

type chatQueue struct {
	Filter string
	Total, Unread, Waiting, Bot int
}

func updateChatQueue(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, user account) {
		w.Header().Set("Cache-Control", "no-store")
		if user.Role != "operator" && user.Role != "admin" {
			panelError(w, "Нет доступа к чату", http.StatusForbidden)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 512)
		if err := r.ParseForm(); err != nil {
			panelError(w, "Не удалось прочитать действие с чатом", http.StatusBadRequest, err)
			return
		}
		id, err := strconv.ParseInt(r.PostForm.Get("message"), 10, 64)
		action := r.PostForm.Get("action")
		if err != nil || id <= 0 || (action != "read" && action != "resolve") {
			panelError(w, "Некорректное действие с чатом", http.StatusBadRequest)
			return
		}
		// A delayed click can only acknowledge the exact incoming message on screen.
		var saved int64
		err = db.QueryRowContext(r.Context(), `UPDATE dialog_profiles p
			SET read_message_id=$5, resolved_message_id=CASE WHEN $6 THEN $5 ELSE resolved_message_id END
			WHERE p.tenant_id=$1 AND p.provider=$2 AND p.account_id=$3 AND p.conversation_id=$4
			AND (NOT $6 OR p.handoff_trace='') AND $5=(SELECT CASE WHEN NOT outgoing THEN id END FROM messages
				WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4
				ORDER BY sent_at DESC, id DESC LIMIT 1)
			RETURNING read_message_id`, current.ID, r.PathValue("provider"), r.PathValue("account"),
			r.PathValue("conversation"), id, action == "resolve").Scan(&saved)
		if errors.Is(err, sql.ErrNoRows) {
			// A normal race with a newer message needs a refresh, not an error log.
			w.Header().Set("X-Chat-Changed", "1")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if err != nil {
			panelError(w, "Не удалось обновить очередь чатов", http.StatusServiceUnavailable, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

type requestDetail struct{ Label, Value string }

func requestDetails(facts conversationFacts) []requestDetail {
	var details []requestDetail
	for _, field := range []struct{ key, label string }{
		{"Service", "Услуги"}, {"Branch", "Филиал"}, {"Wishes", "Пожелания"}, {"Schedule", "Дата и время"},
	} {
		fact := facts[field.key]
		value := strings.TrimSpace(fact.Value)
		if value == "" {
			continue
		}
		if field.key == "Service" && fact.CatalogID != 0 && fact.CatalogName != "" {
			value = fact.CatalogName
		}
		if field.key == "Schedule" {
			value = memoryDate.ReplaceAllStringFunc(value, func(raw string) string {
				if d, err := time.Parse(time.DateOnly, raw); err == nil {
					return d.Format("02.01.2006")
				}
				return raw
			})
		}
		details = append(details, requestDetail{field.label, value})
	}
	return details
}

// Only read snapshots matching a prefix of this chat, using the same digest as the bot.
func savedRequest(ctx context.Context, db *sql.DB, org int64, key dialogKey) ([]requestDetail, error) {
	req := memoryRequest{db: db, tenant: org, key: key}
	scope := req.scope()
	var name string
	err := db.QueryRowContext(ctx, `SELECT m.id::text,coalesce(nullif(btrim(p.display_name),''),m.sender)
 FROM messages m LEFT JOIN dialog_profiles p USING(tenant_id,provider,account_id,conversation_id)
 WHERE m.tenant_id=$1 AND m.provider=$2 AND m.account_id=$3 AND m.conversation_id=$4 AND NOT m.outgoing
 AND EXISTS (SELECT 1 FROM conversation_memory WHERE tenant_id=$1 AND scope=$5)
 ORDER BY m.sent_at DESC,m.id DESC LIMIT 1`, org, key.Provider, key.AccountID, key.ConversationID, scope).Scan(&req.last, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().In(organizationLocation(ctx))
	lines, err := req.lines(ctx, now)
	if err != nil {
		return nil, err
	}
	facts, _, err := req.savedFacts(ctx, scope, memoryDigests(lines, false, memoryClientName(name)), now)
	if err != nil {
		return nil, err
	}
	return requestDetails(facts), nil
}

func showDialogs(db *sql.DB, credentials credentialStore) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, current tenant, user account) {
		key := dialogKey{r.PathValue("provider"), r.PathValue("account"), r.PathValue("conversation")}
		page := panelPage{Login: user.Login, Admin: user.Role == "admin", Timezones: newTimezoneSettings(r, user.Timezone)}
		if key.ConversationID != "" && r.URL.Query().Has("summary") {
			w.Header().Set("Cache-Control", "no-store")
			details, err := savedRequest(r.Context(), db, current.ID, key)
			if err != nil {
				panelError(w, "Не удалось загрузить запрос клиента", http.StatusServiceUnavailable, err)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			renderChecked(w, "request-summary", details)
			return
		}
		if key.ConversationID != "" && (r.URL.Query().Has("file") || r.URL.Query().Has("history") || r.URL.Query().Has("profile")) {
			var exists bool
			err := db.QueryRowContext(r.Context(), `
				SELECT EXISTS (SELECT 1 FROM messages WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4)
			`, current.ID, key.Provider, key.AccountID, key.ConversationID).Scan(&exists)
			if err != nil {
				panelError(w, "Чат недоступен", http.StatusServiceUnavailable, err)
				return
			}
			if !exists {
				http.NotFound(w, r)
				return
			}
			if r.URL.Query().Has("file") {
				serveChatFile(w, r, db, credentials, current.ID, key)
				return
			}
			if r.URL.Query().Has("profile") {
				serveVisitCard(w, r, db, credentials, current.ID, key)
				return
			}
			serveHistory(w, r, db, credentials, current, key)
			return
		}
		if key.ConversationID != "" && r.URL.Query().Has("preview") {
			if !r.URL.Query().Has("through") {
				readDraft(w,r,db,current,user,key)
				return
			}
			var mode dialogMode
			if err := dbMode(r.Context(), db, current.ID, key, &mode); err != nil {
				panelError(w, "Режим чата недоступен", http.StatusServiceUnavailable, err)
				return
			}
			if !mode.Hints() {
				w.Header().Set("Cache-Control", "no-store")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			showDialogPreview(w, r, db, credentials, current, user, key)
			return
		}
		if !populateDialogList(w, r, db, current, key, &page) {
			return
		}
		if r.URL.Query().Has("list") {
			if page.SelectedDialog != nil {
				w.Header().Set("X-Dialog-Mode", page.SelectedDialog.Mode.State())
			}
			renderPanel(w, "dialog-list", http.StatusOK, page)
			return
		}
		if key.ConversationID != "" {
			if page.SelectedDialog == nil {
				http.NotFound(w, r)
				return
			}
			var err error
			page.Messages, err = loadDialogMessages(r.Context(), db, current.ID, key, 0, 0)
			if err != nil {
				panelError(w, "Чат недоступен", http.StatusServiceUnavailable, err)
				return
			}
			labelDialogSenders(page.Messages, current.Name)
			linkChatFiles(page.Messages, credentials, current.ID, key)
			if user.Role == "admin" && page.SelectedDialog.Mode.Hints() {
				page.DialogReplay, err = botDebugEnabled(r.Context(), db, current.ID)
				if err != nil {
					panelError(w, "Настройки Debug недоступны", http.StatusServiceUnavailable, err)
					return
				}
			}
		}
		renderPanel(w, "panel.html", http.StatusOK, page)
	}
}

// Only populated while reading visits for this request. A cached profile
// must never be presented as a fresh phone search.
type visitLookupKey struct{}

// Scope exact matches to a single card request, including negative results.
type cardClientsKey struct{}
type cardClientKey struct {
	branch, company int64
	phone           string
}

type cardAppointment struct {
	Start                    time.Time
	Services, Master, Branch string
}

func currentAppointments(ctx context.Context, reader upcomingReader, branches []BookingBranch, phone string, now time.Time) ([]cardAppointment, error) {
	var result []cardAppointment
	for _, branch := range branches {
		zone, err := bookingLocation(branch, now.Location())
		if err != nil {
			return nil, err
		}
		rows, err := reader.GetAllUpcomingAppointments(ctx, BookingClientQuery{
			BranchID: branch.ID, Phone: phone, DateFrom: now.In(zone).Format(time.DateOnly),
		})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.BranchID != branch.ID || row.Attendance < 0 || !row.StartAt.After(now) {
				continue
			}
			var titles []string
			for _, service := range row.Services {
				if title := strings.TrimSpace(service.Name); title != "" {
					titles = append(titles, title)
				}
			}
			name := strings.TrimSpace(branch.Name)
			if name == "" {
				name = branch.Address
			}
			result = append(result, cardAppointment{
				Start: row.StartAt.In(zone), Services: strings.Join(titles, ", "),
				Master: strings.TrimSpace(row.MasterName), Branch: name,
			})
		}
	}
	slices.SortStableFunc(result, func(a, b cardAppointment) int { return a.Start.Compare(b.Start) })
	return result, nil
}

type visitLookup struct {
	checked int
	matches map[int64]BookingClient
}

// Only agree on a display name after all branches have been checked.
func chatClientName(branches []BookingBranch, phone string, clients map[cardClientKey][]BookingClient) string {
	name := ""
	for _, branch := range branches {
		matches, checked := clients[cardClientKey{branch.ID, branch.CompanyID, phone}]
		if !checked || len(matches) > 1 {
			return ""
		}
		if len(matches) == 0 {
			continue
		}
		candidate := strings.Join(strings.Fields(strings.ReplaceAll(matches[0].Name, "\x00", "")), " ")
		if matches[0].ID <= 0 || !strings.ContainsFunc(candidate, unicode.IsLetter) ||
			(name != "" && !strings.EqualFold(name, candidate)) {
			return ""
		}
		if name == "" {
			name = candidate
		}
	}
	return name
}

// An empty name supersedes an earlier match without allowing a slower read to restore it.
func rememberChatName(ctx context.Context, db *sql.DB, tenantID int64, key dialogKey, phone, owner, name string, started time.Time) (bool, error) {
	if key.Provider != "umnico" || owner == "" {
		return false, nil
	}
	result, err := db.ExecContext(ctx, `INSERT INTO chat_client_names AS n (tenant_id,account_id,customer_id,phone,name,checked_at)
		SELECT $1::bigint,$2::text,$5::text,$4::text,$6::text,$7::timestamptz WHERE $5::text = (`+profileOwnerSQL+`)
		ON CONFLICT (tenant_id,account_id,customer_id) DO UPDATE
		SET phone=excluded.phone, name=excluded.name, checked_at=excluded.checked_at
		WHERE n.checked_at <= excluded.checked_at`, tenantID, key.AccountID, key.ConversationID, phone, owner, name, started)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

type visitCard struct {
	ChatName                             string
	NameChecked                          bool
	Status, Label, Message, Phone, Source string
	Client                               BookingClient
	Upcoming                             []cardAppointment
	UpcomingFailed                       bool
	clientProfile
}

func serveVisitCard(w http.ResponseWriter, r *http.Request, db *sql.DB, s credentialStore, tenantID int64, key dialogKey) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(activeSpecBundle.profile.TimeoutSeconds)*time.Second)
	defer cancel()
	trace := botID()
	ctx = withDialogIdentity(ctx, db, s, tenantID, key, trace, "", false)
	phone, source := resolveBotPhone(ctx, false)
	card := visitCard{Status: "unknown", Label: "Не проверен"}
	if source == "conflict" {
		card.Status, card.Label = "warning", "Номера расходятся"
		card.Message = "Номер Umnico отличается от подтверждённого. Уточните контакт."
		renderChecked(w, "visit-card", card)
		return
	}
	if phone == "" {
		card.Message = "Не удалось подтвердить номер телефона в Umnico."
		renderChecked(w, "visit-card", card)
		return
	}
	card.Phone, card.Source = "+"+phone, "Umnico"
	if source == "confirmed" {
		card.Source = "Подтверждённый контакт"
	}
	now := time.Now().In(organizationLocation(ctx))
	var owner string
	saveName := func(name string) {
		card.saveChatName(ctx, db, tenantID, key, phone, owner, name, now, trace)
	}
	fail := func(err error) {
		var problem *BookingError
		if errors.As(err, &problem) && problem.Code == BookingAmbiguous {
			writeTraceAlert(db, tenantID, "YCLIENTS", "Проверка клиента · неоднозначная связь (ambiguous)", caller(0), trace)
			saveName("")
			card.Status, card.Label = "warning", "Нужно уточнение"
			card.Client = BookingClient{}
			card.Message = "Не удалось однозначно связать чат с карточкой клиента."
			renderChecked(w, "visit-card", card)
			return
		}
		panelError(w, "Не удалось загрузить историю визитов", http.StatusServiceUnavailable, err)
	}
	booking := s.booking(tenantID)
	branches, err := booking.GetBranches(ctx)
	if err != nil {
		fail(err)
		return
	}
	if len(branches) == 0 {
		card.Message = "Нет подключённых филиалов."
		renderChecked(w, "visit-card", card)
		return
	}
	if err := db.QueryRowContext(ctx, profileOwnerSQL, tenantID, key.AccountID, key.ConversationID, phone).Scan(&owner); err != nil && !errors.Is(err, sql.ErrNoRows) {
		fail(err)
		return
	}
	clients := make(map[cardClientKey][]BookingClient)
	lookup := &visitLookup{matches: make(map[int64]BookingClient)}
	ctx = context.WithValue(ctx, visitLookupKey{}, lookup)
	ctx = context.WithValue(ctx, cardClientsKey{}, clients)
	visits, mode, err := s.clientVisits(ctx, tenantID, booking, branches, phone, now)
	if err != nil {
		fail(err)
		return
	}
	card.identify(mode, len(branches), lookup)
	if card.Message == "" {
		reader, ok := booking.(upcomingReader)
		if !ok {
			fail(bookingError(BookingNotConfigured))
			return
		}
		card.Upcoming, err = currentAppointments(ctx, reader, branches, phone, now)
		if err != nil {
			var problem *BookingError
			if errors.As(err, &problem) && problem.Code == BookingAmbiguous {
				fail(err)
				return
			}
			card.upcomingFailure(db, tenantID, trace, err)
		}
		card.clientProfile = makeVisitCard(buildClientProfile(visits, now), branches).clientProfile
	}
	if owner != "" && (!card.UpcomingFailed || mode != "cache") {
		name := ""
		if card.Message == "" {
			name = chatClientName(branches, phone, clients)
		}
		saveName(name)
	}
	renderChecked(w, "visit-card", card)
}

func (card *visitCard) saveChatName(ctx context.Context, db *sql.DB, tenantID int64, key dialogKey, phone, owner, name string, now time.Time, trace string) {
	saved, err := rememberChatName(ctx, db, tenantID, key, phone, owner, name, now)
	if err != nil {
		writeTraceAlert(db, tenantID, "YCLIENTS", "Сохранение имени для чатов · "+safeCause(err), caller(0), trace)
	} else if saved {
		card.ChatName, card.NameChecked = name, true
	}
}

func (card *visitCard) upcomingFailure(db *sql.DB, tenantID int64, trace string, err error) {
	card.UpcomingFailed = true
	reason := safeCause(err)
	var problem *BookingError
	if errors.As(err, &problem) {
		reason = string(problem.Code)
	}
	writeTraceAlert(db, tenantID, "YCLIENTS", "Чтение текущих записей · "+reason, caller(0), trace)
}

func (card *visitCard) identify(mode string, branches int, lookup *visitLookup) {
	switch {
	case mode == "cache":
		card.Status, card.Label = "saved", "Сохранённая связь"
	case branches == 0 || lookup.checked < branches:
		card.Status, card.Label = "warning", "Не проверен"
		card.Message = "Уточните телефон и контакт Umnico."
	case len(lookup.matches) == 0:
		card.Status, card.Label = "unknown", "Клиент не найден"
		card.Message = "В подключённых филиалах нет совпадений по номеру."
	case mode == "":
		card.Status, card.Label = "warning", "Нужно уточнение"
		card.Message = "Не удалось подтвердить связь с клиентом."
	case len(lookup.matches) > 1:
		card.Status, card.Label = "saved", "Карточки в нескольких филиалах"
	default:
		card.Status, card.Label = "found", "Клиент найден"
		for _, match := range lookup.matches {
			card.Client = match
		}
	}
}

func makeVisitCard(p clientProfile, branches []BookingBranch) visitCard {
	names := map[int64]string{}
	for _, b := range branches {
		names[b.ID] = shortBranchName(b.Name)
	}
	for i, b := range p.Branches {
		p.Branches[i].Name = names[b.BranchID]
	}
	for _, group := range [][]profileStat{p.Services, p.Combinations, p.Masters} {
		for i, stat := range group {
			if name := names[stat.BranchID]; name != "" {
				group[i].Name += " · " + name
			}
		}
	}
	for i, d := range []string{"Воскресенье","Понедельник","Вторник","Среда","Четверг","Пятница","Суббота"} {
		for j, day := range p.Days {
			if day.Name == time.Weekday(i).String() {
				p.Days[j].Name = d
			}
		}
	}
	for i, level := range p.Levels {
		if label := (map[string]string{"standard":"Мастер","top":"Топ-мастер","expert":"Мастер-эксперт"})[level.Name]; label != "" {
			p.Levels[i].Name = label
		}
	}
	return visitCard{clientProfile:p}
}

func populateDialogList(w http.ResponseWriter, r *http.Request, db *sql.DB, current tenant, key dialogKey, page *panelPage) bool {
	var through int64
	limit := dialogPageSize
	if q := r.URL.Query(); q.Has("list") && q.Get("through") != "" {
		var err error
		through, err = strconv.ParseInt(q.Get("through"), 10, 64)
		if err != nil || through <= 0 {
			panelError(w, "invalid dialog cursor", http.StatusBadRequest)
			return false
		}
		if !q.Has("older") {
			limit = 0
		}
	}
	query, err := url.PathUnescape(r.Header.Get("X-Dialog-Search"))
	if err != nil || len(query) > 1024 || strings.ContainsRune(query, 0) {
		panelError(w, "Некорректный поисковый запрос", http.StatusBadRequest)
		return false
	}
	page.Queue.Filter = r.URL.Query().Get("queue")
	switch page.Queue.Filter {
	case "", "unread", "waiting", "bot":
	default:
		panelError(w, "Неизвестный фильтр чатов", http.StatusBadRequest)
		return false
	}
	dialogs, selected, cursor, more, err := queuedDialogs(r.Context(), db, current.ID, key, through, limit, strings.TrimSpace(query), &page.Queue)
	if err != nil {
		panelError(w, "Чаты недоступны", http.StatusServiceUnavailable, err)
		return false
	}
	page.Dialogs, page.SelectedDialog, page.DialogThrough, page.MoreDialogs = dialogs, selected, cursor, more
	return true
}

func loadDialogs(ctx context.Context, db *sql.DB, tenantID int64, selected dialogKey, through int64, limit int) ([]dialogSummary, *dialogSummary, int64, bool, error) {
	return searchDialogs(ctx, db, tenantID, selected, through, limit, "")
}

func searchDialogs(ctx context.Context, db *sql.DB, tenantID int64, selected dialogKey, through int64, limit int, query string) ([]dialogSummary, *dialogSummary, int64, bool, error) {
	return queuedDialogs(ctx, db, tenantID, selected, through, limit, query, &chatQueue{})
}

func queuedDialogs(ctx context.Context, db *sql.DB, tenantID int64, selected dialogKey, through int64, limit int, query string, queue *chatQueue) ([]dialogSummary, *dialogSummary, int64, bool, error) {
	digits := strings.NewReplacer("+", "", " ", "", "(", "", ")", "", "-", "").Replace(query)
	if strings.Trim(digits, "0123456789") != "" {
		digits = ""
	} else if normalized := bookingPhone(digits); normalized != "" {
		digits = normalized
	}
	rows, err := db.QueryContext(ctx, `
		WITH heads AS (
			SELECT DISTINCT ON (provider, account_id, conversation_id)
				provider, account_id, conversation_id, outgoing, body, has_attachments, sent_at, id
			FROM messages WHERE tenant_id = $1
			ORDER BY provider, account_id, conversation_id, sent_at DESC, id DESC
		), latest AS (
			SELECT h.*, COALESCE(n.name, '') AS client_name,
				job.status,coalesce(nullif(p.handoff_trace,''),p.draft_token,'') AS token,
				NOT h.outgoing AND h.sent_at >= t.queue_started_at AND p.read_message_id IS DISTINCT FROM h.id AND job.status <> 'silent' AS unread,
				job.status IN ('handoff','taken') OR NOT h.outgoing AND (h.sent_at >= t.queue_started_at OR job.status<>'') AND p.resolved_message_id IS DISTINCT FROM h.id AND job.status NOT IN ('queued','running','silent') AS waiting,
				job.status IN ('queued','running','silent') AS bot,
				job.status IN ('handoff','taken') OR NOT h.outgoing AND btrim(h.body)<>'' AND p.resolved_message_id IS DISTINCT FROM h.id AND t.dialog_bot_enabled AND (coalesce(p.hints_override,t.dialog_hints) OR job.status='handoff') AS can_draft,
				(strpos(lower(n.name),lower($8))>0 OR $8::text='' OR strpos(lower(p.display_name),lower($8))>0
				OR ($9::text<>'' AND strpos(COALESCE(NULLIF(p.phone,''),p.manual_phone),$9)>0)
				OR EXISTS (SELECT 1 FROM messages m WHERE m.tenant_id=$1 AND m.provider=h.provider
					AND m.account_id=h.account_id AND m.conversation_id=h.conversation_id
					AND (strpos(lower(m.body),lower($8))>0 OR (NOT m.outgoing AND strpos(lower(m.sender),lower($8))>0)))) IS TRUE AS found
			FROM heads h JOIN tenants t ON t.id=$1
			LEFT JOIN dialog_profiles p ON p.tenant_id=$1 AND p.provider=h.provider AND p.account_id=h.account_id AND p.conversation_id=h.conversation_id
			CROSS JOIN LATERAL (SELECT CASE WHEN p.handoff_taken THEN 'taken' WHEN p.handoff_trace<>'' THEN 'handoff' WHEN p.draft_message=h.id AND t.dialog_bot_enabled THEN p.draft_status ELSE '' END AS status) job
			LEFT JOIN chat_client_names n ON p.provider='umnico' AND n.tenant_id=p.tenant_id AND n.account_id=p.account_id
				AND n.customer_id=p.umnico_customer_id AND n.phone=p.umnico_phone AND n.phone=p.phone
		), filtered AS (
			SELECT latest.*, found AND ($10='' OR ($10='unread' AND unread) OR ($10='waiting' AND waiting) OR ($10='bot' AND bot)) AS matches
			FROM latest
		), ranked AS (
			SELECT filtered.*, row_number() OVER (ORDER BY matches DESC, sent_at DESC, id DESC) AS position,
				count(*) FILTER (WHERE found) OVER () AS total,
				count(*) FILTER (WHERE found AND unread) OVER () AS unread_count,
				count(*) FILTER (WHERE found AND waiting) OVER () AS waiting_count,
				count(*) FILTER (WHERE found AND bot) OVER () AS bot_count
			FROM filtered
		), page AS (
			SELECT greatest($7::bigint, count(*) + $3::bigint, (
				SELECT position + $7::bigint - 1 FROM ranked
				WHERE matches AND provider=$4 AND account_id=$5 AND conversation_id=$6
			)) AS size FROM ranked
			WHERE matches AND (sent_at, id) >= (SELECT sent_at, id FROM messages WHERE tenant_id = $1 AND id = $2)
		)
		SELECT d.provider, d.account_id, d.conversation_id, COALESCE((SELECT sender FROM messages m WHERE m.tenant_id = $1 AND m.provider=d.provider AND m.account_id=d.account_id AND m.conversation_id=d.conversation_id AND NOT m.outgoing ORDER BY sent_at DESC,id DESC LIMIT 1), ''), CASE WHEN d.outgoing THEN 'Ответ · ' || d.body ELSE d.body END, d.has_attachments,
			d.sent_at, COALESCE(p.display_name, ''), COALESCE(p.avatar_url, ''), COALESCE(p.source_type, ''), d.id, d.position, page.size, d.client_name,
			COALESCE(NULLIF(p.phone,''),p.manual_phone,''), COALESCE(p.phone='' AND p.manual_phone<>'',false), t.dialog_bot_enabled,t.dialog_hints,p.hints_override,
			d.unread, d.waiting, d.matches, d.total, d.unread_count, d.waiting_count,d.bot_count,d.status,d.token,d.can_draft
		FROM ranked d JOIN tenants t ON t.id=$1
		LEFT JOIN dialog_profiles p ON p.tenant_id = $1 AND p.provider = d.provider
			AND p.account_id = d.account_id AND p.conversation_id = d.conversation_id
		CROSS JOIN page
		-- Always return counts and the open chat even when the filter becomes empty.
		WHERE (d.matches AND d.position <= page.size + 1) OR d.position=1
			OR (d.provider=$4 AND d.account_id=$5 AND d.conversation_id=$6)
		ORDER BY d.position
	`, tenantID, through, limit, selected.Provider, selected.AccountID, selected.ConversationID, dialogPageSize, query, digits, queue.Filter)
	if err != nil {
		return nil, nil, 0, false, err
	}
	defer rows.Close()

	now := time.Now().In(viewerZone(ctx))
	var dialogs []dialogSummary
	var active *dialogSummary
	var cursor int64
	var more bool
	for rows.Next() {
		var dialog dialogSummary
		var when time.Time
		var sender, source, clientName string
		var id, position, pageSize int64
		var matches bool
		if err := rows.Scan(&dialog.Provider, &dialog.AccountID, &dialog.ConversationID, &sender, &dialog.Text,
			&dialog.HasAttachments, &when, &dialog.Name, &dialog.Avatar, &source, &id, &position, &pageSize, &clientName, &dialog.Phone, &dialog.ManualPhone, &dialog.Mode.Enabled, &dialog.Mode.DefaultHints, &dialog.Mode.Override,
			&dialog.Unread, &dialog.Waiting, &matches, &queue.Total, &queue.Unread, &queue.Waiting,&queue.Bot,&dialog.DraftStatus,&dialog.DraftToken,&dialog.CanDraft); err != nil {
			return nil, nil, 0, false, err
		}
		if dialog.Name == "" {
			dialog.Name = sender
		}
		if dialog.Name == "" {
			dialog.Name = "Клиент"
		}
		dialog.Original = dialog.Name
		if clientName != "" {
			dialog.Name = clientName
		}
		if dialog.ManualPhone {
			dialog.Phone = "+" + dialog.Phone
		} else if phone := bookingPhone(dialog.Phone); phone != "" {
			dialog.Phone = "+" + phone
		} else {
			dialog.Phone = ""
		}
		dialog.Initials = dialogInitials(dialog.Name)
		dialog.Source = channelBadge(source)
		dialog.Avatar = safeAvatarURL(dialog.Avatar)
		dialog.Timestamp = when.UTC().Format(time.RFC3339)
		dialog.Date, dialog.TimeHint = chatListTime(when, now)
		dialog.HeadID = id
		dialog.Selected = dialog.dialogKey == selected
		if dialog.Selected {
			active = &dialog
		}
		if !matches {
			continue
		}
		if position <= pageSize {
			dialogs = append(dialogs, dialog)
			cursor = id
		} else {
			more = true
		}
	}
	return dialogs, active, cursor, more, rows.Err()
}

func chatListTime(at, now time.Time) (string, string) {
	local := at.In(now.Location())
	hint := local.Format("02.01.2006 15:04")
	switch local.Format(time.DateOnly) {
	case now.Format(time.DateOnly):
		return local.Format("15:04"), hint
	case now.AddDate(0, 0, -1).Format(time.DateOnly):
		return "Вчера", hint
	default:
		return local.Format("02.01 · 15:04"), hint
	}
}

func loadDialogMessages(ctx context.Context, db *sql.DB, tenantID int64, key dialogKey, before, after int64) ([]dialogMessage, error) {
	return queryDialogMessages(ctx, db, tenantID, key, before, after, 0)
}

func queryDialogMessages(ctx context.Context, db *sql.DB, tenantID int64, key dialogKey, before, after, through int64) ([]dialogMessage, error) {
	rows, err := db.QueryContext(ctx, `
		SELECT body, has_attachments, sent_at, outgoing, COALESCE(message_id, webhook_id), channel_id, id::text, sender, CASE WHEN $7=0 THEN files END
		FROM messages
		WHERE tenant_id = $1 AND provider = $2 AND account_id = $3 AND conversation_id = $4
		AND ($5::bigint = 0 OR (sent_at,id) < (SELECT sent_at,id FROM messages WHERE id=$5 AND tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4))
		AND ($6::bigint = 0 OR id > $6)
		AND ($7::bigint = 0 OR (sent_at,id) <= (SELECT sent_at,id FROM messages WHERE id=$7 AND tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4 AND NOT outgoing))
		ORDER BY CASE WHEN $6 > 0 THEN id END, sent_at DESC, id DESC
		LIMIT (CASE WHEN $7 = 0 THEN 20 END)
	`, tenantID, key.Provider, key.AccountID, key.ConversationID, before, after, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var messages []dialogMessage
	for rows.Next() {
		var message dialogMessage
		var files []byte
		var when time.Time
		if err := rows.Scan(&message.Text, &message.HasAttachments, &when, &message.Outgoing, &message.ID, &message.Channel, &message.Local, &message.Sender, &files); err != nil {
			return nil, err
		}
		if len(files) > 0 {
			if err := json.Unmarshal(files, &message.files); err != nil {
				return nil, err
			}
		}
		message.Timestamp = when.UTC().Format(time.RFC3339Nano)
		local := when.In(viewerZone(ctx))
		message.TimeHint = timeHint(ctx, when)
		message.Time = local.Format("15:04")
		message.Day = local.Format("02.01.2006")
		message.LocalDay = message.Day
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if after == 0 {
		slices.Reverse(messages)
	}
	lastDay := ""
	for i := range messages {
		day := messages[i].Day
		if day == lastDay {
			messages[i].Day = ""
		}
		lastDay = day
	}
	return messages, nil
}

func dialogInitials(name string) string {
	var initials []rune
	for _, word := range strings.Fields(name) {
		initials = append(initials, []rune(word)[0])
		if len(initials) == 2 {
			break
		}
	}
	return strings.ToUpper(string(initials))
}

// The provider cursor is independent for every source of a lead.
type historyPage struct {
	Messages []dialogMessage
	Sources  []string
	Next     string
}

func labelDialogSenders(messages []dialogMessage, studioName string) {
	for index := range messages {
		if messages[index].Outgoing {
			messages[index].Sender = studioName
		}
	}
}

func serveHistory(w http.ResponseWriter, r *http.Request, db *sql.DB, credentials credentialStore, current tenant, key dialogKey) {
	q := r.URL.Query()
	var page historyPage
	var err error
	if q.Get("history") == "local" {
		var before, after int64
		if raw := q.Get("before"); raw != "" {
			before, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || before <= 0 {
				panelError(w, "invalid cursor", 400)
				return
			}
		}
		if raw := q.Get("after"); raw != "" {
			after, err = strconv.ParseInt(raw, 10, 64)
			if err != nil || after <= 0 || before != 0 {
				panelError(w, "invalid cursor", http.StatusBadRequest)
				return
			}
		}
		page.Messages, err = loadDialogMessages(r.Context(), db, current.ID, key, before, after)
		if len(page.Messages) == 20 {
			page.Next = page.Messages[0].Local
			if after > 0 {
				page.Next = page.Messages[len(page.Messages)-1].Local
			}
		}
	} else {
		page, err = readProviderHistory(r.Context(), credentials, current.ID, key, q.Get("source"), q.Get("cursor"))
	}
	if err != nil {
		panelError(w, "История переписки недоступна", http.StatusBadGateway, err)
		if out, ok := w.(*statusWriter); ok {
			stage := "Umnico · загрузка страницы"
			if q.Get("history") == "local" {
				stage = "Локальная история"
			} else if q.Get("source") == "" {
				stage = "Umnico · список источников"
			}
			out.location += " · " + stage
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "private, no-store")
	labelDialogSenders(page.Messages, current.Name)
	linkChatFiles(page.Messages, credentials, current.ID, key)
	if err := json.NewEncoder(w).Encode(page); err != nil {
		recordAlert(db, current.ID, "Чаты", "Передача истории · "+safeCause(err))
	}
}

// A source returned by discovery is scoped to the verified account, dialog and current credential.
func historySourceProof(key []byte, tenantID int64, dialog dialogKey, token, source string) string {
	digest := sha256.Sum256([]byte(token))
	scope := fmt.Sprintf("%s/%s/%x/%s", dialog.AccountID, dialog.ConversationID, digest, source)
	return webhookToken(key, tenantID, "umnico-history", scope)
}

func readProviderHistory(ctx context.Context, credentials credentialStore, tenantID int64, key dialogKey, source, cursor string) (historyPage, error) {
	var page historyPage
	invalid := fmt.Errorf("invalid history source or cursor")
	if key.Provider != "umnico" {
		return page, invalid
	}
	if _, err := strconv.ParseUint(key.ConversationID, 10, 64); err != nil {
		return page, invalid
	}
	token, err := credentials.load(ctx, tenantID, umnicoToken)
	if err != nil {
		return page, err
	}
	api := umnicoMessaging{client: providerHTTPClient(), baseURL: umnicoBaseURL, token: token}
	return api.readHistory(ctx, credentials.webhookKey, tenantID, key, source, cursor)
}

func (api umnicoMessaging) readHistory(ctx context.Context, signingKey []byte, tenantID int64, key dialogKey, source, cursor string) (historyPage, error) {
	var page historyPage
	invalid := fmt.Errorf("invalid history source or cursor")
	path := "/messaging/" + key.ConversationID
	if source == "" {
		var identity struct{ Account struct{ ID json.Number } }
		if err := api.requestWithResponse(ctx, http.MethodGet, "/account/me", nil, &identity); err != nil {
			return page, err
		}
		if identity.Account.ID.String() != key.AccountID {
			return page, invalid
		}
		var sources []struct{ RealID json.Number }
		if err := api.requestWithResponse(ctx, http.MethodGet, path+"/sources", nil, &sources); err != nil {
			return page, err
		}
		for _, item := range sources {
			if id, err := item.RealID.Int64(); err == nil && id > 0 {
				sourceID := strconv.FormatInt(id, 10)
				proof := historySourceProof(signingKey, tenantID, key, api.token, sourceID)
				page.Sources = append(page.Sources, sourceID+"."+proof)
			}
		}
		return page, nil
	}
	sourceID, proof, found := strings.Cut(source, ".")
	id, idErr := strconv.ParseUint(sourceID, 10, 64)
	if !found || idErr != nil || id == 0 ||
		!hmac.Equal([]byte(proof), []byte(historySourceProof(signingKey, tenantID, key, api.token, sourceID))) {
		return page, invalid
	}
	body := []byte("{}")
	if cursor != "" {
		n, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil {
			return page, invalid
		}
		body, _ = json.Marshal(map[string]int64{"cursor": n})
	}
	var result struct {
		Cursor   json.Number
		Messages []umnicoPayload
	}
	// Umnico uses POST for this read-only history query.
	if err := api.requestWithResponse(ctx, http.MethodPost, path+"/history/"+sourceID, body, &result); err != nil {
		return page, err
	}
	for _, msg := range result.Messages {
		when := umnicoMessageTime(msg.DateTime)
		id := umnicoID(msg.ID)
		if msg.Incoming == nil || when.IsZero() || id == "" {
			continue
		}
		local := when.In(viewerZone(ctx))
		page.Messages = append(page.Messages, dialogMessage{
			ID: id, Channel: msg.channelID(), Outgoing: !*msg.Incoming, Sender: msg.Sender.Login,
			files: chatFiles(msg.Message.Attachments),
			Text: msg.Message.Text, HasAttachments: len(msg.Message.Attachments) > 0,
			Timestamp: when.UTC().Format(time.RFC3339Nano), Time: local.Format("15:04"), TimeHint: timeHint(ctx, when), LocalDay: local.Format("02.01.2006"),
		})
	}
	if len(result.Messages) > 0 && result.Cursor.String() != cursor && result.Cursor.String() != "0" {
		page.Next = result.Cursor.String()
	}
	return page, nil
}

type dialogPreviewContextKey struct{}

type dialogPreviewLine struct {
	Role string
	Text string
}

func canPreviewDialog(messages []dialogMessage) bool {
	if len(messages) == 0 {
		return false
	}
	last := messages[len(messages)-1]
	return !last.Outgoing && strings.TrimSpace(last.Text) != ""
}

func showDialogPreview(w http.ResponseWriter, r *http.Request, db *sql.DB, credentials credentialStore, current tenant, user account, key dialogKey) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var through int64
	if q := r.URL.Query(); q.Has("through") {
		if user.Role != "admin" {
			http.NotFound(w, r)
			return
		}
		enabled, err := botDebugEnabled(r.Context(), db, current.ID)
		if err != nil {
			panelError(w, "Настройки Debug недоступны", http.StatusServiceUnavailable, err)
			return
		}
		if !enabled {
			http.NotFound(w, r)
			return
		}
		through, err = strconv.ParseInt(q.Get("through"), 10, 64)
		if err != nil || through <= 0 {
			panelError(w, "Некорректное сообщение", http.StatusBadRequest)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Hour)
	defer cancel()
	trace := botID()
	if out, ok := w.(*statusWriter); ok {
		trace = out.trace
	}
	reported := false
	page := dialogPreviewPage{Through: through}
	defer func() {
		if r.Context().Err() != nil {
			return
		}
		if page.Error != "" && !reported {
			writeTraceAlert(db, current.ID, "Предпросмотр", page.Error, caller(0), trace)
		}
		renderChecked(w, "dialog-preview", page)
	}()
	processPreview(ctx,db,credentials,current,user,key,trace,&page,&reported)
}

func processPreview(ctx context.Context, db *sql.DB, credentials credentialStore, current tenant,user account,key dialogKey,trace string,page *dialogPreviewPage,reported *bool) {
	through:=page.Through
	// Verify ownership before using this tenant's provider credential.
	messages, err := queryDialogMessages(ctx, db, current.ID, key, 0, 0, through)
	if err != nil {
		page.Error = "История чата недоступна."
		return
	}
	if len(messages) == 0 {
		page.Error = "Выбранное сообщение недоступно."
		return
	}
	ctx = context.WithValue(ctx, bookingTraceKey{}, trace)
	var report dialogContextReport
	refresh := func() ([]dialogMessage, error) {
		if key.Provider == "umnico" {
			stats, syncErr := syncDialogHistory(ctx, db, credentials, current.ID, key)
			report.sync(stats, syncErr == nil)
		}
		return previewPrefix(ctx, db, current.ID, key, through)
	}
	for attempt := 1; attempt <= activeSpecBundle.modelLimits.HistoryRefreshAttempts; attempt++ {
		report.Attempts = attempt
		messages, err = refresh()
		if err != nil {
			page.Error = "История чата недоступна."
			return
		}
		if job,ok:=ctx.Value(draftJobKey{}).(*draftJob);ok && (ctx.Err()!=nil || !canPreviewDialog(messages) || messages[len(messages)-1].Local!=strconv.FormatInt(job.Message,10)) {
			return
		}
		if !generateDialogPreview(ctx, db, credentials, current, user, key, trace, messages, page, reported, &report, refresh) {
			return
		}
	}
	// A busy conversation is not a provider failure.
	*reported = true
	page.Error = "Переписка продолжает меняться. Обновите ответ после следующего сообщения."
}

func draftConversationID(key dialogKey) string {
	encodedKey, _ := json.Marshal(key)
	digest := sha256.Sum256(append([]byte("dialog-preview:"), encodedKey...))
	return fmt.Sprintf("%x", digest[:16])
}

type dialogPreviewPage struct {
	Error   string
	Turn    botTurn
	Debug   bool
	Through int64
}

// Return true only if the generated draft is stale and must be regenerated.
func generateDialogPreview(ctx context.Context, db *sql.DB, credentials credentialStore, current tenant, user account, key dialogKey, trace string, messages []dialogMessage, page *dialogPreviewPage, reported *bool, report *dialogContextReport, refresh func() ([]dialogMessage, error)) (retry bool) {
	through := page.Through
	if !canPreviewDialog(messages) {
		if through != 0 {
			page.Error = "Выбранное сообщение недоступно."
		}
		return
	}
	last := messages[len(messages)-1]
	model, err := credentials.botModel(ctx, current.ID)
	if err != nil {
		page.Error = "Проверьте настройки языковой модели."
		return
	}
	page.Debug, err = botDebugEnabled(ctx, db, current.ID)
	if err != nil {
		page.Error = "Настройки Debug недоступны."
		return
	}
	id := draftConversationID(key)
	var version int64
	var stored []byte
	if through == 0 {
		err = db.QueryRowContext(ctx, `
		SELECT version, state FROM pilot_conversations WHERE tenant_id=$1 AND login=$2 AND id=$3
	`, current.ID, user.Login, id).Scan(&version, &stored)
		if err != nil && err != sql.ErrNoRows {
			page.Error = "История примеров недоступна."
			return
		}
	}

	var state botState
	var history []dialogPreviewLine
	if through == 0 {
		state, history = previewBookingContext(stored, version, messages)
		if state.PreviewReplyHash == "" {
			recovered, lookupErr := recoverSentState(ctx, db, current.ID, user.Login, id, version, messages)
			if lookupErr != nil {
				page.Error = "Не удалось проверить отправленное предложение."
				return
			}
			if recovered != nil {
				stored = recovered
				state, history = previewBookingContext(stored, version, messages)
			}
		}
	} else {
		history = dialogReplayHistory(messages[max(0, len(messages)-1-activeSpecBundle.modelLimits.RecentMessages):len(messages)-1])
	}
	ctx = context.WithValue(ctx, dialogPreviewContextKey{}, history)
	ctx = collectClientBatch(messages).context(ctx)
	ctx = withDialogIdentity(ctx, db, credentials, current.ID, key, trace, last.Text, through != 0)
	ctx = withConfirmationHistory(ctx, credentials, current.ID, key)
	ctx = withConversationMemory(ctx, memoryRequest{db: db, tenant: current.ID, key: key, last: last.Local, clientName: last.Sender, replay: through != 0})
	ctx = context.WithValue(ctx, bookingTraceKey{}, trace)
	if previous, phone := previewCancellationContinuation(stored, messages); previous.Step == "cancel_choice" {
		state = previous
		ctx = context.WithValue(ctx, botCancelPhoneContextKey{}, phone)
	}
	ctx, judge := startJudge(ctx, model, state)
	started := time.Now().In(organizationLocation(ctx))
	reference := started
	if through != 0 {
		at, err := time.Parse(time.RFC3339Nano, last.Timestamp)
		if err != nil {
			page.Error = "Не удалось определить время исходного сообщения."
			return
		}
		reference = at.In(started.Location())
	}
	page.Turn = botRun(ctx, credentials.booking(current.ID), model, state, last.Text, trace, reference, page.Debug && user.Role == "admin")
	if through != 0 {
		page.Turn.ReferenceAt = reference
		page.Turn.CreatedAt = started
	}
	if page.Turn.State.Intent == "intent_booking_create" && page.Turn.State.Handoff == nil && !page.Turn.DraftFailed && !page.Turn.NoReply() {
		if state.Intent == "intent_booking_create" {
			base := state
			base.PreviewBase = nil
			page.Turn.State.PreviewBase = &base
		}
		page.Turn.State.PreviewSource = last.Local
		page.Turn.State.PreviewReplyHash = ""
		if page.Turn.Reply != "" && (page.Turn.State.OfferID == trace || page.Turn.State.ProfileSuggestion != nil) {
			page.Turn.State.PreviewReplyHash = previewReplyHash(page.Turn.Reply)
		}
	}
	if page.Turn.State.Step == "cancel_choice" && page.Turn.Reply != "" {
		page.Turn.State.CancelQuestionSource = last.Local
		page.Turn.State.CancelQuestionHash = previewReplyHash(page.Turn.Reply)
	}
	judge.finish(&page.Turn)
	source := "dialog_preview"
	if through != 0 {
		source = "dialog_replay"
	}
	if ctx.Err() == nil {
		latest, readErr := refresh()
		if readErr != nil || !samePreviewPrefix(messages, latest) {
			logUnsavedEvents(db, current.ID, page.Turn)
			page.Turn = botTurn{}
			if readErr != nil {
				page.Error = "Не удалось проверить актуальность переписки."
				return false
			}
			return true
		}
	}
	if key.Provider == "umnico" {
		if page.Turn.HistoryContext == nil {
			page.Turn.HistoryContext = &dialogContextReport{}
		}
		h := page.Turn.HistoryContext
		h.Total, h.Attempts = len(messages), report.Attempts
		h.Complete, h.SyncedAt = report.Complete, report.SyncedAt
		h.Fetched, h.Added, h.Updated = report.Fetched, report.Added, report.Updated
	}
	defer storeBotDebugTrace(ctx, db, page.Debug && user.Role == "admin", current.ID, source, user.Login, id, through, page.Turn)
	if ctx.Err() != nil {
		*reported = true
		logInterruptedTurn(db, current.ID, page.Turn, ctx.Err())
		if ctx.Err() == context.DeadlineExceeded {
			page.Turn = botTurn{}
			page.Error = "Истекло время подготовки ответа. Попробуйте ещё раз."
		}
		return
	}
	if err := finishDialogPreview(ctx, db, current.ID, user.Login, id, version, through, page.Turn, page.Debug && user.Role == "admin"); err != nil {
		if errors.Is(err,errBotConflict) { *reported=true; return }
		page.Error = "Не удалось сохранить черновик · "+safeCause(err)
		return
	}
	if page.Turn.DraftFailed {
		page.Error = "Модель не сформировала подходящий черновик."
	}
	return false
}

func finishDialogPreview(ctx context.Context, db *sql.DB, tenantID int64, login, id string, version, through int64, turn botTurn, debug bool) error {
	if through != 0 {
		logUnsavedEvents(db, tenantID, turn)
	} else {
		// Once generation has finished, allow the short database transaction to finish
		// even if the browser navigates away. Never detach model or provider requests.
		saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer stop()
		if err := saveBotTurn(saveCtx, db, tenantID, login, id, "yclients", version, turn); err != nil {
			return err
		}
	}
	currentJudge(ctx).run(turn, debug)
	return nil
}

func dialogReplayHistory(messages []dialogMessage) []dialogPreviewLine {
	var history []dialogPreviewLine
	for _, message := range messages {
		if strings.TrimSpace(message.Text) == "" {
			continue
		}
		role := "client"
		if message.Outgoing {
			role = "operator"
		}
		history = append(history, dialogPreviewLine{role, message.Text})
	}
	return history
}

// Compare the same words, in the same order. Providers may reflow lines
// or change whitespace between reply blocks. Never join separate tokens.
func previewReplyHash(reply string) string {
	return legacyReplyHash(strings.Join(strings.Fields(reply), " "))
}

func legacyReplyHash(reply string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.TrimSpace(reply))))
}

func previewCancellationContinuation(stored []byte, messages []dialogMessage) (botState, string) {
	var state botState
	if len(messages) < 3 || json.Unmarshal(stored, &state) != nil || state.Intent != "intent_booking_cancel" ||
		state.Step != "cancel_choice" || state.CancelQuestionSource == "" || state.CancelQuestionHash == "" {
		return botState{}, ""
	}
	source, question, answer := messages[len(messages)-3], messages[len(messages)-2], messages[len(messages)-1]
	if source.Outgoing || !question.Outgoing || answer.Outgoing ||
		source.Local != state.CancelQuestionSource || !matchesSentOffer(question, state.CancelQuestionHash) {
		return botState{}, ""
	}
	return state, singleBotPhone(source.Text)
}

// An interrupted preview has no saved turn. Preserve diagnostics in one row,
// including any earlier provider failures, without persisting partial state.
func logInterruptedTurn(db *sql.DB, tenantID int64, turn botTurn, cause error) {
	message := "Запрос отменён до завершения. Незавершённый ответ не сохранён."
	if cause == context.DeadlineExceeded {
		message = "Истекло общее время обработки. Незавершённый ответ не сохранён."
	}
	var details []string
	for _, event := range turn.Events {
		if event.Result == "ok" || event.Component == "handoff" || event.Component == "orchestrator" {
			continue
		}
		details = append(details, fmt.Sprintf("%s · %s · %s · %d мс", event.Component, event.Result, event.Reason, event.DurationMS))
	}
	writeTraceAlert(db, tenantID, "Обработка чата", message, strings.Join(details, " / "), turn.TraceID)
}
