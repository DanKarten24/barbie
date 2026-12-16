package main

import (
	"context"
	"strings"
	"testing"
)

func (scriptedBotModel) compareAppointmentLabels(_ context.Context, in appointmentMatchInput) ([]appointmentNameMatch, botUsage, error) {
	var rows []appointmentNameMatch
	label := func(filter string, available, match bool) string {
		switch {
		case filter == "":
			return "absent"
		case !available:
			return "unknown"
		case match:
			return "match"
		default:
			return "different"
		}
	}
	for _, c := range in.Candidates {
		service := strings.ToLower(strings.Join(c.Services, " "))
		rows = append(rows, appointmentNameMatch{c.Index,
			label(in.ServiceFilter, len(c.Services) > 0, strings.Contains(service, strings.ToLower(in.ServiceFilter))),
			label(in.MasterFilter, c.Master != "", strings.EqualFold(c.Master, in.MasterFilter))})
	}
	return rows, botUsage{}, nil
}

type nameMatchFixture struct {
	scriptedBotModel
	rows []appointmentNameMatch
}

func (m nameMatchFixture) compareAppointmentLabels(_ context.Context, in appointmentMatchInput) ([]appointmentNameMatch, botUsage, error) {
	return m.rows, botUsage{InputTokens: 7}, nil
}

func TestAppointmentMatchCandidateValidation(t *testing.T) {
	items := []BookingAppointment{{MasterName: "Елена"}, {MasterName: "Ольга"}}
	request := botAppointmentRequest{Mode: "current", MasterFilter: "Елена"}
	if !botHistoryFiltersAllowed(botDecision{AppointmentRequest: request}) {
		t.Fatal("current master hint rejected")
	}
	first := appointmentNameMatch{1, "absent", "match"}
	second := appointmentNameMatch{2, "absent", "different"}
	run := func(rows ...appointmentNameMatch) ([]appointmentNameMatch, error) {
		got, usage, err := matchAppointmentNames(context.Background(), nameMatchFixture{rows: rows}, request, items)
		if usage.InputTokens != 7 || len(got) != 2 {
			t.Fatal("missing usage or result")
		}
		return got, err
	}
	if got, err := run(second, first); err != nil || got[0] != first || got[1] != second {
		t.Fatal(got, err)
	}
	for _, rows := range [][]appointmentNameMatch{
		{first}, {first, first}, {second, {3, "absent", "match"}},
		{first, {2, "absent", "yes"}}, {first, {2, "match", "match"}},
	} {
		if got, err := run(rows...); err == nil || got[0].Master != "unknown" || got[1].Master != "unknown" {
			t.Fatal(got, err)
		}
	}
}
