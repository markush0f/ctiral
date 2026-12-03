package docker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Keep the existing label so the CLI can manage containers created by the web panel.
const ManagedKey = "io.ctiral.managed"
const ManagedLabel = ManagedKey + "=true"

var idPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type Runner func(...string) ([]byte, error)

// RunPodman invokes the Podman CLI without a shell and leaves pull progress on stderr.
func RunPodman(args ...string) ([]byte, error) {
	timeout := 3 * time.Minute
	if args[0] == "build" {
		timeout = 15 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "podman", args...)
	cmd.Stderr = os.Stderr
	var out []byte
	var err error
	if args[0] == "build" {
		cmd.Stdout = os.Stderr
		err = cmd.Run()
	} else {
		out, err = cmd.Output()
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("Podman %s superó el tiempo de espera; comprueba el estado antes de reintentar", args[0])
		}
		return nil, fmt.Errorf("Podman %s: %w", args[0], err)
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
	_, err := podman("build", "--tag", tag, "--", dir)
	return err
}

// Redeploy replaces an existing Ctiral-managed container (if any) and starts the new image.
func (podman Runner) Redeploy(name, image string, opts DeployOptions) ([]byte, error) {
	out, err := podman("ps", "--all", "--no-trunc", "--filter", "name=^"+name+"$", "--format", "{{.ID}}")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(out)) != "" {
		id, err := podman.InspectManaged(name)
		if err != nil {
			return nil, err
		}
		if _, err := podman("rm", "--force", id); err != nil {
			return nil, err
		}
	}
	return podman.Deploy(name, image, opts)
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
