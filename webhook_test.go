package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGitHubWebhook(t *testing.T) {
	secret := []byte("test-secret")
	payload := func(repo, ref string, deleted bool) string {
		return fmt.Sprintf(`{"ref":%q,"after":%q,"deleted":%t,"repository":{"full_name":%q}}`, ref, strings.Repeat("a", 40), deleted, repo)
	}
	const repo, branch = "owner/repo", "refs/heads/main"
	for _, tc := range []struct {
		name, event, body string
		badSignature      bool
		want              int
	}{
		{"push", "push", payload(repo, branch, false), false, 202},
		{"ping", "ping", `{}`, false, 204},
		{"bad signature", "push", payload(repo, branch, false), true, 401},
		{"other branch", "push", payload(repo, "refs/heads/dev", false), false, 204},
		{"other repository", "push", payload("other/repo", branch, false), false, 204},
		{"branch deleted", "push", payload(repo, branch, true), false, 204},
		{"malformed", "push", `{`, false, 400},
		{"oversized", "push", strings.Repeat("x", 2<<20+1), false, 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotRepo, gotRef, gotCommit string
			calls := 0
			handler := githubPushWebhook(repo, secret, func(fullName, ref, commit string) {
				calls++
				gotRepo, gotRef, gotCommit = fullName, ref, commit
			})
			req := func() *httptest.ResponseRecorder {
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
				return w
			}
			if res := req(); res.Code != tc.want {
				t.Fatalf("status = %d, want %d", res.Code, tc.want)
			}
			wantCalls := 0
			if tc.want == 202 {
				wantCalls = 1
				if gotRepo != repo || gotRef != branch || gotCommit != strings.Repeat("a", 40) {
					t.Fatalf("push = (%q, %q, %q), want (%q, %q, %q)", gotRepo, gotRef, gotCommit, repo, branch, strings.Repeat("a", 40))
				}
			}
			if calls != wantCalls {
				t.Fatalf("onPush calls = %d, want %d", calls, wantCalls)
			}
		})
	}
}

func TestWebhookSecret(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("# comment\nCTIRAL_WEBHOOK_SECRET=\"from-file\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CTIRAL_WEBHOOK_SECRET", "")
	if got := webhookSecret(); got != "from-file" {
		t.Fatalf("webhookSecret() = %q, want %q", got, "from-file")
	}
	t.Setenv("CTIRAL_WEBHOOK_SECRET", "from-env")
	if got := webhookSecret(); got != "from-env" {
		t.Fatalf("webhookSecret() with env = %q, want %q", got, "from-env")
	}
}
