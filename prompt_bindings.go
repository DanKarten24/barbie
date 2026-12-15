package main

import (
	"fmt"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

type promptBinding struct {
	Stages []string `yaml:"stages"`
	Order  int      `yaml:"order"`
	Rules  []string `yaml:"rules"`
}

func compilePromptBindings(bundle *specBundle) error {
	type source struct {
		path    string
		id      string
		binding promptBinding
	}
	var sources []source
	for path, content := range bundle.Sources {
		if !strings.Contains(content, "bot_prompt_bind") {
			continue
		}
		var document map[string]yaml.Node
		if err := yaml.Unmarshal([]byte(content), &document); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		for key := range document {
			if strings.HasPrefix(key, "bot_prompt_bind") && key != "bot_prompt_bindings" {
				return fmt.Errorf("%s: unknown field %s", path, key)
			}
		}
		node, exists := document["bot_prompt_bindings"]
		if !exists {
			continue
		}
		id := document["id"].Value
		if node.Kind != yaml.MappingNode || id == "" {
			return fmt.Errorf("%s: expected bot_prompt_bindings mapping and document id", path)
		}
		for i := 0; i < len(node.Content); i += 2 {
			switch node.Content[i].Value {
			case "order", "stages", "rules":
			default:
				return fmt.Errorf("%s: unknown bot_prompt_bindings.%s", path, node.Content[i].Value)
			}
		}
		var binding promptBinding
		if err := node.Decode(&binding); err != nil || binding.Order <= 0 || len(binding.Stages) == 0 || len(binding.Rules) == 0 {
			return fmt.Errorf("%s: invalid bot_prompt_bindings, expected positive order, stages and rules", path)
		}
		for i, stage := range binding.Stages {
			switch stage {
			case "ux", botBranchInstruction, botTimingInstruction, botServiceInstruction, botRouterInstruction, botAppointmentInstruction, botPromoInstruction, botBranchInformationInstruction, botServiceInformationInstruction, botComplaintInstruction, "prepare_cancel", "prepare_reschedule", "clarify", "quality_check":
			default:
				return fmt.Errorf("%s: unsupported bot_prompt_bindings stage %q", path, stage)
			}
			if slices.Contains(binding.Stages[:i], stage) {
				return fmt.Errorf("%s: duplicate bot_prompt_bindings stage %q", path, stage)
			}
		}
		for _, rule := range binding.Rules {
			if strings.TrimSpace(rule) == "" {
				return fmt.Errorf("%s: empty bot_prompt_bindings rule", path)
			}
		}
		sources = append(sources, source{path, id, binding})
	}
	slices.SortFunc(sources, func(a, b source) int {
		if a.binding.Order != b.binding.Order {
			return a.binding.Order - b.binding.Order
		}
		return strings.Compare(a.path, b.path)
	})
	bundle.normalizationRules = make(map[string][]string)
	bundle.normalizationSpecs = make(map[string][]string)
	for _, src := range sources {
		for _, stage := range src.binding.Stages {
			switch stage {
			case botBranchInstruction, botTimingInstruction, botServiceInstruction:
				bundle.normalizationSpecs[stage] = append(bundle.normalizationSpecs[stage], src.id)
				for _, rule := range src.binding.Rules {
					if !slices.Contains(bundle.normalizationRules[stage], rule) {
						bundle.normalizationRules[stage] = append(bundle.normalizationRules[stage], rule)
					}
				}
			case "ux":
				for _, rule := range src.binding.Rules {
					if !slices.Contains(bundle.uxRules, rule) {
						bundle.uxRules = append(bundle.uxRules, rule)
					}
				}
			default:
				bundle.prompts[stage] += "\n" + strings.Join(src.binding.Rules, "\n")
			}
		}
	}
	for _, stage := range []string{botBranchInstruction, botTimingInstruction, botServiceInstruction} {
		if len(bundle.normalizationRules[stage]) == 0 {
			return fmt.Errorf("missing bot_prompt_bindings for %s", stage)
		}
	}
	return nil
}
