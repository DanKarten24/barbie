package main

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"database/sql/driver"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestYCCacheScope(t *testing.T) {
	b := yclientsBooking{store: credentialStore{catalog: &ycCache{}}}
	ctx := withSlotCache(context.Background())
	for op, ttl := range map[string]time.Duration{
		"eligible_branches": time.Hour, "services": 15 * time.Minute,
		"masters": 10 * time.Minute, "schedule": 3 * time.Minute,
	} {
		if c, d := b.cacheFor(ctx, op); c != b.store.catalog || d != ttl {
			t.Fatal(op, d)
		}
	}
	for _, op := range []string{"appointments", "client_search", "service_popularity", "unknown"} {
		if c, _ := b.cacheFor(ctx, op); c != nil {
			t.Fatal("unexpected cache", op)
		}
	}
	if c, _ := b.cacheFor(context.Background(), "slots"); c != nil {
		t.Fatal("slots outside turn")
	}
}

func TestYCCacheConcurrentExpiryAndInvalidation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &ycCache{}
		ctx := context.Background()
		k := ycCacheKey{tenant: 1}
		e, leader, err := c.acquire(ctx, k)
		if !leader || err != nil {
			t.Fatal(err)
		}
		done := make(chan bool, 1)
		go func() {
			got, first, err := c.acquire(ctx, k)
			done <- !first && err == nil && string(got.data) == "ok"
		}()
		synctest.Wait()
		c.finish(k, e, time.Minute, []byte("ok"), 0, nil)
		if !<-done {
			t.Fatal("concurrent read did not share result")
		}
		time.Sleep(time.Minute)
		next, first, _ := c.acquire(ctx, k)
		if !first {
			t.Fatal("expired")
		}
		c.invalidate(1)
		c.finish(k, next, time.Minute, []byte("old"), 0, nil)
		if len(c.entries) != 0 || c.bytes != 0 {
			t.Fatal("in-flight request restored invalidated data")
		}
	})
}

// Supply only encrypted test credentials and a branch. No live database or API.
type ycTestDB struct {
	driver.Connector
	driver.Conn
	key cipher.AEAD
}

func (d ycTestDB) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d ycTestDB) Close() error                                { return nil }
func (d ycTestDB) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "yclients_branches") {
		return &ycTestRows{[]driver.Value{int64(1), int64(2), "Europe/Moscow"}}, nil
	}
	aad := credentialContext(args[0].Value.(int64), credentialName(args[1].Value.(string)))
	return &ycTestRows{[]driver.Value{d.key.Seal(nil, nil, []byte("test"), aad)}}, nil
}

type ycTestRows struct{ values []driver.Value }

func (r *ycTestRows) Columns() []string { return make([]string, len(r.values)) }
func (r *ycTestRows) Close() error      { return nil }
func (r *ycTestRows) Next(dest []driver.Value) error {
	if r.values == nil {
		return io.EOF
	}
	copy(dest, r.values)
	r.values = nil
	return nil
}

func TestProfileCombinedServices(t *testing.T) {
	block, _ := aes.NewCipher(make([]byte, 32))
	key, _ := cipher.NewGCMWithRandomNonce(block)
	db := sql.OpenDB(ycTestDB{key: key})
	defer db.Close()
	available := true
	var times int
	client := &http.Client{Transport: attemptTransport(func(r *http.Request) (*http.Response, error) {
		data := "[]"
		switch r.URL.Path {
		case "/book_staff/2", "/book_times/2/3/2030-01-02":
			if strings.Join(r.URL.Query()["service_ids[]"], ",") != "4,5" {
				t.Fatal("omitted additional service")
			}
			if r.URL.Path == "/book_staff/2" {
				data = `[{"id":3},{"id":6}]`
			} else {
				times++
				data = `[{"datetime":"2030-01-02T12:00:00+03:00","seance_length":5400}]`
			}
		case "/book_services/2":
			data = `{"services":[{"id":4,"price_min":10}]}`
			if available && r.URL.Query().Get("staff_id") == "3" {
				data = `{"services":[{"id":4,"price_min":10},{"id":5,"price_min":20}]}`
			}
		default:
			t.Fatal("ineligible master or unexpected endpoint", r.URL.Path)
		}
		body := `{"success":true,"data":` + data + "}"
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	b := yclientsBooking{credentialStore{db: db, key: key, catalog: &ycCache{}}, 1, client, "https://example.invalid"}
	ctx := withSlotCache(context.WithValue(context.Background(), bookingInstantKey{}, time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)))
	ctx = withProfileServices(ctx, 1, 4, []int64{4,5})
	staff, err := b.GetMasters(ctx, 1, 4)
	if err != nil || len(staff) != 1 || staff[0].ID != 3 || staff[0].serviceQuote != nil {
		t.Fatal("combined staff eligibility or quote error", err)
	}
	q := BookingSlotQuery{BranchID: 1, ServiceID: 4, Date: "2030-01-02"}
	slots, err := b.SearchAvailableSlots(ctx, q)
	if err != nil || len(slots) != 1 || slots[0].MasterID != 3 || times != 1 {
		t.Fatal("unexpected combined search", err)
	}
	available = false
	slots, err = b.SearchAvailableSlots(withFreshAvailability(ctx), q)
	if err != nil || len(slots) != 0 || times != 1 {
		t.Fatal("stale service binding", err)
	}
}

func TestYCBookingCacheLiveReads(t *testing.T) {
	block, _ := aes.NewCipher(make([]byte, 32))
	key, _ := cipher.NewGCMWithRandomNonce(block)
	db := sql.OpenDB(ycTestDB{key: key})
	defer db.Close()
	calls := map[string]int{}
	client := &http.Client{Transport: attemptTransport(func(r *http.Request) (*http.Response, error) {
		path := r.URL.Path
		calls[path]++
		data := "[]"
		switch path {
		case "/book_staff/2":
			data = `[{"id":3}]`
		case "/book_times/2/3/2030-01-02":
			if calls[path] == 1 {
				data = `[{"datetime":"2030-01-02T12:00:00+03:00","seance_length":1800}]`
			}
		case "/book_services/2":
			data = `{"services":[{"id":4,"price_min":10}]}`
		case "/companies":
			if calls[path] == 1 {
				data = "null"
			}
		}
		body := `{"success":true,"data":` + data + "}"
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	b := yclientsBooking{credentialStore{db: db, key: key, catalog: &ycCache{}}, 1, client, "https://example.invalid"}
	turn := &botTurn{}
	ctx := context.WithValue(context.Background(), botTraceContextKey{}, &botTrace{turn: turn})
	ctx = withSlotCache(context.WithValue(ctx, bookingInstantKey{}, time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)))
	if _, err := b.eligibleCompanies(ctx); err == nil || len(turn.Events) != 1 || turn.Events[0].Result == "ok" {
		t.Fatal("missing error without debug")
	}
	for range 2 {
		if _, err := b.eligibleCompanies(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if calls["/companies"] != 2 {
		t.Fatal("cached error or missed hit")
	}
	for _, id := range []int64{0, 3, 3, 0} {
		s, err := b.services(ctx, 2, id)
		if err != nil || len(s) != 1 || *s[0].PriceMin != 10 {
			t.Fatal("service copy", err)
		}
		*s[0].PriceMin = 20
	}
	other := b
	other.tenantID = 2
	if _, err := other.services(ctx, 2, 0); err != nil || calls["/book_services/2"] != 3 {
		t.Fatal("tenant or staff collision", err)
	}
	q := BookingSlotQuery{BranchID: 1, ServiceID: 4, Date: "2030-01-02"}
	for i, scope := range []context.Context{ctx, ctx, withFreshAvailability(ctx), withSlotCache(ctx)} {
		slots, err := b.SearchAvailableSlots(scope, q)
		if err != nil || (len(slots) == 1) != (i < 2) {
			t.Fatal("availability", i, slots, err)
		}
	}
	if calls["/book_times/2/3/2030-01-02"] != 3 || calls["/book_staff/2"] != 2 {
		t.Fatal(calls)
	}
	for range 2 {
		for _, op := range []string{"appointments", "client_search"} {
			var data []ycID
			if _, err := b.request(ctx, op, "/"+op, nil, nil, true, &data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if calls["/appointments"] != 2 || calls["/client_search"] != 2 {
		t.Fatal(calls)
	}
}
