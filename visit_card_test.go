package main

import (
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
