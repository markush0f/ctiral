package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const webhookListen = "127.0.0.1:8090"

var commitPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)

// runServer starts the local HTTP webhook listener for all repositories registered in stateFile.
func runServer() error {
	st, err := loadState(stateFile)
	if err != nil {
		return err
	}
	if len(st.Repos) == 0 || len(st.WebhookSecret) < 32 {
		return errors.New("no hay proyectos registrados; ejecuta `ctiral login` y `ctiral add URL_GITHUB URL_PUBLICA` primero")
	}
	listener, err := net.Listen("tcp", webhookListen)
	if err != nil {
		return err
	}
	defer listener.Close()

	mux := http.NewServeMux()
	// shortcut: logs pushes only; trigger Docker build and deploy here when ready.
	mux.Handle("/webhooks/github", githubPushWebhook(st.Repos, []byte(st.WebhookSecret), func(fullName, ref, commit string) {
		log.Printf("[ctiral] Push recibido en %s (%s): %s", fullName, ref, commit)
	}))
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	log.Printf("Escuchando webhooks de %d proyecto(s) (%s) en http://%s/webhooks/github", len(st.Repos), strings.Join(st.Repos, ", "), webhookListen)
	return srv.Serve(listener)
}

// githubPushWebhook verifies GitHub's HMAC-SHA256 signature and calls onPush for pushes to main on registered repos.
func githubPushWebhook(repos []string, secret []byte, onPush func(repo, ref, commit string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		// Cap request body at 2 MiB to prevent excessive memory use.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		// Constant-time comparison prevents timing attacks against the signature.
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
		if push.Deleted || push.Ref != "refs/heads/main" || !containsRepo(repos, push.Repository.FullName) || !commitPattern.MatchString(push.After) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		onPush(push.Repository.FullName, push.Ref, push.After)
		w.WriteHeader(http.StatusAccepted)
	}
}
