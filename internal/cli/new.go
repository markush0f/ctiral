package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"ctiral/internal/config"
)

// RunNew generates a single-use pairing code on the VPS so a local repo can link with `ctiral add <CODIGO>`.
func RunNew(w io.Writer, r io.Reader, args []string) error {
	if len(args) > 2 {
		return errors.New("uso: ctiral new [PUERTO_LOCAL:PUERTO_CONTENEDOR] [DOMINIO]")
	}
	st, err := config.LoadState(config.StateFile)
	if err != nil {
		return err
	}
	reader := bufio.NewReader(r)

	vpsURL := strings.TrimSpace(st.PublicURL)
	if vpsURL == "" {
		fmt.Fprint(w, "URL pública de este VPS (ej. https://tu-vps.com): ")
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		vpsURL = strings.TrimSpace(line)
	}

	rawPort := ""
	rawDomain := ""
	if len(args) >= 1 {
		rawPort = args[0]
		if len(args) == 2 {
			rawDomain = args[1]
		}
	} else {
		fmt.Fprint(w, "Puerto (PUERTO_LOCAL:PUERTO_CONTENEDOR, Enter para ninguno): ")
		portLine, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		rawPort = strings.TrimSpace(portLine)

		if rawPort != "" {
			fmt.Fprint(w, "Dominio Nginx (opcional, Enter para ninguno): ")
			domLine, err := reader.ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			rawDomain = strings.TrimSpace(domLine)
		}
	}

	token, resolvedURL, err := config.CreatePairingCode(vpsURL, rawPort, rawDomain)
	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(w, "Código generado para %s (caduca en 10 min, 1 solo uso).\nEn la carpeta de tu proyecto ejecuta:\n  ctiral add %s\n", resolvedURL, token)
	return err
}

// RunPairJoin links the current local Git repository to a remote Ctiral VPS using a pairing code from `ctiral new`.
func RunPairJoin(w io.Writer, rawToken string) error {
	vpsURL, code, err := config.DecodePairingToken(rawToken)
	if err != nil {
		return err
	}
	repo, err := detectLocalGitRepo()
	if err != nil {
		return err
	}

	branch := "main"
	if out, err := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD").Output(); err == nil {
		if b := strings.TrimSpace(string(out)); b != "" && b != "HEAD" {
			branch = b
		}
	}
	commit := ""
	if out, err := exec.Command("git", "rev-parse", "HEAD").Output(); err == nil {
		if c := strings.TrimSpace(string(out)); config.CommitPattern.MatchString(c) {
			commit = c
		}
	}

	payload, err := json.Marshal(map[string]string{
		"code":   code,
		"repo":   repo,
		"branch": branch,
		"commit": commit,
	})
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, vpsURL+"/api/pair/claim", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return fmt.Errorf("no se pudo conectar con el VPS (%s): %w", vpsURL, err)
	}
	defer resp.Body.Close()

	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errResp struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(bodyBytes, &errResp) == nil && errResp.Error != "" {
			return fmt.Errorf("el VPS rechazó el código (HTTP %d): %s", resp.StatusCode, errResp.Error)
		}
		return fmt.Errorf("el VPS rechazó el código (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(bodyBytes)))
	}

	var res struct {
		Repo         string `json:"repo"`
		Branch       string `json:"branch"`
		Port         string `json:"port"`
		Domain       string `json:"domain"`
		APIToken     string `json:"api_token"`
		DeployID     int64  `json:"deploy_id"`
		DeployStatus string `json:"deploy_status"`
		DeployError  string `json:"deploy_error"`
		NginxSynced  bool   `json:"nginx_synced"`
		NginxWarning string `json:"nginx_warning"`
	}
	if err := json.Unmarshal(bodyBytes, &res); err != nil {
		return fmt.Errorf("respuesta inválida del VPS: %w", err)
	}

	if res.APIToken != "" {
		if _, err := config.SaveClientConfig(config.ClientConfig{URL: vpsURL, Token: res.APIToken}); err != nil {
			return fmt.Errorf("proyecto vinculado, pero falló al guardar sesión local: %w", err)
		}
	}

	fmt.Fprintf(w, "Proyecto %s vinculado a %s (rama %s)\n", res.Repo, vpsURL, res.Branch)
	if res.Port != "" {
		fmt.Fprintf(w, "Puerto: %s\n", res.Port)
	}
	if res.Domain != "" {
		if res.NginxSynced {
			fmt.Fprintf(w, "Nginx:  %s sincronizado y recargado\n", res.Domain)
		} else if res.NginxWarning != "" {
			fmt.Fprintf(w, "Nginx:  dominio %s guardado (aviso: %s)\n", res.Domain, res.NginxWarning)
		}
	}
	if err := installPrePushHook(w, res.Repo); err != nil {
		fmt.Fprintf(w, "Aviso hook: %v\n", err)
	}
	switch res.DeployStatus {
	case "queued":
		fmt.Fprintf(w, "Despliegue inicial encolado (#%d). A partir de ahora, haz `git push` normal.\n", res.DeployID)
	case "deployed":
		fmt.Fprintln(w, "Despliegue inicial completado. A partir de ahora, haz `git push` normal.")
	case "failed":
		fmt.Fprintf(w, "Aviso despliegue inicial falló: %s (revisa en el VPS y vuelve a hacer `git push`)\n", res.DeployError)
	default:
		fmt.Fprintln(w, "Listo. A partir de ahora, haz `git push` normal para desplegar.")
	}
	return nil
}
