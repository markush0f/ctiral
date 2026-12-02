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

type dockerRunner func(...string) ([]byte, error)

// runDocker invokes the Docker CLI without a shell and leaves pull progress on stderr.
func runDocker(args ...string) ([]byte, error) {
	timeout := 3 * time.Minute
	if args[0] == "build" {
		timeout = 15 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", args...)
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
			return nil, fmt.Errorf("Docker %s superó el tiempo de espera; comprueba el estado antes de reintentar", args[0])
		}
		return nil, fmt.Errorf("Docker %s: %w", args[0], err)
	}
	return out, nil
}

func (docker dockerRunner) deploy(name, image string, host, port uint64) ([]byte, error) {
	cmd := []string{"run", "--detach", "--name", name, "--label", managedLabel}
	if host != 0 {
		// Bind the published port only to the Docker host's loopback interface.
		cmd = append(cmd, "--publish", fmt.Sprintf("127.0.0.1:%d:%d", host, port))
	}
	return docker(append(cmd, "--", image)...)
}

func (docker dockerRunner) list() ([]byte, error) {
	return docker("ps", "--all", "--filter", "label="+managedLabel, "--format", `table {{.Names}}\t{{.Image}}\t{{.Status}}\t{{.Ports}}`)
}

// setState ensures the container is managed by Ctiral before starting or stopping it.
func (docker dockerRunner) setState(action, name string) ([]byte, error) {
	out, err := docker("container", "inspect", "--format", `{{.Id}} {{.Name}} {{index .Config.Labels "`+managedKey+`"}}`, "--", name)
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(out))
	if len(fields) != 3 || !idPattern.MatchString(fields[0]) || fields[1] != "/"+name || fields[2] != "true" {
		return nil, fmt.Errorf("%q no es un contenedor gestionado por Ctiral", name)
	}
	// Use the checked ID so a replacement with the same name is not affected.
	return docker(action, fields[0])
}
