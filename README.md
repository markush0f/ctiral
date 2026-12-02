# Ctiral

CLI en Go para desplegar imágenes Docker y listar, iniciar o detener sus contenedores. Reconoce también los contenedores creados desde el antiguo panel web.

## Uso

Ejecuta estos comandos en el servidor, con un usuario que pueda usar `docker ps`. Para acceso remoto, conéctate primero por SSH.

```sh
go run . --help
go run . deploy mi-nginx nginx:alpine 8081:80
go run . list
go run . stop mi-nginx
go run . start mi-nginx
```

El puerto publicado escucha solo en `127.0.0.1` del servidor Docker. Omite `8081:80` si no necesitas publicar un puerto. Para usar un registro privado, autentica antes el cliente con `docker login`.

Para compilar el CLI, ejecuta `go build -o ctiral .` y usa `./ctiral` en lugar de `go run .`.

Los comandos manuales no abren un servidor ni piden credenciales propias. Usan los permisos Docker de tu terminal.

## Webhook de GitHub

`git push` a `main` → webhook firmado de GitHub → Ctiral verifica la firma y muestra el push en consola.

1. Genera un secreto de al menos 32 caracteres (`openssl rand -hex 32`), guárdalo en `.env` (o expórtalo como `CTIRAL_WEBHOOK_SECRET`) y arranca el servidor:

   ```sh
   go run . serve OWNER/REPO
   ```

   Ctiral escucha en `127.0.0.1:8090` en la ruta `/webhooks/github`.

2. Expón `127.0.0.1:8090` mediante un proxy HTTPS o túnel para recibir peticiones de GitHub.
3. En **Settings → Webhooks → Add webhook**, configura `https://tu-dominio/webhooks/github`, tipo `application/json`, el mismo secreto y **Just the push event**. Mantén activada la verificación SSL.

Ejecuta `go test ./...` para verificar los comandos y el webhook sin modificar Docker.
