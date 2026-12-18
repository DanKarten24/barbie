package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const maxManualFile = 10 << 20

type manualItem struct {
	Tenant, Head, Sender                       int64
	Draft                                      string
	ID, Login, Account, Lead, Source, Customer string
	Body, Filename, MIME                       string
	Media                                      []byte
}

type manualStatus struct {
	ID, Status           string
	Remaining            int64
	Failure              string `json:",omitempty"`
	Body, Filename, MIME string `json:",omitempty"`
	Media                []byte `json:",omitempty"`
}

func (item *manualItem) parse(r *http.Request) error {
	if err := r.ParseMultipartForm(maxManualFile + 65536); err != nil {
		return err
	}
	item.Body = r.PostForm.Get("body")
	item.Draft = r.PostForm.Get("draft")
	if item.Draft != "" && !validBotID(item.Draft) {
		return errors.New("invalid draft")
	}
	if len(item.Body) > 48000 || utf8.RuneCountInString(item.Body) > 12000 || !utf8.ValidString(item.Body) || strings.ContainsRune(item.Body, 0) {
		return errors.New("invalid text")
	}
	if len(r.MultipartForm.File) == 0 && strings.TrimSpace(item.Body) != "" {
		return nil
	}
	if len(r.MultipartForm.File) != 1 || len(r.MultipartForm.File["media"]) != 1 {
		return errors.New("invalid attachment count")
	}
	f, h, err := r.FormFile("media")
	if err != nil {
		return err
	}
	defer f.Close()
	if h.Size <= 0 || h.Size > maxManualFile || len(h.Filename) > 240 || strings.ContainsAny(h.Filename, "\r\n\x00/\\") || !utf8.ValidString(h.Filename) {
		return errors.New("invalid file")
	}
	item.Media, err = io.ReadAll(io.LimitReader(f, maxManualFile+1))
	if err != nil {
		return err
	}
	item.Filename = h.Filename
	item.MIME = strings.Split(http.DetectContentType(item.Media), ";")[0]
	switch item.MIME {
	case "image/jpeg", "image/png", "image/webp", "image/gif", "application/pdf", "text/plain":
	case "application/zip":
		switch strings.ToLower(filepath.Ext(h.Filename)) {
		case ".xlsx":
			item.MIME = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
		case ".docx":
			item.MIME = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
		default:
			return errors.New("unsupported archive")
		}
	default:
		return errors.New("unsupported file")
	}
	return nil
}

func (item *manualItem) enqueue(ctx context.Context, db *sql.DB) error {
	// Recipient, channel and account are always taken from this tenant's stored chat.
	var id string
	err := db.QueryRowContext(ctx, `INSERT INTO manual_outbox(tenant_id,request_id,login,account_id,conversation_id,head_id,channel_id,customer_id,body,filename,media_type,media,sender_id,draft_token)
 SELECT p.tenant_id,$2,$3,p.account_id,p.conversation_id,m.id,m.channel_id,p.umnico_customer_id,$7,$8,$9,$10,w.sender_id,$11
 FROM dialog_profiles p JOIN messaging_webhooks w USING (tenant_id,provider,account_id)
 JOIN messages m USING (tenant_id,provider,account_id,conversation_id)
 JOIN LATERAL (SELECT id,channel_id FROM messages WHERE tenant_id=$1 AND provider='umnico' AND account_id=$4 AND conversation_id=$5 ORDER BY sent_at DESC,id DESC LIMIT 1) latest ON latest.channel_id=m.channel_id
 WHERE p.tenant_id=$1 AND p.provider='umnico' AND p.account_id=$4 AND p.conversation_id=$5 AND m.id=$6
 AND ($11='' OR latest.id<>$6 OR (p.draft_token=$11 AND p.draft_message=$6 AND p.draft_status IN ('ready','handoff')))
 AND NOT EXISTS (SELECT 1 FROM manual_outbox WHERE tenant_id=$1 AND head_id=$6 AND status IN ('accepted','unknown') AND body=$7 AND filename=$8 AND created_at>now()-interval '2 minutes')
 ON CONFLICT DO NOTHING RETURNING request_id`, item.Tenant, item.ID, item.Login, item.Account, item.Lead, item.Head, item.Body, item.Filename, item.MIME, item.Media, item.Draft).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		err = db.QueryRowContext(ctx, `SELECT request_id FROM manual_outbox WHERE tenant_id=$1 AND request_id=$2 AND login=$3 AND account_id=$4 AND conversation_id=$5 AND head_id=$6`, item.Tenant, item.ID, item.Login, item.Account, item.Lead, item.Head).Scan(&id)
	}
	return err
}

func manualOutbox(db *sql.DB) func(http.ResponseWriter, *http.Request, tenant, account) {
	return func(w http.ResponseWriter, r *http.Request, org tenant, user account) {
		w.Header().Set("Cache-Control", "no-store")
		item := manualItem{Tenant: org.ID, Login: user.Login, Account: r.PathValue("account"), Lead: r.PathValue("conversation"), ID: r.URL.Query().Get("id")}
		lead, err := strconv.ParseUint(item.Lead, 10, 64)
		if err != nil || lead == 0 || !validBotID(item.ID) || user.Login == "" {
			panelError(w, "Некорректный адрес отправки", 400)
			return
		}
		ctx := r.Context()
		if r.Method == "POST" {
			r.Body = http.MaxBytesReader(w, r.Body, maxManualFile+128*1024)
			switch r.URL.Query().Get("action") {
			case "cancel":
				_, err = db.ExecContext(ctx, `UPDATE manual_outbox SET status='cancelled' WHERE tenant_id=$1 AND request_id=$2 AND login=$3 AND account_id=$4 AND conversation_id=$5 AND status='pending' AND due_at>clock_timestamp()`, org.ID, item.ID, user.Login, item.Account, item.Lead)
			case "send":
				if err = item.parse(r); err != nil {
					panelError(w, "Проверьте текст, формат и размер файла (до 10 МБ)", 400, err)
					return
				}
				item.Head, err = strconv.ParseInt(r.PostForm.Get("head"), 10, 64)
				if err != nil || item.Head <= 0 {
					panelError(w, "Неизвестная версия чата", 400)
					return
				}
				err = item.enqueue(ctx, db)
				if errors.Is(err, sql.ErrNoRows) {
					panelError(w, "Чат обновился или сообщение уже в очереди. Проверьте переписку.", 409)
					return
				}
			default:
				panelError(w, "Неизвестное действие с сообщением", 400)
				return
			}
			if err != nil {
				panelError(w, "Не удалось обновить очередь отправки", 503, err)
				return
			}
		}
		var state manualStatus
		err = db.QueryRowContext(ctx, `SELECT request_id,status,failure,greatest(0,extract(epoch from due_at-clock_timestamp())*1000)::bigint,body,filename,media_type,
 CASE WHEN status IN ('changed','cancelled','failed','unknown') THEN media END
 FROM manual_outbox WHERE tenant_id=$1 AND request_id=$2 AND login=$3 AND account_id=$4 AND conversation_id=$5`, org.ID, item.ID, user.Login, item.Account, item.Lead).
			Scan(&state.ID, &state.Status, &state.Failure, &state.Remaining, &state.Body, &state.Filename, &state.MIME, &state.Media)
		if errors.Is(err, sql.ErrNoRows) {
			w.WriteHeader(404)
			return
		}
		if err != nil {
			panelError(w, "Не удалось проверить отправку", 503, err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err = json.NewEncoder(w).Encode(state); err != nil {
			writeTraceAlert(db, org.ID, "Отправка", "Ошибка передачи статуса · "+safeCause(err), caller(0), item.ID)
		}
	}
}

func takeManual(ctx context.Context, db *sql.DB) (*manualItem, error) {
	var item manualItem
	err := db.QueryRowContext(ctx, `WITH next AS (SELECT tenant_id,request_id FROM manual_outbox
 WHERE status='pending' AND due_at<=clock_timestamp() ORDER BY due_at LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE manual_outbox o SET status='sending' FROM next n WHERE o.tenant_id=n.tenant_id AND o.request_id=n.request_id
 RETURNING o.tenant_id,o.request_id,o.login,o.account_id,o.conversation_id,o.head_id,o.channel_id,o.customer_id,o.body,o.filename,o.media_type,o.media,o.sender_id,o.draft_token`).
		Scan(&item.Tenant, &item.ID, &item.Login, &item.Account, &item.Lead, &item.Head, &item.Source, &item.Customer, &item.Body, &item.Filename, &item.MIME, &item.Media, &item.Sender, &item.Draft)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &item, err
}

func (item *manualItem) valid(ctx context.Context, db *sql.DB) (bool, error) {
	var ok bool
	err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM dialog_profiles p JOIN messaging_webhooks w USING(tenant_id,provider,account_id)
 JOIN memberships m ON m.tenant_id=p.tenant_id JOIN users u ON u.id=m.user_id
 JOIN LATERAL (SELECT id,channel_id FROM messages WHERE tenant_id=$1 AND provider='umnico' AND account_id=$2 AND conversation_id=$3 ORDER BY sent_at DESC,id DESC LIMIT 1) latest ON latest.channel_id=$10
 WHERE p.tenant_id=$1 AND p.provider='umnico' AND p.account_id=$2 AND p.conversation_id=$3 AND p.umnico_customer_id=$4
 AND w.sender_id=$8 AND ($9='' OR latest.id<>$6 OR (p.draft_token=$9 AND p.draft_message=$6 AND p.draft_status IN ('ready','handoff')))
 AND m.role IN ('operator','admin') AND u.email=$5
 AND EXISTS(SELECT 1 FROM manual_outbox WHERE tenant_id=$1 AND request_id=$7 AND status='sending' AND due_at>now()-interval '2 minutes'))`,
		item.Tenant, item.Account, item.Lead, item.Customer, item.Login, item.Head, item.ID, item.Sender, item.Draft, item.Source).Scan(&ok)
	return ok, err
}

func (api umnicoMessaging) uploadManual(ctx context.Context, item *manualItem, source string) (json.RawMessage, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	if err := writer.WriteField("source", source); err != nil {
		return nil, err
	}
	header := make(textproto.MIMEHeader)
	header.Set("Content-Disposition", mime.FormatMediaType("form-data", map[string]string{"name": "media", "filename": item.Filename}))
	header.Set("Content-Type", item.MIME)
	part, err := writer.CreatePart(header)
	if err != nil {
		return nil, err
	}
	if _, err = part.Write(item.Media); err != nil {
		return nil, err
	}
	if err = writer.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", api.baseURL+"/messaging/upload", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+api.token)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	res, err := api.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, providerStatusError(res.StatusCode)
	}
	var attachment struct {
		Type  string                     `json:"type"`
		Media map[string]json.RawMessage `json:"media"`
	}
	if err = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&attachment); err != nil {
		return nil, err
	}
	if (attachment.Type != "photo" && attachment.Type != "doc") || len(attachment.Media) == 0 {
		return nil, manualFailure("Umnico не подтвердил загрузку файла")
	}
	return json.Marshal(attachment)
}

func deliverManual(ctx context.Context, db *sql.DB, item *manualItem, api umnicoMessaging) (string, error) {
	if ok, err := item.valid(ctx, db); err != nil || !ok {
		return "changed", err
	}
	choices, err := api.senders(ctx, item.Account)
	if err != nil {
		return "failed", err
	}
	sender, err := (senderSettings{Selected: item.Sender, Choices: choices}).sender()
	if err != nil {
		return "failed", err
	}
	path := "/messaging/" + item.Lead
	var sources []struct{ ID, RealID json.RawMessage }
	if err := api.requestWithResponse(ctx, "GET", path+"/sources", nil, &sources); err != nil {
		return "failed", err
	}
	source := ""
	for _, s := range sources {
		id, real := umnicoID(s.ID), umnicoID(s.RealID)
		if real == "" || real == "0" {
			real = id
		}
		if (item.Source != "" && (item.Source == id || item.Source == real)) || (item.Source == "" && len(sources) == 1) {
			if source != "" && source != real {
				return "failed", manualFailure("Несколько каналов Umnico")
			}
			source = real
		}
	}
	if source == "" || source == "0" {
		return "failed", manualFailure("Канал Umnico недоступен")
	}
	msg := map[string]any{"text": item.Body}
	if len(item.Media) > 0 {
		attachment, err := api.uploadManual(ctx, item, source)
		if err != nil {
			return "failed", err
		}
		msg["attachment"] = attachment
	}
	data, err := json.Marshal(map[string]any{"message": msg, "userId": sender, "source": source, "customId": item.ID})
	if err != nil {
		return "failed", err
	}
	if ok, err := item.valid(ctx, db); err != nil || !ok {
		return "changed", err
	}
	var result []json.RawMessage
	if err = api.requestWithResponse(ctx, "POST", path+"/send", data, &result); err != nil {
		var code providerStatusError
		if errors.As(err, &code) && code >= 400 && code < 500 && code != 408 {
			return "failed", err
		}
		return "unknown", err
	}
	if len(result) == 0 {
		return "unknown", manualFailure("Umnico вернул пустой ответ")
	}
	for _, entry := range result {
		var m struct {
			MessageID, ID, Error json.RawMessage
			Incoming             bool
		}
		if json.Unmarshal(entry, &m) != nil || m.Incoming || len(m.Error) > 0 && string(m.Error) != "null" || umnicoID(m.MessageID) == "" && umnicoID(m.ID) == "" {
			return "unknown", manualFailure("Umnico не подтвердил приём")
		}
	}
	return "accepted", nil
}

func processManual(ctx context.Context, db *sql.DB, item *manualItem, credentials credentialStore) {
	status := "failed"
	token, err := credentials.load(ctx, item.Tenant, umnicoToken)
	if err == nil {
		client := providerHTTPClient()
		client.Timeout = 30 * time.Second
		status, err = deliverManual(ctx, db, item, umnicoMessaging{client: client, token: token, baseURL: umnicoBaseURL})
	}
	finishManual(ctx, db, item, status, err)
}

func finishManual(ctx context.Context, db *sql.DB, item *manualItem, status string, err error) {
	reason := ""
	if err != nil {
		reason = manualReason(err)
		writeTraceAlert(db, item.Tenant, "Ручная отправка", "Umnico · "+status+" · "+reason, caller(0), item.ID)
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err = db.ExecContext(finish, `UPDATE manual_outbox SET status=$3,failure=$4,media=CASE WHEN $3='accepted' THEN NULL ELSE media END
 WHERE tenant_id=$1 AND request_id=$2 AND status='sending'`, item.Tenant, item.ID, status, reason)
	if err != nil {
		writeTraceAlert(db, item.Tenant, "Ручная отправка", "Не удалось сохранить статус · "+safeCause(err), caller(0), item.ID)
	}
}

// Never repeat a POST after a timeout or crash: it may have reached Umnico.
func runManualOutbox(ctx context.Context, db *sql.DB, credentials credentialStore) {
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	nextCleanup := time.Time{}
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if time.Now().After(nextCleanup) {
			nextCleanup = time.Now().Add(time.Minute)
			_, err := db.ExecContext(ctx, `WITH expired AS (UPDATE manual_outbox SET status='unknown' WHERE status='sending' AND due_at<now()-interval '4 minutes' RETURNING tenant_id,request_id),
 purged AS (DELETE FROM manual_outbox WHERE created_at<now()-interval '1 day' AND status NOT IN ('sending','pending'))
 INSERT INTO app_alerts(tenant_id,component,detail,trace) SELECT tenant_id,'Ручная отправка','Статус неизвестен после прерывания. Проверьте переписку.',request_id FROM expired`)
			if err != nil && ctx.Err() == nil {
				recordAlert(db, 0, "Очередь отправки", "Очистка · "+safeCause(err))
			}
		}
		item, err := takeManual(ctx, db)
		if err != nil {
			if ctx.Err() == nil {
				recordAlert(db, 0, "Очередь отправки", "Получение сообщения · "+safeCause(err))
				time.Sleep(3 * time.Second)
			}
			continue
		}
		if item != nil {
			processManual(ctx, db, item, credentials)
		}
	}
}
