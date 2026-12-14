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

type sakkoCatalog struct{ pilotFixture }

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

func TestBaseServiceCatalogPolicy(t *testing.T) {
	services, _ := (sakkoCatalog{}).GetServices(context.Background(), 1)
	for _, tc := range []struct {
		q, level string
		want     int64
		handled  bool
	}{
		{"стрижка", "", 0, true}, {" женскую  СТРИЖКУ ", "", 8009810, true}, {"женская стрижка", "top", 8009811, true},
		{"женская стрижка", "expert", 0, true}, {"стрижка чёлки", "", 0, false}, {"стрижка по акции", "", 0, false},
	} {
		in := pilotModelInput{State: pilotState{RequestedService: tc.q}, Services: services}
		in.State.MasterLevel = tc.level
		_, got, handled := activeSpecBundle.baseServices.resolve(in)
		if got != tc.want || handled != tc.handled {
			t.Fatalf("%s/%s got %d,%t", tc.q, tc.level, got, handled)
		}
	}
	in := pilotModelInput{State: pilotState{RequestedService: "стрижка"}, Services: append(services, BookingService{ID: 99, Name: "Стрижка"})}
	if _, id, _ := activeSpecBundle.baseServices.resolve(in); id != 99 {
		t.Fatal("unique base service not found")
	}
	in.Services = append(in.Services, BookingService{ID: 100, Name: "СТРИЖКА"})
	if _, id, ok := activeSpecBundle.baseServices.resolve(in); !ok || id != 0 {
		t.Fatal("duplicate catalog names must be clarified")
	}
}

func TestBaseServiceSpecValidation(t *testing.T) {
	src := activeSpecBundle.Sources[servicePolicyPath]
	for _, change := range [][2]string{{"id: haircut", "id: womens_haircut"}, {"стрижка, стрижку", "стрижка, СТРИЖКА"}, {"catalog_name: Стрижка", "catalog_name: ''"}, {"by_level:", "bad_field:"}, {"standard: Стрижка", "unknown_level: Стрижка"}, {"question: Подскажите", "question: 17:00 Подскажите"}} {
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
				case strings.HasPrefix(instruction, pilotPrompt("router")):
					reply = `{"Intent":"intent_booking_create","Secondary":[],"NewBooking":false,"PriceOnly":false}`
				case strings.HasPrefix(instruction, pilotPrompt("branch")):
					if strings.Contains(payload, "женскую") {
						reply = fullContractReply(t, instruction, `{"RequestedService":"женская стрижка","ResumeBooking":true}`)
					} else {
						if !strings.Contains(payload, "после 14") || !strings.Contains(payload, "в сакко") {
							t.Error("lost message")
						}
						reply = fullContractReply(t, instruction, `{"BranchIDs":[1],"RequestedService":"стрижка","ResumeBooking":true,"DateFrom":"2026-12-14","DateTo":"2026-12-15","After":"14:00","AfterExclusive":true}`)
					}
				case strings.HasPrefix(instruction, pilotPrompt("service")):
					if strings.Contains(payload, `"DateFrom"`) || strings.Contains(payload, `"MasterID"`) || strings.Contains(instruction, "DateTo") || !strings.Contains(payload, `"RequestedService":"стрижка"`) {
						t.Error("service stage has irrelevant fields or missing wording")
					}
					if serviceCalls.Add(1) == 1 {
						reply = `Уточните тип стрижки. {"ServiceID":0} {"ServiceID":8009810}`
					} else {
						reply = `{"ServiceID":8009810,"BranchID":1,"MasterID":0,"Date":"","DateFrom":"2026-12-14","DateTo":"2026-12-15","Month":"","After":"14:00","Time":"","Nearest":false,"AfterExclusive":false}`
					}
				case strings.HasPrefix(instruction, pilotPrompt("master_only")):
					reply = fullContractReply(t, instruction, `{}`)
				default:
					t.Error("unexpected model stage")
					w.WriteHeader(400)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}, "finish_reason": "stop"}}})
			}))
			defer server.Close()
			model := polzaModel{config: pilotModelConfig{Router: "route", Extraction: "extract"}, token: "test-token", endpoint: server.URL, client: server.Client()}
			now := time.Date(2026, 12, 14, 8, 44, 0, 0, time.UTC)
			ctx := context.WithValue(context.Background(), dialogPreviewContextKey{}, []dialogPreviewLine{{"client", "Добрый день хочу записаться на стрижку сегодня или завтра после 14"}})
			turn := pilotRun(ctx, sakkoCatalog{}, model, pilotState{}, "в сакко", pilotID(), now, true)
			s := turn.State
			if s.Handoff != nil || s.Step != "service" || !slices.Equal(s.BranchChoices, []int64{1}) || s.DateFrom != "2026-12-14" || s.DateTo != "2026-12-15" || s.After != "14:00" || !s.AfterExclusive || len(s.Options) > 0 || turn.Reply == "" {
				t.Fatalf("expected only a service question, got %+v %q", s, turn.Reply)
			}
			if !policy {
				if serviceCalls.Load() != 2 || !slices.ContainsFunc(turn.Events, func(e pilotEvent) bool { return e.Reason == "service_output_invalid" && e.Result == "error" }) {
					t.Fatal("missing recovery or failure log")
				}
				return
			}
			if serviceCalls.Load() != 0 || !strings.Contains(turn.Reply, "стрижку") {
				t.Fatal("expected YAML clarification without guessing a service")
			}
			next := pilotRun(context.Background(), sakkoCatalog{}, model, s, "женскую", pilotID(), now.Add(time.Minute), true)
			if len(next.State.Options) != 1 || next.State.Options[0].ServiceID != 8009810 || next.State.Options[0].BranchID != 1 || next.State.Options[0].StartAt.Hour() != 15 {
				t.Fatalf("bad followup: %+v %s", next.State, next.Reply)
			}
		})
	}
}
