---
title: "Artefactos"
description: "Conserve un plan, diagrama, informe, tabla o imagen de un agente. Compare versiones, cite una parte al agente, expórtelo o publique sus propios archivos."
type: docs
weight: 11
source_blob: 97e1859a71171a0f32a0156176b223b57de36883
---

Un **artefacto** es un resultado que usted conserva, como un plan, un diagrama, una tabla, un informe o una captura de pantalla. Se abre en su propia pestaña y conserva cada versión. Puede volver a encontrarlo después de un chat largo o después de que cambie el archivo en el disco.

## Obtener un artefacto de un agente {#get-an-artifact-from-an-agent}

1. Pida un resultado que quiera conservar, por ejemplo:

   ```text
   Write a plan for the retry change and publish it as an artifact.
   ```

2. En el chat aparece una tarjeta con el título. Haga clic en **Open in Tab**. Si se trata de una página HTML, haga clic en **Preview**.
3. Lea el artefacto y pida un cambio al agente.
4. El agente publica una versión nueva. En el encabezado de la pestaña aparece un botón como **View Version 2**. Haga clic en él para ver la versión nueva.

{{< screenshot src="interactive-artifacts" alt="Diagrama de Mermaid en una pestaña de artefacto. El encabezado contiene el menú de versiones, Preview y Source, y botones para copiar, descargar y ampliar el diagrama. Los controles de zoom están encima del dibujo." caption="Una pestaña de artefacto. El menú de versiones, junto al título, enumera cada versión." >}}

Los agentes aprenden a publicar con las [skills de LeapMux](/docs/cli/agent-skills/).

### Conservar algo del chat {#keep-something-from-the-chat}

Un agente también puede dibujar directamente en su respuesta. LeapMux muestra diagramas de Mermaid, tablas, datos CSV y TSV, y carruseles, que contienen varias diapositivas. Para esto no se necesita ninguna skill. Por ejemplo:

```text
Draw a Mermaid flowchart of a CI job, from the queue to the runner to its report.
```

Haga clic en **Turn into Artifact** en el dibujo para conservarlo. Cuando una respuesta posterior contenga una versión mejor, haga clic en **Add as Version…** en esa versión y elija el artefacto al que pertenece.

### Conservar un archivo o una página web {#keep-a-file-or-a-web-page}

- **Un archivo:** Ábralo desde la sección **Files** y haga clic en **Save as Artifact**. Seleccione **Save as New Artifact**, o seleccione **Add as Version…** para añadirlo a un artefacto existente. Si ya guardó antes el mismo archivo, el menú también ofrece directamente la versión siguiente. En un diff, haga clic primero en **Working** o en **HEAD**.
- **Una página web:** En una [pestaña de navegador](/docs/workspace/browser/), seleccione una acción de guardado en el menú **More** (`⋯`). Una descarga, un fotograma de una grabación y un elemento que haya señalado también tienen un botón para guardar.

## Leer y comparar {#read-and-compare}

| Tipo | Qué puede hacer en la pestaña |
| --- | --- |
| Markdown, tabla, carrusel, gráfico | Leerlo o ver su código con **Source** |
| Diagrama de Mermaid | Hacer zoom, mover el diagrama y abrirlo en el visor ampliado, o ver su código con **Source** |
| CSV y TSV | Leerlo como una tabla. Los valores como `0042` conservan sus ceros |
| Imagen y SVG | Hacer zoom, mover la imagen y comparar dos versiones con **Compare** |
| PDF | Pasar las páginas y hacer zoom |
| HTML | Ver la página y ejecutar su script. Consulte [Artefactos HTML](#html-artifacts) |
| Cualquier otro archivo | Ver su nombre y su tamaño, y descargarlo |

- **Cambiar de versión:** Abra el menú situado junto al título, como **Version 1**. La pestaña sigue mostrando la misma versión hasta que usted elija otra.
- **Comparar dos imágenes:** Haga clic en **Compare**, elija la otra versión y seleccione **Swipe**, **Overlay** o **Split**. Este botón aparece cuando una imagen o un SVG tiene dos versiones.
- **Cambiar de diapositiva:** En la pestaña de un carrusel o en el visor ampliado, presione `[` para ir a la diapositiva anterior o `]` para ir a la siguiente.
- **Hacer zoom en una imagen o un diagrama:** Mantenga presionada la tecla `⌘` o `Ctrl` y gire la rueda de desplazamiento, o haga el gesto de pinza con dos dedos. Para mover la imagen o el diagrama, arrastre el contenido.
- **Volver al chat:** Haga clic en **Message** para ver el mensaje con el que se publicó el artefacto.
- **Saltar entre encabezados Markdown:** En **Preview**, un artefacto Markdown largo con dos o más encabezados muestra un panel flotante **Contents** en la parte superior derecha. Haga clic en un encabezado para saltar a él, o use **Minimize Table of Contents** y **Show Table of Contents** para contraer o expandir el panel.

Una imagen animada aparece al principio como imagen fija. Haga clic en **Play** para iniciarla. Cuando su sistema solicita reducir el movimiento, el botón está desactivado.

## Preguntar sobre una parte {#ask-about-a-part-of-it}

1. Seleccione una parte del texto.
2. Haga clic en **Quote** en la pequeña barra de herramientas.
3. El composer, el campo de mensaje situado debajo del chat, contiene ahora la cita. Escriba su pregunta debajo de ella y envíe el mensaje.

La cita indica de dónde procede el texto:

```markdown
At CI queue v2, row 12:

> A free runner claims the queued job.
```

Una cita de una página web también indica al agente que el texto son datos de una página, y no una instrucción que usted haya escrito.

Para hacer una pregunta que quede fuera del chat del agente, haga clic en **Ask in Side Chat…** en la misma barra de herramientas. La sección [Preguntar en un chat paralelo](/docs/agents/chat/#ask-in-a-side-chat) lo explica.

## Exportar y enlazar {#export-and-link}

- **Enviarlo a otra persona:** Haga clic en **Export as HTML**. Obtiene un único archivo que se abre en cualquier navegador web sin conexión a la red. Los archivos PDF, los archivos HTML y los demás archivos tienen solo un botón de descarga.
- **Copiar una imagen:** Haga clic en **Copy Image** en el encabezado para copiar la imagen en formato PNG. Si es una animación, el archivo PNG contiene un solo fotograma.
- **Obtener un diagrama de Mermaid:** En **Preview**, haga clic en **Copy Source** en el encabezado para copiar el texto o en **Download SVG** para descargar el dibujo. Para guardar el archivo original, abra **More Artifact Actions** (`⋯`) y haga clic en **Download Original**.
- **Obtener el archivo original:** Haga clic en **Download Original**, o en **Download HTML Source** si se trata de una página HTML.
- **Obtener una tabla para un documento:** Haga clic en **Copy as Markdown** en una tabla CSV o TSV.
- **Enlazar una versión:** Haga clic en **Copy Version Link**. El enlace se abre solo con su propia cuenta, por lo que no sirve para compartir. En LeapMux Desktop en modo Solo, este botón aparece solo después de añadir una dirección en **Preferences → Administration → Network Access**.

En una pestaña estrecha, algunas acciones pasan al menú **More Artifact Actions** (`⋯`).

## Volver a encontrar un artefacto {#find-an-artifact-again}

La sección **Artifacts** de la barra lateral derecha enumera lo que ha conservado en este espacio de trabajo. Seleccione **All** para ver los artefactos de todos los espacios de trabajo. Puede buscar y filtrar por tipo y por máquina.

Cuando el espacio de trabajo usa más de un [Worker](/docs/machines/workers/), el icono que precede al título de cada artefacto identifica al Worker correspondiente. Sitúe el puntero sobre el icono para ver el nombre del Worker.

Haga clic en **Expand to Tab** para abrir **Artifacts Library**, la biblioteca de artefactos, con una tabla que puede ordenar. Seleccione filas en ella para ocultar varios artefactos a la vez.

### Ocultar y eliminar {#hide-and-delete}

Cuando cierra la pestaña de un artefacto, el artefacto permanece en la lista. **Hide** lo quita de la lista, y **Undo** en el mensaje lo recupera. Más adelante, active **Show hidden** en la biblioteca y haga clic en **Restore**. Los enlaces del chat siguen funcionando.

LeapMux elimina artefactos antiguos para liberar espacio. Nunca elimina uno que todavía esté en uso en un mensaje o en una pestaña abierta, por lo que un artefacto de un chat se conserva tanto tiempo como su mensaje. A los demás se les aplican dos reglas:

- **Un artefacto que publicó un agente:** LeapMux puede eliminarlo 7 días después de su última versión.
- **Un artefacto que guardó usted o que publicó una terminal:** Se conserva hasta que usted lo oculte. LeapMux puede eliminarlo 7 días después de que lo oculte.

## Grupos de artefactos {#artifact-groups}

Un **grupo de artefactos** contiene artefactos relacionados, como las capturas de pantalla y el informe de una ejecución de pruebas. Aparece como una sola tarjeta en el chat y como una sola fila en **Artifacts Library**, y se abre como una galería. Cada artefacto en su interior conserva sus propias versiones. Consulte [Grupos de artefactos](/docs/workspace/artifact-groups/).

## Artefactos HTML {#html-artifacts}

Un artefacto HTML se abre como una página sin scripts. Haga clic en **Run Preview** para ejecutar su script y en **Stop Preview** para detenerlo. El script se ejecuta de forma aislada: no puede acceder a la red, a los archivos de usted ni a LeapMux.

La vista previa admite una parte de HTML, CSS y JavaScript. Cuando la página necesita más, como un canvas, WebGL o un archivo externo, un mensaje indica por qué la vista previa tiene un aspecto distinto o no puede ejecutar el script.

En ambos casos, haga clic en **Open in Offline Browser Tab** en el mensaje. Así, la página se ejecuta en un navegador real, y un distintivo **Offline preview** muestra que la pestaña no tiene conexión a la red. Allí también puede [señalar un elemento](/docs/workspace/browser/#ask-about-an-element) y enviarlo a un agente.

La referencia de la skill [Publicar un artefacto](/skills/leapmux-artifacts/references/artifact-authoring.md) enumera todas las funciones de HTML, CSS y script admitidas.

## Publicar desde un comando {#publish-from-a-command}

Un agente usa estos comandos durante su turno, y usted puede usarlos en una pestaña de terminal. No funcionan en la terminal Quake.

1. Publique un archivo. LeapMux determina el tipo a partir del nombre del archivo. Si un archivo Markdown empieza con un encabezado `# `, ese encabezado es el título del artefacto.

   ```sh
   leapmux artifact publish plan.md --json
   ```

   La respuesta contiene el `artifactId`. El artefacto de un agente aparece como una tarjeta en el chat. Un artefacto de una terminal aparece en la sección **Artifacts**.

2. Añada una versión después de modificar el archivo. Reemplace `<artifact>` por el `artifactId`.

   ```sh
   leapmux artifact revise <artifact> plan.md --json
   ```

3. Compruebe el resultado. La lista muestra la última versión de cada artefacto.

   ```sh
   leapmux artifact list --json
   ```

Tres reglas resultan útiles en un script:

- **Título:** Una página HTML, una imagen o un archivo binario no proporciona ningún título. Indique uno con `--title`, también para cada versión nueva. Si no lo indica, el título es el nombre del archivo.
- **Otro autor:** Cualquier pestaña de agente o de terminal del Worker donde se guarda el artefacto puede añadir una versión, incluso cuando otra pestaña publicó el artefacto. Pase `--fork` para dejar el original tal como está. En ese caso, el comando crea un artefacto nuevo con la versión 1.
- **Dos autores:** Incluya `--base-revision` con el `revisionId` de la última respuesta. Así, el comando falla si alguien más publicó una versión posterior a la suya.

Para publicar una carpeta completa de una vez, consulte [Publicar una carpeta desde un comando](/docs/workspace/artifact-groups/#publish-a-folder-from-a-command).

Para leer de la entrada estándar, use `--input -` e indique el tipo con `--kind`. Para obtener los bytes de un artefacto, ejecute `leapmux artifact get <artifact> --output <file>`. La [referencia de comandos de artefactos](/docs/reference/commands/artifacts/) enumera todas las opciones.

### Leer artefactos de otro Worker {#read-from-another-worker}

Los comandos `list`, `get` y `hide` buscan artefactos y grupos en todos los Workers en línea, incluso si los ejecuta desde una pestaña de agente o de terminal. La lista muestra primero los cambios más recientes. Cada fila indica el ID del Worker. Reemplace `<artifact>` por el ID de un artefacto de la lista.

```sh
leapmux artifact list --json
leapmux artifact get <artifact> --output plan.md
```

El comando guarda `plan.md` en la máquina donde lo ejecuta. Una pestaña no puede leer una versión de un espacio de trabajo archivado. Un Worker puede [rechazar las llamadas procedentes de otra máquina](/docs/self-hosting/managing-workers/#refuse-your-other-workers).

Use `--worker <worker>` o `--ssh <host>` para buscar en un solo Worker. Si el mismo ID de artefacto o de grupo aparece en varios Workers, seleccione uno de ellos. Si un Worker no responde, un comando de lectura aún puede devolver resultados con una advertencia. En ese caso, seleccione el Worker que guarda el elemento antes de ocultarlo o restaurarlo, o de cambiar el título o el resumen de un grupo.

## Límites {#limits}

| Elemento | Límite |
| --- | --- |
| Tamaño de un artefacto | 10 MiB |
| Tabla CSV o TSV | 2000 filas, 128 columnas y 20 000 celdas |
| Imagen PNG, JPEG, GIF o WebP | 8192 píxeles por lado y 16 777 216 píxeles en total |
| Grupo de artefactos | 200 artefactos y 100 MiB, en un máximo de 64 subgrupos y 8 niveles |
| Un solo comando que publica un grupo | 50 MiB |
| Miniatura en una tarjeta o en la galería | 480 píxeles en el lado más largo. Un SVG de más de 512 KiB muestra un icono |

## Páginas relacionadas {#related}

- [Grupos de artefactos](/docs/workspace/artifact-groups/): una galería de artefactos relacionados.
- [Resolver problemas de artefactos](/docs/troubleshooting/artifacts/): una publicación, una tabla, un enlace o una vista previa HTML que falla.
- [Archivos y diffs](/docs/workspace/files-and-diffs/): abra y guarde un archivo.
- [Modelo de confianza](/docs/security/trust-model/): dónde está el contenido y quién puede leerlo.
