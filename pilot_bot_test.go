package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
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
	case "ask_cancel_choice":
		return "Подскажите дату и время записи, которую хотите отменить.", pilotUsage{}, nil
	case "ask_date":
		return "На какую дату хотите записаться?", pilotUsage{}, nil
	case "ask_date_days":
		return "Какие числа вам подходят?", pilotUsage{}, nil
	case "ask_date_month":
		return "Какой месяц вы имеете в виду?", pilotUsage{}, nil
	case "clarify_intent":
		return "Уточните, пожалуйста, ваш вопрос.", pilotUsage{}, nil
	case "ask_service":
		return "Какая услуга вам нужна?", pilotUsage{}, nil
	case "ask_branch":
		return "Какой филиал вам подходит?", pilotUsage{}, nil
	case "offer_slots", "ask_confirmation":
		return strings.Join(in.Times, " и "), pilotUsage{}, nil
	case "master_unavailable":
		if in.PreferredTime != "" || len(in.Times) != 0 {
			return "", pilotUsage{}, errors.New("unavailable time leaked into the draft")
		}
		return "Поискать запись к другим мастерам?", pilotUsage{}, nil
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

func (m scriptedPilotModel) Route(_ context.Context, _ string, _ pilotModelInput) (pilotDecision, pilotUsage, error) {
	return pilotDecision{Intent: m.decision.Intent, Secondary: m.decision.Secondary, PriceOnly: m.decision.PriceOnly}, pilotUsage{}, nil
}

func (m scriptedPilotModel) Extract(_ context.Context, instruction string, in pilotModelInput) (pilotDecision, pilotUsage, error) {
	decision := m.decision
	if instruction == pilotBranchInstruction && decision.BranchID != 0 {
		decision.BranchIDs = []int64{decision.BranchID}
	}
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
	price := talk("Во сколько мне это обойдётся?", pilotDecision{PriceOnly: true})
	if state.OfferID != initial.State.OfferID || state.Step != initial.State.Step || !strings.Contains(price.Reply, "2500") ||
		slices.ContainsFunc(price.Events, func(event pilotEvent) bool {
			return event.Component == "master-directory-read" || event.Component == "slot-search"
		}) {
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

func TestPilotPriceAndUnavailableMasterInReplay(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	model := scriptedPilotModel{decision: pilotDecision{
		Intent: "intent_booking_create", BranchID: 1, ServiceID: 1,
		MasterLevel: "top", Date: "2026-12-30", Time: "16:00",
	}}
	priceModel := model
	priceModel.decision.PriceOnly = true
	price := pilotRun(context.Background(), pilotFixture{}, priceModel, pilotState{}, "Какой бюджет заложить на эту услугу?", pilotID(), now, false)
	if price.DraftFailed || price.ReplyActionLabel() != "Сообщить стоимость" || !strings.Contains(price.Reply, "2500 ₽") {
		t.Fatalf("expected catalog price in replay: %+v", price)
	}
	unavailable := pilotRun(context.Background(), pilotFixture{}, model, pilotState{}, "Хочу к топ-мастеру", pilotID(), now, false)
	if unavailable.DraftFailed || unavailable.Reply != "Поискать запись к другим мастерам?" {
		t.Fatalf("expected a valid unavailable-master draft: %+v", unavailable)
	}
	if draftTimesMatch("Могу предложить 16:00 и 18:30", []string{"18:30"}) {
		t.Fatal("an offer with an unverified clock must be rejected")
	}
}

type unverifiedTimeDraft struct{ scriptedPilotModel }

func (m unverifiedTimeDraft) Draft(ctx context.Context, in pilotDraftInput) (string, pilotUsage, error) {
	return "На какую услугу хотите записаться на 17:30?", pilotUsage{}, nil
}

func TestServiceDraftTimeRecovery(t *testing.T) {
	now := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	model := unverifiedTimeDraft{scriptedPilotModel{decision: pilotDecision{
		Intent: "intent_booking_create", BranchID: 1, Date: "2026-12-19", Time: "17:30",
		RequestedService: "Стрижка, выпрямление и окрашивание по фото",
	}}}
	for _, debug := range []bool{false, true} {
		turn := pilotRun(context.Background(), pilotFixture{}, model, pilotState{}, "Вот на эту дату можно на 17:30?", pilotID(), now, debug)
		if turn.DraftFailed || turn.Reply != pilotPrompt("clarify_visit_services") || turn.Reply == "" ||
			turn.State.Step != "service" || turn.State.Date != "2026-12-19" || turn.State.PreferredTime != "17:30" ||
			turn.State.OfferID != "" || strings.Contains(turn.Reply, "17:30") {
			t.Fatalf("step=%s reply=%q date=%s time=%s", turn.State.Step, turn.Reply, turn.State.Date, turn.State.PreferredTime)
		}
		if !slices.ContainsFunc(turn.Events, func(e pilotEvent) bool {
			return e.Result == "error" && e.Detail == "ask_service · draft_time_mismatch"
		}) {
			t.Fatal("missing validation error")
		}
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
	for i, heading := range []string{"Orchestrator · Начало обработки", "Orchestrator · Начало обработки", "orchestrator-dispatch", "Orchestrator · Выбор сценария", "Router · Выбор сценария", "Orchestrator · Выбор сценария", "orchestrator-dispatch", "Handoff · Причина передачи оператору", "Orchestrator · Решение сценария"} {
		if i >= len(turn.Events) || turn.Events[i].DebugHeading() != heading {
			t.Fatalf("expected %q at event %d, got %+v", heading, i, turn.Events)
		}
	}
}

func TestPilotNoReplyUsesRouterAndPreservesBooking(t *testing.T) {
	previous := pilotState{Intent: "intent_booking_create", Step: "confirmation", Pending: []string{"confirmation"}, ExpectedAnswerFor: "confirmation"}
	model := scriptedPilotModel{decision: pilotDecision{Intent: "no_reply"}, failDraft: true}
	turn := pilotRun(context.Background(), nil, model, previous, "Принято, хорошего дня!", pilotID(), time.Now(), true)
	if !turn.NoReply() || turn.Reply != "" || turn.DraftFailed || turn.State.Step != previous.Step ||
		turn.State.Intent != previous.Intent || turn.State.ExpectedAnswerFor != previous.ExpectedAnswerFor ||
		!slices.Equal(turn.State.Pending, previous.Pending) || turn.State.Version != previous.Version+1 {
		t.Fatalf("unexpected no-reply result: %+v", turn)
	}
	if !slices.ContainsFunc(turn.Events, func(event pilotEvent) bool {
		return event.Component == "router" && event.Result == "ok" && event.Reason == "no_reply"
	}) {
		t.Fatalf("no router decision in trace: %+v", turn.Events)
	}

	actionable := scriptedPilotModel{decision: pilotDecision{Intent: "unknown"}}
	next := pilotRun(context.Background(), nil, actionable, previous, "Спасибо, а можно уточнить?", pilotID(), time.Now(), false)
	if next.NoReply() || next.Reply == "" {
		t.Fatalf("router decision was bypassed: %+v", next)
	}
}

func TestPilotTraceShowsClarificationDecisionBeforeDraft(t *testing.T) {
	model := scriptedPilotModel{decision: pilotDecision{Intent: "unknown"}}
	turn := pilotRun(context.Background(), nil, model, pilotState{}, "Можно спросить?", pilotID(), time.Now(), true)
	var rows []pilotDebugRow
	for _, row := range turn.DebugRows() {
		switch row.Outcome.Reason {
		case "spec_bundle_loaded", "router_spec_rule", "draft_intent_transition":
			continue
		}
		rows = append(rows, row)
	}
	want := []string{
		"Orchestrator · Начало обработки · Контекст подготовлен · Учесть историю и текущий шаг",
		"Orchestrator · Вызываю Router · Определить цель последнего сообщения",
		"Router · Цель обращения не определена",
		"Orchestrator · Уточнить запрос клиента · Роутер не определил цель обращения",
		"Orchestrator · Вызываю Conversation UX · Сформулировать черновик для выбранного действия",
		"Conversation UX · Подготовка ответа · Уточнить запрос клиента",
	}
	if len(rows) != len(want) || turn.DraftFailed || turn.Reply == "" {
		t.Fatalf("unexpected clarification trace: %+v", turn)
	}
	for index, heading := range want {
		if got := rows[index].Heading(); got != heading {
			t.Fatalf("row %d: got %q, want %q", index, got, heading)
		}
	}
}

func TestPilotOffersNearestSlotsInBothBranchesAndChecksSelectedBranch(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 21, 0, 0, 0, zone)
	booking := pilotFixture{}
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_create", BranchIDs: []int64{1, 2}, ServiceID: 1, Nearest: true}}
	offer := pilotRun(context.Background(), booking, model, pilotState{},
		"Ближайшие окна на маникюр на Тверской или Арбате", pilotID(), now, true)
	if offer.State.Handoff != nil || len(offer.State.Options) != 2 || offer.State.Step != "slot" ||
		!strings.Contains(offer.Reply, "Тверская · 11 декабря · 18:30") || !strings.Contains(offer.Reply, "Арбат · 11 декабря · 18:30") {
		t.Fatalf("unexpected offer: %+v", offer)
	}
	encoded, err := json.Marshal(offer.State)
	if err != nil {
		t.Fatal(err)
	}
	var saved pilotState
	if err := json.Unmarshal(encoded, &saved); err != nil {
		t.Fatal(err)
	}
	model.decision = pilotDecision{Intent: "intent_booking_create", Time: "18:30"}
	ambiguous := pilotRun(context.Background(), booking, model, saved, "В 18:30", pilotID(), now.Add(time.Minute), true)
	if ambiguous.State.Selected != nil || !strings.Contains(ambiguous.Reply, pilotPrompt("flexible_offer_question")) ||
		!strings.Contains(ambiguous.Reply, "Тверская") || !strings.Contains(ambiguous.Reply, "Арбат") {
		t.Fatalf("did not disambiguate equal times: %+v", ambiguous)
	}
	model.decision.BranchIDs = []int64{2}
	picked := pilotRun(context.Background(), booking, model, ambiguous.State, "На Арбате в 18:30", pilotID(), now.Add(2*time.Minute), true)
	if picked.State.Selected == nil || picked.State.Branch.ID != 2 || picked.State.Selected.BranchID != 2 ||
		picked.State.Step != "confirmation" || picked.State.Date != "2026-12-11" {
		t.Fatalf("did not bind selected slot to the correct branch: %+v", picked)
	}
	model.decision = pilotDecision{Intent: "intent_booking_create", Confirm: true}
	confirmed := pilotRun(context.Background(), booking, model, picked.State, "Подтверждаю", pilotID(), now.Add(3*time.Minute), true)
	if confirmed.State.ConfirmedOfferID != picked.State.OfferID || confirmed.State.Branch.ID != 2 {
		t.Fatalf("did not confirm the same branch and offer: %+v", confirmed)
	}
}

func TestPilotSearchesFromFirstAllowedDateAndClarifiesMissingMonth(t *testing.T) {
	zone, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, zone)
	ctx := context.Background()
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_create", BranchIDs: []int64{1, 2}, ServiceID: 1, DateFrom: "2026-12-24", After: "19:00"}}
	turn := pilotRun(ctx, pilotFixture{}, model, pilotState{}, "После 23 декабря, после 19:00", pilotID(), now, true)
	if turn.State.Handoff != nil || len(turn.State.Options) != 2 || turn.State.DateFrom != "2026-12-24" {
		t.Fatalf("unexpected date-range outcome: %+v", turn)
	}
	for _, slot := range turn.State.Options {
		if slot.StartAt.Format(time.DateOnly) != "2026-12-24" || slot.StartAt.Format("15:04") != "19:00" {
			t.Fatalf("unexpected date or time for slot: %+v", slot)
		}
	}
	model.decision = pilotDecision{Intent: "intent_booking_create", DateNeedsClarification: true}
	clarify := pilotRun(ctx, pilotFixture{}, model, turn.State, "После 9 числа есть запись?", pilotID(), now, true)
	if clarify.State.Handoff != nil || clarify.ReplyActionLabel() != "Уточнить месяц" || clarify.State.DateFrom != "" || len(clarify.State.Options) != 0 {
		t.Fatalf("unexpected month clarification: %+v", clarify)
	}
}

func TestPilotCalendarPeriods(t *testing.T) {
	tests := []struct{ month, part, first, last string }{
		{"2026-12", "end", "2026-12-25", "2026-12-31"},
		{"2028-02", "end", "2028-02-23", "2028-02-29"},
		{"2026-06", "start", "2026-06-01", "2026-06-07"},
		{"2027-01", "middle", "2027-01-10", "2027-01-20"},
		{"2026-11", "whole", "2026-11-01", "2026-11-30"},
	}
	for _, tc := range tests {
		t.Run(tc.month+"/"+tc.part, func(t *testing.T) {
			d := pilotDecision{Month: tc.month, MonthPart: tc.part}
			if err := expandPilotMonth(&d); err != nil || d.DateFrom != tc.first || d.DateTo != tc.last {
				t.Fatalf("unexpected period: %+v, %v", d, err)
			}
		})
	}
}

func TestPilotResolvesOrdinalFromContextOrCurrentMonth(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		message        string
		history        []dialogPreviewLine
		date, from, to string
		unresolved     bool
	}{
		{message: "Запишите на 14ое число", history: []dialogPreviewLine{{Role: "operator", Text: "Есть время 14 декабря и 15 декабря."}, {Role: "operator", Text: "14 декабря к вечеру."}}, date: "2026-12-14"},
		{message: "Подойдёт 19-е", date: "2026-12-19"},
		{message: "Что есть после 23 числа?", from: "2026-12-24"},
		{message: "До 23 числа", to: "2026-12-22"},
		{message: "На 14-е число", history: []dialogPreviewLine{{Role: "operator", Text: "14 декабря или 14 января"}}, unresolved: true},
		{message: "На 9-е число", unresolved: true},
		{message: "В середине февраля", unresolved: true},
		{message: "На 14-е или 16-е", unresolved: true},
	}
	for _, tc := range tests {
		t.Run(tc.message, func(t *testing.T) {
			ctx := context.WithValue(context.Background(), dialogPreviewContextKey{}, tc.history)
			result := pilotDecision{DateNeedsClarification: true}
			resolvePilotDay(ctx, pilotModelInput{Now: now, Message: tc.message}, &result, func(point string, facts map[string]bool) string {
				return selectBookingDecision(activeSpecBundle.bookingDecisions[point], facts).Action
			})
			if result.DateNeedsClarification != tc.unresolved || result.Date != tc.date ||
				result.DateFrom != tc.from || result.DateTo != tc.to {
				t.Fatalf("unexpected normalization: %+v", result)
			}
		})
	}
}

type emptyPeriodBooking struct {
	pilotFixture
	dates []string
}

func (b *emptyPeriodBooking) SearchAvailableSlots(_ context.Context, query BookingSlotQuery) ([]BookingSlot, error) {
	b.dates = append(b.dates, query.Date)
	return nil, nil
}

func TestPilotSearchStaysInsideMonthPeriodAndDoesNotAskForKnownMonth(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	booking := &emptyPeriodBooking{}
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_create", BranchIDs: []int64{1}, ServiceID: 1, Month: "2026-12", MonthPart: "end"}}
	turn := pilotRun(context.Background(), booking, model, pilotState{}, "В последних числах декабря", pilotID(), now, true)
	if turn.State.Handoff != nil || len(booking.dates) != 7 || booking.dates[0] != "2026-12-25" ||
		booking.dates[6] != "2026-12-31" || !strings.Contains(turn.Reply, "В проверенном диапазоне") {
		t.Fatalf("unexpected period search: dates=%v, turn=%+v", booking.dates, turn)
	}
	model.decision = pilotDecision{Intent: "intent_booking_create", DateNeedsClarification: true}
	turn = pilotRun(context.Background(), booking, model, pilotState{}, "В августе", pilotID(), now, true)
	if turn.ReplyActionLabel() != "Уточнить числа" || !strings.Contains(turn.Reply, "Какие числа") {
		t.Fatalf("asked for an already supplied month: %+v", turn)
	}
}

func TestPilotUsesContextDateWithoutChangingNewBookingParameters(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	history := []dialogPreviewLine{
		{Role: "operator", Text: "Есть время 14 декабря в другом филиале."},
		{Role: "operator", Text: "14 декабря можно на другую услугу."},
	}
	ctx := context.WithValue(context.Background(), dialogPreviewContextKey{}, history)
	model := scriptedPilotModel{decision: pilotDecision{
		Intent: "intent_booking_create", BranchIDs: []int64{2}, ServiceID: 1, DateNeedsClarification: true,
	}}
	turn := pilotRun(ctx, pilotFixture{}, model, pilotState{},
		"Можно на 14ое число на Арбате на маникюр?", pilotID(), now, true)
	if turn.State.Handoff != nil || turn.State.Date != "2026-12-14" || turn.State.Branch.ID != 2 ||
		turn.State.Service.ID != 1 || turn.ReplyActionLabel() != "Предложить свободное время" {
		t.Fatalf("unexpected contextual booking: %+v", turn)
	}
	for _, event := range turn.Events {
		if event.Why == "В истории указан тот же день и один месяц" {
			return
		}
	}
	t.Fatal("debug trace did not record the contextual date decision")
}

func TestPilotFollowsOutboundBookingProposal(t *testing.T) {
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	ctx := context.WithValue(context.Background(), dialogPreviewContextKey{}, []dialogPreviewLine{
		{Role: "client", Text: "Есть маникюр завтра?"},
		{Role: "operator", Text: "Есть завтра в 18:30 во втором филиале."},
	})
	model := scriptedPilotModel{decision: pilotDecision{
		Intent: "intent_booking_create", BranchID: 2, ServiceID: 1,
		Date: "2026-12-08", After: "18:30", AfterExclusive: true, Alternative: true,
	}}
	turn := pilotRun(ctx, pilotFixture{}, model, pilotState{}, "А есть немного позже?", pilotID(), now, true)
	if turn.State.Branch.ID != 2 || turn.State.Service.ID != 1 || turn.State.Date != "2026-12-08" ||
		len(turn.State.Options) != 1 || turn.Reply != "19:00" || turn.State.ConfirmedOfferID != "" {
		t.Fatalf("unexpected continuation: %+v", turn)
	}
}

func TestPilotAsksServiceBeforeBranch(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_create"}}
	first := pilotRun(context.Background(), pilotFixture{}, model, pilotState{}, "Хочу записаться", pilotID(), now, false)
	if first.State.Step != "service" || first.Reply == "" {
		t.Fatalf("expected service question, got %+v", first)
	}
	model.decision.RequestedService = "маникюр"
	second := pilotRun(context.Background(), pilotFixture{}, model, first.State, "Маникюр", pilotID(), now, false)
	if second.State.Step != "branch" || second.State.RequestedService != "маникюр" || second.Reply == "" {
		t.Fatalf("expected branch question after service, got %+v", second)
	}
}

type branchInformationFixture struct{ pilotFixture }

func (branchInformationFixture) GetBranches(context.Context) ([]BookingBranch, error) {
	return []BookingBranch{{ID: 2, Name: "Арбат", Address: "Арбат, 1", Hours: "ежедневно с 10:00 до 20:00"}}, nil
}

func (branchInformationFixture) SearchAvailableSlots(context.Context, BookingSlotQuery) ([]BookingSlot, error) {
	panic("information scenario must not call slot search")
}

func TestPilotBranchInformationUsesDirectory(t *testing.T) {
	model := scriptedPilotModel{decision: pilotDecision{
		Intent:            "intent_branch_hours",
		BranchIDs:         []int64{2},
		BranchInformation: pilotBranchInformation{AddressRequested: true, HoursRequested: true},
	}}
	previous := pilotState{Intent: "intent_booking_create", Date: "2026-12-13", Step: "date"}
	turn := pilotRun(context.Background(), branchInformationFixture{}, model, previous,
		"Где вы и до скольки работаете?", pilotID(), time.Now(), false)
	if turn.Reply != "Арбат — Арбат, 1 — ежедневно с 10:00 до 20:00" || turn.State.Intent != previous.Intent || turn.State.Date != previous.Date {
		t.Fatalf("unexpected branch information: %+v", turn)
	}
	model.decision.BranchInformation.SpecialScheduleOrAccessIssue = true
	turn = pilotRun(context.Background(), branchInformationFixture{}, model, previous,
		"А в праздники?", pilotID(), time.Now(), false)
	if turn.State.Handoff == nil || turn.Reply != "" {
		t.Fatalf("unverified special opening hours: %+v", turn)
	}
}

func TestPilotConsultationUsesCatalogAndHandsOffMedia(t *testing.T) {
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_consultation", BranchIDs: []int64{2}, ServiceID: 1,
		Consultation: pilotConsultation{PriceRequested: true, DurationRequested: true}}}
	msg := "Сколько стоит и длится маникюр на Арбате?"
	turn := pilotRun(context.Background(), branchInformationFixture{}, model, pilotState{}, msg, pilotID(), time.Now(), false)
	if turn.Reply != "Арбат — Маникюр — 2500 ₽ — 60 мин." || turn.State.Handoff != nil {
		t.Fatalf("unexpected consultation: %+v", turn)
	}
	ctx := context.WithValue(context.Background(), pilotAttachmentContextKey{}, true)
	turn = pilotRun(ctx, branchInformationFixture{}, model, pilotState{}, msg, pilotID(), time.Now(), false)
	if turn.State.Handoff == nil || turn.State.Handoff.Reason != "consultation_media_requires_human_assessment_mvp" || turn.Reply != "" {
		t.Fatalf("unexpected media consultation: %+v", turn)
	}
}

func TestPilotComplaintContextAndEscalation(t *testing.T) {
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_complaint_postservice",
		Complaint: pilotComplaint{Severity: "standard", MissingVisitContext: true}}}
	first := pilotRun(context.Background(), pilotFixture{}, model, pilotState{},
		"Стрижка мне не понравилась", pilotID(), time.Now(), false)
	if first.State.Step != "complaint_context" || first.Reply == "" || first.State.Handoff != nil {
		t.Fatalf("unexpected complaint question: %+v", first)
	}
	second := pilotRun(context.Background(), pilotFixture{}, model, first.State,
		"Вчера", pilotID(), time.Now(), false)
	if second.State.Handoff == nil || second.State.Handoff.Severity != "standard" || second.Reply != "" {
		t.Fatalf("unexpected repeated complaint question: %+v", second)
	}
	model.decision.Complaint.Severity = "urgent_health"
	urgent := pilotRun(context.Background(), pilotFixture{}, model, pilotState{},
		"Сильная реакция после процедуры", pilotID(), time.Now(), false)
	if urgent.State.Handoff == nil || urgent.State.Handoff.Severity != "urgent_health" || urgent.Reply != "" {
		t.Fatalf("unexpected urgent complaint handling: %+v", urgent)
	}
}

type appointmentLookupFixture struct {
	pilotFixture
	Booking
	appointment BookingAppointment
	calls       int
}

// Explicit overrides avoid promoting the fixture catalog and full adapter through the same depth.
func (a *appointmentLookupFixture) GetBranches(ctx context.Context) ([]BookingBranch, error) {
	return a.pilotFixture.GetBranches(ctx)
}
func (a *appointmentLookupFixture) GetServices(ctx context.Context, branch int64) ([]BookingService, error) {
	return a.pilotFixture.GetServices(ctx, branch)
}
func (a *appointmentLookupFixture) GetMasters(ctx context.Context, branch, service int64) ([]BookingMaster, error) {
	return a.pilotFixture.GetMasters(ctx, branch, service)
}
func (a *appointmentLookupFixture) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	panic("appointment check must not look for open slots")
}
func (a *appointmentLookupFixture) GetAppointments(_ context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	a.calls++
	if q.BranchID != 2 || q.Phone != "79991234567" {
		return nil, errors.New("unexpected lookup scope")
	}
	return []BookingAppointment{a.appointment}, nil
}

func TestPilotAppointmentLookupIsScoped(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	catalog := &appointmentLookupFixture{appointment: BookingAppointment{
		BranchID: 2, StartAt: now.Add(time.Hour), MasterName: "Анна",
	}}
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_appointment_check", BranchIDs: []int64{2},
		AppointmentRequest: pilotAppointmentRequest{Mode: "current", Fact: "master"}}}
	first := pilotRun(context.Background(), catalog, model, pilotState{},
		"К кому я записана на Арбате?", pilotID(), now, false)
	if first.State.Step != "appointment_identity" || first.Reply == "" || catalog.calls != 0 {
		t.Fatalf("read without phone: %+v", first)
	}
	ctx := context.WithValue(context.Background(), pilotPhoneContextKey{}, singlePilotPhone("+7 (999) 123-45-67"))
	second := pilotRun(ctx, catalog, model, first.State, "[phone]", pilotID(), now, false)
	if second.Reply != "Анна" || catalog.calls != 1 || strings.Contains(fmt.Sprint(second), "79991234567") {
		t.Fatalf("unexpected scoped appointment: %+v", second)
	}
	model.decision.AppointmentRequest.Mode = "unsupported"
	third := pilotRun(ctx, catalog, model, first.State, "Это номер подруги", pilotID(), now, false)
	if third.State.Handoff == nil || third.Reply != "" || catalog.calls != 1 {
		t.Fatalf("third party lookup: %+v", third)
	}
}

type mutationLookupFixture struct {
	*appointmentLookupFixture
	searches int
}

func (a *mutationLookupFixture) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	a.searches++
	if q.BranchID != 2 || q.MasterID != 1 || q.ServiceID != 1 || q.Date != "2026-12-14" {
		return nil, errors.New("unexpected replacement search scope")
	}
	return a.pilotFixture.SearchAvailableSlots(ctx, q)
}

func TestPilotPreparesMutationsWithoutWrites(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	catalog := &mutationLookupFixture{appointmentLookupFixture: &appointmentLookupFixture{appointment: BookingAppointment{
		BranchID: 2, StartAt: now.Add(time.Hour), MasterID: 1, Services: []BookingService{{ID: 1}},
	}}}
	ctx := context.WithValue(context.Background(), pilotPhoneContextKey{}, "79991234567")
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_cancel", BranchIDs: []int64{2},
		AppointmentRequest: pilotAppointmentRequest{Mode: "current", Fact: "general", MutationSupported: true}}}
	cancel := pilotRun(ctx, catalog, model, pilotState{}, "Отмените запись", pilotID(), now, false)
	if cancel.State.Handoff == nil || !strings.Contains(cancel.State.Handoff.Summary, "Запрос на отмену") || cancel.Reply != "" || catalog.searches != 0 {
		t.Fatalf("unexpected cancellation preparation: %+v", cancel)
	}
	model.decision.Intent = "intent_booking_reschedule"
	model.decision.AppointmentRequest.TargetDate = "2026-12-14"
	move := pilotRun(ctx, catalog, model, pilotState{}, "Перенесите запись на 14 декабря", pilotID(), now, false)
	if move.State.Handoff == nil || !strings.Contains(move.State.Handoff.Summary, "Найдены окна") || move.Reply != "" || catalog.searches != 1 {
		t.Fatalf("unexpected reschedule preparation: %+v", move)
	}
}

func TestPilotPromoAndLoyaltyRequireAuthoritativeFacts(t *testing.T) {
	now := time.Now()
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_promo_welcome", GeneralWelcomeQuestion: true}}
	turn := pilotRun(context.Background(), pilotFixture{}, model, pilotState{},
		"Как работает Welcome?", pilotID(), now, false)
	if turn.Reply != pilotPrompt("welcome_explanation") || turn.State.Handoff != nil {
		t.Fatalf("unexpected general welcome reply: %+v", turn)
	}
	for _, intent := range []string{"intent_promo_welcome", "intent_loyalty_samosale"} {
		model.decision = pilotDecision{Intent: intent}
		turn = pilotRun(context.Background(), pilotFixture{}, model, pilotState{}, "Проверьте мои условия", pilotID(), now, false)
		if turn.State.Handoff == nil || turn.Reply != "" {
			t.Fatalf("unverified promo or loyalty reply: %+v", turn)
		}
	}
}

func TestFlexibleOffersFollowRankingSpec(t *testing.T) {
	slots := []BookingSlot{{BranchID: 1}, {BranchID: 1}, {BranchID: 2}}
	configured := selectFlexibleOfferSlots(slots, 2, activeSpecBundle.flexibleRanking)
	if len(configured) != 2 || configured[1].BranchID != 2 {
		t.Fatalf("expected one slot per branch, got %+v", configured)
	}
	earliest := selectFlexibleOfferSlots(slots, 2, "earliest")
	if len(earliest) != 2 || earliest[1].BranchID != 1 {
		t.Fatalf("expected two earliest slots, got %+v", earliest)
	}
}

func TestPilotVisitGroupingPreservesDistinctVisitsAndMasterAmbiguity(t *testing.T) {
	now := time.Now()
	result := groupPilotVisits([]BookingAppointment{
		{VisitID: 1, StartAt: now, MasterID: 11, MasterName: "Анна", Services: []BookingService{{ID: 1}}},
		{VisitID: 2, StartAt: now, MasterID: 11, MasterName: "Анна", Services: []BookingService{{ID: 1}}},
		{VisitID: 1, StartAt: now, MasterID: 12, MasterName: "Ирина", Services: []BookingService{{ID: 2}}},
		{StartAt: now}, {StartAt: now},
	})
	if len(result) != 4 || len(result[0].Services) != 2 || result[0].MasterName != "" || result[1].VisitID != 2 {
		t.Fatalf("unexpected grouped history: %+v", result)
	}
}

func TestPilotVisitOrdinalRejectsTiesAndIncompleteHistory(t *testing.T) {
	now := time.Now()
	items := []BookingAppointment{{StartAt: now}, {StartAt: now.Add(-time.Hour)}, {StartAt: now.Add(-2 * time.Hour)}}
	if index, tie := pilotVisitOrdinal(items, 2); index != 1 || tie {
		t.Fatalf("unexpected second visit: index=%d tie=%v", index, tie)
	}
	items[2].StartAt = items[1].StartAt
	if index, tie := pilotVisitOrdinal(items, 2); index != 1 || !tie {
		t.Fatalf("expected ambiguity: index=%d tie=%v", index, tie)
	}
	if index, _ := pilotVisitOrdinal(items, 4); index != -1 {
		t.Fatalf("accepted out-of-range ordinal: %d", index)
	}
}

func TestPilotHistoryFiltersBeforeOrdinal(t *testing.T) {
	now := time.Now()
	items := []BookingAppointment{
		{StartAt: now, MasterName: "Анна", Services: []BookingService{{Name: "Стрижка"}}},
		{StartAt: now.Add(-time.Hour), MasterName: "Анна", Services: []BookingService{{Name: "Маникюр"}}},
		{StartAt: now.Add(-2 * time.Hour), MasterName: "Ирина", Services: []BookingService{{Name: "Маникюр"}}},
		{StartAt: now.Add(-3 * time.Hour), MasterName: "Анна", Services: []BookingService{{Name: "Маникюр"}}},
	}
	request := pilotAppointmentRequest{Mode: "last_visit", ServiceFilter: "маникюр", MasterFilter: "Анна"}
	items = slices.DeleteFunc(items, func(item BookingAppointment) bool { return !pilotVisitMatchesFilters(item, request) })
	if index, tie := pilotVisitOrdinal(items, 2); index != 1 || tie || !items[index].StartAt.Equal(now.Add(-3*time.Hour)) {
		t.Fatalf("unexpected second visit after filtering: %+v", items)
	}
	ranged := pilotDecision{AppointmentRequest: request, DateFrom: "2026-12-01", DateTo: "2026-12-12"}
	if !pilotHistoryFiltersAllowed(ranged) {
		t.Fatal("configured history filters rejected")
	}
	ranged.DateTo = ""
	if pilotHistoryFiltersAllowed(ranged) {
		t.Fatal("unbounded period accepted")
	}
}

func TestPilotHistoryGroupUsesVerifiedCategoryAndDetectsGaps(t *testing.T) {
	catalog := []BookingService{{ID: 1, CategoryID: 10, Category: "Ногти"}, {ID: 2, CategoryID: 20, Category: "Волосы"}}
	items := []BookingAppointment{
		{ID: 1, Services: []BookingService{{ID: 1}}},
		{ID: 2, Services: []BookingService{{ID: 99, CategoryID: 10}}},
		{ID: 3, Services: []BookingService{{ID: 2}}},
	}
	found, resolved, complete := pilotHistoryGroupMatches(items, catalog, "ногти", "")
	if !resolved || !complete || len(found) != 2 || found[0].ID != 1 || found[1].ID != 2 {
		t.Fatalf("unexpected verified group matches: %+v", found)
	}
	items = append(items, BookingAppointment{ID: 4, Services: []BookingService{{ID: 88}}})
	if _, resolved, complete = pilotHistoryGroupMatches(items, catalog, "ногти", ""); !resolved || complete {
		t.Fatal("incomplete category coverage accepted")
	}
}

func TestPilotTurnUsesPublishedRuleOrder(t *testing.T) {
	original := activeSpecBundle
	t.Cleanup(func() { activeSpecBundle = original })
	source := strings.ReplaceAll(original.Sources[transitionSpecPath], "\r\n", "\n")
	price := "    - id: price_only\n      all: [price_requested, offer_unchanged, step_unchanged, no_new_date, no_new_time, no_new_time_bound, no_confirmation]\n      action: answer_price"
	date := "    - {id: date_missing, all: [date_missing], action: ask_date}"
	if !strings.Contains(source, price+"\n"+date) {
		t.Fatal("expected adjacent price and date rules")
	}
	state := pilotState{Intent: "intent_booking_create", Branch: BookingBranch{ID: 1}, Service: BookingService{ID: 1}, Step: "date"}
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_create", Secondary: []string{"intent_consultation"}}}
	for _, test := range []struct{ source, version, action, fact string }{
		{source, "original", "answer_price", "price_only"},
		{strings.Replace(source, price, "    - {id: price_without_date, all: [price_requested, date_missing], action: ask_date}\n"+price, 1),
			"added", "ask_date", "price_without_date"},
		{strings.Replace(source, price+"\n"+date, date+"\n"+price, 1), "modified", "ask_date", "date_missing"},
	} {
		sources := make(map[string]string, len(original.Sources))
		for path, document := range original.Sources {
			sources[path] = document
		}
		sources[transitionSpecPath] = test.source
		bundle, err := compileSpecBundle(specBundle{Sources: sources, SHA256: test.version})
		if err != nil {
			t.Fatal(err)
		}
		activeSpecBundle = bundle
		turn := pilotRun(context.Background(), pilotFixture{}, model, state, "И ещё хотелось бы узнать стоимость", "fixed-trace", time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC), true)
		if turn.Reply == "" || !slices.ContainsFunc(turn.Events, func(event pilotEvent) bool {
			return event.Component == "orchestrator-route" && event.Reason == test.action &&
				event.Detail == draftBookingDecisionsRuleID+".before_search · "+test.fact
		}) || !slices.ContainsFunc(turn.Events, func(event pilotEvent) bool {
			return event.Reason == "spec_bundle_loaded" && strings.Contains(event.Detail, test.version)
		}) {
			t.Fatalf("missing response or selected rule %s: %+v", test.action, turn)
		}
	}
}

func TestPilotHistoryReportsSafeValidationReason(t *testing.T) {
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_appointment_check", BranchIDs: []int64{999},
		AppointmentRequest: pilotAppointmentRequest{Mode: "last_visit", Fact: "master"}}}
	catalog := &appointmentLookupFixture{}
	turn := pilotRun(context.Background(), catalog, model, pilotState{},
		"К кому я ходила?", "synthetic-validation", time.Now(), true)
	if catalog.calls != 0 || turn.State.Handoff == nil || !slices.ContainsFunc(turn.Events, func(event pilotEvent) bool {
		return event.Component == "booking-extraction" && event.Result == "error" &&
			event.Detail == "appointment_scope_checked · branch_outside_catalog"
	}) {
		t.Fatalf("unexpected validation trace: %+v", turn)
	}
}

func TestPilotHistoryUsesIdentityRuleOrder(t *testing.T) {
	original := activeSpecBundle
	t.Cleanup(func() { activeSpecBundle = original })
	source := strings.ReplaceAll(original.Sources[transitionSpecPath], "\r\n", "\n")
	phone := "    - {id: identity_missing, all: [identity_missing], action: ask_appointment_phone}"
	branch := "    - {id: branch_unresolved, all: [branch_unresolved], action: handoff}"
	if !strings.Contains(source, phone+"\n"+branch) {
		t.Fatal("expected adjacent history rules")
	}
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_appointment_check",
		AppointmentRequest: pilotAppointmentRequest{Mode: "last_visit", Fact: "master"}}}
	catalog := &appointmentLookupFixture{}
	for _, test := range []struct{ source, action, fact string }{
		{source, "ask_appointment_phone", "identity_missing"},
		{strings.Replace(source, phone+"\n"+branch, branch+"\n"+phone, 1), "handoff", "branch_unresolved"},
	} {
		sources := make(map[string]string, len(original.Sources))
		for path, document := range original.Sources {
			sources[path] = document
		}
		sources[transitionSpecPath] = test.source
		bundle, err := compileSpecBundle(specBundle{Sources: sources})
		if err != nil {
			t.Fatal(err)
		}
		activeSpecBundle = bundle
		turn := pilotRun(context.Background(), catalog, model, pilotState{},
			"К кому я ходила?", "synthetic-order", time.Now(), true)
		if catalog.calls != 0 || (turn.Reply == "") != (test.action == "handoff") ||
			!slices.ContainsFunc(turn.Events, func(event pilotEvent) bool {
				return event.Reason == test.action && event.Detail == draftBookingDecisionsRuleID+".appointment_lookup_scope · "+test.fact
			}) {
			t.Fatalf("unexpected YAML behavior: %+v", turn)
		}
	}
}

type cancellationLookupFixture struct {
	*appointmentLookupFixture
	items []BookingAppointment
}

func (c *cancellationLookupFixture) GetAppointments(_ context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	c.calls++
	if q.Phone != "79991234567" || q.BranchID != 2 {
		return nil, errors.New("unexpected cancellation scope")
	}
	return slices.Clone(c.items), nil
}

func TestPilotCancellationClarifiesThenRechecks(t *testing.T) {
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	catalog := &cancellationLookupFixture{appointmentLookupFixture: &appointmentLookupFixture{}, items: []BookingAppointment{
		{BranchID: 2, StartAt: now.Add(time.Hour)}, {BranchID: 2, StartAt: now.Add(2 * time.Hour)},
	}}
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_cancel", BranchIDs: []int64{2},
		AppointmentRequest: pilotAppointmentRequest{Mode: "current", Fact: "general", MutationSupported: true}}}
	ctx := context.WithValue(context.Background(), pilotPhoneContextKey{}, "79991234567")
	first := pilotRun(ctx, catalog, model, pilotState{}, "Отмените запись", "synthetic-cancel", now, true)
	if first.State.Step != "cancel_choice" || first.Reply == "" || catalog.calls != 1 {
		t.Fatalf("unexpected first turn: %+v", first)
	}
	first.State.CancelQuestionSource = "test-inbound"
	first.State.CancelQuestionHash = previewReplyHash(first.Reply)
	encoded, err := json.Marshal(first.State)
	if err != nil {
		t.Fatal(err)
	}
	messages := []dialogMessage{{Local: "test-inbound", Text: "+79991234567"}, {Outgoing: true, Text: first.Reply}, {Text: "На 14:00"}}
	previous, phone := previewCancellationContinuation(encoded, messages)
	if phone != "79991234567" || previous.Step != "cancel_choice" {
		t.Fatal("could not restore the linked cancellation clarification")
	}
	messages[1].Text = "Несвязанный вопрос"
	if _, phone := previewCancellationContinuation(encoded, messages); phone != "" {
		t.Fatal("used a phone from an unrelated reply")
	}
	model.decision.BranchIDs = nil
	model.decision.Time = "14:00"
	ctx = context.WithValue(context.Background(), pilotCancelPhoneContextKey{}, phone)
	second := pilotRun(ctx, catalog, model, previous, "На 14:00", "synthetic-cancel-recheck", now, true)
	if catalog.calls != 2 || second.State.Handoff == nil || !strings.Contains(second.State.Handoff.Summary, "14:00") || second.Reply != "" {
		t.Fatalf("unexpected cancellation recheck: %+v", second)
	}
}

func TestPilotScenariosFollowYamlEntryActions(t *testing.T) {
	original := activeSpecBundle
	t.Cleanup(func() { activeSpecBundle = original })
	source := original.Sources[transitionSpecPath]
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		intent, action string
		decision       pilotDecision
		catalog        BookingCatalog
		wantReply      string
	}{
		{"intent_branch_hours", "read_branch_information", pilotDecision{BranchIDs: []int64{2},
			BranchInformation: pilotBranchInformation{AddressRequested: true}}, branchInformationFixture{}, "Арбат, 1"},
		{"intent_consultation", "read_service_information", pilotDecision{BranchIDs: []int64{2}, ServiceID: 1,
			Consultation: pilotConsultation{PriceRequested: true}}, branchInformationFixture{}, "2500 ₽"},
		{"intent_complaint_postservice", "triage_complaint", pilotDecision{
			Complaint: pilotComplaint{Severity: "standard", MissingVisitContext: true}}, pilotFixture{}, pilotPrompt("complaint_context_question")},
		{"intent_booking_cancel", "prepare_cancel", pilotDecision{BranchIDs: []int64{2},
			AppointmentRequest: pilotAppointmentRequest{Mode: "current", Fact: "general", MutationSupported: true}},
			&appointmentLookupFixture{appointment: BookingAppointment{BranchID: 2, StartAt: now.Add(time.Hour)}}, "Запрос на отмену записи в филиале"},
	} {
		t.Run(test.intent, func(t *testing.T) {
			ctx := context.WithValue(context.Background(), pilotPhoneContextKey{}, "79991234567")
			test.decision.Intent = test.intent
			model := scriptedPilotModel{decision: test.decision}
			for _, action := range []string{test.action, "handoff"} {
				sources := make(map[string]string, len(original.Sources))
				for path, document := range original.Sources {
					sources[path] = document
				}
				line := "    " + test.intent + ": "
				sources[transitionSpecPath] = strings.Replace(source, line+test.action, line+action, 1)
				bundle, err := compileSpecBundle(specBundle{Sources: sources})
				if err != nil {
					t.Fatal(err)
				}
				activeSpecBundle = bundle
				turn := pilotRun(ctx, test.catalog, model, pilotState{}, "Синтетический запрос", "same-trace", now, true)
				result := turn.Reply
				if turn.State.Handoff != nil {
					result += turn.State.Handoff.Summary
				}
				if strings.Contains(result, test.wantReply) != (action == test.action) ||
					!slices.ContainsFunc(turn.Events, func(event pilotEvent) bool {
						return event.Reason == "draft_intent_transition" && event.Detail == draftIntentActionsRuleID+"."+test.intent+" = "+action
					}) {
					t.Fatalf("unexpected action %s: %+v", action, turn)
				}
			}
		})
	}
}

func TestPilotSlotOfferUsesYamlRankingOnSameInput(t *testing.T) {
	original := activeSpecBundle
	t.Cleanup(func() { activeSpecBundle = original })
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	model := scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_create", BranchIDs: []int64{1, 2},
		ServiceID: 1, Date: "2026-12-13"}}
	for _, test := range []struct {
		ranking string
		count   int
	}{{"earliest_per_branch", 2}, {"earliest", 3}} {
		sources := make(map[string]string, len(original.Sources))
		for path, document := range original.Sources {
			sources[path] = document
		}
		sources[slotOfferSpecPath] = strings.Replace(sources[slotOfferSpecPath], "max_offer_options: 2", "max_offer_options: 3", 1)
		sources[slotOfferSpecPath] = strings.Replace(sources[slotOfferSpecPath], "pilot_flexible_ranking: diverse", "pilot_flexible_ranking: "+test.ranking, 1)
		bundle, err := compileSpecBundle(specBundle{Sources: sources})
		if err != nil {
			t.Fatal(err)
		}
		activeSpecBundle = bundle
		turn := pilotRun(context.Background(), pilotFixture{}, model, pilotState{}, "Есть завтра?", "same-trace", now, true)
		if len(turn.State.Options) != test.count || !slices.ContainsFunc(turn.Events, func(event pilotEvent) bool {
			return event.Detail == flexibleRankingRuleID+" = "+test.ranking
		}) {
			t.Fatalf("unexpected ranking %s: %+v", test.ranking, turn)
		}
	}
}
