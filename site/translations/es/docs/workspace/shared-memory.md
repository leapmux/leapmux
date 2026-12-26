---
title: "Memoria compartida y roles"
description: "Dé una misma memoria a los agentes de todos los proveedores: guarde datos, decida qué pueden añadir los agentes, asigne roles e importe las notas que ya tiene."
type: docs
weight: 5
source_blob: df5b25b065d402a5876950c7833114af622b6652
---

La memoria compartida contiene datos e instrucciones que leen todos los agentes en LeapMux, sea cual sea su proveedor. Esta página muestra cómo activarla, cómo trabajar con sus entradas y dónde las guarda LeapMux.

Una **entrada** es un dato concreto, como “La base de datos de pruebas necesita el puerto 5433”. Los agentes guardan la mayoría de las entradas, y usted puede añadir las suyas. Las **instrucciones** son las reglas que solo usted escribe, como “No enviar nunca commits a main”.

## Activar la memoria compartida {#turn-the-shared-memory-on}

En una cuenta nueva, la memoria compartida está desactivada.

1. Abra **Preferences → Memory**.
2. Active **Shared memory** (memoria compartida).

El texto del interruptor explica qué cambia:

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, GitHub Copilot, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. (Los agentes que inicia LeapMux comparten una misma memoria. Mientras está activada, Claude Code, Codex, GitHub Copilot y Muse Code se inician en LeapMux sin sus propias memorias. Fuera de LeapMux, nada cambia. En un agente que ya está en ejecución, el cambio de su propia memoria se aplica en el siguiente inicio).

Los demás agentes conservan sus ajustes. Por ejemplo, si activó la memoria de Grok Build o de Oh My Pi, esta sigue activada también en LeapMux.

Si más adelante desactiva la memoria compartida, LeapMux conserva las entradas.

{{< screenshot src="memory-preferences" alt="La sección Memory con el interruptor Shared memory, la elección entre Smart y Bypass, la importación y las máquinas que guardan la memoria" caption="Preferences → Memory." >}}

## Leer y modificar las entradas {#read-and-change-the-entries}

Abra el menú **`⋯`** situado junto a **Workspaces** y seleccione **Memory…**. También puede seleccionar **Open Memory** en la [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).

{{< screenshot src="memory" alt="Los ámbitos de la memoria a la izquierda, y las instrucciones y las entradas de un repositorio a la derecha" caption="Las entradas de un repositorio." >}}

La lista de la izquierda muestra los ámbitos. El **ámbito** determina qué agentes reciben una entrada:

| Ámbito | Qué agentes la reciben |
| --- | --- |
| **You** (usted) | Todos los agentes en todas las máquinas |
| Un repositorio | Todos los agentes que trabajan en ese repositorio, en cualquiera de sus máquinas |
| Un espacio de trabajo | Todos los agentes de ese espacio de trabajo |
| Un rol | Todos los agentes con ese [rol](#give-an-agent-a-role) |

Cuando dos entradas se contradicen, LeapMux indica al agente que siga la más específica: primero la del espacio de trabajo, después la del rol, a continuación la del repositorio y, por último, la de **You**. `AGENTS.md` tiene prioridad sobre una entrada sin la marca **Confirmed** (confirmada).

- **Add Entry** añade una entrada al ámbito que está viendo.
- **Edit** modifica una entrada. A partir de ese momento, la marca **Confirmed** indica que usted aprobó el texto. El campo de texto funciona como el composer del chat, pero `Enter` siempre inicia una línea nueva en él. Presione `⌘Enter` / `Ctrl+Enter` para guardar.
- **Move to** pasa una entrada a otro ámbito. Seleccione varias entradas para moverlas a la vez.
- **Undo** deshace el último cambio de una entrada con la marca **New** (nueva). Un agente hizo ese cambio después de la última vez que usted consultó la memoria.
- **History…** muestra las versiones anteriores y quién escribió cada una.
- **Deleted**, al final de la lista, contiene las entradas que puede restaurar.

LeapMux conserva las entradas eliminadas y las versiones anteriores durante {{< duration account-store-retention >}}. Un ámbito puede contener 500 entradas como máximo, y una entrada, 4096 bytes de texto como máximo.

Un agente en ejecución recibe un cambio con el siguiente mensaje que le llega. La fila **Memory** de su [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session) muestra lo que tiene en ese momento.

## Decidir qué pueden cambiar los agentes {#decide-what-agents-may-change}

**Preferences → Memory → When an agent changes the memory** (cuando un agente modifica la memoria) tiene dos modos:

- **Smart** es el modo predeterminado. Un agente guarda datos sobre un repositorio o un espacio de trabajo sin preguntar. Le pregunta antes de que una entrada llegue a todos los agentes o a un rol, y antes de modificar una entrada confirmada.
- **Bypass** deja que los agentes guarden, modifiquen y eliminen entradas sin preguntar.

El modo no influye en lo que puede ejecutar un agente. Para eso, consulte [Permisos y aprobaciones](/docs/agents/permissions/). En ambos modos, LeapMux rechaza un texto en el que reconoce una contraseña, un token o una clave. Los agentes no pueden modificar nunca las instrucciones, los roles ni estos ajustes.

{{< screenshot src="memory-question" alt="La pregunta de un agente que quiere añadir una entrada, con los botones Deny y Allow y el menú situado junto a Allow" caption="Un agente pregunta antes de añadir una entrada para todos los agentes." >}}

La pregunta aparece en la [lista de pestañas que requieren su atención](/docs/workspace/attention/). El agente no se detiene a esperar. Sigue trabajando y recibe la respuesta de usted con el siguiente mensaje que le llega.

- **Allow** guarda la entrada y la confirma.
- **Allow for This Workspace Only** (permitir solo para este espacio de trabajo), en el menú situado junto a **Allow**, guarda el texto como una entrada de este espacio de trabajo. Si el agente quería modificar una entrada existente, esta se mantiene sin cambios para todos los agentes que no están en este espacio de trabajo. Un mensaje le indica que la entrada anterior se conserva, y el botón **Undo** de ese mensaje elimina la nueva.
- **Edit Before Allowing…** (editar antes de permitir), en el mismo menú, le permite cambiar antes el texto. Para guardar la entrada en otro ámbito, responda con el comando `leapmux memory approve <change> --level <level>` en lugar de usar el menú. El comando `leapmux memory requests` enumera los cambios que esperan su respuesta.
- **Deny** no guarda nada. Para explicar el motivo al agente, haga clic en la propia pregunta y escríbalo en el cuadro de diálogo.

## Asignar un rol a un agente {#give-an-agent-a-role}

Un rol describe el trabajo de un agente, como “Reviewer” (revisor), y usted lo define una sola vez. El rol puede determinar el programa, el modelo, el nivel de esfuerzo y los permisos de un agente nuevo. Sus instrucciones y sus entradas llegan a todos los agentes con ese rol.

1. Abra la memoria y seleccione **New Role…** en la lista de la izquierda.
2. Escriba el nombre y las instrucciones. Puede dejar en **Not set** (sin definir) cualquiera de las opciones situadas bajo **Starts with**. En ese caso, el lanzador mantiene la última opción que usted eligió en él.
3. En el lanzador, haga clic en **No Role** (sin rol), encima del campo de mensaje, y seleccione el rol.

El lanzador selecciona las opciones que define el rol. Para asignar otro rol a un agente en ejecución, haga clic con el botón derecho en su pestaña y seleccione **Role**. El agente recibe las instrucciones nuevas con el siguiente mensaje que le llega, pero conserva su programa y su modelo.

Un rol funciona incluso cuando la memoria compartida está desactivada. En ese caso, los agentes con ese rol reciben las instrucciones, pero no las entradas. Además, cualquier agente puede seguir leyendo con un comando todos los roles y sus instrucciones, pero nada más de la memoria.

Un agente nuevo también puede [iniciarse sin la memoria del espacio de trabajo](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab), para que dé una opinión independiente.

## Importar las notas que ya tiene {#import-the-notes-that-you-have}

Muchos programas de agentes guardan sus propias notas. Los demás agentes las ven solo después de que usted las importe.

1. Abra **Preferences → Memory** y haga clic en **Import Their Memories…**.
2. Elija la máquina y el programa.
3. Seleccione las notas, elija un ámbito para cada una y haga clic en **Import**.

LeapMux nunca modifica ni elimina ningún archivo del programa. Una segunda importación reconoce las notas que usted ya importó.

| Programa | Dónde guarda sus notas |
| --- | --- |
| Claude Code | `~/.claude/projects/<project>/memory/` |
| Codex | `~/.codex/memories/MEMORY.md` |
| ZCode | `~/.zcode/cli/memories/projects/<project>/memory/` |
| Qoder CLI | `~/.qoder/memory/` y `~/.qoder/projects/<project>/memory/` |
| Muse Code | `~/.local/share/muse/memory/`, y `.agents/memory/` en el repositorio |
| Grok Build | `~/.grok/memory-v2/` |
| Oh My Pi | `learned.md` en su carpeta `memories` |
| Command Code | `~/.commandcode/taste/`, y `.commandcode/taste/` en el repositorio |
| Hermes | `~/.hermes/memories/` |
| Antigravity CLI | `~/.gemini/antigravity/memory/` |

LeapMux no puede importar las notas de GitHub Copilot, porque este programa las guarda en GitHub.

## Incorporar entradas a AGENTS.md {#write-entries-into-agentsmd}

Traslade un dato a `AGENTS.md` cuando también lo necesiten su equipo de trabajo y los agentes que se ejecutan fuera de LeapMux.

1. Abra el repositorio en la memoria y haga clic en **Incorporate into AGENTS.md…**. El lanzador se abre con esta tarea y con un worktree nuevo.
2. Elija el agente y haga clic en **Send**. El agente escribe en el archivo las entradas que siguen siendo válidas, en una rama propia.
3. Revise la rama y fusiónela.

LeapMux elimina una entrada cuando la rama predeterminada contiene el texto de esa entrada. Si la tarea la inició un agente, y no usted, LeapMux le pregunta a usted antes por cada entrada con la marca **Confirmed**, excepto en el modo **Bypass**. Todavía puede encontrar una entrada eliminada en **Deleted** durante {{< duration account-store-retention >}}.

## Dónde guarda LeapMux la memoria y los títulos {#where-leapmux-keeps-the-memory-and-the-titles}

Cada una de sus máquinas guarda la memoria compartida completa y los títulos de todos sus espacios de trabajo, como texto legible, en el archivo `worker.db` de su Worker. El Hub se limita a transmitir los cambios de una máquina a las demás, cifrados de modo que no puede leerlos. La página [Modelo de confianza](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) indica qué protección ofrece esto.

- **Al menos una máquina debe estar en línea.** De lo contrario, la aplicación muestra los últimos títulos y entradas que conoce, y usted no puede modificarlos.
- **Una máquina nueva** obtiene su copia de otra que esté en línea. Hasta entonces, puede guardar solo entradas nuevas y los títulos de los espacios de trabajo nuevos. Si sus otras máquinas ya no existen, [elimínelas](/docs/machines/workers/#remove-a-machine). A partir de ese momento, la máquina nueva continúa con lo que ya tiene.
- **Una máquina que estuvo sin conexión** recibe los cambios cuando vuelve a conectarse. Si estuvo sin conexión más de {{< duration account-store-retention >}}, recibe una copia completa.
- **Una máquina que usted elimina** conserva su copia en el disco y no recibe más cambios. Si era su única máquina, usted pierde la memoria y los títulos, a menos que [vuelva a registrar la misma máquina](/docs/self-hosting/managing-workers/#remove-a-worker).

**Preferences → Memory → Where LeapMux keeps it** (dónde la guarda LeapMux) enumera las máquinas e indica cuáles están al día.

### Guardar una copia de seguridad {#keep-a-backup}

Una segunda máquina es una copia de seguridad de todo. Si tiene una sola, haga de vez en cuando una de estas dos cosas:

- **Guarde la memoria en un archivo.** Seleccione **Export All…** en el menú **`⋯`** de cualquier ámbito. El archivo contiene las entradas, las instrucciones, los roles y los repositorios vinculados. No contiene versiones anteriores, entradas eliminadas ni títulos. Para volver a cargarlo, haga clic en **Import Their Memories…** y seleccione **Exported File…** en la lista de programas.
- **[Haga una copia de seguridad del Worker](/docs/self-hosting/upgrade-backup-remove/).** Solo una copia de `worker.db` contiene también los títulos de sus espacios de trabajo.

## Limitaciones de algunos agentes {#limits-of-single-agents}

- **Command Code** recibe la memoria, pero puede guardar una entrada solo con **Bypass permissions**. En su otro modo, rechaza todos los comandos que necesitan un permiso.
- **Codex y Muse Code** deben ejecutar `leapmux` fuera de su sandbox mientras este tiene la red desactivada, así que piden permiso para hacerlo. El propio LeapMux [permite los comandos `leapmux memory` simples](/docs/agents/permissions/#answer-an-approval-prompt), excepto en una máquina Windows. Usted ve todas las demás solicitudes.
- **Los subagentes de un programa** no reciben la memoria automáticamente, excepto en Codex, Antigravity CLI y DeepSeek Harness. Pueden leerla con `leapmux memory list`.

## Usar la línea de comandos {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "The test database needs port 5433." --title "Port of the test database"
leapmux memory export --output memory.md
leapmux agent open --role Reviewer
```

La página [Comandos de memoria y roles](/docs/reference/commands/memory/) enumera todos los comandos.

## Si algo sale mal {#if-something-goes-wrong}

### Dos repositorios deberían compartir sus entradas {#two-repositories-should-share-their-entries}

LeapMux identifica un repositorio por su repositorio remoto. Cuando usted cambia el repositorio remoto de un checkout, LeapMux le pregunta si quiere conservar las entradas. En el caso de un fork o un mirror, seleccione **Same Repository As…** en el menú **`⋯`** del repositorio. Los agentes de ambos repositorios leen a partir de entonces las entradas de los dos.

### Una entrada muestra “Not sent yet” (todavía sin enviar) {#an-entry-shows-not-sent-yet}

Esta máquina no puede conectarse al Hub, o todavía espera que otra máquina le envíe la copia de la memoria. Por eso, ninguna otra máquina ni ningún agente tiene todavía la entrada. LeapMux envía la entrada cuando se restablece la conexión o cuando llega la copia.

## Páginas relacionadas {#related}

- [Pestañas que requieren su atención](/docs/workspace/attention/): responda a las preguntas de sus agentes.
- [Iniciar un agente](/docs/agents/start-an-agent/): elija el programa, el modelo y el rol.
- [Archivar o eliminar un espacio de trabajo](/docs/workspace/archive-and-delete/): decida qué ocurre con las entradas de un espacio de trabajo.
