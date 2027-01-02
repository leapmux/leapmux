---
title: "Cerrar y eliminar worktrees"
description: "Decida qué ocurre con el trabajo al cerrar la última pestaña de un worktree de Git, elimine un worktree sin perder commits y limpie los worktrees antiguos."
type: docs
weight: 7
source_blob: 81431f5cca5adf4ce63f7e7f82e0adbf4ec0aa90
---

Esta página muestra qué puede perder al cerrar o eliminar un [worktree](/docs/workspace/worktrees-and-branches/), y cómo encontrar y eliminar los que ya no necesita.

## Cerrar la última pestaña de un checkout {#close-the-last-tab-of-a-checkout}

Cuando cierra la última pestaña de un worktree, LeapMux le pregunta qué hacer con el trabajo. Para ello, abre el cuadro de diálogo **Close Last Tab**.

{{< screenshot src="close-last-tab-dialog" alt="Cuadro de diálogo Close Last Tab de un worktree con cambios sin confirmar, la casilla para una eliminación forzada, la casilla Pin checkout in this workspace y los botones Cancel, Commit and Push, Force Delete Worktree y Close Anyway" caption="Antes de cerrar la pestaña, el cuadro de diálogo muestra qué puede perder." >}}

En el caso del checkout principal, el cuadro de diálogo se abre solo cuando cierra la última pestaña de una rama y se cumple una de estas condiciones:

- El checkout tiene cambios sin confirmar.
- La rama tiene commits que no se han enviado al repositorio remoto.
- La rama upstream ya no existe.
- LeapMux no pudo comprobar todos los archivos, por ejemplo, en un sparse checkout.

| Botón | Qué hace |
| --- | --- |
| **Cancel** | Mantiene abierta la pestaña. |
| **Commit and Push** o **Push** | Guarda el trabajo en `origin`. El cuadro de diálogo permanece abierto. |
| **Close Anyway** | Cierra la pestaña. Los archivos y la rama permanecen en el disco. |
| **Delete Worktree** o **Force Delete Worktree** | Cierra la pestaña y elimina la carpeta y su rama. La [sección siguiente](#delete-a-worktree) indica qué se pierde. |

**Close Anyway** y el botón de eliminación requieren un segundo clic. Marque la casilla **Pin checkout in this workspace** para conservar la fila en la barra lateral después de que se cierre la pestaña.

Cuando cierra una pestaña con pestañas hijas, el cuadro de diálogo **Close Tabs** enumera cada worktree que pierde su última pestaña. LeapMux conserva todos los worktrees, a menos que seleccione **Delete Worktree** o **Force Delete** para alguno.

La pestaña se cierra sin el cuadro de diálogo **Close Last Tab** en estos casos. Los archivos y la rama permanecen en el disco:

- La máquina está sin conexión.
- La pestaña se inició en una subcarpeta del checkout, y no en su carpeta raíz.
- El checkout principal no tiene cambios sin confirmar, y LeapMux no puede contar los commits sin enviar, porque el repositorio no tiene ramas de `origin` obtenidas con fetch.

## Eliminar un worktree {#delete-a-worktree}

{{< callout type="warning" >}}
Al eliminar un worktree, también se eliminan los archivos que Git ignora, como `.env`, y LeapMux no le avisa de ello.
{{< /callout >}}

1. Abra el menú **`⋯`** del worktree en la barra lateral izquierda y seleccione **Delete Worktree…**.
2. Lea lo que muestra el cuadro de diálogo: los cambios sin confirmar, los commits que puede perder y las pestañas que se cierran.
3. Haga clic en **Delete Worktree** y vuelva a hacer clic en el botón para confirmar.

LeapMux cierra las pestañas del worktree, detiene todos los [chats paralelos](/docs/agents/side-chats/) que todavía están respondiendo allí y, a continuación, elimina la carpeta y su rama.

### Cuándo puede perder trabajo {#when-you-can-lose-work}

Cuando la eliminación puede causar la pérdida de trabajo, el cuadro de diálogo enumera los motivos, y usted debe marcar una casilla antes de poder eliminar el worktree. Esto ocurre en los casos siguientes:

- El worktree tiene cambios sin confirmar.
- La rama tiene commits que no están en ninguna otra rama local, ni en ninguna etiqueta, ni en ninguna rama de seguimiento remoto. Una fusión con squash crea un commit nuevo, por lo que no conserva los commits de la rama.
- El worktree contiene un submódulo u otro repositorio de Git.
- LeapMux no pudo comprobar todos los archivos, o no pudo comprobar los commits.

{{< screenshot src="delete-branch-dialog" alt="Cuadro de diálogo Delete Worktree con cambios sin confirmar, una advertencia de que se requiere una eliminación forzada, una casilla para confirmarla y los botones Cancel, “Commit and Push”, “Close Tabs, Keep Worktree” y “Force Delete Worktree”" caption="LeapMux elimina el trabajo solo después de que usted marca la casilla." >}}

Elija una de estas opciones:

- **Commit and Push** o **Push** guarda el trabajo en `origin`. Después puede eliminar el worktree sin forzar la eliminación.
- **Close Tabs, Keep Worktree** cierra las pestañas y conserva la carpeta.
- **Force Delete Worktree** elimina la carpeta con todo su contenido, y la rama. Antes de hacer clic en el botón, marque la casilla que indica qué se pierde. No puede recuperar un cambio que no haya confirmado con un commit.

### Recuperar una rama eliminada {#get-a-deleted-branch-back}

Después de una eliminación, un mensaje muestra el ID del último commit de la rama. Con ese ID puede restaurar la rama y sus commits:

1. Haga clic en **Copy Commit ID** en el mensaje antes de que se cierre.
2. Ejecute `git branch <branch> <commit-id>` en el repositorio.

Esto funciona hasta que Git elimine los commits, algún tiempo después de la eliminación.

## Limpiar los worktrees antiguos {#clean-up-old-worktrees}

LeapMux no elimina automáticamente los worktrees antiguos de sus propias pestañas. Un worktree permanece en el disco después de que usted cierra sus pestañas con **Close Anyway**, y después de que elimina su espacio de trabajo. La barra lateral muestra solo los worktrees que tienen una pestaña o que están anclados. En las [ejecuciones de automatizaciones](/docs/automations/runs/#cleanup-of-old-runs), la limpieza automática conserva cualquier worktree con archivos modificados o nuevos o con commits únicos, y elimina los worktrees limpios junto con los archivos que Git ignora, incluidos los planes y los ledgers en `.leapmux`.

Para eliminar un worktree antiguo en la aplicación:

1. Haga clic en **New Terminal** y seleccione la carpeta del repositorio.
2. Haga clic en el botón que muestra la rama y el modo de Git, y seleccione **Use Existing Worktree**.
3. Seleccione el worktree en la lista y haga clic en **Open Terminal**.
4. Cierre la pestaña, haga clic en **Delete Worktree** en el cuadro de diálogo y vuelva a hacer clic en el botón para confirmar. Si el botón muestra **Force Delete Worktree**, [puede perder trabajo](#when-you-can-lose-work).

Para comprobar y eliminar varios worktrees, use los comandos. Abra una pestaña de terminal en el repositorio y enumere sus worktrees:

```sh
leapmux worktree list
```

A continuación, compruebe un worktree y elimínelo. Reemplace la ruta de ejemplo por una ruta de la lista:

```sh
leapmux worktree inspect ~/code/shop-worktrees/fix-login
leapmux worktree remove ~/code/shop-worktrees/fix-login
```

`inspect` muestra los cambios sin confirmar, los commits que no se han enviado al repositorio remoto y los commits que se pierden con la eliminación. `remove` elimina la carpeta y su rama. Se niega a hacerlo, y no cambia nada, en estos casos:

- Una pestaña usa el worktree. Una pestaña de un espacio de trabajo archivado también cuenta.
- El worktree tiene cambios sin confirmar.
- La rama tiene commits que no están en ninguna otra rama local, ni en ninguna etiqueta, ni en ninguna rama de seguimiento remoto. Una fusión con squash crea un commit nuevo, por lo que no conserva los commits de la rama.

Añada `--keep-branch` para eliminar solo la carpeta. Añada `--force` para eliminar el worktree y su rama, junto con todo el trabajo que contienen. `remove` imprime el ID del commit que tenía la rama y el comando que la restaura. Esto funciona hasta que Git elimine los commits, algún tiempo después de la eliminación. Consulte [`leapmux worktree remove`](/docs/reference/commands/git-and-files/#leapmux-worktree-remove).

## Si algo sale mal {#if-something-goes-wrong}

### LeapMux no puede eliminar el worktree {#leapmux-cannot-delete-the-worktree}

El cuadro de diálogo muestra el motivo. Una eliminación forzada no resuelve estos casos:

| Motivo | Qué hacer |
| --- | --- |
| Una pestaña que la eliminación cerraría está anclada. | [Desancle primero la pestaña](/docs/workspace/tabs/#pin-a-tab). |
| El worktree está bloqueado. | Ejecute `git worktree unlock <path>`. |
| Contiene otro worktree. | Elimine primero el worktree interior. |
| Un agente lo usa como carpeta adicional. | Cierre ese agente. |
| No tiene ninguna rama (detached HEAD). | Seleccione primero **Switch to Branch…**. |
| LeapMux no lo tiene registrado. | Abra una terminal en su carpeta raíz y vuelva a intentarlo. |

### El worktree sigue ahí después de la eliminación {#the-worktree-is-still-there-after-the-deletion}

LeapMux vuelve a comprobar el worktree después de que se cierran las pestañas. Si, entretanto, un agente creó un commit o modificó un archivo, LeapMux conserva el worktree y muestra el motivo. LeapMux también conserva el worktree cuando un chat paralelo de la carpeta no se detiene en un plazo de 10 segundos. Siga los pasos de [Limpiar los worktrees antiguos](#clean-up-old-worktrees).

Si hay demasiadas aprobaciones pendientes, el Worker puede rechazar una nueva solicitud de revisión. Termine una revisión en curso o deje que caduque. A continuación, solicite una nueva revisión.

Deje intactos los archivos del directorio de administración de Git del worktree vinculado. El Worker usa `leapmux/worktree-id` para reconocer el worktree que seleccionó. Cada archivo `leapmux/removal-<digest>-<suffix>` identifica una eliminación. El Worker puede preparar una eliminación sin registrar el worktree para una pestaña.

Si el Worker reanuda una cancelación interrumpida cuando el worktree ya no existe, conserva cualquier rama que quede. Revise la rama antes de decidir si la elimina.

### La conexión falló durante un envío al repositorio remoto o una eliminación {#the-connection-failed-during-a-push-or-a-deletion}

LeapMux no puede saber si Git completó el trabajo. Compruebe la rama remota o la carpeta antes de volver a intentarlo.

## Páginas relacionadas {#related}

- [Worktrees y ramas](/docs/workspace/worktrees-and-branches/): cree un worktree, confirme los cambios y envíe el trabajo al repositorio remoto.
- [Archivar o eliminar un espacio de trabajo](/docs/workspace/archive-and-delete/): qué conserva un espacio de trabajo en el disco.
- [Comandos de Git y de archivos](/docs/reference/commands/git-and-files/): inspeccione y elimine worktrees desde un script.
