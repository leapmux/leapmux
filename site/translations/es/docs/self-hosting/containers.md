---
title: "Ejecutar en un contenedor"
description: "Ejecute un Hub o un Worker con Docker o Compose: cree primero el administrador, añada un agente a la imagen, conserve los datos y defina el usuario."
type: docs
weight: 4
source_blob: 595d65fc3909a202a95414c720f42279ea031bb9
---

Esta página muestra cómo ejecutar [un Hub, un Worker o ambos](/docs/self-hosting/run-modes/) en un contenedor. Las imágenes son públicas, para x64 y ARM64: `{{< container-image >}}`.

Antes de empezar, tenga en cuenta lo siguiente:

- **Las imágenes no contienen ningún agente de programación.** Un contenedor con un Worker necesita [una imagen propia](#add-a-coding-agent) que añada uno.
- **La primera persona que abre un Hub nuevo se convierte en su administrador.** Por eso, los pasos siguientes crean el administrador antes de iniciar el Hub.
- **El volumen contiene todo lo que debe conservarse:** la base de datos, las claves y los inicios de sesión de sus agentes. Sin él, un contenedor nuevo empieza vacío.

## Ejecutar un Hub {#run-a-hub}

{{< tabs >}}
{{< tab name="Docker" selected=true >}}
1. Cree el administrador. Reemplace `alice`. El comando solicita una contraseña y muestra `Created administrator "alice"`:

   ```bash
   docker run --rm -it -v leapmux-hub:/home/leapmux \
     {{< container-image >}} \
     leapmux recover create-admin alice
   ```

2. Inicie el Hub con el mismo volumen:

   ```bash
   docker run -d --name leapmux-hub --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=hub \
     -v leapmux-hub:/home/leapmux \
     {{< container-image >}}
   ```
{{< /tab >}}

{{< tab name="Compose" >}}
1. Cree el archivo `compose.yaml`:

   ```yaml
   services:
     hub:
       image: {{< container-image >}}
       restart: unless-stopped
       stop_grace_period: 3m
       environment:
         LEAPMUX_MODE: hub
       ports:
         - "127.0.0.1:4327:4327"
       volumes:
         - leapmux-hub:/home/leapmux

   volumes:
     leapmux-hub:
   ```

2. Cree el administrador. Reemplace `alice`. El comando solicita una contraseña:

   ```bash
   docker compose run --rm hub leapmux recover create-admin alice
   ```

3. Inicie el Hub:

   ```bash
   docker compose up -d
   ```
{{< /tab >}}
{{< /tabs >}}

Después, abra `http://localhost:4327` en la misma máquina e inicie sesión. La dirección `127.0.0.1` de las opciones mantiene el puerto cerrado para otras máquinas. Para acceder al Hub desde ellas, coloque [un proxy inverso](/docs/self-hosting/reverse-proxy/) con HTTPS delante de él y conserve `127.0.0.1`. En ese caso, el Hub ve el proxy en [una dirección de la red de Docker](/docs/self-hosting/reverse-proxy/#other-setups), y usted debe marcar esa dirección como de confianza.

La opción `--stop-timeout 180` da a LeapMux tres minutos para guardar sus datos. De forma predeterminada, Docker fuerza la finalización de un contenedor después de 10 segundos.

## Añadir un agente de programación {#add-a-coding-agent}

Un Worker inicia los agentes que encuentra en su propio contenedor. Por eso, con las imágenes oficiales, el lanzador muestra “No agents available” (no hay agentes disponibles). Cree una imagen que añada su agente. Este `Dockerfile` añade Codex:

```dockerfile
FROM {{< container-image >}}
USER root
RUN apk add --no-cache nodejs npm && npm install -g @openai/codex
USER 1000:1000
```

```bash
docker build -t my-leapmux .
```

- Añada del mismo modo los compiladores y las herramientas de sus proyectos.
- Instale los programas en directorios del sistema, como hace aquí `npm install -g`. El volumen cubre la carpeta personal, por lo que una imagen nueva no puede actualizar un programa que esté en ella.
- Conserve la última línea. Así, LeapMux y sus agentes no se ejecutan como `root`.
- Un agente que no es compatible con Alpine Linux necesita `{{< container-image ubuntu >}}` y `apt-get`.

## Ejecutar un Hub y un Worker juntos {#run-a-hub-and-a-worker-together}

El modo `dev` ejecuta ambos en un solo contenedor, con cuentas e inicio de sesión. Use la imagen `my-leapmux` de la sección anterior.

1. Cree el administrador. En este modo, el Hub guarda sus datos en `dev/hub`:

   ```bash
   docker run --rm -it -v leapmux-dev:/home/leapmux my-leapmux \
     leapmux recover create-admin alice \
     --data-dir /home/leapmux/.local/share/leapmux/dev/hub
   ```

2. Inicie el contenedor:

   ```bash
   docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=dev \
     -v leapmux-dev:/home/leapmux \
     my-leapmux
   ```

3. Abra `http://localhost:4327` e inicie sesión. Abra una pestaña de terminal e inicie sesión allí en su agente, por ejemplo con `codex login --device-auth`. El volumen conserva este inicio de sesión.

En `dev`, cualquiera que pueda abrir la dirección puede crear una cuenta. Para impedirlo, desactive **Open sign-up** en **Preferences → Administration → Sign-Up & Access**.

No use el modo `solo` en un contenedor. Escucha en `127.0.0.1` dentro del contenedor, por lo que el puerto publicado no responde.

## Ejecutar un Worker {#run-a-worker}

Un Worker se conecta a su Hub, así que su contenedor no publica ningún puerto.

1. En LeapMux, haga clic en **+** en la sección **Workers**. Mantenga abierto el cuadro de diálogo, porque contiene la clave de registro.
2. Registre el Worker en un contenedor temporal. Copie la dirección y la clave del cuadro de diálogo:

   ```bash
   docker run --rm -v leapmux-worker:/home/leapmux my-leapmux \
     leapmux daemon worker register --hub https://hub.example.com \
     --registration-key <key> --name docker-1
   ```

3. Inicie el Worker con el mismo volumen:

   ```bash
   docker run -d --name leapmux-worker --restart unless-stopped --stop-timeout 180 \
     -e LEAPMUX_MODE=worker \
     -v leapmux-worker:/home/leapmux \
     my-leapmux
   ```

El Worker aparece en la sección **Workers** con un punto verde.

## Elegir una imagen {#choose-an-image}

| Imagen | Contenido |
| --- | --- |
| `{{< container-image >}}` | Alpine Linux con Git, Bash y Zsh |
| `{{< container-image ubuntu >}}` | Ubuntu con las mismas herramientas |
| `{{< container-image browser >}}` | Alpine Linux con un navegador, aproximadamente 1 GB más grande |
| `{{< container-image ubuntu-browser >}}` | Ubuntu con un navegador, aproximadamente 1 GB más grande |

- **Para las pestañas de navegador,** use en el Worker una imagen con navegador. Esta imagen ejecuta el navegador sin su sandbox (entorno aislado), porque el sandbox no funciona en un contenedor normal. En ese caso, una página maliciosa puede actuar como la cuenta `leapmux` dentro del contenedor. Consulte [Navegador en un Worker](/docs/self-hosting/worker-browser/).
- **`dev`** es la compilación más reciente de la rama de desarrollo. Cambia con frecuencia.
- **Las versiones estables** reciben además las etiquetas `latest`, `<version>` y `<major>`. Para otra imagen de la tabla, añada su sufijo, por ejemplo, `latest-ubuntu`. En producción, use la etiqueta `<version>`, para que una actualización ocurra solo cuando usted lo decida. Antes de la primera versión estable, solo existe `dev`.

## Configurar el contenedor {#configure-the-container}

La variable `LEAPMUX_MODE` es obligatoria. Su valor es `hub`, `worker` o `dev`. Todas las demás opciones y archivos son los mismos que en un host. Defina una opción de una de estas formas:

- **Como variable:** por ejemplo, `-e LEAPMUX_HUB_LOG_LEVEL=debug`. El prefijo es `LEAPMUX_HUB_` para `hub` y `dev`, y `LEAPMUX_WORKER_` para `worker`. Una variable no puede definir una opción de `storage`.
- **En el archivo de configuración:** por ejemplo, `/home/leapmux/.config/leapmux/hub/hub.yaml` en el volumen. Use el archivo para la dirección de una base de datos externa.

Para usar un archivo de configuración del host, añada esta opción a `docker run`:

```bash
-v "$PWD/hub.yaml:/home/leapmux/.config/leapmux/hub/hub.yaml:ro"
```

{{< callout type="warning" >}}
Con una base de datos externa, añada `--config /home/leapmux/.config/leapmux/hub/hub.yaml` a `create-admin`, y proporcione a ese contenedor el mismo archivo de configuración. Sin el archivo, el comando crea la cuenta en un archivo SQLite. Así, el Hub queda sin administrador, y la primera persona que lo abra pasa a serlo.
{{< /callout >}}

Conserve el volumen incluso con una base de datos externa, porque contiene el archivo `encryption.key`. Si prefiere varios volúmenes, monte uno en cada una de estas rutas:

| Ruta | Contiene |
| --- | --- |
| `/home/leapmux/.local/share/leapmux` | Bases de datos, claves de cifrado y la identidad de un Worker |
| `/home/leapmux/.local/state/leapmux` | Logs, registros incompletos de Workers y las claves de otros Workers |
| `/home/leapmux/.config/leapmux` | Archivos de configuración |
| `/home/leapmux/.cache/leapmux` | Descargas que LeapMux puede repetir |

El inicio de sesión de un agente está fuera de estas rutas, por ejemplo en `/home/leapmux/.codex`. Para un Worker, resulta más sencillo un único volumen en `/home/leapmux`.

## Trabajar con un contenedor en ejecución {#work-with-a-running-container}

```bash
docker logs -f leapmux-hub
docker exec leapmux-hub leapmux daemon hub status
docker stop leapmux-hub
docker start leapmux-hub
```

Detenga, inicie y reinicie LeapMux con Docker. Los comandos `leapmux daemon <mode> start`, `restart` y `enable` instalan un servicio del sistema operativo, y un contenedor no dispone de servicios.

Puede reiniciar un Worker en la aplicación con **Restart Worker…**. Esto no instala una imagen nueva. La página [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/) muestra cómo actualizar un contenedor y hacer una copia de seguridad.

Un programa como Kubernetes puede consultar `/livez` y `/readyz` en el puerto 4327. Consulte [Endpoints de comprobación de estado](/docs/self-hosting/configuration-reference/#health-endpoints). Defina `terminationGracePeriodSeconds: 180` para obtener los mismos tres minutos.

## Elegir el usuario del contenedor {#choose-the-user-of-the-container}

LeapMux se ejecuta con la cuenta `leapmux`, que tiene el UID 1000 y el GID 1000. Con volúmenes con nombre, no tiene que hacer nada.

Esto es importante cuando monta un directorio del host, como su código fuente. En ese caso, los agentes necesitan escribir archivos que le pertenecen. Tiene dos opciones:

- **Su directorio pertenece al UID 1000:** Móntelo. Este UID corresponde a la primera cuenta en la mayoría de las máquinas Linux. `id -u` muestra su UID.
- **Su directorio pertenece a otro UID:** Inicie el contenedor como `root` e indique a LeapMux los ID de su cuenta. LeapMux cambia a estos ID antes de iniciarse:

  ```bash
  docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
    --user root -e LEAPMUX_UID="$(id -u)" -e LEAPMUX_GID="$(id -g)" \
    -p 127.0.0.1:4327:4327 \
    -e LEAPMUX_MODE=dev \
    -v leapmux-dev:/home/leapmux \
    -v "$HOME/src:/home/leapmux/src" \
    my-leapmux
  ```

Con la segunda opción, respete estas reglas:

- **Use las mismas opciones en todos los contenedores del volumen,** también para `create-admin` y `register`.
- **Empiece con un volumen nuevo.** LeapMux vincula sus datos al UID que los creó, y los rechaza si se ejecuta con otro UID.
- **Añada `--user leapmux` a `docker exec`,** porque `docker exec` se ejecuta como `root` en este contenedor.
- **No use un sistema de archivos raíz de solo lectura.** LeapMux escribe los ID nuevos en `/etc/passwd` y `/etc/group`.
- **Elija un UID que la imagen no use.** Por ejemplo, 65534 pertenece a `nobody`.

No use `--user 1001:1001` ni otro UID por sí solo. La imagen no tiene ninguna cuenta para ese UID, por lo que LeapMux no encuentra una carpeta personal y el contenedor se detiene.

{{< callout type="warning" >}}
Con `--user root` y sin `LEAPMUX_UID` ni `LEAPMUX_GID`, LeapMux y todos los agentes se ejecutan como `root` en el contenedor. Pueden modificar todos los archivos de un directorio montado. Si un agente lo necesita realmente, monte el volumen en `/root`, porque entonces LeapMux guarda allí sus archivos.
{{< /callout >}}

## Restringir el contenedor {#restrict-the-container}

Algunas plataformas restringen los permisos de un contenedor. En ellas, LeapMux necesita más opciones. Si se aplican varias filas, combínelas:

| Si usa | Defina también |
| --- | --- |
| `--cap-drop ALL` | `--security-opt no-new-privileges`. En Kubernetes, es `allowPrivilegeEscalation: false`. |
| `--read-only` | `--tmpfs /run:exec,uid=1000,gid=1000` y `--tmpfs /tmp` |
| `--cap-drop ALL`, y `LEAPMUX_UID` o `LEAPMUX_GID` | `--cap-add` para `CHOWN`, `SETUID` y `SETGID`. Las imágenes de Ubuntu también necesitan `DAC_READ_SEARCH`. |
| `--cap-drop ALL`, y LeapMux se ejecuta como `root` | `--cap-add CHOWN` |

Las imágenes indican su usuario como un número, por lo que Kubernetes acepta `runAsNonRoot: true` sin `runAsUser`.

Si su propia imagen inicia LeapMux mediante un script, no use `#!/command/with-contenv` en él. Esta línea restablece `HOME` a `/root`, por lo que LeapMux no puede escribir sus archivos.

## Si algo sale mal {#if-something-goes-wrong}

Ejecute primero `docker logs <container>`. La página [Resolver problemas de servicios y contenedores](/docs/troubleshooting/services-and-containers/) explica los mensajes.

## Páginas relacionadas {#related}

- [Lista de comprobación para producción](/docs/self-hosting/production-checklist/): lo que necesita un Hub para varias personas.
- [Administrar los Workers](/docs/self-hosting/managing-workers/): el registro desde un script y los archivos de un Worker.
- [Configuración](/docs/self-hosting/configuration/): opciones, direcciones y bases de datos.
