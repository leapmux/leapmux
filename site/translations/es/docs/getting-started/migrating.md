---
title: "Migrar desde tmux u otra herramienta"
description: "Traslade sus agentes, shells y scripts de tmux a LeapMux en seis pasos, consulte sus tareas diarias de tmux y conserve sus worktrees de Orca, Herdr o Paseo."
type: docs
weight: 6
source_blob: e90725e157139f08c690d32c8be3e75a77738696
---

Esta página explica cómo trasladar a LeapMux el trabajo que hace en `tmux`, sesión por sesión. Puede mantener `tmux` abierto mientras lo hace. Si usa Orca, Herdr, cmux, T3 Code o Paseo, vaya a [Migrar desde otra herramienta](#move-from-another-tool).

## Antes de empezar {#before-you-start}

- Instale y abra LeapMux. La página [Inicio rápido](/docs/getting-started/quick-start/) muestra cómo hacerlo y explica las partes de la ventana.
- Averigüe qué sesiones de `tmux` tiene. `tmux ls` las muestra.

Estos son los términos que cambian:

| tmux | LeapMux |
| --- | --- |
| Sesión | Espacio de trabajo |
| Ventana | Pestaña |
| Panel | Tile, que contiene una o más pestañas |
| Servidor | La aplicación o el servicio de LeapMux, que mantiene en marcha sus agentes y shells |

Lo que más cambia es la forma de ver un agente. En `tmux` se ve la terminal del agente. En LeapMux se ve un chat con el diff de cada edición. LeapMux ofrece este chat para {{< agent-provider-count >}} [agentes compatibles](/agents/), y cualquier otro agente se ejecuta en una pestaña de terminal, como hasta ahora.

## Trasladar su trabajo {#move-your-work}

{{% steps %}}

### Abrir el lanzador {#open-the-launcher}

Presione `⌥⌘N` / `Ctrl+Alt+N`, o haga clic en **New Workspace** (**+**), junto a **Workspaces**, en la barra lateral izquierda. Se abre el lanzador, que es el formulario para abrir una pestaña. LeapMux crea un espacio de trabajo para la primera pestaña que abra allí.

### Finalizar el agente en tmux {#end-the-agent-in-tmux}

Deje que el agente termine su turno y, después, salga de él en `tmux`. El agente conserva la conversación en el disco. No ejecute una misma conversación en dos programas a la vez, porque eso puede dañarla.

### Continuar la conversación en LeapMux {#continue-the-conversation-in-leapmux}

1. En el lanzador, deje seleccionada la opción **Agent**. Debajo del campo de mensaje, seleccione el agente que usaba en `tmux`.
2. Haga clic en el botón de carpeta situado encima del campo de mensaje, seleccione la carpeta en la que ejecutaba el agente y haga clic en **Use Folder**.
3. Haga clic en **Options**.
4. Seleccione su conversación en **Resume an existing session**.
5. Escriba un mensaje como `What did we do last?` y haga clic en **Send**.

El agente responde a partir de la conversación anterior. Es posible que el chat empiece sin los mensajes antiguos, pero el agente los sigue recordando.

La barra lateral izquierda muestra el espacio de trabajo nuevo. Haga doble clic en su título y escriba el nombre de su sesión de `tmux`.

### Abrir sus shells {#open-your-shells}

En la barra de pestañas, haga clic en **New Terminal**, seleccione una carpeta y haga clic en **Open Terminal**. Se abre un shell en una pestaña nueva. Inicie allí su servidor o su visor de logs.

### Organizar los tiles {#arrange-the-tiles}

Haga clic en **Split Vertically**, a la derecha de la barra de pestañas, para obtener dos tiles uno junto al otro, o en **Split Horizontally** para obtener uno encima del otro. El tile nuevo está vacío. Haga clic con el botón derecho en una pestaña, seleccione **Move to Tile** y elija el tile vacío. También puede hacer clic en el tile y abrir en él una pestaña nueva.

### Cerrar la sesión anterior {#close-the-old-session}

Cuando todo se ejecute en LeapMux, cierre la sesión de `tmux`. Este comando detiene todos los programas que sigan ejecutándose en ella:

```bash
tmux kill-session -t <session>
```

{{% /steps %}}

Un servidor de `tmux` mantiene sus programas en marcha después de que usted se desconecte de la sesión (detach). Para obtener lo mismo con LeapMux, lea [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/) antes de cerrar la ventana por primera vez.

## Sus tareas diarias de tmux {#your-daily-tmux-tasks}

`prefix` es la tecla de prefijo de `tmux`, que es `Ctrl+B` de forma predeterminada. De cada atajo se indica primero la forma para macOS y después la de Windows y Linux. Los comandos se ejecutan en una pestaña de terminal de LeapMux, y `leapmux tree` muestra el ID de cada espacio de trabajo, tile y pestaña. Un comando está pensado para su propio programa de terminal, fuera de LeapMux: `leapmux terminal attach` muestra allí una terminal de LeapMux.

| Tarea | tmux | Aplicación LeapMux | Comando |
| --- | --- | --- | --- |
| Iniciar una sesión | `tmux new -s api` | `⌥⌘N` / `Ctrl+Alt+N` | `leapmux workspace create api` |
| Ver qué está en ejecución | `tmux ls` | La barra lateral izquierda | `leapmux tree` |
| Salir y dejarlo en marcha | `prefix d` | Cierre la ventana, después de leer [qué sigue en marcha](/docs/machines/keep-agents-running/) | `Ctrl+]` sale de `leapmux terminal attach` |
| Volver | `tmux attach -t api` | Abra LeapMux y haga clic en el espacio de trabajo | `leapmux terminal attach <terminal>` |
| Abrir una ventana con un shell | `prefix c` | `⌘T` / `Ctrl+T` | `leapmux terminal open` |
| Ir a la ventana siguiente | `prefix n` | `⌘]` / `Ctrl+]` | `leapmux tab reveal <tab>` |
| Dividir en dos paneles, uno junto al otro | `prefix %` | `⇧⌘\` / `Ctrl+Shift+\` | `leapmux tile split <tile>` |
| Dividir en dos paneles, uno encima del otro | `prefix "` | `⌘\` / `Ctrl+\` | `leapmux tile split <tile> --direction horizontal` |
| Cambiar el nombre de una ventana | `prefix ,` | Haga doble clic en la pestaña | `leapmux tab rename <tab> <title>` |
| Desplazarse hacia atrás | `prefix [` | Desplácese, o `⌥PageUp` / `Alt+PageUp` | `leapmux terminal read <terminal> --scrollback` |
| Cerrar un panel | `prefix x` | `⌘W` / `Ctrl+W` | `leapmux tab close <tab>` |
| Abrir un shell por un momento | `tmux display-popup` | ``⌃` `` / ``Ctrl+` `` | `leapmux terminal quake open` |
| Encontrar el panel que requiere su atención | Una marca de campana en la ventana | `⇧⌘A` / `Ctrl+Shift+A` | `leapmux tree --attention` |

Un navegador web reserva algunos de estos atajos para sí mismo, como el de abrir una pestaña nueva. La página [Atajos de teclado](/docs/preferences/keyboard-shortcuts/) los enumera todos y muestra cómo cambiarlos.

En una pestaña de terminal en Windows y Linux, `Ctrl+]` va a la pestaña siguiente, por lo que no sale de `leapmux terminal attach`. Si ejecuta ese comando en una pestaña de terminal, añada `--detach ctrl-b`. De este modo, `Ctrl+B` sale de él.

Algunas partes de `tmux` no tienen equivalente en LeapMux:

- LeapMux no tiene tecla de prefijo y no lee `.tmux.conf`.
- Un tile no tiene zoom. Presione `⇧⌘O` / `Ctrl+Shift+O` para mostrar una pestaña en una ventana flotante sobre los tiles.
- No puede escribir en varias terminales a la vez.

## Sustituir sus scripts {#replace-your-scripts}

Un script para `tmux` escribe en un panel, espera un tiempo y lee la pantalla. Un comando `leapmux` espera el resultado por sí mismo. Ejecute estos ejemplos en una pestaña de terminal de LeapMux, donde el comando está listo para usarse. La página [Usar la línea de comandos](/docs/cli/cli-guide/) explica cómo obtenerlo en otras terminales. El paquete `.AppImage` para Linux no incluye el comando `leapmux`, por lo que también debe [instalar el comando](/docs/getting-started/installation/#install-the-leapmux-command).

Este script de `tmux` ejecuta las pruebas en un panel y siempre espera 60 segundos:

```bash
tmux send-keys -t api 'make test; echo DONE' Enter
sleep 60
tmux capture-pane -p -t api
```

Así se hace lo mismo en LeapMux. El segundo comando finaliza cuando la terminal muestra `DONE`, y falla después de 10 minutos:

```bash
T=$(leapmux terminal open -q)
leapmux terminal run "$T" 'make test; echo DONE' --wait --regex '^DONE$' --timeout 10m
leapmux terminal read "$T" --scrollback
```

Un agente no necesita ninguna terminal. Sustituya `<agent>` por el título o el ID de su pestaña. El comando muestra la respuesta cuando el agente termina:

```bash
leapmux agent send <agent> 'Run the tests and fix the first failure' --wait
```

## Migrar desde otra herramienta {#move-from-another-tool}

Los worktrees de Orca, Herdr, cmux, T3 Code y Paseo son worktrees normales de Git. LeapMux puede abrirlos en el lugar donde están.

{{< callout type="warning" >}}
No elimine ni archive la tarea en la herramienta anterior antes de terminar. Si lo hace, Orca y Paseo eliminan su worktree, y Orca elimina además la rama.
{{< /callout >}}

1. Ejecute `git worktree list` en su repositorio. El comando muestra la carpeta de cada worktree.
2. Finalice el agente en la herramienta anterior.
3. En LeapMux, haga clic en **New Agent** en la barra de pestañas y seleccione la carpeta del worktree.
4. Haga clic en **Options** y busque la conversación en **Resume an existing session**. Aparece allí si el agente la guardó en su ubicación habitual. De lo contrario, inicie una conversación nueva.

Estos puntos varían según la herramienta:

- **Orca:** Un espacio de trabajo de Orca es un solo worktree. Un espacio de trabajo de LeapMux puede contener pestañas de varios worktrees y repositorios. LeapMux no ejecuta ningún script de preparación de `orca.yaml`, así que pida al agente que instale las dependencias.
- **Herdr:** Un espacio (space) o un espacio de trabajo (workspace) de Herdr pasa a ser un espacio de trabajo de LeapMux, y un panel pasa a ser un tile. Un agente pasa a ser un chat. Para conservar su interfaz de terminal, inícielo en una pestaña de terminal.
- **cmux:** Desactive primero “Clean Up Agent Worktrees” en los ajustes de cmux. Esa opción elimina los worktrees de los agentes que han terminado y está activada de forma predeterminada. En los scripts, `leapmux agent send --wait` sustituye a `cmux chat send`.
- **T3 Code:** Un hilo (thread) pasa a ser una pestaña de agente. LeapMux no ejecuta ningún script de preparación de `t3.json`.
- **Paseo:** Una sesión pasa a ser una pestaña de agente. LeapMux no ejecuta ningún hook de preparación de `paseo.json` ni copia ninguno de los archivos que enumera `.worktreeinclude`.

Las páginas de [Comparación](/compare/) describen cada herramienta en detalle e indican cuándo es la mejor opción.

## Dejar que lo haga su agente {#let-your-agent-do-it}

Pegue este prompt en el agente de programación que usa actualmente:

{{< copy-prompt label="Pedir a su agente de programación que planifique la migración" >}}
Lea https://leapmux.dev/agent-guide.md. Después, examine mis repositorios de Git, las CLI de agentes de programación que tengo instaladas y mis scripts de tmux o de worktrees. Recomiéndeme un tipo de instalación de LeapMux, ayúdeme a instalarlo y dígame cómo queda cada uno de mis scripts con el comando leapmux. No cambie nada antes de que yo lo apruebe.
{{< /copy-prompt >}}

## Siguientes pasos {#next-steps}

- [Ejecutar agentes en paralelo](/docs/guides/parallel-agents/): reparta una tarea entre varios agentes y worktrees.
- [Añadir una máquina por SSH](/docs/machines/ssh-hosts/): sustituya `ssh` y una sesión remota de `tmux`.
- [Atajos de teclado](/docs/preferences/keyboard-shortcuts/): aprenda los primeros atajos y cambie los demás.
