# Ctiral

CLI en Go para desplegar imágenes con Podman y listar, iniciar o detener sus contenedores. Reconoce también los contenedores creados desde el antiguo panel web.

## Uso

Ejecuta estos comandos en el servidor, con un usuario que pueda usar `podman ps`. Para acceso remoto, conéctate primero por SSH.

```sh
go run ./cmd/ctiral --help
go run ./cmd/ctiral deploy mi-nginx nginx:alpine 8081:80
go run ./cmd/ctiral list
go run ./cmd/ctiral stop mi-nginx
go run ./cmd/ctiral start mi-nginx
go run ./cmd/ctiral logs mi-nginx
go run ./cmd/ctiral rm mi-nginx
```

El puerto publicado escucha solo en `127.0.0.1` del servidor. Omite `8081:80` si no necesitas publicar un puerto. Para usar un registro privado, autentica antes el cliente con `podman login`.

Para compilar el CLI, ejecuta `go build -o ctiral ./cmd/ctiral` y usa `./ctiral` en lugar de `go run ./cmd/ctiral`.

Los comandos manuales no abren un servidor ni piden credenciales propias. Usan los permisos Podman de tu terminal.

## Integración automática con GitHub (estilo Coolify)

Cada servidor crea su propia **GitHub App** en 1 clic mediante el flujo **GitHub App Manifest** (sin `.env`, sin copiar `Client ID` ni secretos a mano). Al hacer `git push` a `main`, `ctiral serve` verifica la firma, pide un token temporal de instalación, descarga el commit, construye el `Containerfile`/`Dockerfile` de la raíz con Podman y reemplaza el contenedor automáticamente.

1. Expón `127.0.0.1:8090` tras tu proxy HTTPS o túnel en `https://tu-dominio.com` y ejecuta:

   ```sh
   go run ./cmd/ctiral login https://tu-dominio.com
   ```

   Abre `https://tu-dominio.com/github/setup` en tu navegador, pulsa **Create GitHub App** en GitHub e instálala en los repositorios que quieras desplegar.

2. Registra los repositorios y configura su puerto, variables de entorno, volúmenes o rama (sin argumentos, `add` abre un selector con los repos de tu GitHub App):

   ```sh
   go run ./cmd/ctiral repos
   go run ./cmd/ctiral add
   go run ./cmd/ctiral add https://github.com/OWNER/REPO 8081:80
   go run ./cmd/ctiral env set OWNER/REPO DB_URL=postgres://...
   go run ./cmd/ctiral env list OWNER/REPO
   go run ./cmd/ctiral env unset OWNER/REPO DB_URL
   go run ./cmd/ctiral volume add OWNER/REPO appdata:/app/data
   go run ./cmd/ctiral volume list OWNER/REPO
   go run ./cmd/ctiral volume remove OWNER/REPO appdata:/app/data
   go run ./cmd/ctiral branch OWNER/REPO production
   go run ./cmd/ctiral redeploy OWNER/REPO
   go run ./cmd/ctiral history [OWNER/REPO]
   go run ./cmd/ctiral projects
   go run ./cmd/ctiral remove https://github.com/OWNER/OTRO-REPO
   ```

   Los contenedores se lanzan con `--restart=unless-stopped`, las variables se inyectan mediante `--env-file` temporal (`0600`) y tras cada despliegue exitoso se limpian las imágenes anteriores del proyecto.

3. Arranca el servidor local en `127.0.0.1:8090` (sirve webhooks y la API REST, recargando `.ctiral.json` automáticamente):

   ```sh
   go run ./cmd/ctiral serve
   ```

## API HTTP

`ctiral serve` expone la misma lógica de negocio del CLI bajo `/api/*` en `http://127.0.0.1:8090`. Acepta sesión web por cookie `HttpOnly` (`POST /api/auth/login` con el usuario creado mediante `ctiral set-password`) o `Authorization: Bearer <TOKEN>` para scripts/CI (`go run . token`, guardado en `.ctiral.json` con permisos `0600`):

- **Autenticación**: `POST /api/auth/login`, `POST /api/auth/logout`, `GET /api/auth/me`.
- **Contenedores**: `GET /api/containers`, `POST /api/containers`, `POST /api/containers/{name}/start`, `POST /api/containers/{name}/stop`, `GET /api/containers/{name}/logs`, `DELETE /api/containers/{name}`.
- **Proyectos**: `GET /api/projects`, `POST /api/projects`, `DELETE /api/projects/{owner}/{repo}`, `PUT /api/projects/{owner}/{repo}/branch`, `POST /api/projects/{owner}/{repo}/redeploy`, `GET /api/projects/{owner}/{repo}/deploys`, `GET /api/deploys`.
- **Entorno y volúmenes**: `GET|PUT /api/projects/{owner}/{repo}/env`, `DELETE /api/projects/{owner}/{repo}/env/{key}`, `GET|POST|DELETE /api/projects/{owner}/{repo}/volumes`.
- **GitHub**: `GET /api/github/repos`, `POST /api/github/login`.

## Panel web (`web/`)

Interfaz en Astro + Tailwind + TypeScript + React para operar la API desde el navegador o móvil:

```sh
./ctiral set-password     # crea tu usuario y contraseña admin
./ctiral serve            # arranca la API en 127.0.0.1:8090
cd web && bun install && bun run dev
```

En desarrollo, `web/astro.config.mjs` hace proxy automático de `/api` y `/github` a `http://127.0.0.1:8090`. Para desplegar el panel en otro dominio, define `CTIRAL_CORS_ORIGIN=https://tu-panel.com` al arrancar `ctiral serve`.

Las credenciales y repos registrados se guardan en `.ctiral.json` (permisos `0600`) y el historial de despliegues en `.ctiral.db` (SQLite en modo WAL, ambos ignorados por Git). Ejecuta `go test ./...` para verificar el CLI, la API, el historial y el flujo de GitHub sin modificar Podman.
