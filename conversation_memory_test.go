package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMemoryPreservesContactsAndSchedule(t *testing.T) {
	const stamp = "2026-12-16 18:30"
	const phone = "+7 999 123 45 67"
	input := memoryInput{New: []memoryLine{
		{ID: "1", Role: "client", Text: phone + ", me@example.test"},
		{ID: "2", Role: "operator", Text: "+79990000000"},
		{ID: "3", Role: "client", Text: stamp},
	}}
	facts, err := applyMemoryPatch(input, memoryPatch{Set: []memoryChange{{"Schedule", stamp, "3"}}})
	if err != nil || facts["Schedule"].Value != stamp || facts["Phone"].Value != phone ||
		facts["Phone"].Source != "1" || facts["Email"].Value != "me@example.test" || singleBotPhone(stamp) != "" {
		t.Fatal("invalid contact or timestamp handling", err)
	}
}

func TestDailyGreeting(t *testing.T) {
	policy := activeSpecBundle.dailyGreeting
	at := func(hour int) time.Time {
		return time.Date(2026, 12, 14, hour, 0, 0, 0, time.FixedZone("org", 7*3600))
	}
	lines := []memoryLine{
		{"1", "operator", "До встречи!", at(-1)},
		{"2", "client", "здравствуйте", at(12)},
		{"3", "client", "хочу записаться на наращивание ресниц", at(12)},
		{"4", "client", "уголков", at(12)},
	}
	body := strings.ReplaceAll(botPrompt("ask_branch_addresses"), "{addresses}", "Сакко 16, Гоголя 33, Говорова 50/1")
	for hour, want := range map[int]string{0: "Здравствуйте!", 6: "Доброе утро!", 12: "Добрый день!", 18: "Добрый вечер!", 23: "Здравствуйте!"} {
		stamp := firstReplyTime(lines, at(hour+24), false)
		if got := policy.render("Здравствуйте! "+body, stamp); got != want+" "+body {
			t.Fatalf("hour %d: %s", hour, got)
		}
	}
	stamp := firstReplyTime(lines, at(20), true)
	if policy.render(body, stamp) != "Добрый день! "+body || policy.render("", stamp) != "" {
		t.Fatal("replay greeting or empty response")
	}
	lines = append(lines, memoryLine{"5", "operator", body, at(13)}, memoryLine{"6", "client", "Гоголя", at(14)})
	stamp = firstReplyTime(lines, at(20), false)
	if !stamp.IsZero() || policy.render("Добрый вечер! Выберите время.", stamp) != "Выберите время." {
		t.Fatal("repeat greeting")
	}
	if policy.render(body, firstReplyTime(lines, at(24), false)) != "Здравствуйте! "+body {
		t.Fatal("new organization day")
	}
	source := activeSpecBundle.Sources[uxSpecPath]
	var invalid dailyGreetingPolicy
	if invalid.compile(strings.Replace(source, "from_hour: 12", "from_hour: 6", 1)) == nil {
		t.Fatal("duplicate period accepted")
	}
}

func TestGreetingEveryTomskMinute(t *testing.T) {
	r, err := withRequestZones(httptest.NewRequest("GET", "/", nil), "Asia/Tomsk", "Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	zone := organizationLocation(r.Context())
	start := time.Date(2026, 12, 31, 0, 0, 0, 0, zone)
	policy := activeSpecBundle.dailyGreeting
	for minute := 0; minute < 24*60; minute++ {
		local := start.Add(time.Duration(minute) * time.Minute)
		want := "Здравствуйте!"
		switch {
		case minute >= 6*60 && minute < 12*60:
			want = "Доброе утро!"
		case minute >= 12*60 && minute < 18*60:
			want = "Добрый день!"
		case minute >= 18*60 && minute < 23*60:
			want = "Добрый вечер!"
		}
		lines := []memoryLine{{Role: "client", SentAt: local.UTC()}}
		for _, replay := range []bool{false, true} {
			now := local.In(viewerLocation(r))
			if replay {
				now = now.Add(8 * time.Hour)
			}
			at := firstReplyTime(lines, now.In(zone), replay)
			for _, suffix := range []string{"", " Ждём вас!"} {
				if got := policy.render("Добрый день!"+suffix, at); got != want+suffix {
					t.Fatalf("%v replay=%v got %q want %q", local, replay, got, want+suffix)
				}
			}
		}
	}
}

func TestHaircutMemory(t *testing.T) {
	now := time.Now()
	input := memoryInput{ClientName: "Анна", New: []memoryLine{{"1", "client", "Стрижка", now}}}
	named, err := applyMemoryPatch(input, memoryPatch{Set: []memoryChange{{"GenderHint", "женский", "1"}}})
	if err != nil || named["GenderHint"].Source != "name:1" {
		t.Fatal(named, err)
	}
	input = memoryInput{Previous: named, New: []memoryLine{{"2", "client", "Нет, мужская", now}}}
	patch := memoryPatch{Set: []memoryChange{{"Service", "мужская стрижка", "2"}}}
	chosen, err := applyMemoryPatch(input, patch)
	if err != nil || chosen["GenderHint"].Value != "мужской" || chosen["GenderHint"].Source != "haircut:2" {
		t.Fatal(chosen, err)
	}
	patch.Set = append(patch.Set, memoryChange{"OtherRecipient", "да", "2"})
	other, err := applyMemoryPatch(input, patch)
	if err != nil || other["GenderHint"] != named["GenderHint"] {
		t.Fatal(other, err)
	}
	if memoryClientName("+79000000000") != "" || memoryDigests(input.New, false, "Анна")[0] == memoryDigests(input.New, false, "Иван")[0] {
		t.Fatal("profile isolation")
	}
}

func TestSharedMemoryPreferences(t *testing.T) {
	at := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	old := conversationFacts{"Branch": {Value: "Сакко"}, "Service": {Value: "Стрижка и окрашивание"}}
	input := memoryInput{Previous: old, New: []memoryLine{{"1", "operator", "На Гоголя?", at}, {"2", "client", "Да, к Франк О.", at}}}
	next, err := applyMemoryPatch(input, memoryPatch{Set: []memoryChange{{"Branch", "Гоголя", "2"}, {"Master", "Франк О.", "2"}}})
	if err != nil || next["Branch"].Value != "Гоголя" || old["Branch"].Value != "Сакко" || next["Master"].Source != "2" {
		t.Fatal("correction lost")
	}
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, next)
	d := botDecision{}
	memoryDefaults(ctx, &d)
	if d.RequestedService != "Стрижка и окрашивание" || d.RequestedMaster != "Франк О." {
		t.Fatal("lost defaults")
	}
	explicit := botDecision{RequestedService: "маникюр", AnyMaster: true}
	memoryDefaults(ctx, &explicit)
	if explicit.RequestedService != "маникюр" || explicit.RequestedMaster != "" {
		t.Fatal("overrode explicit choice")
	}
	for _, bad := range []memoryChange{{"Service", "маникюр", "1"}, {"Master", "Имя", "99"}, {"Phone", "номер", "2"}} {
		if _, err := applyMemoryPatch(input, memoryPatch{Set: []memoryChange{bad}}); err == nil {
			t.Fatal("invalid source or field")
		}
	}
	cleared, err := applyMemoryPatch(input, memoryPatch{Clear: []string{"Branch"}})
	if err != nil || len(cleared) != 1 {
		t.Fatal("clear")
	}
	reset, err := applyMemoryPatch(input, memoryPatch{Reset: true})
	if err != nil || len(reset) != 0 {
		t.Fatal("reset")
	}
	if !(memoryFact{Value: "2026-12-20", SentAt: at}).current(at.AddDate(0, 0, 1)) || (memoryFact{Value: "завтра", SentAt: at}).current(at.AddDate(0, 0, 2)) {
		t.Fatal("stale schedule")
	}
}

func TestMemoryCacheScopeAndReplay(t *testing.T) {
	r := memoryRequest{tenant: 1, key: dialogKey{"umnico", "1", "2"}}
	other := r
	other.tenant++
	if r.scope() == other.scope() {
		t.Fatal("tenant isolation")
	}
	other = r
	other.key.AccountID = "3"
	if r.scope() == other.scope() {
		t.Fatal("account isolation")
	}
	lines := []memoryLine{{ID: "8", Text: "маникюр"}, {ID: "9", Text: "на завтра"}}
	initial := memoryDigests(lines, false)
	if initial[0] != memoryDigests(lines[:1], false)[0] || initial[0] == initial[1] {
		t.Fatal("replay prefix")
	}
	lines[0].Text = "стрижка"
	if memoryDigests(lines, false)[1] == initial[1] {
		t.Fatal("stale snapshot")
	}
}

func TestSharedMemoryModelCalls(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) < 2 || !strings.Contains(req.Messages[1].Content, "ConversationMemory") || !strings.Contains(req.Messages[1].Content, "стрижка") {
			t.Error("missing memory")
		}
		calls++
		w.Write([]byte(`{"choices":[{"message":{"content":"{\"Text\":\"ok\"}"}}]}`))
	}))
	defer srv.Close()
	m := polzaModel{client: srv.Client(), endpoint: srv.URL}
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, conversationFacts{"Service": {Value: "стрижка"}})
	for _, component := range []string{"Router", "Нормализация", "Conversation UX", "Orchestrator · проверка неоднозначности"} {
		var reply struct{ Text string }
		if _, err := m.complete(ctx, component, "test", "test", struct{}{}, &reply); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 4 {
		t.Fatal("missing component")
	}
}

func TestConversationMemoryDebug(t *testing.T) {
	result := memoryResult{
		Before: conversationFacts{"Branch": {Value: "Сакко"}},
		After:  conversationFacts{"Branch": {Value: "Гоголя", Source: "12"}},
	}
	for _, debug := range []bool{false, true} {
		turn := botTurn{Events: []botEvent{{Component: "conversation-memory"}}}
		trace := botTrace{turn: &turn, debug: debug}
		trace.memory(result)
		if !debug {
			if len(turn.Payloads) != 0 || turn.Events[0].HasChanges {
				t.Fatal("debug data recorded while disabled")
			}
			continue
		}
		p := turn.Payloads[0]
		if !turn.Events[0].HasChanges || !strings.Contains(p.Changes, "Сакко") || !strings.Contains(p.Changes, "Гоголя") || !strings.Contains(p.Output, `"Source":"12"`) {
			t.Fatal("missing memory change or source")
		}
	}
}

type failingMemoryModel struct{ scriptedBotModel }

func (failingMemoryModel) remember(context.Context, memoryInput) (memoryPatch, botUsage, error) {
	panic("invalid cursor must be rejected before inference")
}

func TestMemoryErrorEventWithoutDebug(t *testing.T) {
	ctx := withConversationMemory(context.Background(), memoryRequest{tenant: 1, last: "invalid"})
	model := failingMemoryModel{scriptedBotModel{decision: botDecision{Intent: "intent_booking_create"}}}
	turn := botRun(ctx, botFixture{}, model, botState{}, "Хочу записаться", botID(), time.Now(), false)
	for _, e := range turn.Events {
		if e.Component == "conversation-memory" && e.Result == "error" && e.Detail != "" {
			return
		}
	}
	t.Fatal("missing memory error event")
}

func TestSharedMasterRepeatedAcrossDates(t *testing.T) {
	alts := []BookingAlternative{
		{DateRanges: []BookingDateRange{{"2026-12-20", "2026-12-20"}}, MasterNames: []string{"Франк О."}},
		{DateRanges: []BookingDateRange{{"2026-12-21", "2026-12-21"}}, MasterNames: []string{"Франк О."}},
	}
	d := botDecision{RequestedMaster: "Франк О.", Alternatives: alts}
	ctx := context.WithValue(context.Background(), memoryFactsKey{}, conversationFacts{"Service": {Value: "Стрижка и окрашивание"}})
	memoryDefaults(ctx, &d)
	var state botState
	if err := updateAlternatives(&state, &d, nil); err != nil || len(state.Alternatives) != 2 || d.RequestedMaster != "Франк О." || d.RequestedService == "" {
		t.Fatal("duplicate preference lost the requested dates or service", err)
	}
	d.Alternatives = alts
	d.Alternatives[1].MasterNames = []string{"Другой мастер"}
	memoryDefaults(ctx, &d)
	if err := updateAlternatives(&state, &d, nil); err == nil {
		t.Fatal("conflicting preference silently replaced")
	}
}

func TestClientFirstName(t *testing.T) {
	for label,want:=range map[string]string{
		"TanyaKleynos":"Татьяна","Tanya":"Татьяна","Юлия 🌸":"Юлия","Юлия Иванова":"Юлия",
		"Иванова Юлия":"Юлия","Юлия Александровна":"Юлия","🌷 Елена К.":"Елена","Иван":"Иван",
		"TanyaPhotos":"","TanyaKleynos22":"","Jlapa2709":"","alexivaaa":"","sm.vikos":"","Аня Оля":"",
		"Мама двух принцесс":"","Клиент":"","TanyaBeauty":"","Иванова":"","yuuupiiieee":"","Саша":"",
	} {
		if got:=memoryClientName(label);got!=want {t.Errorf("%q => %q, want %q",label,got,want)}
	}
	at:=time.Date(2026,12,17,14,0,0,0,time.UTC)
	in:=memoryInput{ClientName:"TanyaKleynos",New:[]memoryLine{{"1","client","Можно к Юлии?",at}}}
	facts,err:=applyMemoryPatch(in,memoryPatch{})
	if err!=nil || facts["ClientFirstName"].Value!="Татьяна" || facts["ClientFirstName"].Source!="profile:1" {t.Fatal(facts,err)}
	if _,ok:=modelFacts(facts)["ClientFirstName"];ok {t.Fatal("unexpected name in model context")}
	p:=activeSpecBundle.dailyGreeting
	if got:=p.renderFor("Есть время.",at,facts["ClientFirstName"].Value);got!="Добрый день, Татьяна! Есть время." {t.Fatal(got)}
	if got:=p.renderFor("Есть время.",time.Time{},"Татьяна");got!="Есть время." {t.Fatal(got)}
	if got:=p.renderFor("Есть время.",at,"TanyaKleynos");got!="Добрый день! Есть время." {t.Fatal(got)}
	in.Previous=facts
	in.New=[]memoryLine{{"2","operator","Меня зовут Вера",at},{"3","client","Здравствуйте! Меня зовут Юлия.",at}}
	facts,err=applyMemoryPatch(in,memoryPatch{})
	if err!=nil || facts["ClientFirstName"].Value!="Юлия" || facts["ClientFirstName"].Source!="self:3" {t.Fatal(facts,err)}
	in.Previous=facts
	in.New=[]memoryLine{{"4","client","Запишите дочь Анну",at}}
	facts,err=applyMemoryPatch(in,memoryPatch{Reset:true})
	if err!=nil || facts["ClientFirstName"].Value!="Юлия" {t.Fatal(facts,err)}
}

func TestClientNameSpec(t *testing.T) {
	src:=activeSpecBundle.Sources[uxSpecPath]
	var policy dailyGreetingPolicy
	if err:=policy.compile(strings.Replace(src,"Таня Tanya","Таня Tanja",1));err!=nil || policy.FirstNames.lookup["tanja"]!="Татьяна" {t.Fatal(err)}
	for key, bad:=range map[string]string{
		"aliases":strings.Replace(src,"Таня Tanya","Таня Anna",1),
		"named":strings.Replace(src,"{greeting}, {name}!","{greeting}!",1),
		"joined":strings.Replace(src,"joined: '","joined: '(",1),
	} {
		var invalid dailyGreetingPolicy
		if err:=invalid.compile(bad);err==nil || !strings.Contains(err.Error(),key) {t.Fatal(key,err)}
	}
}

type nameGreetingModel struct {
	scriptedBotModel
	*sandboxMemoryRecorder
}

func TestNameGreetingThroughMemory(t *testing.T) {
	now := time.Date(2026,12,17,13,0,0,0,time.UTC)
	req:=memoryRequest{botID:"test",clientName:"TanyaKleynos",sandbox:[]memoryLine{{"1","client","Хочу записаться",now}}}
	model:=nameGreetingModel{scriptedBotModel{decision:botDecision{Intent:"intent_booking_create"}},new(sandboxMemoryRecorder)}
	run:=func() botTurn {
		return botRun(withConversationMemory(context.Background(),req),botFixture{},model,botState{},"Хочу записаться",botID(),now,false)
	}
	first:=run()
	if !strings.HasPrefix(first.Reply,"Добрый день, Татьяна! ") || len(model.seen)!=1 {t.Fatal(first.Reply)}
	req.sandbox=append(req.sandbox,memoryLine{"2","operator",first.Reply,now},memoryLine{"3","client","Хочу записаться",now})
	if next:=run(); next.Reply=="" || strings.Contains(next.Reply,"Татьяна") {t.Fatal(next.Reply)}
}
