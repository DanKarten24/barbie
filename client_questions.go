package main

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Preserve the actual last line for the memory cursor and identity checks.
// Only the contiguous client suffix belongs to the current request.
type clientBatch struct {
	text     string
	count    int
	attached bool
}

type batchKey struct{}

func collectClientBatch(messages []dialogMessage) clientBatch {
	last := len(messages) - 1
	end, err := time.Parse(time.RFC3339Nano, messages[last].Timestamp)
	cutoff := end.Add(-time.Duration(activeSpecBundle.bookingContext.HistoryHours) * time.Hour)
	size := len(messages[last].Text)
	start := last
	for err == nil && start > 0 {
		prev := messages[start-1]
		at, parseErr := time.Parse(time.RFC3339Nano, prev.Timestamp)
		size += len(prev.Text) + 1
		if prev.Outgoing || parseErr != nil || at.Before(cutoff) || at.After(end) ||
			size > activeSpecBundle.modelLimits.HistoryContextBytes {
			break
		}
		start--
	}
	var texts []string
	var attached bool
	for _, m := range messages[start:] {
		attached = attached || m.HasAttachments
		if strings.TrimSpace(m.Text) != "" {
			texts = append(texts, m.Text)
		}
	}
	return clientBatch{strings.Join(texts, "\n"), len(texts), attached}
}

func (b clientBatch) context(ctx context.Context) context.Context {
	ctx = context.WithValue(ctx, botAttachmentContextKey{}, b.attached)
	return context.WithValue(ctx, batchKey{}, b)
}

func (b clientBatch) trimHistory(ctx context.Context) context.Context {
	history, _ := ctx.Value(dialogPreviewContextKey{}).([]dialogPreviewLine)
	n := len(history)
	for i := 1; i < b.count && n > 0 && history[n-1].Role == "client"; i++ {
		n--
	}
	meta, ok := ctx.Value(memoryHistoryKey{}).(memoryHistory)
	if ok && len(meta.Times) == len(history) {
		meta.Times = meta.Times[:n]
		ctx = context.WithValue(ctx, memoryHistoryKey{}, meta)
	}
	return context.WithValue(ctx, dialogPreviewContextKey{}, history[:n])
}

type questionBranch struct {
	MessageNumber  int `json:",omitempty"`
	Intent, Result string
	Facts          []string `json:",omitempty"`
}

func (q questionBranch) Label() string {
	if len(q.Facts) > 0 {
		return strings.Join(q.Facts, " и ")
	}
	return debugReasons[q.Intent]
}

func (t *botTurn) question(intent string) *questionBranch {
	for i := range t.Questions {
		if t.Questions[i].Intent == intent {
			return &t.Questions[i]
		}
	}
	return nil
}

func (t *botTurn) questionFacts(intent string, first bool, a string, second bool, b string) {
	if first && second && len(t.Questions) == 0 {
		t.Questions = []questionBranch{{Intent: intent}}
	}
	if q := t.question(intent); q != nil {
		if first {
			q.Facts = append(q.Facts, a)
		}
		if second {
			q.Facts = append(q.Facts, b)
		}
	}
}

func (t *botTurn) finishQuestions(action string) {
	if len(t.Questions) == 0 {
		return
	}
	complete := t.State.Handoff == nil && !t.DraftFailed && t.Reply != "" && !t.NoReply()
	blocked := false
	for _, q := range t.Questions {
		blocked = blocked || q.Result == "blocked"
	}
	for i := range t.Questions {
		q := &t.Questions[i]
		switch {
		case q.MessageNumber > 0 && q.Result == "ready":
			q.Result = "included"
		case t.State.Handoff != nil:
			q.Result = "handoff"
		case q.Result == "blocked" && complete:
			q.Result = "clarify"
		case i == 0 && complete && !blocked:
			q.Result = "included"
			if strings.HasPrefix(action, "ask_") || strings.HasPrefix(action, "clarify") {
				q.Result = "clarify"
			}
		case q.Intent == "intent_consultation" && complete && action == "answer_price":
			q.Result = "included"
			q.MessageNumber = len(t.Replies)
		}
	}
}

func (q questionBranch) Status() string {
	switch q.Result {
	case "included":
		return "В ответе"
	case "clarify":
		return "Нужно уточнение"
	case "handoff":
		return "Передача оператору"
	case "ready":
		return "Данные собраны, ответ не выдан"
	case "blocked":
		return "Нет ответа"
	default:
		return "Не обработано"
	}
}

type replyPolicy struct {
	Max      int               `yaml:"max_messages"`
	Allowed  []string          `yaml:"reply_before_handoff"`
	Note     string            `yaml:"handoff_note"`
	Group    string            `yaml:"group_note"`
	Queries  map[string]string `yaml:"staff_queries"`
	Answers  map[string]string `yaml:"staff_answers"`
	patterns map[string]*regexp.Regexp
}

func (p *replyPolicy) compile(source string) error {
	if err := validateSpecSection(source, "specs/core/orchestrator.yaml", "bot_replies", p); err != nil {
		return err
	}
	bad := func(key string) error { return fmt.Errorf("invalid bot_replies.%s", key) }
	if p.Max < 1 || p.Max > 10 {
		return bad("max_messages")
	}
	if strings.TrimSpace(p.Note) == "" {
		return bad("handoff_note")
	}
	if strings.TrimSpace(p.Group) == "" {
		return bad("group_note")
	}
	if p.Allowed == nil {
		return bad("reply_before_handoff")
	}
	for i, reason := range p.Allowed {
		switch reason {
		case "compound_booking", "intent_branch_hours", "intent_consultation", "intent_promo_welcome",
			"intent_loyalty_samosale", "intent_booking_reschedule", "intent_booking_cancel",
			"catalog_unavailable", "masters_unavailable", "staff_unverified":
		default:
			return bad("reply_before_handoff." + reason)
		}
		if slices.Contains(p.Allowed[:i], reason) {
			return bad("reply_before_handoff")
		}
	}
	p.patterns = make(map[string]*regexp.Regexp)
	for _, key := range []string{"specialization", "branch", "services"} {
		re, err := regexp.Compile(p.Queries[key])
		if err != nil || re.NumSubexp() != 1 || re.MatchString("") {
			return bad("staff_queries." + key)
		}
		p.patterns[key] = re
		if !strings.Contains(p.Answers[key], "{fact}") || !strings.Contains(p.Answers[key], "{master}") {
			return bad("staff_answers." + key)
		}
	}
	if len(p.Queries) != len(p.patterns) {
		return bad("staff_queries")
	}
	if len(p.Answers) != len(p.patterns) {
		return bad("staff_answers")
	}
	return nil
}

type replyPart struct {
	Topic string
	Text  string
}

func (t botTurn) DraftText() string {
	if len(t.Replies) == 0 {
		return t.Reply
	}
	var texts []string
	for _, part := range t.Replies {
		texts = append(texts, part.Text)
	}
	return strings.Join(texts, "\n")
}

func (t botTurn) Messages() []replyPart {
	if t.State.Handoff != nil {
		// Old drafts could include the operator note, even merged into a client block.
		var verified []replyPart
		for _, part := range t.Replies {
			topics := strings.Split(part.Topic, ",")
			if !slices.Contains(topics, "handoff") && !slices.Contains(topics, "staff_unverified") {
				verified = append(verified, part)
			}
		}
		return verified
	}
	if len(t.Replies) == 0 && t.Reply != "" {
		return []replyPart{{t.Intent, t.Reply}}
	}
	return t.Replies
}

func (t botTurn) HandoffRule() string {
	for _, finding := range t.DebugFindings(t.DebugRows()) {
		if finding.Handoff {
			return finding.Rule
		}
	}
	return ""
}

// Keep generic routing diagnostics in Debug. The panel already shows the handoff status.
func (t botTurn) PanelHandoffReason() string {
	h := t.State.Handoff
	if h != nil && (h.Reason == "intent_booking_reschedule" || h.Reason == "intent_booking_cancel" || h.Reason == "intent_appointment_check") {
		return debugReasons[h.Reason]
	}
	if h == nil || h.Reason == "handoff" || h.Reason == "operator_required" && h.Summary != botPrompt("payment_report_summary") {
		return ""
	}
	return t.HandoffReason()
}

func (t botTurn) HandoffReason() string {
	h := t.State.Handoff
	if h == nil {
		return ""
	}
	reason := debugReasons[h.Reason]
	if h.Summary != "" && (h.Reason == "compound_booking" || h.Reason == "staff_unverified" || h.Reason == "booking_contact" ||
		h.Reason == "payment_report" || h.Summary == botPrompt("payment_report_summary") ||
		h.Reason == "intent_appointment_check" || h.Reason == "intent_booking_cancel" || h.Reason == "intent_booking_reschedule") {
		return h.Summary
	}
	if reason != "" {
		return reason
	}
	return activeSpecBundle.replies.Note
}

// Preserve the verified blocks and their provenance. The legacy Reply field
// remains empty for handoffs so it cannot be mistaken for an automatic reply.
func (t *botTurn) composeReplies(parts []replyPart, note, primary string, p replyPolicy) {
	h := t.State.Handoff
	if h != nil {
		t.Reply = ""
		t.ReplyMode = "immediate_handoff"
		if !slices.Contains(p.Allowed, h.Reason) || h.Severity != "" {
			return
		}
		for _, q := range t.Questions {
			if q.Result == "blocked" && q.Intent != h.Reason && !slices.Contains(h.Pending, q.Intent) {
				h.Pending = append(h.Pending, q.Intent)
			}
		}
		if note != "" {
			h.Summary = note
		}
		if len(parts) == 0 {
			return
		}
	} else {
		if t.Reply == "" {
			return
		}
		t.ReplyMode = "reply_only"
		if primary == "" {
			primary = t.Intent
		}
		parts = append(parts, replyPart{primary, t.Reply})
	}
	seen := map[string]int{}
	for i, part := range parts {
		if len(t.Replies) != 0 {
			part.Text = strings.TrimSpace(botPattern("opening_greeting").ReplaceAllString(part.Text, ""))
		}
		if strings.TrimSpace(part.Text) == "" {
			continue
		}
		number := seen[part.Text]
		if number == 0 {
			// Keep the closing action separate whenever the limit allows it.
			limit := p.Max
			if h == nil && i != len(parts)-1 && limit > 1 {
				limit--
			}
			if len(t.Replies) < limit {
				t.Replies = append(t.Replies, part)
			} else {
				last := &t.Replies[len(t.Replies)-1]
				last.Text += "\n" + part.Text
				last.Topic += "," + part.Topic
			}
			number = len(t.Replies)
			seen[part.Text] = number
		}
		for i := range t.Questions {
			q := &t.Questions[i]
			if q.Intent == part.Topic && q.MessageNumber == 0 && q.Result != "blocked" {
				q.MessageNumber = number
				break
			}
		}
	}
	if h == nil {
		t.Reply = t.DraftText()
	} else if len(t.Replies) > 0 {
		t.ReplyMode = "reply_then_handoff"
	}
}
