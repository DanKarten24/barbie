package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type scriptedPilotModel struct {
	decision  pilotDecision
	failDraft bool
}

func (m scriptedPilotModel) Draft(_ context.Context, in pilotDraftInput) (string, pilotUsage, error) {
	if m.failDraft {
		return "", pilotUsage{}, errors.New("provider unavailable")
	}
	switch in.Action {
	case "offer_slots", "ask_confirmation":
		return strings.Join(in.Times, " и "), pilotUsage{}, nil
	case "answer_price":
		if in.PriceMin == nil || in.PriceMax == nil || !in.DiscussPrice {
			return "", pilotUsage{}, errors.New("price facts missing")
		}
		return fmt.Sprintf("%g ₽", *in.PriceMin), pilotUsage{}, nil
	case "confirmed_in_test_only":
		return "Подтверждено в тестовом диалоге.", pilotUsage{}, nil
	default:
		return "", pilotUsage{}, errors.New("unexpected draft action")
	}
}

func (m scriptedPilotModel) Route(_ context.Context, _ string, in pilotModelInput) (pilotDecision, pilotUsage, error) {
	decision := m.decision
	if len(in.Branches) == 0 {
		decision.BranchID = 0
	}
	if len(in.Services) == 0 {
		decision.ServiceID = 0
	}
	return decision, pilotUsage{}, nil
}

func TestPilotBookingPriceAndDateCorrection(t *testing.T) {
	location, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, location)
	var state pilotState
	var turns []pilotTurn
	talk := func(message string, decision pilotDecision) pilotTurn {
		t.Helper()
		decision.Intent = "intent_booking_create"
		turn := pilotRun(context.Background(), pilotFixture{}, scriptedPilotModel{decision: decision}, state, message, pilotID(), now, false)
		// Encode and restore between turns as the PostgreSQL store does.
		encoded, err := json.Marshal(turn.State)
		if err != nil {
			t.Fatal(err)
		}
		state = pilotState{}
		if err := json.Unmarshal(encoded, &state); err != nil {
			t.Fatal(err)
		}
		turns = append(turns, turn)
		return turn
	}
	initial := talk("Хочу завтра после шести на маникюр на Тверской.", pilotDecision{BranchID: 1, ServiceID: 1, Date: "2026-12-08", After: "18:00"})
	if state.Date != "2026-12-08" || len(state.Options) != 2 || !strings.Contains(initial.Reply, "18:30 и 19:00") {
		t.Fatalf("first reply: %+v", initial)
	}
	price := talk("А сколько стоит?", pilotDecision{Secondary: []string{"intent_consultation"}})
	if state.OfferID != initial.State.OfferID || !strings.Contains(price.Reply, "2500") {
		t.Fatalf("price interruption: %+v", price)
	}
	pick := talk("Тогда давайте в 19:00.", pilotDecision{Time: "19:00"})
	if state.Selected == nil || state.Step != "confirmation" || state.Selected.StartAt.Format("15:04") != "19:00" {
		t.Fatalf("slot selection: %+v", pick)
	}
	correction := talk("Ой, а можно всё-таки послезавтра?", pilotDecision{Date: "2026-12-09"})
	if state.Selected != nil || state.ConfirmedOfferID != "" || state.Branch.ID != 1 || state.Service.ID != 1 ||
		state.OfferID == pick.State.OfferID || state.Date != "2026-12-09" || len(state.Options) != 2 {
		t.Fatalf("date correction: %+v", correction)
	}
	talk("Давайте в 19:00", pilotDecision{Time: "19:00"})
	confirmation := talk("Да", pilotDecision{Confirm: true})
	if state.Step != "confirmed_draft" || state.ConfirmedOfferID == "" || !strings.Contains(confirmation.Reply, "тестовом диалоге") {
		t.Fatalf("confirmation: %+v", confirmation)
	}
	if err := panelTemplates.ExecuteTemplate(httptest.NewRecorder(), "pilot.html", pilotPage{Turns: turns}); err != nil {
		t.Fatal(err)
	}
}

func TestPilotDoesNotActivateAnOfferWithoutDraft(t *testing.T) {
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	model := scriptedPilotModel{
		decision:  pilotDecision{Intent: "intent_booking_create", BranchID: 1, ServiceID: 1, Date: "2026-12-08"},
		failDraft: true,
	}
	turn := pilotRun(context.Background(), pilotFixture{}, model, pilotState{}, "Запись", pilotID(), now, false)
	if turn.Reply != "" || !turn.DraftFailed || turn.State.OfferID != "" || len(turn.State.Options) > 0 || turn.State.Version != 1 {
		t.Fatalf("unexpected turn without a draft: %+v", turn)
	}
}

func TestBookingCheckTemplate(t *testing.T) {
	page := bookingCheckPage{Branches: []BookingBranch{{ID: 1, Name: "Тверская"}}, BranchID: 1,
		MasterID: 1, ServiceID: 1, Masters: []BookingMaster{{ID: 1}}, Services: []BookingService{{ID: 1}}}
	w := httptest.NewRecorder()
	if err := panelTemplates.ExecuteTemplate(w, "booking_check.html", page); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Тверская") {
		t.Fatal("missing branch")
	}
}

func TestPilotOperationalRequestHandsOffBeforeCatalogOrDraft(t *testing.T) {
	model := scriptedPilotModel{decision: pilotDecision{Intent: "handoff"}, failDraft: true}
	turn := pilotRun(context.Background(), nil, model, pilotState{},
		"Здравствуйте! Это ваши соседи из стоматологии. Закройте двери, пожалуйста.", pilotID(), time.Now(), true)
	if turn.State.Handoff == nil || turn.State.Handoff.Reason != "operator_required" ||
		turn.Reply != "" || turn.DraftFailed {
		t.Fatalf("unexpected handoff: %+v", turn)
	}
	for i, heading := range []string{"Router · Выбор сценария", "Handoff · Причина передачи оператору", "Orchestrator · Решение сценария"} {
		if i >= len(turn.Events) || turn.Events[i].DebugHeading() != heading {
			t.Fatalf("expected %q at event %d, got %+v", heading, i, turn.Events)
		}
	}
}
