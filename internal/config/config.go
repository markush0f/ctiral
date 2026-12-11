package config

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	StateFile     = ".ctiral.json"
	HistoryDBFile = ".ctiral.db"
	WebhookListen = "127.0.0.1:8090"
)

var (
	// Restrict container names and image refs to prevent Podman flag injection.
	NamePattern     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)
	ImagePattern    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:@-]{0,254}$`)
	RepoPattern     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,38}/[a-zA-Z0-9_-][a-zA-Z0-9_.-]{0,99}$`)
	AppNamePattern  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 _-]{0,33}$`)
	EnvKeyPattern   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
	BranchPattern   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,127}$`)
	CommitPattern   = regexp.MustCompile(`^[a-f0-9]{40}$`)
	UsernamePattern = regexp.MustCompile(`^[a-zA-Z0-9._-]{2,64}$`)
	DomainPattern   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)+$`)

	StateMu sync.Mutex
)

type PipelineStep struct {
	Name    string `json:"name"`
	Image   string `json:"image"`
	Command string `json:"command"`
}

type PairingCode struct {
	Code      string    `json:"code"`
	Port      string    `json:"port,omitempty"`
	Domain    string    `json:"domain,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

type AppState struct {
	AppID         int64                        `json:"app_id,omitempty"`
	AppSlug       string                       `json:"app_slug,omitempty"`
	PrivateKeyPEM string                       `json:"private_key_pem,omitempty"`
	WebhookSecret string                       `json:"webhook_secret,omitempty"`
	GitToken      string                       `json:"git_token,omitempty"`
	PublicURL     string                       `json:"public_url,omitempty"`
	APIToken      string                       `json:"api_token,omitempty"`
	AdminUser     string                       `json:"admin_user,omitempty"`
	AdminPassHash string                       `json:"admin_pass_hash,omitempty"`
	Repos         []string                     `json:"repos,omitempty"`
	Ports         map[string]string            `json:"ports,omitempty"`
	Branches      map[string]string            `json:"branches,omitempty"`
	Env           map[string]map[string]string `json:"env,omitempty"`
	Volumes       map[string][]string          `json:"volumes,omitempty"`
	Pipelines     map[string][]PipelineStep    `json:"pipelines,omitempty"`
	Healthchecks  map[string]string            `json:"healthchecks,omitempty"`
	Domains       map[string]string            `json:"domains,omitempty"`
	NginxRoutes   map[string]string            `json:"nginx_routes,omitempty"`
	PairingCodes  []PairingCode                `json:"pairing_codes,omitempty"`
}

type ProjectInfo struct {
	Repo        string         `json:"repo"`
	Container   string         `json:"container"`
	Branch      string         `json:"branch"`
	Port        string         `json:"port,omitempty"`
	EnvKeys     []string       `json:"env_keys,omitempty"`
	Volumes     []string       `json:"volumes,omitempty"`
	Pipeline    []PipelineStep `json:"pipeline,omitempty"`
	Healthcheck string         `json:"healthcheck,omitempty"`
	Domain      string         `json:"domain,omitempty"`
}

func RandomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// DataDir returns the global Ctiral server data directory (~/.config/ctiral or CTIRAL_DATA_DIR).
// Under `go test` without CTIRAL_DATA_DIR it defaults to "." so tests using t.Chdir stay isolated.
func DataDir() string {
	if custom := strings.TrimSpace(os.Getenv("CTIRAL_DATA_DIR")); custom != "" {
		return custom
	}
	if testing.Testing() {
		return "."
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "."
	}
	return filepath.Join(base, "ctiral")
}

// ResolveStatePath resolves the default StateFile to the global DataDir/state.json.
func ResolveStatePath(path string) string {
	if path != StateFile {
		return path
	}
	dir := DataDir()
	if dir == "." {
		return StateFile
	}
	return filepath.Join(dir, "state.json")
}

// ResolveHistoryDBPath resolves the default HistoryDBFile to the global DataDir/history.db.
func ResolveHistoryDBPath(path string) string {
	if path != HistoryDBFile {
		return path
	}
	dir := DataDir()
	if dir == "." {
		return HistoryDBFile
	}
	return filepath.Join(dir, "history.db")
}

func LoadState(path string) (AppState, error) {
	path = ResolveStatePath(path)
	var st AppState
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(data, &st)
}

// SaveState writes credentials and registered repos atomically with 0600 permissions.
func SaveState(path string, st AppState) error {
	path = ResolveStatePath(path)
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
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

// EnsureAPIToken returns the existing API bearer token or generates and persists a new 256-bit token.
func EnsureAPIToken() (string, error) {
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", err
	}
	if len(st.APIToken) >= 32 {
		return st.APIToken, nil
	}
	tok, err := RandomHex(32)
	if err != nil {
		return "", err
	}
	st.APIToken = tok
	if err := SaveState(StateFile, st); err != nil {
		return "", err
	}
	return tok, nil
}

// ParseGitHubRepo accepts OWNER/REPO or https://github.com/OWNER/REPO[.git].
func ParseGitHubRepo(input string) (string, error) {
	raw := strings.TrimSpace(input)
	if strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://") {
		u, err := url.Parse(raw)
		if err != nil || !strings.EqualFold(u.Host, "github.com") {
			return "", errors.New("usa una URL de github.com o OWNER/REPO")
		}
		raw = strings.Trim(u.Path, "/")
	}
	raw = strings.TrimSuffix(raw, ".git")
	if !RepoPattern.MatchString(raw) {
		return "", errors.New("repositorio inválido; usa https://github.com/OWNER/REPO o OWNER/REPO")
	}
	return raw, nil
}

func ValidatePublicURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", errors.New("URL pública inválida; debe ser https://tu-dominio")
	}
	return u.String(), nil
}

func ParsePortMapping(raw string) (uint64, uint64, error) {
	hostText, portText, ok := strings.Cut(raw, ":")
	if !ok {
		return 0, 0, errors.New("usa PUERTO_LOCAL:PUERTO_CONTENEDOR con ambos puertos entre 1 y 65535")
	}
	host, hostErr := strconv.ParseUint(hostText, 10, 16)
	port, portErr := strconv.ParseUint(portText, 10, 16)
	if hostErr != nil || portErr != nil || host == 0 || port == 0 {
		return 0, 0, errors.New("usa PUERTO_LOCAL:PUERTO_CONTENEDOR con ambos puertos entre 1 y 65535")
	}
	return host, port, nil
}

func ParseVolumeMapping(raw string) (string, error) {
	spec := strings.TrimSpace(raw)
	if spec == "" || strings.ContainsAny(spec, " \t\r\n\x00,") || strings.Contains(spec, "..") {
		return "", errors.New("volumen inválido; usa ORIGEN:DESTINO (ej. datos:/app/data)")
	}
	src, dst, ok := strings.Cut(spec, ":")
	if !ok || strings.Contains(dst, ":") || src == "" || !strings.HasPrefix(dst, "/") || dst == "/" {
		return "", errors.New("volumen inválido; usa ORIGEN:DESTINO con destino absoluto (ej. datos:/app/data)")
	}
	if !strings.HasPrefix(src, "/") && !NamePattern.MatchString(src) {
		return "", errors.New("origen de volumen inválido; usa un nombre válido o una ruta absoluta")
	}
	return src + ":" + dst, nil
}

func ValidateBranch(raw string) (string, error) {
	b := strings.TrimSpace(raw)
	if !BranchPattern.MatchString(b) || strings.Contains(b, "..") || strings.Contains(b, "//") || strings.HasSuffix(b, "/") || strings.HasSuffix(b, ".lock") {
		return "", errors.New("nombre de rama inválido")
	}
	return b, nil
}

func BranchForRepo(branches map[string]string, repo string) string {
	if b := branches[strings.ToLower(repo)]; b != "" {
		return b
	}
	return "main"
}

func ContainerNameForRepo(repo string) string {
	name := strings.ReplaceAll(strings.ToLower(repo), "/", "-")
	if len(name) > 63 {
		name = name[:63]
	}
	return name
}

func ContainsRepo(repos []string, target string) bool {
	for _, r := range repos {
		if strings.EqualFold(r, target) {
			return true
		}
	}
	return false
}

func ListProjects() ([]ProjectInfo, error) {
	st, err := LoadState(StateFile)
	if err != nil {
		return nil, err
	}
	projects := make([]ProjectInfo, 0, len(st.Repos))
	for _, repo := range st.Repos {
		key := strings.ToLower(repo)
		var envKeys []string
		for k := range st.Env[key] {
			envKeys = append(envKeys, k)
		}
		sort.Strings(envKeys)
		projects = append(projects, ProjectInfo{
			Repo:        repo,
			Container:   ContainerNameForRepo(repo),
			Branch:      BranchForRepo(st.Branches, repo),
			Port:        st.Ports[key],
			EnvKeys:     envKeys,
			Volumes:     append([]string(nil), st.Volumes[key]...),
			Pipeline:    append([]PipelineStep(nil), st.Pipelines[key]...),
			Healthcheck: st.Healthchecks[key],
			Domain:      st.Domains[key],
		})
	}
	return projects, nil
}

func AddProject(rawRepo, rawPort string) (string, string, bool, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return "", "", false, err
	}
	portMapping := strings.TrimSpace(rawPort)
	if portMapping != "" {
		if _, _, err := ParsePortMapping(portMapping); err != nil {
			return "", "", false, err
		}
	}
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", "", false, err
	}
	key := strings.ToLower(repo)
	alreadyAdded := ContainsRepo(st.Repos, repo)
	if !alreadyAdded {
		st.Repos = append(st.Repos, repo)
	}
	if portMapping != "" {
		if st.Ports == nil {
			st.Ports = make(map[string]string)
		}
		st.Ports[key] = portMapping
	}
	if err := SaveState(StateFile, st); err != nil {
		return "", "", false, err
	}
	return repo, st.AppSlug, alreadyAdded, nil
}

func RemoveProject(rawRepo string) (string, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return "", err
	}
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", err
	}
	if !ContainsRepo(st.Repos, repo) {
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
	delete(st.Pipelines, key)
	delete(st.Healthchecks, key)
	delete(st.Domains, key)
	if err := SaveState(StateFile, st); err != nil {
		return "", err
	}
	return repo, nil
}

func SetProjectEnv(rawRepo, envKey, envVal string) (string, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return "", err
	}
	if !EnvKeyPattern.MatchString(envKey) || strings.ContainsAny(envVal, "\r\n\x00") {
		return "", errors.New("variable inválida; usa CLAVE=VALOR (sin saltos de línea)")
	}
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", err
	}
	if !ContainsRepo(st.Repos, repo) {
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
	return repo, SaveState(StateFile, st)
}

func UnsetProjectEnv(rawRepo, envKey string) (string, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return "", err
	}
	if !EnvKeyPattern.MatchString(envKey) {
		return "", errors.New("clave de variable inválida")
	}
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", err
	}
	if !ContainsRepo(st.Repos, repo) {
		return "", fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	key := strings.ToLower(repo)
	if st.Env[key] != nil {
		delete(st.Env[key], envKey)
		if len(st.Env[key]) == 0 {
			delete(st.Env, key)
		}
	}
	return repo, SaveState(StateFile, st)
}

func ListProjectEnvKeys(rawRepo string) ([]string, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return nil, err
	}
	st, err := LoadState(StateFile)
	if err != nil {
		return nil, err
	}
	if !ContainsRepo(st.Repos, repo) {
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

func AddProjectVolume(rawRepo, rawVol string) (string, string, bool, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return "", "", false, err
	}
	vol, err := ParseVolumeMapping(rawVol)
	if err != nil {
		return "", "", false, err
	}
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", "", false, err
	}
	if !ContainsRepo(st.Repos, repo) {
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
	return repo, vol, false, SaveState(StateFile, st)
}

func RemoveProjectVolume(rawRepo, rawVol string) (string, string, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return "", "", err
	}
	target := strings.TrimSpace(rawVol)
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", "", err
	}
	if !ContainsRepo(st.Repos, repo) {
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
	return repo, target, SaveState(StateFile, st)
}

func ListProjectVolumes(rawRepo string) ([]string, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return nil, err
	}
	st, err := LoadState(StateFile)
	if err != nil {
		return nil, err
	}
	if !ContainsRepo(st.Repos, repo) {
		return nil, fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	return append([]string{}, st.Volumes[strings.ToLower(repo)]...), nil
}

func SetProjectBranch(rawRepo, rawBranch string) (string, string, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return "", "", err
	}
	branch, err := ValidateBranch(rawBranch)
	if err != nil {
		return "", "", err
	}
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", "", err
	}
	if !ContainsRepo(st.Repos, repo) {
		return "", "", fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	if st.Branches == nil {
		st.Branches = make(map[string]string)
	}
	st.Branches[strings.ToLower(repo)] = branch
	return repo, branch, SaveState(StateFile, st)
}

func ValidatePipelineSteps(steps []PipelineStep) ([]PipelineStep, error) {
	if len(steps) > 20 {
		return nil, errors.New("máximo 20 pasos por pipeline")
	}
	cleaned := make([]PipelineStep, 0, len(steps))
	for i, s := range steps {
		name := strings.TrimSpace(s.Name)
		image := strings.TrimSpace(s.Image)
		cmd := strings.TrimSpace(s.Command)
		if name == "" || len(name) > 64 || strings.ContainsAny(name, "\r\n\x00") {
			return nil, fmt.Errorf("paso %d: nombre inválido (1-64 caracteres)", i+1)
		}
		if !ImagePattern.MatchString(image) {
			return nil, fmt.Errorf("paso %d (%s): imagen inválida", i+1, name)
		}
		if cmd == "" || len(cmd) > 2048 || strings.ContainsRune(cmd, '\x00') {
			return nil, fmt.Errorf("paso %d (%s): comando inválido", i+1, name)
		}
		cleaned = append(cleaned, PipelineStep{Name: name, Image: image, Command: cmd})
	}
	return cleaned, nil
}

func GetProjectPipeline(rawRepo string) ([]PipelineStep, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return nil, err
	}
	st, err := LoadState(StateFile)
	if err != nil {
		return nil, err
	}
	if !ContainsRepo(st.Repos, repo) {
		return nil, fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	return append([]PipelineStep{}, st.Pipelines[strings.ToLower(repo)]...), nil
}

func SetProjectPipeline(rawRepo string, rawSteps []PipelineStep) (string, []PipelineStep, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return "", nil, err
	}
	steps, err := ValidatePipelineSteps(rawSteps)
	if err != nil {
		return "", nil, err
	}
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", nil, err
	}
	if !ContainsRepo(st.Repos, repo) {
		return "", nil, fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	key := strings.ToLower(repo)
	if len(steps) == 0 {
		delete(st.Pipelines, key)
	} else {
		if st.Pipelines == nil {
			st.Pipelines = make(map[string][]PipelineStep)
		}
		st.Pipelines[key] = steps
	}
	return repo, steps, SaveState(StateFile, st)
}

func ValidateHealthcheck(raw string) (string, error) {
	path := strings.TrimSpace(raw)
	if path == "" {
		return "", nil
	}
	if !strings.HasPrefix(path, "/") || len(path) > 256 || strings.ContainsAny(path, " \t\r\n\x00") {
		return "", errors.New("healthcheck inválido; usa una ruta como /health (o vacío para desactivar)")
	}
	return path, nil
}

func SetProjectHealthcheck(rawRepo, rawPath string) (string, string, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return "", "", err
	}
	path, err := ValidateHealthcheck(rawPath)
	if err != nil {
		return "", "", err
	}
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", "", err
	}
	if !ContainsRepo(st.Repos, repo) {
		return "", "", fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	key := strings.ToLower(repo)
	if path == "" {
		delete(st.Healthchecks, key)
	} else {
		if st.Healthchecks == nil {
			st.Healthchecks = make(map[string]string)
		}
		st.Healthchecks[key] = path
	}
	return repo, path, SaveState(StateFile, st)
}

func ValidateDomain(raw string) (string, error) {
	d := strings.ToLower(strings.TrimSpace(raw))
	if d == "" {
		return "", nil
	}
	if len(d) > 253 || !DomainPattern.MatchString(d) {
		return "", errors.New("dominio inválido; usa un hostname como app.tudominio.com (sin https://)")
	}
	return d, nil
}

func SetProjectDomain(rawRepo, rawDomain string) (string, string, error) {
	repo, err := ParseGitHubRepo(rawRepo)
	if err != nil {
		return "", "", err
	}
	domain, err := ValidateDomain(rawDomain)
	if err != nil {
		return "", "", err
	}
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", "", err
	}
	if !ContainsRepo(st.Repos, repo) {
		return "", "", fmt.Errorf("el proyecto %s no está registrado", repo)
	}
	key := strings.ToLower(repo)
	if domain != "" {
		for otherRepo, otherDomain := range st.Domains {
			if otherRepo != key && strings.EqualFold(otherDomain, domain) {
				return "", "", fmt.Errorf("el dominio %s ya está asignado a %s", domain, otherRepo)
			}
		}
	}
	if domain == "" {
		delete(st.Domains, key)
	} else {
		if st.Domains == nil {
			st.Domains = make(map[string]string)
		}
		st.Domains[key] = domain
	}
	return repo, domain, SaveState(StateFile, st)
}

// SetNginxRoute validates and stores a manual domain -> 127.0.0.1:<port> route for Nginx.
func SetNginxRoute(rawDomain, rawPort string) (string, string, error) {
	domain, err := ValidateDomain(rawDomain)
	if err != nil || domain == "" {
		if err != nil {
			return "", "", err
		}
		return "", "", errors.New("dominio inválido; usa un hostname como app.tudominio.com (sin https://)")
	}
	port, err := strconv.ParseUint(strings.TrimSpace(rawPort), 10, 16)
	if err != nil || port == 0 {
		return "", "", errors.New("puerto inválido; usa un número entre 1 y 65535")
	}
	target := fmt.Sprintf("127.0.0.1:%d", port)

	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", "", err
	}
	if st.NginxRoutes == nil {
		st.NginxRoutes = make(map[string]string)
	}
	st.NginxRoutes[domain] = target
	return domain, target, SaveState(StateFile, st)
}

// RemoveNginxRoute deletes a manual Nginx route by domain.
func RemoveNginxRoute(rawDomain string) (string, error) {
	domain, err := ValidateDomain(rawDomain)
	if err != nil || domain == "" {
		if err != nil {
			return "", err
		}
		return "", errors.New("dominio inválido; usa un hostname como app.tudominio.com (sin https://)")
	}

	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", err
	}
	if _, ok := st.NginxRoutes[domain]; !ok {
		return "", fmt.Errorf("la ruta Nginx %q no existe", domain)
	}
	delete(st.NginxRoutes, domain)
	return domain, SaveState(StateFile, st)
}

// SetGitToken stores (or clears when empty) an optional Git read token in .ctiral.json for private repos without a GitHub App.
func SetGitToken(rawToken string) error {
	tok := strings.TrimSpace(rawToken)
	if strings.ContainsAny(tok, "\r\n") {
		return errors.New("token inválido")
	}
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return err
	}
	st.GitToken = tok
	return SaveState(StateFile, st)
}

// ClientConfig stores local CLI credentials for triggering deploys on a remote Ctiral VPS.
type ClientConfig struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func ClientConfigPath() (string, error) {
	if v := strings.TrimSpace(os.Getenv("CTIRAL_CLIENT_CONFIG")); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".ctiral-client.json"), nil
}

func LoadClientConfig() (ClientConfig, error) {
	path, err := ClientConfigPath()
	if err != nil {
		return ClientConfig{}, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return ClientConfig{}, errors.New("no hay sesión remota configurada; ejecuta `ctiral remote login URL TOKEN`")
	}
	if err != nil {
		return ClientConfig{}, err
	}
	var cfg ClientConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return ClientConfig{}, err
	}
	if cfg.URL == "" || cfg.Token == "" {
		return ClientConfig{}, errors.New("configuración remota incompleta; ejecuta `ctiral remote login URL TOKEN`")
	}
	return cfg, nil
}

func SaveClientConfig(cfg ClientConfig) (string, error) {
	path, err := ClientConfigPath()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".ctiral-client-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return "", err
	}
	enc := json.NewEncoder(file)
	enc.SetIndent("", "  ")
	err = enc.Encode(cfg)
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	return path, os.Rename(file.Name(), path)
}

// ParseGitRemoteRepo extracts OWNER/REPO from HTTPS or SSH Git remote URLs (e.g. git@github.com:owner/repo.git).
func ParseGitRemoteRepo(remoteURL string) (string, error) {
	raw := strings.TrimSpace(remoteURL)
	if strings.HasPrefix(raw, "git@") {
		if _, pathPart, ok := strings.Cut(raw, ":"); ok {
			raw = strings.TrimSuffix(strings.Trim(pathPart, "/"), ".git")
			if RepoPattern.MatchString(raw) {
				return raw, nil
			}
		}
		return "", errors.New("remoto git inválido; se esperaba OWNER/REPO")
	}
	return ParseGitHubRepo(raw)
}

const (
	PairingPrefix = "ctiral_"
	PairingTTL    = 10 * time.Minute
)

func IsPairingToken(raw string) bool {
	return strings.HasPrefix(strings.TrimSpace(raw), PairingPrefix)
}

func DecodePairingToken(raw string) (vpsURL, code string, err error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, PairingPrefix) {
		return "", "", errors.New("código de emparejamiento inválido")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(trimmed, PairingPrefix))
	if err != nil {
		return "", "", errors.New("código de emparejamiento corrupto")
	}
	vpsURL, code, ok := strings.Cut(string(decoded), "\n")
	if !ok || vpsURL == "" || len(code) < 16 {
		return "", "", errors.New("código de emparejamiento incompleto")
	}
	u, err := url.Parse(vpsURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", errors.New("URL del VPS inválida dentro del código")
	}
	return strings.TrimRight(vpsURL, "/"), code, nil
}

// CreatePairingCode generates a single-use, 10-minute pairing token embedding the VPS URL.
func CreatePairingCode(rawURL, rawPort, rawDomain string) (token string, vpsURL string, err error) {
	portMapping := strings.TrimSpace(rawPort)
	if portMapping == "-" {
		portMapping = ""
	}
	if portMapping != "" {
		if _, _, err := ParsePortMapping(portMapping); err != nil {
			return "", "", err
		}
	}
	domain, err := ValidateDomain(rawDomain)
	if err != nil {
		return "", "", err
	}

	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return "", "", err
	}

	vpsURL = strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if vpsURL == "" {
		vpsURL = strings.TrimRight(strings.TrimSpace(st.PublicURL), "/")
	}
	if vpsURL == "" {
		return "", "", errors.New("falta la URL del VPS (ej. https://tu-vps.com)")
	}
	u, err := url.Parse(vpsURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", "", errors.New("URL del VPS inválida; usa https://tu-vps.com o http://127.0.0.1:8090")
	}
	if st.PublicURL == "" {
		st.PublicURL = vpsURL
	}

	now := time.Now().UTC()
	active := make([]PairingCode, 0, len(st.PairingCodes)+1)
	for _, pc := range st.PairingCodes {
		if pc.ExpiresAt.After(now) {
			active = append(active, pc)
		}
	}

	code, err := RandomHex(16)
	if err != nil {
		return "", "", err
	}
	active = append(active, PairingCode{
		Code:      code,
		Port:      portMapping,
		Domain:    domain,
		ExpiresAt: now.Add(PairingTTL),
	})
	st.PairingCodes = active
	if err := SaveState(StateFile, st); err != nil {
		return "", "", err
	}

	encoded := base64.RawURLEncoding.EncodeToString([]byte(vpsURL + "\n" + code))
	return PairingPrefix + encoded, vpsURL, nil
}

// ConsumePairingCode validates and atomically removes a single-use pairing code.
func ConsumePairingCode(code string) (PairingCode, error) {
	StateMu.Lock()
	defer StateMu.Unlock()
	st, err := LoadState(StateFile)
	if err != nil {
		return PairingCode{}, err
	}
	now := time.Now().UTC()
	var matched *PairingCode
	kept := make([]PairingCode, 0, len(st.PairingCodes))
	for _, pc := range st.PairingCodes {
		if !pc.ExpiresAt.After(now) {
			continue
		}
		if matched == nil && len(pc.Code) == len(code) && subtle.ConstantTimeCompare([]byte(pc.Code), []byte(code)) == 1 {
			c := pc
			matched = &c
			continue
		}
		kept = append(kept, pc)
	}
	if len(kept) != len(st.PairingCodes) {
		st.PairingCodes = kept
		if err := SaveState(StateFile, st); err != nil {
			return PairingCode{}, err
		}
	}
	if matched == nil {
		return PairingCode{}, errors.New("código inválido o caducado")
	}
	return *matched, nil
}
