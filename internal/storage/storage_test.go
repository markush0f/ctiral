package storage_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"ctiral/internal/cli"
	"ctiral/internal/config"
	"ctiral/internal/storage"
)

func TestDeployStoreWALAndHistory(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	store, err := storage.OpenDeployStore(filepath.Join(dir, config.HistoryDBFile))
	if err != nil {
		t.Fatalf("OpenDeployStore() error = %v", err)
	}
	defer store.Close()

	id1, err := store.Record("markush0f/app1", "main", strings.Repeat("a", 40), "webhook", "queued")
	if err != nil {
		t.Fatalf("Record 1: %v", err)
	}
	if err := store.MarkRunning(id1); err != nil {
		t.Fatalf("MarkRunning: %v", err)
	}
	if err := store.MarkFinished(id1, nil); err != nil {
		t.Fatalf("MarkFinished ok: %v", err)
	}

	id2, err := store.Record("markush0f/app2", "production", strings.Repeat("b", 40), "api", "queued")
	if err != nil {
		t.Fatalf("Record 2: %v", err)
	}
	if err := store.MarkFinished(id2, errors.New("Podman build: exit status 125")); err != nil {
		t.Fatalf("MarkFinished failed: %v", err)
	}

	all, err := store.List("", 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("List all = (%+v, %v), want 2", all, err)
	}
	if all[0].ID != id2 || all[0].Status != "failed" || !strings.Contains(all[0].Error, "exit status 125") {
		t.Fatalf("latest record = %+v", all[0])
	}
	if all[1].ID != id1 || all[1].Status != "ok" || all[1].FinishedAt == "" {
		t.Fatalf("first record = %+v", all[1])
	}

	onlyApp1, err := store.List("MARKUSH0F/APP1", 10)
	if err != nil || len(onlyApp1) != 1 || onlyApp1[0].ID != id1 {
		t.Fatalf("filtered list = (%+v, %v)", onlyApp1, err)
	}

	var out strings.Builder
	if err := cli.RunHistory(&out, []string{"markush0f/app2"}); err != nil {
		t.Fatalf("RunHistory() error = %v", err)
	}
	if !strings.Contains(out.String(), "markush0f/app2\tproduction\t"+strings.Repeat("b", 12)+"\tapi\tfailed") {
		t.Fatalf("unexpected history output:\n%s", out.String())
	}
}
