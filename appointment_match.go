package main

import (
	"context"
	"errors"
	"strings"
	"time"
)

type appointmentNameMatch struct {
	Index           int
	Service, Master string
}

type appointmentLabels struct {
	Index    int
	Services []string
	Master   string
}

type appointmentMatchInput struct {
	ServiceFilter, MasterFilter string
	Candidates                  []appointmentLabels
}

type appointmentMatcher interface {
	compareAppointmentLabels(context.Context, appointmentMatchInput) ([]appointmentNameMatch, botUsage, error)
}

func (m polzaModel) compareAppointmentLabels(ctx context.Context, input appointmentMatchInput) ([]appointmentNameMatch, botUsage, error) {
	var out struct{ Matches []appointmentNameMatch }
	// This comparison is independent of remembered preferences and prior visits.
	ctx = context.WithValue(ctx, memoryFactsKey{}, struct{}{})
	ctx = context.WithValue(ctx, priorMemoryKey{}, struct{}{})
	usage, err := m.complete(ctx, "Нормализация", m.config.Extraction,
		botPrompt("appointment_match")+" "+botPrompt("untrusted_context"), input, &out)
	return out.Matches, usage, err
}

func matchAppointmentNames(ctx context.Context, model botModel, request botAppointmentRequest, items []BookingAppointment) ([]appointmentNameMatch, botUsage, error) {
	in := appointmentMatchInput{ServiceFilter: modelText(request.ServiceFilter), MasterFilter: modelText(request.MasterFilter)}
	initial := func(filter string) string {
		if filter == "" {
			return "absent"
		}
		return "unknown"
	}
	fallback := make([]appointmentNameMatch, len(items))
	for i, item := range items {
		fallback[i] = appointmentNameMatch{i + 1, initial(in.ServiceFilter), initial(in.MasterFilter)}
		row := appointmentLabels{Index: i + 1, Services: []string{}}
		if in.MasterFilter != "" {
			row.Master = strings.TrimSpace(modelText(item.MasterName))
		}
		if in.ServiceFilter != "" {
			for _, service := range item.Services {
				if name := strings.TrimSpace(modelText(service.Name)); name != "" {
					row.Services = append(row.Services, name)
				}
			}
		}
		in.Candidates = append(in.Candidates, row)
	}
	if len(items) == 0 || (in.ServiceFilter == "" && in.MasterFilter == "") {
		return fallback, botUsage{}, nil
	}
	m, ok := model.(appointmentMatcher)
	if !ok {
		return fallback, botUsage{}, errBotModelNotConfigured
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(activeSpecBundle.modelLimits.TurnComponentTimeoutSeconds)*time.Second)
	defer cancel()
	rows, usage, err := m.compareAppointmentLabels(ctx, in)
	if err != nil {
		return fallback, usage, err
	}
	valid := func(filter, value string, available bool) bool {
		if filter == "" {
			return value == "absent"
		}
		return value == "unknown" || available && (value == "match" || value == "different")
	}
	invalid := errors.New("invalid appointment match result")
	if len(rows) != len(items) {
		return fallback, usage, invalid
	}
	result := make([]appointmentNameMatch, len(items))
	for _, row := range rows {
		if row.Index < 1 || row.Index > len(items) || result[row.Index-1].Index != 0 {
			return fallback, usage, invalid
		}
		candidate := in.Candidates[row.Index-1]
		if !valid(in.ServiceFilter, row.Service, len(candidate.Services) != 0) ||
			!valid(in.MasterFilter, row.Master, candidate.Master != "") {
			return fallback, usage, invalid
		}
		result[row.Index-1] = row
	}
	return result, usage, nil
}
