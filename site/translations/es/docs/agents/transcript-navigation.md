---
title: "Encontrar un punto en un chat largo"
description: "Encuentre sus prompts, los errores y el primer mensaje nuevo de un chat largo con el encabezado, el esquema, el riel de desplazamiento y los atajos."
type: docs
weight: 6
source_blob: 67830f5eed1132d9766cb66a1cff778487a7629e
---

Esta página explica cómo encontrar un punto en un chat largo: uno de sus prompts, un error o el primer mensaje nuevo para usted. Todo ello funciona en el chat completo, también con los mensajes antiguos que el navegador todavía no ha cargado.

LeapMux marca los lugares importantes de un chat. Un lugar marcado es un *punto de referencia*: sus prompts y respuestas, el final de cada turno, los errores, los informes de los subagentes y las compactaciones del contexto.

{{< video-clip src="transcript-navigation" alt="El puntero se mueve sobre el riel de desplazamiento y abre una lista de los puntos cercanos, hace clic en uno para ir a él, pasa de un prompt a otro con los botones de flecha del encabezado, abre el esquema, lo filtra con Needs you y vuelve con el botón Back" caption="Salte con el riel de desplazamiento, pase de un prompt a otro con el encabezado, filtre el esquema y vuelva atrás." >}}

## Pasar de un prompt a otro {#move-between-your-prompts}

El encabezado situado encima del chat muestra el prompt al que corresponden los mensajes que aparecen en pantalla. Cuando varios turnos siguieron a un mismo prompt, también muestra el turno, como `turn 2 of 3`. En su extremo derecho hay tres botones:

- **Previous Prompt** (flecha hacia arriba) y **Next Prompt** (flecha hacia abajo) retroceden o avanzan un prompt. Las teclas son `⌥⌘↑` / `Ctrl+Alt+↑` y `⌥⌘↓` / `Ctrl+Alt+↓`. Después del último prompt, la flecha hacia abajo va al final del chat.
- **Go Back in Chat** (flecha curva, `⌥⌘B` / `Ctrl+Alt+B`) vuelve al lugar donde estaba antes de empezar a saltar por el chat, mientras que la acción global **Go Back** (`⌘[` / `Alt+←`) retrocede un salto a la vez. **Go Back in Chat** es de color verde azulado cuando hay un lugar al que volver.

Con `⌥⌘E` / `Ctrl+Alt+E`, puede saltar al siguiente error. La página [Atajos de teclado](/docs/preferences/keyboard-shortcuts/) enumera todas las teclas de un chat y explica cómo cambiarlas.

## Buscar y filtrar con el esquema {#search-and-filter-with-the-outline}

Haga clic en el encabezado, o presione `⌥⌘O` / `Ctrl+Alt+O`, para abrir el esquema (**Outline**). Enumera sus prompts, con el más reciente en primer lugar. Haga clic en una fila para ir a ese punto.

{{< screenshot src="transcript-outline-panel" alt="El esquema sobre la parte derecha de un chat, con 21 prompts, los filtros All, Needs you, Errors y Reports, el campo Filter prompts y una lista de prompts con su hora, su duración y su número de turnos" caption="El esquema muestra cada prompt con su hora, su duración y sus turnos." >}}

- Para encontrar un prompt por su texto, escriba en **Filter prompts**.
- Para ver qué ocurrió después de un prompt, haga clic en la flecha situada junto a él.
- Para ver solo algunos puntos de referencia, seleccione un filtro:
  - **Needs you** muestra los turnos terminados, interrumpidos y fallidos, y los errores del agente.
  - **Errors** muestra lo que falló: turnos, pasos individuales y errores del agente.
  - **Reports** muestra los informes de los subagentes.

Una compactación del contexto aparece en **All**, debajo del prompt al que siguió.

En un teléfono y en un tile estrecho, el esquema se abre cubriendo todo el ancho del chat. Toque fuera de él para cerrarlo.

## Saltar entre encabezados de un mensaje {#jump-between-headings-in-a-message}

Un mensaje largo en Markdown, un plan, un informe o un artefacto Markdown integrado con dos o más encabezados muestra un botón flotante **Show Table of Contents** en la parte superior derecha. Haga clic en él para abrir el panel **Contents**, seguir el encabezado activo al desplazarse por ese mensaje y saltar directamente a cualquier sección. Haga clic en **Minimize Table of Contents** o presione `Escape` para contraerlo de nuevo.

## Saltar con el riel de desplazamiento {#jump-with-the-scroll-rail}

El riel de desplazamiento es el borde derecho de un chat que es más largo que el tile. LeapMux oculta el riel mientras el chat no se mueve. Aparece cuando usted desplaza el chat o cuando mueve el puntero al borde derecho. El riel muestra el chat completo con pequeñas marcas:

| Marca | Qué muestra |
| --- | --- |
| Cuadrados a la derecha (verde azulado) | Sus prompts y sus respuestas. |
| Cuadrados a la izquierda | Turnos que terminaron (verde), que se interrumpieron (ámbar) o que fallaron (rojo), y errores del agente (rojo). |
| Sombreado en el centro | Otros eventos, como informes de subagentes y pasos fallidos. |
| Línea corta | Aquí empieza un día nuevo. |
| Línea verde azulada con un punto | El lugar donde usted dejó de leer. |
| Bloque gris | La parte del chat que aparece en pantalla. |

{{< screenshot src="transcript-scroll-rail-lens" alt="Un chat largo con marcas a lo largo de su borde derecho, y una lista junto al puntero que muestra dos prompts y dos turnos terminados con sus horas" caption="Una lista de los puntos de referencia cercanos al puntero se abre junto al riel de desplazamiento." >}}

Con un ratón:

1. Mueva el puntero al borde derecho del chat. Aparece el riel de desplazamiento, y una lista muestra los puntos de referencia cercanos al puntero.
2. Haga clic en una fila de la lista para ir a ese punto. Mientras el puntero está sobre la lista, la rueda de desplazamiento la recorre fila por fila.

En una pantalla táctil, o con el botón del ratón presionado:

1. En una pantalla táctil, desplace un poco el chat. El riel de desplazamiento aparece durante aproximadamente un segundo.
2. Mantenga presionado el riel y deslice hacia arriba o hacia abajo. El chat todavía no se mueve.
3. Cuando haya muchos puntos de referencia muy juntos, deslice hacia un lado para alejarse del riel. La lista muestra **Fine steps**, y cada movimiento recorre una distancia menor.
4. Suelte para saltar a la fila seleccionada. Para quedarse donde está, suelte sobre **Stay here**.

Arrastre el bloque gris para desplazarse como con una barra de desplazamiento normal.

## Continuar donde dejó de leer {#continue-where-you-stopped-reading}

LeapMux recuerda hasta dónde leyó usted en cada pestaña de agente. Cuando vuelve después de 10 minutos o más y han llegado mensajes nuevos, el encabezado muestra **New since** con la hora. Haga clic en ese texto para saltar al primer mensaje nuevo. El **×** situado al lado quita la marca.

{{< screenshot src="transcript-read-position" alt="Un chat con un botón en el encabezado que muestra New since y la hora, una línea verde azulada en el riel de desplazamiento y un separador con el mismo texto encima del primer prompt nuevo" caption="La misma marca está en el encabezado, en el chat y en el riel de desplazamiento." >}}

Una línea con el mismo texto separa los mensajes antiguos de los nuevos en el chat y en el esquema. Un espacio de trabajo archivado no muestra estas marcas.

## Usar la línea de comandos {#use-the-command-line}

[`leapmux agent landmarks`](/docs/reference/commands/agents/#leapmux-agent-landmarks) enumera los mismos puntos de referencia para un script. [`leapmux agent search`](/docs/reference/commands/agents/#leapmux-agent-search) busca en el texto de los chats.

## Páginas relacionadas {#related}

- [Chatear con un agente](/docs/agents/chat/): llamadas a herramientas, imágenes y subagentes en el chat.
- [Artefactos](/docs/workspace/artifacts/): vuelva de un artefacto guardado a su mensaje.
- [Pestañas que requieren su atención](/docs/workspace/attention/): encuentre el agente que espera su respuesta, en cualquier espacio de trabajo.
