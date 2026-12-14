package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUmnicoProfilePhone(t *testing.T) {
	for _, test := range []struct{ raw, want string }{
		{`"+7 (999) 123-45-67"`, "79991234567"},
		{`89991234567`, "79991234567"},
		{`" 79991234567 "`, "79991234567"},
		{`null`, ""},
		{`"ext. 79991234567"`, ""},
		{`"123"`, ""},
		{`"79991234567, 79991111111"`, ""},
		{`["79991234567"]`, ""},
	} {
		var profile umnicoLeadProfile
		profile.Customer.Phone = json.RawMessage(test.raw)
		if got := profile.customerPhone(); got != test.want {
			t.Errorf("customerPhone(%s) = %q, want %q", test.raw, got, test.want)
		}
	}
}

func TestDialogPhoneResolution(t *testing.T) {
	for _, test := range []struct{ current, confirmed, want, source string }{
		{"", "", "", ""},
		{"79991234567", "", "79991234567", "umnico"},
		{"", "79991234567", "79991234567", "confirmed"},
		{"79991234567", "79991234567", "79991234567", "confirmed"},
		{"79991234567", "79990000000", "", "conflict"},
	} {
		p := dialogPhone{current: test.current, confirmed: test.confirmed}
		if phone, source := p.resolve(); phone != test.want || source != test.source {
			t.Errorf("resolve(%+v) returned %q, %q", p, phone, source)
		}
	}
}

func TestUmnicoProfileScopeAndErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Error("profile fetch must be read-only")
		}
		switch r.URL.RequestURI() {
		case "/account/me":
			io.WriteString(w, `{"account":{"id":12}}`)
		case "/leads?id=5", "/leads?id=7":
			io.WriteString(w, `[{"id":6,"customer":{"phone":"79990000000"}},{"id":5,"customer":{"id":9,"phone":"79991234567"},"socialAccount":{"type":"max"}}]`)
		case "/leads?id=8":
			http.Error(w, "sensitive provider message", http.StatusServiceUnavailable)
		default:
			t.Error("unexpected request")
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	api := umnicoMessaging{client: server.Client(), baseURL: server.URL}
	job := dialogProfileJob{accountID: "12", conversationID: "5"}
	p, err := api.dialogProfile(context.Background(), job)
	if err != nil || p.customerPhone() != "79991234567" || umnicoID(p.Customer.ID) != "9" {
		t.Fatalf("wrong lead or customer: %v", err)
	}
	for _, bad := range []dialogProfileJob{{accountID: "13", conversationID: "5"}, {accountID: "12", conversationID: "7"}} {
		if _, err := api.dialogProfile(context.Background(), bad); !errors.Is(err, errProfileMismatch) {
			t.Errorf("expected profile mismatch, got %v", err)
		}
	}
	job.conversationID = "8"
	_, err = api.dialogProfile(context.Background(), job)
	if err == nil || !strings.Contains(profileErrorDetail(err), "503") || strings.Contains(profileErrorDetail(err), "sensitive") {
		t.Fatal("expected sanitized provider status for the application log")
	}
}
