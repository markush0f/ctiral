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

## Despliegue automático en staging

`git push` a `main` → webhook firmado de GitHub → Ctiral construye el último commit de `main` → verifica la versión candidata → cambia el tráfico. No usa GitHub Actions ni consulta periódica. Al arrancar también comprueba `main`, para recuperar cambios mientras el servicio estuvo apagado.

Necesitas un repositorio con `Dockerfile` en la raíz y una app que escuche en `0.0.0.0` dentro del contenedor. La ruta de salud debe devolver HTTP 2xx sin autenticación. Ejecuta Ctiral en el host Docker local, desde un directorio dedicado y de escritura privada: ahí conserva `.ctiral-staging.json`. Para repositorios privados, configura un helper de credenciales Git HTTPS de solo lectura para el usuario del servicio.

1. Compila con `go build -o ctiral .`. Genera un secreto con `openssl rand -hex 32`, guárdalo de forma privada como `CTIRAL_WEBHOOK_SECRET` y usa el mismo en GitHub. No lo incluyas en Git. Arranca el binario desde el directorio de estado:

   ```sh
   /usr/local/bin/ctiral serve OWNER/REPO 8080 /health
   ```

   `8080` es el puerto **dentro del contenedor**. Ctiral escucha en `127.0.0.1:8090`. Para dejarlo activo, usa un servicio `systemd` con ese `ExecStart`, un `WorkingDirectory` privado persistente, un `EnvironmentFile` protegido, `Restart=on-failure` y un usuario con permisos Docker. Consulta los despliegues con `journalctl -u ctiral -f` si llamas `ctiral` a la unidad.

2. Conecta un proxy HTTPS del mismo host a `127.0.0.1:8090`. La ruta `/webhooks/github` recibe eventos; las demás sirven la versión activa. Si no quieres publicar la app de staging, expón solo la ruta del webhook y prueba la app por SSH.
3. En **Settings → Webhooks → Add webhook**, configura `https://staging.example.com/webhooks/github`, tipo `application/json`, el secreto y **Just the push event**. Mantén activada la verificación SSL. Un `202` indica que Ctiral aceptó el evento, no que terminó de desplegar.
4. Haz `git push` a `main` y revisa los logs. Si la compilación o la prueba de salud falla, la versión anterior sigue activa. Si varios pushes se acumulan, Ctiral construye el último commit de `main`, no cada commit intermedio. Para reintentar un fallo, vuelve a entregar el evento desde GitHub o reinicia el servicio.

Usa una sola app HTTP sin estado en staging y protege `main`: su `Dockerfile` se ejecuta en tu infraestructura. El servicio tiene acceso a Docker, que puede equivaler a acceso de administrador. No hay migraciones, drenaje de conexiones activas ni limpieza automática de imágenes antiguas. Los contenedores automáticos tienen la etiqueta `io.ctiral.staging=true` y no se controlan con los comandos manuales.

Ejecuta `go test ./...` para verificar los comandos sin modificar Docker.
