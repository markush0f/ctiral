package engine_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"ctiral/internal/config"
	"ctiral/internal/engine"
	"ctiral/internal/github"
	"ctiral/internal/runtime/docker"
	"ctiral/internal/storage"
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
		{"stop", id},
		{"rename", id, "markush0f-ctiral-prev-" + id[:12]},
		{"run", "--detach", "--restart=unless-stopped", "--name", "markush0f-ctiral", "--label", docker.ManagedLabel, "--publish", "127.0.0.1:8081:80", "--volume", "ctiral-data:/data", "--env-file", envFilePath, "--", image},
		{"rm", "--force", id},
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

func TestPipelineStepsExecutionAndAbort(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.OpenDeployStore(filepath.Join(dir, config.HistoryDBFile))
	if err != nil {
		t.Fatalf("OpenDeployStore: %v", err)
	}
	defer store.Close()

	commit := strings.Repeat("b", 40)
	st := config.AppState{
		Repos: []string{"owner/app"},
		Env:   map[string]map[string]string{"owner/app": {"CI": "true"}},
		Pipelines: map[string][]config.PipelineStep{
			"owner/app": {
				{Name: "test", Image: "golang:1.24", Command: "go test ./..."},
			},
		},
	}
	checkout := func(repo, sha, token, dst string) error { return nil }

	// Happy path: checkout -> test -> build -> deploy all recorded in order.
	recID, _ := store.Record("owner/app", "main", commit, "webhook", "running")
	var stepRan bool
	podman := docker.Runner(func(args ...string) ([]byte, error) {
		switch {
		case len(args) > 1 && args[0] == "run" && args[1] == "--rm":
			stepRan = true
			return []byte("PASS ok\n"), nil
		case args[0] == "build":
			return []byte("built image\n"), nil
		case args[0] == "ps":
			return []byte(""), nil
		case args[0] == "run":
			return []byte(strings.Repeat("a", 64) + "\n"), nil
		default:
			return []byte(""), nil
		}
	})
	if err := engine.DeployRepoCommitWithSteps(st, "owner/app", commit, 0, nil, checkout, podman, store, recID); err != nil {
		t.Fatalf("DeployRepoCommitWithSteps() error = %v", err)
	}
	if !stepRan {
		t.Fatal("expected custom pipeline step to run")
	}
	steps, err := store.ListSteps(recID)
	if err != nil || len(steps) != 4 {
		t.Fatalf("ListSteps = (%+v, %v), want 4 steps", steps, err)
	}
	wantNames := []string{"checkout", "test", "build", "deploy"}
	for i, name := range wantNames {
		if steps[i].Name != name || steps[i].Status != "ok" {
			t.Fatalf("step %d = (%s, %s), want (%s, ok)", i, steps[i].Name, steps[i].Status, name)
		}
	}
	if !strings.Contains(steps[1].Output, "PASS ok") {
		t.Fatalf("test step output = %q, want PASS ok", steps[1].Output)
	}

	// Failing pipeline step aborts before build/deploy.
	failID, _ := store.Record("owner/app", "main", commit, "webhook", "running")
	buildCalled := false
	failPodman := docker.Runner(func(args ...string) ([]byte, error) {
		if args[0] == "build" {
			buildCalled = true
		}
		if len(args) > 1 && args[0] == "run" && args[1] == "--rm" {
			return []byte("FAIL TestFoo\n"), errors.New("exit status 1")
		}
		return nil, nil
	})
	if err := engine.DeployRepoCommitWithSteps(st, "owner/app", commit, 0, nil, checkout, failPodman, store, failID); err == nil {
		t.Fatal("expected pipeline step error")
	}
	if buildCalled {
		t.Fatal("build must not run when a pipeline step fails")
	}
	failSteps, err := store.ListSteps(failID)
	if err != nil || len(failSteps) != 2 || failSteps[1].Status != "failed" || !strings.Contains(failSteps[1].Output, "FAIL TestFoo") {
		t.Fatalf("failSteps = (%+v, %v)", failSteps, err)
	}
}

func TestHealthcheckPassAndAutoRollback(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.OpenDeployStore(filepath.Join(dir, config.HistoryDBFile))
	if err != nil {
		t.Fatalf("OpenDeployStore: %v", err)
	}
	defer store.Close()

	origTimeout, origInterval, origBase := engine.HealthcheckTimeout, engine.HealthcheckInterval, engine.HealthcheckBaseURL
	engine.HealthcheckTimeout = 60 * time.Millisecond
	engine.HealthcheckInterval = 15 * time.Millisecond
	defer func() {
		engine.HealthcheckTimeout = origTimeout
		engine.HealthcheckInterval = origInterval
		engine.HealthcheckBaseURL = origBase
	}()

	status := http.StatusOK
	hcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
	}))
	defer hcSrv.Close()
	engine.HealthcheckBaseURL = hcSrv.URL

	commit := strings.Repeat("c", 40)
	prevImg := "ctiral-owner-app:old111111111"
	st := config.AppState{
		Repos:        []string{"owner/app"},
		Ports:        map[string]string{"owner/app": "8081:80"},
		Healthchecks: map[string]string{"owner/app": "/health"},
	}
	checkout := func(repo, sha, token, dst string) error { return nil }
	id64 := strings.Repeat("d", 64)

	// 1. Failing healthcheck triggers automatic rollback to prevImg and skips image pruning.
	status = http.StatusInternalServerError
	var deployedImages []string
	pruned := false
	podman := docker.Runner(func(args ...string) ([]byte, error) {
		switch args[0] {
		case "build":
			return []byte("built"), nil
		case "ps":
			return []byte(id64 + "\n"), nil
		case "container":
			if strings.Contains(args[3], "ImageName") {
				return []byte(prevImg + "\n"), nil
			}
			return []byte(id64 + " owner-app true\n"), nil
		case "rm":
			return []byte(id64), nil
		case "run":
			deployedImages = append(deployedImages, args[len(args)-1])
			return []byte(id64 + "\n"), nil
		case "images":
			pruned = true
			return []byte(""), nil
		default:
			return []byte(""), nil
		}
	})

	recFail, _ := store.Record("owner/app", "main", commit, "webhook", "running")
	err = engine.DeployRepoCommitWithSteps(st, "owner/app", commit, 0, nil, checkout, podman, store, recFail)
	if err == nil || !strings.Contains(err.Error(), "rollback automático") {
		t.Fatalf("expected rollback error, got %v", err)
	}
	if pruned {
		t.Fatal("must not prune old images when healthcheck fails")
	}
	wantImages := []string{"ctiral-owner-app:" + commit[:12], prevImg}
	if !reflect.DeepEqual(deployedImages, wantImages) {
		t.Fatalf("deployed images = %q, want %q", deployedImages, wantImages)
	}
	steps, _ := store.ListSteps(recFail)
	if len(steps) != 5 || steps[3].Name != "healthcheck" || steps[3].Status != "failed" || steps[4].Name != "rollback" || steps[4].Status != "ok" {
		t.Fatalf("unexpected rollback steps: %+v", steps)
	}

	// 2. Healthy container passes healthcheck and prunes old images.
	status = http.StatusOK
	deployedImages = nil
	pruned = false
	recOK, _ := store.Record("owner/app", "main", commit, "webhook", "running")
	if err := engine.DeployRepoCommitWithSteps(st, "owner/app", commit, 0, nil, checkout, podman, store, recOK); err != nil {
		t.Fatalf("healthy deploy error = %v", err)
	}
	if !pruned {
		t.Fatal("expected old images to be pruned after passing healthcheck")
	}
	okSteps, _ := store.ListSteps(recOK)
	if len(okSteps) != 4 || okSteps[3].Name != "healthcheck" || okSteps[3].Status != "ok" {
		t.Fatalf("unexpected ok steps: %+v", okSteps)
	}
}

func TestResolveProjectCommitWithoutGitHubApp(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	wantSHA := strings.Repeat("a", 40)
	var gotAuth string
	status := http.StatusOK
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(wantSHA))
		} else {
			_, _ = w.Write([]byte("Not Found"))
		}
	}))
	defer ghSrv.Close()

	gh := github.Client{APIBase: ghSrv.URL, HTTP: ghSrv.Client()}

	// 1. Public repo with no GitHub App and no GitToken.
	if err := config.SaveState(config.StateFile, config.AppState{Repos: []string{"owner/pub"}}); err != nil {
		t.Fatal(err)
	}
	_, repo, branch, installID, tok, sha, err := engine.ResolveProjectCommit("owner/pub", gh)
	if err != nil {
		t.Fatalf("public ResolveProjectCommit() error = %v", err)
	}
	if repo != "owner/pub" || branch != "main" || installID != 0 || tok != "" || sha != wantSHA || gotAuth != "" {
		t.Fatalf("unexpected public result: repo=%q branch=%q installID=%d tok=%q sha=%q auth=%q", repo, branch, installID, tok, sha, gotAuth)
	}

	// 2. Private repo with GitToken and no GitHub App.
	if err := config.SaveState(config.StateFile, config.AppState{
		Repos:    []string{"owner/priv"},
		GitToken: "ghp_secret",
	}); err != nil {
		t.Fatal(err)
	}
	_, _, _, installID, tok, sha, err = engine.ResolveProjectCommit("owner/priv", gh)
	if err != nil {
		t.Fatalf("PAT ResolveProjectCommit() error = %v", err)
	}
	if installID != 0 || tok != "ghp_secret" || sha != wantSHA || gotAuth != "Bearer ghp_secret" {
		t.Fatalf("unexpected PAT result: installID=%d tok=%q sha=%q auth=%q", installID, tok, sha, gotAuth)
	}

	// 3. Private repo with no token returning 404 gives actionable hint.
	status = http.StatusNotFound
	if err := config.SaveState(config.StateFile, config.AppState{Repos: []string{"owner/priv"}}); err != nil {
		t.Fatal(err)
	}
	_, _, _, _, _, _, err = engine.ResolveProjectCommit("owner/priv", gh)
	if err == nil || !strings.Contains(err.Error(), "Token Git") {
		t.Fatalf("expected Token Git hint on 404, got %v", err)
	}
}
