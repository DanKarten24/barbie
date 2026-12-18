package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

type bookingPreferences struct {
	LevelRequired bool `json:",omitempty"`
	MasterPreferred bool `json:",omitempty"`
	OfferTier string `json:",omitempty"`
	OfferOtherStaff bool `json:",omitempty"`
	BranchFromVisit bool `json:",omitempty"`
	ProposedBranchID int64 `json:",omitempty"`
	RequestedMaster string `json:",omitempty"`
	MasterLevel     string `json:",omitempty"`
	Wishes          string `json:",omitempty"`
	PreferredTime   string `json:",omitempty"`
}

type bookingContextPolicy struct {
	CatalogBaseLevel string `yaml:"catalog_base_level"`
	CatalogLevelSuffix string `yaml:"catalog_level_suffix"`
	levelSuffix *regexp.Regexp
	StaffLevelSuffix string `yaml:"staff_level_suffix"`
	staffSuffix *regexp.Regexp
	UseServiceLevel *bool `yaml:"use_service_level_binding"`
	TierOrder []string `yaml:"alternative_level_order"`
	TierNames map[string]string `yaml:"level_labels"`
	TierGenitive map[string]string `yaml:"level_genitive"`
	Confirmations confirmationPolicy `yaml:"confirmation_history"`
	PhoneHistoryMinutes int `yaml:"phone_history_minutes"`
	HistoryHours int               `yaml:"history_hours"`
	Levels       map[string]string `yaml:"master_levels"`
	Decline      string `yaml:"explicit_decline"`
	decline      *regexp.Regexp
	patterns     map[string]*regexp.Regexp
}

func (p *bookingContextPolicy) compile(source string) error {
	if err := validateSpecSection(source, routerSpecPath, "bot_booking_context", p); err != nil {
		return err
	}
	if err := p.Confirmations.compile(); err != nil {
		return err
	}
	if p.PhoneHistoryMinutes < 1 || p.PhoneHistoryMinutes > 1440 {
		return fmt.Errorf("%s: invalid phone_history_minutes", routerSpecPath)
	}
	if p.HistoryHours < 1 || p.HistoryHours > 168 || len(p.Levels) == 0 {
		return fmt.Errorf("%s: invalid bot_booking_context", routerSpecPath)
	}
	decline, err := regexp.Compile(`\A(?:` + p.Decline + `)\z`)
	if err != nil || decline.MatchString("") || decline.MatchString("нет") {
		return fmt.Errorf("%s: invalid explicit_decline", routerSpecPath)
	}
	if p.UseServiceLevel == nil {
		return fmt.Errorf("%s: missing use_service_level_binding", routerSpecPath)
	}
	if p.Levels[p.CatalogBaseLevel] == "" {
		return fmt.Errorf("%s: invalid catalog_base_level", routerSpecPath)
	}
	suffix, err := regexp.Compile(p.CatalogLevelSuffix)
	if err != nil || suffix.NumSubexp() != 1 || suffix.MatchString("") || !strings.HasSuffix(p.CatalogLevelSuffix, "$") {
		return fmt.Errorf("%s: invalid catalog_level_suffix", routerSpecPath)
	}
	p.levelSuffix = suffix
	staff, err := regexp.Compile(p.StaffLevelSuffix)
	if err != nil || staff.NumSubexp() != 1 || staff.MatchString("") || !strings.HasSuffix(p.StaffLevelSuffix, "$") {
		return fmt.Errorf("%s: invalid staff_level_suffix", routerSpecPath)
	}
	p.staffSuffix = staff
	seen := map[string]bool{}
	for _, level := range p.TierOrder {
		if seen[level] || p.Levels[level] == "" {
			return fmt.Errorf("%s: invalid alternative_level_order", routerSpecPath)
		}
		seen[level] = true
		if strings.TrimSpace(p.TierNames[level]) == "" {
			return fmt.Errorf("%s: missing level_labels.%s", routerSpecPath, level)
		}
		if strings.TrimSpace(p.TierGenitive[level]) == "" {
			return fmt.Errorf("%s: missing level_genitive.%s", routerSpecPath, level)
		}
	}
	if len(seen) != len(p.Levels) {
		return fmt.Errorf("%s: incomplete alternative_level_order", routerSpecPath)
	}
	p.decline = decline
	p.patterns = make(map[string]*regexp.Regexp)
	for level, pattern := range p.Levels {
		re, err := regexp.Compile(pattern)
		if err != nil || level == "" || re.MatchString("") {
			return fmt.Errorf("%s: invalid master level %q", routerSpecPath, level)
		}
		p.patterns[level] = re
	}
	return nil
}

func (p bookingContextPolicy) eligible(masters []BookingMaster, level string) []BookingMaster {
	if level == "" {
		return masters
	}
	var matches []BookingMaster
	for _, m := range masters {
		// Overlapping classifications do not establish a staff level.
		specialization := strings.TrimSpace(m.Specialization)
		if alias := activeSpecBundle.language.LevelAliases[serviceKey(specialization)]; alias != "" {
			if alias == level {
				matches = append(matches, m)
			}
			continue
		}
		if !p.patterns[level].MatchString(specialization) {
			continue
		}
		ambiguous := false
		for other, re := range p.patterns {
			if other != level && re.MatchString(specialization) {
				ambiguous = true
				break
			}
		}
		if !ambiguous {
			matches = append(matches, m)
		}
	}
	return matches
}

func (s *botState) clearOffer() {
	s.OfferTier, s.OfferOtherStaff = "", false
	s.Options, s.Selected, s.OfferID, s.ConfirmedOfferID, s.OfferAt = nil, nil, "", "", time.Time{}
}

// Only options awaiting selection use the selection timeout. A chosen slot
// is never evidence of availability, even immediately after selection.
func (s botState) currentOffer(now time.Time) bool {
	if s.OfferID == "" || now.Before(s.OfferAt) {
		return false
	}
	if s.Selected != nil {
		return s.Selected.StartAt.After(now)
	}
	return now.Sub(s.OfferAt) <= botOfferTTL()
}

func (s botState) pendingConfirmation(now time.Time) bool {
	return s.Intent == "intent_booking_create" && s.Step == "confirmation" &&
		s.Selected != nil && s.ConfirmedOfferID == "" && s.Handoff == nil && s.currentOffer(now)
}

// A regenerated draft for the latest input may have replaced the state that
// produced the delivered question. Only consider that direct exchange, in
// this conversation, published before the outbound message (second precision).
func recoverSentState(ctx context.Context, db *sql.DB, org int64, login, conversation string, version int64, messages []dialogMessage) ([]byte, error) {
	n := len(messages)
	if n < 3 || version == 0 {
		return nil, nil
	}
	source, sent, last := messages[n-3], messages[n-2], messages[n-1]
	if source.Outgoing || source.Local == "" || !sent.Outgoing || last.Outgoing || strings.TrimSpace(sent.Text) == "" {
		return nil, nil
	}
	at, err := time.Parse(time.RFC3339Nano, sent.Timestamp)
	if err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, `SELECT turn->'State',turn->>'Reply' FROM pilot_turns
		WHERE tenant_id=$1 AND login=$2 AND conversation_id=$3 AND version<=$4
		AND ((turn->'State'->>'PreviewSource'=$5 AND turn->'State'->>'PreviewReplyHash'<>'')
		  OR (turn->'State'->>'CancelQuestionSource'=$5 AND turn->'State'->>'CancelQuestionHash'<>''))
		AND created_at < date_trunc('second',$6::timestamptz)+interval '1 second'
		ORDER BY version DESC`, org, login, conversation, version, source.Local, at)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hash := previewReplyHash(sent.Text)
	for rows.Next() {
		var raw []byte
		var text string
		if err := rows.Scan(&raw, &text); err != nil {
			return nil, err
		}
		if previewReplyHash(text) != hash {
			continue
		}
		var s botState
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, err
		}
		if s.SpecsVersion != botSpecsVersion || s.Handoff != nil || s.ConfirmedOfferID != "" {
			return nil, nil
		}
		// Check legacy fingerprints against the original text before upgrading.
		original := dialogMessage{Outgoing: true, Text: text}
		switch {
		case s.Intent == "intent_booking_create" && s.PreviewSource == source.Local && matchesSentOffer(original, s.PreviewReplyHash):
			s.PreviewReplyHash = hash
		case s.Intent == "intent_booking_cancel" && s.CancelQuestionSource == source.Local && matchesSentOffer(original, s.CancelQuestionHash):
			s.CancelQuestionHash = hash
		default:
			continue
		}
		s.Version, s.PreviewBase = version, nil
		return json.Marshal(s)
	}
	return nil, rows.Err()
}

func matchesSentOffer(sent dialogMessage, hash string) bool {
	if !sent.Outgoing || hash == "" {
		return false
	}
	if previewReplyHash(sent.Text) == hash || legacyReplyHash(sent.Text) == hash {
		return true
	}
	// Older drafts retained line breaks and omitted trailing spaces.
	lines := strings.Split(sent.Text, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t\r\u00a0")
	}
	return legacyReplyHash(strings.Join(lines, "\n")) == hash
}

func previewBookingContext(stored []byte, version int64, messages []dialogMessage) (botState, []dialogPreviewLine) {
	fresh := botState{Version: version}
	last := messages[len(messages)-1]
	end, err := time.Parse(time.RFC3339Nano, last.Timestamp)
	if err != nil {
		return fresh, nil
	}
	cutoff := end.Add(-time.Duration(activeSpecBundle.bookingContext.HistoryHours) * time.Hour)
	var saved botState
	valid := json.Unmarshal(stored, &saved) == nil && saved.Version == version && saved.SpecsVersion == botSpecsVersion && saved.Intent == "intent_booking_create" && saved.Handoff == nil && saved.ConfirmedOfferID == "" && saved.PreviewSource != ""
	retry := valid && saved.PreviewSource == last.Local && saved.PreviewBase != nil
	// Recheck the original sent offer on retries, never the draft for this input.
	if retry {
		base := *saved.PreviewBase
		base.Version, base.PreviewBase = version, nil
		saved = base
		valid = saved.PreviewSource != "" && saved.Intent == "intent_booking_create" && saved.Handoff == nil && saved.ConfirmedOfferID == ""
	}
	// Verify an older direct reply without extending the model history.
	pending := valid && saved.pendingConfirmation(end) && len(messages) >= 3 &&
		matchesSentOffer(messages[len(messages)-2], saved.PreviewReplyHash)
	history := make([]dialogPreviewLine, 0, len(messages)-1)
	anchor := -1
	for i, m := range messages[:len(messages)-1] {
		sent, err := time.Parse(time.RFC3339Nano, m.Timestamp)
		if err != nil || sent.After(end) {
			continue
		}
		if valid && !m.Outgoing && m.Local == saved.PreviewSource &&
			(!sent.Before(cutoff) || pending && i == len(messages)-3) {
			anchor = i
		}
		if sent.Before(cutoff) || strings.TrimSpace(m.Text) == "" {
			continue
		}
		role := "client"
		if m.Outgoing {
			role = "operator"
		}
		history = append(history, dialogPreviewLine{role, m.Text})
	}
	if retry && (anchor < 0 || saved.OfferID == "") {
		if saved.OfferID != "" {
			saved.clearOffer()
			saved.Step, saved.Pending, saved.ExpectedAnswerFor = "", nil, ""
		}
		return saved, history
	}
	if anchor < 0 {
		return fresh, history
	}
	saved.PreviewBase = nil
	// Parameters may survive intervening questions. A draft can authorize a
	// slot reply only when the matching text was actually sent immediately before it.
	sent := messages[len(messages)-2]
	if !matchesSentOffer(sent, saved.PreviewReplyHash) || anchor != len(messages)-3 {
		if p := saved.ProfileSuggestion; p != nil {
			saved.ProfileSuggestion, saved.ProposedServices = nil, nil
			saved.Service, saved.Master = BookingService{}, BookingMaster{}
			saved.FlexibleBooking, saved.BranchChoices = nil, nil
			if p.GuessedBranch {
				saved.Branch, saved.BranchFromVisit = BookingBranch{}, false
			}
		}
		saved.clearOffer()
		saved.Step, saved.Pending, saved.ExpectedAnswerFor = "", nil, ""
	}
	if saved.OfferID == "" { saved.PreviewSource, saved.PreviewReplyHash = "", "" }
	return saved, history
}


func branchKey(s string) string {
	return botPattern("street_prefix").ReplaceAllString(serviceKey(strings.ReplaceAll(shortBranchName(s), ",", " ")), "")
}

// Resolve a remembered address against this tenant's current directory.
func rememberedBranch(ctx context.Context, branches []BookingBranch) (int64, string) {
	facts, _ := ctx.Value(memoryFactsKey{}).(conversationFacts)
	saved := facts["Branch"]
	if saved.Value == "" || strings.HasPrefix(saved.Source, "staff:") || strings.HasPrefix(saved.Source, "visit:") {
		return 0, ""
	}
	want := branchKey(saved.Value)
	matches := func(name string) bool {
		key := branchKey(name)
		return want != "" && (want == key || want == botPattern("house_suffix").ReplaceAllString(key, ""))
	}
	var id int64
	for _, branch := range branches {
		if saved.BranchID != 0 {
			if branch.ID == saved.BranchID {
				return branch.ID, shortBranchName(branch.Name)
			}
			continue
		}
		if matches(branch.Name) || matches(branch.Address) {
			if id != 0 {
				return 0, ""
			}
			id = branch.ID
		}
	}
	return id, saved.Value
}

// Only accept a unique, short customer reply to a branch list. An operator's
// list alone and unconfirmed suggestions cannot establish a preference.
func branchChoiceFromHistory(ctx context.Context, branches []BookingBranch) (int64, string) {
	history, _ := ctx.Value(dialogPreviewContextKey{}).([]dialogPreviewLine)
	normalize := func(s string) string {
		return strings.ToLower(strings.Join(strings.Fields(strings.ReplaceAll(s, ",", " ")), " "))
	}
	for i := len(history) - 1; i > 0; i-- {
		if history[i].Role != "client" || history[i-1].Role != "operator" {
			continue
		}
		text := normalize(history[i].Text)
		if text == "" {
			continue
		}
		question := normalize(history[i-1].Text)
		var id int64
		count := 0
		for _, b := range branches {
			found := false
			for _, address := range []string{b.Address, b.Name} {
				key := normalize(address)
				if key == "" || !strings.Contains(question, key) {
					continue
				}
				found = true
				if text == key || strings.HasSuffix(key, " "+text) && strings.Contains(text, " ") {
					if id != 0 && id != b.ID {
						return 0, history[i].Text
					}
					id = b.ID
				}
			}
			if found {
				count++
			}
		}
		if count >= 2 {
			return id, history[i].Text
		}
	}
	return 0, ""
}

func lastVisitBranch(ctx context.Context, booking Booking, branches []BookingBranch, phone string, now time.Time) (int64, error) {
	visit, err := latestAttendedVisit(ctx, booking, branches, phone, now, nil)
	return visit.BranchID, err
}

// Only consult branches with a current directory match. Staff IDs are local
// to a branch, so the same display name elsewhere cannot supply a service.
func lastStaffVisit(ctx context.Context, booking Booking, candidates []staffBranchMatch, phone string, now time.Time) (BookingAppointment, error) {
	var branches []BookingBranch
	staff := make(map[int64]map[int64]bool)
	for _, candidate := range candidates {
		id := candidate.branch.ID
		if id <= 0 || candidate.master.ID <= 0 {
			continue
		}
		if staff[id] == nil {
			branches = append(branches, candidate.branch)
			staff[id] = make(map[int64]bool)
		}
		staff[id][candidate.master.ID] = true
	}
	return latestAttendedVisit(ctx, booking, branches, phone, now, staff)
}

func latestAttendedVisit(ctx context.Context, booking Booking, branches []BookingBranch, phone string, now time.Time, staff map[int64]map[int64]bool) (BookingAppointment, error) {
	if phone == "" {
		return BookingAppointment{}, nil
	}
	var latest BookingAppointment
	var ambiguous bool
	for _, b := range branches {
		zone, err := bookingLocation(b, now.Location())
		if err != nil {
			return BookingAppointment{}, err
		}
		today := now.In(zone)
		visits, err := booking.GetVisitHistory(ctx, BookingClientQuery{BranchID: b.ID, Phone: phone, DateFrom: today.AddDate(0, 0, -activeSpecBundle.readLimits.AppointmentHistoryDays).Format(time.DateOnly), DateTo: today.Format(time.DateOnly)})
		if err != nil {
			return BookingAppointment{}, err
		}
		for _, v := range visits {
			if v.BranchID != b.ID || v.Attendance != 1 || !v.StartAt.Before(now) || v.StartAt.IsZero() {
				continue
			}
			if staff != nil && !staff[b.ID][v.MasterID] {
				continue
			}
			if v.StartAt.After(latest.StartAt) {
				latest, ambiguous = v, false
			} else if v.StartAt.Equal(latest.StartAt) && (latest.BranchID != b.ID || staff != nil && (latest.MasterID != v.MasterID || latest.ID != v.ID)) {
				ambiguous = true
			}
		}
	}
	if ambiguous {
		return BookingAppointment{}, nil
	}
	return latest, nil
}

func mergePreferences(s *botState, d botDecision) {
	before := s.bookingPreferences
	if d.ClearTime || d.After != "" || d.Alternative {
		s.After, s.AfterExclusive, s.PreferredTime = d.After, d.AfterExclusive, ""
	}
	if d.Time != "" {
		s.PreferredTime = d.Time
		if d.Time < s.After || (d.Time == s.After && s.AfterExclusive) {
			s.After, s.AfterExclusive = "", false
		}
	}
	if d.ClearWishes || d.Wishes != "" {
		s.Wishes = d.Wishes
	}
	if d.AnyMaster || d.MasterLevel != "" || d.RequestedMaster != "" {
		s.MasterLevel, s.RequestedMaster = d.MasterLevel, d.RequestedMaster
		if d.AnyMaster {
			s.MasterLevel, s.RequestedMaster = "", ""
		}
		s.LevelRequired = s.MasterLevel != "" && d.LevelRequired
		s.MasterPreferred = s.RequestedMaster != "" && d.MasterPreferred
		if s.LevelRequired != before.LevelRequired || s.MasterPreferred != before.MasterPreferred || s.MasterLevel != before.MasterLevel || s.RequestedMaster != before.RequestedMaster || d.AnyMaster {
			s.Master = BookingMaster{}
			s.FlexibleBooking = slices.Clone(s.FlexibleBooking)
			for i := range s.FlexibleBooking {
				s.FlexibleBooking[i].MasterID = 0
			}
			s.clearOffer()
		}
	}
	if d.ClearTime || s.Wishes != before.Wishes {
		s.clearOffer()
	}
}

// Keep prior dates for comparison but discard invalidated references before
// looking up saved branch-specific IDs or rechecking a previous suggestion.
func flexiblePrevious(previous, current botState) botState {
	previous.Service, previous.Master, previous.FlexibleBooking = current.Service, current.Master, current.FlexibleBooking
	if current.OfferID == "" {
		previous.clearOffer()
	}
	return previous
}

func useBookingBranch(query *botDecision, previous botState, branches []BookingBranch) {
	if len(query.BranchIDs) > 0 || previous.Intent != "intent_booking_create" {
		return
	}
	id := previous.Branch.ID
	if len(previous.BranchChoices) == 1 {
		id = previous.BranchChoices[0]
	}
	if id != 0 && slices.ContainsFunc(branches, func(b BookingBranch) bool { return b.ID == id }) {
		query.BranchIDs = []int64{id}
	}
}
