package main

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

type categoryCatalog struct{ baseRankCatalog }

func (c *categoryCatalog) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	slots, err := c.baseRankCatalog.SearchAvailableSlots(ctx, q)
	for i := range slots {
		slots[i].StartAt = slots[i].StartAt.Add(5 * time.Hour)
		slots[i].EndAt = slots[i].EndAt.Add(5 * time.Hour)
	}
	return slots, err
}

func TestCategoryBooking(t *testing.T) {
	const combo = "Коррекция бровей пинцетом/воском + окрашивание хной/краской"
	const shape = "Коррекция формы: пинцет, воск"
	menu := []BookingService{
		{ID: 11, Name: shape}, {ID: 13, Name: combo},
		{ID: 14, Name: "Ламинирование бровей"}, {ID: 15, Name: "Окрашивание ресниц"},
		{ID: 16, Name: combo + " в качестве доп к любой другой услуге"},
		{ID: 17, Name: "День бровей каждую среду - Коррекция + окрашивание за 1190 руб"},
	}
	for i := range menu {
		menu[i].Category = "Оформление бровей"
	}
	for _, tc := range []struct {
		text string
		want int64
		leader int
	}{
		{"оформление бровей", 13, 132},
		{"на брови", 13, 132},
		{"сделать брови", 13, 132},
		{"оформление бровей без окрашивания", 11, 132},
		{"коррекция бровей", 11, 132},
		{"оформление бровей", 13, 10},
		{"оформление бровей", 0, 0},
	} {
		c := &categoryCatalog{}
		c.menu = menu
		c.counts = map[int64]int{11: 9, 13: tc.leader, 14: 300, 15: 400, 16: 500, 17: 600}
		if tc.leader == 0 {
			c.counts[11] = 0
		} else if tc.leader == 132 {
			c.counts[11] = 59
		}
		d := botDecision{RequestedService: tc.text, BranchIDs: []int64{2}, Date: "2026-12-14", After: "18:00"}
		m := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
		now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
		turn := botRun(context.Background(), sandboxCatalog{c}, m, botState{}, "На завтра после 18:00 "+tc.text, botID(), now, false)
		if tc.want == 11 {
			if c.lookups != 0 {
				t.Fatal("explicit choice was ranked", tc.text)
			}
		} else if c.lookups != 1 || c.branch != 2 || !slices.Equal(c.ranked, []int64{11, 13}) {
			t.Fatal(tc.text, c.ranked, turn.Reply)
		}
		if tc.want == 0 {
			if turn.State.Step != "service" || len(c.searches) != 0 {
				t.Fatal("weak ranking", turn.Reply)
			}
			continue
		}
		if len(turn.State.Options) == 0 || turn.State.Options[0].ServiceID != tc.want ||
			turn.State.After != d.After || turn.State.Date != d.Date || (tc.want == 13 && !strings.Contains(turn.Reply, "коррекцию бровей с окрашиванием")) {
			t.Fatal(tc.text, turn.State.Step, turn.Reply, c.searches)
		}
	}
}

func TestCategorySpec(t *testing.T) {
	src := activeSpecBundle.Sources[servicePolicyPath]
	const title = "Коррекция формы: пинцет, воск"
	for _, bad := range []string{"", "Коррекция бровей с прореживанием", "Акция на услугу"} {
		var p baseServicePolicy
		err := p.compile(strings.Replace(src, "- \""+title+"\"", "- \""+bad+"\"", 1), activeSpecBundle.bookingContext.Levels)
		if err == nil || !strings.Contains(err.Error(), "ranked_names") {
			t.Fatal("invalid group accepted", bad, err)
		}
	}
	var p baseServicePolicy
	changed := strings.NewReplacer("оформление бровей", "уход для рук", "Оформление бровей", "Уход для рук",
		title, "Уход базовый", "Коррекция бровей с прореживанием", "Уход комплексный",
		"каждую среду", "только по купону").Replace(src)
	if err := p.compile(changed, activeSpecBundle.bookingContext.Levels); err != nil {
		t.Fatal(err)
	}
	in := botModelInput{State: botState{Intent: "intent_booking_create", RequestedService: "уход для рук"},
		Services: []BookingService{{ID: 7, Name: "Уход базовый"}, {ID: 8, Name: "Уход комплексный"}, {ID: 9, Name: "Массаж"}}}
	rule, _, ok := p.resolve(in)
	if !ok || !rule.offered(in.Services, in.State.RequestedService) || !slices.Equal(rule.fallbackIDs(in), []int64{7, 8}) ||
		!p.Popularity.excluded("Уход только по купону") {
		t.Fatal("changed group ignored")
	}
	in.State.Intent = "intent_consultation"
	if _, _, matched := p.resolve(in); matched {
		t.Fatal("booking default in consultation")
	}
}

func TestRankingAcrossServiceFamilies(t *testing.T) {
	const brushing = "Укладка - мытье головы, уходовая процедура, брашинг объём, выпрямление"
	for _, tc := range []struct {
		query, first, second, unrelated string
		counts [3]int
		want int64
	}{
		{"макияж", "Макияж дневной", "Макияж вечерний", "Обучение макияжу", [3]int{14, 11, 90}, 11},
		{"на макияж", "Макияж дневной", "Макияж вечерний", "Макияж свадебный", [3]int{4, 2, 60}, 11},
		{"укладка", brushing, "Экспресс-локоны", "Все виды причесок - Каре", [3]int{32, 17, 100}, 11},
		{"на укладку", brushing, "Локоны", "Все виды причесок - До лопаток", [3]int{9, 2, 99}, 11},
		{"сделать укладку", brushing, "Локоны", "Все виды причесок - Каре", [3]int{0, 0, 99}, 0},
		{"маникюр", "Маникюр без покрытия", "Маникюр + укрепление гелем", "Маникюр + камуфлирующая база", [3]int{119, 203, 211}, 11},
		{"педикюр", "SMART-педикюр всей стопы без покрытия", "SMART-педикюр всей стопы без покрытия — Топ-мастер", "Снятие покрытия", [3]int{43, 64, 87}, 11},
		{"ламинирование ресниц", "Ламинирование ресниц", "Ботокс ресниц", "Ламинирование бровей", [3]int{11, 25, 30}, 11},
		{"мужская стрижка", "Мужская стрижка — Топ-мастер", "Мужская стрижка — Мастер-эксперт", "Женская стрижка", [3]int{21, 44, 217}, 13},
	} {
		t.Run(tc.query, func(t *testing.T) {
			c := &categoryCatalog{}
			c.menu = []BookingService{{ID: 11, Name: tc.first}, {ID: 13, Name: tc.second}, {ID: 14, Name: tc.unrelated}}
			c.counts = map[int64]int{11: tc.counts[0], 13: tc.counts[1], 14: tc.counts[2]}
			d := botDecision{RequestedService: tc.query, BranchIDs: []int64{2}, Date: "2026-12-14", After: "18:00"}
			m := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
			turn := botRun(context.Background(), sandboxCatalog{c}, m, botState{}, tc.query, botID(), time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC), false)
			if slices.Contains(c.ranked, 14) {
				t.Fatal("unrelated candidate", c.ranked)
			}
			if tc.want == 0 {
				if len(c.searches) != 0 || turn.State.Step != "service" || c.lookups != 1 {
					t.Fatal(turn.State.Step, turn.Reply, c.ranked)
				}
			} else if len(turn.State.Options) == 0 || turn.State.Options[0].ServiceID != tc.want {
				t.Fatal(turn.State.Step, turn.Reply, c.ranked)
			}
		})
	}
	for _, query := range []string{"вечерний макияж", "макияж свадебный", "окрашивание бровей", "только локоны", "снятие", "окрашивание волос", "детская стрижка"} {
		state := botState{Intent: "intent_booking_create", RequestedService: query}
		if _, _, matched := activeSpecBundle.baseServices.resolve(botModelInput{State: state}); matched {
			t.Fatal("unsafe category default", query)
		}
	}
}
