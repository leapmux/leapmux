---
title: "Espacios de trabajo"
description: "Cree un espacio de trabajo y úselo en varios dispositivos, encuentre la pestaña que le necesita, ancle un repositorio y archive o elimine trabajo antiguo."
type: docs
weight: 1
source_blob: 3b83e516b2926382b25b0139a6c37a1337afd93a
---

Un **espacio de trabajo** contiene las pestañas de un trabajo concreto, como una funcionalidad nueva o la corrección de un error. Esta página muestra cómo crear un espacio de trabajo, cómo encontrar una pestaña en él y cómo apartar el trabajo antiguo.

Usted ve un espacio de trabajo a la vez. Los agentes y las terminales de sus demás espacios de trabajo siguen en ejecución. Un espacio de trabajo pertenece a su cuenta, y no puede compartirlo con otra persona.

## Crear un espacio de trabajo {#create-a-workspace}

1. Abra el menú **`⋯`** situado junto a **Workspaces** en la barra lateral izquierda.
2. Seleccione **New Workspace…**, o presione `⌥⌘N` / `Ctrl+Alt+N`.
3. Conserve el título sugerido o escriba uno propio. El [Hub](/docs/getting-started/how-it-works/) puede leer el título, así que no incluya en él un secreto ni una ruta privada.
4. Haga clic en **Create**.

El espacio de trabajo nuevo se abre y muestra el lanzador. Este es el formulario en el que [abre la primera pestaña](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-section-menu" alt="Menú de la sección Workspaces con New Workspace, cuatro repositorios bajo New Workspace In, Filter Workspaces, Sort By, Collapse All, Expand All y Locate Active Tab" caption="El menú situado junto a Workspaces." >}}

Hay dos formas más rápidas:

- **Desde el lanzador:** Cuando no tiene ningún espacio de trabajo abierto, LeapMux muestra el lanzador bajo el encabezado **Start a Workspace**. Abra allí una pestaña. LeapMux crea el espacio de trabajo y le asigna un título de tres palabras aleatorias.
- **En un repositorio:** Seleccione un repositorio bajo **New Workspace In** en el mismo menú y haga clic en **Create**. El lanzador se abre en esa carpeta, con el último [modo de Git](/docs/workspace/worktrees-and-branches/#the-five-git-modes) que usó en ella. El menú enumera hasta ocho de los repositorios en uso en sus pestañas abiertas.

## Orientarse en la barra lateral {#find-your-way-in-the-sidebar}

Debajo de cada espacio de trabajo, la barra lateral agrupa las pestañas por ubicación:

- Un **checkout** es una copia de trabajo de un repositorio. Su fila muestra el repositorio y la rama, como `payments-api · main`.
- Una **carpeta** sin Git muestra su ruta.
- **Viewers** contiene las pestañas que no pertenecen a ninguna carpeta, como una imagen.

{{< screenshot src="sidebar-workspaces" alt="Barra lateral izquierda con tres espacios de trabajo, uno de ellos abierto con tres checkouts y sus pestañas, la sección Archived, dos Workers y la sección Usage" caption="Cada espacio de trabajo enumera sus pestañas debajo del repositorio y la rama que usan." >}}

Una marca de verificación indica la pestaña que está viendo. El distintivo a la derecha de cada espacio de trabajo indica cuántas pestañas tiene abiertas. **No tabs** significa que aún hay un checkout o una carpeta anclados en ese espacio de trabajo. **Empty** significa que no hay pestañas abiertas ni elementos anclados.

| Para | Haga esto |
| --- | --- |
| Ir a un espacio de trabajo | Haga clic en su título |
| Ir a una pestaña de cualquier espacio de trabajo | Haga clic en la pestaña |
| Mostrar la pestaña actual en la barra lateral | Haga clic en el punto de mira situado junto a **Workspaces** |
| Mostrar otra pestaña de la barra de pestañas en la barra lateral | Haga clic con el botón derecho en la pestaña y seleccione **Locate in Sidebar** |
| Cambiar el nombre de un espacio de trabajo | Haga doble clic en su título |
| Abrir el menú de una fila | Haga clic en **`⋯`**, o haga clic con el botón derecho en la fila |
| Ocultar los espacios de trabajo que no necesita ahora | Seleccione **Filter Workspaces** en el menú de **Workspaces** y escriba una parte del título |
| Cambiar el orden | Seleccione **Sort By** en el menú de **Workspaces** |

Para ordenar los espacios de trabajo a su gusto, deje seleccionado **Sort By → Manual** y arrastre una fila. No puede arrastrar una fila a otra posición mientras hay un filtro u otro criterio de orden activo.

## Ver qué pestañas requieren su atención {#see-which-tabs-need-you}

LeapMux muestra una lista de novedades debajo del encabezado **Workspaces**. Abarca todos sus espacios de trabajo que no están archivados, con los elementos más urgentes al principio:

1. Agentes que esperan un permiso, una respuesta o la aprobación de un plan.
2. Errores, y terminales que finalizaron.
3. Turnos completados, y actividad nueva en las terminales. Un turno es el trabajo de un agente desde que usted envía un mensaje hasta la última respuesta del agente.

Haga clic en un elemento para ir a su pestaña, o presione `⇧⌘A` / `Ctrl+Shift+A` para ir al siguiente. La lista muestra dos elementos. Haga clic en **Show N More** para ver el resto.

Una solicitud permanece en la lista hasta que usted la responda o el agente la cancele. Para quitar cualquier otro elemento, haga clic en **×**. Cuando la lista tiene más de dos elementos, **Clear Done** quita todos los elementos del tercer grupo.

La lista no muestra los errores ni las novedades de una pestaña que está en su pantalla. También omite las [pestañas silenciadas y delegadas](/docs/workspace/tabs/#tab-notifications), salvo cuando una pestaña hija delegada espera respuesta a una solicitud de aprobación o a una pregunta y su pestaña padre se detiene o permanece inactiva.

Haga clic en la campana situada junto a **Workspaces** para ocultar o mostrar la lista. La campana desaparece cuando la lista está vacía. Una campana tachada significa que el sonido de fin de turno está desactivado.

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

También puede anclar un repositorio cuando crea un espacio de trabajo para él. Marque **Pin this checkout** en el cuadro de diálogo.

{{< screenshot src="new-workspace-dialog" alt="Cuadro de diálogo New Workspace con el título Rate limit middleware, la ruta de un repositorio y la casilla Pin this checkout" caption="El cuadro de diálogo muestra la ruta y el anclaje solo cuando eligió un repositorio en el menú." >}}

## Archivar o eliminar un espacio de trabajo {#archive-or-delete-a-workspace}

Archive un espacio de trabajo cuando quiera conservar sus historiales. Elimínelo cuando no los necesite.

| | **Archive** | **Delete** |
| --- | --- | --- |
| Agentes y terminales en ejecución | Se detienen | Se detienen |
| Pestañas, historiales y disposición | Se conservan en modo de solo lectura | Se pierden |
| Archivos, ramas y worktrees | Permanecen en el disco | Permanecen en el disco |
| Forma de recuperarlo | **Unarchive** | Ninguna |

{{< callout type="warning" >}}
La eliminación de un espacio de trabajo no se puede deshacer.
{{< /callout >}}

1. Abra el menú **`⋯`** del espacio de trabajo.
2. Seleccione **Archive** o **Delete**.
3. Confirme la acción en el cuadro de diálogo.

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

LeapMux reproduce el sonido de fin de turno solo en la última ventana que usted usó. Cada pestaña de su navegador web y cada ventana de escritorio cuentan como una ventana, sin importar qué espacio de trabajo muestre. Para silenciar un dispositivo, siga estos pasos en ese dispositivo:

1. Abra **Preferences → Notifications**.
2. Haga clic en **Account default** junto a **Turn-end sound** y seleccione **Override on This Device**. Sin este paso, la opción que elija a continuación se aplica a todos sus dispositivos.
3. Seleccione **None**.

## Si algo sale mal {#if-something-goes-wrong}

### LeapMux no confirmó el espacio de trabajo nuevo {#leapmux-did-not-confirm-the-new-workspace}

La conexión con el Hub puede fallar mientras LeapMux crea un espacio de trabajo. El espacio de trabajo puede existir aunque el cuadro de diálogo muestre un error. Haga clic en **Retry Same Creation**. LeapMux envía de nuevo la misma solicitud, por lo que no se crea un segundo espacio de trabajo.

Si el espacio de trabajo se abre sin una disposición, haga clic en **Retry Load**.

### Una ubicación anclada muestra una advertencia {#a-pinned-location-shows-a-warning}

Coloque el puntero sobre la fila para ver la ruta guardada y el motivo. Después, use el menú de la fila.

| Etiqueta | Significado | Qué hacer |
| --- | --- | --- |
| **Missing** | La carpeta no está en la ruta guardada. | Vuelva a poner la carpeta en esa ruta y seleccione **Retry**. |
| **Inaccessible** | LeapMux no puede leer la carpeta. | Corrija los permisos y seleccione **Retry**. |
| **Replaced** | La ruta contiene otra carpeta u otro repositorio. | Abra allí una pestaña, ancle la fila nueva y desancle la fila anterior. |

Cuando el Worker está sin conexión, aparece **Offline** a la derecha de la fila de cada carpeta o checkout anclado. Aunque el Worker esté sin conexión, puede desanclar la carpeta o el checkout. Cuando el Worker vuelva a conectarse, podrá volver a abrir una pestaña allí.

Si un espacio de trabajo muestra el botón **Retry Pin Change**, el Hub no confirmó la última acción de anclar o desanclar. Haga clic en el botón para enviarla de nuevo.

### Un segundo dispositivo no muestra un cambio {#a-second-device-does-not-show-a-change}

1. Compruebe que ambos dispositivos usan el mismo Hub y la misma cuenta.
2. Compruebe que ambos dispositivos muestran el mismo espacio de trabajo.
3. Recargue la página, o reinicie LeapMux Desktop, en el dispositivo que muestra el estado anterior.

## Páginas relacionadas {#related}

- [Pestañas](/docs/workspace/tabs/): cierre, vuelva a abrir y mueva las pestañas de un espacio de trabajo.
- [Worktrees y ramas](/docs/workspace/worktrees-and-branches/): asigne a cada agente su propia copia del repositorio.
- [Comandos de espacios de trabajo y pestañas](/docs/reference/commands/workspaces-and-tabs/): cree, archive y exporte espacios de trabajo desde un script.
