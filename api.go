package main

import (
	"crypto/hmac"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

type apiServer struct {
	token    []byte
	gh       githubClient
	checkout gitCheckoutFunc
	podman   podmanRunner
	queue    *deployQueue
	store    *deployStore

	limiter   *loginLimiter
	revokedMu sync.Mutex
	revoked   map[string]time.Time

	setupMu sync.RWMutex
	setup   http.Handler
}

func newAPIServer(token string, gh githubClient, checkout gitCheckoutFunc, podman podmanRunner, queue *deployQueue, store *deployStore) *apiServer {
	return &apiServer{
		token:    []byte(token),
		gh:       gh,
		checkout: checkout,
		podman:   podman,
		queue:    queue,
		store:    store,
		limiter:  newLoginLimiter(),
		revoked:  make(map[string]time.Time),
	}
}

// register mounts all authenticated /api/* endpoints and dynamic /github/* setup routes on mux.
func (a *apiServer) register(mux *http.ServeMux) {
	// Public GitHub App Manifest setup routes, active only after POST /api/github/login.
	setupProxy := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.setupMu.RLock()
		h := a.setup
		a.setupMu.RUnlock()
		if h == nil {
			writeJSONError(w, http.StatusNotFound, "no hay configuración de GitHub App activa")
			return
		}
		h.ServeHTTP(w, r)
	})
	mux.Handle("/github/setup", setupProxy)
	mux.Handle("/github/callback", setupProxy)

	api := http.NewServeMux()
	api.HandleFunc("GET /api/containers", a.handleListContainers)
	api.HandleFunc("POST /api/containers", a.handleDeployContainer)
	api.HandleFunc("POST /api/containers/{name}/start", a.handleContainerAction("start"))
	api.HandleFunc("POST /api/containers/{name}/stop", a.handleContainerAction("stop"))
	api.HandleFunc("GET /api/containers/{name}/logs", a.handleContainerLogs)
	api.HandleFunc("DELETE /api/containers/{name}", a.handleRemoveContainer)

	api.HandleFunc("GET /api/github/repos", a.handleGitHubRepos)
	api.HandleFunc("POST /api/github/login", a.handleGitHubLogin)

	api.HandleFunc("GET /api/projects", a.handleListProjects)
	api.HandleFunc("POST /api/projects", a.handleAddProject)
	api.HandleFunc("DELETE /api/projects/{owner}/{repo}", a.handleRemoveProject)
	api.HandleFunc("GET /api/projects/{owner}/{repo}/env", a.handleListEnv)
	api.HandleFunc("PUT /api/projects/{owner}/{repo}/env", a.handleSetEnv)
	api.HandleFunc("DELETE /api/projects/{owner}/{repo}/env/{key}", a.handleUnsetEnv)
	api.HandleFunc("GET /api/projects/{owner}/{repo}/volumes", a.handleListVolumes)
	api.HandleFunc("POST /api/projects/{owner}/{repo}/volumes", a.handleAddVolume)
	api.HandleFunc("DELETE /api/projects/{owner}/{repo}/volumes", a.handleRemoveVolume)
	api.HandleFunc("PUT /api/projects/{owner}/{repo}/branch", a.handleSetBranch)
	api.HandleFunc("POST /api/projects/{owner}/{repo}/redeploy", a.handleRedeployProject)
	api.HandleFunc("GET /api/projects/{owner}/{repo}/deploys", a.handleProjectDeploys)
	api.HandleFunc("GET /api/deploys", a.handleAllDeploys)

	mux.Handle("/api/", a.withCORS(a.requireAuth(api)))
	mux.Handle("POST /api/auth/login", a.withCORS(http.HandlerFunc(a.handleAuthLogin)))
	mux.Handle("POST /api/auth/logout", a.withCORS(http.HandlerFunc(a.handleAuthLogout)))
	mux.Handle("GET /api/auth/me", a.withCORS(http.HandlerFunc(a.handleAuthMe)))
	mux.Handle("OPTIONS /api/auth/", a.withCORS(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
}

func (a *apiServer) withCORS(next http.Handler) http.Handler {
	corsOrigin := strings.TrimSpace(os.Getenv("CTIRAL_CORS_ORIGIN"))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if corsOrigin != "" {
			w.Header().Set("Access-Control-Allow-Origin", corsOrigin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Vary", "Origin")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (a *apiServer) authenticateRequest(r *http.Request) (string, bool) {
	if got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && len(a.token) > 0 && hmac.Equal([]byte(got), a.token) {
		return "api-token", true
	}
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return "", false
	}
	now := time.Now()
	user, _, ok := verifySessionToken(a.token, cookie.Value, now)
	if !ok {
		return "", false
	}
	a.revokedMu.Lock()
	_, isRevoked := a.revoked[cookie.Value]
	a.revokedMu.Unlock()
	if isRevoked {
		return "", false
	}
	return user, true
}

func (a *apiServer) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.authenticateRequest(r); !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeJSONError(w, http.StatusUnauthorized, "no autorizado")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *apiServer) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	now := time.Now()
	if !a.limiter.allow(ip, now) {
		writeJSONError(w, http.StatusTooManyRequests, "demasiados intentos fallidos; espera unos minutos")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	st, err := loadState(stateFile)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if st.AdminUser == "" || st.AdminPassHash == "" {
		writeJSONError(w, http.StatusServiceUnavailable, "no hay usuario admin configurado; ejecuta `ctiral set-password` en el servidor")
		return
	}
	userOK := hmac.Equal([]byte(strings.TrimSpace(body.Username)), []byte(st.AdminUser))
	passOK := verifyPassword(st.AdminPassHash, body.Password)
	if !userOK || !passOK {
		a.limiter.recordFailure(ip, now)
		writeJSONError(w, http.StatusUnauthorized, "usuario o contraseña incorrectos")
		return
	}
	a.limiter.reset(ip)

	exp := now.Add(sessionTTL)
	tok, err := signSessionToken(a.token, st.AdminUser, exp)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    tok,
		Path:     "/",
		MaxAge:   int(sessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "username": st.AdminUser})
}

func (a *apiServer) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil && cookie.Value != "" {
		now := time.Now()
		if _, exp, ok := verifySessionToken(a.token, cookie.Value, now); ok {
			a.revokedMu.Lock()
			for k, v := range a.revoked {
				if now.After(v) {
					delete(a.revoked, k)
				}
			}
			a.revoked[cookie.Value] = exp
			a.revokedMu.Unlock()
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *apiServer) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	st, _ := loadState(stateFile)
	configured := st.AdminUser != "" && st.AdminPassHash != ""
	user, ok := a.authenticateRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"authenticated":    false,
			"admin_configured": configured,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":    true,
		"username":         user,
		"admin_configured": configured,
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		return errors.New("JSON inválido")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("JSON inválido")
	}
	return nil
}

func (a *apiServer) handleListContainers(w http.ResponseWriter, r *http.Request) {
	containers, err := a.podman.listContainers()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"containers": containers})
}

func (a *apiServer) handleDeployContainer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name  string `json:"name"`
		Image string `json:"image"`
		Port  string `json:"port"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !namePattern.MatchString(body.Name) || !imagePattern.MatchString(body.Image) {
		writeJSONError(w, http.StatusBadRequest, "nombre o referencia de imagen inválidos")
		return
	}
	var host, port uint64
	if strings.TrimSpace(body.Port) != "" {
		var err error
		host, port, err = parsePortMapping(body.Port)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	out, err := a.podman.deploy(body.Name, body.Image, deployOptions{host: host, port: port})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{
		"name": body.Name,
		"id":   strings.TrimSpace(string(out)),
	})
}

func (a *apiServer) handleContainerAction(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !namePattern.MatchString(name) {
			writeJSONError(w, http.StatusBadRequest, "nombre de contenedor inválido")
			return
		}
		out, err := a.podman.runManaged(name, action)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"name": name, "id": strings.TrimSpace(string(out))})
	}
}

func (a *apiServer) handleContainerLogs(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !namePattern.MatchString(name) {
		writeJSONError(w, http.StatusBadRequest, "nombre de contenedor inválido")
		return
	}
	out, err := a.podman.runManaged(name, "logs", "--tail", "200")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": name, "logs": string(out)})
}

func (a *apiServer) handleRemoveContainer(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !namePattern.MatchString(name) {
		writeJSONError(w, http.StatusBadRequest, "nombre de contenedor inválido")
		return
	}
	out, err := a.podman.runManaged(name, "rm", "--force")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": name, "id": strings.TrimSpace(string(out))})
}

func (a *apiServer) handleGitHubRepos(w http.ResponseWriter, r *http.Request) {
	repos, registered, err := listGitHubRepos(a.gh)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	type item struct {
		Repo       string `json:"repo"`
		Registered bool   `json:"registered"`
	}
	items := make([]item, 0, len(repos))
	for _, repo := range repos {
		items = append(items, item{Repo: repo, Registered: containsRepo(registered, repo)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"repos": items})
}

func (a *apiServer) handleGitHubLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PublicURL string `json:"public_url"`
		AppName   string `json:"app_name"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	publicURL, err := validatePublicURL(body.PublicURL)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	appName := strings.TrimSpace(body.AppName)
	if appName != "" {
		if !appNamePattern.MatchString(appName) {
			writeJSONError(w, http.StatusBadRequest, "nombre de app inválido (1-34 caracteres alfanuméricos, espacios, - o _)")
			return
		}
	} else {
		suffix, err := randomHex(3)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		appName = "ctiral-" + suffix
	}
	csrfState, err := randomHex(16)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	setupMux := manifestSetupMux(publicURL, appName, csrfState, a.gh, func(conv manifestConversion) error {
		stateMu.Lock()
		defer stateMu.Unlock()
		st, err := loadState(stateFile)
		if err != nil {
			return err
		}
		st.AppID = conv.ID
		st.AppSlug = conv.Slug
		st.PrivateKeyPEM = conv.PEM
		st.WebhookSecret = conv.WebhookSecret
		st.PublicURL = publicURL
		if err := saveState(stateFile, st); err != nil {
			return err
		}
		a.setupMu.Lock()
		a.setup = nil
		a.setupMu.Unlock()
		return nil
	})
	a.setupMu.Lock()
	a.setup = setupMux
	a.setupMu.Unlock()

	writeJSON(w, http.StatusOK, map[string]string{
		"app_name":  appName,
		"setup_url": publicURL + "/github/setup",
	})
}

func (a *apiServer) handleListProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := listProjects()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": projects})
}

func (a *apiServer) handleAddProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Repo string `json:"repo"`
		Port string `json:"port"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, _, updated, err := addProject(body.Repo, body.Port)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	status := http.StatusCreated
	if updated {
		status = http.StatusOK
	}
	writeJSON(w, status, map[string]any{"repo": repo, "updated": updated})
}

func (a *apiServer) handleRemoveProject(w http.ResponseWriter, r *http.Request) {
	repo, err := removeProject(r.PathValue("owner") + "/" + r.PathValue("repo"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"removed": repo})
}

func (a *apiServer) handleListEnv(w http.ResponseWriter, r *http.Request) {
	keys, err := listProjectEnvKeys(r.PathValue("owner") + "/" + r.PathValue("repo"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (a *apiServer) handleSetEnv(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := setProjectEnv(r.PathValue("owner")+"/"+r.PathValue("repo"), body.Key, body.Value)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"repo": repo, "key": body.Key})
}

func (a *apiServer) handleUnsetEnv(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	repo, err := unsetProjectEnv(r.PathValue("owner")+"/"+r.PathValue("repo"), key)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"repo": repo, "removed": key})
}

func (a *apiServer) handleListVolumes(w http.ResponseWriter, r *http.Request) {
	vols, err := listProjectVolumes(r.PathValue("owner") + "/" + r.PathValue("repo"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"volumes": vols})
}

func (a *apiServer) handleAddVolume(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Volume string `json:"volume"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, vol, existed, err := addProjectVolume(r.PathValue("owner")+"/"+r.PathValue("repo"), body.Volume)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	status := http.StatusCreated
	if existed {
		status = http.StatusOK
	}
	writeJSON(w, status, map[string]any{"repo": repo, "volume": vol, "existed": existed})
}

func (a *apiServer) handleRemoveVolume(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Volume string `json:"volume"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, vol, err := removeProjectVolume(r.PathValue("owner")+"/"+r.PathValue("repo"), body.Volume)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"repo": repo, "removed": vol})
}

func (a *apiServer) handleSetBranch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Branch string `json:"branch"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, branch, err := setProjectBranch(r.PathValue("owner")+"/"+r.PathValue("repo"), body.Branch)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"repo": repo, "branch": branch})
}

func (a *apiServer) handleRedeployProject(w http.ResponseWriter, r *http.Request) {
	rawRepo := r.PathValue("owner") + "/" + r.PathValue("repo")
	if a.queue != nil {
		_, repo, branch, installID, _, sha, err := resolveProjectCommit(rawRepo, a.gh)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		recID, _ := a.store.record(repo, branch, sha, "api", "queued")
		a.queue.enqueueWithID(repo, sha, installID, recID)
		writeJSON(w, http.StatusAccepted, map[string]any{
			"deploy_id": recID,
			"repo":      repo,
			"branch":    branch,
			"commit":    sha,
			"status":    "queued",
		})
		return
	}
	repo, branch, sha, err := redeployProject(rawRepo, a.gh, a.checkout, a.podman)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"repo": repo, "branch": branch, "commit": sha, "status": "deployed"})
}

func parseLimitQuery(r *http.Request) int {
	n, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	if err != nil || n <= 0 || n > 200 {
		return 20
	}
	return n
}

func (a *apiServer) handleAllDeploys(w http.ResponseWriter, r *http.Request) {
	limit := parseLimitQuery(r)
	var deploys []deployRecord
	var err error
	if a.store != nil {
		deploys, err = a.store.list("", limit)
	} else {
		deploys, err = listDeployHistory("", limit)
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deploys": deploys})
}

func (a *apiServer) handleProjectDeploys(w http.ResponseWriter, r *http.Request) {
	rawRepo := r.PathValue("owner") + "/" + r.PathValue("repo")
	repo, err := parseGitHubRepo(rawRepo)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit := parseLimitQuery(r)
	var deploys []deployRecord
	if a.store != nil {
		deploys, err = a.store.list(repo, limit)
	} else {
		deploys, err = listDeployHistory(repo, limit)
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deploys": deploys})
}
