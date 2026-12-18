package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type chatFile struct {
	URL, Name string
	Photo     bool
}

type chatFileLink struct {
	Name, Ticket string
	Photo        bool
}

func allowedFileURL(raw string) bool {
	if len(raw) > 4096 || safeAvatarURL(raw) == "" {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Fragment == "" && u.Path != ""
}

func chatFiles(raw []json.RawMessage) []chatFile {
	var files []chatFile
	for _, data := range raw {
		var a struct {
			Type, URL, Name, Filename string
			Media struct{ URL, Name, Filename string }
		}
		if json.Unmarshal(data, &a) != nil || a.Type == "link" {
			continue
		}
		if a.URL == "" {
			a.URL = a.Media.URL
		}
		if !allowedFileURL(a.URL) {
			continue
		}
		name := ""
		for _, candidate := range []string{a.Filename, a.Name, a.Media.Filename, a.Media.Name} {
			candidate = strings.TrimSpace(candidate)
			if candidate != "" && len(candidate) <= 200 && !strings.ContainsAny(candidate, "/\\:") && !strings.HasPrefix(candidate, ".") &&
				strings.IndexFunc(candidate, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) < 0 {
				name = candidate
				break
			}
		}
		photo := a.Type == "photo" || a.Type == "image" || a.Type == "picture"
		if name == "" {
			name = map[string]string{"video":"Видео", "audio":"Аудио", "voice":"Голосовое сообщение"}[a.Type]
			if photo {
				name = "Фото"
			} else if name == "" {
				name = "Файл"
			}
		}
		files = append(files, chatFile{a.URL, name, photo})
	}
	return files
}

type fileGrant struct {
	chatFile
	Until int64
}

func fileScope(org int64, key dialogKey) []byte {
	scope, _ := json.Marshal([]any{"chat-file-v1", org, key.Provider, key.AccountID, key.ConversationID})
	return scope
}

// The browser gets an opaque capability scoped to this organization and conversation.
func linkChatFiles(messages []dialogMessage, credentials credentialStore, org int64, key dialogKey) {
	scope := fileScope(org, key)
	until := time.Now().Add(24*time.Hour).Unix()
	for i := range messages {
		m := &messages[i]
		for _, file := range m.files {
			data, _ := json.Marshal(fileGrant{file, until})
			sealed := credentials.key.Seal(nil, nil, data, scope)
			m.Files = append(m.Files, chatFileLink{file.Name, base64.RawURLEncoding.EncodeToString(sealed), file.Photo})
		}
	}
}

func openChatFile(credentials credentialStore, org int64, key dialogKey, ticket string) (fileGrant, bool) {
	var grant fileGrant
	if len(ticket) > 12000 || key.Provider != "umnico" {
		return grant, false
	}
	data, err := base64.RawURLEncoding.DecodeString(ticket)
	if err != nil {
		return grant, false
	}
	raw, err := credentials.key.Open(nil, nil, data, fileScope(org, key))
	ok := err == nil && json.Unmarshal(raw, &grant) == nil && grant.Until > time.Now().Unix() && allowedFileURL(grant.URL)
	return grant, ok
}

// Pin the connection to the checked public address. Never forward cookies or API credentials.
func dialFile(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, errors.New("invalid storage port")
	}
	ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, err
	}
	dialer := net.Dialer{Timeout: 5*time.Second}
	for _, addr := range ips {
		ip := addr.IP
		if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			continue
		}
		if v := ip.To4(); v != nil && (v[0] == 0 || v[0] == 100 && v[1]&192 == 64) {
			continue
		}
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, errors.New("storage unavailable")
}

var chatFileClient = &http.Client{
	Timeout: 2*time.Minute,
	Transport: &http.Transport{DialContext: dialFile, TLSHandshakeTimeout: 8*time.Second, ResponseHeaderTimeout: 15*time.Second, IdleConnTimeout: 30*time.Second},
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 || !allowedFileURL(req.URL.String()) {
			return http.ErrUseLastResponse
		}
		req.Header.Del("Referer")
		return nil
	},
}

func serveChatFile(w http.ResponseWriter, r *http.Request, db *sql.DB, credentials credentialStore, org int64, key dialogKey) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	grant, ok := openChatFile(credentials, org, key, r.URL.Query().Get("file"))
	if !ok {
		panelError(w, "Ссылка недоступна. Обновите чат.", 404)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, grant.URL, nil)
	if err != nil {
		panelError(w, "Некорректная ссылка на вложение", 502, err)
		return
	}
	res, err := chatFileClient.Do(req)
	if err != nil {
		panelError(w, "Не удалось загрузить вложение", 502, err)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		panelError(w, "Вложение недоступно в Umnico", 502, providerStatusError(res.StatusCode))
		return
	}
	reader := bufio.NewReader(res.Body)
	start, err := reader.Peek(512)
	if (err != nil && err != io.EOF) || len(start) == 0 {
		panelError(w, "Не удалось прочитать вложение", 502, err)
		return
	}
	kind := http.DetectContentType(start)
	extension := map[string]string{"image/jpeg":".jpg","image/png":".png","image/gif":".gif","image/webp":".webp","application/pdf":".pdf","video/mp4":".mp4","audio/mpeg":".mp3","audio/ogg":".ogg","application/ogg":".ogg","application/zip":".zip"}[kind]
	disposition, content := "attachment", "application/octet-stream"
	if !r.URL.Query().Has("download") {
		if !grant.Photo || !strings.HasPrefix(kind, "image/") || extension == "" {
			panelError(w, "Предпросмотр недоступен", 415)
			return
		}
		disposition, content = "inline", kind
	}
	name := grant.Name
	if path.Ext(name) == "" {
		name += extension
	}
	w.Header().Set("Content-Type", content)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename":name}))
	if res.ContentLength >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(res.ContentLength, 10))
	}
	if _, err := io.Copy(w, reader); err != nil {
		recordAlert(db, org, "Чаты", "Передача вложения · "+safeCause(err))
	}
}
