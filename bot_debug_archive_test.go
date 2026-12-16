package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestBotDebugExpiryAfterSevenDays(t *testing.T) {
	midnight := time.Date(2026, 12, 15, 0, 0, 0, 0, time.FixedZone("org", 7*3600))
	for _, start := range []time.Time{midnight.Add(-time.Second), midnight, midnight.Add(time.Hour)} {
		if got := botDebugExpiry(start).Sub(start); got != 168*time.Hour {
			t.Fatalf("lifetime at %v: %v", start, got)
		}
	}
}

func TestBotDebugRedactsNestedModelPayload(t *testing.T) {
	input := `{"password":"two words","authorization":"Bearer provider-token","messages":[{"content":"{\"access_token\":\"nested-token\",\"message\":\"Call +7 999 123 45 67 or me@example.com\"}"}],"code":1234567890123456789,"message":"provider-token"}`
	got := redactModelDebug(input, "provider-token")
	if !json.Valid([]byte(got)) {
		t.Fatalf("invalid JSON: %s", got)
	}
	for _, secret := range []string{"two words", "provider-token", "nested-token"} {
		if strings.Contains(got, secret) {
			t.Errorf("unmasked value: %s", secret)
		}
	}
	if !strings.Contains(got, "1234567890123456789") || !strings.Contains(got, "Call +7 999 123 45 67 or me@example.com") {
		t.Errorf("lost diagnostic data: %s", got)
	}
}

func TestBotDebugKeepsCompleteModelCallsAndSnapshots(t *testing.T) {
	content := strings.Repeat("модель ", 20_000)
	for _, enabled := range []bool{false, true} {
		turn := botTurn{}
		trace := botTrace{turn: &turn, debug: enabled}
		trace.append(botEvent{Component: "Router", Attempt: 1}, content+"request", content+"response")
		trace.data(map[string]string{"value": content + "input"}, map[string]string{"value": content + "output"})
		if !enabled {
			if len(turn.Payloads) != 0 {
				t.Fatal("disabled Debug stored a payload")
			}
			continue
		}
		if len(turn.Payloads) != 1 {
			t.Fatalf("got %d payloads, want 1", len(turn.Payloads))
		}
		got := turn.Payloads[0]
		if got.Request != content+"request" || got.Response != content+"response" {
			t.Fatal("model call was truncated")
		}
		for label, value := range map[string]string{"input": got.Input, "output": got.Output} {
			var decoded map[string]string
			if err := json.Unmarshal([]byte(value), &decoded); err != nil || decoded["value"] != content+label {
				t.Errorf("%s snapshot lost data", label)
			}
		}
	}
}
