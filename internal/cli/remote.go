package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"ctiral/internal/config"
)

const (
	remoteUsage   = "uso: ctiral remote <login [URL] | status>"
	hookUsage     = "uso: ctiral hook <install [OWNER/REPO] | notify OWNER/REPO RAMA COMMIT>"
	hookMarker    = "# managed by ctiral"
	gitTokenUsage = "uso: ctiral git-token [--clear]"
)

// RunRemote manages local credentials for talking to a remote Ctiral VPS over HTTP.
func RunRemote(w io.Writer, r io.Reader, args []string) error {
	if len(args) == 0 {
		return errors.New(remoteUsage)
	}
	switch args[0] {
	case "login":
		if len(args) > 2 {
			return errors.New("uso: ctiral remote login [URL]")
		}
		reader := bufio.NewReader(r)
		rawURL := ""
		if len(args) == 2 {
			rawURL = args[1]
		} else {
			fmt.Fprint(w, "URL del VPS (ej. https://tu-vps.com): ")
			line, err := reader.ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			rawURL = line
		}
		rawURL = strings.TrimRight(strings.TrimSpace(rawURL), "/")
		u, err := url.Parse(rawURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("URL inválida; usa https://tu-vps.com o http://127.0.0.1:8090")
		}
		fmt.Fprint(w, "Token API (generado con `ctiral token` en el VPS): ")
		tokLine, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		tok := strings.TrimSpace(tokLine)
		if tok == "" || strings.ContainsAny(tok, "\r\n ") {
			return errors.New("token inválido")
		}
		path, err := config.SaveClientConfig(config.ClientConfig{URL: rawURL, Token: tok})
		if err != nil {
			return err
		}
		if u.Scheme == "http" && u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost" {
			fmt.Fprintln(w, "Aviso: usando HTTP sin TLS fuera de localhost; configura HTTPS para proteger el token.")
		}
		_, err = fmt.Fprintf(w, "Sesión remota guardada en %s (%s)\n", path, rawURL)
		return err
	case "status":
		if len(args) != 1 {
			return errors.New("uso: ctiral remote status")
		}
		cfg, err := config.LoadClientConfig()
		if err != nil {
			return err
		}
		masked := maskToken(cfg.Token)
		_, err = fmt.Fprintf(w, "VPS:   %s\nToken: %s\n", cfg.URL, masked)
		return err
	default:
		return errors.New(remoteUsage)
	}
}

// RunGitToken prompts for (or clears) an optional read-only Git PAT on the VPS for private repos without a GitHub App.
func RunGitToken(w io.Writer, r io.Reader, args []string) error {
	if len(args) > 1 {
		return errors.New(gitTokenUsage)
	}
	if len(args) == 1 {
		if args[0] != "--clear" {
			return errors.New(gitTokenUsage)
		}
		if err := config.SetGitToken(""); err != nil {
			return err
		}
		_, err := fmt.Fprintln(w, "Token Git eliminado de .ctiral.json")
		return err
	}
	fmt.Fprint(w, "Token Git de solo lectura: ")
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	tok := strings.TrimSpace(line)
	if tok == "" {
		return errors.New("token vacío; usa `ctiral git-token --clear` para eliminarlo")
	}
	if err := config.SetGitToken(tok); err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, "Token Git guardado en .ctiral.json (permisos 0600)")
	return err
}

// RunPush runs `git push` and then triggers an authenticated redeploy on the configured Ctiral VPS.
func RunPush(w io.Writer, args []string) error {
	cfg, err := config.LoadClientConfig()
	if err != nil {
		return err
	}
	repo, branch, commit, err := detectLocalGitState()
	if err != nil {
		return err
	}

	gitCmd := exec.Command("git", append([]string{"push"}, args...)...)
	gitCmd.Stdout = w
	gitCmd.Stderr = os.Stderr
	gitCmd.Stdin = os.Stdin
	if err := gitCmd.Run(); err != nil {
		return fmt.Errorf("git push falló: %w", err)
	}

	return triggerRemotePush(w, cfg, repo, branch, commit)
}

// RunHook installs a local Git pre-push hook or sends a push notification directly.
func RunHook(w io.Writer, args []string) error {
	if len(args) == 0 {
		return errors.New(hookUsage)
	}
	switch args[0] {
	case "install":
		if len(args) > 2 {
			return errors.New("uso: ctiral hook install [OWNER/REPO]")
		}
		var repo string
		var err error
		if len(args) == 2 {
			repo, err = config.ParseGitRemoteRepo(args[1])
		} else {
			repo, err = detectLocalGitRepo()
		}
		if err != nil {
			return err
		}
		return installPrePushHook(w, repo)
	case "notify":
		if len(args) != 4 {
			return errors.New("uso: ctiral hook notify OWNER/REPO RAMA COMMIT")
		}
		cfg, err := config.LoadClientConfig()
		if err != nil {
			return err
		}
		repo, err := config.ParseGitRemoteRepo(args[1])
		if err != nil {
			return err
		}
		return triggerRemotePush(w, cfg, repo, args[2], args[3])
	default:
		return errors.New(hookUsage)
	}
}

func detectLocalGitRepo() (string, error) {
	remoteOut, err := exec.Command("git", "remote", "get-url", "origin").Output()
	if err != nil {
		return "", errors.New("no se pudo leer el remoto git 'origin' (¿estás dentro del repositorio?)")
	}
	return config.ParseGitRemoteRepo(string(remoteOut))
}

func detectLocalGitState() (repo, branch, commit string, err error) {
	repo, err = detectLocalGitRepo()
	if err != nil {
		return "", "", "", err
	}
	branchOut, err := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return "", "", "", fmt.Errorf("no se pudo leer la rama actual: %w", err)
	}
	commitOut, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err != nil {
		return "", "", "", fmt.Errorf("no se pudo leer el commit actual: %w", err)
	}
	return repo, strings.TrimSpace(string(branchOut)), strings.TrimSpace(string(commitOut)), nil
}

func triggerRemotePush(w io.Writer, cfg config.ClientConfig, repo, branch, commit string) error {
	if !config.CommitPattern.MatchString(commit) {
		return errors.New("commit SHA inválido")
	}
	payload, err := json.Marshal(map[string]string{
		"branch": branch,
		"commit": commit,
	})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	endpoint := cfg.URL + "/api/projects/" + repo + "/push"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.Token)

	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("no se pudo avisar al VPS (%s): %w", cfg.URL, err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errResp struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(bodyBytes, &errResp) == nil && errResp.Error != "" {
			return fmt.Errorf("VPS respondió HTTP %d: %s", resp.StatusCode, errResp.Error)
		}
		return fmt.Errorf("VPS respondió HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	var res struct {
		Status   string `json:"status"`
		Reason   string `json:"reason"`
		DeployID int64  `json:"deploy_id"`
	}
	_ = json.Unmarshal(bodyBytes, &res)
	if res.Status == "ignored" {
		_, err = fmt.Fprintf(w, "Push ignorado por el VPS: %s\n", res.Reason)
		return err
	}
	if res.DeployID > 0 {
		_, err = fmt.Fprintf(w, "Despliegue encolado en VPS (#%d) para %s (%s @ %s)\n", res.DeployID, repo, branch, commit[:12])
		return err
	}
	_, err = fmt.Fprintf(w, "Despliegue disparado en VPS para %s (%s @ %s)\n", repo, branch, commit[:12])
	return err
}

func maskToken(tok string) string {
	if len(tok) <= 8 {
		return "****"
	}
	return tok[:4] + "..." + tok[len(tok)-4:]
}

func installPrePushHook(w io.Writer, repo string) error {
	gitDirOut, err := exec.Command("git", "rev-parse", "--git-dir").Output()
	if err != nil {
		return errors.New("ejecuta este comando dentro de un repositorio git")
	}
	hookPath := filepath.Join(strings.TrimSpace(string(gitDirOut)), "hooks", "pre-push")
	if existing, err := os.ReadFile(hookPath); err == nil && !strings.Contains(string(existing), hookMarker) {
		return fmt.Errorf("ya existe %s y no está gestionado por Ctiral; bórralo o intégralo manualmente", hookPath)
	}
	if err := os.MkdirAll(filepath.Dir(hookPath), 0o755); err != nil {
		return err
	}
	bin := "ctiral"
	if exe, err := os.Executable(); err == nil && !strings.Contains(exe, "/go-build") {
		bin = exe
	}
	script := fmt.Sprintf(`#!/bin/sh
%s
branch=$(git rev-parse --abbrev-ref HEAD 2>/dev/null)
commit=$(git rev-parse HEAD 2>/dev/null)
if [ -n "$commit" ]; then
  (sleep 3; %q hook notify %q "$branch" "$commit") >/dev/null 2>&1 &
fi
exit 0
`, hookMarker, bin, repo)
	if err := os.WriteFile(hookPath, []byte(script), 0o755); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Hook pre-push instalado en %s para %s\n", hookPath, repo)
	return err
}
