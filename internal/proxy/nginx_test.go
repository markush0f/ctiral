package proxy_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"ctiral/internal/config"
	"ctiral/internal/proxy"
)

func TestRenderNginxConf(t *testing.T) {
	st := config.AppState{
		PublicURL: "https://panel.example.com",
		Repos:     []string{"owner/web", "owner/noport"},
		Ports:     map[string]string{"owner/web": "8081:80"},
		Domains: map[string]string{
			"owner/web":    "web.example.com",
			"owner/noport": "skip.example.com",
		},
		NginxRoutes: map[string]string{
			"api.example.com": "127.0.0.1:8082",
			"bad;inject.com":  "127.0.0.1:9999",
			"evil.example.com": "http://other:80",
		},
	}

	got := proxy.RenderNginxConf(st)
	for _, want := range []string{
		"server_name api.example.com;",
		"proxy_pass http://127.0.0.1:8082;",
		"server_name panel.example.com;",
		"proxy_pass http://127.0.0.1:8090;",
		"server_name web.example.com;",
		"proxy_pass http://127.0.0.1:8081;",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("RenderNginxConf missing %q\ngot:\n%s", want, got)
		}
	}
	for _, forbidden := range []string{"skip.example.com", "bad;inject.com", "evil.example.com"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("RenderNginxConf should not include %q", forbidden)
		}
	}
}

func TestSyncNginxAndRollbackOnInvalidConfig(t *testing.T) {
	dir := t.TempDir()
	confPath := filepath.Join(dir, "ctiral.conf")
	t.Setenv("CTIRAL_NGINX_CONF", confPath)

	st := config.AppState{
		NginxRoutes: map[string]string{"app.example.com": "127.0.0.1:8081"},
	}

	var calls [][]string
	path, err := proxy.SyncNginx(st, func(args ...string) ([]byte, error) {
		calls = append(calls, args)
		return []byte("ok\n"), nil
	})
	if err != nil {
		t.Fatalf("SyncNginx() error = %v", err)
	}
	if path != confPath {
		t.Fatalf("path = %q; want %q", path, confPath)
	}
	wantCalls := [][]string{{"-t"}, {"-s", "reload"}}
	if !reflect.DeepEqual(calls, wantCalls) {
		t.Fatalf("calls = %v; want %v", calls, wantCalls)
	}
	firstContent, err := os.ReadFile(confPath)
	if err != nil || !strings.Contains(string(firstContent), "app.example.com") {
		t.Fatalf("written conf = (%q, %v)", string(firstContent), err)
	}

	// Simulate nginx -t failure on next sync and verify rollback to previous file.
	st2 := config.AppState{
		NginxRoutes: map[string]string{"new.example.com": "127.0.0.1:9000"},
	}
	_, err = proxy.SyncNginx(st2, func(args ...string) ([]byte, error) {
		if args[0] == "-t" {
			return nil, errors.New("syntax error")
		}
		t.Fatalf("reload should not run when nginx -t fails")
		return nil, nil
	})
	if err == nil || !strings.Contains(err.Error(), "revertidos") {
		t.Fatalf("expected rollback error, got %v", err)
	}
	restored, err := os.ReadFile(confPath)
	if err != nil || string(restored) != string(firstContent) {
		t.Fatalf("file was not rolled back: got %q; want %q", string(restored), string(firstContent))
	}
}
