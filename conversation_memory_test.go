package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHaircutMemory(t *testing.T) {
	now := time.Now()
	input := memoryInput{ClientName: "Анна", New: []memoryLine{{"1", "client", "Стрижка", now}}}
	named, err := applyMemoryPatch(input, memoryPatch{Set: []memoryChange{{"GenderHint", "женский", "1"}}})
	if err != nil || named["GenderHint"].Source != "name:1" {
		t.Fatal(named, err)
	}
	input = memoryInput{Previous: named, New: []memoryLine{{"2", "client", "Нет, мужская", now}}}
	patch := memoryPatch{Set: []memoryChange{{"Service", "мужская стрижка", "2"}}}
	chosen, err := applyMemoryPatch(input, patch)
	if err != nil || chosen["GenderHint"].Value != "мужской" || chosen["GenderHint"].Source != "haircut:2" {
		t.Fatal(chosen, err)
	}
	patch.Set = append(patch.Set, memoryChange{"OtherRecipient", "да", "2"})
	other, err := applyMemoryPatch(input, patch)
	if err != nil || other["GenderHint"] != named["GenderHint"] {
		t.Fatal(other, err)
	}
	if memoryClientName("+79000000000") != "" || memoryDigests(input.New, false, "Анна")[0] == memoryDigests(input.New, false, "Иван")[0] {
		t.Fatal("profile isolation")
	}
}

func TestSharedMemoryPreferences(t *testing.T) {
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	old := conversationFacts{"Branch": {Value: "Сакко"}, "Service": {Value: "Стрижка и окрашивание"}}
	input := memoryInput{Previous: old, New: []memoryLine{{"1", "operator", "На Гоголя?", at}, {"2", "client", "Да, к Франк О.", at}}}
	next, err := applyMemoryPatch(input, memoryPatch{Set: []memoryChange{{"Branch", "Гоголя", "2"}, {"Master", "Франк О.", "2"}}})
	if err != nil || next["Branch"].Value != "Гоголя" || old["Branch"].Value != "Сакко" || next["Master"].Source != "2" {
		t.Fatal("correction lost")
	}
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, next)
	d := botDecision{}
	memoryDefaults(ctx, &d)
	if d.RequestedService != "Стрижка и окрашивание" || d.RequestedMaster != "Франк О." {
		t.Fatal("lost defaults")
	}
	explicit := botDecision{RequestedService: "маникюр", AnyMaster: true}
	memoryDefaults(ctx, &explicit)
	if explicit.RequestedService != "маникюр" || explicit.RequestedMaster != "" {
		t.Fatal("overrode explicit choice")
	}
	for _, bad := range []memoryChange{{"Service", "маникюр", "1"}, {"Master", "Имя", "99"}, {"Phone", "номер", "2"}, {"Wishes", "+79991234567", "2"}} {
		if _, err := applyMemoryPatch(input, memoryPatch{Set: []memoryChange{bad}}); err == nil {
			t.Fatal("invalid source or field")
		}
	}
	cleared, err := applyMemoryPatch(input, memoryPatch{Clear: []string{"Branch"}})
	if err != nil || len(cleared) != 1 {
		t.Fatal("clear")
	}
	reset, err := applyMemoryPatch(input, memoryPatch{Reset: true})
	if err != nil || len(reset) != 0 {
		t.Fatal("reset")
	}
	if !(memoryFact{Value: "2026-12-20", SentAt: at}).current(at.AddDate(0, 0, 1)) || (memoryFact{Value: "завтра", SentAt: at}).current(at.AddDate(0, 0, 2)) {
		t.Fatal("stale schedule")
	}
}

func TestMemoryCacheScopeAndReplay(t *testing.T) {
	r := memoryRequest{tenant: 1, key: dialogKey{"umnico", "1", "2"}}
	other := r
	other.tenant++
	if r.scope() == other.scope() {
		t.Fatal("tenant isolation")
	}
	other = r
	other.key.AccountID = "3"
	if r.scope() == other.scope() {
		t.Fatal("account isolation")
	}
	lines := []memoryLine{{ID: "8", Text: "маникюр"}, {ID: "9", Text: "на завтра"}}
	initial := memoryDigests(lines, false)
	if initial[0] != memoryDigests(lines[:1], false)[0] || initial[0] == initial[1] {
		t.Fatal("replay prefix")
	}
	lines[0].Text = "стрижка"
	if memoryDigests(lines, false)[1] == initial[1] {
		t.Fatal("stale snapshot")
	}
}

func TestSharedMemoryModelCalls(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) < 2 || !strings.Contains(req.Messages[1].Content, "ConversationMemory") || !strings.Contains(req.Messages[1].Content, "стрижка") {
			t.Error("missing memory")
		}
		calls++
		w.Write([]byte(`{"choices":[{"message":{"content":"{\"Text\":\"ok\"}"}}]}`))
	}))
	defer srv.Close()
	m := polzaModel{client: srv.Client(), endpoint: srv.URL}
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, conversationFacts{"Service": {Value: "стрижка"}})
	for _, component := range []string{"Router", "Нормализация", "Conversation UX", "Orchestrator · проверка неоднозначности"} {
		var reply struct{ Text string }
		if _, err := m.complete(ctx, component, "test", "test", struct{}{}, &reply); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 4 {
		t.Fatal("missing component")
	}
}

func TestConversationMemoryDebug(t *testing.T) {
	result := memoryResult{
		Before: conversationFacts{"Branch": {Value: "Сакко"}},
		After:  conversationFacts{"Branch": {Value: "Гоголя", Source: "12"}},
	}
	for _, debug := range []bool{false, true} {
		turn := botTurn{Events: []botEvent{{Component: "conversation-memory"}}}
		trace := botTrace{turn: &turn, debug: debug}
		trace.memory(result)
		if !debug {
			if len(turn.Payloads) != 0 || turn.Events[0].HasChanges {
				t.Fatal("debug data recorded while disabled")
			}
			continue
		}
		p := turn.Payloads[0]
		if !turn.Events[0].HasChanges || !strings.Contains(p.Changes, "Сакко") || !strings.Contains(p.Changes, "Гоголя") || !strings.Contains(p.Output, `"Source":"12"`) {
			t.Fatal("missing memory change or source")
		}
	}
}

type failingMemoryModel struct{ scriptedBotModel }

func (failingMemoryModel) remember(context.Context, memoryInput) (memoryPatch, botUsage, error) {
	panic("invalid cursor must be rejected before inference")
}

func TestMemoryErrorEventWithoutDebug(t *testing.T) {
	ctx := withConversationMemory(context.Background(), memoryRequest{tenant: 1, last: "invalid"})
	model := failingMemoryModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}}
	turn := botRun(ctx, botFixture{}, model, botState{}, "Хочу записаться", botID(), time.Now(), false)
	for _, e := range turn.Events {
		if e.Component == "conversation-memory" && e.Result == "error" && e.Detail != "" {
			return
		}
	}
	t.Fatal("missing memory error event")
}

func TestSharedMasterRepeatedAcrossDates(t *testing.T) {
	alts := []BookingAlternative{
		{DateRanges: []BookingDateRange{{"2026-12-20", "2026-12-20"}}, MasterNames: []string{"Франк О."}},
		{DateRanges: []BookingDateRange{{"2026-12-21", "2026-12-21"}}, MasterNames: []string{"Франк О."}},
	}
	d := botDecision{RequestedMaster: "Франк О.", Alternatives: alts}
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, conversationFacts{"Service": {Value: "Стрижка и окрашивание"}})
	memoryDefaults(ctx, &d)
	var state botState
	if err := updateAlternatives(&state, &d, nil); err != nil || len(state.Alternatives) != 2 || d.RequestedMaster != "Франк О." || d.RequestedService == "" {
		t.Fatal("duplicate preference lost the requested dates or service", err)
	}
	d.Alternatives = alts
	d.Alternatives[1].MasterNames = []string{"Другой мастер"}
	memoryDefaults(ctx, &d)
	if err := updateAlternatives(&state, &d, nil); err == nil {
		t.Fatal("conflicting preference silently replaced")
	}
}
