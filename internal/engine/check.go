package engine

import (
	"fmt"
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
	// CheckTimeout bounds each HTTP/TCP probe in CheckApps.
	CheckTimeout = 3 * time.Second

	publishedPortPattern = regexp.MustCompile(`(?:^|[\s,])(?:[0-9a-fA-F.:*\[\]]+:)?([0-9]{1,5})->[0-9]+/tcp`)
)

// CheckResult is the probe outcome for a managed container or registered project.
type CheckResult struct {
	App    string `json:"app"`
	State  string `json:"state"`
	Target string `json:"target"`
	Detail string `json:"detail"`
	OK     bool   `json:"ok"`
}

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

// CheckApps probes managed containers and registered projects via HTTP (with TCP fallback).
// If filter is non-empty, only the matching container name or GitHub repo is probed.
func CheckApps(filter string, podman docker.Runner) ([]CheckResult, error) {
	containers, err := podman.ListContainers()
	if err != nil {
		return nil, err
	}
	projects, err := config.ListProjects()
	if err != nil {
		return nil, err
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

	if query := strings.TrimSpace(filter); query != "" {
		queryRepo, _ := config.ParseGitHubRepo(query)
		var filtered []checkTarget
		for _, t := range targets {
			if t.name == query || (queryRepo != "" && strings.EqualFold(t.repo, queryRepo)) {
				filtered = append(filtered, t)
			}
		}
		if len(filtered) == 0 {
			return nil, fmt.Errorf("aplicación %q no encontrada", query)
		}
		targets = filtered
	}

	results := make([]CheckResult, 0, len(targets))
	for _, t := range targets {
		results = append(results, probeTarget(t))
	}
	return results, nil
}

func probeTarget(t checkTarget) CheckResult {
	if t.hasCont && !strings.HasPrefix(t.status, "Up") {
		detail := t.status
		if detail == "" {
			detail = "detenido"
		}
		return CheckResult{App: t.name, State: "DETENIDO", Target: "-", Detail: detail, OK: false}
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
	return CheckResult{App: t.name, State: "SIN_PUERTO", Target: "-", Detail: detail, OK: true}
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

func probeHTTPOrTCP(app, targetURL, tcpAddr string) CheckResult {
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
			return CheckResult{
				App:    app,
				State:  "OK",
				Target: targetURL,
				Detail: fmt.Sprintf("HTTP %d (%s)", resp.StatusCode, elapsed),
				OK:     true,
			}
		}
		return CheckResult{
			App:    app,
			State:  "ERROR",
			Target: targetURL,
			Detail: fmt.Sprintf("HTTP %d (%s)", resp.StatusCode, elapsed),
			OK:     false,
		}
	}

	// Fallback to TCP dial for non-HTTP services (e.g. databases, caches) on local ports.
	if tcpAddr != "" {
		tcpStart := time.Now()
		conn, tcpErr := net.DialTimeout("tcp", tcpAddr, CheckTimeout)
		tcpElapsed := time.Since(tcpStart).Round(time.Millisecond)
		if tcpErr == nil {
			conn.Close()
			return CheckResult{
				App:    app,
				State:  "OK",
				Target: tcpAddr,
				Detail: fmt.Sprintf("TCP (%s)", tcpElapsed),
				OK:     true,
			}
		}
	}

	return CheckResult{
		App:    app,
		State:  "NO_RESPONDE",
		Target: targetURL,
		Detail: err.Error(),
		OK:     false,
	}
}
