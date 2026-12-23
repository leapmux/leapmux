---
title: "Revisar un cambio y enviar comentarios"
description: "Lea el diff de un agente, devuélvale líneas con un comentario, observe la corrección y, después, confirme los cambios, envíelos y abra un pull request."
type: docs
weight: 2
source_blob: 497e5cbb1a2b6c5c911d25ef0b6b19363ae03e10
---

Esta guía muestra cómo revisar el trabajo de un agente igual que el de un compañero: leer el diff, comentar líneas, comprobar la corrección y enviar el resultado al repositorio remoto.

{{< video-clip src="review-and-fix" alt="El diff de un cambio se muestra junto al chat. El revisor arrastra el cursor por los números de tres líneas, las cita con una nota en el composer del agente, y el agente corrige la comparación mientras el diff se actualiza con el archivo." caption="Arrastre el cursor por los números de línea, cite las líneas con una nota y observe cómo el diff refleja la corrección." >}}

## Antes de empezar {#before-you-begin}

- Un agente ha modificado archivos en un repositorio de Git y ha terminado su turno.
- El cambio está sin confirmar. LeapMux compara los archivos con el último commit, por lo que un cambio confirmado no muestra ningún diff. Para ese caso, consulte [El agente ya confirmó los cambios](#the-agent-already-committed).

## Revisar el cambio en la aplicación {#review-the-change-in-the-app}

1. Seleccione la pestaña del agente. La sección **Files**, a la derecha, muestra la carpeta de ese agente. Si la barra lateral derecha está oculta, presione `⇧⌘]` / `Ctrl+Shift+]`.
2. Seleccione **Changed**. La lista muestra cada archivo modificado y cada archivo nuevo.
3. Haga clic en un archivo. Su diff se abre en una pestaña. Para ver el chat al mismo tiempo, haga clic en **Split Vertically** en la barra de pestañas y arrastre la pestaña del archivo a la barra de pestañas del tile nuevo.
4. Arrastre el cursor por los números de las líneas que quiere comentar y haga clic en **Quote**. La ruta, los números de línea y el código se insertan en el composer, que es el campo de mensaje del agente.
5. Escriba su comentario debajo de las líneas citadas, por ejemplo:

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

6. Repita los pasos 3 a 5 para otras líneas. Después, haga clic en **Send**.
7. Observe el diff. Se actualiza con el archivo, por lo que verá la corrección en cuanto el agente la guarde.
8. Haga clic en **New Terminal**, abra la terminal en la misma carpeta y ejecute la comprobación de su proyecto, por ejemplo, `npm test`.

Repita estos pasos hasta que esté de acuerdo con el cambio.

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

## El agente ya confirmó los cambios {#the-agent-already-committed}

En ese caso, la lista **Changed** está vacía. Abra una pestaña de terminal en la carpeta del agente y compare la rama con `main`:

```sh
leapmux git diff --base main
```

La salida incluye también los cambios sin confirmar. Envíe sus comentarios con la ruta y el número de línea. Para ver el próximo cambio en la lista **Changed**, indique al agente que no confirme los cambios antes de que usted los haya revisado.

## Desde la línea de comandos {#from-the-command-line}

Abra una pestaña de terminal de LeapMux en la carpeta del agente. Lea el diff y muestre la lista de sus agentes:

```sh
leapmux git diff --base main
leapmux agent list
```

Envíe un comentario. Sustituya `rate-limit` por el título de su agente. `--wait` muestra la respuesta cuando el agente termina:

```sh
leapmux agent send title:rate-limit "In src/login.js, use a comparison in constant time, and add a test." --wait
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
- [Verificar el trabajo en paralelo antes de fusionarlo](/docs/guides/verify-parallel-work/): compruebe juntos los cambios de varios agentes.
