package cli_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ctiral/internal/cli"
	"ctiral/internal/config"
)

func TestRemoteLoginHookInstallAndNotify(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("CTIRAL_CLIENT_CONFIG", filepath.Join(dir, "client.json"))

	var gotAuth, gotPath, gotBranch, gotCommit string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		var body struct {
			Branch string `json:"branch"`
			Commit string `json:"commit"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotBranch, gotCommit = body.Branch, body.Commit
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"status":"queued","deploy_id":42}`))
	}))
	defer srv.Close()

	var out strings.Builder
	if err := cli.RunRemote(&out, strings.NewReader("secret-token-123456\n"), []string{"login", srv.URL}); err != nil {
		t.Fatalf("remote login error = %v", err)
	}
	// Passing token as CLI argument must be rejected so it never leaks in shell history.
	if err := cli.RunRemote(&out, strings.NewReader(""), []string{"login", srv.URL, "leaked-arg"}); err == nil {
		t.Fatal("expected error when token is passed as CLI argument")
	}

	out.Reset()
	if err := cli.Run(&out, []string{"remote", "status"}, nil); err != nil {
		t.Fatalf("remote status error = %v", err)
	}
	if !strings.Contains(out.String(), srv.URL) || strings.Contains(out.String(), "secret-token-123456") {
		t.Fatalf("remote status should show URL and mask token; got:\n%s", out.String())
	}

	sha := strings.Repeat("b", 40)
	out.Reset()
	if err := cli.Run(&out, []string{"hook", "notify", "owner/app", "main", sha}, nil); err != nil {
		t.Fatalf("hook notify error = %v", err)
	}
	if gotAuth != "Bearer secret-token-123456" || gotPath != "/api/projects/owner/app/push" || gotBranch != "main" || gotCommit != sha {
		t.Fatalf("unexpected request: auth=%q path=%q branch=%q commit=%q", gotAuth, gotPath, gotBranch, gotCommit)
	}
	if !strings.Contains(out.String(), "Despliegue encolado en VPS (#42)") {
		t.Fatalf("unexpected notify output:\n%s", out.String())
	}

	// Test git-token (interactive) and add without GitHub App.
	out.Reset()
	if err := cli.RunGitToken(&out, strings.NewReader("ghp_test123\n"), nil); err != nil {
		t.Fatalf("git-token error = %v", err)
	}
	if err := cli.RunGitToken(&out, strings.NewReader(""), []string{"leaked-arg"}); err == nil {
		t.Fatal("expected error when git-token is passed as CLI argument")
	}
	if err := cli.Run(&out, []string{"add", "owner/app", "8081:80"}, nil); err != nil {
		t.Fatalf("add without GitHub App error = %v", err)
	}
	st, err := config.LoadState(config.StateFile)
	if err != nil || st.GitToken != "ghp_test123" || !config.ContainsRepo(st.Repos, "owner/app") {
		t.Fatalf("unexpected state: %+v, err=%v", st, err)
	}

	// Test hook install inside a real temporary git repo.
	if err := exec.Command("git", "init", "--quiet").Run(); err != nil {
		t.Skip("git not available")
	}
	if err := exec.Command("git", "remote", "add", "origin", "git@github.com:owner/app.git").Run(); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := cli.Run(&out, []string{"hook", "install"}, nil); err != nil {
		t.Fatalf("hook install error = %v", err)
	}
	hookBytes, err := os.ReadFile(filepath.Join(dir, ".git", "hooks", "pre-push"))
	if err != nil {
		t.Fatalf("pre-push hook not created: %v", err)
	}
	hookText := string(hookBytes)
	if !strings.Contains(hookText, "hook notify") || !strings.Contains(hookText, "owner/app") {
		t.Fatalf("unexpected hook content:\n%s", hookText)
	}
	if strings.Contains(hookText, "secret-token-123456") {
		t.Fatal("hook must not embed secret token")
	}
}
