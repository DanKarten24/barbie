package main

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"time"
)

type traceView struct {
	Turn botTurn
	ID   string
}

func (turn botTurn) DebugView(id string) traceView { return traceView{turn, id} }

func (e botEvent) Technical() bool {
	if e.Result == "error" || e.HasChanges {
		return false
	}
	switch e.Reason {
	case "spec_bundle_loaded", "router_spec_rule", "start_booking", "keep_parameters", "keep_offer", "retain_dates", "retain_nearest", "retain_time_constraint", "continue_booking":
		return true
	}
	return e.Component == "orchestrator-dispatch" && !strings.HasPrefix(e.Reason, "Определяю")
}

func (e botEvent) ActorLabel() string {
	if e.Checkpoint != "" || e.isFailureAction() || e.Reason == "base_service_selected" || e.Reason == "base_service_ambiguous" {
		return "Правила YAML"
	}
	if e.Component == "conversation-ux" && (strings.HasPrefix(e.Detail, "transitions.bot_prompts.recovery_") || strings.HasSuffix(e.Detail, "bot_base_services.question")) {
		return "Правила YAML"
	}
	switch e.Component {
	case "conversation-memory", "Память диалога":
		return "Память диалога"
	case "service-popularity":
		return "Правила YAML"
	case "router", "Router":
		return "Маршрутизатор"
	case "booking-extraction", "Нормализация":
		return "Нормализация"
	case "conversation-ux", "Conversation UX":
		return "Подготовка ответа"
	case "orchestrator-model", "Orchestrator · проверка неоднозначности":
		return "Проверка неоднозначности"
	case "branch-directory-read", "service-catalog-read", "master-directory-read", "slot-search", "appointment-lookup", "visit-history-read":
		return "Сервис записи"
	case "YCLIENTS":
		return e.Component
	default:
		return "Сценарий Go"
	}
}

func (e botEvent) OperationLabel() string {
	switch e.Component {
	case "service-popularity":
		return "Выбор услуги по популярности"
	case "conversation-memory":
		return "Память диалога"
	case "alternative-plan":
		return "Составить план поиска"
	case "alternative-search":
		return "Проверить варианты записи"
	}
	if e.Checkpoint != "" {
		if title := traceCheckpoints[e.Checkpoint]; title != "" {
			return title
		}
		return e.Checkpoint
	}
	switch e.Component {
	case "orchestrator-dispatch":
		return e.Reason
	case "orchestrator-route":
		if e.isFailureAction() {
			return "Выбрать действие после ошибки"
		}
		if e.Reason == "draft_intent_transition" {
			return "Выбрать сценарий для цели клиента"
		}
	case "orchestrator-start":
		if e.Reason == "prepare_context" {
			return "Собрать историю и параметры"
		}
	case "router":
		return "Определить цель обращения"
	case "booking-extraction":
		stage := e.Reason
		if e.Result == "error" {
			stage, _, _ = strings.Cut(e.Detail, " · ")
		}
		switch stage {
		case "branch_parameters_checked":
			return "Найти филиал и пожелания"
		case "base_service_selected", "base_service_ambiguous":
			return "Проверить базовую услугу без вызова модели"
		case "service_parameters_checked":
			return "Сопоставить услугу с каталогом"
		case "master_parameters_checked":
			return "Уточнить мастера, дату и время"
		}
	case "appointment-lookup":
		return "Найти запись клиента"
	case "visit-history-read":
		return "Проверить прошлые визиты"
	case "orchestrator":
		return "Выбрать действие для ответа"
	}
	return e.StageLabel()
}

// Keep diagnosis separate from permanent events. Attempt details, including
// names of unexpected JSON fields, are loaded only from expiring payloads.
type traceFinding struct {
	Handoff                      bool
	Step                         botDebugEntry
	Heading, Cause, Rule, Action string
	Attempts                     []botDebugEntry
	Recovered                    bool
}

func (e botEvent) isFailureAction() bool {
	return e.Component == "orchestrator-route" && strings.HasPrefix(e.Detail, draftFailureActionsRuleID+".")
}

func (e botEvent) TraceResult() string {
	if e.isFailureAction() {
		switch e.Reason {
		case "continue":
			return "Продолжить сценарий"
		case "restore_state":
			return "Вернуть прежние параметры"
		}
		if label := botActionLabels[e.Reason]; label != "" {
			return label
		}
		if label := traceActions[e.Reason]; label != "" {
			return label
		}
	}
	if e.Attempt > 0 {
		switch e.Result {
		case "ok":
			return "Ответ получен"
		case errStructuredModelReply.Error():
			return "Ответ не соответствует формату"
		case errIncompleteModelReply.Error():
			return "Модель не завершила ответ"
		case "context deadline exceeded":
			return "Время ожидания истекло"
		case "context canceled":
			return "Вызов отменён"
		case "LLM provider unavailable":
			return "Провайдер недоступен"
		case "LLM provider response invalid":
			return "Не удалось прочитать ответ провайдера"
		}
	}
	if e.Result == "error" {
		_, code, _ := strings.Cut(e.Detail, " · ")
		switch code {
		case "draft_time_mismatch":
			return "Время в черновике не совпало с проверенными окнами"
		case "draft_empty":
			return "Модель вернула пустой текст"
		case "draft_too_long":
			return "Черновик превысил лимит символов"
		case "draft_encoding":
			return "Некорректная кодировка черновика"
		case "model_output_structure_invalid":
			return "Ответ модели не прошёл проверку формата"
		case "model_output_incomplete":
			return "Модель не завершила ответ"
		case "model_timeout":
			return "Время ожидания ответа модели истекло"
		case "model_cancelled":
			return "Вызов модели отменён"
		case "model_call_failed":
			return "Не удалось получить ответ модели"
		case "invalid_calendar_period", "invalid_or_conflicting_date_fields":
			return "Модель вернула некорректные или противоречивые даты"
		case "invalid_time_format":
			return "Время не соответствует формату ЧЧ:ММ"
		case "branch_outside_catalog":
			return "Филиала нет в каталоге сети"
		case "duplicate_branch_id":
			return "Филиал указан несколько раз"
		case "service_outside_catalog":
			return "Услуги нет в каталоге выбранного филиала"
		case "master_outside_catalog":
			return "Мастера нет в списке подходящих специалистов"
		case "conflicting_master_preferences":
			return "Выбор мастера противоречит другим пожеланиям"
		case "conflicting_time_preferences":
			return "Ограничения по времени противоречат друг другу"
		case "conflicting_wishes":
			return "Одновременно указаны новые пожелания и их сброс"
		case "conflicting_confirmation":
			return "Подтверждение записи противоречит изменению параметров"
		case "conflicting_branch_preferences":
			return "Указаны противоречивые пожелания по филиалу"
		case "unknown_master_level":
			return "Неизвестная категория мастера"
		case "invalid_route_or_catalog_reference":
			return "Сценарий или параметры не соответствуют каталогу"
		case "invalid_secondary_intent":
			return "Неизвестная дополнительная цель обращения"
		}
	}
	return e.Explanation()
}

func (turn botTurn) DebugFindings(rows []botDebugRow) []traceFinding {
	var findings []traceFinding
	var ruleForHandoff bool
	for i, row := range rows {
		step := row.Outcome
		if step.Component == "handoff" && !ruleForHandoff {
			f := traceFinding{Step: step, Heading: "Причина передачи оператору", Cause: step.Explanation(), Handoff: true}
			if turn.State.Handoff != nil {
				f.Cause = turn.HandoffReason()
			}
			// A business rule can request an operator without an error.
			for j := i - 1; j >= 0; j-- {
				previous := rows[j].Outcome
				if previous.Component == "orchestrator-dispatch" {
					continue
				}
				if (previous.Checkpoint != "" || previous.Component == "orchestrator-route") && previous.Reason == "handoff" {
					f.Rule = previous.Detail
					f.Step = previous
					f.Action = previous.TraceResult()
				}
				break
			}
			findings = append(findings, f)
			continue
		}
		var attempts []botDebugEntry
		failedAttempt := false
		for _, entry := range row.Entries() {
			if entry.Attempt == 0 {
				continue
			}
			attempts = append(attempts, entry)
			if entry.Result != "" && entry.Result != "ok" {
				failedAttempt = true
			}
		}
		if step.Result != "error" && !failedAttempt {
			continue
		}
		f := traceFinding{Step: step, Heading: "Ошибка обработки", Cause: step.TraceResult(), Attempts: attempts}
		if failedAttempt && step.Result == "ok" {
			f.Heading = "Повторный вызов успешен"
			f.Recovered = true
		}
		if step.Result == "error" && i+1 < len(rows) && rows[i+1].Outcome.isFailureAction() {
			rule := rows[i+1].Outcome
			f.Rule, f.Action = rule.Detail, rule.TraceResult()
			f.Heading = "Как обработана ошибка"
			if rule.Reason == "handoff" && turn.State.Handoff != nil {
				f.Handoff = true
				f.Heading = "Причина передачи оператору"
				ruleForHandoff = true
			}
		}
		findings = append(findings, f)
	}
	return findings
}

var traceCheckpoints = map[string]string{
	"booking_branch_default":         "Можно ли взять филиал из истории?",
	"promo_information":              "Какие условия акции сообщить?",
	"loyalty_information":            "Доступны ли данные о бонусах?",
	"appointment_lookup_scope":       "Достаточно ли данных для поиска записи?",
	"cancellation_disambiguation":    "Какую запись отменить?",
	"appointment_mutation_result":    "Как обработать изменение записи?",
	"replacement_search":             "Можно ли искать время для переноса?",
	"history_group_scope":            "Какие услуги учитывать в истории?",
	"appointment_record_selection":   "Какой визит подходит?",
	"appointment_lookup_result":      "Что сообщить о записи?",
	"complaint_triage":               "Нужна ли срочная передача жалобы?",
	"consultation_scope":             "Можно ли ответить по каталогу?",
	"service_match": "Как запрос соответствует каталогу?",
	"consultation_facts":             "Какие данные об услуге доступны?",
	"branch_information":             "Какие сведения о филиале нужны?",
	"booking_path":                   "Как продолжить запись?",
	"booking_advisory":               "Нужно ли уточнение модели?",
	"day_reference":                  "От какой даты считать день?",
	"date_clarification":             "Нужно ли уточнить месяц?",
	"timing_resolution":              "Как применить дату и время?",
	"branch_scope_source":            "Где искать свободное время?",
	"single_branch_source":           "Какой филиал использовать?",
	"base_service_fallback":          "Как выбрать вариант базовой услуги?",
	"service_source":                 "Какую услугу использовать?",
	"master_source":                  "Какого мастера выбрать?",
	"timing_source":                  "Откуда взять время?",
	"flexible_search_day":            "Нашлись ли окна в этот день?",
	"after_initial_parameters":       "Как применить пожелания?",
	"after_branch_resolution":        "Изменился ли филиал?",
	"branch_question":                "Нужно ли спросить филиал?",
	"after_service_resolution":       "Изменилась ли услуга?",
	"service_question":               "Нужно ли уточнить услугу?",
	"after_booking_parameter_change": "Нужно ли обновить предложение?",
	"before_search":                  "Можно ли искать окна?",
	"after_search":                   "Что предложить по итогам поиска?",
	"flexible_date_source":           "Какие даты проверить?",
	"flexible_nearest_mode":          "Искать ли ближайший день?",
	"flexible_time_source":           "Какое время учитывать?",
	"flexible_saved_parameters":      "Какие параметры филиала сохранить?",
	"flexible_before_search":         "Готовы ли параметры поиска?",
	"before_confirmation":            "Нужно ли перепроверить окно?",
	"after_confirmation_recheck":     "Осталось ли окно доступным?",
	"flexible_before_recheck":        "Можно ли проверить выбранное время?",
	"flexible_after_recheck":         "Подтвердилась ли доступность?",
	"flexible_after_search":          "Как продолжить после поиска?",
}

// Payloads live only in expiring debug storage. Event metadata is also used
// by the regular journal, so never put model data or snapshots there.
func (t *botTrace) payload(i int) *botPayload {
	ps := t.turn.Payloads
	if len(ps) > 0 && ps[len(ps)-1].Event == i {
		return &ps[len(ps)-1]
	}
	t.turn.Events[i].HasPayload = true
	t.turn.Payloads = append(ps, botPayload{Event: i})
	return &t.turn.Payloads[len(ps)]
}

func traceJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return "Данные недоступны"
	}
	return redactModelDebug(string(raw), "")
}

// Attach the final decision to the last lookup without replacing its counters.
func (t *botTrace) appointmentSummary() {
	if !t.debug || t.turn.AppointmentLookup == nil {
		return
	}
	for i := len(t.turn.Payloads) - 1; i >= 0; i-- {
		p := &t.turn.Payloads[i]
		if t.turn.Events[p.Event].Component != "appointment-lookup" {
			continue
		}
		data := map[string]any{"Сводка поиска": t.turn.AppointmentLookup}
		if json.Valid([]byte(p.Output)) {
			data["Результат шага"] = json.RawMessage(p.Output)
		} else {
			data["Результат шага"] = p.Output
		}
		p.Output = traceJSON(data)
		return
	}
}

func (t *botTrace) data(in, out any) {
	if !t.debug {
		return
	}
	p := t.payload(len(t.turn.Events) - 1)
	p.Input, p.Output = traceJSON(in), traceJSON(out)
}

// Bind completed calls to their actual operation even when another YAML
// decision was evaluated between the provider reply and Go validation.
func (t *botTrace) outcome() *botEvent {
	i := len(t.turn.Events) - 1
	e := &t.turn.Events[i]
	e.StepID = i + 1
	switch e.Component {
	case "orchestrator-dispatch":
		return e
	case "orchestrator-route", "orchestrator-start":
	default:
		e.Why = t.purpose
		t.purpose = ""
		for _, idx := range t.pending {
			t.turn.Events[idx].ParentStepID = e.StepID
		}
		t.pending = nil
	}
	if t.debug {
		t.observe(i)
	}
	return e
}

func traceParameters(s botState) map[string]any {
	m := map[string]any{
		"Варианты записи": s.Alternatives, "Намерения": s.Intents, "Клиенты и услуги": s.Participants, "Сценарий": s.Intent, "Этап": s.Step, "Ожидаемый ответ": s.ExpectedAnswerFor,
		"Филиал": s.Branch.Name, "ID филиала": s.Branch.ID, "Филиалы": slices.Clone(s.BranchChoices),
		"Запрошенная услуга": s.RequestedService, "Услуга": s.Service.Name, "ID услуги": s.Service.ID,
		"Мастер": s.Master.Name, "ID мастера": s.Master.ID, "Категория мастера": s.MasterLevel,
		"Запрошенный мастер": s.RequestedMaster, "Пожелания": s.Wishes, "Желаемое время": s.PreferredTime,
		"Дата": s.Date, "С даты": s.DateFrom, "По дату": s.DateTo, "Ближайшее время": s.Nearest,
		"После": s.After, "Строго позже": s.AfterExclusive, "Предложенные окна": slices.Clone(s.Options),
		"Выбранное окно": s.Selected, "Параметры филиалов": slices.Clone(s.FlexibleBooking),
	}
	for k, v := range m {
		if reflect.ValueOf(v).IsZero() {
			delete(m, k)
		}
	}
	return m
}

func traceDecisionFields(d botDecision) map[string]any {
	result := map[string]any{}
	v := reflect.ValueOf(d)
	for i := 0; i < v.NumField(); i++ {
		if !v.Field(i).IsZero() {
			result[v.Type().Field(i).Name] = v.Field(i).Interface()
		}
	}
	return result
}

func (t *botTrace) branchNames() []string {
	var names []string
	for _, id := range t.turn.State.BranchChoices {
		for _, branch := range t.branches {
			if branch.ID == id {
				names = append(names, branch.Name)
				break
			}
		}
	}
	return names
}

type overviewField struct{ Label, Value string }

func (turn botTurn) DebugOverview() []overviewField {
	s := turn.State
	intent := turn.Intent
	if intent == "" {
		intent = s.Intent
	}
	var fields []overviewField
	add := func(label, value string) {
		if value = strings.TrimSpace(value); value != "" {
			fields = append(fields, overviewField{label, value})
		}
	}
	add("Цель", debugReasons[intent])
	// A paused booking may still be in state while the customer asks something else.
	if intent != "intent_booking_create" || turn.DraftFailed {
		return fields
	}
	service, master := s.Service.Name, s.Master.Name
	if service == "" {
		service = s.RequestedService
	}
	if master == "" {
		master = s.RequestedMaster
	}
	add("Услуга", service)
	if len(turn.DebugBranches) > 0 {
		names := make([]string, 0, len(turn.DebugBranches))
		for _, name := range turn.DebugBranches {
			names = append(names, shortBranchName(name))
		}
		add("Филиал", strings.Join(names, ", "))
	} else {
		add("Филиал", shortBranchName(s.Branch.Name))
	}
	add("Мастер", master)
	day := func(raw string) string {
		if date, err := time.Parse(time.DateOnly, raw); err == nil {
			return offerDay(date)
		}
		return raw
	}
	date, clock := day(s.Date), s.PreferredTime
	switch {
	case s.Selected != nil:
		date, clock = offerDay(s.Selected.StartAt), s.Selected.StartAt.Format("15:04")
	case date != "":
	case s.DateFrom != "" && s.DateTo != "" && s.DateFrom != s.DateTo:
		date = day(s.DateFrom) + " — " + day(s.DateTo)
	case s.DateFrom != "":
		date = day(s.DateFrom)
	case s.DateTo != "":
		date = "До " + day(s.DateTo)
	case s.Nearest:
		date = "Ближайшая"
	}
	if clock == "" && s.After != "" {
		clock = "С " + s.After
		if s.AfterExclusive {
			clock = "После " + s.After
		}
	}
	add("Дата", date)
	add("Время", clock)
	add("Пожелания", s.Wishes)
	return fields
}

func (t *botTrace) observe(i int) {
	next := traceParameters(t.turn.State)
	// Flexible searches retain a list of IDs instead of a single Branch.
	if names := t.branchNames(); len(names) > 0 {
		next["Названия филиалов"] = names
	}
	changes := map[string]map[string]any{}
	for k, v := range next {
		if !reflect.DeepEqual(t.last[k], v) {
			changes[k] = map[string]any{"before": t.last[k], "after": v}
		}
	}
	for k, v := range t.last {
		if _, ok := next[k]; !ok {
			changes[k] = map[string]any{"before": v, "after": nil}
		}
	}
	t.last = next
	if len(changes) > 0 {
		t.turn.Events[i].HasChanges = true
		p := t.payload(i)
		if p.Changes != "" {
			var earlier map[string]map[string]any
			if json.Unmarshal([]byte(p.Changes), &earlier) == nil {
				for k, v := range earlier {
					if c := changes[k]; c != nil {
						c["before"] = v["before"]
					} else {
						changes[k] = v
					}
				}
			}
		}
		p.Changes = traceJSON(changes)
	}
}

func (t *botTrace) memory(result memoryResult) {
	if !t.debug {
		return
	}
	t.data(map[string]any{"PreviousMemory": result.Before}, map[string]any{"ConversationMemory": result.After})
	changes := map[string]map[string]string{}
	for field, label := range map[string]string{
		"ClientFirstName": "Имя клиента", "Service": "Услуги", "Master": "Мастер", "Level": "Уровень мастера",
		"Branch": "Филиал", "Schedule": "Дата и время", "Wishes": "Пожелания",
	} {
		before, after := result.Before[field], result.After[field]
		if before.Value != after.Value {
			changes["Память · "+label] = map[string]string{"before": before.Value, "after": after.Value}
		}
	}
	if len(changes) > 0 {
		i := len(t.turn.Events) - 1
		t.turn.Events[i].HasChanges = true
		t.payload(i).Changes = traceJSON(changes)
	}
}

func (t *botTrace) decision(key string, facts map[string]bool, selected bookingDecisionRule) {
	var checks []map[string]any
	matched := false
	for _, r := range activeSpecBundle.bookingDecisions[key] {
		status := "Пропущено после выбора"
		var failed []string
		if !matched {
			for _, k := range r.All {
				if !facts[k] {
					failed = append(failed, k)
				}
			}
			status = "Условия не выполнены"
			if r.ID == selected.ID {
				matched = true
				status = "Выбрано"
			}
		}
		item := map[string]any{"id": r.ID, "all": r.All, "action": r.Action, "Статус": status}
		if len(failed) > 0 {
			item["Не выполнены"] = failed
		}
		checks = append(checks, item)
	}
	t.data(facts, map[string]string{"Правило": selected.ID, "Действие": selected.Action})
	t.payload(len(t.turn.Events) - 1).Rule = traceJSON(map[string]any{"Файл": transitionSpecPath, "Проверка": key, "Правила по порядку": checks})
}

func (t *botTrace) catalogBranches(branches []BookingBranch) {
	if t.debug {
		t.branches = branches
		t.data("Филиалы сети", branches)
	}
}

func traceCatalog(ctx context.Context, branch int64, services []BookingService) {
	if j := currentJudge(ctx); j != nil { j.catalog(branch, services) }
	if t, _ := ctx.Value(botTraceContextKey{}).(*botTrace); t != nil && t.debug {
		t.data(map[string]int64{"ID филиала": branch}, map[string]any{"Количество": len(services), "Услуги": services})
	}
}

func traceMasters(ctx context.Context, branch, service int64, level string, all, eligible []BookingMaster) {
	if t, _ := ctx.Value(botTraceContextKey{}).(*botTrace); t != nil && t.debug {
		t.data(map[string]any{"ID филиала": branch, "ID услуги": service, "Категория": level, "Всего": len(all)}, map[string]any{"Исключено по категории": len(all) - len(eligible), "Подходят": eligible})
	}
}

func traceSlots(ctx context.Context, branch, service, master int64, date string, s botState, all, filtered []BookingSlot, rejected map[string]int) {
	if j := currentJudge(ctx); j != nil { j.slots(branch, service, master, date, filtered) }
	if t, _ := ctx.Value(botTraceContextKey{}).(*botTrace); t != nil && t.debug {
		t.data(map[string]any{"ID филиала": branch, "ID услуги": service, "ID мастера": master, "Дата": date, "После": s.After, "Строго позже": s.AfterExclusive, "Желаемое время": s.PreferredTime}, map[string]any{"Получено": len(all), "Отсеяно": len(all) - len(filtered), "Причины": rejected, "Осталось": len(filtered), "Результат": filtered})
	}
}

var traceActions = map[string]string{
	"answer_appointment_information": "Ответить о записи",
	"answer_branch_information":      "Сообщить сведения о филиале",
	"answer_service_information":     "Сообщить сведения об услуге",
	"ask_appointment_phone":          "Запросить телефон для поиска записи",
	"ask_cancel_choice":              "Уточнить, какую запись отменить",
	"ask_complaint_context":          "Уточнить обстоятельства жалобы",
	"check_replacement_slots":        "Проверить окна для переноса",
	"clarify_date":                   "Уточнить дату",
	"clear_dates":                    "Сбросить даты",
	"clear_master":                   "Сбросить мастера",
	"clear_offer":                    "Сбросить старое предложение",
	"continue_booking":               "Продолжить запись",
	"continue_mutation_result":       "Продолжить обработку изменения",
	"continue_search":                "Продолжить поиск",
	"disable_nearest":                "Отключить поиск ближайшего окна",
	"enable_nearest":                 "Искать ближайшее окно",
	"explain_general_welcome":        "Объяснить условия первого визита",
	"handoff":                        "Передать оператору",
	"keep_handoff":                   "Оставить передачу оператору",
	"keep_offer":                     "Сохранить предложение",
	"keep_parameters":                "Сохранить параметры",
	"leave_branch_unresolved":        "Филиал не определён",
	"leave_date_unresolved":          "Дата не определена",
	"lookup_appointment":             "Искать запись",
	"lookup_visit_branch":            "Проверить филиал прошлого визита",
	"merge_timing":                   "Объединить параметры времени",
	"prepare_cancel_handoff":         "Передать отмену оператору",
	"read_master_directory":          "Проверить мастеров",
	"read_service_catalog":           "Проверить услуги",
	"recheck_slot":                   "Перепроверить окно",
	"replace_time_constraint":        "Обновить ограничение времени",
	"replace_with_date_range":        "Применить диапазон дат",
	"replace_with_exact_date":        "Применить точную дату",
	"reset_branch_dependents":        "Сбросить параметры прежнего филиала",
	"reset_service_dependents":       "Сбросить мастера и предложение",
	"retain_branch_scope":            "Сохранить выбранные филиалы",
	"retain_dates":                   "Сохранить даты",
	"retain_nearest":                 "Сохранить режим поиска",
	"retain_time_constraint":         "Сохранить ограничение времени",
	"return_matches":                 "Подходящие окна найдены",
	"search_new_slots":               "Искать другие окна",
	"search_slots":                   "Найти свободные окна",
	"select_record":                  "Выбрать запись",
	"start_without_saved_parameters": "Начать без сохранённых параметров",
	"use_branch_snapshot":            "Взять сохранённые параметры филиала",
	"use_branch_value":               "Взять значение из разбора филиала",
	"use_catalog_branch":             "Взять единственный филиал каталога",
	"use_current_month_date":         "Взять дату текущего месяца",
	"use_explicit_branch":            "Применить определённый филиал",
	"use_explicit_master":            "Применить выбранного мастера",
	"use_explicit_scope":             "Применить выбранные филиалы",
	"use_explicit_service":           "Применить выбранную услугу",
	"use_flexible_search":            "Поиск по диапазону дат или филиалам",
	"use_group_matches":              "Использовать совпадения по группе услуг",
	"use_history_choice":             "Взять филиал из переписки",
	"use_history_date":               "Взять дату из переписки",
	"use_main_state":                 "Взять текущие параметры записи",
	"use_single_branch_search":       "Поиск в одном филиале",
	"use_timing_value":               "Взять значение из разбора времени",
	"validate_saved_branch":          "Проверить сохранённый филиал",
	"validate_saved_master":          "Проверить сохранённого мастера",
	"validate_saved_service":         "Проверить сохранённую услугу",
}
