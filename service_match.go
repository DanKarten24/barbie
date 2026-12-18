package main

import (
	"errors"
	"regexp"
	"slices"
)

// Only exact and multiple can supply IDs to pricing or booking.
type serviceMatch struct {
	MatchStatus       string
	ServiceID         int64
	CandidateIDs      []int64
	RelatedServiceIDs []int64
	MissingParameters []string
	MismatchReason    string
}

type serviceResolution struct {
	Action, RequestedService, MismatchReason string
	MissingParameters, RelatedServices       []string
	Branch                                   string
}

var serviceReasonCode = regexp.MustCompile("^[a-z][a-z0-9_]*$")

func (m serviceMatch) validate(in botModelInput) error {
	invalid := errors.New("invalid_service_match")
	exact, multiple := m.MatchStatus == "exact", m.MatchStatus == "multiple"
	partial, clarify := m.MatchStatus == "partial", m.MatchStatus == "needs_clarification"
	if !slices.Contains(decisionCapabilities["service_match"].facts, m.MatchStatus) ||
		(exact && m.ServiceID <= 0) || (!exact && m.ServiceID != 0) ||
		(multiple && len(m.CandidateIDs) < 2) || (!multiple && len(m.CandidateIDs) != 0) ||
		partial != (len(m.RelatedServiceIDs) > 0) || clarify != (len(m.MissingParameters) > 0) {
		return invalid
	}
	if partial || m.MatchStatus == "not_found" {
		if !serviceReasonCode.MatchString(m.MismatchReason) {
			return invalid
		}
	} else if m.MismatchReason != "" {
		return invalid
	}
	for i, key := range m.MissingParameters {
		if !serviceReasonCode.MatchString(key) || slices.Contains(m.MissingParameters[:i], key) {
			return invalid
		}
	}
	for i, id := range m.RelatedServiceIDs {
		if id <= 0 || slices.Contains(m.RelatedServiceIDs[:i], id) ||
			!slices.ContainsFunc(in.Services, func(s BookingService) bool { return s.ID == id && s.Name != "" }) {
			return invalid
		}
	}
	return nil
}

func (m serviceMatch) resolution(in botModelInput, action string) *serviceResolution {
	r := &serviceResolution{Action: action, RequestedService: in.State.RequestedService,
		Branch: in.State.Branch.Name, MismatchReason: m.MismatchReason, MissingParameters: m.MissingParameters}
	for _, id := range m.RelatedServiceIDs {
		for _, s := range in.Services {
			if s.ID == id {
				r.RelatedServices = append(r.RelatedServices, s.Name)
				break
			}
		}
	}
	return r
}
