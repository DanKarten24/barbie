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
	db        *sql.DB
	tenant    int64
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
		db: db, tenant: tenantID, key: key, replay: replay,
		conflict: botPattern("phone_other_person").MatchString(message),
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
	if len(lines) == 0 || lines[len(lines)-1].Role != "client" {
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

// Keep the number in the current request. Only availability goes to Conversation UX.
func bookingContactSource(ctx context.Context, state *botState) string {
	id, _ := ctx.Value(dialogIdentityKey{}).(*dialogIdentity)
	if id == nil || id.key.Provider != "umnico" || id.conflict || id.ambiguous || len(state.Participants) > 1 {
		return ""
	}
	facts, _ := ctx.Value(memoryFactsKey{}).(conversationFacts)
	if facts["OtherRecipient"].Value != "" {
		return ""
	}
	phone, source := id.phone, id.source
	if source == "" {
		phone, source = resolveBotPhone(ctx, false)
	}
	if phone == "" || bookingPhone(phone) != phone {
		return ""
	}
	if source == "umnico" || source == "confirmed" || explicitDialogPhone(source) {
		return source
	}
	return ""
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

// The key comes from the authenticated lead. Neither a phone alone nor the
// presence of a similarly named customer is sufficient for a stored profile.
func profileOwner(ctx context.Context, phone string) *dialogIdentity {
	d := profileReaderOwner(ctx, phone)
	if d == nil || d.replay {
		return nil
	}
	return d
}

func profileReaderOwner(ctx context.Context, phone string) *dialogIdentity {
	d, _ := ctx.Value(dialogIdentityKey{}).(*dialogIdentity)
	facts, _ := ctx.Value(memoryFactsKey{}).(conversationFacts)
	if d == nil || d.db == nil || d.tenant <= 0 || d.key.Provider != "umnico" ||
		d.ambiguous || d.conflict || facts["OtherRecipient"].Value != "" || phone == "" ||
		d.phone != phone || bookingPhone(phone) != phone ||
		!(explicitDialogPhone(d.source) || d.source == "confirmed" || d.source == "umnico") {
		return nil
	}
	return d
}

// Require a fresh provider number, an unambiguous owner within this account,
// and agreement across all leads of that owner with a confirmed phone.
const profilePhoneForms = `($4, CASE WHEN $4::text ~ '^79[0-9]{9}$' THEN substr($4,2) ELSE $4 END)`

const profileOwnerSQL = `
	SELECT p.umnico_customer_id
	FROM dialog_profiles p JOIN messaging_webhooks w USING (tenant_id,provider,account_id)
	WHERE p.tenant_id=$1 AND p.provider='umnico' AND p.account_id=$2 AND p.conversation_id=$3
	  AND p.umnico_customer_id NOT IN ('','0') AND p.umnico_phone IN ` + profilePhoneForms + `
	  AND p.phone_updated_at > now() - interval '1 day'
	  AND NOT EXISTS (
	    SELECT 1 FROM dialog_profiles o
	    WHERE o.tenant_id=p.tenant_id AND o.provider=p.provider AND o.account_id=p.account_id
	      AND ((o.umnico_customer_id<>p.umnico_customer_id AND
	            (o.umnico_phone IN ` + profilePhoneForms + ` OR (o.phone_confirmed_at IS NOT NULL AND o.phone IN ` + profilePhoneForms + `)))
	        OR (o.umnico_customer_id=p.umnico_customer_id AND
	            ((o.phone_confirmed_at IS NOT NULL AND o.phone NOT IN ` + profilePhoneForms + `) OR
	             (o.phone_updated_at > now() - interval '1 day' AND o.umnico_phone<>'' AND o.umnico_phone NOT IN ` + profilePhoneForms + `))))
	  )`

func profileCandidate(ctx context.Context, phone string) (bool, error) {
	d := profileOwner(ctx, phone)
	if d == nil {
		return false, nil
	}
	var ok bool
	err := d.db.QueryRowContext(ctx, "SELECT EXISTS("+profileOwnerSQL+")",
		d.tenant, d.key.AccountID, d.key.ConversationID, phone).Scan(&ok)
	return ok, err
}

func profileIdentity(ctx context.Context, phone string) (tenant int64, account, customer string, ok bool, err error) {
	d := profileOwner(ctx, phone)
	if d == nil {
		return
	}
	err = d.db.QueryRowContext(ctx, profileOwnerSQL+`
	  AND EXISTS (SELECT 1 FROM umnico_client_links l WHERE l.tenant_id=p.tenant_id
	        AND l.account_id=p.account_id AND l.customer_id=p.umnico_customer_id)
	  AND NOT EXISTS (SELECT 1 FROM umnico_client_links l JOIN umnico_client_links o
	        USING (tenant_id,account_id,company_id,client_id)
	        WHERE l.tenant_id=p.tenant_id AND l.account_id=p.account_id
	        AND l.customer_id=p.umnico_customer_id AND o.customer_id<>l.customer_id)`,
		d.tenant, d.key.AccountID, d.key.ConversationID, phone).Scan(&customer)
	if err == sql.ErrNoRows {
		return 0, "", "", false, nil
	}
	if err != nil {
		return 0, "", "", false, err
	}
	return d.tenant, d.key.AccountID, customer, true, nil
}

func (d *dialogIdentity) linkClient(ctx context.Context, phone string, companyID, clientID int64) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return bookingError(BookingUnavailable)
	}
	defer tx.Rollback()
	// Serialize first links in this tenant to prevent two concurrent leads
	// claiming the same company/client pair. No network calls under the lock.
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(-($1::bigint))", d.tenant); err != nil {
		return bookingError(BookingUnavailable)
	}
	var customer string
	err = tx.QueryRowContext(ctx, profileOwnerSQL+" FOR UPDATE OF p", d.tenant, d.key.AccountID, d.key.ConversationID, phone).Scan(&customer)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return bookingError(BookingUnavailable)
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO umnico_client_links(tenant_id,account_id,customer_id,company_id,client_id)
		SELECT $1,$2,$3,$4,$5 WHERE NOT EXISTS (
			SELECT 1 FROM umnico_client_links WHERE tenant_id=$1 AND account_id=$2
			AND company_id=$4 AND client_id=$5 AND customer_id<>$3)
		ON CONFLICT(tenant_id,account_id,customer_id,company_id)
		DO UPDATE SET confirmed_at=now() WHERE umnico_client_links.client_id=excluded.client_id`,
		d.tenant, d.key.AccountID, customer, companyID, clientID)
	if err != nil {
		return bookingError(BookingUnavailable)
	}
	if n, err := result.RowsAffected(); err != nil {
		return bookingError(BookingUnavailable)
	} else if n != 1 {
		return bookingError(BookingAmbiguous)
	}
	if explicitDialogPhone(d.source) {
		if _, err = tx.ExecContext(ctx, `
			UPDATE dialog_profiles SET phone=umnico_phone,phone_source='confirmed',phone_confirmed_at=now()
			WHERE tenant_id=$1 AND provider='umnico' AND account_id=$2 AND conversation_id=$3`,
			d.tenant, d.key.AccountID, d.key.ConversationID); err != nil {
			return bookingError(BookingUnavailable)
		}
	}
	if err := tx.Commit(); err != nil {
		return bookingError(BookingUnavailable)
	}
	return nil
}

// An explicit matching phone and a unique CRM match can confirm a contact.
// A preview of an old message must never establish a permanent association.
func (b yclientsBooking) checkDialogClient(ctx context.Context, companyID, clientID int64, phone string) error {
	identity, _ := ctx.Value(dialogIdentityKey{}).(*dialogIdentity)
	if identity == nil || identity.key.Provider != "umnico" || identity.phone != phone || clientID <= 0 {
		return nil
	}
	key := identity.key
	if identity.tenant != b.tenantID || identity.db != b.store.db {
		return bookingError(BookingAmbiguous)
	}
	if customer, ok := ctx.Value(replayProfileCustomerKey{}).(string); ok {
		// A historical lookup must reject both directions of a conflicting
		// association, but must never create or confirm an association.
		var conflict bool
		err := b.store.db.QueryRowContext(ctx, `
			SELECT EXISTS (SELECT 1 FROM umnico_client_links
				WHERE tenant_id=$1 AND account_id=$2 AND company_id=$3 AND
				((customer_id=$4 AND client_id<>$5) OR (customer_id<>$4 AND client_id=$5)))`,
			identity.tenant, key.AccountID, companyID, customer, clientID).Scan(&conflict)
		if err != nil {
			return bookingError(BookingUnavailable)
		}
		if conflict {
			return bookingError(BookingAmbiguous)
		}
		return nil
	}
	if profileOwner(ctx, phone) != nil && companyID > 0 {
		if err := identity.linkClient(ctx, phone, companyID, clientID); err != nil {
			return err
		}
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
