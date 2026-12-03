# Ctiral

CLI en Go para desplegar imágenes con Podman y listar, iniciar o detener sus contenedores. Reconoce también los contenedores creados desde el antiguo panel web.

## Uso

Ejecuta estos comandos en el servidor, con un usuario que pueda usar `podman ps`. Para acceso remoto, conéctate primero por SSH.

```sh
go run . --help
go run . deploy mi-nginx nginx:alpine 8081:80
go run . list
go run . stop mi-nginx
go run . start mi-nginx
go run . logs mi-nginx
go run . rm mi-nginx
```

El puerto publicado escucha solo en `127.0.0.1` del servidor. Omite `8081:80` si no necesitas publicar un puerto. Para usar un registro privado, autentica antes el cliente con `podman login`.

Para compilar el CLI, ejecuta `go build -o ctiral .` y usa `./ctiral` en lugar de `go run .`.

Los comandos manuales no abren un servidor ni piden credenciales propias. Usan los permisos Podman de tu terminal.

## Integración automática con GitHub (estilo Coolify)

Cada servidor crea su propia **GitHub App** en 1 clic mediante el flujo **GitHub App Manifest** (sin `.env`, sin copiar `Client ID` ni secretos a mano). Al hacer `git push` a `main`, `ctiral serve` verifica la firma, pide un token temporal de instalación, descarga el commit, construye el `Containerfile`/`Dockerfile` de la raíz con Podman y reemplaza el contenedor automáticamente.

1. Expón `127.0.0.1:8090` tras tu proxy HTTPS o túnel en `https://tu-dominio.com` y ejecuta:

   ```sh
   go run . login https://tu-dominio.com
   ```

   Abre `https://tu-dominio.com/github/setup` en tu navegador, pulsa **Create GitHub App** en GitHub e instálala en los repositorios que quieras desplegar.

2. Registra los repositorios y configura su puerto, variables de entorno, volúmenes o rama (sin argumentos, `add` abre un selector con los repos de tu GitHub App):

   ```sh
   go run . repos
   go run . add
   go run . add https://github.com/OWNER/REPO 8081:80
   go run . env set OWNER/REPO DB_URL=postgres://...
   go run . env list OWNER/REPO
   go run . env unset OWNER/REPO DB_URL
   go run . volume add OWNER/REPO appdata:/app/data
   go run . volume list OWNER/REPO
   go run . volume remove OWNER/REPO appdata:/app/data
   go run . branch OWNER/REPO production
   go run . redeploy OWNER/REPO
   go run . projects
   go run . remove https://github.com/OWNER/OTRO-REPO
   ```

   Los contenedores se lanzan con `--restart=unless-stopped`, las variables se inyectan mediante `--env-file` temporal (`0600`) y tras cada despliegue exitoso se limpian las imágenes anteriores del proyecto.

3. Arranca el servidor local en `127.0.0.1:8090` (recarga `.ctiral.json` automáticamente al añadir o eliminar proyectos):

   ```sh
   go run . serve
   ```

Las credenciales y repos registrados se guardan en `.ctiral.json` (permisos `0600`, ignorado por Git). Ejecuta `go test ./...` para verificar los comandos y el flujo de GitHub sin modificar Podman.
