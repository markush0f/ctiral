package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ctiral/internal/cli"
)

func TestRunConvertCLI(t *testing.T) {
	dir := t.TempDir()
	composePath := filepath.Join(dir, "docker-compose.yml")
	if err := os.WriteFile(composePath, []byte(`
services:
  web:
    image: nginx:alpine
    ports:
      - "8081:80"
    environment:
      - MODE=prod
`), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("convert docker run string without apply", func(t *testing.T) {
		var out strings.Builder
		called := false
		err := cli.Run(&out, []string{"convert", "docker run -d --name demo -p 8082:80 nginx:alpine"}, func(args ...string) ([]byte, error) {
			called = true
			return nil, nil
		})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if called {
			t.Fatal("podman should not be invoked without --apply")
		}
		if !strings.Contains(out.String(), "podman run --detach") || !strings.Contains(out.String(), "ctiral deploy demo docker.io/library/nginx:alpine 8082:80") {
			t.Fatalf("unexpected output:\n%s", out.String())
		}
	})

	t.Run("convert compose with --apply invokes podman deploy", func(t *testing.T) {
		var out strings.Builder
		var podmanArgs []string
		err := cli.Run(&out, []string{"convert", "--apply", composePath}, func(args ...string) ([]byte, error) {
			podmanArgs = append([]string(nil), args...)
			return []byte("abc123\n"), nil
		})
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		joined := strings.Join(podmanArgs, " ")
		for _, want := range []string{"run --detach", "--name web", "--publish 127.0.0.1:8081:80", "--env-file", "-- docker.io/library/nginx:alpine"} {
			if !strings.Contains(joined, want) {
				t.Errorf("podman args missing %q\ngot: %s", want, joined)
			}
		}
		if !strings.Contains(out.String(), "Desplegado web: abc123") {
			t.Fatalf("unexpected output:\n%s", out.String())
		}
	})

	t.Run("reject empty args", func(t *testing.T) {
		var out strings.Builder
		if err := cli.Run(&out, []string{"convert"}, nil); err == nil {
			t.Fatal("expected usage error")
		}
	})
}
