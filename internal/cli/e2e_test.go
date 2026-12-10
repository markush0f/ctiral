package cli_test

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ctiral/internal/api"
	"ctiral/internal/cli"
	"ctiral/internal/config"
	"ctiral/internal/engine"
	"ctiral/internal/git"
	"ctiral/internal/github"
	"ctiral/internal/runtime/docker"
	"ctiral/internal/storage"
)

// TestDemoFlowByStack exercises the full local workflow (new -> git push -> add -> v2 push -> history)
// for every supported stack (dockerfile, static/nginx, go, node, python).
//
// By default it runs hermetically with real Git bare repos, real HTTP API, real SQLite, and a mocked Podman runner.
// Set CTIRAL_E2E=1 to run against real Podman and verify live HTTP responses for v1 and v2.
func TestDemoFlowByStack(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	realPodman := os.Getenv("CTIRAL_E2E") == "1"
	if realPodman {
		if _, err := exec.LookPath("podman"); err != nil {
			t.Skip("podman not available for CTIRAL_E2E=1")
		}
	}

	type stackCase struct {
		name          string
		containerPort int
		wantStack     string // empty when repo provides its own Dockerfile
		wantBuildFile string
		wantInBuild   string
		filesV1       map[string]string
		updateV2      map[string]string
		checkFile     string
	}

	cases := []stackCase{
		{
			name:          "dockerfile",
			containerPort: 80,
			wantBuildFile: "Dockerfile",
			wantInBuild:   "docker.io/library/nginx:alpine",
			filesV1: map[string]string{
				"Dockerfile": "FROM docker.io/library/nginx:alpine\nCOPY index.html /usr/share/nginx/html/index.html\n",
				"index.html": "<h1>dockerfile-v1</h1>\n",
			},
			updateV2:  map[string]string{"index.html": "<h1>dockerfile-v2</h1>\n"},
			checkFile: "index.html",
		},
		{
			name:          "static",
			containerPort: 80,
			wantStack:     "static",
			wantBuildFile: "Containerfile",
			wantInBuild:   "docker.io/library/nginx:alpine",
			filesV1: map[string]string{
				"index.html": "<h1>static-v1</h1>\n",
			},
			updateV2:  map[string]string{"index.html": "<h1>static-v2</h1>\n"},
			checkFile: "index.html",
		},
		{
			name:          "go",
			containerPort: 8080,
			wantStack:     "go",
			wantBuildFile: "Containerfile",
			wantInBuild:   "go build -o /out/app .",
			filesV1: map[string]string{
				"go.mod": "module example.com/demo\n\ngo 1.24\n",
				"main.go": `package main
import ("fmt"; "net/http")
func main() {
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "go-v1") })
	_ = http.ListenAndServe(":8080", nil)
}
`,
			},
			updateV2: map[string]string{
				"main.go": `package main
import ("fmt"; "net/http")
func main() {
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintln(w, "go-v2") })
	_ = http.ListenAndServe(":8080", nil)
}
`,
			},
			checkFile: "main.go",
		},
		{
			name:          "node",
			containerPort: 3000,
			wantStack:     "node",
			wantBuildFile: "Containerfile",
			wantInBuild:   "docker.io/library/node:22-alpine",
			filesV1: map[string]string{
				"package.json": `{"name":"demo","version":"1.0.0","main":"index.js"}` + "\n",
				"index.js":     "const http = require('http');\nhttp.createServer((_, res) => res.end('node-v1')).listen(3000);\n",
			},
			updateV2: map[string]string{
				"index.js": "const http = require('http');\nhttp.createServer((_, res) => res.end('node-v2')).listen(3000);\n",
			},
			checkFile: "index.js",
		},
		{
			name:          "python",
			containerPort: 8000,
			wantStack:     "python",
			wantBuildFile: "Containerfile",
			wantInBuild:   "docker.io/library/python:3.12-slim",
			filesV1: map[string]string{
				"requirements.txt": "\n",
				"app.py": `from http.server import BaseHTTPRequestHandler, HTTPServer
class H(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200); self.end_headers(); self.wfile.write(b"python-v1")
    def log_message(self, *a): pass
HTTPServer(("0.0.0.0", 8000), H).serve_forever()
`,
			},
			updateV2: map[string]string{
				"app.py": `from http.server import BaseHTTPRequestHandler, HTTPServer
class H(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200); self.end_headers(); self.wfile.write(b"python-v2")
    def log_message(self, *a): pass
HTTPServer(("0.0.0.0", 8000), H).serve_forever()
`,
			},
			checkFile: "app.py",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			githubRoot := filepath.Join(root, "github")
			bareRepo := filepath.Join(githubRoot, "demo", tc.name+".git")
			workDir := filepath.Join(root, "work")
			if err := os.MkdirAll(filepath.Dir(bareRepo), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(workDir, 0o755); err != nil {
				t.Fatal(err)
			}

			// Redirect https://github.com/ to local bare repos only during checkout
			// so `git remote get-url origin` keeps returning https://github.com/demo/<name>.git.
			gitCfgPath := filepath.Join(root, "gitconfig")
			gitCfg := fmt.Sprintf("[url \"file://%s/\"]\n\tinsteadOf = https://github.com/\n", githubRoot)
			if err := os.WriteFile(gitCfgPath, []byte(gitCfg), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("CTIRAL_CLIENT_CONFIG", filepath.Join(root, "client.json"))
			t.Chdir(workDir)

			runGit := func(dir string, args ...string) {
				t.Helper()
				cmd := exec.Command("git", args...)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(),
					"GIT_AUTHOR_NAME=Demo",
					"GIT_AUTHOR_EMAIL=demo@local",
					"GIT_COMMITTER_NAME=Demo",
					"GIT_COMMITTER_EMAIL=demo@local",
				)
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
				}
			}
			localCheckout := func(repo, commit, token, dir string) error {
				prev, had := os.LookupEnv("GIT_CONFIG_GLOBAL")
				_ = os.Setenv("GIT_CONFIG_GLOBAL", gitCfgPath)
				defer func() {
					if had {
						_ = os.Setenv("GIT_CONFIG_GLOBAL", prev)
					} else {
						_ = os.Unsetenv("GIT_CONFIG_GLOBAL")
					}
				}()
				return git.CheckoutGitHubCommit(repo, commit, token, dir)
			}
			runGit(root, "init", "--bare", "--quiet", bareRepo)
			runGit(bareRepo, "config", "uploadpack.allowAnySHA1InWant", "true")

			hostPort := reserveFreePort(t)
			store, err := storage.OpenDeployStore(filepath.Join(workDir, config.HistoryDBFile))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()

			var seenVersions []string
			var podman docker.Runner
			if realPodman {
				podman = docker.RunPodman
				containerName := config.ContainerNameForRepo("demo/" + tc.name)
				t.Cleanup(func() {
					_, _ = podman.RunManaged(containerName, "rm", "--force")
				})
			} else {
				podman = func(args ...string) ([]byte, error) {
					switch args[0] {
					case "build":
						buildDir := args[len(args)-1]
						bf, err := os.ReadFile(filepath.Join(buildDir, tc.wantBuildFile))
						if err != nil {
							return nil, fmt.Errorf("missing %s in %s: %w", tc.wantBuildFile, buildDir, err)
						}
						if !strings.Contains(string(bf), tc.wantInBuild) {
							return nil, fmt.Errorf("%s missing %q:\n%s", tc.wantBuildFile, tc.wantInBuild, string(bf))
						}
						src, err := os.ReadFile(filepath.Join(buildDir, tc.checkFile))
						if err != nil {
							return nil, err
						}
						seenVersions = append(seenVersions, string(src))
						return []byte("built ok\n"), nil
					case "ps":
						return []byte(""), nil
					case "run":
						return []byte(strings.Repeat("a", 64) + "\n"), nil
					default:
						return []byte(""), nil
					}
				}
			}

			var queue *engine.DeployQueue
			if realPodman {
				queue = engine.NewDeployQueue(nil)
				queue.Store = store
				queue.RunJob = func(job engine.DeployJob) {
					_ = store.MarkRunning(job.RecordID)
					cur, err := config.LoadState(config.StateFile)
					if err != nil {
						_ = store.MarkFinished(job.RecordID, err)
						return
					}
					err = engine.DeployRepoCommitWithSteps(cur, job.Repo, job.Commit, job.InstallationID, nil, localCheckout, podman, store, job.RecordID)
					_ = store.MarkFinished(job.RecordID, err)
				}
			}

			const apiToken = "0123456789abcdef0123456789abcdef"
			mux := http.NewServeMux()
			api.NewServer(apiToken, github.DefaultClient(), localCheckout, podman, queue, store).Register(mux)
			srv := httptest.NewServer(mux)
			defer srv.Close()

			// 1. ctiral new <hostPort>:<containerPort>
			var newOut strings.Builder
			portMap := fmt.Sprintf("%d:%d", hostPort, tc.containerPort)
			if err := cli.RunNew(&newOut, strings.NewReader(srv.URL+"\n"), []string{portMap}); err != nil {
				t.Fatalf("RunNew() error = %v", err)
			}
			var pairingToken string
			for _, f := range strings.Fields(newOut.String()) {
				if config.IsPairingToken(f) {
					pairingToken = f
					break
				}
			}
			if pairingToken == "" {
				t.Fatalf("no pairing token in output:\n%s", newOut.String())
			}

			// 2. Create v1 repo & push to local bare GitHub.
			writeFiles(t, workDir, map[string]string{".gitignore": ".ctiral.json\n.ctiral.db\n.ctiral.db-*\n"})
			writeFiles(t, workDir, tc.filesV1)
			runGit(workDir, "init", "--quiet", "-b", "main")
			runGit(workDir, "add", ".")
			runGit(workDir, "commit", "--quiet", "-m", "v1")
			runGit(workDir, "remote", "add", "origin", "https://github.com/demo/"+tc.name+".git")
			runGit(workDir, "remote", "set-url", "--push", "origin", "file://"+bareRepo)
			runGit(workDir, "push", "--quiet", "-u", "origin", "main")

			// 3. ctiral add <CODIGO> -> links repo + runs deploy #1 (v1).
			var addOut strings.Builder
			if err := cli.RunAdd(&addOut, []string{pairingToken}); err != nil {
				t.Fatalf("RunAdd() error = %v\nout:\n%s", err, addOut.String())
			}
			waitForDeployCount(t, store, "demo/"+tc.name, 1)
			if realPodman {
				waitHTTPContains(t, fmt.Sprintf("http://127.0.0.1:%d/", hostPort), tc.name+"-v1")
			}

			// 4. Commit v2 and run `ctiral push --no-verify` -> runs deploy #2 (v2).
			writeFiles(t, workDir, tc.updateV2)
			runGit(workDir, "add", ".")
			runGit(workDir, "commit", "--quiet", "-m", "v2")
			var pushOut strings.Builder
			if err := cli.RunPush(&pushOut, []string{"--no-verify", "--quiet"}); err != nil {
				t.Fatalf("RunPush() error = %v\nout:\n%s", err, pushOut.String())
			}
			waitForDeployCount(t, store, "demo/"+tc.name, 2)
			if realPodman {
				waitHTTPContains(t, fmt.Sprintf("http://127.0.0.1:%d/", hostPort), tc.name+"-v2")
			} else {
				if len(seenVersions) != 2 || !strings.Contains(seenVersions[0], tc.name+"-v1") || !strings.Contains(seenVersions[1], tc.name+"-v2") {
					t.Fatalf("unexpected checked-out versions: %q", seenVersions)
				}
			}

			// 5. Verify SQLite history & build step auto-detect log.
			deploys, err := store.List("demo/"+tc.name, 10)
			if err != nil || len(deploys) != 2 {
				t.Fatalf("ListDeploys = (%+v, %v), want 2", deploys, err)
			}
			for _, d := range deploys {
				if d.Status != "ok" {
					t.Fatalf("deploy #%d status = %q (err=%q), want ok", d.ID, d.Status, d.Error)
				}
				if tc.wantStack != "" {
					steps, err := store.ListSteps(d.ID)
					if err != nil {
						t.Fatal(err)
					}
					found := false
					for _, s := range steps {
						if s.Name == "build" && strings.Contains(s.Output, "detectado "+tc.wantStack) {
							found = true
						}
					}
					if !found {
						t.Fatalf("deploy #%d build step missing 'detectado %s': %+v", d.ID, tc.wantStack, steps)
					}
				}
			}
		})
	}
}

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func reserveFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func waitForDeployCount(t *testing.T, store *storage.DeployStore, repo string, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		deploys, err := store.List(repo, want+2)
		if err == nil && len(deploys) >= want {
			allDone := true
			for _, d := range deploys[:want] {
				if d.Status == "queued" || d.Status == "running" {
					allDone = false
					break
				}
			}
			if allDone {
				for _, d := range deploys[:want] {
					if d.Status != "ok" {
						steps, _ := store.ListSteps(d.ID)
						t.Fatalf("deploy #%d of %s failed: status=%q err=%q steps=%+v", d.ID, repo, d.Status, d.Error, steps)
					}
				}
				return
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d finished deploys of %s", want, repo)
}

func waitHTTPContains(t *testing.T, targetURL, substr string) {
	t.Helper()
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(20 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		resp, err := client.Get(targetURL)
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			last = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, string(body))
			if resp.StatusCode == http.StatusOK && strings.Contains(string(body), substr) {
				return
			}
		} else {
			last = err.Error()
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("GET %s never returned %q (last: %s)", targetURL, substr, last)
}
