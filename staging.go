package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type revision struct {
	Repo, Commit, Container string
}

func checkoutMain(repo, dir string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	clone := exec.CommandContext(ctx, "git", "clone", "--depth", "1", "--single-branch", "--branch", "main", "--", "https://github.com/"+repo+".git", dir)
	clone.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	clone.Stderr = os.Stderr
	if err := clone.Run(); err != nil {
		return "", fmt.Errorf("git clone: %w", err)
	}
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("git rev-parse: %w", err)
	}
	commit := strings.TrimSpace(string(out))
	if !commitPattern.MatchString(commit) {
		return "", fmt.Errorf("identificador de commit inválido")
	}
	// Keep Git metadata and local credential configuration out of the Docker build context.
	return commit, os.RemoveAll(filepath.Join(dir, ".git"))
}

func saveRevision(path string, next revision) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".ctiral-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	err = json.NewEncoder(file).Encode(next)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

func (docker dockerRunner) deployRevision(dir, commit, port string, activate func(string, string) error) error {
	image := "ctiral-staging:" + commit
	if _, err := docker("build", "--tag", image, "--", dir); err != nil {
		return err
	}
	out, err := docker("create", "--restart", "unless-stopped", "--label", "io.ctiral.staging=true", "--publish", "127.0.0.1::"+port, "--", image)
	if err != nil {
		return err
	}
	id := strings.TrimSpace(string(out))
	if !idPattern.MatchString(id) {
		return fmt.Errorf("Docker devolvió un ID de contenedor inválido")
	}
	active := false
	defer func() {
		if !active {
			docker.removeStaging(id)
		}
	}()
	if _, err := docker("start", id); err != nil {
		return err
	}
	addr, err := docker.stagingAddr(id, port)
	if err != nil {
		return err
	}
	if err := activate(id, addr); err != nil {
		return err
	}
	active = true
	return nil
}

func (docker dockerRunner) stagingAddr(id, port string) (string, error) {
	out, err := docker("port", id, port+"/tcp")
	if err != nil {
		return "", err
	}
	addr := strings.TrimSpace(string(out))
	host, publishedPort, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" || !validPort(publishedPort) {
		return "", fmt.Errorf("Docker no devolvió un puerto local válido")
	}
	return addr, nil
}

func (docker dockerRunner) removeStaging(id string) {
	if _, err := docker("rm", "--force", id); err != nil {
		log.Printf("No se pudo retirar el contenedor %s: %v", id, err)
	}
}

func validPort(value string) bool {
	port, err := strconv.ParseUint(value, 10, 16)
	return err == nil && port > 0 && value == strconv.FormatUint(port, 10)
}

func waitHealthy(addr, path string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	client := http.Client{
		Timeout:       2 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	for {
		req := (&http.Request{Method: http.MethodGet, URL: backendURL(addr, path), Header: make(http.Header)}).WithContext(ctx)
		res, err := client.Do(req)
		if err == nil {
			res.Body.Close()
			if res.StatusCode >= 200 && res.StatusCode < 300 {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("el candidato no respondió con HTTP 2xx en %s", path)
		case <-time.After(time.Second):
		}
	}
}
