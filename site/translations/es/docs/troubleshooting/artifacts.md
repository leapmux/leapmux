---
title: "Resolver problemas de artefactos"
description: "Qué hacer cuando un agente no puede publicar un artefacto, una tabla muestra un error, un enlace a una versión no se abre o una vista previa HTML no se ejecuta."
type: docs
weight: 6
source_blob: ac2ed5cde7f874aa7de5f2f989941f2779d950a5
---

Cada encabezado es un problema que usted puede observar. Para el uso normal, consulte [Artefactos](/docs/workspace/artifacts/) y [Grupos de artefactos](/docs/workspace/artifact-groups/).

## Un agente o una terminal no puede publicar un artefacto {#an-agent-or-a-terminal-cannot-publish-an-artifact}

`leapmux artifact publish` o `leapmux artifact revise` falla.

**Causa:** Se cumple una de estas condiciones:

- El comando se ejecuta fuera de una pestaña de LeapMux o en la terminal Quake.
- El agente ejecuta el comando después de que terminó su turno.
- El sandbox (entorno aislado) del agente no permite que el comando se comunique con LeapMux.
- El archivo está vacío o supera los 10 MiB.
- LeapMux no puede determinar el tipo a partir del nombre del archivo.

**Solución:**

1. En la pestaña que falla, muestre la variable que conecta un comando con LeapMux:

   ```sh
   echo "$LEAPMUX_CONTROL_SOCK"
   ```

   Una línea vacía significa que el comando no se ejecuta en una pestaña de LeapMux. Ejecútelo desde la pestaña de un agente o desde una pestaña de terminal.

2. Si el turno del agente ya terminó, envíe un mensaje para pedirle que publique el archivo.
3. Si el agente no tiene permiso para usar el socket, permita el comando en su solicitud de aprobación. También puede cambiar los ajustes del sandbox del agente.
4. Si el mensaje pide `--kind`, añada el tipo, por ejemplo `--kind markdown`. `leapmux artifact publish --help` enumera todos los tipos.

## Un grupo de artefactos es demasiado grande para publicarlo {#an-artifact-group-is-too-large-to-publish}

`leapmux artifact group publish` o `leapmux artifact group revise` falla, y el mensaje indica un límite.

**Causa:** Se cumple una de estas condiciones:

- El grupo tiene más de 200 artefactos, más de 64 subgrupos o más de 8 niveles de carpetas.
- Un solo comando publica más de 50 MiB, o el grupo completo supera los 100 MiB.
- Un archivo está vacío o supera los 10 MiB.

**Solución:**

1. Omita los archivos que no necesita, por ejemplo con `--exclude "*.log"`.
2. Para el límite de un solo comando, publique primero una parte de los archivos. Añada los demás con `leapmux artifact group revise <group> <folder>`.
3. Si el grupo sigue siendo demasiado grande, publique varios grupos.

## Se rechaza una versión nueva porque el origen no está disponible {#a-new-version-is-refused-because-the-source-is-unavailable}

`leapmux artifact revise` falla con **artifact source or revision is unavailable**.

**Causa:** El espacio de trabajo de la pestaña que publicó esta versión está archivado. Un comando ejecutado en otra pestaña no puede usar esa versión, con o sin `--fork`. También es posible que LeapMux haya eliminado el artefacto.

**Solución:** Desarchive el espacio de trabajo y vuelva a ejecutar el comando. O bien publique el archivo como un artefacto nuevo con `leapmux artifact publish`.

## Una tabla muestra un error en lugar de filas {#a-table-shows-an-error-instead-of-rows}

Un artefacto CSV o TSV muestra un error con un número de registro y un número de campo.

**Causa:** La tabla incumple una de estas reglas:

- La primera línea es un encabezado.
- Cada fila tiene tantos campos como el encabezado.
- Un campo que contiene un separador, una comilla o un salto de línea está entre comillas.
- La tabla tiene como máximo 2000 filas, 128 columnas y 20 000 celdas.

**Solución:** Corrija la fila que indica el mensaje y vuelva a publicar el archivo. Para ver el archivo exacto, haga clic en **Download Original**.

## Un enlace a una versión no se abre {#a-revision-link-does-not-open}

LeapMux muestra **Cannot open the artifact link**.

**Causa:** Se cumple una de estas condiciones:

- No ha iniciado sesión en la cuenta que creó el enlace.
- La máquina que contiene el artefacto está sin conexión.
- LeapMux eliminó el artefacto.

**Solución:**

1. Inicie sesión con la cuenta que creó el enlace. Un enlace no funciona con otra cuenta.
2. Consulte la sección **Workers** de la barra lateral izquierda, que enumera sus máquinas. Si la máquina está sin conexión, inicie LeapMux en ella.
3. Haga clic en **Retry**.

Si el enlace sigue sin funcionar, busque el título en la sección **Artifacts**. LeapMux puede eliminar un artefacto que no esté en uso. Consulte [Ocultar y eliminar](/docs/workspace/artifacts/#hide-and-delete).

## El botón Message no encuentra el mensaje {#the-message-button-does-not-find-the-message}

Al hacer clic en **Message** en la pestaña de un artefacto, la pestaña muestra **The source message is unavailable. The saved version is still here.** O bien falta el botón.

**Causa:** El mensaje que publicó el artefacto ya no existe. Un artefacto que usted guardó desde un archivo, o que publicó una terminal, nunca tuvo un mensaje.

**Solución:** No se ha perdido nada. Puede leer, citar y descargar el artefacto.

## Una vista previa HTML permanece estática o no se ejecuta {#an-html-preview-stays-static-or-does-not-run}

No aparece el botón **Run Preview**, o la vista previa se detiene con un mensaje.

**Causa:** La página no tiene ningún script, o usa algo que la vista previa aislada no admite. Algunos ejemplos son un canvas, un archivo externo y un documento muy grande.

**Solución:** Lea el mensaje situado encima de la vista previa. Después, haga clic en **Open in Offline Browser Tab** para ver la página en un navegador real sin conexión a la red. Para corregir la página, abra la vista **Source**.

## Un PDF no se muestra {#a-pdf-does-not-show}

**Causa:** El PDF tiene una contraseña. LeapMux no puede mostrar este tipo de archivos.

**Solución:** Haga clic en **Download Original** y abra el archivo en su dispositivo.

## Una descarga indica que el archivo de Git cambió {#a-download-says-that-the-git-file-changed}

Al descargar la versión **HEAD** o la copia preparada (staged) de un archivo HTML, LeapMux muestra **The selected Git file changed. Refresh it and try again.**

**Causa:** Alguien confirmó una versión nueva o la añadió al área de preparación (staging) mientras el archivo estaba abierto.

**Solución:** Haga clic en **Working**, vuelva a hacer clic en **HEAD** e inicie la descarga. Para la copia preparada, vuelva a ejecutar `leapmux file open <path> --view-mode staged`.
