package main

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"
)

func TestAlternatePhoneTemplate(t *testing.T) {
	const key = "appointment_alternate_phone_question"
	src := maps.Clone(activeSpecBundle.Sources)
	src[appointmentSpecPath] = strings.Replace(src[appointmentSpecPath], strings.TrimSpace(botPrompt(key)), "Проверка {phone}", 1)
	prompts, err := loadBotPrompts(src)
	if err != nil || prompts[key] != "Проверка {phone}" {
		t.Fatal(key, err)
	}
	src[appointmentSpecPath] = strings.Replace(src[appointmentSpecPath], "Проверка {phone}", "Проверка", 1)
	if _, err := loadBotPrompts(src); err == nil || !strings.Contains(err.Error(), key) {
		t.Fatal(key, err)
	}
}

func TestUpcomingTemplatesFromSpecs(t *testing.T) {
	original := activeSpecBundle
	t.Cleanup(func() { activeSpecBundle = original })
	src := maps.Clone(original.Sources)
	src[appointmentSpecPath] = strings.Replace(src[appointmentSpecPath], botPrompt("appointment_mask"), "{prefix}...{suffix}", 1)
	bundle, err := compileSpecBundle(specBundle{Sources: src})
	if err != nil {
		t.Fatal(err)
	}
	activeSpecBundle = bundle
	if maskedAppointmentPhone("79991234567") != "999...45 67" {
		t.Fatal("mask not loaded from appointment spec")
	}
	for _, key := range []string{"appointment_mask", "appointment_row", "appointment_matching_row", "appointment_list", "appointment_check_phone", "appointment_difference", "appointment_time_difference"} {
		bad := maps.Clone(src)
		bad[appointmentSpecPath] = strings.Replace(bad[appointmentSpecPath], "  "+key+":", "  removed_"+key+":", 1)
		if _, err := loadBotPrompts(bad); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatal("missing template accepted", key, err)
		}
	}
}

type identityCatalog struct {
	*appointmentLookupFixture
	empty bool
	fail  bool
}

func (a *identityCatalog) GetBranches(context.Context) ([]BookingBranch, error) {
	return []BookingBranch{{ID: 1, Name: "Первый"}, {ID: 2, Name: "Второй"}}, nil
}

func (a *identityCatalog) GetAppointments(_ context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	a.calls++
	if a.fail {
		return nil, bookingError(BookingUnavailable)
	}
	if q.BranchID != 2 || a.empty || q.Phone != "79991234567" {
		return nil, nil
	}
	return []BookingAppointment{a.appointment}, nil
}

func TestPhoneVisibleOnlyInIdentificationDebug(t *testing.T) {
	for _, debug := range []bool{false, true} {
		turn := botTurn{}
		ctx := context.WithValue(context.Background(), botTraceContextKey{}, &botTrace{turn: &turn, debug: debug})
		ctx = context.WithValue(ctx, botPhoneContextKey{}, "79991234567")
		resolveBotPhone(ctx, false)
		raw, _ := json.Marshal(turn)
		if strings.Contains(string(raw), "79991234567") || (!debug && len(turn.Payloads) != 0) {
			t.Fatal("phone outside debug")
		}
		if debug && (len(turn.Payloads) != 1 || !strings.Contains(turn.Payloads[0].Output, `"Телефон":"79991234567"`)) {
			t.Fatal("missing full phone in debug")
		}
	}
}

func TestDialogIdentityLookup(t *testing.T) {
	now := time.Now()
	model := scriptedBotModel{decision: botDecision{Intent: "intent_appointment_check", AppointmentRequest: botAppointmentRequest{Mode: "current", Fact: "branch"}}}
	for _, tc := range []struct {
		name, source, message string
		empty, fail           bool
		calls                 int
		want                  string
	}{
		{"automatic", "umnico", "Когда запись?", false, false, 2, "Второй"},
		{"confirmed", "confirmed", "Когда запись?", false, false, 2, "Второй"},
		{"missing", "", "Когда запись?", false, false, 0, "ask"},
		{"conflict", "conflict", "Когда запись?", false, false, 0, "ask"},
		{"multiple", "umnico", "79991234567 или 79990000000", false, false, 0, "ask"},
		{"alternate", "umnico", "79991234567", false, false, 2, "Второй"},
		{"empty", "umnico", "Когда запись?", true, false, 2, "ask"},
		{"empty confirmed", "confirmed", "Когда запись?", true, false, 2, "ask"},
		{"failed", "umnico", "Когда запись?", false, true, 1, "handoff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := withDialogIdentity(context.Background(), nil, credentialStore{}, 1, dialogKey{}, "", tc.message, false)
			ctx.Value(dialogIdentityKey{}).(*dialogIdentity).lookup = func(context.Context) (string, string) {
				if tc.name == "alternate" || tc.name == "multiple" {
					t.Fatal("unexpected fallback")
				}
				if tc.source == "" || tc.source == "conflict" {
					return "", tc.source
				}
				return "79991234567", tc.source
			}
			catalog := &identityCatalog{appointmentLookupFixture: &appointmentLookupFixture{appointment: BookingAppointment{BranchID: 2, StartAt: now.Add(time.Hour)}}, empty: tc.empty, fail: tc.fail}
			turn := botRun(ctx, catalog, model, botState{}, tc.message, botID(), now, true)
			if tc.empty && turn.Reply != strings.ReplaceAll(botPrompt("appointment_alternate_phone_question"), "{phone}", "+7 999 *** 45 67") {
				t.Error("expected an alternate phone question after an empty profile lookup")
			}
			got := turn.Reply
			if turn.State.Handoff != nil {
				got = "handoff"
			} else if turn.State.Step == "appointment_identity" {
				got = "ask"
			}
			if got != tc.want || catalog.calls != tc.calls {
				t.Errorf("got %q calls %d", got, catalog.calls)
			}
			raw, _ := json.Marshal(turn)
			if strings.Contains(string(raw), "79991234567") != strings.Contains(tc.message, "79991234567") || strings.Contains(turn.Reply, "79991234567") {
				t.Error("incorrect handling of supplied or profile phone")
			}
		})
	}
}
