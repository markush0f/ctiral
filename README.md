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

## Integración automática con GitHub (estilo Vercel)

Inicias sesión con GitHub una vez, añades tus repositorios con su URL y `ctiral` crea los webhooks automáticamente por API. Al hacer `git push` a `main`, `ctiral serve` verifica la firma y muestra el aviso en consola.

1. Crea una **GitHub OAuth App** en **GitHub → Settings → Developer settings → OAuth Apps → New OAuth App**, activa **Enable Device Flow** y guarda su `Client ID` en `.env`:

   ```sh
   CTIRAL_GITHUB_CLIENT_ID=Ov23li...
   ```

2. Inicia sesión en GitHub (abrirá el código para introducir en `github.com/login/device`):

   ```sh
   go run . login
   ```

3. Registra uno o varios repositorios (la primera vez indica tu URL HTTPS pública; en los siguientes ya queda guardada):

   ```sh
   go run . add https://github.com/OWNER/REPO https://tu-dominio.com
   go run . add https://github.com/OWNER/OTRO-REPO
   ```

4. Arranca el servidor local en `127.0.0.1:8090` (detrás de tu proxy HTTPS o túnel):

   ```sh
   go run . serve
   ```

Las credenciales y repos registrados se guardan en `.ctiral.json` (permisos `0600`, ignorado por Git). Ejecuta `go test ./...` para verificar los comandos y el flujo de GitHub sin modificar Docker.
