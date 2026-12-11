package engine

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"ctiral/internal/config"
	"ctiral/internal/git"
	"ctiral/internal/github"
	"ctiral/internal/proxy"
	"ctiral/internal/runtime/docker"
	"ctiral/internal/storage"
)

var (
	HealthcheckTimeout  = 30 * time.Second
	HealthcheckInterval = 1 * time.Second
	// HealthcheckBaseURL overrides http://127.0.0.1:<port> in tests when non-empty.
	HealthcheckBaseURL = ""
)

func waitForHealthcheck(targetURL string) (string, error) {
	client := &http.Client{Timeout: 3 * time.Second}
	deadline := time.Now().Add(HealthcheckTimeout)
	var lastErr error
	attempts := 0
	for {
		attempts++
		resp, err := client.Get(targetURL)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 400 {
				return fmt.Sprintf("HTTP %d en %s (%d intento(s))", resp.StatusCode, targetURL, attempts), nil
			}
			lastErr = fmt.Errorf("HTTP %d en %s", resp.StatusCode, targetURL)
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return fmt.Sprintf("Falló tras %d intento(s): %v", attempts, lastErr), lastErr
		}
		time.Sleep(HealthcheckInterval)
	}
}

type InstallTokenFunc func(st config.AppState, installationID int64) (string, error)

// DeployRepoCommit checks out the pushed commit, runs configured pipeline steps, builds its root Containerfile/Dockerfile, and replaces the managed container.
func DeployRepoCommit(st config.AppState, repo, commit string, installationID int64, getToken InstallTokenFunc, checkout git.CheckoutFunc, podman docker.Runner) error {
	return DeployRepoCommitWithSteps(st, repo, commit, installationID, getToken, checkout, podman, nil, 0)
}

// DeployRepoCommitWithSteps runs the full deploy pipeline and records per-step status and logs in store when provided.
func DeployRepoCommitWithSteps(st config.AppState, repo, commit string, installationID int64, getToken InstallTokenFunc, checkout git.CheckoutFunc, podman docker.Runner, store *storage.DeployStore, deployID int64) error {
	if !config.RepoPattern.MatchString(repo) || !config.CommitPattern.MatchString(commit) {
		return errors.New("repositorio o commit inválido")
	}
	key := strings.ToLower(repo)
	var host, port uint64
	if rawPort := st.Ports[key]; rawPort != "" {
		var err error
		host, port, err = config.ParsePortMapping(rawPort)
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

	stepOrder := 0
	runStep := func(name string, fn func() (string, error)) error {
		stepOrder++
		stepID, _ := store.StartStep(deployID, stepOrder, name)
		out, stepErr := fn()
		_ = store.FinishStep(stepID, out, stepErr)
		return stepErr
	}

	if err := runStep("checkout", func() (string, error) {
		if err := checkout(repo, commit, token, dir); err != nil {
			return "", err
		}
		return fmt.Sprintf("Checked out %s @ %s", repo, commit[:12]), nil
	}); err != nil {
		return err
	}

	for _, step := range st.Pipelines[key] {
		s := step
		if err := runStep(s.Name, func() (string, error) {
			out, err := podman.RunStep(s.Image, s.Command, dir, st.Env[key])
			if err != nil {
				return string(out), fmt.Errorf("paso %q falló: %w", s.Name, err)
			}
			return string(out), nil
		}); err != nil {
			return err
		}
	}

	name := config.ContainerNameForRepo(repo)
	image := "ctiral-" + name + ":" + commit[:12]
	if err := runStep("build", func() (string, error) {
		stack, generated, err := EnsureContainerfile(dir)
		if err != nil {
			return "", err
		}
		out, buildErr := podman.BuildOutput(image, dir)
		if generated {
			return fmt.Sprintf("[ctiral] Sin Dockerfile: detectado %s, generado Containerfile\n%s", stack, string(out)), buildErr
		}
		return string(out), buildErr
	}); err != nil {
		return err
	}

	healthPath := st.Healthchecks[key]
	if healthPath != "" && host == 0 {
		return runStep("healthcheck", func() (string, error) {
			return "", errors.New("healthcheck configurado pero el proyecto no tiene puerto publicado")
		})
	}

	var prevImage string
	if healthPath != "" {
		prevImage, _ = podman.CurrentImage(name)
	}

	deployOpts := docker.DeployOptions{
		Host:    host,
		Port:    port,
		Env:     st.Env[key],
		Volumes: st.Volumes[key],
	}
	if err := runStep("deploy", func() (string, error) {
		out, err := podman.Redeploy(name, image, deployOpts)
		if err != nil {
			return string(out), err
		}
		return strings.TrimSpace(string(out)), nil
	}); err != nil {
		return err
	}

	if healthPath != "" {
		base := HealthcheckBaseURL
		if base == "" {
			base = fmt.Sprintf("http://127.0.0.1:%d", host)
		}
		targetURL := strings.TrimRight(base, "/") + healthPath
		hcErr := runStep("healthcheck", func() (string, error) {
			return waitForHealthcheck(targetURL)
		})
		if hcErr != nil {
			if prevImage != "" && prevImage != image {
				rbErr := runStep("rollback", func() (string, error) {
					out, err := podman.Redeploy(name, prevImage, deployOpts)
					if err != nil {
						return string(out), err
					}
					return fmt.Sprintf("Restaurada imagen anterior %s (%s)", prevImage, strings.TrimSpace(string(out))), nil
				})
				if rbErr != nil {
					return fmt.Errorf("healthcheck falló (%w) y rollback falló (%v)", hcErr, rbErr)
				}
				return fmt.Errorf("healthcheck falló (%w); rollback automático a %s completado", hcErr, prevImage)
			}
			return fmt.Errorf("healthcheck falló: %w", hcErr)
		}
	}

	podman.PruneOldImages(name, image)

	if domain := st.Domains[key]; domain != "" && host != 0 {
		_ = runStep("proxy", func() (string, error) {
			res := proxy.SyncCaddy(st)
			if res.Synced {
				return fmt.Sprintf("Caddy sincronizado: https://%s → 127.0.0.1:%d", domain, host), nil
			}
			return res.Warning, nil
		})
	}
	return nil
}

func ResolveProjectCommit(rawRepo string, gh github.Client) (config.AppState, string, string, int64, string, string, error) {
	repo, err := config.ParseGitHubRepo(rawRepo)
	if err != nil {
		return config.AppState{}, "", "", 0, "", "", err
	}
	st, err := config.LoadState(config.StateFile)
	if err != nil {
		return config.AppState{}, "", "", 0, "", "", err
	}
	if !config.ContainsRepo(st.Repos, repo) {
		return config.AppState{}, "", "", 0, "", "", fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	branch := config.BranchForRepo(st.Branches, repo)
	var (
		installID int64
		token     string
	)
	if st.AppID != 0 && st.PrivateKeyPEM != "" {
		installID, err = gh.RepoInstallationID(st.AppID, st.PrivateKeyPEM, repo)
		if err != nil {
			return config.AppState{}, "", "", 0, "", "", err
		}
		token, err = gh.InstallationToken(st.AppID, st.PrivateKeyPEM, installID)
		if err != nil {
			return config.AppState{}, "", "", 0, "", "", err
		}
	} else {
		token = st.GitToken
	}
	sha, err := gh.BranchCommitSHA(token, repo, branch)
	if err != nil {
		if token == "" && (strings.Contains(err.Error(), "HTTP 401") || strings.Contains(err.Error(), "HTTP 404")) {
			return config.AppState{}, "", "", 0, "", "", fmt.Errorf("%w (si el repo es privado, configura un Token Git en Ajustes o con `ctiral git-token`)", err)
		}
		return config.AppState{}, "", "", 0, "", "", err
	}
	return st, repo, branch, installID, token, sha, nil
}

func RedeployProject(rawRepo string, gh github.Client, checkout git.CheckoutFunc, podman docker.Runner) (string, string, string, error) {
	st, repo, branch, installID, token, sha, err := ResolveProjectCommit(rawRepo, gh)
	if err != nil {
		return "", "", "", err
	}
	var store *storage.DeployStore
	var recID int64
	if s, err := storage.OpenDeployStore(config.HistoryDBFile); err == nil {
		store = s
		defer store.Close()
		recID, _ = store.Record(repo, branch, sha, "cli", "running")
	}
	reuseToken := func(config.AppState, int64) (string, error) { return token, nil }
	err = DeployRepoCommitWithSteps(st, repo, sha, installID, reuseToken, checkout, podman, store, recID)
	_ = store.MarkFinished(recID, err)
	if err != nil {
		return "", "", "", err
	}
	return repo, branch, sha, nil
}

type DeployJob struct {
	Repo           string
	Commit         string
	InstallationID int64
	RecordID       int64
}

// DeployQueue serializes deploys per repo and coalesces newer pushes while a build is running.
type DeployQueue struct {
	mu      sync.Mutex
	wg      sync.WaitGroup
	running map[string]bool
	pending map[string]DeployJob
	run     func(repo, commit string, installationID int64)
	RunJob  func(job DeployJob)
	Store   *storage.DeployStore
}

func NewDeployQueue(run func(repo, commit string, installationID int64)) *DeployQueue {
	return &DeployQueue{
		running: make(map[string]bool),
		pending: make(map[string]DeployJob),
		run:     run,
	}
}

func (q *DeployQueue) Enqueue(repo, commit string, installationID int64) {
	q.EnqueueWithID(repo, commit, installationID, 0)
}

func (q *DeployQueue) EnqueueWithID(repo, commit string, installationID, recordID int64) {
	key := strings.ToLower(repo)
	q.mu.Lock()
	var supersededID int64
	if prev, ok := q.pending[key]; ok && prev.RecordID != 0 {
		supersededID = prev.RecordID
	}
	q.pending[key] = DeployJob{Repo: repo, Commit: commit, InstallationID: installationID, RecordID: recordID}
	if q.running[key] {
		q.mu.Unlock()
		if supersededID != 0 {
			_ = q.Store.MarkFinished(supersededID, errors.New("reemplazado por un deploy más reciente"))
		}
		return
	}
	q.running[key] = true
	q.wg.Add(1)
	q.mu.Unlock()
	if supersededID != 0 {
		_ = q.Store.MarkFinished(supersededID, errors.New("reemplazado por un deploy más reciente"))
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
			if q.RunJob != nil {
				q.RunJob(job)
			} else if q.run != nil {
				q.run(job.Repo, job.Commit, job.InstallationID)
			}
		}
	}()
}

func (q *DeployQueue) Wait() {
	q.wg.Wait()
}
