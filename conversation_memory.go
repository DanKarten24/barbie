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

type memoryRequest struct {
	sandbox        []memoryLine // Non-nil supplies the entire prefix, including the current client message.
	db             *sql.DB
	tenant         int64
	key            dialogKey
	login, botID string
	version        int64
	last, message  string
	clientName     string
	replay         bool
}

type memoryLine struct {
	ID, Role, Text string
	SentAt         time.Time
}

type memoryFact struct {
	LevelRequired, MasterPreferred bool `json:",omitempty"`
	AnyMaster bool `json:",omitempty"`
	BranchID int64 `json:",omitempty"`
	CatalogID int64 `json:",omitempty"`
	CatalogName string `json:",omitempty"`
	Value, Source string
	SentAt        time.Time
}

type conversationFacts map[string]memoryFact

type memoryChange struct{ Field, Value, Source string }
type memoryPatch struct {
	LevelRequired, MasterPreferred bool
	Reset bool
	Set   []memoryChange
	Clear []string
}

type memoryInput struct {
	Archive *memoryArchive `json:",omitempty"`
	ClientName   string `json:",omitempty"`
	Previous     conversationFacts
	Context, New []memoryLine
}

func withConversationMemory(ctx context.Context, req memoryRequest) context.Context {
	return context.WithValue(ctx, memoryRequestKey{}, req)
}

func (r memoryRequest) scope() string {
	raw, _ := json.Marshal([]string{strconv.FormatInt(r.tenant, 10), r.key.Provider, r.key.AccountID, r.key.ConversationID, r.login, r.botID})
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (r memoryRequest) lines(ctx context.Context, now time.Time) ([]memoryLine, error) {
	if r.sandbox != nil {
		if len(r.sandbox) == 0 || r.sandbox[len(r.sandbox)-1].Role != "client" {
			return nil, memoryFailure{"нет сообщения клиента (sandbox_history)", nil}
		}
		return r.sandbox, nil
	}
	var lines []memoryLine
	if r.botID != "" {
		rows, err := r.db.QueryContext(ctx, `SELECT request_id,created_at,coalesce(turn->>'Message',''),coalesce(turn->>'Reply','')
   FROM pilot_turns WHERE tenant_id=$1 AND login=$2 AND conversation_id=$3 AND version <= $4 ORDER BY version`, r.tenant, r.login, r.botID, r.version)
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
			lines = append(lines, memoryLine{id, "client", text, at.In(now.Location())})
			if reply != "" {
				lines = append(lines, memoryLine{id + "-reply", "operator", reply, at.In(now.Location())})
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return append(lines, memoryLine{r.last, "client", r.message, now}), nil
	}
	through, err := strconv.ParseInt(r.last, 10, 64)
	if err != nil || through <= 0 {
		return nil, memoryFailure{"некорректная граница истории (cursor_invalid)", nil}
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
		lines = append(lines, memoryLine{m.Local, role, m.Text, at.In(now.Location())})
	}
	if len(lines) == 0 || lines[len(lines)-1].ID != r.last {
		return nil, memoryFailure{"сообщение не найдено в истории (cursor_missing)", nil}
	}
	return lines, nil
}

// Match the complete prefix, including edited, backfilled and reordered messages.
// Replaying an older turn cannot overwrite or read a later snapshot.
// Pass only short name-like labels to the extractor, never contact details.
type firstNamePolicy struct {
	Names string `yaml:"names"`
	Aliases map[string]string `yaml:"aliases"`
	Decoration string `yaml:"decoration"`
	Joined string `yaml:"joined"`
	Nickname string `yaml:"nickname"`
	Surname string `yaml:"surname"`
	Introduction string `yaml:"introduction"`
	lookup map[string]string
	decoration, joined, surname, introduction, nickname *regexp.Regexp
}

func (p *firstNamePolicy) compile() error {
	fail := func(key string) error { return fmt.Errorf("invalid daily_greeting.first_names.%s", key) }
	for _, field := range []struct {
		key, pattern string
		groups int
		target **regexp.Regexp
	}{
		{"decoration",p.Decoration,0,&p.decoration}, {"joined",p.Joined,2,&p.joined},
		{"surname",p.Surname,0,&p.surname}, {"introduction",p.Introduction,1,&p.introduction},
		{"nickname",p.Nickname,0,&p.nickname},
	} {
		re,err:=regexp.Compile(field.pattern)
		if err!=nil || re.MatchString("") || re.NumSubexp()!=field.groups { return fail(field.key) }
		*field.target=re
	}
	p.lookup=map[string]string{}
	word:=regexp.MustCompile(`^\p{Lu}\p{Ll}+$`)
	for _,name:=range strings.Fields(p.Names) {
		key:=strings.ToLower(name)
		if !word.MatchString(name) || p.lookup[key]!="" {return fail("names")}
		p.lookup[key]=name
	}
	if len(p.lookup)==0 {return fail("names")}
	if len(p.Aliases)==0 {return fail("aliases")}
	for name,aliases:=range p.Aliases {
		if p.lookup[strings.ToLower(name)]!=name || strings.TrimSpace(aliases)=="" {return fail("aliases")}
		for _,alias:=range strings.Fields(aliases) {
			key:=strings.ToLower(alias)
			if !word.MatchString(alias) || p.lookup[key]!="" {return fail("aliases")}
			p.lookup[key]=name
		}
	}
	return nil
}

func memoryClientName(raw string) string {
	p:=activeSpecBundle.dailyGreeting.FirstNames
	label:=strings.TrimSpace(p.decoration.ReplaceAllString(raw,""))
	parts:=strings.Fields(label)
	if len(parts)>activeSpecBundle.language.NameWords || strings.EqualFold(label,activeSpecBundle.language.DefaultClient) || p.nickname.MatchString(label) {
		return ""
	}
	if m:=p.joined.FindStringSubmatch(label); m!=nil {
		parts=m[1:]
	}
	var name string
	for _,part:=range parts {
		if full:=p.lookup[strings.ToLower(part)];full!="" {
			if name!="" {return ""}
			name=full
		} else if !p.surname.MatchString(part) {
			return ""
		}
	}
	return name
}

func memoryDigests(lines []memoryLine, bot bool, name ...string) []string {
	hash := sha256.New()
	encoder := json.NewEncoder(hash)
	encoder.Encode(botPrompt("conversation_memory"))
	encoder.Encode(activeSpecBundle.dailyGreeting.FirstNames)
	if bot && len(lines) > 0 {
		encoder.Encode(lines[0].SentAt.Location().String())
	}
	if len(name) > 0 && name[0] != "" {
		encoder.Encode(name[0])
	}
	digests := make([]string, len(lines))
	for i, line := range lines {
		// Test messages receive their database timestamp only after generation.
		if bot {
			line.SentAt = time.Time{}
		}
		encoder.Encode(line)
		digests[i] = fmt.Sprintf("%x", hash.Sum(nil))
	}
	return digests
}

func validMemoryField(field string) bool {
	switch field {
	case "Service", "Branch", "Master", "Level", "Schedule", "OriginalSchedule", "Wishes", "GenderHint", "OtherRecipient":
		return true
	}
	return false
}


func haircutCorrection(text string) string {
	p := activeSpecBundle.language
	key := strings.Trim(strings.TrimPrefix(strings.Trim(serviceKey(text), " .!?"), p.CorrectionPrefix), " .!?")
	return p.HaircutCorrections[key]
}

func haircutChoice(text string) string {
	matches := botPattern("haircut_gender_word").FindAllStringSubmatch(text, -1)
	if len(matches) != 1 {
		return ""
	}
	return activeSpecBundle.language.GenderWords[strings.ToLower(matches[0][1])]
}

func normalizeServiceFact(facts conversationFacts) {
	if fact, ok := facts["Service"]; ok && activeSpecBundle != nil {
		fact.Value, _ = activeSpecBundle.baseServices.normalize(fact.Value)
		facts["Service"] = fact
	}
}

type memoryFailure struct {
	stage string
	cause error
}

func (e memoryFailure) Error() string { return e.stage }
func (e memoryFailure) Unwrap() error { return e.cause }

func memoryFailureReason(err error) string {
	const prefix = "Не удалось обновить память диалога · "
	var failure memoryFailure
	if errors.As(err, &failure) {
		prefixStage := prefix + failure.stage
		if failure.cause == nil || failure.cause == errStructuredModelReply {
			return prefixStage
		}
		return prefixStage + " · " + safeCause(failure.cause)
	}
	return prefix + safeCause(err)
}

func applyMemoryPatch(input memoryInput, patch memoryPatch) (conversationFacts, error) {
	next := maps.Clone(input.Previous)
	if patch.Reset || next == nil {
		next = conversationFacts{}
		if name, ok := input.Previous["ClientFirstName"]; ok {
			next["ClientFirstName"] = name
		}
		if hint, ok := input.Previous["GenderHint"]; ok {
			next["GenderHint"] = hint
		}
	}
	for i, field := range patch.Clear {
		if !validMemoryField(field) {
			return nil, memoryFailure{fmt.Sprintf("clear[%d] · неизвестное поле (clear_invalid)", i), errStructuredModelReply}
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
	for i, change := range patch.Set {
		line, ok := sources[change.Source]
		value := strings.TrimSpace(change.Value)
		var problem string
		switch {
		case !ok:
			problem = "нет ссылки на новое сообщение клиента (source_invalid)"
		case !validMemoryField(change.Field):
			problem = "неизвестное поле (field_invalid)"
		case seen[change.Field]:
			problem = "повтор поля (field_duplicate)"
		case value == "":
			problem = "пустое значение (empty)"
		case utf8.RuneCountInString(value) > activeSpecBundle.modelLimits.MemoryValueCharacters:
			problem = "превышена длина значения (too_long)"
		case strings.Contains(value, "[phone]") || strings.Contains(value, "[email]"):
			problem = "контактные данные (contact)"
		}
		if problem != "" {
			return nil, memoryFailure{fmt.Sprintf("set[%d] · %s", i, problem), errStructuredModelReply}
		}
		seen[change.Field] = true
		source := line.ID
		value = normalizeMemoryValue(change.Field, value)
		if change.Field == "Level" {
			if value != activeSpecBundle.language.AnyLevel && activeSpecBundle.bookingContext.TierNames[value] == "" {
				return nil, memoryFailure{fmt.Sprintf("set[%d] · неизвестная категория (unknown_master_level)", i), errStructuredModelReply}
			}
		}
		if change.Field == "GenderHint" {
			if input.ClientName == "" || (value != "женский" && value != "мужской") || strings.HasPrefix(next["GenderHint"].Source, "haircut:") {
				continue
			}
			source = "name:" + source
		}
		next[change.Field] = memoryFact{Value: value, Source: source, SentAt: line.SentAt,
			LevelRequired: change.Field == "Level" && value != activeSpecBundle.language.AnyLevel && patch.LevelRequired,
			MasterPreferred: change.Field == "Master" && patch.MasterPreferred,
			AnyMaster: change.Field == "Master" && botPattern("any_master").MatchString(value)}
	}
	anyLevel := activeSpecBundle.language.AnyLevel
	if master := next["Master"]; seen["Master"] && master.AnyMaster && !seen["Level"] {
		next["Level"] = memoryFact{Value: anyLevel, Source: master.Source, SentAt: master.SentAt}
	}
	if seen["Level"] && next["Level"].Value != anyLevel && next["Master"].AnyMaster {
		delete(next, "Master")
	}
	// A bare correction can follow an offer even when the extractor omits a change.
	if len(input.New) > 0 && !patch.Reset && !seen["Service"] && strings.Contains(serviceKey(next["Service"].Value), activeSpecBundle.language.HaircutRoot) {
		line := input.New[len(input.New)-1]
		if choice := haircutCorrection(line.Text); line.Role == "client" && choice != "" {
			next["Service"] = memoryFact{Value: choice, Source: line.ID, SentAt: line.SentAt}
			seen["Service"] = true
		}
	}
	// The sender's preference survives a booking for someone else, but is
	// neither updated from nor applied to that booking.
	if next["OtherRecipient"].Value != "" {
		delete(next, "GenderHint")
		if previous, ok := input.Previous["GenderHint"]; ok {
			next["GenderHint"] = previous
		}
	} else if service := next["Service"]; seen["Service"] {
		line := sources[service.Source]
		if hint := haircutChoice(line.Text); hint != "" && hint == haircutChoice(service.Value) && strings.Contains(serviceKey(service.Value), activeSpecBundle.language.HaircutRoot) {
			next["GenderHint"] = memoryFact{Value: hint, Source: "haircut:" + line.ID, SentAt: line.SentAt}
		}
	}
	if strings.HasPrefix(next["Branch"].Source, "visit:") &&
		(next["OtherRecipient"].Value != "" || next["Master"].Value != "") {
		delete(next, "Branch")
	}
	if strings.HasPrefix(next["Branch"].Source, "staff:") &&
		(next["Master"].Value != input.Previous["Master"].Value || next["Service"].Value != input.Previous["Service"].Value ||
			next["Level"].Value != input.Previous["Level"].Value) {
		delete(next, "Branch")
	}
	// Keep the request, but discard catalog bindings when its scope changes.
	if next["Branch"] != input.Previous["Branch"] || next["Level"] != input.Previous["Level"] ||
		next["OtherRecipient"] != input.Previous["OtherRecipient"] {
		for _, field := range []string{"Service", "Master"} {
			if fact, ok := next[field]; ok {
				fact.BranchID, fact.CatalogID, fact.CatalogName = 0, 0, ""
				next[field] = fact
			}
		}
	}
	// Only the client's own text supplies contacts, independently of model output.
	profileName:=memoryClientName(input.ClientName)
	for _, line := range input.New {
		if line.Role != "client" {
			continue
		}
		if profileName!="" && next["ClientFirstName"].Value=="" {
			next["ClientFirstName"]=memoryFact{Value:profileName,Source:"profile:"+line.ID,SentAt:line.SentAt}
		}
		if m:=activeSpecBundle.dailyGreeting.FirstNames.introduction.FindStringSubmatch(line.Text); m!=nil {
			if name:=memoryClientName(m[1]);name!="" {
				next["ClientFirstName"]=memoryFact{Value:name,Source:"self:"+line.ID,SentAt:line.SentAt}
			}
		}
		for _, phone := range phoneCandidates(line.Text) {
			if bookingPhone(phone) != "" {
				next["Phone"] = memoryFact{Value: phone, Source: line.ID, SentAt: line.SentAt}
			}
		}
		for _, email := range modelEmail.FindAllString(line.Text, -1) {
			next["Email"] = memoryFact{Value: email, Source: line.ID, SentAt: line.SentAt}
		}
	}
	normalizeServiceFact(next)
	return next, nil
}

// CRM uses the original structured contact. Do not copy its digits into
// subsequent model instructions when passing saved facts as context.
func modelFacts(facts conversationFacts) conversationFacts {
	if facts["Phone"].Value=="" && facts["ClientFirstName"].Value=="" {
		return facts
	}
	copy := maps.Clone(facts)
	delete(copy, "Phone")
	delete(copy, "ClientFirstName")
	return copy
}

func (m polzaModel) remember(ctx context.Context, input memoryInput) (memoryPatch, botUsage, error) {
	input.Previous = modelFacts(input.Previous)
	var patch memoryPatch
	usage, err := m.complete(ctx, "Память диалога", m.config.Extraction, botPrompt("conversation_memory"), input, &patch)
	return patch, usage, err
}

type memoryExtractor interface {
	remember(context.Context, memoryInput) (memoryPatch, botUsage, error)
}

func firstReplyTime(lines []memoryLine, now time.Time, replay bool) time.Time {
	if len(lines) == 0 || lines[len(lines)-1].Role != "client" {
		return time.Time{}
	}
	if replay {
		now = lines[len(lines)-1].SentAt.In(now.Location())
	}
	today := now.Format(time.DateOnly)
	for _, line := range lines {
		if line.Role == "operator" && !line.SentAt.After(now) && line.SentAt.In(now.Location()).Format(time.DateOnly) == today {
			return time.Time{}
		}
	}
	return now
}

type memoryResult struct {
	memoryArchive
	HistoryCount int
	HistoryTimes []time.Time
	greetingAt    time.Time
	historyLoaded bool
	digest string
	Before, After, Prior conversationFacts
	Processed     int
	Recent        []dialogPreviewLine
}

var memoryInProgress sync.Map

func (r memoryRequest) resolve(ctx context.Context, model memoryExtractor, turn *botTurn) (memoryResult, error) {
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
			return result, memoryFailure{"ожидание параллельного обновления (wait)", ctx.Err()}
		case <-current.(chan struct{}):
		}
	}
	now := turn.CreatedAt.In(organizationLocation(ctx))
	if !turn.ReferenceAt.IsZero() {
		now = turn.ReferenceAt.In(now.Location())
	}
	lines, err := r.lines(ctx, now)
	if err != nil {
		var failure memoryFailure
		if errors.As(err, &failure) {
			return result, err
		}
		return result, memoryFailure{"чтение истории (history_read)", err}
	}
	// Use the full, cursor-bounded history even on a memory cache hit.
	if j := currentJudge(ctx); j != nil { j.history(lines) }
	if identity, _ := ctx.Value(dialogIdentityKey{}).(*dialogIdentity); identity != nil {
		identity.recent, identity.conflict = recentDialogPhone(lines)
	}
	result.historyLoaded = true
	result.selectHistory(lines)
	result.greetingAt = firstReplyTime(lines, now, r.replay)
	name := memoryClientName(r.clientName)
	if r.sandbox == nil && r.botID == "" {
		var displayName string
		err := r.db.QueryRowContext(ctx, `SELECT COALESCE(display_name,'') FROM dialog_profiles
 WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4`,
			r.tenant, r.key.Provider, r.key.AccountID, r.key.ConversationID).Scan(&displayName)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return result, memoryFailure{"чтение профиля (profile_read)", err}
		}
		if strings.TrimSpace(displayName)!="" {
			name = memoryClientName(displayName)
		}
	}
	digests := memoryDigests(lines, r.botID != "", name)
	facts, offset, err := r.savedFacts(ctx, scope, digests, now)
	if err != nil {
		return result, err
	}
	var raw []byte
	result.Before = facts
	limits := activeSpecBundle.modelLimits
	// Cold loads and backfills rebuild the active task in bounded batches.
	// Older messages still participate in the digest and archive search.
	if len(lines)-offset > limits.RecentMessages {
		offset = len(lines)-limits.RecentMessages
		facts = conversationFacts{}
		result.Before = nil
	}
	for offset < len(lines) {
		end := offset
		size := 0
		for end < len(lines) && end-offset < limits.MemoryBatchMessages && size < limits.MemoryBatchBytes {
			size += len(lines[end].Text)
			end++
		}
		input := memoryInput{ClientName: name, Previous: facts, Context: lines[max(0, offset-limits.MemoryContextMessages):offset], New: lines[offset:end]}
		if end == len(lines) {
			input.Archive = result.memoryArchive.available()
		}
		// Only expose previous preferences as background if the sole missing
		// message is the current one. Never default from an unverified update.
		if end == len(lines) && end-offset == 1 {
			result.Prior = maps.Clone(facts)
			delete(result.Prior, "Schedule")
			delete(result.Prior, "OriginalSchedule")
		}
		patch, usage, err := model.remember(ctx, input)
		turn.Usage.add(usage)
		if err != nil {
			if errors.Is(err, errStructuredModelReply) {
				return result, memoryFailure{"неверная структура ответа модели (model_invalid)", errStructuredModelReply}
			}
			return result, memoryFailure{"запрос модели (model_request)", err}
		}
		next, err := applyMemoryPatch(input, patch)
		if err != nil {
			return result, err
		}
		if r.sandbox != nil {
			facts = next
		} else {
			data, err := json.Marshal(next)
			if err != nil {
				return result, memoryFailure{"кодирование снимка (snapshot_encode)", err}
			}
			err = r.db.QueryRowContext(ctx, `INSERT INTO conversation_memory(tenant_id,scope,digest,message_count,facts)
    VALUES($1,$2,$3,$4,$5) ON CONFLICT(tenant_id,scope,digest)
    DO UPDATE SET facts=conversation_memory.facts RETURNING facts`, r.tenant, scope, digests[end-1], end, data).Scan(&raw)
			if err != nil {
				return result, memoryFailure{"запись снимка (snapshot_write)", err}
			}
			facts = conversationFacts{}
			if err := json.Unmarshal(raw, &facts); err != nil {
				return result, memoryFailure{"разбор сохранённого снимка (snapshot_decode)", err}
			}
		}
		normalizeServiceFact(facts)
		result.Processed += end - offset
		offset = end
	}
	result.digest = digests[len(digests)-1]
	result.After = maps.Clone(facts)
	// Keep future explicit dates across midnight, expire stale relative requests.
	if schedule, ok := facts["Schedule"]; ok && !schedule.current(now) {
		delete(result.After, "Schedule")
	}
	return result, nil
}

var memoryDate = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`)

func (r memoryRequest) savedFacts(ctx context.Context, scope string, digests []string, now time.Time) (conversationFacts, int, error) {
	var raw []byte
	var offset int
	facts := conversationFacts{}
	if r.sandbox == nil {
		err := r.db.QueryRowContext(ctx, `SELECT message_count,facts FROM conversation_memory
 WHERE tenant_id=$1 AND scope=$2 AND digest=ANY($3::text[])
 ORDER BY message_count DESC LIMIT 1`, r.tenant, scope, digests).Scan(&offset, &raw)
		if err == nil {
			if offset < 1 || offset > len(digests) || json.Unmarshal(raw, &facts) != nil || facts == nil {
				return nil, 0, memoryFailure{"повреждён сохранённый снимок (snapshot_invalid)", nil}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, 0, memoryFailure{"чтение снимка (snapshot_read)", err}
		}
	}
	if branch := facts["Branch"]; (strings.HasPrefix(branch.Source, "staff:") || strings.HasPrefix(branch.Source, "visit:")) &&
		branch.SentAt.In(now.Location()).Format(time.DateOnly) != now.Format(time.DateOnly) {
		delete(facts, "Branch")
	}
	normalizeServiceFact(facts)
	return facts, offset, nil
}

func (fact memoryFact) current(now time.Time) bool {
	today := now.Format(time.DateOnly)
	dates := memoryDate.FindAllString(fact.Value, -1)
	if len(dates) == 0 {
		return fact.SentAt.In(now.Location()).Format(time.DateOnly) == today
	}
	return slices.ContainsFunc(dates, func(date string) bool { return validBookingRange(date, date, 0) && date >= today })
}

// The extractor can repeat a shared preference inside each date option.
// Only collapse identical required names. Preserve genuinely different scopes.
func collapseSharedMaster(d *botDecision) {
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

type staffBranchMatch struct {
	branch BookingBranch
	master BookingMaster
}


func catalogWords(text string) []string {
	return botPattern("staff_words").FindAllString(strings.ReplaceAll(strings.ToLower(text), "ё", "е"), -1)
}

func staffNameMatches(request, name string) bool {
	if serviceKey(request) == serviceKey(name) && len(catalogWords(request)) > 0 {
		return true
	}
	want, got := catalogWords(request), catalogWords(name)
	if len(got) > 2 && slices.Contains(activeSpecBundle.language.MasterTitles, got[2]) {
		got = got[:2]
	}
	if len(want) == 1 && len(got) > 0 {
		return len([]rune(want[0])) > 1 && slices.Contains(got, want[0])
	}
	if len(want) != 2 || len(got) != 2 {
		return len(want) > 2 && slices.Equal(want, got)
	}
	part := func(a, b string) bool {
		return a == b || len([]rune(a)) == 1 && strings.HasPrefix(b, a) ||
			len([]rune(b)) == 1 && strings.HasPrefix(a, b)
	}
	return (len([]rune(want[0])) > 1 || len([]rune(want[1])) > 1) &&
		(part(want[0], got[0]) && part(want[1], got[1]) || part(want[0], got[1]) && part(want[1], got[0]))
}

// Specialties can distinguish namesakes, but never establish availability.
func staffSpecialtyMatches(service, specialty string) bool {
	words := catalogWords(specialty)
	matched := false
	for _, word := range catalogWords(service) {
		if len([]rune(word)) < activeSpecBundle.language.SpecialtyWord {
			continue
		}
		stem := strings.TrimRight(word, activeSpecBundle.language.SpecialtyEndings)
		if len([]rune(stem)) < activeSpecBundle.language.SpecialtyStem || !slices.ContainsFunc(words, func(w string) bool {
			return strings.TrimRight(w, activeSpecBundle.language.SpecialtyEndings) == stem
		}) {
			return false
		}
		matched = true
	}
	return matched
}

func staffDirectoryMatches(ctx context.Context, catalog BookingCatalog, branches []BookingBranch, name string) ([]staffBranchMatch, error) {
	var matches []staffBranchMatch
	for _, branch := range branches {
		var staff []BookingMaster
		var err error
		if directory, ok := catalog.(interface {
			branchStaff(context.Context, BookingBranch) ([]BookingMaster, error)
		}); ok {
			staff, err = directory.branchStaff(ctx, branch)
		} else {
			staff, err = catalog.GetMasters(ctx, branch.ID, 0)
		}
		if err != nil {
			return nil, err
		}
		for _, m := range staff {
			if m.ID > 0 && staffNameMatches(name, m.Name) {
				matches = append(matches, staffBranchMatch{branch, m})
			}
		}
	}
	return matches, nil
}

func filterStaffSpecialty(matches []staffBranchMatch, service string) []staffBranchMatch {
	if len(matches) > 1 && service != "" && !slices.ContainsFunc(matches, func(m staffBranchMatch) bool {
		return strings.TrimSpace(m.master.Specialization) == ""
	}) {
		matches = slices.DeleteFunc(matches, func(m staffBranchMatch) bool {
			return !staffSpecialtyMatches(service, m.master.Specialization)
		})
	}
	return matches
}

func findStaffBranch(ctx context.Context, catalog BookingCatalog, branches []BookingBranch, name, service string) (staffBranchMatch, error) {
	matches, err := staffDirectoryMatches(ctx, catalog, branches, name)
	if err != nil {
		return staffBranchMatch{}, err
	}
	matches = filterStaffSpecialty(matches, service)
	if len(matches) == 1 {
		return matches[0], nil
	}
	return staffBranchMatch{}, nil
}

func (r memoryRequest) rememberDerivedBranch(ctx context.Context, memory memoryResult, branch BookingBranch, source string, now time.Time) error {
	fact := memoryFact{Value: shortBranchName(branch.Name), Source: fmt.Sprintf("%s:%d", source, branch.ID), SentAt: now, BranchID: branch.ID}
	if r.sandbox != nil {
		old, exists := memory.After["Branch"]
		if !exists || strings.HasPrefix(old.Source, "visit:") || (source == "staff" && strings.HasPrefix(old.Source, "staff:")) {
			memory.After["Branch"] = fact
		}
		return nil
	}
	raw, err := json.Marshal(fact)
	if err != nil {
		return err
	}
	result, err := r.db.ExecContext(ctx, `UPDATE conversation_memory SET facts=jsonb_set(facts,'{Branch}',$4::jsonb)
 WHERE tenant_id=$1 AND scope=$2 AND digest=$3 AND
 (NOT (facts ? 'Branch') OR facts->'Branch'->>'Source' LIKE 'visit:%'
 OR ($5='staff' AND facts->'Branch'->>'Source' LIKE 'staff:%'))`, r.tenant, r.scope(), memory.digest, raw, source)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 1 {
		memory.After["Branch"] = fact
	}
	return err
}

var singleSchedule = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?:,? (?:в )?([01]?\d|2[0-3]):([0-5]\d))?$`)

func normalizeMemoryValue(field, value string) string {
	value = strings.Join(strings.Fields(value), " ")
	switch field {
	case "Level":
		if level := activeSpecBundle.language.LevelAliases[serviceKey(value)]; level != "" {
			return level
		}
	case "Schedule", "OriginalSchedule":
		if m := singleSchedule.FindStringSubmatch(value); m != nil && m[2] != "" {
			return m[1] + " " + strings.Repeat("0", 2-len(m[2])) + m[2] + ":" + m[3]
		}
	case "GenderHint", "OtherRecipient":
		return strings.ToLower(value)
	}
	return value
}

func (m memoryResult) canBindService(field string, fact memoryFact) bool {
	old := m.After["Service"]
	return field == "Service" && m.digest != "" && old.CatalogID == 0 &&
		old.Value != "" && old.Value == fact.Value && old.Source == fact.Source &&
		fact.CatalogID > 0 && fact.CatalogName != "" && fact.BranchID > 0 &&
		m.After["Branch"].BranchID == fact.BranchID
}

// On replay only fill a missing service binding in the same branch.
// Keep the wording independent of branch-specific catalog names.
func (r memoryRequest) saveCatalogFact(ctx context.Context, memory memoryResult, field string, fact memoryFact) error {
	old := memory.After[field]
	if memory.Processed == 0 && !memory.canBindService(field, fact) {
		return nil
	}
	if old.Value == "" || old == fact {
		return nil
	}
	if r.sandbox != nil {
		memory.After[field] = fact
		return nil
	}
	raw, err := json.Marshal(fact)
	if err != nil {
		return err
	}
	result, err := r.db.ExecContext(ctx, `UPDATE conversation_memory SET facts=jsonb_set(facts,ARRAY[$4::text],$5::jsonb)
 WHERE tenant_id=$1 AND scope=$2 AND digest=$3 AND facts->$4::text->>'Source'=$6 AND facts->$4::text->>'Value'=$7
 AND ($8::boolean OR (NOT (facts->'Service' ? 'CatalogID') AND facts->'Branch'->>'BranchID'=$9))`,
		r.tenant, r.scope(), memory.digest, field, raw, old.Source, old.Value, memory.Processed > 0, fmt.Sprint(fact.BranchID))
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 1 {
		memory.After[field] = fact
	}
	return err
}

func rememberedSchedule(ctx context.Context, now time.Time) (string, string) {
	facts, _ := ctx.Value(memoryFactsKey{}).(conversationFacts)
	s := normalizeMemoryValue("Schedule", facts["Schedule"].Value)
	m := singleSchedule.FindStringSubmatch(s)
	if m == nil || !validBookingRange(m[1], m[1], 0) || m[1] < now.Format(time.DateOnly) {
		return "", ""
	}
	if m[2] == "" {
		return m[1], ""
	}
	return m[1], m[2] + ":" + m[3]
}

func rememberedServiceID(fact memoryFact, branch int64, services []BookingService) int64 {
	if fact.Value == "" {
		return 0
	}
	var id int64
	for _, s := range services {
		if fact.BranchID == branch && fact.CatalogID != 0 {
			if s.ID == fact.CatalogID && s.Name == fact.CatalogName {
				return s.ID
			}
		} else if serviceKey(fact.Value) == serviceKey(s.Name) {
			if id != 0 {
				return 0
			}
			id = s.ID
		}
	}
	return id
}

func uniqueMemoryMaster(fact memoryFact, branch int64, masters []BookingMaster) BookingMaster {
	var match BookingMaster
	if fact.Value == "" {
		return match
	}
	for _, m := range masters {
		if fact.BranchID == branch && fact.CatalogID != 0 {
			if m.ID == fact.CatalogID && m.Name == fact.CatalogName {
				return m
			}
		} else if staffNameMatches(fact.Value, m.Name) {
			if match.ID != 0 {
				return BookingMaster{}
			}
			match = m
		}
	}
	return match
}

func memoryDefaults(ctx context.Context, d *botDecision) {
	facts, _ := ctx.Value(memoryFactsKey{}).(conversationFacts)
	if !d.ChangeService && len(d.Participants) == 0 {
		saved := facts["Service"].Value
		key := serviceKey(d.RequestedService)
		_, base := activeSpecBundle.baseServices.lookup[key]
		// A shorter base phrase can omit a qualifier from the same request.
		if key == "" || (base && strings.Contains(" "+serviceKey(saved)+" ", " "+key+" ")) {
			d.RequestedService = saved
		}
	}
	if !d.AnyMaster && !slices.ContainsFunc(d.Alternatives, alternativeMasters) {
		fact := facts["Master"]
		fromMemory := d.RequestedMaster == "" && d.MasterLevel == ""
		if fromMemory {
			d.RequestedMaster = fact.Value
			d.MasterPreferred = fact.MasterPreferred
			if fact.Value != "" && !fact.AnyMaster && facts["Level"].LevelRequired {
				level := normalizeMemoryValue("Level", facts["Level"].Value)
				if _, ok := activeSpecBundle.bookingContext.Levels[level]; ok {
					d.MasterLevel, d.LevelRequired = level, true
				}
			}
		}
		// Older snapshots only stored the phrase. Never resolve it as a staff name.
		if (fromMemory && fact.AnyMaster) || botPattern("any_master").MatchString(serviceKey(d.RequestedMaster)) {
			d.RequestedMaster = ""
			d.AnyMaster = d.MasterLevel == ""
		}
	}
	collapseSharedMaster(d)
	if !d.AnyMaster && d.MasterLevel == "" && d.RequestedMaster == "" && !slices.ContainsFunc(d.Alternatives, alternativeMasters) {
		level := normalizeMemoryValue("Level", facts["Level"].Value)
		if _, ok := activeSpecBundle.bookingContext.Levels[level]; ok {
			d.MasterLevel = level
			d.LevelRequired = facts["Level"].LevelRequired
		} else if level == activeSpecBundle.language.AnyLevel && d.MasterID == 0 {
			d.AnyMaster = true
		}
	}
	if d.Wishes == "" && !d.ClearWishes {
		d.Wishes = facts["Wishes"].Value
	}
}
