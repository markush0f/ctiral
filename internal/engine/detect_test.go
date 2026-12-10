package engine_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ctiral/internal/config"
	"ctiral/internal/engine"
	"ctiral/internal/runtime/docker"
	"ctiral/internal/storage"
)

func TestEnsureContainerfile(t *testing.T) {
	write := func(t *testing.T, dir, rel, content string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("keeps existing Dockerfile", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "Dockerfile", "FROM scratch\n")
		write(t, dir, "index.html", "<h1>hi</h1>")
		stack, gen, err := engine.EnsureContainerfile(dir)
		if err != nil || gen || stack != "" {
			t.Fatalf("got (%q, %v, %v), want (\"\", false, nil)", stack, gen, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "Containerfile")); !os.IsNotExist(err) {
			t.Fatal("must not create Containerfile when Dockerfile exists")
		}
	})

	t.Run("detects go root and cmd", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "go.mod", "module example.com/app\n")
		write(t, dir, "cmd/api/main.go", "package main\nfunc main(){}\n")
		stack, gen, err := engine.EnsureContainerfile(dir)
		if err != nil || !gen || stack != "go" {
			t.Fatalf("got (%q, %v, %v), want (go, true, nil)", stack, gen, err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "Containerfile"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "go build -o /out/app ./cmd/api") {
			t.Fatalf("unexpected go Containerfile:\n%s", data)
		}
	})

	t.Run("detects node with lockfile build and start", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "package.json", `{"scripts":{"build":"tsc","start":"node dist/index.js"}}`)
		write(t, dir, "package-lock.json", `{}`)
		stack, gen, err := engine.EnsureContainerfile(dir)
		if err != nil || !gen || stack != "node" {
			t.Fatalf("got (%q, %v, %v), want (node, true, nil)", stack, gen, err)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "Containerfile"))
		s := string(data)
		if !strings.Contains(s, "RUN npm ci") || !strings.Contains(s, "RUN npm run build") || !strings.Contains(s, `CMD ["npm", "start"]`) {
			t.Fatalf("unexpected node Containerfile:\n%s", s)
		}
	})

	t.Run("rejects unsafe node main entrypoint", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "package.json", `{"main":"../evil.js\nRUN id"}`)
		stack, gen, err := engine.EnsureContainerfile(dir)
		if err != nil || !gen || stack != "node" {
			t.Fatalf("got (%q, %v, %v)", stack, gen, err)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "Containerfile"))
		if strings.Contains(string(data), "evil.js") || !strings.Contains(string(data), `CMD ["node", "index.js"]`) {
			t.Fatalf("unsafe main was not sanitized:\n%s", data)
		}
	})

	t.Run("detects python requirements and app.py", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "requirements.txt", "flask\n")
		write(t, dir, "app.py", "print('ok')\n")
		stack, gen, err := engine.EnsureContainerfile(dir)
		if err != nil || !gen || stack != "python" {
			t.Fatalf("got (%q, %v, %v)", stack, gen, err)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "Containerfile"))
		s := string(data)
		if !strings.Contains(s, "pip install --no-cache-dir -r requirements.txt") || !strings.Contains(s, `CMD ["python", "app.py"]`) {
			t.Fatalf("unexpected python Containerfile:\n%s", s)
		}
	})

	t.Run("detects static index.html", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "index.html", "<h1>static</h1>")
		stack, gen, err := engine.EnsureContainerfile(dir)
		if err != nil || !gen || stack != "static" {
			t.Fatalf("got (%q, %v, %v)", stack, gen, err)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "Containerfile"))
		if !strings.Contains(string(data), "docker.io/library/nginx:alpine") {
			t.Fatalf("unexpected static Containerfile:\n%s", data)
		}
	})

	t.Run("unknown dir leaves build untouched", func(t *testing.T) {
		dir := t.TempDir()
		stack, gen, err := engine.EnsureContainerfile(dir)
		if err != nil || gen || stack != "" {
			t.Fatalf("got (%q, %v, %v), want (\"\", false, nil)", stack, gen, err)
		}
	})
}

func TestDeployAutoGeneratesContainerfile(t *testing.T) {
	tmp := t.TempDir()
	store, err := storage.OpenDeployStore(filepath.Join(tmp, config.HistoryDBFile))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	commit := strings.Repeat("e", 40)
	st := config.AppState{
		Repos: []string{"owner/static-site"},
		Ports: map[string]string{"owner/static-site": "18081:80"},
	}
	checkout := func(repo, sha, token, dir string) error {
		return os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>auto</h1>"), 0o644)
	}

	var sawContainerfile bool
	podman := docker.Runner(func(args ...string) ([]byte, error) {
		switch args[0] {
		case "build":
			buildDir := args[len(args)-1]
			if _, err := os.Stat(filepath.Join(buildDir, "Containerfile")); err == nil {
				sawContainerfile = true
			}
			return []byte("built ok\n"), nil
		case "ps":
			return []byte(""), nil
		case "run":
			return []byte(strings.Repeat("f", 64) + "\n"), nil
		default:
			return []byte(""), nil
		}
	})

	recID, _ := store.Record("owner/static-site", "main", commit, "push", "running")
	if err := engine.DeployRepoCommitWithSteps(st, "owner/static-site", commit, 0, nil, checkout, podman, store, recID); err != nil {
		t.Fatalf("DeployRepoCommitWithSteps error = %v", err)
	}
	if !sawContainerfile {
		t.Fatal("expected Containerfile to exist when podman build ran")
	}
	steps, err := store.ListSteps(recID)
	if err != nil || len(steps) != 3 {
		t.Fatalf("steps = (%+v, %v), want 3", steps, err)
	}
	if !strings.Contains(steps[1].Output, "detectado static") {
		t.Fatalf("build step output = %q, want auto-detect notice", steps[1].Output)
	}
}
