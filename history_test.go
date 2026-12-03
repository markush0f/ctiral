package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeployStoreWALAndHistory(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	store, err := openDeployStore(filepath.Join(dir, historyDBFile))
	if err != nil {
		t.Fatalf("openDeployStore() error = %v", err)
	}
	defer store.Close()

	var mode string
	if err := store.db.QueryRow("PRAGMA journal_mode;").Scan(&mode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if strings.ToLower(mode) != "wal" {
		t.Fatalf("journal_mode = %q, want wal", mode)
	}

	id1, err := store.record("markush0f/app1", "main", strings.Repeat("a", 40), "webhook", "queued")
	if err != nil {
		t.Fatalf("record 1: %v", err)
	}
	if err := store.markRunning(id1); err != nil {
		t.Fatalf("markRunning: %v", err)
	}
	if err := store.markFinished(id1, nil); err != nil {
		t.Fatalf("markFinished ok: %v", err)
	}

	id2, err := store.record("markush0f/app2", "production", strings.Repeat("b", 40), "api", "queued")
	if err != nil {
		t.Fatalf("record 2: %v", err)
	}
	if err := store.markFinished(id2, errors.New("Podman build: exit status 125")); err != nil {
		t.Fatalf("markFinished failed: %v", err)
	}

	all, err := store.list("", 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("list all = (%+v, %v), want 2", all, err)
	}
	if all[0].ID != id2 || all[0].Status != "failed" || !strings.Contains(all[0].Error, "exit status 125") {
		t.Fatalf("latest record = %+v", all[0])
	}
	if all[1].ID != id1 || all[1].Status != "ok" || all[1].FinishedAt == "" {
		t.Fatalf("first record = %+v", all[1])
	}

	onlyApp1, err := store.list("MARKUSH0F/APP1", 10)
	if err != nil || len(onlyApp1) != 1 || onlyApp1[0].ID != id1 {
		t.Fatalf("filtered list = (%+v, %v)", onlyApp1, err)
	}

	var out strings.Builder
	if err := runHistory(&out, []string{"markush0f/app2"}); err != nil {
		t.Fatalf("runHistory() error = %v", err)
	}
	if !strings.Contains(out.String(), "markush0f/app2\tproduction\t"+strings.Repeat("b", 12)+"\tapi\tfailed") {
		t.Fatalf("unexpected history output:\n%s", out.String())
	}
}
