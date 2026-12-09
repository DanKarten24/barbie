package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestAlertRetries(t *testing.T) {
	for _, code := range []int{429, 503, 401} {
		t.Run(http.StatusText(code), func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					w.WriteHeader(code)
					return
				}
				io.WriteString(w, `{"choices":[{"message":{"content":"{}"}}]}`)
			}))
			defer server.Close()
			turn := &pilotTurn{}
			ctx := context.WithValue(context.Background(), pilotTraceContextKey{}, &pilotTrace{turn: turn})
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			m := polzaModel{client: server.Client(), endpoint: server.URL}
			_, err := m.complete(ctx, "Router", "test", "", nil, &struct{}{})
			if code == 401 {
				if err == nil || calls.Load() != 1 {
					t.Fatal("retried permanent error")
				}
				return
			}
			if err != nil || len(turn.Events) != 2 || turn.Events[0].HTTPStatus != code || turn.Events[1].Attempt != 2 || turn.Events[1].Result != "ok" {
				t.Fatalf("%v %+v", err, turn.Events)
			}
		})
	}
}
func TestAlertTimeoutRecovery(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			time.Sleep(400 * time.Millisecond)
			return
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"{}"}}]}`)
	}))
	defer server.Close()
	client := server.Client()
	client.Timeout = 150 * time.Millisecond
	turn := &pilotTurn{}
	ctx := context.WithValue(context.Background(), pilotTraceContextKey{}, &pilotTrace{turn: turn})
	m := polzaModel{client: client, endpoint: server.URL}
	_, err := m.complete(ctx, "Router", "test", "", nil, &struct{}{})
	if err != nil || len(turn.Events) != 2 || turn.Events[0].Result != "context deadline exceeded" || turn.Events[1].Result != "ok" {
		t.Fatalf("%v %+v", err, turn.Events)
	}
}

func TestAlertHTTPSource(t *testing.T) {
	out := &statusWriter{ResponseWriter: httptest.NewRecorder()}
	panelError(out, "Ошибка проверки", 502)
	if out.status != 502 || out.message != "Ошибка проверки" || out.location == "" {
		t.Fatal("missing HTTP diagnostics")
	}
}
func TestAlertsPage(t *testing.T) {
	out := httptest.NewRecorder()
	if err := panelTemplates.ExecuteTemplate(out, "panel.html", panelPage{Admin: true, Alerts: true, Rows: []alertRow{{Component: "Router", Detail: "timeout"}}}); err != nil {
		t.Fatal(err)
	}
}

type interruptAdvisor struct {
	scriptedPilotModel
	stop context.CancelFunc
}

func (m interruptAdvisor) Clarify(ctx context.Context, _ pilotDecision, _ string) (bool, pilotUsage, error) {
	m.stop()
	return false, pilotUsage{}, ctx.Err()
}
func TestInterruptedAdvisorStopsTurn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	model := interruptAdvisor{scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_create"}}, cancel}
	turn := pilotRun(ctx, pilotFixture{}, model, pilotState{}, "Запись", pilotID(), time.Now(), false)
	if ctx.Err() != context.Canceled || turn.State.Handoff != nil || turn.DraftFailed || turn.State.Version != 0 {
		t.Fatalf("unexpected interrupted turn %+v", turn)
	}
	for _, e := range turn.Events {
		if e.Component == "service-catalog-read" || e.Component == "conversation-ux" || e.Component == "handoff" || e.Component == "orchestrator-model" {
			t.Fatalf("cascade: %+v", e)
		}
	}
}
