package api

import (
	"crypto/hmac"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"ctiral/internal/auth"
	"ctiral/internal/config"
	"ctiral/internal/engine"
	"ctiral/internal/git"
	"ctiral/internal/github"
	"ctiral/internal/runtime/docker"
	"ctiral/internal/storage"
)

type Server struct {
	token    []byte
	gh       github.Client
	checkout git.CheckoutFunc
	podman   docker.Runner
	queue    *engine.DeployQueue
	store    *storage.DeployStore

	limiter   *auth.LoginLimiter
	revokedMu sync.Mutex
	revoked   map[string]time.Time

	setupMu sync.RWMutex
	setup   http.Handler
}

func NewServer(token string, gh github.Client, checkout git.CheckoutFunc, podman docker.Runner, queue *engine.DeployQueue, store *storage.DeployStore) *Server {
	return &Server{
		token:    []byte(token),
		gh:       gh,
		checkout: checkout,
		podman:   podman,
		queue:    queue,
		store:    store,
		limiter:  auth.NewLoginLimiter(),
		revoked:  make(map[string]time.Time),
	}
}

// Register mounts all authenticated /api/* endpoints, auth routes, and dynamic /github/* setup routes on mux.
func (a *Server) Register(mux *http.ServeMux) {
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

// DynamicWebhookHandler reloads state per request so `ctiral add` and `ctiral remove` take effect without restarting `serve`.
func DynamicWebhookHandler(load func() (config.AppState, error), onPush func(repo, ref, commit string, installationID int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		st, err := load()
		if err != nil || len(st.WebhookSecret) < 16 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		github.PushWebhook(st.Repos, st.Branches, []byte(st.WebhookSecret), onPush)(w, r)
	}
}

// RunServer starts the local HTTP server for the authenticated REST API and GitHub webhooks.
func RunServer(podman docker.Runner) error {
	apiToken, err := config.EnsureAPIToken()
	if err != nil {
		return err
	}
	st, err := config.LoadState(config.StateFile)
	if err != nil {
		return err
	}
	store, err := storage.OpenDeployStore(config.HistoryDBFile)
	if err != nil {
		return err
	}
	defer store.Close()

	listener, err := net.Listen("tcp", config.WebhookListen)
	if err != nil {
		return err
	}
	defer listener.Close()

	gh := github.DefaultClient()
	fetchToken := func(cur config.AppState, installationID int64) (string, error) {
		if installationID == 0 || cur.AppID == 0 || cur.PrivateKeyPEM == "" {
			return "", nil
		}
		return gh.InstallationToken(cur.AppID, cur.PrivateKeyPEM, installationID)
	}

	queue := engine.NewDeployQueue(nil)
	queue.Store = store
	queue.RunJob = func(job engine.DeployJob) {
		_ = store.MarkRunning(job.RecordID)
		current, err := config.LoadState(config.StateFile)
		if err != nil {
			log.Printf("[ctiral] Error leyendo estado para %s: %v", job.Repo, err)
			_ = store.MarkFinished(job.RecordID, err)
			return
		}
		log.Printf("[ctiral] Desplegando %s (%s)...", job.Repo, job.Commit[:12])
		if err := engine.DeployRepoCommit(current, job.Repo, job.Commit, job.InstallationID, fetchToken, git.CheckoutGitHubCommit, podman); err != nil {
			log.Printf("[ctiral] Error desplegando %s (%s): %v", job.Repo, job.Commit[:12], err)
			_ = store.MarkFinished(job.RecordID, err)
			return
		}
		_ = store.MarkFinished(job.RecordID, nil)
		log.Printf("[ctiral] Despliegue completado: %s (%s)", job.Repo, job.Commit[:12])
	}

	mux := http.NewServeMux()
	NewServer(apiToken, gh, git.CheckoutGitHubCommit, podman, queue, store).Register(mux)
	mux.Handle("/webhooks/github", DynamicWebhookHandler(func() (config.AppState, error) {
		return config.LoadState(config.StateFile)
	}, func(fullName, ref, commit string, installationID int64) {
		log.Printf("[ctiral] Push recibido en %s (%s): %s", fullName, ref, commit)
		branch := strings.TrimPrefix(ref, "refs/heads/")
		recID, _ := store.Record(fullName, branch, commit, "webhook", "queued")
		queue.EnqueueWithID(fullName, commit, installationID, recID)
	}))

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second}
	log.Printf("API disponible en http://%s/api (login web o Bearer token via `ctiral token`)", config.WebhookListen)
	if len(st.Repos) > 0 {
		log.Printf("Escuchando webhooks de %d proyecto(s) (%s) en http://%s/webhooks/github", len(st.Repos), strings.Join(st.Repos, ", "), config.WebhookListen)
	}
	return srv.Serve(listener)
}

func (a *Server) withCORS(next http.Handler) http.Handler {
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

func (a *Server) authenticateRequest(r *http.Request) (string, bool) {
	if got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && len(a.token) > 0 && hmac.Equal([]byte(got), a.token) {
		return "api-token", true
	}
	cookie, err := r.Cookie(auth.SessionCookieName)
	if err != nil || cookie.Value == "" {
		return "", false
	}
	now := time.Now()
	user, _, ok := auth.VerifySessionToken(a.token, cookie.Value, now)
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

func (a *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := a.authenticateRequest(r); !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeJSONError(w, http.StatusUnauthorized, "no autorizado")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	ip := auth.ClientIP(r)
	now := time.Now()
	if !a.limiter.Allow(ip, now) {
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
	st, err := config.LoadState(config.StateFile)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if st.AdminUser == "" || st.AdminPassHash == "" {
		writeJSONError(w, http.StatusServiceUnavailable, "no hay usuario admin configurado; ejecuta `ctiral set-password` en el servidor")
		return
	}
	userOK := hmac.Equal([]byte(strings.TrimSpace(body.Username)), []byte(st.AdminUser))
	passOK := auth.VerifyPassword(st.AdminPassHash, body.Password)
	if !userOK || !passOK {
		a.limiter.RecordFailure(ip, now)
		writeJSONError(w, http.StatusUnauthorized, "usuario o contraseña incorrectos")
		return
	}
	a.limiter.Reset(ip)

	exp := now.Add(auth.SessionTTL)
	tok, err := auth.SignSessionToken(a.token, st.AdminUser, exp)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookieName,
		Value:    tok,
		Path:     "/",
		MaxAge:   int(auth.SessionTTL.Seconds()),
		HttpOnly: true,
		Secure:   auth.IsHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"authenticated": true, "username": st.AdminUser})
}

func (a *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(auth.SessionCookieName); err == nil && cookie.Value != "" {
		now := time.Now()
		if _, exp, ok := auth.VerifySessionToken(a.token, cookie.Value, now); ok {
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
		Name:     auth.SessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   auth.IsHTTPSRequest(r),
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (a *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	st, _ := config.LoadState(config.StateFile)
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

func (a *Server) handleListContainers(w http.ResponseWriter, r *http.Request) {
	containers, err := a.podman.ListContainers()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"containers": containers})
}

func (a *Server) handleDeployContainer(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name  string `json:"name"`
		Image string `json:"image"`
		Port  string `json:"port"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !config.NamePattern.MatchString(body.Name) || !config.ImagePattern.MatchString(body.Image) {
		writeJSONError(w, http.StatusBadRequest, "nombre o referencia de imagen inválidos")
		return
	}
	var host, port uint64
	if strings.TrimSpace(body.Port) != "" {
		var err error
		host, port, err = config.ParsePortMapping(body.Port)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	out, err := a.podman.Deploy(body.Name, body.Image, docker.DeployOptions{Host: host, Port: port})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{
		"name": body.Name,
		"id":   strings.TrimSpace(string(out)),
	})
}

func (a *Server) handleContainerAction(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if !config.NamePattern.MatchString(name) {
			writeJSONError(w, http.StatusBadRequest, "nombre de contenedor inválido")
			return
		}
		out, err := a.podman.RunManaged(name, action)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"name": name, "id": strings.TrimSpace(string(out))})
	}
}

func (a *Server) handleContainerLogs(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !config.NamePattern.MatchString(name) {
		writeJSONError(w, http.StatusBadRequest, "nombre de contenedor inválido")
		return
	}
	out, err := a.podman.RunManaged(name, "logs", "--tail", "200")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": name, "logs": string(out)})
}

func (a *Server) handleRemoveContainer(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !config.NamePattern.MatchString(name) {
		writeJSONError(w, http.StatusBadRequest, "nombre de contenedor inválido")
		return
	}
	out, err := a.podman.RunManaged(name, "rm", "--force")
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": name, "id": strings.TrimSpace(string(out))})
}

func (a *Server) handleGitHubRepos(w http.ResponseWriter, r *http.Request) {
	repos, registered, err := github.ListGitHubRepos(a.gh)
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
		items = append(items, item{Repo: repo, Registered: config.ContainsRepo(registered, repo)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"repos": items})
}

func (a *Server) handleGitHubLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PublicURL string `json:"public_url"`
		AppName   string `json:"app_name"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	publicURL, err := config.ValidatePublicURL(body.PublicURL)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	appName := strings.TrimSpace(body.AppName)
	if appName != "" {
		if !config.AppNamePattern.MatchString(appName) {
			writeJSONError(w, http.StatusBadRequest, "nombre de app inválido (1-34 caracteres alfanuméricos, espacios, - o _)")
			return
		}
	} else {
		suffix, err := config.RandomHex(3)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		appName = "ctiral-" + suffix
	}
	csrfState, err := config.RandomHex(16)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	setupMux := github.ManifestSetupMux(publicURL, appName, csrfState, a.gh, func(conv github.ManifestConversion) error {
		config.StateMu.Lock()
		defer config.StateMu.Unlock()
		st, err := config.LoadState(config.StateFile)
		if err != nil {
			return err
		}
		st.AppID = conv.ID
		st.AppSlug = conv.Slug
		st.PrivateKeyPEM = conv.PEM
		st.WebhookSecret = conv.WebhookSecret
		st.PublicURL = publicURL
		if err := config.SaveState(config.StateFile, st); err != nil {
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

func (a *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := config.ListProjects()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": projects})
}

func (a *Server) handleAddProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Repo string `json:"repo"`
		Port string `json:"port"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, _, updated, err := config.AddProject(body.Repo, body.Port)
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

func (a *Server) handleRemoveProject(w http.ResponseWriter, r *http.Request) {
	repo, err := config.RemoveProject(r.PathValue("owner") + "/" + r.PathValue("repo"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"removed": repo})
}

func (a *Server) handleListEnv(w http.ResponseWriter, r *http.Request) {
	keys, err := config.ListProjectEnvKeys(r.PathValue("owner") + "/" + r.PathValue("repo"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (a *Server) handleSetEnv(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, err := config.SetProjectEnv(r.PathValue("owner")+"/"+r.PathValue("repo"), body.Key, body.Value)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"repo": repo, "key": body.Key})
}

func (a *Server) handleUnsetEnv(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	repo, err := config.UnsetProjectEnv(r.PathValue("owner")+"/"+r.PathValue("repo"), key)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"repo": repo, "removed": key})
}

func (a *Server) handleListVolumes(w http.ResponseWriter, r *http.Request) {
	vols, err := config.ListProjectVolumes(r.PathValue("owner") + "/" + r.PathValue("repo"))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"volumes": vols})
}

func (a *Server) handleAddVolume(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Volume string `json:"volume"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, vol, existed, err := config.AddProjectVolume(r.PathValue("owner")+"/"+r.PathValue("repo"), body.Volume)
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

func (a *Server) handleRemoveVolume(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Volume string `json:"volume"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, vol, err := config.RemoveProjectVolume(r.PathValue("owner")+"/"+r.PathValue("repo"), body.Volume)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"repo": repo, "removed": vol})
}

func (a *Server) handleSetBranch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Branch string `json:"branch"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	repo, branch, err := config.SetProjectBranch(r.PathValue("owner")+"/"+r.PathValue("repo"), body.Branch)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"repo": repo, "branch": branch})
}

func (a *Server) handleRedeployProject(w http.ResponseWriter, r *http.Request) {
	rawRepo := r.PathValue("owner") + "/" + r.PathValue("repo")
	if a.queue != nil {
		_, repo, branch, installID, _, sha, err := engine.ResolveProjectCommit(rawRepo, a.gh)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		recID, _ := a.store.Record(repo, branch, sha, "api", "queued")
		a.queue.EnqueueWithID(repo, sha, installID, recID)
		writeJSON(w, http.StatusAccepted, map[string]any{
			"deploy_id": recID,
			"repo":      repo,
			"branch":    branch,
			"commit":    sha,
			"status":    "queued",
		})
		return
	}
	repo, branch, sha, err := engine.RedeployProject(rawRepo, a.gh, a.checkout, a.podman)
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

func (a *Server) handleAllDeploys(w http.ResponseWriter, r *http.Request) {
	limit := parseLimitQuery(r)
	var deploys []storage.DeployRecord
	var err error
	if a.store != nil {
		deploys, err = a.store.List("", limit)
	} else {
		deploys, err = storage.ListDeployHistory("", limit)
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deploys": deploys})
}

func (a *Server) handleProjectDeploys(w http.ResponseWriter, r *http.Request) {
	rawRepo := r.PathValue("owner") + "/" + r.PathValue("repo")
	repo, err := config.ParseGitHubRepo(rawRepo)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	limit := parseLimitQuery(r)
	var deploys []storage.DeployRecord
	if a.store != nil {
		deploys, err = a.store.List(repo, limit)
	} else {
		deploys, err = storage.ListDeployHistory(repo, limit)
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deploys": deploys})
}
