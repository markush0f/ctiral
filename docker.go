package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Keep the existing label so the CLI can manage containers created by the web panel.
const managedKey = "io.ctiral.managed"
const managedLabel = managedKey + "=true"

var idPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

type podmanRunner func(...string) ([]byte, error)

// runPodman invokes the Podman CLI without a shell and leaves pull progress on stderr.
func runPodman(args ...string) ([]byte, error) {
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

func (podman podmanRunner) deploy(name, image string, host, port uint64) ([]byte, error) {
	cmd := []string{"run", "--detach", "--name", name, "--label", managedLabel}
	if host != 0 {
		// Bind the published port only to the host's loopback interface.
		cmd = append(cmd, "--publish", fmt.Sprintf("127.0.0.1:%d:%d", host, port))
	}
	return podman(append(cmd, "--", image)...)
}

func (podman podmanRunner) list() ([]byte, error) {
	return podman("ps", "--all", "--filter", "label="+managedLabel, "--format", `table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}`)
}

// inspectManaged verifies the container is managed by Ctiral and returns its full 64-char ID.
func (podman podmanRunner) inspectManaged(name string) (string, error) {
	out, err := podman("container", "inspect", "--format", `{{.Id}} {{.Name}} {{index .Config.Labels "`+managedKey+`"}}`, "--", name)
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

// runManaged ensures the container is managed by Ctiral before running a Podman action on its ID.
func (podman podmanRunner) runManaged(name string, args ...string) ([]byte, error) {
	id, err := podman.inspectManaged(name)
	if err != nil {
		return nil, err
	}
	// Use the checked ID so a replacement with the same name is not affected.
	return podman(append(args, id)...)
}

func (podman podmanRunner) build(tag, dir string) error {
	_, err := podman("build", "--tag", tag, "--", dir)
	return err
}

// redeploy replaces an existing Ctiral-managed container (if any) and starts the new image.
func (podman podmanRunner) redeploy(name, image string, host, port uint64) ([]byte, error) {
	out, err := podman("ps", "--all", "--no-trunc", "--filter", "name=^"+name+"$", "--format", "{{.ID}}")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(out)) != "" {
		id, err := podman.inspectManaged(name)
		if err != nil {
			return nil, err
		}
		if _, err := podman("rm", "--force", id); err != nil {
			return nil, err
		}
	}
	return podman.deploy(name, image, host, port)
}
