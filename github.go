package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const stateFile = ".ctiral.json"

var repoPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,99}$`)

type appState struct {
	Token         string   `json:"token,omitempty"`
	WebhookSecret string   `json:"webhook_secret,omitempty"`
	PublicURL     string   `json:"public_url,omitempty"`
	Repos         []string `json:"repos,omitempty"`
}

type githubClient struct {
	authBase string
	apiBase  string
	http     *http.Client
}

func defaultGitHubClient() githubClient {
	return githubClient{
		authBase: "https://github.com",
		apiBase:  "https://api.github.com",
		http:     &http.Client{Timeout: 15 * time.Second},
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

// envOrDotEnv prefers process environment variables over .env so deployed config wins.
func envOrDotEnv(key string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	data, err := os.ReadFile(".env")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok && strings.TrimSpace(k) == key {
			return strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return ""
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

func generateSecret() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// runLogin authenticates with GitHub using OAuth Device Flow and stores the token in stateFile.
func runLogin(w io.Writer, gh githubClient, sleep func(time.Duration)) error {
	clientID := envOrDotEnv("CTIRAL_GITHUB_CLIENT_ID")
	if clientID == "" {
		return errors.New("configura CTIRAL_GITHUB_CLIENT_ID (en tu entorno o .env) con el Client ID de tu GitHub OAuth App")
	}
	form := url.Values{"client_id": {clientID}, "scope": {"repo"}}
	req, err := http.NewRequest(http.MethodPost, gh.authBase+"/login/device/code", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := gh.http.Do(req)
	if err != nil {
		return fmt.Errorf("error conectando con GitHub: %w", err)
	}
	defer res.Body.Close()
	var code struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
		Error           string `json:"error"`
	}
	if err := json.NewDecoder(res.Body).Decode(&code); err != nil {
		return fmt.Errorf("respuesta inválida de GitHub: %w", err)
	}
	if res.StatusCode != http.StatusOK || code.DeviceCode == "" {
		return fmt.Errorf("GitHub rechazó el inicio de sesión (%s)", code.Error)
	}
	fmt.Fprintf(w, "Abre %s e introduce el código: %s\nEsperando autorización...\n", code.VerificationURI, code.UserCode)

	interval := time.Duration(code.Interval) * time.Second
	if interval <= 0 {
		interval = 5 * time.Second
	}
	deadline := time.Now().Add(time.Duration(code.ExpiresIn) * time.Second)
	if code.ExpiresIn <= 0 {
		deadline = time.Now().Add(10 * time.Minute)
	}
	for time.Now().Before(deadline) {
		sleep(interval)
		token, errCode, err := gh.pollDeviceToken(clientID, code.DeviceCode)
		if err != nil {
			return err
		}
		switch errCode {
		case "":
			st, err := loadState(stateFile)
			if err != nil {
				return err
			}
			st.Token = token
			if err := saveState(stateFile, st); err != nil {
				return err
			}
			_, err = fmt.Fprintln(w, "Sesión de GitHub iniciada y guardada en .ctiral.json")
			return err
		case "authorization_pending":
			continue
		case "slow_down":
			interval += 5 * time.Second
		default:
			return fmt.Errorf("autorización cancelada o fallida (%s)", errCode)
		}
	}
	return errors.New("el código de autorización expiró; vuelve a ejecutar ctiral login")
}

func (gh githubClient) pollDeviceToken(clientID, deviceCode string) (string, string, error) {
	form := url.Values{
		"client_id":   {clientID},
		"device_code": {deviceCode},
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
	}
	req, err := http.NewRequest(http.MethodPost, gh.authBase+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := gh.http.Do(req)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := json.NewDecoder(res.Body).Decode(&tok); err != nil {
		return "", "", err
	}
	return tok.AccessToken, tok.Error, nil
}

// runAdd registers a GitHub repository in stateFile and creates its push webhook via GitHub API.
func runAdd(w io.Writer, args []string, gh githubClient) error {
	if len(args) < 1 || len(args) > 2 {
		return errors.New("uso: ctiral add URL_GITHUB [URL_PUBLICA]")
	}
	repo, err := parseGitHubRepo(args[0])
	if err != nil {
		return err
	}
	st, err := loadState(stateFile)
	if err != nil {
		return err
	}
	if st.Token == "" {
		return errors.New("inicia sesión primero con `ctiral login`")
	}
	rawURL := st.PublicURL
	if len(args) == 2 {
		rawURL = args[1]
	} else if envURL := envOrDotEnv("CTIRAL_PUBLIC_URL"); envURL != "" {
		rawURL = envURL
	}
	if rawURL == "" {
		return errors.New("indica tu URL pública HTTPS (ej: ctiral add https://github.com/OWNER/REPO https://tu-dominio) o configura CTIRAL_PUBLIC_URL")
	}
	publicURL, err := validatePublicURL(rawURL)
	if err != nil {
		return err
	}
	if st.WebhookSecret == "" {
		st.WebhookSecret, err = generateSecret()
		if err != nil {
			return err
		}
	}
	if err := gh.createPushWebhook(st.Token, repo, publicURL+"/webhooks/github", st.WebhookSecret); err != nil {
		return err
	}
	st.PublicURL = publicURL
	if !containsRepo(st.Repos, repo) {
		st.Repos = append(st.Repos, repo)
	}
	if err := saveState(stateFile, st); err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Proyecto %s registrado y webhook creado en GitHub (%s/webhooks/github)\n", repo, publicURL)
	return err
}

func (gh githubClient) createPushWebhook(token, repo, webhookURL, secret string) error {
	payload := map[string]any{
		"name":   "web",
		"active": true,
		"events": []string{"push"},
		"config": map[string]string{
			"url":          webhookURL,
			"content_type": "json",
			"secret":       secret,
			"insecure_ssl": "0",
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, gh.apiBase+"/repos/"+repo+"/hooks", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Content-Type", "application/json")
	res, err := gh.http.Do(req)
	if err != nil {
		return fmt.Errorf("error creando webhook en GitHub: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusCreated {
		return nil
	}
	errBody, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	return fmt.Errorf("GitHub devolvió HTTP %d al crear el webhook: %s", res.StatusCode, strings.TrimSpace(string(errBody)))
}

func containsRepo(repos []string, target string) bool {
	for _, r := range repos {
		if strings.EqualFold(r, target) {
			return true
		}
	}
	return false
}
