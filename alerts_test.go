package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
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

func (m interruptAdvisor) ClarificationEnabled() bool { return true }

func (m interruptAdvisor) Clarify(ctx context.Context, _ pilotDecision, _ string) (bool, pilotUsage, error) {
	m.stop()
	return false, pilotUsage{}, ctx.Err()
}
func TestInterruptedAdvisorStopsTurn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	model := interruptAdvisor{scriptedPilotModel{decision: pilotDecision{Intent: "intent_booking_create", BranchID: 1}}, cancel}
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

type attemptTransport func(*http.Request) (*http.Response, error)

func (f attemptTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestTenAttemptsAndMinuteCap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls := 0
		m := polzaModel{endpoint: "https://example.invalid", client: &http.Client{Transport: attemptTransport(func(*http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(""))}, nil
		})}}
		turn := &pilotTurn{}
		ctx := context.WithValue(context.Background(), pilotTraceContextKey{}, &pilotTrace{turn: turn})
		_, err := m.complete(ctx, "Router", "test", "", nil, &struct{}{})
		if err == nil || calls != 10 || time.Since(start) != 243*time.Second || len(turn.Events) != 10 {
			t.Fatalf("calls=%d delay=%s err=%v", calls, time.Since(start), err)
		}
		for i, e := range turn.Events {
			if e.Exhausted != (i == 9) {
				t.Fatal("incorrect escalation")
			}
		}
	})
}

func TestImportantLinkAndLogGroup(t *testing.T) {
	row := alertRow{ID: 42, Trace: "abc", Selected: true, Unread: true, Important: true}
	for _, tc := range []struct {
		page panelPage
		want []string
	}{
		{panelPage{Admin: true, Alerts: true, Rows: []alertRow{row}}, []string{"/logs?id=42#log-42", "data-alert=\"42\"", "alarm-dot"}},
		{panelPage{Admin: true, Logs: true, SingleLog: true, Groups: []logGroup{{Trace: "abc", Rows: []alertRow{row}}}}, []string{"log-selected", "id=\"log-42\"", "<code>abc</code>"}},
	} {
		w := httptest.NewRecorder()
		if err := panelTemplates.ExecuteTemplate(w, "panel.html", tc.page); err != nil {
			t.Fatal(err)
		}
		for _, want := range tc.want {
			if !strings.Contains(w.Body.String(), want) {
				t.Errorf("missing %s", want)
			}
		}
	}
}

func TestYClientsRetriesRespectRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls := 0
		client := &http.Client{Transport: attemptTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			raw, err := io.ReadAll(req.Body)
			if err != nil || string(raw) != "read-only search" {
				t.Fatalf("body on attempt %d: %s (%v)", calls, raw, err)
			}
			status := 429
			if calls == 10 {
				status = 200
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{"Retry-After": {"3"}}}, nil
		})}
		req, _ := http.NewRequest(http.MethodPost, "https://example.invalid", strings.NewReader("read-only search"))
		var statuses []int
		res, err := retryYClients(client, req, func(e pilotEvent) { statuses = append(statuses, e.HTTPStatus) })
		if err != nil || res.StatusCode != 200 || calls != 10 || len(statuses) != 10 || statuses[0] != 429 || time.Since(start) != 246*time.Second {
			t.Fatalf("calls=%d statuses=%v delay=%s err=%v", calls, statuses, time.Since(start), err)
		}
		res.Body.Close()
	})
}
