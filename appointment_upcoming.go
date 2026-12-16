package main

import (
	"context"
	"slices"
	"strings"
	"time"
)

type upcomingReader interface {
	GetAllUpcomingAppointments(context.Context, BookingClientQuery) ([]BookingAppointment, error)
}

func maskedAppointmentPhone(phone string) string {
	digits := strings.TrimPrefix(phone, "+")
	if len(digits) != 11 || digits[0] != '7' || strings.Trim(digits, "0123456789") != "" {
		return ""
	}
	return renderBotPrompt("appointment_mask", "{prefix}", digits[1:4], "{suffix}", digits[7:9]+" "+digits[9:])
}

type upcomingAnswer struct {
	reply, decision string
	unmatched       bool
}

func upcomingReply(items []BookingAppointment, scope []BookingBranch, request botDecision, names []appointmentNameMatch, localNow func(BookingBranch) time.Time) upcomingAnswer {
	branches := make(map[int64]BookingBranch)
	for _, branch := range scope {
		branches[branch.ID] = branch
	}
	var rows []string
	var matched bool
	matchIndex := -1
	matchCount := 0
	var matchedDetails string
	for i, item := range items {
		branch := branches[item.BranchID]
		start := item.StartAt.In(localNow(branch).Location())
		details := visitDetails(branch, start, item.MasterName, item.Services)
		name := names[i]
		unknown := name.Service == "unknown" || name.Master == "unknown"
		different := name.Service == "different" || name.Master == "different" ||
			(request.Date != "" && start.Format(time.DateOnly) != request.Date) ||
			(len(request.BranchIDs) > 0 && !slices.Contains(request.BranchIDs, item.BranchID))
		clock := request.Time != "" && start.Format("15:04") != request.Time
		if !different && !unknown {
			matched = true
			if !clock {
				matchIndex, matchedDetails = i, details
				matchCount++
			}
		}
		if len(items) == 1 {
			switch {
			case different:
				return upcomingAnswer{renderBotPrompt("appointment_difference", "{details}", details), "different_details", true}
			case clock:
				return upcomingAnswer{renderBotPrompt("appointment_time_difference", "{time}", start.Format("15:04"), "{details}", details), "different_time", false}
			case unknown:
				return upcomingAnswer{details, "verified_details", false}
			case request.AppointmentRequest.Fact == "list":
				return upcomingAnswer{details, "single_details", false}
			default:
				return upcomingAnswer{}
			}
		}
		rows = append(rows, renderBotPrompt("appointment_row", "{details}", details))
	}
	if matchCount == 1 && (request.Date != "" || request.Time != "" || len(request.BranchIDs) > 0 ||
		request.AppointmentRequest.MasterFilter != "" || request.AppointmentRequest.ServiceFilter != "") {
		rows[matchIndex] = renderBotPrompt("appointment_matching_row", "{details}", matchedDetails)
	}
	return upcomingAnswer{renderBotPrompt("appointment_list", "{rows}", strings.Join(rows, "\n")), "all_upcoming", !matched}
}
