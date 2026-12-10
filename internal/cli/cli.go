package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"ctiral/internal/api"
	"ctiral/internal/auth"
	"ctiral/internal/config"
	"ctiral/internal/engine"
	"ctiral/internal/git"
	"ctiral/internal/github"
	"ctiral/internal/proxy"
	"ctiral/internal/runtime/docker"
	"ctiral/internal/storage"
)

const Help = `Uso: ctiral <comando>

  deploy NOMBRE IMAGEN [PUERTO_LOCAL:PUERTO_CONTENEDOR]
  list
  start NOMBRE
  stop NOMBRE
  logs NOMBRE
  rm NOMBRE
  check [NOMBRE]
  nginx <add|rm|list|render|sync|test|reload>
  convert [--apply] <RUTA_COMPOSE | docker run ...>
  remote <login [URL] | status>
  push [ARGS_GIT_PUSH...]
  hook <install [OWNER/REPO] | notify OWNER/REPO RAMA COMMIT>
  git-token [--clear]
  login URL_PUBLICA [NOMBRE_APP]
  repos
  new [PUERTO_LOCAL:PUERTO_CONTENEDOR] [DOMINIO]
  add [URL_GITHUB | CODIGO] [PUERTO_LOCAL:PUERTO_CONTENEDOR]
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

// Run validates subcommand arguments and dispatches execution.
func Run(w io.Writer, args []string, podman docker.Runner) error {
	if len(args) == 0 || (len(args) == 1 && (args[0] == "--help" || args[0] == "-h")) {
		_, err := io.WriteString(w, Help)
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
		if !config.NamePattern.MatchString(name) || !config.ImagePattern.MatchString(image) {
			return errors.New("nombre o referencia de imagen inválidos")
		}
		var host, port uint64
		if len(args) == 4 {
			host, port, err = config.ParsePortMapping(args[3])
			if err != nil {
				return err
			}
		}
		out, err = podman.Deploy(name, image, docker.DeployOptions{Host: host, Port: port})
	case "list":
		if len(args) != 1 {
			return errors.New("uso: ctiral list")
		}
		out, err = podman.List()
	case "start", "stop":
		if len(args) != 2 || !config.NamePattern.MatchString(args[1]) {
			return fmt.Errorf("uso: ctiral %s NOMBRE", args[0])
		}
		out, err = podman.RunManaged(args[1], args[0])
	case "logs":
		if len(args) != 2 || !config.NamePattern.MatchString(args[1]) {
			return errors.New("uso: ctiral logs NOMBRE")
		}
		// shortcut: fixed --tail 200 to bound memory in cmd.Output(), add a --tail/-f flag if needed.
		out, err = podman.RunManaged(args[1], "logs", "--tail", "200")
	case "rm":
		if len(args) != 2 || !config.NamePattern.MatchString(args[1]) {
			return errors.New("uso: ctiral rm NOMBRE")
		}
		out, err = podman.RunManaged(args[1], "rm", "--force")
	case "check":
		return RunCheck(w, args[1:], podman)
	case "nginx":
		return RunNginx(w, args[1:], proxy.RunNginx)
	case "convert":
		return RunConvert(w, args[1:], podman)
	case "remote":
		return RunRemote(w, os.Stdin, args[1:])
	case "push":
		return RunPush(w, args[1:])
	case "hook":
		return RunHook(w, args[1:])
	case "git-token":
		return RunGitToken(w, os.Stdin, args[1:])
	case "login":
		return RunLogin(w, args[1:], github.DefaultClient())
	case "repos":
		if len(args) != 1 {
			return errors.New("uso: ctiral repos")
		}
		return RunRepos(w, github.DefaultClient())
	case "new":
		return RunNew(w, os.Stdin, args[1:])
	case "add":
		if len(args) == 1 {
			return RunAddInteractive(w, os.Stdin, github.DefaultClient())
		}
		return RunAdd(w, args[1:])
	case "env":
		return RunEnv(w, args[1:])
	case "volume":
		return RunVolume(w, args[1:])
	case "branch":
		return RunBranch(w, args[1:])
	case "redeploy":
		return RunRedeploy(w, args[1:], github.DefaultClient(), git.CheckoutGitHubCommit, podman)
	case "history":
		return RunHistory(w, args[1:])
	case "projects":
		if len(args) != 1 {
			return errors.New("uso: ctiral projects")
		}
		return RunProjects(w)
	case "remove":
		return RunRemove(w, args[1:])
	case "set-password":
		return auth.RunSetPassword(w, os.Stdin, args[1:])
	case "token":
		if len(args) != 1 {
			return errors.New("uso: ctiral token")
		}
		tok, err := config.EnsureAPIToken()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(w, tok)
		return err
	case "serve":
		if len(args) != 1 {
			return errors.New("uso: ctiral serve")
		}
		return api.RunServer(podman)
	default:
		return fmt.Errorf("comando desconocido: %q; ejecuta ctiral --help", args[0])
	}

	if err != nil {
		return err
	}
	_, err = w.Write(out)
	return err
}

// RunLogin creates a dedicated GitHub App for this server via the GitHub App Manifest flow.
func RunLogin(w io.Writer, args []string, gh github.Client) error {
	if len(args) < 1 || len(args) > 2 {
		return errors.New("uso: ctiral login URL_PUBLICA [NOMBRE_APP]")
	}
	publicURL, err := config.ValidatePublicURL(args[0])
	if err != nil {
		return err
	}
	appName := ""
	if len(args) == 2 {
		appName = strings.TrimSpace(args[1])
		if !config.AppNamePattern.MatchString(appName) {
			return errors.New("nombre de app inválido (1-34 caracteres alfanuméricos, espacios, - o _)")
		}
	} else {
		suffix, err := config.RandomHex(3)
		if err != nil {
			return err
		}
		appName = "ctiral-" + suffix
	}
	csrfState, err := config.RandomHex(16)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", config.WebhookListen)
	if err != nil {
		return err
	}
	defer listener.Close()

	done := make(chan error, 1)
	var finishOnce sync.Once
	finish := func(err error) { finishOnce.Do(func() { done <- err }) }

	mux := github.ManifestSetupMux(publicURL, appName, csrfState, gh, func(conv github.ManifestConversion) error {
		st, err := config.LoadState(config.StateFile)
		if err != nil {
			return err
		}
		st.AppID = conv.ID
		st.AppSlug = conv.Slug
		st.PrivateKeyPEM = conv.PEM
		st.WebhookSecret = conv.WebhookSecret
		st.PublicURL = publicURL
		if err := config.SaveState(config.StateFile, st); err != nil {
			return err
		}
		installURL := gh.WebBase + "/apps/" + url.PathEscape(conv.Slug) + "/installations/new"
		fmt.Fprintf(w, "GitHub App %q (ID %d) creada y guardada en %s\nInstálala en tus repos aquí: %s\n", conv.Slug, conv.ID, config.StateFile, installURL)
		finish(nil)
		return nil
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second}
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			finish(err)
		}
	}()

	fmt.Fprintf(w, "Abre %s/github/setup en tu navegador para crear tu GitHub App (escuchando en http://%s)...\n", publicURL, config.WebhookListen)
	err = <-done
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	return err
}

func RunRepos(w io.Writer, gh github.Client) error {
	repos, registered, err := github.ListGitHubRepos(gh)
	if err != nil {
		return err
	}
	if len(repos) == 0 {
		_, err = fmt.Fprintln(w, "No hay repositorios accesibles para la GitHub App.")
		return err
	}
	for _, repo := range repos {
		mark := ""
		if config.ContainsRepo(registered, repo) {
			mark = " [registrado]"
		}
		if _, err := fmt.Fprintf(w, "%s%s\n", repo, mark); err != nil {
			return err
		}
	}
	return nil
}

func RunAddInteractive(w io.Writer, r io.Reader, gh github.Client) error {
	repos, registered, err := github.ListGitHubRepos(gh)
	if err != nil {
		return err
	}
	if len(repos) == 0 {
		return errors.New("no hay repositorios accesibles para la GitHub App")
	}
	for i, repo := range repos {
		mark := ""
		if config.ContainsRepo(registered, repo) {
			mark = " [registrado]"
		}
		if _, err := fmt.Fprintf(w, "%d) %s%s\n", i+1, repo, mark); err != nil {
			return err
		}
	}
	reader := bufio.NewReader(r)
	fmt.Fprint(w, "Elige número de repositorio: ")
	choiceLine, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	idx, err := strconv.Atoi(strings.TrimSpace(choiceLine))
	if err != nil || idx < 1 || idx > len(repos) {
		return errors.New("selección inválida")
	}
	fmt.Fprint(w, "Puerto (PUERTO_LOCAL:PUERTO_CONTENEDOR, Enter para ninguno): ")
	portLine, err := reader.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	addArgs := []string{repos[idx-1]}
	if port := strings.TrimSpace(portLine); port != "" {
		addArgs = append(addArgs, port)
	}
	return RunAdd(w, addArgs)
}

func RunAdd(w io.Writer, args []string) error {
	if len(args) == 1 && config.IsPairingToken(args[0]) {
		return RunPairJoin(w, args[0])
	}
	if len(args) < 1 || len(args) > 2 {
		return errors.New("uso: ctiral add <URL_GITHUB | CODIGO> [PUERTO_LOCAL:PUERTO_CONTENEDOR]")
	}
	rawPort := ""
	if len(args) == 2 {
		rawPort = args[1]
	}
	repo, appSlug, alreadyAdded, err := config.AddProject(args[0], rawPort)
	if err != nil {
		return err
	}
	if alreadyAdded {
		_, err = fmt.Fprintf(w, "Proyecto %s actualizado\n", repo)
		return err
	}
	if appSlug != "" {
		_, err = fmt.Fprintf(w, "Proyecto %s registrado (asegúrate de tener instalada la GitHub App %q en ese repositorio)\n", repo, appSlug)
		return err
	}
	_, err = fmt.Fprintf(w, "Proyecto %s registrado\n", repo)
	return err
}

func RunProjects(w io.Writer) error {
	projects, err := config.ListProjects()
	if err != nil {
		return err
	}
	if len(projects) == 0 {
		_, err = fmt.Fprintln(w, "No hay proyectos registrados.")
		return err
	}
	if _, err = fmt.Fprintln(w, "REPO\tCONTENEDOR\tRAMA\tPUERTO"); err != nil {
		return err
	}
	for _, p := range projects {
		port := p.Port
		if port == "" {
			port = "-"
		}
		if _, err = fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", p.Repo, p.Container, p.Branch, port); err != nil {
			return err
		}
	}
	return nil
}

func RunRemove(w io.Writer, args []string) error {
	if len(args) != 1 {
		return errors.New("uso: ctiral remove URL_GITHUB")
	}
	repo, err := config.RemoveProject(args[0])
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Proyecto %s eliminado\n", repo)
	return err
}

func RunEnv(w io.Writer, args []string) error {
	if len(args) < 2 {
		return errors.New("uso: ctiral env <set|unset|list> URL_GITHUB [CLAVE=VALOR|CLAVE]")
	}
	switch args[0] {
	case "set":
		if len(args) != 3 {
			return errors.New("uso: ctiral env set URL_GITHUB CLAVE=VALOR")
		}
		k, v, ok := strings.Cut(args[2], "=")
		if !ok {
			return errors.New("variable inválida; usa CLAVE=VALOR (sin saltos de línea)")
		}
		repo, err := config.SetProjectEnv(args[1], k, v)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "Variable %s guardada en %s\n", k, repo)
		return err
	case "unset":
		if len(args) != 3 {
			return errors.New("uso: ctiral env unset URL_GITHUB CLAVE")
		}
		repo, err := config.UnsetProjectEnv(args[1], args[2])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "Variable %s eliminada de %s\n", args[2], repo)
		return err
	case "list":
		if len(args) != 2 {
			return errors.New("uso: ctiral env list URL_GITHUB")
		}
		keys, err := config.ListProjectEnvKeys(args[1])
		if err != nil {
			return err
		}
		if len(keys) == 0 {
			_, err = fmt.Fprintln(w, "No hay variables configuradas.")
			return err
		}
		for _, k := range keys {
			if _, err := fmt.Fprintln(w, k); err != nil {
				return err
			}
		}
		return nil
	default:
		return errors.New("uso: ctiral env <set|unset|list> URL_GITHUB [CLAVE=VALOR|CLAVE]")
	}
}

func RunVolume(w io.Writer, args []string) error {
	if len(args) < 2 {
		return errors.New("uso: ctiral volume <add|remove|list> URL_GITHUB [ORIGEN:DESTINO]")
	}
	switch args[0] {
	case "new":
		return RunNew(w, os.Stdin, args[1:])
	case "add":
		if len(args) != 3 {
			return errors.New("uso: ctiral volume add URL_GITHUB ORIGEN:DESTINO")
		}
		repo, vol, existed, err := config.AddProjectVolume(args[1], args[2])
		if err != nil {
			return err
		}
		if existed {
			_, err = fmt.Fprintf(w, "Volumen %s ya configurado en %s\n", vol, repo)
			return err
		}
		_, err = fmt.Fprintf(w, "Volumen %s guardado en %s\n", vol, repo)
		return err
	case "remove":
		if len(args) != 3 {
			return errors.New("uso: ctiral volume remove URL_GITHUB ORIGEN:DESTINO")
		}
		repo, target, err := config.RemoveProjectVolume(args[1], args[2])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "Volumen %s eliminado de %s\n", target, repo)
		return err
	case "list":
		if len(args) != 2 {
			return errors.New("uso: ctiral volume list URL_GITHUB")
		}
		vols, err := config.ListProjectVolumes(args[1])
		if err != nil {
			return err
		}
		if len(vols) == 0 {
			_, err = fmt.Fprintln(w, "No hay volúmenes configurados.")
			return err
		}
		for _, v := range vols {
			if _, err := fmt.Fprintln(w, v); err != nil {
				return err
			}
		}
		return nil
	default:
		return errors.New("uso: ctiral volume <add|remove|list> URL_GITHUB [ORIGEN:DESTINO]")
	}
}

func RunBranch(w io.Writer, args []string) error {
	if len(args) != 2 {
		return errors.New("uso: ctiral branch URL_GITHUB RAMA")
	}
	repo, branch, err := config.SetProjectBranch(args[0], args[1])
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Rama de %s configurada a %s\n", repo, branch)
	return err
}

func RunRedeploy(w io.Writer, args []string, gh github.Client, checkout git.CheckoutFunc, podman docker.Runner) error {
	if len(args) != 1 {
		return errors.New("uso: ctiral redeploy URL_GITHUB")
	}
	repo, branch, sha, err := engine.RedeployProject(args[0], gh, checkout, podman)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Proyecto %s desplegado (%s @ %s)\n", repo, branch, sha[:12])
	return err
}

func RunHistory(w io.Writer, args []string) error {
	if len(args) > 1 {
		return errors.New("uso: ctiral history [URL_GITHUB]")
	}
	rawRepo := ""
	if len(args) == 1 {
		rawRepo = args[0]
	}
	deploys, err := storage.ListDeployHistory(rawRepo, 20)
	if err != nil {
		return err
	}
	if len(deploys) == 0 {
		_, err = fmt.Fprintln(w, "No hay despliegues registrados.")
		return err
	}
	if _, err = fmt.Fprintln(w, "ID\tREPO\tRAMA\tCOMMIT\tORIGEN\tESTADO\tFECHA\tERROR"); err != nil {
		return err
	}
	for _, d := range deploys {
		shortSHA := d.Commit
		if len(shortSHA) > 12 {
			shortSHA = shortSHA[:12]
		}
		errMsg := d.Error
		if errMsg == "" {
			errMsg = "-"
		}
		if _, err = fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", d.ID, d.Repo, d.Branch, shortSHA, d.Source, d.Status, d.StartedAt, errMsg); err != nil {
			return err
		}
	}
	return nil
}
