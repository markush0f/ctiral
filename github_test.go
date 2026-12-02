package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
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

func TestRunLoginDeviceFlow(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("CTIRAL_GITHUB_CLIENT_ID", "test-client-id")

	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/device/code":
			fmt.Fprint(w, `{"device_code":"dev123","user_code":"ABCD-1234","verification_uri":"https://github.com/login/device","expires_in":60,"interval":1}`)
		case "/login/oauth/access_token":
			polls++
			if polls == 1 {
				fmt.Fprint(w, `{"error":"authorization_pending"}`)
				return
			}
			fmt.Fprint(w, `{"access_token":"gho_testtoken"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	var out strings.Builder
	gh := githubClient{authBase: srv.URL, apiBase: srv.URL, http: srv.Client()}
	if err := runLogin(&out, gh, func(time.Duration) {}); err != nil {
		t.Fatalf("runLogin() error = %v", err)
	}
	if !strings.Contains(out.String(), "ABCD-1234") {
		t.Fatalf("expected user code in output, got %q", out.String())
	}
	st, err := loadState(stateFile)
	if err != nil || st.Token != "gho_testtoken" {
		t.Fatalf("saved state = (%+v, %v), want token gho_testtoken", st, err)
	}
	info, err := os.Stat(stateFile)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestRunAddCreatesWebhook(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := saveState(stateFile, appState{Token: "gho_secret"}); err != nil {
		t.Fatal(err)
	}

	var gotAuth string
	var gotPayload struct {
		Events []string          `json:"events"`
		Config map[string]string `json:"config"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/repos/markush0f/ctiral/hooks" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&gotPayload); err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()

	var out strings.Builder
	gh := githubClient{authBase: srv.URL, apiBase: srv.URL, http: srv.Client()}
	if err := runAdd(&out, []string{"https://github.com/markush0f/ctiral", "https://deploy.example.com/"}, gh); err != nil {
		t.Fatalf("runAdd() error = %v", err)
	}
	if gotAuth != "Bearer gho_secret" {
		t.Fatalf("Authorization = %q, want Bearer gho_secret", gotAuth)
	}
	if gotPayload.Config["url"] != "https://deploy.example.com/webhooks/github" || gotPayload.Config["content_type"] != "json" || len(gotPayload.Config["secret"]) != 64 {
		t.Fatalf("unexpected hook config: %+v", gotPayload.Config)
	}
	st, err := loadState(stateFile)
	if err != nil || len(st.Repos) != 1 || st.Repos[0] != "markush0f/ctiral" || st.PublicURL != "https://deploy.example.com" {
		t.Fatalf("unexpected saved state: %+v (err=%v)", st, err)
	}
}

func TestGitHubPushWebhook(t *testing.T) {
	secret := []byte("test-secret")
	payload := func(repo, ref string, deleted bool) string {
		return fmt.Sprintf(`{"ref":%q,"after":%q,"deleted":%t,"repository":{"full_name":%q}}`, ref, strings.Repeat("a", 40), deleted, repo)
	}
	repos := []string{"owner/app1", "owner/app2"}
	const branch = "refs/heads/main"
	for _, tc := range []struct {
		name, event, body string
		badSignature      bool
		want              int
	}{
		{"registered repo 1", "push", payload("owner/app1", branch, false), false, 202},
		{"registered repo 2", "push", payload("owner/app2", branch, false), false, 202},
		{"ping", "ping", `{}`, false, 204},
		{"bad signature", "push", payload("owner/app1", branch, false), true, 401},
		{"other branch", "push", payload("owner/app1", "refs/heads/dev", false), false, 204},
		{"unregistered repo", "push", payload("other/repo", branch, false), false, 204},
		{"branch deleted", "push", payload("owner/app1", branch, true), false, 204},
		{"malformed", "push", `{`, false, 400},
		{"oversized", "push", strings.Repeat("x", 2<<20+1), false, 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			handler := githubPushWebhook(repos, secret, func(fullName, ref, commit string) {
				calls++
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
		})
	}
}
