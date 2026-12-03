package config

import (
	"crypto/rand"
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

	StateMu sync.Mutex
)

type AppState struct {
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

type ProjectInfo struct {
	Repo      string   `json:"repo"`
	Container string   `json:"container"`
	Branch    string   `json:"branch"`
	Port      string   `json:"port,omitempty"`
	EnvKeys   []string `json:"env_keys,omitempty"`
	Volumes   []string `json:"volumes,omitempty"`
}

func RandomHex(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func LoadState(path string) (AppState, error) {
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
			Repo:      repo,
			Container: ContainerNameForRepo(repo),
			Branch:    BranchForRepo(st.Branches, repo),
			Port:      st.Ports[key],
			EnvKeys:   envKeys,
			Volumes:   append([]string(nil), st.Volumes[key]...),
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
	if st.AppID == 0 || st.WebhookSecret == "" {
		return "", "", false, errors.New("configura primero tu GitHub App con `ctiral login URL_PUBLICA`")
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
