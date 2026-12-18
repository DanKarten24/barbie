package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

type contextCatalog struct{ botFixture }

func (contextCatalog) GetBranches(context.Context) ([]BookingBranch, error) {
	return []BookingBranch{{ID: 1, Name: "Гоголя, 33", TimeZone: "Europe/Moscow"}, {ID: 2, Name: "Сакко, 16", TimeZone: "Europe/Moscow"}, {ID: 3, Name: "Говорова, 50/1", TimeZone: "Europe/Moscow"}}, nil
}
func (contextCatalog) GetMasters(context.Context, int64, int64) ([]BookingMaster, error) {
	return []BookingMaster{{ID: 1, Name: "Анна", Specialization: "Мастер маникюра"}, {ID: 2, Name: "Елена", Specialization: "ТОП-мастер"}}, nil
}
func (c contextCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	slots, err := c.botFixture.SearchAvailableSlots(ctx, q)
	if err == nil {
		top := slots[0]
		top.MasterID = 2
		top.StartAt = top.StartAt.Add(-time.Hour)
		slots = append([]BookingSlot{top}, slots...)
	}
	return slots, err
}

func TestBookingContextFromActualConversation(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	history := []dialogPreviewLine{
		{"client", "Как записаться на маникюр на конец декабря?"},
		{"operator", "Гоголя 33, Сакко 16 и Говорова 50/1, куда удобнее?"},
		{"client", "гоголя 33"},
		{"client", "Я впервые, видела скидку на первое посещение"},
		{"operator", "С 18 по 31 декабря акция не действует. Бронирование маникюра, педикюра или стрижки 500 рублей."},
		{"client", "хорошо"}, {"client", "давайте"},
		{"operator", "К мастеру или ТОП-мастеру? В каких числах?"},
	}
	ctx := context.WithValue(context.Background(), dialogPreviewContextKey{}, history)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		instruction, payload := req.Messages[0].Content, req.Messages[1].Content
		var reply string
		switch {
		case strings.HasPrefix(instruction, botPrompt("router")):
			reply = `{"Intent":"intent_booking_create"}`
		case strings.HasPrefix(instruction, botPrompt("branch")):
			if !strings.Contains(payload, "гоголя 33") || !strings.Contains(instruction, "ResumeBooking") {
				t.Error("missing history or prompt")
			}
			reply = `{"ResumeBooking":true,"RequestedService":"маникюр","MasterLevel":"standard","DateFrom":"2026-12-21"}`
		case strings.HasPrefix(instruction, botPrompt("service")):
			if !strings.Contains(payload, `"BranchID":1`) || !strings.Contains(payload, `"RequestedService":"маникюр"`) {
				t.Error("service lost branch or wording")
			}
			reply = `{"MatchStatus":"exact","ServiceID":1,"CandidateIDs":[],"RelatedServiceIDs":[],"MissingParameters":[],"MismatchReason":""}`
		case strings.HasPrefix(instruction, botPrompt("master_only")):
			if strings.Contains(instruction, "DateNeedsClarification") {
				t.Error("master selection must not re-extract dates")
			}
			if !strings.Contains(payload, `"MasterLevel":"standard"`) || strings.Contains(payload, "Елена") {
				t.Error("wrong eligible staff")
			}
			reply = `{"MasterID":0}`
		default:
			t.Error("unexpected stage")
			reply = "{}"
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": fullContractReply(t, instruction, reply)}, "finish_reason": "stop"}}})
	}))
	defer server.Close()
	model := polzaModel{config: botModelConfig{Router: "router", Extraction: "extract"}, token: "test", endpoint: server.URL, client: server.Client()}
	turn := botRun(ctx, contextCatalog{}, model, botState{}, "к мастеру, после 20 декабря", botID(), now, true)
	if turn.State.Step != "slot" || len(turn.State.Options) == 0 || !strings.Contains(turn.Reply, "Гоголя, 33") {
		t.Fatalf("expected offer, got %s %s", turn.State.Step, turn.Reply)
	}
	calls, rule, changes, slots := 0, false, false, false
	for _, row := range turn.DebugRows() {
		o := row.Outcome
		for _, call := range row.Calls {
			if call.Model == "" { continue }
			calls++
			if call.ParentStepID != o.StepID || call.Payload.Request == "" || call.Payload.Response == "" || !strings.Contains(call.Payload.ProviderResponse, "finish_reason") {
				t.Fatal("broken LLM trace", call.Index)
			}
		}
		if o.Checkpoint == "booking_branch_default" {
			rule = strings.Contains(o.Payload.Rule, "Выбрано") && strings.Contains(o.Payload.Input, "ResumeBooking") && strings.Contains(o.Payload.Input, "гоголя 33") && strings.Contains(o.Payload.Output, "use_history_choice")
		}
		changes = changes || o.HasChanges && strings.Contains(o.Payload.Changes, "Гоголя")
		slots = slots || o.Component == "slot-search" && strings.Contains(o.Payload.Input, "2026-12-21") && strings.Contains(o.Payload.Output, "Осталось") && strings.Contains(o.Payload.Output, "Мастер не входит")
	}
	if calls != 4 || !rule || !changes || !slots {
		t.Fatalf("trace calls=%d rule=%t changes=%t slots=%t", calls, rule, changes, slots)
	}
	var dates []int
	for _, slot := range turn.State.Options {
		dates=append(dates,slot.StartAt.Day())
		if slot.BranchID != 1 || slot.MasterID != 1 || slot.StartAt.Month()!=time.December {
			t.Fatal(slot)
		}
	}
	if !slices.Equal(slices.Compact(dates),[]int{21,22,20}) || !strings.Contains(turn.Reply,"раньше") {
		t.Fatal(turn.Reply)
	}
}

func TestPreviewRestoresParametersButRequiresSentOffer(t *testing.T) {
	now := time.Now().UTC()
	state := botState{Version: 4, SpecsVersion: botSpecsVersion, Intent: "intent_booking_create", Step: "confirmation", Branch: BookingBranch{ID: 1}, Service: BookingService{ID: 2}, Master: BookingMaster{ID: 4}, After: "17:00", DateFrom: "2026-12-21", DateTo: "2026-12-27", OfferID: "offer", Selected: &BookingSlot{MasterID: 4}, PreviewSource: "1", PreviewReplyHash: previewReplyHash("Подтверждаете?")}
	state.Wishes, state.MasterLevel, state.RequestedMaster = "у окна", "standard", "Анна"
	stored, _ := json.Marshal(state)
	ts := now.Format(time.RFC3339Nano)
	messages := []dialogMessage{{Local: "1", Timestamp: ts, Text: "К Анне"}, {Outgoing: true, Timestamp: ts, Text: "Подтверждаете?"}, {Local: "3", Timestamp: ts, Text: "Да"}}
	saved, _ := previewBookingContext(stored, 4, messages)
	if saved.Selected == nil || saved.Wishes != "у окна" || saved.MasterLevel != "standard" || saved.Master.ID != 4 || saved.DateTo != state.DateTo || saved.After != "17:00" {
		t.Fatal("lost parameters")
	}
	messages[1].Text = "Стоимость 500 рублей"
	saved, _ = previewBookingContext(stored, 4, messages)
	if saved.Selected != nil || saved.OfferID != "" || saved.Step != "" || saved.RequestedMaster != "Анна" || saved.Branch.ID != 1 {
		t.Fatal("unseen draft reused or preferences lost")
	}
	messages[0].Timestamp = now.Add(-8 * 24 * time.Hour).Format(time.RFC3339Nano)
	saved, history := previewBookingContext(stored, 4, messages)
	if saved.Branch.ID != 0 || len(history) != 1 {
		t.Fatal("stale conversation reused")
	}
}

type newBookingModel struct{ scriptedBotModel }

func (m newBookingModel) Route(context.Context, string, botModelInput) (botDecision, botUsage, error) {
	return botDecision{Intent: "intent_booking_create", NewBooking: true}, botUsage{}, nil
}

func TestBookingSideTopicChangeAndReset(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	s := botState{Intent: "intent_booking_create", Step: "date", Branch: BookingBranch{ID: 1}, Service: BookingService{ID: 1}, RequestedService: "маникюр", After: "17:00"}
	s.MasterLevel, s.Wishes = "standard", "у окна"
	run := func(m botModel) botTurn {
		return botRun(context.Background(), botFixture{}, m, s, "запись", botID(), now, false)
	}
	promo := run(scriptedBotModel{decision: botDecision{Intent: "intent_promo_welcome", GeneralWelcomeQuestion: true}})
	if promo.State.Step != "date" || promo.State.Intent != s.Intent || promo.State.Wishes != "у окна" || promo.Reply == "" {
		t.Fatal("promo interrupted booking")
	}
	s = promo.State
	change := run(scriptedBotModel{decision: botDecision{Intent: s.Intent, BranchID: 2, ServiceID: 1, Date: "2026-12-21", ClearTime: true, AnyMaster: true}})
	if change.State.Branch.ID != 2 || change.State.MasterLevel != "" || change.State.After != "" || change.State.Wishes != "у окна" {
		t.Fatalf("change: %+v", change.State)
	}
	fresh := run(newBookingModel{scriptedBotModel{decision: botDecision{Intent: s.Intent}}})
	if fresh.State.Branch.ID != 0 || fresh.State.Wishes != "" || fresh.State.Service.ID != 0 || fresh.State.After != "" {
		t.Fatal("prior task leaked")
	}
	anyBranch := run(scriptedBotModel{decision: botDecision{Intent: s.Intent, AnyBranch: true, ServiceID: 1, Nearest: true}})
	if !slices.Equal(anyBranch.State.BranchChoices, []int64{1, 2}) {
		t.Fatal("did not expand branch scope")
	}
}

type visitContextCatalog struct {
	*appointmentLookupFixture
	fail bool
}

func (c visitContextCatalog) GetVisitHistory(_ context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	c.calls++
	if c.fail {
		return nil, errors.New("lookup failed")
	}
	return []BookingAppointment{{BranchID: q.BranchID, Attendance: 1, StartAt: time.Date(2026, 12, int(q.BranchID), 10, 0, 0, 0, time.UTC)}}, nil
}
func TestRequestedVisitPreference(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	c := visitContextCatalog{appointmentLookupFixture: &appointmentLookupFixture{}}
	model := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", UseLastVisit: true, RequestedService: "маникюр", ServiceID: 1}}
	run := func(ctx context.Context) botTurn {
		return botRun(ctx, c, model, botState{}, "как в прошлый раз", botID(), now, false)
	}
	run(context.Background())
	if c.calls != 0 {
		t.Fatal("read without identity")
	}
	ctx := context.WithValue(context.Background(), botPhoneContextKey{}, "79991234567")
	if turn := run(ctx); turn.State.Branch.ID != 2 || c.calls != 2 {
		t.Fatal("expected most recent visit")
	}
	c.fail = true
	if turn := run(ctx); turn.State.Branch.ID != 0 || !slices.ContainsFunc(turn.Events, func(e botEvent) bool { return e.Component == "visit-history-read" && e.Result == "error" }) {
		t.Fatal("partial result or missing diagnostic")
	}
	model.decision.BranchID = 1
	before := c.calls
	if run(ctx).State.Branch.ID != 1 || c.calls != before {
		t.Fatal("current choice must win")
	}
}

func TestRepeatedPreviewStartsWithPriorParameters(t *testing.T) {
	ts := time.Now().Format(time.RFC3339Nano)
	base := botState{Intent: "intent_booking_create", Branch: BookingBranch{ID: 1}, RequestedService: "маникюр", OfferID: "old"}
	state := botState{Version: 8, SpecsVersion: botSpecsVersion, Intent: base.Intent, PreviewSource: "m", PreviewBase: &base, Branch: BookingBranch{ID: 2}, OfferID: "unsent"}
	stored, _ := json.Marshal(state)
	restored, _ := previewBookingContext(stored, 8, []dialogMessage{{Local: "m", Timestamp: ts}})
	if restored.Branch.ID != 1 || restored.Version != 8 || restored.PreviewBase != nil || restored.OfferID != "" {
		t.Fatal("replayed unsent choice")
	}
}

func TestExactTimeSurvivesBranchQuestion(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	model := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", RequestedService: "маникюр", DateFrom: "2026-12-21", Time: "19:00"}}
	first := botRun(context.Background(), botFixture{}, model, botState{}, "на маникюр с 21 декабря в 19:00", botID(), now, false)
	if first.State.Step != "branch" || first.State.PreferredTime != "19:00" {
		t.Fatal("lost time before branch choice")
	}
	model.decision = botDecision{Intent: "intent_booking_create", BranchID: 1, ServiceID: 1}
	next := botRun(context.Background(), botFixture{}, model, first.State, "На Тверской", botID(), now, false)
	if len(next.State.Options) != 2 || next.State.Options[0].StartAt.Format("02 15:04") != "21 19:00" || next.State.Options[1].StartAt.Format("02 15:04") != "22 19:00" {
		t.Fatalf("expected 19:00, got %v", next.State.Options)
	}
}

type unavailableOrdinalCatalog struct{ botFixture }

func (unavailableOrdinalCatalog) SearchAvailableSlots(context.Context, BookingSlotQuery) ([]BookingSlot,error) {
	return nil, errors.New("private upstream error")
}

func TestOrdinalSelectionAndConsent(t *testing.T) {
	now := time.Date(2026,12,7,9,0,0,0,time.UTC)
	ctx := context.WithValue(t.Context(),draftJobKey{},&draftJob{})
	slots,err := (botFixture{}).SearchAvailableSlots(ctx,BookingSlotQuery{BranchID:1, ServiceID:1,MasterID:1, Date:"2026-12-08"})
	if err != nil { t.Fatal(err) }
	slots[1].StartAt = slots[1].StartAt.AddDate(0,0,1)
	slots[1].EndAt = slots[1].EndAt.AddDate(0,0,1)
	state := botState{Version:1,SpecsVersion:botSpecsVersion,Intent:"intent_booking_create",Step:"slot",OfferID:"sent",OfferAt:now,Options:slots}
	restore := func(s botState, reply, answer string) botState {
		t.Helper()
		ts := now.Format(time.RFC3339Nano)
		s.PreviewSource,s.PreviewReplyHash = "1",previewReplyHash(reply)
		messages := []dialogMessage{{Local:"1",Timestamp:ts},{Outgoing:true,Timestamp:ts,Text:strings.ReplaceAll(reply,"\n"," \r\n")},{Local:"3",Timestamp:ts,Text:answer}}
		raw,_ := json.Marshal(s)
		base,_ := previewBookingContext(raw,s.Version,messages)
		if base.OfferID != s.OfferID { t.Fatal("lost sent offer") }
		raw,_ = json.Marshal(botState{Version:2,SpecsVersion:botSpecsVersion,Intent:s.Intent,PreviewSource:"3",PreviewBase:&base})
		retry,_ := previewBookingContext(raw,2,messages)
		if retry.OfferID != s.OfferID { t.Fatal("lost sent offer on retry") }
		messages[1].Text = "Другое время"
		edited,_ := previewBookingContext(raw,2,messages)
		if edited.OfferID != "" { t.Fatal("accepted edited offer") }
		return retry
	}
	for i, answer := range []string{"1 вариант","вариант 2"} {
		base := restore(state,"8 декабря 18:30\n9 декабря 19:00",answer)
		pick := botRun(ctx,botFixture{},scriptedBotModel{decision:botDecision{NewBooking:true}},base,answer,botID(),now,false)
		if pick.State.Selected==nil || !sameBotSlot(*pick.State.Selected,slots[i]) || !strings.Contains(pick.Reply,"+") { t.Fatal(pick.State.Step,pick.Reply) }
		for _, yes := range []string{"+","подтверждаю"} {
			late := now.Add(2 * time.Hour)
			confirmed := restore(pick.State,pick.Reply,yes)
			result := botRun(ctx,botFixture{},scriptedBotModel{decision:botDecision{Intent:state.Intent,Confirm:true}},confirmed,yes,botID(),late,false)
			if result.State.Handoff==nil || !strings.Contains(result.PanelHandoffReason(),"Клиент согласен на запись") || len(result.Messages())!=0 { t.Fatal(result.State.Step,result.Reply) }
		}
	}
	failed := botRun(ctx,unavailableOrdinalCatalog{},scriptedBotModel{},state,"1 вариант",botID(),now,false)
	if !slices.ContainsFunc(failed.Events, func(e botEvent) bool {
		return e.Result=="error" && e.Reason=="slot_recheck_failed" && !strings.Contains(e.Detail,"private")
	}) || failed.State.Selected!=nil || len(failed.Messages())>0 { t.Fatal("missing safe error without Debug",failed.State.Step) }
	stale := botRun(ctx,botFixture{},scriptedBotModel{},state,"1 вариант",botID(),now.Add(botOfferTTL()+time.Minute),false)
	if stale.State.Selected!=nil || stale.State.OfferID!="" || stale.Reply!=botPrompt("alternative_expired") { t.Fatal(stale.State.Step) }
}

func TestOrdinalSchedule(t *testing.T) {
	s := botState{Alternatives:[]BookingAlternative{{DateRanges:[]BookingDateRange{{"2026-12-27","2026-12-27"},{"2026-12-28","2026-12-28"}}}}}
	old := s
	rememberEvening(&s,botDecision{},"", "2026-12-27 или 2026-12-28, вечером")
	if len(old.Alternatives[0].TimeWindows)!=0 || len(s.Alternatives[0].TimeWindows)!=1 || s.Alternatives[0].TimeWindows[0].From!="17:00" { t.Fatal(s.Alternatives) }
	for _, key := range []string{"offer_first","offer_second","schedule_evening"} {
		for _, pattern := range []string{"^ok$","("} {
			src := maps.Clone(activeSpecBundle.Sources)
			setSpecTestValue(t,src,routerSpecPath,pattern,"bot_language","patterns",key)
			b,err := compileSpecBundle(specBundle{Sources:src})
			if pattern=="(" {
				if err==nil || !strings.Contains(err.Error(),key) { t.Fatal(key,err) }
			} else if err!=nil || !b.language.compiled[key].MatchString("ok") { t.Fatal(key,err) }
		}
	}
}

type delayedConfirmationCatalog struct {
	botFixture
	fresh bool
	busy  bool
}

func (c *delayedConfirmationCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	c.fresh = ctx.Value(freshAvailabilityKey{}) == true
	slots, err := c.botFixture.SearchAvailableSlots(ctx, q)
	if c.busy && len(slots) > 0 {
		return slots[1:], err
	}
	return slots, err
}

func TestDelayedConfirmation(t *testing.T) {
	ctx := context.WithValue(t.Context(), draftJobKey{}, &draftJob{})
	now := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	slots, err := (botFixture{}).SearchAvailableSlots(ctx, BookingSlotQuery{BranchID: 1, ServiceID: 1, MasterID: 1, Date: "2026-12-10"})
	if err != nil {
		t.Fatal(err)
	}
	s := botState{Version: 1, SpecsVersion: botSpecsVersion, Intent: "intent_booking_create", Step: "slot", OfferID: "sent", OfferAt: now, Options: slots}
	pick := botRun(ctx, botFixture{}, scriptedBotModel{}, s, "1 вариант", botID(), now, false)
	if pick.State.Selected == nil {
		t.Fatal("expected a selected slot")
	}
	s = pick.State
	s.PreviewSource, s.PreviewReplyHash = "1", previewReplyHash(pick.Reply)
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	late := now.Add(48 * time.Hour)
	ts := now.Format(time.RFC3339Nano)
	messages := []dialogMessage{{Local: "1", Timestamp: ts, Text: "1 вариант"}, {Outgoing: true, Timestamp: ts, Text: pick.Reply}, {Local: "3", Timestamp: late.Format(time.RFC3339Nano), Text: "+"}}
	base, history := previewBookingContext(raw, s.Version, messages)
	if !base.pendingConfirmation(late) || len(history) != 0 || base.currentOffer(slots[0].StartAt) {
		t.Fatal("invalid confirmation lifetime or old messages exposed")
	}
	for _, busy := range []bool{false, true} {
		c := &delayedConfirmationCatalog{busy: busy}
		result := botRun(ctx, c, scriptedBotModel{}, base, "+", botID(), late, false)
		if !c.fresh || (result.State.ConfirmedOfferID == s.OfferID) == busy ||
			(!busy && (result.State.Handoff == nil || len(result.Messages()) > 0)) ||
			(busy && (result.State.Handoff != nil || len(result.Messages()) == 0)) {
			t.Fatalf("busy=%v fresh=%v state=%+v events=%+v", busy, c.fresh, result.State, result.Events)
		}
	}
	messages[1].Text = "Другое предложение"
	if changed, _ := previewBookingContext(raw, s.Version, messages); changed.OfferID != "" {
		t.Fatal("edited offer accepted")
	}
}

func TestSelectionTTLSpec(t *testing.T) {
	sources := maps.Clone(activeSpecBundle.Sources)
	const key = "draft_only_selection_ttl_minutes"
	setSpecTestValue(t, sources, transitionSpecPath, 5, "spec", key)
	b, err := compileSpecBundle(specBundle{Sources: sources})
	if err != nil || b.offerTTLMinutes != 5 {
		t.Fatal("selection lifetime ignored", err)
	}
	setSpecTestValue(t, sources, transitionSpecPath, 0, "spec", key)
	if _, err := compileSpecBundle(specBundle{Sources: sources}); err == nil || !strings.Contains(err.Error(), key) {
		t.Fatal("invalid selection lifetime accepted", err)
	}
}
