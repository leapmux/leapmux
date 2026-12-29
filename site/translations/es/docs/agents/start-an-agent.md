---
title: "Iniciar un agente"
description: "Inicie un agente en LeapMux: elija su carpeta, su worktree de Git, su modelo y sus permisos, y envíe el primer mensaje. También puede iniciar varios a la vez."
type: docs
weight: 1
source_blob: 4900dfb9417f3dabd0bda37dcb403cc3a4c7aba6
---

Inicie un agente de programación en la carpeta que elija, con o sin un primer mensaje.

## Antes de empezar {#before-you-begin}

Necesita lo siguiente:

- El programa de línea de comandos del agente en la máquina que lo ejecuta. Abra el programa una vez en una terminal e inicie sesión. LeapMux usa ese inicio de sesión. Las [páginas de los agentes](/agents/) muestran los pasos de configuración de cada uno.
- Una carpeta para el agente, como un repositorio de Git. Para una tarea sin proyecto, use una [carpeta Scratch](#work-without-a-project).

## Iniciar un solo agente {#start-one-agent}

{{< screenshot src="new-agent-dialog" alt="El lanzador con los modos Agent, Terminal y Browser, una fila de botones para la máquina, la carpeta, el modo de Git y las opciones, un campo de mensaje con una primera tarea, y una zona inferior con el agente, el nivel de esfuerzo, el modo de permisos, Keep Draft y Send" caption="El lanzador: encima del campo de mensaje se indica dónde se ejecuta el agente, y debajo, cómo se ejecuta." >}}

1. Haga clic en **New Agent** en la barra de pestañas. Un tile estrecho y un teléfono muestran en su lugar un único botón **+**. En LeapMux Desktop, también puede presionar `⌘N` / `Ctrl+N`. Se abre el lanzador. Un tile vacío que tiene el foco ya lo muestra.
2. Observe la fila de botones situada encima del campo de mensaje. El primer botón muestra el nombre de la máquina que ejecuta el agente. En el caso de su propio equipo, es su nombre de host. Haga clic en el botón para elegir otra máquina.
3. El segundo botón muestra [la carpeta de la pestaña actual](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). Para cambiarla, haga clic en el botón y seleccione una carpeta. Haga clic en una de las que aparecen en **Pinned** o **Recent**, o búsquela en el árbol y haga clic en **Use Folder**.
4. En el caso de un repositorio de Git, el botón siguiente muestra la rama y el modo de Git, como `main · Use Current State`. Haga clic en él y elija dónde trabaja el agente:
   - **Use Current State** trabaja en la carpeta que seleccionó.
   - **Create New Worktree** crea una copia independiente del repositorio en una rama nueva. Use esta opción cuando dos agentes trabajen en un mismo repositorio. La página [Worktrees y ramas](/docs/workspace/worktrees-and-branches/) explica todos los modos de Git.
5. Debajo del campo de mensaje, haga clic en el control que muestra un agente y un modelo, como `Claude Code · Sonnet`. Seleccione el agente y su modelo.
6. Escriba la tarea y haga clic en **Send**. Para añadir archivos, haga clic en el botón del clip, o péguelos en el campo. Para iniciar el agente sin una tarea, deje el campo vacío y haga clic en **Open Without Sending**.

El lanzador se convierte en un chat. Verá su mensaje, y el agente empezará a trabajar.

Si la lista del paso 5 no contiene su agente, instale el programa del agente en esa máquina y haga clic en el botón de actualizar situado junto al campo de búsqueda de la lista. La página [Resolver problemas de agentes y terminales](/docs/troubleshooting/agents-and-terminals/) explica qué otras causas pueden ocultar un agente.

{{< screenshot src="launcher-model-picker" alt="La lista abierta debajo del campo de mensaje del lanzador. Tiene el campo Search agent or model, con un botón de actualizar al lado, y una fila para cada agente. La fila de Claude Code está abierta y muestra cinco modelos, y una marca de verificación indica que Sonnet está seleccionado." caption="El botón situado junto al campo de búsqueda vuelve a buscar los agentes en la máquina y consulta a cada agente qué modelos ofrece actualmente." >}}

En el paso 3, el icono del ojo situado encima del árbol de carpetas muestra los archivos ocultos, y el de la casa abre su carpeta personal. En Windows, un menú situado junto a la ruta selecciona la unidad.

Para iniciar de inmediato un agente con sus ajustes predeterminados, abra el menú de la flecha situada junto a **New Agent** (**More Options**) y haga clic en el icono del agente. El agente también se inicia en la carpeta de la pestaña actual.

## Elegir el modelo, el nivel de esfuerzo y los permisos {#choose-the-model-the-effort-and-the-permissions}

Los controles situados debajo del campo de mensaje determinan cómo se ejecuta el agente. Dependen del agente y del modelo:

- **Agente y modelo:** Busque en la lista, o seleccione un modelo reciente en la parte superior de esta. Si establece un agente y un modelo predeterminados en los [valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults), un lanzador nuevo los selecciona automáticamente cuando están instalados en el Worker de destino.
- **Nivel de esfuerzo:** cuánto piensa el modelo antes de responder. Un agente nuevo usa el nivel de esfuerzo de sus valores predeterminados de inicio cuando está establecido, o su propia configuración en caso contrario. Consulte [el nivel de esfuerzo](/docs/agents/chat/#effort).
- **Modo:** cómo trabaja el agente, por ejemplo en el modo Plan. En la mayoría de los agentes, el modo también decide qué hace el agente sin preguntar. Un agente nuevo se inicia con los permisos de sus [valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults).
- **More Agent Options** (el botón **…**): **Smart permissions**, **Bypass permissions** y los demás ajustes del agente. En un tile estrecho, y con algunos agentes, el modo también está aquí.

El botón **No Role** (sin rol), situado encima del campo de mensaje, asigna al agente un [rol](/docs/workspace/shared-memory/#give-an-agent-a-role), como “Reviewer” (revisor), de su cuenta o de `.leapmux/conf/roles.yaml` en el repositorio. El botón aparece cuando existe al menos un rol o mientras la memoria compartida está activada. Un rol contiene instrucciones para el agente y elige el primer agente de su lista que funcione en la máquina; haga clic en un elemento bajo **Agents of** `<role>` en el menú del rol para elegir otro agente del rol.

Más tarde puede cambiar todo esto, excepto el propio agente. El rol se cambia en el menú de la pestaña, y los demás ajustes, en el chat.

## Iniciar varios agentes a partir de un borrador {#start-several-agents-from-one-draft}

**Keep Draft** necesita un espacio de trabajo. El lanzador que crea un espacio de trabajo, con el encabezado **Start Working**, no lo muestra. El lanzador de una [bifurcación](/docs/agents/restart-and-fork/#fork-a-conversation) tampoco lo muestra.

1. Seleccione **Keep Draft** antes de enviar.
2. Escriba la primera tarea y haga clic en **Send**. El agente se inicia en una pestaña en segundo plano. El lanzador permanece abierto con un campo de mensaje vacío, y conserva la carpeta, el agente y los ajustes.
3. Escriba la siguiente tarea y envíela.

Con **Create New Worktree**, el lanzador sugiere un nombre de rama nuevo para cada agente, de modo que cada uno obtiene su propio worktree. Para conservar el borrador solo en un inicio concreto, presione `⌥⌘Enter` / `Ctrl+Alt+Enter`.

## Dar más carpetas al agente {#give-the-agent-more-folders}

Un agente puede trabajar en más de una carpeta, por ejemplo en una API y en su cliente.

1. Haga clic en el **+** situado junto a la carpeta (**Add Folder**), seleccione una segunda carpeta y haga clic en **Use Folder**.
2. Compruebe la ruta completa en la fila nueva. **Remove** quita la carpeta de la lista.

{{< screenshot src="agent-directories" alt="El lanzador con la carpeta payments-api y, en una fila inferior, una segunda carpeta telemetry-store con los botones Make Primary y Remove" caption="La carpeta de la primera fila es la carpeta principal. Las filas inferiores muestran las demás carpetas." >}}

La carpeta de la primera fila es la carpeta principal. El agente se inicia en ella, y el modo de Git se aplica a ella. **Make Primary** intercambia las dos carpetas. Puede añadir hasta 32 carpetas.

Los permisos del agente siguen aplicándose, por lo que el agente puede preguntar antes de leer o modificar un archivo de una carpeta añadida.

Hermes, Pi y Grok Build trabajan en una sola carpeta. Si selecciona Hermes o Pi después de añadir una carpeta, haga clic en **Use Primary Only**. Grok Build no logra iniciarse con más de una carpeta.

## Trabajar sin un proyecto {#work-without-a-project}

Una carpeta Scratch es una carpeta nueva que LeapMux crea para un solo agente o una sola terminal. En el lanzador, haga clic en **Scratch**, junto a la carpeta. Esto deselecciona las carpetas que había elegido. Si había añadido carpetas o cambiado el modo de Git, un mensaje ofrece **Undo**. Para volver a usar una carpeta propia, haga clic de nuevo en **Scratch**.

Los archivos permanecen en esa máquina después de cerrar la pestaña. Para volver a encontrarlos, haga clic en **View Folders** en el mensaje que aparece al cerrar la pestaña, o seleccione **Previous Scratch Folders** en la lista de carpetas. La lista muestra la antigüedad de cada carpeta.

En las pestañas que abre usted, LeapMux elimina una carpeta Scratch solo cuando usted lo pide. Haga clic en **Delete** junto a la carpeta en **Previous Scratch Folders**, o marque la casilla cuando [elimine el espacio de trabajo](/docs/workspace/archive-and-delete/#decide-what-a-deletion-takes-with-it). En ambos casos se eliminan todos los archivos de la carpeta, y esta acción no se puede deshacer. En una carpeta Scratch creada por una [ejecución de una automatización](/docs/automations/runs/#cleanup-of-old-runs), la limpieza automática elimina la carpeta junto con la ejecución, a menos que usted haya asumido el control de la pestaña o la haya anclado.

La carpeta nueva contiene una subcarpeta llamada `.leapmux`. LeapMux usa esa subcarpeta para reconocer la carpeta Scratch cuando vuelva a abrirla. Si una herramienta necesita una carpeta vacía, cree una subcarpeta para esa herramienta.

**Conserve `.leapmux` si quiere volver a abrir la carpeta Scratch.** Si elimina esa subcarpeta, también se eliminan los planes y los archivos subidos que estén guardados en ella. Para borrar los archivos temporales, elimine solo `.leapmux/tmp`.

Una carpeta Scratch no tiene modo de Git, y usted no puede reanudar ni bifurcar una conversación en ella.

## Definir el título o abrir el agente debajo de otra pestaña {#set-the-title-or-open-the-agent-under-another-tab}

Haga clic en **Options**, en la fila situada encima del campo de mensaje, para ver los ajustes que la mayoría de los inicios no necesitan:

- **Placement:** **Top-level**, o **Child tab** para abrir el agente debajo de otra pestaña.
- **Title:** el nombre de la pestaña. LeapMux sugiere uno.
- **Resume an existing session:** Continúe una conversación anterior. Consulte [Reanudar una sesión anterior](/docs/agents/restart-and-fork/#resume-an-old-session).
- **Start without the memory of the workspace** (iniciar sin la memoria del espacio de trabajo): El agente no recibe ni las instrucciones ni las entradas de este espacio de trabajo. Use esta opción para obtener una opinión independiente. El agente sí recibe las instrucciones y las entradas del repositorio, de su rol y del ámbito **You** (usted), y puede leer las demás con un comando. La casilla aparece mientras la [memoria compartida](/docs/workspace/shared-memory/) está activada, pero no en el lanzador de un espacio de trabajo nuevo.

Muse Code añade aquí **Folder trust**, que decide si el agente carga la configuración del proyecto.

## Iniciar un agente desde la línea de comandos {#start-an-agent-from-the-command-line}

Para ver qué agentes ofrece una máquina junto con sus modelos, sus proveedores de modelos y los valores predeterminados de sus opciones, ejecute:

```sh
leapmux agent providers --options
```

Pase un nombre de proveedor (como `leapmux agent providers claude --options`) para inspeccionar un solo agente, o añada `--refresh` para sondear el agente en vivo.

Este comando crea un worktree del repositorio `~/src/shop` para la rama `fix-login`, inicia Claude Code en él y envía el primer mensaje:

```sh
leapmux agent open --provider claude --dir ~/src/shop --worktree fix-login --message "Fix the failing login test"
```

Añada `--role <role>` para asignar un rol al agente y `--role-agent <number>` para elegir un agente concreto de la lista del rol. `leapmux agent open --role <role>` muestra una nota en la salida de error estándar con el programa, el modelo, el nivel de esfuerzo, los permisos, las opciones y la máquina con los que se inició el agente. El resultado muestra el ID del agente. Otros comandos, como `leapmux agent send`, usan este ID. Consulte [`leapmux agent open`](/docs/reference/commands/agents/#leapmux-agent-open) para ver todas las opciones.

## Páginas relacionadas {#related}

- [Chatear con un agente](/docs/agents/chat/): qué puede hacer usted mientras el agente está en ejecución.
- [Permisos y aprobaciones](/docs/agents/permissions/): qué hace el agente sin preguntar.
- [Ejecutar agentes en paralelo](/docs/guides/parallel-agents/): reparta una tarea entre varios agentes.
- [Abrir una pestaña](/docs/workspace/open-a-tab/): borradores, pestañas hijas y un inicio que no se completó.
