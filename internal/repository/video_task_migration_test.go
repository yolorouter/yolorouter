package repository

// The probe-task-row migration: 00061 relaxes video_tasks.api_key_id's
// NOT NULL (a probe belongs to no key) and adds the source /
// served_model / provider_key_id columns, every existing row reading as
// 'relay' with the rest of its fields untouched. SQLite cannot drop a
// column constraint in place, so the twin rebuilds the table — which is
// exactly what this test drives: migrate to the predecessor, put a
// legacy row in, migrate through 00061, and compare the row column by
// column. Only SQLite runs here, because these tests run against files,
// not servers; the postgres twin's statements mirror the same contract.

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/yolorouter/yolorouter/migrations"
	"github.com/yolorouter/yolorouter/pkg/database"
)

// migrateVideoTasksTo drives the embedded migrations up to exactly the
// named version, so a test can stand where a pre-00061 database stands
// and walk the migration in. It shares goose's global setup with
// pkg/database's own runner — the dialect and the embedded FS are set
// here and reset, the same preamble prepareGoose performs.
func migrateVideoTasksTo(t *testing.T, db *sql.DB, version int64) {
	t.Helper()
	if err := goose.SetDialect("sqlite3"); err != nil {
		t.Fatalf("set goose dialect: %v", err)
	}
	goose.SetBaseFS(migrations.SQLiteFS)
	defer goose.SetBaseFS(nil)
	if err := goose.UpTo(db, "sqlite", version); err != nil {
		t.Fatalf("migrate video tasks up to %d: %v", version, err)
	}
}

func newMigrationDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "migration.db"))
	if err != nil {
		t.Fatalf("open migration database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// videoTaskColumnShape is what PRAGMA table_info reports for one column:
// its nullability and its default, the two halves of 00061's contract
// that a copy-based rebuild must preserve.
type videoTaskColumnShape struct {
	name      string
	notnull   bool
	dfltValue sql.NullString
}

func videoTaskColumns(t *testing.T, db *sql.DB) map[string]videoTaskColumnShape {
	t.Helper()
	rows, err := db.Query(`PRAGMA table_info(video_tasks)`)
	if err != nil {
		t.Fatalf("table_info: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]videoTaskColumnShape{}
	for rows.Next() {
		var cid int
		var shape videoTaskColumnShape
		var typ string
		var pk int
		if err := rows.Scan(&cid, &shape.name, &typ, &shape.notnull, &shape.dfltValue, &pk); err != nil {
			t.Fatalf("scan table_info row: %v", err)
		}
		out[shape.name] = shape
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read table_info: %v", err)
	}
	return out
}

// videoTaskNamedIndexes reads PRAGMA index_list and keeps the indexes the
// migrations name — the rebuild swaps the table, and an index that fails
// to come back along with it would silently unindex every key-scoped read.
func videoTaskNamedIndexes(t *testing.T, db *sql.DB) map[string]bool {
	t.Helper()
	rows, err := db.Query(`PRAGMA index_list(video_tasks)`)
	if err != nil {
		t.Fatalf("index_list: %v", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var seq, unique int
		var name, origin string
		var partial int
		if err := rows.Scan(&seq, &name, &unique, &origin, &partial); err != nil {
			t.Fatalf("scan index_list row: %v", err)
		}
		if strings.HasPrefix(name, "sqlite_autoindex") {
			continue
		}
		out[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read index_list: %v", err)
	}
	return out
}

func assertVideoTaskIndexes(t *testing.T, db *sql.DB) {
	t.Helper()
	indexes := videoTaskNamedIndexes(t, db)
	for _, name := range []string{
		"idx_video_tasks_api_key_id",
		"idx_video_tasks_status",
		"idx_video_tasks_expires_at",
		"idx_video_tasks_provider_id",
		"idx_video_tasks_request_id",
	} {
		if !indexes[name] {
			t.Fatalf("video_tasks must carry %s after the rebuild, got %v", name, indexes)
		}
	}
}

// legacyVideoTaskRow is one row standing where a pre-00061 row stands:
// owned by a key, priced, settled. Columns and values are paired slices,
// not a map, so the INSERT's spelling is stable.
func legacyVideoTaskRow() ([]string, []any) {
	names := []string{
		"id", "api_key_id", "model_id", "model_name", "candidate_id", "provider_id",
		"provider_model_name", "provider_task_id", "destination_version", "status",
		"size", "seconds", "result_url", "usage_seconds", "estimated_micros",
		"billed", "billed_micros", "upstream_submitted_at", "created_at", "updated_at",
		"request_id", "pricing_snapshot",
	}
	values := []any{
		"vid_legacy", 7, 3, "wan2.7-t2v", 2, 5,
		"wan2.7-t2v", "task-1", 1, "completed",
		"1280x720", 5, "https://up/v.mp4", 5, 9000,
		1, 8100, "2026-01-01T00:00:00Z", "2026-01-01T00:00:00Z", "2026-01-01T00:01:00Z",
		"req-1", `{"billing_mode":"video","resolution":"720P","unit_price":1.8}`,
	}
	if len(names) != len(values) {
		panic("legacy row fixture columns and values disagree")
	}
	return names, values
}

func insertRow(t *testing.T, db *sql.DB, table string, names []string, values []any) {
	t.Helper()
	placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(names)), ", ")
	stmt := "INSERT INTO " + table + " (" + strings.Join(names, ", ") + ") VALUES (" + placeholders + ")"
	if _, err := db.Exec(stmt, values...); err != nil {
		t.Fatalf("insert %s row: %v", table, err)
	}
}

func TestVideoTaskMigrationRelaxesKeyOwnershipAndAddsSource(t *testing.T) {
	db := newMigrationDB(t)
	migrateVideoTasksTo(t, db, 60)
	names, values := legacyVideoTaskRow()
	insertRow(t, db, "video_tasks", names, values)

	migrateVideoTasksTo(t, db, 61)

	// The column contract: api_key_id relaxed, source NOT NULL with the
	// 'relay' default, the two new nullable columns beside it.
	cols := videoTaskColumns(t, db)
	// The rebuild recreates every index beside the table; a missing one
	// would unindex the reads that lean on it.
	assertVideoTaskIndexes(t, db)
	keyCol, ok := cols["api_key_id"]
	if !ok {
		t.Fatalf("video_tasks must still carry api_key_id")
	}
	if keyCol.notnull {
		t.Fatalf("api_key_id must be nullable after 00061 (probe rows belong to no key)")
	}
	if col, ok := cols["source"]; !ok {
		t.Fatalf("video_tasks must carry source after 00061")
	} else if !col.notnull {
		t.Fatalf("source must stay NOT NULL — every row reads as 'relay', never as nothing")
	} else if col.dfltValue.String != "'relay'" {
		t.Fatalf("source default = %q, want 'relay'", col.dfltValue.String)
	}
	// served_model has no writer yet — the column lands with the row's
	// shape for the pricing change that will read it. provider_key_id is
	// the probe rows' column, and its shape is still "no default": a row
	// that omits the column reads NULL, which is exactly what "nothing
	// recorded yet" means there.
	for _, name := range []string{"served_model", "provider_key_id"} {
		col, ok := cols[name]
		if !ok {
			t.Fatalf("video_tasks must carry %s after 00061", name)
		}
		if col.notnull {
			t.Fatalf("%s must be nullable after 00061", name)
		}
		if col.dfltValue.Valid {
			t.Fatalf("%s must carry no column default, got %q", name, col.dfltValue.String)
		}
	}

	// The legacy row survived the rebuild column for column, and reads as
	// 'relay' — the default's own doing, since the copy writes nothing
	// into the new columns.
	var (
		gotAPIKeyID, gotModelID, gotCandidateID, gotProviderID int64
		gotID, gotModelName, gotStatus, gotSize                string
		gotSeconds, gotUsageSeconds, gotEstimated              int64
		gotBilled, gotBilledMicros                             int64
		gotSource                                              string
		gotServedModel, gotProviderKeyID                       sql.NullString
		gotSnapshot                                            string
	)
	err := db.QueryRow(`SELECT id, api_key_id, model_id, candidate_id, provider_id, model_name, status,
		size, seconds, usage_seconds, estimated_micros, billed, billed_micros,
		source, served_model, provider_key_id, pricing_snapshot
		FROM video_tasks WHERE id = 'vid_legacy'`).
		Scan(&gotID, &gotAPIKeyID, &gotModelID, &gotCandidateID, &gotProviderID, &gotModelName, &gotStatus,
			&gotSize, &gotSeconds, &gotUsageSeconds, &gotEstimated, &gotBilled, &gotBilledMicros,
			&gotSource, &gotServedModel, &gotProviderKeyID, &gotSnapshot)
	if err != nil {
		t.Fatalf("reload legacy row: %v", err)
	}
	if gotID != "vid_legacy" || gotAPIKeyID != 7 || gotModelID != 3 || gotCandidateID != 2 || gotProviderID != 5 {
		t.Fatalf("the legacy row's identity must survive the rebuild, got %s key=%d model=%d cand=%d prov=%d", gotID, gotAPIKeyID, gotModelID, gotCandidateID, gotProviderID)
	}
	if gotModelName != "wan2.7-t2v" || gotStatus != "completed" || gotSize != "1280x720" ||
		gotSeconds != 5 || gotUsageSeconds != 5 || gotEstimated != 9000 || gotBilled != 1 || gotBilledMicros != 8100 {
		t.Fatalf("the legacy row's task facts must survive the rebuild untouched, got %+v", map[string]any{
			"model": gotModelName, "status": gotStatus, "size": gotSize, "seconds": gotSeconds,
			"usage": gotUsageSeconds, "estimated": gotEstimated, "billed": gotBilled, "billed_micros": gotBilledMicros,
		})
	}
	if gotSnapshot != `{"billing_mode":"video","resolution":"720P","unit_price":1.8}` {
		t.Fatalf("the legacy row's snapshot must survive verbatim, got %q", gotSnapshot)
	}
	if gotSource != "relay" {
		t.Fatalf("every row that predates the column reads as 'relay', got %q", gotSource)
	}
	if gotServedModel.Valid || gotProviderKeyID.Valid {
		t.Fatalf("the nullable columns must read NULL on migrated rows, got served_model=%v provider_key_id=%v", gotServedModel, gotProviderKeyID)
	}

	// A probe row inserts with api_key_id NULL and the source it names;
	// a relay row without the column named still reads 'relay'.
	insertRow(t, db, "video_tasks",
		[]string{"id", "api_key_id", "model_id", "candidate_id", "provider_id",
			"provider_model_name", "status", "size", "seconds", "upstream_submitted_at",
			"created_at", "updated_at", "source", "provider_key_id"},
		[]any{"vid_probe", nil, 0, 0, 5, "doubao-seedance-2-0-260128", "pending", "480p", 4,
			"2026-01-02T00:00:00Z", "2026-01-02T00:00:00Z", "2026-01-02T00:00:00Z", "probe", "3456"})
	var probeKey sql.NullInt64
	var probeSource, probeSuffix string
	var probeServed sql.NullString
	if err := db.QueryRow(`SELECT api_key_id, source, served_model, provider_key_id FROM video_tasks WHERE id = 'vid_probe'`).
		Scan(&probeKey, &probeSource, &probeServed, &probeSuffix); err != nil {
		t.Fatalf("reload probe row: %v", err)
	}
	if probeKey.Valid {
		t.Fatalf("a probe row's api_key_id must store NULL, got %d", probeKey.Int64)
	}
	if probeSource != "probe" || probeSuffix != "3456" || probeServed.Valid {
		t.Fatalf("the probe row must read source 'probe', the credential suffix, and no served model, got %s / %s / %v", probeSource, probeSuffix, probeServed)
	}
	insertRow(t, db, "video_tasks",
		[]string{"id", "api_key_id", "model_id", "candidate_id", "provider_id",
			"status", "upstream_submitted_at", "created_at", "updated_at"},
		[]any{"vid_relay_new", 7, 3, 2, 5, "pending",
			"2026-01-02T00:00:00Z", "2026-01-02T00:00:00Z", "2026-01-02T00:00:00Z"})
	var relaySource string
	if err := db.QueryRow(`SELECT source FROM video_tasks WHERE id = 'vid_relay_new'`).Scan(&relaySource); err != nil {
		t.Fatalf("reload relay row: %v", err)
	}
	if relaySource != "relay" {
		t.Fatalf("a relay row omitting the column must read the default, got %q", relaySource)
	}

	// The down rebuild restores the old shape for databases where no
	// probe row ever landed — the downgrade's defined domain. The probe
	// and relay rows this test wrote go first; the next test pins that
	// the down refuses a database that keeps its probe rows.
	if _, err := db.Exec(`DELETE FROM video_tasks WHERE id IN ('vid_probe', 'vid_relay_new')`); err != nil {
		t.Fatalf("clear test rows before the down: %v", err)
	}
	if err := database.RollbackTo(db, "sqlite", migrations.SQLiteFS, "sqlite", 60); err != nil {
		t.Fatalf("roll 00061 back: %v", err)
	}
	cols = videoTaskColumns(t, db)
	assertVideoTaskIndexes(t, db)
	if col, ok := cols["api_key_id"]; ok && !col.notnull {
		t.Fatalf("the down rebuild must restore api_key_id's NOT NULL")
	}
	for _, name := range []string{"source", "served_model", "provider_key_id"} {
		if _, ok := cols[name]; ok {
			t.Fatalf("the down rebuild must drop %s", name)
		}
	}
	var legacyStatus string
	if err := db.QueryRow(`SELECT status FROM video_tasks WHERE id = 'vid_legacy'`).Scan(&legacyStatus); err != nil {
		t.Fatalf("reload legacy row after down: %v", err)
	}
	if legacyStatus != "completed" {
		t.Fatalf("the legacy row must survive the down rebuild too, got %s", legacyStatus)
	}
}

func TestVideoTaskMigrationDownRefusesProbeRows(t *testing.T) {
	// A probe row cannot go back: the old schema cannot represent a task
	// that belongs to no key, so the down's copy fails — the same
	// deliberate stance the rebuild twins' comments state.
	db := newMigrationDB(t)
	migrateVideoTasksTo(t, db, 61)
	insertRow(t, db, "video_tasks",
		[]string{"id", "api_key_id", "model_id", "candidate_id", "provider_id",
			"status", "upstream_submitted_at", "created_at", "updated_at", "source"},
		[]any{"vid_probe", nil, 0, 0, 5, "pending",
			"2026-01-02T00:00:00Z", "2026-01-02T00:00:00Z", "2026-01-02T00:00:00Z", "probe"})
	if err := database.RollbackTo(db, "sqlite", migrations.SQLiteFS, "sqlite", 60); err == nil {
		t.Fatalf("a downgrade carrying a probe row must fail — the old schema cannot hold it")
	}
}
