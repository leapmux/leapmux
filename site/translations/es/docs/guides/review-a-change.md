---
title: "Revisar un cambio y enviar comentarios"
description: "Lea qué cambió un agente en una rama, comente líneas concretas, envíe los comentarios en un solo mensaje, confirme y envíe los cambios, y abra un pull request."
type: docs
weight: 2
source_blob: 9512c5809034fe05c888f48aa9e6c1bc73f7eee9
---

Esta guía muestra cómo revisar el trabajo de un agente igual que el de un compañero: leer el diff, comentar líneas, comprobar la corrección y enviar el resultado al repositorio remoto.

{{< video-clip src="review-and-fix" alt="El diff de un cambio se muestra junto al chat. El revisor arrastra el cursor por los números de tres líneas, las cita con una nota en el composer del agente, y el agente corrige la comparación mientras el diff se actualiza con el archivo." caption="La forma rápida de enviar un solo comentario: cite las líneas en su mensaje y observe cómo el diff refleja la corrección." >}}

## Antes de empezar {#before-you-begin}

- Un agente ha modificado archivos en una rama de un repositorio de Git y ha terminado su turno. No importa si ha confirmado o no los cambios.

## Revisar el cambio en la aplicación {#review-the-change-in-the-app}

1. Seleccione la pestaña del agente. La sección **Files**, a la derecha, muestra la carpeta de ese agente. Si la barra lateral derecha está oculta, presione `⌥⌘]` / `Ctrl+Alt+]`.
2. Seleccione **Branch**. La lista muestra cada archivo que difiere de la rama base, como `main`: los commits de la rama, los cambios sin confirmar y los archivos nuevos.
3. Haga clic en un archivo. Su diff se abre en una pestaña. Para ver el chat al mismo tiempo, haga clic en **Split Vertically** en la barra de pestañas. Haga clic con el botón derecho en la pestaña del archivo, seleccione **Move to Tile** y elija el tile vacío.
4. Arrastre el cursor por los números de las líneas que quiere comentar — incluidas líneas eliminadas y añadidas juntas — y haga clic en **Comment** en la pequeña barra de herramientas. Escriba su comentario en Markdown dentro de la tarjeta integrada, haga clic opcionalmente en **Attach File** y haga clic en **Add Comment**. Por ejemplo:

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

   El comentario es un borrador. El agente todavía no lo recibe. También puede seleccionar texto en Markdown renderizado, en una vista previa de HTML, en un artefacto, en un mensaje del chat o en una terminal para añadir un borrador de comentario allí.

   Cuando no entienda las líneas, haga clic en **Ask in Side Chat…** en lugar de **Comment**. **Add as Comment**, debajo de la respuesta, inicia un comentario con el texto de la respuesta. Consulte [Preguntar en un chat paralelo](/docs/agents/chat/#ask-in-a-side-chat).
5. Cuando haya leído el archivo completo, marque la casilla **Mark Viewed**, encima del diff. A partir de ese momento, la lista muestra cuántos archivos ha visto.
6. Repita los pasos 3 a 5 para los demás archivos.
7. Abra **Drafts** en la barra de título o debajo de un archivo para consultar, editar o saltar a sus borradores desde cualquier pestaña, elija el destinatario en el menú **Target Agent** y haga clic en el botón de envío (como **Send 3 Comments**). El agente recibe un solo mensaje con todos los comentarios, cada uno con su ubicación, su fragmento citado y sus archivos adjuntos. Los lotes grandes se dividen automáticamente en partes ordenadas.
8. Observe el diff. Se actualiza con el archivo, por lo que verá la corrección en cuanto el agente la guarde.
9. Si un archivo cambia después de que usted lo marque, pierde el distintivo **Viewed** en la lista. Vuelva a abrirlo y haga clic en **Since Last Review**, debajo del archivo. Así, el diff muestra solo lo que cambió desde que usted lo marcó.
10. Haga clic en **New Terminal**, abra la terminal en la misma carpeta y ejecute la comprobación de su proyecto, por ejemplo, `npm test`.

Repita estos pasos hasta que esté de acuerdo con el cambio. Si prefiere enviar las líneas con un mensaje propio, haga clic en **Quote** en lugar de **Comment**. La página [Archivos y diffs](/docs/workspace/files-and-diffs/#send-lines-to-an-agent) lo explica.

Cuando tres o más espacios de trabajo esperan su revisión, la barra lateral izquierda muestra un aviso, como **127 unreviewed lines in 4 workspaces**. Haga clic en el aviso para ver cuántas líneas le quedan por revisar en cada espacio de trabajo, y seleccione uno para abrir en **Branch** la lista de archivos modificados de ese espacio de trabajo. Consulte [Ver qué le queda por revisar](/docs/workspace/attention/#see-what-you-did-not-review).

## Elegir la rama base {#choose-the-base-branch}

LeapMux compara la rama con el commit en el que se separó de la rama base. Por eso, no aparece un cambio que otra persona haya hecho más tarde en `main`.

La rama base es la rama predeterminada de `origin`. Sin un repositorio remoto, es `main` o `master`. Para elegir otra, haga clic en el texto situado encima de la lista, como **4 changed since main**, y seleccione una rama. LeapMux conserva su elección para este checkout en este dispositivo.

## Confirmar los cambios, enviarlos y abrir un pull request {#commit-push-and-open-a-pull-request}

Pídaselo al agente, que conoce el cambio y puede escribir el mensaje de commit:

```text
Commit this change with a short message that says why. Then push the branch.
```

LeapMux no tiene ningún comando para crear un pull request. Pida al agente que abra uno, o ejecute la herramienta de su plataforma de Git en una pestaña de terminal. Con la CLI de GitHub, por ejemplo:

```sh
gh pr create --fill
```

Cuando cierra la última pestaña de un worktree, LeapMux pregunta qué hacer con la carpeta y la rama. La página [Cerrar y eliminar worktrees](/docs/workspace/close-and-delete-worktrees/) explica cada opción.

## Desde la línea de comandos {#from-the-command-line}

Abra una pestaña de terminal de LeapMux en la carpeta del agente. Muestre la lista de los archivos modificados en la rama y lea el diff. `--base` selecciona la rama base:

```sh
leapmux git review status --base main
leapmux git diff --base main
```

Escriba un comentario sobre las líneas 12 a 14 de un archivo y marque otro archivo como visto. Sus comentarios y sus marcas son los mismos en la aplicación y en la línea de comandos:

```sh
leapmux git review comment create src/login.js:12-14 "Use a comparison in constant time, and add a test."
leapmux git review mark src/session.js
```

Envíe todos los comentarios. Sustituya `rate-limit` por el título de su agente:

```sh
leapmux git review send title:rate-limit
```

Si un archivo cambia después de que usted lo marque, este comando muestra solo el cambio posterior:

```sh
leapmux git review diff
```

Compruebe el resultado, confirme los cambios y envíe la rama al repositorio remoto:

```sh
npm test
leapmux git commit --all --message "Compare the token in constant time"
leapmux git push
```

## Siguientes pasos {#next-steps}

- [Obtener una segunda opinión](/docs/guides/second-opinion-review/): pida a otro agente que revise el cambio antes que usted.
- [Archivos y diffs](/docs/workspace/files-and-diffs/): cambios preparados (staged), la vista dividida y otros tipos de archivo.
- [Comandos de Git](/docs/reference/commands/git-and-files/#leapmux-git-review): todas las opciones de `leapmux git review`.
- [Verificar el trabajo en paralelo antes de fusionarlo](/docs/guides/verify-parallel-work/): compruebe juntos los cambios de varios agentes.
