# Справочник решений Barbie

Точек в реестре Go — 46. Файл формируется автоматически. [Как обновить справочник](VALIDATION.md#обновление-справочника).

Найдите точку по имени из [матрицы](specs/matrices/transitions.yaml) или события `orchestrator-route`. [Правила редактирования](RUNTIME_GUIDE.md) · [Примеры](EXAMPLES.md).

Для условного действия включите в `all` все факты из второго столбца и хотя бы один из третьего, если он заполнен. Прочерк означает отсутствие дополнительного требования. Сам список `all` должен содержать минимум один доступный факт. Последний исход задаётся отдельно без `all`. Порядок строк таблицы алфавитный. Приоритет определяет порядок в YAML.

- [after_booking_parameter_change](#after_booking_parameter_change)
- [after_branch_resolution](#after_branch_resolution)
- [after_confirmation_recheck](#after_confirmation_recheck)
- [after_initial_parameters](#after_initial_parameters)
- [after_search](#after_search)
- [after_service_resolution](#after_service_resolution)
- [appointment_lookup_result](#appointment_lookup_result)
- [appointment_lookup_scope](#appointment_lookup_scope)
- [appointment_mutation_result](#appointment_mutation_result)
- [appointment_record_selection](#appointment_record_selection)
- [base_service_fallback](#base_service_fallback)
- [before_confirmation](#before_confirmation)
- [before_search](#before_search)
- [booking_advisory](#booking_advisory)
- [booking_branch_default](#booking_branch_default)
- [booking_consultation](#booking_consultation)
- [booking_path](#booking_path)
- [branch_information](#branch_information)
- [branch_question](#branch_question)
- [branch_scope_source](#branch_scope_source)
- [cancellation_disambiguation](#cancellation_disambiguation)
- [complaint_triage](#complaint_triage)
- [consultation_facts](#consultation_facts)
- [consultation_scope](#consultation_scope)
- [date_clarification](#date_clarification)
- [day_reference](#day_reference)
- [flexible_after_recheck](#flexible_after_recheck)
- [flexible_after_search](#flexible_after_search)
- [flexible_before_recheck](#flexible_before_recheck)
- [flexible_before_search](#flexible_before_search)
- [flexible_date_source](#flexible_date_source)
- [flexible_nearest_mode](#flexible_nearest_mode)
- [flexible_saved_parameters](#flexible_saved_parameters)
- [flexible_search_day](#flexible_search_day)
- [flexible_time_source](#flexible_time_source)
- [history_group_scope](#history_group_scope)
- [loyalty_information](#loyalty_information)
- [master_source](#master_source)
- [promo_information](#promo_information)
- [replacement_search](#replacement_search)
- [service_match](#service_match)
- [service_question](#service_question)
- [service_source](#service_source)
- [single_branch_source](#single_branch_source)
- [timing_resolution](#timing_resolution)
- [timing_source](#timing_source)

## after_booking_parameter_change

Доступные факты — `date_changed`, `time_constraint_changed`, `master_changed`, `alternative_requested`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `clear_offer` | — | — |

Последний исход — `keep_offer`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `date_changed`
- `time_constraint_changed`
- `master_changed`
- `alternative_requested`

## after_branch_resolution

Доступные факты — `branch_changed`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `reset_branch_dependents` | `branch_changed` | — |

Последний исход — `keep_parameters`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `branch_changed`

## after_confirmation_recheck

Доступные факты — `read_failed`, `selected_slot_available`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `confirmed_in_test_only` | `selected_slot_available` | — |
| `handoff` | — | — |

Последний исход — `search_new_slots`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `read_failed`

Обязательный приоритет

- При `read_failed` первым должно сработать `handoff`.

## after_initial_parameters

Доступные факты — `date_context_resolved`, `service_wording_missing`, `saved_service_missing`, `no_branch_resolution`, `no_saved_branch`, `multiple_branches`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `ask_branch` | `no_branch_resolution`, `no_saved_branch`, `multiple_branches` | — |
| `ask_service` | `service_wording_missing`, `saved_service_missing`, `no_branch_resolution` | — |

Последний исход — `continue_booking`.

## after_search

Доступные факты — `no_slots`, `unique_selected_slot`, `multiple_selected_slots`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `ask_confirmation` | `unique_selected_slot` | — |
| `ask_master` | `multiple_selected_slots` | — |
| `handoff` | — | — |
| `no_slots` | `no_slots` | — |
| `offer_slots` | `multiple_selected_slots` | — |

Последний исход — `offer_slots`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `no_slots`

## after_service_resolution

Доступные факты — `service_changed`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `reset_service_dependents` | `service_changed` | — |

Последний исход — `keep_parameters`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `service_changed`

## appointment_lookup_result

Доступные факты — `record_unresolved`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `handoff` | — | — |

Последний исход — `answer_appointment_information`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `record_unresolved`

## appointment_lookup_scope

Доступные факты — `records_adapter_missing`, `lookup_mode_unsupported`, `requested_fact_unsupported`, `mutation_scope_unsupported`, `target_date_invalid`, `identity_missing`, `branch_unresolved`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `ask_appointment_phone` | `identity_missing` | — |
| `handoff` | — | — |

Последний исход — `lookup_appointment`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `records_adapter_missing`
- `lookup_mode_unsupported`
- `requested_fact_unsupported`
- `mutation_scope_unsupported`
- `target_date_invalid`
- `identity_missing`
- `branch_unresolved`

Обязательный приоритет

- При `lookup_mode_unsupported` первым должно сработать `handoff`.
- При `mutation_scope_unsupported` первым должно сработать `handoff`.
- При `records_adapter_missing` первым должно сработать `handoff`.
- При `requested_fact_unsupported` первым должно сработать `handoff`.
- При `target_date_invalid` первым должно сработать `handoff`.

## appointment_mutation_result

Доступные факты — `record_unresolved`, `reschedule_supported`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `check_replacement_slots` | `reschedule_supported` | — |
| `handoff` | — | — |

Последний исход — `prepare_cancel_handoff`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `record_unresolved`
- `reschedule_supported`

Обязательный приоритет

- При `record_unresolved` первым должно сработать `handoff`.

## appointment_record_selection

Доступные факты — `records_missing`, `current_record_ambiguous`, `latest_visit_ambiguous`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `handoff` | — | — |

Последний исход — `select_record`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `records_missing`
- `current_record_ambiguous`
- `latest_visit_ambiguous`

## base_service_fallback

Доступные факты — `single_variant`, `multiple_variants`, `ranking_enabled`, `service_absent_in_branch`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `offer_other_branches` | `service_absent_in_branch` | — |
| `rank_variants` | `multiple_variants`, `ranking_enabled` | — |
| `use_single_variant` | `single_variant` | — |

Последний исход — `ask_service`.

## before_confirmation

Доступные факты — `explicit_confirmation`, `no_new_time`, `selected_slot_present`, `offer_present`, `awaiting_confirmation`, `same_offer`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `recheck_slot` | `explicit_confirmation`, `no_new_time`, `selected_slot_present`, `offer_present`, `awaiting_confirmation`, `same_offer` | — |

Последний исход — `search_slots`.

## before_search

Доступные факты — `price_requested`, `offer_unchanged`, `step_unchanged`, `no_new_date`, `no_new_time`, `no_new_time_bound`, `no_confirmation`, `date_missing`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `answer_price` | `price_requested`, `no_confirmation` | — |
| `ask_date` | `date_missing` | — |

Последний исход — `search_slots`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `date_missing`

## booking_advisory

Доступные факты — `model_suggests_clarification`, `date_context_resolved`, `no_new_date_range`, `no_new_branch`, `no_new_date`, `no_new_time`, `no_master_preference_change`, `no_alternative`, `no_secondary_intent`, `awaiting_slot`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `clarify_slot` | `awaiting_slot`, `model_suggests_clarification` | — |
| `handoff` | — | — |

Последний исход — `continue_booking`.

## booking_branch_default

Доступные факты — `history_choice`, `visit_lookup_allowed`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `lookup_visit_branch` | `visit_lookup_allowed` | — |
| `use_history_choice` | `history_choice` | — |

Последний исход — `leave_branch_unresolved`.

## booking_consultation

Доступные факты — `consultation_requested`, `service_unresolved`, `schedule_supplied`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `read_service_information` | `consultation_requested` | — |

Последний исход — `continue_booking`.

## booking_path

Доступные факты — `several_branches`, `branch_available`, `staff_preference`, `wants_nearest`, `has_date_range`, `previously_flexible`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `use_flexible_search` | — | `branch_available`, `several_branches` |

Последний исход — `use_single_branch_search`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `several_branches`

## branch_information

Доступные факты — `special_schedule_or_access_issue`, `no_matching_branches`, `no_branch_fact_requested`, `facts_unavailable`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `clarify_intent` | — | — |
| `handoff` | — | — |

Последний исход — `answer_branch_information`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `special_schedule_or_access_issue`
- `no_matching_branches`
- `no_branch_fact_requested`
- `facts_unavailable`

Обязательный приоритет

- При `special_schedule_or_access_issue` первым должно сработать `handoff`.

## branch_question

Доступные факты — `branch_missing`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `ask_branch` | `branch_missing` | — |
| `handoff` | — | — |

Последний исход — `read_service_catalog`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `branch_missing`

## branch_scope_source

Доступные факты — `explicit_branch_scope`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `use_explicit_scope` | `explicit_branch_scope` | — |

Последний исход — `retain_branch_scope`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `explicit_branch_scope`

## cancellation_disambiguation

Доступные факты — `cancel_requested`, `several_current_records`, `no_previous_cancel_question`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `ask_cancel_choice` | `cancel_requested`, `several_current_records`, `no_previous_cancel_question` | — |
| `continue_mutation_result` | — | — |

Последний исход — `continue_mutation_result`.

## complaint_triage

Доступные факты — `escalation_required`, `missing_context_safe_to_ask`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `ask_complaint_context` | `missing_context_safe_to_ask` | — |
| `handoff` | — | — |

Последний исход — `handoff`.

Обязательный приоритет

- При `escalation_required` первым должно сработать `handoff`.

## consultation_facts

Доступные факты — `service_unresolved`, `price_requested`, `price_missing`, `duration_requested`, `duration_missing`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `ask_service` | `service_unresolved` | — |
| `handoff` | — | — |

Последний исход — `answer_service_information`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `service_unresolved`
- `price_requested`, `price_missing`
- `duration_requested`, `duration_missing`

## consultation_scope

Доступные факты — `requires_human`, `no_catalog_fact_requested`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `handoff` | — | — |

Последний исход — `read_service_catalog`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `requires_human`
- `no_catalog_fact_requested`

Обязательный приоритет

- При `requires_human` первым должно сработать `handoff`.

## date_clarification

Доступные факты — `month_known`, `history_month_conflict`, `history_month_known`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `ask_date_days` | — | `month_known`, `history_month_known` |
| `ask_date_month` | — | — |

Последний исход — `ask_date_month`.

## day_reference

Доступные факты — `explicit_month_present`, `ordinal_day_unresolved`, `conflicting_history`, `valid_history_date`, `valid_current_month_date`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `leave_date_unresolved` | — | — |
| `use_current_month_date` | `valid_current_month_date` | — |
| `use_history_date` | `valid_history_date` | — |

Последний исход — `leave_date_unresolved`.

Обязательный приоритет

- При `conflicting_history` первым должно сработать `leave_date_unresolved`.
- При `explicit_month_present` первым должно сработать `leave_date_unresolved`.
- При `ordinal_day_unresolved` первым должно сработать `leave_date_unresolved`.

## flexible_after_recheck

Доступные факты — `unique_selected_slot`, `multiple_selected_slots`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `ask_confirmation` | `unique_selected_slot` | — |
| `clarify_slot` | `multiple_selected_slots` | — |
| `handoff` | — | — |
| `search_slots` | — | — |

Последний исход — `search_slots`.

## flexible_after_search

Доступные факты — `no_slots_in_range`, `no_slots`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `handoff` | — | — |
| `no_slots` | `no_slots` | — |
| `no_slots_in_range` | `no_slots_in_range` | — |

Последний исход — `offer_slots`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `no_slots`

## flexible_before_recheck

Доступные факты — `time_requested`, `awaiting_selection`, `offer_present`, `offer_fresh`, `same_date_constraints`, `same_time_constraint`, `no_alternative`, `no_nearest_request`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `recheck_slot` | `time_requested`, `awaiting_selection`, `offer_present`, `offer_fresh`, `same_date_constraints`, `same_time_constraint`, `no_alternative`, `no_nearest_request` | — |

Последний исход — `search_slots`.

## flexible_before_search

Доступные факты — `master_missing`, `named_master`, `branch_missing`, `service_missing`, `date_missing`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `ask_branch` | `branch_missing` | — |
| `ask_branch_for_level` | `master_missing` | — |
| `ask_date` | `date_missing` | — |
| `ask_service` | `service_missing` | — |
| `handoff` | — | — |
| `master_unavailable` | `master_missing`, `named_master` | — |

Последний исход — `search_slots`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `service_missing`
- `date_missing`

## flexible_date_source

Доступные факты — `exact_date_present`, `date_range_present`, `nearest_requested`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `clear_dates` | `nearest_requested` | — |
| `replace_with_date_range` | `date_range_present` | — |
| `replace_with_exact_date` | `exact_date_present` | — |

Последний исход — `retain_dates`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `exact_date_present`
- `date_range_present`
- `nearest_requested`

## flexible_nearest_mode

Доступные факты — `exact_date_present`, `nearest_requested`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `disable_nearest` | `exact_date_present` | — |
| `enable_nearest` | `nearest_requested` | — |

Последний исход — `retain_nearest`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `exact_date_present`
- `nearest_requested`

## flexible_saved_parameters

Доступные факты — `same_saved_branch`, `branch_snapshot_available`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `use_branch_snapshot` | `branch_snapshot_available` | — |
| `use_main_state` | `same_saved_branch` | — |

Последний исход — `start_without_saved_parameters`.

## flexible_search_day

Доступные факты — `matches_found`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `return_matches` | `matches_found` | — |

Последний исход — `continue_search`.

## flexible_time_source

Доступные факты — `time_constraint_present`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `replace_time_constraint` | `time_constraint_present` | — |

Последний исход — `retain_time_constraint`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `time_constraint_present`

## history_group_scope

Доступные факты — `group_unresolved`, `category_coverage_incomplete`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `handoff` | — | — |

Последний исход — `use_group_matches`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `group_unresolved`
- `category_coverage_incomplete`

## loyalty_information

Доступные факты — `samosale_unavailable`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `handoff` | — | — |

Последний исход — `handoff`.

## master_source

Доступные факты — `explicit_master`, `any_master`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `clear_master` | `any_master` | — |
| `use_explicit_master` | `explicit_master` | — |

Последний исход — `validate_saved_master`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `explicit_master`
- `any_master`

## promo_information

Доступные факты — `general_welcome_question`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `explain_general_welcome` | `general_welcome_question` | — |
| `handoff` | — | — |

Последний исход — `handoff`.

## replacement_search

Доступные факты — `target_in_past`, `service_scope_missing`, `master_scope_missing`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `keep_handoff` | — | — |

Последний исход — `search_slots`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `target_in_past`
- `service_scope_missing`
- `master_scope_missing`

## service_match

Доступные факты — `not_specified`, `multiple`, `needs_clarification`, `partial`, `not_found`, `exact`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `ask_service` | `not_specified` | — |
| `clarify_service_parameter` | `needs_clarification` | — |
| `explain_related_services` | `partial` | — |
| `present_service_options` | `multiple` | — |
| `service_not_found` | `not_found` | — |

Последний исход — `use_exact_service`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `not_specified`
- `multiple`
- `needs_clarification`
- `partial`
- `not_found`

## service_question

Доступные факты — `service_missing`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `ask_service` | `service_missing` | — |
| `handoff` | — | — |

Последний исход — `read_master_directory`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `service_missing`

## service_source

Доступные факты — `explicit_service`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `use_explicit_service` | `explicit_service` | — |

Последний исход — `validate_saved_service`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `explicit_service`

## single_branch_source

Доступные факты — `explicit_branch`, `saved_branch`, `only_catalog_branch`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `leave_branch_unresolved` | — | — |
| `use_catalog_branch` | `only_catalog_branch` | — |
| `use_explicit_branch` | `explicit_branch` | — |
| `validate_saved_branch` | `saved_branch` | — |

Последний исход — `leave_branch_unresolved`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `explicit_branch`

## timing_resolution

Доступные факты — `no_branch_date`, `date_needs_clarification`, `date_range_present`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `clarify_date` | `no_branch_date` | — |
| `use_flexible_search` | `no_branch_date`, `date_range_present` | — |

Последний исход — `merge_timing`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `no_branch_date`, `date_needs_clarification`

## timing_source

Доступные факты — `timing_value_present`, `extracted_date_conflict`.

| Условное действие | Обязательны все | Нужен хотя бы один |
|---|---|---|
| `use_branch_value` | `extracted_date_conflict` | — |
| `use_timing_value` | `timing_value_present` | — |

Последний исход — `use_branch_value`.

Для каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.

- `timing_value_present`
