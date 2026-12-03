# Guía paso a paso: probar Ctiral con GitHub

Esta guía resume todo el proceso para probar el despliegue automático de Ctiral conectado a GitHub, incluyendo por qué hace falta un túnel HTTPS y cómo resolver los problemas más comunes.

## ¿Por qué hace falta una URL pública HTTPS?

Ctiral funciona en dos modos:

- **Modo manual (`deploy`, `list`, `logs`, `start`, `stop`, `rm`)**: corre por completo en tu máquina con Podman. No requiere `login` ni dominio.
- **Modo automático con GitHub (`login`, `add`, `serve`)**: es **GitHub** (desde internet) quien inicia la conexión hacia tu máquina cuando haces `git push`.

Por eso `ctiral login` exige una URL `https://` pública:

1. Si usaras `http://localhost:8090`, GitHub no podría alcanzarte desde internet.
2. GitHub requiere `https://` para enviar de forma cifrada tanto la confirmación inicial de la GitHub App (`/github/callback`) como los webhooks de cada push (`/webhooks/github`).

## Requisitos previos

- Go y Podman instalados (`podman --version`, `go test ./...`).
- Un repositorio en GitHub con:
  - Un `Containerfile` o `Dockerfile` en la raíz.
  - Rama principal `main` (los webhooks filtran `refs/heads/main`).

## 1. Compilar y verificar los tests

```sh
go test -v ./...
go build -o ctiral .
```

Esto verifica los comandos y el flujo de GitHub sin modificar contenedores en Podman, y genera el binario `./ctiral` (ignorado por Git).

## 2. Abrir un túnel HTTPS hacia `127.0.0.1:8090`

En una **primera terminal** (déjala abierta durante toda la prueba), expón el puerto local `8090`:

### Opción rápida (túnel temporal por SSH)

```sh
ssh -o ServerAliveInterval=30 -T -R 80:127.0.0.1:8090 nokey@localhost.run
```

Copia la URL `https://XXXX.lhr.life` que aparece en la salida.

### Alternativas estables (recomendadas para uso real)

- **Tailscale Funnel**: `tailscale funnel 8090` (genera una URL fija `https://<maquina>.<tailnet>.ts.net`).
- **Servidor propio**: reverse proxy con Caddy o Nginx apuntando a `127.0.0.1:8090` bajo `https://tu-dominio.com`.

## 3. Crear e instalar la GitHub App

En una **segunda terminal**, ejecuta `login` pasando únicamente el esquema y el host de tu túnel (sin barra final ni rutas):

```sh
./ctiral login https://XXXX.lhr.life
```

Ctiral arrancará un servidor temporal en `127.0.0.1:8090` y te indicará la URL de configuración:

1. Abre `https://XXXX.lhr.life/github/setup` en tu navegador.
2. En GitHub aparecerá el formulario **Create GitHub App** con un nombre autogenerado (`ctiral-xxxxxx` para evitar colisiones globales en GitHub; puedes dejarlo así o cambiarlo por otro libre).
3. Pulsa **Create GitHub App**.
4. GitHub enviará el callback a Ctiral, que guardará el `app_id`, clave privada PEM y `webhook_secret` en `.ctiral.json` (permisos `0600`, ignorado por Git), y `./ctiral login` terminará automáticamente.
5. En la pantalla siguiente de GitHub, instala la App en **All repositories** o elige **Only select repositories** para limitarla a tu repo de prueba y pulsa **Save**.

## 4. Registrar el repositorio y arrancar `serve`

```sh
./ctiral add https://github.com/OWNER/REPO 8081:80
./ctiral projects
./ctiral serve
```

- Omite `8081:80` si tu contenedor no publica ningún puerto. El puerto local escucha únicamente en `127.0.0.1`.
- Puedes ejecutar `add` o `remove` mientras `serve` está corriendo; recarga `.ctiral.json` en cada petición.

## 5. Probar el despliegue automático y gestionar el contenedor

Haz un push a la rama `main` del repositorio registrado (sirve un commit vacío):

```sh
git commit --allow-empty -m "test ctiral" && git push
```

En la terminal donde corre `./ctiral serve` verás la recepción del webhook, el `git fetch`, el `podman build` y el reemplazo del contenedor `owner-repo`.

Comandos útiles para inspeccionar y controlar el contenedor desplegado:

```sh
./ctiral list
./ctiral logs owner-repo
./ctiral stop owner-repo
./ctiral start owner-repo
./ctiral rm owner-repo
```

> Nota: `logs` muestra las últimas 200 líneas y `rm` elimina contenedores gestionados por Ctiral usando `--force`.

## Problemas comunes

- **`no tunnel` en el navegador**: el túnel de `localhost.run` se cerró por inactividad, rotó de dominio o quedó pausado (con la tecla `p`). Vuelve a abrir el túnel con `-o ServerAliveInterval=30`, cancela `login` con `Ctrl+C` y relánzalo con la URL nueva.
- **`listen tcp 127.0.0.1:8090: bind: address already in use`**: ya hay otra instancia de `ctiral login` o `ctiral serve` escuchando en el puerto `8090`. Ciérrala con `Ctrl+C` antes de lanzar una nueva.
- **Carga lenta o timeout con `localhost.run`**: el plan gratuito aplica throttling bajo alta demanda. Espera unos segundos durante el callback o cambia a `tailscale funnel 8090` / proxy propio.
- **Cambio de URL al cerrar el túnel temporal**: si cierras `localhost.run`, la URL caduca y los webhooks dejarán de llegar. Para volver a usarla, repite `./ctiral login` con la nueva URL o actualiza la Webhook URL en los ajustes de tu GitHub App.
