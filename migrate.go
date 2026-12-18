package main

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
)

//go:embed migrations/001_tenants.sql
var tenantsMigration string

//go:embed migrations/002_operator_panel.sql
var panelMigration string

//go:embed migrations/003_integration_credentials.sql
var credentialsMigration string

//go:embed migrations/004_messaging_connections.sql
var messagingMigration string

//go:embed migrations/005_incoming_messages.sql
var incomingMessagesMigration string

//go:embed migrations/006_dialog_profiles.sql
var dialogProfilesMigration string

//go:embed migrations/007_messages.sql
var messagesMigration string

//go:embed migrations/008_yclients_branches.sql
var yclientsBranchesMigration string

//go:embed migrations/009_pilot_dialogs.sql
var botDialogsMigration string

//go:embed migrations/010_diagnostics.sql
var diagnosticsMigration string

//go:embed migrations/011_tenant_llm_settings.sql
var llmSettingsMigration string

//go:embed migrations/012_require_llm_provider.sql
var requireLLMProviderMigration string

//go:embed migrations/013_pilot_debug.sql
var botDebugMigration string

//go:embed migrations/014_alerts.sql
var alertsMigration string

//go:embed migrations/015_important.sql
var importantMigration string

//go:embed migrations/016_dialog_phones.sql
var dialogPhonesMigration string

//go:embed migrations/017_conversation_memory.sql
var conversationMemoryMigration string

//go:embed migrations/018_bot_debug_traces.sql
var botDebugTracesMigration string

//go:embed migrations/019_service_popularity.sql
var popularityMigration string

//go:embed migrations/020_judge.sql
var judgeMigration string

//go:embed migrations/021_judge_requests.sql
var judgeRequestsMigration string

//go:embed migrations/022_debug_retention.sql
var debugRetentionMigration string

//go:embed migrations/023_timezones.sql
var timezonesMigration string

//go:embed migrations/024_judge_usage.sql
var judgeUsageMigration string

//go:embed migrations/025_sandbox.sql
var sandboxMigration string

//go:embed migrations/026_history_sync.sql
var historySyncMigration string

//go:embed migrations/027_client_profiles.sql
var clientProfilesMigration string

//go:embed migrations/028_dialog_modes.sql
var dialogModesMigration string

//go:embed migrations/029_chat_names.sql
var chatNamesMigration string

//go:embed migrations/030_chat_queue.sql
var chatQueueMigration string

//go:embed migrations/031_dialog_drafts.sql
var dialogDraftsMigration string

//go:embed migrations/032_manual_outbox.sql
var manualOutboxMigration string

//go:embed migrations/033_manual_sender.sql
var manualSenderMigration string

//go:embed migrations/034_message_files.sql
var messageFilesMigration string

//go:embed migrations/035_chat_handoff.sql
var chatHandoffMigration string

func migrate(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(369719001)"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations (version integer PRIMARY KEY)"); err != nil {
		return err
	}
	for index, migration := range []string{tenantsMigration, panelMigration, credentialsMigration, messagingMigration, incomingMessagesMigration, dialogProfilesMigration, messagesMigration, yclientsBranchesMigration, botDialogsMigration, diagnosticsMigration, llmSettingsMigration, requireLLMProviderMigration, botDebugMigration, alertsMigration, importantMigration, dialogPhonesMigration, conversationMemoryMigration, botDebugTracesMigration, popularityMigration, judgeMigration, judgeRequestsMigration, debugRetentionMigration, timezonesMigration, judgeUsageMigration, sandboxMigration, historySyncMigration, clientProfilesMigration, dialogModesMigration, chatNamesMigration, chatQueueMigration, dialogDraftsMigration, manualOutboxMigration, manualSenderMigration, messageFilesMigration, chatHandoffMigration} {
		version := index + 1
		var applied bool
		err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)", version).Scan(&applied)
		if err != nil {
			return err
		}
		if applied {
			continue
		}
		if _, err := tx.ExecContext(ctx, migration); err != nil {
			return fmt.Errorf("migration %03d: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO schema_migrations (version) VALUES ($1)", version); err != nil {
			return err
		}
	}
	return tx.Commit()
}
