package database

import (
	"testing"

	"github.com/yolorouter/yolorouter/migrations"
)

// Migration 00064 adds the video callback endpoint column: a nullable
// callback_url on video_tasks. The replay below upgrades a version-63
// database already carrying one video_tasks row, so the legacy semantics
// prove themselves on a real row: the upgrade must leave the stored row
// untouched, reading NULL — the column's own "no callback endpoint was
// asked for" state, never an empty string.
func TestMigration00064VideoCallbackURL(t *testing.T) {
	db := newMemoryDB(t)
	if err := RunMigrations(db, "sqlite", migrations.SQLiteFS, "sqlite"); err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}
	if err := RollbackTo(db, "sqlite", migrations.SQLiteFS, "sqlite", 63); err != nil {
		t.Fatalf("RollbackTo(63) to stage pre-migration data failed: %v", err)
	}

	if _, err := db.Exec(`INSERT INTO video_tasks
		(id, api_key_id, model_id, candidate_id, provider_id, seconds, upstream_submitted_at, created_at, updated_at)
		VALUES ('vid_legacy', 1, 1, 1, 1, 5, '2026-01-01 00:00:00', '2026-01-01 00:00:00', '2026-01-01 00:00:00')`); err != nil {
		t.Fatalf("seed legacy video task: %v", err)
	}

	if err := RunMigrations(db, "sqlite", migrations.SQLiteFS, "sqlite"); err != nil {
		t.Fatalf("re-applying migrations failed: %v", err)
	}

	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?", "video_tasks", "callback_url").Scan(&n); err != nil {
		t.Fatalf("probe video_tasks.callback_url: %v", err)
	}
	if n != 1 {
		t.Fatal("upgrade left video_tasks.callback_url missing")
	}

	var callbackURL any
	if err := db.QueryRow(`SELECT callback_url FROM video_tasks WHERE id = 'vid_legacy'`).Scan(&callbackURL); err != nil {
		t.Fatalf("read legacy video task: %v", err)
	}
	if callbackURL != nil {
		t.Fatalf("legacy video task callback_url must read NULL, got %v", callbackURL)
	}

	// The down must remove the column cleanly, and a re-apply must put it
	// back with the stored rows still reading NULL.
	if err := RollbackTo(db, "sqlite", migrations.SQLiteFS, "sqlite", 63); err != nil {
		t.Fatalf("RollbackTo(63) down failed: %v", err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?", "video_tasks", "callback_url").Scan(&n); err != nil {
		t.Fatalf("probe after down: %v", err)
	}
	if n != 0 {
		t.Fatal("down left video_tasks.callback_url behind")
	}
	if err := RunMigrations(db, "sqlite", migrations.SQLiteFS, "sqlite"); err != nil {
		t.Fatalf("re-apply after down failed: %v", err)
	}
	if err := db.QueryRow(`SELECT callback_url FROM video_tasks WHERE id = 'vid_legacy'`).Scan(&callbackURL); err != nil {
		t.Fatalf("read legacy video task after re-apply: %v", err)
	}
	if callbackURL != nil {
		t.Fatalf("re-applied migration must keep the stored row reading NULL, got %v", callbackURL)
	}
}

// Postgres twin of TestMigration00064VideoCallbackURL: the nullable TEXT
// column and its NULL semantics only prove themselves on this backend —
// SQLite's loose typing would accept shapes Postgres rejects. Gated on
// TEST_POSTGRES_DSN like the rest of the Postgres suite.
func TestPostgresMigration00064VideoCallbackURL(t *testing.T) {
	db := newTestPostgresDB(t)
	if err := RunMigrations(db, "postgres", migrations.PostgresFS, "postgres"); err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}
	if err := RollbackTo(db, "postgres", migrations.PostgresFS, "postgres", 63); err != nil {
		t.Fatalf("RollbackTo(63) to stage pre-migration data failed: %v", err)
	}

	if _, err := db.Exec(`INSERT INTO video_tasks
		(id, api_key_id, model_id, candidate_id, provider_id, seconds, upstream_submitted_at, created_at, updated_at)
		VALUES ('vid_legacy', 1, 1, 1, 1, 5, '2026-01-01 00:00:00+00', '2026-01-01 00:00:00+00', '2026-01-01 00:00:00+00')`); err != nil {
		t.Fatalf("seed legacy video task: %v", err)
	}

	if err := RunMigrations(db, "postgres", migrations.PostgresFS, "postgres"); err != nil {
		t.Fatalf("re-applying migrations failed: %v", err)
	}

	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns
		WHERE table_name = $1 AND column_name = $2`, "video_tasks", "callback_url").Scan(&n); err != nil {
		t.Fatalf("probe video_tasks.callback_url: %v", err)
	}
	if n != 1 {
		t.Fatal("upgrade left video_tasks.callback_url missing")
	}

	var callbackURL any
	if err := db.QueryRow(`SELECT callback_url FROM video_tasks WHERE id = 'vid_legacy'`).Scan(&callbackURL); err != nil {
		t.Fatalf("read legacy video task: %v", err)
	}
	if callbackURL != nil {
		t.Fatalf("legacy video task callback_url must read NULL, got %v", callbackURL)
	}

	if err := RollbackTo(db, "postgres", migrations.PostgresFS, "postgres", 63); err != nil {
		t.Fatalf("RollbackTo(63) down failed: %v", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns
		WHERE table_name = $1 AND column_name = $2`, "video_tasks", "callback_url").Scan(&n); err != nil {
		t.Fatalf("probe after down: %v", err)
	}
	if n != 0 {
		t.Fatal("down left video_tasks.callback_url behind")
	}
	if err := RunMigrations(db, "postgres", migrations.PostgresFS, "postgres"); err != nil {
		t.Fatalf("re-apply after down failed: %v", err)
	}
	if err := db.QueryRow(`SELECT callback_url FROM video_tasks WHERE id = 'vid_legacy'`).Scan(&callbackURL); err != nil {
		t.Fatalf("read legacy video task after re-apply: %v", err)
	}
	if callbackURL != nil {
		t.Fatalf("re-applied migration must keep the stored row reading NULL, got %v", callbackURL)
	}
}
