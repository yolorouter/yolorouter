package database

import (
	"testing"

	"github.com/yolorouter/yolorouter/migrations"
)

// Migration 00060 adds the video observation and pricing columns: nullable
// usage_ms / usage_tokens on video_tasks, a NOT NULL empty-string-default pricing
// snapshot beside them, and the request_logs pair (usage_ms,
// video_pricing_snapshot). The replay below upgrades a version-59 database
// already carrying one video_tasks row and one request_logs row, so the
// legacy semantics prove themselves on real rows: the upgrade must leave
// the stored rows untouched, reading NULL usage (never observed) and empty
// snapshots (never priced by a snapshot).
func TestMigration00060VideoTokenBillingColumns(t *testing.T) {
	db := newMemoryDB(t)
	if err := RunMigrations(db, "sqlite", migrations.SQLiteFS, "sqlite"); err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}
	if err := RollbackTo(db, "sqlite", migrations.SQLiteFS, "sqlite", 59); err != nil {
		t.Fatalf("RollbackTo(59) to stage pre-migration data failed: %v", err)
	}

	if _, err := db.Exec(`INSERT INTO video_tasks
		(id, api_key_id, model_id, candidate_id, provider_id, seconds, upstream_submitted_at, created_at, updated_at)
		VALUES ('vid_legacy', 1, 1, 1, 1, 5, '2026-01-01 00:00:00', '2026-01-01 00:00:00', '2026-01-01 00:00:00')`); err != nil {
		t.Fatalf("seed legacy video task: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO request_logs
		(request_id, model_name, status_code, created_at)
		VALUES ('req_legacy', 'legacy-model', 200, '2026-01-01 00:00:00')`); err != nil {
		t.Fatalf("seed legacy request log: %v", err)
	}

	if err := RunMigrations(db, "sqlite", migrations.SQLiteFS, "sqlite"); err != nil {
		t.Fatalf("re-applying migrations failed: %v", err)
	}

	columnPresent := func(t *testing.T, table, col string) {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?", table, col).Scan(&n); err != nil {
			t.Fatalf("probe %s.%s: %v", table, col, err)
		}
		if n != 1 {
			t.Fatalf("upgrade left %s.%s missing", table, col)
		}
	}
	for _, col := range []string{"usage_ms", "usage_tokens", "pricing_snapshot"} {
		columnPresent(t, "video_tasks", col)
	}
	for _, col := range []string{"usage_ms", "video_pricing_snapshot"} {
		columnPresent(t, "request_logs", col)
	}

	var usageMS, usageTokens any
	var snapshot string
	if err := db.QueryRow(`SELECT usage_ms, usage_tokens, pricing_snapshot FROM video_tasks WHERE id = 'vid_legacy'`).
		Scan(&usageMS, &usageTokens, &snapshot); err != nil {
		t.Fatalf("read legacy video task: %v", err)
	}
	if usageMS != nil || usageTokens != nil {
		t.Fatalf("legacy video task usage must read NULL, got %v/%v", usageMS, usageTokens)
	}
	if snapshot != "" {
		t.Fatalf("legacy video task snapshot must read empty, got %q", snapshot)
	}

	var logUsageMS any
	var logSnapshot string
	if err := db.QueryRow(`SELECT usage_ms, video_pricing_snapshot FROM request_logs WHERE request_id = 'req_legacy'`).
		Scan(&logUsageMS, &logSnapshot); err != nil {
		t.Fatalf("read legacy request log: %v", err)
	}
	if logUsageMS != nil {
		t.Fatalf("legacy request log usage_ms must read NULL, got %v", logUsageMS)
	}
	if logSnapshot != "" {
		t.Fatalf("legacy request log snapshot must read empty, got %q", logSnapshot)
	}

	// The snapshot columns carry their default on fresh writes too: a row
	// inserted without naming them reads empty, and its usage reads NULL —
	// a brand-new row behaves like a legacy one until its write fills the
	// columns in.
	if _, err := db.Exec(`INSERT INTO video_tasks
		(id, api_key_id, model_id, candidate_id, provider_id, upstream_submitted_at, created_at, updated_at)
		VALUES ('vid_fresh', 1, 1, 1, 1, '2026-01-02 00:00:00', '2026-01-02 00:00:00', '2026-01-02 00:00:00')`); err != nil {
		t.Fatalf("seed fresh video task: %v", err)
	}
	if err := db.QueryRow(`SELECT usage_ms, pricing_snapshot FROM video_tasks WHERE id = 'vid_fresh'`).
		Scan(&usageMS, &snapshot); err != nil {
		t.Fatalf("read fresh video task: %v", err)
	}
	if usageMS != nil || snapshot != "" {
		t.Fatalf("fresh video task must default to NULL usage and empty snapshot, got %v/%q", usageMS, snapshot)
	}

	// A brand-new database builds out with exactly the same columns.
	fresh := newMemoryDB(t)
	if err := RunMigrations(fresh, "sqlite", migrations.SQLiteFS, "sqlite"); err != nil {
		t.Fatalf("fresh RunMigrations failed: %v", err)
	}
	for _, table := range []struct{ name, col string }{
		{"video_tasks", "usage_ms"}, {"video_tasks", "usage_tokens"}, {"video_tasks", "pricing_snapshot"},
		{"request_logs", "usage_ms"}, {"request_logs", "video_pricing_snapshot"},
	} {
		var n int
		if err := fresh.QueryRow("SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?", table.name, table.col).Scan(&n); err != nil {
			t.Fatalf("probe fresh %s.%s: %v", table.name, table.col, err)
		}
		if n != 1 {
			t.Fatalf("a fresh database is missing %s.%s", table.name, table.col)
		}
	}

	// Down drops exactly the five columns.
	if err := RollbackTo(db, "sqlite", migrations.SQLiteFS, "sqlite", 59); err != nil {
		t.Fatalf("RollbackTo(59) after the upgrade failed: %v", err)
	}
	for _, c := range []struct{ table, col string }{
		{"video_tasks", "usage_ms"}, {"video_tasks", "usage_tokens"}, {"video_tasks", "pricing_snapshot"},
		{"request_logs", "usage_ms"}, {"request_logs", "video_pricing_snapshot"},
	} {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = ?", c.table, c.col).Scan(&n); err != nil {
			t.Fatalf("probe %s.%s after down: %v", c.table, c.col, err)
		}
		if n != 0 {
			t.Fatalf("down migration left %s.%s behind", c.table, c.col)
		}
	}
}
