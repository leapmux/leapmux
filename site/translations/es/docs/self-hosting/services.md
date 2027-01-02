---
title: "Ejecutar como servicio"
description: "Ejecute LeapMux en segundo plano en macOS, Linux o Windows: elija cuándo se inicia, consulte su estado y sus logs, cambie sus ajustes y traslade sus datos."
type: docs
weight: 3
source_blob: 2b4cc366d328ac6bdc740b5f65fffc40d9007e1c
---

`leapmux daemon <mode> start` instala LeapMux como servicio en segundo plano de su sistema operativo y lo inicia. Después puede cerrar la terminal, y LeapMux sigue en ejecución. Esta página muestra cómo iniciar, comprobar, modificar y trasladar un servicio de este tipo.

Los comandos son los mismos para todos los [modos](/docs/self-hosting/run-modes/): `solo`, `hub`, `worker` y `dev`. Los ejemplos usan `hub`. Para `solo`, `leapmux up` y `leapmux down` son formas abreviadas de `start` y `stop`. En un contenedor, no use estos comandos. Consulte [Ejecutar en un contenedor](/docs/self-hosting/containers/).

## Iniciar LeapMux {#start-leapmux}

{{< callout type="warning" >}}
No escriba `sudo` delante de `leapmux` ni trabaje como `root`. El servicio se ejecuta con la cuenta que lo inicia. Como `root`, todos los agentes y todas las terminales tienen todos los permisos en la máquina. LeapMux llama por sí mismo a `sudo` en los pasos que lo necesitan.
{{< /callout >}}

{{< callout type="warning" >}}
Cuando aprueba el arranque con el sistema, Windows concede a la cuenta seleccionada el derecho Iniciar sesión como servicio (**Log on as a service**). La cuenta conserva este derecho incluso después de eliminar el servicio.

Si aprueba el arranque con el sistema para otro usuario, Windows ejecuta la copia de LeapMux de ese usuario con todos los privilegios de administrador durante la instalación. Apruebe la solicitud solo si confía en ese usuario y en su copia de LeapMux.
{{< /callout >}}

1. Inicie sesión en el equipo con la cuenta a la que pertenece su código o su Hub.
2. Si se trata de un Worker, [regístrelo](/docs/machines/outbound-worker/) primero.
3. Inicie el modo:

   ```bash
   leapmux daemon hub start
   ```

4. Elija cuándo se inicia LeapMux. La sección siguiente compara las dos opciones. Presione `Enter` para la primera, o escriba `2`:

   ```text
   When should LeapMux start automatically?

     1. When you log in
        Runs as your account.
        Stops after your last applicable login session ends.

     2. When the computer starts
        Runs as your account even while you are logged out.

   Choose [1]:
   ```

   En un servidor Linux sin escritorio, `Enter` elige `2`, porque la primera opción no funciona allí.

5. LeapMux muestra el servicio que va a instalar, con la cuenta, el programa, el archivo de configuración y el directorio de datos. Escriba `y` para instalarlo. `Enter` por sí solo no cambia nada.

El comando espera hasta que LeapMux esté listo. Después muestra `Hub started.`, la dirección que debe abrir y los comandos para esta instancia.

Un Worker está listo antes de conectarse a su Hub. `leapmux daemon worker status` muestra la conexión en una línea aparte.

## Elegir el arranque al iniciar sesión o con el sistema {#choose-login-or-boot-startup}

| | Arranque al iniciar sesión | Arranque con el sistema |
| --- | --- | --- |
| Elíjalo para | Su propio equipo | Un servidor, o un equipo que trabaja sin que nadie haya iniciado sesión |
| Se inicia | Cuando usted inicia sesión en el equipo | Cuando arranca el equipo |
| Se detiene | Cuando termina su última sesión en el equipo | Cuando se apaga el equipo |
| `sudo` en macOS y Linux | Nunca | Para `start`, `restart`, `enable` y `disable` |
| En Linux | Necesita un escritorio gráfico. Una sesión iniciada por SSH no cuenta. | Funciona en cualquier máquina con systemd |

Para omitir la pregunta, indique la respuesta en el comando:

```bash
leapmux daemon hub start --startup=boot
```

Con el arranque al iniciar sesión, LeapMux sigue en ejecución cuando usted bloquea la pantalla o desconecta un escritorio remoto.

En Windows, si elige el arranque al iniciar sesión, LeapMux se ejecuta en esa sesión y se detiene cuando la cierra. No necesita una contraseña ni la aprobación de un administrador. El arranque con el sistema requiere la contraseña de su cuenta de Windows y la aprobación de un administrador. LeapMux entrega la contraseña a Windows y no la guarda.

### Permisos para un servicio {#permissions-for-a-service}

En un Mac, elija un único programa que ejecute el modo Solo cuando inicie sesión. Si macOS vuelve a abrir LeapMux Desktop y también inicia el servicio, solo uno de los dos puede usar el mismo directorio de datos.

En macOS, los comandos `enable` y `start` de los modos `worker`, `solo` y `dev` ofrecen [acceso total al disco (Full Disk Access) y, opcionalmente, Computer Use](/docs/getting-started/operating-system-permissions/#macos). Antes de que inicie sesión, macOS no puede mostrar una solicitud de permiso. Si sus agentes necesitan archivos protegidos, conceda acceso total al disco (Full Disk Access) a **LeapMux Service** antes del arranque con el sistema. Un ejecutable independiente, como el Worker que LeapMux copia por SSH, puede perder el acceso si una actualización cambia su ruta.

Para omitir un permiso, presione `Enter` mientras el comando espera su respuesta. El servicio sigue funcionando con los permisos que tiene. Con `--yes`, por SSH o sin una terminal, la configuración de permisos no abre ninguna ventana. Ejecute `leapmux daemon worker status` para ver qué permisos faltan. Sustituya `worker` por el modo que usa.

Si rechaza Computer Use, LeapMux no se lo vuelve a preguntar. Para activarlo, [use el comando local](/docs/workspace/computer-setup/#turn-computer-use-on). En Windows, elija el arranque al iniciar sesión para usar Computer Use. Si el servicio arranca con el sistema, no puede controlar su escritorio. Consulte los [permisos de Windows](/docs/getting-started/operating-system-permissions/#windows).

## Comandos habituales {#everyday-commands}

| Comando | Qué hace |
| --- | --- |
| `leapmux daemon hub status` | Muestra si LeapMux está en ejecución, la dirección y el motivo del último fallo |
| `leapmux daemon hub logs -f` | Muestra el log y sigue mostrando las líneas nuevas |
| `leapmux daemon hub restart` | Detiene LeapMux y vuelve a iniciarlo |
| `leapmux daemon hub stop` | Detiene LeapMux hasta el siguiente inicio de sesión o arranque del equipo |
| `leapmux daemon hub start` | Vuelve a iniciarlo ahora, con los mismos ajustes |
| `leapmux daemon hub enable` | Instala o repara el servicio sin iniciarlo |
| `leapmux daemon hub disable` | Elimina el servicio y borra sus opciones guardadas. Detenga LeapMux antes. |

En `solo`, `worker` y `dev`, al detener o reiniciar LeapMux finalizan todos los agentes, shells y comandos de esa máquina. Los agentes vuelven a iniciarse en el siguiente inicio de LeapMux, pero un turno interrumpido no continúa. Al detener un `hub` no finaliza ningún agente, porque los agentes se ejecutan en los Workers. La página [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/) contiene los detalles.

Use estos comandos en lugar de `systemctl`, `launchctl` o las herramientas de servicios de Windows. Esperan hasta que LeapMux esté listo o haya guardado sus datos. La [referencia de `leapmux daemon`](/docs/reference/commands/daemon/) enumera todas las opciones.

Cuando LeapMux arranca con el sistema, una cuenta que no puede usar `sudo` sí puede ejecutar `status`, `logs` y `stop`. En lugar de `start` y `restart`, reinicie el equipo con otra cuenta, por ejemplo con `sudo reboot`.

## Consultar el estado y los logs {#check-status-and-logs}

```bash
leapmux daemon hub status
```

La primera línea muestra el estado, como `Hub: Running` o `Hub: Failed`. `Full log:` indica el archivo del inicio actual. Un script puede usar `status --json` y el [código de salida](/docs/reference/cli-reference/): `0` cuando LeapMux está en ejecución, `8` cuando está detenido y `1` cuando falló.

```bash
leapmux daemon hub logs -n 200
```

`logs` muestra las últimas líneas del inicio actual, 100 de forma predeterminada. Cuando LeapMux no está en ejecución, muestra las del último inicio. Los logs anteriores están en `~/.local/state/leapmux/<mode>/logs/`, uno por cada inicio. LeapMux conserva el inicio actual y los diez anteriores. De cada inicio conserva como máximo 12 MiB, por lo que un Hub que lleva meses en ejecución pierde sus líneas más antiguas.

## Después de un cierre inesperado {#after-a-crash}

LeapMux no vuelve a iniciar un servicio cuando se cierra de forma inesperada ni cuando falla al iniciarse. El servicio permanece detenido hasta el siguiente inicio de sesión o arranque del equipo, o hasta que usted lo inicie. Por ejemplo, un Hub permanece detenido cuando su servidor PostgreSQL no está listo mientras arranca la máquina.

- Para un Hub que usan otras personas, haga que una herramienta de supervisión consulte [`/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints), e inicie usted mismo el Hub cuando la comprobación falle.
- Después de un corte de energía o de un cierre inesperado, la base de datos puede considerar que el Hub anterior sigue en ejecución durante un máximo de 30 segundos. Un inicio en ese tiempo falla con `another Hub is already running`. Esto también ocurre cuando la máquina vuelve a arrancar en menos de 30 segundos. Espere y ejecute `leapmux daemon hub start`.

Si necesita un reinicio automático, use [un contenedor](/docs/self-hosting/containers/) con una política de reinicio, o su propio supervisor de procesos. Para este fin, `leapmux daemon hub run` ejecuta LeapMux en primer plano, sin un servicio.

## Cambiar los ajustes de un servicio {#change-the-settings-of-a-service}

Escriba sus opciones en el [archivo de configuración](/docs/self-hosting/configuration/) y reinicie:

```bash
leapmux daemon hub restart
```

Un servicio también tiene ajustes propios. LeapMux los guarda en el primer inicio:

| Ajuste guardado | Cómo cambiarlo |
| --- | --- |
| Las opciones que indicó en `start` o `restart`, como `--listen` | Vuelva a indicar la opción: `leapmux daemon hub restart --listen 127.0.0.1:4400`. Las demás opciones se conservan. |
| El arranque al iniciar sesión o con el sistema | `leapmux daemon hub restart --startup=boot` |
| La ruta del programa `leapmux` | Ejecute `stop`, `enable` y `start` con el otro programa. Después de una actualización, [normalmente basta](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path) con un reinicio. |
| El `PATH` de su shell | Ejecute `stop`, `disable` y `start`. Así se borran también las opciones guardadas. |

- Una opción guardada prevalece sobre el archivo de configuración, también en el siguiente arranque. Se recomienda usar el archivo de configuración: así encontrará todas las opciones en un solo lugar.
- Cada valor nuevo de `--listen` reemplaza toda la lista guardada.
- LeapMux muestra cada cambio del servicio y pregunta antes de aplicarlo.

## Proporcionar variables de entorno al servicio {#give-the-service-environment-variables}

Un servicio no ve ninguna variable de su shell, excepto `PATH` y, si las ha definido, `XDG_STATE_HOME` y `XDG_DATA_HOME`. En los dos casos siguientes, no necesita ninguna otra variable:

- **Claves de API para los agentes:** Un Worker inicia los agentes a través de su shell de inicio de sesión. Por eso, un agente ve las variables del perfil de su shell, como `~/.zshrc` o `~/.bashrc`.
- **Opciones de LeapMux:** Use el archivo de configuración, no variables `LEAPMUX_`.

Para otras variables, como un proxy de red, escriba un archivo YAML con una cadena de texto para cada nombre:

```yaml
# /home/alice/.config/leapmux/worker/environment.yaml
HTTPS_PROXY: "http://proxy.example.com:3128"
```

Indique una vez la ruta absoluta del archivo. LeapMux guarda la ruta:

```bash
leapmux daemon worker restart --environment-file /home/alice/.config/leapmux/worker/environment.yaml
```

LeapMux lee el archivo en cada inicio, por lo que un cambio posterior requiere solo un reinicio. Si el archivo contiene un secreto, permita que solo su cuenta lo lea.

- `--environment-file=` sin ninguna ruta quita el archivo del servicio.
- Si añade `PATH` al archivo más adelante, vuelva a indicar la opción. De lo contrario, se sigue aplicando el `PATH` guardado.
- El archivo no puede cambiar la cuenta. No debe contener `HOME`, `USER`, `LOGNAME`, `UID`, `EUID` ni `SUDO_USER`, ni sus equivalentes en Windows, `USERNAME`, `USERPROFILE`, `HOMEDRIVE` y `HOMEPATH`.

## Usar los comandos en un script {#use-the-commands-in-a-script}

Un script no puede responder a las preguntas de `start`, así que indique las respuestas como opciones:

```bash
leapmux daemon worker start --startup=boot --yes
```

- `--yes` confirma la instalación del servicio. No puede proporcionar una contraseña para `sudo` ni para el arranque con el sistema en Windows. Una persona debe escribirla, por ejemplo a través de `ssh -t`.
- `--timeout` cambia cuánto espera un comando. De forma predeterminada, espera 1 minuto para `start`, 3 minutos para `stop`, 4 minutos para `restart` y 3 segundos para `status`. Pasado ese tiempo, es posible que LeapMux siga iniciándose o deteniéndose. Ejecute `status` antes de volver a intentarlo.
- El sistema operativo fuerza la finalización de LeapMux cuando su cierre tarda más de 3 minutos.

## Trasladar el directorio de datos {#move-the-data-directory}

Puede trasladar una instancia a otra ruta de la misma máquina, por ejemplo a un disco más grande. Para trasladarla a otra máquina, en cambio, [restaure una copia de seguridad](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub).

1. Detenga y elimine el servicio:

   ```bash
   leapmux daemon hub stop
   leapmux daemon hub disable
   ```

2. Traslade el directorio. El nuevo directorio superior debe pertenecer a su cuenta. No copie los datos: dos copias de un Worker usarían la misma identidad. Para `solo` y `dev`, traslade el directorio completo, con `hub/` y `worker/`.

   ```bash
   sudo install -d -m 0700 -o "$USER" /srv/leapmux
   mv ~/.local/share/leapmux/hub /srv/leapmux/hub
   ```

3. Escriba la ruta nueva en el archivo de configuración (en este ejemplo, `~/.config/leapmux/hub/hub.yaml`):

   ```yaml
   data_dir: /srv/leapmux/hub
   ```

4. Inicie el servicio. El comando vuelve a hacer sus preguntas, porque los ajustes guardados pertenecen a la ruta antigua:

   ```bash
   leapmux daemon hub start
   ```

Los logs no se trasladan. En el caso de un Worker, tampoco se trasladan las claves guardadas de sus otros Workers, por lo que confía en la siguiente clave que presente cada uno de ellos. Para conservar las claves antiguas, anote el directorio que está por encima de `logs/` en la línea `Full log:` antes y después del traslado. Detenga el Worker, copie el archivo `cross-worker-pins.json` del directorio antiguo al nuevo y vuelva a iniciar el Worker.

## Ejecutar varias instancias {#run-several-instances}

El directorio de datos identifica una instancia. Para ejecutar dos Hubs en una máquina, dé a cada uno su propio archivo de configuración, con sus propios `data_dir` y `listen`. Después, use el mismo `--config` en todos los comandos:

```bash
leapmux daemon hub start --config ~/.config/leapmux/hub/test.yaml
leapmux daemon hub status --config ~/.config/leapmux/hub/test.yaml
```

## Nombres de los servicios {#names-of-the-services}

Necesita estos nombres solo para encontrar un servicio en las herramientas de su sistema operativo. `<id>` tiene 16 caracteres, y `start` muestra el nombre completo después de `Definition:`.

| Sistema | Arranque al iniciar sesión | Arranque con el sistema |
| --- | --- | --- |
| macOS (launchd) | `com.leapmux.<mode>.<id>` en `~/Library/LaunchAgents/` | El mismo nombre en `/Library/LaunchDaemons/` |
| Linux (systemd) | `leapmux-<mode>-<id>.service` en `~/.config/systemd/user/` | El mismo nombre en `/etc/systemd/system/` |
| Windows | La tarea programada `leapmux-<mode>-<id>` | El servicio de Windows `leapmux-<mode>-<id>` |

## Si algo sale mal {#if-something-goes-wrong}

Ejecute primero `leapmux daemon <mode> status`. Muestra el motivo del último fallo. La página [Resolver problemas de servicios y contenedores](/docs/troubleshooting/services-and-containers/) explica los mensajes.

## Páginas relacionadas {#related}

- [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/): cómo instalar una versión nueva, guardar los datos o desinstalar LeapMux.
- [Sus máquinas (Workers)](/docs/machines/workers/): cómo detener o reiniciar un Worker desde la aplicación.
