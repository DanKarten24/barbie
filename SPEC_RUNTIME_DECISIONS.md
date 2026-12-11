# Карта решений пилота и связи со спеками

Тестовый чат (pilot_panel.go) и предпросмотр диалога (dialogs.go) используют pilotRun. Предпросмотр получает историю отправленных сообщений, тестовый чат продолжает сохранённое состояние. Ниже указаны фактические решения и документы, из которых нужно брать правила исполнения.

| Этап | Текущее решение | Документ для исполнения |
|---|---|---|
| Начало хода | Сохранённый handoff блокирует новый ответ | core/handoff.yaml, core/conversation_control.yaml |
| Router | Благодарность завершает ход без ответа, новая запись продолжает сценарий, unknown ведёт к уточнению, прочие цели пилот передаёт оператору | core/router.yaml, core/orchestrator.yaml, core/handoff.yaml |
| Ссылка на предложение | Реальный предпросмотр передаёт историю. Router пилота возвращает цель и вторичные цели | core/router.yaml, раздел о связи сообщения с предыдущим ходом. core/orchestrator.yaml, правила продолжения по отправленным сообщениям |
| Параметры записи | Сопоставление филиала, услуги, мастера, даты и времени. Недостающий обязательный параметр ведёт к уточнению | modules/shared/branch-normalization.yaml, service-normalization.yaml, master-normalization.yaml, date-normalization.yaml, time-preference-extraction.yaml, booking-parameter-completeness-check.yaml, next-best-question-builder.yaml |
| Цена | При сопутствующем вопросе о цене сценарий записи может продолжиться с ответом о цене | modules/shared/secondary-intent-lifecycle.yaml, response-rendering-rules.yaml |
| Свободное время | Поиск по известным параметрам, повторная проверка выбранного окна, уточнение при отсутствии окон или нескольких мастерах | modules/shared/slot-search-request-builder.yaml, slot-selection-policy.yaml, no-slot-fallback-logic.yaml, slot-offer-formatting.yaml |
| Подтверждение | Для текущего предложения и доступного окна пилот формирует черновик подтверждения | modules/shared/confirmation-step.yaml, core/global_policy_layer.yaml |
| Сбой | Ошибки маршрутизации, нормализации или поиска приводят к handoff. Ошибка текста откатывает изменения разговора | modules/shared/error-and-uncertainty-handling.yaml, core/handoff.yaml, core/conversation_ux_layer.yaml |
| Формулировка | Conversation UX получает действие, известные параметры и разрешённые времена | core/conversation_ux_layer.yaml, modules/shared/response-rendering-rules.yaml |
| Отмена обработки | Возвращается исходное состояние хода | core/orchestrator.yaml, core/conversation_control.yaml |

## С чего начать перенос

1. Использовать правило expected_answer_rule из core/router.yaml. Короткий ответ привязывается к актуальному ожидаемому ответу или достоверно определённому отправленному сообщению. Иначе результат неоднозначен.
2. Передавать оркестратору тип связи с историей и ссылку на сообщение. Проверять, что ссылка ведёт к отправленному сообщению текущего диалога.
3. Для продолжения предложения применять контракты нормализации и выбора окон к проверенным параметрам. Повторно запросить доступность и сформировать ответ.
4. Проверить продолжение, неоднозначность и недоступное окно. Убедиться, что ни ссылка на реплику оператора, ни согласие в Router не дают полномочий записи.
5. Включать весь активный набор из index.yaml. Статусы draft и review одинаково допустимы. При сборке проверять поддержку всех исполняемых правил.

