package git

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"time"
)

type CheckoutFunc func(repo, commit, token, dir string) error

// CheckoutGitHubCommit fetches a single commit into dir using Git HTTP header auth so the token stays out of CLI args and disk.
func CheckoutGitHubCommit(repo, commit, token, dir string) error {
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
