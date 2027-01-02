---
title: "Pestañas"
description: "Cambie de una pestaña a otra en un espacio de trabajo, cambie el nombre de una pestaña, ciérrela, vuelva a abrirla o muévala, y encuentre una que ya no ve."
type: docs
weight: 3
source_blob: 6e6fa239f3be1ef846ae0225719944796c15dd61
---

Una pestaña muestra un elemento, como una conversación con un agente o un archivo. Esta página muestra cómo cambiar entre las pestañas de un espacio de trabajo y cómo cerrarlas, volver a abrirlas y moverlas. Para iniciar una nueva, consulte [Abrir una pestaña](/docs/workspace/open-a-tab/).

Las pestañas están en tiles. Un tile es un área rectangular de la ventana con su propia barra de pestañas, y muestra una pestaña a la vez. Para ver varias pestañas a la vez, [divida el tile](/docs/workspace/layout/).

## Tipos de pestañas {#types-of-tabs}

| Tipo | Qué muestra |
| --- | --- |
| Agente | [Una conversación con un agente de programación](/docs/agents/chat/) |
| Terminal | [Un shell](/docs/workspace/terminals/) |
| Navegador | [Una página web en vivo que usan usted y sus agentes](/docs/workspace/browser/) |
| Computer | [Un escritorio que usan usted y sus agentes](/docs/workspace/computer/) |
| Archivo | [Un archivo o su diff de Git, de solo lectura](/docs/workspace/files-and-diffs/) |
| Imagen | Una imagen de la respuesta de un agente |
| Artefacto | [Una versión de un informe, un diagrama o un archivo](/docs/workspace/artifacts/) |
| Grupo de artefactos (Artifact Group) | [Una carpeta de artefactos relacionados](/docs/workspace/artifact-groups/) |
| Biblioteca de artefactos (Artifacts Library) | [Todos sus artefactos](/docs/workspace/artifacts/) |
| Uso (Usage) | [Tokens, costos y límites](/docs/agents/usage/). Un espacio de trabajo tiene como máximo una pestaña de este tipo. |
| Chats paralelos (Side Chats) | [Sus preguntas al margen de las conversaciones con sus agentes](/docs/agents/side-chats/#find-a-side-chat-again). Un espacio de trabajo tiene como máximo una pestaña de este tipo. |
| Memoria (Memory) | [Entradas, instrucciones y roles compartidos](/docs/workspace/shared-memory/). Un espacio de trabajo tiene como máximo una pestaña de este tipo. |
| Automatización (Automation) | [Ejecuciones, configuración y versiones de una automatización guardada](/docs/automations/runs/) |
| Intento anterior (Previous Attempt) | [La conversación anterior al cambio de agente, en modo de solo lectura](/docs/agents/restart-and-fork/#switch-agents-with-failover) |
| Vista general (Overview) | [Trabajo en curso y actividad reciente](/docs/workspace/attention/#open-overview). Un espacio de trabajo tiene como máximo una pestaña de este tipo. |
| Búsqueda (Search) | [Una búsqueda y sus resultados](/docs/workspace/search/#compare-searches). Puede comparar varias búsquedas en tiles distintos. |

[Preferencias](/docs/preferences/settings/) se abre en una pestaña de la ventana actual. Si cambia de espacio de trabajo en una pantalla ancha, la pestaña sigue visible junto al nuevo espacio de trabajo.

## Cambiar de una pestaña a otra {#switch-between-tabs}

- **En el mismo tile:** Haga clic en la pestaña. Las teclas `⇧⌘[` y `⇧⌘]` / `Ctrl+Shift+[` y `Ctrl+Shift+]` llevan a la pestaña anterior y a la siguiente. En LeapMux Desktop, `Ctrl+Shift+Tab` y `Ctrl+Tab` hacen lo mismo.
- **Retroceder y avanzar en el historial:** Presione `⌘[` y `⌘]` en macOS, o `Alt+←` y `Alt+→` en Windows y Linux, o use **Go Back** y **Go Forward** en la barra de título. Consulte [Navegar hacia atrás y hacia adelante](#navigate-back-and-forward).
- **En otro tile o en otro espacio de trabajo:** Haga clic en la pestaña en la barra lateral izquierda.
- **En un teléfono:** Toque el nombre de la pestaña actual, en la parte superior, para ver las pestañas de este tile. Para una pestaña de otro tile, abra la barra lateral izquierda.

Cuando una barra de pestañas tiene más pestañas de las que caben, desplácese por ella con la rueda de desplazamiento.

La barra de pestañas subraya la pestaña seleccionada. Una marca de verificación indica la pestaña actual en la barra lateral y en la lista de pestañas del teléfono.

Un punto en una pestaña indica que hay algo que todavía no ha visto. El punto desaparece cuando abre la pestaña.

Un script o un agente puede [mostrar un estado en su pestaña](/docs/cli/inside-a-tab/). Cuando indica un porcentaje, el distintivo se va llenando a medida que avanza el trabajo. En un teléfono, toque el nombre de la pestaña para ver el porcentaje que representa el anillo.

Sitúe el puntero sobre el título de una pestaña o sobre el distintivo de estado para ver el título completo, el estado y el progreso. También puede ver si la pestaña está anclada y cuántas pestañas hijas directas tiene.

En una pestaña de agente, sitúe el puntero sobre el icono, el título o el distintivo de estado en la barra de pestañas, la lista de pestañas o la barra lateral. **Agent Info** muestra los detalles de la sesión y el distintivo de estado, si lo hay, sin cambiar de pestaña. Mueva el puntero a la tarjeta y haga clic en el botón de copia situado junto al valor que desea copiar.

Cuando una [pestaña hija](/docs/workspace/open-a-tab/#open-a-child-tab) usa un checkout o una carpeta distintos de los de la pestaña padre, la barra lateral muestra un icono de rama o de carpeta antes del título de la pestaña hija. Sitúe el puntero sobre el icono para ver la ubicación. Si el espacio de trabajo no está archivado, haga clic en el icono para abrir el menú de esa ubicación.

## Navegar hacia atrás y hacia adelante {#navigate-back-and-forward}

LeapMux guarda un recorrido hacia atrás y hacia adelante de los lugares que visita entre espacios de trabajo, pestañas y vistas dentro de las pestañas.

### Retroceder y avanzar {#step-back-and-forward}

- **Teclado:** Presione `⌘[` y `⌘]` en macOS, o `Alt+←` y `Alt+→` en Windows y Linux. En macOS, `⌘←` y `⌘→` también retroceden y avanzan fuera de campos de texto, editores y terminales, y `⌃-` y `⌃⇧-` funcionan en cualquier lugar. Las teclas físicas `BrowserBack` y `BrowserForward` funcionan en todas partes, excepto al ejecutar LeapMux en Firefox.
- **Ratón:** Haga clic en los botones laterales de retroceso y avance de su ratón.
- **Barra de título y menú:** Haga clic en **Go Back** y **Go Forward** en la barra de título. En LeapMux Desktop en macOS, el menú **Go** de la barra de menús contiene los mismos comandos.
- **En un teléfono:** Abra el menú superior izquierdo para acceder a **Go Back**, **Go Forward** y **Navigation History…**, o use las flechas **Go Back** y **Go Forward** en la parte superior de la lista de pestañas.

### Saltar a un lugar anterior {#jump-to-an-earlier-place}

Haga clic con el botón derecho o mantenga presionado **Go Back** o **Go Forward** en la barra de título para abrir **Navigation History**, y haga clic en cualquier visita para saltar directamente a ella. Las visitas posteriores aparecen encima del separador, la visita actual tiene una marca de verificación y las visitas anteriores aparecen debajo. Cuando la lista contiene más de 8 visitas, aparece un campo de filtro en la parte superior.

{{< screenshot src="navigation-history-popover" alt="La barra de título con las flechas Go Back y Go Forward junto a la lista abierta Navigation History, que muestra Test shell encima del separador, backoff.go con las líneas L12-L16 marcado como visita actual, y Check retries y Telemetry debajo." caption="Haga clic con el botón derecho o mantenga presionado Go Back o Go Forward en la barra de título para saltar a cualquier visita reciente." >}}

También puede abrir la [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) (`⌘K` / `Ctrl+K`, o presionar `Shift` dos veces) y seleccionar una entrada en **Navigation History**, que aparece justo debajo de los elementos que requieren su atención. Para abrir la lista **Navigation History** desde el teclado, asigne una tecla a **Show Navigation History…** en **Preferences → Keyboard Shortcuts**.

{{< screenshot src="command-palette-navigation-history" alt="La paleta de comandos con la sección Navigation History en la parte superior, donde backoff.go en Payments #L12-L16 aparece resaltado, seguido de Check retries y Telemetry, encima de Workspaces and tabs y Commands." caption="Las visitas recientes aparecen en la parte superior de la paleta de comandos con su espacio de trabajo y su ubicación dentro de la pestaña." >}}

### Qué restaura el historial {#what-history-restores}

- **Espacios de trabajo, pestañas y borradores:** Retroceder o avanzar cambia de espacio de trabajo, abre borradores y lleva el foco a la pestaña que visitó. Cuando la pestaña de destino ya está visible en otro tile dividido, LeapMux lleva el foco a ese tile y muestra brevemente un contorno resaltado alrededor.
- **Ubicaciones dentro de las pestañas:** El historial restaura su posición dentro de una pestaña, incluidas la posición de desplazamiento y los saltos en un chat, las ubicaciones en archivos (rutas, líneas seleccionadas, diffs y posiciones de desplazamiento), los archivos de un grupo de artefactos, las vistas de uso y el chat paralelo seleccionado. Para volver solo al lugar donde empezó a saltar dentro del chat actual, use **Go Back in Chat** (`⌥⌘B` / `Ctrl+Alt+B`).
- **Pestañas de navegador:** Mientras una [pestaña de navegador](/docs/workspace/browser/) tiene el foco, retroceder o avanzar recorre primero el historial propio de esa página web. Cuando la página llega al principio o al final de su historial, el paso siguiente continúa por su historial de LeapMux.

### Local en cada ventana {#local-to-each-window}

El historial de navegación permanece local en cada ventana y en cada perfil de navegador web, y no se sincroniza entre dispositivos. LeapMux conserva hasta 100 visitas en memoria y guarda las últimas 50 visitas entre recargas de página de esa ventana.

## Notificaciones de pestañas {#tab-notifications}

Haga clic con el botón derecho en una pestaña de agente o de terminal y abra **Notifications** para elegir cómo le avisa LeapMux sobre esa pestaña:

- **Normal:** Muestra el punto de actividad sin leer, la [lista de novedades](/docs/workspace/attention/) y las alertas de escritorio de las terminales, y reproduce el sonido de fin de turno. Las pestañas que abre en la aplicación se inician en este modo, incluidas las pestañas hijas.
- **Delegated to Parent:** Disponible en una [pestaña hija](/docs/workspace/open-a-tab/#open-a-child-tab). Suprime el punto de actividad sin leer, la lista de novedades, el sonido de fin de turno y las alertas de escritorio de las terminales mientras la pestaña padre está activa. Si la pestaña hija espera respuesta a una solicitud de aprobación o a una pregunta y la pestaña padre se detiene o permanece inactiva, LeapMux le muestra a usted esa solicitud o pregunta. Si envía un mensaje o escribe en la pestaña, esta vuelve a **Normal**. Si la mueve al nivel superior o a otro espacio de trabajo sin su pestaña padre, también cambia a **Normal**.
- **Muted:** Suprime todas las notificaciones de la pestaña, incluidas las solicitudes de aprobación y los mensajes de `leapmux notify` enviados desde esa pestaña, hasta que vuelva a cambiar el modo. Una [tarjeta de revisión o pregunta sobre la memoria compartida, los roles o los valores predeterminados de inicio](/docs/workspace/attention/#review-changes-to-memory-roles-and-launch-defaults) y una [ejecución de una automatización](/docs/automations/runs/#notifications-and-attention) en espera siguen apareciendo en la lista, porque solo usted puede revisarlas o responder a ellas.

Una pestaña silenciada muestra una campana tachada junto a su título en la barra lateral y en la barra de pestañas. Una pestaña delegada muestra una flecha de retorno junto a su título.

## Cambiar el nombre de una pestaña {#rename-a-tab}

Haga doble clic en una pestaña de agente o de terminal, escriba un nombre y presione `Enter`. Las demás pestañas toman su nombre de lo que muestran, por lo que no puede cambiarlo.

Una pestaña de agente nueva tiene un nombre generado, como `Agent Gabe`. Cuando el agente guarda un plan, la pestaña recibe el título del plan. LeapMux nunca cambia un nombre que usted escribió.

## Anclar una pestaña {#pin-a-tab}

Ancle una pestaña para mantenerla al principio de su lista y protegerla contra el cierre. Haga clic con el botón derecho en la pestaña en la barra de pestañas o en la barra lateral izquierda y seleccione **Pin Tab**. También puede asignar una tecla a **Toggle Pin Tab** en **Preferences → Keyboard Shortcuts**.

- **Orden:** Al anclar una pestaña, esta se coloca al final de las pestañas ancladas de su mismo nivel en el orden manual. Un criterio de orden automático sigue aplicándose dentro de cada conjunto de pestañas.
- **Tiles estrechos:** Los tiles normales mantienen el título completo de la pestaña junto al icono de anclaje. Los tiles estrechos de solo iconos muestran tanto el icono de la pestaña como el icono de anclaje.
- **Protección contra el cierre:** Las pestañas ancladas ocultan **×**, ignoran el clic con el botón central y `Delete`, y desactivan **Close** en el menú de la pestaña. LeapMux tampoco cierra una pestaña padre, un tile, una ventana flotante ni un worktree mientras alguna pestaña en su interior esté anclada, y la [limpieza automática de automatizaciones](/docs/automations/runs/#cleanup-of-old-runs) conserva las ejecuciones cuya pestaña esté anclada. **Close All Viewers** omite las pestañas de visor ancladas. Al eliminar un espacio de trabajo, también se cierran las pestañas ancladas que contiene.
- **Mover pestañas:** Use **Move to Tile**, arrastre la fila de la barra lateral a otro espacio de trabajo o seleccione **Move Tabs** al cerrar un tile. La pestaña permanece anclada en el nuevo tile.

Para desanclar una pestaña, haga clic con el botón derecho en ella y seleccione **Unpin Tab**, o presione la tecla asignada a **Toggle Pin Tab**. Puede volver a cerrar la pestaña. En el orden manual, la pestaña pasa al principio de las pestañas no ancladas.

No puede anclar ni desanclar una pestaña de un espacio de trabajo archivado. Desarchive primero el espacio de trabajo.

## Cerrar una pestaña {#close-a-tab}

Haga clic en **×** en la pestaña, o haga clic en ella con el botón central. También puede presionar `⌘W` / `Ctrl+W`, pero un navegador web puede usar esta combinación de teclas para cerrar su propia página.

Cuando la pestaña se cierra, su agente o su shell se detiene. Sus archivos permanecen en el disco. El escritorio virtual de una pestaña de Computer termina con ella. Las aplicaciones de ese escritorio también terminan, y usted pierde el trabajo sin guardar que haya en ellas.

LeapMux le pregunta antes en estos casos:

| Cuadro de diálogo | Cuándo se abre |
| --- | --- |
| **Close Tab** | El agente sigue trabajando, o la terminal sigue ejecutando un programa. O bien una pestaña de Computer tiene un escritorio virtual o una grabación. |
| **Close Last Tab** | La pestaña es la última de un worktree, o de una rama con trabajo que puede perder. Consulte [Cerrar la última pestaña de un checkout](/docs/workspace/close-and-delete-worktrees/#close-the-last-tab-of-a-checkout). |
| **Close Tabs** | La pestaña tiene [pestañas hijas](/docs/workspace/open-a-tab/#open-a-child-tab), o usted cierra un tile que tiene pestañas. |

{{< screenshot src="busy-tab-close-dialog" alt="Cuadro de diálogo Close Tab con el texto “This agent is still working. Closing the tab stops it.” y los botones Cancel y Close Anyway" caption="LeapMux pregunta antes de detener un agente que está trabajando." >}}

En los dos primeros cuadros de diálogo, **Close Anyway** requiere un segundo clic, para que no cierre una pestaña por accidente.

No puede cerrar una pestaña de un espacio de trabajo archivado. Desarchive primero el espacio de trabajo.

## Volver a abrir una pestaña cerrada {#reopen-a-closed-tab}

Use una de estas formas para volver a abrir la última pestaña que cerró:

- Abra el menú de la flecha de la barra de pestañas y seleccione **Reopen Closed Tab**.
- Haga clic con el botón derecho en una pestaña y seleccione **Reopen Closed Tab**.
- Presione `⇧⌘T` / `Ctrl+Shift+T`. Un navegador web reserva esta combinación de teclas para sí mismo, así que allí use un menú.
- Haga clic en **Undo** en el mensaje que aparece durante 5 segundos después de cerrar una pestaña. LeapMux muestra este mensaje solo cuando cerró la pestaña sin un cuadro de diálogo.

Repita la acción para volver a abrir la pestaña que cerró antes de esa. Cada navegador conserva su propia lista: las últimas 20 pestañas cerradas de cada espacio de trabajo, durante un máximo de 30 días.

| Pestaña cerrada | Qué recupera |
| --- | --- |
| Agente | La conversación, en la misma carpeta |
| Agente de una [ejecución de una automatización](/docs/automations/runs/#what-belongs-to-a-run-and-when-it-ends) terminada | La conversación. El programa del agente se inicia cuando usted envía un mensaje. |
| Agente sin conversación | Un borrador con los mismos ajustes |
| Terminal | Un shell nuevo en la misma carpeta, sin la salida anterior |
| Navegador | La misma dirección |
| Archivo, imagen o artefacto | La misma vista |
| Grupo de artefactos | La galería del grupo |
| Memoria o vista general | La vista con su selección inicial |
| Automatización | Las ejecuciones de la automatización guardada |
| Intento anterior | La misma conversación, si sigue disponible |
| Búsqueda | Una búsqueda nueva con la consulta vacía |
| Pestaña padre con sus pestañas hijas | Todas ellas, en el mismo grupo |

LeapMux no puede volver a abrir una pestaña mientras la máquina de esa pestaña está sin conexión. La lista no incluye las pestañas cuyo worktree eliminó junto con ellas.

## Mover una pestaña {#move-a-tab}

La barra lateral determina el orden. Léala de arriba abajo, incluidas las pestañas hijas de los grupos cerrados. Cada tile muestra sus propias pestañas en ese orden, con todas sus pestañas ancladas primero. Por ello, una pestaña hija anclada puede aparecer antes que su pestaña padre en la barra de pestañas. La lista en un teléfono usa el mismo orden.

Los borradores permanecen junto a las pestañas donde los abrió. No tienen ninguna fila en la barra lateral. Cuando un borrador abre una pestaña, la pestaña nueva recibe su propia fila en la barra lateral.

| Para | Haga esto |
| --- | --- |
| Cambiar el orden | [Seleccione Manual para Tabs](/docs/workspace/workspaces/#arrange-the-rows). Arrastre una fila de la barra lateral al borde superior o inferior de otra fila que esté bajo la misma pestaña padre o en la misma ubicación. Mantenga separadas las pestañas ancladas y las no ancladas. |
| Mover una pestaña padre y sus pestañas hijas en la lista | Arrastre la pestaña padre. La línea de colocación situada después de otra pestaña padre aparece debajo de todas las pestañas hijas de esta última. |
| Convertir una pestaña en pestaña hija | Suéltela sobre el centro de un agente o de una terminal cuando vea **Make Child of** y el título. |
| Mover a otro tile o a una ventana flotante | Haga clic con el botón derecho en la pestaña, seleccione **Move to Tile** y elija un destino según su posición y su pestaña actual. Para añadir un destino, [divida un tile](/docs/workspace/layout/) primero. El orden de la barra lateral no cambia. |
| Mover a otro espacio de trabajo | Arrastre la fila de la barra lateral sobre ese espacio de trabajo. Compruebe después las relaciones entre pestañas padre e hijas. |

En un teléfono, toque la pestaña actual en la parte superior y seleccione **Arrange in Sidebar**. Arrastre la fila con el icono de arrastre de la derecha. Mantenga presionada una pestaña para abrir su menú. Con el teclado, coloque el foco en una fila de la barra lateral y presione `⌥↑` o `⌥↓` / `Alt+↑` o `Alt+↓`. Presione `Esc` para cancelar un arrastre.

### Mover un checkout a su propio espacio de trabajo {#move-a-checkout-to-its-own-workspace}

Asigne a un checkout su propio espacio de trabajo cuando un mismo espacio de trabajo contenga dos trabajos distintos. Abra el menú **`⋯`** del checkout en la barra lateral y seleccione una de estas opciones:

- **Move Checkout to New Workspace** mueve todas las pestañas del checkout a un espacio de trabajo nuevo y lo abre. El título es el nombre de la rama, o el de la carpeta del repositorio si el checkout está en la rama predeterminada o no está en ninguna rama.
- **Archive Checkout Tabs…** también mueve las pestañas y, después, archiva el espacio de trabajo nuevo. Los agentes y las terminales de esas pestañas se detienen.

El menú tiene estos comandos solo cuando el espacio de trabajo tiene también pestañas en otra ubicación. Si LeapMux no puede mover una pestaña, un mensaje indica cuántas pestañas no se movieron. En ese caso, el espacio de trabajo nuevo se abre, y LeapMux no lo archiva.

En la línea de comandos, `leapmux workspace move-checkout <workspace> <path>` mueve las pestañas de un checkout. Añada `--archive` para archivar el espacio de trabajo nuevo.

## Si algo sale mal {#if-something-goes-wrong}

### El orden cambió {#the-order-changed}

LeapMux muestra un movimiento antes de que el Hub lo confirme. Si el Hub rechaza un movimiento, LeapMux restaura el orden y mantiene los movimientos posteriores que sigan siendo válidos. Si ve “The order changed” (el orden cambió), compruebe las filas y vuelva a mover la pestaña.

Si el Hub no confirmó un movimiento, compruebe el orden actual antes de volver a intentarlo. Al mover un checkout, compruebe ambos espacios de trabajo y las relaciones entre pestañas padre e hijas. LeapMux deja abierto el espacio de trabajo nuevo cuando no puede confirmar todos los cambios.

Puede seguir editando un borrador mientras LeapMux comprueba su tile (consulte [Borradores](/docs/workspace/open-a-tab/#drafts)).

### Una ubicación no tiene icono de arrastre {#a-location-has-no-grip}

Su dispositivo consulta al Worker a través del canal cifrado para identificar cada checkout o carpeta. El Hub guarda el orden por ID y no necesita las rutas. Si el Worker está sin conexión, puede mover solo ubicaciones que este dispositivo ya conozca. Inicie el Worker para identificar las demás. Si un anclaje sigue mostrando una advertencia, consulte [Una ubicación anclada muestra una advertencia](/docs/workspace/workspaces/#a-pinned-location-shows-a-warning).

### Una pestaña ha desaparecido {#a-tab-is-gone}

Compruebe estas causas en este orden:

1. **La pestaña está en otro espacio de trabajo.** Búsquela debajo de los demás espacios de trabajo en la barra lateral izquierda.
2. **La pestaña está en otro tile o en una ventana flotante.** Haga clic en la fila de la pestaña en la barra lateral para ir a ella.
3. **Usted cerró la pestaña.** Seleccione **Reopen Closed Tab** en el dispositivo donde la cerró. Si un agente o un script cerró la pestaña, no está en la lista. Inicie un agente nuevo en la misma carpeta y [reanude su sesión](/docs/agents/restart-and-fork/).
4. **El espacio de trabajo está archivado.** Busque el espacio de trabajo en la sección **Archived** y desarchívelo.

### La máquina de una pestaña está sin conexión {#the-machine-of-a-tab-is-offline}

Puede cerrar la pestaña. En ese caso, LeapMux no pregunta nada, porque no puede comprobar el agente ni los archivos. El agente o el shell se detiene cuando la máquina vuelve a conectarse.

## Páginas relacionadas {#related}

- [Tiles y ventanas flotantes](/docs/workspace/layout/): vea varias pestañas al mismo tiempo.
- [Abrir una pestaña](/docs/workspace/open-a-tab/): el lanzador, la carpeta de una pestaña nueva, las pestañas hijas y los borradores.
- [Comandos de espacios de trabajo y pestañas](/docs/reference/commands/workspaces-and-tabs/): mueva y cierre pestañas desde un script.
