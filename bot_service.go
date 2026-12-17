package main

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const servicePolicyPath = "specs/modules/shared/service-normalization.yaml"

type baseServiceRule struct {
	catalogFamily *catalogFamily
	BroadPhrases     []string `yaml:"broad_phrases"`
	BroadNames       []string `yaml:"broad_names"`
	ProposalQuestion string   `yaml:"proposal_question"`
	Canonical   string            `yaml:"canonical"`
	OfferNearest bool             `yaml:"offer_nearest"`
	ID          string            `yaml:"id"`
	Phrases     []string          `yaml:"phrases"`
	CatalogName string            `yaml:"catalog_name"`
	RankedNames []string          `yaml:"ranked_names"`
	ByLevel     map[string]string `yaml:"by_level"`
	ByGender    map[string]string `yaml:"by_gender"`
	Question    string            `yaml:"question"`
}

type popularityPolicy struct {
	Enabled bool `yaml:"enabled"`
	Days int `yaml:"days"`
	Hour *int `yaml:"hour_local"`
	Scope string `yaml:"scope"`
	ExcludeTitleFragments []string `yaml:"exclude_title_fragments"`
}

type baseServicePolicy struct {
	Families []catalogFamily `yaml:"catalog_families"`
	ProposalLabels map[string]string `yaml:"proposal_labels"`
	Availability struct {
		CheckBeforeBranch *bool `yaml:"check_before_branch_question"`
	} `yaml:"availability"`
	Popularity popularityPolicy `yaml:"popularity"`
	Rules  []baseServiceRule `yaml:"rules"`
	lookup map[string]int
}

type catalogFamily struct {
	Request string `yaml:"request"`
	Title string `yaml:"title"`
	Exclude string `yaml:"exclude"`
	request, title, exclude *regexp.Regexp
	popularity popularityPolicy
}

func (p baseServicePolicy) family(wording string) *catalogFamily {
	key := serviceKey(wording)
	for i := range p.Families {
		if p.Families[i].request.MatchString(key) {
			return &p.Families[i]
		}
	}
	return nil
}

func (f *catalogFamily) matches(name string) bool {
	return f != nil && f.title.MatchString(name) && !f.exclude.MatchString(name) && !f.popularity.excluded(name)
}

// Only complete, unqualified requests can expand the candidate set.
// The caller supplies the branch catalogue filtered by the requested master.
func (p baseServicePolicy) broadIDs(in botModelInput) ([]int64, bool) {
	if in.State.Service.ID != 0 || in.State.Intent != "intent_booking_create" {
		return nil, false
	}
	f := p.family(in.State.RequestedService)
	if f == nil {
		return nil, false
	}
	names := map[string]bool{}
	if i, ok := p.lookup[serviceKey(in.State.RequestedService)]; ok {
		r := p.Rules[i]
		for _, name := range r.RankedNames {
			names[serviceKey(name)] = true
		}
		if r.broad(in.State.RequestedService) {
			for _, name := range r.BroadNames {
				names[serviceKey(name)] = true
			}
		}
	}
	var ids []int64
	for _, s := range in.Services {
		key := serviceKey(s.Name)
		if s.ID > 0 && (names[key] || f.matches(key)) && !wrongServiceTier(s, in.State.MasterLevel, in.Services) && !slices.Contains(ids, s.ID) {
			ids = append(ids, s.ID)
		}
	}
	return ids, true
}

func bookingBranchAddress(branch BookingBranch) string {
	address := shortBranchName(branch.Name)
	if branch.Address != "" && !strings.ContainsAny(address, "0123456789") {
		return strings.TrimSpace(branch.Address)
	}
	return address
}

func serviceKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func (p *baseServicePolicy) compile(source string, levels map[string]string) error {
	if err := validateSpecSection(source, servicePolicyPath, "runtime_contract.bot_base_services", p); err != nil {
		return err
	}
	if p.Availability.CheckBeforeBranch == nil {
		return fmt.Errorf("%s: missing bot_base_services.availability.check_before_branch_question", servicePolicyPath)
	}
	if len(p.ProposalLabels) == 0 {
		return fmt.Errorf("%s: missing bot_base_services.proposal_labels", servicePolicyPath)
	}
	for name, label := range p.ProposalLabels {
		if serviceKey(name) == "" || serviceKey(label) == "" || strings.ContainsAny(label, "?{}\r\n") || botDraftClock.MatchString(label) {
			return fmt.Errorf("%s: invalid proposal_labels entry", servicePolicyPath)
		}
	}
	if hour := p.Popularity.Hour; hour == nil || *hour < 0 || *hour > 23 {
		return fmt.Errorf("%s: invalid bot_base_services.popularity.hour_local", servicePolicyPath)
	}
	if p.Popularity.Scope != "organization" && p.Popularity.Scope != "branch" {
		return fmt.Errorf("%s: invalid bot_base_services.popularity.scope", servicePolicyPath)
	}
	if len(p.Popularity.ExcludeTitleFragments) == 0 || slices.ContainsFunc(p.Popularity.ExcludeTitleFragments, func(s string) bool { return strings.TrimSpace(s) == "" }) {
		return fmt.Errorf("%s: invalid bot_base_services.popularity.exclude_title_fragments", servicePolicyPath)
	}
	if v := p.Popularity; v.Enabled && (v.Days < 1 || v.Days > 365) {
		return fmt.Errorf("%s: invalid popularity policy", servicePolicyPath)
	}
	if len(p.Families) == 0 {
		return fmt.Errorf("%s: missing bot_base_services.catalog_families", servicePolicyPath)
	}
	for i := range p.Families {
		f := &p.Families[i]
		f.popularity = p.Popularity
		for _, pattern := range []struct {
			key, value string
			target **regexp.Regexp
		}{
			{"request", "^(?:"+f.Request+")$", &f.request},
			{"title", f.Title, &f.title},
			{"exclude", f.Exclude, &f.exclude},
		} {
			re, err := regexp.Compile(pattern.value)
			if err != nil || re.MatchString("") {
				return fmt.Errorf("%s: invalid bot_base_services.catalog_families[%d].%s", servicePolicyPath, i, pattern.key)
			}
			*pattern.target = re
		}
	}
	if p.Rules == nil {
		return fmt.Errorf("%s: bot_base_services.rules must be a list", servicePolicyPath)
	}
	p.lookup = make(map[string]int)
	ids := map[string]bool{}
	for i, r := range p.Rules {
		if !decisionIDPattern.MatchString(r.ID) || ids[r.ID] || len(r.Phrases) == 0 || serviceKey(r.CatalogName) == "" || strings.TrimSpace(r.Question) == "" || utf8.RuneCountInString(r.Question) > 500 || botDraftClock.MatchString(r.Question) {
			return fmt.Errorf("%s: invalid bot_base_services.rules[%d]", servicePolicyPath, i)
		}
		if r.Canonical != "" && !slices.Contains(r.Phrases, r.Canonical) {
			return fmt.Errorf("%s: canonical name must be a phrase of %s", servicePolicyPath, r.ID)
		}
		ids[r.ID] = true
		if len(r.BroadNames) != 0 || len(r.BroadPhrases) != 0 {
			if len(r.BroadNames) < 2 || len(r.BroadPhrases) == 0 || len(r.RankedNames) != 0 ||
				slices.ContainsFunc(r.BroadPhrases, func(v string) bool { return !slices.Contains(r.Phrases, v) }) {
				return fmt.Errorf("%s: invalid broad_phrases or broad_names for %s", servicePolicyPath, r.ID)
			}
			seen := map[string]bool{}
			for _, name := range r.BroadNames {
				k := serviceKey(name)
				if k == "" || seen[k] || p.Popularity.excluded(name) {
					return fmt.Errorf("%s: invalid broad_names for %s", servicePolicyPath, r.ID)
				}
				seen[k] = true
			}
		}
		if len(r.BroadNames)+len(r.RankedNames) > 0 && (strings.Count(r.ProposalQuestion, "?") != 1 ||
			!strings.HasSuffix(r.ProposalQuestion, "?") || botDraftClock.MatchString(r.ProposalQuestion)) {
			return fmt.Errorf("%s: invalid proposal_question for %s", servicePolicyPath, r.ID)
		}
		if r.RankedNames != nil {
			if len(r.RankedNames) < 2 || len(r.ByLevel) != 0 || len(r.ByGender) != 0 {
				return fmt.Errorf("%s: invalid bot_base_services.rules[%d].ranked_names", servicePolicyPath, i)
			}
			seen := map[string]bool{serviceKey(r.CatalogName): true}
			for _, name := range r.RankedNames {
				key := serviceKey(name)
				if key == "" || seen[key] || p.Popularity.excluded(name) {
					return fmt.Errorf("%s: invalid bot_base_services.rules[%d].ranked_names", servicePolicyPath, i)
				}
				seen[key] = true
			}
		}
		titles := make(map[string]bool)
		for level, name := range r.ByLevel {
			if levels[level] == "" || serviceKey(name) == "" || titles[serviceKey(name)] {
				return fmt.Errorf("%s: invalid level mapping for %s", servicePolicyPath, r.ID)
			}
			titles[serviceKey(name)] = true
		}
		for _, phrase := range r.Phrases {
			key := serviceKey(phrase)
			if _, exists := p.lookup[key]; exists || key == "" {
				return fmt.Errorf("%s: empty or duplicate service phrase in %s", servicePolicyPath, r.ID)
			}
			p.lookup[key] = i
		}
	}
	for _, r := range p.Rules {
		for gender, phrase := range r.ByGender {
			i, ok := p.lookup[serviceKey(phrase)]
			if !ok || len(p.Rules[i].ByGender) != 0 || (gender != "default" && gender != "женский" && gender != "мужской") {
				return fmt.Errorf("%s: invalid gender mapping for %s", servicePolicyPath, r.ID)
			}
		}
	}
	return nil
}

func (p baseServicePolicy) normalize(wording string) (string, bool) {
	i, ok := p.lookup[serviceKey(wording)]
	if !ok {
		return wording, false
	}
	r := p.Rules[i]
	if r.Canonical != "" {
		wording = r.Canonical
	}
	return wording, r.OfferNearest
}

// Compare the unfiltered catalog. Duplicate titles are present but ambiguous.
func (r baseServiceRule) offered(menu []BookingService, wording string) bool {
	if r.broad(wording) && len(r.BroadNames) > 0 {
		r.RankedNames = r.BroadNames
	}
	for _, s := range menu {
		name := serviceKey(s.Name)
		if r.catalogFamily.matches(name) || name == serviceKey(r.CatalogName) || name == serviceKey(wording) ||
			slices.ContainsFunc(r.RankedNames, func(title string) bool { return serviceKey(title) == name }) {
			return true
		}
		if r.levelFor(name) != "" {
			return true
		}
	}
	return false
}

func (p baseServicePolicy) availabilityRule(ctx context.Context, state botState) (baseServiceRule, bool) {
	if state.Intent != "intent_booking_create" || state.RequestedMaster != "" || state.MasterLevel != "" ||
		state.Service.ID != 0 || len(state.Alternatives) != 0 || len(state.Participants) != 0 {
		return baseServiceRule{}, false
	}
	i, ok := p.lookup[serviceKey(state.RequestedService)]
	if !ok {
		return baseServiceRule{}, false
	}
	i, ok = p.lookup[serviceKey(p.recipientService(ctx, i, state))]
	if !ok || len(p.Rules[i].ByGender) != 0 {
		return baseServiceRule{}, false
	}
	rule := p.Rules[i]
	rule.catalogFamily = p.family(state.RequestedService)
	return rule, true
}

func (r baseServiceRule) levelFor(name string) string {
	key := serviceKey(name)
	for level, primary := range r.ByLevel {
		if key != "" && key == serviceKey(primary) {
			return level
		}
	}
	return ""
}

func (r baseServiceRule) target(level string) string {
	if level == "" {
		return r.CatalogName
	}
	return r.ByLevel[level]
}

// Leave an exact catalog title to the normal service matcher when it
// differs from the default. Check before filtering by named master too.
func (p baseServicePolicy) baseRuleIndex(in botModelInput) (int, bool) {
	key := serviceKey(in.State.RequestedService)
	i, ok := p.lookup[key]
	if !ok || in.State.Service.ID != 0 {
		return 0, false
	}
	rule := p.Rules[i]
	if len(rule.RankedNames) != 0 && (in.State.Intent != "intent_booking_create" || in.State.MasterLevel != "") {
		return 0, false
	}
	if key != serviceKey(rule.CatalogName) && slices.ContainsFunc(in.Services, func(s BookingService) bool {
		return serviceKey(s.Name) == key
	}) {
		return 0, false
	}
	return i, true
}

// Match only complete, explicit aliases. Never select by substring, price,
// catalog order or a provider ID from another branch.
func (p baseServicePolicy) resolve(in botModelInput) (baseServiceRule, int64, bool) {
	i, ok := p.baseRuleIndex(in)
	if !ok {
		return baseServiceRule{}, 0, false
	}
	rule := p.Rules[i]
	rule.catalogFamily = p.family(in.State.RequestedService)
	if in.State.Intent == "intent_booking_create" && in.State.MasterLevel == "" && rule.broad(in.State.RequestedService) && len(rule.BroadNames) > 0 {
		rule.RankedNames, rule.ByLevel = rule.BroadNames, nil
		return rule, 0, true
	}
	if len(rule.ByGender) > 0 {
		return rule, 0, true
	}
	name := rule.target(in.State.MasterLevel)
	var id int64
	for _, s := range in.Services {
		if name == "" || serviceKey(s.Name) != serviceKey(name) {
			continue
		}
		if id != 0 || s.ID <= 0 {
			return rule, 0, true
		}
		id = s.ID
	}
	return rule, id, true
}

// fallbackIDs uses only configured variants from the current branch's
// master-filtered catalog. An ambiguous base name is not a missing base.
func (r baseServiceRule) fallbackIDs(in botModelInput) []int64 {
	if in.State.Service.ID != 0 || in.State.MasterLevel != "" || len(r.ByGender) > 0 || len(r.ByLevel)+len(r.RankedNames) == 0 {
		return nil
	}
	base := serviceKey(r.CatalogName)
	variants := make(map[string]bool, len(r.ByLevel)+len(r.RankedNames))
	for _, name := range r.RankedNames {
		variants[serviceKey(name)] = false
	}
	for _, name := range r.ByLevel {
		variants[serviceKey(name)] = false
	}
	var ids []int64
	for _, s := range in.Services {
		name := serviceKey(s.Name)
		if name == base && len(r.BroadNames) == 0 {
			return nil
		}
		seen, allowed := variants[name]
		if !allowed {
			continue
		}
		if seen || s.ID <= 0 || slices.Contains(ids, s.ID) {
			return nil
		}
		variants[name] = true
		ids = append(ids, s.ID)
	}
	return ids
}

func (p baseServicePolicy) recipientService(ctx context.Context, i int, state botState) string {
	if variants := p.Rules[i].ByGender; len(variants) > 0 {
		facts, _ := ctx.Value(memoryFactsKey{}).(conversationFacts)
		phrase := variants[facts["GenderHint"].Value]
		if facts["OtherRecipient"].Value != "" || len(state.Participants) > 0 {
			phrase = ""
		}
		if phrase == "" {
			phrase = variants["default"]
		}
		return phrase
	}
	return state.RequestedService
}

// Only use a different tier when the named master offers exactly one
// matching variant. Keep the client's explicit level intact.
func (p baseServicePolicy) forMaster(ctx context.Context, catalog BookingCatalog, in botModelInput) (botModelInput, error) {
	i, ok := p.baseRuleIndex(in)
	if !ok {
		return in, nil
	}
	phrase := p.recipientService(ctx, i, in.State)
	if phrase == "" {
		return in, nil
	}
	in.State.RequestedService = phrase
	if in.State.RequestedMaster == "" || in.State.MasterPreferred {
		return in, nil
	}
	in, err := filterMasterMenu(ctx, catalog, in)
	if err != nil {
		return in, err
	}
	rule, id, _ := p.resolve(in)
	if id != 0 || in.State.MasterLevel != "" || p.family(in.State.RequestedService) != nil {
		return in, nil
	}
	var level string
	for _, s := range in.Services {
		if serviceKey(s.Name) == serviceKey(rule.CatalogName) {
			return in, nil
		}
		if key := rule.levelFor(s.Name); key != "" {
			if level != "" {
				return in, nil
			}
			level = key
		}
	}
	in.State.MasterLevel = level
	return in, nil
}

func filterMasterMenu(ctx context.Context, catalog BookingCatalog, in botModelInput) (botModelInput, error) {
	if in.State.RequestedMaster == "" {
		return in, nil
	}
	match, err := findStaffBranch(ctx, catalog, []BookingBranch{in.State.Branch}, in.State.RequestedMaster, in.State.RequestedService)
	if err != nil || match.master.ID == 0 {
		// Never rank the full branch catalog for an unresolved master.
		in.Services = nil
		return in, err
	}
	ids := match.master.ServiceIDs
	prices := map[int64]BookingService{}
	if directory, ok := catalog.(interface {
		services(context.Context, int64, int64) ([]BookingService, error)
	}); ok {
		services, err := directory.services(ctx, match.branch.CompanyID, match.master.ID)
		if err != nil {
			return in, err
		}
		ids = nil
		for _, s := range services {
			prices[s.ID] = s
			ids = append(ids, s.ID)
		}
	}
	var available []BookingService
	for _, s := range in.Services {
		if slices.Contains(ids, s.ID) {
			if item, ok := prices[s.ID]; ok && (item.PriceMin != nil || item.PriceMax != nil) {
				s.PriceMin, s.PriceMax = item.PriceMin, item.PriceMax
			}
			available = append(available, s)
		}
	}
	in.Services = available
	return in, nil
}

// The service matcher has no calendar or master selection responsibilities.
func botServicePayload(ctx context.Context, in botModelInput) any {
	history, _ := ctx.Value(dialogPreviewContextKey{}).([]dialogPreviewLine)
	services := make([]modelEntity, 0, len(in.Services))
	for _, s := range in.Services {
		entity := modelEntity{ID: s.ID, Name: s.Name}
		if in.State.Intent == "intent_consultation" {
			entity.Category = s.Category
		}
		services = append(services, entity)
	}
	return struct {
		Message          string
		History          []dialogPreviewLine
		Intent           string
		BranchID         int64
		RequestedService string
		MasterLevel      string
		ServiceID        int64
		ProposedServices []serviceProposal `json:",omitempty"`
		Services         []modelEntity
	}{in.Message, history, in.State.Intent, in.State.Branch.ID, in.State.RequestedService, in.State.MasterLevel, in.State.Service.ID, in.State.ProposedServices, services}
}


// Matching runs once over distinct names. IDs here are local to the
// consultation and never reach YCLIENTS as service or booking identifiers.
type consultationCatalog struct {
	branches []BookingBranch
	options  []BookingService
	byName   map[string]int64
	rows     map[int64][]consultationRow
}

type consultationRow struct {
	branch  BookingBranch
	service BookingService
}

func (c *consultationCatalog) add(branch BookingBranch, services []BookingService) {
	if c.rows == nil {
		c.rows = make(map[int64][]consultationRow)
		c.byName = make(map[string]int64)
	}
	c.branches = append(c.branches, branch)
	for _, s := range services {
		if s.ID <= 0 || strings.TrimSpace(s.Name) == "" {
			continue
		}
		key := serviceKey(s.Name)
		id := c.byName[key]
		if id == 0 {
			id = s.ID
			if _, used := c.rows[id]; used {
				id = int64(len(c.options) + 1)
				for len(c.rows[id]) > 0 {
					id++
				}
			}
			c.byName[key] = id
			c.options = append(c.options, BookingService{ID: id, Name: s.Name, Category: s.Category})
		}
		c.rows[id] = append(c.rows[id], consultationRow{branch, s})
	}
}

func (c consultationCatalog) lines(ids []int64, info botConsultation) (lines []string, missingPrice, missingDuration bool) {
	for _, id := range ids {
		rows := c.rows[id]
		if len(rows) == 0 {
			continue
		}
		var variants []string
		locations := map[string][]int64{}
		for _, row := range rows {
			s := row.service
			var parts []string
			if info.PriceRequested {
				if s.PriceMin == nil || s.PriceMax == nil {
					missingPrice = true
					continue
				}
				parts = append(parts, catalogPriceText(s))
			}
			if info.DurationRequested {
				if s.DurationSeconds <= 0 {
					missingDuration = true
					continue
				}
				parts = append(parts, renderBotPrompt("duration_minutes", "{minutes}", fmt.Sprint((s.DurationSeconds+59)/60)))
			}
			value := strings.Join(parts, " — ")
			if _, ok := locations[value]; !ok {
				variants = append(variants, value)
			}
			if !slices.Contains(locations[value], row.branch.ID) {
				locations[value] = append(locations[value], row.branch.ID)
			}
		}
		name := rows[0].service.Name
		for _, value := range variants {
			var labels []string
			if len(c.branches) == 1 || len(locations[value]) != len(c.branches) || len(variants) > 1 {
				for _, b := range c.branches {
					if slices.Contains(locations[value], b.ID) {
						labels = append(labels, shortBranchName(b.Name))
					}
				}
			}
			line := renderBotPrompt("service_details", "{service}", name, "{details}", value)
			if len(labels) > 0 {
				line = renderBotPrompt("branch_details", "{branches}", strings.Join(labels, ", "), "{details}", line)
			}
			lines = append(lines, line)
		}
	}
	return
}
