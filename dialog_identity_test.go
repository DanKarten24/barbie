package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"maps"
	"strings"
	"testing"
	"time"
)

type knownPhoneModel struct {
	scriptedBotModel
	known bool
}

func (m *knownPhoneModel) Draft(_ context.Context, in botDraftInput) (string, botUsage, error) {
	m.known = in.BookingPhoneKnown
	return "Напишите, пожалуйста, ваш номер телефона для записи 🤍", botUsage{}, nil
}

func TestKnownBookingContact(t *testing.T) {
	now := time.Date(2026,12,7,9,0,0,0,time.UTC)
	ctx := withDialogIdentity(t.Context(),nil,credentialStore{},1,dialogKey{Provider:"umnico"},"","",false)
	ctx = context.WithValue(ctx,draftJobKey{},&draftJob{})
	id := ctx.Value(dialogIdentityKey{}).(*dialogIdentity)
	id.lookup = func(context.Context)(string,string){return "79990000001","umnico"}
	d := botDecision{Intent:"intent_booking_create",BranchID:1,ServiceID:1,Date:"2026-12-08"}
	first := botRun(ctx,botFixture{},scriptedBotModel{decision:d},botState{},"Запись",botID(),now,false)
	if first.BookingContactSource!="umnico" || first.State.Selected==nil || len(first.State.Options)!=1 || strings.Contains(first.Reply,"19:00") {
		t.Fatal(first.State.Step,first.Reply)
	}
	yes := botRun(ctx,botFixture{},scriptedBotModel{decision:botDecision{Intent:d.Intent,Confirm:true}},first.State,"+",botID(),now,false)
	raw,_ := json.Marshal(yes)
	if yes.State.Handoff==nil || !strings.Contains(yes.PanelHandoffReason(),"Umnico") || len(yes.Messages())!=0 ||
		yes.State.ConfirmedOfferID=="" || strings.Contains(string(raw),"79990000001") { t.Fatal(yes.State.Step,yes.Reply) }
	model := &knownPhoneModel{scriptedBotModel:scriptedBotModel{decision:botDecision{Intent:d.Intent,BranchID:1,ServiceID:1}}}
	bad := botRun(ctx,botFixture{},model,botState{},"Запись",botID(),now,false)
	found := false
	for _,e:=range bad.Events { if e.Result=="error" && strings.Contains(e.Detail,"known_phone_requested"){found=true} }
	if !model.known || !found || strings.Contains(bad.DraftText(),"телефон") { t.Fatal(model.known,bad.State.Step,bad.Reply) }
	id.conflict=true
	if bookingContactSource(ctx,&botState{})!="" { t.Fatal("conflicting contact reused") }
	id.conflict=false
	other:=context.WithValue(ctx,memoryFactsKey{},conversationFacts{"OtherRecipient":{Value:"да"}})
	if bookingContactSource(other,&botState{})!="" { t.Fatal("another recipient") }
}

func TestStandardStaffNotRepeat(t *testing.T) {
	now:=time.Date(2026,12,18,8,0,0,0,time.UTC)
	ctx:=withDialogIdentity(t.Context(),nil,credentialStore{},1,dialogKey{Provider:"umnico"},"","",false)
	ctx.Value(dialogIdentityKey{}).(*dialogIdentity).lookup=func(context.Context)(string,string){return "",""}
	c:=&preferenceCatalog{primary:true}
	d:=botDecision{Intent:"intent_booking_create",RequestedService:"стрижка чёлки-шторки, слегка укоротить",MasterLevel:"standard",ServiceID:1,Date:"2026-12-29",Time:"16:30"}
	message:="Можно тогда записать просто к обычному мастеру"
	if activeSpecBundle.profile.RepeatBooking.request(message,d.RequestedService,d).master {t.Fatal("treated level as history")}
	if !activeSpecBundle.profile.RepeatBooking.request("к моему обычному мастеру",d.RequestedService,d).master {t.Fatal("lost personal reference")}
	prev:=botState{Intent:d.Intent,RequestedService:d.RequestedService}
	prev.RequestedMaster="Елена"
	turn:=botRun(ctx,c,scriptedBotModel{decision:d},prev,message,botID(),now,false)
	if len(c.queries)==0 || len(turn.State.Options)==0 || turn.State.RequestedMaster!="" || strings.Contains(turn.Reply,"как зовут") {
		t.Fatal(turn.State.Step,turn.Reply,c.queries)
	}
}

func TestProfileIdentityExcludesUnsafeContext(t *testing.T) {
	const phone = "79990000001"
	d := &dialogIdentity{tenant: 1, db: new(sql.DB), key: dialogKey{"umnico", "1", "2"}, phone: phone, source: "message"}
	ctx := context.WithValue(context.Background(), dialogIdentityKey{}, d)
	if profileOwner(ctx, phone) == nil {
		t.Fatal("lost direct contact")
	}
	for _, invalid := range []func(*dialogIdentity){
		func(v *dialogIdentity) { v.replay = true },
		func(v *dialogIdentity) { v.conflict = true },
		func(v *dialogIdentity) { v.ambiguous = true },
		func(v *dialogIdentity) { v.phone = "" },
		func(v *dialogIdentity) { v.source = "continuation" },
		func(v *dialogIdentity) { v.tenant = 0 },
	} {
		copy := *d
		invalid(&copy)
		if profileOwner(context.WithValue(ctx, dialogIdentityKey{}, &copy), phone) != nil {
			t.Fatal("unsafe identity")
		}
	}
	ctx = context.WithValue(ctx, memoryFactsKey{}, conversationFacts{"OtherRecipient": {Value:"да"}})
	if profileOwner(ctx, phone) != nil {
		t.Fatal("borrowed contact")
	}
}

// Called only by the profile store test on a disposable database.
func checkProfileIdentityDB(t *testing.T, db *sql.DB) {
	t.Helper()
	const phone = "79990000001"
	var tenant int64
	if err := db.QueryRow("INSERT INTO tenants(slug,name) VALUES ('identity-test','Identity') RETURNING id").Scan(&tenant); err != nil {
		t.Fatal(err)
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query, tenant); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO messaging_webhooks VALUES ($1,'umnico','981')")
	exec(`INSERT INTO dialog_profiles(tenant_id,provider,account_id,conversation_id,umnico_customer_id,umnico_phone,phone_updated_at)
		VALUES($1,'umnico','981','982','983','79990000001',now())`)
	ctx := withDialogIdentity(context.Background(), db, credentialStore{}, tenant, dialogKey{"umnico","981","982"}, "", "", false)
	d := ctx.Value(dialogIdentityKey{}).(*dialogIdentity)
	d.source, d.phone = "umnico", phone
	b := yclientsBooking{tenantID: tenant, store: credentialStore{db:db}}
	verify := func(want bool) {
		t.Helper()
		got, account, customer, ok, err := profileIdentity(ctx, phone)
		if err != nil || ok != want || ok && (got != tenant || account != "981" || customer != "983") {
			t.Fatal("profile identity mismatch", ok, err)
		}
	}
	verify(false)
	if ok, err := profileCandidate(ctx, phone); err != nil || !ok {
		t.Fatal("missing initial candidate", err)
	}
	if err := b.checkDialogClient(ctx, 22, 33, phone); err != nil {
		t.Fatal(err)
	}
	verify(true)
	d.replay = true
	replay := context.WithValue(ctx, replayProfileCustomerKey{}, "983")
	if err := b.checkDialogClient(replay, 22, 33, phone); err != nil {
		t.Fatal("rejected verified contact", err)
	}
	if err := b.checkDialogClient(replay, 22, 44, phone); err == nil {
		t.Fatal("accepted conflicting customer link")
	}
	if err := b.checkDialogClient(replay, 23, 55, phone); err != nil {
		t.Fatal("replay needs no prior link", err)
	}
	var links int
	if err := db.QueryRow("SELECT count(*) FROM umnico_client_links WHERE tenant_id=$1", tenant).Scan(&links); err != nil || links != 1 {
		t.Fatal("replay established a persistent link", err)
	}
	d.replay = false
	var confirmed bool
	if err := db.QueryRow("SELECT phone_confirmed_at IS NOT NULL FROM dialog_profiles WHERE tenant_id=$1", tenant).Scan(&confirmed); err != nil || confirmed {
		t.Fatal("passive contact marked confirmed", err)
	}
	d.source = "dialog_history"
	if err := b.checkDialogClient(ctx, 22, 33, phone); err != nil {
		t.Fatal(err)
	}
	if err := b.checkDialogClient(ctx, 22, 44, phone); err == nil {
		t.Fatal("linked a different CRM client")
	}
	verify(true)
	exec("UPDATE dialog_profiles SET umnico_phone='79990000002' WHERE tenant_id=$1")
	verify(false)
	d.phone = "79990000002"
	if ok, err := profileCandidate(ctx, d.phone); err != nil || ok {
		t.Fatal("accepted changed phone despite existing confirmation", err)
	}
	d.phone = phone
	exec("UPDATE dialog_profiles SET umnico_phone='79990000001' WHERE tenant_id=$1")
	exec(`INSERT INTO dialog_profiles(tenant_id,provider,account_id,conversation_id,umnico_customer_id,umnico_phone,phone_updated_at)
		VALUES($1,'umnico','981','984','985','79990000001',now())`)
	verify(false)
}

func TestPhoneBeforeBranch(t *testing.T) {
	now := time.Now()
	lines := []memoryLine{
		{"1", "client", "Во сколько я записана?", now.Add(-15*time.Minute)},
		{"2", "operator", "Подскажите номер телефона и филиал", now.Add(-4*time.Minute)},
		{"3", "client", "8 999 123 45 67", now.Add(-time.Minute)},
		{"4", "client", "На Гоголя.", now},
	}
	ctx := withDialogIdentity(context.Background(), nil, credentialStore{}, 1, dialogKey{Provider:"umnico"}, "", lines[3].Text, true)
	ctx.Value(dialogIdentityKey{}).(*dialogIdentity).lookup = func(context.Context) (string, string) {
		t.Fatal("replay should use the supplied phone before the profile")
		return "", ""
	}
	req := memoryRequest{botID:"test", sandbox:lines}
	memory, err := req.resolve(ctx, new(sandboxMemoryRecorder), &botTurn{CreatedAt:now})
	if err != nil || memory.After["Phone"].Source != "3" || modelFacts(memory.After)["Phone"].Value != "" {
		t.Fatal("missing or exposed contact", err)
	}
	ctx = context.WithValue(ctx, memoryFactsKey{}, memory.After)
	if phone, source := resolveBotPhone(ctx, false); source != "dialog_history" || phone != "79991234567" {
		t.Fatal("failed to resolve split response", source)
	}
	model := scriptedBotModel{decision: botDecision{Intent:"intent_appointment_check", AppointmentRequest:botAppointmentRequest{Mode:"current", Fact:"branch"}}}
	catalog := &identityCatalog{appointmentLookupFixture:&appointmentLookupFixture{appointment:BookingAppointment{BranchID:2,StartAt:now.Add(time.Hour)}}}
	turn := botRun(ctx, catalog, model, botState{}, lines[3].Text, botID(), now, false)
	if turn.State.Step == "appointment_identity" || catalog.calls != 2 || turn.Reply != "Второй" {
		t.Fatal("no CRM lookup after branch",turn.State.Step,catalog.calls)
	}
	memory.After["OtherRecipient"] = memoryFact{Value:"да"}
	if phone, _ := resolveBotPhone(ctx, false); phone != "" {
		t.Fatal("another recipient")
	}
}

func TestRecentDialogPhoneScope(t *testing.T) {
	now := time.Now()
	first := memoryLine{"1","client","8 999 123 45 67",now.Add(-time.Minute)}
	last := memoryLine{"3","client","На Гоголя",now}
	for _, tc := range []struct{ role,text,want string; conflict bool }{
		{"operator","А какой филиал?","79991234567",false},
		{"operator","Ваш номер 79990000000?","",false},
		{"operator","Записала вас!","",false},
		{"client","Здравствуйте! Когда я записана?","",false},
		{"client","Для мамы","",true},
		{"client","79990000000","",true},
		{"client","79990000000 или 79990000001","",true},
		{"client","Ошиблась, правильный номер 79990000000","79990000000",false},
		{"client","2026-12-16 18:30","79991234567",false},
	} {
		got, conflict := recentDialogPhone([]memoryLine{first, {"2",tc.role,tc.text,now}, last})
		if got.Value != tc.want || conflict != tc.conflict {
			t.Fatal("wrong contact scope",tc.role,conflict)
		}
	}
	first.SentAt = now.Add(-2*time.Hour)
	if got, _ := recentDialogPhone([]memoryLine{first,last}); got.Value != "" {
		t.Fatal("expired contact reused")
	}
}

func TestHistoryPhoneSettings(t *testing.T) {
	src := maps.Clone(activeSpecBundle.Sources)
	setSpecTestValue(t,src,routerSpecPath,7,"bot_booking_context","phone_history_minutes")
	setSpecTestValue(t,src,routerSpecPath,"custom","bot_language","patterns","phone_followup")
	b, err := compileSpecBundle(specBundle{Sources:src})
	if err != nil || b.bookingContext.PhoneHistoryMinutes != 7 || !b.language.compiled["phone_followup"].MatchString("custom") {
		t.Fatal("phone policy ignored",err)
	}
	setSpecTestValue(t,src,routerSpecPath,0,"bot_booking_context","phone_history_minutes")
	if _, err := compileSpecBundle(specBundle{Sources:src}); err == nil || !strings.Contains(err.Error(),"phone_history_minutes") {
		t.Fatal(err)
	}
	for _, key := range []string{"phone_followup","phone_correction","phone_other_person","phone_new_request","booking_phone_request","standard_staff_request"} {
		bad := maps.Clone(activeSpecBundle.Sources)
		setSpecTestValue(t,bad,routerSpecPath,"(","bot_language","patterns",key)
		if _, err := compileSpecBundle(specBundle{Sources:bad}); err == nil || !strings.Contains(err.Error(),key) {
			t.Fatal(key,err)
		}
	}
}

func TestAlternatePhoneTemplate(t *testing.T) {
	const key = "appointment_alternate_phone_question"
	src := maps.Clone(activeSpecBundle.Sources)
	src[appointmentSpecPath] = strings.Replace(src[appointmentSpecPath], strings.TrimSpace(botPrompt(key)), "Проверка {phone}", 1)
	prompts, err := loadBotPrompts(src)
	if err != nil || prompts[key] != "Проверка {phone}" {
		t.Fatal(key, err)
	}
	src[appointmentSpecPath] = strings.Replace(src[appointmentSpecPath], "Проверка {phone}", "Проверка", 1)
	if _, err := loadBotPrompts(src); err == nil || !strings.Contains(err.Error(), key) {
		t.Fatal(key, err)
	}
}

func TestUpcomingTemplatesFromSpecs(t *testing.T) {
	original := activeSpecBundle
	t.Cleanup(func() { activeSpecBundle = original })
	src := maps.Clone(original.Sources)
	src[appointmentSpecPath] = strings.Replace(src[appointmentSpecPath], botPrompt("appointment_mask"), "{prefix}...{suffix}", 1)
	bundle, err := compileSpecBundle(specBundle{Sources: src})
	if err != nil {
		t.Fatal(err)
	}
	activeSpecBundle = bundle
	if maskedAppointmentPhone("79991234567") != "999...45 67" {
		t.Fatal("mask not loaded from appointment spec")
	}
	for _, key := range []string{"appointment_mask", "appointment_row", "appointment_matching_row", "appointment_list", "appointment_check_phone", "appointment_difference", "appointment_time_difference"} {
		bad := maps.Clone(src)
		bad[appointmentSpecPath] = strings.Replace(bad[appointmentSpecPath], "  "+key+":", "  removed_"+key+":", 1)
		if _, err := loadBotPrompts(bad); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatal("missing template accepted", key, err)
		}
	}
}

type identityCatalog struct {
	*appointmentLookupFixture
	empty bool
	fail  bool
}

func (a *identityCatalog) GetBranches(context.Context) ([]BookingBranch, error) {
	return []BookingBranch{{ID: 1, Name: "Первый"}, {ID: 2, Name: "Второй"}}, nil
}

func (a *identityCatalog) GetAppointments(_ context.Context, q BookingClientQuery) ([]BookingAppointment, error) {
	a.calls++
	if a.fail {
		return nil, bookingError(BookingUnavailable)
	}
	if q.BranchID != 2 || a.empty || q.Phone != "79991234567" {
		return nil, nil
	}
	return []BookingAppointment{a.appointment}, nil
}

func TestPhoneVisibleOnlyInIdentificationDebug(t *testing.T) {
	for _, debug := range []bool{false, true} {
		turn := botTurn{}
		ctx := context.WithValue(context.Background(), botTraceContextKey{}, &botTrace{turn: &turn, debug: debug})
		ctx = context.WithValue(ctx, botPhoneContextKey{}, "79991234567")
		resolveBotPhone(ctx, false)
		raw, _ := json.Marshal(turn)
		if strings.Contains(string(raw), "79991234567") || (!debug && len(turn.Payloads) != 0) {
			t.Fatal("phone outside debug")
		}
		if debug && (len(turn.Payloads) != 1 || !strings.Contains(turn.Payloads[0].Output, `"Телефон":"79991234567"`)) {
			t.Fatal("missing full phone in debug")
		}
	}
}

func TestDialogIdentityLookup(t *testing.T) {
	now := time.Now()
	model := scriptedBotModel{decision: botDecision{Intent: "intent_appointment_check", AppointmentRequest: botAppointmentRequest{Mode: "current", Fact: "branch"}}}
	for _, tc := range []struct {
		name, source, message string
		empty, fail           bool
		calls                 int
		want                  string
	}{
		{"automatic", "umnico", "Когда запись?", false, false, 2, "Второй"},
		{"confirmed", "confirmed", "Когда запись?", false, false, 2, "Второй"},
		{"missing", "", "Когда запись?", false, false, 0, "ask"},
		{"conflict", "conflict", "Когда запись?", false, false, 0, "ask"},
		{"multiple", "umnico", "79991234567 или 79990000000", false, false, 0, "ask"},
		{"alternate", "umnico", "79991234567", false, false, 2, "Второй"},
		{"empty", "umnico", "Когда запись?", true, false, 2, "ask"},
		{"empty confirmed", "confirmed", "Когда запись?", true, false, 2, "ask"},
		{"failed", "umnico", "Когда запись?", false, true, 1, "handoff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := withDialogIdentity(context.Background(), nil, credentialStore{}, 1, dialogKey{}, "", tc.message, false)
			ctx.Value(dialogIdentityKey{}).(*dialogIdentity).lookup = func(context.Context) (string, string) {
				if tc.name == "alternate" || tc.name == "multiple" {
					t.Fatal("unexpected fallback")
				}
				if tc.source == "" || tc.source == "conflict" {
					return "", tc.source
				}
				return "79991234567", tc.source
			}
			catalog := &identityCatalog{appointmentLookupFixture: &appointmentLookupFixture{appointment: BookingAppointment{BranchID: 2, StartAt: now.Add(time.Hour)}}, empty: tc.empty, fail: tc.fail}
			turn := botRun(ctx, catalog, model, botState{}, tc.message, botID(), now, true)
			if tc.empty && turn.Reply != strings.ReplaceAll(botPrompt("appointment_alternate_phone_question"), "{phone}", "+7 999 *** 45 67") {
				t.Error("expected an alternate phone question after an empty profile lookup")
			}
			got := turn.Reply
			if turn.State.Handoff != nil {
				got = "handoff"
			} else if turn.State.Step == "appointment_identity" {
				got = "ask"
			}
			if got != tc.want || catalog.calls != tc.calls {
				t.Errorf("got %q calls %d", got, catalog.calls)
			}
			raw, _ := json.Marshal(turn)
			if strings.Contains(string(raw), "79991234567") != strings.Contains(tc.message, "79991234567") || strings.Contains(turn.Reply, "79991234567") {
				t.Error("incorrect handling of supplied or profile phone")
			}
		})
	}
}
