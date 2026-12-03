package engine_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"ctiral/internal/config"
	"ctiral/internal/engine"
	"ctiral/internal/github"
	"ctiral/internal/runtime/docker"
)

func TestGitHubPushWebhook(t *testing.T) {
	secret := []byte("test-secret")
	payload := func(repo, ref string, deleted bool, installID int64) string {
		return fmt.Sprintf(`{"ref":%q,"after":%q,"deleted":%t,"repository":{"full_name":%q},"installation":{"id":%d}}`, ref, strings.Repeat("a", 40), deleted, repo, installID)
	}
	repos := []string{"owner/app1", "owner/app2"}
	branches := map[string]string{"owner/app2": "production"}
	const branch = "refs/heads/main"
	for _, tc := range []struct {
		name, event, body string
		badSignature      bool
		want              int
	}{
		{"registered repo 1", "push", payload("owner/app1", branch, false, 555), false, 202},
		{"registered repo 2 custom branch", "push", payload("owner/app2", "refs/heads/production", false, 555), false, 202},
		{"registered repo 2 ignores main", "push", payload("owner/app2", branch, false, 555), false, 204},
		{"ping", "ping", `{}`, false, 204},
		{"bad signature", "push", payload("owner/app1", branch, false, 555), true, 401},
		{"other branch", "push", payload("owner/app1", "refs/heads/dev", false, 555), false, 204},
		{"unregistered repo", "push", payload("other/repo", branch, false, 555), false, 204},
		{"branch deleted", "push", payload("owner/app1", branch, true, 555), false, 204},
		{"malformed", "push", `{`, false, 400},
		{"oversized", "push", strings.Repeat("x", 2<<20+1), false, 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			var gotInstall int64
			handler := github.PushWebhook(repos, branches, secret, func(fullName, ref, commit string, installationID int64) {
				calls++
				gotInstall = installationID
			})
			r := httptest.NewRequest("POST", "/webhooks/github", strings.NewReader(tc.body))
			mac := hmac.New(sha256.New, secret)
			mac.Write([]byte(tc.body))
			if tc.badSignature {
				mac.Write([]byte("tampered"))
			}
			r.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
			r.Header.Set("X-GitHub-Event", tc.event)
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != tc.want {
				t.Fatalf("status = %d, want %d", w.Code, tc.want)
			}
			wantCalls := 0
			if tc.want == 202 {
				wantCalls = 1
			}
			if calls != wantCalls {
				t.Fatalf("onPush calls = %d, want %d", calls, wantCalls)
			}
			if tc.want == 202 && gotInstall != 555 {
				t.Fatalf("installationID = %d, want 555", gotInstall)
			}
		})
	}
}

func TestDeployRepoCommitAndQueue(t *testing.T) {
	id := strings.Repeat("b", 64)
	commit := strings.Repeat("a", 40)
	image := "ctiral-markush0f-ctiral:" + commit[:12]
	st := config.AppState{
		AppID:   99,
		Repos:   []string{"markush0f/ctiral"},
		Ports:   map[string]string{"markush0f/ctiral": "8081:80"},
		Env:     map[string]map[string]string{"markush0f/ctiral": {"API_KEY": "secret"}},
		Volumes: map[string][]string{"markush0f/ctiral": {"ctiral-data:/data"}},
	}
	getToken := func(cur config.AppState, installationID int64) (string, error) {
		return "ghs_tok", nil
	}

	var calls [][]string
	var checkedDir, envFilePath, envContents string
	checkout := func(repo, sha, token, dir string) error {
		checkedDir = dir
		return nil
	}
	podman := docker.Runner(func(args ...string) ([]byte, error) {
		calls = append(calls, args)
		switch args[0] {
		case "ps":
			return []byte(id + "\n"), nil
		case "container":
			return []byte(id + " markush0f-ctiral true\n"), nil
		case "run":
			for i := 0; i < len(args)-1; i++ {
				if args[i] == "--env-file" {
					envFilePath = args[i+1]
					data, err := os.ReadFile(envFilePath)
					if err != nil {
						t.Fatalf("read env file: %v", err)
					}
					envContents = string(data)
				}
			}
			return []byte(id + "\n"), nil
		case "images":
			return []byte("localhost/" + image + "\nlocalhost/ctiral-markush0f-ctiral:000000000000\n"), nil
		default:
			return []byte(id + "\n"), nil
		}
	})
	if err := engine.DeployRepoCommit(st, "markush0f/ctiral", commit, 555, getToken, checkout, podman); err != nil {
		t.Fatalf("DeployRepoCommit() error = %v", err)
	}
	if envContents != "API_KEY=secret\n" {
		t.Fatalf("env file contents = %q", envContents)
	}
	if _, err := os.Stat(envFilePath); !os.IsNotExist(err) {
		t.Fatalf("temp env file %q was not removed", envFilePath)
	}
	want := [][]string{
		{"build", "--tag", image, "--", checkedDir},
		{"ps", "--all", "--no-trunc", "--filter", "name=^markush0f-ctiral$", "--format", "{{.ID}}"},
		{"container", "inspect", "--format", `{{.Id}} {{.Name}} {{index .Config.Labels "io.ctiral.managed"}}`, "--", "markush0f-ctiral"},
		{"rm", "--force", id},
		{"run", "--detach", "--restart=unless-stopped", "--name", "markush0f-ctiral", "--label", docker.ManagedLabel, "--publish", "127.0.0.1:8081:80", "--volume", "ctiral-data:/data", "--env-file", envFilePath, "--", image},
		{"images", "--filter", "reference=ctiral-markush0f-ctiral", "--format", "{{.Repository}}:{{.Tag}}"},
		{"rmi", "localhost/ctiral-markush0f-ctiral:000000000000"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("podman calls = %q, want %q", calls, want)
	}

	// Build failure leaves container untouched.
	failPodman := docker.Runner(func(args ...string) ([]byte, error) {
		return nil, errors.New("build failed")
	})
	if err := engine.DeployRepoCommit(st, "markush0f/ctiral", commit, 555, getToken, checkout, failPodman); err == nil {
		t.Fatal("expected build error")
	}

	// Queue coalesces newer pushes per repo.
	started := make(chan struct{})
	release := make(chan struct{})
	var seen []string
	q := engine.NewDeployQueue(func(repo, sha string, installationID int64) {
		seen = append(seen, sha)
		if len(seen) == 1 {
			close(started)
			<-release
		}
	})
	q.Enqueue("owner/app", "c1", 1)
	<-started
	q.Enqueue("owner/app", "c2", 1)
	q.Enqueue("owner/app", "c3", 1)
	close(release)
	q.Wait()
	if !reflect.DeepEqual(seen, []string{"c1", "c3"}) {
		t.Fatalf("queue seen = %q, want [c1 c3]", seen)
	}
}
