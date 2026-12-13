# Как меняется диалог при правке YAML

[Руководство](RUNTIME_GUIDE.md) · [Справочник](CAPABILITIES.md) · [Проверка](VALIDATION.md)

Каждый фрагмент заменяет одну одноимённую точку внутри `spec.draft_only_booking_decisions` в [матрице](specs/matrices/transitions.yaml). Сохраните отступ ключа в файле. Все примеры независимы. Текст ответа иллюстративный, для проверки сравнивайте действие и состояние.

## Первый вопрос

Клиент пишет «Хочу записаться завтра». Дата распознана, доступно несколько филиалов, услуга и филиал ещё не выбраны. Исходное правило выбирает `ask_service`. Чтобы сначала узнать филиал, вставьте более узкое условие перед общим.

```yaml
after_initial_parameters:
  - id: branch_first
    all: [date_context_resolved, service_wording_missing, saved_service_missing, no_branch_resolution, no_saved_branch, multiple_branches]
    action: ask_branch
  - id: ask_service_when_branch_known
    all: [date_context_resolved, service_wording_missing, saved_service_missing, no_branch_resolution]
    action: ask_service
  - id: continue_initial
    action: continue_booking
```

Теперь бот спросит «Какой филиал вам удобнее?» и сохранит дату. Второе правило расширяет запрос услуги на случай ранее сохранённого или единственного филиала. Если достаточно поменять только первый вопрос, замените `action: ask_service` на `action: ask_branch` в исходном правиле с шестью фактами и сохраните исходный последний пункт.

## Приоритет двух подходящих правил

Филиал и услуга известны. Клиент спрашивает «А сколько стоит?» без даты. При выполнении условий `price_only` исходная матрица сначала отвечает о цене. Следующий вариант ставит уточнение даты выше ответа о цене.

```yaml
before_search:
  - {id: date_missing, all: [date_missing], action: ask_date}
  - id: price_only
    all: [price_requested, offer_unchanged, step_unchanged, no_new_date, no_new_time, no_new_time_bound, no_confirmation]
    action: answer_price
  - {id: search, action: search_slots}
```

При известной актуальной дате первое условие ложно. Проверяйте и этот случай. Для отдельного приоритета только при вопросе о цене добавьте правило с `all: [price_requested, date_missing]` перед исходным `price_only` и сохраните общий `date_missing` после него.

## Передача оператору

Клиент указал филиал, но услуга осталась неизвестной к моменту `service_question`. Обычный исход — `ask_service`. Следующий вариант передаст диалог оператору.

```yaml
service_question:
  - {id: service_missing, all: [service_missing], action: handoff}
  - {id: fallback, action: read_master_directory}
```

При известной услуге продолжится чтение справочника мастеров. Если вопрос прозвучал раньше, проверьте в трассировке `after_initial_parameters`. Точка `service_question` выполняется только после выбора филиала и обработки каталога услуг.

## Ошибка, которую обнаружит загрузчик

Если перенести общий `date_missing` выше отдельного правила `[price_requested, date_missing]`, отдельное правило станет недостижимым. Диагностика `is shadowed by` укажет оба идентификатора. Поднимите более узкое условие выше общего либо удалите лишнее правило.
