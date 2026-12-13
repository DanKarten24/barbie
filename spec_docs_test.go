package main

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const specDocsRoot = "chatbot-specs-main 12.11.2026/chatbot-specs-main"

var updateCapabilities = flag.Bool("update-capabilities", false, "regenerate CAPABILITIES.md from the Go registry")

func docNames(names []string) string {
	if len(names) == 0 {
		return "—"
	}
	return "`" + strings.Join(names, "`, `") + "`"
}

func TestCapabilitiesDocument(t *testing.T) {
	var out strings.Builder
	fmt.Fprintf(&out, "# Справочник решений Barbie\n\nТочек в реестре Go — %d. Файл формируется автоматически. [Как обновить справочник](VALIDATION.md#обновление-справочника).\n\n", len(decisionCapabilities))
	out.WriteString("Найдите точку по имени из [матрицы](specs/matrices/transitions.yaml) или события `orchestrator-route`. [Правила редактирования](RUNTIME_GUIDE.md) · [Примеры](EXAMPLES.md).\n\n")
	out.WriteString("Для условного действия включите в `all` все факты из второго столбца и хотя бы один из третьего, если он заполнен. Прочерк означает отсутствие дополнительного требования. Сам список `all` должен содержать минимум один доступный факт. Последний исход задаётся отдельно без `all`. Порядок строк таблицы алфавитный. Приоритет определяет порядок в YAML.\n\n")
	names := slices.Sorted(maps.Keys(decisionCapabilities))
	for _, name := range names {
		fmt.Fprintf(&out, "- [%s](#%s)\n", name, name)
	}
	for _, name := range names {
		c := decisionCapabilities[name]
		fmt.Fprintf(&out, "\n## %s\n\nДоступные факты — %s.\n\n", name, docNames(c.facts))
		out.WriteString("| Условное действие | Обязательны все | Нужен хотя бы один |\n|---|---|---|\n")
		for _, action := range slices.Sorted(maps.Keys(c.requiredByAction)) {
			fmt.Fprintf(&out, "| `%s` | %s | %s |\n", action, docNames(c.requiredByAction[action]), docNames(c.anyByAction[action]))
		}
		fmt.Fprintf(&out, "\nПоследний исход — `%s`.\n", c.fallback)
		if len(c.blockFallback) > 0 {
			out.WriteString("\nДля каждого набора ниже хотя бы одно правило до последнего должно срабатывать, даже когда истинны только перечисленные факты.\n\n")
			for _, group := range c.blockFallback {
				fmt.Fprintf(&out, "- %s\n", docNames(group))
			}
		}
		if len(c.preempt) > 0 {
			out.WriteString("\nОбязательный приоритет\n\n")
			for _, fact := range slices.Sorted(maps.Keys(c.preempt)) {
				fmt.Fprintf(&out, "- При `%s` первым должно сработать `%s`.\n", fact, c.preempt[fact])
			}
		}
	}
	path := filepath.Join(specDocsRoot, "CAPABILITIES.md")
	if *updateCapabilities {
		if err := os.WriteFile(path, []byte(out.String()), 0644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.ReplaceAll(string(data), "\r\n", "\n") != out.String() {
		t.Fatal("CAPABILITIES.md устарел. Выполните go test -run ^TestCapabilitiesDocument$ -count=1 -args -update-capabilities")
	}
}

// Compile each example independently against a copy of the active specs.
func TestSpecDocumentationExamples(t *testing.T) {
	blocks := regexp.MustCompile("(?s)```yaml\\r?\\n(.*?)\\r?\\n```")
	for _, name := range []string{"EXAMPLES.md", "PROMPT_GUIDE.md"} {
		data, err := os.ReadFile(filepath.Join(specDocsRoot, name))
		if err != nil {
			t.Fatal(err)
		}
		examples := blocks.FindAllSubmatch(data, -1)
		if len(examples) == 0 {
			t.Fatalf("%s: no examples", name)
		}
		for i, example := range examples {
			t.Run(fmt.Sprintf("%s/%d", name, i+1), func(t *testing.T) {
				sources := maps.Clone(activeSpecBundle.Sources)
				if name == "PROMPT_GUIDE.md" {
					sources["specs/modules/shared/example.yaml"] = "id: example\n" + string(example[1])
				} else {
					var fragment map[string]any
					if err := yaml.Unmarshal(example[1], &fragment); err != nil || len(fragment) != 1 {
						t.Fatalf("expected one checkpoint: %v", err)
					}
					for point := range fragment {
						if _, ok := decisionCapabilities[point]; !ok {
							t.Fatalf("unknown checkpoint %s", point)
						}
					}
					var matrix map[string]any
					if err := yaml.Unmarshal([]byte(sources[transitionSpecPath]), &matrix); err != nil {
						t.Fatal(err)
					}
					decisions := matrix["spec"].(map[string]any)["draft_only_booking_decisions"].(map[string]any)
					for point, node := range fragment {
						decisions[point] = node
					}
					changed, err := yaml.Marshal(matrix)
					if err != nil {
						t.Fatal(err)
					}
					sources[transitionSpecPath] = string(changed)
				}
				if _, err := compileSpecBundle(specBundle{Sources: sources}); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
