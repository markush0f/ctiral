package docker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const defaultRegistriesConf = "unqualified-search-registries = [\"docker.io\"]\nshort-name-mode = \"permissive\"\n"

// writeFallbackRegistriesConf creates a temp registries.conf for image-pulling commands when
// neither CONTAINERS_REGISTRIES_CONF nor a user registries.conf is present, avoiding non-TTY short-name errors.
func writeFallbackRegistriesConf(subcmd, envVal, userConfPath string) (string, error) {
	if subcmd != "build" && subcmd != "run" && subcmd != "pull" {
		return "", nil
	}
	if envVal != "" {
		return "", nil
	}
	if userConfPath != "" {
		if _, err := os.Stat(userConfPath); err == nil {
			return "", nil
		}
	}
	f, err := os.CreateTemp("", "ctiral-registries-*.conf")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if _, err := f.WriteString(defaultRegistriesConf); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

// Keep the existing label so the CLI can manage containers created by the web panel.
const ManagedKey = "io.ctiral.managed"
const ManagedLabel = ManagedKey + "=true"

var idPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type Runner func(...string) ([]byte, error)

// RunPodman invokes the Podman CLI without a shell.
func RunPodman(args ...string) ([]byte, error) {
	isBuild := len(args) > 0 && args[0] == "build"
	isStep := len(args) > 1 && args[0] == "run" && args[1] == "--rm"
	timeout := 3 * time.Minute
	if isBuild {
		timeout = 15 * time.Minute
	} else if isStep {
		timeout = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "podman", args...)
	var subcmd string
	if len(args) > 0 {
		subcmd = args[0]
	}
	var userConf string
	if cfgDir, err := os.UserConfigDir(); err == nil {
		userConf = filepath.Join(cfgDir, "containers", "registries.conf")
	}
	if regConf, err := writeFallbackRegistriesConf(subcmd, os.Getenv("CONTAINERS_REGISTRIES_CONF"), userConf); err == nil && regConf != "" {
		defer os.Remove(regConf)
		cmd.Env = append(os.Environ(), "CONTAINERS_REGISTRIES_CONF="+regConf)
	}
	var out []byte
	var err error
	if isBuild || isStep {
		out, err = cmd.CombinedOutput()
	} else {
		cmd.Stderr = os.Stderr
		out, err = cmd.Output()
	}
	if err != nil {
		if ctx.Err() != nil {
			return out, fmt.Errorf("Podman %s superó el tiempo de espera; comprueba el estado antes de reintentar", args[0])
		}
		return out, fmt.Errorf("Podman %s: %w", args[0], err)
	}
	return out, nil
}

type DeployOptions struct {
	Host, Port uint64
	Env        map[string]string
	Volumes    []string
}

func writeTempEnvFile(env map[string]string) (string, error) {
	f, err := os.CreateTemp("", "ctiral-env-*")
	if err != nil {
		return "", err
	}
	path := f.Name()
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, err := fmt.Fprintf(f, "%s=%s\n", k, env[k]); err != nil {
			f.Close()
			os.Remove(path)
			return "", err
		}
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

func (podman Runner) Deploy(name, image string, opts DeployOptions) ([]byte, error) {
	cmd := []string{"run", "--detach", "--restart=unless-stopped", "--name", name, "--label", ManagedLabel}
	if opts.Host != 0 {
		// Bind the published port only to the host's loopback interface.
		cmd = append(cmd, "--publish", fmt.Sprintf("127.0.0.1:%d:%d", opts.Host, opts.Port))
	}
	for _, vol := range opts.Volumes {
		cmd = append(cmd, "--volume", vol)
	}
	if len(opts.Env) > 0 {
		envFile, err := writeTempEnvFile(opts.Env)
		if err != nil {
			return nil, err
		}
		defer os.Remove(envFile)
		cmd = append(cmd, "--env-file", envFile)
	}
	return podman(append(cmd, "--", image)...)
}

func (podman Runner) List() ([]byte, error) {
	return podman("ps", "--all", "--filter", "label="+ManagedLabel, "--format", `table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}`)
}

type ContainerInfo struct {
	Name   string `json:"name"`
	Image  string `json:"image"`
	Status string `json:"status"`
	Ports  string `json:"ports"`
}

func (podman Runner) ListContainers() ([]ContainerInfo, error) {
	out, err := podman("ps", "--all", "--filter", "label="+ManagedLabel, "--format", "{{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}")
	if err != nil {
		return nil, err
	}
	containers := []ContainerInfo{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		for len(parts) < 4 {
			parts = append(parts, "")
		}
		containers = append(containers, ContainerInfo{
			Name:   parts[0],
			Image:  parts[1],
			Status: parts[2],
			Ports:  parts[3],
		})
	}
	return containers, nil
}

// InspectManaged verifies the container is managed by Ctiral and returns its full 64-char ID.
func (podman Runner) InspectManaged(name string) (string, error) {
	out, err := podman("container", "inspect", "--format", `{{.Id}} {{.Name}} {{index .Config.Labels "`+ManagedKey+`"}}`, "--", name)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(out))
	// Podman returns container names without a leading slash; trim "/" for compatibility.
	if len(fields) != 3 || !idPattern.MatchString(fields[0]) || strings.TrimPrefix(fields[1], "/") != name || fields[2] != "true" {
		return "", fmt.Errorf("%q no es un contenedor gestionado por Ctiral", name)
	}
	return fields[0], nil
}

// RunManaged ensures the container is managed by Ctiral before running a Podman action on its ID.
func (podman Runner) RunManaged(name string, args ...string) ([]byte, error) {
	id, err := podman.InspectManaged(name)
	if err != nil {
		return nil, err
	}
	// Use the checked ID so a replacement with the same name is not affected.
	return podman(append(args, id)...)
}

func (podman Runner) Build(tag, dir string) error {
	_, err := podman.BuildOutput(tag, dir)
	return err
}

func (podman Runner) BuildOutput(tag, dir string) ([]byte, error) {
	return podman("build", "--tag", tag, "--", dir)
}

// RunStep executes a pipeline step inside an ephemeral container with the checked-out repo mounted at /workspace.
func (podman Runner) RunStep(image, command, workdir string, env map[string]string) ([]byte, error) {
	cmd := []string{"run", "--rm", "--workdir", "/workspace", "--volume", workdir + ":/workspace"}
	if len(env) > 0 {
		envFile, err := writeTempEnvFile(env)
		if err != nil {
			return nil, err
		}
		defer os.Remove(envFile)
		cmd = append(cmd, "--env-file", envFile)
	}
	cmd = append(cmd, "--", image, "sh", "-c", command)
	return podman(cmd...)
}

// CurrentImage returns the image currently used by a managed container, or "" if it does not exist.
func (podman Runner) CurrentImage(name string) (string, error) {
	out, err := podman("ps", "--all", "--no-trunc", "--filter", "name=^"+name+"$", "--format", "{{.ID}}")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(out)) == "" {
		return "", nil
	}
	id, err := podman.InspectManaged(name)
	if err != nil {
		return "", err
	}
	imgOut, err := podman("container", "inspect", "--format", "{{.ImageName}}", "--", id)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(imgOut)), nil
}

// Redeploy replaces an existing Ctiral-managed container (if any) and starts the new image.
// If starting the new container fails, the previous container is renamed back and restarted.
func (podman Runner) Redeploy(name, image string, opts DeployOptions) ([]byte, error) {
	out, err := podman("ps", "--all", "--no-trunc", "--filter", "name=^"+name+"$", "--format", "{{.ID}}")
	if err != nil {
		return nil, err
	}
	var prevID string
	if strings.TrimSpace(string(out)) != "" {
		id, err := podman.InspectManaged(name)
		if err != nil {
			return nil, err
		}
		if _, err := podman("stop", id); err != nil {
			return nil, err
		}
		if _, err := podman("rename", id, name+"-prev-"+id[:12]); err != nil {
			_, _ = podman("start", id)
			return nil, err
		}
		prevID = id
	}
	deployOut, err := podman.Deploy(name, image, opts)
	if err != nil {
		if prevID != "" {
			_, _ = podman("rm", "--force", name)
			if _, rnErr := podman("rename", prevID, name); rnErr == nil {
				if _, stErr := podman("start", prevID); stErr == nil {
					return deployOut, fmt.Errorf("%w (contenedor anterior restaurado)", err)
				}
			}
		}
		return deployOut, err
	}
	if prevID != "" {
		_, _ = podman("rm", "--force", prevID)
	}
	return deployOut, nil
}

// PruneOldImages removes older ctiral-<name>:* images after a successful redeploy, keeping keepImage.
func (podman Runner) PruneOldImages(name, keepImage string) {
	out, err := podman("images", "--filter", "reference=ctiral-"+name, "--format", "{{.Repository}}:{{.Tag}}")
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		ref := strings.TrimSpace(line)
		if ref == "" || strings.Contains(ref, "<none>") || strings.TrimPrefix(ref, "localhost/") == keepImage {
			continue
		}
		_, _ = podman("rmi", ref)
	}
}
