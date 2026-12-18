package main

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

type matchFixture struct {
	scriptedBotModel
	match serviceMatch
	draft botDraftInput
}

func (m *matchFixture) Extract(ctx context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	if instruction == botServiceInstruction {
		return botDecision{Match: &m.match, ServiceID: m.match.ServiceID, CandidateIDs: m.match.CandidateIDs}, botUsage{}, nil
	}
	return m.scriptedBotModel.Extract(ctx, instruction, in)
}

func (m *matchFixture) Draft(_ context.Context, in botDraftInput) (string, botUsage, error) {
	m.draft = in
	return "Уточним детали.", botUsage{}, nil
}

func TestServiceMatchFlow(t *testing.T) {
	for _, intent := range []string{"intent_consultation", "intent_booking_create"} {
		for _, tc := range []struct {
			match serviceMatch
			action string
		}{
			{serviceMatch{MatchStatus: "partial", RelatedServiceIDs: []int64{1}, MismatchReason: "different_scope"}, "explain_related_services"},
			{serviceMatch{MatchStatus: "needs_clarification", MissingParameters: []string{"technique"}}, "clarify_service_parameter"},
			{serviceMatch{MatchStatus: "not_found", MismatchReason: "no_match"}, "service_not_found"},
			{serviceMatch{MatchStatus: "not_specified"}, "service_not_found"},
			{serviceMatch{MatchStatus: "partial", RelatedServiceIDs: []int64{999}, MismatchReason: "wrong"}, "error"},
		} {
			const request = "уход с покрытием"
			m := &matchFixture{match: tc.match}
			m.decision = botDecision{Intent: intent, RequestedService: request, BranchID: 1, Consultation: botConsultation{PriceRequested: true}}
			ctx := context.WithValue(context.Background(), memoryFactsKey{}, conversationFacts{"Service": {Value: request}})
			turn := botRun(ctx, botFixture{}, m, botState{}, request, botID(), time.Now(), false)
			if tc.action == "error" {
				if !slices.ContainsFunc(turn.Events, func(e botEvent) bool {
					return e.Result == "error" && e.Reason != "" && strings.Contains(e.Detail, "invalid_service_match")
				}) || len(turn.Payloads) != 0 {
					t.Fatalf("%s missing safe error event: %+v", intent, turn.Events)
				}
				continue
			}
			r := m.draft.ServiceResolution
			if r == nil || r.Action != tc.action || r.RequestedService != request || turn.State.Service.ID != 0 ||
				len(turn.State.Options) > 0 || m.draft.PriceMin != nil || m.draft.PriceMax != nil ||
				!slices.Equal(r.MissingParameters, tc.match.MissingParameters) ||
				(tc.action == "explain_related_services" && !slices.Equal(r.RelatedServices, []string{"Маникюр"})) {
				t.Fatalf("%s %s: %+v events=%+v", intent, tc.action, r, turn.Events)
			}
		}
	}
}

func TestServiceMatchContract(t *testing.T) {
	for _, m := range []serviceMatch{
		{}, {MatchStatus: "exact"}, {MatchStatus: "partial", ServiceID: 1},
		{MatchStatus: "not_found", MismatchReason: "no_match", CandidateIDs: []int64{1}},
		{MatchStatus: "needs_clarification", MissingParameters: []string{"length", "length"}},
		{MatchStatus: "multiple", CandidateIDs: []int64{1}},
	} {
		if m.validate(botModelInput{}) == nil {
			t.Fatal("invalid combination accepted", m)
		}
	}
	for status, action := range map[string]string{"exact":"use_exact_service", "multiple":"present_service_options", "not_specified":"ask_service"} {
		if selectBookingDecision(activeSpecBundle.bookingDecisions["service_match"], map[string]bool{status:true}).Action != action {
			t.Fatal(status)
		}
	}
	sources := maps.Clone(activeSpecBundle.Sources)
	sources[transitionSpecPath] = strings.Replace(sources[transitionSpecPath], "id: related_only", "id: related_changed", 1)
	b, err := compileSpecBundle(specBundle{Sources: sources})
	if err != nil || selectBookingDecision(b.bookingDecisions["service_match"], map[string]bool{"partial":true}).ID != "related_changed" {
		t.Fatal("changed match rule not loaded", err)
	}
	sources[transitionSpecPath] = strings.Replace(sources[transitionSpecPath], "action: explain_related_services", "action: ask_service", 1)
	if _, err := compileSpecBundle(specBundle{Sources: sources}); err == nil || !strings.Contains(err.Error(), "service_match") {
		t.Fatal("unsafe substitution allowed", err)
	}
}

func TestServiceMatchOptions(t *testing.T) {
	a, b := 900., 1300.
	c := &consultationFixture{menus: map[int64][]BookingService{1: {
		{ID: 1, Name: "Уход базовый", PriceMin: &a, PriceMax: &a},
		{ID: 2, Name: "Уход полный", PriceMin: &b, PriceMax: &b},
	}}}
	for _, intent := range []string{"intent_consultation", "intent_booking_create"} {
		m := &matchFixture{match: serviceMatch{MatchStatus: "multiple", CandidateIDs: []int64{1, 2}}}
		m.decision = botDecision{Intent: intent, RequestedService: "уход", BranchID: 1, BranchIDs: []int64{1}, Consultation: botConsultation{PriceRequested: true}}
		turn := botRun(context.Background(), c, m, botState{}, "Хочу уход", botID(), time.Now(), false)
		if !strings.Contains(turn.Reply, "900") || !strings.Contains(turn.Reply, "1300") || turn.State.Service.ID != 0 || len(turn.State.Options) > 0 {
			t.Fatal(intent, turn.Reply, turn.Events)
		}
	}
}
