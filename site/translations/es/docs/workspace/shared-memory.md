---
title: "Memoria compartida y roles"
description: "Dé una misma memoria a los agentes de todos los proveedores: guarde datos, revise qué cambian los agentes, asigne roles e importe las notas que ya tiene."
type: docs
weight: 5
source_blob: d60ee36ca81a3670d9b9310958c548f4ad37abb4
---

La memoria compartida contiene datos e instrucciones que leen todos los agentes en LeapMux, sea cual sea su proveedor. Esta página muestra cómo activarla, cómo trabajar con sus entradas y dónde las guarda LeapMux.

Una **entrada** es un dato concreto, como “La base de datos de pruebas necesita el puerto 5433”. Los agentes guardan la mayoría de las entradas, y usted puede añadir las suyas. Las **instrucciones** son las reglas que usted aprueba o escribe, como “No enviar nunca commits a main”.

## Activar la memoria compartida {#turn-the-shared-memory-on}

En una cuenta nueva, la memoria compartida está desactivada.

1. Abra **Preferences → Memory**.
2. Active **Shared memory** (memoria compartida).

El texto del interruptor explica qué cambia:

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. High-impact changes by agents appear in Tabs That Need You, and every change stays recoverable for 30 days. (Los agentes que inicia LeapMux comparten una misma memoria. Mientras está activada, Claude Code, Codex y Muse Code se inician en LeapMux sin sus propias memorias. Fuera de LeapMux, nada cambia. En un agente que ya está en ejecución, el cambio de su propia memoria se aplica en el siguiente inicio. Los cambios de alto impacto hechos por agentes aparecen en Pestañas que requieren su atención, y cada cambio se puede recuperar durante 30 días).

Los demás agentes conservan sus ajustes. Por ejemplo, si activó la memoria de Grok Build o de Oh My Pi, esta sigue activada también en LeapMux.

Si más adelante desactiva la memoria compartida, LeapMux conserva las entradas.

{{< screenshot src="memory-preferences" alt="La sección Memory con el interruptor Shared memory, la importación y las máquinas que guardan la memoria" caption="Preferences → Memory." >}}

## Leer y modificar las entradas {#read-and-change-the-entries}

Abra el menú **`⋯`** situado junto a **Workspaces** y seleccione **Memory…**. También puede seleccionar **Open Memory** en la [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette).

{{< screenshot src="memory" alt="Los ámbitos de la memoria a la izquierda, y las instrucciones y las entradas de un repositorio a la derecha" caption="Las entradas de un repositorio." >}}

LeapMux abre **Memory** en una pestaña. Colóquela junto a un chat o un archivo para comparar las instrucciones con el trabajo realizado. En esa pestaña puede consultar el historial de una entrada, editar un rol o revisar una importación. Cada espacio de trabajo puede mostrar una entrada distinta de la misma memoria compartida. Si LeapMux no puede abrir una pestaña, abre un cuadro de diálogo.

La lista de la izquierda muestra los ámbitos. El **ámbito** determina qué agentes reciben una entrada:

| Ámbito | Qué agentes la reciben |
| --- | --- |
| **You** (usted) | Todos los agentes en todas las máquinas |
| Un repositorio | Todos los agentes que trabajan en ese repositorio, en cualquiera de sus máquinas |
| Un espacio de trabajo | Todos los agentes de ese espacio de trabajo |
| Un rol | Todos los agentes con ese [rol](#give-an-agent-a-role) |

Cuando dos entradas se contradicen, LeapMux indica al agente que siga la más específica: primero la del espacio de trabajo, después la del rol, a continuación la del repositorio y, por último, la de **You**. `AGENTS.md` tiene prioridad sobre una entrada sin la marca **Confirmed** (confirmada).

Los ámbitos sirven para organizar la memoria. No aíslan a unos agentes de otros: un agente que puede ejecutar comandos también puede leer y modificar las entradas de otro repositorio. Usted puede deshacer cada cambio durante {{< duration account-store-retention >}}.

- **Add Entry** añade una entrada al ámbito que está viendo.
- **Edit** modifica una entrada. A partir de ese momento, la marca **Confirmed** indica que usted aprobó el texto. El campo de texto funciona como el composer del chat, pero `Enter` siempre inicia una línea nueva en él. Presione `⌘Enter` / `Ctrl+Enter` para guardar.
- **Move To** pasa una entrada a otro ámbito. Seleccione varias entradas para moverlas a la vez.
- **Undo** deshace el último cambio de una entrada con la marca **New** (nueva). Un agente hizo ese cambio después de la última vez que usted consultó la memoria.
- **History…** muestra las versiones anteriores y quién escribió cada una.
- **Deleted**, al final de la lista, contiene las entradas que puede restaurar.

LeapMux conserva las entradas eliminadas y las versiones anteriores durante {{< duration account-store-retention >}}. Un ámbito puede contener 500 entradas como máximo, y una entrada, 4096 bytes de texto como máximo.

De una entrada larga, los demás agentes suelen ver solo el título y la primera frase, así que incluya el dato importante en ambos. También ven la fecha en que la entrada se escribió o se confirmó por última vez, y la rama en la que la escribió un agente, hasta que esa rama se fusiona. Una nota importada conserva la fecha en que la escribió el programa del que procede.

Un agente en ejecución recibe un cambio con el siguiente mensaje que le llega. La fila **Memory** de su [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session) muestra lo que tiene en ese momento.

## Revisar qué cambian los agentes {#review-what-agents-change}

Los cambios que hacen los agentes en la memoria compartida, los roles, las instrucciones, los ajustes de la memoria y los valores predeterminados de inicio se aplican de inmediato, y las versiones anteriores siguen siendo recuperables durante {{< duration account-store-retention >}}. LeapMux siempre rechaza un texto en el que reconoce una contraseña, un token o una clave, y elimina los caracteres invisibles para que usted y sus agentes lean el mismo texto.

Las entradas habituales sin confirmar en el ámbito **Repository** o **Workspace** muestran la marca **New** y un botón **Undo** en un solo clic en **Memory…**. Los cambios de alto impacto añaden una tarjeta de revisión en [Pestañas que requieren su atención](/docs/workspace/attention/):

- **Roles, instrucciones, ajustes de la memoria y valores predeterminados de inicio:** Cada creación, edición o eliminación hecha por un agente añade una tarjeta, incluso mientras la memoria compartida está desactivada.
- **Entradas de alto impacto:** cada cambio hecho por un agente en una entrada de **You**, una entrada de **Role** o una entrada **Confirmed**, un movimiento hacia **You** o hacia un **Role**, una eliminación o un movimiento de ordenación por una rama eliminada, o cualquier cambio posterior en una entrada que ya tiene una tarjeta activa.

{{< screenshot src="memory-question" alt="Una tarjeta de revisión New Entry: Token rotation en Tabs That Need You con los botones Review…, Snooze, Dismiss y Delete" caption="Los cambios de alto impacto hechos por agentes añaden una tarjeta de revisión en Tabs That Need You." >}}

Cada tarjeta en [Pestañas que requieren su atención](/docs/workspace/attention/) le permite actuar sin interrumpir al agente:

- **Review…** abre un cuadro de diálogo que muestra el estado actual, los cambios acumulados desde la versión 1 y cada versión anterior con su propio botón **Restore**. Use **Show Source** para ver el código Markdown de las instrucciones. Haga clic en **Acknowledge** para mantener el estado actual y quitar la tarjeta.
- **Restore** (o **Restore…** cuando existe más de una versión anterior) revierte el destino a una versión anterior. Al restaurar un **Deleted Role**, se restauran tanto el rol como todas las entradas eliminadas junto con él (sin incluir las entradas que usted ya restauró o movió a otro lugar).
- **Delete** elimina una entrada o un rol recién creados. En el caso de un rol nuevo que ya tiene entradas o ediciones posteriores, **Delete** abre primero el cuadro de diálogo de revisión para que no se pierda nada sin avisar.
- **Snooze** oculta la tarjeta durante 30 minutos, 2 horas o hasta mañana a las 9:00, y **×** (Dismiss) quita la tarjeta y mantiene el estado actual. Solo usted puede descartar o posponer una tarjeta, vincular repositorios o importar notas.

{{< screenshot src="role-approval-dialog" alt="Cuadro de diálogo de revisión para un rol Reviewer modificado, que muestra la advertencia de Bypass, los campos actuales del rol, Changes since version 1, Earlier versions con botones Restore por versión y Acknowledge." caption="Un rol modificado en Review… muestra la advertencia de Bypass, los diffs acumulados y Restore para cada versión." >}}

En la línea de comandos, ejecute `leapmux memory notices` para enumerar las tarjetas de revisión activas y `leapmux memory notices <notice>` para inspeccionar los diffs y las versiones anteriores. Use `leapmux memory revert <notice>` o `leapmux role restore <role>` para restaurar una versión anterior, `leapmux role list --deleted` para ver los roles eliminados recuperables, y `leapmux memory dismiss <notice>` o `leapmux memory snooze <notice>` para descartar o posponer una tarjeta.

## Asignar un rol a un agente {#give-an-agent-a-role}

Un rol describe el trabajo de un agente, como “Reviewer” (revisor), y usted lo define una sola vez. Contiene instrucciones, una descripción opcional en **When to use it** y una lista ordenada de agentes bajo **Starts with**. Sus instrucciones y sus entradas llegan a todos los agentes con ese rol.

1. Abra la memoria y seleccione **New Role…** en la lista de la izquierda.
2. Escriba **Name**, una descripción opcional en **When to use it** e **Instructions**.
3. Bajo **Starts with**, elija un programa, un modelo, un nivel de esfuerzo y los permisos, o deje una opción en **Not set** (sin definir) para que el lanzador utilice sus [valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults) o la última opción que usted eligió en él.
4. En el lanzador, haga clic en **No Role** (sin rol), encima del campo de mensaje, y seleccione el rol.

{{< screenshot src="role-dialog" alt="El formulario Edit Role con Name, When to use it, Instructions y los agentes bajo Starts with" caption="Edit Role: nombre, cuándo usarlo, instrucciones y la lista ordenada de agentes bajo Starts with." >}}

El lanzador selecciona las opciones que define el rol. Para asignar otro rol a un agente en ejecución, haga clic con el botón derecho en su pestaña y seleccione **Role**. El agente recibe las instrucciones nuevas con el siguiente mensaje que le llega, pero conserva su programa y su modelo.

Un rol funciona incluso cuando la memoria compartida está desactivada. En ese caso, los agentes con ese rol reciben las instrucciones, pero no las entradas. Además, cualquier agente puede seguir leyendo con un comando todos los roles y sus instrucciones, y modificar roles, instrucciones, ajustes de la memoria o valores predeterminados de inicio; cada cambio añade una tarjeta de revisión en [Pestañas que requieren su atención](/docs/workspace/attention/).

Un agente nuevo también puede [iniciarse sin la memoria del espacio de trabajo](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab), para que dé una opinión independiente.

### Asignar varios agentes a un rol {#give-a-role-several-agents}

Un rol puede incluir hasta 10 agentes bajo **Starts with**, por orden de prioridad.

- Haga clic en **Add Agent** para añadir otra fila, y reordene las filas con el icono de arrastre o con **Move Up** y **Move Down** en el menú **`⋯`**.
- Abra el menú **`⋯`** de una fila para configurar **More Agent Options**, limitar qué **Machines** pueden ejecutar ese agente (nombres exactos o patrones con `*` y `?`) o limitar **Systems** a macOS, Linux o Windows.
- Cuando usted abre un solo agente con el rol, LeapMux elige el primer agente de la lista que esté instalado y permitido en esa máquina. En el lanzador, abra el menú del rol y seleccione un elemento bajo **Agents of** `<role>` para elegir otro agente del rol.
- En un rol de cuenta, si todos los agentes del rol permiten solo una máquina exacta, el lanzador selecciona esa máquina automáticamente. Los roles de repositorio no cambian la máquina seleccionada.
- Las Agent Skills como [`/leapmux-review` y `/leapmux-council`](/docs/cli/agent-skills/) leen **When to use it** y pueden abrir en orden varios agentes listos para usar del mismo rol.

### Compartir roles en un repositorio {#share-roles-in-a-repository}

Coloque `.leapmux/conf/roles.yaml` en la raíz de un checkout de Git para compartir roles con su equipo de trabajo:

```yaml
roles:
  - name: Reviewer
    when: A second opinion on a plan or a large diff.
    instructions: |
      Report only defects that you can prove in the code.
    agents:                         # The preferred one first.
      - provider: codex
        model: gpt-6.2
        effort: xhigh
        permissions: smart          # Or permission_mode.
        options:
          service_tier: fast
        workers: ["gpu-*"]          # Without it: each machine.
        systems: [linux]            # macos, linux, or windows. Without it: each system.
      - provider: claude
        model: opus
        effort: high
```

- **Qué carpeta cuenta:** LeapMux lee `.leapmux/conf/roles.yaml` desde la carpeta de trabajo del agente antes de crear un worktree o una rama nuevos. Las carpetas fuera de Git y las carpetas Scratch no tienen roles de repositorio.
- **Mismo nombre en ambos sitios:** Si también tiene un rol en su cuenta con el mismo nombre (sin distinguir entre mayúsculas y minúsculas), su rol tiene prioridad cuando se refiere al rol por su nombre. Ambos aparecen en la lista, y el ID completo `id:repository:<name>` selecciona el rol de repositorio.
- **Sin memoria propia:** Un rol de repositorio no tiene memoria compartida del ámbito de rol. Guarde los datos del proyecto en `--level repository` en su lugar.
- **Los cambios se aplican a agentes nuevos:** Un agente en ejecución conserva las instrucciones con las que se inició. Los cambios en `.leapmux/conf/roles.yaml` se aplican a los agentes nuevos y a los agentes que reciben el rol de nuevo.
- **Límites y errores del archivo:** El archivo debe ser un archivo normal de 256 KB como máximo. Un error de sintaxis o de esquema muestra su línea sin ocultar los roles de su cuenta.

Los roles de repositorio pueden establecer **Bypass permissions** sin ninguna confirmación adicional. Consulte [Contenido que usted no escribió](/docs/security/trust-model/#content-that-you-did-not-write) antes de usar roles de un repositorio en el que no confía.

## Importar las notas que ya tiene {#import-the-notes-that-you-have}

Muchos programas de agentes guardan sus propias notas. Los demás agentes las ven solo después de que usted las importe.

1. Haga clic en **Import Memories…** en **Memory** o en **Preferences → Memory**.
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

## Ordenar periódicamente {#tidy-up-regularly}

A medida que crece su memoria compartida, puede configurar una automatización que revise entradas, fusione duplicados, compruebe datos obsoletos frente a sus repositorios y marque las entradas desactualizadas.

1. Abra la memoria (**`⋯`** junto a **Workspaces** → **Memory…**).
2. Haga clic en **Tidy Up Regularly…** en la barra lateral de **Memory**. Se abre el formulario **New Automation** rellenado de antemano con la programación, la instrucción y los derechos de ordenación.
3. Elija la máquina, el agente y la programación, y haga clic en **Create Automation**.

Para crear la automatización desde la línea de comandos, ejecute `leapmux memory tidy` (`--dry-run` para obtener una vista previa).

Cómo funciona una automatización de ordenación de la memoria:

- **Se ejecuta solo cuando hay suficientes cambios:** Antes de una ejecución programada, LeapMux comprueba si al menos 10 entradas cambiaron desde la última ordenación. Con menos de 10 entradas modificadas, no se inicia ninguna ejecución.
- **Qué añade una tarjeta de revisión:** El agente de ordenación edita o elimina directamente las entradas sin confirmar, y los cambios en entradas confirmadas, entradas del ámbito de usuario, entradas del ámbito de rol o entradas vinculadas a ramas eliminadas se aplican de inmediato y añaden una tarjeta de revisión en [Pestañas que requieren su atención](/docs/workspace/attention/) para que usted pueda revisarlos o restaurarlos durante {{< duration account-store-retention >}}.
- **Costo:** Cada ejecución inicia una sesión de agente de programación con su suscripción o clave de API y lee sus repositorios para verificar los datos.
- **Visibilidad entre repositorios:** Un agente de ordenación ve la memoria de todos sus repositorios en esa máquina, así que puede trasladar un dato de un repositorio a otro.
- **Pausar o ejecutar bajo demanda:** Abra el menú **`⋯`** del espacio de trabajo de la automatización en la barra lateral para elegir **Pause** o **Run Now**, o ejecute `leapmux automation pause <automation>` o `leapmux automation run <automation>` desde la línea de comandos.

## Incorporar entradas a AGENTS.md {#write-entries-into-agentsmd}

Traslade un dato a `AGENTS.md` cuando también lo necesiten su equipo de trabajo y los agentes que se ejecutan fuera de LeapMux.

1. Abra el repositorio en la memoria y haga clic en **Incorporate into AGENTS.md…**. El lanzador se abre con esta tarea y con un worktree nuevo.
2. Elija el agente y haga clic en **Send**. El agente escribe en el archivo las entradas que siguen siendo válidas, en una rama propia.
3. Revise la rama y fusiónela.

LeapMux elimina una entrada cuando la rama predeterminada contiene el texto de esa entrada. Si la tarea la inició un agente, y no usted, LeapMux le pregunta a usted antes por cada entrada con la marca **Confirmed**. Todavía puede encontrar una entrada eliminada en **Deleted** durante {{< duration account-store-retention >}}.

## Dónde guarda LeapMux la memoria y los títulos {#where-leapmux-keeps-the-memory-and-the-titles}

Cada una de sus máquinas guarda la memoria compartida completa y los títulos de todos sus espacios de trabajo, como texto legible, en el archivo `worker.db` de su Worker. El Hub se limita a transmitir los cambios de una máquina a las demás, cifrados de modo que no puede leerlos. La página [Modelo de confianza](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) indica qué protección ofrece esto.

- **Al menos una máquina debe estar en línea.** De lo contrario, la aplicación muestra los últimos títulos y entradas que conoce, y usted no puede modificarlos.
- **Una máquina nueva** obtiene su copia de otra que esté en línea. Hasta entonces, puede guardar solo entradas nuevas y los títulos de los espacios de trabajo nuevos. Si sus otras máquinas ya no existen, [elimínelas](/docs/machines/workers/#remove-a-machine). A partir de ese momento, la máquina nueva continúa con lo que ya tiene.
- **Una máquina que estuvo sin conexión** recibe los cambios cuando vuelve a conectarse. Si estuvo sin conexión más de {{< duration account-store-retention >}}, recibe una copia completa.
- **Una máquina que usted elimina** conserva su copia en el disco y no recibe más cambios. Si era su única máquina, usted pierde la memoria y los títulos, a menos que [vuelva a registrar la misma máquina](/docs/self-hosting/managing-workers/#remove-a-worker).

**Preferences → Memory → Where LeapMux keeps it** (dónde la guarda LeapMux) enumera las máquinas e indica cuáles están al día.

### Guardar una copia de seguridad {#keep-a-backup}

Una segunda máquina es una copia de seguridad de todo. Si tiene una sola, haga de vez en cuando una de estas dos cosas:

- **Guarde la memoria en un archivo.** Seleccione **Export All…** en el menú **`⋯`** de cualquier ámbito. El archivo contiene las entradas, las instrucciones, los roles y los repositorios vinculados. No contiene versiones anteriores, entradas eliminadas ni títulos. Para volver a cargarlo, haga clic en **Import Memories…** y seleccione **Exported File…** en la lista de programas.
- **[Haga una copia de seguridad del Worker](/docs/self-hosting/upgrade-backup-remove/).** Solo una copia de `worker.db` contiene también los títulos de sus espacios de trabajo.

## Limitaciones de algunos agentes {#limits-of-single-agents}

- **Command Code** recibe la memoria, pero puede guardar una entrada solo con **Bypass permissions**. En su otro modo, rechaza todos los comandos que necesitan un permiso.
- **Codex y Muse Code** deben ejecutar `leapmux` fuera de su sandbox mientras este tiene la red desactivada, así que piden permiso para hacerlo. El propio LeapMux [permite los comandos `leapmux memory` simples](/docs/agents/permissions/#answer-an-approval-prompt), excepto en una máquina Windows. Usted ve todas las demás solicitudes.
- **Los subagentes de un programa** no reciben la memoria automáticamente, excepto en Codex, Antigravity CLI y DeepSeek Harness. Pueden leerla con `leapmux memory list`.

## Usar la línea de comandos {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "Port 5432 belongs to the main database." --title "The test database needs port 5433" --level repository
leapmux memory tidy --dry-run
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

- [Pestañas que requieren su atención](/docs/workspace/attention/): revise qué cambiaron los agentes y responda a sus preguntas.
- [Iniciar un agente](/docs/agents/start-an-agent/): elija el programa, el modelo y el rol.
- [Archivar o eliminar un espacio de trabajo](/docs/workspace/archive-and-delete/): decida qué ocurre con las entradas de un espacio de trabajo.
