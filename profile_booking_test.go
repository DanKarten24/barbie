package main

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
	"net/http/httptest"
)

type profileCatalogFixture struct {
	botFixture
	visits []BookingAppointment
	err error
	menu []BookingService
	queries [][]int64
}

func (c *profileCatalogFixture) loadClientVisits(_ context.Context, _ []BookingBranch, _ string, _ time.Time) ([]BookingAppointment,string,error) {
	return c.visits,"cache",c.err
}

func TestDatedProfileOffer(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	ctx := withDialogIdentity(context.Background(), nil, credentialStore{}, 1, dialogKey{Provider: "umnico"}, "", "", false)
	ctx.Value(dialogIdentityKey{}).(*dialogIdentity).lookup = func(context.Context) (string, string) { return "79990000001", "confirmed" }
	c := &profileCatalogFixture{menu: []BookingService{
		{ID: 1, Name: "Маникюр + гель-лак + укрепление гелем"},
		{ID: 2, Name: "Маникюр без покрытия"},
		{ID: 3, Name: "Маникюр классический"},
		{ID: 4, Name: "Маникюр аппаратный"},
	}}
	for i, variant := range []int{1, 1, 2, 3, 0, 0, 0, 0} {
		c.visits = append(c.visits, BookingAppointment{ID: int64(i+1), BranchID: 2, Attendance: 1,
			StartAt: now.AddDate(0, 0, -i-1), Services: []BookingService{c.menu[variant]}})
	}
	run := func(prev botState, date string) botTurn {
		d := botDecision{Intent: "intent_booking_create", Date: date, RequestedService: "маникюр"}
		return botRun(ctx, c, scriptedBotModel{decision: d}, prev, "Маникюр "+date, botID(), now, true)
	}
	const day = "2026-12-24"
	check := func(turn botTurn) {
		t.Helper()
		if turn.State.Step != "slot" || len(turn.State.Options) != 2 || turn.State.Selected != nil ||
			!strings.Contains(turn.Reply, c.menu[0].Name) || !strings.Contains(turn.Reply, "Арбат") {
			t.Fatalf("unexpected offer %s %s %+v", turn.State.Step, turn.Reply, turn.State.Options)
		}
		for _, slot := range turn.State.Options {
			if slot.BranchID != 2 || slot.ServiceID != 1 || slot.StartAt.Format(time.DateOnly) != day ||
				!strings.Contains(turn.Reply, slot.StartAt.Format("15:04")) {
				t.Fatal(slot, turn.Reply)
			}
		}
	}
	first := run(botState{}, day)
	check(first)
	if first.ProfileReport == nil || first.ProfileReport.Prediction.ServiceVisits != 4 {
		t.Fatal("expected four matching visits")
	}
	c.visits = []BookingAppointment{c.visits[4], c.visits[5], c.visits[0], c.visits[2], c.visits[3]}
	check(run(botState{}, day))
	c.visits = c.visits[:2]
	c.visits[1].Services = []BookingService{c.menu[1]}
	check(run(botState{}, day))
	c.visits[1].BranchID = 1
	check(run(botState{}, day))
	c.visits[1].BranchID = 2
	c.visits = append(c.visits, BookingAppointment{ID: 10, BranchID: 2, Attendance: 1, StartAt: now.AddDate(0, 0, -1), Services: c.menu[:1]})
	pending := run(botState{}, "")
	if pending.State.Step != "branch" || len(c.queries) != 4 {
		t.Fatal(pending.Reply)
	}
	check(run(pending.State, day))
	src := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t, src, routerSpecPath, "weighted", "bot_client_profile", "dated_selection")
	changed, err := compileSpecBundle(specBundle{Sources: src})
	if err != nil {
		t.Fatal(err)
	}
	old := activeSpecBundle
	defer func() { activeSpecBundle = old }()
	activeSpecBundle = changed
	if turn := run(botState{}, day); turn.State.Step != "branch" || len(c.queries) != 5 {
		t.Fatal(turn.Reply)
	}
	for _, invalid := range []any{nil, "unknown"} {
		setSpecTestValue(t, src, routerSpecPath, invalid, "bot_client_profile", "dated_selection")
		if _, err := compileSpecBundle(specBundle{Sources: src}); err == nil || !strings.Contains(err.Error(), "dated_selection") {
			t.Fatal(invalid, err)
		}
	}
}

func TestClientProfileEndToEnd(t *testing.T) {
	now := time.Date(2026,12,15,7,0,0,0,time.UTC)
	ctx := withDialogIdentity(context.Background(),nil,credentialStore{},1,dialogKey{Provider:"umnico"},"","",false)
	ctx.Value(dialogIdentityKey{}).(*dialogIdentity).lookup = func(context.Context)(string,string){return "79990000001","confirmed"}
	c := &profileCatalogFixture{menu:[]BookingService{{ID:1,Name:"Уход для волос"},{ID:2,Name:"Женская стрижка"}}}
	for i:=1;i<=3;i++ {
		c.visits=append(c.visits,BookingAppointment{ID:int64(i),BranchID:2,Attendance:1,StartAt:now.AddDate(0,0,-i),Services:c.menu})
	}
	d := botDecision{Intent:"intent_booking_create", Date:"2026-12-17", RequestedService:"уход и стрижка", Participants:[]BookingParticipant{{Services:[]string{"уход","стрижка"},Match:"all"}}}
	run := func(debug bool) botTurn {
		return botRun(ctx,c,scriptedBotModel{decision:d},botState{},"Уход и стрижка",botID(),now,debug)
	}
	high := run(true)
	if high.ProfileReport==nil || len(c.queries)!=1 || !slices.Equal(c.queries[0],[]int64{1,2}) || !strings.Contains(high.Reply,"Арбат") {
		t.Fatal("automatic profile",high.State.Step,high.Reply,c.queries)
	}
	c.visits=c.visits[:1]
	if one:=run(false); one.State.ProfileSuggestion==nil || one.State.ProfileSuggestion.Awaiting || len(c.queries)!=2 {
		t.Fatal("single visit",one.Reply)
	}
	c.queries=c.queries[:1]
	c.menu=append(c.menu,BookingService{ID:3,Name:"Мужская стрижка"})
	c.visits=append(c.visits,BookingAppointment{ID:2,BranchID:2,Attendance:1,StartAt:now.AddDate(0,0,-10),Services:[]BookingService{c.menu[0],c.menu[2]}})
	d.Date = ""
	prompt:=run(false)
	if prompt.ProfileReport!=nil || prompt.State.Step!="branch" || prompt.State.ProfileSuggestion==nil || !prompt.State.ProfileSuggestion.Awaiting ||
		!strings.Contains(prompt.Reply,"Уход для волос + Женская стрижка") || len(c.queries)!=1 {
		t.Fatal("expected a single clarification",prompt.Reply)
	}
	s:=prompt.State
	s.PreviewSource,s.PreviewReplyHash="1",previewReplyHash(prompt.Reply)
	stored,err:=json.Marshal(s)
	if err!=nil {t.Fatal(err)}
	h:=[]dialogMessage{{Local:"1",Text:"Уход и стрижка"},{Local:"2",Outgoing:true,Text:prompt.Reply},{Local:"3",Text:"Да"}}
	for i:=range h {h[i].Timestamp=now.Add(time.Duration(i)*time.Minute).Format(time.RFC3339)}
	if restored,_:=previewBookingContext(stored,s.Version,h); restored.ProfileSuggestion==nil || restored.Step!="branch" {t.Fatal("lost sent proposal")}
	h[1].Text="Другое предложение"
	if restored,_:=previewBookingContext(stored,s.Version,h); restored.ProfileSuggestion!=nil {t.Fatal("used unsent proposal")}
	d.Participants=nil
	c.err=bookingError(BookingUnavailable)
	failed:=run(false)
	if !slices.ContainsFunc(failed.Events,func(e botEvent)bool{return e.Component=="client-profile"&&e.Result=="error"&&e.Reason!=""}) || failed.ProfileReport!=nil {
		t.Fatal("profile error lost without debug")
	}
}

func (c *profileCatalogFixture) GetServices(context.Context,int64) ([]BookingService,error) {
	return c.menu,nil
}

func (c *profileCatalogFixture) SearchAvailableSlots(ctx context.Context,q BookingSlotQuery) ([]BookingSlot,error) {
	c.queries = append(c.queries,profileServiceIDs(ctx,q.BranchID,q.ServiceID))
	return c.botFixture.SearchAvailableSlots(ctx,q)
}

func TestClientProfileProposal(t *testing.T) {
	now := time.Date(2026,12,15,7,0,0,0,time.UTC)
	cost := 1200.0
	c := &profileCatalogFixture{menu:[]BookingService{
		{ID:1,Name:"Уход для волос", PriceMin:&cost,PriceMax:&cost},
		{ID:2,Name:"Женская стрижка",PriceMin:&cost,PriceMax:&cost},
	}}
	branches,_ := c.GetBranches(context.Background())
	var visits []BookingAppointment
	var suggestion *profileSuggestion
	for i:=1;i<=3;i++ {
		visits=append(visits,BookingAppointment{ID:int64(i),BranchID:2,Attendance:1,StartAt:now.AddDate(0,0,-i),Services:c.menu})
		var report *profileReport
		suggestion, report = makeProfileSuggestion(buildClientProfile(visits,now),branches,map[int64][]BookingService{2:c.menu},"уход и стрижка","",0,false)
		if suggestion==nil || suggestion.Awaiting || report.Prediction.ServiceVisits!=i {
			t.Fatal("wrong confidence",i,report)
		}
		w:=httptest.NewRecorder()
		if err:=panelTemplates.ExecuteTemplate(w,"preview-debug",botTurn{ProfileReport:report}); err!=nil || !strings.Contains(w.Body.String(),"Профиль клиента") {
			t.Fatal("missing profile",err)
		}
	}
	for _, d:=range []botDecision{{BranchIDs:[]int64{1}},{AnyBranch:true},{ChangeService:true},{Alternative:true}} {
		if suggestion.compatible(d,"") {t.Fatal("explicit preference lost")}
	}
	if _, ok:=suggestion.current(c.menu[:1]); ok { t.Fatal("partial combination") }
	if _, ok:=suggestion.current([]BookingService{c.menu[0],{ID:2,Name:"Окрашивание"}}); ok {t.Fatal("renamed service")}
	suggestion.Awaiting=true
	prev:=botState{Intent:"intent_booking_create", Step:"branch", RequestedService:suggestion.Request,ProfileSuggestion:suggestion}
	d:=botDecision{Intent:prev.Intent,Confirm:true,Date:"2026-12-17"}
	turn:=botRun(context.Background(),c,scriptedBotModel{decision:d},prev,"Да",botID(),now,true)
	if len(c.queries)!=1 || !slices.Equal(c.queries[0],[]int64{1,2}) || len(turn.State.Options)==0 || !strings.Contains(turn.Reply,"Уход для волос + Женская стрижка") || !strings.Contains(turn.Reply,"2400") {
		t.Fatal("combined offer",turn.State.Step,turn.Reply,c.queries)
	}
	d.Confirm, d.Date, d.Time=false,"","18:30"
	selected:=botRun(context.Background(),c,scriptedBotModel{decision:d},turn.State,"18:30",botID(),now,true)
	if selected.State.Selected==nil || !strings.Contains(selected.Reply,"Уход для волос + Женская стрижка") {
		t.Fatal("combined selection",selected.State.Step,selected.Reply)
	}
	d.Confirm,d.Time=true,""
	confirmed:=botRun(context.Background(),c,scriptedBotModel{decision:d},selected.State,"да",botID(),now,true)
	if confirmed.State.Step!="confirmed_draft" || len(c.queries)<2 {
		t.Fatal("combined confirmation",confirmed.State.Step,confirmed.Reply,c.queries)
	}
	for _,ids:=range c.queries { if !slices.Equal(ids,[]int64{1,2}) {t.Fatal("partial recheck")} }
}

func TestClientProfilePromptSettings(t *testing.T) {
	src:=maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t,src,routerSpecPath,"changed {branch} {service}","bot_prompts","profile_services")
	p,err:=loadBotPrompts(src)
	if err!=nil || !strings.HasPrefix(p["profile_services"],"changed") {t.Fatal(err)}
	for _,k:=range []string{"profile_services","profile_branch","profile_unavailable","profile_slot_scope"} {
		bad:=maps.Clone(src)
		setSpecTestValue(t,bad,routerSpecPath,"","bot_prompts",k)
		if _,err:=loadBotPrompts(bad);err==nil || !strings.Contains(err.Error(),k){ t.Fatal(k,err) }
	}
}

type namedProfileCatalog struct {
	baseRankCatalog
	history []BookingAppointment
}

func (c *namedProfileCatalog) SearchAvailableSlots(ctx context.Context,q BookingSlotQuery) ([]BookingSlot,error) {
	slots,err:=c.sakkoCatalog.SearchAvailableSlots(ctx,q)
	for i:=range slots { slots[i].MasterID=1 }
	return slots,err
}

func (c *namedProfileCatalog) loadClientVisits(context.Context, []BookingBranch, string, time.Time) ([]BookingAppointment,string,error) {
	return c.history,"replay",nil
}

func (c *namedProfileCatalog) GetMasters(_ context.Context, _ int64, service int64) ([]BookingMaster,error) {
	if service!=0 && service!=12 && service!=13 {return nil,nil}
	return []BookingMaster{{ID:1,Name:"Алиса О.",Specialization:"Мастер маникюра",ServiceIDs:[]int64{12,13}}},nil
}

func TestRepeatBooking(t *testing.T) {
	now := time.Date(2026, 12, 8, 7, 0, 0, 0, time.UTC)
	ctx := withDialogIdentity(t.Context(), nil, credentialStore{}, 1, dialogKey{Provider: "umnico"}, "", "", true)
	ctx.Value(dialogIdentityKey{}).(*dialogIdentity).lookup = func(context.Context) (string, string) { return "79990000001", "umnico" }
	c := &namedProfileCatalog{}
	c.menu = []BookingService{{ID: 12, Name: "Маникюр + гель-лак + укрепление гелем — Топ-мастер"}, {ID: 13, Name: "Маникюр + укрепление гелем — Топ-мастер"}, {ID: 14, Name: "Welcome-маникюр"}, {ID: 15, Name: "Педикюр"}}
	for i, variant := range []int{3, 2, 0, 1} {
		c.history = append(c.history, BookingAppointment{ID: int64(i+1), BranchID: 2, MasterID: 1, MasterName: "Алиса О.", Attendance: 1, StartAt: now.AddDate(0, 0, -i-1), Services: c.menu[variant:variant+1]})
	}
	d := botDecision{RequestedService: "маникюр", RequestedMaster: "тот же, что обычно", Date: "2026-12-14", Time: "14:00", UseLastVisit: true}
	msg := "Как обычно, в том же салоне, где я всегда делаю маникюр, и у того же мастера."
	run := func() botTurn {
		model := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, d}
		return botRun(ctx, c, model, botState{}, msg, botID(), now, false)
	}
	turn := run()
	slot := turn.State.Selected
	if slot == nil || slot.MasterID != 1 || slot.ServiceID != 12 || slot.BranchID != 2 || slot.StartAt.Hour() != 14 || turn.State.Step != "confirmation" {
		t.Fatal(turn.State.Step, turn.Reply, turn.State.Options, turn.State.RequestedMaster)
	}
	model := alternativeFixtureModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}, botDecision{Time: "15:00"}}
	next := botRun(ctx, c, model, turn.State, "а в 15?", botID(), now, false)
	if slot := next.State.Selected; slot == nil || slot.StartAt.Hour() != 15 || slot.ServiceID != 12 || slot.MasterID != 1 {
		t.Fatal(next.State.Step, next.Reply)
	}
	r := activeSpecBundle.profile.RepeatBooking.request(msg, d.RequestedService, d)
	branches, _ := c.GetBranches(ctx)
	choice, err := r.resolve(ctx, c, c, branches, "79990000001", 0, "", now)
	if err != nil || choice == nil { t.Fatal(err) }
	m := memoryResult{After: conversationFacts{"Schedule": {Value: "2026-12-14 14:00"}}}
	if err := (memoryRequest{sandbox: []memoryLine{}}).rememberRepeat(ctx, m, *choice, now); err != nil ||
		m.After["Branch"].BranchID != 2 || m.After["Master"].CatalogID != 1 || m.After["Service"].CatalogID != 12 ||
		m.After["Master"].Value != "Алиса О." || m.After["Schedule"].Value != "2026-12-14 14:00" {
		t.Fatal(err, m.After)
	}
	c.history[2].MasterID, c.history[3].MasterID = 7, 7
	if missing := run(); missing.State.Step != "master" || len(missing.State.Options) > 0 { t.Fatal(missing.Reply) }
	c.history = nil
	if missing := run(); missing.State.Step != "master" { t.Fatal(missing.Reply) }
	p := activeSpecBundle.profile.RepeatBooking
	if p.request("не к тому же мастеру", "маникюр", d).active || p.request("как обычно", "маникюр", botDecision{AnyMaster:true}).master {
		t.Fatal("explicit master change ignored")
	}
	if p.request("к тому же мастеру", "маникюр", botDecision{}).master == false ||
		p.request("на мой обычный маникюр", "мой обычный маникюр", botDecision{}).service != "маникюр" {
		t.Fatal("missing history reference")
	}
	rows := []repeatRow{{a:BookingAppointment{ID:1,MasterID:1,StartAt:now}}, {a:BookingAppointment{ID:2,MasterID:2,StartAt:now.Add(-time.Hour)}}, {a:BookingAppointment{ID:3,MasterID:2,StartAt:now.Add(-2*time.Hour)}}}
	key := func(v repeatRow) int64 { return v.a.MasterID }
	if repeatWinner(rows,key,false)!=2 || repeatWinner(rows,key,true)!=1 { t.Fatal("wrong visit ranking") }
}

func TestRepeatBookingPolicy(t *testing.T) {
	for _, value := range []string{"^custom$", "", "("} {
		src := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t, src, routerSpecPath, value, "bot_client_profile", "repeat_booking", "master")
		b, err := compileSpecBundle(specBundle{Sources: src})
		if value == "^custom$" {
			if err != nil || !b.profile.RepeatBooking.request("custom", "", botDecision{}).master { t.Fatal(err) }
		} else if err == nil || !strings.Contains(err.Error(), "repeat_booking.master") { t.Fatal(value, err) }
	}
	turn := botTurn{State: botState{Handoff: &botHandoff{Reason: "intent_booking_reschedule", Summary: "Сценарий intent_booking_reschedule, шаг , филиал , услуга , дата"}}}
	if turn.PanelHandoffReason() != "Перенос записи" { t.Fatal(turn.PanelHandoffReason()) }
}

func TestClientProfileReplayNamedManicure(t *testing.T) {
	now:=time.Date(2026,12,8,7,0,0,0,time.UTC)
	ctx:=withDialogIdentity(context.Background(),nil,credentialStore{},1,dialogKey{Provider:"umnico"},"","",true)
	ctx.Value(dialogIdentityKey{}).(*dialogIdentity).lookup=func(context.Context)(string,string){return "79990000001","umnico"}
	c:=&namedProfileCatalog{}
	c.menu=[]BookingService{{ID:11,Name:"Маникюр без покрытия"},{ID:12,Name:"Маникюр + укрепление гелем — Топ-мастер"},{ID:13,Name:"Маникюр + гель-лак — Топ-мастер"}}
	c.counts=map[int64]int{11:200,12:1,13:100}
	c.history=[]BookingAppointment{{ID:1,BranchID:2,Attendance:1,StartAt:now.AddDate(0,0,-10),Services:c.menu[1:2]}}
	d:=botDecision{RequestedService:"маникюр",RequestedMaster:"Алиса О.",Date:"2026-12-14"}
	run:=func() botTurn {
		model:=alternativeFixtureModel{scriptedBotModel{decision:botDecision{Intent:"intent_booking_create"}},d}
		return botRun(ctx,c,model,botState{},"К Алисе О. на маникюр",botID(),now,true)
	}
	first:=run()
	if first.ProfileReport==nil || len(first.State.Options)==0 || first.State.Options[0].ServiceID!=12 || c.lookups!=0 || strings.Contains(first.Reply,"с покрытием или без") {
		t.Fatalf("profile %v step %v reply %s ranked %v",first.ProfileReport,first.State.Step,first.Reply,c.ranked)
	}
	c.history=nil
	d.BranchIDs=[]int64{2}
	second:=run()
	if len(second.State.Options)==0 || second.State.Options[0].ServiceID!=13 || !slices.Equal(c.ranked,[]int64{12,13}) {
		t.Fatalf("fallback %v %s",c.ranked,second.Reply)
	}
	c.counts=nil
	third:=run()
	if !strings.Contains(third.Reply,"укрепление") || !strings.Contains(third.Reply,"гель-лак") || strings.Contains(third.Reply,"без покрытия") {
		t.Fatal(third.Reply)
	}
}
