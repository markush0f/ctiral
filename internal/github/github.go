package github

import (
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
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"ctiral/internal/config"
)

type Client struct {
	WebBase string
	APIBase string
	HTTP    *http.Client
}

func DefaultClient() Client {
	return Client{
		WebBase: "https://github.com",
		APIBase: "https://api.github.com",
		HTTP:    &http.Client{Timeout: 15 * time.Second},
	}
}

type ManifestConversion struct {
	ID            int64  `json:"id"`
	Slug          string `json:"slug"`
	PEM           string `json:"pem"`
	WebhookSecret string `json:"webhook_secret"`
	HTMLURL       string `json:"html_url"`
}

func ManifestSetupMux(publicURL, appName, csrfState string, gh Client, onCreated func(ManifestConversion) error) *http.ServeMux {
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
		action := gh.WebBase + "/settings/apps/new?state=" + url.QueryEscape(csrfState)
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
		conv, err := gh.ConvertAppManifest(code)
		if err != nil {
			http.Error(w, "error creando GitHub App: "+err.Error(), http.StatusBadGateway)
			return
		}
		if err := onCreated(conv); err != nil {
			http.Error(w, "error guardando configuración: "+err.Error(), http.StatusInternalServerError)
			return
		}
		installURL := gh.WebBase + "/apps/" + url.PathEscape(conv.Slug) + "/installations/new"
		http.Redirect(w, r, installURL, http.StatusFound)
	})
	return mux
}

func (gh Client) ConvertAppManifest(code string) (ManifestConversion, error) {
	var conv ManifestConversion
	req, err := http.NewRequest(http.MethodPost, gh.APIBase+"/app-manifests/"+url.PathEscape(code)+"/conversions", nil)
	if err != nil {
		return conv, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := gh.HTTP.Do(req)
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

// SignAppJWT signs a short-lived RS256 JWT to authenticate as the GitHub App.
func SignAppJWT(appID int64, pemKey string, now time.Time) (string, error) {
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

// InstallationToken requests a short-lived GitHub App installation access token for cloning private repos.
func (gh Client) InstallationToken(appID int64, pemKey string, installationID int64) (string, error) {
	jwt, err := SignAppJWT(appID, pemKey, time.Now())
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("%s/app/installations/%d/access_tokens", gh.APIBase, installationID), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := gh.HTTP.Do(req)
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

// ListAccessibleRepos queries the GitHub App's installations and returns all repositories it can access.
func (gh Client) ListAccessibleRepos(appID int64, pemKey string) ([]string, error) {
	jwt, err := SignAppJWT(appID, pemKey, time.Now())
	if err != nil {
		return nil, err
	}
	// shortcut: fetches up to 100 installations and 100 repos per installation, add Link pagination if needed.
	req, err := http.NewRequest(http.MethodGet, gh.APIBase+"/app/installations?per_page=100", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := gh.HTTP.Do(req)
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
		tok, err := gh.InstallationToken(appID, pemKey, inst.ID)
		if err != nil {
			return nil, err
		}
		repoReq, err := http.NewRequest(http.MethodGet, gh.APIBase+"/installation/repositories?per_page=100", nil)
		if err != nil {
			return nil, err
		}
		repoReq.Header.Set("Authorization", "Bearer "+tok)
		repoReq.Header.Set("Accept", "application/vnd.github+json")
		repoRes, err := gh.HTTP.Do(repoReq)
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
			if config.RepoPattern.MatchString(r.FullName) && !config.ContainsRepo(repos, r.FullName) {
				repos = append(repos, r.FullName)
			}
		}
	}
	return repos, nil
}

func ListGitHubRepos(gh Client) ([]string, []string, error) {
	st, err := config.LoadState(config.StateFile)
	if err != nil {
		return nil, nil, err
	}
	if st.AppID == 0 || st.PrivateKeyPEM == "" {
		return nil, nil, errors.New("configura primero tu GitHub App con `ctiral login URL_PUBLICA`")
	}
	repos, err := gh.ListAccessibleRepos(st.AppID, st.PrivateKeyPEM)
	if err != nil {
		return nil, nil, err
	}
	return repos, st.Repos, nil
}

func (gh Client) RepoInstallationID(appID int64, pemKey, repo string) (int64, error) {
	jwt, err := SignAppJWT(appID, pemKey, time.Now())
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequest(http.MethodGet, gh.APIBase+"/repos/"+repo+"/installation", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, err := gh.HTTP.Do(req)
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

func (gh Client) BranchCommitSHA(token, repo, branch string) (string, error) {
	req, err := http.NewRequest(http.MethodGet, gh.APIBase+"/repos/"+repo+"/commits/"+url.PathEscape(branch), nil)
	if err != nil {
		return "", err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/vnd.github.sha")
	res, err := gh.HTTP.Do(req)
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
	if !config.CommitPattern.MatchString(sha) {
		return "", errors.New("GitHub devolvió un SHA de commit inválido")
	}
	return sha, nil
}

// PushWebhook verifies GitHub's HMAC-SHA256 signature and calls onPush for pushes to each registered repo's configured branch.
func PushWebhook(repos []string, branches map[string]string, secret []byte, onPush func(repo, ref, commit string, installationID int64)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		// Cap request body at 2 MiB to prevent excessive memory use.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		// Constant-time comparison prevents timing attacks against the signature.
		header, ok := strings.CutPrefix(r.Header.Get("X-Hub-Signature-256"), "sha256=")
		signature, err := hex.DecodeString(header)
		mac := hmac.New(sha256.New, secret)
		mac.Write(body)
		if !ok || err != nil || !hmac.Equal(signature, mac.Sum(nil)) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Header.Get("X-GitHub-Event") != "push" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		var push struct {
			Ref, After string
			Deleted    bool
			Repository struct {
				FullName string `json:"full_name"`
			}
			Installation struct {
				ID int64 `json:"id"`
			}
		}
		if err := json.Unmarshal(body, &push); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wantRef := "refs/heads/" + config.BranchForRepo(branches, push.Repository.FullName)
		if push.Deleted || push.Ref != wantRef || !config.ContainsRepo(repos, push.Repository.FullName) || !config.CommitPattern.MatchString(push.After) {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		onPush(push.Repository.FullName, push.Ref, push.After, push.Installation.ID)
		w.WriteHeader(http.StatusAccepted)
	}
}
