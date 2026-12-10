package cli

import (
	"errors"
	"fmt"
	"io"

	"ctiral/internal/config"
	"ctiral/internal/proxy"
)

const nginxUsage = "uso: ctiral nginx <add|rm|list|render|sync|test|reload>"

// RunNginx manages Nginx reverse-proxy routes, config generation, validation, and reload.
func RunNginx(w io.Writer, args []string, run proxy.NginxRunner) error {
	if len(args) == 0 {
		return errors.New(nginxUsage)
	}
	switch args[0] {
	case "add":
		if len(args) != 3 {
			return errors.New("uso: ctiral nginx add DOMINIO PUERTO")
		}
		domain, target, err := config.SetNginxRoute(args[1], args[2])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "Ruta Nginx guardada: %s -> %s (ejecuta `ctiral nginx sync` para aplicar)\n", domain, target)
		return err
	case "rm":
		if len(args) != 2 {
			return errors.New("uso: ctiral nginx rm DOMINIO")
		}
		domain, err := config.RemoveNginxRoute(args[1])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "Ruta Nginx eliminada: %s (ejecuta `ctiral nginx sync` para aplicar)\n", domain)
		return err
	case "list":
		if len(args) != 1 {
			return errors.New("uso: ctiral nginx list")
		}
		st, err := config.LoadState(config.StateFile)
		if err != nil {
			return err
		}
		routes := proxy.CollectNginxRoutes(st)
		if len(routes) == 0 {
			_, err = fmt.Fprintln(w, "No hay rutas Nginx configuradas.")
			return err
		}
		if _, err := fmt.Fprintln(w, "DOMINIO\tDESTINO\tORIGEN"); err != nil {
			return err
		}
		for _, r := range routes {
			if _, err := fmt.Fprintf(w, "%s\t%s\t%s\n", r.Domain, r.Target, r.Source); err != nil {
				return err
			}
		}
		return nil
	case "render":
		if len(args) != 1 {
			return errors.New("uso: ctiral nginx render")
		}
		st, err := config.LoadState(config.StateFile)
		if err != nil {
			return err
		}
		_, err = io.WriteString(w, proxy.RenderNginxConf(st))
		return err
	case "sync":
		if len(args) != 1 {
			return errors.New("uso: ctiral nginx sync")
		}
		st, err := config.LoadState(config.StateFile)
		if err != nil {
			return err
		}
		path, err := proxy.SyncNginx(st, run)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "Nginx sincronizado y recargado (%s)\n", path)
		return err
	case "test":
		if len(args) != 1 {
			return errors.New("uso: ctiral nginx test")
		}
		out, err := run("-t")
		if err != nil {
			return err
		}
		if len(out) > 0 {
			_, err = w.Write(out)
			return err
		}
		_, err = fmt.Fprintln(w, "Configuración de Nginx válida.")
		return err
	case "reload":
		if len(args) != 1 {
			return errors.New("uso: ctiral nginx reload")
		}
		if _, err := run("-t"); err != nil {
			return err
		}
		if _, err := run("-s", "reload"); err != nil {
			return err
		}
		_, err := fmt.Fprintln(w, "Nginx recargado.")
		return err
	default:
		return errors.New(nginxUsage)
	}
}
