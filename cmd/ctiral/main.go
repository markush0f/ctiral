// Ctiral is a command-line tool and HTTP server for deploying containers with Podman.
package main

import (
	"fmt"
	"os"

	"ctiral/internal/cli"
	"ctiral/internal/runtime/docker"
)

func main() {
	if err := cli.Run(os.Stdout, os.Args[1:], docker.RunPodman); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
