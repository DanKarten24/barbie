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

// All stages return flat objects. The same Go type determines the prompt,
// the provider schema and the exact local validation rules.
type pilotContract struct {
	fields     []string
	types      map[string]string
	properties map[string]any
	example    string
}

const examplePrefix = "Shape example only (replace values using the task and input): "

func makePilotContract(dest any) pilotContract {
	result := reflect.TypeOf(dest).Elem()
	c := pilotContract{fields: []string{}, types: map[string]string{}, properties: map[string]any{}}
	example := map[string]any{}
	for i := 0; i < result.NumField(); i++ {
		f := result.Field(i)
		c.fields = append(c.fields, f.Name)
		kind := f.Type
		if kind.Kind() == reflect.Slice {
			kind = kind.Elem()
		}
		var name string
		switch kind.Kind() {
		case reflect.Bool:
			name = "boolean"
		case reflect.Int64:
			name = "integer"
		case reflect.String:
			name = "string"
		default:
			panic("unsupported LLM output type for " + f.Name)
		}
		if f.Type.Kind() == reflect.Slice {
			c.types[f.Name] = "array of " + name + "s"
			c.properties[f.Name] = map[string]any{"type": "array", "items": map[string]string{"type": name}}
			example[f.Name] = []any{}
		} else {
			c.types[f.Name] = name
			c.properties[f.Name] = map[string]string{"type": name}
			example[f.Name] = reflect.Zero(f.Type).Interface()
		}
	}
	// Fill constrained strings with legal examples rather than invalid empty values.
	for k, v := range map[string]string{"Intent": "unknown", "Text": "Какую услугу вы хотите выбрать?", "Severity": "standard", "Mode": "current", "Fact": "general"} {
		if _, ok := example[k]; ok {
			example[k] = v
		}
	}
	encoded, _ := json.Marshal(example)
	c.example = string(encoded)
	return c
}

func (c pilotContract) schema() map[string]any {
	return map[string]any{"type": "json_schema", "json_schema": map[string]any{
		"name": "stage_output", "strict": true, "schema": map[string]any{
			"type": "object", "properties": c.properties, "required": c.fields, "additionalProperties": false,
		},
	}}
}

func (c pilotContract) instruction() string {
	fields := make([]string, 0, len(c.fields))
	for _, k := range c.fields {
		spec := k + " (" + c.types[k] + ")"
		switch k {
		case "Date", "DateFrom", "DateTo", "TargetDate":
			spec += " YYYY-MM-DD or empty"
		case "After", "Time":
			spec += " HH:MM or empty"
		case "Month":
			spec += " YYYY-MM or empty"
		}
		fields = append(fields, spec)
	}
	return "\nOutput contract for this step only. Return exactly one JSON object. Include every listed key exactly once with the exact spelling and type. Never add keys, comments, Markdown, explanations or null. Input fields are context, not output keys.\nRequired fields: " + strings.Join(fields, ", ") + ".\n" + examplePrefix + c.example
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

func (c pilotContract) decode(content string, dest any) *pilotFormatIssue {
	content = strings.TrimSpace(content)
	if !strings.HasPrefix(content, "{") {
		if strings.Contains(content, "{") {
			return formatIssue("Текст или разметка перед JSON", "Start with the opening brace, without a preamble or code fence.")
		}
		return formatIssue("Ожидался объект JSON", "Return one JSON object.")
	}
	dec := json.NewDecoder(strings.NewReader(content))
	_, err := dec.Token()
	invalid := formatIssue("Некорректный или оборванный JSON", "Check JSON syntax and close the object.")
	if err != nil {
		return invalid
	}
	seen := map[string]bool{}
	var extra []string
	var hidden int
	result := reflect.New(reflect.TypeOf(dest).Elem())
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return invalid
		}
		if seen[key] {
			if _, known := c.types[key]; known {
				return formatIssue("Повторяется поле "+key, "Include "+key+" exactly once.")
			}
			return formatIssue("Повторяется постороннее поле", "Do not repeat or add fields.")
		}
		seen[key] = true
		var raw json.RawMessage
		if dec.Decode(&raw) != nil {
			return invalid
		}
		kind, expected := c.types[key]
		if !expected {
			if knownOutputKey(key) {
				extra = append(extra, key)
			} else {
				hidden++
			}
			continue
		}
		v := result.Elem().FieldByName(key)
		wrongType := formatIssue("Неверный тип поля "+key+" (ожидается "+kind+")", "Use "+kind+" for "+key+".")
		if bytes.Equal(raw, []byte("null")) || json.Unmarshal(raw, v.Addr().Interface()) != nil {
			return wrongType
		}
		if v.Kind() == reflect.Slice {
			// encoding/json silently turns null elements into zero values.
			var items []json.RawMessage
			if json.Unmarshal(raw, &items) != nil {
				return wrongType
			}
			for _, item := range items {
				if bytes.Equal(item, []byte("null")) {
					return wrongType
				}
			}
		}
		if v.Kind() == reflect.String && v.String() != "" {
			var layout string
			switch key {
			case "Date", "DateFrom", "DateTo", "TargetDate":
				layout = time.DateOnly
			case "After", "Time":
				layout = "15:04"
			case "Month":
				layout = "2006-01"
			}
			if layout != "" {
				if _, err := time.Parse(layout, v.String()); err != nil || len(v.String()) != len(layout) {
					return formatIssue("Неверный формат даты или времени в поле "+key, "Follow the required format for "+key+".")
				}
			}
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
		return &pilotFormatIssue{reason: "Лишние поля в ответе", extra: extra, correction: "Remove all additional fields. Only the required keys are allowed."}
	}
	var missing []string
	for _, key := range c.fields {
		if !seen[key] {
			missing = append(missing, key)
		}
	}
	if len(missing) > 0 {
		list := strings.Join(missing, ", ")
		return formatIssue("Не хватает обязательных полей: "+list, "Include all required fields, including "+list+".")
	}
	reflect.ValueOf(dest).Elem().Set(result.Elem())
	return nil
}
