package api_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"ctiral/internal/api"
	"ctiral/internal/config"
	"ctiral/internal/github"
)

func TestAPIParityEndpoints(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	t.Setenv("CTIRAL_NGINX_CONF", filepath.Join(dir, "ctiral.conf"))

	const tok = "0123456789abcdef0123456789abcdef"
	var deployed []string
	podman := func(args ...string) ([]byte, error) {
		switch args[0] {
		case "ps":
			return []byte("demo\tdocker.io/library/nginx:alpine\tUp 1 minute\t\n"), nil
		case "run":
			deployed = append(deployed, args[len(args)-1])
			return []byte(strings.Repeat("a", 64) + "\n"), nil
		default:
			return []byte(""), nil
		}
	}
	var nginxCalls [][]string
	srvObj := api.NewServer(tok, github.DefaultClient(), nil, podman, nil, nil)
	srvObj.NginxRunner = func(args ...string) ([]byte, error) {
		nginxCalls = append(nginxCalls, args)
		return []byte("syntax is ok"), nil
	}
	mux := http.NewServeMux()
	srvObj.Register(mux)

	req := func(method, target, body string, auth bool) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, target, strings.NewReader(body))
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
		}
		if auth {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}

	// 1. GET / serves embedded UI + IRA logo, and GET /api/health works without auth.
	if w := req("GET", "/", "", false); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "iralogo.png") {
		t.Fatalf("GET / = (%d, len=%d)", w.Code, w.Body.Len())
	}
	if w := req("GET", "/iralogo.png", "", false); w.Code != http.StatusOK || w.Body.Len() == 0 {
		t.Fatalf("GET /iralogo.png = (%d, len=%d)", w.Code, w.Body.Len())
	}
	if w := req("GET", "/api/health", "", false); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ok"`) {
		t.Fatalf("GET /api/health = (%d, %q)", w.Code, w.Body.String())
	}

	// 2. GET /api/check & /api/check/{name} require auth and return probe results.
	if w := req("GET", "/api/check", "", false); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/check = %d, want 401", w.Code)
	}
	if w := req("GET", "/api/check", "", true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"demo"`) {
		t.Fatalf("GET /api/check = (%d, %q)", w.Code, w.Body.String())
	}
	if w := req("GET", "/api/check/missing", "", true); w.Code != http.StatusNotFound {
		t.Fatalf("GET /api/check/missing = %d, want 404", w.Code)
	}

	// 3. POST /api/pair/new creates a valid pairing token.
	w := req("POST", "/api/pair/new", `{"url":"http://127.0.0.1:8090","port":"18080:80"}`, true)
	if w.Code != http.StatusCreated {
		t.Fatalf("POST /api/pair/new = (%d, %q)", w.Code, w.Body.String())
	}
	var pairResp struct {
		Token string `json:"token"`
		URL   string `json:"url"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &pairResp); err != nil || !config.IsPairingToken(pairResp.Token) {
		t.Fatalf("invalid pairing response: %q", w.Body.String())
	}

	// 4. PUT/DELETE /api/git-token updates state.
	if w := req("PUT", "/api/git-token", `{"token":"ghp_test123456"}`, true); w.Code != http.StatusOK {
		t.Fatalf("PUT /api/git-token = (%d, %q)", w.Code, w.Body.String())
	}
	st, _ := config.LoadState(config.StateFile)
	if st.GitToken != "ghp_test123456" {
		t.Fatalf("GitToken = %q, want ghp_test123456", st.GitToken)
	}
	if w := req("DELETE", "/api/git-token", "", true); w.Code != http.StatusOK {
		t.Fatalf("DELETE /api/git-token = (%d, %q)", w.Code, w.Body.String())
	}
	st, _ = config.LoadState(config.StateFile)
	if st.GitToken != "" {
		t.Fatalf("GitToken after delete = %q, want empty", st.GitToken)
	}

	// 5. Nginx routes CRUD, render, sync, test, reload.
	if w := req("POST", "/api/nginx/routes", `{"domain":"app.example.com","target":"8080"}`, true); w.Code != http.StatusCreated {
		t.Fatalf("POST /api/nginx/routes = (%d, %q)", w.Code, w.Body.String())
	}
	if w := req("GET", "/api/nginx/routes", "", true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "app.example.com") {
		t.Fatalf("GET /api/nginx/routes = (%d, %q)", w.Code, w.Body.String())
	}
	if w := req("GET", "/api/nginx/render", "", true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "server_name app.example.com;") {
		t.Fatalf("GET /api/nginx/render = (%d, %q)", w.Code, w.Body.String())
	}
	if w := req("POST", "/api/nginx/sync", "", true); w.Code != http.StatusOK {
		t.Fatalf("POST /api/nginx/sync = (%d, %q)", w.Code, w.Body.String())
	}
	if w := req("POST", "/api/nginx/test", "", true); w.Code != http.StatusOK {
		t.Fatalf("POST /api/nginx/test = (%d, %q)", w.Code, w.Body.String())
	}
	if w := req("POST", "/api/nginx/reload", "", true); w.Code != http.StatusOK {
		t.Fatalf("POST /api/nginx/reload = (%d, %q)", w.Code, w.Body.String())
	}
	if w := req("DELETE", "/api/nginx/routes/app.example.com", "", true); w.Code != http.StatusOK {
		t.Fatalf("DELETE /api/nginx/routes = (%d, %q)", w.Code, w.Body.String())
	}
	if len(nginxCalls) < 3 {
		t.Fatalf("expected nginx runner calls, got %v", nginxCalls)
	}

	// 6. POST /api/convert (dry-run & apply).
	if w := req("POST", "/api/convert", `{"input":"docker run --name web -p 8080:80 nginx:alpine","apply":false}`, true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "podman run") {
		t.Fatalf("POST /api/convert dry-run = (%d, %q)", w.Code, w.Body.String())
	}
	if len(deployed) != 0 {
		t.Fatalf("dry-run must not deploy; deployed=%v", deployed)
	}
	if w := req("POST", "/api/convert", `{"input":"docker run --name web -p 8080:80 nginx:alpine","apply":true}`, true); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"deployed":true`) {
		t.Fatalf("POST /api/convert apply = (%d, %q)", w.Code, w.Body.String())
	}
	if len(deployed) != 1 || deployed[0] != "docker.io/library/nginx:alpine" {
		t.Fatalf("apply deployed = %v, want [docker.io/library/nginx:alpine]", deployed)
	}
}

func TestAPIParityAuthErrorsAndLiveCheck(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("CTIRAL_NGINX_CONF", filepath.Join(dir, "ctiral.conf"))

	// Real local HTTP backend to verify GET /api/check/{name} probes live HTTP 200.
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("alive"))
	}))
	defer backend.Close()
	bu, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}

	const tok = "abcdef0123456789abcdef0123456789"
	podman := func(args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "ps" {
			return []byte(fmt.Sprintf(
				"live-app\tdocker.io/library/nginx:alpine\tUp 2 minutes\t127.0.0.1:%s->80/tcp\n"+
					"dead-app\tdocker.io/library/nginx:alpine\tExited (0) 5 minutes ago\t\n",
				bu.Port(),
			)), nil
		}
		return []byte(""), nil
	}

	srvObj := api.NewServer(tok, github.DefaultClient(), nil, podman, nil, nil)
	srvObj.NginxRunner = func(args ...string) ([]byte, error) {
		return []byte("nginx: invalid config"), errors.New("exit status 1")
	}
	mux := http.NewServeMux()
	srvObj.Register(mux)
	ts := httptest.NewServer(mux)
	defer ts.Close()

	do := func(method, path, body string, auth bool) *http.Response {
		t.Helper()
		req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if auth {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// All protected endpoints reject unauthenticated calls with 401.
	protected := [][2]string{
		{"GET", "/api/check"},
		{"GET", "/api/check/live-app"},
		{"POST", "/api/pair/new"},
		{"PUT", "/api/git-token"},
		{"DELETE", "/api/git-token"},
		{"GET", "/api/nginx/routes"},
		{"POST", "/api/nginx/routes"},
		{"DELETE", "/api/nginx/routes/a.example.com"},
		{"GET", "/api/nginx/render"},
		{"POST", "/api/nginx/sync"},
		{"POST", "/api/nginx/test"},
		{"POST", "/api/nginx/reload"},
		{"POST", "/api/convert"},
	}
	for _, ep := range protected {
		resp := do(ep[0], ep[1], "", false)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s %s without auth = %d, want 401", ep[0], ep[1], resp.StatusCode)
		}
	}

	// Live HTTP check: live-app is OK, dead-app is DETENIDO, combined /api/check has ok=false.
	checkResp := do("GET", "/api/check/live-app", "", true)
	var liveBody struct {
		OK      bool `json:"ok"`
		Results []struct {
			App   string `json:"app"`
			State string `json:"state"`
			OK    bool   `json:"ok"`
		} `json:"results"`
	}
	if err := json.NewDecoder(checkResp.Body).Decode(&liveBody); err != nil {
		t.Fatal(err)
	}
	checkResp.Body.Close()
	if checkResp.StatusCode != http.StatusOK || !liveBody.OK || len(liveBody.Results) != 1 || liveBody.Results[0].State != "OK" {
		t.Fatalf("live-app check = (%d, %+v)", checkResp.StatusCode, liveBody)
	}

	allResp := do("GET", "/api/check", "", true)
	var allBody struct {
		OK bool `json:"ok"`
	}
	_ = json.NewDecoder(allResp.Body).Decode(&allBody)
	allResp.Body.Close()
	if allResp.StatusCode != http.StatusOK || allBody.OK {
		t.Fatalf("combined /api/check should have ok=false when dead-app is stopped: (%d, %+v)", allResp.StatusCode, allBody)
	}

	// Validation & failure cases.
	badCases := []struct {
		method, path, body string
		wantStatus         int
	}{
		{"POST", "/api/pair/new", `{"url":"ftp://bad"}`, http.StatusBadRequest},
		{"PUT", "/api/git-token", `{"token":""}`, http.StatusBadRequest},
		{"POST", "/api/nginx/routes", `{"domain":"bad domain","target":"8080"}`, http.StatusBadRequest},
		{"POST", "/api/nginx/test", "", http.StatusBadGateway},
		{"POST", "/api/convert", `{"input":""}`, http.StatusBadRequest},
		{"POST", "/api/convert", `{"input":"services:\n  app:\n    build: .\n","apply":true}`, http.StatusBadRequest},
	}
	for _, tc := range badCases {
		resp := do(tc.method, tc.path, tc.body, true)
		resp.Body.Close()
		if resp.StatusCode != tc.wantStatus {
			t.Fatalf("%s %s (%s) = %d, want %d", tc.method, tc.path, tc.body, resp.StatusCode, tc.wantStatus)
		}
	}

	// Compose YAML dry-run converts multiple services.
	composePayload := `{"input":"services:\n  web:\n    image: nginx:alpine\n    ports:\n      - \"8080:80\"\n  cache:\n    image: redis:7-alpine\n","apply":false}`
	convResp := do("POST", "/api/convert", composePayload, true)
	var convBody struct {
		Services []struct {
			Name string `json:"name"`
		} `json:"services"`
	}
	if err := json.NewDecoder(convResp.Body).Decode(&convBody); err != nil {
		t.Fatal(err)
	}
	convResp.Body.Close()
	if convResp.StatusCode != http.StatusOK || len(convBody.Services) != 2 {
		t.Fatalf("compose convert = (%d, %+v), want 2 services", convResp.StatusCode, convBody)
	}
}
