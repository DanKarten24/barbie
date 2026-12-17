package main

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHistorySyncPreviewRevision(t *testing.T) {
	a := dialogMessage{Local: "89", Outgoing: true, Text: "Записала вас"}
	b := dialogMessage{Local: "7", Text: "На завтра"}
	original := []dialogMessage{a,b}
	if !samePreviewPrefix(original, []dialogMessage{a,b}) {
		t.Fatal("unchanged prefix rejected")
	}
	for _, rows := range [][]dialogMessage{
		{b}, {a,b,a}, {a,b,b}, {b,a}, {{Local:"89", Outgoing:true, Text:"отмена"},b},
	} {
		if samePreviewPrefix(original, rows) {
			t.Fatal("stale answer")
		}
	}
}

func TestHistorySyncDebugSummary(t *testing.T) {
	r := memoryReport(memoryResult{HistoryCount: 45, Recent: make([]dialogPreviewLine,40)})
	r.sync(historySyncStats{Complete:true, Fetched:45, Added:43, SyncedAt:time.Now()}, true)
	r.sync(historySyncStats{Fetched:2}, false)
	if r.Complete || r.Fetched != 47 || r.SyncedAt.IsZero() {
		t.Fatal(r)
	}
	for _, debug := range []bool{false,true} {
		w := httptest.NewRecorder()
		page := dialogPreviewPage{Debug:debug, Turn:botTurn{TraceID:"example",HistoryContext:r}}
		if err := panelTemplates.ExecuteTemplate(w,"dialog-preview",page); err != nil {
			t.Fatal(err)
		}
		body := w.Body.String()
		if !strings.Contains(body,"История загружена частично") || strings.Contains(body,"История и контекст") != debug ||
			debug && (!strings.Contains(body,"Использован снимок памяти") || !strings.Contains(body,"добавлено — 43")) {
			t.Fatal("unexpected sync report",debug)
		}
	}
}
