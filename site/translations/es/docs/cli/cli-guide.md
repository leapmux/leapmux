---
title: "Usar la línea de comandos"
description: "Obtenga el comando leapmux, inicie sesión y controle agentes, terminales y archivos desde un shell. Elija destinos, lea la salida y vea qué rechaza un comando."
type: docs
weight: 1
source_blob: 0096dd35f17d705d463101d0f29fc4d5becf8c2f
---

El comando `leapmux` hace en un shell lo mismo que usted hace en la aplicación: inicia agentes, envía mensajes, abre terminales y muestra qué hace cada uno de ellos. `lmx` es su nombre corto.

## Obtener el comando {#get-the-command}

| Dónde quiere usarlo | Qué hacer |
| --- | --- |
| En una pestaña de LeapMux | Nada. El comando ya está disponible y con la sesión iniciada. |
| En su propia terminal, con LeapMux Desktop en macOS | Abra **Preferences → Developer Tools** y active **Terminal**. Consulte [Configurar las herramientas de desarrollo](/docs/cli/developer-tools/). |
| En su propia terminal, con LeapMux Desktop en Windows o instalado desde el paquete `.deb` | Nada. El instalador añadió el comando. |
| En cualquier otro equipo | [Instale el comando `leapmux`](/docs/getting-started/installation/). |

Para comprobar que su shell encuentra el comando, ejecute `leapmux --version`.

El `.AppImage` de LeapMux Desktop no contiene el comando, por lo que sus pestañas tampoco lo tienen. La página [Instalar LeapMux](/docs/getting-started/installation/) muestra qué hacer.

## Iniciar sesión {#sign-in}

No necesita iniciar sesión cuando usa una pestaña de LeapMux ni cuando LeapMux se ejecuta en el mismo equipo, es decir, en LeapMux Desktop en modo Solo o con `leapmux up`.

Para un Hub en otra máquina, inicie sesión una vez. Sustituya la dirección por la de su Hub:

```sh
leapmux auth login --hub https://hub.example.com
```

Se abre el navegador y le pide que apruebe el comando. En una máquina sin navegador, añada `--device-code`. El comando muestra una dirección y un código que puede abrir en otro dispositivo.

- **Cuánto dura:** El inicio de sesión se renueva cuando lo usa. Termina después de {{< duration refresh-token >}} sin uso y, como máximo, después de {{< duration absolute-cap >}}.
- **Qué permite:** Todo lo que usted puede hacer, excepto administrar el Hub y configurar las herramientas de desarrollo. Para permitir menos, enumere los permisos, por ejemplo, `--scope "file:read git:read"`. La página [Autorización de aplicaciones](/docs/self-hosting/app-authorization/) los explica todos.
- **Un inicio de sesión por cada Hub:** Un nuevo inicio de sesión en el mismo Hub pone fin al anterior. Para conservar ambos, asigne a la variable `LEAPMUX_CONTROL_CONFIG_DIR` una carpeta nueva en cada comando que use el segundo.
- **Varios Hubs:** `leapmux auth list` muestra sus inicios de sesión, `leapmux auth use <url>` selecciona el Hub predeterminado, y `leapmux auth logout` cierra una sesión.

Para un trabajo que se ejecuta sin su intervención, use un token. La página [Ejecutar agentes desde CI](/docs/guides/run-in-ci/) muestra cómo hacerlo.

## Ejecutar los primeros comandos {#run-your-first-commands}

Estos comandos inician un agente, le asignan una tarea y lo cierran. Ejecútelos en una pestaña de LeapMux o en su propia terminal en el equipo que ejecuta LeapMux. Empiece en la carpeta de un proyecto:

1. Muestre sus espacios de trabajo con sus pestañas:

   ```sh
   leapmux tree
   ```

   ```text
   Workspaces
   └─ workspace 9f3kQ2aB  "Shop"
      └─ tile 5c2e0b91
         ├─ 87a19d5f  agent  claude-code  idle  [main]  "Fix the login"
         └─ 4cbb3f34  terminal  ready  [main]  "Dev server"
   ```

   Los ocho caracteres que preceden a una pestaña son el comienzo de su ID.

2. Inicie un agente con un título:

   ```sh
   leapmux agent open --provider claude --title tests
   ```

   El agente se abre como una pestaña en la aplicación. En su propia terminal, añada `--workspace <title>` si tiene [más de un espacio de trabajo](#where-a-new-tab-opens).

3. Envíele un mensaje y espere la respuesta:

   ```sh
   leapmux agent send tests "Which test command does this project use?" --wait
   ```

   El comando muestra la última respuesta del agente. Si el agente necesita antes su aprobación, el comando se detiene con el código de salida 6. Responda al agente en la aplicación o con [`leapmux agent approve`](/docs/reference/commands/agents/#leapmux-agent-approve).

4. Cierre el agente. `--worktree keep` deja sus archivos y su rama como están:

   ```sh
   leapmux agent close tests --worktree keep
   ```

`leapmux <command> --help` explica cada comando con ejemplos, y la [Referencia de comandos](/docs/reference/commands/) contiene el mismo texto.

## Elegir un destino {#choose-a-target}

Un argumento como `<agent>`, `<terminal>`, `<workspace>` o `<worker>` acepta una de estas formas:

| Forma | Ejemplo | Selecciona |
| --- | --- | --- |
| ID o comienzo de un ID | `87a1` | El objeto con este ID. Use al menos 4 caracteres. |
| Título o nombre | `tests` | La pestaña, el espacio de trabajo o el Worker con este título o nombre. No se distingue entre mayúsculas y minúsculas. |
| `id:`, `title:` o `name:` | `name:build-box` | Solo un ID, el título exacto de una pestaña o de un espacio de trabajo, o el nombre exacto de un Worker. Use esta forma en un script. |
| `ssh:<host>` | `ssh:gpu-box` | Una máquina [por SSH](/docs/cli/remote-commands/#use-a-machine-over-ssh) |
| `self` | `self` | En una pestaña: la propia pestaña, o su tile, su espacio de trabajo o su Worker |
| `parent`, `children` | `children` | En la pestaña de un agente: el agente que lo inició o los agentes que él inició |

Cuando un título coincide con varias pestañas, el comando no cambia nada y las enumera. Use el ID o añada `--workspace <workspace>`.

### Dónde se abre una pestaña nueva {#where-a-new-tab-opens}

En una pestaña, un agente o una terminal nuevos se abren junto a ella, en la misma máquina y en la misma carpeta. En su propia terminal, indique al comando dónde debe abrirlos:

```sh
leapmux agent open --provider claude --workspace Shop --worker name:build-box --dir '~/src/shop'
```

- Puede omitir `--worker` cuando solo uno de sus Workers está en línea, y `--workspace` cuando tiene un solo espacio de trabajo.
- Puede omitir `--dir` cuando usa el LeapMux de este equipo y no indica `--worker`. En ese caso, la pestaña se abre en la carpeta actual de su shell.
- Escriba entre comillas cualquier ruta que empiece por `~`. Sin ellas, su shell sustituye `~` por su carpeta personal local, que es incorrecta en otra máquina.
- La aplicación cambia a la pestaña nueva cuando usted mismo escribe el comando. Un comando de un script o de un agente la abre en segundo plano. `--focus` y `--no-focus` cambian este comportamiento.

Para no repetir las mismas opciones en cada comando, guárdelas con `leapmux context use --worker build-box --workspace Shop`. `leapmux context show` muestra los valores guardados, y `leapmux context clear` los elimina. Un comando dentro de una pestaña usa en su lugar el espacio de trabajo y la máquina de la pestaña.

## Leer la salida {#read-the-output}

| Opción | Salida |
| --- | --- |
| Ninguna | Tablas y texto para personas |
| `-q` | Solo los ID, uno por línea |
| `--json` | Una línea `{"data": …}`, o `{"error": …}` después de un fallo |
| `--format ndjson` | JSON sin el `data` exterior, un objeto por línea |
| `--format tsv` | Columnas separadas por tabuladores |

Con `--json`, tanto el resultado como el error se escriben en la salida estándar. Este ejemplo muestra los títulos de todos los agentes que están trabajando:

```sh
leapmux agent list --json | jq -r '.data.agents[] | select(.state == "working") | .title'
```

Un script también puede usar el código de salida. La [Referencia de la CLI](/docs/reference/cli-reference/#exit-codes) enumera cada código e indica qué hacer.

## Qué rechaza un comando {#what-a-command-refuses}

Cinco comprobaciones protegen su trabajo frente a un comando equivocado. El mensaje de error indica qué opción debe añadir o qué comando debe ejecutar primero:

| Efecto del comando | Código de salida | Para ejecutarlo de todos modos |
| --- | --- | --- |
| Cerrar la pestaña, el tile, la ventana o el espacio de trabajo que lo ejecuta | 5 | `--allow-self` |
| Cerrar o reiniciar una pestaña que está trabajando | 5 | `--allow-busy` |
| Cerrar una pestaña anclada, sola o junto con su pestaña padre, su tile o su ventana | 1 | Ejecute primero `leapmux tab unpin <tab>` |
| Cerrar la última pestaña de un worktree, o de una rama con cambios que no existen en ningún otro lugar | 2 | `--worktree keep`, `push` o `discard` |
| Eliminar commits que no existen en ningún otro lugar, o un worktree con cambios sin confirmar | 5, o 2 con `--worktree discard` | `--force` |

- `keep` deja los archivos y la rama como están. `push` envía antes al repositorio remoto el último commit de la rama. No confirma sus cambios, que permanecen en los archivos. `discard` elimina el worktree y su rama. La página [Cerrar y eliminar worktrees](/docs/workspace/close-and-delete-worktrees/) explica la elección.
- `git branch delete`, `worktree remove` y `--worktree discard` muestran el ID del commit que tenía la rama eliminada y el comando que restaura la rama.
- Cuando cierra una pestaña, sus pestañas hijas se cierran con ella, también en otras máquinas. Un comando que también cierra pestañas hijas acepta solo `--worktree keep`.

En una pestaña, un comando que solo lee datos usa la propia pestaña cuando usted no indica un destino. Un comando que modifica un agente, una terminal, una pestaña, un tile o un espacio de trabajo siempre necesita un destino.

## Si algo sale mal {#if-something-goes-wrong}

Ejecute `leapmux doctor`. El comando comprueba los servicios locales, el Hub, su inicio de sesión y sus Workers.

- **“no Hub selected”:** El comando no sabe qué Hub debe usar. Añada `--hub <url>` o inicie sesión. La sección [Orden de selección del Hub](/docs/reference/cli-reference/#hub-resolution-order) enumera los lugares donde busca. En una pestaña, [algunos comandos](/docs/cli/inside-a-tab/#what-a-tab-cannot-do) necesitan que usted inicie sesión.
- **El comando no muestra el LeapMux de su propio equipo:** Una vez que usted inicia sesión en un Hub, el comando usa ese Hub. Para usar su propio equipo, ejecute el comando en una pestaña de ese equipo o cierre la sesión en el Hub con `leapmux auth logout`.
- **El comando rechaza la clave de un Worker:** [Compruebe la clave](/docs/machines/workers/#when-the-key-of-a-machine-changed) antes de aceptarla.
- **Un mensaje que empieza por `-` falla como opción desconocida:** Escriba `--` delante, como en `leapmux agent send tests -- "-v is the verbose flag"`.

## Páginas relacionadas {#related}

- [Configurar las herramientas de desarrollo](/docs/cli/developer-tools/): instale el comando, su autocompletado y las skills en cada máquina.
- [Esperar a agentes, terminales y eventos](/docs/cli/waits-and-events/): el siguiente paso para un script.
- [Acceder a un servicio de otra máquina](/docs/machines/tunnels/): abra un puerto de otra máquina con `leapmux tunnel`.
- [Referencia de la CLI](/docs/reference/cli-reference/): nombres cortos, códigos de salida, variables y archivos.
