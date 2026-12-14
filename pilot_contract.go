package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
	"time"
)

// A single tree describes the schema sent to the provider, the prompt and
// the local decoder. Only trusted Go fields can be used in error paths.
type pilotContract struct {
	kind     string
	fields   []string
	children map[string]*pilotContract
	item     *pilotContract
	layout   string
	example  any
}

const examplePrefix = "Shape example only (replace values using the task and input): "

func makePilotContract(dest any) pilotContract {
	return *contractNode(reflect.TypeOf(dest).Elem(), "")
}

func contractNode(t reflect.Type, key string) *pilotContract {
	c := &pilotContract{example: reflect.Zero(t).Interface()}
	switch t.Kind() {
	case reflect.Struct:
		c.kind = "object"
		c.fields = []string{}
		c.children = map[string]*pilotContract{}
		example := map[string]any{}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() || f.Tag.Get("json") == "-" {
				continue
			}
			// Catalog staff IDs are branch-local and are only resolved after extraction.
			if t == reflect.TypeOf(BookingAlternative{}) && slices.Contains([]string{"MasterIDs", "PreferredMasterIDs", "ExcludedMasterIDs"}, f.Name) {
				continue
			}
			child := contractNode(f.Type, f.Name)
			c.fields = append(c.fields, f.Name)
			c.children[f.Name] = child
			example[f.Name] = child.example
		}
		c.example = example
	case reflect.Slice:
		c.kind = "array"
		c.item = contractNode(t.Elem(), key)
		c.example = []any{}
	case reflect.Bool:
		c.kind = "boolean"
	case reflect.Int, reflect.Int64:
		c.kind = "integer"
	case reflect.String:
		c.kind = "string"
		switch key {
		case "Date", "DateFrom", "DateTo", "TargetDate", "ExcludedDates":
			c.layout = time.DateOnly
		case "After", "Time":
			c.layout = "15:04"
		case "Month":
			c.layout = "2006-01"
		case "Intent":
			c.example = "unknown"
		case "Text":
			c.example = "Какую услугу вы хотите выбрать?"
		case "Severity":
			c.example = "standard"
		case "Mode":
			c.example = "current"
		case "Fact":
			c.example = "general"
		}
	default:
		panic("unsupported LLM output type for " + key)
	}
	if t == reflect.TypeOf(BookingDateRange{}) || t == reflect.TypeOf(BookingTimeWindow{}) {
		layout := time.DateOnly
		if t == reflect.TypeOf(BookingTimeWindow{}) {
			layout = "15:04"
		}
		for _, field := range []string{"From", "To"} {
			c.children[field].layout = layout
		}
	}
	return c
}

func (c pilotContract) property() map[string]any {
	p := map[string]any{"type": c.kind}
	switch c.kind {
	case "array":
		p["items"] = c.item.property()
	case "object":
		props := map[string]any{}
		for _, k := range c.fields {
			props[k] = c.children[k].property()
		}
		p["properties"], p["required"], p["additionalProperties"] = props, c.fields, false
	}
	return p
}

func (c pilotContract) schema() map[string]any {
	return map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "stage_output", "strict": true, "schema": c.property()}}
}

func (c pilotContract) describe() string {
	switch c.kind {
	case "array":
		return "array of " + c.item.describe()
	case "object":
		fields := make([]string, 0, len(c.fields))
		for _, k := range c.fields {
			fields = append(fields, k+" ("+c.children[k].describe()+")")
		}
		return "{" + strings.Join(fields, ", ") + "}"
	}
	switch c.layout {
	case time.DateOnly:
		return "string YYYY-MM-DD or empty"
	case "15:04":
		return "string HH:MM or empty"
	case "2006-01":
		return "string YYYY-MM or empty"
	}
	return c.kind
}

func (c pilotContract) instruction() string {
	example, _ := json.Marshal(c.example)
	var nested string
	if a := c.children["Alternatives"]; a != nil && a.item != nil && a.item.children["DateRanges"] != nil && a.item.children["TimeWindows"] != nil {
		// Generate a full element with every required empty list. Illustrative
		// dates must never become implicit constraints on other requests.
		variant := contractNode(reflect.TypeOf(BookingAlternative{}), "").project(reflect.ValueOf(BookingAlternative{
			DateRanges:  []BookingDateRange{{From: "2030-01-03", To: "2030-01-03"}, {From: "2030-01-06", To: "2030-01-06"}},
			TimeWindows: []BookingTimeWindow{{From: "14:00", FromExclusive: true}},
		}))
		raw, _ := json.Marshal(variant)
		nested = "\nFor the example request ‘3 или 6 января 2030 после 14’ the Alternatives array would contain this single item. Never copy example dates or times unless requested: " + string(raw)
	}
	return "\nOutput contract for this step only. Return exactly one JSON object. The first character must be { and the last must be }. Do not output analysis, a preamble, intermediate calculations, or a summary. Put only requested data in field values. Include every listed key exactly once with the exact spelling and type, also inside nested objects. Use [] for absent lists. Never add keys, comments, Markdown, explanations or null. Input fields are context, not output keys.\nRequired fields: " + c.describe() + "." + nested + "\n" + examplePrefix + string(example)
}

type pilotFormatIssue struct {
	reason     string
	extra      []string
	correction string
}

func formatIssue(reason, correction string) *pilotFormatIssue {
	return &pilotFormatIssue{reason: reason, correction: correction}
}

// A model can put arbitrary data in keys. Only surface trusted field names
// from other stages. Never echo values or unknown keys in diagnostics or retries.
func knownOutputKey(key string) bool {
	if _, ok := reflect.TypeOf(pilotDecision{}).FieldByName(key); ok {
		return true
	}
	return slices.Contains([]string{"Text", "Clarify", "Supported", "TargetDate", "Mode", "Fact", "Ordinal", "ServiceFilter", "ServiceGroupFilter", "MasterFilter", "Severity", "MissingVisitContext", "AllBranches", "AddressRequested", "HoursRequested", "SpecialScheduleOrAccessIssue", "PriceRequested", "DurationRequested", "RequiresHuman"}, key)
}

// Some providers prepend prose or wrap their answer in Markdown. Only
// unwrap one complete object. Never search inside a broken object or array.
// The stage-specific contract still validates every key, type and value.
func modelReplyObject(content string) string {
	text := strings.TrimSpace(content)
	i := strings.IndexAny(text, "{}[]")
	if i <= 0 || text[i] != '{' {
		return content
	}
	prefix, object := strings.TrimSpace(text[:i]), text[i:]
	const fence = "```"
	if before, lang, fenced := strings.Cut(prefix, fence); fenced {
		lang = strings.TrimSpace(lang)
		if strings.ContainsAny(before, "~`") || (lang != "" && !strings.EqualFold(lang, "json")) || !strings.HasSuffix(object, fence) {
			return content
		}
		object = strings.TrimSpace(strings.TrimSuffix(object, fence))
	} else if strings.Contains(prefix, "~~~") {
		return content
	}
	if !json.Valid([]byte(object)) {
		return content
	}
	return object
}

func (c pilotContract) decode(content string, dest any) *pilotFormatIssue {
	content = strings.TrimSpace(content)
	if !strings.HasPrefix(content, "{") {
		if strings.Contains(content, "{") {
			return formatIssue("Текст или разметка перед JSON", "Start with the opening brace, without a preamble or code fence.")
		}
		return formatIssue("Ожидался объект JSON", "Return one JSON object.")
	}
	result := reflect.New(reflect.TypeOf(dest).Elem()).Elem()
	if issue := c.decodeObject(json.NewDecoder(strings.NewReader(content)), result, ""); issue != nil {
		return issue
	}
	reflect.ValueOf(dest).Elem().Set(result)
	return nil
}

func (c pilotContract) decodeValue(raw json.RawMessage, v reflect.Value, path string) *pilotFormatIssue {
	wrongType := formatIssue("Неверный тип поля "+path+" (ожидается "+c.kind+")", "Use "+c.kind+" for "+path+".")
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return wrongType
	}
	switch c.kind {
	case "object":
		if raw[0] != '{' {
			return wrongType
		}
		return c.decodeObject(json.NewDecoder(bytes.NewReader(raw)), v, path+".")
	case "array":
		if raw[0] != '[' {
			return wrongType
		}
		// Check each item before growing the typed slice. A short invalid
		// element must not trigger allocations for the entire response.
		dec := json.NewDecoder(bytes.NewReader(raw))
		if _, err := dec.Token(); err != nil {
			return wrongType
		}
		v.Set(reflect.MakeSlice(v.Type(), 0, 0))
		for dec.More() {
			var elem json.RawMessage
			if dec.Decode(&elem) != nil {
				return wrongType
			}
			item := reflect.New(v.Type().Elem()).Elem()
			if issue := c.item.decodeValue(elem, item, fmt.Sprintf("%s[%d]", path, v.Len())); issue != nil {
				return issue
			}
			v.Set(reflect.Append(v, item))
		}
		if end, err := dec.Token(); err != nil || end != json.Delim(']') {
			return wrongType
		}
	default:
		if json.Unmarshal(raw, v.Addr().Interface()) != nil {
			return wrongType
		}
		if c.layout != "" && v.String() != "" {
			if _, err := time.Parse(c.layout, v.String()); err != nil || len(v.String()) != len(c.layout) {
				return formatIssue("Неверный формат даты или времени в поле "+path, "Follow the required format for "+path+".")
			}
		}
	}
	return nil
}

func (c pilotContract) decodeObject(dec *json.Decoder, result reflect.Value, prefix string) *pilotFormatIssue {
	_, err := dec.Token()
	invalid := formatIssue("Некорректный или оборванный JSON", "Check JSON syntax and close the object.")
	if err != nil {
		return invalid
	}
	seen := map[string]bool{}
	var extra []string
	var hidden int

	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return invalid
		}
		if seen[key] {
			if _, known := c.children[key]; known {
				return formatIssue("Повторяется поле "+prefix+key, "Include "+prefix+key+" exactly once.")
			}
			return formatIssue("Повторяется постороннее поле", "Do not repeat or add fields.")
		}
		seen[key] = true
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return invalid
		}
		child, expected := c.children[key]
		if !expected {
			if knownOutputKey(key) {
				extra = append(extra, prefix+key)
			} else {
				hidden++
			}
			continue
		}
		if issue := child.decodeValue(raw, result.FieldByName(key), prefix+key); issue != nil {
			return issue
		}
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return invalid
	}
	if _, err := dec.Token(); err != io.EOF {
		return formatIssue("После JSON есть дополнительный текст или объект", "Stop immediately after the closing brace.")
	}
	if hidden > 0 {
		extra = append(extra, fmt.Sprintf("скрытых полей: %d", hidden))
	}
	if len(extra) > 0 {
		reason, correction := "Лишние поля в ответе", "Remove all additional fields. Only the required keys are allowed."
		if prefix != "" {
			parent := strings.TrimSuffix(prefix, ".")
			reason += " в " + parent
			correction += " Check " + parent + "."
		}
		return &pilotFormatIssue{reason: reason, extra: extra, correction: correction}
	}
	var missing []string
	for _, key := range c.fields {
		if !seen[key] {
			missing = append(missing, prefix+key)
		}
	}
	if len(missing) > 0 {
		list := strings.Join(missing, ", ")
		return formatIssue("Не хватает обязательных полей: "+list, "Include all required fields, including "+list+".")
	}

	return nil
}

// Project saved state through the same field whitelist as the response schema.
// Nil slices from legacy turns become [] and private IDs never reach the model.
func (c pilotContract) project(v reflect.Value) any {
	switch c.kind {
	case "array":
		values := make([]any, v.Len())
		for i := range values {
			values[i] = c.item.project(v.Index(i))
		}
		return values
	case "object":
		values := make(map[string]any, len(c.fields))
		for _, k := range c.fields {
			values[k] = c.children[k].project(v.FieldByName(k))
		}
		return values
	default:
		return v.Interface()
	}
}
