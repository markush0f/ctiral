package main

import (
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestParseGitHubRepo(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		wantErr  bool
	}{
		{"https://github.com/markush0f/ctiral", "markush0f/ctiral", false},
		{"https://github.com/markush0f/ctiral.git", "markush0f/ctiral", false},
		{"https://github.com/markush0f/ctiral/", "markush0f/ctiral", false},
		{"markush0f/ctiral", "markush0f/ctiral", false},
		{"https://gitlab.com/a/b", "", true},
		{"not-a-repo", "", true},
	} {
		got, err := parseGitHubRepo(tc.in)
		if (err != nil) != tc.wantErr || got != tc.want {
			t.Fatalf("parseGitHubRepo(%q) = (%q, %v), want (%q, err=%t)", tc.in, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestManifestSetupFlow(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/app-manifests/code123/conversions" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"id":99,"slug":"ctiral-demo","pem":"-----BEGIN RSA PRIVATE KEY-----\nTEST\n-----END RSA PRIVATE KEY-----","webhook_secret":"0123456789abcdef0123456789abcdef","html_url":"https://github.com/apps/ctiral-demo"}`)
	}))
	defer srv.Close()

	gh := githubClient{webBase: "https://github.com", apiBase: srv.URL, http: srv.Client()}
	var created manifestConversion
	mux := manifestSetupMux("https://deploy.example.com", "ctiral-demo", "csrf123", gh, func(conv manifestConversion) error {
		created = conv
		return saveState(stateFile, appState{
			AppID:         conv.ID,
			AppSlug:       conv.Slug,
			PrivateKeyPEM: conv.PEM,
			WebhookSecret: conv.WebhookSecret,
			PublicURL:     "https://deploy.example.com",
		})
	})

	// Setup page renders manifest POST form to GitHub.
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/github/setup", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "https://github.com/settings/apps/new?state=csrf123") || !strings.Contains(w.Body.String(), "https://deploy.example.com/webhooks/github") {
		t.Fatalf("unexpected setup response: code=%d body=%q", w.Code, w.Body.String())
	}

	// Bad CSRF state is rejected.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/github/callback?code=code123&state=wrong", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad state status = %d, want 400", w.Code)
	}

	// Valid callback exchanges code, saves state with 0600, and redirects to install URL.
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/github/callback?code=code123&state=csrf123", nil))
	if w.Code != http.StatusFound || w.Header().Get("Location") != "https://github.com/apps/ctiral-demo/installations/new" {
		t.Fatalf("callback response: code=%d location=%q", w.Code, w.Header().Get("Location"))
	}
	if created.ID != 99 || created.Slug != "ctiral-demo" {
		t.Fatalf("unexpected conversion: %+v", created)
	}
	info, err := os.Stat(stateFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestInstallationTokenAndJWT(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/app/installations/777/access_tokens" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"token":"ghs_install_tok"}`)
	}))
	defer srv.Close()

	gh := githubClient{webBase: srv.URL, apiBase: srv.URL, http: srv.Client()}
	tok, err := gh.installationToken(42, string(pemBytes), 777)
	if err != nil || tok != "ghs_install_tok" {
		t.Fatalf("installationToken() = (%q, %v), want ghs_install_tok", tok, err)
	}

	jwtText, ok := strings.CutPrefix(gotAuth, "Bearer ")
	if !ok {
		t.Fatalf("Authorization = %q, want Bearer JWT", gotAuth)
	}
	parts := strings.Split(jwtText, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT parts = %d, want 3", len(parts))
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], sig); err != nil {
		t.Fatalf("JWT signature verification failed: %v", err)
	}
}

func TestRunAddProjectsAndRemove(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := saveState(stateFile, appState{
		AppID:         99,
		AppSlug:       "ctiral-demo",
		WebhookSecret: strings.Repeat("s", 40),
		PublicURL:     "https://deploy.example.com",
	}); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	if err := runAdd(&out, []string{"https://github.com/markush0f/ctiral", "8081:80"}); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}
	// Re-adding existing repo updates port.
	out.Reset()
	if err := runAdd(&out, []string{"markush0f/ctiral", "9090:80"}); err != nil {
		t.Fatalf("re-add error = %v", err)
	}
	// Adding a repo without port.
	out.Reset()
	if err := runAdd(&out, []string{"markush0f/other"}); err != nil {
		t.Fatalf("add second repo error = %v", err)
	}

	out.Reset()
	if err := runProjects(&out); err != nil {
		t.Fatalf("runProjects() error = %v", err)
	}
	if !strings.Contains(out.String(), "markush0f/ctiral\tmarkush0f-ctiral\tmain\t9090:80") || !strings.Contains(out.String(), "markush0f/other\tmarkush0f-other\tmain\t-") {
		t.Fatalf("unexpected projects output:\n%s", out.String())
	}

	out.Reset()
	if err := runRemove(&out, []string{"https://github.com/markush0f/ctiral"}); err != nil {
		t.Fatalf("runRemove() error = %v", err)
	}
	st, err := loadState(stateFile)
	if err != nil || len(st.Repos) != 1 || st.Repos[0] != "markush0f/other" || st.Ports["markush0f/ctiral"] != "" {
		t.Fatalf("unexpected state after remove: %+v (err=%v)", st, err)
	}
}

func TestListAccessibleReposAndInteractiveAdd(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/installations":
			if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`[{"id":7}]`))
		case "/app/installations/7/access_tokens":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs_repo_tok"}`))
		case "/installation/repositories":
			if r.Header.Get("Authorization") != "Bearer ghs_repo_tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"repositories":[{"full_name":"markush0f/app1"},{"full_name":"markush0f/app2"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	if err := saveState(stateFile, appState{
		AppID:         99,
		AppSlug:       "ctiral-demo",
		PrivateKeyPEM: pemKey,
		WebhookSecret: strings.Repeat("s", 40),
		Repos:         []string{"markush0f/app1"},
	}); err != nil {
		t.Fatal(err)
	}
	gh := githubClient{apiBase: srv.URL, http: srv.Client()}

	var out strings.Builder
	if err := runRepos(&out, gh); err != nil {
		t.Fatalf("runRepos() error = %v", err)
	}
	wantRepos := "markush0f/app1 [registrado]\nmarkush0f/app2\n"
	if out.String() != wantRepos {
		t.Fatalf("runRepos() = %q, want %q", out.String(), wantRepos)
	}

	out.Reset()
	if err := runAddInteractive(&out, strings.NewReader("2\n8082:80\n"), gh); err != nil {
		t.Fatalf("runAddInteractive() error = %v", err)
	}
	st, err := loadState(stateFile)
	if err != nil {
		t.Fatal(err)
	}
	if !containsRepo(st.Repos, "markush0f/app2") || st.Ports["markush0f/app2"] != "8082:80" {
		t.Fatalf("unexpected state after interactive add: %+v", st)
	}
}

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
			handler := githubPushWebhook(repos, branches, secret, func(fullName, ref, commit string, installationID int64) {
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

func TestDeployRepoCommit(t *testing.T) {
	id := strings.Repeat("b", 64)
	commit := strings.Repeat("a", 40)
	image := "ctiral-markush0f-ctiral:" + commit[:12]
	st := appState{
		AppID:   99,
		Repos:   []string{"markush0f/ctiral"},
		Ports:   map[string]string{"markush0f/ctiral": "8081:80"},
		Env:     map[string]map[string]string{"markush0f/ctiral": {"API_KEY": "secret"}},
		Volumes: map[string][]string{"markush0f/ctiral": {"ctiral-data:/data"}},
	}
	getToken := func(cur appState, installationID int64) (string, error) {
		if installationID != 555 {
			t.Fatalf("installationID = %d, want 555", installationID)
		}
		return "ghs_tok", nil
	}

	t.Run("replace managed container", func(t *testing.T) {
		var calls [][]string
		var checkedDir, envFilePath, envContents string
		checkout := func(repo, sha, token, dir string) error {
			checkedDir = dir
			if repo != "markush0f/ctiral" || sha != commit || token != "ghs_tok" {
				t.Fatalf("unexpected checkout args: %q %q %q", repo, sha, token)
			}
			return nil
		}
		podman := podmanRunner(func(args ...string) ([]byte, error) {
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
		if err := deployRepoCommit(st, "markush0f/ctiral", commit, 555, getToken, checkout, podman); err != nil {
			t.Fatalf("deployRepoCommit() error = %v", err)
		}
		if envContents != "API_KEY=secret\n" {
			t.Fatalf("env file contents = %q, want %q", envContents, "API_KEY=secret\n")
		}
		if _, err := os.Stat(envFilePath); !os.IsNotExist(err) {
			t.Fatalf("temp env file %q was not removed", envFilePath)
		}
		want := [][]string{
			{"build", "--tag", image, "--", checkedDir},
			{"ps", "--all", "--no-trunc", "--filter", "name=^markush0f-ctiral$", "--format", "{{.ID}}"},
			{"container", "inspect", "--format", `{{.Id}} {{.Name}} {{index .Config.Labels "io.ctiral.managed"}}`, "--", "markush0f-ctiral"},
			{"rm", "--force", id},
			{"run", "--detach", "--restart=unless-stopped", "--name", "markush0f-ctiral", "--label", managedLabel, "--publish", "127.0.0.1:8081:80", "--volume", "ctiral-data:/data", "--env-file", envFilePath, "--", image},
			{"images", "--filter", "reference=ctiral-markush0f-ctiral", "--format", "{{.Repository}}:{{.Tag}}"},
			{"rmi", "localhost/ctiral-markush0f-ctiral:000000000000"},
		}
		if !reflect.DeepEqual(calls, want) {
			t.Fatalf("podman calls = %q, want %q", calls, want)
		}
	})

	t.Run("refuse unmanaged container", func(t *testing.T) {
		checkout := func(repo, sha, token, dir string) error { return nil }
		podman := podmanRunner(func(args ...string) ([]byte, error) {
			switch args[0] {
			case "ps":
				return []byte(id + "\n"), nil
			case "container":
				return []byte(id + " markush0f-ctiral \n"), nil
			default:
				return nil, nil
			}
		})
		err := deployRepoCommit(st, "markush0f/ctiral", commit, 555, getToken, checkout, podman)
		if err == nil || !strings.Contains(err.Error(), "no es un contenedor gestionado") {
			t.Fatalf("error = %v, want unmanaged container error", err)
		}
	})

	t.Run("build failure leaves container untouched", func(t *testing.T) {
		var calls [][]string
		checkout := func(repo, sha, token, dir string) error { return nil }
		podman := podmanRunner(func(args ...string) ([]byte, error) {
			calls = append(calls, args)
			return nil, errors.New("build failed")
		})
		if err := deployRepoCommit(st, "markush0f/ctiral", commit, 555, getToken, checkout, podman); err == nil {
			t.Fatal("expected build error")
		}
		if len(calls) != 1 || calls[0][0] != "build" {
			t.Fatalf("expected only build call, got %q", calls)
		}
	})
}

func TestEnvVolumeBranchAndRedeploy(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	if err := saveState(stateFile, appState{
		AppID:         99,
		AppSlug:       "ctiral-demo",
		PrivateKeyPEM: pemKey,
		WebhookSecret: strings.Repeat("s", 40),
		Repos:         []string{"markush0f/app1"},
	}); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	if err := runEnv(&out, []string{"set", "markush0f/app1", "DB_URL=postgres://db"}); err != nil {
		t.Fatalf("env set: %v", err)
	}
	if err := runEnv(&out, []string{"set", "markush0f/app1", "BAD=a\nb"}); err == nil {
		t.Fatal("expected newline env value to fail")
	}
	out.Reset()
	if err := runEnv(&out, []string{"list", "markush0f/app1"}); err != nil || out.String() != "DB_URL\n" {
		t.Fatalf("env list = (%q, %v), want DB_URL", out.String(), err)
	}

	out.Reset()
	if err := runVolume(&out, []string{"add", "markush0f/app1", "appdata:/var/data"}); err != nil {
		t.Fatalf("volume add: %v", err)
	}
	if err := runVolume(&out, []string{"add", "markush0f/app1", "../etc:/data"}); err == nil {
		t.Fatal("expected traversal volume to fail")
	}
	out.Reset()
	if err := runVolume(&out, []string{"list", "markush0f/app1"}); err != nil || out.String() != "appdata:/var/data\n" {
		t.Fatalf("volume list = (%q, %v)", out.String(), err)
	}

	out.Reset()
	if err := runBranch(&out, []string{"markush0f/app1", "production"}); err != nil {
		t.Fatalf("branch: %v", err)
	}
	if err := runBranch(&out, []string{"markush0f/app1", "../bad"}); err == nil {
		t.Fatal("expected invalid branch to fail")
	}

	commit := strings.Repeat("c", 40)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/markush0f/app1/installation":
			_, _ = w.Write([]byte(`{"id":7}`))
		case "/app/installations/7/access_tokens":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs_redeploy_tok"}`))
		case "/repos/markush0f/app1/commits/production":
			_, _ = w.Write([]byte(commit + "\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var gotSHA, gotToken string
	checkout := func(repo, sha, token, dir string) error {
		gotSHA, gotToken = sha, token
		return nil
	}
	podman := podmanRunner(func(args ...string) ([]byte, error) {
		if args[0] == "ps" || args[0] == "images" {
			return nil, nil
		}
		return []byte(strings.Repeat("d", 64) + "\n"), nil
	})
	out.Reset()
	gh := githubClient{apiBase: srv.URL, http: srv.Client()}
	if err := runRedeploy(&out, []string{"markush0f/app1"}, gh, checkout, podman); err != nil {
		t.Fatalf("runRedeploy() error = %v", err)
	}
	if gotSHA != commit || gotToken != "ghs_redeploy_tok" || !strings.Contains(out.String(), "production @ "+commit[:12]) {
		t.Fatalf("unexpected redeploy result: sha=%q tok=%q out=%q", gotSHA, gotToken, out.String())
	}
}

func TestDeployQueueCoalescesPerRepo(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var seen []string

	q := newDeployQueue(func(repo, commit string, installationID int64) {
		seen = append(seen, commit)
		if commit == "c1" {
			close(started)
			<-release
		}
	})

	q.enqueue("owner/app", "c1", 1)
	<-started
	q.enqueue("owner/app", "c2", 1)
	q.enqueue("owner/app", "c3", 1)
	close(release)
	q.wait()

	if !reflect.DeepEqual(seen, []string{"c1", "c3"}) {
		t.Fatalf("deployed commits = %v, want [c1 c3]", seen)
	}
}

func TestDynamicWebhookHandlerReloadsState(t *testing.T) {
	secret := strings.Repeat("x", 40)
	state := appState{WebhookSecret: secret, Repos: []string{"owner/app1"}}
	var pushed []string
	handler := dynamicWebhookHandler(func() (appState, error) {
		return state, nil
	}, func(repo, ref, commit string, installationID int64) {
		pushed = append(pushed, repo)
	})

	send := func(repo string) int {
		body := fmt.Sprintf(`{"ref":"refs/heads/main","after":%q,"deleted":false,"repository":{"full_name":%q},"installation":{"id":1}}`, strings.Repeat("a", 40), repo)
		r := httptest.NewRequest(http.MethodPost, "/webhooks/github", strings.NewReader(body))
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(body))
		r.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		r.Header.Set("X-GitHub-Event", "push")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Code
	}

	if code := send("owner/app2"); code != http.StatusNoContent {
		t.Fatalf("before reload status = %d, want 204", code)
	}
	state.Repos = append(state.Repos, "owner/app2")
	if code := send("owner/app2"); code != http.StatusAccepted {
		t.Fatalf("after reload status = %d, want 202", code)
	}
	if !reflect.DeepEqual(pushed, []string{"owner/app2"}) {
		t.Fatalf("pushed = %v, want [owner/app2]", pushed)
	}
}
