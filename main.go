// Ctiral is a command-line tool for deploying container images with Podman and managing their containers.
package main

import (
	"fmt"
	"os"
)

func main() {
	if err := runCLI(os.Stdout, os.Args[1:], runPodman); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
