package cli_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"ctiral/internal/cli"
	"ctiral/internal/config"
	"ctiral/internal/github"
	"ctiral/internal/runtime/docker"
)

func TestCLI(t *testing.T) {
	id := strings.Repeat("a", 64)
	inspect := []string{"container", "inspect", "--format", `{{.Id}} {{.Name}} {{index .Config.Labels "io.ctiral.managed"}}`, "--", "app"}
	base := []string{"run", "--detach", "--restart=unless-stopped", "--name", "app", "--label", docker.ManagedLabel}
	podmanErr := errors.New("Podman unavailable")
	for _, tc := range []struct {
		name, lookup, output, wantErr string
		args                          []string
		calls                         [][]string
		podmanErr                     error
	}{
		{name: "help", args: []string{"--help"}, output: cli.Help},
		{name: "list", args: []string{"list"}, output: "app\n", calls: [][]string{{"ps", "--all", "--filter", "label=" + docker.ManagedLabel, "--format", `table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}`}}},
		{name: "deploy without port", args: []string{"deploy", "app", "nginx"}, output: id + "\n", calls: [][]string{append(base, "--", "nginx")}},
		{name: "deploy with local port", args: []string{"deploy", "app", "nginx", "8081:80"}, output: id + "\n", calls: [][]string{append(base, "--publish", "127.0.0.1:8081:80", "--", "nginx")}},
		{name: "reject invalid ports", args: []string{"deploy", "app", "nginx", "8081:65536"}, wantErr: "ambos puertos"},
		{name: "reject image option", args: []string{"deploy", "app", "--privileged"}, wantErr: "imagen inválidos"},
		{name: "start managed", args: []string{"start", "app"}, lookup: id + " app true\n", output: id + "\n", calls: [][]string{inspect, {"start", id}}},
		{name: "stop managed", args: []string{"stop", "app"}, lookup: id + " /app true\n", output: id + "\n", calls: [][]string{inspect, {"stop", id}}},
		{name: "logs managed", args: []string{"logs", "app"}, lookup: id + " app true\n", output: "ready\n", calls: [][]string{inspect, {"logs", "--tail", "200", id}}},
		{name: "rm managed", args: []string{"rm", "app"}, lookup: id + " app true\n", output: id + "\n", calls: [][]string{inspect, {"rm", "--force", id}}},
		{name: "reject invalid logs name", args: []string{"logs", "--all"}, wantErr: "uso: ctiral logs NOMBRE"},
		{name: "reject invalid rm name", args: []string{"rm"}, wantErr: "uso: ctiral rm NOMBRE"},
		{name: "refuse unmanaged rm", args: []string{"rm", "app"}, lookup: id + " app \n", wantErr: "no es un contenedor gestionado", calls: [][]string{inspect}},
		{name: "refuse unmanaged", args: []string{"stop", "app"}, lookup: id + " app \n", wantErr: "no es un contenedor gestionado", calls: [][]string{inspect}},
		{name: "refuse name mismatch", args: []string{"stop", "app"}, lookup: id + " other true\n", wantErr: "no es un contenedor gestionado", calls: [][]string{inspect}},
		{name: "propagate Podman error", args: []string{"stop", "app"}, wantErr: podmanErr.Error(), podmanErr: podmanErr, calls: [][]string{inspect}},
		{name: "reject missing login url", args: []string{"login"}, wantErr: "uso: ctiral login"},
		{name: "reject extra repos arg", args: []string{"repos", "extra"}, wantErr: "uso: ctiral repos"},
		{name: "reject invalid add repo", args: []string{"add", "not-a-repo"}, wantErr: "repositorio inválido"},
		{name: "reject invalid env usage", args: []string{"env"}, wantErr: "uso: ctiral env"},
		{name: "reject invalid volume usage", args: []string{"volume"}, wantErr: "uso: ctiral volume"},
		{name: "reject invalid branch usage", args: []string{"branch", "owner/repo"}, wantErr: "uso: ctiral branch"},
		{name: "reject invalid redeploy usage", args: []string{"redeploy"}, wantErr: "uso: ctiral redeploy"},
		{name: "reject extra history arg", args: []string{"history", "a", "b"}, wantErr: "uso: ctiral history"},
		{name: "reject extra projects arg", args: []string{"projects", "extra"}, wantErr: "uso: ctiral projects"},
		{name: "reject missing remove arg", args: []string{"remove"}, wantErr: "uso: ctiral remove"},
		{name: "reject extra set-password arg", args: []string{"set-password", "a", "b"}, wantErr: "uso: ctiral set-password"},
		{name: "reject extra token arg", args: []string{"token", "extra"}, wantErr: "uso: ctiral token"},
		{name: "reject extra serve arg", args: []string{"serve", "extra"}, wantErr: "uso: ctiral serve"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls [][]string
			var stdout strings.Builder
			err := cli.Run(&stdout, tc.args, func(args ...string) ([]byte, error) {
				calls = append(calls, args)
				if args[0] == "container" {
					return []byte(tc.lookup), tc.podmanErr
				}
				return []byte(tc.output), tc.podmanErr
			})
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("error = %v; want %q", err, tc.wantErr)
			}
			if stdout.String() != tc.output || !reflect.DeepEqual(calls, tc.calls) {
				t.Fatalf("stdout = %q, Podman calls = %q; want %q, %q", stdout.String(), calls, tc.output, tc.calls)
			}
		})
	}
}

func TestRunAddProjectsEnvVolumeBranchAndInteractive(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	if err := config.SaveState(config.StateFile, config.AppState{
		AppID:         99,
		AppSlug:       "ctiral-demo",
		PrivateKeyPEM: pemKey,
		WebhookSecret: strings.Repeat("s", 40),
	}); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	if err := cli.RunAdd(&out, []string{"https://github.com/markush0f/ctiral", "8081:80"}); err != nil {
		t.Fatalf("RunAdd() error = %v", err)
	}
	if err := cli.RunEnv(&out, []string{"set", "markush0f/ctiral", "DB_URL=postgres://db"}); err != nil {
		t.Fatalf("RunEnv set: %v", err)
	}
	if err := cli.RunVolume(&out, []string{"add", "markush0f/ctiral", "appdata:/var/data"}); err != nil {
		t.Fatalf("RunVolume add: %v", err)
	}
	if err := cli.RunBranch(&out, []string{"markush0f/ctiral", "production"}); err != nil {
		t.Fatalf("RunBranch: %v", err)
	}
	out.Reset()
	if err := cli.RunProjects(&out); err != nil || !strings.Contains(out.String(), "markush0f/ctiral\tmarkush0f-ctiral\tproduction\t8081:80") {
		t.Fatalf("RunProjects = (%q, %v)", out.String(), err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/installations":
			_, _ = w.Write([]byte(`[{"id":7}]`))
		case "/app/installations/7/access_tokens":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs_repo_tok"}`))
		case "/installation/repositories":
			_, _ = w.Write([]byte(`{"repositories":[{"full_name":"markush0f/ctiral"},{"full_name":"markush0f/app2"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	gh := github.Client{APIBase: srv.URL, HTTP: srv.Client()}

	out.Reset()
	if err := cli.RunAddInteractive(&out, strings.NewReader("2\n8082:80\n"), gh); err != nil {
		t.Fatalf("RunAddInteractive() error = %v", err)
	}
	if err := cli.RunRemove(&out, []string{"markush0f/ctiral"}); err != nil {
		t.Fatalf("RunRemove() error = %v", err)
	}
}
