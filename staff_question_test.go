package main

import (
	"context"
	"errors"
	"maps"
	"strings"
	"testing"
	"time"
)

type levelDirectory struct {
	botFixture
	staff []BookingMaster
	err   error
}

func (c levelDirectory) branchStaff(_ context.Context, b BookingBranch) ([]BookingMaster, error) {
	if b.ID != 2 {
		return nil, errors.New("wrong branch")
	}
	return c.staff, c.err
}

func TestBookingStaffQuestion(t *testing.T) {
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, conversationFacts{
		"Service": {Value: "стрижка и сложное окрашивание, волосы средней длины"},
	})
	ctx = (clientBatch{text: "А Анна топ?\nУдобнее на Арбате", count: 2}).context(ctx)
	m := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", BranchIDs: []int64{2}, ResumeBooking: true}}
	run := func(c levelDirectory) botTurn {
		return botRun(ctx, c, m, botState{}, "Удобнее на Арбате", botID(), time.Now(), false)
	}
	person := BookingMaster{ID: 1, Name: "Анна", Specialization: "Топ-мастер парикмахер"}
	c := levelDirectory{staff: []BookingMaster{person}}
	got := run(c)
	if got.State.Handoff == nil || got.State.Handoff.Reason != "compound_booking" || got.Reply != "" ||
		got.State.Branch.ID != 2 || len(got.Questions) != 2 || got.Questions[1].Result != "included" ||
		got.ReplyMode != "reply_then_handoff" || len(got.Replies) != 1 || got.Questions[1].MessageNumber != 1 ||
		got.State.RequestedMaster != "" || got.State.MasterLevel != "" {
		t.Fatal(got.State, got.Questions, got.Events)
	}
	if got.DraftText() != "Анна — топ-мастер." {
		t.Fatal(got.DraftText())
	}
	for _, part := range []string{"Арбат", "стрижка", "сложное окрашивание"} {
		if !strings.Contains(got.HandoffReason(), part) {
			t.Fatal(got.HandoffReason())
		}
	}
	var html strings.Builder
	if err := panelTemplates.ExecuteTemplate(&html, "dialog-preview", dialogPreviewPage{Turn: got}); err != nil || strings.Count(html.String(), "chat-bubble bot-example") != 1 || !strings.Contains(html.String(), got.HandoffReason()) {
		t.Fatal(err, html.String())
	}
	c.staff = append(c.staff, BookingMaster{ID: 2, Name: "Анна"})
	if got := run(c); len(got.Messages()) != 0 || !strings.Contains(got.HandoffReason(), botPrompt("staff_level_check")) || !strings.Contains(got.HandoffReason(), "Арбат") {
		t.Fatal(got.DraftText())
	}
	c.err = errors.New("private upstream text")
	failed := run(c)
	for _, e := range failed.Events {
		if e.Result == "error" && e.Reason == "staff_level_lookup_failed" && !strings.Contains(e.Detail, "private") {
			return
		}
	}
	t.Fatal(failed.Events)
}

func TestLevelQuestionSingleService(t *testing.T) {
	c := levelDirectory{staff: []BookingMaster{{ID: 1, Name: "Анна", Specialization: "Мастер маникюра"}}}
	m := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", BranchIDs: []int64{2}, RequestedService: "маникюр", ServiceID: 1}}
	got := botRun(context.Background(), c, m, botState{}, "Анна топ? На Арбате", botID(), time.Now(), false)
	if !strings.Contains(got.Reply, "Анна — мастер.") || len(got.Questions) != 2 || got.Questions[1].Result != "included" {
		t.Fatal(got.Reply, got.Questions, got.Events)
	}
	for _, text := range []string{"стрижка или сложное окрашивание", "сложное окрашивание"} {
		d := botDecision{RequestedService: text}
		restoreCombinedServices(&d, botState{})
		if len(d.Participants) != 0 {
			t.Fatal(text)
		}
	}
}

func TestStaffQuestionSpec(t *testing.T) {
	for _, key := range []string{"staff_level_answer", "staff_service_level_answer", "staff_level_check", "combined_service_check"} {
		changed := "Проверка " + botPrompt(key)
		for _, raw := range []string{changed, ""} {
			src := maps.Clone(activeSpecBundle.Sources)
			setSpecTestValue(t, src, routerSpecPath, raw, "bot_prompts", key)
			b, err := compileSpecBundle(specBundle{Sources: src})
			if raw == changed {
				if err != nil || b.prompts[key] != changed {
					t.Fatal(key, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatal(key, err)
			}
		}
	}
	for key, pattern := range map[string]string{"staff_level_question": "^(test)$", "staff_service_variant": "^test$", "combined_services": "^(te)(st)$", "extra_service_facts": "^test$", "extra_branch_facts": "^test$"} {
		for _, raw := range []string{pattern, "("} {
			src := maps.Clone(activeSpecBundle.Sources)
			setSpecTestValue(t, src, routerSpecPath, raw, "bot_language", "patterns", key)
			b, err := compileSpecBundle(specBundle{Sources: src})
			if raw == pattern {
				if err != nil || !b.language.compiled[key].MatchString("test") {
					t.Fatal(key, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatal(key, err)
			}
		}
	}
}

func TestReplyPolicy(t *testing.T) {
	const path = "specs/core/orchestrator.yaml"
	for _, tc := range []struct {
		key   string
		value any
	}{
		{"max_messages", 0}, {"handoff_note", ""}, {"group_note", ""},
		{"reply_before_handoff", []string{"intent_complaint_postservice"}},
		{"staff_queries", map[string]string{}}, {"staff_answers", map[string]string{}},
	} {
		src := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t, src, path, tc.value, "bot_replies", tc.key)
		var policy replyPolicy
		if err := policy.compile(src[path]); err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Fatal(tc.key, err)
		}
	}
	src := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, src, path, 1, "bot_replies", "max_messages")
	setSpecTestValue(t, src, path, "Уточним детали.", "bot_replies", "handoff_note")
	var p replyPolicy
	if err := p.compile(src[path]); err != nil {
		t.Fatal(err)
	}
	turn := botTurn{State: botState{Handoff: &botHandoff{Reason: "intent_branch_hours"}}}
	turn.composeReplies([]replyPart{{"price", "100 ₽"}, {"price", "100 ₽"}}, "", "", p)
	if len(turn.Replies) != 1 || turn.DraftText() != "100 ₽" {
		t.Fatal(turn.Replies)
	}
}

func TestPanelHandoffReason(t *testing.T) {
	for reason, want := range map[string]string{
		"intent_consultation": "Консультация об услуге",
		"handoff":             "",
		"operator_required":   "",
	} {
		turn := botTurn{TraceID: "test", State: botState{Handoff: &botHandoff{Reason: reason}}, Events: []botEvent{
			{Component: "orchestrator-route", Reason: "handoff", Checkpoint: "consultation_scope", Detail: "consultation_scope · requires_human"},
			{Component: "handoff", Reason: reason, Result: "requested"},
		}}
		view := draftView{Status: "handoff", dialogPreviewPage: dialogPreviewPage{Turn: turn}}
		var html strings.Builder
		if err := panelTemplates.ExecuteTemplate(&html, "live-draft", view); err != nil {
			t.Fatal(err)
		}
		body := html.String()
		if !strings.Contains(body, "Передано оператору") || !strings.Contains(body, want) ||
			strings.Contains(body, "handoff-reason") != (want != "") || !strings.Contains(turn.HandoffRule(), "requires_human") {
			t.Fatal(reason, body)
		}
		for _, hidden := range []string{"Причина передачи", "Правило ·", "requires_human", "Роутер выбрал", "bot-example"} {
			if strings.Contains(body, hidden) {
				t.Fatal(reason, hidden)
			}
		}
	}
}

func TestPartialReplySafety(t *testing.T) {
	for _, reason := range []string{"intent_complaint_postservice", "operator_required", "consultation_media_requires_human_assessment_mvp"} {
		turn := botTurn{State: botState{Handoff: &botHandoff{Reason: reason}}}
		turn.composeReplies([]replyPart{{"price", "100 ₽"}}, "", "", activeSpecBundle.replies)
		if len(turn.Replies) != 0 || turn.ReplyMode != "immediate_handoff" {
			t.Fatal(turn)
		}
	}
	m := scriptedBotModel{decision: botDecision{Intent: "intent_consultation"}}
	c := levelDirectory{staff: []BookingMaster{{ID: 2, Name: "Анна", Specialization: "Топ-мастер", ServiceIDs: []int64{1}}}}
	prev := botState{Intent: "intent_booking_create", Branch: BookingBranch{ID: 2, Name: "Арбат"}}
	turn := botRun(context.Background(), c, m, prev, "Анна топ? Какие услуги оказывает Анна?", botID(), time.Now(), false)
	if turn.State.Handoff != nil || len(turn.Replies) != 2 || !strings.Contains(turn.DraftText(), "Маникюр") || turn.State.Branch.ID != 2 {
		t.Fatal(turn.DraftText(), turn.Questions, turn.Events)
	}
	for _, message := range []string{"Хочу к Анне", "Запишите к топ-мастеру", "К Анне на стрижку"} {
		if qs, _ := staffRequests(message); len(qs) != 0 {
			t.Fatal(message)
		}
	}
}

func TestPartialReplyCompoundPrice(t *testing.T) {
	d := botDecision{Intent: "intent_booking_create", BranchIDs: []int64{2},
		Participants: []BookingParticipant{{Services: []string{"маникюр", "укладка"}, Match: "all"}},
		Consultation: botConsultation{PriceRequested: true}, ServiceID: 1}
	model := mixedBookingModel{scriptedBotModel{decision: d}}
	got := botRun(context.Background(), branchInformationFixture{}, model, botState{},
		"Маникюр и укладка на Арбате. Сколько стоит маникюр?", botID(), time.Now(), false)
	if got.ReplyMode != "reply_then_handoff" || len(got.Replies) != 1 || !strings.Contains(got.Replies[0].Text, "2500 ₽") ||
		!strings.Contains(got.HandoffReason(), "укладка") || got.State.Handoff.Reason != "compound_booking" {
		t.Fatal(got.Questions, got.Replies, got.Events)
	}
}

type staffMenuFixture struct {
	levelDirectory
	menu []BookingService
}

func (c staffMenuFixture) GetServices(_ context.Context, branch int64) ([]BookingService, error) {
	if branch != 2 {
		return nil, errors.New("wrong branch")
	}
	return c.menu, nil
}

func TestStaffQuestionNamesakesByService(t *testing.T) {
	c := staffMenuFixture{levelDirectory{staff: []BookingMaster{
		{ID: 1, Name: "Анна", Specialization: "Окрашивания | Уходовые процедуры", ServiceIDs: []int64{1}},
		{ID: 2, Name: "Анна", Specialization: "Маникюр", ServiceIDs: []int64{3}},
	}}, []BookingService{
		{ID: 1, Name: "Сложное окрашивание - Каре"},
		{ID: 2, Name: "Сложное окрашивание - Каре — Топ-мастер"},
		{ID: 3, Name: "Маникюр"},
	}}
	run := func() botTurn {
		m := scriptedBotModel{decision: botDecision{Intent: "intent_booking_create", BranchIDs: []int64{2}, ResumeBooking: true}}
		prev := botState{RequestedService: "стрижка, сложное окрашивание"}
		return botRun(context.Background(), c, m, prev, "А Анна Топ?\nУдобнее на Арбате", botID(), time.Now(), false)
	}
	for _, tc := range []struct {
		ids []int64
		want string
	}{
		{[]int64{1}, "Анна — мастер."},
		{[]int64{2}, "Анна — топ-мастер."},
		{[]int64{1, 2}, botPrompt("staff_level_check")},
	} {
		c.staff[0].ServiceIDs = tc.ids
		turn := run()
		if turn.State.Handoff == nil || turn.State.Handoff.Reason != "compound_booking" ||
			len(tc.ids) == 1 && (len(turn.Messages()) != 1 || !strings.Contains(turn.DraftText(), tc.want)) ||
			len(tc.ids) > 1 && (len(turn.Messages()) != 0 || !strings.Contains(turn.HandoffReason(), tc.want)) {
			t.Fatal(tc, turn.Replies, turn.Questions)
		}
	}
	c.staff[0].ServiceIDs, c.staff[1].ServiceIDs = []int64{1}, []int64{2}
	if got := run(); len(got.Messages()) != 0 || !strings.Contains(got.HandoffReason(), botPrompt("staff_level_check")) {
		t.Fatal("two matching masters", got.Replies)
	}
	c.staff = c.staff[:1]
	c.menu = c.menu[:1]
	if got := run(); len(got.Messages()) != 0 || !strings.Contains(got.HandoffReason(), botPrompt("staff_level_check")) {
		t.Fatal("no tiered variants", got.Replies)
	}
}
