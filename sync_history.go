package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"slices"
	"strings"
	"time"
)

type historySyncStats struct {
	Total, Fetched, Added, Updated int
	Complete                       bool
	SyncedAt                       time.Time
}

// Store only provider IDs and cursors. Signed source capabilities are always
// rediscovered using the current verified account, never cached in PostgreSQL.
type historyPosition struct {
	Channel, ID, Next string
}

type historyRow struct {
	Channel, ID, Sender, Body string
	Sent                      time.Time
	Outgoing, Attachments     bool
	Files                     []chatFile
}

var errHistoryLoop = errors.New("history cursor loop")
var errHistoryUnavailable = errors.New("missing history sources")

// Every pass checks the newest page first. A large backfill continues from its
// last committed cursor if that page still overlaps the previous head.
func fetchHistorySource(ctx context.Context, read confirmationReader, source string, previous historyPosition, full bool) ([]historyRow, historyPosition, error) {
	var rows []historyRow
	var pos historyPosition
	cursor := ""
	visited := map[string]bool{}
	for range 8 {
		if visited[cursor] {
			return nil, previous, errHistoryLoop
		}
		visited[cursor] = true
		page, err := read(ctx, source, cursor)
		if err != nil {
			return nil, previous, err
		}
		overlap := false
		for _, m := range page.Messages {
			at, err := time.Parse(time.RFC3339Nano, m.Timestamp)
			if err != nil || m.ID == "" {
				return nil, previous, errHistoryUnavailable
			}
			if m.ID == previous.ID && m.Channel == previous.Channel {
				overlap = true
			}
			rows = append(rows, historyRow{
				Channel: m.Channel, ID: m.ID, Sender: strings.ReplaceAll(m.Sender, "\x00", ""),
				Body: strings.ReplaceAll(m.Text, "\x00", ""), Sent: at, Outgoing: m.Outgoing, Attachments: m.HasAttachments, Files: m.files,
			})
		}
		if cursor == "" && len(rows) > 0 {
			head := slices.MaxFunc(rows, func(a, b historyRow) int { return a.Sent.Compare(b.Sent) })
			pos.Channel, pos.ID = head.Channel, head.ID
		}
		cursor = page.Next
		if cursor != "" && overlap && !full {
			cursor = previous.Next
			previous.ID = ""
		}
		if cursor == "" {
			break
		}
		if visited[cursor] {
			return nil, previous, errHistoryLoop
		}
	}
	pos.Next = cursor
	return rows, pos, nil
}

var syncHistorySeed = maphash.MakeSeed()
var syncHistoryLocks = func() [128]chan struct{} {
	var locks [128]chan struct{}
	for i := range locks {
		locks[i] = make(chan struct{}, 1)
	}
	return locks
}()

func syncDialogHistory(ctx context.Context, db *sql.DB, credentials credentialStore, tenant int64, key dialogKey) (historySyncStats, error) {
	read := func(ctx context.Context, source, cursor string) (historyPage, error) {
		return readProviderHistory(ctx, credentials, tenant, key, source, cursor)
	}
	return refreshHistory(ctx, db, tenant, key, read)
}

func refreshHistory(ctx context.Context, db *sql.DB, tenant int64, key dialogKey, read confirmationReader) (stats historySyncStats, err error) {
	if key.Provider != "umnico" {
		return stats, nil
	}
	stage := "lock"
	defer func() {
		if err != nil {
			stats.Complete = false
			trace, _ := ctx.Value(bookingTraceKey{}).(string)
			detail := "Синхронизация переписки (" + stage + ") · " + safeCause(err)
			writeTraceAlert(db, tenant, "Umnico", detail, caller(1), trace)
		}
	}()
	lockKey := fmt.Sprintf("%d/%s/%s/%s", tenant, key.Provider, key.AccountID, key.ConversationID)
	lock := syncHistoryLocks[maphash.String(syncHistorySeed, lockKey)%uint64(len(syncHistoryLocks))]
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	case <-ctx.Done():
		return stats, ctx.Err()
	}
	stage = "read_checkpoint"
	var raw []byte
	var synced, lastFull sql.NullTime
	err = db.QueryRowContext(ctx, `SELECT history_sources, history_synced_at, history_full_at,
		(SELECT count(*) FROM messages WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4)
		FROM dialog_profiles WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4`,
		tenant, key.Provider, key.AccountID, key.ConversationID).Scan(&raw, &synced, &lastFull, &stats.Total)
	if err != nil {
		return stats, err
	}
	stats.SyncedAt = synced.Time
	var previous map[string]historyPosition
	if err := json.Unmarshal(raw, &previous); err != nil {
		return stats, err
	}
	stage = "discover_sources"
	discovery, err := read(ctx, "", "")
	if err != nil {
		return stats, err
	}
	if len(discovery.Sources) == 0 {
		return stats, errHistoryUnavailable
	}
	stage = "read_pages"
	var batch []historyRow
	positions := map[string]historyPosition{}
	complete := true
	full := time.Since(lastFull.Time) >= 24*time.Hour
	for _, pos := range previous {
		if pos.Next != "" {
			full = false
		}
	}
	for _, source := range discovery.Sources {
		id, _, _ := strings.Cut(source, ".")
		if _, seen := positions[id]; seen {
			continue
		}
		rows, pos, err := fetchHistorySource(ctx, read, source, previous[id], full)
		if err != nil {
			if errors.Is(err, errHistoryLoop) {
				stage = "cursor_loop"
			}
			return stats, err
		}
		stats.Fetched += len(rows)
		positions[id] = pos
		complete = complete && pos.Next == ""
		batch = append(batch, rows...)
	}
	stage = "save_history"
	return saveHistoryBatch(ctx, db, tenant, key, lockKey, stats, batch, positions, complete, full || time.Since(lastFull.Time) >= 24*time.Hour)
}

func saveHistoryBatch(ctx context.Context, db *sql.DB, tenant int64, key dialogKey, lockKey string, stats historySyncStats, rows []historyRow, positions map[string]historyPosition, complete, full bool) (historySyncStats, error) {
	checkpoints, err := json.Marshal(positions)
	if err != nil {
		return stats, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return stats, err
	}
	defer tx.Rollback()
	// Same advisory lock as the webhook. Network reads are outside the transaction.
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", lockKey); err != nil {
		return stats, err
	}
	var added, updated int
	if len(rows) > 0 {
		payload, err := json.Marshal(rows)
		if err != nil {
			return stats, err
		}
		// Prefer a channel already known through webhooks when the same message
		// appears across linked sources. Do not merge on text or sender alone.
		err = tx.QueryRowContext(ctx, `
		WITH candidates AS (
			SELECT DISTINCT ON ("Channel","ID") *
			FROM jsonb_to_recordset($5::jsonb) AS r("Channel" text, "ID" text, "Sender" text, "Body" text,
				"Sent" timestamptz, "Outgoing" boolean, "Attachments" boolean, "Files" jsonb)
			ORDER BY "Channel","ID","Sent" DESC
		), ranked AS (
			SELECT r.*, m.id AS existing,
				row_number() OVER (PARTITION BY r."ID",r."Sent",r."Outgoing",r."Body",r."Attachments"
					ORDER BY m.id NULLS LAST,r."Channel") AS rank
			FROM candidates r
			LEFT JOIN messages m ON m.tenant_id=$1 AND m.provider=$2 AND m.account_id=$3 AND m.conversation_id=$4
				AND m.channel_id=r."Channel" AND m.message_id=r."ID"
		), changed AS (
			INSERT INTO messages (tenant_id,provider,account_id,conversation_id,channel_id,message_id,sender,body,
				has_attachments,sent_at,outgoing,files)
			SELECT $1,$2,$3,$4,"Channel","ID","Sender","Body","Attachments","Sent","Outgoing","Files"
			FROM ranked r WHERE rank=1 AND (existing IS NOT NULL OR NOT EXISTS (
				SELECT 1 FROM messages m WHERE m.tenant_id=$1 AND m.provider=$2 AND m.account_id=$3 AND m.conversation_id=$4
				AND m.message_id=r."ID" AND m.sent_at=r."Sent" AND m.outgoing=r."Outgoing"
				AND m.body=r."Body" AND m.has_attachments=r."Attachments"))
			ORDER BY "Sent","ID","Channel"
			ON CONFLICT (tenant_id,provider,account_id,conversation_id,channel_id,message_id)
			DO UPDATE SET body=excluded.body, files=excluded.files, has_attachments=excluded.has_attachments,
				sender=coalesce(nullif(excluded.sender,''),messages.sender),
				sent_at=excluded.sent_at, outgoing=excluded.outgoing
			WHERE (messages.body,messages.has_attachments,messages.sent_at,messages.outgoing)
				IS DISTINCT FROM (excluded.body,excluded.has_attachments,excluded.sent_at,excluded.outgoing)
				OR messages.files IS DISTINCT FROM excluded.files
				OR (excluded.sender<>'' AND messages.sender<>excluded.sender)
			RETURNING xmax=0 AS inserted
		) SELECT count(*) FILTER (WHERE inserted),count(*) FILTER (WHERE NOT inserted) FROM changed`,
			tenant, key.Provider, key.AccountID, key.ConversationID, payload).Scan(&added, &updated)
		if err != nil {
			return stats, err
		}
	}
	// A backfill can supersede an active draft, but must never start generation.
	if added+updated > 0 {
		_, err = tx.ExecContext(ctx, `UPDATE dialog_profiles SET draft_status='',draft_token='',draft_trace=''
			WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4 AND draft_status<>''
			AND draft_message IS DISTINCT FROM (SELECT CASE WHEN NOT outgoing THEN id END FROM messages
				WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4 ORDER BY sent_at DESC,id DESC LIMIT 1)`,
			tenant,key.Provider,key.AccountID,key.ConversationID)
		if err != nil {
			return stats, err
		}
	}
	var synced time.Time
	var total int
	err = tx.QueryRowContext(ctx, `UPDATE dialog_profiles SET history_sources=$5::jsonb, history_synced_at=now(),
		history_full_at=CASE WHEN $6 AND $7 THEN now() ELSE history_full_at END,
		history_check_at=now()+CASE WHEN $6 THEN interval '1 hour' ELSE interval '10 seconds' END
		WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4
		RETURNING history_synced_at,(SELECT count(*) FROM messages WHERE tenant_id=$1 AND provider=$2 AND account_id=$3 AND conversation_id=$4)`,
		tenant, key.Provider, key.AccountID, key.ConversationID, checkpoints, complete, full).Scan(&synced, &total)
	if err != nil {
		return stats, err
	}
	if err := tx.Commit(); err != nil {
		return stats, err
	}
	stats.Complete, stats.SyncedAt, stats.Total = complete, synced, total
	stats.Added, stats.Updated = added, updated
	return stats, nil
}

func runHistorySync(ctx context.Context, db *sql.DB, credentials credentialStore) {
	// Process one bounded batch at a time. Claim before accessing Umnico so
	// failed leads back off and cannot starve the remaining queue.
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		var tenant int64
		key := dialogKey{Provider: "umnico"}
		err := db.QueryRowContext(ctx, `
			WITH due AS (
				SELECT p.tenant_id,p.provider,p.account_id,p.conversation_id
				FROM dialog_profiles p JOIN messaging_webhooks w USING (tenant_id,provider,account_id)
				WHERE p.provider='umnico' AND p.history_check_at<=now()
				ORDER BY p.history_check_at,(SELECT m.sent_at FROM messages m
					WHERE m.tenant_id=p.tenant_id AND m.provider=p.provider AND m.account_id=p.account_id
					AND m.conversation_id=p.conversation_id ORDER BY m.sent_at DESC,m.id DESC LIMIT 1) DESC NULLS LAST,
					p.tenant_id,p.conversation_id
				LIMIT 1 FOR UPDATE OF p SKIP LOCKED
			) UPDATE dialog_profiles p SET history_check_at=now()+interval '30 minutes'
			FROM due WHERE p.tenant_id=due.tenant_id AND p.provider=due.provider AND p.account_id=due.account_id
			AND p.conversation_id=due.conversation_id
			RETURNING p.tenant_id,p.account_id,p.conversation_id`).Scan(&tenant, &key.AccountID, &key.ConversationID)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
				recordAlert(db, 0, "Umnico", "Синхронизация переписки (claim_job) · "+safeCause(err))
			}
			continue
		}
		job, cancel := context.WithTimeout(ctx, 90*time.Second)
		_, _ = syncDialogHistory(job, db, credentials, tenant, key)
		cancel()
	}
}
