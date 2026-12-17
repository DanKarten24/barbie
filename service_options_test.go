package main

import (
	"maps"
	"strings"
	"testing"
)

func TestServiceOptions(t *testing.T) {
	low, high := 1200.0, 1700.0
	in := botModelInput{Services: []BookingService{
		{ID: 1, Name: "Маникюр без покрытия", PriceMin: &low, PriceMax: &low},
		{ID: 2, Name: "Маникюр + укрепление гелем — Топ-мастер", PriceMin: &low, PriceMax: &high},
		{ID: 3, Name: "Педикюр"},
	}}
	reply := serviceOptions(in, []int64{2, 1, 2, 40}, "Какой вариант?")
	for _, part := range []string{"Маникюр без покрытия · мастер — 1200 ₽", "укрепление гелем · топ-мастер — 1200–1700 ₽", "Какой вариант?"} {
		if !strings.Contains(reply, part) {
			t.Fatal(reply)
		}
	}
	if strings.Contains(reply, "Педикюр") || strings.Count(reply, "укрепление") != 1 {
		t.Fatal(reply)
	}
	if got := serviceOptions(in, nil, "Уточните услугу"); got != "Уточните услугу" {
		t.Fatal(got)
	}
	if got := serviceOptions(in, []int64{3}, ""); !strings.Contains(got, botPrompt("unknown_price")) || !strings.Contains(got, botPrompt("service_options_single")) {
		t.Fatal(got)
	}
	in.State.MasterLevel = "top"
	if got := serviceOptions(in, []int64{1, 2}, ""); strings.Contains(got, "без покрытия") || !strings.Contains(got, "укрепление") {
		t.Fatal(got)
	}
}

func TestServiceOptionsPrompts(t *testing.T) {
	src := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, src, routerSpecPath, "{price} / {service}", "bot_prompts", "service_options_line")
	p, err := loadBotPrompts(src)
	if err != nil {
		t.Fatal(err)
	}
	old := activeSpecBundle.prompts
	defer func() { activeSpecBundle.prompts = old }()
	activeSpecBundle.prompts = p
	in := botModelInput{Services: []BookingService{{ID: 1, Name: "Уход"}}}
	if !strings.Contains(serviceOptions(in, []int64{1}, ""), " / Уход") {
		t.Fatal("ignored service_options_line")
	}
	for _, key := range []string{"service_options_list", "service_options_line", "service_options_level", "service_options_question", "service_options_single", "service_options_more"} {
		bad := maps.Clone(src)
		setSpecTestValue(t, bad, routerSpecPath, "", "bot_prompts", key)
		if _, err := loadBotPrompts(bad); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatal(key, err)
		}
	}
}
