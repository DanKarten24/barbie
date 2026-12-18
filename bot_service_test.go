package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type sakkoCatalog struct{ botFixture }

func (sakkoCatalog) GetBranches(context.Context) ([]BookingBranch, error) {
	return []BookingBranch{{ID: 1, Name: "Сакко, 16", TimeZone: "Europe/Moscow"}, {ID: 2, Name: "Гоголя, 33", TimeZone: "Europe/Moscow"}}, nil
}

func (sakkoCatalog) GetServices(context.Context, int64) ([]BookingService, error) {
	return []BookingService{{ID: 10693225, Name: "Женская стрижка -20% Welcome-услуга"}, {ID: 8009805, Name: "Детская стрижка до 7 лет"}, {ID: 8009811, Name: "Женская стрижка — Топ-мастер"}, {ID: 8009810, Name: "Женская стрижка"}, {ID: 20790771, Name: "Стрижка женская за 990 руб"}}, nil
}

func (sakkoCatalog) GetMasters(context.Context, int64, int64) ([]BookingMaster, error) {
	return []BookingMaster{{ID: 1, Name: "Анна", Specialization: "Мастер", ServiceIDs: []int64{8009810}}}, nil
}

func (sakkoCatalog) SearchAvailableSlots(_ context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	var slots []BookingSlot
	for _, hour := range []int{14, 15} {
		start := time.Date(2026, 12, 14, hour, 0, 0, 0, time.FixedZone("MSK", 3*3600))
		slots = append(slots, BookingSlot{q.BranchID, q.ServiceID, 1, start, start.Add(time.Hour)})
	}
	return slots, nil
}

type lashCatalog struct{ sakkoCatalog }

func (lashCatalog) GetServices(context.Context, int64) ([]BookingService, error) {
	return []BookingService{{ID: 11, Name: "Наращивание уголков - Объемное"}, {ID: 12, Name: "Классическое наращивание уголков"}, {ID: 13, Name: "Классическое наращивание ресниц 1D"}}, nil
}

func (lashCatalog) GetMasters(_ context.Context, _, service int64) ([]BookingMaster, error) {
	return []BookingMaster{{ID: 1, Name: "Анна", ServiceIDs: []int64{service}}}, nil
}

func TestLashCornerBranchReply(t *testing.T) {
	now := time.Date(2026, 12, 14, 8, 44, 0, 0, time.UTC)
	for raw, id := range map[string]int64{"наращивание ресниц, уголков": 12, "наращивание уголков ресниц": 12, "объёмное наращивание уголков": 11} {
		facts := conversationFacts{"Service": {Value: raw, Source: "4", SentAt: now}}
		normalizeServiceFact(facts)
		if id == 12 && (facts["Service"].Value != "наращивание уголков ресниц" || facts["Service"].Source != "4") {
			t.Fatal(facts)
		}
		ctx := context.WithValue(context.Background(), memoryFactsKey{}, facts)
		m := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, botDecision{BranchIDs: []int64{2}, ResumeBooking: true}}
		turn := botRun(ctx, lashCatalog{}, m, botState{}, "Гоголя 33", botID(), now, true)
		if len(turn.State.Options) != 1 || turn.State.Selected == nil || !strings.Contains(turn.Reply, "Анна") {
			t.Fatalf("%s: %q, step %s, options %v", raw, turn.Reply, turn.State.Step, turn.State.Options)
		}
		for _, option := range turn.State.Options {
			if option.BranchID != 2 || option.ServiceID != id {
				t.Fatalf("wrong scope %v", option)
			}
		}
	}
	for _, raw := range []string{"маникюр, педикюр", "наращивание ресниц", "наращивание уголков и снятие"} {
		if got, nearest := activeSpecBundle.baseServices.normalize(raw); got != raw || nearest {
			t.Fatal(raw)
		}
	}
}

func TestBaseServiceCatalogPolicy(t *testing.T) {
	services, _ := (sakkoCatalog{}).GetServices(context.Background(), 1)
	for _, tc := range []struct {
		q, level string
		want     int64
		handled  bool
	}{
		{"стрижка", "", 0, true}, {"стрижку", "top", 0, true}, {"мужская стрижка", "", 0, true}, {" женскую  СТРИЖКУ ", "", 8009810, true}, {"женская стрижка", "top", 8009811, true},
		{"женская стрижка", "expert", 0, true}, {"стрижка чёлки", "", 0, false}, {"стрижка по акции", "", 0, false},
	} {
		in := botModelInput{State: botState{RequestedService: tc.q}, Services: services}
		in.State.MasterLevel = tc.level
		_, got, handled := activeSpecBundle.baseServices.resolve(in)
		if got != tc.want || handled != tc.handled {
			t.Fatalf("%s/%s got %d,%t", tc.q, tc.level, got, handled)
		}
	}
	in := botModelInput{State: botState{RequestedService: "стрижка"}, Services: append(services, BookingService{ID: 99, Name: "Стрижка"})}
	if _, id, _ := activeSpecBundle.baseServices.resolve(in); id != 0 {
		t.Fatal("missing gender hint should prompt for a choice")
	}
	in.State.RequestedService = "женская стрижка"
	in.Services = append(in.Services, BookingService{ID: 100, Name: "ЖЕНСКАЯ СТРИЖКА"})
	if _, id, ok := activeSpecBundle.baseServices.resolve(in); !ok || id != 0 {
		t.Fatal("duplicate catalog names must be clarified")
	}
}

type namedHaircutCatalog struct {
	sakkoCatalog
	ids []int64
	err error
}

func (c namedHaircutCatalog) GetMasters(context.Context, int64, int64) ([]BookingMaster, error) {
	return []BookingMaster{{ID: 1, Name: "Ольга Ф.", ServiceIDs: c.ids}}, c.err
}

type namedHaircutModel struct{ scriptedBotModel }

func (m namedHaircutModel) Extract(_ context.Context, instruction string, in botModelInput) (botDecision, botUsage, error) {
	if instruction == botBranchInstruction {
		return botDecision{BranchIDs: []int64{1}, RequestedService: "стрижка", RequestedMaster: "Ольга Ф."}, botUsage{}, nil
	}
	return botDecision{MasterID: 1, Nearest: true}, botUsage{}, nil
}

func TestNamedHaircutOffer(t *testing.T) {
	model := namedHaircutModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}}
	now := time.Date(2026, 12, 14, 8, 44, 0, 0, time.UTC)
	run := func(c namedHaircutCatalog) botTurn {
		return botRun(context.Background(), c, model, botState{}, "Здравствуйте! Могу записаться на стрижку к Ольге Ф.?", botID(), now, true)
	}
	turn := run(namedHaircutCatalog{ids: []int64{8009811}})
	if len(turn.State.Options) == 0 || turn.State.Options[0].ServiceID != 8009811 || turn.State.Options[0].MasterID != 1 {
		t.Fatalf("expected named haircut offer: %+v %s", turn.State, turn.Reply)
	}
	failed := run(namedHaircutCatalog{err: context.DeadlineExceeded})
	if !slices.ContainsFunc(failed.Events, func(e botEvent) bool { return e.Reason == "masters_unavailable" && e.Result == "error" }) {
		t.Fatal("missing directory error event")
	}
}

type correctionCatalog struct{ namedHaircutCatalog }

func (c correctionCatalog) GetServices(ctx context.Context, branch int64) ([]BookingService, error) {
	services, err := c.sakkoCatalog.GetServices(ctx, branch)
	return append(services, BookingService{ID: 42, Name: "Мужская стрижка — Топ-мастер"}), err
}

func TestHaircutCorrectionRechecksSelection(t *testing.T) {
	model := namedHaircutModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}}
	catalog := correctionCatalog{namedHaircutCatalog{ids: []int64{8009811, 42}}}
	now := time.Date(2026, 12, 14, 8, 44, 0, 0, time.UTC)
	ctx := context.Background()
	branches, _ := catalog.GetBranches(ctx)
	slots, _ := catalog.SearchAvailableSlots(ctx, BookingSlotQuery{BranchID: 1, ServiceID: 8009811})
	previous := botState{Step: "confirmation", Intent: "intent_booking_create", Date: "2026-12-14",
		Branch: branches[0], Service: BookingService{ID: 8009811, Name: "Женская стрижка — Топ-мастер"},
		Selected: &slots[0], OfferID: "previous", OfferAt: now, RequestedService: "стрижка"}
	turn := botRun(ctx, catalog, model, previous, "Нет, мужская!", botID(), now, true)
	if turn.State.Selected == nil || turn.State.Selected.ServiceID != 42 || turn.State.OfferID == previous.OfferID ||
		turn.State.ConfirmedOfferID != "" || !strings.Contains(turn.Reply, "Мужская стрижка — Топ-мастер · Сакко, 16 · 14 декабря в 14:00 · Ольга Ф.") {
		t.Fatalf("wrong correction: %+v %s", turn.State, turn.Reply)
	}
}

func TestHaircutDefaults(t *testing.T) {
	p := activeSpecBundle.baseServices
	services := []BookingService{{ID: 1, Name: "Женская стрижка"}, {ID: 2, Name: "Мужская стрижка"}}
	for _, tc := range []struct {
		hint, query string
		want        int64
	}{
		{"", "стрижка", 1}, {"женский", "стрижка", 1}, {"мужской", "стрижку", 2},
		{"женский", haircutCorrection("Нет, мужская!"), 2}, {"мужской", "женская стрижка", 1},
	} {
		ctx := context.WithValue(context.Background(), memoryFactsKey{}, conversationFacts{"GenderHint": {Value: tc.hint}})
		in, err := p.forMaster(ctx, sakkoCatalog{}, botModelInput{State: botState{RequestedService: tc.query}, Services: services})
		if _, id, _ := p.resolve(in); err != nil || id != tc.want {
			t.Fatalf("%+v: %d %v", tc, id, err)
		}
	}
}

func TestNamedHaircut(t *testing.T) {
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, conversationFacts{"GenderHint": {Value: "женский"}})
	p := activeSpecBundle.baseServices
	services, _ := (sakkoCatalog{}).GetServices(ctx, 1)
	services = append(services, BookingService{ID: 88, Name: "Женская стрижка — Мастер-эксперт"})
	in := botModelInput{State: botState{Branch: BookingBranch{ID: 1}, RequestedService: "стрижку"}, Services: services}
	in.State.RequestedMaster = "Ольга Ф."
	for _, tc := range []struct {
		ids  []int64
		want int64
	}{
		{[]int64{8009811, 10693225}, 8009811},
		{[]int64{88}, 88},
		{[]int64{8009811, 88}, 0},
		{[]int64{10693225, 8009805}, 0},
	} {
		filtered, err := p.forMaster(ctx, namedHaircutCatalog{ids: tc.ids}, in)
		if _, got, _ := p.resolve(filtered); err != nil || got != tc.want {
			t.Fatalf("bindings %v: got %d, %v", tc.ids, got, err)
		}
	}
	if _, err := p.forMaster(ctx, namedHaircutCatalog{err: context.DeadlineExceeded}, in); err == nil {
		t.Fatal("directory error suppressed")
	}
}

func TestBaseServiceSpecValidation(t *testing.T) {
	src := activeSpecBundle.Sources[servicePolicyPath]
	for _, change := range [][2]string{{"мужской: мужская стрижка", "мужской: стрижка"}, {"id: haircut", "id: womens_haircut"}, {"стрижка, стрижку", "стрижка, СТРИЖКА"}, {"catalog_name: Стрижка", "catalog_name: ''"}, {"by_level:", "bad_field:"}, {"standard: Стрижка", "unknown_level: Стрижка"}, {"question: Подскажите", "question: 17:00 Подскажите"}} {
		var p baseServicePolicy
		if err := p.compile(strings.Replace(src, change[0], change[1], 1), activeSpecBundle.bookingContext.Levels); err == nil {
			t.Errorf("accepted %v", change)
		}
	}
}

func TestSakkoHaircutTrace(t *testing.T) {
	// Both messages must reach the extractor. With the policy disabled the same
	// conversation also exercises the fallback for two invalid replies.
	for _, policy := range []bool{true, false} {
		t.Run(map[bool]string{true: "exact_alias", false: "malformed_replies"}[policy], func(t *testing.T) {
			prev := activeSpecBundle
			if !policy {
				copy := *prev
				copy.baseServices = baseServicePolicy{}
				activeSpecBundle = &copy
				defer func() { activeSpecBundle = prev }()
			}
			var serviceCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Messages []struct{ Content string } }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 {
					t.Error("bad request")
					w.WriteHeader(400)
					return
				}
				instruction, payload := req.Messages[0].Content, req.Messages[1].Content
				var reply string
				switch {
				case strings.HasPrefix(instruction, botPrompt("router")):
					reply = `{"Intent":"intent_booking_create","Secondary":[],"NewBooking":false,"PriceOnly":false}`
				case strings.HasPrefix(instruction, botPrompt("branch")):
					if strings.Contains(payload, "женскую") {
						reply = fullContractReply(t, instruction, `{"RequestedService":"женская стрижка","ResumeBooking":true}`)
					} else {
						if !strings.Contains(payload, "после 14") || !strings.Contains(payload, "в сакко") {
							t.Error("lost message")
						}
						reply = fullContractReply(t, instruction, `{"BranchIDs":[1],"RequestedService":"стрижка","ResumeBooking":true,"DateFrom":"2026-12-14","DateTo":"2026-12-15","After":"14:00","AfterExclusive":true}`)
					}
				case strings.HasPrefix(instruction, botPrompt("service")):
					if strings.Contains(payload, `"DateFrom"`) || strings.Contains(payload, `"MasterID"`) || strings.Contains(instruction, "DateTo") || !strings.Contains(payload, `"RequestedService":"стрижка"`) {
						t.Error("service stage has irrelevant fields or missing wording")
					}
					if serviceCalls.Add(1) == 1 {
						reply = `Уточните тип стрижки. {"ServiceID":0} {"ServiceID":8009810}`
					} else {
						reply = `{"ServiceID":8009810,"BranchID":1,"MasterID":0,"Date":"","DateFrom":"2026-12-14","DateTo":"2026-12-15","Month":"","After":"14:00","Time":"","Nearest":false,"AfterExclusive":false}`
					}
				case strings.HasPrefix(instruction, botPrompt("master_only")):
					reply = fullContractReply(t, instruction, `{}`)
				default:
					t.Error("unexpected model stage")
					w.WriteHeader(400)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}, "finish_reason": "stop"}}})
			}))
			defer server.Close()
			model := polzaModel{config: botModelConfig{Router: "route", Extraction: "extract"}, token: "test-token", endpoint: server.URL, client: server.Client()}
			now := time.Date(2026, 12, 14, 8, 44, 0, 0, time.UTC)
			ctx := context.WithValue(context.Background(), dialogPreviewContextKey{}, []dialogPreviewLine{{"client", "Добрый день хочу записаться на стрижку сегодня или завтра после 14"}})
			turn := botRun(ctx, sakkoCatalog{}, model, botState{}, "в сакко", botID(), now, true)
			s := turn.State
			if policy {
				if serviceCalls.Load() != 0 || len(s.Options) != 1 || s.Options[0].ServiceID != 8009810 || s.Options[0].StartAt.Hour() != 15 {
					t.Fatalf("expected a standard haircut offer: %+v %s", s, turn.Reply)
				}
				return
			}
			if s.Handoff != nil || s.Step != "service" || !slices.Equal(s.BranchChoices, []int64{1}) || s.DateFrom != "2026-12-14" || s.DateTo != "2026-12-15" || s.After != "14:00" || !s.AfterExclusive || len(s.Options) > 0 || turn.Reply == "" {
				t.Fatalf("expected only a service question, got %+v %q", s, turn.Reply)
			}
			if serviceCalls.Load() != 2 || !slices.ContainsFunc(turn.Events, func(e botEvent) bool { return e.Reason == "service_output_invalid" && e.Result == "error" }) {
				t.Fatal("missing recovery or failure log")
			}
		})
	}
}
