package main

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestClientProfileRanking(t *testing.T) {
	now := time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)
	cut := BookingService{ID:1, Name:"Женская стрижка"}
	care := BookingService{ID:2, Name:"Уход для волос"}
	nails := BookingService{ID:3,Name:"Маникюр + гель-лак"}
	menus := map[int64][]BookingService{1:{cut,care,nails},2:{cut,care,nails}}
	var rows []BookingAppointment
	add := func(branch,id int64, services ...BookingService) {
		rows = append(rows, BookingAppointment{
			ID:int64(len(rows)+1), VisitID:id, BranchID:branch, Services:services, Attendance:1,
			StartAt:now.AddDate(0,0,-int(id)*7), MasterID:5, MasterName:"Специалист",
		})
	}
	for i:=int64(1); i<=3; i++ {
		add(2,i,care)
		add(2,i,cut)
		add(2,i,cut)
	}
	for i:=int64(1); i<=8; i++ { add(1,i,nails) }
	add(2,-1,cut)
	add(1,11,cut)
	rows[len(rows)-1].Attendance = -1
	p := buildClientProfile(rows,now)
	if p.Visits!=11 || p.Branches[0].BranchID!=1 || p.Services[0].PeriodDays!=7 || p.Combinations[0].Visits!=3 ||
		p.Hours[0].Visits!=11 || p.Days[0].Visits!=11 || p.Masters[0].Visits!=8 || len(p.Levels)==0 {
		t.Fatal("visit aggregation",p)
	}
	for _, req := range []string{"уход и стрижка","стрижка + уход","женская стрижка","стрижка"} {
		r := p.predict(req,menus,"")
		if r.BranchID!=2 || r.BranchConfidence!="high" || r.Basis!="service" || r.ServiceVisits!=3 || r.ServiceConfidence!="high" {
			t.Fatal(req,r)
		}
		if req=="уход и стрижка" && !slices.Equal(r.ServiceIDs,[]int64{2,1}) { t.Fatal(r) }
	}
	if r := p.predict("маникюр",menus,""); r.BranchID!=1 || r.ServiceVisits!=8 { t.Fatal(r) }
	if r := p.predict("",menus,""); r.BranchID!=1 || r.Basis!="overall" || len(r.ServiceIDs)>0 { t.Fatal(r) }
	for _, req := range []string{"как обычно","как всегда"} {
		r := p.predict(req,map[int64][]BookingService{2:menus[2]},"")
		if !slices.Equal(r.ServiceIDs,[]int64{1,2}) || r.ServiceConfidence!="high" { t.Fatal(r) }
	}
	menus[2] = []BookingService{cut}
	if r:=p.predict("уход и стрижка",menus,""); len(r.ServiceIDs)>0 || r.BranchID==2 { t.Fatal("partial selection",r) }
	if r:=p.predict("как обычно",map[int64][]BookingService{2:menus[2]},""); len(r.ServiceIDs)>0 { t.Fatal("partial repeat",r) }
}

func TestClientProfileConservative(t *testing.T) {
	now := time.Now()
	visit := func(id int64, age int, name string) BookingAppointment {
		return BookingAppointment{ID:id,BranchID:id,Attendance:1,StartAt:now.AddDate(0,0,-age),Services:[]BookingService{{ID:1,Name:name}}}
	}
	for req, names := range map[string][]string{
		"стрижка":{"Стрижка чёлки","Детская стрижка","Женская стрижка и окрашивание","Стрижка + уход"},
		"женская стрижка":{"Мужская стрижка"},
		"уход":{"Уход для лица","Уход за кожей рук и ногтей"},
		"окрашивание":{"Окрашивание бровей"},
	} {
		for _, name := range names {
			a := visit(1,1,name)
			r := buildClientProfile([]BookingAppointment{a},now).predict(req,map[int64][]BookingService{1:a.Services},"")
			if len(r.ServiceIDs)>0 { t.Fatal(req,name,r) }
		}
	}
	a,b := visit(1,1,"Женская стрижка"),visit(2,1,"Женская стрижка")
	menus := map[int64][]BookingService{1:a.Services,2:b.Services}
	if r:=buildClientProfile([]BookingAppointment{a,b},now).predict("стрижка",menus,""); r.BranchID!=0 || r.BranchConfidence!="low" { t.Fatal("tie",r) }
	b.StartAt = now.AddDate(0,0,-180)
	p := buildClientProfile([]BookingAppointment{a,b},now)
	if r:=p.predict("стрижка",menus,""); r.BranchID!=1 || r.BranchConfidence!="medium" { t.Fatal("recency",r) }
	if r:=p.predict("стрижка",menus,"top"); len(r.ServiceIDs)>0 { t.Fatal("level",r) }
	menus[1] = []BookingService{{ID:1,Name:"Мужская стрижка"}}
	if r:=p.predict("стрижка",menus,""); len(r.ServiceIDs)>0 { t.Fatal("recycled ID",r) }
	menus[1] = append(menus[1],BookingService{ID:2,Name:"Уход для волос"})
	if r:=p.predict("уход",menus,""); r.Basis!="direction" || r.BranchID!=1 || len(r.ServiceIDs)>0 { t.Fatal("direction",r) }
}

func TestClientProfilePolicy(t *testing.T) {
	sources := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t,sources,routerSpecPath,9,"bot_client_profile","timeout_seconds")
	setSpecTestValue(t,sources,routerSpecPath,"custom","bot_client_profile","repeat_request")
	var p clientProfilePolicy
	if err:=p.compile(sources[routerSpecPath]); err!=nil || p.TimeoutSeconds!=9 || !p.repeat.MatchString("custom") { t.Fatal(err) }
	for key,value := range map[string]any{
		"timeout_seconds":0,"refresh_hours":0,"reconcile_days":0,"overlap_days":0,"half_life_days":0,
		"high_min_visits":1,"high_share_percent":101,"medium_share_percent":0,
		"repeat_request":"(","combined_title":"","excluded_titles":"(","split":"","families":[]string{},"directions":map[string]string{},
	} {
		bad := maps.Clone(sources)
		setSpecTestValue(t,bad,routerSpecPath,value,"bot_client_profile",key)
		var invalid clientProfilePolicy
		if err:=invalid.compile(bad[routerSpecPath]); err==nil || !strings.Contains(err.Error(),key) { t.Fatal(key,err) }
	}
}
