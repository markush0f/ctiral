package cli_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ctiral/internal/api"
	"ctiral/internal/cli"
	"ctiral/internal/config"
	"ctiral/internal/github"
)

func TestNewAndAddPairingEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}

	dir := t.TempDir()
	t.Chdir(dir)
	clientCfgPath := filepath.Join(dir, "client.json")
	t.Setenv("CTIRAL_CLIENT_CONFIG", clientCfgPath)

	// 1. Start Ctiral backend API server (no GitHub App needed).
	var deployedRepo, deployedCommit string
	checkout := func(repo, commit, token, buildDir string) error {
		deployedRepo, deployedCommit = repo, commit
		return nil
	}
	podman := func(args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "ps" {
			return []byte(""), nil
		}
		return []byte("cid999\n"), nil
	}
	const apiToken = "fedcba9876543210fedcba9876543210"
	mux := http.NewServeMux()
	api.NewServer(apiToken, github.DefaultClient(), checkout, podman, nil, nil).Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// 2. Run `ctiral new` on the VPS side (interactive URL + port + no domain).
	var newOut strings.Builder
	input := strings.NewReader(srv.URL + "\n8081:80\n\n")
	if err := cli.RunNew(&newOut, input, nil); err != nil {
		t.Fatalf("RunNew() error = %v", err)
	}
	var pairingToken string
	for _, field := range strings.Fields(newOut.String()) {
		if config.IsPairingToken(field) {
			pairingToken = field
			break
		}
	}
	if pairingToken == "" {
		t.Fatalf("RunNew() did not output pairing token:\n%s", newOut.String())
	}

	// 3. Initialize a local git repo with an origin remote and one commit.
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}
	runGit("init", "--quiet", "-b", "main")
	runGit("remote", "add", "origin", "git@github.com:owner/miapp.git")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hi\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", "README.md")
	runGit("commit", "--quiet", "-m", "init")

	// 4. Run `ctiral add <CODIGO>` from the project folder.
	var addOut strings.Builder
	if err := cli.RunAdd(&addOut, []string{pairingToken}); err != nil {
		t.Fatalf("RunAdd(pairingToken) error = %v\nout:\n%s", err, addOut.String())
	}
	if !strings.Contains(addOut.String(), "Proyecto owner/miapp vinculado") || !strings.Contains(addOut.String(), "Despliegue inicial completado") {
		t.Fatalf("unexpected RunAdd output:\n%s", addOut.String())
	}

	// Verify VPS registered project + deployed initial commit.
	st, err := config.LoadState(config.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	if !config.ContainsRepo(st.Repos, "owner/miapp") || st.Ports["owner/miapp"] != "8081:80" {
		t.Fatalf("unexpected VPS state: %+v", st)
	}
	if deployedRepo != "owner/miapp" || !config.CommitPattern.MatchString(deployedCommit) {
		t.Fatalf("initial deploy did not run: repo=%q commit=%q", deployedRepo, deployedCommit)
	}

	// Verify local client config & pre-push hook were installed automatically.
	cfg, err := config.LoadClientConfig()
	if err != nil || cfg.URL != srv.URL || cfg.Token != apiToken {
		t.Fatalf("unexpected client config: %+v, err=%v", cfg, err)
	}
	hookBytes, err := os.ReadFile(filepath.Join(dir, ".git", "hooks", "pre-push"))
	if err != nil || !strings.Contains(string(hookBytes), "owner/miapp") {
		t.Fatalf("pre-push hook not installed properly: err=%v content=%q", err, string(hookBytes))
	}

	// 5. Reusing the same pairing code must fail (single-use).
	if err := cli.RunAdd(&addOut, []string{pairingToken}); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("reusing pairing token should fail with 401; got %v", err)
	}
}
