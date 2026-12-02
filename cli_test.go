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
	base := []string{"run", "--detach", "--name", "app", "--label", managedLabel}
	dockerErr := errors.New("Docker unavailable")
	for _, tc := range []struct {
		name, lookup, output, wantErr string
		args                          []string
		calls                         [][]string
		dockerErr                     error
	}{
		{name: "help", args: []string{"--help"}, output: help},
		{name: "list", args: []string{"list"}, output: "app\n", calls: [][]string{{"ps", "--all", "--filter", "label=" + managedLabel, "--format", `table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}`}}},
		{name: "deploy without port", args: []string{"deploy", "app", "nginx"}, output: id + "\n", calls: [][]string{append(base, "--", "nginx")}},
		{name: "deploy with local port", args: []string{"deploy", "app", "nginx", "8081:80"}, output: id + "\n", calls: [][]string{append(base, "--publish", "127.0.0.1:8081:80", "--", "nginx")}},
		{name: "reject invalid ports", args: []string{"deploy", "app", "nginx", "8081:65536"}, wantErr: "ambos puertos"},
		{name: "reject image option", args: []string{"deploy", "app", "--privileged"}, wantErr: "imagen inválidos"},
		{name: "start managed", args: []string{"start", "app"}, lookup: id + " /app true\n", output: id + "\n", calls: [][]string{inspect, {"start", id}}},
		{name: "stop managed", args: []string{"stop", "app"}, lookup: id + " /app true\n", output: id + "\n", calls: [][]string{inspect, {"stop", id}}},
		{name: "refuse unmanaged", args: []string{"stop", "app"}, lookup: id + " /app \n", wantErr: "no es un contenedor gestionado", calls: [][]string{inspect}},
		{name: "refuse name mismatch", args: []string{"stop", "app"}, lookup: id + " /other true\n", wantErr: "no es un contenedor gestionado", calls: [][]string{inspect}},
		{name: "propagate Docker error", args: []string{"stop", "app"}, wantErr: dockerErr.Error(), dockerErr: dockerErr, calls: [][]string{inspect}},
		{name: "reject extra login arg", args: []string{"login", "extra"}, wantErr: "uso: ctiral login"},
		{name: "reject invalid add repo", args: []string{"add", "not-a-repo"}, wantErr: "repositorio inválido"},
		{name: "reject extra serve arg", args: []string{"serve", "extra"}, wantErr: "uso: ctiral serve"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls [][]string
			var stdout strings.Builder
			err := runCLI(&stdout, tc.args, func(args ...string) ([]byte, error) {
				calls = append(calls, args)
				if args[0] == "container" {
					return []byte(tc.lookup), tc.dockerErr
				}
				return []byte(tc.output), tc.dockerErr
			})
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("error = %v; want %q", err, tc.wantErr)
			}
			if stdout.String() != tc.output || !reflect.DeepEqual(calls, tc.calls) {
				t.Fatalf("stdout = %q, Docker calls = %q; want %q, %q", stdout.String(), calls, tc.output, tc.calls)
			}
		})
	}
}
