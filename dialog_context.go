package main

import (
	"context"
	"database/sql"
	"strconv"
	"time"
)

// Keep message bodies in the protected trace payload, never in the sync summary.
type dialogContextReport struct {
	Total, Fetched, Added, Updated, Attempts int
	Complete, MemoryLoaded, CacheHit bool
	SyncedAt time.Time
	Recent, Agreements, Preferences, Relevant, Processed int
}

func memoryReport(m memoryResult) *dialogContextReport {
	return &dialogContextReport{
		Total: m.HistoryCount, Recent: len(m.Recent), Processed: m.Processed,
		MemoryLoaded: true, CacheHit: m.Processed == 0,
		Agreements: len(m.Agreements), Preferences: len(m.Preferences), Relevant: len(m.Relevant),
	}
}

func (r *dialogContextReport) sync(s historySyncStats, ok bool) {
	r.Fetched += s.Fetched
	r.Added += s.Added
	r.Updated += s.Updated
	r.Complete = ok && s.Complete
	if !s.SyncedAt.IsZero() {
		r.SyncedAt = s.SyncedAt
	}
}

// A live preview uses a frozen prefix just like replay. Read all rows, including
// older backfills, so a change outside the panel's last page also invalidates it.
func previewPrefix(ctx context.Context, db *sql.DB, tenant int64, key dialogKey, through int64) ([]dialogMessage, error) {
	if through == 0 {
		latest, err := loadDialogMessages(ctx, db, tenant, key, 0, 0)
		if err != nil || !canPreviewDialog(latest) {
			return latest, err
		}
		through, err = strconv.ParseInt(latest[len(latest)-1].Local, 10, 64)
		if err != nil {
			return nil, err
		}
	}
	return queryDialogMessages(ctx, db, tenant, key, 0, 0, through)
}

func samePreviewPrefix(before, after []dialogMessage) bool {
	if len(before) != len(after) {
		return false
	}
	for i, a := range before {
		b := after[i]
		if a.Local != b.Local || a.Timestamp != b.Timestamp || a.Text != b.Text ||
			a.Sender != b.Sender || a.Outgoing != b.Outgoing || a.HasAttachments != b.HasAttachments {
			return false
		}
	}
	return true
}

func logUnsavedEvents(db *sql.DB, tenant int64, turn botTurn) {
	for _, event := range turn.Events {
		if event.LogID == 0 && (event.Result == "error" || ((event.Model != "" || event.Component == "YCLIENTS" || event.Tokens != nil) && event.Result != "ok")) {
			writeTraceAlert(db, tenant, event.Component, event.Result+" · "+event.Reason, caller(0), turn.TraceID)
		}
	}
}
