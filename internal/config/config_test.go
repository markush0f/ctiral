package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"ctiral/internal/config"
)

func TestGlobalDataDirSharedAcrossWorkingDirs(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "ctiral-data")
	t.Setenv("CTIRAL_DATA_DIR", dataDir)

	dirA := t.TempDir()
	dirB := t.TempDir()

	t.Chdir(dirA)
	tokA, err := config.EnsureAPIToken()
	if err != nil {
		t.Fatalf("EnsureAPIToken in dirA: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "state.json")); err != nil {
		t.Fatalf("expected global state.json in %s: %v", dataDir, err)
	}
	if _, err := os.Stat(filepath.Join(dirA, config.StateFile)); !os.IsNotExist(err) {
		t.Fatalf("must not create local .ctiral.json in %s", dirA)
	}

	t.Chdir(dirB)
	tokB, err := config.EnsureAPIToken()
	if err != nil {
		t.Fatalf("EnsureAPIToken in dirB: %v", err)
	}
	if tokA != tokB {
		t.Fatalf("tokens differ across dirs: %q != %q", tokA, tokB)
	}
}
