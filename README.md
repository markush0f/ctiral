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

Ctiral no abre un servidor web ni pide credenciales propias. Usa los permisos Docker de tu terminal. Despliega solo imágenes de confianza: el acceso al daemon puede equivaler a acceso de administrador al servidor.

Ejecuta `go test ./...` para verificar los comandos sin modificar Docker.
