package main

import (
	"context"
	"time"
	"net/http/httptest"
	"strings"
	"testing"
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
