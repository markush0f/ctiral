package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

const webhookListen = "127.0.0.1:8090"

var commitPattern = regexp.MustCompile(`^[a-f0-9]{40}$`)

type gitCheckoutFunc func(repo, commit, token, dir string) error
type installTokenFunc func(st appState, installationID int64) (string, error)

// runServer starts the local HTTP server for the authenticated REST API and GitHub webhooks.
func runServer(podman podmanRunner) error {
	apiToken, err := ensureAPIToken()
	if err != nil {
		return err
	}
	st, err := loadState(stateFile)
	if err != nil {
		return err
	}
	store, err := openDeployStore(historyDBFile)
	if err != nil {
		return err
	}
	defer store.Close()
	listener, err := net.Listen("tcp", webhookListen)
	if err != nil {
		return err
	}
	defer listener.Close()

	gh := defaultGitHubClient()
	fetchToken := func(cur appState, installationID int64) (string, error) {
		if installationID == 0 || cur.AppID == 0 || cur.PrivateKeyPEM == "" {
			return "", nil
		}
		return gh.installationToken(cur.AppID, cur.PrivateKeyPEM, installationID)
	}

	queue := newDeployQueue(func(repo, commit string, installationID int64) {})
	queue.store = store
	queue.runJob = func(job deployJob) {
		_ = store.markRunning(job.recordID)
		current, err := loadState(stateFile)
		if err != nil {
			log.Printf("[ctiral] Error leyendo estado para %s: %v", job.repo, err)
			_ = store.markFinished(job.recordID, err)
			return
		}
		log.Printf("[ctiral] Desplegando %s (%s)...", job.repo, job.commit[:12])
		if err := deployRepoCommit(current, job.repo, job.commit, job.installationID, fetchToken, checkoutGitHubCommit, podman); err != nil {
			log.Printf("[ctiral] Error desplegando %s (%s): %v", job.repo, job.commit[:12], err)
			_ = store.markFinished(job.recordID, err)
			return
		}
		_ = store.markFinished(job.recordID, nil)
		log.Printf("[ctiral] Despliegue completado: %s (%s)", job.repo, job.commit[:12])
	}

	mux := http.NewServeMux()
	newAPIServer(apiToken, gh, checkoutGitHubCommit, podman, queue, store).register(mux)
	mux.Handle("/webhooks/github", dynamicWebhookHandler(func() (appState, error) {
		return loadState(stateFile)
	}, func(fullName, ref, commit string, installationID int64) {
		log.Printf("[ctiral] Push recibido en %s (%s): %s", fullName, ref, commit)
		branch := strings.TrimPrefix(ref, "refs/heads/")
		recID, _ := store.record(fullName, branch, commit, "webhook", "queued")
		queue.enqueueWithID(fullName, commit, installationID, recID)
	}))
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	log.Printf("API disponible en http://%s/api (Bearer token via `ctiral token`)", webhookListen)
	if len(st.Repos) > 0 {
		log.Printf("Escuchando webhooks de %d proyecto(s) (%s) en http://%s/webhooks/github", len(st.Repos), strings.Join(st.Repos, ", "), webhookListen)
	}
	return srv.Serve(listener)
}

// dynamicWebhookHandler reloads state per request so `ctiral add` and `ctiral remove` take effect without restarting `serve`.
func dynamicWebhookHandler(load func() (appState, error), onPush func(repo, ref, commit string, installationID int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := load()
		if err != nil || len(st.WebhookSecret) < 16 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		githubPushWebhook(st.Repos, st.Branches, []byte(st.WebhookSecret), onPush)(w, r)
	}
}

func containerNameForRepo(repo string) string {
	name := strings.ReplaceAll(strings.ToLower(repo), "/", "-")
	if len(name) > 63 {
		name = name[:63]
	}
	return name
}

// deployRepoCommit checks out the pushed commit, builds its root Containerfile/Dockerfile, and replaces the managed container.
func deployRepoCommit(st appState, repo, commit string, installationID int64, getToken installTokenFunc, checkout gitCheckoutFunc, podman podmanRunner) error {
	if !repoPattern.MatchString(repo) || !commitPattern.MatchString(commit) {
		return errors.New("repositorio o commit inválido")
	}
	var host, port uint64
	if rawPort := st.Ports[strings.ToLower(repo)]; rawPort != "" {
		var err error
		host, port, err = parsePortMapping(rawPort)
		if err != nil {
			return err
		}
	}
	var token string
	if getToken != nil {
		var err error
		token, err = getToken(st, installationID)
		if err != nil {
			return err
		}
	}
	dir, err := os.MkdirTemp("", "ctiral-build-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)

	if err := checkout(repo, commit, token, dir); err != nil {
		return err
	}
	name := containerNameForRepo(repo)
	image := "ctiral-" + name + ":" + commit[:12]
	if err := podman.build(image, dir); err != nil {
		return err
	}
	key := strings.ToLower(repo)
	if _, err = podman.redeploy(name, image, deployOptions{
		host:    host,
		port:    port,
		env:     st.Env[key],
		volumes: st.Volumes[key],
	}); err != nil {
		return err
	}
	podman.pruneOldImages(name, image)
	return nil
}

// checkoutGitHubCommit fetches a single commit into dir using Git HTTP header auth so the token stays out of CLI args and disk.
func checkoutGitHubCommit(repo, commit, token, dir string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	env := append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if token != "" {
		auth := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
		env = append(env,
			"GIT_CONFIG_COUNT=1",
			"GIT_CONFIG_KEY_0=http.https://github.com/.extraheader",
			"GIT_CONFIG_VALUE_0=Authorization: Basic "+auth,
		)
	}
	runGit := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = env
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("git %s superó el tiempo de espera", args[0])
			}
			return fmt.Errorf("git %s: %w", args[0], err)
		}
		return nil
	}
	if err := runGit("init", "--quiet"); err != nil {
		return err
	}
	if err := runGit("remote", "add", "origin", "https://github.com/"+repo+".git"); err != nil {
		return err
	}
	if err := runGit("fetch", "--depth", "1", "--quiet", "origin", commit); err != nil {
		return err
	}
	return runGit("checkout", "--detach", "--quiet", "FETCH_HEAD")
}

type deployJob struct {
	repo           string
	commit         string
	installationID int64
	recordID       int64
}

// deployQueue serializes deploys per repo and coalesces newer pushes while a build is running.
type deployQueue struct {
	mu      sync.Mutex
	wg      sync.WaitGroup
	running map[string]bool
	pending map[string]deployJob
	run     func(repo, commit string, installationID int64)
	runJob  func(job deployJob)
	store   *deployStore
}

func newDeployQueue(run func(repo, commit string, installationID int64)) *deployQueue {
	return &deployQueue{
		running: make(map[string]bool),
		pending: make(map[string]deployJob),
		run:     run,
	}
}

func (q *deployQueue) enqueue(repo, commit string, installationID int64) {
	q.enqueueWithID(repo, commit, installationID, 0)
}

func (q *deployQueue) enqueueWithID(repo, commit string, installationID, recordID int64) {
	key := strings.ToLower(repo)
	q.mu.Lock()
	var supersededID int64
	if prev, ok := q.pending[key]; ok && prev.recordID != 0 {
		supersededID = prev.recordID
	}
	q.pending[key] = deployJob{repo: repo, commit: commit, installationID: installationID, recordID: recordID}
	if q.running[key] {
		q.mu.Unlock()
		if supersededID != 0 {
			_ = q.store.markFinished(supersededID, errors.New("reemplazado por un deploy más reciente"))
		}
		return
	}
	q.running[key] = true
	q.wg.Add(1)
	q.mu.Unlock()
	if supersededID != 0 {
		_ = q.store.markFinished(supersededID, errors.New("reemplazado por un deploy más reciente"))
	}

	go func() {
		defer q.wg.Done()
		for {
			q.mu.Lock()
			job, ok := q.pending[key]
			if !ok {
				delete(q.running, key)
				q.mu.Unlock()
				return
			}
			delete(q.pending, key)
			q.mu.Unlock()
			if q.runJob != nil {
				q.runJob(job)
			} else if q.run != nil {
				q.run(job.repo, job.commit, job.installationID)
			}
		}
	}()
}

func (q *deployQueue) wait() {
	q.wg.Wait()
}

// githubPushWebhook verifies GitHub's HMAC-SHA256 signature and calls onPush for pushes to each registered repo's configured branch.
func githubPushWebhook(repos []string, branches map[string]string, secret []byte, onPush func(repo, ref, commit string, installationID int64)) http.HandlerFunc {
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
			Installation struct {
				ID int64 `json:"id"`
			}
		}
		if err := json.Unmarshal(body, &push); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wantRef := "refs/heads/" + branchForRepo(branches, push.Repository.FullName)
		if push.Deleted || push.Ref != wantRef || !containsRepo(repos, push.Repository.FullName) || !commitPattern.MatchString(push.After) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		onPush(push.Repository.FullName, push.Ref, push.After, push.Installation.ID)
		w.WriteHeader(http.StatusAccepted)
	}
}
