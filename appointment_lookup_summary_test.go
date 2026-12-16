package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestLookupEvidenceForTraceAndJudge(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.FixedZone("test", 3*3600))
	items := []BookingAppointment{
		{BranchID: 2, StartAt: now.Add(-time.Hour)},
		{BranchID: 2, StartAt: now.Add(time.Hour), Attendance: -1},
		{BranchID: 2, ID: 123456789, StartAt: now.Add(390 * time.Minute).UTC(), MasterName: "Елена +79990000000"},
	}
	s := &appointmentLookupSummary{}
	s.Branch(1, nil, now, "", "")
	s.Branch(2, items, now, "2026-12-16", "18:20")
	s.Names(items[2:], []appointmentNameMatch{{Master: "match", Service: "unknown"}})
	s.Result("list", items[2:])
	b := s.Branches[1]
	c := b.Candidates[2]
	if b.Active != 1 || b.Received != 3 || !c.Shown || c.Time != "18:30" || !c.TimeMismatch || c.DateMismatch || c.MasterMatch != "match" || c.ServiceMatch != "unknown" {
		t.Fatal("lookup evidence disagrees with local time or selection")
	}
	for _, debug := range []bool{false, true} {
		turn := botTurn{AppointmentLookup: s, Reply: "Номер +79990000000", Events: []botEvent{{Component: "appointment-lookup"}}}
		trace := &botTrace{turn: &turn, debug: debug}
		trace.data(nil, map[string]int{"Записей": 3})
		trace.appointmentSummary()
		if debug {
			out := turn.Payloads[0].Output
			if !strings.Contains(out, "TimeMismatch") || !strings.Contains(out, "Записей") || strings.Contains(out, "79990000000") || !json.Valid([]byte(out)) {
				t.Fatal("debug evidence incomplete or unmasked")
			}
		} else if len(turn.Payloads) != 0 {
			t.Fatal("unexpected debug payload")
		}
		j := &judgeSession{model: polzaModel{config: botModelConfig{JudgeStages: ",final,"}}}
		j.finish(&turn)
		raw, err := json.Marshal(j.input(turn, j.jobs[0]))
		if err != nil || !strings.Contains(string(raw), "AppointmentLookup") || strings.Contains(string(raw), "79990000000") || strings.Contains(string(raw), "123456789") {
			t.Fatal("missing or unmasked judge evidence", err)
		}
	}
}
