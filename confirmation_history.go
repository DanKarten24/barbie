package main

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type confirmationPolicy struct {
	Pages   int    `yaml:"provider_pages"`
	Timeout int    `yaml:"timeout_seconds"`
	Pattern string `yaml:"pattern"`
	re      *regexp.Regexp
}

func (p *confirmationPolicy) compile() error {
	const key = "bot_booking_context.confirmation_history"
	if p.Pages < 1 || p.Pages > 20 {
		return fmt.Errorf("%s: invalid %s.provider_pages", routerSpecPath, key)
	}
	if p.Timeout < 1 || p.Timeout > 30 {
		return fmt.Errorf("%s: invalid %s.timeout_seconds", routerSpecPath, key)
	}
	re, err := regexp.Compile(p.Pattern)
	if err != nil || re.MatchString("") || re.NumSubexp() != 5 {
		return fmt.Errorf("%s: invalid %s.pattern", routerSpecPath, key)
	}
	for i, name := range []string{"branch", "service", "master", "date", "clock"} {
		if re.SubexpIndex(name) != i+1 {
			return fmt.Errorf("%s: invalid %s.pattern capture %s", routerSpecPath, key, name)
		}
	}
	p.re = re
	return nil
}

// An outgoing confirmation is a hint, never evidence of attendance or availability.
type bookingConfirmation struct {
	BranchID        int64
	Master, Service string
	At              time.Time
}

type confirmationHistoryKey struct{}
type confirmationReader func(context.Context, string, string) (historyPage, error)

func withConfirmationHistory(ctx context.Context, credentials credentialStore, tenant int64, key dialogKey) context.Context {
	read := func(ctx context.Context, source, cursor string) (historyPage, error) {
		return readProviderHistory(ctx, credentials, tenant, key, source, cursor)
	}
	return context.WithValue(ctx, confirmationHistoryKey{}, confirmationReader(read))
}

func priorConfirmation(ctx context.Context, branches []BookingBranch, master string) (bookingConfirmation, error) {
	req, ok := ctx.Value(memoryRequestKey{}).(memoryRequest)
	if !ok || req.botID != "" || req.db == nil || req.key.Provider != "umnico" || master == "" {
		return bookingConfirmation{}, nil
	}
	through, err := strconv.ParseInt(req.last, 10, 64)
	if err != nil || through <= 0 {
		return bookingConfirmation{}, fmt.Errorf("invalid confirmation cursor")
	}
	// The panel initially shows only 20 messages. A through-cursor reads the full
	// local prefix, including old confirmations outside the active chat window.
	local, err := queryDialogMessages(ctx, req.db, req.tenant, req.key, 0, 0, through)
	if err != nil {
		return bookingConfirmation{}, err
	}
	if len(local) == 0 || local[len(local)-1].Local != req.last {
		return bookingConfirmation{}, fmt.Errorf("missing confirmation cursor")
	}
	read, _ := ctx.Value(confirmationHistoryKey{}).(confirmationReader)
	return activeSpecBundle.bookingContext.Confirmations.lookup(ctx, local, read, branches, master)
}

func (p confirmationPolicy) lookup(ctx context.Context, local []dialogMessage, read confirmationReader, branches []BookingBranch, master string) (bookingConfirmation, error) {
	if len(local) == 0 || master == "" {
		return bookingConfirmation{}, nil
	}
	end, err := time.Parse(time.RFC3339Nano, local[len(local)-1].Timestamp)
	if err != nil {
		return bookingConfirmation{}, err
	}
	var best bookingConfirmation
	ambiguous := false
	consider := func(messages []dialogMessage) {
		for _, m := range messages {
			if !m.Outgoing {
				continue
			}
			sent, err := time.Parse(time.RFC3339Nano, m.Timestamp)
			if err != nil || !sent.Before(end) {
				continue
			}
			c := p.parse(m.Text, branches, master)
			if c.BranchID == 0 || !c.At.Before(end) || c.At.Before(sent.Truncate(time.Minute)) {
				continue
			}
			if c.At.After(best.At) {
				best, ambiguous = c, false
			} else if c.At.Equal(best.At) && (c.BranchID != best.BranchID || c.Master != best.Master || c.Service != best.Service) {
				ambiguous = true
			}
		}
	}
	consider(local)
	if best.BranchID == 0 && read != nil {
		ctx, cancel := context.WithTimeout(ctx, time.Duration(p.Timeout)*time.Second)
		defer cancel()
		discovery, err := read(ctx, "", "")
		if err != nil {
			return bookingConfirmation{}, err
		}
		// Discovery verifies the account and signs each source for this dialog.
		// Search a bounded number of pages without importing messages into memory.
		for _, source := range discovery.Sources {
			cursor := ""
			for i := 0; i < p.Pages; i++ {
				page, err := read(ctx, source, cursor)
				if err != nil {
					return bookingConfirmation{}, err
				}
				consider(page.Messages)
				if page.Next == "" || page.Next == cursor {
					break
				}
				cursor = page.Next
			}
		}
	}
	if ambiguous {
		return bookingConfirmation{}, nil
	}
	return best, nil
}

func (p confirmationPolicy) parse(text string, branches []BookingBranch, master string) bookingConfirmation {
	match := p.re.FindStringSubmatch(strings.TrimSpace(text))
	if match == nil || !staffNameMatches(master, match[3]) {
		return bookingConfirmation{}
	}
	want := branchKey(match[1])
	var found BookingBranch
	for _, b := range branches {
		if want != "" && (want == branchKey(b.Name) || want == branchKey(b.Address)) {
			if found.ID != 0 {
				return bookingConfirmation{}
			}
			found = b
		}
	}
	if found.ID == 0 || found.TimeZone == "" || strings.TrimSpace(match[2]) == "" {
		return bookingConfirmation{}
	}
	zone, err := time.LoadLocation(found.TimeZone)
	if err != nil {
		return bookingConfirmation{}
	}
	at, err := time.ParseInLocation("02-01-2006 15:04", match[4]+" "+match[5], zone)
	if err != nil {
		return bookingConfirmation{}
	}
	return bookingConfirmation{found.ID, strings.TrimSpace(match[3]), strings.TrimSpace(match[2]), at}
}
