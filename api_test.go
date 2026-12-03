package main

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
)

func TestAPIAuthAndContainers(t *testing.T) {
	id := strings.Repeat("a", 64)
	podman := podmanRunner(func(args ...string) ([]byte, error) {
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
	newAPIServer("secret-api-token", githubClient{}, nil, podman, nil, nil).register(mux)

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

func TestAPIProjectsAndGitHub(t *testing.T) {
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
			_ = json.NewEncoder(w).Encode(manifestConversion{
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

	if err := saveState(stateFile, appState{
		AppID:         42,
		AppSlug:       "ctiral-api",
		PrivateKeyPEM: pemKey,
		WebhookSecret: strings.Repeat("w", 40),
	}); err != nil {
		t.Fatal(err)
	}

	podman := podmanRunner(func(args ...string) ([]byte, error) {
		if args[0] == "ps" || args[0] == "images" {
			return nil, nil
		}
		return []byte(strings.Repeat("b", 64) + "\n"), nil
	})
	checkout := func(repo, sha, token, dir string) error { return nil }

	store, err := openDeployStore(historyDBFile)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	var queuedRepo, queuedSHA string
	queue := newDeployQueue(func(repo, sha string, installationID int64) {
		queuedRepo, queuedSHA = repo, sha
	})
	queue.store = store
	gh := githubClient{webBase: ghSrv.URL, apiBase: ghSrv.URL, http: ghSrv.Client()}
	mux := http.NewServeMux()
	newAPIServer("tok123", gh, checkout, podman, queue, store).register(mux)

	do := func(method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer tok123")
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
	if w := do("GET", "/api/projects/markush0f/app1/volumes", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"appdata:/data"`) {
		t.Fatalf("list volumes = %d %s", w.Code, w.Body.String())
	}
	if w := do("PUT", "/api/projects/markush0f/app1/branch", `{"branch":"production"}`); w.Code != http.StatusOK {
		t.Fatalf("set branch = %d %s", w.Code, w.Body.String())
	}
	if w := do("GET", "/api/projects", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"branch":"production"`) || strings.Contains(w.Body.String(), "supersecret") {
		t.Fatalf("list projects = %d %s", w.Code, w.Body.String())
	}
	if w := do("POST", "/api/projects/markush0f/app1/redeploy", ""); w.Code != http.StatusAccepted || !strings.Contains(w.Body.String(), commit) || !strings.Contains(w.Body.String(), `"queued"`) {
		t.Fatalf("redeploy = %d %s", w.Code, w.Body.String())
	}
	queue.wait()
	if queuedRepo != "markush0f/app1" || queuedSHA != commit {
		t.Fatalf("queued deploy = (%q, %q), want (markush0f/app1, %q)", queuedRepo, queuedSHA, commit)
	}
	if w := do("GET", "/api/projects/markush0f/app1/deploys", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), commit) {
		t.Fatalf("project deploys = %d %s", w.Code, w.Body.String())
	}
	if w := do("GET", "/api/deploys?limit=5", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"source":"api"`) {
		t.Fatalf("all deploys = %d %s", w.Code, w.Body.String())
	}
	if w := do("DELETE", "/api/projects/markush0f/app1/env/SECRET_KEY", ""); w.Code != http.StatusOK {
		t.Fatalf("unset env = %d %s", w.Code, w.Body.String())
	}
	if w := do("DELETE", "/api/projects/markush0f/app1/volumes", `{"volume":"appdata:/data"}`); w.Code != http.StatusOK {
		t.Fatalf("remove volume = %d %s", w.Code, w.Body.String())
	}
	if w := do("DELETE", "/api/projects/markush0f/app1", ""); w.Code != http.StatusOK {
		t.Fatalf("remove project = %d %s", w.Code, w.Body.String())
	}

	// Verify API-initiated GitHub App manifest login exposes /github/setup dynamically.
	if w := do("POST", "/api/github/login", `{"public_url":"https://deploy.example.com","app_name":"ctiral-api"}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `https://deploy.example.com/github/setup`) {
		t.Fatalf("github login = %d %s", w.Code, w.Body.String())
	}
	setupReq := httptest.NewRequest("GET", "/github/setup", nil)
	setupW := httptest.NewRecorder()
	mux.ServeHTTP(setupW, setupReq)
	if setupW.Code != http.StatusOK || !strings.Contains(setupW.Body.String(), "ctiral-api") {
		t.Fatalf("github setup = %d %s", setupW.Code, setupW.Body.String())
	}
}
