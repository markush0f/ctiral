package engine

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"ctiral/internal/config"
	"ctiral/internal/git"
	"ctiral/internal/github"
	"ctiral/internal/runtime/docker"
	"ctiral/internal/storage"
)

type InstallTokenFunc func(st config.AppState, installationID int64) (string, error)

// DeployRepoCommit checks out the pushed commit, builds its root Containerfile/Dockerfile, and replaces the managed container.
func DeployRepoCommit(st config.AppState, repo, commit string, installationID int64, getToken InstallTokenFunc, checkout git.CheckoutFunc, podman docker.Runner) error {
	if !config.RepoPattern.MatchString(repo) || !config.CommitPattern.MatchString(commit) {
		return errors.New("repositorio o commit inválido")
	}
	var host, port uint64
	if rawPort := st.Ports[strings.ToLower(repo)]; rawPort != "" {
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

	if err := checkout(repo, commit, token, dir); err != nil {
		return err
	}
	name := config.ContainerNameForRepo(repo)
	image := "ctiral-" + name + ":" + commit[:12]
	if err := podman.Build(image, dir); err != nil {
		return err
	}
	key := strings.ToLower(repo)
	if _, err = podman.Redeploy(name, image, docker.DeployOptions{
		Host:    host,
		Port:    port,
		Env:     st.Env[key],
		Volumes: st.Volumes[key],
	}); err != nil {
		return err
	}
	podman.PruneOldImages(name, image)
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
	if st.AppID == 0 || st.PrivateKeyPEM == "" {
		return config.AppState{}, "", "", 0, "", "", errors.New("configura primero tu GitHub App con `ctiral login URL_PUBLICA`")
	}
	if !config.ContainsRepo(st.Repos, repo) {
		return config.AppState{}, "", "", 0, "", "", fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	branch := config.BranchForRepo(st.Branches, repo)
	installID, err := gh.RepoInstallationID(st.AppID, st.PrivateKeyPEM, repo)
	if err != nil {
		return config.AppState{}, "", "", 0, "", "", err
	}
	token, err := gh.InstallationToken(st.AppID, st.PrivateKeyPEM, installID)
	if err != nil {
		return config.AppState{}, "", "", 0, "", "", err
	}
	sha, err := gh.BranchCommitSHA(token, repo, branch)
	if err != nil {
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
	err = DeployRepoCommit(st, repo, sha, installID, reuseToken, checkout, podman)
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
