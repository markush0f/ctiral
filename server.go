package main

import (
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const webhookListen = "127.0.0.1:8090"

var repoPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,99}$`)

// webhookSecret prefers the environment variable over .env so deployed config always wins.
func webhookSecret() string {
	if s := os.Getenv("CTIRAL_WEBHOOK_SECRET"); s != "" {
		return s
	}
	data, err := os.ReadFile(".env")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && strings.TrimSpace(k) == "CTIRAL_WEBHOOK_SECRET" {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
}

// runServer starts the local HTTP webhook listener (expects an HTTPS proxy or tunnel in front).
func runServer(args []string) error {
	if len(args) != 1 || !repoPattern.MatchString(args[0]) {
		return errors.New("uso: ctiral serve OWNER/REPO")
	}
	repo := args[0]
	secret := webhookSecret()
	if len(secret) < 32 {
		return errors.New("configura CTIRAL_WEBHOOK_SECRET con un secreto aleatorio de al menos 32 caracteres")
	}
	listener, err := net.Listen("tcp", webhookListen)
	if err != nil {
		return err
	}
	defer listener.Close()

	mux := http.NewServeMux()
	// shortcut: logs pushes only; wire Docker deployment back in when ready to deploy.
	mux.Handle("/webhooks/github", githubPushWebhook(repo, []byte(secret), func(fullName, ref, commit string) {
		log.Printf("Push recibido en %s (%s): %s", fullName, ref, commit)
	}))
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	log.Printf("Escuchando webhooks de %s en http://%s/webhooks/github", repo, webhookListen)
	return srv.Serve(listener)
}
