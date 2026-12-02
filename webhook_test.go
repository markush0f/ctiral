package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http/httptest"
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
			jobs := make(chan struct{}, 1)
			handler := githubWebhook(repo, secret, jobs)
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
			size := 0
			if tc.want == 202 {
				size = 1
				if res := req(); res.Code != 202 {
					t.Fatalf("status with pending job = %d, want 202", res.Code)
				}
			}
			if len(jobs) != size {
				t.Fatalf("queued jobs = %d, want %d", len(jobs), size)
			}
		})
	}
}
