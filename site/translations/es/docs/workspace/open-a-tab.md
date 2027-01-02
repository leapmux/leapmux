---
title: "Abrir una pestaña"
description: "Abra un agente, una terminal o una página web en una pestaña nueva: use el lanzador, elija la carpeta, agrupe pestañas y recupere un borrador."
type: docs
weight: 2
source_blob: fcc2025d52131ba8e489304317a1402f22fd2257
---

Un agente, una terminal o una página web nuevos se inician en su propia pestaña. Esta página muestra cómo abrir una pestaña, en qué carpeta se inicia y cómo mantener una pestaña auxiliar debajo de su pestaña padre.

Para cerrar, volver a abrir o mover una pestaña abierta, consulte [Pestañas](/docs/workspace/tabs/).

## Usar el lanzador {#use-the-launcher}

1. En la barra de pestañas de un tile, haga clic en **New Agent**, **New Terminal**, **New Browser** o **New Computer**. El **lanzador** se abre en el tile. El lanzador es el formulario que inicia una pestaña.
2. Rellene el formulario.
3. Haga clic en el botón del formulario, por ejemplo, **Open Terminal**. La pestaña nueva reemplaza al formulario.

En el orden manual, una pestaña nueva se coloca después de la pestaña desde la que usted la abrió cuando ninguna de las dos está anclada y ambas pertenecen a la misma lista. En caso contrario, pasa al final de su lista. Un [criterio de orden automático](/docs/workspace/workspaces/#arrange-the-rows) puede colocarla en otra posición.

En un tile estrecho y en un teléfono aparece un solo botón **+** en lugar de los cuatro botones. Haga clic en él y seleccione **Agent**, **Terminal**, **Browser** o **Computer** en el lanzador.

{{< screenshot src="tab-bar-more-menu" alt="Tile estrecho con un solo botón + y un menú abierto que enumera agentes, terminales con tres shells, Browser, Side Chats, Reopen Closed Tab y dos opciones Advanced" caption="Un tile estrecho con el botón + y el menú de la flecha abierto." >}}

La flecha situada junto a los botones abre un menú. Seleccione en él un agente o un shell para iniciarlo de inmediato en la carpeta de la pestaña actual.

El atajo para un agente es `⌘N` / `Ctrl+N`, y para una terminal, `⌘T` / `Ctrl+T`. En un navegador web, use los botones, porque la mayoría de los navegadores [reservan estas teclas para sí mismos](/docs/preferences/keyboard-shortcuts/#keys-that-a-web-browser-keeps-for-itself).

Para abrir una pestaña igual a otra que ya tiene, haga clic con el botón derecho en esta última y seleccione **New Tab with Same Settings**:

- En el caso de un agente, LeapMux inicia una conversación nueva con el mismo agente, la misma carpeta, el mismo modelo, el mismo nivel de esfuerzo y los mismos permisos. Para conservar también la conversación, use [**Fork Agent…**](/docs/agents/restart-and-fork/).
- En el caso de una terminal, LeapMux inicia el mismo shell en la misma carpeta. No vuelve a ejecutar el primer comando.

### La carpeta de una pestaña nueva {#the-folder-of-a-new-tab}

El lugar desde el que abre una pestaña determina la máquina y la carpeta de esa pestaña:

| Desde dónde abre la pestaña | Dónde se inicia |
| --- | --- |
| La barra de pestañas, o un atajo como `⌘N` / `Ctrl+N` | En la carpeta de la pestaña actual de ese tile |
| El menú de una pestaña | En la carpeta de esa pestaña |
| El menú de un checkout en la barra lateral izquierda | En la carpeta raíz del checkout |
| El menú de una carpeta | En esa carpeta |
| Un tile vacío, o una pestaña sin carpeta, como **Usage** | En la última carpeta que eligió en el lanzador en esa máquina |

Una terminal abierta desde el menú de una carpeta inicia su shell en esa carpeta, pero la pestaña conserva la carpeta de la pestaña desde la que la abrió. Por eso, **New Agent** desde esta terminal inicia el agente en la carpeta de la pestaña, y no en la carpeta del shell.

El lanzador muestra la carpeta, de modo que puede elegir otra antes de iniciar la pestaña. Cuando la pestaña actual está en un worktree, la pestaña nueva se inicia en el mismo worktree con **Use Current State**.

Cuando la carpeta de la pestaña actual ya no existe, el lanzador muestra la última carpeta que eligió en esa máquina. Cuando la máquina está sin conexión, el lanzador selecciona una máquina conectada y muestra la última carpeta que eligió en ella. Si todavía no ha elegido ninguna carpeta, muestra su carpeta personal.

LeapMux recuerda una carpeta solo cuando usted la elige en el lanzador. Una pestaña que se inicia en la carpeta de otra pestaña no cambia la carpeta recordada.

## Abrir una pestaña hija {#open-a-child-tab}

Una pestaña hija es una pestaña que la barra lateral muestra debajo de su pestaña padre. Úsela como apoyo para una tarea más larga, como un revisor o una ejecución de pruebas. Una pestaña hija puede usar una máquina, un repositorio o una rama distintos de los de su pestaña padre.

1. Haga clic con el botón derecho en la pestaña de un agente o de una terminal. En una pantalla táctil, manténgala presionada.
2. Seleccione **New Child Tab…**.
3. En el lanzador, seleccione **Agent**, **Terminal** o **File** y abra la pestaña.

Para cambiar el grupo de una pestaña abierta, use el mismo menú:

- **Make Child Tab…** coloca la pestaña debajo de una pestaña padre. También puede arrastrar la fila de la pestaña en la barra lateral hasta el centro de un agente o de una terminal. Use los bordes para [cambiar el orden](/docs/workspace/tabs/#move-a-tab).
- **Change Tab Parent…** selecciona otra pestaña padre.
- **Move to Top Level** separa la pestaña de su pestaña padre.

Solo un agente o una terminal puede ser una pestaña padre. Una pestaña hija que abre en la aplicación usa notificaciones en modo **Normal**. Una pestaña hija que un agente o un script abre con `--child` o `--parent` se inicia en modo **Delegated to Parent**, de modo que la pestaña padre gestiona las alertas de la pestaña hija hasta que usted tome el control o la pestaña padre se detenga (consulte [Pestañas](/docs/workspace/tabs/#tab-notifications)). Cuando mueve una pestaña hija al nivel superior o a otro espacio de trabajo sin su pestaña padre, una pestaña delegada vuelve a **Normal**.

Cuando cierra una pestaña padre, LeapMux también cierra todas sus pestañas hijas. El cuadro de diálogo **Close Tabs** las enumera antes, junto con el trabajo que se detiene. Para mantener abierta una pestaña hija, muévala al nivel superior antes de cerrar la pestaña padre.

## Borradores {#drafts}

Un borrador es una pestaña que usted todavía no ha iniciado. Cuando escribe en el lanzador y pasa a otra pestaña, LeapMux conserva el borrador en la barra de pestañas. Un punto marca un borrador con cambios.

- Los borradores se conservan en este navegador durante un máximo de 30 días, incluso después de recargar la página. Los demás dispositivos no los muestran.
- Un archivo que adjuntó a un borrador no se conserva después de recargar la página.
- Si escribió algo para un agente y después abre una terminal, LeapMux conserva el texto sin usar como un borrador cerrado. Haga clic en **Restore** en el mensaje, o use [**Reopen Closed Tab**](/docs/workspace/tabs/#reopen-a-closed-tab).
- `Esc` cierra el borrador. **Undo** y **Reopen Closed Tab** recuperan un borrador con cambios.

Si cierra un tile con borradores que modificó, LeapMux le pregunta qué hacer con ellos. Seleccione **Move Drafts to Surviving Tile** para conservarlos.

Puede seguir escribiendo mientras el Hub comprueba un cambio en la disposición. Solo el inicio de una pestaña que necesite el tile nuevo espera confirmación. Puede abrir una pestaña en otro tile que no haya cambiado.

Si el Hub rechaza el cambio, el borrador vuelve a su tile original con las ediciones que usted hizo. Si LeapMux no puede confirmar dónde abrir la pestaña, compruebe el tile antes de hacer clic en **Use This Tile** e iniciar la pestaña.

## Si LeapMux no confirmó que se abrió una pestaña {#if-leapmux-did-not-confirm-that-a-tab-opened}

La conexión puede fallar mientras se abre una pestaña. En ese caso, el agente o el shell pueden estar en ejecución aunque usted no vea ninguna pestaña, así que no los inicie por segunda vez. Abra el lanzador, busque **Pending launches** y haga clic en **Retry Same Launch**. LeapMux solicita el resultado del primer inicio y no vuelve a enviar su mensaje ni su comando.

## Páginas relacionadas {#related}

- [Iniciar un agente](/docs/agents/start-an-agent/): los campos del lanzador para un agente.
- [Pestañas](/docs/workspace/tabs/): cambie de una pestaña a otra, y cierre, vuelva a abrir o mueva pestañas.
- [Comandos de espacios de trabajo y pestañas](/docs/reference/commands/workspaces-and-tabs/): abra una pestaña desde un script.
