---
title: "Grupos de artefactos"
description: "Reúna capturas de pantalla, informes y tablas relacionados de un agente en un grupo. Recorra la galería, descárguelo como archivo ZIP y publique una carpeta."
type: docs
weight: 12
source_blob: 99d975eff6b2a136fa9cd80ab0607f4a832ca4f3
---

Un **grupo de artefactos** es una carpeta de [artefactos](/docs/workspace/artifacts/) relacionados, como las capturas de pantalla y el informe de una ejecución de pruebas. Puede contener subgrupos, y cada artefacto en su interior conserva sus propias versiones.

## Obtener un grupo de un agente {#get-a-group-from-an-agent}

1. Pida varios resultados relacionados, por ejemplo:

   ```text
   Take screenshots of each checkout step on a desktop and on a phone, and publish them as one artifact group.
   ```

2. En el chat aparece una sola tarjeta para todo el grupo, con miniaturas de sus primeras imágenes. Haga clic en una miniatura para abrir una vista previa de la imagen sobre el chat. Para ver una vista previa de otro archivo, haga clic en **View Contents** y luego en el nombre del archivo. Para ver la galería, haga clic en **Open in Tab** en la tarjeta.

En la vista previa, haga clic en **Previous Item** o **Next Item**, o presione `[` o `]` para recorrer todo el grupo, incluidos los subgrupos. Presione `Esc` para volver al chat.

Cuando el agente modifica un archivo y vuelve a publicar la carpeta, ese archivo recibe una versión nueva y el grupo sigue siendo el mismo. Una pestaña abierta muestra el cambio sin necesidad de recargarla.

## Explorar un grupo {#look-through-a-group}

La pestaña de un grupo se abre en su galería. Una lista a la izquierda muestra sus subgrupos y sus artefactos. En un tile estrecho, la lista aparece encima de la galería. En un teléfono, un menú en la parte superior sustituye a la lista.

- **Elegir qué ver:** **This Folder** muestra los subgrupos y los artefactos de una carpeta. **All Items** muestra juntos los artefactos de todos los subgrupos. Los botones situados debajo del título muestran solo un tipo, como las imágenes. **List** muestra filas en lugar de miniaturas.
- **Abrir un artefacto:** Haga clic en su tarjeta. La pestaña muestra el artefacto con sus versiones, igual que en una [pestaña propia](/docs/workspace/artifacts/#read-and-compare). **Open in Tab** abre una pestaña de ese tipo.
- **Pasar al siguiente:** Haga clic en **Previous Item** o **Next Item**, o presione `[` o `]`. De este modo recorre los artefactos que mostraba la galería, así que filtre primero la galería por imágenes para ver solo imágenes. `Esc` vuelve a la galería.
- **Abrir un subgrupo:** Haga clic en él en la galería o en la lista. **Open Group in Tab** lo abre en una pestaña propia.

La ruta que aparece encima de un artefacto o subgrupo comienza con **Gallery**. Haga clic en ese botón para volver a la raíz del grupo. Si no hay espacio suficiente en la ruta para los nombres de las carpetas, abra **Parent Folders** (⋯) y seleccione una carpeta.

## Conservar, enlazar y ocultar un grupo {#keep-link-and-hide-a-group}

- **Conservar una copia:** Haga clic en **Download Archive** en la galería. El archivo ZIP contiene la versión más reciente de cada artefacto, dentro de las carpetas del grupo.
- **Enlazar el grupo:** Haga clic en **Copy Group Link**. El enlace se abre solo con su propia cuenta.
- **Volver a encontrarlo:** La sección **Artifacts** y la biblioteca **Artifacts Library** muestran un grupo como una sola fila. En la biblioteca, haga clic en la flecha de la fila para ver el contenido. Una búsqueda también encuentra un archivo dentro de un grupo.
- **Ocultarlo:** Seleccione la fila en la biblioteca y haga clic en **Hide**. Esto oculta todo lo que contiene el grupo. Los enlaces del chat siguen funcionando.

## Publicar una carpeta desde un comando {#publish-a-folder-from-a-command}

Un agente usa estos comandos durante su turno, y usted puede usarlos en una pestaña de terminal.

1. Publique una carpeta. Reemplace `<folder>` por su ruta. Cada carpeta en su interior se convierte en un subgrupo.

   ```sh
   leapmux artifact group publish <folder> --title "Test run" --json
   ```

   La respuesta contiene el `groupId`.

2. Después de modificar algunos archivos, vuelva a publicar la misma carpeta. Reemplace `<group>` por el `groupId`.

   ```sh
   leapmux artifact group revise <group> <folder> --json
   ```

   Cada archivo que cambió recibe una versión nueva. Un archivo nuevo se convierte en un artefacto nuevo dentro del grupo.

3. Compruebe el resultado:

   ```sh
   leapmux artifact group get <group> --json
   ```

Estas opciones resultan útiles en un script:

- **Omitir archivos:** Pase `--exclude "*.log"`. LeapMux siempre omite `.git`.
- **Reunir artefactos publicados uno por uno:** Pase `--artifact <artifact>` para cada artefacto, con o sin una carpeta. Cada uno pasa al grupo con todas sus versiones. Cada artefacto conserva su nombre de archivo o usa su título cuando no tiene nombre de archivo. Cuando el grupo ya contiene ese nombre, LeapMux añade un número, como en `screenshot-2.png`.
- **Archivos eliminados:** Un artefacto permanece en el grupo cuando su archivo ya no está en la carpeta. Pase `--prune` para quitarlo del grupo.
- **Un solo archivo:** `leapmux artifact publish <file> --group <group>` añade un artefacto al grupo.
- **Sin tarjeta en el chat:** Pase `--no-card`.
- **Archivo ZIP:** `leapmux artifact group get <group> --output <file>` descarga el grupo.

Puede [leer un grupo en otro Worker](/docs/workspace/artifacts/#read-from-another-worker) y cambiar el título o el resumen del grupo con `leapmux artifact group revise <group> --worker <worker> --title "Final results"`. Publique los archivos desde una pestaña del Worker donde se guarda el grupo.

La [referencia de comandos de artefactos](/docs/reference/commands/artifacts/) enumera todas las opciones y el formato de un manifiesto que asigna su propio título a cada archivo.

## Páginas relacionadas {#related}

- [Artefactos](/docs/workspace/artifacts/#limits): versiones, citas, exportaciones y todos los límites.
- [Resolver problemas de artefactos](/docs/troubleshooting/artifacts/): un grupo demasiado grande y una versión que LeapMux rechaza.
