---
title: "Tiles y ventanas flotantes"
description: "Coloque un agente, su diff y una terminal uno junto a otro: divida un tile, cree una cuadrícula, use ventanas flotantes y oculte las barras laterales."
type: docs
weight: 5
source_blob: b3ec1d1c847e1f8af8ef275596b2049a1ac17476
---

Un tile es un área de la ventana con su propia barra de pestañas, y muestra una pestaña a la vez. Esta página muestra cómo dividir la ventana en varios tiles y cómo mostrar una pestaña en una ventana flotante sobre ellos, para ver varias pestañas a la vez.

LeapMux conserva la disposición de cada espacio de trabajo. Muestra la misma disposición en [todos sus dispositivos](/docs/workspace/workspaces/#use-a-workspace-on-several-devices), excepto en un teléfono, que muestra un tile a la vez.

{{< screenshot src="tabs-tiling-layout" alt="Espacio de trabajo con tres tiles: un agente de programación a la izquierda, el diff de un archivo en la parte superior derecha y una terminal en la parte inferior derecha" caption="Un agente, el diff de su cambio y una terminal en tres tiles." >}}

## Colocar dos pestañas una junto a otra {#put-two-tabs-side-by-side}

1. Haga clic en **Split Vertically**, en el extremo derecho de la barra de pestañas. A la derecha se abre un tile nuevo con el texto “No tabs in this tile.” (no hay pestañas en este tile).
2. Haga clic con el botón derecho en una pestaña y seleccione **Move to Tile**. Elija el tile vacío. Si prefiere abrir allí una pestaña nueva, haga clic en el tile. En él aparece el lanzador, que es el formulario para abrir una pestaña.

El nombre de una división describe la línea divisoria:

| Botón | Resultado | Atajo |
| --- | --- | --- |
| **Split Vertically** | Dos tiles, uno junto a otro | `⇧⌘\` / `Ctrl+Shift+\` |
| **Split Horizontally** | Dos tiles, uno encima del otro | `⌘\` / `Ctrl+\` |

Las pestañas del tile original permanecen en el tile izquierdo o en el superior. Puede volver a dividir un tile, hasta un máximo de tres niveles. A partir de ahí, el tile ya no tiene botones de división. Una ventana flotante no tiene ese límite.

{{< video-clip src="tiling-floating-layout" alt="Demostración animada: se divide un tile en dos, uno junto a otro y luego uno encima del otro, se selecciona Move to Tile para dos pestañas de archivo, se extrae la pestaña del agente a una ventana flotante, se mueve la ventana a la parte inferior derecha y se hace translúcida, se vuelve a acoplar la pestaña con Move to Tile y se ejecutan las pruebas en la terminal Quake" caption="Divida los tiles, mueva pestañas a los tiles nuevos y muestre el agente en una ventana flotante por encima." >}}

Un tile de menos de 172 píxeles de ancho tiene un solo botón **`…`** en lugar de los demás. Su menú abre una pestaña nueva, divide o cierra el tile y contiene **Make a 2×2 Grid**. No tiene ningún comando para sacar una pestaña a una ventana flotante. Para ello, presione `⇧⌘O` / `Ctrl+Shift+O`.

## Cambiar el tamaño de un tile {#change-the-size-of-a-tile}

Arrastre la línea situada entre dos tiles. Un tile conserva al menos el 5 % del espacio que comparte con los tiles contiguos.

## Crear una cuadrícula {#make-a-grid}

Una cuadrícula divide un tile en filas y columnas en un solo paso.

1. Haga clic en **Make Grid**, en el extremo derecho de la barra de pestañas.
2. Haga clic en la celda que indica el tamaño, por ejemplo, 2 × 2. Para una cuadrícula mayor, escriba el número de filas y de columnas, hasta 20 de cada una, y haga clic en **Create**.

{{< screenshot src="tile-grid-popover" alt="Selector de cuadrícula de 6 por 9 celdas con 3 por 4 celdas seleccionadas, y dos campos para las filas y las columnas con un botón Create" caption="Seleccione el tamaño con el puntero, o escriba las filas y las columnas." >}}

Las pestañas del tile original pasan a la celda superior izquierda. Las demás celdas quedan vacías.

## Cerrar un tile {#close-a-tile}

1. Haga clic en **Close Tile**, en el extremo derecho de la barra de pestañas. Una cuadrícula tiene un único botón **Close Grid** en su celda superior derecha. Este botón cierra toda la cuadrícula.
2. Si el tile tiene pestañas, se abre el cuadro de diálogo **Close Tabs**. Elija qué hacer con ellas:
   - **Move Tabs** conserva las pestañas. Pasan al tile contiguo o al único tile que reemplaza a la cuadrícula.
   - **Close N Tabs** cierra las pestañas. Esto detiene sus agentes y shells.

No puede cerrar el último tile de un espacio de trabajo.

## Mostrar una pestaña sobre los tiles {#float-a-tab-above-the-tiles}

Una ventana flotante muestra una pestaña sobre los tiles, dentro de la ventana de LeapMux.

{{< screenshot src="floating-window" alt="Espacio de trabajo con tres tiles y una ventana flotante de terminal, transparente, sobre la esquina inferior derecha" caption="Una terminal flotante sobre los tiles. Puede leer el texto situado detrás." >}}

1. Seleccione la pestaña.
2. Haga clic en **Pop Out to Floating Window**, en el extremo derecho de la barra de pestañas, o presione `⇧⌘O` / `Ctrl+Shift+O`.

Para devolver la pestaña a la ventana principal, haga clic en **Pop In to Main Window** o vuelva a presionar las mismas teclas mientras la ventana flotante tenga el foco.

| Para | Haga esto |
| --- | --- |
| Mover la ventana | Arrastre su barra de título. Si la acerca a un borde, la ventana se adhiere a él. |
| Cambiar su tamaño | Arrastre un borde o una esquina |
| Hacerla transparente | Gire la rueda de desplazamiento sobre su barra de título, hasta un mínimo del 20 % de opacidad |
| Mostrar varias pestañas en ella | Seleccione **Move to Tile** en el menú de cada pestaña y elija la ventana, o divida la ventana |
| Cerrarla | Haga clic en **×** en su barra de título. Si tiene pestañas, elija entre **Move Tabs** y **Close N Tabs**. |

Cuando saca la última pestaña de una ventana flotante de un solo tile, LeapMux cierra la ventana si queda vacía y no tiene ningún borrador. Si llega otra pestaña durante el traslado, la ventana permanece abierta.

## Usar el lanzador en un tile pequeño {#use-the-launcher-in-a-small-tile}

Al hacer clic en un tile vacío, aparece el lanzador. Un tile pequeño no tiene espacio para el formulario, así que muestra solo los botones **Agent**, **Terminal** y **Browser**. Un tile muy pequeño, o un tile cuyo formulario usted ya empezó a rellenar, muestra un solo botón: **New Tab** o **Resume Draft**. Haga clic en un botón, y LeapMux abre el formulario sobre todos los tiles. Presione `Esc` o haga clic en **Exit Full View** para volver al tile.

Para usar el formulario grande en cualquier tile, presione `⇧⌘F` / `Ctrl+Shift+F`.

## Mostrar u ocultar las barras laterales {#show-or-hide-the-sidebars}

La barra lateral izquierda contiene sus espacios de trabajo y sus Workers. La barra lateral derecha contiene los archivos, los artefactos y las tareas en segundo plano de la pestaña actual.

- **Ocultar o mostrar:** Presione `⇧⌘[` / `Ctrl+Shift+[` para la barra lateral izquierda y `⇧⌘]` / `Ctrl+Shift+]` para la derecha. Los dos botones de barra lateral de la barra de título hacen lo mismo.
- **Cambiar el ancho:** Arrastre el borde de la barra lateral.

LeapMux también oculta las barras laterales cuando necesitan más de la mitad de la ventana. Vuelven a aparecer cuando la ventana es lo bastante ancha.

## Disposición en un teléfono {#layout-on-a-phone}

Una ventana de menos de 768 píxeles de ancho muestra un tile a la vez. No tiene divisiones, cuadrículas ni ventanas flotantes. La disposición del espacio de trabajo no cambia, por lo que una ventana mayor sigue mostrando todos los tiles.

Deslice el dedo hacia la derecha para abrir la barra lateral izquierda, y hacia la izquierda para abrir la derecha. Consulte [Usar un teléfono u otro equipo](/docs/machines/phone-and-other-devices/).

{{< video-clip src="phone-agent" alt="Demostración animada de LeapMux en el navegador de un teléfono: un agente pregunta qué estrategia de jitter debe usar, el usuario responde con dos toques, y el agente edita el código, compila el módulo y termina su respuesta con un diagrama del backoff" caption="Responda a un agente con dos toques en un teléfono." >}}

## Páginas relacionadas {#related}

- [Pestañas](/docs/workspace/tabs/): mueva, cierre y vuelva a abrir una pestaña.
- [Terminales](/docs/workspace/terminals/#quake-terminal): muestre un shell sobre sus tiles con una sola tecla.
- [Comandos de disposición](/docs/reference/commands/layout-and-windows/): divida tiles y mueva ventanas desde un script.
