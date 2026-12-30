---
title: "Espacios de trabajo"
description: "Cree espacios de trabajo, agrúpelos por repositorio, úselos en varios dispositivos, ancle carpetas y encuentre una pestaña en la barra lateral."
type: docs
weight: 1
source_blob: 7eee982d8486bbd0aed7d49de821ff8d8370e968
---

Un **espacio de trabajo** contiene las pestañas de un trabajo concreto, como una funcionalidad nueva o la corrección de un error. Las pestañas pueden usar cualquier carpeta de cualquiera de sus máquinas. Esta página muestra cómo crear un espacio de trabajo, cómo encontrar una pestaña en él y cómo mantener ordenada la barra lateral.

Usted ve un espacio de trabajo a la vez. Los agentes y las terminales de sus demás espacios de trabajo siguen en ejecución. Un espacio de trabajo pertenece a su cuenta, y no puede compartirlo con otra persona. [Sus máquinas guardan el título](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles), y el Hub no puede leerlo.

## Crear un espacio de trabajo {#create-a-workspace}

Un espacio de trabajo empieza con su primera pestaña. LeapMux crea el espacio de trabajo cuando se abre esa pestaña.

1. Haga clic en **New Workspace** (**+**), junto a **Workspaces**, en la barra lateral izquierda, o presione `⌥⌘N` / `Ctrl+Alt+N`. El lanzador se abre con un saludo encima del formulario. LeapMux elige un saludo al azar para cada borrador nuevo.
2. Elija la máquina y la carpeta, y [abra la primera pestaña](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-launcher" alt="El lanzador con los botones para la máquina, la carpeta y Scratch, un mensaje para el agente y una nota que indica que la primera pestaña se abre en un espacio de trabajo nuevo" caption="La primera pestaña se abre en un espacio de trabajo nuevo." >}}

El espacio de trabajo nuevo se abre, y la barra lateral muestra su título. LeapMux usa como título el primero de estos elementos que exista:

1. El comienzo de su mensaje al agente.
2. El primer comando de una terminal.
3. La rama de un worktree nuevo.
4. El nombre de la carpeta.

Para cambiar el título, haga doble clic en él. Una de sus máquinas debe estar en línea para que pueda cambiarlo. Si va a otro espacio de trabajo antes de abrir la pestaña, LeapMux no crea ningún espacio de trabajo. El texto que escribió en el lanzador se conserva.

El menú **`⋯`** situado junto a **Workspaces** ofrece más formas de empezar:

- **En un repositorio:** Seleccione un repositorio bajo **New Workspace In**. El lanzador se abre en esa carpeta, con el último [modo de Git](/docs/workspace/worktrees-and-branches/#the-five-git-modes) que usó en ella. El menú enumera hasta ocho de los repositorios en uso en sus pestañas abiertas.
- **Sin un proyecto:** Seleccione **New Scratch Agent** o **New Scratch Terminal**. En ese caso, el lanzador usa una [carpeta Scratch](/docs/agents/start-an-agent/#work-without-a-project). El botón con el icono de una caja, junto a **Workspaces**, hace lo mismo que **New Scratch Agent**. Si la barra lateral es ancha, el botón muestra **Scratch**.
- **Según un horario o una comprobación:** Seleccione **New Automation…** para crear una [automatización](/docs/automations/) con su propio espacio de trabajo.

{{< screenshot src="workspace-section-menu" alt="Menú de la sección Workspaces con New Workspace, New Scratch Agent, New Scratch Terminal, New Automation…, repositorios bajo New Workspace In, Filter Workspaces, Compact Indentation, opciones de orden para espacios de trabajo, checkouts y carpetas, y pestañas, Collapse All, Expand All, Locate Active Tab y Memory…" caption="El menú situado junto a Workspaces." >}}

## Orientarse en la barra lateral {#find-your-way-in-the-sidebar}

En la barra lateral, los espacios de trabajo anclados aparecen primero, bajo **Pinned**. Una línea los separa de los demás. Debajo de cada espacio de trabajo, la barra lateral agrupa las pestañas por ubicación:

- Un **checkout** es una copia de trabajo de un repositorio. Su fila muestra el repositorio y la rama, como `payments-api · main`.
- Una **carpeta** sin Git muestra su ruta.
- Una **carpeta Scratch** muestra `Scratch` y el nombre de la máquina en la que está.
- **Viewers** contiene las pestañas que no pertenecen a ninguna carpeta, como una imagen.

Muchos espacios de trabajo tienen una sola ubicación. En ese caso, la fila del espacio de trabajo muestra también la ubicación, como `Fix the login · fix-login`, y las pestañas aparecen directamente debajo. Si la ubicación tiene el mismo texto que el título, la fila lo muestra una sola vez.

{{< screenshot src="sidebar-workspaces" alt="Barra lateral izquierda con tres espacios de trabajo, uno de ellos abierto con tres checkouts y sus pestañas, la sección Archived, dos Workers y la sección Usage" caption="Cada espacio de trabajo enumera sus pestañas debajo del repositorio y la rama que usan." >}}

Una marca de verificación indica la pestaña que está viendo. El distintivo a la derecha de cada espacio de trabajo indica cuántas pestañas tiene abiertas. **No tabs** significa que aún hay un checkout o una carpeta anclados en ese espacio de trabajo. **Empty** significa que no hay pestañas abiertas ni elementos anclados.

| Para | Haga esto |
| --- | --- |
| Ir a un espacio de trabajo | Haga clic en su título |
| Ir a una pestaña de cualquier espacio de trabajo | Haga clic en la pestaña |
| Encontrar un espacio de trabajo o una pestaña por su nombre | Abra la [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) con `⇧⌘P` / `Ctrl+Shift+P` |
| Mostrar la pestaña actual en la barra lateral | Haga clic en el punto de mira situado junto a **Workspaces** |
| Mostrar otra pestaña de la barra de pestañas en la barra lateral | Haga clic con el botón derecho en la pestaña y seleccione **Locate in Sidebar** |
| Cambiar el nombre de un espacio de trabajo | Haga doble clic en su título |
| Mantener un espacio de trabajo en la parte superior | Seleccione **Pin Workspace** en su menú |
| Abrir el menú de una fila | Haga clic en **`⋯`**, o haga clic con el botón derecho en la fila |
| Ocultar los espacios de trabajo que no necesita ahora | Seleccione **Filter Workspaces** en el menú de **Workspaces** y escriba una parte del título (o del nombre del repositorio cuando **Group by Repository** está activado) |
| Cambiar el orden | Abra el menú situado junto a **Workspaces** y seleccione un nivel bajo **Sort By** |
| Dar más espacio a los títulos | Seleccione **Compact Indentation** en el menú de **Workspaces**. El cambio se aplica también a **Files**. |
| Apartar un espacio de trabajo terminado | [Archívelo o elimínelo](/docs/workspace/archive-and-delete/) |

La lista situada debajo del encabezado **Workspaces** contiene las [pestañas que requieren su atención](/docs/workspace/attention/) de todos los espacios de trabajo.

### Organizar las filas {#arrange-the-rows}

Abra el menú **`⋯`** situado junto a **Workspaces** o **Archived**. Bajo **Sort By**, seleccione un nivel. Cada nivel empieza en **Manual**.

| Nivel | Qué puede organizar | Otras opciones |
| --- | --- | --- |
| **Workspaces** | Espacios de trabajo de la misma sección y del mismo grupo, con los espacios de trabajo anclados primero | **Name**, **Recently active**, **Created** |
| **Checkouts and Folders** | Ubicaciones del mismo espacio de trabajo, incluidas las ubicaciones ancladas vacías | **Checkouts first**, **Name**, **Worker** |
| **Tabs** | Pestañas de la misma ubicación o bajo la misma pestaña padre, con las pestañas ancladas primero | **Title**, **Type**, **Created** |

Por ejemplo, seleccione **Title** para **Tabs** y deje **Checkouts and Folders** en **Manual**. Arrastre una carpeta por encima de un checkout. Las pestañas de la carpeta se mueven con ella y se mantienen en orden alfabético. Esas pestañas conservan sus tiles y sus carpetas.

En una pantalla táctil, arrastre una fila desde su icono de arrastre, situado a la derecha. Deslice el dedo sobre la etiqueta para desplazarse. Con el teclado, coloque el foco en una fila y presione `⌥↑` o `⌥↓` / `Alt+↑` o `Alt+↓`. Para mover un espacio de trabajo, borre primero el filtro. Un filtro no le impide [organizar pestañas](/docs/workspace/tabs/#move-a-tab) en un espacio de trabajo visible.

Hasta que usted organice las ubicaciones, LeapMux muestra los checkouts antes que las carpetas. Después de organizarlas, una ubicación nueva va al final. Un cambio de rama mantiene el checkout en su lugar. Una ubicación sin anclaje desaparece cuando sale de ella su última pestaña de nivel superior.

En un espacio de trabajo archivado que esté abierto puede cambiar el orden de las ubicaciones y de las pestañas. No puede cambiar la pestaña padre, el anclaje, el tile ni el espacio de trabajo de una pestaña. Al organizar las filas, los agentes, las terminales y las automatizaciones siguen detenidos.

## Agrupar los espacios de trabajo por repositorio {#group-the-workspaces-by-repository}

Para mostrar juntos los espacios de trabajo de cada repositorio, abra el menú **`⋯`** situado junto a **Workspaces** y seleccione **Workspaces → Group by Repository** bajo **Sort By**.

{{< screenshot src="workspaces-by-repository" alt="La barra lateral con un grupo por cada repositorio y, debajo, los grupos Several repositories y No repository" caption="Cada espacio de trabajo aparece en el grupo de su repositorio." >}}

Las carpetas de las pestañas y las [carpetas ancladas](#pin-a-repository-or-a-folder) determinan el grupo de un espacio de trabajo, así que no puede arrastrarlo a otro grupo. Después de los repositorios aparecen otros tres grupos:

- **Several repositories** (varios repositorios) contiene los espacios de trabajo con pestañas o carpetas ancladas en más de un repositorio.
- **No repository** (ningún repositorio) contiene los espacios de trabajo cuyas carpetas no están en Git.
- **Repository not known** (repositorio desconocido) aparece solo mientras una máquina está sin conexión, y solo si las carpetas de esa máquina nunca se han visto en este navegador.

Haga clic en el encabezado de un grupo para cerrarlo. Los espacios de trabajo anclados permanecen en **Pinned**, y los archivados no se agrupan. `leapmux workspace list --by-repository` muestra los mismos grupos.

## Anclar un repositorio o una carpeta {#pin-a-repository-or-a-folder}

La barra lateral muestra un checkout solo mientras una pestaña lo usa. Ancle el checkout para conservar su fila después de cerrar la última pestaña.

1. Abra el menú **`⋯`** del checkout o de la carpeta en la barra lateral.
2. Seleccione **Pin Checkout** o **Pin Folder**. La fila muestra un icono de anclaje.

{{< screenshot src="checkout-pins" alt="Menú de un checkout anclado en la barra lateral con New Tab Here, Inspect Changes, Unpin y los comandos de ramas y worktrees" caption="El menú de un checkout anclado." >}}

El menú de un checkout anclado tiene estos comandos:

- **New Tab Here** abre el lanzador para esta ubicación. Todas las filas tienen este comando.
- **Inspect Changes** muestra los archivos modificados del checkout en la sección **Files**. Para esto no necesita ninguna pestaña abierta.
- **Unpin** quita el anclaje. No modifica ningún archivo y no cierra ninguna pestaña.

Un checkout anclado permanece anclado cuando usted cambia de rama en él. Un anclaje no da a sus agentes acceso a la carpeta.

## Usar un espacio de trabajo en varios dispositivos {#use-a-workspace-on-several-devices}

Verá los mismos espacios de trabajo en todos los navegadores y en todas las instancias de LeapMux Desktop que inician sesión en el mismo Hub con su cuenta. El Hub comparte el orden manual. En cada dispositivo, **Workspaces** y **Archived** comparten los tres criterios de orden de ese dispositivo. Vuelva a seleccionar **Manual** para ver los cambios que otro dispositivo hizo en el orden.

| Igual en todos los dispositivos | Independiente en cada dispositivo |
| --- | --- |
| Los espacios de trabajo, sus títulos y sus anclajes | El espacio de trabajo, el tile y la pestaña que está viendo |
| Las pestañas, sus títulos y el orden manual en los tres niveles | El texto que escribió pero no envió |
| Los tiles, sus tamaños y las ventanas flotantes | Los [borradores](/docs/workspace/open-a-tab/#drafts) |
| Los agentes, las terminales y su salida | Los tres criterios de orden, los filtros y los grupos de la barra lateral |
| La [memoria compartida](/docs/workspace/shared-memory/) | La lista de pestañas cerradas |

Para abrir los espacios de trabajo de su equipo en un teléfono o en otro equipo, consulte [Usar un teléfono u otro equipo](/docs/machines/phone-and-other-devices/).

Solo la última ventana que usted usó [reproduce el sonido de fin de turno](/docs/workspace/attention/#hear-when-a-turn-ends).

## Si algo sale mal {#if-something-goes-wrong}

### LeapMux no confirmó el espacio de trabajo nuevo {#leapmux-did-not-confirm-the-new-workspace}

La conexión con el Hub puede fallar mientras LeapMux crea un espacio de trabajo. En ese caso, el lanzador muestra el error y conserva el texto que escribió. Vuelva a iniciar la pestaña. Si el espacio de trabajo ya existe, LeapMux lo usa, por lo que no se crea un segundo espacio de trabajo.

Si el espacio de trabajo se abre sin una disposición, haga clic en **Retry Load**.

### Un espacio de trabajo no tiene título {#a-workspace-has-no-title}

Los títulos se guardan en sus máquinas. Un navegador que ya cargó un título sigue mostrándolo sin conexión; de lo contrario, cuando ninguna máquina está en línea, la fila indica cuántas pestañas de cada tipo tiene el espacio de trabajo, por ejemplo “2 agents, 1 terminal”. Puede abrir el espacio de trabajo de todos modos. Inicie una de sus máquinas para volver a ver los títulos.

### Una ubicación anclada muestra una advertencia {#a-pinned-location-shows-a-warning}

Coloque el puntero sobre la fila para ver la ruta guardada y el motivo. Después, use el menú de la fila.

| Etiqueta | Significado | Qué hacer |
| --- | --- | --- |
| **Missing** | La carpeta no está en la ruta guardada. | Vuelva a poner la carpeta en esa ruta y seleccione **Retry**. |
| **Inaccessible** | LeapMux no puede leer la carpeta. | Corrija los permisos y seleccione **Retry**. |
| **Replaced** | La ruta contiene otra carpeta u otro repositorio. | Abra allí una pestaña, ancle la fila nueva y desancle la fila anterior. |

Cuando el Worker está sin conexión, aparece **Offline** a la derecha de la fila de cada carpeta o checkout anclado. Aunque el Worker esté sin conexión, puede desanclar la carpeta o el checkout. Si este dispositivo ya identificó la ubicación, puede moverla entre otras ubicaciones conocidas. Un anclaje que muestra solo **Pinned location** no tiene icono de arrastre. Inicie el Worker para identificar esa ubicación o para abrir una pestaña allí.

Si un espacio de trabajo muestra el botón **Retry Pin Change**, el Hub no confirmó la última acción de anclar o desanclar. Haga clic en el botón para enviarla de nuevo.

### Un segundo dispositivo no muestra un cambio {#a-second-device-does-not-show-a-change}

1. Compruebe que ambos dispositivos usan el mismo Hub y la misma cuenta.
2. Compruebe que ambos dispositivos muestran el mismo espacio de trabajo.
3. Recargue la página, o reinicie LeapMux Desktop, en el dispositivo que muestra el estado anterior.

## Páginas relacionadas {#related}

- [Pestañas](/docs/workspace/tabs/): cierre, vuelva a abrir y mueva pestañas, o asigne a un checkout su propio espacio de trabajo.
- [Archivar o eliminar un espacio de trabajo](/docs/workspace/archive-and-delete/): aparte el trabajo antiguo.
- [Worktrees y ramas](/docs/workspace/worktrees-and-branches/): asigne a cada agente su propia copia del repositorio.
- [Comandos de espacios de trabajo y pestañas](/docs/reference/commands/workspaces-and-tabs/): cree, enumere y archive espacios de trabajo desde un script.
