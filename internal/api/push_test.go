package api_test

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ctiral/internal/api"
	"ctiral/internal/config"
	"ctiral/internal/github"
)

func TestPushDeployEndpointWithoutGitHubApp(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := config.SaveState(config.StateFile, config.AppState{
		Repos:    []string{"owner/app"},
		Ports:    map[string]string{"owner/app": "8081:80"},
		Branches: map[string]string{"owner/app": "main"},
		GitToken: "ghp_readonly_test_token",
	}); err != nil {
		t.Fatal(err)
	}

	var gotRepo, gotCommit, gotToken string
	checkout := func(repo, commit, token, dir string) error {
		gotRepo, gotCommit, gotToken = repo, commit, token
		return nil
	}
	podman := func(args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "ps" {
			return []byte(""), nil
		}
		return []byte("cid123\n"), nil
	}

	const apiToken = "0123456789abcdef0123456789abcdef"
	mux := http.NewServeMux()
	api.NewServer(apiToken, github.DefaultClient(), checkout, podman, nil, nil).Register(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	sha := strings.Repeat("a", 40)

	t.Run("rejects unauthorized request", func(t *testing.T) {
		resp, err := http.Post(srv.URL+"/api/projects/owner/app/push", "application/json", bytes.NewBufferString(`{"commit":"`+sha+`","branch":"main"}`))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d; want 401", resp.StatusCode)
		}
	})

	t.Run("ignores non-configured branch", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/projects/owner/app/push", bytes.NewBufferString(`{"commit":"`+sha+`","branch":"dev"}`))
		req.Header.Set("Authorization", "Bearer "+apiToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; want 200", resp.StatusCode)
		}
		if gotCommit != "" {
			t.Fatalf("checkout should not run for ignored branch")
		}
	})

	t.Run("deploys matching branch using GitToken without GitHub App", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/projects/owner/app/push", bytes.NewBufferString(`{"commit":"`+sha+`","branch":"main"}`))
		req.Header.Set("Authorization", "Bearer "+apiToken)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d; want 200", resp.StatusCode)
		}
		if gotRepo != "owner/app" || gotCommit != sha || gotToken != "ghp_readonly_test_token" {
			t.Fatalf("checkout got (%q, %q, %q)", gotRepo, gotCommit, gotToken)
		}
	})
}
