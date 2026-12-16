package main

import "time"

// Keep provider identifiers private. Ordinals are local to a single turn.
type appointmentLookupSummary struct {
	Branches   []appointmentLookupBranch
	Incomplete bool
	Decision   string
}

type appointmentLookupBranch struct {
	BranchID   int64
	Received   int
	Active     int
	Candidates []appointmentLookupCandidate
}

type appointmentLookupCandidate struct {
	id           int64
	start        time.Time
	Ordinal      int
	Excluded     string   `json:",omitempty"`
	Date         string   `json:",omitempty"`
	Time         string   `json:",omitempty"`
	DateMismatch bool     `json:",omitempty"`
	TimeMismatch bool     `json:",omitempty"`
	Master       string   `json:",omitempty"`
	Services     []string `json:",omitempty"`
	MasterMatch  string   `json:",omitempty"`
	ServiceMatch string   `json:",omitempty"`
	Shown        bool
}

func (s *appointmentLookupSummary) Branch(branch int64, items []BookingAppointment, now time.Time, date, clock string) {
	b := appointmentLookupBranch{BranchID: branch, Received: len(items)}
	offset := 0
	for _, prior := range s.Branches {
		offset += prior.Received
	}
	for i, item := range items {
		c := appointmentLookupCandidate{Ordinal: offset + i + 1}
		switch {
		case item.BranchID != branch:
			c.Excluded = "wrong_branch"
		case item.StartAt.IsZero():
			c.Excluded = "missing_time"
		case item.Attendance < 0:
			c.Excluded = "negative_attendance"
		case !item.StartAt.After(now):
			c.Excluded = "not_future"
		default:
			b.Active++
			c.id, c.start = item.ID, item.StartAt
			local := item.StartAt.In(now.Location())
			c.Date, c.Time = local.Format(time.DateOnly), local.Format("15:04")
			c.DateMismatch = date != "" && date != c.Date
			c.TimeMismatch = clock != "" && clock != c.Time
			c.Master = modelText(item.MasterName)
			for _, service := range item.Services {
				c.Services = append(c.Services, modelText(service.Name))
			}
		}
		b.Candidates = append(b.Candidates, c)
	}
	s.Branches = append(s.Branches, b)
}

func (s *appointmentLookupSummary) find(item BookingAppointment) *appointmentLookupCandidate {
	for _, b := range s.Branches {
		if b.BranchID != item.BranchID {
			continue
		}
		for i := range b.Candidates {
			c := &b.Candidates[i]
			if c.Excluded == "" && item.ID == c.id && item.StartAt.Equal(c.start) {
				return c
			}
		}
	}
	return nil
}

func (s *appointmentLookupSummary) Names(items []BookingAppointment, names []appointmentNameMatch) {
	for i, item := range items {
		if c := s.find(item); c != nil && i < len(names) {
			c.MasterMatch, c.ServiceMatch = names[i].Master, names[i].Service
		}
	}
}

func (s *appointmentLookupSummary) Result(decision string, shown []BookingAppointment) {
	s.Decision = decision
	for _, item := range shown {
		if c := s.find(item); c != nil {
			c.Shown = true
		}
	}
}
