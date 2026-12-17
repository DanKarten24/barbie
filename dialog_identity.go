package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

type dialogIdentityKey struct{}

type dialogIdentity struct {
	key       dialogKey
	replay    bool
	lookup    func(context.Context) (string, string)
	source    string
	phone     string
	ambiguous bool
	recent    memoryFact
	conflict  bool
}

func withDialogIdentity(ctx context.Context, db *sql.DB, credentials credentialStore, tenantID int64, key dialogKey, trace, message string, replay bool) context.Context {
	explicit := singleBotPhone(message)
	identity := &dialogIdentity{
		key: key, replay: replay,
		ambiguous: explicit == "" && len(phoneCandidates(message)) > 0,
		lookup: func(ctx context.Context) (string, string) {
			return resolveUmnicoPhone(ctx, db, credentials, tenantID, key, trace)
		},
	}
	ctx = context.WithValue(ctx, botPhoneContextKey{}, explicit)
	return context.WithValue(ctx, dialogIdentityKey{}, identity)
}

// The last row is the selected client message, even in a historical replay.
// Never take a number from the operator, a later message or a previous task.
func recentDialogPhone(lines []memoryLine) (memoryFact, bool) {
	var candidate memoryFact
	if len(lines) < 2 || lines[len(lines)-1].Role != "client" {
		return candidate, false
	}
	last := lines[len(lines)-1]
	cutoff := last.SentAt.Add(-time.Duration(activeSpecBundle.bookingContext.PhoneHistoryMinutes) * time.Minute)
	corrected := false
	for i := len(lines)-1; i >= 0; i-- {
		line := lines[i]
		if line.SentAt.Before(cutoff) || line.SentAt.After(last.SentAt) {
			break
		}
		text := strings.TrimSpace(line.Text)
		if line.Role != "client" {
			if botPattern("phone_followup").MatchString(text) {
				continue
			}
			break
		}
		if botPattern("phone_other_person").MatchString(text) || botPattern("appointment_phone_no").MatchString(text) {
			return memoryFact{}, true
		}
		if i < len(lines)-1 && !corrected {
			if numbers := phoneCandidates(text); len(numbers) != 0 {
				phone := singleBotPhone(text)
				if phone == "" || candidate.Value != "" && candidate.Value != phone {
					return memoryFact{}, true
				}
				if candidate.Value == "" {
					candidate = memoryFact{Source: line.ID, SentAt: line.SentAt, Value: phone}
				}
				corrected = botPattern("phone_correction").MatchString(text)
			}
		}
		if botPattern("phone_new_request").MatchString(text) {
			break
		}
	}
	return candidate, false
}

func explicitDialogPhone(source string) bool {
	return source == "message" || source == "dialog_history"
}

// Resolve only when an intent needs CRM data. Never put a profile number in model input.
func resolveBotPhone(ctx context.Context, continuation bool) (string, string) {
	phone, _ := ctx.Value(botPhoneContextKey{}).(string)
	identity, _ := ctx.Value(dialogIdentityKey{}).(*dialogIdentity)
	source := "message"
	if identity != nil && identity.ambiguous {
		return "", "conflict"
	}
	if identity != nil {
		facts, _ := ctx.Value(memoryFactsKey{}).(conversationFacts)
		if facts["OtherRecipient"].Value != "" || phone == "" && identity.conflict {
			return "", "conflict"
		}
		if phone == "" && identity.recent.Value != "" {
			// A reset, edit or conflicting snapshot invalidates the remembered contact.
			saved := facts["Phone"]
			if facts == nil || saved.Source == identity.recent.Source && bookingPhone(saved.Value) == identity.recent.Value {
				phone, source = identity.recent.Value, "dialog_history"
			}
		}
	}
	if phone == "" && continuation {
		phone, _ = ctx.Value(botCancelPhoneContextKey{}).(string)
		source = "continuation"
	}
	if phone == "" {
		source = ""
	}
	if identity != nil {
		if phone == "" {
			phone, source = identity.lookup(ctx)
		} else if explicitDialogPhone(source) && !identity.replay && identity.key.Provider == "umnico" {
			// Refresh before confirming a match. Keep the explicit number for this search.
			identity.lookup(ctx)
		}
		identity.source, identity.phone = source, phone
	}
	if journal, _ := ctx.Value(botTraceContextKey{}).(*botTrace); journal != nil && journal.debug {
		journal.turn.Events = append(journal.turn.Events, botEvent{Component: "client-identification", Result: "ok", Reason: "Определение телефона"})
		journal.outcome()
		// Only the dedicated, expiring identification payload contains the full number.
		payload := journal.payload(len(journal.turn.Events) - 1)
		payload.Input = traceJSON(map[string]string{"Источник": source})
		raw, _ := json.Marshal(struct {
			Phone string `json:"Телефон"`
			Ask   bool   `json:"Нужно уточнить"`
		}{phone, phone == ""})
		payload.Output = string(raw)
	}
	return phone, source
}

// An explicit matching phone and a unique CRM match can confirm a contact.
// A preview of an old message must never establish a permanent association.
func (b yclientsBooking) checkDialogClient(ctx context.Context, companyID, clientID int64, phone string) error {
	identity, _ := ctx.Value(dialogIdentityKey{}).(*dialogIdentity)
	if identity == nil || identity.key.Provider != "umnico" || identity.phone != phone || clientID <= 0 {
		return nil
	}
	key := identity.key
	if explicitDialogPhone(identity.source) && !identity.replay {
		_, err := b.store.db.ExecContext(ctx, `
            WITH confirmed AS (
                UPDATE dialog_profiles SET phone=umnico_phone,phone_source='confirmed',phone_confirmed_at=now()
                WHERE tenant_id=$1 AND provider='umnico' AND account_id=$2 AND conversation_id=$3
                    AND umnico_phone=$4 AND umnico_customer_id<>'' AND phone_updated_at > now() - interval '1 day'
                RETURNING tenant_id,account_id,umnico_customer_id
            )
            INSERT INTO umnico_client_links(tenant_id,account_id,customer_id,company_id,client_id)
            SELECT tenant_id,account_id,umnico_customer_id,$5,$6 FROM confirmed
            ON CONFLICT(tenant_id,account_id,customer_id,company_id)
            DO UPDATE SET client_id=excluded.client_id, confirmed_at=now()`,
			b.tenantID, key.AccountID, key.ConversationID, phone, companyID, clientID)
		if err != nil {
			return bookingError(BookingUnavailable)
		}
		return nil
	}
	if identity.source != "confirmed" && identity.source != "umnico" {
		return nil
	}
	var conflict bool
	err := b.store.db.QueryRowContext(ctx, `
        SELECT EXISTS(SELECT 1 FROM dialog_profiles p JOIN umnico_client_links l
            ON l.tenant_id=p.tenant_id AND l.account_id=p.account_id AND l.customer_id=p.umnico_customer_id
            WHERE p.tenant_id=$1 AND p.provider='umnico' AND p.account_id=$2 AND p.conversation_id=$3
                AND l.company_id=$4 AND l.client_id<>$5)`, b.tenantID, key.AccountID, key.ConversationID, companyID, clientID).Scan(&conflict)
	if err != nil {
		return bookingError(BookingUnavailable)
	}
	if conflict {
		return bookingError(BookingAmbiguous)
	}
	return nil
}
