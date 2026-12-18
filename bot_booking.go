package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const botSpecsVersion = "snapshot-12.11.2026/router-1.7.0/booking-1.10.0"

type botState struct {
	ProfileSuggestion *profileSuggestion `json:",omitempty"`
	ProposedServices []serviceProposal `json:",omitempty"`
	Participants []BookingParticipant `json:",omitempty"`
	Intents []string `json:",omitempty"`
	Alternatives []BookingAlternative `json:",omitempty"`
	bookingPreferences
	PreviewBase *botState `json:",omitempty"`
	PreviewSource string `json:",omitempty"`
	PreviewReplyHash string `json:",omitempty"`
	Version          int64
	SpecsVersion     string
	Mode             string
	Intent           string
	Step             string
	BranchChoices    []int64              `json:",omitempty"`
	FlexibleBooking  []botBranchBooking `json:",omitempty"`
	Nearest          bool                 `json:",omitempty"`
	Branch           BookingBranch
	CancelQuestionSource string `json:",omitempty"`
	CancelQuestionHash string `json:",omitempty"`
	RequestedService string `json:",omitempty"`
	Service          BookingService
	Master           BookingMaster
	DateTo           string `json:",omitempty"`
	DateFrom         string `json:",omitempty"`
	Date             string
	AfterExclusive   bool `json:",omitempty"`
	After            string
	Options          []BookingSlot
	Selected         *BookingSlot
	OfferID          string
	OfferAt          time.Time
	ConfirmedOfferID string
	Pending          []string
	ExpectedAnswerFor string `json:",omitempty"`

	Paused           []string
	Handoff          *botHandoff
}

type botHandoff struct {
	Reason  string
	Summary string
	Pending []string
	Severity string `json:",omitempty"`
}

type botBranchInformation struct {
	AllBranches bool
	AddressRequested bool
	HoursRequested bool
	SpecialScheduleOrAccessIssue bool
}

type botAttachmentContextKey struct{}
type botPhoneContextKey struct{}
type botCancelPhoneContextKey struct{}

type botAppointmentRequest struct {
	ComparisonDate string
	ServiceFilter string
	ServiceGroupFilter string
	MasterFilter string
	Ordinal int64
	MutationSupported bool
	ServiceChange string `json:",omitempty"`
	TargetDate string
	TargetTime string `json:",omitempty"`
	Mode string
	Fact string
}

type botConsultation struct {
	PriceRequested, DurationRequested, RequiresHuman, EligibilityRequested bool
}

type botComplaint struct {
	Severity string
	MissingVisitContext bool
}

type botDecision struct {
	Match *serviceMatch `json:",omitempty"`
	browse bool
	Participants []BookingParticipant
	Alternatives []BookingAlternative
	ClearAlternatives bool
	ServiceAmbiguous bool `json:"-"`
	NewBooking, ResumeBooking, ChangeService bool
	PriceOnly bool
	AnyBranch, BranchUnclear, UseLastVisit bool
	ClearTime, ClearWishes bool
	LevelRequired, MasterPreferred bool
	RequestedMaster, MasterLevel, Wishes string
	GeneralWelcomeQuestion bool
	AppointmentRequest botAppointmentRequest
	Complaint botComplaint
	Consultation botConsultation
	BranchInformation botBranchInformation
	Intent                 string
	Secondary              []string
	BranchIDs              []int64
	Nearest                bool
	BranchID               int64
	RequestedService       string
	ServiceID              int64
	CandidateIDs           []int64 `json:",omitempty"`
	MasterID               int64
	DateTo                 string
	Month                  string
	MonthPart              string
	DateFrom               string
	DateNeedsClarification bool
	Date                   string
	AfterExclusive         bool
	After                  string
	Time                   string
	Confirm                bool
	AnyMaster              bool
	Alternative            bool
}

type botModelInput struct {
	MasterOnly bool
	Message  string
	Now      time.Time
	State    botState
	Branches []BookingBranch
	Services []BookingService
	Masters  []BookingMaster
}

type botUsage struct {
	InputTokens  int
	OutputTokens int
	Cost         *float64
}

func (usage *botUsage) add(other botUsage) {
	usage.InputTokens += other.InputTokens
	usage.OutputTokens += other.OutputTokens
	if other.Cost != nil {
		if usage.Cost == nil {
			usage.Cost = new(float64)
		}
		*usage.Cost += *other.Cost
	}
}

type botModel interface {
	Route(context.Context, string, botModelInput) (botDecision, botUsage, error)
	Extract(context.Context, string, botModelInput) (botDecision, botUsage, error)
	Draft(context.Context, botDraftInput) (string, botUsage, error)
}

type botDraftInput struct {
	ServiceResolution *serviceResolution `json:",omitempty"`
	BookingPhoneKnown bool `json:",omitempty"`
	bookingPreferences
	Message                 string
	Action                  string
	Branch                  string
	Service                 string
	Master                  string
	Date                    string
	Times                   []string
	DiscussPrice            bool
	PriceMin                *float64
	PriceMax                *float64
	PreviousSlotUnavailable bool
}

const botRouterInstruction = "router"
const botBranchInformationInstruction = "branch_information"
const botServiceInformationInstruction = "service_information"
const botComplaintInstruction = "complaint_triage"
const botAppointmentInstruction = "appointment_information"
const botPromoInstruction = "promo_information"

const botBranchInstruction = "branch"
const botServiceInstruction = "service"
const botTimingInstruction = "timing"



func botAllowedIntents() []string {
	return activeSpecBundle.intents
}

type botEvent struct {
	StepID int `json:",omitempty"`
	ParentStepID int `json:",omitempty"`
	HasChanges bool `json:",omitempty"`
	Checkpoint string `json:",omitempty"`
	LogID      int64 `json:",omitempty"`
	Exhausted  bool  `json:",omitempty"`
	Attempt    int   `json:",omitempty"`
	Component  string
	DurationMS int64
	Result     string
	Reason     string
	Why        string      `json:",omitempty"`
	Detail     string      `json:",omitempty"`
	Model      string      `json:",omitempty"`
	HTTPStatus int         `json:",omitempty"`
	HasPayload bool        `json:",omitempty"`
	Tokens     *botUsage `json:",omitempty"`
}

type botTurn struct {
	ClientMessages int `json:",omitempty"`
	Questions []questionBranch `json:",omitempty"`
	verified verifiedOffer
	ProfileReport *profileReport `json:",omitempty"`
	HistoryContext *dialogContextReport `json:",omitempty"`
	ReferenceAt time.Time `json:",omitzero"`
	AppointmentLookup *appointmentLookupSummary `json:"-"`
	BookingContactSource string `json:",omitempty"`
	JudgeCount int `json:",omitempty"`
	TraceID     string
	Message     string
	Reply       string
	Replies []replyPart `json:",omitempty"`
	ReplyMode string `json:",omitempty"`
	DraftFailed bool
	CreatedAt   time.Time
	Intent      string
	State       botState
	Events      []botEvent
	Usage       botUsage
	DebugBranches []string `json:",omitempty"`
	Payloads    []botPayload `json:"-"`
}

var botDraftClock = regexp.MustCompile(`\b(?:[01]?[0-9]|2[0-3]):[0-5][0-9]\b`)


func (p dailyGreetingPolicy) render(reply string, at time.Time) string {
	return p.renderFor(reply,at,"")
}

func (p dailyGreetingPolicy) renderFor(reply string, at time.Time, name string) string {
	if !p.Enabled || strings.TrimSpace(reply) == "" {
		return reply
	}
	body := botPattern("opening_greeting").ReplaceAllString(reply, "")
	if at.IsZero() {
		if strings.TrimSpace(body) == "" {
			return reply
		}
		return body
	}
	for i := len(p.Periods) - 1; i >= 0; i-- {
		if at.Hour() >= p.Periods[i].FromHour {
			greeting:=p.Periods[i].Text
			if name!="" && p.FirstNames.lookup[strings.ToLower(name)]==name && !strings.HasPrefix(serviceKey(body),strings.ToLower(name)+",") {
				greeting=strings.NewReplacer("{greeting}",strings.TrimRight(greeting,"!. "),"{name}",name).Replace(p.Named)
			}
			if strings.TrimSpace(body) == "" {
				return greeting
			}
			return greeting + " " + body
		}
	}
	return body
}


func visitDetails(branch BookingBranch, start time.Time, master string, services []BookingService) string {
	var names []string
	for _, s := range services {
		if name := strings.TrimSpace(s.Name); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	parts := []string{}
	if len(names) > 0 {
		parts = append(parts, strings.Join(names, ", "))
	}
	address := shortBranchName(branch.Name)
	if branch.Address != "" && !strings.ContainsAny(address, "0123456789") {
		address = shortBranchName(branch.Address)
	}
	if address == "" {
		address = botPrompt("missing_branch_name")
	}
	if strings.TrimSpace(master) == "" {
		master = botPrompt("missing_master_name")
	}
	parts = append(parts, address, renderBotPrompt("visit_time", "{day}", offerDay(start), "{time}", start.Format("15:04")), master)
	return strings.Join(parts, " · ")
}

func catalogPriceText(service BookingService) string {
	if service.PriceMin == nil || service.PriceMax == nil {
		return botPrompt("unknown_price")
	}
	if *service.PriceMin == *service.PriceMax {
		return renderBotPrompt("price_exact", "{amount}", fmt.Sprintf("%g", *service.PriceMin))
	}
	return renderBotPrompt("price_range", "{min}", fmt.Sprintf("%g", *service.PriceMin), "{max}", fmt.Sprintf("%g", *service.PriceMax))
}

func draftValidationFailure(reply string, times []string, err error) string {
	switch {
	case err != nil:
		return botModelFailureCode(err)
	case reply == "":
		return "draft_empty"
	case !utf8.ValidString(reply):
		return "draft_encoding"
	case utf8.RuneCountInString(reply) > activeSpecBundle.modelLimits.DraftMaxCharacters:
		return "draft_too_long"
	case !draftTimesMatch(reply, times):
		return "draft_time_mismatch"
	}
	return ""
}

func draftTimesMatch(reply string, times []string) bool {
	found := botDraftClock.FindAllString(reply, -1)
	for _, clock := range found {
		if !slices.Contains(times, clock) {
			return false
		}
	}
	for _, clock := range times {
		if !slices.Contains(found, clock) {
			return false
		}
	}
	return true
}

func botRun(ctx context.Context, booking BookingCatalog, model botModel, previous botState, message, trace string, now time.Time, detailed bool) (turn botTurn) {
	original := previous
	started := time.Now()
	turn = botTurn{TraceID: trace, Message: message, State: previous, CreatedAt: now}
	batch, _ := ctx.Value(batchKey{}).(clientBatch)
	if batch.count > 1 {
		message, turn.Message, turn.ClientMessages = batch.text, batch.text, batch.count
	}
	traceLog := &botTrace{turn: &turn, debug: detailed}
	ctx = context.WithValue(ctx, botTraceContextKey{}, traceLog)
	ctx = context.WithValue(ctx, bookingInstantKey{}, now)
	ctx = withSlotCache(ctx)
	state := &turn.State
	if detailed {
		traceLog.last = traceParameters(previous)
	}
	defer func() {
		if detailed && len(turn.Events) > 0 {
			traceLog.appointmentSummary()
			turn.DebugBranches = traceLog.branchNames()
			traceLog.observe(len(turn.Events)-1)
		}
	}()
	state.Version++
	state.SpecsVersion, state.Mode = botSpecsVersion, "draft_only"
	addEvent := func(component, result, reason string, started time.Time) *botEvent {
		turn.Events = append(turn.Events, botEvent{Component: component, DurationMS: time.Since(started).Milliseconds(), Result: result, Reason: reason})
		return traceLog.outcome()
	}
	if bundle := activeSpecBundle; bundle != nil {
		event := addEvent("orchestrator-start", "ok", "spec_bundle_loaded", started)
		event.Detail = "SHA-256: " + bundle.SHA256
	}
	dispatch := func(action, why string) {
		addEvent("orchestrator-dispatch", "ok", action, time.Now()).Why = why
		if !strings.HasPrefix(action, "Определяю") { traceLog.purpose = why }
	}
	// Registered before draft generation so templates and model replies share this step.
	var previousAddress string
	var greetingAt time.Time
	var greetingName string
	var historyLoaded bool
	defer func() {
		if !historyLoaded || len(turn.Replies) == 0 || ctx.Err() != nil {
			return
		}
		reply := activeSpecBundle.dailyGreeting.renderFor(turn.Replies[0].Text, greetingAt, greetingName)
		if reply != turn.Replies[0].Text {
			turn.Replies[0].Text = reply
			if turn.State.Handoff == nil { turn.Reply = turn.DraftText() }
			event := addEvent("conversation-ux", "ok", "Приветствие за день", time.Now())
			event.Detail = uxSpecPath + " · daily_greeting"
			event.Why = "Первый ответ салона за день"
			if greetingAt.IsZero() {
				event.Why = "Салон уже отвечал сегодня"
			}
			if detailed {
				traceLog.data(event.Why, reply)
			}
		}
	}()
	draft := botDraftInput{Message: message}
	defer func() { turn.finishQuestions(draft.Action) }()
	var catalogAnswer string
	var additional []replyPart
	var handoffNote, primaryTopic string
	defer func() {
		if proposal := state.ProfileSuggestion; proposal != nil && proposal.GuessedBranch && turn.Reply != "" &&
			!turn.DraftFailed && state.Handoff == nil && (draft.Action == "no_slots" || draft.Action == "no_slots_in_range") {
			turn.Reply = renderBotPrompt("profile_slot_scope", "{branch}", proposal.Address) + " " + turn.Reply
		}
	}()
	consultedMenus := make(map[int64][]BookingService)
	defer func() {
		if turn.DraftFailed || turn.NoReply() || ctx.Err() != nil || previous.Handoff != nil {
			return
		}
		if catalogAnswer != "" {
			additional = append([]replyPart{{"intent_consultation", catalogAnswer}}, additional...)
		}
		turn.composeReplies(additional, handoffNote, primaryTopic, activeSpecBundle.replies)
	}()
	var in botModelInput
	proposals := make(proposalMenu)
	offerStaff := make(map[proposalKey][]BookingMaster)
	var serviceQuestion string
	var resolution *serviceResolution
	var namedMasterConflict bool
	var recoveryPrompt string
	var rangeReply string
	failureAction := func(reason string) string {
		action := activeSpecBundle.failureActions[reason]
		event := addEvent("orchestrator-route", "ok", action, time.Now())
		event.Detail = draftFailureActionsRuleID + "." + reason + " = " + action
		if detailed {
			traceLog.data(reason, action)
		}
		return action
	}
	defer func() {
		if draft.Action == "offer_slots" && state.OfferID == trace && state.Handoff == nil && ctx.Err() == nil {
			if rangeReply != "" { return }
			if hasChoices(state.Alternatives,"") && turn.Reply!="" {return}
			if reply := proposals.reply(state, in.Branches, offerStaff); reply != "" {
				turn.Reply = reply
				addEvent("conversation-ux", "ok", draft.Action, time.Now()).Detail = uxSpecPath + " · proposal_line"
				if detailed {
					traceLog.data(state.ProposedServices, turn.Reply)
				}
				return
			}
		}
		if state.Handoff != nil || turn.Reply != "" || turn.NoReply() || ctx.Err() != nil {
			return
		}
		if draft.Action == "ask_branch_for_level" {
			turn.Reply = botPrompt("tier_missing")
			addEvent("conversation-ux", "ok", draft.Action, time.Now())
			return
		}
		if resolution == nil && state.RequestedMaster != "" && (namedMasterConflict || draft.Action == "no_slots" || draft.Action == "no_slots_in_range") {
			key := "named_master_empty"
			if namedMasterConflict {
				key = "named_master_service"
			}
			turn.Reply = renderBotPrompt(key, "{master}", state.RequestedMaster)
			if draft.DiscussPrice && state.Service.ID != 0 && !namedMasterConflict {
				turn.Reply = catalogPriceText(state.Service) + "\n" + turn.Reply
			}
			addEvent("conversation-ux", "ok", draft.Action, time.Now()).Detail = slotOfferSpecPath + " · " + key
			if detailed {
				traceLog.data(traceParameters(*state), turn.Reply)
			}
			return
		}
		if draft.Action == "no_slots" {
			turn.Reply = botPrompt("no_matching_slots")
			if text := unavailableText(requestedClocks(*state), *state); text != "" {
				turn.Reply = text + " " + botPrompt("other_date_question")
			}
			if draft.DiscussPrice && state.Service.ID != 0 {
				turn.Reply = catalogPriceText(state.Service) + "\n" + turn.Reply
			}
			event := addEvent("conversation-ux", "ok", draft.Action, time.Now())
			event.Detail = slotOfferSpecPath + " · no_matching_slots"
			if detailed {
				traceLog.data(requestedClocks(*state), turn.Reply)
			}
			return
		}
		if draft.Action == "ask_branch" {
			var addresses []string
			for _, branch := range in.Branches {
				address := bookingBranchAddress(branch)
				if address != "" && !slices.Contains(addresses, address) {
					addresses = append(addresses, address)
				}
			}
			if *activeSpecBundle.dialogPolicy.BranchAddresses && len(addresses) > 1 {
				key := "ask_branch_addresses"
				if previousAddress != "" && slices.Contains(addresses, previousAddress) {
					key = "ask_previous_branch"
				}
				turn.Reply = renderBotPrompt(key, "{addresses}", strings.Join(addresses, ", "), "{previous}", previousAddress)
				event := addEvent("conversation-ux", "ok", draft.Action, time.Now())
				event.Detail = uxSpecPath + " · " + key
				if detailed {
					traceLog.data(addresses, turn.Reply)
				}
				return
			}
		}
		// Once the output contract has failed, asking the same provider to
		// generate a recovery question could lose the validated state again.
		if recoveryPrompt != "" {
			turn.Reply = botPrompt(recoveryPrompt)
			event := addEvent("conversation-ux", "ok", draft.Action, time.Now())
			event.Detail = "transitions.bot_prompts." + recoveryPrompt
			if detailed {
				traceLog.data(traceParameters(*state), turn.Reply)
			}
			return
		}
		if draft.Action == "ask_confirmation" && state.Selected != nil {
			details := visitDetails(state.Branch, state.Selected.StartAt, draft.Master, []BookingService{state.Service})
			turn.Reply = strings.ReplaceAll(botPrompt("booking_confirmation"), "{details}", details)
			addEvent("conversation-ux", "ok", draft.Action, time.Now()).Detail = uxSpecPath + " · booking_confirmation"
			if detailed {
				traceLog.data(traceParameters(*state), turn.Reply)
			}
			return
		}
		if draft.Action == "ask_service" {
			draft.ServiceResolution = resolution
		}
		if draft.Action == "ask_service" && serviceQuestion != "" {
			turn.Reply = serviceQuestion
			event := addEvent("conversation-ux", "ok", draft.Action, time.Now())
			event.Detail = servicePolicyPath + " · bot_base_services.question"
			if detailed {
				traceLog.data(state.RequestedService, turn.Reply)
			}
			return
		}
		draft.bookingPreferences = state.bookingPreferences
		if draft.Action == "master_unavailable" {
			draft.PreferredTime = ""
		}
		draft.Branch, draft.Service, draft.Date = shortBranchName(state.Branch.Name), state.Service.Name, state.Date
		if draft.Action == "ask_service" {
			draft.PreferredTime = ""
			draft.Service = state.RequestedService
			if resolution != nil {
				draft.Service = resolution.RequestedService
			}
		}
		if draft.DiscussPrice {
			draft.PriceMin, draft.PriceMax = state.Service.PriceMin, state.Service.PriceMax
		}
		dispatch("Вызываю Conversation UX", "Сформулировать черновик для выбранного действия")
		if activeSpecBundle != nil {
			turn.Events[len(turn.Events)-1].Detail = uxSpecRuleID
		}
		draftCtx, cancel := context.WithTimeout(ctx, time.Duration(activeSpecBundle.modelLimits.TurnComponentTimeoutSeconds)*time.Second)
		defer cancel()
		start := time.Now()
		reply, usage, err := model.Draft(draftCtx, draft)
		turn.Usage.add(usage)
		reply = strings.TrimSpace(reply)
		code := draftValidationFailure(reply, draft.Times, err)
		if code == "" && draft.BookingPhoneKnown && botPattern("booking_phone_request").MatchString(reply) {
			code = "known_phone_requested"
		}
		if code != "" {
			event := addEvent("conversation-ux", "error", "draft_invalid_or_unavailable", start)
			event.Detail = draft.Action + " · " + code
			if draft.Action == "offer_slots" && ctx.Err() == nil && len(state.Options) > 0 && state.OfferID == trace {
				safe := (botFlexibleInput{}).optionsText(botPrompt("flexible_offer_heading"), state.Options,
					[]botFlexibleBranch{{Branch: state.Branch, Masters: in.Masters}})
				if draft.DiscussPrice {
					safe = catalogPriceText(state.Service) + "\n" + safe
				}
				if draftValidationFailure(safe, draft.Times, nil) == "" {
					turn.Reply = safe
					addEvent("conversation-ux", "ok", draft.Action, time.Now()).Detail = slotOfferSpecPath + " · flexible_offer_heading"
					if detailed {
						traceLog.data(state.Options, turn.Reply)
					}
					return
				}
			}
			if draft.Action == "ask_service" && ctx.Err() == nil {
				prompt := "recovery_ask_service"
				if state.RequestedService != "" && state.Intent == "intent_booking_create" {
					prompt = "clarify_visit_services"
				}
				if resolution != nil && resolution.Action != "ask_service" {
					prompt = "recovery_service_match"
				}
				state.clearOffer()
				turn.Reply = botPrompt(prompt)
				addEvent("conversation-ux", "ok", draft.Action, time.Now()).Detail = prompt
				if detailed {
					traceLog.data(draft.Action, turn.Reply)
				}
				return
			}
			turn.DraftFailed = true
			if failureAction("draft_invalid_or_unavailable") == "restore_state" {
				version := state.Version
				*state = original
				state.Version, state.SpecsVersion = version, botSpecsVersion
			}
			return
		}
		if draft.Action == "offer_slots" && len(state.Options)>0 && state.OfferID==trace {
			slot:=state.Options[0]
			staff:=offerStaff[proposalKey{slot.BranchID,slot.ServiceID}]
			if len(staff)>0 {
				if slices.ContainsFunc(state.Options,func(other BookingSlot) bool {return other.MasterID!=slot.MasterID}) {
					reply=(botFlexibleInput{}).optionsText(botPrompt("flexible_offer_heading"),state.Options,[]botFlexibleBranch{{Branch:state.Branch,Service:state.Service,Masters:staff}})
					if draft.DiscussPrice {reply=catalogPriceText(state.Service)+"\n"+reply}
				} else if name := offerMasterName(state.Service, staff, slot.MasterID); name != "" && !strings.Contains(serviceKey(reply), serviceKey(name)) {
					scope:=renderBotPrompt("range_scope","{branch}",bookingBranchAddress(state.Branch),"{service}",state.Service.Name)
					reply=renderBotPrompt("range_master","{scope}",scope,"{master}",name)+"\n"+reply
				}
			}
		}
		turn.Reply = reply
		addEvent("conversation-ux", "ok", draft.Action, start)
		if detailed {
			traceLog.data(draft, reply)
		}
	}()
	handoff := func(reason string) {
		dispatch("Запускаю Handoff", debugReasons[reason])
		state.Handoff = &botHandoff{reason, renderBotPrompt("handoff_summary", "{intent}", state.Intent, "{step}", state.Step, "{branch}", state.Branch.Name, "{service}", state.Service.Name, "{date}", state.Date), slices.Clone(state.Pending), ""}
		state.Step, state.Mode = "handoff", "test_handoff"
		draft.Action = "test_handoff"
		addEvent("handoff", "requested", reason, time.Now())
	}
	fail := func(reason string) {
		action := failureAction(reason)
		if strings.HasSuffix(reason, "_output_invalid") {
			state.clearOffer()
			if action != "handoff" {
				recoveryPrompt = "recovery_" + action
			}
		}
		switch action {
		case "ask_branch", "ask_service", "ask_master", "ask_date":
			draft.Action = action
			if action == "ask_service" {
				state.Service, state.Master, state.FlexibleBooking = BookingService{}, BookingMaster{}, nil
			} else if action == "ask_master" {
				state.Master = BookingMaster{}
			}
		case "clarify_intent":
			version := state.Version
			*state = original
			state.Version, state.SpecsVersion, state.Mode = version, botSpecsVersion, "draft_only"
			state.clearOffer()
			state.Step, state.Pending = "", nil
			draft.Action = "clarify_intent"
		default:
			handoff(reason)
		}
	}
	defer func() {
		if ctx.Err() != nil {
			turn.State = original
			return
		}
		if draft.Action == "offer_slots" && state.OfferID == trace && state.Handoff == nil {
			rangeReply = turn.verified.render(state, proposals)
			if rangeReply != "" {
				if turn.verified.prepareConfirmation(state) {
					draft.Action = "ask_confirmation"
				}
				turn.Reply = rangeReply
				addEvent("conversation-ux", "ok", draft.Action, time.Now()).Detail = slotOfferSpecPath + " · range_row"
				if detailed { traceLog.data(state.Options, rangeReply) }
				turn.verified = verifiedOffer{}
			}
		}
		if state.Intent == "intent_booking_create" && state.Handoff == nil && draft.Action != "no_reply" {
			source := bookingContactSource(ctx, state)
			draft.BookingPhoneKnown = source != ""
			if state.Selected != nil && state.OfferID != "" {
				turn.BookingContactSource = source
			}
			if _, live := ctx.Value(draftJobKey{}).(*draftJob); live && draft.Action == "confirmed_in_test_only" && state.Selected != nil {
				key := "booking_contact_check"
				switch source {
				case "umnico":
					key = "booking_contact_ready"
				case "confirmed":
					key = "booking_contact_confirmed"
				case "message", "dialog_history":
					key = "booking_contact_explicit"
				}
				handoff("booking_contact")
				state.Handoff.Summary = botPrompt(key) + " " + visitDetails(state.Branch, state.Selected.StartAt, state.Master.Name, []BookingService{state.Service})
			}
		}
		decision := addEvent("orchestrator", state.Mode, draft.Action, started)
		decision.Why = botActionReasons[draft.Action]
		if draft.Action == "no_reply" {
			version := state.Version
			*state = original
			state.Version = version
			return
		}
		if bundle := activeSpecBundle; bundle != nil {
			if step, exists := bundle.bookingSteps[draft.Action]; exists {
				state.Step = step
				state.Pending = []string{step}
				if draft.Action == "confirmed_in_test_only" {
					state.Pending = nil
				}
				decision.Detail = draftBookingStepsRuleID + "." + draft.Action + " = " + step
			}
		}
		state.ExpectedAnswerFor = ""
		if bundle := activeSpecBundle; bundle != nil {
			switch draft.Action {
			case "offer_slots", "clarify_slot":
				if len(state.Options) > 1 && (rangeReply != "" || previous.ExpectedAnswerFor == bundle.expectedAnswerByMissing["missing_time"] && state.OfferID == previous.OfferID) {
					state.ExpectedAnswerFor = bundle.expectedAnswerByMissing["missing_time"]
				}
			case "ask_service", "ask_branch", "ask_date", "ask_master":
				key := "missing_" + strings.TrimPrefix(draft.Action, "ask_")
				state.ExpectedAnswerFor = bundle.expectedAnswerByMissing[key]
				decision.Detail += " · " + nextQuestionRuleID + "." + key + " = " + state.ExpectedAnswerFor
			}
		}
		if draft.Action == "offer_slots" && activeSpecBundle != nil {
			decision.Detail += fmt.Sprintf(" · %s = %d", slotOfferLimitRuleID, botSlotOfferLimit())
		}
		if detailed {
			if turn.Reply != "" {
				traceLog.data(traceParameters(*state), turn.Reply)
			} else {
				traceLog.data(traceParameters(*state), draft.Action)
			}
			decision.Detail += fmt.Sprintf(" Шаг: %s → %s · версия %d",
				botStepForDebug(previous.Step), botStepForDebug(state.Step), state.Version)
		}
	}()
	if previous.Handoff != nil {
		addEvent("orchestrator-start", "ok", "handoff_already_active", started)
		state.Step, state.Mode = "handoff", "test_handoff"
		draft.Action = "awaiting_operator"
		return turn
	}
	if botPattern("payment_report_handoff").MatchString(strings.TrimSpace(message)) {
		state.clearOffer()
		state.Intent, turn.Intent = "handoff", "handoff"
		state.Pending = nil
		addEvent("orchestrator-route", "ok", "handoff", started).Detail = routerSpecPath + " · bot_language.patterns.payment_report_handoff"
		handoff("payment_report")
		state.Handoff.Summary = botPrompt("payment_report_summary")
		return turn
	}
	if previous.Step == "appointment_phone_check" && previous.Intent == "intent_appointment_check" {
		switch {
		case botPattern("appointment_phone_yes").MatchString(message):
			handoff(previous.Intent)
			return turn
		case botPattern("appointment_phone_no").MatchString(message):
			state.Step, state.Pending = "appointment_identity", []string{"phone"}
			draft.Action = "ask_appointment_phone"
			turn.Reply = botPrompt("appointment_phone_question")
			return turn
		}
	}
	var snapshot memoryResult
	memoryIndex := -1
	req, useMemory := ctx.Value(memoryRequestKey{}).(memoryRequest)
	extractor, supportsMemory := model.(memoryExtractor)
	if useMemory && supportsMemory {
		start := time.Now()
		memoryCtx, cancel := context.WithTimeout(ctx, time.Duration(activeSpecBundle.modelLimits.TurnComponentTimeoutSeconds)*time.Second)
		memory, err := req.resolve(memoryCtx, extractor, &turn)
		cancel()
		greetingAt, historyLoaded = memory.greetingAt, memory.historyLoaded
		if historyLoaded {
			ctx = context.WithValue(ctx, dialogPreviewContextKey{}, memory.Recent)
			ctx = memory.withHistory(ctx)
			if req.key.Provider == "umnico" {
				turn.HistoryContext = memoryReport(memory)
				turn.HistoryContext.MemoryLoaded = err == nil
			}
		}
		if err != nil {
			reason := memoryFailureReason(err)
			event := addEvent("conversation-memory", "error", reason, start)
			event.Detail = reason
			if len(memory.Prior) > 0 {
				ctx = context.WithValue(ctx, priorMemoryKey{}, memory.Prior)
				event.Detail += " · предыдущие предпочтения переданы как контекст"
				traceLog.data(map[string]any{"PriorPreferences": memory.Prior}, nil)
			}
		} else {
			ctx = context.WithValue(ctx, memoryFactsKey{}, memory.After)
			greetingName = memory.After["ClientFirstName"].Value
			reason := "Использованы сохранённые параметры"
			if memory.Processed > 0 {
				reason = "Обновлены параметры диалога"
			}
			event := addEvent("conversation-memory", "ok", reason, start)
			event.Detail = fmt.Sprintf("Новых сообщений: %d · параметров: %d", memory.Processed, len(memory.After))
			snapshot, memoryIndex = memory, len(turn.Events)-1
			traceLog.memory(memory)
		}
	}
	if batch.count > 1 {
		ctx = batch.trimHistory(ctx)
	}
	contextEvent := addEvent("orchestrator-start", "ok", "prepare_context", started)
	contextEvent.Why = "Учесть историю и текущий шаг"
	if detailed {
		history, _ := ctx.Value(dialogPreviewContextKey{}).([]dialogPreviewLine)
		traceLog.data(map[string]any{"Сообщение": message, "История": history}, traceParameters(previous))
		contextEvent.Detail = fmt.Sprintf("Шаг: %s · сообщений из истории: %d",
			botStepForDebug(previous.Step), len(history))
	}
	if ordinal := offeredOrdinal(message); ordinal > 0 && previous.Intent == "intent_booking_create" &&
		previous.Step == "slot" && previous.Selected == nil && previous.OfferID != "" && previous.ConfirmedOfferID == "" && len(previous.Options)>1 {
		turn.Intent = previous.Intent
		start := time.Now()
		if reason := pickOrdinal(ctx, booking, state, ordinal, now); reason != "" {
			addEvent("slot-search", "error", reason, start)
			fail(reason)
		} else if state.Selected == nil {
			state.clearOffer()
			draft.Action, turn.Reply = "clarify_slot", botPrompt("alternative_expired")
			addEvent("slot-search","ok","alternative_expired",start)
		} else {
			state.OfferID, state.OfferAt = trace, now
			draft.Action, draft.Master = "ask_confirmation", state.Master.Name
			draft.Times = []string{state.PreferredTime}
			addEvent("slot-search","ok","current_offer_rechecked",start).Detail = fmt.Sprintf("Вариант %d", ordinal)
		}
		return turn
	}
	dispatch("Вызываю Router", "Определить все вопросы клиента")
	decide := func(checkpoint string, facts map[string]bool) string {
		rule := selectBookingDecision(activeSpecBundle.bookingDecisions[checkpoint], facts)
		event := addEvent("orchestrator-route", "ok", rule.Action, time.Now())
		event.Detail = draftBookingDecisionsRuleID + "." + checkpoint + " · " + rule.ID
		event.Checkpoint = checkpoint
		if detailed {
			traceLog.decision(checkpoint, facts, rule)
		}
		return rule.Action
	}
	rankServices := func(in botModelInput, d *botDecision) {
		started := time.Now()
		if in.State.MasterLevel != "" {
			d.CandidateIDs = servicesAtLevel(in.Services, d.CandidateIDs, in.State.MasterLevel)
			if len(d.CandidateIDs) == 1 {
				d.ServiceID = d.CandidateIDs[0]
				state.rememberProposal(in, d.ServiceID, proposals)
				return
			}
		}
		id, ranks, readErr := activeSpecBundle.baseServices.Popularity.choose(ctx, booking, in, d.CandidateIDs)
		reason, status := "Нужно уточнить услугу", "ok"
		if readErr != nil {
			reason, status = "Не удалось проверить популярность · "+safeCause(readErr), "error"
		} else if id != 0 {
			reason = "Выбрана услуга по популярности · подтвердить с клиентом"
			state.rememberProposal(in, id, proposals)
		}
		d.ServiceID, d.ServiceAmbiguous = id, id == 0
		ev := addEvent("service-popularity", status, reason, started)
		ev.Detail = servicePolicyPath + " · bot_base_services.popularity"
		if detailed {
			traceLog.data(map[string]any{"Филиал": in.State.Branch.Name, "Кандидаты": d.CandidateIDs}, map[string]any{"Статистика": ranks, "ServiceID": id})
		}
	}
	absentBranches := make(map[int64]bool)
	if question := previous.groupedTimeQuestion(message, now); question != "" {
		turn.Intent, turn.Reply, draft.Action = previous.Intent, question, "clarify_slot"
		addEvent("conversation-ux", "ok", draft.Action, time.Now()).Detail = slotOfferSpecPath + " · range_choose_time"
		return turn
	}
	consent := previous.Intent == "intent_booking_create" && previous.Step == "confirmation" &&
		previous.Selected != nil && previous.OfferID != "" && previous.ConfirmedOfferID == "" &&
		previous.Handoff == nil && !now.Before(previous.OfferAt) && now.Sub(previous.OfferAt) <= botOfferTTL() &&
		botPattern("booking_consent").MatchString(strings.TrimSpace(message))
	route := func(in botModelInput, instruction, component, stage string) (botDecision, error) {
		if consent && (component == "router" || instruction == botBranchInstruction) {
			addEvent(component, "ok", "booking_consent", time.Now()).Detail = routerSpecPath + " · bot_language.patterns.booking_consent"
			return botDecision{Intent: previous.Intent, Confirm: true}, nil
		}
		if instruction == botServiceInstruction && stage == "service_parameters_checked" {
			started := time.Now()
			if p := state.ProfileSuggestion; p != nil && !p.Awaiting && p.BranchID == in.State.Branch.ID && len(p.Services) > 0 {
				for _, item := range in.Services {
					if item.ID == p.Services[0].ServiceID && item.Name == p.title() {
						if in.State.RequestedMaster != "" && len(p.Services)==1 {
							filtered, err := filterMasterMenu(ctx,booking,in)
							if err != nil {
								addEvent("master-directory-read","error","masters_unavailable",started)
								fail("masters_unavailable")
								return botDecision{},err
							}
							if !slices.ContainsFunc(filtered.Services,func(s BookingService) bool { return s.ID==item.ID }) {
								break
							}
							in=filtered
						}
						state.rememberProposal(in, item.ID, proposals)
						addEvent("booking-extraction", "ok", stage, started).Detail = "client_profile · catalog_verified"
						return botDecision{Intent:state.Intent, ServiceID:item.ID}, nil
					}
				}
				state.ProfileSuggestion = nil
				serviceQuestion = botPrompt("profile_unavailable")
				return botDecision{Intent:state.Intent, ServiceAmbiguous:true}, nil
			}
			// A choice from the previous offer must still match both identifiers
			// and the current catalog title. Do not rank it again.
			for _, pending := range previous.ProposedServices {
				if pending.BranchID != in.State.Branch.ID || pending.ServiceID != in.State.Service.ID || in.State.MasterLevel != "" {
					continue
				}
				if slices.ContainsFunc(in.Services, func(s BookingService) bool {
					return s.ID == pending.ServiceID && s.Name == pending.Name
				}) {
					event := addEvent("booking-extraction", "ok", stage, started)
					event.Detail = servicePolicyPath + " · accepted_service"
					if slices.Contains(in.State.ProposedServices, pending) {
						state.rememberProposal(in, pending.ServiceID, proposals)
						event.Detail = servicePolicyPath + " · proposed_service"
					}
					return botDecision{Intent: state.Intent, ServiceID: pending.ServiceID}, nil
				}
				state.ProposedServices = nil
				addEvent("booking-extraction", "ok", "base_service_ambiguous", started).Detail = servicePolicyPath + " · proposal_unavailable"
				return botDecision{Intent: state.Intent, ServiceAmbiguous: true}, nil
			}
			if selection, changed := savedTierChange(in); changed {
				selection.Intent = state.Intent
				addEvent("booking-extraction", "ok", "service_parameters_checked", started).Detail = servicePolicyPath + " · bot_base_services · by_level"
				return selection, nil
			}
			serviceInput, err := activeSpecBundle.baseServices.forMaster(ctx, booking, in)
			if err != nil {
				addEvent("master-directory-read", "error", "masters_unavailable", started)
				fail("masters_unavailable")
				return botDecision{}, err
			}
			policy := activeSpecBundle.baseServices
			rule, id, matched := policy.resolve(serviceInput)
			if _, base := policy.baseRuleIndex(in); !base && policy.family(in.State.RequestedService) != nil && in.State.RequestedMaster != "" {
				serviceInput, err = filterMasterMenu(ctx, booking, in)
				if err != nil {
					addEvent("master-directory-read", "error", "masters_unavailable", started)
					fail("masters_unavailable")
					return botDecision{}, err
				}
			}
			broadIDs, broad := policy.broadIDs(serviceInput)
			if len(broadIDs)==1 && !matched && slices.ContainsFunc(serviceInput.Services,func(s BookingService) bool {
				return s.ID==broadIDs[0] && serviceKey(s.Name)==serviceKey(serviceInput.State.RequestedService)
			}) {
				// An exact catalogue title needs no inferred variant or proposal.
				broad = false
			}
			if broad && len(broadIDs) > 0 {
				matched, id = true, 0
			}
			if matched {
				selection := botDecision{Intent: state.Intent, ServiceID: id}
				var ids []int64
				if id == 0 && in.State.Intent == "intent_booking_create" {
					ids = rule.fallbackIDs(serviceInput)
					if broad {
						ids = broadIDs
					}
					_, check := activeSpecBundle.baseServices.availabilityRule(ctx, in.State)
					switch decide("base_service_fallback", map[string]bool{
						"service_absent_in_branch": len(ids)==0 && check && !rule.offered(in.Services, serviceInput.State.RequestedService),
						"single_variant": len(ids) == 1,
						"multiple_variants": len(ids) > 1,
						"ranking_enabled": activeSpecBundle.baseServices.Popularity.Enabled,
					}) {
					case "offer_other_branches":
						absentBranches[in.State.Branch.ID] = true
					case "use_single_variant":
						selection.ServiceID = ids[0]
						if broad || len(rule.RankedNames) != 0 {
							state.rememberProposal(serviceInput, ids[0], proposals)
						}
					case "rank_variants":
						selection.CandidateIDs = ids
						rankServices(serviceInput, &selection)
					}
				}
				id = selection.ServiceID
				selection.ServiceAmbiguous = id == 0 && !absentBranches[in.State.Branch.ID]
				reason := "base_service_selected"
				if absentBranches[in.State.Branch.ID] {
					reason = "base_service_absent"
				} else if id == 0 {
					reason = "base_service_ambiguous"
					serviceQuestion = serviceOptions(serviceInput, ids, rule.Question)
				}
				event := addEvent("booking-extraction", "ok", reason, time.Now())
				event.Detail = servicePolicyPath + " · bot_base_services · " + rule.ID
				event.Why = "Сопоставить базовую услугу и доступные варианты с каталогом филиала"
				if detailed {
					traceLog.data(map[string]any{"Филиал": in.State.Branch.Name, "Запрос": in.State.RequestedService,
						"Уровень": serviceInput.State.MasterLevel, "Искомое название": rule.target(serviceInput.State.MasterLevel)},
						map[string]any{"ServiceID": id, "Нужно уточнение": selection.ServiceAmbiguous, "Кандидаты после фильтра":ids})
				}
				return selection, nil
			}
		}
		modelCtx, cancel := context.WithTimeout(ctx, time.Duration(activeSpecBundle.modelLimits.TurnComponentTimeoutSeconds)*time.Second)
		defer cancel()
		start := time.Now()
		var d botDecision
		var usage botUsage
		var err error
		if component == "router" {
			d, usage, err = model.Route(modelCtx, instruction, in)
		} else {
			d, usage, err = model.Extract(modelCtx, instruction, in)
			d.Intent = state.Intent
			if in.State.Intent == "intent_consultation" || instruction == botBranchInformationInstruction || instruction == botPromoInstruction || instruction == botComplaintInstruction || instruction == botAppointmentInstruction {
				d.Intent = in.State.Intent
			}
		}
		turn.Usage.add(usage)
		failureCode := ""
		if err != nil {
			failureCode = botModelFailureCode(err)
		}
		dateSource := ""
		if err == nil && (instruction == botBranchInstruction || instruction == botTimingInstruction) {
			if instruction == botBranchInstruction {
				normalizeAvailability(in, &d)
			}
			err = expandBotMonth(&d)
			if err != nil {
				failureCode = "invalid_calendar_period"
			}
			if err == nil && d.DateNeedsClarification && d.Date == "" && d.DateFrom == "" && d.DateTo == "" && !d.Nearest {
				dateSource = resolveBotDay(ctx, in, &d, decide)
			}
		}
		if err == nil {
			if d.MasterLevel != "" {
				d.MasterLevel = normalizeMemoryValue("Level", d.MasterLevel)
				if d.MasterLevel == activeSpecBundle.language.AnyLevel {
					d.MasterLevel, d.LevelRequired = "", false
					d.AnyMaster = d.RequestedMaster == "" && d.MasterID == 0
				}
			}
			err = botValidate(in, d)
			if err != nil {
				failureCode = err.Error()
			}
		}
		if err == nil && instruction == botServiceInstruction && stage == "service_parameters_checked" &&
			d.ServiceID > 0 && in.State.MasterLevel != "" {
			// A detailed request can bypass the base phrase lookup. Treat the
			// model's ID as a family match and enforce the level in this branch.
			matched := in
			matched.State.Service.ID = d.ServiceID
			if corrected, changed := savedTierChange(matched); changed && (corrected.ServiceID != 0 || corrected.ServiceAmbiguous) {
				d.ServiceID, d.ServiceAmbiguous = corrected.ServiceID, corrected.ServiceAmbiguous
			}
		}
		if err != nil {
			reason := botFailureReason(component, stage, failureCode)
			event := addEvent(component, "error", reason, start)
			event.Detail = stage + " · " + failureCode
			if detailed {
				traceLog.data(traceParameters(in.State), map[string]any{"Отклонено": failureCode})
			}
			// Complaint triage has its own mandatory escalation policy.
			if instruction != botComplaintInstruction {
				fail(reason)
			}
			return botDecision{}, err
		}
		if stage == "" {
			stage = d.Intent
		}
		event := addEvent(component, "ok", stage, start)
		if detailed {
			traceLog.data(traceParameters(in.State), traceDecisionFields(d))
		}
		if modules := activeSpecBundle.normalizationSpecs[instruction]; len(modules) > 0 {
			event.Detail = strings.Join(modules, ", ") + " · prompt_behavior.rules · " + routerOutboundContextRuleID
		}
		if instruction == botServiceInstruction && d.Match != nil {
			status := d.Match.MatchStatus
			// A remembered request cannot be treated as missing solely because no ID was returned.
			if status == "not_specified" && in.State.RequestedService != "" {
				status = "not_found"
			}
			matchAction := decide("service_match", map[string]bool{status: true})
			switch matchAction {
			case "clarify_service_parameter", "explain_related_services", "service_not_found", "ask_service":
				d.ServiceAmbiguous = true
				resolution = d.Match.resolution(in, matchAction)
				serviceQuestion = ""
			case "present_service_options":
				if in.State.Intent == "intent_booking_create" {
					filtered, filterErr := filterMasterMenu(ctx, booking, in)
					if filterErr != nil {
						addEvent("master-directory-read", "error", "masters_unavailable", start)
						fail("masters_unavailable")
						return botDecision{}, filterErr
					}
					d.ServiceAmbiguous = true
					serviceQuestion = serviceOptions(filtered, d.CandidateIDs, "")
					if serviceQuestion == "" {
						resolution = d.Match.resolution(in, decide("service_match", map[string]bool{"not_found": true}))
					}
				}
			}
			return d, nil
		}
		if instruction == botServiceInstruction && stage == "service_parameters_checked" && d.ServiceID == 0 && len(d.CandidateIDs) > 0 && in.State.Intent == "intent_booking_create" && in.State.Service.ID == 0 {
			filtered, filterErr := filterMasterMenu(ctx,booking,in)
			if filterErr != nil {
				addEvent("master-directory-read","error","masters_unavailable",start)
				fail("masters_unavailable")
				return botDecision{},filterErr
			}
			d.CandidateIDs = slices.DeleteFunc(slices.Clone(d.CandidateIDs),func(id int64) bool {
				return !slices.ContainsFunc(filtered.Services,func(s BookingService) bool { return s.ID == id })
			})
			if len(d.CandidateIDs)==1 && !d.ServiceAmbiguous && filtered.State.MasterLevel=="" {
				d.ServiceID=d.CandidateIDs[0]
				state.rememberProposal(filtered,d.ServiceID,proposals)
			} else {
				rankServices(filtered, &d)
			}
			if d.ServiceID==0 {
				serviceQuestion=serviceOptions(filtered,d.CandidateIDs,"")
			}
		}
		if dateSource != "" {
			value := d.Date + d.DateFrom + d.DateTo
			dispatch("Определяю календарную дату "+value, dateSource)
		}
		return d, nil
	}
	in = botModelInput{Message: message, Now: now, State: previous}
	instruction := botPrompt(botRouterInstruction)
	if previous.Step == "cancel_choice" && previous.Intent == "intent_booking_cancel" {
		instruction += "\n" + botPrompt("cancel_reply")
	}
	if bundle := activeSpecBundle; bundle != nil {
		instruction += "\n" + strings.Join(bundle.outboundContextRules, "\n") + "\n" + bundle.routerExpectedAnswerRule +
			" " + botPrompt("ambiguous_relation")
		event := addEvent("orchestrator-route", "ok", "router_spec_rule", time.Now())
		event.Detail = routerExpectedAnswerRuleID + " · " + routerOutboundContextRuleID
	}
	d, err := route(in, instruction, "router", "")
	if err != nil {
		return turn
	}
	recentHistory, _ := ctx.Value(dialogPreviewContextKey{}).([]dialogPreviewLine)
	if correction := activeSpecBundle.language.correctRoute(&d, previous, message, recentHistory...); correction != "" {
		reason := map[string]string{
			"replacement_days": "Перенос записи между двумя датами",
			"assigned_master": "Вопрос о назначенном мастере",
			"existing_service_change": "Изменение услуги в существующей записи",
			"optional_close": "Клиент отказался только от дополнения к согласованной услуге",
			"explicit_decline": "Явный отказ от подбора",
			"price_only": "Вопрос только о цене",
		}[correction]
		addEvent("orchestrator-route", "ok", reason, time.Now()).Detail = routerSpecPath + " · bot_language.route_corrections." + correction
	}
	if previous.Intent=="intent_booking_create" && previous.RequestedService!="" && previous.Selected==nil &&
		previous.ConfirmedOfferID=="" && !d.PriceOnly && activeSpecBundle.dialogPolicy.Choices.browse.MatchString(message) &&
		(d.Intent=="intent_consultation"||d.Intent=="intent_booking_create") {
		d.Intent,d.NewBooking="intent_booking_create",false
		d.Secondary=slices.DeleteFunc(slices.Clone(d.Secondary),func(v string)bool{return v=="intent_consultation"})
	}
	turn.Intent = d.Intent
	if d.Intent == "intent_booking_create" && (d.NewBooking || previous.ConfirmedOfferID != "") {
		previous = botState{Version: original.Version}
		*state = botState{Version: state.Version, SpecsVersion: botSpecsVersion, Mode: "draft_only"}
		in.State = previous
		// Shared preferences survive switching tasks. Old offers and confirmations do not.
		if !useMemory || ctx.Value(memoryFactsKey{}) != nil {
			ctx = context.WithValue(ctx, dialogPreviewContextKey{}, []dialogPreviewLine(nil))
		}
		addEvent("orchestrator-route", "ok", "new_booking_task", time.Now())
	}
	if slices.Contains([]string{"intent_booking_create", "intent_consultation", "intent_branch_hours", "intent_promo_welcome"}, d.Intent) {
		for _, rule := range []struct{ pattern, intent string }{
			{"extra_service_facts", "intent_consultation"},
			{"extra_branch_facts", "intent_branch_hours"},
		} {
			if d.Intent != rule.intent && !slices.Contains(d.Secondary, rule.intent) && botPattern(rule.pattern).MatchString(message) {
				d.Secondary = append(slices.Clone(d.Secondary), rule.intent)
				addEvent("orchestrator-route", "ok", "secondary_question_restored", time.Now()).Detail = routerSpecPath + " · " + rule.pattern
			}
		}
	}
	secondary := d.Secondary
	priceOnly := d.PriceOnly
	action := activeSpecBundle.intentActions[d.Intent]
	event := addEvent("orchestrator-route", "ok", "draft_intent_transition", time.Now())
	event.Detail = draftIntentActionsRuleID + "." + d.Intent + " = " + action
	if detailed {
		traceLog.data(d.Intent, action)
	}
	routingNow := func(branch BookingBranch) time.Time {
		return bookingLocalTime(now, branch)
	}
	if previous.Intent == "intent_booking_create" && (action == "read_promo_information" || action == "read_branch_information" || action == "read_service_information") {
		// Side questions must not replace the active branch or selected slot.
		defer func() {
			if state.Handoff == nil && ctx.Err() == nil && turn.Reply != "" {
				version := state.Version
				*state = previous
				state.Version = version
			}
		}()
	}
	// Consultation IDs belong to the combined catalog, never to the booking state.
	consult := func(in botModelInput, scope []int64) (string, string) {
		branches := in.Branches
		in.State.Intent = "intent_consultation"
		query, err := route(in, botServiceInformationInstruction, "booking-extraction", "consultation_scope_checked")
		if err != nil {
			return "", ""
		}
		info := query.Consultation
		in.State.MasterLevel = query.MasterLevel
		in.State.LevelRequired = false
		if priceOnly {
			info.PriceRequested = true
		}
		turn.questionFacts("intent_consultation", info.PriceRequested, "Стоимость", info.DurationRequested, "длительность")
		if decide("consultation_scope", map[string]bool{
			"requires_human": info.RequiresHuman,
			"no_catalog_fact_requested": !info.PriceRequested && !info.DurationRequested,
		}) == "handoff" {
			handoff(in.State.Intent)
			return "", ""
		}
		if len(query.BranchIDs) == 0 && len(scope) > 0 {
			query.BranchIDs = scope
		}
		if *activeSpecBundle.dialogPolicy.ConsultationBooking && !previous.BranchFromVisit {
			useBookingBranch(&query, previous, branches)
		}
		if *activeSpecBundle.dialogPolicy.ConsultationMemory && len(query.BranchIDs) == 0 {
			if id, _ := rememberedBranch(ctx, branches); id != 0 {
				query.BranchIDs = []int64{id}
			}
		}
		var catalog consultationCatalog
		for _, branch := range branches {
			if len(query.BranchIDs) > 0 && !slices.Contains(query.BranchIDs, branch.ID) {
				continue
			}
			catalogStart := time.Now()
			dispatch("Запрашиваю каталог услуг", "Проверить цену и длительность в филиале "+shortBranchName(branch.Name))
			services, err := booking.GetServices(ctx, branch.ID)
			if err != nil {
				addEvent("service-catalog-read", "error", "catalog_unavailable", catalogStart)
				fail("catalog_unavailable")
				return "", ""
			}
			addEvent("service-catalog-read", "ok", "branch_catalog", catalogStart)
			traceCatalog(ctx, branch.ID, services)
			consultedMenus[branch.ID] = services
			catalog.add(branch, services)
		}
		in.Services = catalog.options
		in.State.Branch, in.State.Service = BookingBranch{}, BookingService{}
		if len(catalog.branches) == 1 {
			in.State.Branch = catalog.branches[0]
			if previous.Branch.ID == in.State.Branch.ID && previous.RequestedService == in.State.RequestedService && previous.MasterLevel == query.MasterLevel && previous.OfferTier == "" {
				in.State.Service = previous.Service
			}
		}
		if in.State.RequestedService == "" {
			facts, _ := ctx.Value(memoryFactsKey{}).(conversationFacts)
			in.State.RequestedService = facts["Service"].Value
		}
		match, err := route(in, botServiceInstruction, "booking-extraction", "consultation_service_checked")
		if err != nil {
			return "", ""
		}
		if match.ServiceAmbiguous {
			draft.Action = "ask_service"
			return "", ""
		}
		ids := match.CandidateIDs
		if match.ServiceID != 0 {
			ids = []int64{match.ServiceID}
		}
		if query.MasterLevel != "" {
			ids = servicesAtLevel(catalog.options, ids, query.MasterLevel)
			if len(ids) == 0 && match.Match != nil {
				resolution = match.Match.resolution(in, decide("service_match", map[string]bool{"not_found": true}))
				draft.Action = "ask_service"
				return "", ""
			}
		}
		lines, missingPrice, missingDuration := catalog.lines(ids, info)
		if j := currentJudge(ctx); j != nil {
			j.Prices = lines
		}
		switch decide("consultation_facts", map[string]bool{
			"service_unresolved": len(ids) == 0,
			"price_requested": info.PriceRequested,
			"price_missing": missingPrice,
			"duration_requested": info.DurationRequested,
			"duration_missing": missingDuration,
		}) {
		case "handoff":
			handoff(in.State.Intent)
		case "ask_service":
			draft.Action = "ask_service"
		case "answer_service_information":
			replyAction := "answer_service_information"
			if info.PriceRequested && !info.DurationRequested {
				replyAction = "answer_price"
			}
			if info.EligibilityRequested {
				lines = append(lines, botPrompt("eligibility_note"))
			}
			reply := strings.Join(lines, "\n")
			addEvent("conversation-ux", "ok", replyAction, time.Now())
			if detailed {
				traceLog.data(ids, reply)
			}
			return reply, replyAction
		}
		return "", ""
	}
	// Share the verified directory across questions without changing the primary task.
	var directory []BookingBranch
	information := func(intent string, in botModelInput) (string, string) {
		kind := activeSpecBundle.intentActions[intent]
		in.State.Intent = intent
		switch kind {
		case "read_promo_information":
			dispatch("Уточняю вид запроса об акции", "Отличить общие условия Welcome от персонального предложения")
			query, err := route(in, botPromoInstruction, "booking-extraction", "promo_scope_checked")
			if err != nil {
				return "", ""
			}
			if decide("promo_information", map[string]bool{"general_welcome_question": query.GeneralWelcomeQuestion}) == "explain_general_welcome" {
				return botPrompt("welcome_explanation"), "explain_general_welcome"
			} else {
				handoff(intent)
			}
			return "", ""
		case "read_service_information":
			if attached, _ := ctx.Value(botAttachmentContextKey{}).(bool); attached {
				handoff("consultation_media_requires_human_assessment_mvp")
				return "", ""
			}
		case "read_branch_information":
		default:
			// Never execute an additional appointment operation implicitly.
			handoff(intent)
			return "", ""
		}
		if directory == nil {
			catalogStart := time.Now()
			dispatch("Запрашиваю справочник филиалов", "Определить область справочного запроса")
			branches, err := booking.GetBranches(ctx)
			if err != nil {
				addEvent("branch-directory-read", "error", "branch_lookup_failed", catalogStart)
				fail("branch_lookup_failed")
				return "", ""
			}
			if len(branches) == 0 {
				addEvent("branch-directory-read", "empty", "branch_not_configured", catalogStart)
				fail("branch_not_configured")
				return "", ""
			}
			addEvent("branch-directory-read", "ok", "tenant_catalog", catalogStart)
			traceLog.catalogBranches(branches)
			directory = branches
		}
		branches := directory
		in.Branches = branches
		if kind == "read_service_information" {
			return consult(in, nil)
		}
		in.State.Intent = intent
		dispatch("Вызываю нормализацию справочного запроса", "Определить филиал и запрошенные данные")
		query, err := route(in, botBranchInformationInstruction, "booking-extraction", "branch_information_checked")
		if err != nil {
			return "", ""
		}
		info := query.BranchInformation
		turn.questionFacts(intent, info.AddressRequested, "Адрес", info.HoursRequested, "график")
		if !info.AllBranches {
			useBookingBranch(&query, previous, branches)
		}
		lines := make([]string, 0, len(branches))
		unavailable := false
		for _, branch := range branches {
			if !info.AllBranches && !slices.Contains(query.BranchIDs, branch.ID) {
				continue
			}
			address, hours := branch.Address, branch.Hours
			unavailable = unavailable || (info.AddressRequested && address == "") || (info.HoursRequested && hours == "")
			parts := []string{shortBranchName(branch.Name)}
			if info.AddressRequested {
				parts = append(parts, address)
			}
			if info.HoursRequested {
				parts = append(parts, hours)
			}
			lines = append(lines, strings.Join(parts, " — "))
		}
		switch decide("branch_information", map[string]bool{
			"special_schedule_or_access_issue": info.SpecialScheduleOrAccessIssue,
			"no_matching_branches": len(lines) == 0,
			"no_branch_fact_requested": !info.AddressRequested && !info.HoursRequested,
			"facts_unavailable": unavailable,
		}) {
		case "handoff":
			handoff("intent_branch_hours")
		case "clarify_intent":
			draft.Action = "clarify_intent"
		case "answer_branch_information":
			return strings.Join(lines, "\n"), "answer_branch_information"
		}
		return "", ""
	}

	if len(secondary) != 0 || batch.count > 1 {
		for _, intent := range append([]string{d.Intent}, secondary...) {
			turn.Questions = append(turn.Questions, questionBranch{Intent: intent, Result: "pending"})
		}
	}
	// A complaint or explicit escalation takes priority over all read tasks.
	for _, intent := range secondary {
		if k := activeSpecBundle.intentActions[intent]; k == "triage_complaint" || k == "handoff" {
			handoff(intent)
			return turn
		}
	}
	var deferredReason string
	for i, intent := range secondary {
		if action == "handoff" || action == "triage_complaint" || action == "no_reply" {
			break
		}
		if action == "start_booking" && activeSpecBundle.intentActions[intent] == "read_service_information" {
			continue // Use the normalized booking scope and shared service catalog below.
		}
		before, beforeAction := *state, draft.Action
		reply, _ := information(intent, in)
		if reply == "" {
			turn.Questions[i+1].Result = "blocked"
			if h := state.Handoff; h != nil && slices.Contains(activeSpecBundle.replies.Allowed, h.Reason) {
				deferredReason = h.Reason
				*state, draft.Action = before, beforeAction
				continue
			}
			return turn
		}
		turn.Questions[i+1].Result = "ready"
		additional = append(additional, replyPart{intent, reply})
	}
	if deferredReason != "" && action != "start_booking" && action != "read_promo_information" && action != "read_branch_information" && action != "read_service_information" {
		handoff(deferredReason)
		return turn
	}
	switch action {
	case "read_promo_information", "read_branch_information", "read_service_information":
		if staff, rest := staffRequests(message); len(staff) > 0 {
			if directory == nil {
				start := time.Now()
				directory, err = booking.GetBranches(ctx)
				if err != nil {
					addEvent("branch-directory-read", "error", "branch_lookup_failed", start)
					fail("branch_lookup_failed")
					return turn
				}
			}
			standalone := rest == "" && action == "read_service_information"
			if standalone && len(turn.Questions) > 0 {
				turn.Questions = turn.Questions[1:]
			} else if !standalone && len(turn.Questions) == 0 {
				turn.Questions = append(turn.Questions, questionBranch{Intent: d.Intent, Result: "pending"})
			}
			scope := bookingQuestionBranch(directory, previous.Branch.ID, botDecision{})
			parts, unknown := turn.staffQuestions(ctx, booking, directory, scope, message, staffServiceContext(botDecision{}, previous), addEvent)
			if unknown {
				deferredReason, handoffNote = "staff_unverified", botPrompt("staff_level_check")
			}
			if standalone && deferredReason == "" && len(parts) != 0 {
				last := parts[len(parts)-1]
				additional = append(additional, parts[:len(parts)-1]...)
				turn.Reply, draft.Action = last.Text, "answer_service_information"
				primaryTopic = last.Topic
				return turn
			}
			additional = append(additional, parts...)
			if standalone {
				handoff(deferredReason)
				return turn
			}
		}
		if action == "read_promo_information" {
			state.Intent = d.Intent
		}
		if reply, replyAction := information(d.Intent, in); reply != "" {
			if deferredReason != "" {
				additional = append(additional, replyPart{d.Intent, reply})
				turn.Questions[0].Result = "ready"
				handoff(deferredReason)
				return turn
			}
			turn.Reply, draft.Action = reply, replyAction
		}
		return turn
	case "check_loyalty_source":
		state.Intent = d.Intent
		// The draft runtime has no Samosale adapter. CRM figures are not a substitute.
		if decide("loyalty_information", map[string]bool{"samosale_unavailable": true}) == "handoff" {
			handoff(d.Intent)
		}
		return turn
	case "read_appointment_information", "prepare_cancel", "prepare_reschedule":
		state.Intent, in.State.Intent = d.Intent, d.Intent
		mutation := action != "read_appointment_information"
		instruction := botAppointmentInstruction
		if mutation {
			instruction = action
		}
		catalogStart := time.Now()
		dispatch("Запрашиваю справочник филиалов", "Ограничить поиск записи филиалом текущей сети")
		branches, err := booking.GetBranches(ctx)
		if err != nil {
			addEvent("branch-directory-read", "error", "branch_lookup_failed", catalogStart)
			fail("branch_lookup_failed")
			return turn
		}
		addEvent("branch-directory-read", "ok", "tenant_catalog", catalogStart)
		traceLog.catalogBranches(branches)
		in.Branches = branches
		in.Now = bookingScopeTime(now, branches, previous.Branch.ID)
		request, err := route(in, instruction, "booking-extraction", "appointment_scope_checked")
		if err != nil {
			return turn
		}
		mode, fact := request.AppointmentRequest.Mode, request.AppointmentRequest.Fact
		if action == "prepare_reschedule" && request.AppointmentRequest.MutationSupported {
			if from, to := activeSpecBundle.language.replacementDays(message, recentHistory); from != 0 {
				source, se := time.Parse(time.DateOnly, request.Date)
				target, te := time.Parse(time.DateOnly, request.AppointmentRequest.TargetDate)
				switch {
				case se == nil && te == nil && source.Day() == to && target.Day() == from:
					addEvent("booking-extraction", "error", "replacement_dates_reversed", time.Now())
					request.Date, request.AppointmentRequest.TargetDate = request.AppointmentRequest.TargetDate, request.Date
				case se != nil || te != nil || source.Day() != from || target.Day() != to:
					addEvent("booking-extraction", "error", "replacement_dates_conflict", time.Now())
					handoff(d.Intent)
					return turn
				}
			}
		}
		comparison := request.AppointmentRequest.ComparisonDate
		if mode == "current" && fact == "master" && !mutation && assignedMasterQuestion(message) {
			// A past day in "тот, который был ..." describes the previous visit.
			reference := in.Now
			if len(request.BranchIDs) == 1 {
				reference = bookingScopeTime(now, branches, request.BranchIDs[0])
			}
			if date := explicitPastVisit(message, reference); date != "" {
				comparison = date
				if request.Date == date {
					request.Date = ""
				}
			}
		}
		if mode == "current" && !mutation && request.AppointmentRequest.ServiceFilter == "" {
			request.AppointmentRequest.ServiceFilter = appointmentServiceHint(message)
		}
		ordinal := request.AppointmentRequest.Ordinal
		if ordinal == 0 {
			ordinal = 1
		}
		allowedOrdinal := ordinal == 1 ||
			(mode == "last_visit" && ((ordinal == 2 && slices.Contains(activeSpecBundle.historyOrdinals, "penultimate")) ||
				(ordinal > 0 && slices.Contains(activeSpecBundle.historyOrdinals, "positive_integer"))))
		var branch BookingBranch
		for _, candidate := range branches {
			if (len(request.BranchIDs) == 1 && request.BranchIDs[0] == candidate.ID) ||
				(len(request.BranchIDs) == 0 && len(branches) == 1) {
				branch = candidate
				break
			}
		}
		continuation := action == "prepare_cancel" && previous.Step == "cancel_choice" && request.AppointmentRequest.MutationSupported &&
			(request.Date != "" || request.Time != "")
		phone, phoneSource := resolveBotPhone(ctx, continuation)
		automatic := phoneSource == "umnico" || phoneSource == "confirmed"
		if continuation && len(request.BranchIDs) == 0 {
			for _, candidate := range branches {
				if candidate.ID == previous.Branch.ID {
					branch = candidate
					break
				}
			}
		}
		records, readable := booking.(Booking)
		scope := []BookingBranch{branch}
		if branch.ID == 0 && len(request.BranchIDs) == 0 && request.BranchID == 0 && len(branches) > 1 && ctx.Value(dialogIdentityKey{}) != nil {
			scope = branches
		}
		currentRead := !mutation && mode == "current"
		_, allUpcoming := records.(upcomingReader)
		if currentRead && len(branches) > 0 && (allUpcoming || ctx.Value(dialogIdentityKey{}) != nil) {
			scope = branches
		}
		askPhone := func() {
			state.Step, state.Pending = "appointment_identity", []string{"phone"}
			draft.Action = "ask_appointment_phone"
			turn.Reply = botPrompt("appointment_phone_question")
		}
		change := strings.TrimSpace(request.AppointmentRequest.ServiceChange)
		changeService := action == "prepare_reschedule" && change != "" && mode == "current" && request.AppointmentRequest.TargetDate == ""
		switch decide("appointment_lookup_scope", map[string]bool{
			"records_adapter_missing": !readable,
			"lookup_mode_unsupported": (mode != "current" && mode != "last_visit") || !allowedOrdinal ||
				!botHistoryFiltersAllowed(request) || (action == "prepare_cancel" && request.AppointmentRequest.MasterFilter != ""),
			"requested_fact_unsupported": !slices.Contains([]string{"time", "master", "service", "branch", "general"}, fact) && !(mode == "current" && fact == "list"),
			"mutation_scope_unsupported": mutation && !request.AppointmentRequest.MutationSupported,
			"target_date_invalid": action == "prepare_reschedule" && !changeService &&
				!validBookingRange(request.AppointmentRequest.TargetDate, request.AppointmentRequest.TargetDate, 0),
			"identity_missing": phone == "",
			"branch_unresolved": scope[0].ID == 0,
		}) {
		case "handoff":
			handoff(d.Intent)
			return turn
		case "ask_appointment_phone":
			askPhone()
			return turn
		}
		var summary *appointmentLookupSummary
		if currentRead {
			summary = &appointmentLookupSummary{}
			turn.AppointmentLookup = summary
		}
		var matches []BookingAppointment
		for _, branch := range scope {
			today := routingNow(branch)
			from, to := today, today.AddDate(0, 0, activeSpecBundle.readLimits.AppointmentLookaheadDays)
			if mode == "last_visit" {
				from, to = today.AddDate(0, 0, -activeSpecBundle.readLimits.AppointmentHistoryDays), today
			}
			query := BookingClientQuery{BranchID: branch.ID, Phone: phone, DateFrom: from.Format(time.DateOnly), DateTo: to.Format(time.DateOnly)}
			if !currentRead && request.Date != "" {
				query.DateFrom, query.DateTo = request.Date, request.Date
			} else if request.DateFrom != "" {
				query.DateFrom, query.DateTo = request.DateFrom, request.DateTo
			}
			dispatch("Проверяю запись клиента", "Проверить записи в выбранном филиале")
			readStart := time.Now()
			var items []BookingAppointment
			component := "appointment-lookup"
			if mode == "last_visit" {
				component = "visit-history-read"
				items, err = records.GetVisitHistory(ctx, query)
			} else if reader, ok := records.(upcomingReader); currentRead && ok {
				query.DateTo = ""
				items, err = reader.GetAllUpcomingAppointments(ctx, query)
			} else {
				items, err = records.GetAppointments(ctx, query)
			}
			if err != nil {
				if currentRead {
					summary.Incomplete = true
					summary.Result("lookup_failed", nil)
				}
				addEvent(component, "error", "appointment_lookup_failed", readStart)
				if currentRead && detailed {
					traceLog.data(map[string]any{"Филиал": branch.ID}, "lookup_failed")
				}
				var lookupErr *BookingError
				if automatic && errors.As(err, &lookupErr) && lookupErr.Code == BookingAmbiguous {
					askPhone()
					return turn
				}
				handoff(d.Intent)
				return turn
			}
			addEvent(component, "ok", "appointment_lookup_completed", readStart)
			if detailed {
				traceLog.data(map[string]any{"Филиал": branch.ID, "С": query.DateFrom, "По": query.DateTo}, map[string]int{"Записей": len(items)})
			}
			if currentRead {
				summary.Branch(branch.ID, items, today, request.Date, request.Time)
			}
			items = slices.DeleteFunc(slices.Clone(items), func(item BookingAppointment) bool {
				return item.BranchID != branch.ID || item.StartAt.IsZero() ||
					(mode == "current" && (!item.StartAt.After(today) || item.Attendance < 0)) ||
					(mode == "current" && !currentRead &&
						((request.Date != "" && item.StartAt.In(today.Location()).Format(time.DateOnly) != request.Date) ||
							(action == "prepare_reschedule" && request.AppointmentRequest.MasterFilter != "" && !staffNameMatches(request.AppointmentRequest.MasterFilter, item.MasterName)) ||
							(request.Time != "" && item.StartAt.In(today.Location()).Format("15:04") != request.Time))) ||
					(mode == "last_visit" && (item.Attendance != 1 || !item.StartAt.Before(today) ||
						!botVisitMatchesFilters(item, request.AppointmentRequest)))
			})
			if group := request.AppointmentRequest.ServiceGroupFilter; group != "" {
				catalogStart := time.Now()
				dispatch("Запрашиваю каталог услуг", "Сопоставить группу услуг с категориями визитов")
				services, err := booking.GetServices(ctx, branch.ID)
				if err != nil {
					addEvent("service-catalog-read", "error", "catalog_unavailable", catalogStart)
					fail("catalog_unavailable")
					return turn
				}
				addEvent("service-catalog-read", "ok", "branch_catalog", catalogStart)
				traceCatalog(ctx, branch.ID, services)
				filtered, resolved, complete := botHistoryGroupMatches(items, services, group, request.AppointmentRequest.ServiceFilter)
				if decide("history_group_scope", map[string]bool{
					"group_unresolved": !resolved,
					"category_coverage_incomplete": !complete,
				}) == "handoff" {
					handoff(d.Intent)
					return turn
				}
				items = filtered
			}
			matches = append(matches, items...)
		}
		items := matches
		if currentRead {
			slices.SortStableFunc(items, func(a, b BookingAppointment) int { return a.StartAt.Compare(b.StartAt) })
			start := time.Now()
			names, usage, matchErr := matchAppointmentNames(ctx, model, request.AppointmentRequest, items)
			turn.Usage.add(usage)
			if matchErr != nil {
				addEvent("appointment-lookup", "error", "appointment_match_failed", start)
			}
			summary.Names(items, names)
			checkPhone := request.Time != "" && request.AppointmentRequest.MasterFilter != ""
			if len(items) == 0 {
				askPhone()
				summary.Result("no_active_appointments", nil)
				if previous.Step == "appointment_identity" || previous.Step == "appointment_phone_check" {
					handoff(d.Intent)
					turn.Reply = ""
					return turn
				}
				if masked := maskedAppointmentPhone(phone); masked != "" {
					if checkPhone {
						state.Step = "appointment_phone_check"
						turn.Reply = renderBotPrompt("appointment_check_phone", "{phone}", masked)
					} else {
						turn.Reply = renderBotPrompt("appointment_alternate_phone_question", "{phone}", masked)
					}
				}
				return turn
			}
			result := upcomingReply(items, scope, request, names, routingNow)
			if result.reply != "" {
				state.Step, state.Pending = "", nil
				draft.Action = "answer_appointment_information"
				turn.Reply = result.reply
				summary.Result(result.decision, items)
				if checkPhone && result.unmatched && matchErr == nil && previous.Step != "appointment_phone_check" {
					if masked := maskedAppointmentPhone(phone); masked != "" {
						state.Step, state.Pending = "appointment_phone_check", []string{"phone"}
						turn.Reply += "\n" + renderBotPrompt("appointment_check_phone", "{phone}", masked)
					}
				}
				return turn
			}
			summary.Result("single_fact", items)
		}
		if len(items) == 0 && automatic {
			askPhone()
			if masked := maskedAppointmentPhone(phone); masked != "" {
				turn.Reply = renderBotPrompt("appointment_alternate_phone_question", "{phone}", masked)
			}
			return turn
		}
		if mode == "last_visit" {
			slices.SortFunc(items, func(a, b BookingAppointment) int { return b.StartAt.Compare(a.StartAt) })
			items = groupBotVisits(items)
		}
		recordIndex, ambiguous := botVisitOrdinal(items, ordinal)
		if recordIndex >= 0 {
			for _, candidate := range scope {
				if candidate.ID == items[recordIndex].BranchID {
					branch = candidate
					break
				}
			}
		}
		today := routingNow(branch)
		unresolved := decide("appointment_record_selection", map[string]bool{
			"records_missing": recordIndex < 0,
			"current_record_ambiguous": mode == "current" && len(items) > 1,
			"latest_visit_ambiguous": mode == "last_visit" && ambiguous,
		}) == "handoff"
		if mode == "current" && len(items) > 1 && action != "prepare_cancel" {
			state.Step, state.Pending = "appointment_choice", []string{"date", "branch"}
			draft.Action = "ask_appointment_choice"
			turn.Reply = botPrompt("appointment_choice_question")
			return turn
		}
		if changeService {
			if unresolved {
				handoff(d.Intent)
				return turn
			}
			item := items[recordIndex]
			start := item.StartAt.In(today.Location())
			state.Branch, state.BranchChoices = branch, []int64{branch.ID}
			state.clearOffer()
			state.Pending = nil
			handoff(d.Intent)
			state.Handoff.Summary = renderBotPrompt("change_service_summary",
				"{details}", visitDetails(branch, start, item.MasterName, item.Services), "{change}", change)
			return turn
		}
		if mutation {
			if decide("cancellation_disambiguation", map[string]bool{
				"cancel_requested": action == "prepare_cancel",
				"several_current_records": len(items) > 1,
				"no_previous_cancel_question": previous.Step != "cancel_choice",
			}) == "ask_cancel_choice" {
				state.Branch = branch
				for _, item := range items {
					if item.BranchID != branch.ID {
						state.Branch = BookingBranch{}
						break
					}
				}
				state.Step, state.Pending = "cancel_choice", []string{"date", "time"}
				draft.Action = "ask_cancel_choice"
				return turn
			}
			state.CancelQuestionSource, state.CancelQuestionHash = "", ""
			switch decide("appointment_mutation_result", map[string]bool{
				"record_unresolved": unresolved,
				"reschedule_supported": action == "prepare_reschedule",
			}) {
			case "handoff":
				handoff(d.Intent)
			case "prepare_cancel_handoff":
				handoff(d.Intent)
				state.Handoff.Summary = renderBotPrompt("cancel_summary",
					"{branch}", shortBranchName(branch.Name), "{time}", items[0].StartAt.In(today.Location()).Format("02.01.2006 в 15:04"))
			case "check_replacement_slots":
				item := items[0]
				target := request.AppointmentRequest.TargetDate
				targetLabel := target
				if clock := request.AppointmentRequest.TargetTime; clock != "" {
					targetLabel += " " + clock
				}
				handoff(d.Intent)
				state.Handoff.Summary = renderBotPrompt("reschedule_summary",
					"{branch}", shortBranchName(branch.Name), "{time}", item.StartAt.In(today.Location()).Format("02.01.2006 в 15:04"), "{target}", targetLabel)
				if decide("replacement_search", map[string]bool{
					"target_in_past": target < today.Format(time.DateOnly),
					"service_scope_missing": len(item.Services) != 1 || item.Services[0].ID == 0,
					"master_scope_missing": item.MasterID == 0,
				}) != "search_slots" {
					return turn
				}
				dispatch("Проверяю окна для переноса", "Сохранить филиал, мастера и услугу исходной записи")
				start := time.Now()
				slots, err := booking.SearchAvailableSlots(ctx, BookingSlotQuery{
					BranchID: branch.ID, ServiceID: item.Services[0].ID, MasterID: item.MasterID, Date: target,
				})
				if err != nil {
					addEvent("slot-search", "error", "slot_query_failed", start)
					return turn
				}
				addEvent("slot-search", "ok", "branch_service_master_date_verified", start)
				valid, rejected := botFilterSlots(slots, branch.ID, item.Services[0].ID, item.MasterID,
					[]BookingMaster{{ID: item.MasterID}}, target, "", false, today)
				if clock := request.AppointmentRequest.TargetTime; clock != "" {
					valid = slices.DeleteFunc(valid, func(slot BookingSlot) bool {
						return slot.StartAt.In(today.Location()).Format("15:04") != clock
					})
				}
				traceSlots(ctx, branch.ID, item.Services[0].ID, item.MasterID, target, botState{}, slots, valid, rejected)
				if len(valid) != 0 {
					state.Handoff.Summary += " " + botPrompt("replacement_slots_found")
				}
			}
			return turn
		}
		var value string
		if !unresolved {
			item := items[recordIndex]
			switch fact {
			case "time", "general", "list":
				value = item.StartAt.In(today.Location()).Format("02.01.2006 в 15:04")
				if mode == "current" && fact == "general" {
					details := visitDetails(branch, item.StartAt.In(today.Location()), item.MasterName, item.Services)
					value = strings.ReplaceAll(botPrompt("appointment_active_reply"), "{details}", details)
				}
			case "master":
				if len(item.Services) <= 1 || item.MasterID > 0 {
					value = item.MasterName
				}
				if value != "" && mode == "current" && comparison != "" {
					day, parseErr := time.Parse(time.DateOnly, comparison)
					if parseErr == nil && comparison < today.Format(time.DateOnly) &&
						comparison >= today.AddDate(0, 0, -activeSpecBundle.readLimits.AppointmentHistoryDays).Format(time.DateOnly) {
						dispatch("Сравниваю мастеров", "Проверить завершённый визит за указанную дату")
						start := time.Now()
						past, err := pastMaster(ctx, records, scope, phone, comparison, now)
						if err != nil {
							addEvent("visit-history-read", "error", "appointment_lookup_failed", start)
						} else {
							addEvent("visit-history-read", "ok", "Проверка мастера прошлого визита", start)
						}
						if detailed {
							traceLog.data(comparison, map[string]string{"Мастер записи": item.MasterName, "Мастер визита": past.MasterName})
						}
						value = masterComparison(item, past, day)
					}
				}
			case "branch":
				value = shortBranchName(branch.Name)
			case "service":
				var services []string
				for _, service := range item.Services {
					if name := service.Name; name != "" {
						services = append(services, name)
					}
				}
				value = strings.Join(services, ", ")
			}
		}
		if decide("appointment_lookup_result", map[string]bool{"record_unresolved": unresolved || value == ""}) == "handoff" {
			handoff(d.Intent)
			return turn
		}
		state.Step, state.Pending = "", nil
		draft.Action = "answer_appointment_information"
		turn.Reply = value
		return turn
	case "triage_complaint":
		state.Intent, in.State.Intent = d.Intent, d.Intent
		dispatch("Вызываю классификацию жалобы", "Определить срочность передачи оператору")
		query, err := route(in, botComplaintInstruction, "booking-extraction", "complaint_triage_checked")
		severity := query.Complaint.Severity
		if err != nil || !slices.Contains([]string{"urgent_health", "legal", "payment_or_compensation", "human_requested", "standard"}, severity) {
			severity = "unclassified"
			if err == nil {
				addEvent("booking-extraction", "error", "normalization_invalid_or_unavailable", time.Now())
			}
		}
		switch decide("complaint_triage", map[string]bool{
			"escalation_required": severity != "standard",
			"missing_context_safe_to_ask": severity == "standard" && query.Complaint.MissingVisitContext && previous.Step != "complaint_context",
		}) {
		case "ask_complaint_context":
			state.Step, state.Pending = "complaint_context", []string{"date"}
			draft.Action = "ask_complaint_context"
			turn.Reply = botPrompt("complaint_context_question")
		case "handoff":
			handoff(d.Intent)
			state.Handoff.Severity = severity
		}
		return turn

	case "close_booking_search":
		// End only the local search. No appointment is modified.
		if state.Intent == "intent_booking_create" || state.Intent == "" {
			*state = botState{Version: state.Version, SpecsVersion: state.SpecsVersion, Mode: state.Mode}
		}
		draft.Action = action
		turn.Reply = botPrompt(action)
		addEvent("conversation-ux", "ok", action, time.Now()).Detail = uxSpecPath + " · " + action
		if detailed {
			traceLog.data(d.Intent, turn.Reply)
		}
		return turn
	case "no_reply":
		draft.Action = "no_reply"
		return turn
	case "start_booking":
		state.Intents = append([]string{d.Intent}, secondary...)
		state.Intent = d.Intent
		addEvent("orchestrator-route", "ok", "start_booking", time.Now()).Why = "Роутер определил запрос на новую запись"
	case "clarify_intent":
		draft.Action = "clarify_intent"
		return turn
	default:
		if previous.Intent != "" {
			state.Paused = append(slices.Clone(state.Paused), previous.Intent)
		}
		state.Intent = d.Intent
		reason := d.Intent
		if d.Intent == "handoff" {
			reason = "operator_required"
		}
		handoff(reason)
		return turn
	}
	catalogSource := "у YCLIENTS"
	if _, fixture := booking.(botFixture); fixture {
		catalogSource = "из тестового каталога"
	}
	branches := directory
	if branches == nil {
		start := time.Now()
		dispatch("Запрашиваю филиалы "+catalogSource, "Сопоставить филиал из сообщения с каталогом сети")
		branches, err = booking.GetBranches(ctx)
		if err != nil {
			addEvent("branch-directory-read", "error", "branch_lookup_failed", start)
			fail("branch_lookup_failed")
			return turn
		}
		if len(branches) == 0 {
			addEvent("branch-directory-read", "empty", "branch_not_configured", start)
			fail("branch_not_configured")
			return turn
		}
		addEvent("branch-directory-read", "ok", "tenant_catalog", start)
		traceLog.catalogBranches(branches)
	}
	saveFact := func(field string, fact memoryFact) {
		if memoryIndex < 0 || fact == snapshot.After[field] {
			return
		}
		started := time.Now()
		if err := req.saveCatalogFact(ctx, snapshot, field, fact); err != nil {
			addEvent("conversation-memory", "error", "Не удалось сохранить параметр из справочника", started).Detail = field + " · " + safeCause(err)
			return
		}
		if detailed {
			traceLog.payload(memoryIndex).Output = traceJSON(map[string]any{"ConversationMemory": snapshot.After})
		}
	}
	if id, _ := rememberedBranch(ctx, branches); id != 0 {
		for _, branch := range branches {
			if branch.ID == id {
				fact := snapshot.After["Branch"]
				fact.Value, fact.BranchID = shortBranchName(branch.Name), branch.ID
				saveFact("Branch", fact)
				break
			}
		}
	}
	in.Now, in.Branches = bookingScopeTime(now, branches, previous.Branch.ID), branches
	in.State.Intent = state.Intent
	dispatch("Вызываю нормализацию филиала", "Найти филиал из сообщения в каталоге сети")
	d, err = route(in, botBranchInstruction, "booking-extraction", "branch_parameters_checked")
	if err != nil {
		return turn
	}
	extractedDate := d.Date
	explicitAny := d.AnyMaster || d.RequestedMaster != ""
	state.ProposedBranchID = 0
	if id := previous.ProposedBranchID; id > 0 && previous.Step == "branch" && d.Confirm {
		d.Confirm = false
		if !d.NewBooking && !d.ChangeService && !d.AnyBranch && !d.BranchUnclear && !d.UseLastVisit &&
			d.BranchID == 0 && len(d.BranchIDs) == 0 && len(d.Alternatives) == 0 &&
			(d.RequestedService == "" || serviceKey(d.RequestedService) == serviceKey(previous.RequestedService)) &&
			slices.ContainsFunc(branches, func(b BookingBranch) bool { return b.ID == id }) {
			d.BranchIDs = []int64{id}
		}
	}
	if !consent && len(state.Alternatives)==0 && !d.NewBooking && (d.ResumeBooking||previous.Intent=="intent_booking_create") && !d.ClearAlternatives {
		fact:=snapshot.After["Preferences"]
		if fact.Source=="booking" && fact.current(in.Now) {
			var saved []BookingAlternative
			if json.Unmarshal([]byte(fact.Value),&saved)!=nil || activeSpecBundle.searchPolicy.validate(saved,branches)!=nil {
				addEvent("conversation-memory","error","preferences_snapshot_invalid",time.Now())
				fail("timing_output_invalid")
				return turn
			}
			state.Alternatives=saved
		}
	}
	explicitLevel:=d.MasterLevel
	if !consent {
		memoryDefaults(ctx, &d)
		applyChoices(state,&d,message,explicitLevel)
	}
	// A remembered unrestricted preference must not invalidate an active slot offer.
	if d.AnyMaster && !explicitAny && previous.Step != "" && previous.RequestedMaster == "" && previous.MasterLevel == "" {
		d.AnyMaster = false
	}
	if *activeSpecBundle.dialogPolicy.RememberedSchedule && !d.ClearTime && !d.DateNeedsClarification && !d.Nearest && !d.Alternative && !d.Confirm &&
		d.Date == "" && d.DateFrom == "" && d.DateTo == "" && d.Month == "" && len(d.Alternatives) == 0 &&
		state.Date == "" && state.DateFrom == "" && state.DateTo == "" && len(state.Alternatives) == 0 {
		if date, clock := rememberedSchedule(ctx, in.Now); date != "" {
			d.Date = date
			if d.Time == "" && d.After == "" && state.PreferredTime == "" && state.After == "" {
				d.Time = clock
			}
		}
	}
	if strings.Contains(serviceKey(previous.Service.Name), activeSpecBundle.language.HaircutRoot) {
		if choice := haircutCorrection(message); choice != "" {
			d.RequestedService, d.ChangeService, d.Confirm = choice, true, false
			if *activeSpecBundle.dialogPolicy.KeepSlot && previous.Step == "confirmation" && previous.Selected != nil && d.Time == "" && d.Date == "" && d.DateFrom == "" && d.DateTo == "" {
				d.Date = previous.Selected.StartAt.Format(time.DateOnly)
				d.Time = previous.Selected.StartAt.Format("15:04")
				d.Nearest, d.DateNeedsClarification = false, false
			}
		}
	}
	profileChecked := false
	restoreCombinedServices(&d, previous)
	request, singleRecipient := profileRequest(d, *state)
	currentFacts, _ := ctx.Value(memoryFactsKey{}).(conversationFacts)
	fixed := d.BranchID
	if len(d.BranchIDs) == 1 {
		fixed = d.BranchIDs[0]
	}
	if fixed == 0 && !state.BranchFromVisit {
		fixed = state.Branch.ID
	}
	if fixed == 0 {
		fixed, _ = rememberedBranch(ctx, branches)
	}
	if fixed == 0 && d.ResumeBooking {
		fixed, _ = branchChoiceFromHistory(ctx, branches)
	}
	questionBranchScope := bookingQuestionBranch(branches, fixed, d)
	staffParts, unresolvedStaff := turn.staffQuestions(ctx, booking, branches, questionBranchScope, message, staffServiceContext(d, previous), addEvent)
	additional = append(additional, staffParts...)
	if unresolvedStaff {
		deferredReason = "staff_unverified"
		handoffNote = botPrompt("staff_level_check")
	}
	compound := len(d.Participants) > 1 || len(d.Participants) == 1 && len(d.Participants[0].Services) > 1
	if (compound || deferredReason != "") && slices.Contains(secondary, "intent_consultation") {
		if attached, _ := ctx.Value(botAttachmentContextKey{}).(bool); attached {
			handoff("consultation_media_requires_human_assessment_mvp")
			return turn
		}
		query := in
		query.State.RequestedService = d.RequestedService
		catalogAnswer, _ = consult(query, d.BranchIDs)
		if catalogAnswer != "" {
			turn.question("intent_consultation").Result = "ready"
		} else {
			turn.question("intent_consultation").Result = "blocked"
			if state.Handoff != nil && !slices.Contains(activeSpecBundle.replies.Allowed, state.Handoff.Reason) { return turn }
		}
	}
	if deferredReason != "" && !compound {
		if questionBranchScope.ID > 0 && questionBranchScope.ID != state.Branch.ID {
			state.clearOffer()
			state.Branch, state.Service, state.Master = questionBranchScope, BookingService{}, BookingMaster{}
		}
		if d.RequestedService != "" { state.RequestedService = d.RequestedService }
		handoff(deferredReason)
		return turn
	}
	canSuggest := deferredReason == "" && singleRecipient && currentFacts["OtherRecipient"].Value == "" &&
		!d.AnyBranch && !d.BranchUnclear && len(d.BranchIDs) <= 1 && profileTimeOnly(d.Alternatives) && profileTimeOnly(state.Alternatives) &&
		len(secondary) == 0 && !priceOnly && !d.ChangeService && !d.Alternative && !d.DateNeedsClarification
	pendingProfile := previous.ProfileSuggestion
	repeatPolicy := activeSpecBundle.profile.RepeatBooking
	repeat := repeatPolicy.request(message, request, d)
	standardStaff := botPattern("standard_staff_request").MatchString(message) && !repeat.master &&
		d.MasterLevel != "" && d.RequestedMaster == "" && !d.UseLastVisit
	if standardStaff {
		state.RequestedMaster, state.Master, state.MasterPreferred = "", BookingMaster{}, false
	}
	if repeat.active && repeat.service == "" && currentFacts["Service"].Value != "" {
		repeat.service = repeatPolicy.request(message, currentFacts["Service"].Value, d).service
	}
	if repeat.active && canSuggest && !d.Confirm && !consent && !compound &&
		*activeSpecBundle.dialogPolicy.VisitBranch && (!useMemory || memoryIndex >= 0) {
		reader, ok := booking.(clientProfileReader)
		identity, _ := ctx.Value(dialogIdentityKey{}).(*dialogIdentity)
		if ok && identity != nil {
			start := time.Now()
			phone, _ := resolveBotPhone(ctx, false)
			var choice *repeatChoice
			if phone != "" {
				var readErr error
				choice, readErr = repeat.resolve(ctx, booking, reader, branches, phone, fixed, d.MasterLevel, now)
				if readErr != nil {
					addEvent("client-profile", "error", "Не удалось проверить повторную запись · "+safeCause(readErr), start)
				}
			}
			if choice != nil {
				profileChecked, pendingProfile = true, nil
				c := choice
				if state.Service.ID != 0 && (state.Service.ID != c.service.ID || state.Branch.ID != c.branch.ID) {
					state.Service, state.Master, state.FlexibleBooking = BookingService{}, BookingMaster{}, nil
					state.clearOffer()
				}
				if memoryIndex >= 0 {
					if err := req.rememberRepeat(ctx, snapshot, *c, now); err != nil {
						addEvent("conversation-memory", "error", "Не удалось сохранить параметры повторной записи · "+safeCause(err), start)
					} else {
						turn.Events[memoryIndex].Detail = fmt.Sprintf("Новых сообщений: %d · параметров: %d", snapshot.Processed, len(snapshot.After))
						if detailed {
							traceLog.payload(memoryIndex).Output = traceJSON(map[string]any{"ConversationMemory": snapshot.After})
						}
					}
				}
				if c.master.ID != 0 {
					d.RequestedMaster, d.AnyMaster, d.MasterPreferred = c.master.Name, false, false
				}
				d.UseLastVisit = false
				state.ProfileSuggestion = &profileSuggestion{BranchID: c.branch.ID, Address: bookingBranchAddress(c.branch),
					Request: c.service.Name, Services: []serviceProposal{{c.branch.ID, c.service.ID, c.service.Name}}}
				addEvent("client-profile", "ok", "Параметры повторной записи проверены", start).Detail = routerSpecPath + " · bot_client_profile.repeat_booking"
			} else if repeat.master {
				state.clearOffer()
				state.RequestedService = request
				mergePreferences(state, d)
				if d.Date != "" {
					state.Date = d.Date
				}
				draft.Action, turn.Reply = "ask_master", repeatPolicy.MissingMaster
				return turn
			}
		}
	}
	canSuggest = canSuggest && !d.UseLastVisit && !profileChecked
	if pendingProfile != nil && pendingProfile.Awaiting && d.Date != "" && !d.Confirm && canSuggest &&
		pendingProfile.compatible(d, request) && activeSpecBundle.profile.DatedSelection == "most_visits_then_latest" {
		pendingProfile, state.ProfileSuggestion = nil, nil
		state.BranchFromVisit = false
	}
	if pending := pendingProfile; pending != nil {
		profileChecked = true
		state.ProfileSuggestion = nil
		if canSuggest && pending.compatible(d, request) && (fixed == 0 || fixed == pending.BranchID) &&
			(d.MasterLevel == "" || d.MasterLevel == previous.MasterLevel) &&
			(!pending.Awaiting || previous.Step == "branch" && d.Confirm) {
			copy := *pending
			if copy.Awaiting {
				copy.Awaiting, copy.GuessedBranch, d.Confirm = false, false, false
			}
			state.ProfileSuggestion = &copy
		} else {
			state.Service, state.ProposedServices = BookingService{}, nil
			state.Master, state.FlexibleBooking, state.BranchChoices = BookingMaster{}, nil, nil
			state.clearOffer()
			if pending.GuessedBranch {
				state.Branch, state.BranchFromVisit = BookingBranch{}, false
			}
		}
	} else if canSuggest && request != "" &&
		state.OfferID == "" && state.Service.ID == 0 && len(state.BranchChoices) == 0 &&
		*activeSpecBundle.dialogPolicy.VisitBranch && (!useMemory || memoryIndex >= 0) {
		if reader, ok := booking.(clientProfileReader); ok {
			identity, _ := ctx.Value(dialogIdentityKey{}).(*dialogIdentity)
			if identity != nil {
				profileChecked = true
				started := time.Now()
				phone, _ := resolveBotPhone(ctx, false)
				master := d.RequestedMaster
				if master == "" && !d.AnyMaster {
					master = state.RequestedMaster
				}
				suggestion, report, readErr := findProfileSuggestion(ctx, booking, reader, branches, phone, request, d.MasterLevel, master, fixed, now, d.Date != "")
				if readErr != nil {
					addEvent("client-profile", "error", "Не удалось обновить профиль посещений · "+safeCause(readErr), started)
				} else if report != nil {
					state.ProfileSuggestion = suggestion
					addEvent("client-profile", "ok", report.Decision, started).Detail = report.Source
					if detailed {
						turn.ProfileReport = report
						traceLog.data(report.Prediction, suggestion)
					}
				} else {
					addEvent("client-profile", "ok", "Нет однозначной связи с клиентом", started)
				}
			}
		}
	}
	if p := state.ProfileSuggestion; p != nil {
		if len(p.Services) > 0 {
			d.Participants, state.Participants = nil, nil
			d.RequestedService = p.Request
			if ids := p.ids(); len(ids) > 1 {
				ctx = withProfileServices(ctx, p.BranchID, ids[0], ids)
			}
		}
		d.BranchID, d.BranchIDs = p.BranchID, []int64{p.BranchID}
	}
	if len(d.Participants)>0 {
		state.Participants=d.Participants
		if len(d.Participants)>1||len(d.Participants[0].Services)>1 {
			state.clearOffer()
			state.RequestedService = strings.Join(d.Participants[0].Services, ", ")
			state.RequestedMaster = d.RequestedMaster
			handoff("compound_booking")
			handoffNote = activeSpecBundle.replies.Group
			if questionBranchScope.ID != 0 && len(d.Participants) == 1 && d.Participants[0].Match == "all" && len(d.Participants[0].Services) == 2 {
				state.Branch, state.Service, state.Master = questionBranchScope, BookingService{}, BookingMaster{}
				handoffNote = renderBotPrompt("combined_service_check", "{branch}", bookingBranchAddress(state.Branch), "{services}", state.RequestedService)
			}
			if unresolvedStaff {
				handoffNote += " " + botPrompt("staff_level_check")
			}
			return turn
		}
		d.RequestedService=d.Participants[0].Services[0]
	} else if d.ChangeService || d.RequestedService!="" {
		state.Participants=nil
	}
	activeSpecBundle.dialogPolicy.Choices.selectOfferedDay(previous, &d, message, now)
	state.proposalChoice(&d)
	// Date and branch can disambiguate a reply to an existing offer.
	// Keep the full constraints for revalidation, narrow only the offered set.
	if len(state.Alternatives)>0 && state.Step=="slot" && state.OfferID!="" && d.Time!="" &&
		(d.Date!="" || len(d.BranchIDs)>0) && !d.Alternative && !d.ChangeService && !d.ClearAlternatives &&
		len(d.Alternatives)==0 && !d.AnyBranch && !d.BranchUnclear && !d.Nearest && d.After=="" {
		matching:=slices.DeleteFunc(slices.Clone(previous.Options),func(slot BookingSlot)bool {
			return slot.StartAt.Format("15:04")!=d.Time || (d.Date!="" && slot.StartAt.Format(time.DateOnly)!=d.Date) ||
				(len(d.BranchIDs)>0 && !slices.Contains(d.BranchIDs,slot.BranchID))
		})
		if len(matching)>0 {
			previous.Options=matching
			d.Date,d.BranchIDs,d.BranchID="",nil,0
		}
	}
	if !d.ClearAlternatives && len(d.Alternatives) > 0 {
		prepared, rejected := prepareBookingAlternatives(d.Alternatives, branches)
		if rejected != nil {
			event := addEvent("alternative-plan", "error", "invalid_alternative_skipped", time.Now())
			event.Detail = fmt.Sprintf("%s · сохранено %d из %d", rejected, len(prepared), len(d.Alternatives))
		}
		d.Alternatives = prepared
	}
	if err := updateAlternatives(state, &d, branches); err != nil {
		reason := botFailureReason("booking-extraction", "branch_parameters_checked", err.Error())
		addEvent("alternative-plan", "error", reason, time.Now()).Detail = err.Error()
		fail(reason)
		return turn
	}
	rememberEvening(state, d, message, snapshot.After["Schedule"].Value)
	if memoryIndex>=0 && (hasChoices(state.Alternatives,"")||snapshot.After["Preferences"].Value!="") {
		if err:=req.rememberChoices(ctx,snapshot,state.Alternatives,now);err!=nil{
			addEvent("conversation-memory","error","preferences_save_failed",time.Now())
		} else if detailed {traceLog.payload(memoryIndex).Output=traceJSON(map[string]any{"ConversationMemory":snapshot.After})}
	}
	facts, _ := ctx.Value(memoryFactsKey{}).(conversationFacts)
	ownBooking := facts["OtherRecipient"].Value == "" && len(state.Participants) == 0
	if state.BranchFromVisit {
		if d.BranchID != 0 || len(d.BranchIDs) > 0 || d.AnyBranch || d.BranchUnclear {
			state.BranchFromVisit = false
		} else if !ownBooking || d.RequestedMaster != "" || facts["Branch"].Value != "" && !strings.HasPrefix(facts["Branch"].Source, "visit:") {
			// A later preference supersedes a guessed branch and its catalog IDs.
			state.BranchFromVisit = false
			state.Branch, state.BranchChoices, state.FlexibleBooking = BookingBranch{}, nil, nil
			state.Service, state.Master = BookingService{}, BookingMaster{}
			state.clearOffer()
			previous = *state
		}
	}
	rememberBranch := func(branch BookingBranch, source string) {
		if memoryIndex < 0 {
			return
		}
		started := time.Now()
		if err := req.rememberDerivedBranch(ctx, snapshot, branch, source, now); err != nil {
			addEvent("conversation-memory", "error", "Не удалось сохранить вычисленный филиал", started)
			return
		}
		turn.Events[memoryIndex].Detail = fmt.Sprintf("Новых сообщений: %d · параметров: %d", snapshot.Processed, len(snapshot.After))
		if detailed {
			traceLog.payload(memoryIndex).Output = traceJSON(map[string]any{"ConversationMemory": snapshot.After})
		}
	}
	if d.AnyBranch {
		d.BranchIDs, d.BranchID = nil, 0
		for _, branch := range branches {
			d.BranchIDs = append(d.BranchIDs, branch.ID)
		}
	} else if d.BranchUnclear {
		d.BranchIDs, d.BranchID = nil, 0
		state.Branch, state.BranchChoices, state.FlexibleBooking = BookingBranch{}, nil, nil
		state.Service, state.Master = BookingService{}, BookingMaster{}
		state.clearOffer()
	} else if len(d.BranchIDs) == 0 && d.BranchID == 0 {
		if previous.Branch.ID == 0 && len(previous.BranchChoices) == 0 && len(branches) > 1 {
			historyID, historyText := branchChoiceFromHistory(ctx, branches)
			fromMemory := false
			if !d.UseLastVisit && len(state.Alternatives) == 0 && (historyID == 0 || !d.ResumeBooking) {
				if id, address := rememberedBranch(ctx, branches); id != 0 {
					historyID, historyText, fromMemory = id, address, true
				}
			}
			// A visit suggests a location only for the sender. Keep a named
			// master available for the directory lookup below.
			saved := facts["Branch"]
			automatic := !profileChecked && *activeSpecBundle.dialogPolicy.VisitBranch && (!useMemory || memoryIndex >= 0) && len(state.Alternatives) == 0 &&
				(saved.Value == "" || strings.HasPrefix(saved.Source, "visit:")) &&
				d.RequestedMaster == "" && (state.RequestedMaster == "" || d.AnyMaster)
			records, readable := booking.(Booking)
			var phone string
			if readable && ownBooking && historyID == 0 && (d.UseLastVisit || automatic) {
				phone, _ = resolveBotPhone(ctx, false)
			}
			branchFacts := map[string]bool{
				"history_choice": (d.ResumeBooking || fromMemory) && historyID != 0,
				"visit_lookup_allowed": phone != "",
			}
			branchAction := decide("booking_branch_default", branchFacts)
			if detailed {
				traceLog.payload(len(turn.Events)-1).Input = traceJSON(map[string]any{
					"Условия": branchFacts, "ResumeBooking": d.ResumeBooking, "ID из истории": historyID,
					"Филиал из памяти": fromMemory, "Выбор филиала": historyText,
				})
			}
			switch branchAction {
			case "use_history_choice":
				d.BranchIDs = []int64{historyID}
			case "lookup_visit_branch":
				started := time.Now()
				id, err := lastVisitBranch(ctx, records, branches, phone, now)
				if err != nil {
					addEvent("visit-history-read", "error", "appointment_lookup_failed", started)
				} else if id != 0 {
					d.BranchIDs = []int64{id}
					state.BranchFromVisit = !d.UseLastVisit
					addEvent("visit-history-read", "ok", "last_visit_branch", started)
					if detailed {
						traceLog.data("Последний визит", id)
					}
					for _, branch := range branches {
						if branch.ID == id {
							rememberBranch(branch, "visit")
							break
						}
					}
				} else {
					addEvent("visit-history-read", "ok", "no_last_visit", started)
				}
			}
		}
	}
	if standardStaff && !d.BranchUnclear && !d.AnyBranch && d.BranchID == 0 && len(d.BranchIDs) == 0 &&
		state.Branch.ID == 0 && len(state.BranchChoices) == 0 && len(state.Alternatives) == 0 &&
		(d.Date != "" || state.Date != "") && request != "" && facts["Branch"].Value == "" {
		for _, branch := range branches {
			d.BranchIDs = append(d.BranchIDs, branch.ID)
		}
	}
	if len(d.BranchIDs) == 1 {
		d.BranchID = d.BranchIDs[0]
	}
	if d.ChangeService {
		state.Service, state.Master, state.FlexibleBooking = BookingService{}, BookingMaster{}, nil
		state.RequestedService = ""
		state.clearOffer()
	}
	if previous.Step == "master" && previous.OfferID != "" && d.RequestedMaster != "" && d.MasterLevel == "" && !d.ChangeService && !d.AnyMaster {
		d.MasterLevel, d.LevelRequired = previous.MasterLevel, previous.LevelRequired
	}
	mergePreferences(state, d)
	if previous.Step == "confirmation" && previous.Selected != nil && previous.ProfileSuggestion != nil &&
		d.Time != "" && d.Time != previous.Selected.StartAt.Format("15:04") && !d.Confirm {
		// A new requested time is a fresh search within the verified profile.
		state.clearOffer()
	}
	wording, offerNearest := activeSpecBundle.baseServices.normalize(d.RequestedService)
	d.RequestedService = wording
	if offerNearest && (d.BranchID != 0 || state.Branch.ID != 0 || len(branches) == 1) &&
		!d.DateNeedsClarification && !d.Confirm && !d.BranchUnclear && !d.UseLastVisit && !d.ClearTime &&
		d.Date == "" && d.DateFrom == "" && d.DateTo == "" && d.Month == "" && d.Time == "" &&
		state.Date == "" && state.DateFrom == "" && state.DateTo == "" && len(state.Alternatives) == 0 &&
		state.OfferID == "" && snapshot.After["Schedule"].Value == "" {
		d.Nearest = true
	}
	if d.Date != "" {
		state.Date, state.DateFrom, state.DateTo, state.Nearest = d.Date, "", "", false
	} else if d.DateFrom != "" || d.DateTo != "" {
		state.Date, state.DateFrom, state.DateTo, state.Nearest = "", d.DateFrom, d.DateTo, false
	} else if d.Nearest {
		state.Date, state.DateFrom, state.DateTo, state.Nearest = "", "", "", true
	}
	dateChanged:=state.Date != previous.Date || state.DateFrom != previous.DateFrom || state.DateTo != previous.DateTo
	if dateChanged && !selectsRangeSlot(previous,d) || state.After != previous.After || state.AfterExclusive != previous.AfterExclusive || d.Alternative {
		state.clearOffer()
	}
	d.Secondary = secondary
	if wording := d.RequestedService; wording != "" {
		state.RequestedService = wording
	}
	if catalogAnswer == "" && len(secondary) > 0 && decide("booking_consultation", map[string]bool{
		"consultation_requested": slices.Contains(secondary, "intent_consultation"),
		"service_unresolved":     state.Service.ID == 0 || state.Branch.ID == 0 || d.ChangeService,
		"schedule_supplied":      d.Date != "" || d.DateFrom != "" || d.DateTo != "" || d.Time != "" || d.After != "" || d.Nearest || len(d.Alternatives) > 0,
	}) == "read_service_information" {
		if attached, _ := ctx.Value(botAttachmentContextKey{}).(bool); attached {
			handoff("consultation_media_requires_human_assessment_mvp")
			return turn
		}
		query := in
		query.State = *state
		scope := d.BranchIDs
		if state.BranchFromVisit {
			scope = nil
		}
		catalogAnswer, _ = consult(query, scope)
		if catalogAnswer == "" {
			turn.question("intent_consultation").Result = "blocked"
			return turn
		}
		turn.question("intent_consultation").Result = "ready"
	}
	if p := state.ProfileSuggestion; p != nil {
		state.BranchFromVisit = p.GuessedBranch
		if p.Awaiting {
			state.Step, state.Pending, draft.Action = "branch", []string{"branch"}, "ask_branch"
			turn.Reply = renderBotPrompt("profile_branch", "{branch}", p.Address)
			if len(p.Services) != 0 {
				turn.Reply = renderBotPrompt("profile_services", "{branch}", p.Address, "{service}", p.title())
			}
			addEvent("conversation-ux", "ok", draft.Action, time.Now()).Detail = "client_profile"
			return turn
		}
	}
	in.State = *state
	askAvailableBranches := func() bool {
		policy := activeSpecBundle.baseServices
		rule, ok := policy.availabilityRule(ctx, *state)
		if len(absentBranches) == 0 && !*policy.Availability.CheckBeforeBranch {
			return false
		}
		if !ok {
			// Outside the configured aliases, only a complete catalog title is evidence.
			key := serviceKey(state.RequestedService)
			_, configured := policy.lookup[key]
			if configured || key == "" || state.Intent != "intent_booking_create" || state.RequestedMaster != "" ||
				state.MasterLevel != "" || state.Service.ID != 0 || len(state.Alternatives) != 0 || len(state.Participants) != 0 {
				return false
			}
			rule.CatalogName = state.RequestedService
		}
		var addresses, excluded []string
		var matchingIDs []int64
		for _, branch := range branches {
			address := bookingBranchAddress(branch)
			if absentBranches[branch.ID] {
				excluded = append(excluded, address)
				continue
			}
			menu, cached := consultedMenus[branch.ID]
			if !cached {
				started := time.Now()
				var readErr error
				menu, readErr = booking.GetServices(ctx, branch.ID)
				if readErr != nil {
					addEvent("service-catalog-read", "error", "catalog_unavailable", started).Detail = safeCause(readErr)
					fail("catalog_unavailable")
					return true
				}
				addEvent("service-catalog-read", "ok", "branch_catalog", started)
				traceCatalog(ctx, branch.ID, menu)
			}
			if rule.offered(menu, state.RequestedService) {
				matchingIDs = append(matchingIDs, branch.ID)
				if !slices.Contains(addresses, address) {
					addresses = append(addresses, address)
				}
			}
		}
		if !ok && len(matchingIDs) == 0 {
			return false
		}
		state.Branch, state.Service, state.Master = BookingBranch{}, BookingService{}, BookingMaster{}
		state.BranchChoices, state.FlexibleBooking, state.BranchFromVisit = nil, nil, false
		state.clearOffer()
		draft.Action = "ask_branch"
		key := "service_branch_addresses"
		switch len(matchingIDs) {
		case 0:
			key, draft.Action = "service_missing_in_network", "ask_service"
		case 1:
			key = "service_single_address"
			state.ProposedBranchID = matchingIDs[0]
		}
		turn.Reply = renderBotPrompt(key, "{service}", rule.CatalogName, "{addresses}", strings.Join(addresses, ", "))
		if len(excluded) != 0 && len(addresses) != 0 {
			turn.Reply = renderBotPrompt("service_missing_in_branch", "{branch}", strings.Join(excluded, ", "), "{service}", rule.CatalogName) + "\n" + turn.Reply
		}
		addEvent("conversation-ux", "ok", draft.Action, time.Now()).Detail = uxSpecPath + " · " + key
		if detailed {
			traceLog.data(addresses, turn.Reply)
		}
		return true
	}
	if d.BranchUnclear {
		if askAvailableBranches() {
			return turn
		}
		draft.Action = "ask_branch"
		return turn
	}
	if *activeSpecBundle.dialogPolicy.StaffBranch && len(branches) > 1 && len(d.BranchIDs) == 0 && d.BranchID == 0 &&
		state.Branch.ID == 0 && len(state.BranchChoices) == 0 && state.RequestedMaster != "" &&
		!d.AnyMaster && !d.UseLastVisit && !slices.ContainsFunc(state.Alternatives, alternativeMasters) {
		saved := snapshot.After["Branch"]
		if saved.Value == "" || strings.HasPrefix(saved.Source, "visit:") || strings.HasPrefix(saved.Source, "staff:") {
			started := time.Now()
			name := state.RequestedMaster
			if prior := snapshot.After["Master"].Value; len(catalogWords(name)) == 1 && len(catalogWords(prior)) == 2 &&
				slices.Contains(catalogWords(prior), catalogWords(name)[0]) {
				name = prior
			}
			matches, lookupErr := staffDirectoryMatches(ctx, booking, branches, name)
			var pref staffPreference
			query := *state
			query.RequestedMaster = name
			if lookupErr == nil {
				policy := activeSpecBundle.baseServices
				i, known := policy.lookup[serviceKey(query.RequestedService)]
				generic := known && len(policy.Rules[i].ByGender) > 0 && query.Service.ID == 0
				if ownBooking && (!useMemory || memoryIndex >= 0) && len(state.Alternatives) == 0 && (generic || len(matches) > 1) {
					pref = staffHistoryPreference(ctx, booking, matches, name, now, addEvent)
					if generic && !strings.HasPrefix(facts["GenderHint"].Source, "haircut:") {
						if phrase := pref.service(query.RequestedService); phrase != "" {
							query.RequestedService = phrase
						}
					}
				}
				matches, lookupErr = filterStaffAvailability(ctx, booking, matches, query)
			}
			if lookupErr != nil {
				addEvent("master-directory-read", "error", "masters_unavailable", started)
			} else if len(matches) == 1 {
				match := matches[0]
				if query.RequestedService != state.RequestedService {
					d.RequestedService, state.RequestedService = query.RequestedService, query.RequestedService
				}
				d.BranchIDs, d.BranchID = []int64{match.branch.ID}, match.branch.ID
				d.RequestedMaster, state.RequestedMaster = match.master.Name, match.master.Name
				in.State = *state
				event := addEvent("master-directory-read", "ok", "Филиал определён по мастеру", started)
				event.Detail = shortBranchName(match.branch.Name)
				if detailed {
					traceLog.data(match.master.Name, match.branch.Name)
				}
				if memoryIndex >= 0 && staffNameMatches(snapshot.After["Master"].Value, match.master.Name) {
					rememberBranch(match.branch, "staff")
				}
			} else {
				if len(matches) > 1 {
					var options []BookingBranch
					for _, branch := range branches {
						if slices.ContainsFunc(matches, func(m staffBranchMatch) bool { return m.branch.ID == branch.ID }) {
							options = append(options, branch)
							if branch.ID == pref.branchID {
								previousAddress = shortBranchName(branch.Name)
							}
						}
					}
					if len(options) > 1 {
						in.Branches = options
					}
				}
				addEvent("master-directory-read", "ok", "Нет однозначного филиала мастера", started)
			}
		}
	}
	if question := decide("after_initial_parameters", map[string]bool{
		"date_context_resolved": !d.DateNeedsClarification,
		"service_wording_missing": state.RequestedService == "",
		"saved_service_missing": state.Service.ID == 0 && len(state.FlexibleBooking) == 0,
		"no_branch_resolution": len(d.BranchIDs) == 0 && d.BranchID == 0,
		"no_saved_branch": previous.Branch.ID == 0 && len(previous.BranchChoices) == 0,
		"multiple_branches": len(branches) > 1,
	}); question != "continue_booking" {
		draft.Action = question
		return turn
	}
	advisor, advisory := model.(botOutputAdvisor)
	if advisory && advisor.ClarificationEnabled() && !d.Confirm && !d.browse {
		dispatch("Вызываю модель проверки неоднозначности", "Проверить, нужен ли дополнительный вопрос")
		adviceCtx, cancel := context.WithTimeout(ctx, time.Duration(activeSpecBundle.modelLimits.TurnComponentTimeoutSeconds)*time.Second)
		start := time.Now()
		clarify, usage, err := advisor.Clarify(adviceCtx, d, previous.Step)
		cancel()
		turn.Usage.add(usage)
		if err != nil {
			if ctx.Err() != nil {
				return turn
			}
			addEvent("orchestrator-model", "error", "advice_unavailable", start)
			failureAction("advice_unavailable")
		} else if advice := decide("booking_advisory", map[string]bool{
			"model_suggests_clarification": clarify,
			"date_context_resolved": !d.DateNeedsClarification,
			"no_new_date_range": d.DateFrom == "" && d.DateTo == "",
			"no_new_branch": len(d.BranchIDs) == 0 && d.BranchID == 0,
			"no_new_date": d.Date == "",
			"no_new_time": d.Time == "",
			"no_master_preference_change": !d.AnyMaster,
			"no_alternative": !d.Alternative,
			"no_secondary_intent": len(d.Secondary) == 0,
			"awaiting_slot": previous.Step == "slot",
		}); advice == "handoff" {
			addEvent("orchestrator-model", "ok", "advice_handoff", start)
			handoff(state.Intent)
			return turn
		} else if advice == "clarify_slot" {
			addEvent("orchestrator-model", "ok", "ambiguous_slot_reply", start)
			draft.Action = "clarify_slot"
			return turn
		} else if clarify {
			addEvent("orchestrator-model", "ok", "advice_continue", start)
		} else {
			addEvent("orchestrator-model", "ok", "advice_no_clarification", start)
		}
	}

	branchChoice := d
	if d.DateNeedsClarification {
		if len(d.BranchIDs) > 0 {
			state.BranchChoices = slices.Clone(d.BranchIDs)
		}
		state.Date, state.DateFrom, state.DateTo, state.Nearest = "", "", "", false
		state.Options, state.Selected, state.OfferID, state.ConfirmedOfferID, state.OfferAt = nil, nil, "", "", time.Time{}
		state.Step, state.Pending = "date", []string{"date"}
		draft.Action = botDateClarification(ctx, in.Message, d.Month, decide)
		return turn
	}
	choiceIDs := previous.BranchChoices
	if decide("branch_scope_source", map[string]bool{"explicit_branch_scope": len(d.BranchIDs) > 0}) == "use_explicit_scope" {
		choiceIDs = d.BranchIDs
	}
	staffPreference := state.hasStaffPreference() && !priceOnly && state.Selected == nil && (state.Date != "" || state.DateFrom != "" || state.DateTo != "" || state.Nearest)
	if len(choiceIDs) == 0 && (staffPreference || len(state.Alternatives)>0 || d.Nearest || state.Nearest || state.DateFrom != "" || state.DateTo != "") {
		if state.Branch.ID != 0 {
			choiceIDs = []int64{state.Branch.ID}
		} else if len(branches) == 1 {
			choiceIDs = []int64{branches[0].ID}
		}
	}
	// Both search paths must validate remembered IDs against the current
	// branch catalog. Multiple branches must not overwrite one another.
	normalizeBooking := func(input botModelInput, instruction, component, stage string) (botDecision, error) {
		choice, err := route(input, instruction, component, stage)
		if err != nil {
			return choice, err
		}
		branch := input.State.Branch.ID
		switch instruction {
		case botServiceInstruction:
			if _, suggested := proposals[proposalKey{branch, choice.ServiceID}]; suggested {
				break
			}
			fact := facts["Service"]
			if fact.Value == "" || serviceKey(fact.Value) != serviceKey(input.State.RequestedService) ||
				absentBranches[branch] || choice.ServiceAmbiguous || len(choice.CandidateIDs) != 0 {
				break
			}
			if choice.ServiceID == 0 && input.State.Service.ID == 0 {
				choice.ServiceID = rememberedServiceID(fact, branch, input.Services)
			}
			for _, service := range input.Services {
				if service.ID != 0 && service.ID == choice.ServiceID && len(choiceIDs) <= 1 {
					fact.BranchID, fact.CatalogID, fact.CatalogName = branch, service.ID, service.Name
					saveFact("Service", fact)
					break
				}
			}
		case botTimingInstruction:
			// Only the preference extraction stage may release an explicit choice.
			// Re-resolve on this branch even if timing returned a different ID.
			if branchChoice.AnyMaster {
				choice.AnyMaster, choice.MasterID = true, 0
			} else if input.State.MasterLevel != "" {
				choice.AnyMaster = false
			}
			if name := input.State.RequestedMaster; name != "" && !branchChoice.AnyMaster {
				choice.AnyMaster = false
				choice.MasterID = uniqueMemoryMaster(memoryFact{Value: name}, branch, input.Masters).ID
			}
			fact := facts["Master"]
			master := uniqueMemoryMaster(fact, branch, input.Masters)
			if master.ID == 0 || choice.AnyMaster || branchChoice.AnyMaster ||
				!staffNameMatches(input.State.RequestedMaster, master.Name) {
				break
			}
			if choice.MasterID == 0 && input.State.Master.ID == 0 {
				choice.MasterID = master.ID
			}
			if len(choiceIDs) <= 1 && choice.MasterID == master.ID {
				fact.BranchID, fact.CatalogID, fact.CatalogName = branch, master.ID, master.Name
				saveFact("Master", fact)
			}
		}
		return choice, nil
	}
	runFlexible := func(choiceIDs []int64, choice botDecision) {
		flex := botFlexibleInput{Context: ctx, Booking: booking, Input: in, BranchIDs: choiceIDs, Decision: choice, offerStaff:offerStaff,
			Previous: flexiblePrevious(previous, *state), Now: now, Trace: trace, Dispatch: dispatch, Event: addEvent, Normalize: normalizeBooking, Fail: fail, Handoff: handoff, Decide: decide, CatalogSource: catalogSource}
		if previous.Step == "master" && previous.OfferID != "" && !choice.ChangeService && !choice.Alternative &&
			!now.Before(previous.OfferAt) && now.Sub(previous.OfferAt) <= botOfferTTL() {
			flex.masterOptions = previous.Options
		}
		flex.run(&turn, &draft)
		if draft.Action == "ask_service" && len(absentBranches) > 0 && len(absentBranches) == len(choiceIDs) && askAvailableBranches() {
			return
		}
		namedMasterConflict = flex.namedMasterConflict
		if turn.Reply != "" {
			addEvent("conversation-ux", "ok", draft.Action, time.Now())
			if detailed {
				traceLog.data(state.Options, turn.Reply)
			}
		}
	}
	if len(state.Alternatives)>0 && len(choiceIDs)==0 {
		draft.Action = "ask_branch"
		return turn
	}
	path:=decide("booking_path", map[string]bool{
		"staff_preference": staffPreference,
		"several_branches": len(choiceIDs) > 1,
		"branch_available": len(choiceIDs) > 0,
		"wants_nearest": d.Nearest,
		"has_date_range": len(state.Alternatives)>0 || state.DateFrom != "" || state.DateTo != "" || previous.DateFrom != "" || previous.DateTo != "",
		"previously_flexible": previous.Nearest || len(previous.BranchChoices) > 1,
	})
	if len(state.Alternatives)>0 && path!="use_flexible_search" {
		// Never pass linked constraints to a handler that cannot enforce them.
		fail("timing_output_invalid")
		return turn
	}
	if path == "use_flexible_search" {
		runFlexible(choiceIDs, branchChoice)
		return turn
	}
	if len(choiceIDs) == 1 {
		d.BranchID = choiceIDs[0]
	}
	state.BranchChoices, state.FlexibleBooking, state.Nearest = nil, nil, false
	switch decide("single_branch_source", map[string]bool{
		"explicit_branch": d.BranchID != 0,
		"saved_branch": state.Branch.ID != 0,
		"only_catalog_branch": len(branches) == 1,
	}) {
	case "use_explicit_branch":
		for _, branch := range branches {
			if d.BranchID == branch.ID {
				state.Branch = branch
				break
			}
		}
	case "validate_saved_branch":
		index := slices.IndexFunc(branches, func(branch BookingBranch) bool { return branch.ID == state.Branch.ID })
		if index < 0 {
			state.Branch = BookingBranch{}
		} else {
			state.Branch = branches[index]
		}
	case "use_catalog_branch":
		state.Branch = branches[0]
	case "leave_branch_unresolved":
		state.Branch = BookingBranch{}
	}
	ask := func(step, action string) {
		state.Step, state.Pending = step, []string{step}
		draft.Action = action
	}
	masterMissing := func() {
		state.Master = BookingMaster{}
		action := decide("flexible_before_search", map[string]bool{
			"master_missing": true, "named_master": state.RequestedMaster != "", "service_missing": state.Service.ID == 0,
		})
		if action == "handoff" {
			handoff(state.Intent)
			return
		}
		namedMasterConflict = action == "ask_service" && state.RequestedMaster != ""
		ask(activeSpecBundle.bookingSteps[action], action)
	}
	resetOffer := state.clearOffer
	if state.OfferID != "" && (now.Before(state.OfferAt) || now.Sub(state.OfferAt) > botOfferTTL()) {
		resetOffer()
		event := addEvent("validation", "expired", "offer_timeout", time.Now())
		if activeSpecBundle != nil {
			event.Detail = draftOfferTTLRuleID + " = " + botOfferTTL().String()
		}
	}
	if decide("after_branch_resolution", map[string]bool{"branch_changed": state.Branch.ID != previous.Branch.ID}) == "reset_branch_dependents" {
		state.Service, state.Master = BookingService{}, BookingMaster{}
		resetOffer()
	}
	switch decide("branch_question", map[string]bool{"branch_missing": state.Branch.ID == 0}) {
	case "handoff":
		handoff(state.Intent)
		return turn
	case "ask_branch":
		if askAvailableBranches() {
			return turn
		}
		ask("branch", "ask_branch")
		return turn
	}
	start := time.Now()
	dispatch("Запрашиваю услуги "+catalogSource, "Получить каталог выбранного филиала")
	services, err := booking.GetServices(ctx, state.Branch.ID)
	if err != nil {
		addEvent("service-catalog-read", "error", "catalog_unavailable", start)
		fail("catalog_unavailable")
		return turn
	}
	addEvent("service-catalog-read", "ok", "branch_catalog", start)
	traceCatalog(ctx, state.Branch.ID, services)
	services = state.ProfileSuggestion.menu(state.Branch.ID, services)
	in.State = *state
	in.Now, in.Services = routingNow(state.Branch), services
	dispatch("Вызываю нормализацию услуги", "Сопоставить услугу из сообщения с каталогом")
	recheckStaff := state.Selected != nil && state.OfferID != "" && (state.hasStaffPreference() || consent) && branchChoice.Confirm
	if recheckStaff {
		d = botDecision{ServiceID: state.Selected.ServiceID}
	} else {
		d, err = normalizeBooking(in, botServiceInstruction, "booking-extraction", "service_parameters_checked")
	}
	if err != nil {
		return turn
	}
	if absentBranches[state.Branch.ID] && askAvailableBranches() {
		return turn
	}
	if d.ServiceAmbiguous {
		state.Service, state.Master = BookingService{}, BookingMaster{}
		resetOffer()
	}
	if decide("service_source", map[string]bool{"explicit_service": d.ServiceID != 0}) == "use_explicit_service" {
		state.Service.ID = d.ServiceID
	}
	index := slices.IndexFunc(services, func(service BookingService) bool { return service.ID == state.Service.ID })
	if index >= 0 {
		state.Service = services[index]
	} else {
		state.Service = BookingService{}
	}
	if decide("after_service_resolution", map[string]bool{"service_changed": state.Service.ID != previous.Service.ID}) == "reset_service_dependents" {
		state.Master = BookingMaster{}
		resetOffer()
	}
	switch decide("service_question", map[string]bool{"service_missing": state.Service.ID == 0}) {
	case "handoff":
		handoff(state.Intent)
		return turn
	case "ask_service":
		ask("service", "ask_service")
		return turn
	}
	level := state.MasterLevel
	if recheckStaff && state.OfferTier != "" {
		level = state.OfferTier
	}
	if wrongServiceTier(state.Service, level, services) ||
		(recheckStaff && (state.Service.Name != previous.Service.Name || state.LevelRequired && level != state.MasterLevel)) {
		resetOffer()
		state.Master = BookingMaster{}
		masterMissing()
		return turn
	}
	if priceOnly && state.Service.ID != 0 {
		turn.Reply = catalogPriceText(state.Service)
		if state.Service.PriceMin != nil && state.Service.PriceMax != nil {
			turn.Reply = renderBotPrompt("service_details", "{service}", state.Service.Name, "{details}", turn.Reply)
		}
		if previous.Intent == "intent_booking_create" {
			version := state.Version
			*state = previous
			state.Version = version
		}
		addEvent("conversation-ux", "ok", "answer_price", time.Now())
		return turn
	}
	start = time.Now()
	dispatch("Запрашиваю мастеров "+catalogSource, "Узнать, кто оказывает выбранную услугу")
	masters, err := booking.GetMasters(ctx, state.Branch.ID, state.Service.ID)
	if err != nil {
		addEvent("master-directory-read", "error", "masters_unavailable", start)
		fail("masters_unavailable")
		return turn
	}
	addEvent("master-directory-read", "ok", "service_binding", start)
	in.State = *state
	allMasters := masters
	masters = serviceStaff(masters, state.Service, level, services...)
	traceMasters(ctx, state.Branch.ID, state.Service.ID, level, allMasters, masters)
	if state.MasterLevel != "" && len(masters) == 0 && (!state.hasStaffPreference() || recheckStaff) {
		resetOffer()
		state.Master = BookingMaster{}
		masterMissing()
		return turn
	}
	in.Masters = masters
	offerStaff[proposalKey{state.Branch.ID,state.Service.ID}]=masters
	dispatch("Вызываю нормализацию параметров записи", "Сопоставить мастера и уточнить дату и время")
	if recheckStaff && state.Selected != nil {
		d = botDecision{MasterID: state.Selected.MasterID, Confirm: true}
		if consent && state.Master.ID == 0 && !state.hasStaffPreference() {
			// A slot may identify the master even when the search was unrestricted.
			// Keep the scope unchanged. sameBotSlot checks the exact master below.
			d.MasterID = 0
		}
	} else {
		d, err = normalizeBooking(in, botTimingInstruction, "booking-extraction", "master_parameters_checked")
	}
	if err != nil {
		recoverMasterChoice(ctx, booking, &turn, &draft, botFlexibleBranch{Branch: state.Branch, Service: state.Service, Catalog: services, Masters: masters, Today: in.Now}, addEvent, fail)
		return turn
	}
	d.Secondary = secondary
	switch decide("timing_resolution", map[string]bool{
		"no_branch_date": branchChoice.Date == "",
		"date_needs_clarification": d.DateNeedsClarification,
		"date_range_present": d.DateFrom != "" || d.DateTo != "",
	}) {
	case "clarify_date":
		resetOffer()
		state.Date, state.DateFrom, state.DateTo = "", "", ""
		ask("date", botDateClarification(ctx, in.Message, d.Month, decide))
		return turn
	case "use_flexible_search":
		state.Date, state.DateFrom, state.DateTo = "", d.DateFrom, d.DateTo
		runFlexible([]int64{state.Branch.ID}, d)
		return turn
	}
	useBranch := func(hasValue bool) bool {
		return decide("timing_source", map[string]bool{"timing_value_present": hasValue}) == "use_branch_value"
	}
	dateSource := decide("timing_source", map[string]bool{
		"timing_value_present": d.Date != "",
		"extracted_date_conflict": extractedDate != "" && extractedDate == branchChoice.Date && d.Date != "" && d.Date != extractedDate,
	})
	if dateSource == "use_branch_value" {
		d.Date = branchChoice.Date
	}
	if useBranch(d.After != "") {
		d.After, d.AfterExclusive = branchChoice.After, branchChoice.AfterExclusive
	}
	if useBranch(d.Time != "") {
		d.Time = branchChoice.Time
	}
	d.Confirm = d.Confirm || branchChoice.Confirm
	d.AnyMaster = d.AnyMaster || branchChoice.AnyMaster
	if d.AnyMaster {
		state.RequestedMaster, state.MasterLevel = "", ""
		state.LevelRequired, state.MasterPreferred = false, false
		d.MasterID = 0
	}
	if state.RequestedMaster != "" && d.MasterID == 0 && !state.MasterPreferred {
		resetOffer()
		masterMissing()
		return turn
	}
	switch decide("master_source", map[string]bool{"explicit_master": d.MasterID != 0, "any_master": d.AnyMaster}) {
	case "clear_master":
		state.Master = BookingMaster{}
	case "use_explicit_master":
		state.Master.ID = d.MasterID
	}
	if state.Master.ID != 0 {
		index := slices.IndexFunc(masters, func(master BookingMaster) bool { return master.ID == state.Master.ID })
		if index < 0 {
			state.Master = BookingMaster{}
			resetOffer()
			masterMissing()
			return turn
		}
		state.Master = masters[index]
	}
	if d.Date != "" {
		state.Date = d.Date
	}
	if d.After != "" {
		state.After, state.AfterExclusive = d.After, d.AfterExclusive
	}
	if d.Time != "" {
		state.PreferredTime = d.Time
	}
	if d.Time == "" && previous.Step != "slot" && previous.Step != "confirmation" && !d.Alternative && !d.Confirm {
		d.Time = state.PreferredTime
	}
	if decide("after_booking_parameter_change", map[string]bool{
		"date_changed": state.Date != previous.Date,
		"time_constraint_changed": state.After != previous.After || state.AfterExclusive != previous.AfterExclusive,
		"master_changed": state.Master.ID != previous.Master.ID,
		"alternative_requested": d.Alternative,
	}) == "clear_offer" {
		resetOffer()
	}
	addEvent("validation", "ok", "tenant_branch_service_master_and_offer_scope", time.Now())
	draft.DiscussPrice = catalogAnswer == "" && slices.Contains(d.Secondary, "intent_consultation")
	switch decide("before_search", map[string]bool{
		"price_requested": draft.DiscussPrice,
		"offer_unchanged": previous.OfferID == state.OfferID,
		"step_unchanged": previous.Step == state.Step,
		"no_new_date": d.Date == "",
		"no_new_time": d.Time == "",
		"no_new_time_bound": d.After == "",
		"no_confirmation": !d.Confirm,
		"date_missing": state.Date == "" || state.Date < in.Now.Format(time.DateOnly),
	}) {
	case "answer_price":
		draft.Action = "answer_price"
		return turn
	case "ask_date":
		ask("date", "ask_date")
		return turn
	}
	search := func() ([]BookingSlot, error) {
		start := time.Now()
		dispatch("Запрашиваю свободное время "+catalogSource, "Проверить доступность окон по параметрам записи")
		slots, err := booking.SearchAvailableSlots(ctx, BookingSlotQuery{BranchID: state.Branch.ID, ServiceID: state.Service.ID, MasterID: state.Master.ID, Date: state.Date})
		if err != nil {
			addEvent("slot-search", "error", "slot_query_failed", start)
			return nil, err
		}
		filtered, rejected := botFilterSlots(slots, state.Branch.ID, state.Service.ID, state.Master.ID, masters, state.Date, state.After, state.AfterExclusive, in.Now)
		addEvent("slot-search", "ok", "branch_service_master_date_verified", start)
		traceSlots(ctx, state.Branch.ID, state.Service.ID, state.Master.ID, state.Date, *state, slots, filtered, rejected)
		return filtered, nil
	}
	if decide("before_confirmation", map[string]bool{
		"explicit_confirmation": d.Confirm,
		"no_new_time": d.Time == "" && !d.ClearTime && !branchChoice.ClearTime,
		"selected_slot_present": state.Selected != nil,
		"offer_present": state.OfferID != "",
		"awaiting_confirmation": previous.Step == "confirmation",
		"same_offer": previous.OfferID == state.OfferID,
	}) == "recheck_slot" {
		ctx = withFreshAvailability(ctx)
		slots, err := search()
		switch decide("after_confirmation_recheck", map[string]bool{
			"read_failed": err != nil,
			"selected_slot_available": err == nil && slices.ContainsFunc(slots, func(slot BookingSlot) bool {
				return sameBotSlot(slot, *state.Selected)
			}),
		}) {
		case "handoff":
			fail("slot_recheck_failed")
			return turn
		case "confirmed_in_test_only":
			state.ConfirmedOfferID, state.Step, state.Pending = state.OfferID, "confirmed_draft", nil
			draft.Action = "confirmed_in_test_only"
			addEvent("confirmation", "ok", "current_offer_rechecked", time.Now())
			return turn
		case "search_new_slots":
			resetOffer()
			draft.PreviousSlotUnavailable = true
		}
	}
	slots, err := search()
	if err != nil {
		fail("slot_query_failed")
		return turn
	}
	var selected []BookingSlot
	if d.Time != "" {
		candidates := slots
		if len(state.Options) > 0 && state.OfferID == previous.OfferID {
			candidates = slices.DeleteFunc(slices.Clone(slots), func(slot BookingSlot) bool {
				return !slices.ContainsFunc(state.Options, func(offered BookingSlot) bool { return sameBotSlot(offered, slot) })
			})
		}
		for _, slot := range candidates {
			if slot.StartAt.Format("15:04") == d.Time {
				selected = append(selected, slot)
			}
		}
	}
	if _, proposed := proposals[proposalKey{state.Branch.ID, state.Service.ID}]; proposed && len(selected) > 0 && (previous.Step != "slot" || previous.OfferID == "" || branchChoice.ChangeService) {
		slots, selected = selected, nil
	}
	switch decide("after_search", map[string]bool{
		"no_slots": len(slots) == 0,
		"unique_selected_slot": len(selected) == 1,
		"multiple_selected_slots": len(selected) > 1,
	}) {
	case "handoff":
		resetOffer()
		handoff(state.Intent)
		return turn
	case "no_slots":
		resetOffer()
		ask("date", "no_slots")
		return turn
	case "ask_confirmation":
		state.Selected, state.OfferID, state.ConfirmedOfferID, state.OfferAt = &selected[0], trace, "", now
		master := slices.IndexFunc(masters, func(master BookingMaster) bool { return master.ID == selected[0].MasterID })
		draft.Master = masters[master].Name
		draft.Times = []string{selected[0].StartAt.Format("15:04")}
		ask("confirmation", "ask_confirmation")
		return turn
	case "ask_master":
		candidate := botFlexibleBranch{Branch: state.Branch, Service: state.Service, Catalog: services, Masters: masters, Master: state.Master, Today: in.Now}
		if offerMasterChoice(&turn, &draft, candidate, selected, trace, now) {
			addEvent("conversation-ux", "ok", draft.Action, time.Now()).Detail = slotOfferSpecPath + " · master_choice_at"
			if detailed {
				traceLog.data(state.Options, turn.Reply)
			}
			return turn
		}
		draft.Times = []string{d.Time}
		ask("master", "ask_master")
		return turn
	}
	if d.Time != "" && activeSpecBundle.searchPolicy.SuggestNearby &&
		!slices.ContainsFunc(slots, func(slot BookingSlot) bool { return slot.StartAt.Format("15:04") == d.Time }) {
		nearby := nearbySearch{times: []string{d.Time}}
		for _, slot := range slots {
			nearby.consider(slot, nearby.times, *state)
		}
		if options, closeEnough := nearby.closest(activeSpecBundle.searchPolicy); len(options) > 0 {
			resetOffer()
			state.Options, state.OfferID, state.OfferAt = options, trace, now
			(botFlexibleInput{Context: ctx, Event: addEvent}).offerNearby(&turn, &draft, nearby.times, closeEnough,
				[]botFlexibleBranch{{Branch: state.Branch, Service: state.Service, Masters: masters, Catalog: services}})
			if draft.DiscussPrice {
				turn.Reply = catalogPriceText(state.Service) + "\n" + turn.Reply
			}
			return turn
		}
	}
	state.Options = selectFlexibleOfferSlots(slots, botSlotOfferLimit(), activeSpecBundle.flexibleRanking)
	state.Options = activeSpecBundle.timeSpread.spreadOptions(state.Options, slots)
	state.Selected, state.OfferID, state.ConfirmedOfferID, state.OfferAt = nil, trace, "", now
	if compact := activeSpecBundle.timeSpread.compactConfirmation(state, []botFlexibleBranch{{Branch: state.Branch, Service: state.Service, Masters: masters}}, false); compact != "" {
		turn.Reply = compact
		ask("confirmation", "ask_confirmation")
		return turn
	}
	times := []string{}
	for _, slot := range state.Options {
		clock := slot.StartAt.Format("15:04")
		if !slices.Contains(times, clock) {
			times = append(times, clock)
		}
	}
	draft.Times = times
	ask("slot", "offer_slots")
	if state.RequestedMaster!="" && state.Master.ID!=0 && !draft.PreviousSlotUnavailable {
		turn.verified.scope=botFlexibleBranch{Branch:state.Branch,Service:state.Service,Master:state.Master}
	}
	if len(state.Options) == 2 && state.Options[0].MasterID != state.Options[1].MasterID &&
		!draft.DiscussPrice && !draft.PreviousSlotUnavailable {
		turn.Reply = (botFlexibleInput{}).optionsText(botPrompt("flexible_offer_heading"), state.Options,
			[]botFlexibleBranch{{Branch: state.Branch, Service: state.Service, Masters: masters}})
		addEvent("conversation-ux", "ok", draft.Action, time.Now())
		if detailed {
			traceLog.data(state.Options, turn.Reply)
		}
	}
	return turn
}


func assignedMasterQuestion(message string) bool {
	text := serviceKey(message)
	return botPattern("assigned_master").MatchString(text) && !botPattern("master_change_request").MatchString(text)
}


func explicitPastVisit(message string, now time.Time) string {
	matches := botPattern("named_day").FindAllStringSubmatch(message, -1)
	if len(matches) != 1 || !botPattern("past_master_reference").MatchString(message) {
		return ""
	}
	m := matches[0]
	day, _ := strconv.Atoi(m[2])
	month, year := botMonthNumber(m[3]), now.Year()
	if m[4] != "" {
		year, _ = strconv.Atoi(m[4])
	} else if month > now.Month() || (month == now.Month() && day > now.Day()) {
		year--
	}
	date := time.Date(year, month, day, 0, 0, 0, 0, now.Location())
	if date.Day() != day || date.Format(time.DateOnly) >= now.Format(time.DateOnly) {
		return ""
	}
	return date.Format(time.DateOnly)
}

// Only one completed visit on the requested local day is a comparison target.
func pastMaster(ctx context.Context, records Booking, branches []BookingBranch, phone, date string, now time.Time) (BookingAppointment, error) {
	var visits []BookingAppointment
	for _, branch := range branches {
		zone, err := bookingLocation(branch, now.Location())
		if err != nil {
			return BookingAppointment{}, err
		}
		rows, err := records.GetVisitHistory(ctx, BookingClientQuery{BranchID: branch.ID, Phone: phone, DateFrom: date, DateTo: date})
		if err != nil {
			return BookingAppointment{}, err
		}
		for _, row := range rows {
			if row.BranchID == branch.ID && row.Attendance == 1 && row.StartAt.Before(now) && row.StartAt.In(zone).Format(time.DateOnly) == date {
				visits = append(visits, row)
			}
		}
	}
	visits = groupBotVisits(visits)
	if len(visits) != 1 {
		return BookingAppointment{}, nil
	}
	return visits[0], nil
}

func masterComparison(current, past BookingAppointment, day time.Time) string {
	value := renderBotPrompt("current_master", "{master}", current.MasterName)
	if strings.TrimSpace(past.MasterName) == "" {
		return value + " " + renderBotPrompt("unknown_past_master", "{day}", offerDay(day))
	}
	if current.BranchID == past.BranchID && current.MasterID > 0 && current.MasterID == past.MasterID {
		return renderBotPrompt("same_master", "{master}", current.MasterName)
	}
	if current.BranchID == past.BranchID && current.MasterID > 0 && past.MasterID > 0 {
		value = renderBotPrompt("different_master", "{master}", current.MasterName)
	}
	return value + " " + renderBotPrompt("past_master", "{day}", offerDay(day), "{master}", past.MasterName)
}

// Group only rows with the same authoritative visit ID. The input is newest first.
func groupBotVisits(items []BookingAppointment) []BookingAppointment {
	visits := make([]BookingAppointment, 0, len(items))
	indices := make(map[[2]int64]int)
	for _, item := range items {
		key := [2]int64{item.BranchID, item.VisitID}
		index, exists := indices[key]
		if item.VisitID != 0 && exists {
			visit := &visits[index]
			visit.Services = append(slices.Clone(visit.Services), item.Services...)
			if visit.MasterID != item.MasterID || visit.MasterName != item.MasterName {
				visit.MasterID, visit.MasterName = 0, ""
			}
			continue
		}
		if item.VisitID != 0 {
			indices[key] = len(visits)
		}
		visits = append(visits, item)
	}
	return visits
}

func botHistoryFiltersAllowed(request botDecision) bool {
	hasRange := request.DateFrom != "" || request.DateTo != ""
	hasNamedFilter := request.AppointmentRequest.ServiceFilter != "" ||
		request.AppointmentRequest.ServiceGroupFilter != "" || request.AppointmentRequest.MasterFilter != ""
	if request.AppointmentRequest.Mode == "current" {
		return !hasRange && request.AppointmentRequest.ServiceGroupFilter == ""
	}
	if request.AppointmentRequest.Mode != "last_visit" {
		return !hasRange && !hasNamedFilter
	}
	allowed := activeSpecBundle.historyFilters
	return (request.Date == "" || slices.Contains(allowed, "date")) &&
		(!hasRange || (request.Date == "" && slices.Contains(allowed, "date_range") &&
			validBookingRange(request.DateFrom, request.DateTo, activeSpecBundle.readLimits.AppointmentHistoryDays+1))) &&
		(request.AppointmentRequest.ServiceFilter == "" || slices.Contains(allowed, "service")) &&
		(request.AppointmentRequest.ServiceGroupFilter == "" || slices.Contains(allowed, "service_group")) &&
		(request.AppointmentRequest.MasterFilter == "" || slices.Contains(allowed, "master"))
}

// Backstop for direct service questions when extraction omits the filter.
// Calendar expressions and reminders are handled by the appointment extractor.

func appointmentServiceHint(message string) string {
	if match := botPattern("appointment_named_service").FindStringSubmatch(message); len(match) > 1 {
		return match[1]
	}
	return ""
}


func appointmentServiceMatches(item BookingAppointment, filter string) bool {
	terms := func(s string) []string {
		return botPattern("appointment_terms").FindAllString(strings.ReplaceAll(serviceKey(s), "ё", "е"), -1)
	}
	wanted := terms(filter)
	if len(wanted) == 0 {
		return false
	}
	return slices.ContainsFunc(item.Services, func(service BookingService) bool {
		available := terms(service.Name)
		for _, word := range wanted {
			if !slices.ContainsFunc(available, func(candidate string) bool {
				if word == candidate {
					return true
				}
				stem := strings.TrimRight(word, activeSpecBundle.language.ServiceEndings)
				return len([]rune(stem)) >= activeSpecBundle.language.ServiceStem && stem == strings.TrimRight(candidate, activeSpecBundle.language.ServiceEndings)
			}) {
				return false
			}
		}
		return true
	})
}

func botVisitMatchesFilters(item BookingAppointment, request botAppointmentRequest) bool {
	same := func(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }
	if request.MasterFilter != "" && !same(item.MasterName, request.MasterFilter) {
		return false
	}
	return request.ServiceFilter == "" || slices.ContainsFunc(item.Services, func(service BookingService) bool {
		return same(service.Name, request.ServiceFilter)
	})
}

func botHistoryGroupMatches(items []BookingAppointment, catalog []BookingService, group, namedService string) ([]BookingAppointment, bool, bool) {
	var categoryID int64
	categoryByService := make(map[int64]int64, len(catalog))
	for _, service := range catalog {
		if service.CategoryID == 0 {
			continue
		}
		categoryByService[service.ID] = service.CategoryID
		if strings.EqualFold(strings.TrimSpace(service.Category), group) {
			if categoryID != 0 && categoryID != service.CategoryID {
				return nil, false, false
			}
			categoryID = service.CategoryID
		}
	}
	if categoryID == 0 {
		return nil, false, false
	}
	var filtered []BookingAppointment
	complete := true
	for _, item := range items {
		matched, unknown := false, len(item.Services) == 0
		for _, service := range item.Services {
			if namedService != "" && !strings.EqualFold(strings.TrimSpace(service.Name), namedService) {
				continue
			}
			id := service.CategoryID
			if id == 0 {
				id = categoryByService[service.ID]
			}
			matched = matched || id == categoryID
			unknown = unknown || id == 0
		}
		if matched {
			filtered = append(filtered, item)
		} else if unknown {
			complete = false
		}
	}
	return filtered, true, complete
}

// Keep simultaneous records together so the usual clarification rule can resolve them.


func botVisitOrdinal(items []BookingAppointment, ordinal int64) (int, bool) {
	if ordinal < 1 || ordinal > int64(len(items)) {
		return -1, false
	}
	index := int(ordinal - 1)
	tiedWithPrevious := index > 0 && items[index].StartAt.Equal(items[index-1].StartAt)
	tiedWithNext := index+1 < len(items) && items[index].StartAt.Equal(items[index+1].StartAt)
	return index, tiedWithPrevious || tiedWithNext
}

// Provider errors and rejected model data have different recovery policies.
// A structurally invalid reply is never partially trusted, even if it happens
// to contain a valid-looking catalog ID.
func botFailureReason(component, stage, code string) string {
	switch code {
	case "model_timeout", "model_cancelled", "model_call_failed":
		if component == "router" {
			return "routing_unavailable"
		}
		return "normalization_unavailable"
	}
	if component == "router" {
		return "router_output_invalid"
	}
	switch stage {
	case "branch_parameters_checked", "master_parameters_checked":
		switch code {
		case "invalid_calendar_period", "invalid_or_conflicting_date_fields", "invalid_time_format", "conflicting_time_preferences":
			return "timing_output_invalid"
		case "invalid_service_group":
			return "service_output_invalid"
		case "unknown_master_level", "master_outside_catalog", "conflicting_master_preferences":
			return "master_output_invalid"
		}
		if stage == "branch_parameters_checked" {
			return "branch_output_invalid"
		}
		return "timing_output_invalid"
	case "service_parameters_checked":
		return "service_output_invalid"
	default:
		return "auxiliary_output_invalid"
	}
}

func botModelFailureCode(err error) string {
	switch {
	case errors.Is(err, errStructuredModelReply):
		return "model_output_structure_invalid"
	case errors.Is(err, errIncompleteModelReply):
		return "model_output_incomplete"
	case errors.Is(err, context.DeadlineExceeded):
		return "model_timeout"
	case errors.Is(err, context.Canceled):
		return "model_cancelled"
	default:
		return "model_call_failed"
	}
}

func botValidate(in botModelInput, d botDecision) error {
	if err:=validateParticipants(d.Participants);err!=nil{return err}
	explicitBranch := d.BranchID != 0 || len(d.BranchIDs) > 0
	if (d.AnyBranch && (d.BranchUnclear || d.UseLastVisit || explicitBranch)) ||
		(d.BranchUnclear && (d.UseLastVisit || explicitBranch)) ||
		(d.BranchID != 0 && len(d.BranchIDs) > 0 && (len(d.BranchIDs) != 1 || d.BranchIDs[0] != d.BranchID)) {
		return errors.New("conflicting_branch_preferences")
	}
	if d.MasterLevel != "" && activeSpecBundle.bookingContext.patterns[d.MasterLevel] == nil {
		return errors.New("unknown_master_level")
	}
	if d.AnyMaster && (d.MasterID != 0 || d.RequestedMaster != "" || d.MasterLevel != "") {
		return errors.New("conflicting_master_preferences")
	}
	if (d.AfterExclusive && d.After == "") || (d.ClearTime && (d.After != "" || d.Time != "")) ||
		(d.Time != "" && d.After != "" && (d.Time < d.After || (d.Time == d.After && d.AfterExclusive))) {
		return errors.New("conflicting_time_preferences")
	}
	if d.ClearWishes && d.Wishes != "" {
		return errors.New("conflicting_wishes")
	}
	if d.Confirm && (len(d.Alternatives)>0 || d.ClearAlternatives || len(d.Participants)>0 || d.Alternative || d.ChangeService || d.ClearTime || d.ClearWishes) {
		return errors.New("conflicting_confirmation")
	}
	for i, id := range d.BranchIDs {
		if id <= 0 || !slices.ContainsFunc(in.Branches, func(b BookingBranch) bool { return b.ID == id }) {
			return errors.New("branch_outside_catalog")
		}
		if slices.Contains(d.BranchIDs[:i], id) {
			return errors.New("duplicate_branch_id")
		}
	}
	if !slices.Contains(botAllowedIntents(), d.Intent) {
		return errors.New("invalid_route_or_catalog_reference")
	}
	if d.BranchID != 0 && (d.BranchID < 0 || !slices.ContainsFunc(in.Branches, func(b BookingBranch) bool { return b.ID == d.BranchID })) {
		return errors.New("branch_outside_catalog")
	}
	if d.Match != nil {
		if err := d.Match.validate(in); err != nil {
			return err
		}
	}
	if in.State.Intent == "intent_consultation" || d.Match != nil {
		for i, id := range d.CandidateIDs {
			if d.ServiceID != 0 || id <= 0 || slices.Contains(d.CandidateIDs[:i], id) ||
				!slices.ContainsFunc(in.Services, func(s BookingService) bool { return s.ID == id }) {
				return errors.New("invalid_consultation_candidates")
			}
		}
	}
	if d.ServiceID != 0 && (d.ServiceID < 0 || !slices.ContainsFunc(in.Services, func(s BookingService) bool { return s.ID == d.ServiceID })) {
		return errors.New("service_outside_catalog")
	}
	if d.MasterID != 0 && (d.MasterID < 0 || !slices.ContainsFunc(in.Masters, func(m BookingMaster) bool { return m.ID == d.MasterID })) {
		return errors.New("master_outside_catalog")
	}
	if (d.Date != "" && !validBookingRange(d.Date, d.Date, 0)) ||
		(d.DateFrom != "" && !validBookingRange(d.DateFrom, d.DateFrom, 0)) ||
		(d.DateTo != "" && !validBookingRange(d.DateTo, d.DateTo, 0)) ||
		(d.DateFrom != "" && d.DateTo != "" && d.DateTo < d.DateFrom) ||
		(d.Date != "" && (d.DateFrom != "" || d.DateTo != "")) ||
		(d.DateNeedsClarification && (d.Date != "" || d.DateFrom != "" || d.DateTo != "")) ||
		(d.Nearest && (d.Date != "" || d.DateFrom != "" || d.DateTo != "" || d.DateNeedsClarification)) {
		return errors.New("invalid_or_conflicting_date_fields")
	}
	for _, value := range []string{d.Time, d.After} {
		if value != "" {
			if _, err := time.Parse("15:04", value); err != nil || len(value) != len("15:04") {
				return errors.New("invalid_time_format")
			}
		}
	}
	if d.Intent == "booking_declined" && (len(d.Secondary) > 0 || d.NewBooking || d.PriceOnly) {
		return errors.New("conflicting_booking_decline")
	}
	if d.Intent == "no_reply" && (len(d.Secondary) > 0 || d.NewBooking || d.PriceOnly) {
		return errors.New("conflicting_no_reply")
	}
	for i, intent := range d.Secondary {
		if intent == "no_reply" || intent == "booking_declined" || intent == d.Intent || slices.Contains(d.Secondary[:i], intent) || !slices.Contains(botAllowedIntents(), intent) {
			return errors.New("invalid_secondary_intent")
		}
	}
	return nil
}

func botStepForDebug(step string) string {
	if step == "" {
		return "нет активного шага"
	}
	return step
}

func (turn botTurn) NoReply() bool {
	return turn.Intent == "no_reply"
}

func (turn botTurn) TestTime() string {
	if turn.CreatedAt.IsZero() {
		return ""
	}
	return turn.CreatedAt.Format("02.01.2006 15:04:05 UTC-07:00")
}

func (turn botTurn) ReplyActionLabel() string {
	if turn.NoReply() {
		return botActionLabels["no_reply"]
	}
	if turn.State.Handoff != nil {
		return "Передать оператору"
	}
	for _, event := range turn.Events {
		if event.Component == "conversation-ux" && event.Result == "ok" {
			return botActionLabels[event.Reason]
		}
	}
	return ""
}

var botActionLabels = map[string]string{
	"close_booking_search": "Завершить подбор",
	"no_reply":               "Ответ не требуется",
	"clarify_intent":         "Уточнить запрос клиента",
	"clarify_slot":           "Уточнить выбранное время",
	"ask_branch":             "Уточнить филиал",
	"ask_service":            "Уточнить услугу",
	"ask_master":             "Уточнить мастера",
	"ask_date_month":         "Уточнить месяц",
	"ask_date_days":          "Уточнить числа",
	"no_slots_in_range":      "Предложить другой диапазон дат",
	"ask_date":               "Уточнить дату",
	"answer_service_information": "Сообщить цены и длительность",
	"answer_price":           "Сообщить стоимость",
	"offer_slots":            "Предложить свободное время",
	"ask_confirmation":       "Запросить подтверждение записи",
	"confirmed_in_test_only": "Зафиксировать тестовое подтверждение",
	"no_slots":               "Предложить выбрать другую дату",
	"ask_branch_for_level":   "Уточнить филиал для выбранной категории",
	"master_unavailable":     "Предложить другого мастера",
	"test_handoff":           "Передать оператору",
	"awaiting_operator":      "Дождаться оператора",
}

var botActionReasons = map[string]string{
	"close_booking_search": "Клиент отказался от новой записи без запроса других вариантов",
	"ask_date_month":         "Из запроса и истории неясно, о каком месяце речь",
	"ask_date_days":          "Месяц известен, но подходящий диапазон не определён",
	"no_slots_in_range":      "В проверенном диапазоне свободных окон нет",
	"no_reply":               "Роутер определил, что сообщение не требует ответа",
	"clarify_intent":         "Роутер не определил цель обращения",
	"clarify_slot":           "Выбранное время неоднозначно",
	"ask_branch":             "Филиал не определён",
	"ask_service":            "Услуга не определена",
	"ask_master":             "Мастер не определён",
	"ask_date":               "Для поиска нужна актуальная дата",
	"answer_service_information": "Условия проверены по каталогу услуг",
	"answer_price":           "Клиент спросил стоимость",
	"offer_slots":            "Есть доступные окна",
	"ask_confirmation":       "Клиент выбрал окно",
	"confirmed_in_test_only": "Клиент подтвердил, окно ещё доступно",
	"no_slots":               "Подходящих окон нет",
	"ask_branch_for_level":   "Нет подходящей категории в каталоге",
	"master_unavailable":     "Выбранный мастер недоступен для этой услуги",
	"awaiting_operator":      "Диалог уже ожидает оператора",
}

var debugStages = map[string]string{
	"orchestrator-start":    "Начало обработки",
	"orchestrator-route":    "Выбор сценария",
	"Router":                "Определение цели сообщения",
	"booking-extraction":    "Сопоставление параметров записи",
	"Нормализация":          "Запрос параметров у модели",
	"router":                "Выбор сценария",
	"branch-directory-read": "Проверка филиалов сети",
	"service-catalog-read":  "Услуги выбранного филиала",
	"master-directory-read": "Мастера по услуге",
	"slot-search":           "Поиск свободного времени",
	"validation":            "Проверка данных",
	"confirmation":          "Проверка подтверждения",
	"handoff":               "Причина передачи оператору",
	"orchestrator":          "Решение сценария",
	"orchestrator-model":    "Проверка неоднозначности",
	"Conversation UX":       "Запрос текста у модели",
	"conversation-ux":       "Подготовка ответа",
}

var debugReasons = map[string]string{
	"booking_declined": "Отказ от новой записи",
	"compound_booking": "Для нескольких клиентов или услуг нужно проверить совместимость записи с оператором",
	"staff_level": "Уровень мастера",
	"staff_specialization": "Специализация мастера",
	"staff_branch": "Филиал мастера",
	"staff_services": "Услуги мастера",
	"staff_unverified": "Не удалось подтвердить данные мастера",
	"alternative_plan_ready": "Определили, какие филиалы и дни проверить",
	"alternative_day_checked": "Проверили расписание по условиям варианта",
	"alternative_offer_ranked": "Отобрали окна с учётом предпочтений",
	"alternative_limit_exceeded": "Превышен лимит поиска, нужно сузить запрос",
	"alternative_master_unresolved": "Не удалось однозначно определить мастера",
	"base_service_selected": "В каталоге есть ровно одна базовая услуга по правилу YAML",
	"base_service_ambiguous": "Нет однозначного совпадения с базовой услугой из YAML",
	"base_service_absent": "Базовая услуга и её варианты отсутствуют в каталоге филиала",
	"router_output_invalid":                       "Ответ о цели обращения не прошёл проверку",
	"branch_output_invalid":                       "Не удалось надёжно определить филиал",
	"service_output_invalid":                      "Ответ об услуге не соответствует формату или каталогу",
	"master_output_invalid":                       "Ответ о мастере не соответствует каталогу или пожеланиям",
	"timing_output_invalid":                       "Не удалось надёжно определить параметры времени",
	"auxiliary_output_invalid":                    "Ответ модели для выбранного сценария не прошёл проверку",
	"advice_handoff": "После проверки выбрана передача оператору",
	"appointment_lookup_completed": "Получены сведения о записях",
	"last_visit_branch": "Нашли филиал последнего визита",
	"no_last_visit": "Филиал последнего визита не найден",
	"new_booking_task": "Начата новая запись, прошлые параметры сброшены",
	"spec_bundle_loaded":                          "Версия пакета спеков закреплена",
	"router_spec_rule":                            "Правило Router передано модели",
	"draft_intent_transition":                     "Применён переход из матрицы",
	"prepare_context":                              "Контекст подготовлен",
	"ambiguous_slot_reply":                         "Модель предложила уточнить выбранное время",
	"advice_continue":                              "Модель предложила уточнение, сценарий продолжен по проверенным параметрам",
	"advice_no_clarification":                      "Модель не предложила уточнений",
	"handoff_already_active":                       "Диалог уже ожидает оператора",
	"start_booking":                                "Запускаем сценарий записи",
	"courtesy_only":                                "Благодарность без нового запроса",
	"no_reply":                                     "Ответ не требуется",
	"branch_parameters_checked":                    "Проверили упоминание филиала",
	"service_parameters_checked":                   "Проверили упоминание услуги",
	"master_parameters_checked":                    "Проверили параметры записи и мастера",
	"eligible_branches":                            "Запросили доступные филиалы для сопоставления с сообщением клиента",
	"tenant_catalog":                               "Получили список филиалов этой сети",
	"branch_catalog":                               "Получили каталог услуг",
	"service_binding":                              "Проверили, кто оказывает услугу",
	"intent_consultation":                          "Консультация об услуге",
	"intent_booking_create":                        "Новая запись",
	"intent_booking_reschedule":                    "Перенос записи",
	"intent_booking_cancel":                        "Отмена записи",
	"intent_appointment_check":                     "Проверка записи",
	"intent_branch_hours":                          "Адрес или график",
	"intent_promo_welcome":                         "Акции",
	"intent_loyalty_samosale":                      "Программа лояльности",
	"intent_complaint_postservice":                 "Жалоба после визита",
	"handoff":                                      "Роутер выбрал передачу оператору",
	"operator_required":                            "Обращение требует участия оператора",
	"unknown":                                      "Цель обращения не определена",
	"branch_lookup_failed":                         "Не удалось получить филиалы",
	"branch_not_configured":                        "Нет доступных филиалов",
	"routing_unavailable":                          "Не удалось определить сценарий",
	"route_invalid_or_unavailable":                 "Результат маршрутизации недоступен или не прошёл проверку",
	"catalog_unavailable":                          "Каталог услуг недоступен",
	"masters_unavailable":                          "Не удалось получить мастеров",
	"normalization_invalid_or_unavailable":         "Параметры записи недоступны или не прошли проверку",
	"normalization_unavailable":                    "Не удалось извлечь параметры записи",
	"route_conflict":                               "Ответ модели противоречит выбранному сценарию",
	"slot_query_failed":                            "Не удалось проверить свободное время",
	"slot_recheck_failed":                          "Не удалось повторно подтвердить доступность времени",
	"offer_timeout":                                "Срок предложения истёк",
	"current_offer_rechecked":                      "Предложение повторно проверено",
	"tenant_branch_service_master_and_offer_scope": "Проверили соответствие выбранных данных каталогу сети",
	"branch_service_master_date_verified":          "Проверили расписание по выбранным параметрам",
	"draft_invalid_or_unavailable":                 "Черновик недоступен или не прошёл проверку",
}

func (event botEvent) StageLabel() string {
	if label := debugStages[event.Component]; label != "" {
		return label
	}
	return event.Component
}

func (event botEvent) Explanation() string {
	if event.Attempt > 0 && event.Result != "" && event.Result != "ok" && event.HTTPStatus < 400 {
		return event.Result
	}
	if event.Checkpoint != "" {
		if label := botActionLabels[event.Reason]; label != "" { return label }
		if label := traceActions[event.Reason]; label != "" { return label }
		return event.Reason
	}
	switch {
	case event.Result == "context deadline exceeded":
		return "Истекло время ожидания ответа модели"
	case event.HTTPStatus == 429 || event.Result == "rate_limited":
		return "Сервис ограничил частоту запросов"
	case event.HTTPStatus >= 400:
		return fmt.Sprintf("Сервис вернул ошибку HTTP %d", event.HTTPStatus)
	case event.Component == "handoff" && event.Reason == "intent_booking_reschedule":
		return "Бот запросил помощь оператора для переноса записи."
	case event.Component == "handoff" && event.Reason == "intent_booking_cancel":
		return "Бот запросил помощь оператора для отмены записи."
	case event.Component == "handoff" && event.Reason == "intent_consultation":
		return "Для консультации по услуге нужна помощь оператора."
	case event.Component == "handoff" && strings.HasPrefix(event.Reason, "intent_"):
		if label := debugReasons[event.Reason]; label != "" {
			return label + ". Бот предложил передать вопрос оператору."
		}
		return "Бот предложил передать вопрос оператору."
	case event.Component == "orchestrator" && event.Result == "test_handoff":
		return "Предложена передача оператору в тестовом режиме"
	case event.Component == "orchestrator" && event.Result == "draft_only" && botActionLabels[event.Reason] != "":
		return botActionLabels[event.Reason]
	case event.Component == "orchestrator" && event.Result == "draft_only":
		return "Выбран следующий шаг для предпросмотра"
	case event.Result == "error" && debugReasons[event.Reason] == "":
		return "Ошибка обработки. Раскройте шаг для подробностей"
	case debugReasons[event.Reason] != "":
		return debugReasons[event.Reason]
	case botActionLabels[event.Reason] != "":
		return botActionLabels[event.Reason]
	case event.HTTPStatus == 200:
		return "Получен ответ сервиса"
	default:
		return event.Result
	}
}

type botBranchBooking struct {
	BranchID  int64
	ServiceID int64
	MasterID  int64
}

type botFlexibleInput struct {
	offerStaff map[proposalKey][]BookingMaster
	masterOptions []BookingSlot
	namedMasterConflict bool
	nearby        *nearbySearch
	Context       context.Context
	Booking       BookingCatalog
	Input         botModelInput
	BranchIDs     []int64
	Decision      botDecision
	Previous      botState
	Now           time.Time
	Trace         string
	Dispatch      func(string, string)
	Event         func(string, string, string, time.Time) *botEvent
	Normalize     func(botModelInput, string, string, string) (botDecision, error)
	Fail func(string)
	Handoff func(string)
	CatalogSource string
	Decide bookingDecider
}

type botFlexibleBranch struct {
	Catalog []BookingService
	Staff []BookingMaster
	ServiceAmbiguous bool
	Branch  BookingBranch
	Service BookingService
	Masters []BookingMaster
	Master  BookingMaster
	Today   time.Time
}

func (f *botFlexibleInput) run(turn *botTurn, draft *botDraftInput) {
	state := &turn.State
	state.Branch, state.Service, state.Master = BookingBranch{}, BookingService{}, BookingMaster{}
	state.BranchChoices, state.FlexibleBooking = nil, nil
	// Resolve the entire validated scope first. A failed model response on
	// the first branch must not silently narrow the next turn to that branch.
	var branches []BookingBranch
	for _, id := range f.BranchIDs {
		for _, branch := range f.Input.Branches {
			if branch.ID == id && !slices.Contains(state.BranchChoices, id) {
				state.BranchChoices = append(state.BranchChoices, id)
				branches = append(branches, branch)
			}
		}
	}
	dateFacts := map[string]bool{
		"exact_date_present": f.Decision.Date != "",
		"date_range_present": f.Decision.DateFrom != "" || f.Decision.DateTo != "",
		"nearest_requested": f.Decision.Nearest,
	}
	switch f.Decide("flexible_nearest_mode", dateFacts) {
	case "disable_nearest":
		state.Nearest = false
	case "enable_nearest":
		state.Nearest = true
	case "retain_nearest":
		state.Nearest = f.Previous.Nearest
	}
	switch f.Decide("flexible_date_source", dateFacts) {
	case "replace_with_exact_date":
		state.Date, state.DateFrom, state.DateTo = f.Decision.Date, "", ""
	case "replace_with_date_range":
		state.Date, state.DateFrom, state.DateTo = "", f.Decision.DateFrom, f.Decision.DateTo
	case "clear_dates":
		state.Date, state.DateFrom, state.DateTo = "", "", ""
	}
	if f.Decide("flexible_time_source", map[string]bool{"time_constraint_present": f.Decision.After != ""}) == "replace_time_constraint" {
		state.After, state.AfterExclusive = f.Decision.After, f.Decision.AfterExclusive
	}
	var candidates, preferenceScope []botFlexibleBranch
	masterNotFound := false
	var blocked []botBranchBooking
	for _, branch := range branches {
		if hasChoices(state.Alternatives,"service"){
			group,ok:=f.choiceServices(branch,*state)
			if !ok{return}
			for _,c:=range group{
				candidates=append(candidates,c)
				state.FlexibleBooking=append(state.FlexibleBooking,botBranchBooking{branch.ID,c.Service.ID,c.Master.ID})
			}
			continue
		}
		candidate, missingMaster, ok := f.resolveBranch(branch)
		if !ok {
			if len(branches) == 1 && candidate.Service.ID > 0 && len(candidate.Masters) > 0 && draft.Action == "ask_master" {
				recoverMasterChoice(f.Context, f.Booking, turn, draft, candidate, f.Event, f.Fail)
				if turn.Reply != "" || draft.Action != "ask_master" {
					return
				}
			}
			// A validated service is still usable after the next model
			// fails. Never retain a rejected master or a previous offer.
			if candidate.Service.ID != 0 && (draft.Action == "ask_master" || draft.Action == "ask_date") {
				state.FlexibleBooking = append(state.FlexibleBooking, botBranchBooking{branch.ID, candidate.Service.ID, 0})
			}
			return
		}
		if candidate.ServiceAmbiguous {
			// Ambiguity is not permission to drop this branch and offer
			// slots in another one. Use the normal service_missing rule.
			candidates, state.FlexibleBooking, blocked, preferenceScope, masterNotFound = nil, nil, nil, nil, false
			break
		}
		if state.hasStaffPreference() && candidate.Service.ID != 0 {
			preferenceScope = append(preferenceScope, candidate)
		}
		masterNotFound = masterNotFound || missingMaster
		if missingMaster && candidate.Service.ID != 0 {
			blocked = append(blocked, botBranchBooking{branch.ID, candidate.Service.ID, 0})
		}
		if candidate.Service.ID != 0 && !missingMaster {
			if f.offerStaff!=nil {
				f.offerStaff[proposalKey{branch.ID,candidate.Service.ID}]=candidate.Masters
			}
			candidates = append(candidates, candidate)
			state.FlexibleBooking = append(state.FlexibleBooking, botBranchBooking{branch.ID, candidate.Service.ID, candidate.Master.ID})
			if hasChoices(state.Alternatives,"level")||hasChoices(state.Alternatives,"price"){
				extra,ok:=f.choiceTiers(candidate,*state)
				if !ok{return}
				for _,c:=range extra{
					candidates=append(candidates,c)
					state.FlexibleBooking=append(state.FlexibleBooking,botBranchBooking{branch.ID,c.Service.ID,c.Master.ID})
				}
			}
		}
	}
	ask := func(step, action string) {
		state.Step, state.Pending, draft.Action = step, []string{step}, action
	}
	clearOffer := state.clearOffer
	if len(candidates) == 0 {
		state.FlexibleBooking = blocked
	}
	if action := f.Decide("flexible_before_search", map[string]bool{
		"named_master": state.RequestedMaster != "",
		"master_missing": len(candidates) == 0 && masterNotFound && len(preferenceScope) == 0,
		"branch_missing": len(candidates) == 0 && len(state.BranchChoices) == 0,
		"service_missing": len(state.FlexibleBooking) == 0,
		"date_missing": !alternativeDates(state.Alternatives) && state.Date == "" && state.DateFrom == "" && state.DateTo == "" && !state.Nearest,
	}); action != "search_slots" {
		clearOffer()
		if action == "handoff" {
			f.Handoff(state.Intent)
			return
		}
		f.namedMasterConflict = action == "ask_service" && masterNotFound && state.RequestedMaster != ""
		ask(activeSpecBundle.bookingSteps[action], action)
		return
	}
	searchState, resolveErr := resolvedSearchState(*state, candidates)
	planned := len(state.Alternatives)>0
	handleSearchError := func(err error, fallback string) {
		clearOffer()
		switch {
		case errors.Is(err, errSearchMaster):
			f.Fail("master_output_invalid")
		case errors.Is(err, errSearchLimit):
			f.Fail("timing_output_invalid")
		default:
			f.Fail(fallback)
		}
	}
	if resolveErr != nil {
		f.Event("alternative-plan","error","alternative_master_unresolved",time.Now())
		handleSearchError(resolveErr,"slot_query_failed")
		return
	}
	nearby := nearbySearch{times: requestedClocks(searchState)}
	f.nearby = &nearby
	rechecks := 0
	offerAge := f.Now.Sub(f.Previous.OfferAt)
	selectedOfferedDay := !planned && selectsRangeSlot(f.Previous,f.Decision)
	if f.Decide("flexible_before_recheck", map[string]bool{
		"time_requested": f.Decision.Time != "",
		"awaiting_selection": f.Previous.Step == "slot",
		"offer_present": f.Previous.OfferID != "",
		"offer_fresh": offerAge >= 0 && offerAge <= botOfferTTL(),
		"same_date_constraints": selectedOfferedDay || state.Date == f.Previous.Date &&
			state.DateFrom == f.Previous.DateFrom && state.DateTo == f.Previous.DateTo,
		"same_time_constraint": state.After == f.Previous.After && state.AfterExclusive == f.Previous.AfterExclusive,
		"no_alternative": !f.Decision.Alternative,
		"no_nearest_request": !f.Decision.Nearest,
	}) == "recheck_slot" {
		f.Context = withFreshAvailability(f.Context)
		var choices []BookingSlot
		primary := candidates
		if f.Previous.OfferTier != "" || f.Previous.OfferOtherStaff {
			candidates = nil
			for _, base := range preferenceScope {
				if !slices.ContainsFunc(f.Previous.Options, func(slot BookingSlot) bool { return slot.BranchID == base.Branch.ID }) {
					continue
				}
				c, ok := f.staffVariant(base, *state, f.Previous.OfferTier, f.Previous.OfferOtherStaff)
				if !ok {
					return
				}
				if len(c.Masters) > 0 {
					candidates = append(candidates, c)
				}
			}
		}
		for _, offered := range f.Previous.Options {
			if offered.StartAt.Format("15:04") != f.Decision.Time || selectedOfferedDay && offered.StartAt.Format(time.DateOnly)!=state.Date {
				continue
			}
			for _, candidate := range candidates {
				if candidate.Branch.ID != offered.BranchID || candidate.Service.ID != offered.ServiceID {
					continue
				}
				check := *state
				check.Date = offered.StartAt.Format(time.DateOnly)
				var slots []BookingSlot
				var err error
				if planned {
					rechecks++
					if rechecks > activeSpecBundle.searchPolicy.MaxRequests {
						f.Event("alternative-plan","error","alternative_limit_exceeded",time.Now())
						handleSearchError(errSearchLimit,"slot_recheck_failed")
						return
					}
					slots,err=f.searchAlternatives(candidates,searchState,&offered)
				} else {
					check.PreferredTime = f.Decision.Time
					slots,err=f.search(candidate,check)
				}
				if err != nil {
					handleSearchError(err,"slot_recheck_failed")
					return
				}
				if slices.ContainsFunc(slots, func(slot BookingSlot) bool { return sameBotSlot(offered, slot) }) {
					choices = append(choices, offered)
				}
			}
		}
		switch f.Decide("flexible_after_recheck", map[string]bool{
			"unique_selected_slot": len(choices) == 1,
			"multiple_selected_slots": len(choices) > 1,
		}) {
		case "handoff":
			clearOffer()
			f.Handoff(state.Intent)
			return
		case "ask_confirmation":
			selected := choices[0]
			for _, candidate := range candidates {
				if selected.BranchID != candidate.Branch.ID || selected.ServiceID != candidate.Service.ID {
					continue
				}
				clearOffer()
				state.OfferTier, state.OfferOtherStaff = f.Previous.OfferTier, f.Previous.OfferOtherStaff
				state.Branch, state.Service, state.Master = candidate.Branch, candidate.Service, candidate.Master
				state.Date, state.DateFrom, state.DateTo = selected.StartAt.Format(time.DateOnly), "", ""
				state.BranchChoices, state.FlexibleBooking, state.Nearest = nil, nil, false
				state.Alternatives = nil
				state.Selected, state.OfferID, state.OfferAt = &selected, f.Trace, f.Now
				if index := slices.IndexFunc(candidate.Masters, func(master BookingMaster) bool { return master.ID == selected.MasterID }); index >= 0 {
					if planned || state.hasStaffPreference() { state.Master = candidate.Masters[index] }
					draft.Master = candidate.Masters[index].Name
				}
				draft.Times = []string{selected.StartAt.Format("15:04")}
				ask("confirmation", "ask_confirmation")
				return
			}
		case "clarify_slot":
			if !planned && len(candidates) == 1 && state.Date != "" && f.Previous.OfferTier == "" && !f.Previous.OfferOtherStaff {
				state.PreferredTime = f.Decision.Time
				if offerMasterChoice(turn, draft, candidates[0], choices, f.Trace, f.Now) {
					return
				}
			}
			state.Options = choices
			state.OfferID = f.Trace
			ask("slot", "clarify_slot")
			turn.Reply = f.optionsText(botPrompt("flexible_clarify_heading"), choices, candidates)
			return
		}
		candidates = primary
	}
	if state.DateTo != "" {
		from := state.DateFrom
		if from == "" {
			from = bookingLocalTime(f.Now, branches[0]).Format(time.DateOnly)
		}
		why := "Соблюсти календарный диапазон клиента"
		if f.Decision.MonthPart != "" {
			why = "Клиент указал период месяца"
		}
		f.Dispatch("Ищу окна с "+from+" по "+state.DateTo, why)
	}
	nearby.slots = nil
	var slots []BookingSlot
	if planned {
		if rechecks>0 {
			// A stale selection must never trigger an unbounded second plan.
			clearOffer()
			ask("slot","clarify_slot")
			turn.Reply=botPrompt("alternative_expired")
			return
		}
		var err error
		slots,err=f.searchAlternatives(candidates,searchState,nil)
		if err!=nil {
			handleSearchError(err,"slot_query_failed")
			return
		}
	} else {
		for _, candidate := range candidates {
			found, err := f.search(candidate, *state)
			if err != nil {
				f.Fail("slot_query_failed")
				return
			}
			slots = append(slots, found...)
		}
		slices.SortStableFunc(slots, func(a, b BookingSlot) int { return a.StartAt.Compare(b.StartAt) })
	}
	if !planned && len(candidates) == 1 && state.Date != "" && state.PreferredTime != "" && len(state.ProposedServices) == 0 {
		c := candidates[0]
		if len(slots) == 1 && f.Previous.Step == "master" &&
			(c.Master.ID == slots[0].MasterID || f.Decision.Confirm && len(f.masterOptions) == 1) &&
			slices.ContainsFunc(f.masterOptions, func(offered BookingSlot) bool { return sameBotSlot(offered, slots[0]) }) {
			for _, m := range c.Masters {
				if m.ID == slots[0].MasterID {
					c.Master = m
					break
				}
			}
			state.clearOffer()
			state.Branch, state.Service, state.Master = c.Branch, c.Service, c.Master
			state.BranchChoices, state.FlexibleBooking = nil, nil
			state.Selected, state.OfferID, state.OfferAt = &slots[0], f.Trace, f.Now
			draft.Master, draft.Times = c.Master.Name, []string{state.PreferredTime}
			ask("confirmation", "ask_confirmation")
			return
		}
		if len(slots) > 0 && c.Master.ID == 0 && offerMasterChoice(turn, draft, c, slots, f.Trace, f.Now) {
			return
		}
	}
	var early []BookingSlot
	emptyBoundary := false
	if !planned && len(candidates)==1 && openDates(*state) {
		c:=candidates[0]
		for _,date:=range activeSpecBundle.openRange.earlier(turn.Message,*state,c.Today) {
			check:=*state
			check.Date,check.DateFrom=date,""
			found,err:=f.search(c,check)
			if err!=nil {
				// The failed optional read is logged in search. Keep verified dates.
				break
			}
			if len(found)>0 {
				early=activeSpecBundle.openRange.selectDates(found)
				break
			}
			if day, err := time.Parse(time.DateOnly, date); err == nil && day.AddDate(0, 0, 1).Format(time.DateOnly) == state.DateFrom {
				emptyBoundary = true
			}
		}
	}
	if len(slots)==0 && len(early)>0 {
		clearOffer()
		state.Options,state.OfferID,state.OfferAt=early,f.Trace,f.Now
		turn.verified=verifiedOffer{scope:candidates[0],earlier:len(early),emptyBoundary:emptyBoundary}
		ask("slot","offer_slots")
		return
	}
	if len(slots) == 0 && len(preferenceScope) > 0 && f.offerStaffAlternative(turn, draft, preferenceScope) {
		return
	}
	if len(slots) == 0 && len(nearby.slots) > 0 {
		clearOffer()
		options, closeEnough := nearby.closest(activeSpecBundle.searchPolicy)
		state.Options = options
		state.OfferID, state.OfferAt = f.Trace, f.Now
		f.offerNearby(turn, draft, nearby.times, closeEnough, candidates)
		return
	}
	if action := f.Decide("flexible_after_search", map[string]bool{
		"no_slots_in_range": len(slots) == 0 && state.DateTo != "",
		"no_slots": len(slots) == 0,
	}); action != "offer_slots" {
		clearOffer()
		if action == "handoff" {
			f.Handoff(state.Intent)
			return
		}
		ask(activeSpecBundle.bookingSteps[action], action)
		if hasChoices(state.Alternatives,""){turn.Reply=botPrompt("choice_empty");return}
		if action == "no_slots_in_range" && state.RequestedMaster == "" {
			turn.Reply = botPrompt("flexible_empty_range")
		}
		return
	}

	clearOffer()
	ranking := activeSpecBundle.flexibleRanking
	if !planned {
		state.Options = selectFlexibleOfferSlots(slots, botSlotOfferLimit(), ranking)
		state.Options = activeSpecBundle.timeSpread.spreadOptions(state.Options, slots)
		if openDates(*state) {
			state.Options=append(activeSpecBundle.openRange.selectDates(slots),early...)
		}
		if len(candidates)==1 && (openDates(*state) || state.RequestedMaster!="") {
			turn.verified=verifiedOffer{scope:candidates[0],earlier:len(early),emptyBoundary:emptyBoundary}
		}
	}
	event := f.Event("orchestrator-route", "ok", "offer_slots", time.Now())
	event.Detail = flexibleRankingRuleID + " = " + ranking
	if planned {
		state.Options = slots
		event.Detail = "transitions.spec.draft_only_search_policy.strategy = " + activeSpecBundle.searchPolicy.Strategy
	}
	state.OfferID, state.OfferAt = f.Trace, f.Now
	if len(early) == 0 && !openDates(*state) {
		if compact := activeSpecBundle.timeSpread.compactConfirmation(state, candidates, planned); compact != "" {
			turn.Reply = compact
			ask("confirmation", "ask_confirmation")
			return
		}
	}
	ask("slot", "offer_slots")
	turn.Reply = f.optionsText(botPrompt("flexible_offer_heading"), state.Options, candidates)
	if hasChoices(state.Alternatives,""){turn.Reply=f.choiceText(state.Options,candidates,searchState)}
}

func selectFlexibleOfferSlots(slots []BookingSlot, limit int, ranking string) []BookingSlot {
	if ranking == "diverse" {
		return diverseSlots(slots, limit)
	}
	if ranking == "earliest" {
		return slices.Clone(slots[:min(limit, len(slots))])
	}
	var selected []BookingSlot
	for _, slot := range slots {
		if slices.ContainsFunc(selected, func(existing BookingSlot) bool { return existing.BranchID == slot.BranchID }) {
			continue
		}
		selected = append(selected, slot)
		if len(selected) == limit {
			break
		}
	}
	return selected
}

func botOfferTTL() time.Duration {
	return time.Duration(activeSpecBundle.offerTTLMinutes) * time.Minute
}

func botSlotOfferLimit() int {
	return activeSpecBundle.maxOfferOptions
}

func (f botFlexibleInput) offerNearby(turn *botTurn, draft *botDraftInput, times []string, closeEnough bool, candidates []botFlexibleBranch) {
	s := &turn.State
	if activeSpecBundle.timeSpread.compactOffer(s.Options) {
		s.Options, closeEnough = s.Options[:1], true
	}
	if closeEnough && len(s.Options) == 1 {
		slot := s.Options[0]
		c, m := slotStaff(slot, candidates)
		if m.ID != 0 {
			prefix := unavailableText(times, *s)
			if prefix == "" {
				prefix = botPrompt("unavailable_generic")
			}
			s.Branch, s.Service, s.Master = c.Branch, c.Service, m
			s.Date, s.DateFrom, s.DateTo = slot.StartAt.Format(time.DateOnly), "", ""
			s.BranchChoices, s.FlexibleBooking, s.Alternatives, s.Nearest = nil, nil, nil, false
			s.Selected = &slot
			s.Step, s.Pending, draft.Action = "confirmation", []string{"confirmation"}, "ask_confirmation"
			draft.Master, _ = masterChoiceLabel(c, m, m.Name)
			draft.Times = []string{slot.StartAt.Format("15:04")}
			details := visitDetails(s.Branch, slot.StartAt, draft.Master, []BookingService{s.Service})
			turn.Reply = prefix + "\n" + renderBotPrompt("booking_confirmation", "{details}", details)
			f.Event("alternative-plan", "ok", draft.Action, time.Now()).Detail = transitionSpecPath + " · nearby_confirmation_minutes"
			return
		}
	}
	s.Step, s.Pending, draft.Action = "slot", []string{"slot"}, "offer_slots"
	turn.Reply = f.nearbyText(times, *s, s.Options, candidates)
}

func (f botFlexibleInput) nearbyText(times []string, scope botState, slots []BookingSlot, candidates []botFlexibleBranch) string {
	prefix := unavailableText(times, scope)
	if prefix == "" {
		prefix = botPrompt("unavailable_generic")
	}
	if f.Event != nil {
		event := f.Event("alternative-plan", "ok", "Ближайшие окна в тот же день", time.Now())
		event.Detail = transitionSpecPath + " · suggest_nearby_times"
		if trace, _ := f.Context.Value(botTraceContextKey{}).(*botTrace); trace != nil && trace.debug {
			trace.data(map[string]any{"Запрошено": times}, slots)
		}
	}
	if len(slots) == 1 && *activeSpecBundle.dialogPolicy.SingleOffer {
		slot := slots[0]
		for _, c := range candidates {
			if c.Branch.ID != slot.BranchID {
				continue
			}
			for _, m := range c.Masters {
				if m.ID == slot.MasterID {
					day := offerDay(slot.StartAt)
					if strings.Contains(prefix, day) {
						day = ""
					} else {
						day += " "
					}
					label, _ := masterChoiceLabel(c, m, m.Name)
					return prefix + "\n" + renderBotPrompt("nearby_single", "{time}", slot.StartAt.Format("15:04"),
						"{master}", label, "{branch}", shortBranchName(c.Branch.Name), "{day}", day) + " " + botPrompt("flexible_single_question")
				}
			}
		}
	}
	return prefix + "\n" + f.optionsText(botPrompt("nearby_heading"), slots, candidates)
}

func (f botFlexibleInput) optionsText(prefix string, slots []BookingSlot, candidates []botFlexibleBranch) string {
	lines := []string{prefix}
	for _, slot := range slots {
		for _, candidate := range candidates {
			if candidate.Branch.ID == slot.BranchID && (candidate.Service.ID==0 || candidate.Service.ID==slot.ServiceID) {
				line := renderBotPrompt("slot_line", "{branch}", shortBranchName(candidate.Branch.Name), "{day}", offerDay(slot.StartAt), "{time}", slot.StartAt.Format("15:04"))
				if index := slices.IndexFunc(candidate.Masters, func(master BookingMaster) bool { return master.ID == slot.MasterID }); index >= 0 {
					m := candidate.Masters[index]
					label, _ := masterChoiceLabel(candidate, m, m.Name)
					line = renderBotPrompt("slot_master", "{slot}", line, "{master}", label)
				}
				lines = append(lines, line)
				break
			}
		}
	}
	if len(slots) == 1 {
		if *activeSpecBundle.dialogPolicy.SingleOffer {
			lines = lines[1:]
		}
		return strings.Join(append(lines, botPrompt("flexible_single_question")), "\n")
	}
	return strings.Join(append(lines, botPrompt("flexible_offer_question")), "\n")
}

func (f botFlexibleInput) resolveBranch(branch BookingBranch) (botFlexibleBranch, bool, bool) {
	candidate := botFlexibleBranch{Branch: branch, Today: bookingLocalTime(f.Now, branch)}
	in := f.Input
	in.Services, in.Masters = nil, nil
	in.Now, in.State.Branch, in.State.Service, in.State.Master = candidate.Today, branch, BookingService{}, BookingMaster{}
	index := slices.IndexFunc(f.Previous.FlexibleBooking, func(previous botBranchBooking) bool {
		return previous.BranchID == branch.ID
	})
	switch f.Decide("flexible_saved_parameters", map[string]bool{
		"same_saved_branch": f.Previous.Branch.ID == branch.ID,
		"branch_snapshot_available": index >= 0,
	}) {
	case "use_main_state":
		in.State.Service, in.State.Master = f.Previous.Service, f.Previous.Master
	case "use_branch_snapshot":
		previous := f.Previous.FlexibleBooking[index]
		in.State.Service.ID, in.State.Master.ID = previous.ServiceID, previous.MasterID
	}
	started := time.Now()
	f.Dispatch("Запрашиваю услуги "+f.CatalogSource, "Получить каталог филиала "+branch.Name)
	services, err := f.Booking.GetServices(f.Context, branch.ID)
	if err != nil {
		f.Event("service-catalog-read", "error", "catalog_unavailable", started)
		f.Fail("catalog_unavailable")
		return candidate, false, false
	}
	f.Event("service-catalog-read", "ok", "branch_catalog", started)
	traceCatalog(f.Context, branch.ID, services)
	services = in.State.ProfileSuggestion.menu(branch.ID, services)
	in.Services = services
	f.Dispatch("Вызываю нормализацию услуги", "Сопоставить услугу с каталогом филиала "+branch.Name)
	service, err := f.Normalize(in, botServiceInstruction, "booking-extraction", "service_parameters_checked")
	if err != nil {
		return candidate, false, false
	}
	if service.ServiceAmbiguous {
		candidate.ServiceAmbiguous = true
		return candidate, false, true
	}
	serviceID := in.State.Service.ID
	if f.Decide("service_source", map[string]bool{"explicit_service": service.ServiceID != 0}) == "use_explicit_service" {
		serviceID = service.ServiceID
	}
	index = slices.IndexFunc(services, func(service BookingService) bool { return service.ID == serviceID })
	if index < 0 {
		return candidate, false, true
	}
	candidate.Service = services[index]
	candidate.Catalog = services
	if wrongServiceTier(candidate.Service, in.State.MasterLevel, services) {
		return candidate, true, true
	}
	if serviceID != in.State.Service.ID {
		in.State.Master = BookingMaster{}
	}
	started = time.Now()
	f.Dispatch("Запрашиваю мастеров "+f.CatalogSource, "Найти мастеров выбранной услуги в филиале "+branch.Name)
	candidate.Masters, err = f.Booking.GetMasters(f.Context, branch.ID, serviceID)
	if err != nil {
		f.Event("master-directory-read", "error", "masters_unavailable", started)
		f.Fail("masters_unavailable")
		return candidate, false, false
	}
	f.Event("master-directory-read", "ok", "service_binding", started)
	allMasters := candidate.Masters
	candidate.Staff = allMasters
	candidate.Masters = serviceStaff(candidate.Masters, candidate.Service, in.State.MasterLevel, services...)
	traceMasters(f.Context, branch.ID, serviceID, in.State.MasterLevel, allMasters, candidate.Masters)
	if in.State.MasterLevel != "" && len(candidate.Masters) == 0 {
		return candidate, true, true
	}
	in.State.Service, in.Masters = candidate.Service, candidate.Masters
	if slices.ContainsFunc(in.State.Alternatives, alternativeMasters) || hasChoices(in.State.Alternatives,"")&&in.State.RequestedMaster=="" {
		// The planner resolves correlated names against this catalog.
		return candidate, false, true
	}
	f.Dispatch("Вызываю нормализацию параметров записи", "Сопоставить мастера в филиале "+branch.Name)
	in.MasterOnly = true
	d, err := f.Normalize(in, botTimingInstruction, "booking-extraction", "master_parameters_checked")
	if err != nil {
		return candidate, false, false
	}
	if in.State.RequestedMaster != "" && d.MasterID == 0 && !d.AnyMaster {
		return candidate, true, true
	}
	var masterID int64
	switch f.Decide("master_source", map[string]bool{"explicit_master": d.MasterID != 0, "any_master": d.AnyMaster}) {
	case "use_explicit_master":
		masterID = d.MasterID
	case "validate_saved_master":
		masterID = in.State.Master.ID
	}
	if masterID != 0 {
		index = slices.IndexFunc(candidate.Masters, func(master BookingMaster) bool { return master.ID == masterID })
		if index < 0 {
			return candidate, true, true
		}
		candidate.Master = candidate.Masters[index]
	}
	return candidate, false, true
}

func (f botFlexibleInput) search(candidate botFlexibleBranch, state botState) ([]BookingSlot, error) {
	days, date := 1, state.Date
	firstDay := candidate.Today
	if date == "" && (state.Nearest || state.DateFrom != "" || state.DateTo != "") {
		days = activeSpecBundle.readLimits.NearestDays
		if state.DateTo != "" {
			days = activeSpecBundle.readLimits.ExplicitRangeDays
		}
		if state.DateFrom > candidate.Today.Format(time.DateOnly) {
			parsed, err := time.ParseInLocation(time.DateOnly, state.DateFrom, candidate.Today.Location())
			if err != nil {
				return nil, err
			}
			firstDay = parsed
		}
	}
	var found []BookingSlot
	matchedDays:=0
	for day := 0; day < days; day++ {
		if state.Date == "" {
			date = firstDay.AddDate(0, 0, day).Format(time.DateOnly)
		}
		if date < candidate.Today.Format(time.DateOnly) || (state.DateTo != "" && date > state.DateTo) {
			break
		}
		started := time.Now()
		f.Dispatch("Запрашиваю свободное время "+f.CatalogSource, "Проверить окна филиала "+candidate.Branch.Name+" на "+date)
		slots, err := f.Booking.SearchAvailableSlots(f.Context, BookingSlotQuery{
			BranchID: candidate.Branch.ID, ServiceID: candidate.Service.ID, MasterID: candidate.Master.ID, Date: date,
		})
		if err != nil {
			f.Event("slot-search", "error", "slot_query_failed", started)
			if len(found)>0 && openDates(state) {return found,nil}
			return nil, err
		}
		filtered, rejected := botFilterSlots(slots, candidate.Branch.ID, candidate.Service.ID, candidate.Master.ID, candidate.Masters, date, state.After, state.AfterExclusive, candidate.Today)
		if state.PreferredTime != "" {
			filtered = slices.DeleteFunc(filtered, func(slot BookingSlot) bool {
				if slot.StartAt.Format("15:04") != state.PreferredTime {
					f.nearby.consider(slot, []string{state.PreferredTime}, state)
					rejected["Другое время"]++
					return true
				}
				return false
			})
		}
		f.Event("slot-search", "ok", "branch_service_master_date_verified", started)
		traceSlots(f.Context, candidate.Branch.ID, candidate.Service.ID, candidate.Master.ID, date, state, slots, filtered, rejected)
		if openDates(state) && len(filtered)>0 {
			found=append(found,filtered...)
			matchedDays++
		}
		ready:=len(filtered)>0
		if openDates(state) {ready=matchedDays>=activeSpecBundle.openRange.Days}
		if f.Decide("flexible_search_day", map[string]bool{"matches_found": ready}) == "return_matches" {
			if openDates(state) {return found,nil}
			if !state.Nearest || state.Date != "" || state.PreferredTime != "" || activeSpecBundle.flexibleRanking != "diverse" {
				return filtered, nil
			}
			found = append(found, filtered...)
			if len(diverseSlots(found, botSlotOfferLimit())) >= min(2, botSlotOfferLimit()) {
				break
			}
		}
	}
	return found, nil
}

func botFilterSlots(slots []BookingSlot, branchID, serviceID, masterID int64, masters []BookingMaster, date, after string, afterExclusive bool, now time.Time) ([]BookingSlot, map[string]int) {
	filtered := make([]BookingSlot, 0, len(slots))
	rejected := make(map[string]int)
	seen := make(map[BookingSlot]bool)
	for _, slot := range slots {
		switch {
		case slot.BranchID != branchID:
			rejected["Другой филиал"]++
		case slot.ServiceID != serviceID:
			rejected["Другая услуга"]++
		case masterID != 0 && slot.MasterID != masterID:
			rejected["Другой мастер"]++
		case !slices.ContainsFunc(masters, func(master BookingMaster) bool {
			return master.ID == slot.MasterID && (len(master.ServiceIDs) == 0 || slices.Contains(master.ServiceIDs, serviceID))
		}):
			rejected["Мастер не входит в список подходящих"]++
		case slot.StartAt.Format(time.DateOnly) != date:
			rejected["Другая дата"]++
		case !slot.StartAt.After(now):
			rejected["Время уже прошло"]++
		case !slot.EndAt.After(slot.StartAt):
			rejected["Некорректная длительность"]++
		case after != "" && (slot.StartAt.Format("15:04") < after || afterExclusive && slot.StartAt.Format("15:04") == after):
			rejected["Раньше допустимого времени"]++
		default:
			key := slot
			key.StartAt, key.EndAt = key.StartAt.UTC(), key.EndAt.UTC()
			if seen[key] {
				rejected["Повтор окна мастера"]++
				continue
			}
			seen[key] = true
			filtered = append(filtered, slot)
		}
	}
	return filtered, rejected
}

func sameBotSlot(a, b BookingSlot) bool {
	return a.BranchID == b.BranchID && a.ServiceID == b.ServiceID && a.MasterID == b.MasterID && a.StartAt.Equal(b.StartAt) && a.EndAt.Equal(b.EndAt)
}



func resolveBotDay(ctx context.Context, in botModelInput, d *botDecision, decide bookingDecider) string {
	days := botPattern("ordinal_day").FindAllStringSubmatch(in.Message, -1)
	day := 0
	if len(days) == 1 {
		day, _ = strconv.Atoi(days[0][3])
	}
	var reference time.Time
	var conflict bool
	if day != 0 {
		reference, conflict = botHistoricalDay(ctx, in.Now, day)
	}
	current := time.Date(in.Now.Year(), in.Now.Month(), day, 0, 0, 0, 0, in.Now.Location())
	action := decide("day_reference", map[string]bool{
		"explicit_month_present": d.Month != "" || botPattern("russian_months").MatchString(in.Message),
		"ordinal_day_unresolved": day == 0,
		"conflicting_history": conflict,
		"valid_history_date": !reference.IsZero(),
		"valid_current_month_date": current.Day() == day && day >= in.Now.Day(),
	})
	var source string
	switch action {
	case "use_history_date":
		source = "В истории указан тот же день и один месяц"
	case "use_current_month_date":
		reference = current
		source = "Число ещё не прошло в текущем месяце"
	default:
		return ""
	}
	relation := activeSpecBundle.calendar.DayRelations[strings.ToLower(days[0][2])]
	date := reference.AddDate(0, 0, relation.OffsetDays).Format(time.DateOnly)
	switch relation.Field {
	case "from":
		d.DateFrom = date
	case "to":
		d.DateTo = date
	default:
		d.Date = date
	}
	d.DateNeedsClarification = false
	return source
}

func botHistoricalDay(ctx context.Context, now time.Time, day int) (time.Time, bool) {
	history, _ := ctx.Value(dialogPreviewContextKey{}).([]dialogPreviewLine)
	var reference time.Time
	for _, line := range history {
		for _, match := range botPattern("named_day").FindAllStringSubmatch(line.Text, -1) {
			namedDay, _ := strconv.Atoi(match[2])
			if namedDay != day {
				continue
			}
			month := botMonthNumber(match[3])
			year := now.Year()
			if match[4] != "" {
				year, _ = strconv.Atoi(match[4])
			} else if month < now.Month() {
				year++
			}
			candidate := time.Date(year, month, day, 0, 0, 0, 0, now.Location())
			if candidate.Day() != day || (!reference.IsZero() && !reference.Equal(candidate)) {
				return time.Time{}, true
			}
			reference = candidate
		}
	}
	return reference, false
}


func botDateClarification(ctx context.Context, message, month string, decide bookingDecider) string {
	history, _ := ctx.Value(dialogPreviewContextKey{}).([]dialogPreviewLine)
	var known time.Month
	conflict := false
	for _, line := range history {
		for _, match := range botPattern("russian_months").FindAllStringSubmatch(line.Text, -1) {
			month := botMonthNumber(match[2])
			conflict = conflict || (known != 0 && known != month)
			known = month
		}
	}
	return decide("date_clarification", map[string]bool{
		"month_known": month != "" || botPattern("russian_months").MatchString(message),
		"history_month_conflict": conflict,
		"history_month_known": known != 0,
	})
}

func expandBotMonth(d *botDecision) error {
	if d.Month == "" && d.MonthPart == "" {
		return nil
	}
	if d.Date != "" || d.DateFrom != "" || d.DateTo != "" || d.Nearest ||
		(d.DateNeedsClarification && d.MonthPart != "") {
		return errors.New("conflicting_calendar_period")
	}
	month, err := time.Parse("2006-01", d.Month)
	if err != nil {
		return fmt.Errorf("invalid booking month")
	}
	if d.DateNeedsClarification && d.MonthPart == "" {
		return nil
	}
	part, ok := activeSpecBundle.calendar.MonthParts[d.MonthPart]
	if !ok {
		return fmt.Errorf("invalid booking month part")
	}
	days := month.AddDate(0, 1, -1).Day()
	first := month.AddDate(0, 0, calendarDay(part.FirstDay, days)-1)
	last := month.AddDate(0, 0, calendarDay(part.LastDay, days)-1)
	d.DateFrom, d.DateTo = first.Format(time.DateOnly), last.Format(time.DateOnly)
	d.DateNeedsClarification, d.Nearest = false, false
	return nil
}
