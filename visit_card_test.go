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
