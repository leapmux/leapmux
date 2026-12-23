---
title: "Resolver problemas de servicios y contenedores"
description: "Qué hacer si un servicio o contenedor de LeapMux no se inicia, no vuelve a iniciarse tras un reinicio o no responde. Busque el mensaje y siga los pasos."
type: docs
weight: 5
source_blob: bcd27c3ccf72c29341fe37c16e760c29428b1f55
---

Esta página le ayuda cuando LeapMux se ejecuta como servicio en segundo plano o en un contenedor y no se inicia, no se detiene o no es accesible. Para la aplicación de su equipo, consulte [Resolver problemas de LeapMux Desktop](/docs/troubleshooting/desktop-app/).

## Leer primero el motivo {#read-the-reason-first}

Ejecute este comando en la máquina del servicio, con la cuenta que ejecuta LeapMux. Sustituya `hub` por `solo`, `worker` o `dev` para otro [modo](/docs/self-hosting/run-modes/):

```bash
leapmux daemon hub status
```

Después de un fallo, la primera línea es `Hub: Failed`, y `Reason:` muestra el mensaje. Busque ese mensaje más abajo. Si inició LeapMux con `--config` o `--data-dir`, añada aquí la misma opción. Sin ella, el comando consulta otra instancia.

En el caso de un contenedor, lea su log:

```bash
docker logs <container>
```

## Un servicio no se inicia {#a-service-does-not-start}

### “Startup wait expired” {#startup-wait-expired}

LeapMux no estuvo listo en el plazo de un minuto. Es posible que el inicio aún continúe, por ejemplo mientras LeapMux actualiza una base de datos grande.

1. Ejecute `leapmux daemon hub status` hasta que muestre `ready` o un fallo.
2. Si la máquina es siempre así de lenta, amplíe el tiempo de espera la próxima vez: `leapmux daemon hub start --timeout 5m`.

### “login startup requires an active desktop session” o “Failed to connect to bus” {#login-startup-requires-an-active-desktop-session-or-failed-to-connect-to-bus}

Eligió el arranque al iniciar sesión en una máquina Linux, y su cuenta no tiene allí una sesión gráfica de escritorio. Un inicio de sesión por SSH no cuenta. Use el arranque con el sistema, que funciona también cuando nadie ha iniciado sesión:

```bash
leapmux daemon hub start --startup=boot
```

Si la cuenta tiene una sesión de escritorio, “Failed to connect to bus” aparece en un shell abierto con `sudo` o `su`. Inicie sesión directamente en la cuenta, por ejemplo con `ssh`, y vuelva a ejecutar el comando.

### “noninteractive setup requires” o “interactive prompts are disabled” {#noninteractive-setup-requires-or-interactive-prompts-are-disabled}

El primer inicio hace dos preguntas. Un script, un trabajo de CI o un agente de programación no puede responderlas. Indique las respuestas en el comando:

```bash
leapmux daemon worker start --startup=boot --yes
```

En macOS y Linux, el arranque con el sistema también necesita `sudo`. Un script puede usarlo solo si `sudo` no pide ninguna contraseña. No permita `sudo` sin contraseña para la cuenta de un Worker, porque entonces cualquier agente podría convertirse en `root`. Ejecute el comando con `ssh -t` y escriba la contraseña.

### “address already in use” {#address-already-in-use}

Otro programa usa el puerto 4327. A menudo se trata de una instancia de LeapMux que ya está en ejecución.

1. Localice el programa:
   - macOS y Linux: `sudo lsof -nP -iTCP:4327 -sTCP:LISTEN`
   - Windows: `netstat -ano | findstr 4327`
2. Si es LeapMux en otro modo, detenga la instancia que no necesita, por ejemplo con `leapmux down`. El servicio de esa instancia se inicia de nuevo en el próximo inicio de sesión o arranque del equipo. Para evitarlo, ejecute también `leapmux daemon solo disable`.
3. Si necesita ambos programas, asigne otro puerto a LeapMux en su [archivo de configuración](/docs/self-hosting/configuration/). Conserve la dirección delante del puerto. Sin ella, LeapMux escucha en todas las redes:

   ```yaml
   listen:
     - "127.0.0.1:4400"
   ```

4. Inicie de nuevo LeapMux. Si un proxy inverso apunta al Hub, cambie el puerto también allí.

En Docker, cambie solo el puerto del host: `-p 127.0.0.1:4400:4327`.

### “another Hub is already running” {#another-hub-is-already-running}

La base de datos admite solo un Hub a la vez. Tras un cierre inesperado o un corte de corriente, considera que el Hub anterior sigue en ejecución durante un máximo de 30 segundos.

1. Espere 30 segundos y vuelva a iniciar el Hub.
2. Si el mensaje vuelve a aparecer, un segundo Hub usa la misma base de datos. Localícelo y deténgalo.

### “the data directory is in use by another instance” {#the-data-directory-is-in-use-by-another-instance}

LeapMux ya se está ejecutando con estos archivos. En su propio equipo, LeapMux Desktop en modo Solo y `leapmux up` usan los mismos archivos. Salga de la aplicación antes de ejecutar `leapmux up`. La página [Resolver problemas de LeapMux Desktop](/docs/troubleshooting/desktop-app/) describe el caso inverso.

### “the data directory … belongs to …” {#the-data-directory--belongs-to-}

Cada directorio de datos pertenece a un solo modo y a una sola cuenta del sistema operativo. El mensaje tiene una de estas causas:

- **Usó otra cuenta,** por ejemplo `root` mediante `sudo`. Ejecute el comando con la cuenta que creó el directorio.
- **Usó otro modo,** por ejemplo `hub` con el directorio de `solo`. Asigne a cada modo su propio directorio con `--data-dir`.
- **Movió solo una parte de un directorio.** Para `solo` y `dev`, mantenga `hub/` y `worker/` juntos en su directorio superior.

Puede [mover un directorio completo](/docs/self-hosting/services/#move-the-data-directory) a otra ruta. Para usar los datos con otra cuenta, [restaure una copia de seguridad](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub).

### “The program of the service … does not exist any more” o “The service runs …, not …” {#the-program-of-the-service--does-not-exist-any-more-or-the-service-runs--not-}

El servicio recuerda la ruta completa de su programa, y usted ejecuta ahora otro, normalmente después de una actualización.

- **El programa guardado ya no existe:** Escriba `y`. A partir de entonces, el servicio ejecuta el programa que usó para este comando.
- **El programa guardado todavía existe:** El servicio sigue usándolo. Para cambiar de programa, detenga el servicio, ejecute el comando que muestra LeapMux y vuelva a iniciar el servicio.

Consulte [Cuando el programa tiene una ruta nueva](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path).

### “boot startup needs sudo” o “is not in the sudoers file” {#boot-startup-needs-sudo-or-is-not-in-the-sudoers-file}

El arranque con el sistema necesita `sudo` para instalar e iniciar el servicio, y su cuenta no puede usarlo. El propio `sudo` también puede mostrar “Sorry, user … may not run sudo”.

- **Una cuenta sin ese permiso:** Pida a un administrador que se lo conceda. En Debian y Ubuntu, `sudo usermod -aG sudo alice` añade la cuenta `alice`. Después, vuelva a iniciar sesión como `alice`.
- **La cuenta de un Hub a la que se le retiró este permiso a propósito,** como en [Alojar un Hub en su servidor](/docs/guides/host-a-hub/): No le devuelva el permiso. En su lugar, use otra cuenta para [reiniciar el equipo](/docs/self-hosting/services/#everyday-commands).

No ejecute `sudo leapmux`, porque entonces el servicio se ejecutaría como `root`.

### Windows rechaza la contraseña {#windows-refuses-the-password}

Windows conserva la contraseña que usted indicó para el servicio. Después de cambiar la contraseña de su cuenta, Windows ya no puede iniciar LeapMux. Indique la contraseña nueva:

```powershell
leapmux daemon worker stop
leapmux daemon worker enable
leapmux daemon worker start
```

`enable` pide la contraseña. Si Windows pide permiso para conceder a su cuenta un derecho de inicio de sesión, apruébelo.

### “The native definition is missing” o “differs from the saved configuration” {#the-native-definition-is-missing-or-differs-from-the-saved-configuration}

Otro programa, o un cambio manual, eliminó o modificó el servicio en el sistema operativo. Vuelva a instalarlo con estos comandos:

```bash
leapmux daemon hub stop
leapmux daemon hub enable
leapmux daemon hub start
```

## LeapMux no se ejecuta tras reiniciar el equipo o tras un cierre inesperado {#leapmux-does-not-run-after-a-reboot-or-a-crash}

1. Ejecute `leapmux daemon hub status` y lea estas líneas:
   - `Startup: Login` significa que LeapMux espera hasta que usted inicie sesión en el equipo. Cámbielo con `leapmux daemon hub restart --startup=boot`.
   - `Configured: false` significa que no hay ningún servicio instalado. Ejecute `leapmux daemon hub start`.
   - `Hub: Failed` significa que el inicio falló o que LeapMux se cerró de forma inesperada. El motivo aparece debajo.
2. Corrija la causa del fallo y ejecute `leapmux daemon hub start`.

LeapMux [no vuelve a iniciarse automáticamente](/docs/self-hosting/services/#after-a-crash) después de un cierre inesperado o de un inicio fallido.

## LeapMux rechaza un comando porque está en ejecución {#a-command-refuses-because-leapmux-runs}

`start` funciona solo cuando LeapMux está detenido. Para reiniciar una instancia en ejecución, use `leapmux daemon hub restart`. `disable` y `leapmux daemon worker deregister` también necesitan una instancia detenida, así que ejecute antes `stop`.

## “Shutdown could not be confirmed.” {#shutdown-could-not-be-confirmed}

LeapMux no se detuvo en el plazo de tres minutos. Es posible que el proceso de detención aún continúe.

1. Ejecute `leapmux daemon hub status`. Cuando muestre `Stopped`, vuelva a iniciar LeapMux.
2. Si sigue en ejecución, lea el final del log con `leapmux daemon hub logs` y ejecute `stop` una vez más.

## Otro equipo no puede abrir LeapMux {#another-computer-cannot-open-leapmux}

El navegador del otro equipo indica que se rechazó la conexión (“connection refused”), o espera sin recibir respuesta.

1. Compruebe que `leapmux daemon <mode> status` muestra `Running`.
2. Compruebe la dirección. El modo `solo` y todos los Hubs con `listen: 127.0.0.1:4327` responden únicamente en la misma máquina:
   - Para `solo`, [añada una dirección de red](/docs/machines/phone-and-other-devices/).
   - Para un Hub detrás de un proxy, abra en su lugar la dirección HTTPS del proxy.
3. Compruebe que el firewall de la máquina permite el tráfico por ese puerto.

## Un contenedor se detiene de inmediato {#a-container-stops-immediately}

### “LEAPMUX_MODE must be one of: hub, worker, dev, solo” {#leapmux_mode-must-be-one-of-hub-worker-dev-solo}

El contenedor no sabe qué debe ejecutar. Añada `-e LEAPMUX_MODE=hub` u otro modo. La página [Ejecutar en un contenedor](/docs/self-hosting/containers/) contiene los comandos completos.

### “The Worker is unregistered” {#the-worker-is-unregistered}

El volumen no contiene ningún registro de este Worker. O bien usted no lo registró, o bien el contenedor usa otro volumen. [Regístrelo](/docs/self-hosting/containers/#run-a-worker) con el mismo volumen y vuelva a iniciar el contenedor.

### “UID … cannot write …” {#uid--cannot-write-}

El contenedor se ejecuta con una cuenta distinta de la del propietario del directorio que indica el mensaje.

- **Un directorio de su host:** Inicie el contenedor con `--user root`, `LEAPMUX_UID` y `LEAPMUX_GID`, e indíquele los ID del propietario. Consulte [Elegir el usuario del contenedor](/docs/self-hosting/containers/#choose-the-user-of-the-container).
- **Un volumen que antes usó otro UID:** Use de nuevo ese UID o empiece con un volumen nuevo. Cambiar el propietario con `chown` no sirve, porque LeapMux vincula sus datos al UID que los creó.

Para un directorio vacío de su host existe una tercera opción: `sudo chown -R 1000:1000 <directory>`.

### “unable to setgid to root”, “Operation not permitted” o “Read-only file system” {#unable-to-setgid-to-root-operation-not-permitted-or-read-only-file-system}

Su plataforma retiró permisos que el contenedor necesita para iniciarse. La sección [Restringir el contenedor](/docs/self-hosting/containers/#restrict-the-container) enumera las opciones para cada caso.

## Un contenedor está en ejecución, pero no funciona {#a-container-runs-but-it-does-not-work}

### El puerto no responde {#the-port-does-not-answer}

El modo `solo` escucha únicamente dentro del contenedor. Use `LEAPMUX_MODE=dev` para tener un Hub y un Worker en un mismo contenedor. Si el modo es `hub` o `dev`, compruebe con `docker ps` que el puerto está publicado, por ejemplo `127.0.0.1:4327->4327/tcp`. Este ejemplo responde solo en la misma máquina.

### El lanzador muestra “No agents available” {#the-launcher-shows-no-agents-available}

Las imágenes oficiales no contienen ningún agente de programación. [Cree una imagen que añada uno](/docs/self-hosting/containers/#add-a-coding-agent).

### El Hub usa SQLite en lugar de mi base de datos {#the-hub-uses-sqlite-instead-of-my-database}

Una variable como `LEAPMUX_HUB_STORAGE_TYPE` no tiene ningún efecto. Defina las opciones de `storage` en el archivo de configuración `/home/leapmux/.config/leapmux/hub/hub.yaml`:

```yaml
storage:
  type: postgres
  postgres:
    dsn: "postgres://leapmux:<password>@db:5432/leapmux?sslmode=require"
```

### `docker exec` no puede acceder a LeapMux {#docker-exec-cannot-reach-leapmux}

Si el contenedor cambia de usuario con `LEAPMUX_UID`, `docker exec` se ejecuta como `root`, y LeapMux lo rechaza. Indique la cuenta en el comando:

```bash
docker exec --user leapmux <container> leapmux daemon worker status
```

### Las cuentas y los espacios de trabajo han desaparecido en el contenedor nuevo {#the-accounts-and-workspaces-are-gone-in-the-new-container}

El contenedor nuevo usa otro volumen, o ninguno. `docker inspect <container>` muestra el volumen bajo `Mounts`. Vuelva a iniciar el contenedor con el volumen antiguo en `/home/leapmux`.

## Páginas relacionadas {#related}

- [Ejecutar como servicio](/docs/self-hosting/services/): el arranque, los ajustes y los logs.
- [Resolver problemas de máquinas y red](/docs/troubleshooting/workers-and-network/): una máquina está sin conexión o un proxy causa problemas.
- [Resolver problemas de inicio de sesión y datos](/docs/troubleshooting/auth-and-data/): el Hub no se inicia después de una restauración o nadie puede iniciar sesión.
