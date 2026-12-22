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
