package main

import (
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

const stagingListen = "127.0.0.1:8090"
const revisionFile = ".ctiral-staging.json"

var repoPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,99}$`)

func backendURL(addr, path string) *url.URL {
	return &url.URL{Scheme: "http", Host: addr, Path: path}
}

func runServer(args []string, docker dockerRunner) error {
	if len(args) < 2 || len(args) > 3 || !repoPattern.MatchString(args[0]) || !validPort(args[1]) {
		return errors.New("uso: ctiral serve OWNER/REPO PUERTO_CONTENEDOR [RUTA_SALUD]")
	}
	repo, port := args[0], args[1]
	health := "/health"
	if len(args) == 3 {
		health = args[2]
		if !strings.HasPrefix(health, "/") || strings.ContainsAny(health, "?#\r\n") {
			return errors.New("RUTA_SALUD debe ser una ruta HTTP, por ejemplo /health")
		}
	}
	secret := os.Getenv("CTIRAL_WEBHOOK_SECRET")
	if len(secret) < 32 {
		return errors.New("configura CTIRAL_WEBHOOK_SECRET con un secreto aleatorio de al menos 32 caracteres")
	}
	listener, err := net.Listen("tcp", stagingListen)
	if err != nil {
		return err
	}
	defer listener.Close()

	var current revision
	var proxy atomic.Pointer[httputil.ReverseProxy]
	data, err := os.ReadFile(revisionFile)
	if err == nil {
		if json.Unmarshal(data, &current) != nil || !strings.EqualFold(current.Repo, repo) || !commitPattern.MatchString(current.Commit) || !idPattern.MatchString(current.Container) {
			return errors.New("estado de staging inválido o de otro repositorio")
		}
		addr, addrErr := docker.stagingAddr(current.Container, port)
		if addrErr != nil {
			log.Printf("No se pudo restaurar el contenedor activo: %v", addrErr)
		} else {
			proxy.Store(httputil.NewSingleHostReverseProxy(backendURL(addr, "")))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// shortcut: the queue is in memory; use durable jobs if deliveries must survive a crash.
	queue := make(chan struct{}, 1)
	queue <- struct{}{} // Reconcile main on startup, including pushes missed while offline.
	go func() {
		for range queue {
			if err := syncStaging(repo, port, health, docker, &current, &proxy); err != nil {
				log.Printf("Despliegue de staging fallido: %v", err)
			}
		}
	}()

	mux := http.NewServeMux()
	mux.Handle("/webhooks/github", githubWebhook(repo, []byte(secret), queue))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if active := proxy.Load(); active != nil {
			active.ServeHTTP(w, r)
			return
		}
		http.Error(w, "Staging todavía no tiene una versión activa", http.StatusServiceUnavailable)
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	log.Printf("Staging de %s en http://%s", repo, stagingListen)
	return srv.Serve(listener)
}

func syncStaging(repo, port, health string, docker dockerRunner, current *revision, proxy *atomic.Pointer[httputil.ReverseProxy]) error {
	dir, err := os.MkdirTemp("", "ctiral-checkout-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	commit, err := checkoutMain(repo, dir)
	if err != nil {
		return err
	}
	if commit == current.Commit && proxy.Load() != nil {
		return nil
	}
	log.Printf("Construyendo %s@%s", repo, commit)
	return docker.deployRevision(dir, commit, port, func(id, addr string) error {
		if err := waitHealthy(addr, health, 30*time.Second); err != nil {
			return err
		}
		next := revision{Repo: repo, Commit: commit, Container: id}
		if err := saveRevision(revisionFile, next); err != nil {
			return err
		}
		previous := current.Container
		proxy.Store(httputil.NewSingleHostReverseProxy(backendURL(addr, "")))
		*current = next
		log.Printf("Versión de staging activa: %s@%s", repo, commit)
		if previous != "" {
			docker.removeStaging(previous)
		}
		return nil
	})
}
