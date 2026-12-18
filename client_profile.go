package main

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

type profileFamily struct {
	Request string `yaml:"request"`
	Title string `yaml:"title"`
	Direction string `yaml:"direction"`
	request, title *regexp.Regexp
}

type clientProfilePolicy struct {
	RepeatBooking repeatBookingPolicy `yaml:"repeat_booking"`
	TimeoutSeconds int `yaml:"timeout_seconds"`
	RepeatRequest string `yaml:"repeat_request"`
	ExcludedTitles string `yaml:"excluded_titles"`
	CombinedTitle string `yaml:"combined_title"`
	repeat, excluded, combined *regexp.Regexp
	RefreshHours int `yaml:"refresh_hours"`
	ReconcileDays int `yaml:"reconcile_days"`
	OverlapDays int `yaml:"overlap_days"`
	HalfLifeDays int `yaml:"half_life_days"`
	HighMinVisits int `yaml:"high_min_visits"`
	HighShare int `yaml:"high_share_percent"`
	MediumShare int `yaml:"medium_share_percent"`
	DatedSelection string `yaml:"dated_selection"`
	Split string `yaml:"split"`
	Families []profileFamily `yaml:"families"`
	Directions map[string]string `yaml:"directions"`
	split *regexp.Regexp
	directions map[string]*regexp.Regexp
}

func (p *clientProfilePolicy) compile(source string) error {
	if err := validateSpecSection(source, routerSpecPath, "bot_client_profile", p); err != nil {
		return err
	}
	invalid := func(key string) error { return fmt.Errorf("%s: invalid bot_client_profile.%s", routerSpecPath, key) }
	for _, v := range []struct{ key string; n, min, max int }{
		{"timeout_seconds",p.TimeoutSeconds,1,120},
		{"refresh_hours",p.RefreshHours,1,168},
		{"reconcile_days",p.ReconcileDays,1,365},
		{"overlap_days",p.OverlapDays,1,365},
		{"half_life_days",p.HalfLifeDays,1,3650},
		{"high_min_visits",p.HighMinVisits,1,100},
		{"high_share_percent",p.HighShare,51,100},
		{"medium_share_percent",p.MediumShare,1,p.HighShare-1},
	} {
		if v.n < v.min || v.n > v.max { return invalid(v.key) }
	}
	if p.DatedSelection != "most_visits_then_latest" && p.DatedSelection != "weighted" { return invalid("dated_selection") }
	if p.ReconcileDays*24 < p.RefreshHours { return invalid("reconcile_days") }
	compile := func(raw string) *regexp.Regexp {
		re, err := regexp.Compile(raw)
		if err != nil || re.MatchString("") { return nil }
		return re
	}
	p.split = compile(p.Split)
	if p.split == nil { return invalid("split") }
	p.repeat = compile("^(?:"+p.RepeatRequest+")$")
	if p.repeat == nil { return invalid("repeat_request") }
	if err := p.RepeatBooking.compile(compile); err != nil { return invalid("repeat_booking."+err.Error()) }
	p.excluded = compile(p.ExcludedTitles)
	if p.excluded == nil { return invalid("excluded_titles") }
	p.combined = compile(p.CombinedTitle)
	if p.combined == nil { return invalid("combined_title") }
	if len(p.Directions) == 0 { return invalid("directions") }
	p.directions = map[string]*regexp.Regexp{}
	for k, pattern := range p.Directions {
		p.directions[k] = compile(pattern)
		if k == "" || p.directions[k] == nil { return invalid("directions."+k) }
	}
	if len(p.Families) == 0 { return invalid("families") }
	for i := range p.Families {
		f := &p.Families[i]
		f.request, f.title = compile("^(?:"+f.Request+")$"), compile(f.Title)
		if f.request == nil || f.title == nil || p.directions[f.Direction] == nil {
			return invalid(fmt.Sprintf("families[%d].request/title/direction", i))
		}
	}
	return nil
}

type profileStat struct {
	first time.Time
	Name string
	BranchID, ID int64 `json:",omitempty"`
	Visits int
	LastAt time.Time
	PeriodDays int `json:",omitempty"`
}

type clientProfile struct {
	Visits int
	LastAt time.Time
	Branches, Services, Combinations, Masters, Levels, Days, Hours []profileStat
	visits []profileVisit
}

type profilePrediction struct {
	BranchID int64
	ServiceIDs []int64
	BranchConfidence, ServiceConfidence, Basis string
	Visits, BranchVisits, ServiceVisits int
}

type profileVisit struct {
	branch int64
	start time.Time
	weight float64
	services []BookingService
	masters map[int64]string
}

type profileKey struct {
	branch, id int64
	name string
}

type profileCounts map[profileKey]profileStat

func (m profileCounts) add(k profileKey, at time.Time) {
	s := m[k]
	if s.Visits == 0 {
		s = profileStat{Name:k.name, BranchID:k.branch, ID:k.id}
	} else {
		s.PeriodDays = int(math.Round(at.Sub(s.first).Hours()/24/float64(s.Visits)))
	}
	if s.Visits == 0 { s.first = at }
	s.LastAt = at
	s.Visits++
	m[k] = s
}

func (m profileCounts) stats() []profileStat {
	out := make([]profileStat,0,len(m))
	for _, v := range m { out = append(out,v) }
	slices.SortFunc(out, func(a,b profileStat) int {
		if a.Visits != b.Visits { return b.Visits-a.Visits }
		if !a.LastAt.Equal(b.LastAt) { return b.LastAt.Compare(a.LastAt) }
		if a.BranchID != b.BranchID { return int(a.BranchID-b.BranchID) }
		if a.ID != b.ID { return int(a.ID-b.ID) }
		return strings.Compare(a.Name,b.Name)
	})
	return out
}

func buildClientProfile(visits []BookingAppointment, now time.Time) clientProfile {
	// Multiple records for one visit must not multiply its influence.
	type key struct { branch, visit, record int64 }
	index := map[key]int{}
	var p clientProfile
	for _, a := range visits {
		if a.BranchID <= 0 || a.Attendance != 1 || a.StartAt.IsZero() || !a.StartAt.Before(now) { continue }
		k := key{branch:a.BranchID,visit:a.VisitID}
		if k.visit <= 0 { k.record = a.ID }
		i, exists := index[k]
		if !exists || (k.visit <= 0 && k.record <= 0) {
			i = len(p.visits)
			index[k] = i
			p.visits = append(p.visits, profileVisit{branch:a.BranchID, start:a.StartAt, masters:map[int64]string{}})
		}
		v := &p.visits[i]
		if a.StartAt.Before(v.start) { v.start = a.StartAt }
		if a.MasterID > 0 { v.masters[a.MasterID] = a.MasterName }
		for _, s := range a.Services {
			if s.ID > 0 && serviceKey(s.Name) != "" && !slices.ContainsFunc(v.services,func(b BookingService) bool { return b.ID == s.ID }) {
				v.services = append(v.services,s)
			}
		}
	}
	slices.SortFunc(p.visits,func(a,b profileVisit) int { return a.start.Compare(b.start) })
	branches, services, combos, masters := profileCounts{}, profileCounts{}, profileCounts{}, profileCounts{}
	levels, days, hours := profileCounts{}, profileCounts{}, profileCounts{}
	for i := range p.visits {
		v := &p.visits[i]
		at := v.start
		v.weight = math.Exp2(-now.Sub(at).Hours()/(24*float64(activeSpecBundle.profile.HalfLifeDays)))
		p.LastAt = at
		branches.add(profileKey{branch:v.branch},at)
		days.add(profileKey{name:at.Weekday().String()},at)
		hours.add(profileKey{name:at.Format("15:00")},at)
		seen := map[string]bool{}
		for id, name := range v.masters {
			masters.add(profileKey{v.branch,id,name},at)
			if _, level := staffTitle(name); level != "" { seen[level] = true }
		}
		var names []string
		for _, s := range v.services {
			services.add(profileKey{v.branch,s.ID,s.Name},at)
			names = append(names, s.Name)
			if _, level, ok := serviceTier(s,nil); ok && level != "" { seen[level] = true }
		}
		for level := range seen { levels.add(profileKey{name:level},at) }
		if len(names)>1 {
			slices.Sort(names)
			combos.add(profileKey{branch:v.branch,name:strings.Join(names," + ")},at)
		}
	}
	p.Visits = len(p.visits)
	p.Branches, p.Services, p.Combinations, p.Masters = branches.stats(), services.stats(), combos.stats(), masters.stats()
	p.Levels, p.Days, p.Hours = levels.stats(), days.stats(), hours.stats()
	return p
}

type profileDemand struct {
	exact string
	family *profileFamily
}

func (p clientProfilePolicy) demands(request string) []profileDemand {
	var out []profileDemand
	for _, part := range p.split.Split(serviceKey(request),-1) {
		d := profileDemand{exact:serviceKey(part)}
		if d.exact == "" { return nil }
		for i := range p.Families {
			f := &p.Families[i]
			if f.request.MatchString(d.exact) {
				if d.family != nil { return nil }
				d.family = f
			}
		}
		out = append(out,d)
	}
	return out
}

func (p clientProfilePolicy) matches(d profileDemand, s BookingService) bool {
	name := serviceKey(s.Name)
	if d.exact == name { return true }
	if d.family == nil || !d.family.title.MatchString(name) { return false }
	if p.excluded.MatchString(name+" "+serviceKey(s.Category)) || p.combined.MatchString(name) { return false }
	// A second independent procedure must not be added to a single request.
	hit := d.family.title.FindStringIndex(name)
	for _, other := range p.Families {
		if extra := other.title.FindStringIndex(name); extra != nil && (extra[0] >= hit[1] || extra[1] <= hit[0]) { return false }
	}
	// Avoid overlaps such as brow colouring and hair colouring.
	for dir, re := range p.directions {
		if dir != d.family.Direction && re.MatchString(serviceKey(s.Category)+" "+name) { return false }
	}
	return true
}

func (p clientProfilePolicy) eligible(menu []BookingService, demands []profileDemand, level string) bool {
	for _, d := range demands {
		if !slices.ContainsFunc(menu,func(s BookingService) bool {
			return s.ID>0 && p.matches(d,s) && !wrongServiceTier(s,level,menu)
		}) { return false }
	}
	return true
}

// Match every requested component within a single visit. Never recycle
// historical prices or translate a branch-local ID to a different procedure.
func (p clientProfilePolicy) matchVisit(v profileVisit, demands []profileDemand, menu []BookingService, level string) ([]int64,bool,bool) {
	var ids []int64
	related, exact, safe := false, true, true
	for _, d := range demands {
		var hits int
		for _, old := range v.services {
			service := old
			active := false
			for _, s := range menu {
				if old.ID == s.ID && serviceKey(old.Name) == serviceKey(s.Name) {
					service, active = s,true
					break
				}
			}
			if d.family != nil && p.directions[d.family.Direction].MatchString(serviceKey(service.Name+" "+service.Category)) {
				related = true
			}
			if !p.matches(d,service) { continue }
			hits++
			if !active || wrongServiceTier(service,level,menu) { safe = false }
			if !slices.Contains(ids,service.ID) { ids = append(ids,service.ID) }
		}
		if hits == 0 { exact = false }
		if hits != 1 { safe = false }
	}
	if !safe || !exact { ids = nil }
	return ids,exact,related
}

type profileScore struct {
	last time.Time
	branch int64
	ids []int64
	count int
	weight float64
}

type profileVotes struct {
	total float64
	votes map[string]*profileScore
}

func (v *profileVotes) add(key string, visit profileVisit, ids []int64) {
	v.total += visit.weight
	if key == "" { return }
	if v.votes == nil { v.votes = map[string]*profileScore{} }
	if v.votes[key] == nil { v.votes[key] = &profileScore{branch:visit.branch,ids:ids} }
	v.votes[key].count++
	if visit.start.After(v.votes[key].last) { v.votes[key].last = visit.start }
	v.votes[key].weight += visit.weight
}

func (v profileVotes) best() (profileScore, string) {
	var best profileScore
	tie := false
	for _, s := range v.votes {
		if s.weight > best.weight { best,tie = *s,false } else if s.weight == best.weight { tie = true }
	}
	cfg := activeSpecBundle.profile
	if tie || v.total == 0 || best.weight*100 < v.total*float64(cfg.MediumShare) {
		return profileScore{}, "low"
	}
	if best.count >= cfg.HighMinVisits && best.weight*100 >= v.total*float64(cfg.HighShare) {
		return best,"high"
	}
	return best,"medium"
}

func (v profileVotes) mostVisits() (profileScore, string) {
	var best profileScore
	var bestKey string
	for key, s := range v.votes {
		if s.count > best.count || s.count == best.count &&
			(s.last.After(best.last) || s.last.Equal(best.last) && key < bestKey) {
			best, bestKey = *s, key
		}
	}
	if best.count == 0 {
		return profileScore{}, "low"
	}
	return best, "high"
}

func (p clientProfile) predict(request string, menus map[int64][]BookingService, level string) profilePrediction {
	return p.rank(request, menus, level, false)
}

func (p clientProfile) rank(request string, menus map[int64][]BookingService, level string, dated bool) profilePrediction {
	cfg := activeSpecBundle.profile
	result := profilePrediction{Visits:p.Visits,BranchConfidence:"low",ServiceConfidence:"low",Basis:"overall"}
	repeat := cfg.repeat.MatchString(serviceKey(request))
	demands := cfg.demands(request)
	if repeat { demands = nil }
	available := map[int64]bool{}
	for branch, menu := range menus {
		available[branch] = branch > 0 && len(menu)>0 && cfg.eligible(menu,demands,level)
	}
	var overall, direction, service profileVotes
	byBranch := map[int64]*profileVotes{}
	for _, v := range p.visits {
		if !available[v.branch] { continue }
		key := fmt.Sprint(v.branch)
		overall.add(key,v,nil)
		if len(demands)==0 && !repeat { continue }
		ids, exact, related := cfg.matchVisit(v,demands,menus[v.branch],level)
		if repeat {
			// Compare complete sets, independent of order in separate CRM rows.
			for _, old := range v.services {
				if !slices.ContainsFunc(menus[v.branch], func(s BookingService) bool {
					return s.ID == old.ID && serviceKey(s.Name)==serviceKey(old.Name) && !wrongServiceTier(s,level,menus[v.branch])
				}) {
					ids = nil
					break
				}
				ids = append(ids, old.ID)
			}
			slices.Sort(ids)
		}
		if related { direction.add(key,v,nil) }
		if !exact { continue }
		service.add(key,v,nil)
		if byBranch[v.branch]==nil { byBranch[v.branch]=&profileVotes{} }
		var combo string
		if len(ids)>0 { combo = fmt.Sprint(ids) }
		byBranch[v.branch].add(combo,v,ids)
	}
	votes := overall
	if service.total > 0 {
		votes,result.Basis = service,"service"
	} else if direction.total > 0 {
		votes,result.Basis = direction,"direction"
	}
	choose := profileVotes.best
	if dated && cfg.DatedSelection == "most_visits_then_latest" && result.Basis == "service" {
		choose = profileVotes.mostVisits
	}
	b, confidence := choose(votes)
	result.BranchID, result.BranchVisits, result.BranchConfidence = b.branch,b.count,confidence
	if choices := byBranch[b.branch]; choices != nil {
		s, confidence := choose(*choices)
		result.ServiceIDs, result.ServiceVisits, result.ServiceConfidence = s.ids,s.count,confidence
	}
	return result
}
