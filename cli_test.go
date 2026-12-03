package main

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestCLI(t *testing.T) {
	id := strings.Repeat("a", 64)
	inspect := []string{"container", "inspect", "--format", `{{.Id}} {{.Name}} {{index .Config.Labels "io.ctiral.managed"}}`, "--", "app"}
	base := []string{"run", "--detach", "--restart=unless-stopped", "--name", "app", "--label", managedLabel}
	podmanErr := errors.New("Podman unavailable")
	for _, tc := range []struct {
		name, lookup, output, wantErr string
		args                          []string
		calls                         [][]string
		podmanErr                     error
	}{
		{name: "help", args: []string{"--help"}, output: help},
		{name: "list", args: []string{"list"}, output: "app\n", calls: [][]string{{"ps", "--all", "--filter", "label=" + managedLabel, "--format", `table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}`}}},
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
			err := runCLI(&stdout, tc.args, func(args ...string) ([]byte, error) {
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
