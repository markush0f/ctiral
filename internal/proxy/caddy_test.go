package proxy_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ctiral/internal/config"
	"ctiral/internal/proxy"
)

func TestRenderAndSyncCaddy(t *testing.T) {
	st := config.AppState{
		PublicURL: "https://panel.example.com",
		Repos:     []string{"owner/app1", "owner/noport"},
		Ports:     map[string]string{"owner/app1": "8081:80"},
		Domains: map[string]string{
			"owner/app1":   "app1.example.com",
			"owner/noport": "ignored.example.com",
		},
	}

	got := proxy.RenderCaddyfile(st)
	if !strings.Contains(got, "app1.example.com {\n\treverse_proxy 127.0.0.1:8081\n}") {
		t.Fatalf("missing app1 route:\n%s", got)
	}
	if !strings.Contains(got, "panel.example.com {\n\treverse_proxy 127.0.0.1:8090\n}") {
		t.Fatalf("missing panel route:\n%s", got)
	}
	if strings.Contains(got, "ignored.example.com") {
		t.Fatalf("project without port must not be routed:\n%s", got)
	}

	var received string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/load" || r.Header.Get("Content-Type") != "text/caddyfile" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		b, _ := io.ReadAll(r.Body)
		received = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	caddyfile := filepath.Join(t.TempDir(), "Caddyfile")
	t.Setenv("CTIRAL_CADDY_ADMIN", srv.URL)
	t.Setenv("CTIRAL_CADDYFILE", caddyfile)

	res := proxy.SyncCaddy(st)
	if !res.Synced || res.Warning != "" {
		t.Fatalf("SyncCaddy() = %+v, want synced", res)
	}
	if received != got {
		t.Fatalf("Caddy Admin received:\n%s\nwant:\n%s", received, got)
	}
	saved, err := os.ReadFile(caddyfile)
	if err != nil || string(saved) != got {
		t.Fatalf("saved Caddyfile = (%q, %v)", string(saved), err)
	}
}
