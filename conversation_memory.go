package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type memoryRequestKey struct{}
type memoryFactsKey struct{}
type priorMemoryKey struct{}

// A provider may prepend prose to the single complete memory object.
// Never search inside a malformed object, an array or a second answer.
func memoryReplyObject(content string) string {
	text := strings.TrimSpace(content)
	i := strings.IndexAny(text, "{}[]")
	if i > 0 && text[i] == '{' && strings.HasSuffix(strings.TrimRight(text[:i], " \t"), "\n") && json.Valid([]byte(text[i:])) {
		return text[i:]
	}
	return content
}

type memoryRequest struct {
	db             *sql.DB
	tenant         int64
	key            dialogKey
	login, pilotID string
	version        int64
	last, message  string
}

type memoryLine struct {
	ID, Role, Text string
	SentAt         time.Time
}

type memoryFact struct {
	Value, Source string
	SentAt        time.Time
}

type conversationFacts map[string]memoryFact

type memoryChange struct{ Field, Value, Source string }
type memoryPatch struct {
	Reset bool
	Set   []memoryChange
	Clear []string
}

type memoryInput struct {
	Previous     conversationFacts
	Context, New []memoryLine
}

func withConversationMemory(ctx context.Context, req memoryRequest) context.Context {
	return context.WithValue(ctx, memoryRequestKey{}, req)
}

func (r memoryRequest) scope() string {
	raw, _ := json.Marshal([]string{strconv.FormatInt(r.tenant, 10), r.key.Provider, r.key.AccountID, r.key.ConversationID, r.login, r.pilotID})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (r memoryRequest) lines(ctx context.Context, now time.Time) ([]memoryLine, error) {
	var lines []memoryLine
	if r.pilotID != "" {
		rows, err := r.db.QueryContext(ctx, `SELECT request_id,created_at,coalesce(turn->>'Message',''),coalesce(turn->>'Reply','')
   FROM pilot_turns WHERE tenant_id=$1 AND login=$2 AND conversation_id=$3 AND version <= $4 ORDER BY version`, r.tenant, r.login, r.pilotID, r.version)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, text, reply string
			var at time.Time
			if err := rows.Scan(&id, &at, &text, &reply); err != nil {
				return nil, err
			}
			lines = append(lines, memoryLine{id, "client", modelText(text), at.In(dialogTimeZone)})
			if reply != "" {
				lines = append(lines, memoryLine{id + "-reply", "operator", modelText(reply), at.In(dialogTimeZone)})
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return append(lines, memoryLine{r.last, "client", modelText(r.message), now.In(dialogTimeZone)}), nil
	}
	through, err := strconv.ParseInt(r.last, 10, 64)
	if err != nil || through <= 0 {
		return nil, errors.New("invalid memory cursor")
	}
	messages, err := queryDialogMessages(ctx, r.db, r.tenant, r.key, 0, 0, through)
	if err != nil {
		return nil, err
	}
	for _, m := range messages {
		at, err := time.Parse(time.RFC3339Nano, m.Timestamp)
		if err != nil {
			return nil, err
		}
		role := "client"
		if m.Outgoing {
			role = "operator"
		}
		lines = append(lines, memoryLine{m.Local, role, modelText(m.Text), at.In(dialogTimeZone)})
	}
	if len(lines) == 0 || lines[len(lines)-1].ID != r.last {
		return nil, errors.New("missing memory cursor")
	}
	return lines, nil
}

// Match the complete prefix, including edited, backfilled and reordered messages.
// Replaying an older turn cannot overwrite or read a later snapshot.
func memoryDigests(lines []memoryLine, pilot bool) []string {
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	encoder.Encode(pilotPrompt("conversation_memory"))
	digests := make([]string, len(lines))
	for i, line := range lines {
		// Test messages receive their database timestamp only after generation.
		if pilot {
			line.SentAt = time.Time{}
		}
		encoder.Encode(line)
		digests[i] = fmt.Sprintf("%x", hash.Sum(nil))
	}
	return digests
}

func validMemoryField(field string) bool {
	switch field {
	case "Service", "Branch", "Master", "Level", "Schedule", "Wishes":
		return true
	}
	return false
}

func applyMemoryPatch(input memoryInput, patch memoryPatch) (conversationFacts, error) {
	next := maps.Clone(input.Previous)
	if patch.Reset || next == nil {
		next = conversationFacts{}
	}
	for _, field := range patch.Clear {
		if !validMemoryField(field) {
			return nil, errStructuredModelReply
		}
		delete(next, field)
	}
	sources := map[string]memoryLine{}
	for _, line := range input.New {
		if line.Role == "client" && strings.TrimSpace(line.Text) != "" {
			sources[line.ID] = line
		}
	}
	seen := map[string]bool{}
	for _, change := range patch.Set {
		line, ok := sources[change.Source]
		value := strings.TrimSpace(change.Value)
		if !ok || !validMemoryField(change.Field) || seen[change.Field] || value == "" || utf8.RuneCountInString(value) > 600 || modelText(value) != value || strings.Contains(value, "[phone]") || strings.Contains(value, "[email]") {
			return nil, errStructuredModelReply
		}
		seen[change.Field] = true
		next[change.Field] = memoryFact{value, line.ID, line.SentAt}
	}
	return next, nil
}

func (m polzaModel) remember(ctx context.Context, input memoryInput) (memoryPatch, pilotUsage, error) {
	var patch memoryPatch
	usage, err := m.complete(ctx, "Память диалога", m.config.Extraction, pilotPrompt("conversation_memory"), input, &patch)
	return patch, usage, err
}

type memoryExtractor interface {
	remember(context.Context, memoryInput) (memoryPatch, pilotUsage, error)
}

type memoryResult struct {
	Before, After, Prior conversationFacts
	Processed     int
	Recent        []dialogPreviewLine
}

var memoryInProgress sync.Map

func (r memoryRequest) resolve(ctx context.Context, model memoryExtractor, turn *pilotTurn) (memoryResult, error) {
	var result memoryResult
	scope := r.scope()
	// Coalesce overlapping previews without holding a database connection during LLM calls.
	for {
		done := make(chan struct{})
		current, busy := memoryInProgress.LoadOrStore(scope, done)
		if !busy {
			defer func() { memoryInProgress.Delete(scope); close(done) }()
			break
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-current.(chan struct{}):
		}
	}
	lines, err := r.lines(ctx, turn.CreatedAt)
	if err != nil {
		return result, err
	}
	digests := memoryDigests(lines, r.pilotID != "")
	var raw []byte
	var offset int
	err = r.db.QueryRowContext(ctx, `SELECT message_count,facts FROM conversation_memory
 WHERE tenant_id=$1 AND scope=$2 AND digest=ANY($3::text[])
 ORDER BY message_count DESC LIMIT 1`, r.tenant, scope, digests).Scan(&offset, &raw)
	facts := conversationFacts{}
	if err == nil {
		if offset < 1 || offset > len(lines) || json.Unmarshal(raw, &facts) != nil || facts == nil {
			return result, errors.New("invalid memory snapshot")
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return result, err
	}
	result.Before = facts
	for offset < len(lines) {
		end := offset
		size := 0
		for end < len(lines) && end-offset < 40 && size < 24000 {
			size += len(lines[end].Text)
			end++
		}
		input := memoryInput{facts, lines[max(0, offset-4):offset], lines[offset:end]}
		// Only expose previous preferences as background if the sole missing
		// message is the current one. Never default from an unverified update.
		if end == len(lines) && end-offset == 1 {
			result.Prior = maps.Clone(facts)
			delete(result.Prior, "Schedule")
		}
		patch, usage, err := model.remember(ctx, input)
		turn.Usage.add(usage)
		if err != nil {
			return result, err
		}
		next, err := applyMemoryPatch(input, patch)
		if err != nil {
			return result, err
		}
		data, err := json.Marshal(next)
		if err != nil {
			return result, err
		}
		err = r.db.QueryRowContext(ctx, `INSERT INTO conversation_memory(tenant_id,scope,digest,message_count,facts)
    VALUES($1,$2,$3,$4,$5) ON CONFLICT(tenant_id,scope,digest)
    DO UPDATE SET facts=conversation_memory.facts RETURNING facts`, r.tenant, scope, digests[end-1], end, data).Scan(&raw)
		if err != nil {
			return result, err
		}
		facts = conversationFacts{}
		if err := json.Unmarshal(raw, &facts); err != nil {
			return result, err
		}
		result.Processed += end - offset
		offset = end
	}
	result.After = maps.Clone(facts)
	// Keep future explicit dates across midnight, expire stale relative requests.
	if schedule, ok := facts["Schedule"]; ok && !schedule.current(turn.CreatedAt) {
		delete(result.After, "Schedule")
	}
	for _, line := range lines[max(0, len(lines)-7) : len(lines)-1] {
		if line.Text != "" && !line.SentAt.Before(lines[len(lines)-1].SentAt.Add(-time.Duration(activeSpecBundle.bookingContext.HistoryHours)*time.Hour)) {
			result.Recent = append(result.Recent, dialogPreviewLine{line.Role, line.Text})
		}
	}
	return result, nil
}

var memoryDate = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)

func (fact memoryFact) current(now time.Time) bool {
	today := now.In(dialogTimeZone).Format(time.DateOnly)
	dates := memoryDate.FindAllString(fact.Value, -1)
	if len(dates) == 0 {
		return fact.SentAt.In(dialogTimeZone).Format(time.DateOnly) == today
	}
	return slices.ContainsFunc(dates, func(date string) bool { return validBookingRange(date, date, 0) && date >= today })
}

// The extractor can repeat a shared preference inside each date option.
// Only collapse identical required names. Preserve genuinely different scopes.
func collapseSharedMaster(d *pilotDecision) {
	if d.RequestedMaster == "" || d.AnyMaster || len(d.Alternatives) == 0 {
		return
	}
	for _, a := range d.Alternatives {
		if !alternativeMasters(a) {
			continue
		}
		if len(a.MasterNames) != 1 || serviceKey(a.MasterNames[0]) != serviceKey(d.RequestedMaster) ||
			len(a.ExcludedMasterNames)+len(a.PreferredMasterNames)+len(a.MasterIDs)+len(a.ExcludedMasterIDs)+len(a.PreferredMasterIDs) > 0 {
			return
		}
	}
	d.Alternatives = slices.Clone(d.Alternatives)
	for i := range d.Alternatives {
		d.Alternatives[i].MasterNames = nil
	}
}

func memoryDefaults(ctx context.Context, d *pilotDecision) {
	facts, _ := ctx.Value(memoryFactsKey{}).(conversationFacts)
	if len(facts) == 0 {
		return
	}
	if d.RequestedService == "" && !d.ChangeService && len(d.Participants) == 0 {
		d.RequestedService = facts["Service"].Value
	}
	if d.RequestedMaster == "" && !d.AnyMaster && d.MasterLevel == "" && !slices.ContainsFunc(d.Alternatives, alternativeMasters) {
		d.RequestedMaster = facts["Master"].Value
	}
	collapseSharedMaster(d)
	if d.Wishes == "" && !d.ClearWishes {
		d.Wishes = facts["Wishes"].Value
	}
}
