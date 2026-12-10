package cli

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ctiral/internal/config"
	"ctiral/internal/runtime/docker"
)

var (
	// CheckTimeout bounds each HTTP/TCP probe in ctiral check.
	CheckTimeout = 3 * time.Second

	publishedPortPattern = regexp.MustCompile(`(?:^|[\s,])(?:[0-9a-fA-F.:*\[\]]+:)?([0-9]{1,5})->[0-9]+/tcp`)
)

type checkTarget struct {
	name        string
	repo        string
	status      string
	ports       string
	projectPort string
	healthcheck string
	domain      string
	hasCont     bool
}

type checkResult struct {
	app    string
	state  string
	target string
	detail string
	ok     bool
}

// RunCheck probes managed containers and registered projects via HTTP (with TCP fallback).
func RunCheck(w io.Writer, args []string, podman docker.Runner) error {
	if len(args) > 1 {
		return errors.New("uso: ctiral check [NOMBRE]")
	}

	containers, err := podman.ListContainers()
	if err != nil {
		return err
	}
	projects, err := config.ListProjects()
	if err != nil {
		return err
	}

	projByContainer := make(map[string]config.ProjectInfo, len(projects))
	for _, p := range projects {
		projByContainer[p.Container] = p
	}

	var targets []checkTarget
	seen := make(map[string]bool, len(containers))
	for _, c := range containers {
		seen[c.Name] = true
		p := projByContainer[c.Name]
		targets = append(targets, checkTarget{
			name:        c.Name,
			repo:        p.Repo,
			status:      c.Status,
			ports:       c.Ports,
			projectPort: p.Port,
			healthcheck: p.Healthcheck,
			domain:      p.Domain,
			hasCont:     true,
		})
	}
	for _, p := range projects {
		if seen[p.Container] {
			continue
		}
		targets = append(targets, checkTarget{
			name:        p.Container,
			repo:        p.Repo,
			projectPort: p.Port,
			healthcheck: p.Healthcheck,
			domain:      p.Domain,
		})
	}

	if len(args) == 1 {
		query := strings.TrimSpace(args[0])
		queryRepo, _ := config.ParseGitHubRepo(query)
		var filtered []checkTarget
		for _, t := range targets {
			if t.name == query || (queryRepo != "" && strings.EqualFold(t.repo, queryRepo)) {
				filtered = append(filtered, t)
			}
		}
		if len(filtered) == 0 {
			return fmt.Errorf("aplicación %q no encontrada", query)
		}
		targets = filtered
	}

	if len(targets) == 0 {
		_, err := fmt.Fprintln(w, "No hay aplicaciones gestionadas.")
		return err
	}

	if _, err := fmt.Fprintln(w, "APP\tESTADO\tDESTINO\tDETALLE"); err != nil {
		return err
	}

	failed := 0
	for _, t := range targets {
		res := probeTarget(t)
		if !res.ok {
			failed++
		}
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", res.app, res.state, res.target, res.detail); err != nil {
			return err
		}
	}

	if failed > 0 {
		return fmt.Errorf("%d aplicación(es) no responden", failed)
	}
	return nil
}

func probeTarget(t checkTarget) checkResult {
	if t.hasCont && !strings.HasPrefix(t.status, "Up") {
		detail := t.status
		if detail == "" {
			detail = "detenido"
		}
		return checkResult{app: t.name, state: "DETENIDO", target: "-", detail: detail, ok: false}
	}

	path := t.healthcheck
	if path == "" {
		path = "/"
	}

	hostPort := extractHostPort(t.ports, t.projectPort)
	if hostPort != 0 {
		addr := fmt.Sprintf("127.0.0.1:%d", hostPort)
		targetURL := fmt.Sprintf("http://%s%s", addr, path)
		return probeHTTPOrTCP(t.name, targetURL, addr)
	}

	if t.domain != "" {
		targetURL := fmt.Sprintf("https://%s%s", t.domain, path)
		return probeHTTPOrTCP(t.name, targetURL, "")
	}

	detail := t.status
	if detail == "" {
		detail = "sin contenedor ni puerto"
	}
	return checkResult{app: t.name, state: "SIN_PUERTO", target: "-", detail: detail, ok: true}
}

func extractHostPort(podmanPorts, projectPort string) uint64 {
	if m := publishedPortPattern.FindStringSubmatch(podmanPorts); len(m) == 2 {
		if p, err := strconv.ParseUint(m[1], 10, 16); err == nil && p > 0 {
			return p
		}
	}
	if projectPort != "" {
		if host, _, err := config.ParsePortMapping(projectPort); err == nil && host > 0 {
			return host
		}
	}
	return 0
}

func probeHTTPOrTCP(app, targetURL, tcpAddr string) checkResult {
	client := &http.Client{
		Timeout: CheckTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	start := time.Now()
	resp, err := client.Get(targetURL)
	elapsed := time.Since(start).Round(time.Millisecond)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 400 {
			return checkResult{
				app:    app,
				state:  "OK",
				target: targetURL,
				detail: fmt.Sprintf("HTTP %d (%s)", resp.StatusCode, elapsed),
				ok:     true,
			}
		}
		return checkResult{
			app:    app,
			state:  "ERROR",
			target: targetURL,
			detail: fmt.Sprintf("HTTP %d (%s)", resp.StatusCode, elapsed),
			ok:     false,
		}
	}

	// Fallback to TCP dial for non-HTTP services (e.g. databases, caches) on local ports.
	if tcpAddr != "" {
		tcpStart := time.Now()
		conn, tcpErr := net.DialTimeout("tcp", tcpAddr, CheckTimeout)
		tcpElapsed := time.Since(tcpStart).Round(time.Millisecond)
		if tcpErr == nil {
			conn.Close()
			return checkResult{
				app:    app,
				state:  "OK",
				target: tcpAddr,
				detail: fmt.Sprintf("TCP (%s)", tcpElapsed),
				ok:     true,
			}
		}
	}

	return checkResult{
		app:    app,
		state:  "NO_RESPONDE",
		target: targetURL,
		detail: err.Error(),
		ok:     false,
	}
}
