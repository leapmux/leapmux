---
title: "Archivos y diffs"
description: "Vea qué cambió un agente, compare versiones de un archivo, envíe líneas al agente con un comentario y obtenga una vista previa de Markdown, imágenes y HTML."
type: docs
weight: 8
source_blob: f13d0de58103e759800523c9cee9936c7da5a5c7
---

La sección **Files** de la barra lateral derecha muestra la carpeta de la pestaña activa, en la máquina donde se ejecuta esa pestaña. Úsela para ver qué cambió un agente, leer un archivo y enviar líneas al agente con un comentario.

Aquí no puede editar un archivo. Pídaselo a un agente o use un editor en una [pestaña de terminal](/docs/workspace/terminals/).

## Ver qué cambió un agente {#see-what-an-agent-changed}

1. Seleccione la pestaña del agente. **Files** muestra la carpeta de ese agente.
2. Seleccione **Changes** en la parte superior de la sección. La lista muestra cada archivo que difiere del último commit y cada archivo nuevo.
3. Haga clic en un archivo. Se abre en una pestaña como un diff entre el último commit (`HEAD`) y el archivo en el disco.
4. Haga clic en **Split** para ver las dos versiones una junto a otra, o en **Unified** para verlas en una sola columna. **Preferences → Appearance → Diff view** define la presentación de los próximos diffs que abra.

{{< screenshot src="file-browser-diff" alt="Sección Files con el filtro Changes, que enumera tres archivos modificados con el número de líneas añadidas y eliminadas. Junto a ella está abierto un diff de backoff.go." caption="El filtro Changes enumera los archivos que difieren del último commit. Un clic abre el diff." >}}

El diff sigue los cambios del archivo: cuando el agente vuelve a modificarlo, la pestaña abierta muestra la versión nueva.

Para revisar un cambio de principio a fin, incluido el commit, consulte [Revisar un cambio y enviar comentarios](/docs/guides/review-a-change/).

### Cambios preparados (staged) y sin preparar (unstaged) {#staged-and-unstaged-changes}

El filtro que selecciona en la parte superior de la sección determina qué abre un clic. **Branch** y **Changes** muestran el recuento de archivos en tiempo real:

| Filtro | Archivos de la lista | Qué abre un clic |
| --- | --- | --- |
| **All** | Todos los archivos | El archivo tal como está en el disco |
| **Branch** | Archivos que difieren de la rama base: commits, cambios sin confirmar y archivos nuevos | La versión de la que partió la rama, comparada con el archivo en el disco |
| **Changes** | Archivos con cambios sin confirmar y archivos nuevos | `HEAD` comparado con el archivo en el disco |

Cuando el repositorio tiene cambios preparados, **Changes** muestra los botones **All**, **Staged** y **Unstaged** debajo de la barra de filtros. **Staged** muestra solo los archivos preparados y abre `HEAD` comparado con la copia preparada; **Unstaged** muestra solo los archivos sin preparar y abre `HEAD` comparado con el archivo en el disco.

En la pestaña, **Base** muestra la versión de la que partió la rama, **HEAD** muestra la última versión confirmada, y **Working** muestra el archivo en el disco.

Cuando un archivo tiene tanto cambios preparados como cambios sin preparar, aparecen dos botones más. **vs Working** compara `HEAD` con el archivo en el disco. **vs Staged** compara `HEAD` con la copia preparada, que es lo que contendrá el próximo commit.

{{< screenshot src="file-browser-split-diff" alt="Un diff en la vista Split. La barra de herramientas situada encima muestra Base, HEAD, Working, Unified, Split, vs Working, vs Staged y Mark Viewed." caption="Los botones situados encima de un archivo determinan la versión, la presentación y la comparación." >}}

### Todos los cambios de una rama {#everything-that-a-branch-changes}

Seleccione **Branch** cuando un agente confirma sus cambios con commits. El texto situado encima de la lista muestra el número de archivos y la rama base, como **4 changed since main**. Haga clic en ese texto para [elegir otra rama base](/docs/guides/review-a-change/#choose-the-base-branch).

- **Mark Viewed**, encima de un diff, marca un archivo que usted ha leído. La marca es válida para el contenido que el archivo tiene en ese momento. Después del siguiente cambio, la pestaña del archivo muestra **Changed since last review**, y **Since Last Review** muestra solo ese cambio.
- Tanto **Branch** como **Changes** comienzan en **Tree View** y comparten el selector **Tree View** / **Flat List**. En **Branch**, **Sort By → Review Risk** ordena los archivos para la revisión: primero los esquemas de bases de datos y las definiciones de API; después, los archivos de compilación y los lockfiles, y por último, el código fuente, las pruebas y los documentos.
- **Comment**, en la barra de herramientas de una selección, crea un borrador de comentario en Markdown con archivos adjuntos opcionales sobre diffs (incluidas líneas eliminadas y añadidas juntas), archivos de código fuente, Markdown renderizado, vistas previas de HTML, artefactos, mensajes del chat o la salida de una terminal. Los comentarios en código y diffs aparecen integrados debajo de las líneas comentadas; los comentarios en texto renderizado, artefactos y mensajes del chat aparecen resaltados con un marcador. Un comentario sobre la salida de una terminal aparece solo en **Drafts**. Abra **Drafts** en la barra de título o debajo de un archivo para filtrar sus borradores, ir directamente a su ubicación, editarlos o enviarlos al agente que elija. Un comentario sobre líneas aparece en cada vista que incluye la versión de esas líneas. Por ejemplo, un comentario sobre una línea añadida de un diff con el archivo en el disco también aparece en **Working**. El editor de un comentario que usted no ha guardado sigue la misma regla y conserva su texto. Cuando las líneas de un comentario ya no contienen el texto que usted comentó, por ejemplo, después de que el agente edite el archivo, el comentario permanece en la misma línea y muestra **Anchor moved** y el texto que usted comentó. Mientras el archivo está abierto, **Drafts** muestra el mismo distintivo. Cuando una vista no puede mostrar un comentario, la barra debajo del archivo indica el motivo: **1 comment in another version**, **1 comment on a line not shown here** o **1 comment past the shown part**. Un comentario sin guardar aparece allí como **1 unsaved comment**. Haga clic allí en **Show** para ir al comentario.

Las marcas de archivo visto pertenecen a la rama, mientras que sus borradores de comentarios pertenecen al espacio de trabajo en todas las pestañas — incluidas las carpetas fuera de Git y los checkouts en detached HEAD. Los ve en todos sus dispositivos, y `leapmux git review` usa los mismos comentarios de rama y marcas. Los cambios hechos en otro dispositivo o en la línea de comandos aparecen de inmediato. Marcar un archivo como visto sigue necesitando una rama activa, por lo que **Mark Viewed** está desactivado en detached HEAD.

{{< screenshot src="branch-review-comments" alt="Sección Files con el filtro Branch que muestra 3 changed since main y 1 of 3 viewed, junto a un diff de backoff.go con Mark Viewed, un borrador de comentario de revisión en las líneas 18-19 y el botón Send 2 Comments." caption="Branch enumera todos los archivos modificados en la rama, registra las marcas Viewed y agrupa los borradores de comentarios de revisión para enviarlos juntos." >}}

## Enviar líneas a un agente {#send-lines-to-an-agent}

1. Arrastre hacia abajo sobre los números de línea de un archivo o de un diff para seleccionar líneas completas. También puede seleccionar una parte del texto.
2. Haga clic en **Quote** en la pequeña barra de herramientas que aparece. Antes, coloque el puntero sobre el botón para ver qué agente recibe las líneas.
3. El composer, el campo de mensaje situado debajo del chat, contiene ahora la ruta, los números de línea y las líneas. Escriba su comentario debajo de ellas y envíe el mensaje.

LeapMux elige un agente que está en su pantalla y trabaja en el mismo checkout, es decir, en la misma copia del repositorio. Si no hay ninguno, elige el último agente que usted usó.

**Paste into Chat**, en la misma barra de herramientas, inserta el mismo texto sin marcas de cita. **Copy** lo copia en su portapapeles.

Para preguntar sobre las líneas sin enviar un mensaje al agente, haga clic en **Ask in Side Chat…**. El [chat paralelo](/docs/agents/side-chats/) se abre debajo de las líneas.

{{< screenshot src="side-chat-inline" alt="Un diff de un archivo de Go con un chat paralelo debajo de dos líneas añadidas. Muestra dos preguntas con sus respuestas y el campo para una pregunta de seguimiento." >}}

Para hacer referencia a un archivo completo, abra su menú **`⋯`** y seleccione **Mention in Chat**. Esto añade la ruta a su mensaje, como `@src/app.ts`.

## Encontrar un archivo {#find-a-file}

Escriba en el cuadro de búsqueda situado encima de la lista de archivos para filtrar por nombre de archivo o ruta en **All**, **Branch** o **Changes**. Buscar en **All** también encuentra archivos coincidentes dentro de carpetas cerradas; presione `Escape` para borrar el filtro.

LeapMux vuelve a leer la carpeta cada vez que un agente termina un turno. Para leerla en otro momento, haga clic en **Refresh** (`⌘R` / `Ctrl+R`).

Los iconos del encabezado de la sección se encargan del resto:

- **Locate Active File** muestra en el árbol el archivo de la pestaña activa.
- **Collapse All** cierra todas las carpetas.
- **Hide Hidden Files** y **Show Hidden Files** (`⇧⌘H` / `Ctrl+Shift+H`) ocultan y muestran archivos como `.env`. LeapMux los muestra de forma predeterminada.
- **Sort By** ordena los archivos por nombre, fecha de modificación, tamaño, tipo o (en **Branch**) **Review Risk**.
- **Tree View** y **Flat List** cambian la vista de **Branch** y **Changes** y recuerdan su elección en ambas pestañas.

Un agente puede tener [más de una carpeta](/docs/agents/start-an-agent/). En ese caso, un menú situado encima del árbol permite elegir la carpeta que muestra **Files**.

El color de un icono muestra el estado de un archivo. El verde indica un archivo nuevo o preparado; el ámbar, un archivo modificado, y el rojo, un conflicto de fusión. Los números situados junto a un nombre cuentan los cambios: `+16 -9 *1` significa 16 líneas añadidas, 9 líneas eliminadas y 1 archivo nuevo.

Una carpeta con más de 256 entradas muestra las primeras 256 ordenadas por nombre.

### Acciones sobre un archivo o una carpeta {#actions-on-a-file-or-a-folder}

El menú **`⋯`** de una fila tiene estas acciones:

- **Mention in Chat** añade la ruta a su mensaje para un agente.
- **Open as Child Tab…** abre el archivo debajo de otra pestaña en la barra lateral.
- **Open a Terminal Tab Here** inicia un shell en la carpeta.
- **Copy Path** y **Copy Relative Path** copian la ruta.
- **Download** guarda el archivo en su dispositivo. En su lugar, LeapMux Desktop tiene **Save As…** y **Save to Downloads**.

{{< screenshot src="file-context-menu" alt="Menú de un archivo en la sección Files, con su tamaño y su fecha de modificación, Mention in Chat, Open as Child Tab, Copy Path, Copy Relative Path y Download." caption="El menú de un archivo también muestra su tamaño y la hora de su último cambio." >}}

## Leer un archivo {#read-a-file}

| Tipo | Qué se muestra | Límite |
| --- | --- | --- |
| Texto y código | El texto con números de línea y colores | El primer MiB y, como máximo, 16 384 líneas |
| Markdown | **Rendered View**, **Side-by-Side View** o **Source View** | El primer MiB |
| Imagen | La imagen, que puede ampliar y mover | 5,25 MiB |
| SVG | La imagen, el código fuente o ambos | 5,25 MiB |
| HTML | **Preview** o **Source** | 10 MiB para la vista previa |
| Cualquier otro archivo | Un botón de descarga y **Show Anyway** para ver los bytes | |

LeapMux corta una línea después de 1000 caracteres. Un botón situado en el corte muestra el resto de la línea.

{{< screenshot src="file-viewer-markdown" alt="Archivo README en la vista en paralelo, con el texto renderizado a la izquierda y el código Markdown a la derecha. Tres iconos en la parte superior derecha cambian la vista." caption="Tres iconos alternan un archivo Markdown o SVG entre la vista renderizada, ambas vistas y el código fuente." >}}

En **Rendered View** y **Side-by-Side View**, un archivo Markdown largo con dos o más encabezados muestra un panel flotante **Contents** en la parte superior derecha. Resalta la sección actual al desplazarse, y al hacer clic se salta directamente a ese encabezado. En un área ancha, el panel se abre expandido; **Minimize Table of Contents** lo contrae a un botón de icono **Show Table of Contents** y recuerda su elección para otros archivos. En un área estrecha, se abre minimizado.

Para hacer zoom en una imagen, mantenga presionada la tecla `⌘` o `Ctrl` y gire la rueda de desplazamiento, o pellizque la imagen. Arrástrela para moverla.

### Archivos HTML {#html-files}

Un archivo HTML se abre como una página sin scripts. Haga clic en **Run Preview** para ejecutar un script sencillo en una vista previa aislada. Cuando el archivo cambia, LeapMux detiene el script y muestra la versión nueva.

La vista previa admite solo una parte de HTML y CSS. Para ver la página completa, haga clic en el icono del globo terráqueo, **Open in Offline Browser Tab**. Así, la página se ejecuta en un navegador real sin conexión a la red. Es una copia de ese momento y no refleja los cambios posteriores. Si una página necesita un servidor, abra su servidor de desarrollo en una [pestaña de navegador](/docs/workspace/browser/).

## Conservar una versión de un archivo {#keep-a-version-of-a-file}

**Save as Artifact**, en la parte superior de un archivo, guarda el contenido como [artefacto](/docs/workspace/artifacts/). Un artefacto conserva cada versión que usted guarda, incluso después de que el archivo cambie o desaparezca. En un diff, haga clic primero en **Working** o en **HEAD**, porque LeapMux guarda una versión del archivo, y no el diff.

## Si algo sale mal {#if-something-goes-wrong}

- **Faltan los filtros:** La carpeta no está en un repositorio de Git. Si eligió la carpeta en un lanzador y todavía no ha abierto la pestaña, haga clic primero en **Refresh**.
- **No ve sus últimos cambios:** Haga clic en **Refresh**.
- **Quiere leer la copia preparada como un archivo:** Ningún botón la muestra. Ejecute `leapmux file open <path> --view-mode staged` en una pestaña de terminal.
- **Un archivo desapareció mientras su pestaña estaba abierta:** Deje la pestaña abierta. La pestaña vuelve a mostrar el archivo cuando este reaparece.
- **Necesita un archivo de la carpeta Scratch de un agente que cerró:** Haga clic en **New Agent**, abra el menú de carpetas y seleccione **Previous Scratch Folders**. Seleccione la carpeta y abra el agente. Después, **Files** muestra esa carpeta.

## Páginas relacionadas {#related}

- [Revisar un cambio y enviar comentarios](/docs/guides/review-a-change/): del diff al commit.
- [Worktrees y ramas](/docs/workspace/worktrees-and-branches/): dónde están los cambios de cada agente y cómo enviarlos al repositorio remoto.
- [Artefactos](/docs/workspace/artifacts/): guarde, compare y cite resultados.
