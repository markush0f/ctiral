package docker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteFallbackRegistriesConf(t *testing.T) {
	missingUserConf := filepath.Join(t.TempDir(), "missing.conf")

	// Creates temp config for image-pulling commands.
	for _, subcmd := range []string{"build", "run", "pull"} {
		path, err := writeFallbackRegistriesConf(subcmd, "", missingUserConf)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", subcmd, err)
		}
		if path == "" {
			t.Fatalf("%s: expected temp config path", subcmd)
		}
		data, err := os.ReadFile(path)
		os.Remove(path)
		if err != nil {
			t.Fatalf("%s: read temp config: %v", subcmd, err)
		}
		if !strings.Contains(string(data), `short-name-mode = "permissive"`) || !strings.Contains(string(data), `"docker.io"`) {
			t.Fatalf("%s: unexpected content: %q", subcmd, string(data))
		}
	}

	// Skips non-pull commands.
	if path, err := writeFallbackRegistriesConf("ps", "", missingUserConf); err != nil || path != "" {
		t.Fatalf("ps: expected empty path, got %q, %v", path, err)
	}

	// Respects CONTAINERS_REGISTRIES_CONF override.
	if path, err := writeFallbackRegistriesConf("build", "/custom/registries.conf", missingUserConf); err != nil || path != "" {
		t.Fatalf("env override: expected empty path, got %q, %v", path, err)
	}

	// Respects existing user registries.conf.
	existingUserConf := filepath.Join(t.TempDir(), "registries.conf")
	if err := os.WriteFile(existingUserConf, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	if path, err := writeFallbackRegistriesConf("build", "", existingUserConf); err != nil || path != "" {
		t.Fatalf("user conf: expected empty path, got %q, %v", path, err)
	}
}
