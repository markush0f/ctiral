package docker

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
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

func TestRedeployRestoresPreviousOnFailure(t *testing.T) {
	id := strings.Repeat("b", 64)
	var calls [][]string
	podman := Runner(func(args ...string) ([]byte, error) {
		calls = append(calls, args)
		switch args[0] {
		case "ps":
			return []byte(id + "\n"), nil
		case "container":
			return []byte(id + " demo true\n"), nil
		case "run":
			return []byte("port busy"), errors.New("exit status 125")
		default:
			return []byte(""), nil
		}
	})

	_, err := podman.Redeploy("demo", "ctiral-demo:new", DeployOptions{Host: 8080, Port: 80})
	if err == nil || !strings.Contains(err.Error(), "contenedor anterior restaurado") {
		t.Fatalf("Redeploy() error = %v, want restored notice", err)
	}
	want := [][]string{
		{"ps", "--all", "--no-trunc", "--filter", "name=^demo$", "--format", "{{.ID}}"},
		{"container", "inspect", "--format", `{{.Id}} {{.Name}} {{index .Config.Labels "io.ctiral.managed"}}`, "--", "demo"},
		{"stop", id},
		{"rename", id, "demo-prev-" + id[:12]},
		{"run", "--detach", "--restart=unless-stopped", "--name", "demo", "--label", ManagedLabel, "--publish", "127.0.0.1:8080:80", "--", "ctiral-demo:new"},
		{"rm", "--force", "demo"},
		{"rename", id, "demo"},
		{"start", id},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls =\n%q\nwant:\n%q", calls, want)
	}
}
