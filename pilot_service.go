package main

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

const servicePolicyPath = "specs/modules/shared/service-normalization.yaml"

type baseServiceRule struct {
	ID          string            `yaml:"id"`
	Phrases     []string          `yaml:"phrases"`
	CatalogName string            `yaml:"catalog_name"`
	ByLevel     map[string]string `yaml:"by_level"`
	Question    string            `yaml:"question"`
}

type baseServicePolicy struct {
	Rules  []baseServiceRule `yaml:"rules"`
	lookup map[string]int
}

func serviceKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func (p *baseServicePolicy) compile(source string, levels map[string]string) error {
	if err := validateSpecSection(source, servicePolicyPath, "runtime_contract.pilot_base_services", p); err != nil {
		return err
	}
	if p.Rules == nil {
		return fmt.Errorf("%s: pilot_base_services.rules must be a list", servicePolicyPath)
	}
	p.lookup = make(map[string]int)
	ids := map[string]bool{}
	for i, r := range p.Rules {
		if !decisionIDPattern.MatchString(r.ID) || ids[r.ID] || len(r.Phrases) == 0 || serviceKey(r.CatalogName) == "" || strings.TrimSpace(r.Question) == "" || utf8.RuneCountInString(r.Question) > 500 || pilotDraftClock.MatchString(r.Question) {
			return fmt.Errorf("%s: invalid pilot_base_services.rules[%d]", servicePolicyPath, i)
		}
		ids[r.ID] = true
		for level, name := range r.ByLevel {
			if levels[level] == "" || serviceKey(name) == "" {
				return fmt.Errorf("%s: invalid level mapping for %s", servicePolicyPath, r.ID)
			}
		}
		for _, phrase := range r.Phrases {
			key := serviceKey(phrase)
			if _, exists := p.lookup[key]; exists || key == "" {
				return fmt.Errorf("%s: empty or duplicate service phrase in %s", servicePolicyPath, r.ID)
			}
			p.lookup[key] = i
		}
	}
	return nil
}

func (r baseServiceRule) target(level string) string {
	if level == "" {
		return r.CatalogName
	}
	return r.ByLevel[level]
}

// Match only complete, explicit aliases. Never select by substring, price,
// catalog order or a provider ID from another branch.
func (p baseServicePolicy) resolve(in pilotModelInput) (baseServiceRule, int64, bool) {
	i, ok := p.lookup[serviceKey(in.State.RequestedService)]
	if !ok || in.State.Service.ID != 0 {
		return baseServiceRule{}, 0, false
	}
	rule := p.Rules[i]
	name := rule.target(in.State.MasterLevel)
	if name == "" {
		return rule, 0, true
	}
	var id int64
	for _, s := range in.Services {
		if serviceKey(s.Name) != serviceKey(name) {
			continue
		}
		if id != 0 || s.ID <= 0 {
			return rule, 0, true
		}
		id = s.ID
	}
	return rule, id, true
}

// The service matcher has no calendar or master selection responsibilities.
func pilotServicePayload(ctx context.Context, in pilotModelInput) any {
	history, _ := ctx.Value(dialogPreviewContextKey{}).([]dialogPreviewLine)
	services := make([]modelEntity, 0, len(in.Services))
	for _, s := range in.Services {
		services = append(services, modelEntity{ID: s.ID, Name: s.Name})
	}
	return struct {
		Message          string
		History          []dialogPreviewLine
		Intent           string
		BranchID         int64
		RequestedService string
		MasterLevel      string
		ServiceID        int64
		Services         []modelEntity
	}{modelText(in.Message), history, in.State.Intent, in.State.Branch.ID, modelText(in.State.RequestedService), in.State.MasterLevel, in.State.Service.ID, services}
}
