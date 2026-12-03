package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const help = `Uso: ctiral <comando>

  deploy NOMBRE IMAGEN [PUERTO_LOCAL:PUERTO_CONTENEDOR]
  list
  start NOMBRE
  stop NOMBRE
  logs NOMBRE
  rm NOMBRE
  login URL_PUBLICA [NOMBRE_APP]
  repos
  add [URL_GITHUB] [PUERTO_LOCAL:PUERTO_CONTENEDOR]
  env <set|unset|list> URL_GITHUB [CLAVE=VALOR|CLAVE]
  volume <add|remove|list> URL_GITHUB [ORIGEN:DESTINO]
  branch URL_GITHUB RAMA
  redeploy URL_GITHUB
  history [URL_GITHUB]
  projects
  remove URL_GITHUB
  set-password [USUARIO]
  token
  serve
  --help
`

// Restrict container names and image refs to prevent Podman flag injection.
var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)
var imagePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_./:@-]{0,254}$`)

// runCLI validates subcommand arguments and dispatches execution.
func runCLI(w io.Writer, args []string, podman podmanRunner) error {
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
			host, port, err = parsePortMapping(args[3])
			if err != nil {
				return err
			}
		}
		out, err = podman.deploy(name, image, deployOptions{host: host, port: port})
	case "list":
		if len(args) != 1 {
			return errors.New("uso: ctiral list")
		}
		out, err = podman.list()
	case "start", "stop":
		if len(args) != 2 || !namePattern.MatchString(args[1]) {
			return fmt.Errorf("uso: ctiral %s NOMBRE", args[0])
		}
		out, err = podman.runManaged(args[1], args[0])
	case "logs":
		if len(args) != 2 || !namePattern.MatchString(args[1]) {
			return errors.New("uso: ctiral logs NOMBRE")
		}
		// shortcut: fixed --tail 200 to bound memory in cmd.Output(), add a --tail/-f flag if needed.
		out, err = podman.runManaged(args[1], "logs", "--tail", "200")
	case "rm":
		if len(args) != 2 || !namePattern.MatchString(args[1]) {
			return errors.New("uso: ctiral rm NOMBRE")
		}
		out, err = podman.runManaged(args[1], "rm", "--force")
	case "login":
		return runLogin(w, args[1:], defaultGitHubClient())
	case "repos":
		if len(args) != 1 {
			return errors.New("uso: ctiral repos")
		}
		return runRepos(w, defaultGitHubClient())
	case "add":
		if len(args) == 1 {
			return runAddInteractive(w, os.Stdin, defaultGitHubClient())
		}
		return runAdd(w, args[1:])
	case "env":
		return runEnv(w, args[1:])
	case "volume":
		return runVolume(w, args[1:])
	case "branch":
		return runBranch(w, args[1:])
	case "redeploy":
		return runRedeploy(w, args[1:], defaultGitHubClient(), checkoutGitHubCommit, podman)
	case "history":
		return runHistory(w, args[1:])
	case "projects":
		if len(args) != 1 {
			return errors.New("uso: ctiral projects")
		}
		return runProjects(w)
	case "remove":
		return runRemove(w, args[1:])
	case "set-password":
		return runSetPassword(w, os.Stdin, args[1:])
	case "token":
		if len(args) != 1 {
			return errors.New("uso: ctiral token")
		}
		tok, err := ensureAPIToken()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, tok)
		return err
	case "serve":
		if len(args) != 1 {
			return errors.New("uso: ctiral serve")
		}
		return runServer(podman)
	default:
		return fmt.Errorf("comando desconocido: %q; ejecuta ctiral --help", args[0])
	}

	if err != nil {
		return err
	}
	_, err = w.Write(out)
	return err
}

func parsePortMapping(raw string) (uint64, uint64, error) {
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
