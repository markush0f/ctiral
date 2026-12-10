package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"ctiral/internal/config"
	"ctiral/internal/convert"
	"ctiral/internal/runtime/docker"
)

const convertUsage = "uso: ctiral convert [--apply] <RUTA_COMPOSE | docker run ...>"

// RunConvert converts a docker-compose file or `docker run` command to Podman/Ctiral commands,
// and optionally deploys the converted services directly when --apply is set.
func RunConvert(w io.Writer, args []string, podman docker.Runner) error {
	apply := false
	if len(args) > 0 && args[0] == "--apply" {
		apply = true
		args = args[1:]
	}
	if len(args) == 0 {
		return errors.New(convertUsage)
	}

	services, err := parseConvertInput(args)
	if err != nil {
		return err
	}

	for idx, svc := range services {
		if idx > 0 {
			if _, err := fmt.Fprintln(w); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "=== %s ===\n", svc.Name); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "Podman: %s\n", convert.FormatPodmanCommand(svc)); err != nil {
			return err
		}
		if ctiralCmd := convert.FormatCtiralCommand(svc); ctiralCmd != "" {
			if _, err := fmt.Fprintf(w, "Ctiral: %s\n", ctiralCmd); err != nil {
				return err
			}
		}
		for _, warn := range svc.Warnings {
			if _, err := fmt.Fprintf(w, "Aviso:  %s\n", warn); err != nil {
				return err
			}
		}

		if apply {
			if err := applyConvertedService(w, svc, podman); err != nil {
				return err
			}
		}
	}
	return nil
}

func parseConvertInput(args []string) ([]convert.Service, error) {
	if args[0] == "docker" {
		svc, err := convert.ParseDockerRun(args)
		if err != nil {
			return nil, err
		}
		return []convert.Service{svc}, nil
	}

	if len(args) == 1 {
		trimmed := strings.TrimSpace(args[0])
		if strings.HasPrefix(trimmed, "docker ") {
			parts, err := convert.SplitShellArgs(trimmed)
			if err != nil {
				return nil, err
			}
			svc, err := convert.ParseDockerRun(parts)
			if err != nil {
				return nil, err
			}
			return []convert.Service{svc}, nil
		}
		data, err := os.ReadFile(trimmed)
		if err != nil {
			return nil, fmt.Errorf("no se pudo leer %s: %w", trimmed, err)
		}
		return convert.ParseCompose(data)
	}

	return nil, errors.New(convertUsage)
}

func applyConvertedService(w io.Writer, svc convert.Service, podman docker.Runner) error {
	if svc.Image == "" {
		return fmt.Errorf("no se puede desplegar %q con --apply: no tiene imagen (requiere build)", svc.Name)
	}
	if !config.NamePattern.MatchString(svc.Name) || !config.ImagePattern.MatchString(svc.Image) {
		return fmt.Errorf("nombre (%q) o imagen (%q) inválidos para desplegar", svc.Name, svc.Image)
	}
	var host, port uint64
	if len(svc.Ports) > 0 {
		host = svc.Ports[0].Host
		port = svc.Ports[0].Container
		if len(svc.Ports) > 1 {
			fmt.Fprintf(w, "Aviso:  --apply solo publica el primer puerto (%d:%d); usa el comando podman run para múltiples puertos\n", host, port)
		}
	}
	if len(svc.Command) > 0 {
		fmt.Fprintf(w, "Aviso:  --apply omite el comando personalizado (%s); usa el comando podman run si lo necesitas\n", strings.Join(svc.Command, " "))
	}

	out, err := podman.Deploy(svc.Name, svc.Image, docker.DeployOptions{
		Host:    host,
		Port:    port,
		Env:     svc.Env,
		Volumes: svc.Volumes,
	})
	if err != nil {
		return fmt.Errorf("error desplegando %s: %w", svc.Name, err)
	}
	_, err = fmt.Fprintf(w, "Desplegado %s: %s\n", svc.Name, strings.TrimSpace(string(out)))
	return err
}
