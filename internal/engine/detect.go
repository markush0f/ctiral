package engine

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var safeEntrypointPattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)

// EnsureContainerfile detects the project stack and writes a Containerfile into dir
// when neither a Dockerfile nor a Containerfile is present.
// It returns ("", false, nil) if a build file already exists or no stack is recognized.
func EnsureContainerfile(dir string) (stack string, generated bool, err error) {
	for _, name := range []string{"Containerfile", "Dockerfile", "containerfile", "dockerfile"} {
		if fileExists(filepath.Join(dir, name)) {
			return "", false, nil
		}
	}

	var content string
	switch {
	case fileExists(filepath.Join(dir, "go.mod")):
		stack = "go"
		content = goContainerfile(dir)
	case fileExists(filepath.Join(dir, "package.json")):
		stack = "node"
		content = nodeContainerfile(dir)
	case fileExists(filepath.Join(dir, "requirements.txt")), fileExists(filepath.Join(dir, "pyproject.toml")):
		stack = "python"
		content = pythonContainerfile(dir)
	case fileExists(filepath.Join(dir, "index.html")):
		stack = "static"
		content = staticContainerfile()
	default:
		return "", false, nil
	}

	if err := os.WriteFile(filepath.Join(dir, "Containerfile"), []byte(content), 0o644); err != nil {
		return "", false, fmt.Errorf("no se pudo generar Containerfile: %w", err)
	}
	return stack, true, nil
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func goContainerfile(dir string) string {
	target := "."
	if matches, _ := filepath.Glob(filepath.Join(dir, "*.go")); len(matches) == 0 {
		if entries, err := os.ReadDir(filepath.Join(dir, "cmd")); err == nil {
			var dirs []string
			for _, e := range entries {
				if e.IsDir() && safeEntrypointPattern.MatchString(e.Name()) && !strings.Contains(e.Name(), "..") {
					dirs = append(dirs, e.Name())
				}
			}
			if len(dirs) == 1 {
				target = "./cmd/" + dirs[0]
			}
		}
	}
	// shortcut: fixed Go 1.24 image; parse go.mod version if older/newer toolchains are needed.
	return fmt.Sprintf(`FROM docker.io/library/golang:1.24-alpine AS build
WORKDIR /app
COPY go.mod ./
COPY go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/app %s

FROM docker.io/library/alpine:3.21
WORKDIR /app
COPY --from=build /out/app /app/app
CMD ["/app/app"]
`, target)
}

func nodeContainerfile(dir string) string {
	var pkg struct {
		Main    string            `json:"main"`
		Scripts map[string]string `json:"scripts"`
	}
	if data, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		_ = json.Unmarshal(data, &pkg)
	}

	installCmd := "npm install"
	if fileExists(filepath.Join(dir, "package-lock.json")) {
		installCmd = "npm ci"
	}

	var b strings.Builder
	b.WriteString("FROM docker.io/library/node:22-alpine\n")
	b.WriteString("WORKDIR /app\n")
	b.WriteString("COPY package*.json ./\n")
	b.WriteString("RUN " + installCmd + "\n")
	b.WriteString("COPY . .\n")
	if strings.TrimSpace(pkg.Scripts["build"]) != "" {
		b.WriteString("RUN npm run build\n")
	}

	switch {
	case strings.TrimSpace(pkg.Scripts["start"]) != "":
		b.WriteString("CMD [\"npm\", \"start\"]\n")
	case isSafeRelPath(pkg.Main):
		b.WriteString(fmt.Sprintf("CMD [\"node\", %q]\n", pkg.Main))
	default:
		b.WriteString("CMD [\"node\", \"index.js\"]\n")
	}
	return b.String()
}

func pythonContainerfile(dir string) string {
	var b strings.Builder
	b.WriteString("FROM docker.io/library/python:3.12-slim\n")
	b.WriteString("WORKDIR /app\n")
	if fileExists(filepath.Join(dir, "requirements.txt")) {
		b.WriteString("COPY requirements.txt ./\n")
		b.WriteString("RUN pip install --no-cache-dir -r requirements.txt\n")
		b.WriteString("COPY . .\n")
	} else {
		b.WriteString("COPY . .\n")
		b.WriteString("RUN pip install --no-cache-dir .\n")
	}

	switch {
	case fileExists(filepath.Join(dir, "app.py")):
		b.WriteString("CMD [\"python\", \"app.py\"]\n")
	case fileExists(filepath.Join(dir, "manage.py")):
		b.WriteString("CMD [\"python\", \"manage.py\", \"runserver\", \"0.0.0.0:8000\"]\n")
	default:
		b.WriteString("CMD [\"python\", \"main.py\"]\n")
	}
	return b.String()
}

func staticContainerfile() string {
	return `FROM docker.io/library/nginx:alpine
COPY . /usr/share/nginx/html
`
}

func isSafeRelPath(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
		return false
	}
	return safeEntrypointPattern.MatchString(p)
}
