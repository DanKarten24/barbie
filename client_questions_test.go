package main

import (
	"context"
	"strings"
	"testing"
	"time"
)

type questionModel struct{ mixedBookingModel }

func (m questionModel) Extract(ctx context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	switch instruction {
	case botBranchInformationInstruction:
		return botDecision{BranchIDs: []int64{2}, BranchInformation: m.decision.BranchInformation}, botUsage{}, nil
	case botPromoInstruction:
		return botDecision{GeneralWelcomeQuestion: true}, botUsage{}, nil
	}
	return m.mixedBookingModel.Extract(ctx, instruction, in)
}

func TestClientQuestions(t *testing.T) {
	d := botDecision{Intent: "intent_consultation", Secondary: []string{"intent_branch_hours", "intent_promo_welcome"},
		ServiceID: 1, Consultation: botConsultation{PriceRequested: true, DurationRequested: true},
		BranchInformation: botBranchInformation{AddressRequested: true, HoursRequested: true}}
	run := func(texts ...string) botTurn {
		p := sandboxPage{Lines: []sandboxLine{{Role: "client", Text: "Старый вопрос", At: "2026-12-16T08:30"},
			{Role: "operator", Text: "Ответ салона", At: "2026-12-16T08:31"}}}
		for i, s := range texts {
			p.Lines = append(p.Lines, sandboxLine{Role: "client", Text: s, At: time.Date(2026, 12, 16, 9, i, 0, 0, time.UTC).Format(sandboxTime)})
		}
		turn, err := p.generate(context.Background(), 1, branchInformationFixture{}, questionModel{mixedBookingModel{scriptedBotModel{decision: d}}}, botID(), false)
		if err != nil || turn.Message != strings.Join(texts, "\n") {
			t.Fatal(err, turn.Message)
		}
		return turn
	}
	parts := []string{"Сколько стоит маникюр и сколько длится?", "Где вы и до скольки работаете?", "Как работает Welcome?"}
	one, many := run(strings.Join(parts, " ")), run(parts...)
	if len(many.Replies) != 3 || many.ReplyMode != "reply_only" { t.Fatal(many.Replies) }
	if one.Reply != many.Reply || many.ClientMessages != 3 || len(one.Questions) != 3 {
		t.Fatalf("%+v %+v", one, many)
	}
	for _, fact := range []string{"2500 ₽", "60 мин.", "Арбат, 1", "20:00", "Welcome"} {
		if !strings.Contains(many.Reply, fact) {
			t.Fatalf("missing %s: %s %+v", fact, many.Reply, many.Events)
		}
	}
	var html strings.Builder
	if err := panelTemplates.ExecuteTemplate(&html, "dialog-preview", dialogPreviewPage{Turn: many, Debug: true}); err != nil || strings.Count(html.String(), "В ответе") < 3 || !strings.Contains(html.String(), "Стоимость и длительность") {
		t.Fatal(err, many.Questions)
	}
	d.BranchInformation.SpecialScheduleOrAccessIssue = true
	failed := run(parts...)
	if failed.State.Handoff == nil || failed.Reply != "" || failed.Questions[1].Result != "handoff" ||
		failed.ReplyMode != "reply_then_handoff" || !strings.Contains(failed.DraftText(), "2500 ₽") ||
		!strings.Contains(failed.DraftText(), "Welcome") || failed.Questions[0].MessageNumber == 0 || failed.Questions[2].MessageNumber == 0 {
		t.Fatal(failed)
	}
	d.Secondary = nil
	if recovered := run("Сколько стоит маникюр?", "Есть ли парковка?"); recovered.ReplyMode != "reply_then_handoff" || !strings.Contains(recovered.DraftText(), "2500 ₽") {
		t.Fatal(recovered.Questions, recovered.Replies)
	}
}

func TestClientQuestionBoundary(t *testing.T) {
	messages := []dialogMessage{{Timestamp: "2026-12-10T10:00:00Z", Text: "Старый вопрос"},
		{Timestamp: "2026-12-16T10:00:00Z", Text: "В 19", HasAttachments: true},
		{Timestamp: "2026-12-16T10:01:00Z", Text: "И цена?"}}
	b := collectClientBatch(messages)
	if b.count != 2 || b.text != "В 19\nИ цена?" || !b.attached {
		t.Fatal(b)
	}
	h := []dialogPreviewLine{{"client", "Старый вопрос"}, {"client", "В 19"}}
	ctx := b.trimHistory(context.WithValue(context.Background(), dialogPreviewContextKey{}, h))
	if len(ctx.Value(dialogPreviewContextKey{}).([]dialogPreviewLine)) != 1 {
		t.Fatal("duplicate history")
	}
}

type questionDirectory struct{ botFixture }

func (questionDirectory) GetBranches(ctx context.Context) ([]BookingBranch, error) {
	return branchInformationFixture{}.GetBranches(ctx)
}

func TestBookingWithSeveralQuestions(t *testing.T) {
	d := botDecision{
		Intent: "intent_booking_create", Secondary: []string{"intent_consultation", "intent_branch_hours"},
		Date: "2026-12-17", BranchID: 2, ServiceID: 1, RequestedService: "Маникюр",
		Consultation: botConsultation{PriceRequested: true, DurationRequested: true},
		BranchInformation: botBranchInformation{AddressRequested: true},
	}
	model := questionModel{mixedBookingModel{scriptedBotModel{decision: d}}}
	now := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	for _, sep := range []string{" ", "\n"} {
		msg := strings.Join([]string{"Маникюр завтра на Арбате", "Какая цена и длительность?", "Какой адрес?"}, sep)
		turn := botRun(context.Background(), questionDirectory{}, model, botState{}, msg, botID(), now, false)
		for _, fact := range []string{"2500 ₽", "60 мин.", "Арбат, 1", "18:30"} {
			if !strings.Contains(turn.Reply, fact) || len(turn.Questions) != 3 || turn.State.Intent != d.Intent {
				t.Fatalf("missing %s in %q, questions=%+v", fact, turn.Reply, turn.Questions)
			}
		}
	}
}
