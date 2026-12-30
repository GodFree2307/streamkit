package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestSettingsPersistAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "settings.db")
	ctx := context.Background()
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Get(ctx, db, "missing"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing key error = %v, want sql.ErrNoRows", err)
	}
	if err := Set(ctx, db, "theme", "light"); err != nil {
		t.Fatal(err)
	}
	if err := Set(ctx, db, "theme", "dark"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	value, err := Get(ctx, db, "theme")
	if err != nil || value != "dark" {
		t.Fatalf("reopened value = %q, %v; want dark", value, err)
	}
}

func schemaVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	return version
}

func assertSchemaTables(t *testing.T, db *sql.DB) {
	t.Helper()
	var count int
	for _, tbl := range []string{"settings", "chat_messages", "chat_screens"} {
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, tbl).Scan(&count); err != nil || count != 1 {
			t.Fatalf("%s table count = %d, err = %v; want 1", tbl, count, err)
		}
	}
	for _, idx := range []string{"idx_chat_messages_timestamp", "idx_chat_messages_login"} {
		if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, idx).Scan(&count); err != nil || count != 1 {
			t.Fatalf("index %s count = %d, err = %v; want 1", idx, count, err)
		}
	}
	var st, s7, sb, sf int
	var scale float64
	if err := db.QueryRow(`SELECT show_twitch_emotes, show_7tv_emotes, show_bttv_emotes, show_ffz_emotes, emote_scale FROM chat_screens LIMIT 1`).Scan(&st, &s7, &sb, &sf, &scale); err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("chat_screens emote columns missing: %v", err)
	}
}

func TestMigrateAppliesIdempotentlyAndRollsBackOnError(t *testing.T) {
	ctx := context.Background()

	// Fresh DB starts at schema version 4 with settings, chat_messages (+ indexes), and chat_screens emote columns.
	db, err := Open(filepath.Join(t.TempDir(), "fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := schemaVersion(t, db); got != 4 {
		t.Fatalf("fresh version = %d, want 4", got)
	}
	assertSchemaTables(t, db)

	// Sequential upgrade from v4 to v6.
	v1ToV6 := append(append([]Migration{}, baseMigrations...),
		Migration{Version: 5, SQL: `CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL)`},
		Migration{Version: 6, SQL: `INSERT INTO notes (body) VALUES ('hello')`},
	)
	if err := Migrate(ctx, db, v1ToV6); err != nil {
		t.Fatalf("upgrade to v6 failed: %v", err)
	}
	if got := schemaVersion(t, db); got != 6 {
		t.Fatalf("upgraded version = %d, want 6", got)
	}

	// Re-running v1..v6 is idempotent and preserves rows without duplicating inserts.
	if err := Migrate(ctx, db, v1ToV6); err != nil {
		t.Fatalf("re-run v6 failed: %v", err)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM notes`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("notes count = %d, err = %v; want 1", count, err)
	}

	// Failed migration rolls back schema version and DDL/DML changes.
	v1ToV7Bad := append(append([]Migration{}, v1ToV6...), Migration{
		Version: 7,
		SQL:     `INSERT INTO notes (body) VALUES ('partial'); INVALID SQL STATEMENT;`,
	})
	if err := Migrate(ctx, db, v1ToV7Bad); err == nil {
		t.Fatal("expected error for invalid v7 SQL")
	}
	if got := schemaVersion(t, db); got != 6 {
		t.Fatalf("version after failed v7 = %d, want 6", got)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM notes`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("notes count after rollback = %d, err = %v; want 1", count, err)
	}

	// Downgrade is rejected.
	if err := Migrate(ctx, db, v1ToV6[:5]); err == nil {
		t.Fatal("expected error when database version is newer than supported migrations")
	}

	// Invalid migration list is rejected.
	for _, bad := range [][]Migration{
		nil,
		{{Version: 2, SQL: `SELECT 1`}},
		{{Version: 1, SQL: `   `}},
	} {
		if err := Migrate(ctx, db, bad); err == nil {
			t.Errorf("expected validation error for migrations %+v", bad)
		}
	}

	// Legacy v0, v1, v2, and v3 databases keep existing rows and bump user_version to 4 on Open.
	for _, initialVersion := range []int{0, 1, 2, 3} {
		legacyPath := filepath.Join(t.TempDir(), "legacy.db")
		legacyDB, err := sql.Open("sqlite", legacyPath)
		if err != nil {
			t.Fatal(err)
		}
		legacyDB.SetMaxOpenConns(1)
		if _, err := legacyDB.Exec(`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL); INSERT INTO settings (key, value) VALUES ('fontSize', '24')`); err != nil {
			legacyDB.Close()
			t.Fatal(err)
		}
		if initialVersion >= 2 {
			if _, err := legacyDB.Exec(baseMigrations[1].SQL); err != nil {
				legacyDB.Close()
				t.Fatal(err)
			}
		}
		if initialVersion >= 3 {
			if _, err := legacyDB.Exec(baseMigrations[2].SQL); err != nil {
				legacyDB.Close()
				t.Fatal(err)
			}
			if _, err := legacyDB.Exec(`INSERT INTO chat_screens (id, name, created_at, updated_at) VALUES ('default', 'Main', '2026-12-30T00:00:00Z', '2026-12-30T00:00:00Z')`); err != nil {
				legacyDB.Close()
				t.Fatal(err)
			}
		}
		if initialVersion > 0 {
			if _, err := legacyDB.Exec(map[int]string{
				1: `PRAGMA user_version = 1`,
				2: `PRAGMA user_version = 2`,
				3: `PRAGMA user_version = 3`,
			}[initialVersion]); err != nil {
				legacyDB.Close()
				t.Fatal(err)
			}
		}
		if got := schemaVersion(t, legacyDB); got != initialVersion {
			legacyDB.Close()
			t.Fatalf("legacy initial version = %d, want %d", got, initialVersion)
		}
		if err := legacyDB.Close(); err != nil {
			t.Fatal(err)
		}
		reopened, err := Open(legacyPath)
		if err != nil {
			t.Fatalf("open v%d DB failed: %v", initialVersion, err)
		}
		if got := schemaVersion(t, reopened); got != 4 {
			reopened.Close()
			t.Fatalf("v%d migrated version = %d, want 4", initialVersion, got)
		}
		if val, err := Get(ctx, reopened, "fontSize"); err != nil || val != "24" {
			reopened.Close()
			t.Fatalf("v%d setting = %q, %v; want 24", initialVersion, val, err)
		}
		if initialVersion >= 3 {
			var st, s7, sb, sf int
			var scale float64
			if err := reopened.QueryRow(`SELECT show_twitch_emotes, show_7tv_emotes, show_bttv_emotes, show_ffz_emotes, emote_scale FROM chat_screens WHERE id = 'default'`).Scan(&st, &s7, &sb, &sf, &scale); err != nil {
				reopened.Close()
				t.Fatalf("v3 row emote defaults scan failed: %v", err)
			}
			if st != 1 || s7 != 1 || sb != 1 || sf != 1 || scale != 1.0 {
				reopened.Close()
				t.Fatalf("v3 row defaults = (%d,%d,%d,%d,%.1f), want (1,1,1,1,1.0)", st, s7, sb, sf, scale)
			}
		}
		assertSchemaTables(t, reopened)
		reopened.Close()
	}
}
