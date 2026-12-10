package api_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ctiral/internal/api"
	"ctiral/internal/auth"
	"ctiral/internal/config"
	"ctiral/internal/engine"
	"ctiral/internal/github"
	"ctiral/internal/runtime/docker"
	"ctiral/internal/storage"
)

func TestAPIAuthAndContainers(t *testing.T) {
	id := strings.Repeat("a", 64)
	podman := docker.Runner(func(args ...string) ([]byte, error) {
		switch args[0] {
		case "ps":
			return []byte("web\tnginx:alpine\tUp 2m\t127.0.0.1:8081->80/tcp\n"), nil
		case "container":
			return []byte(id + " web true\n"), nil
		case "logs":
			return []byte("ready\n"), nil
		default:
			return []byte(id + "\n"), nil
		}
	})

	mux := http.NewServeMux()
	api.NewServer("secret-api-token", github.Client{}, nil, podman, nil, nil).Register(mux)

	do := func(method, path, body, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	if w := do("GET", "/api/containers", "", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing auth status = %d, want 401", w.Code)
	}
	if w := do("GET", "/api/containers", "", "wrong"); w.Code != http.StatusUnauthorized {
		t.Fatalf("bad auth status = %d, want 401", w.Code)
	}

	const tok = "secret-api-token"
	if w := do("POST", "/api/containers", `{"name":"web","image":"nginx:alpine","port":"8081:80"}`, tok); w.Code != http.StatusCreated {
		t.Fatalf("deploy status = %d, body = %s", w.Code, w.Body.String())
	}
	w := do("GET", "/api/containers", "", tok)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"web"`) {
		t.Fatalf("list status = %d, body = %s", w.Code, w.Body.String())
	}
	if w := do("POST", "/api/containers/web/stop", "", tok); w.Code != http.StatusOK {
		t.Fatalf("stop status = %d, body = %s", w.Code, w.Body.String())
	}
	if w := do("POST", "/api/containers/web/start", "", tok); w.Code != http.StatusOK {
		t.Fatalf("start status = %d, body = %s", w.Code, w.Body.String())
	}
	w = do("GET", "/api/containers/web/logs", "", tok)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"logs":"ready\n"`) {
		t.Fatalf("logs status = %d, body = %s", w.Code, w.Body.String())
	}
	if w := do("DELETE", "/api/containers/web", "", tok); w.Code != http.StatusOK {
		t.Fatalf("delete status = %d, body = %s", w.Code, w.Body.String())
	}
}

func TestAPIProjectsGitHubAndSessionLogin(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	commit := strings.Repeat("f", 40)

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/app/installations":
			_, _ = w.Write([]byte(`[{"id":7}]`))
		case "/repos/markush0f/app1/installation":
			_, _ = w.Write([]byte(`{"id":7}`))
		case "/app/installations/7/access_tokens":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs_api_tok"}`))
		case "/installation/repositories":
			_, _ = w.Write([]byte(`{"repositories":[{"full_name":"markush0f/app1"}]}`))
		case "/repos/markush0f/app1/commits/production":
			_, _ = w.Write([]byte(commit + "\n"))
		case "/app-manifests/code123/conversions":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(github.ManifestConversion{
				ID:            42,
				Slug:          "ctiral-api",
				PEM:           pemKey,
				WebhookSecret: strings.Repeat("w", 40),
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ghSrv.Close()

	if err := config.SaveState(config.StateFile, config.AppState{
		AppID:         42,
		AppSlug:       "ctiral-api",
		PrivateKeyPEM: pemKey,
		WebhookSecret: strings.Repeat("w", 40),
	}); err != nil {
		t.Fatal(err)
	}
	if err := auth.SetAdminCredentials("markus", "supersecret123"); err != nil {
		t.Fatal(err)
	}

	store, err := storage.OpenDeployStore(config.HistoryDBFile)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var queuedRepo, queuedSHA string
	queue := engine.NewDeployQueue(func(repo, sha string, installationID int64) {
		queuedRepo, queuedSHA = repo, sha
	})
	queue.Store = store

	podman := docker.Runner(func(args ...string) ([]byte, error) {
		if args[0] == "ps" || args[0] == "images" {
			return nil, nil
		}
		return []byte(strings.Repeat("b", 64) + "\n"), nil
	})
	checkout := func(repo, sha, token, dir string) error { return nil }

	gh := github.Client{WebBase: ghSrv.URL, APIBase: ghSrv.URL, HTTP: ghSrv.Client()}
	mux := http.NewServeMux()
	api.NewServer("tok123", gh, checkout, podman, queue, store).Register(mux)

	// Login via session cookie.
	loginReq := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"markus","password":"supersecret123"}`))
	loginReq.Header.Set("X-Forwarded-Proto", "https")
	loginW := httptest.NewRecorder()
	mux.ServeHTTP(loginW, loginReq)
	if loginW.Code != http.StatusOK {
		t.Fatalf("login = %d %s", loginW.Code, loginW.Body.String())
	}
	sessionCookie := loginW.Result().Cookies()[0]

	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.AddCookie(sessionCookie)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}

	if w := do("GET", "/api/github/repos", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"markush0f/app1"`) {
		t.Fatalf("github repos = %d %s", w.Code, w.Body.String())
	}
	if w := do("POST", "/api/projects", `{"repo":"markush0f/app1","port":"8081:80"}`); w.Code != http.StatusCreated {
		t.Fatalf("add project = %d %s", w.Code, w.Body.String())
	}
	if w := do("PUT", "/api/projects/markush0f/app1/env", `{"key":"SECRET_KEY","value":"supersecret"}`); w.Code != http.StatusOK {
		t.Fatalf("set env = %d %s", w.Code, w.Body.String())
	}
	w := do("GET", "/api/projects/markush0f/app1/env", "")
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"SECRET_KEY"`) || strings.Contains(w.Body.String(), "supersecret") {
		t.Fatalf("list env = %d %s", w.Code, w.Body.String())
	}
	if w := do("POST", "/api/projects/markush0f/app1/volumes", `{"volume":"appdata:/data"}`); w.Code != http.StatusCreated {
		t.Fatalf("add volume = %d %s", w.Code, w.Body.String())
	}
	if w := do("PUT", "/api/projects/markush0f/app1/branch", `{"branch":"production"}`); w.Code != http.StatusOK {
		t.Fatalf("set branch = %d %s", w.Code, w.Body.String())
	}
	if w := do("PUT", "/api/projects/markush0f/app1/healthcheck", `{"path":"/health"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"/health"`) {
		t.Fatalf("set healthcheck = %d %s", w.Code, w.Body.String())
	}
	if w := do("PUT", "/api/projects/markush0f/app1/healthcheck", `{"path":"no-slash"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid healthcheck = %d, want 400", w.Code)
	}
	t.Setenv("CTIRAL_CADDY_ADMIN", "http://127.0.0.1:1")
	if w := do("PUT", "/api/projects/markush0f/app1/domain", `{"domain":"app1.example.com"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"app1.example.com"`) {
		t.Fatalf("set domain = %d %s", w.Code, w.Body.String())
	}
	if w := do("PUT", "/api/projects/markush0f/app1/domain", `{"domain":"https://bad.example.com"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid domain = %d, want 400", w.Code)
	}
	if w := do("POST", "/api/proxy/sync", ""); w.Code != http.StatusOK {
		t.Fatalf("sync proxy = %d %s", w.Code, w.Body.String())
	}
	if w := do("PUT", "/api/projects/markush0f/app1/pipeline", `{"steps":[{"name":"test","image":"node:22-alpine","command":"npm test"}]}`); w.Code != http.StatusOK {
		t.Fatalf("set pipeline = %d %s", w.Code, w.Body.String())
	}
	if w := do("GET", "/api/projects/markush0f/app1/pipeline", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"npm test"`) {
		t.Fatalf("get pipeline = %d %s", w.Code, w.Body.String())
	}
	if w := do("PUT", "/api/projects/markush0f/app1/pipeline", `{"steps":[{"name":"bad","image":"--privileged","command":"id"}]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("invalid pipeline image = %d, want 400", w.Code)
	}
	if w := do("POST", "/api/projects/markush0f/app1/redeploy", ""); w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), commit) {
		t.Fatalf("redeploy = %d %s", w.Code, w.Body.String())
	}
	queue.Wait()
	if queuedRepo != "markush0f/app1" || queuedSHA != commit {
		t.Fatalf("queued deploy = (%q, %q)", queuedRepo, queuedSHA)
	}
	if w := do("GET", "/api/projects/markush0f/app1/deploys", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), commit) {
		t.Fatalf("project deploys = %d %s", w.Code, w.Body.String())
	}
	if w := do("GET", "/api/deploys/1/steps", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"steps"`) {
		t.Fatalf("deploy steps = %d %s", w.Code, w.Body.String())
	}
	if w := do("POST", "/api/auth/logout", ""); w.Code != http.StatusOK {
		t.Fatalf("logout = %d", w.Code)
	}
	if w := do("GET", "/api/projects", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked cookie = %d, want 401", w.Code)
	}
}
