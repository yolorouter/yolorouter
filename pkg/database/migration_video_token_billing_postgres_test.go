package database

import (
	"testing"

	"github.com/yolorouter/yolorouter/migrations"
)

// Postgres twin of TestMigration00060VideoTokenBillingColumns: the BIGINT
// nullable columns and the NOT NULL empty-string-default snapshots only prove
// themselves on this backend — SQLite's loose typing would accept shapes
// Postgres rejects. Gated on TEST_POSTGRES_DSN like the rest of the
// Postgres suite; the seeded shapes and the expected outcomes are the
// legacy-row semantics the sqlite twin asserts.
func TestPostgresMigration00060VideoTokenBillingColumns(t *testing.T) {
	db := newTestPostgresDB(t)
	if err := RunMigrations(db, "postgres", migrations.PostgresFS, "postgres"); err != nil {
		t.Fatalf("RunMigrations failed: %v", err)
	}
	if err := RollbackTo(db, "postgres", migrations.PostgresFS, "postgres", 59); err != nil {
		t.Fatalf("RollbackTo(59) to stage pre-migration data failed: %v", err)
	}

	if _, err := db.Exec(`INSERT INTO video_tasks
		(id, api_key_id, model_id, candidate_id, provider_id, seconds, upstream_submitted_at, created_at, updated_at)
		VALUES ('vid_legacy', 1, 1, 1, 1, 5, '2026-01-01 00:00:00+00', '2026-01-01 00:00:00+00', '2026-01-01 00:00:00+00')`); err != nil {
		t.Fatalf("seed legacy video task: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO request_logs
		(request_id, model_name, status_code, created_at)
		VALUES ('req_legacy', 'legacy-model', 200, '2026-01-01 00:00:00+00')`); err != nil {
		t.Fatalf("seed legacy request log: %v", err)
	}

	if err := RunMigrations(db, "postgres", migrations.PostgresFS, "postgres"); err != nil {
		t.Fatalf("re-applying migrations failed: %v", err)
	}

	columnPresent := func(t *testing.T, table, col string) {
		t.Helper()
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns
			WHERE table_name = $1 AND column_name = $2`, table, col).Scan(&n); err != nil {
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

	if _, err := db.Exec(`INSERT INTO video_tasks
		(id, api_key_id, model_id, candidate_id, provider_id, upstream_submitted_at, created_at, updated_at)
		VALUES ('vid_fresh', 1, 1, 1, 1, '2026-01-02 00:00:00+00', '2026-01-02 00:00:00+00', '2026-01-02 00:00:00+00')`); err != nil {
		t.Fatalf("seed fresh video task: %v", err)
	}
	if err := db.QueryRow(`SELECT usage_ms, pricing_snapshot FROM video_tasks WHERE id = 'vid_fresh'`).
		Scan(&usageMS, &snapshot); err != nil {
		t.Fatalf("read fresh video task: %v", err)
	}
	if usageMS != nil || snapshot != "" {
		t.Fatalf("fresh video task must default to NULL usage and empty snapshot, got %v/%q", usageMS, snapshot)
	}

	// Down drops exactly the five columns.
	if err := RollbackTo(db, "postgres", migrations.PostgresFS, "postgres", 59); err != nil {
		t.Fatalf("RollbackTo(59) after the upgrade failed: %v", err)
	}
	for _, c := range []struct{ table, col string }{
		{"video_tasks", "usage_ms"}, {"video_tasks", "usage_tokens"}, {"video_tasks", "pricing_snapshot"},
		{"request_logs", "usage_ms"}, {"request_logs", "video_pricing_snapshot"},
	} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns
			WHERE table_name = $1 AND column_name = $2`, c.table, c.col).Scan(&n); err != nil {
			t.Fatalf("probe %s.%s after down: %v", c.table, c.col, err)
		}
		if n != 0 {
			t.Fatalf("down migration left %s.%s behind", c.table, c.col)
		}
	}

	// A brand-new database builds out with exactly the same columns — the
	// sqlite twin's fresh-build probe. It runs last because the test
	// helper's reset reuses this one database: dropping the schema wipes
	// every table the probes above read, so the fresh build only starts
	// once nothing else needs them.
	fresh := newTestPostgresDB(t)
	if err := RunMigrations(fresh, "postgres", migrations.PostgresFS, "postgres"); err != nil {
		t.Fatalf("fresh RunMigrations failed: %v", err)
	}
	for _, c := range []struct{ table, col string }{
		{"video_tasks", "usage_ms"}, {"video_tasks", "usage_tokens"}, {"video_tasks", "pricing_snapshot"},
		{"request_logs", "usage_ms"}, {"request_logs", "video_pricing_snapshot"},
	} {
		var n int
		if err := fresh.QueryRow(`SELECT COUNT(*) FROM information_schema.columns
			WHERE table_name = $1 AND column_name = $2`, c.table, c.col).Scan(&n); err != nil {
			t.Fatalf("probe fresh %s.%s: %v", c.table, c.col, err)
		}
		if n != 1 {
			t.Fatalf("a fresh database is missing %s.%s", c.table, c.col)
		}
	}
}
