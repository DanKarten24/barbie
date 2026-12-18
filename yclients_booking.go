package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const yclientsUser credentialName = "yclients_user_token"
const yclientsAPI = "https://api.yclients.ru/api/v1"

type bookingTraceKey struct{}

type yclientsBooking struct {
	store    credentialStore
	tenantID int64
	http     *http.Client
	baseURL  string
}

var _ Booking = yclientsBooking{}

func (s credentialStore) booking(tenantID int64) Booking {
	return yclientsBooking{s, tenantID, providerHTTPClient(), yclientsAPI}
}

func bookingError(code BookingErrorCode) error { return &BookingError{Code: code} }

func (b yclientsBooking) request(ctx context.Context, operation, path string, q url.Values, body any, privileged bool, dest any) (total int, err error) {
	started := time.Now()
	status := 0
	cacheHit := false
	var rateLimitLogID int64
	defer func() {
		trace, _ := ctx.Value(bookingTraceKey{}).(string)
		if cacheHit && err == nil {
			slog.DebugContext(ctx, "yclients cache hit", "operation", operation, "tenant_id", b.tenantID, "trace_id", trace)
			return
		}
		fields := []any{"operation", operation, "tenant_id", b.tenantID,
			"trace_id", trace, "status", status, "duration_ms", time.Since(started).Milliseconds(), "error", err}
		if detailed, _ := ctx.Value(diagnosticsContextKey{}).(bool); detailed {
			fields = append(fields, "requires_user_token", privileged, "result_count", total)
		}
		slog.InfoContext(ctx, "yclients read", fields...)
		if journal, _ := ctx.Value(botTraceContextKey{}).(*botTrace); journal != nil {
			result := "ok"
			if err != nil {
				result = err.Error()
			}
			journal.append(botEvent{
				Component: "YCLIENTS", Reason: operation, Result: result, HTTPStatus: status, LogID: rateLimitLogID,
				DurationMS: time.Since(started).Milliseconds(),
			}, "", "")
			if journal.debug {
				input := map[string]any{"Операция": operation}
				for _, key := range []string{"staff_id", "service_ids[]", "start_date", "end_date", "page", "count"} {
					if values := q[key]; len(values) > 0 { input[key] = values }
				}
				output := map[string]any{"HTTP": status, "Результат": result}
				if total > 0 { output["Всего по данным сервиса"] = total }
				journal.data(input, output)
			}
		} else if err != nil && status != http.StatusTooManyRequests && b.store.db != nil {
			recordAlert(b.store.db, b.tenantID, "YCLIENTS", operation+" · "+err.Error())
		}
	}()
	partner, err := b.token(ctx, yclientsPartner)
	if err != nil {
		return 0, err
	}
	auth := "Bearer " + partner
	if privileged {
		user, err := b.token(ctx, yclientsUser)
		if err != nil {
			return 0, err
		}
		auth += ", User " + user
	}
	method := http.MethodGet
	var input io.Reader
	// YCLIENTS exposes this read operation with a JSON search body.
	if operation == "client_search" {
		method = http.MethodPost
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, bookingError(BookingInvalidInput)
		}
		input = bytes.NewReader(encoded)
	}
	endpoint := b.baseURL + path
	if len(q) != 0 {
		endpoint += "?" + q.Encode()
	}
	var validated json.RawMessage
	if cache, ttl := b.cacheFor(ctx, operation); cache != nil && method == http.MethodGet {
		key := ycCacheKey{b.tenantID, operation, endpoint, sha256.Sum256([]byte(auth))}
		entry, leader, readErr := cache.acquire(ctx, key)
		if readErr != nil {
			return 0, readErr
		}
		if !leader {
			if json.Unmarshal(entry.data, dest) != nil {
				return 0, bookingError(BookingUnavailable)
			}
			cacheHit = true
			return entry.total, nil
		}
		defer func() {
			if ctx.Err() != nil && err != nil {
				cache.finish(key, entry, ttl, nil, 0, nil)
				return
			}
			cache.finish(key, entry, ttl, validated, total, err)
		}()
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, input)
	if err != nil {
		return 0, bookingError(BookingInvalidInput)
	}
	req.Header.Set("Accept", "application/vnd.yclients.v2+json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", auth)
	trace, _ := ctx.Value(bookingTraceKey{}).(string)
	if trace == "" {
		trace = botID()
	}
	report := yclientsAttemptReporter(b.store.db, b.tenantID, trace, operation)
	res, err := retryYClients(b.http, req, func(event botEvent) { rateLimitLogID = report(event) })
	if err != nil {
		var timeout net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &timeout) && timeout.Timeout()) {
			return 0, bookingError(BookingTimeout)
		}
		return 0, bookingError(BookingUnavailable)
	}
	defer res.Body.Close()
	status = res.StatusCode
	switch status {
	case http.StatusOK:
	case http.StatusForbidden, http.StatusUnauthorized:
		return 0, bookingError(BookingUnauthorized)
	case http.StatusNotFound:
		return 0, bookingError(BookingNotFound)
	case http.StatusTooManyRequests:
		retry := res.Header.Get("Retry-After")
		seconds, _ := strconv.Atoi(retry)
		var delay time.Duration
		if seconds > 0 && seconds <= 86400 {
			delay = time.Duration(seconds) * time.Second
		}
		if until, err := http.ParseTime(retry); err == nil {
			delay = max(0, time.Until(until))
		}
		return 0, &BookingError{Code: BookingRateLimited, RetryAfter: delay}
	default:
		return 0, bookingError(BookingUnavailable)
	}
	var envelope struct {
		Success bool
		Data    json.RawMessage
		Meta    json.RawMessage
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&envelope); err != nil || !envelope.Success ||
		len(envelope.Data) == 0 || bytes.Equal(envelope.Data, []byte("null")) || json.Unmarshal(envelope.Data, dest) != nil {
		return 0, bookingError(BookingUnavailable)
	}
	var meta struct {
		Total int `json:"total_count"`
	}
	_ = json.Unmarshal(envelope.Meta, &meta)
	validated = envelope.Data
	return meta.Total, nil
}

func (b yclientsBooking) token(ctx context.Context, name credentialName) (string, error) {
	value, err := b.store.load(ctx, b.tenantID, name)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && value == "") {
		return "", bookingError(BookingNotConfigured)
	}
	if err != nil {
		return "", bookingError(BookingUnavailable)
	}
	return value, nil
}

type ycID int64

func (id *ycID) UnmarshalJSON(raw []byte) error {
	value, err := strconv.ParseInt(strings.Trim(string(raw), "\""), 10, 64)
	*id = ycID(value)
	return err
}

func (b yclientsBooking) branch(ctx context.Context, id int64) (BookingBranch, error) {
	var branch BookingBranch
	err := b.store.db.QueryRowContext(ctx, `SELECT id, company_id, timezone FROM yclients_branches WHERE tenant_id=$1 AND id=$2`,
		b.tenantID, id).Scan(&branch.ID, &branch.CompanyID, &branch.TimeZone)
	if errors.Is(err, sql.ErrNoRows) {
		return branch, bookingError(BookingNotFound)
	}
	if err != nil {
		return branch, bookingError(BookingUnavailable)
	}
	if _, err := bookingLocation(branch, organizationLocation(ctx)); err != nil {
		return branch, err
	}
	return branch, nil
}

func (b yclientsBooking) GetBranches(ctx context.Context) ([]BookingBranch, error) {
	rows, err := b.store.db.QueryContext(ctx, `SELECT id, company_id, timezone FROM yclients_branches WHERE tenant_id=$1 ORDER BY id`, b.tenantID)
	if err != nil {
		return nil, bookingError(BookingUnavailable)
	}
	defer rows.Close()
	result := []BookingBranch{}
	for rows.Next() {
		var branch BookingBranch
		if err := rows.Scan(&branch.ID, &branch.CompanyID, &branch.TimeZone); err != nil {
			return nil, bookingError(BookingUnavailable)
		}
		if _, err := bookingLocation(branch, organizationLocation(ctx)); err != nil {
			return nil, err
		}
		result = append(result, branch)
	}
	if rows.Err() != nil {
		return nil, bookingError(BookingUnavailable)
	}
	if len(result) == 0 {
		return result, nil
	}
	companies, err := b.eligibleCompanies(ctx)
	if err != nil {
		return nil, err
	}
	byCompany := make(map[int64]ycCompany, len(companies))
	for _, company := range companies {
		byCompany[int64(company.ID)] = company
	}
	for i := range result {
		branch := &result[i]
		company, found := byCompany[branch.CompanyID]
		if !found {
			return nil, bookingError(BookingUnauthorized)
		}
		branch.Name, branch.Address, branch.Hours = company.Title, company.Address, company.Schedule
	}
	return result, nil
}

func (b yclientsBooking) eligibleCompanies(ctx context.Context) ([]ycCompany, error) {
	var companies []ycCompany
	_, err := b.request(ctx, "eligible_branches", "/companies", url.Values{"my": {"1"}, "count": {"100"}}, nil, true, &companies)
	return companies, err
}

type ycService struct {
	ID         ycID
	Title      string
	CategoryID ycID     `json:"category_id"`
	Min        *float64 `json:"price_min"`
	Max        *float64 `json:"price_max"`
	Duration   int      `json:"seance_length"`
	Cost       *float64
}

func (b yclientsBooking) services(ctx context.Context, companyID, masterID int64) ([]BookingService, error) {
	query := url.Values{}
	if masterID > 0 {
		query.Set("staff_id", strconv.FormatInt(masterID, 10))
	}
	type category struct {
		ID    ycID
		Title string
	}
	var data struct {
		Services   []ycService
		Category   []category
		Categories []category
	}
	_, err := b.request(ctx, "services", fmt.Sprintf("/book_services/%d", companyID), query, nil, false, &data)
	if err != nil {
		return nil, err
	}
	categories := map[ycID]string{}
	for _, c := range append(data.Category, data.Categories...) {
		categories[c.ID] = c.Title
	}
	result := make([]BookingService, 0, len(data.Services))
	for _, s := range data.Services {
		if s.ID > 0 {
			result = append(result, BookingService{int64(s.ID), s.Title, int64(s.CategoryID), categories[s.CategoryID], s.Min, s.Max, s.Duration})
		}
	}
	return result, nil
}

func (b yclientsBooking) GetServices(ctx context.Context, id int64) ([]BookingService, error) {
	branch, err := b.branch(ctx, id)
	if err != nil {
		return nil, err
	}
	return b.services(ctx, branch.CompanyID, 0)
}

type ycStaff struct {
	ID             ycID
	Name           string
	Specialization string
	Bookable       *bool
}

func (m ycStaff) available() bool {
	return m.ID > 0 && (m.Bookable == nil || *m.Bookable)
}

func serviceQueryIDs(ctx context.Context, branchID, primaryID int64) []int64 {
	ids := profileServiceIDs(ctx, branchID, primaryID)
	if len(ids) == 0 && primaryID > 0 {
		return []int64{primaryID}
	}
	return ids
}

func serviceQuery(ids []int64) url.Values {
	query := url.Values{}
	for _, serviceID := range ids {
		query.Add("service_ids[]", strconv.FormatInt(serviceID, 10))
	}
	return query
}

func (b yclientsBooking) masters(ctx context.Context, companyID int64, ids []int64, bindings bool) ([]BookingMaster, error) {
	query := serviceQuery(ids)
	var data []ycStaff
	_, err := b.request(ctx, "masters", fmt.Sprintf("/book_staff/%d", companyID), query, nil, false, &data)
	if err != nil {
		return nil, err
	}
	result := make([]BookingMaster, 0, len(data))
	for _, item := range data {
		if !item.available() {
			continue
		}
		master := BookingMaster{ID: int64(item.ID), Name: item.Name, Specialization: item.Specialization}
		if bindings {
			services, err := b.services(ctx, companyID, master.ID)
			if err != nil {
				return nil, err
			}
			for _, service := range services {
				master.ServiceIDs = append(master.ServiceIDs, service.ID)
				if len(ids) == 1 && service.ID == ids[0] {
					master.serviceQuote = &service
				}
			}
			if slices.ContainsFunc(ids, func(id int64) bool { return !slices.Contains(master.ServiceIDs, id) }) {
				continue
			}
		}
		result = append(result, master)
	}
	return result, nil
}

// Branch discovery needs names and specialties only. Do not fetch
// service bindings for every member of staff in the network.
func (b yclientsBooking) branchStaff(ctx context.Context, branch BookingBranch) ([]BookingMaster, error) {
	return b.masters(ctx, branch.CompanyID, nil, false)
}

func (b yclientsBooking) GetMasters(ctx context.Context, id, serviceID int64) ([]BookingMaster, error) {
	branch, err := b.branch(ctx, id)
	if err != nil {
		return nil, err
	}
	return b.masters(ctx, branch.CompanyID, serviceQueryIDs(ctx, id, serviceID), true)
}

func validBookingRange(start, end string, limit int) bool {
	from, err := time.Parse(time.DateOnly, start)
	if err != nil {
		return false
	}
	to, err := time.Parse(time.DateOnly, end)
	return err == nil && !to.Before(from) && !to.After(from.AddDate(0, 0, limit))
}

func (b yclientsBooking) GetSchedule(ctx context.Context, q BookingScheduleQuery) ([]BookingWorkDay, error) {
	if q.MasterID < 0 || !validBookingRange(q.DateFrom, q.DateTo, 31) {
		return nil, bookingError(BookingInvalidInput)
	}
	branch, err := b.branch(ctx, q.BranchID)
	if err != nil {
		return nil, err
	}
	query := url.Values{"start_date": {q.DateFrom}, "end_date": {q.DateTo}}
	if q.MasterID > 0 {
		query.Set("staff_ids[]", strconv.FormatInt(q.MasterID, 10))
	}
	var data []struct {
		MasterID ycID `json:"staff_id"`
		Date     string
		Slots    []struct{ From, To string }
	}
	_, err = b.request(ctx, "schedule", fmt.Sprintf("/company/%d/staff/schedule", branch.CompanyID), query, nil, true, &data)
	if err != nil {
		return nil, err
	}
	result := make([]BookingWorkDay, 0, len(data))
	for _, row := range data {
		if row.Date < q.DateFrom || row.Date > q.DateTo || (q.MasterID > 0 && int64(row.MasterID) != q.MasterID) {
			continue
		}
		day := BookingWorkDay{MasterID: int64(row.MasterID), Date: row.Date}
		for _, interval := range row.Slots {
			day.Hours = append(day.Hours, BookingWorkInterval{interval.From, interval.To})
		}
		result = append(result, day)
	}
	return result, nil
}

func (b yclientsBooking) SearchAvailableSlots(ctx context.Context, q BookingSlotQuery) ([]BookingSlot, error) {
	if q.ServiceID <= 0 || q.MasterID < 0 || !validBookingRange(q.Date, q.Date, 0) || (q.MasterID > 0 && slices.Contains(q.ExcludedMasterIDs, q.MasterID)) {
		return nil, bookingError(BookingInvalidInput)
	}
	branch, err := b.branch(ctx, q.BranchID)
	if err != nil {
		return nil, err
	}
	location, err := bookingLocation(branch, organizationLocation(ctx))
	if err != nil {
		return nil, bookingError(BookingNotConfigured)
	}
	ids := serviceQueryIDs(ctx, q.BranchID, q.ServiceID)
	masters, err := b.masters(ctx, branch.CompanyID, ids, len(ids) > 1)
	if err != nil {
		return nil, err
	}
	result := []BookingSlot{}
	query := serviceQuery(ids)
	now := bookingInstant(ctx)
	for _, master := range masters {
		if slices.Contains(q.ExcludedMasterIDs, master.ID) || (q.MasterID != 0 && q.MasterID != master.ID) {
			continue
		}
		var data []struct {
			DateTime json.RawMessage
			Length   int `json:"seance_length"`
		}
		if _, err := b.request(ctx, "slots", fmt.Sprintf("/book_times/%d/%d/%s", branch.CompanyID, master.ID, q.Date), query, nil, false, &data); err != nil {
			return nil, err
		}
		for _, slot := range data {
			value := strings.Trim(string(slot.DateTime), "\"")
			start, err := time.Parse(time.RFC3339, value)
			if err != nil {
				unix, parseErr := strconv.ParseInt(value, 10, 64)
				if parseErr != nil {
					return nil, bookingError(BookingUnavailable)
				}
				start = time.Unix(unix, 0)
			}
			start = start.In(location)
			if slot.Length <= 0 || start.Format(time.DateOnly) != q.Date || !start.After(now) {
				continue
			}
			result = append(result, BookingSlot{branch.ID, q.ServiceID, master.ID, start, start.Add(time.Duration(slot.Length) * time.Second)})
		}
	}
	slices.SortFunc(result, func(a, b BookingSlot) int { return a.StartAt.Compare(b.StartAt) })
	return result, nil
}

func bookingPhone(value string) string {
	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, value)
	if len(digits) == 10 && digits[0] == '9' {
		if strings.Contains(value, "+") {
			return ""
		}
		digits = "7" + digits
	}
	if len(digits) == 11 && digits[0] == '8' {
		digits = "7" + digits[1:]
	}
	if len(digits) < 10 || len(digits) > 15 {
		return ""
	}
	return digits
}

func (b yclientsBooking) FindClientByPhone(ctx context.Context, branchID int64, phone string) ([]BookingClient, error) {
	phone = bookingPhone(phone)
	if phone == "" {
		return nil, bookingError(BookingInvalidInput)
	}
	branch, err := b.branch(ctx, branchID)
	if err != nil {
		return nil, err
	}
	result := []BookingClient{}
	for page := 1; page <= 10; page++ {
		var data []struct {
			ID    ycID
			Name  string
			Phone json.RawMessage
		}
		total, err := b.request(ctx, "client_search", fmt.Sprintf("/company/%d/clients/search", branch.CompanyID), nil,
			map[string]any{"page": page, "page_size": 100, "fields": []string{"id", "name", "phone"}, "filters": []any{
				map[string]any{"type": "quick_search", "state": map[string]string{"value": phone}},
			}}, true, &data)
		if err != nil {
			return nil, err
		}
		for _, row := range data {
			if row.ID > 0 && bookingPhone(string(row.Phone)) == phone {
				result = append(result, BookingClient{int64(row.ID), row.Name, "••••" + phone[len(phone)-4:]})
			}
		}
		if (total == 0 && len(data) < 100) || (total > 0 && page*100 >= total) || len(data) == 0 {
			return result, nil
		}
	}
	return nil, bookingError(BookingUnavailable)
}

func (b yclientsBooking) GetAppointments(ctx context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	if !validBookingRange(q.DateFrom, q.DateTo, 366) {
		return nil, bookingError(BookingInvalidInput)
	}
	return b.appointments(ctx, q, false)
}

// GetAllUpcomingAppointments reads from the branch-local day onwards. The
// caller checks time of day and attendance against its own clock.
func (b yclientsBooking) GetAllUpcomingAppointments(ctx context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	if _, err := time.Parse(time.DateOnly, q.DateFrom); err != nil {
		return nil, bookingError(BookingInvalidInput)
	}
	q.DateTo = ""
	return b.appointments(ctx, q, false)
}

func (b yclientsBooking) GetVisitHistory(ctx context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	if !validBookingRange(q.DateFrom, q.DateTo, 366) {
		return nil, bookingError(BookingInvalidInput)
	}
	return b.appointments(ctx, q, true)
}

func (b yclientsBooking) appointments(ctx context.Context, q BookingClientQuery, history bool) ([]BookingAppointment, error) {
	branch, err := b.branch(ctx, q.BranchID)
	if err != nil {
		return nil, err
	}
	cache, _ := ctx.Value(cardClientsKey{}).(map[cardClientKey][]BookingClient)
	key := cardClientKey{branch.ID, branch.CompanyID, q.Phone}
	clients, cached := cache[key]
	if !cached {
		clients, err = b.FindClientByPhone(ctx, branch.ID, q.Phone)
		if err != nil {
			return nil, err
		}
		if cache != nil {
			cache[key] = clients
		}
	}
	if journal, _ := ctx.Value(botTraceContextKey{}).(*botTrace); journal != nil && journal.debug {
		journal.turn.Events = append(journal.turn.Events, botEvent{Component: "client-identification", Result: "ok", Reason: "Поиск клиента в YCLIENTS"})
		journal.outcome()
		journal.data(map[string]int64{"Филиал": branch.ID}, map[string]int{"Точных совпадений": len(clients)})
	}
	if lookup, ok := ctx.Value(visitLookupKey{}).(*visitLookup); ok && history {
		lookup.checked++
		if len(clients) == 1 {
			lookup.matches[branch.CompanyID] = clients[0]
		}
	}
	result := []BookingAppointment{}
	if len(clients) == 0 {
		return result, nil
	}
	if len(clients) > 1 {
		return nil, bookingError(BookingAmbiguous)
	}
	clientID := clients[0].ID
	if err := b.checkDialogClient(ctx, branch.CompanyID, clientID, q.Phone); err != nil {
		return nil, err
	}
	return readAppointmentPages(q, branch, clientID, history, bookingInstant(ctx), func(query url.Values, data *[]ycAppointmentRow) (int, error) {
		return b.request(ctx, "appointments", fmt.Sprintf("/records/%d", branch.CompanyID), query, nil, true, data)
	})
}

type ycAppointmentRow struct {
	ID         ycID
	CompanyID  ycID `json:"company_id"`
	MasterID   ycID `json:"staff_id"`
	VisitID    ycID `json:"visit_id"`
	DateTime   time.Time
	Attendance int
	Deleted    json.RawMessage
	Client     struct{ ID ycID }
	Staff      struct{ Name string }
	Services   []ycService
}

func readAppointmentPages(q BookingClientQuery, branch BookingBranch, clientID int64, history bool, now time.Time, read func(url.Values, *[]ycAppointmentRow) (int, error)) ([]BookingAppointment, error) {
	zone, err := bookingLocation(branch, now.Location())
	if err != nil {
		return nil, err
	}
	query := url.Values{"start_date": {q.DateFrom}, "count": {"100"}, "client_id": {strconv.FormatInt(clientID, 10)}}
	if q.DateTo != "" {
		query.Set("end_date", q.DateTo)
	}
	result := []BookingAppointment{}
	seen := map[ycID]bool{}
	expected := 0
	for page := 1; page <= 30; page++ {
		query.Set("page", strconv.Itoa(page))
		var data []ycAppointmentRow
		total, err := read(query, &data)
		if err != nil {
			return nil, err
		}
		expected = max(expected, total)
		before := len(seen)
		for _, row := range data {
			if seen[row.ID] {
				continue
			}
			seen[row.ID] = true
			if len(row.Deleted) > 0 && string(row.Deleted) != "false" && string(row.Deleted) != "0" && string(row.Deleted) != "null" {
				continue
			}
			if int64(row.CompanyID) != branch.CompanyID || int64(row.Client.ID) != clientID || row.DateTime.IsZero() {
				continue
			}
			row.DateTime = row.DateTime.In(zone)
			date := row.DateTime.Format(time.DateOnly)
			if date < q.DateFrom || (q.DateTo != "" && date > q.DateTo) || (history && (row.Attendance != 1 || !row.DateTime.Before(now))) {
				continue
			}
			item := BookingAppointment{ID: int64(row.ID), BranchID: branch.ID, MasterID: int64(row.MasterID),
				VisitID: int64(row.VisitID), StartAt: row.DateTime, MasterName: row.Staff.Name, Attendance: row.Attendance}
			for _, service := range row.Services {
				item.Services = append(item.Services, BookingService{ID: int64(service.ID), Name: service.Title, CategoryID: int64(service.CategoryID), PriceMin: service.Cost, PriceMax: service.Cost})
			}
			result = append(result, item)
		}
		if (expected == 0 && len(data) < 100) || (expected > 0 && len(seen) >= expected) {
			return result, nil
		}
		if len(seen) == before {
			return nil, bookingError(BookingUnavailable)
		}
	}
	return nil, bookingError(BookingUnavailable)
}

func yclientsAttemptReporter(db *sql.DB, tenant int64, trace, operation string) func(botEvent) int64 {
	return func(event botEvent) int64 {
		if db == nil {
			return 0
		}
		event.Reason = operation
		if event.Result == "ok" {
			if event.Attempt > 1 {
				markRecovered(db, tenant, trace, "YCLIENTS", "", operation)
			}
			return 0
		}
		return logProviderFailure(db, tenant, trace, event)
	}
}

// The callers use GET or the read-only client search POST. Recreate its body
// for every attempt and return the final response for normal validation.
var popularityPause atomic.Int64

func retryYClients(client *http.Client, req *http.Request, report func(botEvent)) (*http.Response, error) {
	ctx := req.Context()
	for attempt := 1; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if ctx.Value(popularityReadKey{}) != nil {
			for {
				wait := time.Until(time.Unix(0, popularityPause.Load()))
				if wait <= 0 {
					break
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(wait):
				}
			}
		}
		current := req.Clone(ctx)
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			current.Body = body
		}
		started := time.Now()
		res, err := client.Do(current)
		event := botEvent{Component: "YCLIENTS", Attempt: attempt, DurationMS: time.Since(started).Milliseconds(), Result: "ok"}
		retry := err != nil
		if err != nil {
			event.Result = safeCause(err)
		}
		delay := min(time.Second<<(attempt-1), time.Minute)
		if res != nil {
			event.HTTPStatus = res.StatusCode
			retry = res.StatusCode == 408 || res.StatusCode == 429 || res.StatusCode >= 500
			if res.StatusCode >= 400 {
				event.Result = fmt.Sprintf("HTTP %d", res.StatusCode)
			}
			hint := res.Header.Get("Retry-After")
			if seconds, parseErr := strconv.ParseUint(hint, 10, 32); parseErr == nil {
				delay = max(delay, time.Duration(seconds)*time.Second)
			} else if until, parseErr := http.ParseTime(hint); parseErr == nil {
				delay = max(delay, time.Until(until))
			}
		}
		if event.HTTPStatus == 429 {
			until := time.Now().Add(max(delay, 30*time.Second)).UnixNano()
			for old := popularityPause.Load(); old < until && !popularityPause.CompareAndSwap(old, until); old = popularityPause.Load() {
			}
		}
		if report != nil && (ctx.Err() == nil || event.HTTPStatus == 429) {
			report(event)
		}
		if !retry || attempt == 10 || ctx.Err() != nil {
			return res, err
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
			return res, err
		}
		if res != nil {
			res.Body.Close()
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}
