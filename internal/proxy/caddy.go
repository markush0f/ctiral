package proxy

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ctiral/internal/config"
)

const (
	DefaultCaddyAdmin = "http://127.0.0.1:2019"
	DefaultCaddyfile  = ".ctiral.Caddyfile"
)

type SyncResult struct {
	CaddyfilePath string `json:"caddyfile_path"`
	Synced        bool   `json:"synced"`
	Warning       string `json:"warning,omitempty"`
}

type route struct {
	domain string
	target string
}

// RenderCaddyfile builds a Caddyfile for all projects with a domain and published port.
// When st.PublicURL is set to a valid domain, it also routes it to Ctiral's local listener.
func RenderCaddyfile(st config.AppState) string {
	var routes []route
	seen := make(map[string]bool)

	for _, repo := range st.Repos {
		key := strings.ToLower(repo)
		domain, err := config.ValidateDomain(st.Domains[key])
		if err != nil || domain == "" {
			continue
		}
		rawPort := st.Ports[key]
		if rawPort == "" {
			continue
		}
		hostPort, _, err := config.ParsePortMapping(rawPort)
		if err != nil || hostPort == 0 {
			continue
		}
		seen[domain] = true
		routes = append(routes, route{
			domain: domain,
			target: fmt.Sprintf("127.0.0.1:%d", hostPort),
		})
	}

	if st.PublicURL != "" {
		if u, err := url.Parse(st.PublicURL); err == nil {
			host := strings.ToLower(u.Hostname())
			if config.DomainPattern.MatchString(host) && !seen[host] {
				routes = append(routes, route{
					domain: host,
					target: config.WebhookListen,
				})
			}
		}
	}

	sort.Slice(routes, func(i, j int) bool { return routes[i].domain < routes[j].domain })

	var b strings.Builder
	b.WriteString("# Managed by Ctiral - do not edit manually\n")
	for _, r := range routes {
		fmt.Fprintf(&b, "%s {\n\treverse_proxy %s\n}\n", r.domain, r.target)
	}
	return b.String()
}

func caddyAdminURL() string {
	if v := strings.TrimSpace(os.Getenv("CTIRAL_CADDY_ADMIN")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return DefaultCaddyAdmin
}

func caddyfilePath() string {
	if v := strings.TrimSpace(os.Getenv("CTIRAL_CADDYFILE")); v != "" {
		return v
	}
	return DefaultCaddyfile
}

func writeFileAtomic(path, content string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".ctiral-caddy-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := f.Chmod(0o644); err != nil {
		f.Close()
		return err
	}
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// SyncCaddy writes the Caddyfile atomically and reloads a running Caddy instance via its Admin API.
// If Caddy is not reachable, Synced is false with a Warning while the Caddyfile is still saved.
func SyncCaddy(st config.AppState) SyncResult {
	content := RenderCaddyfile(st)
	path := caddyfilePath()
	res := SyncResult{CaddyfilePath: path}

	if err := writeFileAtomic(path, content); err != nil {
		res.Warning = fmt.Sprintf("no se pudo escribir %s: %v", path, err)
		return res
	}

	client := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequest(http.MethodPost, caddyAdminURL()+"/load", strings.NewReader(content))
	if err != nil {
		res.Warning = err.Error()
		return res
	}
	req.Header.Set("Content-Type", "text/caddyfile")
	resp, err := client.Do(req)
	if err != nil {
		res.Warning = fmt.Sprintf("Caddyfile guardado en %s, pero Caddy Admin no responde (%v)", path, err)
		return res
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		res.Warning = fmt.Sprintf("Caddy rechazó la configuración (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
		return res
	}
	res.Synced = true
	return res
}
