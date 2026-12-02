package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
)

var commitPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)

func githubWebhook(repo string, secret []byte, queue chan<- struct{}) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		header, ok := strings.CutPrefix(r.Header.Get("X-Hub-Signature-256"), "sha256=")
		signature, err := hex.DecodeString(header)
		mac := hmac.New(sha256.New, secret)
		mac.Write(body)
		if !ok || err != nil || !hmac.Equal(signature, mac.Sum(nil)) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("X-GitHub-Event") != "push" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var push struct {
			Ref, After string
			Deleted    bool
			Repository struct {
				FullName string `json:"full_name"`
			}
		}
		if err := json.Unmarshal(body, &push); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if push.Deleted || push.Ref != "refs/heads/main" || !strings.EqualFold(push.Repository.FullName, repo) || !commitPattern.MatchString(push.After) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// A queued sync reads current main, so pushes can coalesce without deploying a stale event.
		select {
		case queue <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusAccepted)
	}
}
