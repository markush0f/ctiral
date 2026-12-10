package convert_test

import (
	"strings"
	"testing"

	"ctiral/internal/convert"
)

func TestQualifyImage(t *testing.T) {
	for _, tc := range []struct {
		in, want string
	}{
		{"nginx:alpine", "docker.io/library/nginx:alpine"},
		{"bitnami/redis:7", "docker.io/bitnami/redis:7"},
		{"ghcr.io/owner/app:1.0", "ghcr.io/owner/app:1.0"},
		{"localhost/myimg:dev", "localhost/myimg:dev"},
	} {
		if got := convert.QualifyImage(tc.in); got != tc.want {
			t.Errorf("QualifyImage(%q) = %q; want %q", tc.in, got, tc.want)
		}
	}
}

func TestParseDockerRun(t *testing.T) {
	args, err := convert.SplitShellArgs(`docker run -d --name mi-web -p 8081:80 -e APP_ENV=prod -e "MSG=hola mundo" -v ./html:/usr/share/nginx/html --restart always nginx:alpine`)
	if err != nil {
		t.Fatalf("SplitShellArgs() error = %v", err)
	}
	svc, err := convert.ParseDockerRun(args)
	if err != nil {
		t.Fatalf("ParseDockerRun() error = %v", err)
	}
	if svc.Name != "mi-web" || svc.Image != "docker.io/library/nginx:alpine" {
		t.Fatalf("unexpected svc: %+v", svc)
	}
	if len(svc.Ports) != 1 || svc.Ports[0].Host != 8081 || svc.Ports[0].Container != 80 {
		t.Fatalf("unexpected ports: %+v", svc.Ports)
	}
	if svc.Env["APP_ENV"] != "prod" || svc.Env["MSG"] != "hola mundo" {
		t.Fatalf("unexpected env: %+v", svc.Env)
	}

	cmd := convert.FormatPodmanCommand(svc)
	for _, want := range []string{
		"podman run --detach --restart=unless-stopped --name mi-web --label io.ctiral.managed=true",
		"--publish 127.0.0.1:8081:80",
		"--env APP_ENV=prod",
		"--env 'MSG=hola mundo'",
		"--volume ./html:/usr/share/nginx/html",
		"-- docker.io/library/nginx:alpine",
	} {
		if !strings.Contains(cmd, want) {
			t.Errorf("FormatPodmanCommand missing %q\ngot: %s", want, cmd)
		}
	}

	if got := convert.FormatCtiralCommand(svc); got != "ctiral deploy mi-web docker.io/library/nginx:alpine 8081:80" {
		t.Errorf("FormatCtiralCommand = %q", got)
	}

	joinedWarnings := strings.Join(svc.Warnings, "\n")
	for _, want := range []string{"cualificada", "SELinux", "Quadlet"} {
		if !strings.Contains(joinedWarnings, want) {
			t.Errorf("expected warning containing %q; got:\n%s", want, joinedWarnings)
		}
	}
}

func TestParseCompose(t *testing.T) {
	compose := `
version: "3.8"
services:
  web:
    image: nginx:alpine # web server
    container_name: frontend
    ports:
      - "8081:80"
    environment:
      NODE_ENV: production
      API_URL: "http://api:3000"
    volumes:
      - ./dist:/usr/share/nginx/html
      - /var/run/docker.sock:/var/run/docker.sock
    restart: always
  cache:
    image: redis:7-alpine
    ports:
      - "127.0.0.1:6379:6379"
    environment:
      - REDIS_PASSWORD=secret
`
	services, err := convert.ParseCompose([]byte(compose))
	if err != nil {
		t.Fatalf("ParseCompose() error = %v", err)
	}
	if len(services) != 2 {
		t.Fatalf("len(services) = %d; want 2", len(services))
	}

	web := services[0]
	if web.Name != "frontend" || web.Image != "docker.io/library/nginx:alpine" {
		t.Fatalf("unexpected web: %+v", web)
	}
	if web.Env["NODE_ENV"] != "production" || web.Env["API_URL"] != "http://api:3000" {
		t.Fatalf("unexpected web env: %+v", web.Env)
	}
	if !strings.Contains(strings.Join(web.Warnings, "\n"), "docker.sock") {
		t.Errorf("expected docker.sock warning, got %v", web.Warnings)
	}

	cache := services[1]
	if cache.Name != "cache" || cache.Env["REDIS_PASSWORD"] != "secret" || len(cache.Ports) != 1 || cache.Ports[0].Host != 6379 {
		t.Fatalf("unexpected cache: %+v", cache)
	}
}
