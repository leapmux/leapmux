---
title: "Pestañas"
description: "Cambie de una pestaña a otra en un espacio de trabajo, cambie el nombre de una pestaña, ciérrela, vuelva a abrirla o muévala, y encuentre una que ya no ve."
type: docs
weight: 3
source_blob: a43cf15ec3121e1e00bd300f609b190bb2d5f4c1
---

Una pestaña contiene un agente, una terminal, una página web o un archivo. Esta página muestra cómo cambiar entre las pestañas de un espacio de trabajo y cómo cerrarlas, volver a abrirlas y moverlas. Para iniciar una nueva, consulte [Abrir una pestaña](/docs/workspace/open-a-tab/).

Las pestañas están en tiles. Un tile es un área rectangular de la ventana con su propia barra de pestañas, y muestra una pestaña a la vez. Para ver varias pestañas a la vez, [divida el tile](/docs/workspace/layout/).

## Tipos de pestañas {#types-of-tabs}

| Tipo | Qué muestra |
| --- | --- |
| Agente | [Una conversación con un agente de programación](/docs/agents/chat/) |
| Terminal | [Un shell](/docs/workspace/terminals/) |
| Navegador | [Una página web en vivo que usan usted y sus agentes](/docs/workspace/browser/) |
| Archivo | [Un archivo o su diff de Git, de solo lectura](/docs/workspace/files-and-diffs/) |
| Imagen | Una imagen de la respuesta de un agente |
| Artefacto | [Una versión de un informe, un diagrama o un archivo](/docs/workspace/artifacts/) |
| Biblioteca de artefactos (Artifacts Library) | [Todos sus artefactos](/docs/workspace/artifacts/) |
| Uso (Usage) | [Tokens, costos y límites](/docs/agents/usage/). Un espacio de trabajo tiene como máximo una pestaña de este tipo. |

## Cambiar de una pestaña a otra {#switch-between-tabs}

- **En el mismo tile:** Haga clic en la pestaña. Las teclas `⌘[` y `⌘]` / `Ctrl+[` y `Ctrl+]` llevan a la pestaña anterior y a la siguiente.
- **En otro tile o en otro espacio de trabajo:** Haga clic en la pestaña en la barra lateral izquierda.
- **En un teléfono:** Toque el nombre de la pestaña actual, en la parte superior, para ver las pestañas de este tile. Para una pestaña de otro tile, abra la barra lateral izquierda.

Cuando una barra de pestañas tiene más pestañas de las que caben, desplácese por ella con la rueda de desplazamiento.

Un punto en una pestaña indica que hay algo que todavía no ha visto. El punto desaparece cuando abre la pestaña. Un script o un agente también puede mostrar un estado breve y su progreso en una pestaña (consulte [Comandos dentro de una pestaña](/docs/cli/inside-a-tab/)).

## Cambiar el nombre de una pestaña {#rename-a-tab}

Haga doble clic en una pestaña de agente o de terminal, escriba un nombre y presione `Enter`. Las demás pestañas toman su nombre de lo que muestran, por lo que no puede cambiarlo.

Una pestaña de agente nueva tiene un nombre generado, como `Agent Gabe`. Cuando el agente guarda un plan, la pestaña recibe el título del plan. LeapMux nunca cambia un nombre que usted escribió.

## Cerrar una pestaña {#close-a-tab}

Haga clic en **×** en la pestaña, o haga clic en ella con el botón central. También puede presionar `⌘W` / `Ctrl+W`, pero un navegador web puede usar esta combinación de teclas para cerrar su propia página.

Cuando la pestaña se cierra, su agente o su shell se detiene. Sus archivos permanecen en el disco.

LeapMux le pregunta antes en estos casos:

| Cuadro de diálogo | Cuándo se abre |
| --- | --- |
| **Close Tab** | El agente sigue trabajando, o la terminal sigue ejecutando un programa. |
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
| Agente sin conversación | Un borrador con los mismos ajustes |
| Terminal | Un shell nuevo en la misma carpeta, sin la salida anterior |
| Navegador | La misma dirección |
| Archivo, imagen o artefacto | La misma vista |
| Pestaña padre con sus pestañas hijas | Todas ellas, en el mismo grupo |

LeapMux no puede volver a abrir una pestaña mientras la máquina de esa pestaña está sin conexión. La lista no incluye las pestañas cuyo worktree eliminó junto con ellas.

## Mover una pestaña {#move-a-tab}

Arrastre la pestaña a uno de estos lugares:

- **Otra pestaña del mismo tile**, para cambiar el orden
- **La barra de pestañas de otro tile**, para moverla a ese tile
- **Un espacio de trabajo de la barra lateral izquierda**, para moverla a ese espacio de trabajo

El centro y los bordes de un tile no aceptan ninguna pestaña. Para colocar una pestaña junto a otra, divida primero el tile.

### Mover un checkout a su propio espacio de trabajo {#move-a-checkout-to-its-own-workspace}

Asigne a un checkout su propio espacio de trabajo cuando un mismo espacio de trabajo contenga dos trabajos distintos. Abra el menú **`⋯`** del checkout en la barra lateral y seleccione una de estas opciones:

- **Move Checkout to New Workspace** mueve todas las pestañas del checkout a un espacio de trabajo nuevo y lo abre. El título es el nombre de la rama, o el de la carpeta del repositorio si el checkout está en la rama predeterminada o no está en ninguna rama.
- **Archive Checkout Tabs…** también mueve las pestañas y, después, archiva el espacio de trabajo nuevo. Los agentes y las terminales de esas pestañas se detienen.

El menú tiene estos comandos solo cuando el espacio de trabajo tiene también pestañas en otra ubicación. Si LeapMux no puede mover una pestaña, un mensaje indica cuántas pestañas no se movieron. En ese caso, el espacio de trabajo nuevo se abre, y LeapMux no lo archiva.

En la línea de comandos, `leapmux workspace move-checkout <workspace> <path>` mueve las pestañas de un checkout. Añada `--archive` para archivar el espacio de trabajo nuevo.

## Si algo sale mal {#if-something-goes-wrong}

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
