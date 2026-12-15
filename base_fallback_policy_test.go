package main

import (
	"strings"
	"testing"
)

func TestBaseServiceFallbackPolicy(t *testing.T) {
	src := activeSpecBundle.Sources[transitionSpecPath]
	const rule = "- {id: compare_variants, all: [multiple_variants, ranking_enabled], action: rank_variants}"
	facts := map[string]bool{"multiple_variants": true, "ranking_enabled": true}
	for _, tc := range []struct{ source, want string }{
		{src, "rank_variants"},
		{strings.Replace(src, rule, "", 1), "ask_service"},
		{strings.Replace(src, rule, strings.Replace(rule, ", ranking_enabled", "", 1), 1), ""},
	} {
		rules, err := loadBookingDecisions(tc.source)
		if tc.want == "" {
			if err == nil {
				t.Fatal("unguarded popularity lookup")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := selectBookingDecision(rules["base_service_fallback"], facts).Action; got != tc.want {
			t.Fatal(got)
		}
	}
}

func TestBaseFallbackCatalogScope(t *testing.T) {
	rule := baseServiceRule{CatalogName: "Уход", ByLevel: map[string]string{"top": "Уход — Топ", "expert": "Уход — Эксперт"}}
	in := botModelInput{Services: []BookingService{{ID: 6, Name: "Уход — Топ"}, {ID: 8, Name: "Уход — Эксперт"}, {ID: 7, Name: "Уход — Топ + массаж"}}}
	if ids := rule.fallbackIDs(in); len(ids) != 2 || ids[0] != 6 || ids[1] != 8 {
		t.Fatal(ids)
	}
	in.Services = append(in.Services, BookingService{ID: 5, Name: "Уход — Топ"})
	if ids := rule.fallbackIDs(in); len(ids) != 0 {
		t.Fatal("duplicate variant", ids)
	}
}
