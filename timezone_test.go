package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestViewerDoesNotChangeSalonCalendar(t *testing.T) {
	instant := time.Date(2026, 12, 31, 17, 15, 0, 0, time.UTC)
	for _, tc := range []struct{ preference, cookie, want string }{
		{"auto", "Europe%2FMoscow", "31.12 20:15"},
		{"auto", "bad%2Fname", "01.01 00:15"},
		{"organization", "Europe%2FMoscow", "01.01 00:15"},
		{"UTC", "Asia%2FTomsk", "31.12 17:15"},
	} {
		req := httptest.NewRequest("GET", "/", nil)
		req.AddCookie(&http.Cookie{Name: "barbie_timezone", Value: tc.cookie})
		r, err := withRequestZones(req, "Asia/Tomsk", tc.preference)
		if err != nil || instant.In(viewerLocation(r)).Format("02.01 15:04") != tc.want {
			t.Fatal(tc, err)
		}
		now := instant.In(organizationLocation(r.Context()))
		if now.Format(time.DateOnly) != "2027-01-01" || now.Hour() != 0 {
			t.Fatal("viewer affected calendar")
		}
		lines := []memoryLine{{Role: "operator", SentAt: instant.Add(-time.Hour)}, {Role: "client", SentAt: instant}}
		if firstReplyTime(lines, now, false).IsZero() || (memoryFact{SentAt: lines[0].SentAt, Value: "сегодня"}).current(now) {
			t.Fatal("previous day leaked into new day")
		}
		in := botModelInput{Now: now, Branches: []BookingBranch{{ID: 1, TimeZone: "Europe/Moscow"}}}
		payload, err := json.Marshal(botModelPayload(r.Context(), in, nil, botAppointmentInstruction))
		if err != nil || !bytes.Contains(payload, []byte(`"Today":"2027-01-01"`)) ||
			!bytes.Contains(payload, []byte(`"Today":"2026-12-31"`)) || !bytes.Contains(payload, []byte(`"Tomorrow":"2027-01-02"`)) {
			t.Fatal("incorrect dates for model", err)
		}
		j := judgeSession{location: now.Location()}
		data := j.input(botTurn{ReferenceAt: instant, CreatedAt: now.AddDate(0,0,2)}, judgeCall{}).(map[string]any)
		if data["Now"].(time.Time) != now {
			t.Fatal("judge used processing time")
		}
	}
}

func TestTimezoneValidationAndPermissions(t *testing.T) {
	for _, value := range []string{"", "Local", "../UTC", "Unknown/Zone", "MSK", "+07"} {
		if _, err := parseTimezone(value); err == nil {
			t.Fatal(value)
		}
	}
	for _, tc := range []struct{role, form string; code int}{
		{"operator", "timezone=UTC", 403},
		{"admin", "timezone=invalid", 400},
	} {
		req := httptest.NewRequest("POST", "/settings/timezone", strings.NewReader(tc.form))
		req.Header.Set("Content-Type","application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		saveOrganizationTimezone(nil)(w, req, tenant{ID:1}, account{Role:tc.role})
		if w.Code != tc.code {
			t.Fatal(w.Code)
		}
	}
	if _, err := withRequestZones(httptest.NewRequest("GET","/",nil), "Bad/Zone", "auto"); err == nil {
		t.Fatal("invalid organization timezone accepted")
	}
}

func TestTimezonePanels(t *testing.T) {
	r, err := withRequestZones(httptest.NewRequest("GET","/",nil), "Asia/Tomsk","Europe/Moscow")
	if err != nil { t.Fatal(err) }
	zone := newTimezoneSettings(r,"Europe/Moscow")
	for _, page := range []panelPage{
		{Admin:true, Logs:true, Groups: []logGroup{{Rows:[]alertRow{{}}}}},
		{Admin:true, Settings:true},
		{},
	} {
		page.Timezones = zone
		var out bytes.Buffer
		if err := panelTemplates.ExecuteTemplate(&out,"panel.html",page); err != nil { t.Fatal(err) }
		if !strings.Contains(out.String(), "/profile/timezone") || strings.Contains(out.String(), "/settings/timezone") != page.Settings {
			t.Fatal("missing or misplaced timezone form")
		}
	}
	var out bytes.Buffer
	at := time.Date(2027,1,1,0,15,0,0,organizationLocation(r.Context()))
	page := bookingCheckPage{Viewer:viewerLocation(r), Appointments:[]BookingAppointment{{StartAt:at}}}
	if err := panelTemplates.ExecuteTemplate(&out,"booking_check.html",page); err != nil ||
		!strings.Contains(out.String(),"31.12.2026 20:15") || !strings.Contains(out.String(),"01.01.2027 00:15") { t.Fatal(err) }
}

func TestBranchLocalRecordDayAndReplay(t *testing.T) {
	instant := time.Date(2026,12,31,17,15,0,0,time.UTC)
	ctx := context.WithValue(context.Background(),bookingInstantKey{},instant)
	row := ycAppointmentRow{ID:1,CompanyID:22,DateTime:instant.Add(-time.Minute),Attendance:1}
	row.Client.ID = 33
	read := func(_ url.Values, data *[]ycAppointmentRow) (int,error) { *data = []ycAppointmentRow{row}; return 1,nil }
	q := BookingClientQuery{DateFrom:"2027-01-01",DateTo:"2027-01-01"}
	branch := BookingBranch{ID:1,CompanyID:22,TimeZone:"Asia/Tomsk"}
	got, err := readAppointmentPages(q,branch,33,true,bookingInstant(ctx),read)
	if err != nil || len(got)!=1 || got[0].StartAt.Hour()!=0 { t.Fatal("wrong local day",err) }
	branch.TimeZone="Broken/Zone"
	if _,err := readAppointmentPages(q,branch,33,true,instant,read); err==nil { t.Fatal("bad timezone accepted") }
}

func TestPopularityLocalHourSpec(t *testing.T) {
	for _, hour := range []string{"0","17","25","null"} {
		src := strings.Replace(activeSpecBundle.Sources[servicePolicyPath],"hour_local: 3","hour_local: "+hour,1)
		var p baseServicePolicy
		err := p.compile(src,activeSpecBundle.bookingContext.Levels)
		if hour=="25" || hour=="null" {
			if err==nil || !strings.Contains(err.Error(),"hour_local") { t.Fatal(hour,err) }
		} else if err!=nil || p.Popularity.Hour==nil || strconv.Itoa(*p.Popularity.Hour) != hour {
			t.Fatal(hour,err)
		}
	}
}
