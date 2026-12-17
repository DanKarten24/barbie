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
		suggestion, report = makeProfileSuggestion(buildClientProfile(visits,now),branches,map[int64][]BookingService{2:c.menu},"уход и стрижка","",0)
		if suggestion==nil || suggestion.Awaiting!=(i<3) || report.Prediction.ServiceVisits!=i {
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
