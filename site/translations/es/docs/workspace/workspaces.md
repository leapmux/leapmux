---
title: "Espacios de trabajo"
description: "Cree, ancle, archive o elimine un espacio de trabajo, úselo en varios dispositivos, ancle carpetas y encuentre una pestaña en la barra lateral."
type: docs
weight: 1
source_blob: 4a20132d64bcd1e250c2cd20ca33e906d27292d6
---

Un **espacio de trabajo** contiene las pestañas de un trabajo concreto, como una funcionalidad nueva o la corrección de un error. Las pestañas pueden usar cualquier carpeta de cualquiera de sus máquinas. Esta página muestra cómo crear un espacio de trabajo, cómo encontrar una pestaña en él y cómo apartar el trabajo antiguo.

Usted ve un espacio de trabajo a la vez. Los agentes y las terminales de sus demás espacios de trabajo siguen en ejecución. Un espacio de trabajo pertenece a su cuenta, y no puede compartirlo con otra persona. Solo sus dispositivos y sus Workers tienen la clave que descifra el título. La página [Modelo de confianza](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) indica qué protección ofrece esta clave.

## Crear un espacio de trabajo {#create-a-workspace}

Un espacio de trabajo empieza con su primera pestaña. LeapMux crea el espacio de trabajo cuando se abre esa pestaña.

1. Haga clic en **New Workspace** (**+**), junto a **In Progress**, en la barra lateral izquierda, o presione `⌥⌘N` / `Ctrl+Alt+N`. El lanzador se abre bajo el encabezado **Start Working**. El lanzador es el formulario para abrir una pestaña.
2. Elija la máquina y la carpeta, y [abra la primera pestaña](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-launcher" alt="El lanzador bajo el encabezado Start Working, con los botones para la máquina, la carpeta y Scratch, un mensaje para el agente y una nota que indica que la primera pestaña se abre en un espacio de trabajo nuevo" caption="La primera pestaña se abre en un espacio de trabajo nuevo." >}}

El espacio de trabajo nuevo se abre, y la barra lateral muestra su título. LeapMux usa como título el primero de estos elementos que exista:

1. El comienzo de su mensaje al agente.
2. El primer comando de una terminal.
3. La rama de un worktree nuevo.
4. El nombre de la carpeta.

Para cambiar el título, haga doble clic en él. Si va a otro espacio de trabajo antes de abrir la pestaña, LeapMux no crea ningún espacio de trabajo. El texto que escribió en el lanzador se conserva.

El menú **`⋯`** situado junto a **Workspaces** ofrece más formas de empezar:

- **En un repositorio:** Seleccione un repositorio bajo **New Workspace In**. El lanzador se abre en esa carpeta, con el último [modo de Git](/docs/workspace/worktrees-and-branches/#the-five-git-modes) que usó en ella. El menú enumera hasta ocho de los repositorios en uso en sus pestañas abiertas.
- **Sin un proyecto:** Seleccione **New Scratch Agent** o **New Scratch Terminal**. En ese caso, el lanzador usa una [carpeta Scratch](/docs/agents/start-an-agent/#work-without-a-project). El botón con la caja, junto a **In Progress**, hace lo mismo que **New Scratch Agent**. En una barra lateral ancha, como en un teléfono, este botón muestra **+ Scratch**.

{{< screenshot src="workspace-section-menu" alt="Menú de la sección Workspaces con New Workspace, New Scratch Agent, New Scratch Terminal, cuatro repositorios bajo New Workspace In, Filter Workspaces, Sort By, Collapse All, Expand All y Locate Active Tab" caption="El menú situado junto a Workspaces." >}}

## Orientarse en la barra lateral {#find-your-way-in-the-sidebar}

En la barra lateral, los espacios de trabajo anclados aparecen bajo **Pinned**, y los demás, bajo **In Progress**. Debajo de cada espacio de trabajo, la barra lateral agrupa las pestañas por ubicación:

- Un **checkout** es una copia de trabajo de un repositorio. Su fila muestra el repositorio y la rama, como `payments-api · main`.
- Una **carpeta** sin Git muestra su ruta.
- Una **carpeta Scratch** muestra `Scratch` y el nombre de la máquina en la que está.
- **Viewers** contiene las pestañas que no pertenecen a ninguna carpeta, como una imagen.

Muchos espacios de trabajo tienen una sola ubicación. En ese caso, la fila del espacio de trabajo muestra también la ubicación, como `Fix the login · fix-login`, y las pestañas aparecen directamente debajo. Si la ubicación tiene el mismo texto que el título, la fila lo muestra una sola vez.

{{< screenshot src="sidebar-workspaces" alt="Barra lateral izquierda con tres espacios de trabajo, uno de ellos abierto con tres checkouts y sus pestañas, la sección Archived, dos Workers y la sección Usage" caption="Cada espacio de trabajo enumera sus pestañas debajo del repositorio y la rama que usan." >}}

Una marca de verificación indica la pestaña que está viendo. El número situado al final de la fila de un espacio de trabajo indica cuántas pestañas abiertas tiene ese espacio de trabajo.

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
| Ocultar los espacios de trabajo que no necesita ahora | Seleccione **Filter Workspaces** en el menú de **Workspaces** y escriba una parte del título |
| Cambiar el orden | Seleccione **Sort By** en el menú de **Workspaces** |

La lista situada debajo del encabezado **Workspaces** contiene las [pestañas que requieren su atención](/docs/workspace/attention/) de todos los espacios de trabajo.

Para ordenar los espacios de trabajo a su gusto, deje seleccionado **Sort By → Manual** y arrastre una fila. No puede arrastrar una fila a otra posición mientras hay un filtro u otro criterio de orden activo. Un espacio de trabajo anclado permanece por encima de los demás.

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

## Mover un checkout a su propio espacio de trabajo {#move-a-checkout-to-its-own-workspace}

Asigne a un checkout su propio espacio de trabajo cuando un mismo espacio de trabajo contenga dos trabajos distintos. Abra el menú **`⋯`** del checkout en la barra lateral y seleccione una de estas opciones:

- **Move Checkout to New Workspace** mueve todas las pestañas del checkout a un espacio de trabajo nuevo y lo abre. El título es el nombre de la rama, o el de la carpeta del repositorio si el checkout está en la rama predeterminada o no está en ninguna rama.
- **Archive Checkout Tabs…** también mueve las pestañas y, después, archiva el espacio de trabajo nuevo. Los agentes y las terminales de esas pestañas se detienen.

El menú tiene estos comandos solo cuando el espacio de trabajo tiene también pestañas en otra ubicación. Si LeapMux no puede mover una pestaña, un mensaje indica cuántas pestañas no se movieron. En ese caso, el espacio de trabajo nuevo se abre, y LeapMux no lo archiva.

En la línea de comandos, `leapmux workspace move-checkout <workspace> <path>` mueve las pestañas de un checkout. Añada `--archive` para archivar el espacio de trabajo nuevo.

## Archivar o eliminar un espacio de trabajo {#archive-or-delete-a-workspace}

Archive un espacio de trabajo cuando quiera conservar sus historiales. Elimínelo cuando no los necesite.

| | **Archive** | **Delete** |
| --- | --- | --- |
| Agentes y terminales en ejecución | Se detienen | Se detienen |
| Pestañas, historiales y disposición | Se conservan en modo de solo lectura | Se pierden |
| Archivos, ramas y worktrees | Permanecen en el disco | Permanecen en el disco, excepto una carpeta Scratch que usted decida eliminar |
| Forma de recuperarlo | **Unarchive** | Ninguna |

{{< callout type="warning" >}}
La eliminación de un espacio de trabajo no se puede deshacer.
{{< /callout >}}

1. Abra el menú **`⋯`** del espacio de trabajo.
2. Seleccione **Archive** o **Delete**.
3. Confirme la acción en el cuadro de diálogo.

Cuando elimina un espacio de trabajo que usa una [carpeta Scratch](/docs/agents/start-an-agent/#work-without-a-project), el cuadro de diálogo tiene una casilla para eliminar también la carpeta. Esta opción elimina todos los archivos de la carpeta, y la acción no se puede deshacer. La casilla no aparece mientras la máquina está sin conexión.

También puede arrastrar el espacio de trabajo a la sección **Archived**. Se abre el mismo cuadro de diálogo.

Si una máquina está sin conexión en ese momento, sus agentes y terminales se detienen cuando vuelve a conectarse.

Un espacio de trabajo archivado pasa a la sección **Archived**. Puede leer sus historiales, pero no puede enviar un mensaje, abrir una pestaña ni cambiar de rama.

Para continuar el trabajo, seleccione **Unarchive** en el menú del espacio de trabajo. LeapMux vuelve a iniciar sus agentes y reanuda las colas de estos. El turno que se detuvo al archivar no continúa, así que indique al agente que siga. Para iniciar un shell nuevo en una terminal, presione `Enter` en ella.

El menú **`⋯`** situado junto a **Archived** tiene dos comandos más. **Unarchive All** restaura todos los espacios de trabajo archivados. **Empty Archive…** elimina todos los espacios de trabajo archivados.

Un espacio de trabajo eliminado deja sus worktrees en el disco. Para eliminarlos, consulte [Limpiar los worktrees antiguos](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees). Para conocer los demás eventos que detienen un agente, consulte [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/).

## Usar un espacio de trabajo en varios dispositivos {#use-a-workspace-on-several-devices}

Verá los mismos espacios de trabajo en todos los navegadores y en todas las instancias de LeapMux Desktop que inician sesión en el mismo Hub con su cuenta. Un cambio en un dispositivo aparece de inmediato en los demás. Si dos dispositivos cambian lo mismo en el mismo momento, se conserva el cambio posterior.

| Igual en todos los dispositivos | Independiente en cada dispositivo |
| --- | --- |
| Los espacios de trabajo, sus títulos, su orden y sus anclajes | El espacio de trabajo, el tile y la pestaña que está viendo |
| Las pestañas y sus títulos | El texto que escribió pero no envió |
| Los tiles, sus tamaños y las ventanas flotantes | Los [borradores](/docs/workspace/open-a-tab/#drafts) y la lista de pestañas cerradas |
| Los agentes, las terminales y su salida | El criterio de orden, los filtros y los grupos cerrados de la barra lateral |

Para abrir los espacios de trabajo de su equipo en un teléfono o en otro equipo, consulte [Usar un teléfono u otro equipo](/docs/machines/phone-and-other-devices/).

Solo la última ventana que usted usó [reproduce el sonido de fin de turno](/docs/workspace/attention/#hear-when-a-turn-ends).

## Si algo sale mal {#if-something-goes-wrong}

### LeapMux no confirmó el espacio de trabajo nuevo {#leapmux-did-not-confirm-the-new-workspace}

La conexión con el Hub puede fallar mientras LeapMux crea un espacio de trabajo. En ese caso, el lanzador muestra el error y conserva el texto que escribió. Vuelva a iniciar la pestaña. Si el espacio de trabajo ya existe, LeapMux lo usa, por lo que no se crea un segundo espacio de trabajo.

Si el espacio de trabajo se abre sin una disposición, haga clic en **Retry Load**.

### Una fila muestra “Locked workspace” {#a-row-shows-locked-workspace}

Este dispositivo no tiene la clave que descifra el título. Aun así, puede abrir el espacio de trabajo y usar sus pestañas. La sección [Un dispositivo no puede leer los títulos](/docs/preferences/account/#a-device-cannot-read-the-titles) muestra cómo obtener la clave.

### Una ubicación anclada muestra una advertencia {#a-pinned-location-shows-a-warning}

Coloque el puntero sobre la fila para ver la ruta guardada y el motivo. Después, use el menú de la fila.

| Etiqueta | Significado | Qué hacer |
| --- | --- | --- |
| **Missing** | La carpeta no está en la ruta guardada. | Vuelva a poner la carpeta en esa ruta y seleccione **Retry**. |
| **Inaccessible** | LeapMux no puede leer la carpeta. | Corrija los permisos y seleccione **Retry**. |
| **Replaced** | La ruta contiene otra carpeta u otro repositorio. | Abra allí una pestaña, ancle la fila nueva y desancle la fila anterior. |

Puede desanclar una fila incluso mientras la máquina de esa fila está sin conexión. Si un espacio de trabajo muestra el botón **Retry Pin Change**, el Hub no confirmó la última acción de anclar o desanclar. Haga clic en el botón para enviarla de nuevo.

### Un segundo dispositivo no muestra un cambio {#a-second-device-does-not-show-a-change}

1. Compruebe que ambos dispositivos usan el mismo Hub y la misma cuenta.
2. Compruebe que ambos dispositivos muestran el mismo espacio de trabajo.
3. Recargue la página, o reinicie LeapMux Desktop, en el dispositivo que muestra el estado anterior.

## Páginas relacionadas {#related}

- [Pestañas](/docs/workspace/tabs/): cierre, vuelva a abrir y mueva las pestañas de un espacio de trabajo.
- [Worktrees y ramas](/docs/workspace/worktrees-and-branches/): asigne a cada agente su propia copia del repositorio.
- [Comandos de espacios de trabajo y pestañas](/docs/reference/commands/workspaces-and-tabs/): cree, archive y exporte espacios de trabajo desde un script.
