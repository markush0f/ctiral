package convert

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"ctiral/internal/config"
)

type PortSpec struct {
	Host      uint64
	Container uint64
	Raw       string
}

type Service struct {
	Name     string
	Image    string
	RawImage string
	Ports    []PortSpec
	Env      map[string]string
	EnvFiles []string
	Volumes  []string
	Restart  string
	Command  []string
	Build    string
	Warnings []string
}

// QualifyImage expands Docker Hub short names so Podman doesn't fail on unqualified-search.
func QualifyImage(img string) string {
	img = strings.TrimSpace(img)
	if img == "" {
		return ""
	}
	first, _, hasSlash := strings.Cut(img, "/")
	if !hasSlash {
		return "docker.io/library/" + img
	}
	if !strings.ContainsAny(first, ".:") && first != "localhost" {
		return "docker.io/" + img
	}
	return img
}

// SplitShellArgs splits a shell-like command string respecting single and double quotes.
func SplitShellArgs(input string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false
	hasToken := false

	for i := 0; i < len(input); i++ {
		ch := input[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			hasToken = true
			continue
		}
		if ch == '\\' && !inSingle {
			escaped = true
			continue
		}
		if ch == '\'' && !inDouble {
			inSingle = !inSingle
			hasToken = true
			continue
		}
		if ch == '"' && !inSingle {
			inDouble = !inDouble
			hasToken = true
			continue
		}
		if !inSingle && !inDouble && (ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r') {
			if hasToken {
				args = append(args, cur.String())
				cur.Reset()
				hasToken = false
			}
			continue
		}
		cur.WriteByte(ch)
		hasToken = true
	}
	if inSingle || inDouble {
		return nil, errors.New("comillas sin cerrar en el comando docker run")
	}
	if hasToken {
		args = append(args, cur.String())
	}
	return args, nil
}

// ParseDockerRun parses a `docker run ...` argument slice into a Service.
func ParseDockerRun(args []string) (Service, error) {
	if len(args) == 0 {
		return Service{}, errors.New("comando docker run vacío")
	}
	if args[0] == "docker" {
		args = args[1:]
	}
	if len(args) > 0 && args[0] == "run" {
		args = args[1:]
	}

	svc := Service{Env: map[string]string{}}
	i := 0
	for i < len(args) {
		tok := args[i]
		if tok == "--" {
			i++
			break
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			break
		}

		flag, val, hasEq := strings.Cut(tok, "=")
		nextVal := func() (string, error) {
			if hasEq {
				return val, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("falta valor para %s", flag)
			}
			i++
			return args[i], nil
		}

		switch flag {
		case "-d", "--detach", "-i", "--interactive", "-t", "--tty", "-it", "-ti", "--rm", "--init":
			// Handled by Podman/Ctiral defaults or ignored.
		case "--name":
			v, err := nextVal()
			if err != nil {
				return Service{}, err
			}
			svc.Name = v
		case "-p", "--publish":
			v, err := nextVal()
			if err != nil {
				return Service{}, err
			}
			ps, warn := parseDockerPort(v)
			if warn != "" {
				svc.Warnings = append(svc.Warnings, warn)
			}
			if ps.Raw != "" {
				svc.Ports = append(svc.Ports, ps)
			}
		case "-e", "--env":
			v, err := nextVal()
			if err != nil {
				return Service{}, err
			}
			k, ev, ok := strings.Cut(v, "=")
			if ok {
				svc.Env[k] = ev
			} else {
				svc.Warnings = append(svc.Warnings, fmt.Sprintf("variable %q sin valor explícito; defínela al ejecutar", k))
			}
		case "--env-file":
			v, err := nextVal()
			if err != nil {
				return Service{}, err
			}
			svc.EnvFiles = append(svc.EnvFiles, v)
		case "-v", "--volume":
			v, err := nextVal()
			if err != nil {
				return Service{}, err
			}
			svc.Volumes = append(svc.Volumes, v)
		case "--restart":
			v, err := nextVal()
			if err != nil {
				return Service{}, err
			}
			svc.Restart = v
		case "--network", "--net", "-w", "--workdir", "-u", "--user", "-h", "--hostname", "--label", "-l", "--memory", "-m", "--cpus":
			v, err := nextVal()
			if err != nil {
				return Service{}, err
			}
			svc.Warnings = append(svc.Warnings, fmt.Sprintf("flag %s %s no soportado en ctiral deploy; revísalo en podman run", flag, v))
		case "--privileged":
			svc.Warnings = append(svc.Warnings, "--privileged omitido por seguridad; añade manualmente solo si es imprescindible")
		default:
			svc.Warnings = append(svc.Warnings, fmt.Sprintf("flag no reconocido %q omitido", tok))
		}
		i++
	}

	if i >= len(args) {
		return Service{}, errors.New("falta la imagen en el comando docker run")
	}
	svc.RawImage = args[i]
	svc.Image = QualifyImage(svc.RawImage)
	if i+1 < len(args) {
		svc.Command = append([]string(nil), args[i+1:]...)
	}
	if svc.Name == "" {
		svc.Name = defaultNameFromImage(svc.RawImage)
	}
	addCompatibilityWarnings(&svc)
	return svc, nil
}

// ParseCompose parses common Docker Compose `services:` definitions without external YAML deps.
// shortcut: covers standard block-style compose files (services, image, container_name, ports, environment, volumes, restart, command, env_file, build); upgrade to gopkg.in/yaml.v3 if anchors/inline maps are needed.
func ParseCompose(data []byte) ([]Service, error) {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")

	var services []Service
	var cur *Service
	inServices := false
	servicesIndent := -1
	serviceIndent := -1
	section := ""
	sectionIndent := -1

	flush := func() {
		if cur != nil {
			if cur.Image == "" && cur.RawImage != "" {
				cur.Image = QualifyImage(cur.RawImage)
			}
			addCompatibilityWarnings(cur)
			services = append(services, *cur)
			cur = nil
		}
	}

	for _, rawLine := range lines {
		line := stripYAMLComment(rawLine)
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent := countLeadingSpaces(line)
		trimmed := strings.TrimSpace(line)

		if !inServices {
			if trimmed == "services:" {
				inServices = true
				servicesIndent = indent
			}
			continue
		}

		// Left the top-level services: block.
		if indent <= servicesIndent {
			flush()
			inServices = false
			continue
		}

		// New service entry under services:.
		if serviceIndent == -1 || indent == serviceIndent {
			if !strings.HasSuffix(trimmed, ":") {
				continue
			}
			flush()
			serviceIndent = indent
			svcName := unquoteYAML(strings.TrimSuffix(trimmed, ":"))
			cur = &Service{
				Name: sanitizeContainerName(svcName),
				Env:  map[string]string{},
			}
			section = ""
			sectionIndent = -1
			continue
		}

		if cur == nil {
			continue
		}

		// Inside a list or nested map section (ports, volumes, environment, env_file, command).
		if section != "" && indent > sectionIndent {
			if strings.HasPrefix(trimmed, "- ") {
				item := unquoteYAML(strings.TrimSpace(strings.TrimPrefix(trimmed, "- ")))
				switch section {
				case "ports":
					ps, warn := parseDockerPort(item)
					if warn != "" {
						cur.Warnings = append(cur.Warnings, warn)
					}
					if ps.Raw != "" {
						cur.Ports = append(cur.Ports, ps)
					}
				case "volumes":
					cur.Volumes = append(cur.Volumes, item)
				case "environment":
					if k, v, ok := strings.Cut(item, "="); ok {
						cur.Env[strings.TrimSpace(k)] = unquoteYAML(v)
					} else {
						cur.Warnings = append(cur.Warnings, fmt.Sprintf("variable %q sin valor explícito; defínela al ejecutar", item))
					}
				case "env_file":
					cur.EnvFiles = append(cur.EnvFiles, item)
				case "command":
					cur.Command = append(cur.Command, item)
				}
				continue
			}
			if section == "environment" {
				if k, v, ok := strings.Cut(trimmed, ":"); ok {
					cur.Env[strings.TrimSpace(k)] = unquoteYAML(strings.TrimSpace(v))
				}
				continue
			}
			continue
		}

		section = ""
		sectionIndent = -1

		key, val, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)

		switch key {
		case "image":
			cur.RawImage = unquoteYAML(val)
			cur.Image = QualifyImage(cur.RawImage)
		case "container_name":
			if v := unquoteYAML(val); v != "" {
				cur.Name = sanitizeContainerName(v)
			}
		case "restart":
			cur.Restart = unquoteYAML(val)
		case "build":
			if val != "" {
				cur.Build = unquoteYAML(val)
			} else {
				cur.Build = "."
				section = "build"
				sectionIndent = indent
			}
		case "command":
			if val == "" {
				section = "command"
				sectionIndent = indent
			} else if parts, err := SplitShellArgs(unquoteYAML(val)); err == nil {
				cur.Command = parts
			}
		case "ports", "volumes", "environment", "env_file":
			if val == "" {
				section = key
				sectionIndent = indent
			} else if key == "env_file" {
				cur.EnvFiles = append(cur.EnvFiles, unquoteYAML(val))
			}
		case "depends_on", "networks":
			section = key
			sectionIndent = indent
			cur.Warnings = append(cur.Warnings, fmt.Sprintf("%s requiere red/pod de Podman o arrancar dependencias antes", key))
		}
	}
	flush()

	if len(services) == 0 {
		return nil, errors.New("no se encontraron servicios en el archivo compose")
	}
	return services, nil
}

// FormatPodmanCommand renders a runnable `podman run` command with Ctiral's managed label.
func FormatPodmanCommand(svc Service) string {
	parts := []string{"podman", "run", "--detach"}
	restart := svc.Restart
	if restart == "" || restart == "always" {
		restart = "unless-stopped"
	}
	parts = append(parts, "--restart="+restart, "--name", svc.Name, "--label", "io.ctiral.managed=true")

	for _, p := range svc.Ports {
		if p.Host != 0 && p.Container != 0 {
			parts = append(parts, "--publish", fmt.Sprintf("127.0.0.1:%d:%d", p.Host, p.Container))
		} else if p.Raw != "" {
			parts = append(parts, "--publish", p.Raw)
		}
	}
	for _, ef := range svc.EnvFiles {
		parts = append(parts, "--env-file", shellQuote(ef))
	}
	envKeys := make([]string, 0, len(svc.Env))
	for k := range svc.Env {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	for _, k := range envKeys {
		parts = append(parts, "--env", shellQuote(k+"="+svc.Env[k]))
	}
	for _, v := range svc.Volumes {
		parts = append(parts, "--volume", shellQuote(v))
	}

	img := svc.Image
	if img == "" {
		img = "<CONSTRUIR_IMAGEN>"
	}
	parts = append(parts, "--", img)
	for _, c := range svc.Command {
		parts = append(parts, shellQuote(c))
	}
	return strings.Join(parts, " ")
}

// FormatCtiralCommand renders the equivalent `ctiral deploy` command when representable directly.
func FormatCtiralCommand(svc Service) string {
	if svc.Image == "" {
		return ""
	}
	parts := []string{"ctiral", "deploy", svc.Name, svc.Image}
	if len(svc.Ports) > 0 && svc.Ports[0].Host != 0 && svc.Ports[0].Container != 0 {
		parts = append(parts, fmt.Sprintf("%d:%d", svc.Ports[0].Host, svc.Ports[0].Container))
	}
	return strings.Join(parts, " ")
}

func parseDockerPort(raw string) (PortSpec, string) {
	cleaned := strings.TrimSpace(raw)
	cleaned = strings.TrimSuffix(cleaned, "/tcp")
	if strings.HasSuffix(cleaned, "/udp") {
		return PortSpec{Raw: raw}, fmt.Sprintf("puerto UDP %q no soportado en ctiral deploy; úsalo en podman run", raw)
	}
	parts := strings.Split(cleaned, ":")
	switch len(parts) {
	case 2:
		h, c, err := config.ParsePortMapping(parts[0] + ":" + parts[1])
		if err == nil {
			return PortSpec{Host: h, Container: c, Raw: raw}, ""
		}
	case 3:
		h, c, err := config.ParsePortMapping(parts[1] + ":" + parts[2])
		if err == nil {
			return PortSpec{Host: h, Container: c, Raw: raw}, ""
		}
	case 1:
		if p, err := strconv.ParseUint(parts[0], 10, 16); err == nil && p > 0 {
			return PortSpec{Host: p, Container: p, Raw: raw}, ""
		}
	}
	return PortSpec{Raw: raw}, fmt.Sprintf("puerto %q no reconocido; revísalo manualmente", raw)
}

func addCompatibilityWarnings(svc *Service) {
	if svc.RawImage != "" && svc.RawImage != svc.Image {
		svc.Warnings = append(svc.Warnings, fmt.Sprintf("imagen corta %q cualificada a %q para Podman", svc.RawImage, svc.Image))
	}
	if svc.Build != "" && svc.Image == "" {
		svc.Warnings = append(svc.Warnings, fmt.Sprintf("usa build (%s): construye primero con `podman build -t %s %s`", svc.Build, svc.Name, svc.Build))
	}
	for _, v := range svc.Volumes {
		if strings.Contains(v, "docker.sock") {
			svc.Warnings = append(svc.Warnings, "montaje de docker.sock detectado: en Podman usa el socket de Podman (/run/user/$UID/podman/podman.sock)")
		}
		if (strings.HasPrefix(v, "./") || strings.HasPrefix(v, "/")) && !strings.HasSuffix(v, ":Z") && !strings.HasSuffix(v, ":z") {
			svc.Warnings = append(svc.Warnings, fmt.Sprintf("volumen bind %q: en sistemas con SELinux añade `:Z` si hay errores de permisos", v))
		}
	}
	if svc.Restart == "always" {
		svc.Warnings = append(svc.Warnings, "restart=always convertido a unless-stopped (para reinicio tras reboot en Podman rootless usa systemd/Quadlet)")
	}
}

func defaultNameFromImage(img string) string {
	base := img
	if idx := strings.LastIndex(base, "/"); idx >= 0 {
		base = base[idx+1:]
	}
	if idx := strings.IndexAny(base, ":@"); idx >= 0 {
		base = base[:idx]
	}
	name := sanitizeContainerName(base)
	if name == "" {
		return "app"
	}
	return name
}

func sanitizeContainerName(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String(), "-._")
}

func countLeadingSpaces(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			n++
		} else if s[i] == '\t' {
			n += 2
		} else {
			break
		}
	}
	return n
}

func stripYAMLComment(line string) string {
	inSingle := false
	inDouble := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
				return line[:i]
			}
		}
	}
	return line
}

func unquoteYAML(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\n'\"\\$`!;|&<>()*?") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
