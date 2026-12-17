package main

import (
	"context"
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
		case t.State.Handoff != nil && (q.Result == "blocked" || t.State.Handoff.Reason == q.Intent || i == 0):
			q.Result = "handoff"
		case q.Result == "ready" && complete:
			q.Result = "included"
		case q.Result == "blocked" && complete:
			q.Result = "clarify"
		case i == 0 && complete && !blocked:
			q.Result = "included"
			if strings.HasPrefix(action, "ask_") || strings.HasPrefix(action, "clarify") {
				q.Result = "clarify"
			}
		case q.Intent == "intent_consultation" && complete && action == "answer_price":
			q.Result = "included"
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
