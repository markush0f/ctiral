package main

import (
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const help = `Uso: ctiral <comando>

  deploy NOMBRE IMAGEN [PUERTO_LOCAL:PUERTO_CONTENEDOR]
  list
  start NOMBRE
  stop NOMBRE
  login
  add URL_GITHUB [URL_PUBLICA]
  serve
  --help
`

// Restrict container names and image refs to prevent Docker flag injection.
var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)
var imagePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:@-]{0,254}$`)

// runCLI validates subcommand arguments and dispatches execution.
func runCLI(w io.Writer, args []string, docker dockerRunner) error {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h")) {
		_, err := io.WriteString(w, help)
		return err
	}

	var out []byte
	var err error
	switch args[0] {
	case "deploy":
		if len(args) < 3 || len(args) > 4 {
			return errors.New("uso: ctiral deploy NOMBRE IMAGEN [PUERTO_LOCAL:PUERTO_CONTENEDOR]")
		}
		name, image := args[1], args[2]
		if !namePattern.MatchString(name) || !imagePattern.MatchString(image) {
			return errors.New("nombre o referencia de imagen inválidos")
		}
		var host, port uint64
		if len(args) == 4 {
			hostText, portText, _ := strings.Cut(args[3], ":")
			var hostErr, portErr error
			host, hostErr = strconv.ParseUint(hostText, 10, 16)
			port, portErr = strconv.ParseUint(portText, 10, 16)
			if hostErr != nil || portErr != nil || host == 0 || port == 0 {
				return errors.New("usa PUERTO_LOCAL:PUERTO_CONTENEDOR con ambos puertos entre 1 y 65535")
			}
		}
		out, err = docker.deploy(name, image, host, port)
	case "list":
		if len(args) != 1 {
			return errors.New("uso: ctiral list")
		}
		out, err = docker.list()
	case "start", "stop":
		if len(args) != 2 || !namePattern.MatchString(args[1]) {
			return fmt.Errorf("uso: ctiral %s NOMBRE", args[0])
		}
		out, err = docker.setState(args[0], args[1])
	case "login":
		if len(args) != 1 {
			return errors.New("uso: ctiral login")
		}
		return runLogin(w, defaultGitHubClient(), time.Sleep)
	case "add":
		return runAdd(w, args[1:], defaultGitHubClient())
	case "serve":
		if len(args) != 1 {
			return errors.New("uso: ctiral serve")
		}
		return runServer()
	default:
		return fmt.Errorf("comando desconocido: %q; ejecuta ctiral --help", args[0])
	}

	if err != nil {
		return err
	}
	_, err = w.Write(out)
	return err
}
