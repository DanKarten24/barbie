package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const polzaToken credentialName = "polza_api_key"
const polzaChatURL = "https://polza.ai/api/v1/chat/completions"

type botModelConfig struct {
	Provider      string
	Router        string
	Extraction    string
	Orchestrator  string
	UX            string
	KeyConfigured bool
	Judge string
	JudgeStages string
}

var errBotModelNotConfigured = errors.New("LLM model or key is not configured")

var modelID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,159}$`)

func (s credentialStore) modelConfig(ctx context.Context, tenantID int64) (botModelConfig, error) {
	config := botModelConfig{Provider: "polza"}
	err := s.db.QueryRowContext(ctx, `
		SELECT provider,router_model,extraction_model,orchestrator_model,ux_model,judge_model,judge_stages
		FROM tenant_llm_settings WHERE tenant_id=$1
	`, tenantID).Scan(&config.Provider, &config.Router, &config.Extraction, &config.Orchestrator, &config.UX, &config.Judge, &config.JudgeStages)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return config, err
}

func (s credentialStore) saveLLMSettings(w http.ResponseWriter, r *http.Request, current tenant, user account) {
	r.Body = http.MaxBytesReader(w, r.Body, 3*maxTokenBytes+4096)
	if r.ParseForm() != nil {
		panelError(w, "Некорректная форма", http.StatusBadRequest)
		return
	}
	invalid := func(message string) {
		s.renderSettings(w, r, current, user, http.StatusBadRequest, panelPage{Error: message})
	}
	config := botModelConfig{
		Provider: r.PostForm.Get("provider"), Router: strings.TrimSpace(r.PostForm.Get("router")),
		Extraction: strings.TrimSpace(r.PostForm.Get("extraction")), Orchestrator: strings.TrimSpace(r.PostForm.Get("orchestrator")),
		Judge: strings.TrimSpace(r.PostForm.Get("judge")),
		UX: strings.TrimSpace(r.PostForm.Get("ux")),
	}
	if config.Provider != "polza" {
		invalid("Выберите провайдера LLM.")
		return
	}
	token := strings.TrimSpace(r.PostForm.Get("polza_key"))
	if len(token) > maxTokenBytes || strings.ContainsAny(token, "\r\n\x00") {
		invalid("Некорректный формат ключа Polza.ai.")
		return
	}
	if r.PostForm.Get("section") == "provider" {
		if token != "" {
			if err := s.save(r.Context(), current.ID, []credentialUpdate{{name: polzaToken, value: token}}); err != nil {
				panelError(w, "Не удалось сохранить API-ключ", http.StatusServiceUnavailable)
				return
			}
		} else {
			configured, err := s.configured(r.Context(), current.ID)
			if err != nil {
				panelError(w, "Настройки LLM недоступны", http.StatusServiceUnavailable)
				return
			}
			if !configured[polzaToken] {
				invalid("Укажите API-ключ Polza.ai.")
				return
			}
		}
		http.Redirect(w, r, "/settings?saved=1#llm", http.StatusSeeOther)
		return
	}
	var enabledStages []string
	for _, stage := range judgeStages {
		if r.PostForm.Has("judge_"+stage.ID) {
			enabledStages = append(enabledStages, stage.ID)
		}
	}
	if len(enabledStages) > 0 {
		config.JudgeStages = "," + strings.Join(enabledStages, ",") + ","
	}
	if config.JudgeStages != "" && config.Judge == "" {
		invalid("Укажите модель проверки качества или снимите флажки проверок.")
		return
	}
	for _, value := range []string{config.Router, config.Extraction, config.Orchestrator, config.UX, config.Judge} {
		if value != "" && !modelID.MatchString(value) {
			invalid("Проверьте ID моделей.")
			return
		}
	}
	if config.Router == "" {
		invalid("Укажите ID модели маршрутизации.")
		return
	}

	ctx := r.Context()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		panelError(w, "Настройки LLM недоступны", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback()
	if token != "" {
		err = s.writeCredential(ctx, tx, current.ID, credentialUpdate{name: polzaToken, value: token})
	}
	if err == nil {
		_, err = tx.ExecContext(ctx, `
			INSERT INTO tenant_llm_settings(tenant_id,provider,router_model,extraction_model,orchestrator_model,ux_model,judge_model,judge_stages)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
			ON CONFLICT (tenant_id) DO UPDATE SET provider=EXCLUDED.provider,router_model=EXCLUDED.router_model,
				extraction_model=EXCLUDED.extraction_model,orchestrator_model=EXCLUDED.orchestrator_model,ux_model=EXCLUDED.ux_model,
				judge_model=EXCLUDED.judge_model,judge_stages=EXCLUDED.judge_stages
		`, current.ID, config.Provider, config.Router, config.Extraction, config.Orchestrator, config.UX, config.Judge, config.JudgeStages)
	}
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		panelError(w, "Не удалось сохранить настройки LLM", http.StatusServiceUnavailable)
		return
	}
	http.Redirect(w, r, "/settings?saved=1#llm-components", http.StatusSeeOther)
}

func (s credentialStore) botModel(ctx context.Context, tenantID int64) (botModel, error) {
	config, err := s.modelConfig(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	switch config.Provider {
	case "polza":
		if config.Router == "" {
			return nil, errBotModelNotConfigured
		}
		token, err := s.load(ctx, tenantID, polzaToken)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && token == "") {
			return nil, errBotModelNotConfigured
		}
		if err != nil {
			return nil, err
		}
		client := botProviderClient()
		profiles := map[string]func() polzaSchemaMode{}
		for _, id := range []string{config.Router, config.Extraction, config.Orchestrator, config.UX} {
			if id == "" || profiles[id] != nil {
				continue
			}
			profiles[id] = sync.OnceValue(func() polzaSchemaMode {
				mode, err := polzaSchemaProfile(ctx, client, id, token)
				if err != nil && !errors.Is(err, context.Canceled) {
					recordAlert(s.db, tenantID, "LLM", "Не удалось проверить поддержку строгой схемы модели "+id)
				}
				return mode
			})
		}
		return polzaModel{db: s.db, tenantID: tenantID, config: config, token: token, endpoint: polzaChatURL, client: client, profiles: profiles}, nil
	default:
		return nil, errors.New("unsupported LLM provider")
	}
}

type polzaModel struct {
	db       *sql.DB
	tenantID int64
	config   botModelConfig
	token    string
	endpoint string
	client   *http.Client
	profiles map[string]func() polzaSchemaMode
}

type botOutputAdvisor interface {
	ClarificationEnabled() bool
	Clarify(context.Context, botDecision, string) (bool, botUsage, error)
}

var modelEmail = regexp.MustCompile(`[a-zA-Z0-9._%+-]+@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}`)
var modelPhone = regexp.MustCompile(`[+\d][\d ()-]{8,}\d`)

var appointmentTimestamp = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2} \d{2}:\d{2}\b`)

func phoneCandidates(message string) []string {
	message = appointmentTimestamp.ReplaceAllStringFunc(message, func(value string) string {
		if _, err := time.Parse("2006-01-02 15:04", value); err == nil {
			return "|"
		}
		return value
	})
	return modelPhone.FindAllString(message, -1)
}

func singleBotPhone(message string) string {
	matches := phoneCandidates(message)
	if len(matches) != 1 {
		return ""
	}
	return bookingPhone(matches[0])
}

type modelEntity struct {
	TimeZone string `json:",omitempty"`
	Today string `json:",omitempty"`
	Category string `json:",omitempty"`
	ID             int64
	Name           string
	Address        string `json:",omitempty"`
	Specialization string `json:",omitempty"`
}

func botModelPayload(ctx context.Context, in botModelInput, intents []string, stage string) any {
	history, _ := ctx.Value(dialogPreviewContextKey{}).([]dialogPreviewLine)
	details, _ := ctx.Value(memoryHistoryKey{}).(memoryHistory)
	if len(history) == 0 || len(history) != len(details.Times) {
		details = memoryHistory{}
	}
	catalog := struct {
		ProfileSuggestion *profileSuggestion `json:",omitempty"`
		Archive *memoryArchive `json:",omitempty"`
		HistoryTimes []time.Time `json:",omitempty"`
		Participants any `json:",omitempty"`
		Alternatives any `json:",omitempty"`
		bookingPreferences
		Nearest, AfterExclusive       bool
		MasterLevels                  []string
		History                       []dialogPreviewLine
		Message                       string
		Today                         string
		CurrentDateTime, TimeZone, Tomorrow, Weekday string
		Intent                        string
		Step                          string
		ExpectedAnswerFor             string `json:",omitempty"`
		RequestedService              string `json:",omitempty"`
		ProposedServices              []serviceProposal `json:",omitempty"`
		BranchID, ServiceID, MasterID int64
		Date, DateFrom, DateTo, After string
		BranchChoices                 []int64 `json:",omitempty"`
		Branches, Services, Masters   []modelEntity
		Intents                       []string `json:",omitempty"`
	}{
		ProfileSuggestion: in.State.ProfileSuggestion,
		bookingPreferences: in.State.bookingPreferences, Nearest: in.State.Nearest, AfterExclusive: in.State.AfterExclusive,
		CurrentDateTime: in.Now.Format(time.RFC3339), TimeZone: in.Now.Location().String(),
		Tomorrow: in.Now.AddDate(0, 0, 1).Format(time.DateOnly), Weekday: in.Now.Weekday().String(),
		MasterLevels: slices.Sorted(maps.Keys(activeSpecBundle.bookingContext.Levels)),
		History: history, HistoryTimes: details.Times, Archive: details.Archive,
		Message: in.Message, Today: in.Now.Format("2006-01-02"), Intent: in.State.Intent, Step: in.State.Step,
		ExpectedAnswerFor: in.State.ExpectedAnswerFor,
		RequestedService:  in.State.RequestedService,
		ProposedServices:  in.State.ProposedServices,
		BranchID:          in.State.Branch.ID, ServiceID: in.State.Service.ID, MasterID: in.State.Master.ID,
		Date: in.State.Date, DateFrom: in.State.DateFrom, DateTo: in.State.DateTo, After: in.State.After, Intents: intents, BranchChoices: in.State.BranchChoices,
	}
	if stage == botBranchInstruction {
		saved := reflect.ValueOf(in.State.Alternatives)
		catalog.Alternatives = contractNode(saved.Type(), "Alternatives").project(saved)
		people := reflect.ValueOf(in.State.Participants)
		catalog.Participants = contractNode(people.Type(), "Participants").project(people)
	}
	for _, branch := range in.Branches {
		local := bookingLocalTime(in.Now, branch)
		catalog.Branches = append(catalog.Branches, modelEntity{ID: branch.ID, Name: branch.Name, Address: branch.Address,
			TimeZone: local.Location().String(), Today: local.Format(time.DateOnly)})
	}
	for _, service := range in.Services {
		catalog.Services = append(catalog.Services, modelEntity{ID: service.ID, Name: service.Name})
	}
	for _, master := range in.Masters {
		catalog.Masters = append(catalog.Masters, modelEntity{ID: master.ID, Name: master.Name, Specialization: master.Specialization})
	}
	return catalog
}

func (m polzaModel) Route(ctx context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	var result struct {
		Intent     string
		NewBooking bool
		Secondary  []string
		PriceOnly  bool
	}
	instruction += "\n" + botPrompt("price_only")
	usage, err := m.complete(ctx, "Router", m.config.Router, instruction+" "+botPrompt("untrusted_context"), botModelPayload(ctx, in, botAllowedIntents(), botRouterInstruction), &result)
	return botDecision{Intent: result.Intent, Secondary: result.Secondary, NewBooking: result.NewBooking, PriceOnly: result.PriceOnly}, usage, err
}

func (m polzaModel) Extract(ctx context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	var payload any
	if instruction == botServiceInstruction {
		payload = botServicePayload(ctx, in)
	} else {
		payload = botModelPayload(ctx, in, nil, instruction)
	}
	call := func(dest any) (botUsage, error) {
		prompt := botPrompt(instruction) + " " + botPrompt("untrusted_context")
		if bundle := activeSpecBundle; bundle != nil {
			prompt += "\n" + strings.Join(bundle.outboundContextRules, "\n") +
				"\n" + botPrompt("correction") +
				"\n" + strings.Join(bundle.normalizationRules[instruction], "\n") +
				" " + botPrompt("structured_normalization")
		}
		if instruction == botBranchInstruction || instruction == botTimingInstruction {
			relations, err := json.Marshal(activeSpecBundle.calendar.DayRelations)
			if err != nil {
				return botUsage{}, err
			}
			prompt += "\n" + botPrompt("calendar_relations") + " " + string(relations)
		}
		return m.complete(ctx, "Нормализация", m.config.Extraction, prompt, payload, dest)
	}
	switch instruction {
	case botPromoInstruction:
		var result struct{ GeneralWelcomeQuestion bool }
		usage, err := call(&result)
		return botDecision{GeneralWelcomeQuestion: result.GeneralWelcomeQuestion}, usage, err
	case "prepare_cancel":
		var result struct {
			BranchIDs              []int64
			Supported              bool
			Date, TargetDate, Time string
		}
		prompt := botPrompt(instruction)
		usage, err := m.complete(ctx, "Нормализация", m.config.Extraction, prompt+" "+botPrompt("untrusted_context"), payload, &result)
		return botDecision{BranchIDs: result.BranchIDs, Date: result.Date, Time: result.Time, AppointmentRequest: botAppointmentRequest{
			Mode: "current", Fact: "general", MutationSupported: result.Supported,
		}}, usage, err
	case "prepare_reschedule":
		var result struct {
			BranchIDs        []int64
			Supported        bool
			Date, Time, TargetDate, TargetTime, MasterFilter, ServiceChange string
		}
		usage, err := call(&result)
		return botDecision{BranchIDs: result.BranchIDs, Date: result.Date, Time: result.Time, AppointmentRequest: botAppointmentRequest{
			Mode: "current", Fact: "general", MutationSupported: result.Supported, ServiceChange: result.ServiceChange, TargetDate: result.TargetDate,
			MasterFilter: strings.TrimSpace(result.MasterFilter), TargetTime: result.TargetTime,
		}}, usage, err
	case botAppointmentInstruction:
		prompt := botPrompt(instruction)
		ordinals := strings.Join(activeSpecBundle.historyOrdinals, ", ")
		prompt += "\n" + botPrompt("ordinals") + " " + ordinals + "\n" + botPrompt("history_filters") + " " + strings.Join(activeSpecBundle.historyFilters, ", ")
		var result struct {
			BranchIDs                                                         []int64
			Mode, Date, Time, Fact                                            string
			DateFrom, DateTo, ComparisonDate, ServiceFilter, ServiceGroupFilter, MasterFilter string
			Ordinal                                                           int64
		}
		usage, err := m.complete(ctx, "Нормализация", m.config.Extraction, prompt+" "+botPrompt("untrusted_context"), payload, &result)
		return botDecision{BranchIDs: result.BranchIDs, Date: result.Date, Time: result.Time, DateFrom: result.DateFrom, DateTo: result.DateTo,
			AppointmentRequest: botAppointmentRequest{Mode: result.Mode, Fact: result.Fact, Ordinal: result.Ordinal, ComparisonDate: result.ComparisonDate,
				ServiceFilter: strings.TrimSpace(result.ServiceFilter), ServiceGroupFilter: strings.TrimSpace(result.ServiceGroupFilter), MasterFilter: strings.TrimSpace(result.MasterFilter)}}, usage, err
	case botComplaintInstruction:
		var result botComplaint
		usage, err := call(&result)
		return botDecision{Complaint: result}, usage, err
	case botServiceInformationInstruction:
		var result struct {
			MasterLevel string
			BranchIDs                                        []int64
			PriceRequested, DurationRequested, RequiresHuman, EligibilityRequested bool
		}
		usage, err := call(&result)
		return botDecision{BranchIDs: result.BranchIDs, MasterLevel: result.MasterLevel, Consultation: botConsultation{
			EligibilityRequested: result.EligibilityRequested, PriceRequested: result.PriceRequested, DurationRequested: result.DurationRequested, RequiresHuman: result.RequiresHuman,
		}}, usage, err
	case botBranchInformationInstruction:
		var result struct {
			BranchIDs                                                                   []int64
			AllBranches, AddressRequested, HoursRequested, SpecialScheduleOrAccessIssue bool
		}
		usage, err := call(&result)
		return botDecision{BranchIDs: result.BranchIDs, BranchInformation: botBranchInformation{
			AllBranches: result.AllBranches, AddressRequested: result.AddressRequested,
			HoursRequested: result.HoursRequested, SpecialScheduleOrAccessIssue: result.SpecialScheduleOrAccessIssue,
		}}, usage, err
	case botBranchInstruction:
		var result struct {
			Participants                                                                                            []BookingParticipant
			Alternatives                                                                                            []BookingAlternative
			ClearAlternatives                                                                                       bool
			BranchIDs                                                                                               []int64
			RequestedService                                                                                        string
			LevelRequired, MasterPreferred bool
			MasterLevel, RequestedMaster, Wishes                                                                    string
			AnyMaster, AnyBranch, ClearTime, ClearWishes, UseLastVisit, ResumeBooking, BranchUnclear, ChangeService bool
			Date, DateFrom, DateTo, Month, MonthPart, After, Time                                                   string
			Confirm, Alternative, Nearest, AfterExclusive, DateNeedsClarification                                   bool
		}
		usage, err := call(&result)
		return botDecision{Participants: result.Participants, Alternatives: result.Alternatives, ClearAlternatives: result.ClearAlternatives, LevelRequired: result.LevelRequired, MasterPreferred: result.MasterPreferred, MasterLevel: result.MasterLevel, RequestedMaster: result.RequestedMaster, Wishes: result.Wishes,
			AnyMaster: result.AnyMaster, AnyBranch: result.AnyBranch, ClearTime: result.ClearTime, ClearWishes: result.ClearWishes,
			UseLastVisit: result.UseLastVisit, ResumeBooking: result.ResumeBooking, BranchUnclear: result.BranchUnclear, ChangeService: result.ChangeService,
			BranchIDs: result.BranchIDs, RequestedService: result.RequestedService, Date: result.Date, DateFrom: result.DateFrom, DateTo: result.DateTo, Month: result.Month, MonthPart: result.MonthPart, DateNeedsClarification: result.DateNeedsClarification, After: result.After, AfterExclusive: result.AfterExclusive, Time: result.Time, Confirm: result.Confirm, Alternative: result.Alternative, Nearest: result.Nearest}, usage, err
	case botServiceInstruction:
		if in.State.Intent == "intent_consultation" || (activeSpecBundle.baseServices.Popularity.Enabled && in.State.Intent == "intent_booking_create" && in.State.Service.ID == 0 && len(in.Services) > 1) {
			var result struct {
				ServiceID int64
				CandidateIDs []int64
			}
			usage, err := call(&result)
			return botDecision{ServiceID: result.ServiceID, CandidateIDs: result.CandidateIDs}, usage, err
		}
		var result struct{ ServiceID int64 }
		usage, err := call(&result)
		return botDecision{ServiceID: result.ServiceID}, usage, err
	case botTimingInstruction:
		if in.MasterOnly {
			var result struct {
				MasterID  int64
				AnyMaster bool
			}
			instruction = "master_only"
			usage, err := call(&result)
			return botDecision{MasterID: result.MasterID, AnyMaster: result.AnyMaster}, usage, err
		}
		var result struct {
			MasterID                                                                         int64
			Date, DateFrom, DateTo, Month, MonthPart, After, Time                            string
			Confirm, AnyMaster, Alternative, Nearest, AfterExclusive, DateNeedsClarification bool
		}
		usage, err := call(&result)
		return botDecision{MasterID: result.MasterID, Date: result.Date, DateFrom: result.DateFrom, DateTo: result.DateTo, Month: result.Month, MonthPart: result.MonthPart, DateNeedsClarification: result.DateNeedsClarification, After: result.After, AfterExclusive: result.AfterExclusive, Time: result.Time, Confirm: result.Confirm, AnyMaster: result.AnyMaster, Alternative: result.Alternative, Nearest: result.Nearest}, usage, err
	default:
		return botDecision{}, botUsage{}, errors.New("unknown normalization stage")
	}
}

func (m polzaModel) ClarificationEnabled() bool {
	return m.config.Orchestrator != ""
}

func (m polzaModel) Clarify(ctx context.Context, d botDecision, expected string) (bool, botUsage, error) {
	if !m.ClarificationEnabled() {
		return false, botUsage{}, nil
	}
	var result struct{ Clarify bool }
	usage, err := m.complete(ctx, "Orchestrator · проверка неоднозначности", m.config.Orchestrator,
		botPrompt("clarify"),
		struct {
			Decision botDecision
			Expected string
		}{d, expected}, &result)
	return err == nil && result.Clarify, usage, err
}

func (m polzaModel) Draft(ctx context.Context, in botDraftInput) (string, botUsage, error) {
	var result struct{ Text string }
	instruction := botPrompt("ux")
	if in.Action == "ask_cancel_choice" {
		instruction += "\n" + botPrompt("ask_cancel_choice")
	}
	if bundle := activeSpecBundle; bundle != nil {
		instruction += "\n" + strings.Join(bundle.uxRules, "\n")
	}
	if in.Action == "master_unavailable" {
		instruction += "\n" + botPrompt("master_unavailable_instruction")
	}
	usage, err := m.complete(ctx, "Conversation UX", m.config.UX, instruction, in, &result)
	return result.Text, usage, err
}

func botProviderClient() *http.Client {
	client := providerHTTPClient()
	// Profile and completion requests each have their own context deadline.
	client.Timeout = 0
	return client
}

var errStructuredModelReply = errors.New("LLM structured result invalid")
var errIncompleteModelReply = errors.New("LLM response incomplete")

func (m polzaModel) complete(ctx context.Context, component, model, instruction string, input, dest any) (usage botUsage, err error) {
	if strings.TrimSpace(model) == "" {
		return usage, errBotModelNotConfigured
	}
	if facts, ok := ctx.Value(memoryFactsKey{}).(conversationFacts); ok {
		instruction += "\n" + botPrompt("memory_usage")
		input = struct {
			ConversationMemory conversationFacts
			Task               any
		}{modelFacts(facts), input}
	} else if prior, ok := ctx.Value(priorMemoryKey{}).(conversationFacts); ok {
		instruction += "\n" + botPrompt("prior_preferences")
		input = struct {
			PriorPreferences conversationFacts
			Task             any
		}{modelFacts(prior), input}
	}
	if j := currentJudge(ctx); j != nil {
		defer func() {
			if err == nil {
				j.capture(component, instruction, input, dest)
			}
		}()
	}
	corrections := 0
	contract := makeBotContract(dest)
	mode := polzaSchemaMode{note: "профиль модели не задан"}
	if fetch := m.profiles[model]; fetch != nil {
		mode = fetch()
	}
	var issue *botFormatIssue
	limits := activeSpecBundle.modelLimits
	timeout := limits.AttemptTimeoutSeconds
	if component == "Conversation UX" {
		timeout = limits.DraftAttemptTimeoutSeconds
	}
	for n := 0; n < limits.MaxAttempts; n++ {
		if ctx.Err() != nil {
			return usage, ctx.Err()
		}
		attempt, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
		delay := (time.Duration(limits.RetryInitialSeconds) * time.Second) << n
		retry := false
		var attemptUsage botUsage
		attemptUsage, err = m.completeAttempt(attempt, component, model, instruction+contract.instruction(), input, dest, &retry, &delay, n+1, contract, mode, &issue)
		cancel()
		usage.add(attemptUsage)
		if issue != nil && corrections < limits.MaxCorrections && n+1 < limits.MaxAttempts {
			corrections++
			instruction += "\n" + limits.CorrectionInstruction + " " + issue.correction
			issue = nil
			continue
		}
		if err == nil || !retry || n+1 == limits.MaxAttempts {
			return usage, err
		}
		delay = min(delay, time.Duration(limits.RetryDelayCapSeconds)*time.Second)
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
			return usage, err
		}
		select {
		case <-ctx.Done():
			return usage, ctx.Err()
		case <-time.After(delay):
		}
	}
	return usage, err
}

func (m polzaModel) completeAttempt(ctx context.Context, component, model, instruction string, input, dest any, retry *bool, delay *time.Duration, number int, contract botContract, mode polzaSchemaMode, issue **botFormatIssue) (usage botUsage, err error) {
	started := time.Now()
	trace, _ := ctx.Value(botTraceContextKey{}).(*botTrace)
	event := botEvent{Attempt: number, Component: component, Model: model, Reason: "Polza.ai · chat/completions"}
	var requestText, responseText, repeated string
	var providerBody bytes.Buffer
	if trace != nil {
		defer func() {
			event.DurationMS = time.Since(started).Milliseconds()
			event.Result = "ok"
			if err != nil {
				event.Result = err.Error()
			}
			event.Tokens = &usage
			if err != nil && !errors.Is(err, context.Canceled) {
				event.Exhausted = number == activeSpecBundle.modelLimits.MaxAttempts
				if m.db != nil {
					event.LogID = logProviderFailure(m.db, m.tenantID, trace.turn.TraceID, event)
				}
			} else if err == nil && number > 1 && m.db != nil {
				markRecovered(m.db, m.tenantID, trace.turn.TraceID, component, model, event.Reason)
			}
			trace.append(event, requestText, responseText)
			if trace.debug {
				p := trace.payload(len(trace.turn.Events) - 1)
				p.ExpectedFields = strings.Join(contract.fields, ", ")
				p.SchemaMode = mode.label()
				if event.Detail != "" && repeated != "" && err == nil {
					p.FormatIssue = event.Detail
				}
				if *issue != nil {
					p.FormatIssue = (*issue).reason
					p.UnexpectedFields = strings.Join((*issue).extra, ", ")
				}
				if providerBody.Len() > 0 {
					p.ProviderResponse = redactModelDebug(providerBody.String(), m.token)
				}
			}
		}()
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return usage, errors.New("LLM input encoding failed")
	}
	request := map[string]any{
		"model": model, "response_format": map[string]string{"type": "json_object"},
		"messages": []map[string]string{{"role": "system", "content": instruction}, {"role": "user", "content": string(raw)}},
	}
	limits := activeSpecBundle.modelLimits
	switch component {
	case "Router":
		if *limits.RouterOutputTokens > 0 {
			request["max_tokens"] = *limits.RouterOutputTokens
		}
	case "Проверка качества":
		request["max_tokens"] = limits.QualityOutputTokens
	case "Conversation UX":
		request["max_tokens"] = limits.DraftOutputTokens
	case "Нормализация", "Память диалога":
		if *limits.NormalizationOutputTokens > 0 {
			request["max_tokens"] = *limits.NormalizationOutputTokens
		}
	default:
		request["max_tokens"] = limits.NonRouterOutputTokens
	}
	if mode.strict {
		request["response_format"] = contract.schema()
	} else if mode.omit {
		delete(request, "response_format")
	}
	body, err := json.Marshal(request)
	if err != nil {
		return usage, errors.New("LLM request encoding failed")
	}
	if trace != nil && trace.debug {
		var formatted bytes.Buffer
		if json.Indent(&formatted, body, "", "  ") == nil {
			requestText = redactModelDebug(formatted.String(), m.token)
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, bytes.NewReader(body))
	if err != nil {
		return usage, errors.New("LLM request configuration invalid")
	}
	req.Header.Set("Authorization", "Bearer "+m.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := m.client.Do(req)
	if err != nil {
		*retry = true
		if ctx.Err() != nil {
			return usage, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return usage, context.DeadlineExceeded
		}
		return usage, errors.New("LLM provider unavailable")
	}
	defer resp.Body.Close()
	event.HTTPStatus = resp.StatusCode
	var reader io.Reader = io.LimitReader(resp.Body, 1<<20)
	if trace != nil && trace.debug {
		reader = io.TeeReader(reader, &providerBody)
	}
	if resp.StatusCode != http.StatusOK {
		if trace != nil && trace.debug {
			_, _ = io.Copy(io.Discard, reader)
		}
		code := resp.StatusCode
		*retry = code == 408 || code == 429 || code >= 500
		v := resp.Header.Get("Retry-After")
		if seconds, x := strconv.ParseUint(v, 10, 32); x == nil {
			*delay = max(*delay, time.Duration(seconds)*time.Second)
		} else if until, x := http.ParseTime(v); x == nil {
			*delay = max(*delay, time.Until(until))
		}
		return usage, fmt.Errorf("LLM provider HTTP %d", resp.StatusCode)
	}
	var reply struct {
		Choices []struct {
			Message      struct{ Content string }
			FinishReason string `json:"finish_reason"`
		}
		Usage struct {
			Prompt     int      `json:"prompt_tokens"`
			Completion int      `json:"completion_tokens"`
			Cost       *float64 `json:"cost_rub"`
		}
	}
	if err = json.NewDecoder(reader).Decode(&reply); err != nil {
		var timed interface{ Timeout() bool }
		*retry = errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) || (errors.As(err, &timed) && timed.Timeout())
		if ctx.Err() != nil {
			return usage, ctx.Err()
		}
		return usage, errors.New("LLM provider response invalid")
	}
	usage = botUsage{reply.Usage.Prompt, reply.Usage.Completion, reply.Usage.Cost}
	if trace != nil && trace.debug && len(reply.Choices) > 0 {
		responseText = redactModelDebug(reply.Choices[0].Message.Content, m.token)
	}
	if len(reply.Choices) == 0 || reply.Choices[0].FinishReason == "length" {
		*issue = formatIssue("Нет завершённого ответа модели", botPrompt("fix_incomplete"))
		return usage, errIncompleteModelReply
	}
	content := reply.Choices[0].Message.Content
	object := modelReplyObject(content)
	var allowance *string
	if component == "Нормализация" && *limits.NormalizationIdenticalRepeats == 1 {
		allowance = &repeated
	}
	if *issue = contract.decodeWithRepeat(object, dest, allowance); *issue != nil {
		return usage, errStructuredModelReply
	}
	if repeated != "" {
		event.Detail = "Одинаковый повтор поля " + repeated + " удалён без повторного вызова"
		if m.db != nil && trace != nil {
			writeTraceAlert(m.db, m.tenantID, component, event.Detail, caller(0), trace.turn.TraceID)
		}
	} else if object != content {
		event.Detail = "Пропущено пояснение или разметка вокруг JSON"
	}
	return usage, nil
}

type polzaSchemaMode struct {
	strict bool
	omit   bool
	note   string
}

func (m polzaSchemaMode) label() string {
	if m.strict {
		return "json_schema · " + m.note
	}
	if m.omit {
		return "Проверка в Go · " + m.note
	}
	return "json_object · " + m.note
}

func polzaSchemaProfile(ctx context.Context, client *http.Client, model, token string) (polzaSchemaMode, error) {
	unavailable := polzaSchemaMode{note: "профиль модели недоступен"}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(activeSpecBundle.modelLimits.ProfileTimeoutSeconds)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://polza.ai/api/v1/models/"+url.PathEscape(model), nil)
	if err != nil {
		return unavailable, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return unavailable, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return unavailable, nil
	}
	if resp.StatusCode != http.StatusOK {
		return unavailable, fmt.Errorf("model profile HTTP %d", resp.StatusCode)
	}
	type provider struct {
		Capabilities map[string]struct{ Status string }
		Parameters   []string `json:"supported_parameters"`
	}
	type capabilities struct {
		TopProvider *provider `json:"top_provider"`
	}
	var profile struct {
		capabilities
		Data capabilities
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&profile); err != nil {
		return unavailable, err
	}
	p := profile.TopProvider
	if p == nil {
		p = profile.Data.TopProvider
	}
	if p == nil {
		return unavailable, nil
	}
	strict := p.Capabilities["json_schema_strict"].Status
	if strict == "supported" {
		return polzaSchemaMode{strict: true, note: "провайдер подтвердил строгую схему"}, nil
	}
	if strict == "" && slices.Contains(p.Parameters, "structured_outputs") && slices.Contains(p.Parameters, "response_format") {
		return polzaSchemaMode{strict: true, note: "провайдер заявляет structured_outputs"}, nil
	}
	switch p.Capabilities["json_object"].Status {
	case "ignored":
		return polzaSchemaMode{omit: true, note: "провайдер игнорирует json_object, строгая схема не подтверждена"}, nil
	case "rejected":
		return polzaSchemaMode{omit: true, note: "провайдер отклоняет json_object, строгая схема не подтверждена"}, nil
	}
	return polzaSchemaMode{note: "провайдер не подтвердил строгую схему"}, nil
}

func readPolzaModelCatalog(ctx context.Context, client *http.Client) map[string]bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://polza.ai/api/v1/models", nil)
	if err != nil {
		return nil
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var catalog struct {
		Data []struct{ ID string }
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&catalog); err != nil || len(catalog.Data) == 0 {
		return nil
	}
	models := make(map[string]bool, len(catalog.Data))
	for _, model := range catalog.Data {
		models[model.ID] = true
	}
	return models
}
