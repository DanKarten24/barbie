package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCheckYClients(t *testing.T) {
	for _, tc := range []struct {
		name string
		code int
		body string
		ok   bool
	}{
		{"accepted", http.StatusOK, `{"success":true,"data":[]}`, true},
		{"refused", http.StatusUnauthorized, `{"success":false}`, false},
		{"failed envelope", http.StatusOK, `{"success":false}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/api/v1/companies" || r.URL.RawQuery != "count=1" ||
					r.Header.Get("Authorization") != "Bearer partner-fixture" ||
					r.Header.Get("Accept") != "application/vnd.yclients.v2+json" {
					t.Error("unexpected YCLIENTS request")
				}
				w.WriteHeader(tc.code)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()

			err := checkYClients(context.Background(), server.Client(), server.URL+"/api/v1/companies?count=1",
				"partner-fixture")
			if (err == nil) != tc.ok {
				t.Fatalf("unexpected result: %v", err)
			}
			var status providerStatusError
			if tc.code == http.StatusUnauthorized && (!errors.As(err, &status) || status != http.StatusUnauthorized) {
				t.Fatalf("authorization status lost: %v", err)
			}
		})
	}
}
