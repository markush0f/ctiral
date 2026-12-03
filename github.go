package main

import (
	"bufio"
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const stateFile = ".ctiral.json"

var stateMu sync.Mutex

var repoPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,99}$`)
var appNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 _-]{0,33}$`)
var envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
var branchPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,127}$`)

type appState struct {
	AppID         int64                        `json:"app_id,omitempty"`
	AppSlug       string                       `json:"app_slug,omitempty"`
	PrivateKeyPEM string                       `json:"private_key_pem,omitempty"`
	WebhookSecret string                       `json:"webhook_secret,omitempty"`
	PublicURL     string                       `json:"public_url,omitempty"`
	APIToken      string                       `json:"api_token,omitempty"`
	AdminUser     string                       `json:"admin_user,omitempty"`
	AdminPassHash string                       `json:"admin_pass_hash,omitempty"`
	Repos         []string                     `json:"repos,omitempty"`
	Ports         map[string]string            `json:"ports,omitempty"`
	Branches      map[string]string            `json:"branches,omitempty"`
	Env           map[string]map[string]string `json:"env,omitempty"`
	Volumes       map[string][]string          `json:"volumes,omitempty"`
}

type githubClient struct {
	webBase string
	apiBase string
	http    *http.Client
}

func defaultGitHubClient() githubClient {
	return githubClient{
		webBase: "https://github.com",
		apiBase: "https://api.github.com",
		http:    &http.Client{Timeout: 15 * time.Second},
	}
}

func loadState(path string) (appState, error) {
	var st appState
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(data, &st)
}

// saveState writes credentials and registered repos atomically with 0600 permissions.
func saveState(path string, st appState) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".ctiral-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return err
	}
	enc := json.NewEncoder(file)
	enc.SetIndent("", "  ")
	err = enc.Encode(st)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), path)
}

// ensureAPIToken returns the existing API bearer token or generates and persists a new 256-bit token.
func ensureAPIToken() (string, error) {
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := loadState(stateFile)
	if err != nil {
		return "", err
	}
	if len(st.APIToken) >= 32 {
		return st.APIToken, nil
	}
	tok, err := randomHex(32)
	if err != nil {
		return "", err
	}
	st.APIToken = tok
	if err := saveState(stateFile, st); err != nil {
		return "", err
	}
	return tok, nil
}

// parseGitHubRepo accepts OWNER/REPO or https://github.com/OWNER/REPO[.git].
func parseGitHubRepo(input string) (string, error) {
	raw := strings.TrimSpace(input)
	if strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://") {
		u, err := url.Parse(raw)
		if err != nil || !strings.EqualFold(u.Host, "github.com") {
			return "", errors.New("usa una URL de github.com o OWNER/REPO")
		}
		raw = strings.Trim(u.Path, "/")
	}
	raw = strings.TrimSuffix(raw, ".git")
	if !repoPattern.MatchString(raw) {
		return "", errors.New("repositorio inválido; usa https://github.com/OWNER/REPO o OWNER/REPO")
	}
	return raw, nil
}

func validatePublicURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", errors.New("URL pública inválida; debe ser https://tu-dominio")
	}
	return u.String(), nil
}

func randomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

type manifestConversion struct {
	ID            int64  `json:"id"`
	Slug          string `json:"slug"`
	PEM           string `json:"pem"`
	WebhookSecret string `json:"webhook_secret"`
	HTMLURL       string `json:"html_url"`
}

// runLogin creates a dedicated GitHub App for this server via the GitHub App Manifest flow (Coolify-style).
func runLogin(w io.Writer, args []string, gh githubClient) error {
	if len(args) < 1 || len(args) > 2 {
		return errors.New("uso: ctiral login URL_PUBLICA [NOMBRE_APP]")
	}
	publicURL, err := validatePublicURL(args[0])
	if err != nil {
		return err
	}
	appName := ""
	if len(args) == 2 {
		appName = strings.TrimSpace(args[1])
		if !appNamePattern.MatchString(appName) {
			return errors.New("nombre de app inválido (1-34 caracteres alfanuméricos, espacios, - o _)")
		}
	} else {
		suffix, err := randomHex(3)
		if err != nil {
			return err
		}
		appName = "ctiral-" + suffix
	}
	csrfState, err := randomHex(16)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", webhookListen)
	if err != nil {
		return err
	}
	defer listener.Close()

	done := make(chan error, 1)
	var finishOnce sync.Once
	finish := func(err error) { finishOnce.Do(func() { done <- err }) }

	mux := manifestSetupMux(publicURL, appName, csrfState, gh, func(conv manifestConversion) error {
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
		installURL := gh.webBase + "/apps/" + url.PathEscape(conv.Slug) + "/installations/new"
		fmt.Fprintf(w, "GitHub App %q (ID %d) creada y guardada en %s\nInstálala en tus repos aquí: %s\n", conv.Slug, conv.ID, stateFile, installURL)
		finish(nil)
		return nil
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			finish(err)
		}
	}()

	fmt.Fprintf(w, "Abre %s/github/setup en tu navegador para crear tu GitHub App (escuchando en http://%s)...\n", publicURL, webhookListen)
	err = <-done
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	return err
}

func manifestSetupMux(publicURL, appName, csrfState string, gh githubClient, onCreated func(manifestConversion) error) *http.ServeMux {
	manifest := map[string]any{
		"name": appName,
		"url":  publicURL,
		"hook_attributes": map[string]any{
			"url":    publicURL + "/webhooks/github",
			"active": true,
		},
		"redirect_url": publicURL + "/github/callback",
		"public":       false,
		"default_permissions": map[string]string{
			"contents": "read",
		},
		"default_events": []string{"push"},
	}
	manifestJSON, _ := json.Marshal(manifest)

	mux := http.NewServeMux()
	mux.HandleFunc("/github/setup", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		action := gh.webBase + "/settings/apps/new?state=" + url.QueryEscape(csrfState)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><html><body><form id="f" method="post" action="%s"><input type="hidden" name="manifest" value="%s"><button type="submit">Crear GitHub App en GitHub</button></form><script>document.getElementById("f").submit();</script></body></html>`,
			html.EscapeString(action), html.EscapeString(string(manifestJSON)))
	})
	mux.HandleFunc("/github/callback", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		gotState := r.URL.Query().Get("state")
		code := r.URL.Query().Get("code")
		if code == "" || !hmac.Equal([]byte(gotState), []byte(csrfState)) {
			http.Error(w, "estado o código inválido", http.StatusBadRequest)
			return
		}
		conv, err := gh.convertAppManifest(code)
		if err != nil {
			http.Error(w, "error creando GitHub App: "+err.Error(), http.StatusBadGateway)
			return
		}
		if err := onCreated(conv); err != nil {
			http.Error(w, "error guardando configuración: "+err.Error(), http.StatusInternalServerError)
			return
		}
		installURL := gh.webBase + "/apps/" + url.PathEscape(conv.Slug) + "/installations/new"
		http.Redirect(w, r, installURL, http.StatusFound)
	})
	return mux
}

func (gh githubClient) convertAppManifest(code string) (manifestConversion, error) {
	var conv manifestConversion
	req, err := http.NewRequest(http.MethodPost, gh.apiBase+"/app-manifests/"+url.PathEscape(code)+"/conversions", nil)
	if err != nil {
		return conv, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := gh.http.Do(req)
	if err != nil {
		return conv, fmt.Errorf("error conectando con GitHub: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		errBody, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return conv, fmt.Errorf("GitHub devolvió HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(errBody)))
	}
	if err := json.NewDecoder(res.Body).Decode(&conv); err != nil {
		return conv, err
	}
	if conv.ID == 0 || conv.PEM == "" || conv.WebhookSecret == "" {
		return conv, errors.New("respuesta incompleta de GitHub al crear la app")
	}
	return conv, nil
}

// signAppJWT signs a short-lived RS256 JWT to authenticate as the GitHub App.
func signAppJWT(appID int64, pemKey string, now time.Time) (string, error) {
	block, _ := pem.Decode([]byte(pemKey))
	if block == nil {
		return "", errors.New("clave privada PEM inválida")
	}
	var rsaKey *rsa.PrivateKey
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		rsaKey = k
	} else if anyKey, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		var ok bool
		rsaKey, ok = anyKey.(*rsa.PrivateKey)
		if !ok {
			return "", errors.New("la clave privada debe ser RSA")
		}
	} else {
		return "", fmt.Errorf("error leyendo clave privada RSA: %w", err)
	}

	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{
		"iat": now.Add(-60 * time.Second).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": strconv.FormatInt(appID, 10),
	})
	if err != nil {
		return "", err
	}
	signingInput := header + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// installationToken requests a short-lived GitHub App installation access token for cloning private repos.
func (gh githubClient) installationToken(appID int64, pemKey string, installationID int64) (string, error) {
	jwt, err := signAppJWT(appID, pemKey, time.Now())
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/app/installations/%d/access_tokens", gh.apiBase, installationID), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := gh.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("error pidiendo token de instalación a GitHub: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		errBody, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return "", fmt.Errorf("GitHub devolvió HTTP %d al pedir token de instalación: %s", res.StatusCode, strings.TrimSpace(string(errBody)))
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&tok); err != nil {
		return "", err
	}
	if tok.Token == "" {
		return "", errors.New("GitHub devolvió un token de instalación vacío")
	}
	return tok.Token, nil
}

// listAccessibleRepos queries the GitHub App's installations and returns all repositories it can access.
func (gh githubClient) listAccessibleRepos(appID int64, pemKey string) ([]string, error) {
	jwt, err := signAppJWT(appID, pemKey, time.Now())
	if err != nil {
		return nil, err
	}
	// shortcut: fetches up to 100 installations and 100 repos per installation, add Link pagination if needed.
	req, err := http.NewRequest(http.MethodGet, gh.apiBase+"/app/installations?per_page=100", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := gh.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("error consultando instalaciones en GitHub: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return nil, fmt.Errorf("GitHub devolvió HTTP %d al listar instalaciones: %s", res.StatusCode, strings.TrimSpace(string(errBody)))
	}
	var installs []struct {
		ID int64 `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&installs); err != nil {
		return nil, err
	}
	if len(installs) == 0 {
		return nil, errors.New("la GitHub App no está instalada en ninguna cuenta o repositorio")
	}

	var repos []string
	for _, inst := range installs {
		tok, err := gh.installationToken(appID, pemKey, inst.ID)
		if err != nil {
			return nil, err
		}
		repoReq, err := http.NewRequest(http.MethodGet, gh.apiBase+"/installation/repositories?per_page=100", nil)
		if err != nil {
			return nil, err
		}
		repoReq.Header.Set("Authorization", "Bearer "+tok)
		repoReq.Header.Set("Accept", "application/vnd.github+json")
		repoRes, err := gh.http.Do(repoReq)
		if err != nil {
			return nil, fmt.Errorf("error consultando repositorios en GitHub: %w", err)
		}
		var body struct {
			Repositories []struct {
				FullName string `json:"full_name"`
			} `json:"repositories"`
		}
		status := repoRes.StatusCode
		var errBody []byte
		if status == http.StatusOK {
			err = json.NewDecoder(repoRes.Body).Decode(&body)
		} else {
			errBody, _ = io.ReadAll(io.LimitReader(repoRes.Body, 4096))
		}
		repoRes.Body.Close()
		if status != http.StatusOK {
			return nil, fmt.Errorf("GitHub devolvió HTTP %d al listar repositorios: %s", status, strings.TrimSpace(string(errBody)))
		}
		if err != nil {
			return nil, err
		}
		for _, r := range body.Repositories {
			if repoPattern.MatchString(r.FullName) && !containsRepo(repos, r.FullName) {
				repos = append(repos, r.FullName)
			}
		}
	}
	return repos, nil
}

func listGitHubRepos(gh githubClient) ([]string, []string, error) {
	st, err := loadState(stateFile)
	if err != nil {
		return nil, nil, err
	}
	if st.AppID == 0 || st.PrivateKeyPEM == "" {
		return nil, nil, errors.New("configura primero tu GitHub App con `ctiral login URL_PUBLICA`")
	}
	repos, err := gh.listAccessibleRepos(st.AppID, st.PrivateKeyPEM)
	if err != nil {
		return nil, nil, err
	}
	return repos, st.Repos, nil
}

func runRepos(w io.Writer, gh githubClient) error {
	repos, registered, err := listGitHubRepos(gh)
	if err != nil {
		return err
	}
	if len(repos) == 0 {
		_, err = fmt.Fprintln(w, "No hay repositorios accesibles para la GitHub App.")
		return err
	}
	for _, repo := range repos {
		mark := ""
		if containsRepo(registered, repo) {
			mark = " [registrado]"
		}
		if _, err := fmt.Fprintf(w, "%s%s\n", repo, mark); err != nil {
			return err
		}
	}
	return nil
}

// runAddInteractive fetches accessible repos from GitHub and prompts the user to select one and an optional port.
func runAddInteractive(w io.Writer, r io.Reader, gh githubClient) error {
	st, err := loadState(stateFile)
	if err != nil {
		return err
	}
	if st.AppID == 0 || st.PrivateKeyPEM == "" {
		return errors.New("configura primero tu GitHub App con `ctiral login URL_PUBLICA`")
	}
	repos, err := gh.listAccessibleRepos(st.AppID, st.PrivateKeyPEM)
	if err != nil {
		return err
	}
	if len(repos) == 0 {
		return errors.New("no hay repositorios accesibles para la GitHub App")
	}
	for i, repo := range repos {
		mark := ""
		if containsRepo(st.Repos, repo) {
			mark = " [registrado]"
		}
		if _, err := fmt.Fprintf(w, "%d) %s%s\n", i+1, repo, mark); err != nil {
			return err
		}
	}
	reader := bufio.NewReader(r)
	fmt.Fprint(w, "Elige número de repositorio: ")
	choiceLine, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	idx, err := strconv.Atoi(strings.TrimSpace(choiceLine))
	if err != nil || idx < 1 || idx > len(repos) {
		return errors.New("selección inválida")
	}
	fmt.Fprint(w, "Puerto (PUERTO_LOCAL:PUERTO_CONTENEDOR, Enter para ninguno): ")
	portLine, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	addArgs := []string{repos[idx-1]}
	if port := strings.TrimSpace(portLine); port != "" {
		addArgs = append(addArgs, port)
	}
	return runAdd(w, addArgs)
}

type projectInfo struct {
	Repo      string   `json:"repo"`
	Container string   `json:"container"`
	Branch    string   `json:"branch"`
	Port      string   `json:"port,omitempty"`
	EnvKeys   []string `json:"env_keys,omitempty"`
	Volumes   []string `json:"volumes,omitempty"`
}

func listProjects() ([]projectInfo, error) {
	st, err := loadState(stateFile)
	if err != nil {
		return nil, err
	}
	projects := make([]projectInfo, 0, len(st.Repos))
	for _, repo := range st.Repos {
		key := strings.ToLower(repo)
		var envKeys []string
		for k := range st.Env[key] {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)
		projects = append(projects, projectInfo{
			Repo:      repo,
			Container: containerNameForRepo(repo),
			Branch:    branchForRepo(st.Branches, repo),
			Port:      st.Ports[key],
			EnvKeys:   envKeys,
			Volumes:   append([]string(nil), st.Volumes[key]...),
		})
	}
	return projects, nil
}

func addProject(rawRepo, rawPort string) (string, string, bool, error) {
	repo, err := parseGitHubRepo(rawRepo)
	if err != nil {
		return "", "", false, err
	}
	portMapping := strings.TrimSpace(rawPort)
	if portMapping != "" {
		if _, _, err := parsePortMapping(portMapping); err != nil {
			return "", "", false, err
		}
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := loadState(stateFile)
	if err != nil {
		return "", "", false, err
	}
	if st.AppID == 0 || st.WebhookSecret == "" {
		return "", "", false, errors.New("configura primero tu GitHub App con `ctiral login URL_PUBLICA`")
	}
	key := strings.ToLower(repo)
	alreadyAdded := containsRepo(st.Repos, repo)
	if !alreadyAdded {
		st.Repos = append(st.Repos, repo)
	}
	if portMapping != "" {
		if st.Ports == nil {
			st.Ports = make(map[string]string)
		}
		st.Ports[key] = portMapping
	}
	if err := saveState(stateFile, st); err != nil {
		return "", "", false, err
	}
	return repo, st.AppSlug, alreadyAdded, nil
}

// runAdd registers a GitHub repository (and optional port mapping) in stateFile.
func runAdd(w io.Writer, args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return errors.New("uso: ctiral add URL_GITHUB [PUERTO_LOCAL:PUERTO_CONTENEDOR]")
	}
	rawPort := ""
	if len(args) == 2 {
		rawPort = args[1]
	}
	repo, appSlug, alreadyAdded, err := addProject(args[0], rawPort)
	if err != nil {
		return err
	}
	if alreadyAdded {
		_, err = fmt.Fprintf(w, "Proyecto %s actualizado\n", repo)
		return err
	}
	_, err = fmt.Fprintf(w, "Proyecto %s registrado (asegúrate de tener instalada la GitHub App %q en ese repositorio)\n", repo, appSlug)
	return err
}

func runProjects(w io.Writer) error {
	projects, err := listProjects()
	if err != nil {
		return err
	}
	if len(projects) == 0 {
		_, err = fmt.Fprintln(w, "No hay proyectos registrados.")
		return err
	}
	if _, err = fmt.Fprintln(w, "REPO\tCONTENEDOR\tRAMA\tPUERTO"); err != nil {
		return err
	}
	for _, p := range projects {
		port := p.Port
		if port == "" {
			port = "-"
		}
		if _, err = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", p.Repo, p.Container, p.Branch, port); err != nil {
			return err
		}
	}
	return nil
}

func removeProject(rawRepo string) (string, error) {
	repo, err := parseGitHubRepo(rawRepo)
	if err != nil {
		return "", err
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := loadState(stateFile)
	if err != nil {
		return "", err
	}
	if !containsRepo(st.Repos, repo) {
		return "", fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	key := strings.ToLower(repo)
	kept := make([]string, 0, len(st.Repos)-1)
	for _, r := range st.Repos {
		if !strings.EqualFold(r, repo) {
			kept = append(kept, r)
		}
	}
	st.Repos = kept
	delete(st.Ports, key)
	delete(st.Branches, key)
	delete(st.Env, key)
	delete(st.Volumes, key)
	if err := saveState(stateFile, st); err != nil {
		return "", err
	}
	return repo, nil
}

// runRemove unregisters a repository from stateFile.
func runRemove(w io.Writer, args []string) error {
	if len(args) != 1 {
		return errors.New("uso: ctiral remove URL_GITHUB")
	}
	repo, err := removeProject(args[0])
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Proyecto %s eliminado\n", repo)
	return err
}

func setProjectEnv(rawRepo, envKey, envVal string) (string, error) {
	repo, err := parseGitHubRepo(rawRepo)
	if err != nil {
		return "", err
	}
	if !envKeyPattern.MatchString(envKey) || strings.ContainsAny(envVal, "\r\n\x00") {
		return "", errors.New("variable inválida; usa CLAVE=VALOR (sin saltos de línea)")
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := loadState(stateFile)
	if err != nil {
		return "", err
	}
	if !containsRepo(st.Repos, repo) {
		return "", fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	key := strings.ToLower(repo)
	if st.Env == nil {
		st.Env = make(map[string]map[string]string)
	}
	if st.Env[key] == nil {
		st.Env[key] = make(map[string]string)
	}
	st.Env[key][envKey] = envVal
	return repo, saveState(stateFile, st)
}

func unsetProjectEnv(rawRepo, envKey string) (string, error) {
	repo, err := parseGitHubRepo(rawRepo)
	if err != nil {
		return "", err
	}
	if !envKeyPattern.MatchString(envKey) {
		return "", errors.New("clave de variable inválida")
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := loadState(stateFile)
	if err != nil {
		return "", err
	}
	if !containsRepo(st.Repos, repo) {
		return "", fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	key := strings.ToLower(repo)
	if st.Env[key] != nil {
		delete(st.Env[key], envKey)
		if len(st.Env[key]) == 0 {
			delete(st.Env, key)
		}
	}
	return repo, saveState(stateFile, st)
}

func listProjectEnvKeys(rawRepo string) ([]string, error) {
	repo, err := parseGitHubRepo(rawRepo)
	if err != nil {
		return nil, err
	}
	st, err := loadState(stateFile)
	if err != nil {
		return nil, err
	}
	if !containsRepo(st.Repos, repo) {
		return nil, fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	vars := st.Env[strings.ToLower(repo)]
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}

// runEnv manages per-project environment variables stored in stateFile (0600).
func runEnv(w io.Writer, args []string) error {
	if len(args) < 2 {
		return errors.New("uso: ctiral env <set|unset|list> URL_GITHUB [CLAVE=VALOR|CLAVE]")
	}
	switch args[0] {
	case "set":
		if len(args) != 3 {
			return errors.New("uso: ctiral env set URL_GITHUB CLAVE=VALOR")
		}
		k, v, ok := strings.Cut(args[2], "=")
		if !ok {
			return errors.New("variable inválida; usa CLAVE=VALOR (sin saltos de línea)")
		}
		repo, err := setProjectEnv(args[1], k, v)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "Variable %s guardada en %s\n", k, repo)
		return err
	case "unset":
		if len(args) != 3 {
			return errors.New("uso: ctiral env unset URL_GITHUB CLAVE")
		}
		repo, err := unsetProjectEnv(args[1], args[2])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "Variable %s eliminada de %s\n", args[2], repo)
		return err
	case "list":
		if len(args) != 2 {
			return errors.New("uso: ctiral env list URL_GITHUB")
		}
		keys, err := listProjectEnvKeys(args[1])
		if err != nil {
			return err
		}
		if len(keys) == 0 {
			_, err = fmt.Fprintln(w, "No hay variables configuradas.")
			return err
		}
		for _, k := range keys {
			if _, err := fmt.Fprintln(w, k); err != nil {
				return err
			}
		}
		return nil
	default:
		return errors.New("uso: ctiral env <set|unset|list> URL_GITHUB [CLAVE=VALOR|CLAVE]")
	}
}

func parseVolumeMapping(raw string) (string, error) {
	spec := strings.TrimSpace(raw)
	if spec == "" || strings.ContainsAny(spec, " \t\r\n\x00,") || strings.Contains(spec, "..") {
		return "", errors.New("volumen inválido; usa ORIGEN:DESTINO (ej. datos:/app/data)")
	}
	src, dst, ok := strings.Cut(spec, ":")
	if !ok || strings.Contains(dst, ":") || src == "" || !strings.HasPrefix(dst, "/") || dst == "/" {
		return "", errors.New("volumen inválido; usa ORIGEN:DESTINO con destino absoluto (ej. datos:/app/data)")
	}
	if !strings.HasPrefix(src, "/") && !namePattern.MatchString(src) {
		return "", errors.New("origen de volumen inválido; usa un nombre válido o una ruta absoluta")
	}
	return src + ":" + dst, nil
}

func addProjectVolume(rawRepo, rawVol string) (string, string, bool, error) {
	repo, err := parseGitHubRepo(rawRepo)
	if err != nil {
		return "", "", false, err
	}
	vol, err := parseVolumeMapping(rawVol)
	if err != nil {
		return "", "", false, err
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := loadState(stateFile)
	if err != nil {
		return "", "", false, err
	}
	if !containsRepo(st.Repos, repo) {
		return "", "", false, fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	key := strings.ToLower(repo)
	for _, existing := range st.Volumes[key] {
		if existing == vol {
			return repo, vol, true, nil
		}
	}
	if st.Volumes == nil {
		st.Volumes = make(map[string][]string)
	}
	st.Volumes[key] = append(st.Volumes[key], vol)
	return repo, vol, false, saveState(stateFile, st)
}

func removeProjectVolume(rawRepo, rawVol string) (string, string, error) {
	repo, err := parseGitHubRepo(rawRepo)
	if err != nil {
		return "", "", err
	}
	target := strings.TrimSpace(rawVol)
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := loadState(stateFile)
	if err != nil {
		return "", "", err
	}
	if !containsRepo(st.Repos, repo) {
		return "", "", fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	key := strings.ToLower(repo)
	kept := make([]string, 0, len(st.Volumes[key]))
	removed := false
	for _, v := range st.Volumes[key] {
		if v == target {
			removed = true
			continue
		}
		kept = append(kept, v)
	}
	if !removed {
		return "", "", fmt.Errorf("el volumen %s no está configurado en %s", target, repo)
	}
	if len(kept) == 0 {
		delete(st.Volumes, key)
	} else {
		st.Volumes[key] = kept
	}
	return repo, target, saveState(stateFile, st)
}

func listProjectVolumes(rawRepo string) ([]string, error) {
	repo, err := parseGitHubRepo(rawRepo)
	if err != nil {
		return nil, err
	}
	st, err := loadState(stateFile)
	if err != nil {
		return nil, err
	}
	if !containsRepo(st.Repos, repo) {
		return nil, fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	return append([]string{}, st.Volumes[strings.ToLower(repo)]...), nil
}

// runVolume manages persistent volumes per registered project.
func runVolume(w io.Writer, args []string) error {
	if len(args) < 2 {
		return errors.New("uso: ctiral volume <add|remove|list> URL_GITHUB [ORIGEN:DESTINO]")
	}
	switch args[0] {
	case "add":
		if len(args) != 3 {
			return errors.New("uso: ctiral volume add URL_GITHUB ORIGEN:DESTINO")
		}
		repo, vol, existed, err := addProjectVolume(args[1], args[2])
		if err != nil {
			return err
		}
		if existed {
			_, err = fmt.Fprintf(w, "Volumen %s ya configurado en %s\n", vol, repo)
			return err
		}
		_, err = fmt.Fprintf(w, "Volumen %s guardado en %s\n", vol, repo)
		return err
	case "remove":
		if len(args) != 3 {
			return errors.New("uso: ctiral volume remove URL_GITHUB ORIGEN:DESTINO")
		}
		repo, target, err := removeProjectVolume(args[1], args[2])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "Volumen %s eliminado de %s\n", target, repo)
		return err
	case "list":
		if len(args) != 2 {
			return errors.New("uso: ctiral volume list URL_GITHUB")
		}
		vols, err := listProjectVolumes(args[1])
		if err != nil {
			return err
		}
		if len(vols) == 0 {
			_, err = fmt.Fprintln(w, "No hay volúmenes configurados.")
			return err
		}
		for _, v := range vols {
			if _, err := fmt.Fprintln(w, v); err != nil {
				return err
			}
		}
		return nil
	default:
		return errors.New("uso: ctiral volume <add|remove|list> URL_GITHUB [ORIGEN:DESTINO]")
	}
}

func branchForRepo(branches map[string]string, repo string) string {
	if b := branches[strings.ToLower(repo)]; b != "" {
		return b
	}
	return "main"
}

func validateBranch(raw string) (string, error) {
	b := strings.TrimSpace(raw)
	if !branchPattern.MatchString(b) || strings.Contains(b, "..") || strings.Contains(b, "//") || strings.HasSuffix(b, "/") || strings.HasSuffix(b, ".lock") {
		return "", errors.New("nombre de rama inválido")
	}
	return b, nil
}

func setProjectBranch(rawRepo, rawBranch string) (string, string, error) {
	repo, err := parseGitHubRepo(rawRepo)
	if err != nil {
		return "", "", err
	}
	branch, err := validateBranch(rawBranch)
	if err != nil {
		return "", "", err
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	st, err := loadState(stateFile)
	if err != nil {
		return "", "", err
	}
	if !containsRepo(st.Repos, repo) {
		return "", "", fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	if st.Branches == nil {
		st.Branches = make(map[string]string)
	}
	st.Branches[strings.ToLower(repo)] = branch
	return repo, branch, saveState(stateFile, st)
}

// runBranch configures the target Git branch for automatic and manual deploys of a registered project.
func runBranch(w io.Writer, args []string) error {
	if len(args) != 2 {
		return errors.New("uso: ctiral branch URL_GITHUB RAMA")
	}
	repo, branch, err := setProjectBranch(args[0], args[1])
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Rama de %s configurada a %s\n", repo, branch)
	return err
}

func (gh githubClient) repoInstallationID(appID int64, pemKey, repo string) (int64, error) {
	jwt, err := signAppJWT(appID, pemKey, time.Now())
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequest(http.MethodGet, gh.apiBase+"/repos/"+repo+"/installation", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := gh.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("error buscando instalación en GitHub: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return 0, fmt.Errorf("GitHub devolvió HTTP %d al consultar instalación de %s: %s", res.StatusCode, repo, strings.TrimSpace(string(errBody)))
	}
	var inst struct {
		ID int64 `json:"id"`
	}
	if err := json.NewDecoder(res.Body).Decode(&inst); err != nil {
		return 0, err
	}
	if inst.ID == 0 {
		return 0, errors.New("no se encontró instalación de la GitHub App para este repositorio")
	}
	return inst.ID, nil
}

func (gh githubClient) branchCommitSHA(token, repo, branch string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, gh.apiBase+"/repos/"+repo+"/commits/"+url.PathEscape(branch), nil)
	if err != nil {
		return "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/vnd.github.sha")
	res, err := gh.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("error consultando último commit en GitHub: %w", err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub devolvió HTTP %d al consultar rama %s: %s", res.StatusCode, branch, strings.TrimSpace(string(body)))
	}
	sha := strings.TrimSpace(string(body))
	if !commitPattern.MatchString(sha) {
		return "", errors.New("GitHub devolvió un SHA de commit inválido")
	}
	return sha, nil
}

func resolveProjectCommit(rawRepo string, gh githubClient) (appState, string, string, int64, string, string, error) {
	repo, err := parseGitHubRepo(rawRepo)
	if err != nil {
		return appState{}, "", "", 0, "", "", err
	}
	st, err := loadState(stateFile)
	if err != nil {
		return appState{}, "", "", 0, "", "", err
	}
	if st.AppID == 0 || st.PrivateKeyPEM == "" {
		return appState{}, "", "", 0, "", "", errors.New("configura primero tu GitHub App con `ctiral login URL_PUBLICA`")
	}
	if !containsRepo(st.Repos, repo) {
		return appState{}, "", "", 0, "", "", fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	branch := branchForRepo(st.Branches, repo)
	installID, err := gh.repoInstallationID(st.AppID, st.PrivateKeyPEM, repo)
	if err != nil {
		return appState{}, "", "", 0, "", "", err
	}
	token, err := gh.installationToken(st.AppID, st.PrivateKeyPEM, installID)
	if err != nil {
		return appState{}, "", "", 0, "", "", err
	}
	sha, err := gh.branchCommitSHA(token, repo, branch)
	if err != nil {
		return appState{}, "", "", 0, "", "", err
	}
	return st, repo, branch, installID, token, sha, nil
}

func redeployProject(rawRepo string, gh githubClient, checkout gitCheckoutFunc, podman podmanRunner) (string, string, string, error) {
	st, repo, branch, installID, token, sha, err := resolveProjectCommit(rawRepo, gh)
	if err != nil {
		return "", "", "", err
	}
	var store *deployStore
	var recID int64
	if s, err := openDeployStore(historyDBFile); err == nil {
		store = s
		defer store.Close()
		recID, _ = store.record(repo, branch, sha, "cli", "running")
	}
	reuseToken := func(appState, int64) (string, error) { return token, nil }
	err = deployRepoCommit(st, repo, sha, installID, reuseToken, checkout, podman)
	_ = store.markFinished(recID, err)
	if err != nil {
		return "", "", "", err
	}
	return repo, branch, sha, nil
}

// runRedeploy fetches the latest commit on the configured branch and deploys without waiting for a Git push.
func runRedeploy(w io.Writer, args []string, gh githubClient, checkout gitCheckoutFunc, podman podmanRunner) error {
	if len(args) != 1 {
		return errors.New("uso: ctiral redeploy URL_GITHUB")
	}
	repo, branch, sha, err := redeployProject(args[0], gh, checkout, podman)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Proyecto %s desplegado (%s @ %s)\n", repo, branch, sha[:12])
	return err
}

func containsRepo(repos []string, target string) bool {
	for _, r := range repos {
		if strings.EqualFold(r, target) {
			return true
		}
	}
	return false
}
