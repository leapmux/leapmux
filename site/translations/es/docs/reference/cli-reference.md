---
title: "Referencia de la CLI"
description: "Consulte lo común a todos los comandos de leapmux: nombres cortos, opciones globales, códigos de salida, selección del Hub, variables de entorno y archivos."
type: docs
weight: 1
source_blob: eb06dcf7f41f56d0bc77cb9f7e49a2f67bee67e5
---

Esta página reúne la información válida para todos los comandos de `leapmux`. Para conocer los argumentos y las opciones de un comando concreto, use la [Referencia de comandos](/docs/reference/commands/). Para aprender a usar el comando, empiece por [Usar la línea de comandos](/docs/cli/cli-guide/).

## Grupos de comandos principales y opciones globales {#top-level-command-groups-and-global-flags}

`leapmux --help` muestra los mismos grupos:

| Grupo | Comandos | Referencia |
|---|---|---|
| Daily Work | `tree`, `digest`, `search`, `show`, `workspace`, `section`, `tab`, `agent`, `artifact`, `terminal`, `browser`, `computer`, `events`, `notify`, `notification`, `usage`, `memory`, `role`, `automation` | [Espacios de trabajo y pestañas](/docs/reference/commands/workspaces-and-tabs/), [búsqueda](/docs/reference/commands/search/), [agentes](/docs/reference/commands/agents/), [artefactos](/docs/reference/commands/artifacts/), [terminales](/docs/reference/commands/terminals/), [navegador](/docs/reference/commands/browser/), [Computer](/docs/reference/commands/computer/), [eventos](/docs/reference/commands/workers-and-events/), [uso](/docs/reference/commands/usage/), [memoria compartida y roles](/docs/reference/commands/memory/), [automatizaciones](/docs/reference/commands/automations/) |
| Files & Git | `file`, `git`, `worktree` | [Git y archivos](/docs/reference/commands/git-and-files/) |
| Layout & Windows | `tile`, `window`, `layout` | [Disposición y ventanas](/docs/reference/commands/layout-and-windows/) |
| Fleet & Auth | `whoami`, `doctor`, `auth`, `context`, `settings`, `worker`, `ssh`, `tunnel`, `setup` | [Autenticación y sesión](/docs/reference/commands/auth-and-session/), [Workers](/docs/reference/commands/workers-and-events/), [herramientas de desarrollo](/docs/reference/commands/devtools/) |
| Admin & Recovery | `admin`, `rpc`, `recover` | [Administración](/docs/reference/commands/admin/), [rpc](/docs/reference/commands/auth-and-session/), [recover](/docs/reference/commands/recover/) |
| Meta | `guide`, `skill`, `version`, `commands`, `completion`, `help` | [Herramientas de desarrollo](/docs/reference/commands/devtools/) |
| Local Daemon | `daemon`, `up`, `down` | [Daemon](/docs/reference/commands/daemon/) |

`up` es la forma corta de `daemon solo start`, y `down`, la de `daemon solo stop`. `rpc` llama a un procedimiento del Hub o de un Worker que no tiene un comando propio. No realiza ninguna de las [comprobaciones de seguridad](/docs/cli/cli-guide/#what-a-command-refuses) de los demás comandos.

Un programa puede leer la misma información: `leapmux commands [prefix] --json` muestra cada comando con sus argumentos, opciones y ejemplos. `--compact` omite las descripciones, los ejemplos y las opciones que no son obligatorias. `leapmux guide` muestra una guía para agentes de programación.

### Opciones globales {#global-flags}

| Opción | Valor predeterminado | Qué hace |
|---|---|---|
| `--hub <url>` | Consulte [Orden de selección del Hub](#hub-resolution-order) | Usa este Hub |
| `--ssh <target>` | Ninguno | Usa esta máquina [por SSH](/docs/cli/remote-commands/): un host guardado, un host de `~/.ssh/config`, `user@host[:port]` o `ssh://…` |
| `--via-worker <worker>` | Lo elige el comando | Selecciona el Worker que ejecuta `ssh` |
| `--json` | Desactivada | Muestra una línea de JSON por cada resultado |
| `--format <format>` | `text` | `text`, `json`, `ndjson` o `tsv` |
| `-q`, `--quiet` | Desactivada | Muestra solo los ID, uno por línea |
| `--fields <names>` | Todos | Muestra solo estas columnas o campos, separados por comas |
| `--no-header` | Desactivada | Omite la línea de encabezado de una tabla |
| `-w`, `--wide` | Desactivada | Muestra los ID completos y los valores largos |
| `--color <when>` | `auto` | `auto`, `always` o `never` |
| `-v`, `--version` | | Muestra la versión del programa. Solo el propio `leapmux` admite esta opción. |

No combine `--quiet` con `--json` ni con `--format`. Unos pocos comandos rechazan algunas de estas opciones. La [Referencia de comandos](/docs/reference/commands/) los enumera.

`leapmux version` también muestra la versión del Hub y la del Worker.

### Nombres cortos {#short-names}

Estos nombres no cambian, por lo que un script puede usarlos. Un nombre que usted mismo abrevie, como `works` por `workspace`, puede coincidir con dos comandos en una versión posterior.

| Nombre corto | Comando |
|---|---|
| `lmx` | `leapmux` |
| `ag`, `term`, `br`, `cu` | `agent`, `terminal`, `browser`, `computer` |
| `ws`, `wt`, `wk`, `win` | `workspace`, `worktree`, `worker`, `window` |
| `ev`, `notif`, `tun`, `ctx` | `events`, `notification`, `tunnel`, `context` |
| `pref`, `prefs`, `skills` | `settings`, `settings`, `skill` |
| `overview`, `ps` | `tree` |
| `ls`, `mv`, `cat` | `list`, `move`, `read` |
| `rm` | `close`, `delete` o `remove`, el que tenga el grupo |
| `new` | `create` |
| `agent req`, `agent msg`, `agent q` | `agent requests`, `agent messages`, `agent queue` |
| `file grep`, `file find` | `file search`, `file glob` |
| `tunnel fwd`, `tunnel nc` | `tunnel forward`, `tunnel connect` |

### Duraciones {#durations}

Una opción como `--timeout` admite `ms`, `s`, `m` y `h`, por ejemplo, `90s` o `1h30m`. Los comandos `daemon` y los archivos de configuración también admiten `d` y `w`, y en ellos un número sin unidad significa segundos.

## Códigos de salida {#exit-codes}

Todos los comandos usan estos códigos de salida. Con `--json`, un comando fallido escribe `{"error": …}` en la salida estándar, con los campos `code`, `message`, `hints` y `retryable`.

| Código de salida | `code` en el error | Significado | Qué hacer |
|---|---|---|---|
| 0 | | Correcto | Continúe. |
| 1 | `invalid_argument`, `conflict`, `internal`, `version_mismatch` | El Hub, el Worker o una comprobación rechazó la solicitud, o algo falló allí. | Lea el mensaje. Con `conflict`, compruebe el estado actual. Un `--request-id` con un mensaje diferente también produce `conflict`. |
| 2 | `usage` | La línea de comandos es incorrecta, o falta una elección obligatoria. LeapMux no envió nada. | Corrija el comando. |
| 3 | `not_logged_in`, `permission_denied` | No hay un inicio de sesión válido, o falta un permiso | Vuelva a iniciar sesión, o use un token con más permisos. |
| 4 | `not_found`, `ambiguous_target` | No coincide ningún objeto, o coincide más de uno. | Use el ID. |
| 5 | `self_target_refused`, `tab_busy_refused` | El comando cerraría su propia pestaña o detendría un trabajo en curso. | Espere, o añada la opción que muestra el mensaje. |
| 5 | `agent_waiting` | El agente espera una respuesta, por lo que su mensaje no se envió. | Ejecute `leapmux agent requests`. |
| 5 | `browser_refused` | El Worker rechazó un comando `browser`. | Lea el motivo en el mensaje. |
| 5 | `computer_refused` | El Worker rechazó un comando `computer`. | Lea el motivo en el mensaje. |
| 5 | `conflict` | `git branch delete` o `worktree remove`: con la eliminación se perderían commits o cambios sin confirmar. | Conserve el trabajo, o revíselo y añada `--force`. |
| 5 | `conflict` | `file put` o `file get`: el destino ya existe. `worker exec`: el archivo de estado ya existe. `worktree preview` o `verify`: un checkout cambió, o falta `--allow-transfer`. `worktree overlap --fail-on conflict`: no pudo probar todas las fusiones. `worktree forget`: la ejecución puede seguir activa. | Elija otro archivo, o tome la decisión que pide el mensaje. |
| 6 | `timeout`, `not_found`, `conflict` o ningún error | Una espera terminó antes de que se cumpliera su condición. Con `not_found`, la pestaña se cerró o alguien eliminó el mensaje. Con `conflict`, ninguna respuesta coincidió con el esquema. | Revise el agente o la terminal. |
| 7 | `worker_offline`, `unavailable` | El Hub o el Worker no está disponible en este momento. `retryable` es `true`. | Vuelva a intentarlo más tarde. |
| 7 | | `worktree overlap`, `verify` o `cancel`: el resultado no abarca todos los checkouts o todas las máquinas. | Revise la cobertura en el resultado. |
| 8 | | Solo `daemon <mode> status`: el servicio está detenido. | |
| 130 | | Usted presionó `Ctrl+C`. En este caso, `leapmux events` termina con el código 0. | |

Dos comandos devuelven otros códigos:

- `worker exec` termina con el código del programa que ejecutó. Con `--json`, termina con el código 1 cuando el programa falló.
- `daemon <mode> status` termina con el código 0 cuando el servicio está en ejecución, incluso cuando un Worker no tiene conexión con su Hub en ese momento. Termina con el código 1 cuando el servicio falló o no responde.

Un comando `browser` también termina con el código 7 mientras el Worker descarga su navegador, y cuando el Worker no tiene ningún navegador que funcione.

## Orden de selección del Hub {#hub-resolution-order}

Un comando usa la primera de estas fuentes que exista:

| Orden | Fuente | Notas |
|---|---|---|
| 1 | `--hub <url>` | También en una pestaña. Allí, `browser`, `computer`, `artifact publish`, `artifact revise`, `artifact group publish`, `artifact group revise` con archivos o un manifiesto y `artifact group create` rechazan esta opción, y `admin` no se ejecuta en una pestaña. |
| 2 | La pestaña | `LEAPMUX_CONTROL_SOCK` conecta un comando de una pestaña con su Worker. |
| 3 | `LEAPMUX_HUB` | |
| 4 | El Hub guardado | Se guarda con `leapmux context use --hub <url>` o `leapmux auth use <url>`. |
| 5 | El único inicio de sesión | Se usa cuando este equipo tiene exactamente un inicio de sesión guardado. |
| 6 | LeapMux en este equipo | Se usa solo cuando no hay ningún inicio de sesión guardado. El comando busca una instancia en ejecución: primero de `solo`, luego de `dev` y, por último, de `hub`. |

La última fuente está desactivada cuando `LEAPMUX_CONTROL_CONFIG_DIR` o `LEAPMUX_CONTROL_STATE_DIR` está definida.

Si no existe ninguna de estas fuentes, el comando falla con el mensaje “no Hub selected”. En ese caso, con `--ssh`, muchos comandos [funcionan sin un Hub](/docs/cli/remote-commands/#without-a-hub).

## Orden de selección del Worker {#worker-resolution-order}

Un comando que se ejecuta en un Worker usa el primero de estos valores:

1. El argumento `<worker>`, `--worker` o `--ssh`
2. `LEAPMUX_SSH`
3. El Worker de la pestaña
4. La máquina que guardó con `leapmux context use --ssh <host>` o `leapmux context use --worker <worker>`
5. Su único Worker en línea

`file put` y `file get` siempre necesitan `--worker` o `--ssh`. En el caso de `leapmux agent open --role <role>`, si se trata de un rol de cuenta en el que todos sus agentes permiten solo un Worker exacto y no se indica ni `--worker` ni `--ssh`, el comando usa ese Worker (los roles de repositorio no cambian el Worker seleccionado). Sin `--worker` ni `--ssh`, `agent search`, `usage` y los [comandos de búsqueda de artefactos o grupos](/docs/workspace/artifacts/#read-from-another-worker) buscan en todos sus Workers en línea.

## Servicios locales {#local-services}

`leapmux daemon <mode>` controla LeapMux en este equipo. El modo es `solo`, `hub`, `worker` o `dev`. La página [Modos de ejecución](/docs/self-hosting/run-modes/) los compara, y la página [Ejecutar como servicio](/docs/self-hosting/services/) explica los pasos. Los [comandos daemon](/docs/reference/commands/daemon/) y los [comandos recover](/docs/reference/commands/recover/) tienen páginas con todas las opciones.

| Comando | Qué hace |
|---|---|
| `daemon <mode> start` | Instala el servicio si no existe, lo inicia y espera hasta que esté listo |
| `daemon <mode> stop` | Detiene el servicio y espera hasta que se haya detenido |
| `daemon <mode> restart` | Lo detiene y vuelve a iniciarlo como servicio |
| `daemon <mode> status` | Muestra el estado, la dirección y el último fallo |
| `daemon <mode> logs` | Muestra el log del último inicio. `-f` sigue mostrando las líneas nuevas. |
| `daemon <mode> enable` | Instala el servicio para que se inicie al iniciar sesión en el sistema o con el arranque del equipo, y no lo inicia en ese momento |
| `daemon <mode> disable` | Elimina el servicio. Deténgalo primero. |
| `daemon <mode> run` | Se ejecuta en primer plano sin un servicio, para un contenedor |
| `daemon worker register` | Registra este equipo como Worker y no lo inicia |
| `daemon worker deregister` | Elimina el registro del Worker detenido de este equipo |
| `daemon worker cross-worker-pins` | Enumera y elimina las claves de otros Workers que guardó este Worker |
| `daemon worker browser` | Instala y comprueba el navegador para las pestañas de navegador |
| `daemon worker computer` | Instala y comprueba el programa para las [pestañas de Computer](/docs/workspace/computer-setup/), y activa o desactiva Computer Use |

### `status --json` {#status---json}

`leapmux daemon <mode> status --json` muestra una línea `{"data": <report>}`. Un valor que no está disponible es `null`.

| Campo | Valor |
|---|---|
| `instance_id`, `mode` | Texto |
| `execution` | `service` o `foreground` |
| `startup` | `login` o `boot` |
| `configured` | `true` cuando el servicio coincide con sus ajustes guardados |
| `process` | `state`, `pid` y `started_at`. El estado es `starting`, `running`, `stopping`, `stopped`, `failed` o `unresponsive`. |
| `readiness` | `starting`, `ready`, `ready_for_setup` o `failed` |
| `url` | La dirección que se abre en un navegador. `null` para un Worker, para un servicio detenido y cuando no hay una dirección TCP |
| `registration` | `state`, `worker_id` y `hub_url`. El estado es `not_applicable`, `unregistered`, `pending`, `registered` o `invalid`. |
| `worker_key_sha256` | El [resumen criptográfico de la clave](/docs/machines/workers/#when-the-key-of-a-machine-changed) del Worker, también para el Worker de los modos `solo` y `dev` |
| `connection` | `state` y `last_error`. El estado es `not_applicable`, `pending_setup`, `connecting`, `connected` o `disconnected`. |
| `attempt` | El último inicio: `id`, `started_at`, `ended_at`, `exit_code`, `error` y `log_path` |
| `diagnostics` | Una lista de fragmentos del log, cada uno con `kind`, `title`, `body` y `source` |

### Tres comandos que anulan el registro de un Worker {#three-commands-that-deregister-a-worker}

| Comando | Qué Worker | Dónde se ejecuta |
|---|---|---|
| `leapmux daemon worker deregister` | El Worker de este equipo | En ese equipo, después de detener el Worker. También elimina las credenciales guardadas y conserva las conversaciones. |
| `leapmux worker deregister <worker>` | Uno de sus Workers | En cualquier lugar, con su propio inicio de sesión |
| `leapmux admin worker deregister <worker>` | El Worker de cualquier usuario | Fuera de una pestaña, como administrador |

## Variables de entorno {#environment-variables}

### Variables que usted define para un comando {#variables-that-you-set-for-a-command}

| Variable | Qué hace |
|---|---|
| `LEAPMUX_HUB` | El Hub, cuando no se indica `--hub` y el comando no se ejecuta en una pestaña |
| `LEAPMUX_SSH` | La máquina SSH, cuando no se indica `--ssh` ni `--worker` |
| `LEAPMUX_CONTROL_CONFIG_DIR` | La carpeta de [todos los archivos del comando](#files-of-the-leapmux-command): los valores predeterminados guardados, los inicios de sesión y las claves |
| `LEAPMUX_CONTROL_STATE_DIR` | La carpeta que contiene solo los inicios de sesión y las claves |
| `LEAPMUX_CONTROL_NO_PROMPT` | Con cualquier valor, el comando nunca hace una pregunta ni muestra una animación de progreso. Falla cuando necesita una respuesta. Una pestaña de agente y `CI=true` tienen el mismo efecto. |
| `LEAPMUX_FOCUS_NEW` | `1` muestra cada pestaña nueva de inmediato, y `0` la abre en segundo plano. `--focus` y `--no-focus` tienen prioridad. |
| `LEAPMUX_NO_CONTROL_HANDOFF` | Con cualquier valor, el `leapmux` que se ejecuta en una pestaña procesa por sí mismo cada comando. Sin esta variable, una versión distinta transfiere el comando a la versión de la pestaña. |
| `NO_COLOR`, `CLICOLOR_FORCE` | Desactivan o activan los colores cuando `--color` es `auto` |
| `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR` | Cambian la ubicación de las [carpetas de LeapMux](#files-and-directories). Cada valor debe ser una ruta completa. |
| `LEAPMUX_RUNTIME_DIR` | La carpeta de los sockets. Defina una ruta corta cuando LeapMux indique que la ruta de un socket es demasiado larga. |

**Para separar un script del inicio de sesión de usted, defina solo `LEAPMUX_CONTROL_CONFIG_DIR`, con una carpeta nueva.** `LEAPMUX_CONTROL_STATE_DIR` no es suficiente: en ese caso, el comando sigue leyendo el archivo `context.json` de usted. Si guardó un Hub en ese archivo, el comando usa ese Hub, y no el del nuevo inicio de sesión.

### Variables en una pestaña {#variables-in-a-tab}

LeapMux define estas variables en cada agente y en cada terminal. Puede leerlas, pero no las defina.

| Variable | Dónde se define | Valor |
|---|---|---|
| `LEAPMUX_DIR` | Todos | [La carpeta para archivos temporales](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir) |
| `LEAPMUX_CONTROL_SOCK` | Todos | El socket al que se conecta `leapmux` |
| `LEAPMUX_CONTROL_TOKEN` | Todos | La credencial de esta pestaña |
| `LEAPMUX_CONTROL_USER_ID` | Todos | Su ID de usuario |
| `LEAPMUX_CONTROL_WORKER_ID` | Todos | El Worker de la pestaña |
| `LEAPMUX_CONTROL_CLI` | Todos, excepto con el `.AppImage` | La ruta completa del `leapmux` que corresponde al Worker |
| `LEAPMUX_CONTROL_WORKING_DIR` | Todos | La carpeta en la que se inició la pestaña |
| `LEAPMUX_CONTROL_TAB_ID`, `LEAPMUX_CONTROL_TAB_TYPE` | Todos, excepto las terminales Quake | El ID de la pestaña, y `agent` o `terminal` |
| `LEAPMUX_CONTROL_TERMINAL_ID` | Terminales | El ID de la terminal |
| `LEAPMUX_CONTROL_AGENT_PROVIDER` | Agentes | El agente, que también es el valor predeterminado de `--provider` |

Una pestaña nunca recibe los valores de la pestaña que la abrió.

### Variables de un Worker {#variables-of-a-worker}

Un Worker lee estas variables al iniciarse. La página [Ejecutar como servicio](/docs/self-hosting/services/) muestra cómo definir variables para un servicio.

| Variable | Qué hace |
|---|---|
| `LEAPMUX_DEFAULT_SHELL`, `LEAPMUX_SHELLS` | Seleccionan los [shells de las pestañas de terminal](/docs/workspace/terminals/) |
| `LEAPMUX_<AGENT>_DEFAULT_MODEL` | El modelo de un agente nuevo cuando usted no elige ninguno. `<AGENT>` es `CLAUDE`, `CODEX`, `COPILOT`, `ANTIGRAVITY`, `GROK`, `MUSE`, `DEVIN`, `OPENCODE`, `COMMANDCODE`, `PI`, `OHMYPI`, `HERMES`, `ZCODE`, `QODER` o `DEEPSEEK_HARNESS`. |
| `LEAPMUX_<AGENT>_DEFAULT_EFFORT` | El nivel de esfuerzo de un agente nuevo cuando usted no elige ninguno, para los mismos agentes. En Claude Code, funciona solo cuando usted también define o elige un modelo. |
| `LEAPMUX_ZCODE_SCRIPT`, `LEAPMUX_ZCODE_NODE` | La ruta de `zcode.cjs` y el Node.js que lo ejecuta, cuando LeapMux no encuentra ZCode |
| `LEAPMUX_WORKTREE_GH_CONFIG_DIR` | La ruta completa de una carpeta con un inicio de sesión de la CLI de GitHub. `leapmux worktree inspect --verbose` lo usa para leer los pull requests y sus comprobaciones. El Worker no usa ningún otro inicio de sesión de GitHub para esto. |

El programa que ejecuta `ssh`, que es un Worker o el comando `leapmux`, también lee estas variables:

| Variable | Qué hace |
|---|---|
| `LEAPMUX_SSH_CONFIG` | Otro archivo en lugar de `~/.ssh/config` |
| `LEAPMUX_SSH_KNOWN_HOSTS` | Otro archivo para las claves de host conocidas |
| `LEAPMUX_SSH_WORKER_BINARY` | Un programa `leapmux` de este equipo que se copia en la máquina SSH |
| `LEAPMUX_RELEASES_URL` | La dirección HTTPS de los archivos de las versiones publicadas. El valor predeterminado es `https://leapmux.dev/releases`. |
| `LEAPMUX_CHANNEL` | `default`, `stable` o `prerelease`. Una compilación de desarrollo usa `prerelease`, y una versión publicada usa `default`. |

La mayoría de las opciones de un Hub o de un Worker también tienen una variable que empieza por `LEAPMUX_HUB_` o `LEAPMUX_WORKER_`. Una opción con un punto en el nombre, como `storage.type`, no tiene ninguna. La página [Referencia de configuración](/docs/self-hosting/configuration-reference/) enumera todas las opciones. Un contenedor también lee [`LEAPMUX_MODE`](/docs/self-hosting/containers/).

## Archivos y directorios {#files-and-directories}

Para su cuenta del sistema operativo, LeapMux guarda sus propios archivos dentro de cinco carpetas:

| Carpeta | macOS y Linux | Windows | Variable `XDG_*` |
|---|---|---|---|
| Configuración | `~/.config/leapmux` | `%APPDATA%\leapmux` | `$XDG_CONFIG_HOME/leapmux` |
| Datos | `~/.local/share/leapmux` | `%LOCALAPPDATA%\leapmux\data` | `$XDG_DATA_HOME/leapmux` |
| Estado | `~/.local/state/leapmux` | `%LOCALAPPDATA%\leapmux\state` | `$XDG_STATE_HOME/leapmux` |
| Caché | `~/.cache/leapmux` | `%LOCALAPPDATA%\leapmux\cache` | `$XDG_CACHE_HOME/leapmux` |
| Ejecución | `/tmp/leapmux-<uid>` | Una carpeta dentro de la carpeta temporal | `$XDG_RUNTIME_DIR/leapmux` |

### Archivos de un Hub y de un Worker {#files-of-a-hub-and-a-worker}

`<mode>` es `solo`, `hub`, `worker` o `dev`. `<data>` es la carpeta de datos del modo. En `solo` y `dev`, tanto la carpeta de datos como la de estado contienen una carpeta `hub` y una carpeta `worker` con los archivos de estos dos componentes.

| Archivo | Qué contiene |
|---|---|
| `<config>/<mode>/<mode>.yaml` | Sus opciones. LeapMux también funciona sin este archivo. |
| `<data>/` | De forma predeterminada, la carpeta `<mode>` dentro de la carpeta de datos de su cuenta. `--data-dir` selecciona otra. |
| `<data>/hub.db` | La base de datos de un Hub con SQLite |
| `<data>/encryption.key` | El archivo de claves de un Hub. Manténgalo en secreto. |
| `<data>/worker.db` | Las conversaciones, las colas y las terminales de un Worker, los títulos de todos los espacios de trabajo de usted y la memoria compartida |
| `<data>/credentials.json` | El registro de un Worker, con sus claves privadas. Manténgalo en secreto. |
| `<data>/lifecycle/` | Los bloqueos y el estado del servicio en ejecución. No edite esta carpeta. |
| `<state>/<mode>/service.yaml` | Los ajustes guardados del servicio |
| `<state>/<mode>/logs/` | Los logs del inicio actual y de los diez anteriores |
| `<state>/<mode>/pending-registration.json` | Un registro que no se ha completado, con claves privadas. LeapMux lo elimina cuando el registro se completa correctamente o cuando el Hub rechaza el registro. |
| `<state>/<mode>/cross-worker-pins.json` | Las claves de otros Workers en los que confía este Worker |
| `<state>/worker-directories/` | Archivos que indican dónde está el directorio de datos de cada Worker de este equipo. Con ellos, `leapmux daemon worker computer` encuentra los Workers. |
| `<data>/hub.db.setup.lock`, `<data>/worker.db.setup.lock` | Archivos vacíos. Con ellos, solo un programa a la vez crea o actualiza la base de datos. |
| `<runtime>/…/hub.sock`, `endpoints.json` | El socket local de un servicio en ejecución y sus direcciones |

Cuando selecciona una carpeta de datos situada fuera de la carpeta de datos de su cuenta, el estado está en `<state>/instances/<id>/`. Un script debe leer el estado con `status --json`, y no en estos archivos.

En el modo Solo, LeapMux Desktop usa los archivos del modo `solo`, pero escribe [sus propios logs](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) en `<state>/desktop/logs/`.

### Archivos del comando `leapmux` {#files-of-the-leapmux-command}

| Archivo | Qué contiene |
|---|---|
| `<config>/control/context.json` | Los valores que guarda `leapmux context use` |
| `<config>/control/ssh-hosts.json` | Las máquinas SSH que conecta el propio comando |
| `<state>/control/credentials/<hub>.json` | Su inicio de sesión en un Hub. Manténgalo en secreto. |
| `<state>/control/<hub>/pins.json` | Las claves de los Workers en los que confía el comando |

`LEAPMUX_CONTROL_CONFIG_DIR` reemplaza ambas carpetas, `<config>/control` y `<state>/control`. `LEAPMUX_CONTROL_STATE_DIR` reemplaza solo `<state>/control`, incluso cuando define ambas variables.

### Descargas {#downloads}

`<cache>/browser/chrome/` contiene el navegador para las pestañas de navegador, y `<cache>/ssh-binaries/` contiene programas para las máquinas SSH. Puede eliminar ambas carpetas. LeapMux vuelve a descargar su contenido.

`<cache>/computer/` contiene el programa para las pestañas de Computer. Si lo elimina, vuelva a instalarlo con `leapmux daemon worker computer install`.

Para hacer una copia de seguridad, consulte [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/).

## Páginas relacionadas {#related}

- [Referencia de comandos](/docs/reference/commands/): los argumentos y las opciones de cada comando.
- [Referencia de configuración](/docs/self-hosting/configuration-reference/): las opciones de un Hub y de un Worker.
- [Esperar a agentes, terminales y eventos](/docs/cli/waits-and-events/): use los códigos de salida en un script.
