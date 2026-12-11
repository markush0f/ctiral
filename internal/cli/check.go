package cli

import (
	"errors"
	"fmt"
	"io"
	"time"

	"ctiral/internal/engine"
	"ctiral/internal/runtime/docker"
)

// CheckTimeout bounds each HTTP/TCP probe in ctiral check.
var CheckTimeout = 3 * time.Second

// RunCheck probes managed containers and registered projects via HTTP (with TCP fallback).
func RunCheck(w io.Writer, args []string, podman docker.Runner) error {
	if len(args) > 1 {
		return errors.New("uso: ctiral check [NOMBRE]")
	}

	prevTimeout := engine.CheckTimeout
	engine.CheckTimeout = CheckTimeout
	defer func() { engine.CheckTimeout = prevTimeout }()

	filter := ""
	if len(args) == 1 {
		filter = args[0]
	}
	results, err := engine.CheckApps(filter, podman)
	if err != nil {
		return err
	}
	if len(results) == 0 {
		_, err := fmt.Fprintln(w, "No hay aplicaciones gestionadas.")
		return err
	}

	if _, err := fmt.Fprintln(w, "APP\tESTADO\tDESTINO\tDETALLE"); err != nil {
		return err
	}

	failed := 0
	for _, res := range results {
		if !res.OK {
			failed++
		}
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", res.App, res.State, res.Target, res.Detail); err != nil {
			return err
		}
	}

	if failed > 0 {
		return fmt.Errorf("%d aplicación(es) no responden", failed)
	}
	return nil
}
