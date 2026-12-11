package api

import (
	"net/http"
	"strings"

	"ctiral/internal/config"
	"ctiral/internal/convert"
	"ctiral/internal/engine"
	"ctiral/internal/proxy"
	"ctiral/internal/runtime/docker"
)

func (a *Server) nginxRunner() proxy.NginxRunner {
	if a.NginxRunner != nil {
		return a.NginxRunner
	}
	return proxy.RunNginx
}

func (a *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (a *Server) handleCheckApps(w http.ResponseWriter, r *http.Request) {
	filter := r.PathValue("name")
	results, err := engine.CheckApps(filter, a.podman)
	if err != nil {
		status := http.StatusInternalServerError
		if strings.Contains(err.Error(), "no encontrada") {
			status = http.StatusNotFound
		}
		writeJSONError(w, status, err.Error())
		return
	}
	allOK := true
	for _, res := range results {
		if !res.OK {
			allOK = false
			break
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      allOK,
		"results": results,
	})
}

func (a *Server) handleCreatePairing(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL    string `json:"url"`
		Port   string `json:"port"`
		Domain string `json:"domain"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	token, resolvedURL, err := config.CreatePairingCode(body.URL, body.Port, body.Domain)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{
		"token":  token,
		"url":    resolvedURL,
		"port":   strings.TrimSpace(body.Port),
		"domain": strings.TrimSpace(body.Domain),
	})
}

func (a *Server) handleSetGitToken(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if strings.TrimSpace(body.Token) == "" {
		writeJSONError(w, http.StatusBadRequest, "token requerido")
		return
	}
	if err := config.SetGitToken(body.Token); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"configured": true})
}

func (a *Server) handleClearGitToken(w http.ResponseWriter, r *http.Request) {
	if err := config.SetGitToken(""); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"configured": false})
}

func (a *Server) handleListNginxRoutes(w http.ResponseWriter, r *http.Request) {
	st, err := config.LoadState(config.StateFile)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	routes := proxy.CollectNginxRoutes(st)
	if routes == nil {
		routes = []proxy.NginxRoute{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"routes": routes})
}

func (a *Server) handleAddNginxRoute(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Domain string `json:"domain"`
		Target string `json:"target"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	domain, target, err := config.SetNginxRoute(body.Domain, body.Target)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"domain": domain, "target": target})
}

func (a *Server) handleRemoveNginxRoute(w http.ResponseWriter, r *http.Request) {
	domain, err := config.RemoveNginxRoute(r.PathValue("domain"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"removed": domain})
}

func (a *Server) handleRenderNginx(w http.ResponseWriter, r *http.Request) {
	st, err := config.LoadState(config.StateFile)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"config": proxy.RenderNginxConf(st)})
}

func (a *Server) handleSyncNginx(w http.ResponseWriter, r *http.Request) {
	st, err := config.LoadState(config.StateFile)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	path, err := proxy.SyncNginx(st, a.nginxRunner())
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": path})
}

func (a *Server) handleNginxCommand(args ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		out, err := a.nginxRunner()(args...)
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, strings.TrimSpace(string(out))+" "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"output": strings.TrimSpace(string(out))})
	}
}

type convertedServiceResponse struct {
	Name        string   `json:"name"`
	Image       string   `json:"image"`
	Podman      string   `json:"podman"`
	Ctiral      string   `json:"ctiral,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
	Deployed    bool     `json:"deployed,omitempty"`
	ContainerID string   `json:"containerId,omitempty"`
}

func (a *Server) handleConvert(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Input string `json:"input"`
		Apply bool   `json:"apply"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	trimmed := strings.TrimSpace(body.Input)
	if trimmed == "" {
		writeJSONError(w, http.StatusBadRequest, "input requerido (docker run ... o YAML de docker-compose)")
		return
	}

	var (
		services []convert.Service
		err      error
	)
	if strings.HasPrefix(trimmed, "docker ") {
		parts, splitErr := convert.SplitShellArgs(trimmed)
		if splitErr != nil {
			writeJSONError(w, http.StatusBadRequest, splitErr.Error())
			return
		}
		svc, parseErr := convert.ParseDockerRun(parts)
		if parseErr != nil {
			writeJSONError(w, http.StatusBadRequest, parseErr.Error())
			return
		}
		services = []convert.Service{svc}
	} else {
		services, err = convert.ParseCompose([]byte(body.Input))
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	resp := make([]convertedServiceResponse, 0, len(services))
	for _, svc := range services {
		item := convertedServiceResponse{
			Name:     svc.Name,
			Image:    svc.Image,
			Podman:   convert.FormatPodmanCommand(svc),
			Ctiral:   convert.FormatCtiralCommand(svc),
			Warnings: svc.Warnings,
		}
		if body.Apply {
			if svc.Image == "" {
				writeJSONError(w, http.StatusBadRequest, "no se puede desplegar "+svc.Name+" con apply: no tiene imagen")
				return
			}
			if !config.NamePattern.MatchString(svc.Name) || !config.ImagePattern.MatchString(svc.Image) {
				writeJSONError(w, http.StatusBadRequest, "nombre o imagen inválidos para desplegar")
				return
			}
			var host, port uint64
			if len(svc.Ports) > 0 {
				host = svc.Ports[0].Host
				port = svc.Ports[0].Container
			}
			out, depErr := a.podman.Deploy(svc.Name, svc.Image, docker.DeployOptions{
				Host:    host,
				Port:    port,
				Env:     svc.Env,
				Volumes: svc.Volumes,
			})
			if depErr != nil {
				writeJSONError(w, http.StatusBadGateway, depErr.Error())
				return
			}
			item.Deployed = true
			item.ContainerID = strings.TrimSpace(string(out))
		}
		resp = append(resp, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"services": resp})
}
