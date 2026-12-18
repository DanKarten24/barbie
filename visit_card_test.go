package main

import (
	"context"
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVisitCardPhoneForms(t *testing.T) {
	for _, value := range []string{"9123456789", "8 (912) 345-67-89", "+7 912 3456789", `"79123456789"`} {
		if bookingPhone(value) != "79123456789" {
			t.Fatal("mobile phone mismatch")
		}
	}
	if bookingPhone("3822123456") != "3822123456" {
		t.Fatal("unexpected landline conversion")
	}
}

func TestVisitCardPanel(t *testing.T) {
	card := makeVisitCard(clientProfile{
		Visits: 2,
		Branches: []profileStat{{BranchID: 1, Visits: 2}},
		Services: []profileStat{{Name: "<script>", BranchID: 1, Visits: 2}},
		Days: []profileStat{{Name: "Friday"}},
	}, []BookingBranch{{ID: 1, Name: "Гоголя 33"}})
	w := httptest.NewRecorder()
	renderChecked(w, "visit-card", card)
	for _, want := range []string{"Гоголя 33", "Пятница", "&lt;script&gt;", "Завершённых визитов"} {
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("missing %s in %s", want, w.Body.String())
		}
	}
	w = httptest.NewRecorder()
	serveVisitCard(w, httptest.NewRequest("GET", "/", nil), nil, credentialStore{}, 1, dialogKey{})
	if !strings.Contains(w.Body.String(), "номер телефона") || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("missing contact fallback")
	}
}

func TestVisitCardIdentity(t *testing.T) {
	one := map[int64]BookingClient{1: {ID: 7, Name: "<test>"}}
	for _, tc := range []struct {
		mode, label string
		lookup      visitLookup
	}{
		{"", "Не проверен", visitLookup{}},
		{"", "Клиент не найден", visitLookup{checked: 2}},
		{"", "Нужно уточнение", visitLookup{2, one}},
		{"full", "Клиент найден", visitLookup{2, one}},
		{"cache", "Сохранённая связь", visitLookup{}},
		{"delta", "Карточки в нескольких филиалах", visitLookup{2, map[int64]BookingClient{1: {ID: 7}, 2: {ID: 9}}}},
	} {
		card := visitCard{Phone: "+70000000000", Source: "Umnico"}
		card.identify(tc.mode, 2, &tc.lookup)
		w := httptest.NewRecorder()
		if err := panelTemplates.ExecuteTemplate(w, "visit-card", card); err != nil {
			t.Fatal(err)
		}
		html := w.Body.String()
		if card.Label != tc.label || !strings.Contains(html, tc.label) ||
			strings.Contains(html, "&lt;test&gt;") != (tc.label == "Клиент найден") {
			t.Fatalf("unexpected identity for %s: %s", tc.label, html)
		}
	}
}

type cardReaderFunc func(BookingClientQuery) ([]BookingAppointment, error)

func (f cardReaderFunc) GetAllUpcomingAppointments(_ context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	return f(q)
}

func TestVisitCardCurrentAppointments(t *testing.T) {
	now := time.Date(2026, 12, 31, 22, 0, 0, 0, time.UTC)
	branches := []BookingBranch{{ID: 1, Name: "Центр", TimeZone: "Europe/Moscow"}, {ID: 2, Name: "Север", TimeZone: "UTC"}}
	read := cardReaderFunc(func(q BookingClientQuery) ([]BookingAppointment, error) {
		if q.DateTo != "" || q.DateFrom != map[int64]string{1: "2027-01-01", 2: "2026-12-31"}[q.BranchID] {
			t.Fatal("invalid appointment date range")
		}
		if q.BranchID == 2 {
			return []BookingAppointment{{BranchID: 2, StartAt: now.Add(time.Hour), Services: []BookingService{{Name: "Стрижка"}}}}, nil
		}
		return []BookingAppointment{
			{BranchID: 1, StartAt: now.Add(3*time.Hour), MasterName: "Анна", Services: []BookingService{{Name: "Маникюр"}, {Name: "Дизайн"}}},
			{BranchID: 1, StartAt: now.Add(-time.Hour)},
			{BranchID: 1, StartAt: now.Add(time.Hour), Attendance: -1},
			{BranchID: 99, StartAt: now.Add(time.Hour)},
		}, nil
	})
	rows, err := currentAppointments(t.Context(), read, branches, "70000000000", now)
	if err != nil || len(rows) != 2 || rows[0].Branch != "Север" || rows[1].Services != "Маникюр, Дизайн" {
		t.Fatal("unexpected active records", err)
	}
	card := visitCard{Upcoming: rows, clientProfile: clientProfile{Visits: 11, LastAt: now, Services: []profileStat{{Name: "Статистика"}}}}
	w := httptest.NewRecorder()
	if err := panelTemplates.ExecuteTemplate(w, "visit-card", card); err != nil {
		t.Fatal(err)
	}
	html := w.Body.String()
	for _, part := range []string{"Текущие записи", "31.12.2026 · 23:00", "01.01.2027 · 04:00", "Маникюр, Дизайн", "Анна", "Центр", "История визитов", "Завершённых визитов", "Последний визит", `<details class="visit-details">`, "Раскрыть больше", "Статистика"} {
		_, rest, found := strings.Cut(html, part)
		if !found {
			t.Fatal("missing or misplaced", part)
		}
		html = rest
	}
	broken := cardReaderFunc(func(q BookingClientQuery) ([]BookingAppointment, error) {
		if q.BranchID == 2 {
			return nil, bookingError(BookingTimeout)
		}
		return read(q)
	})
	if partial, err := currentAppointments(t.Context(), broken, branches, "70000000000", now); err == nil || partial != nil {
		t.Fatal("incomplete results shown as complete")
	}
	w = httptest.NewRecorder()
	card.UpcomingFailed = true
	renderChecked(w, "visit-card", card)
	if !strings.Contains(w.Body.String(), "Повторить") || strings.Contains(w.Body.String(), "Активных записей нет") || !strings.Contains(w.Body.String(), "Последний визит") {
		t.Fatal("failed current lookup must preserve visit summary")
	}
}

func TestVisitCardChatName(t *testing.T) {
	branches := []BookingBranch{{ID: 1, CompanyID: 1}, {ID: 2, CompanyID: 2}}
	const phone = "79000000000"
	first, second := cardClientKey{1, 1, phone}, cardClientKey{2, 2, phone}
	clients := map[cardClientKey][]BookingClient{first: {{ID: 1, Name: "  Анна  Л. "}}}
	if chatClientName(branches, phone, clients) != "" {
		t.Fatal("incomplete search")
	}
	for _, tc := range []struct {
		other []BookingClient
		want  string
	}{
		{nil, "Анна Л."},
		{[]BookingClient{{ID: 2, Name: "анна Л."}}, "Анна Л."},
		{[]BookingClient{{ID: 2, Name: "Вера"}}, ""},
		{[]BookingClient{{ID: 2, Name: "Анна Л."}, {ID: 3, Name: "Анна Л."}}, ""},
	} {
		clients[second] = tc.other
		if got := chatClientName(branches, phone, clients); got != tc.want {
			t.Fatalf("got %q, want %q", got, tc.want)
		}
	}
	clients[first], clients[second] = []BookingClient{{ID: 1, Name: phone}}, nil
	if chatClientName(branches, phone, clients) != "" {
		t.Fatal("phone accepted as name")
	}
}

func testSavedChatNames(t *testing.T, db *sql.DB, tenantID, other int64, key dialogKey) {
	t.Helper()
	ctx := t.Context()
	const phone = "79000000000"
	now := time.Now()
	if _, err := db.Exec("UPDATE dialog_profiles SET umnico_customer_id='42',umnico_phone=phone,phone_updated_at=now() WHERE tenant_id=$1", tenantID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		org   int64
		owner string
		at    time.Time
		want  bool
	}{
		{tenantID, "42", now, true},
		{tenantID, "42", now.Add(-time.Hour), false},
		{tenantID, "43", now, false},
		{other, "42", now, false},
	} {
		ok, err := rememberChatName(ctx, db, tc.org, key, phone, tc.owner, "Анна", tc.at)
		if err != nil || ok != tc.want {
			t.Fatalf("save name %t: %v", ok, err)
		}
	}
	rows, selected, _, _, err := searchDialogs(ctx, db, tenantID, key, 0, dialogPageSize, "Анна")
	if err != nil || len(rows) != 1 || selected == nil || selected.Name != "Анна" || selected.Original != "alice" {
		t.Fatal("saved name not searchable", err)
	}
	if _, err := db.Exec("UPDATE dialog_profiles SET umnico_phone='79000000001' WHERE tenant_id=$1", tenantID); err != nil {
		t.Fatal(err)
	}
	rows, _, _, _, err = searchDialogs(ctx, db, tenantID, key, 0, dialogPageSize, "Анна")
	if err != nil || len(rows) != 0 {
		t.Fatal("name visible after phone change", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	var card visitCard
	card.saveChatName(cancelled, db, tenantID, key, phone, "42", "Анна", now, "name-failure")
	var logged bool
	if err := db.QueryRow("SELECT EXISTS(SELECT 1 FROM app_alerts WHERE tenant_id=$1 AND trace='name-failure' AND NOT important AND detail NOT LIKE '%Анна%')", tenantID).Scan(&logged); err != nil || !logged || card.NameChecked {
		t.Fatal("failed name update not logged", err)
	}
}
