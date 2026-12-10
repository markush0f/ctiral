package proxy

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"

	"ctiral/internal/config"
)

const DefaultNginxConf = ".ctiral.nginx.conf"

var loopbackTargetPattern = regexp.MustCompile(`^127\.0\.0\.1:[1-9][0-9]{0,4}$`)

type NginxRunner func(...string) ([]byte, error)

type NginxRoute struct {
	Domain string
	Target string
	Source string
}

// RunNginx invokes the nginx binary directly without a shell.
func RunNginx(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nginx", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return out, errors.New("nginx superó el tiempo de espera")
		}
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return out, fmt.Errorf("nginx %s: %s", strings.Join(args, " "), msg)
		}
		return out, fmt.Errorf("nginx %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// NginxConfPath returns the target path for the managed Nginx configuration file.
func NginxConfPath() string {
	if v := strings.TrimSpace(os.Getenv("CTIRAL_NGINX_CONF")); v != "" {
		return v
	}
	return DefaultNginxConf
}

// CollectNginxRoutes merges project domains, manual Nginx routes, and Ctiral's PublicURL.
func CollectNginxRoutes(st config.AppState) []NginxRoute {
	var routes []NginxRoute
	seen := make(map[string]bool)

	for _, repo := range st.Repos {
		key := strings.ToLower(repo)
		domain, err := config.ValidateDomain(st.Domains[key])
		if err != nil || domain == "" || seen[domain] {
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
		routes = append(routes, NginxRoute{
			Domain: domain,
			Target: fmt.Sprintf("127.0.0.1:%d", hostPort),
			Source: repo,
		})
	}

	manualDomains := make([]string, 0, len(st.NginxRoutes))
	for d := range st.NginxRoutes {
		manualDomains = append(manualDomains, d)
	}
	sort.Strings(manualDomains)
	for _, rawDomain := range manualDomains {
		domain, err := config.ValidateDomain(rawDomain)
		if err != nil || domain == "" || seen[domain] {
			continue
		}
		target := strings.TrimSpace(st.NginxRoutes[rawDomain])
		if !loopbackTargetPattern.MatchString(target) {
			continue
		}
		seen[domain] = true
		routes = append(routes, NginxRoute{
			Domain: domain,
			Target: target,
			Source: "manual",
		})
	}

	if st.PublicURL != "" {
		if u, err := url.Parse(st.PublicURL); err == nil {
			host := strings.ToLower(u.Hostname())
			if config.DomainPattern.MatchString(host) && !seen[host] {
				routes = append(routes, NginxRoute{
					Domain: host,
					Target: config.WebhookListen,
					Source: "ctiral",
				})
			}
		}
	}

	sort.Slice(routes, func(i, j int) bool { return routes[i].Domain < routes[j].Domain })
	return routes
}

// RenderNginxConf builds an Nginx reverse-proxy config for all active routes.
func RenderNginxConf(st config.AppState) string {
	routes := CollectNginxRoutes(st)
	var b strings.Builder
	b.WriteString("# Managed by Ctiral - do not edit manually\n")
	for _, r := range routes {
		fmt.Fprintf(&b, `server {
    listen 80;
    server_name %s;

    location / {
        proxy_pass http://%s;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
    }
}
`, r.Domain, r.Target)
	}
	return b.String()
}

// SyncNginx writes the Nginx config atomically, validates with `nginx -t` (rolling back on failure),
// and reloads Nginx via `nginx -s reload`.
func SyncNginx(st config.AppState, run NginxRunner) (string, error) {
	path := NginxConfPath()
	content := RenderNginxConf(st)

	prevData, prevErr := os.ReadFile(path)
	hadPrev := prevErr == nil
	if prevErr != nil && !errors.Is(prevErr, os.ErrNotExist) {
		return path, fmt.Errorf("no se pudo leer %s: %w", path, prevErr)
	}

	if err := writeFileAtomic(path, content); err != nil {
		return path, fmt.Errorf("no se pudo escribir %s: %w", path, err)
	}

	if _, err := run("-t"); err != nil {
		if hadPrev {
			_ = writeFileAtomic(path, string(prevData))
		} else {
			_ = os.Remove(path)
		}
		return path, fmt.Errorf("validación fallida (cambios revertidos): %w", err)
	}

	if _, err := run("-s", "reload"); err != nil {
		return path, fmt.Errorf("configuración válida en %s, pero falló reload: %w", path, err)
	}

	return path, nil
}
