---
title: "Worktrees y ramas"
description: "Asigne a cada agente su propio worktree de Git, prepárelo, cambie de rama o cree una, confirme los cambios y envíelos al repositorio remoto."
type: docs
weight: 6
source_blob: f5c95fe26b11ecc63e531e559457159f073246e5
---

Dos agentes que trabajan en la misma carpeta se sobrescriben los archivos entre sí. Esta página muestra cómo asignar a cada agente su propio worktree de Git, cómo cambiar de rama y cómo enviar el trabajo al repositorio remoto. Cuando el trabajo esté terminado, consulte [Cerrar y eliminar worktrees](/docs/workspace/close-and-delete-worktrees/).

Un **worktree** es una segunda carpeta con su propia copia de los archivos de un repositorio, en su propia rama. Todos los worktrees de un repositorio comparten un mismo historial, por lo que puede fusionar las ramas como de costumbre. La carpeta que clonó es el **checkout principal**.

## Asignar a un agente su propio worktree {#give-an-agent-its-own-worktree}

Necesita un repositorio de Git con al menos un commit.

1. Haga clic en **New Agent** en la [barra de pestañas](/docs/workspace/open-a-tab/). Se abre el lanzador, el formulario para una pestaña nueva.
2. Seleccione la carpeta raíz del repositorio. El lanzador se abre con [la carpeta de la pestaña actual](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). Para una subcarpeta, no muestra ningún botón de Git.
3. Haga clic en el botón que muestra la rama y **Use Current State**, y seleccione **Create New Worktree**.
4. Conserve el nombre sugerido en **Branch name** o escriba uno propio. La rama nueva parte del último commit de la rama indicada en **Base branch**.
5. Escriba su mensaje e inicie el agente.

La barra lateral izquierda muestra una fila nueva con el repositorio y la rama nueva. La pestaña del agente está debajo de ella.

{{< screenshot src="launcher-git-options" alt="Lanzador de un agente con el botón de Git main, Use Current State, y su menú abierto, que enumera los cinco modos de Git" caption="El botón de Git del lanzador muestra la rama y el modo de Git." >}}

{{< callout type="warning" >}}
El lanzador se abre con **Use Current State**, que no crea ningún worktree. Dos agentes que usted inicia de este modo en una misma carpeta comparten los archivos, la rama y los cambios preparados (staged). Esto también se aplica a un segundo agente que usted inicia desde la pestaña de un agente que está en un worktree.
{{< /callout >}}

LeapMux coloca el worktree junto al repositorio, en una carpeta cuyo nombre termina en `-worktrees`:

```text
~/code/shop/                      the main checkout
~/code/shop-worktrees/fix-login/  the worktree of the branch fix-login
```

Un worktree separa los archivos. No limita lo que un agente puede hacer en la máquina. Para ello, consulte [Permisos](/docs/agents/permissions/).

## Preparar un worktree nuevo {#prepare-a-new-worktree}

Un worktree nuevo contiene solo los archivos que están en el último commit de la rama base. Faltan sus cambios sin confirmar, y también los archivos que Git ignora, como `.env`, `node_modules` y los resultados de la compilación.

LeapMux no copia estos archivos y no ejecuta ningún comando de preparación. Antes de ejecutar el proyecto, copie los archivos e instale las dependencias en una terminal, o envíe primero este mensaje al agente:

{{< copy-prompt label="Primer mensaje para un agente en un worktree nuevo" >}}
Esta carpeta es un worktree de Git nuevo. Copie el archivo .env desde el checkout principal, que puede encontrar con "git worktree list". Después, instale las dependencias del proyecto.
{{< /copy-prompt >}}

## Los cinco modos de Git {#the-five-git-modes}

El lanzador de un agente y el lanzador de una terminal tienen los mismos modos de Git:

| Modo | Dónde se abre la pestaña | Qué ocurre con sus cambios sin confirmar |
| --- | --- | --- |
| **Use Current State** | En la carpeta, en su rama actual | La pestaña nueva los ve. |
| **Switch to Branch** | En la carpeta, en otra rama | Git los conserva o rechaza el cambio de rama. |
| **Create New Branch** | En la carpeta, en una rama nueva | Pasan a la rama nueva. |
| **Create New Worktree** | En una carpeta nueva, en una rama nueva | Permanecen en la carpeta anterior. |
| **Use Existing Worktree** | En un worktree que ya tiene | Permanecen en la carpeta anterior. La pestaña nueva ve los cambios de ese worktree. |

**Switch to Branch** y **Create New Branch** cambian la rama para todas las pestañas de esa carpeta. Un agente que trabaja allí continúa con los archivos de la rama nueva.

Si asigna más de una carpeta a un agente, el modo se aplica solo a la primera.

## Cambiar la rama de un checkout {#change-the-branch-of-a-checkout}

Puede cambiar la rama de una carpeta mientras sus pestañas están abiertas.

1. Abra el menú **`⋯`** del checkout en la barra lateral izquierda. El nombre de la rama, debajo del campo de mensaje de un agente, abre el mismo menú.
2. Seleccione **Switch to Branch…**, **Create New Branch…** o **Create New Worktree…**.
3. Seleccione la rama y haga clic en **Apply**.

{{< screenshot src="branch-context-menu" alt="Menú de un checkout en la barra lateral con New Tab Here, Pin Checkout, Switch to Branch, Create New Branch, Create New Worktree, Mention in Chat, Move Checkout to New Workspace, Archive Checkout Tabs, Delete Worktree y listas de agentes y shells" caption="El menú de un checkout en la barra lateral izquierda." >}}

Confirme sus cambios antes de cambiar a otra rama. Si no lo hace, Git rechaza el cambio de rama o traslada los cambios a la otra rama.

**Create New Worktree…** no cambia las pestañas abiertas. Abre un agente nuevo o una terminal nueva en el worktree. Elija cuál de los dos en **Open as**.

## Confirmar los cambios y enviar el trabajo al repositorio remoto {#commit-and-push-the-work}

Pida al agente que confirme los cambios, o ejecute `git` en una pestaña de terminal. LeapMux no tiene ningún comando para un pull request. Pida al agente que abra uno, o ejecute una herramienta como `gh` en una pestaña de terminal.

Los cuadros de diálogo que cierran la última pestaña o eliminan un worktree tienen un botón que guarda antes el trabajo:

- **Commit and Push** añade todos los cambios, los confirma con el mensaje `WIP` y envía la rama a `origin`.
- **Push** aparece cuando no hay nada que confirmar. Envía la rama a `origin`.

El cuadro de diálogo no tiene ninguno de estos botones en los casos siguientes:

- No hay nada que confirmar, y `origin` ya tiene todos los commits de la rama.
- El repositorio no tiene ningún remoto con el nombre `origin`.
- No hay ninguna pestaña abierta en el checkout.

Git se ejecuta en la máquina del checkout y no puede pedirle una contraseña. Para un remoto privado, configure allí un agente SSH o un asistente de credenciales de Git. LeapMux detiene un envío al repositorio remoto que tarda más de 60 segundos. Ejecute `git push` en una pestaña de terminal para un envío grande o un remoto lento.

## Eliminar una rama del checkout principal {#delete-a-branch-of-the-main-checkout}

Cuando elimina la rama del checkout principal, la carpeta se conserva y cambia a otra rama. Sus pestañas permanecen abiertas y continúan en esa rama.

1. Abra el menú **`⋯`** del checkout principal en la barra lateral izquierda y seleccione **Delete Branch…**.
2. En **Switch this working directory to:**, seleccione la rama que la carpeta usará después.
3. Haga clic en **Delete Branch** y vuelva a hacer clic en el botón para confirmar.

La eliminación puede causar la pérdida de commits que no contiene ninguna otra rama local, ninguna etiqueta ni ninguna rama de seguimiento remoto. En ese caso, el cuadro de diálogo muestra cuántos son, y el botón muestra **Force Delete Branch**. Envíe primero la rama al repositorio remoto, o marque la casilla para eliminar estos commits. Para restaurar la rama más adelante, consulte [Recuperar una rama eliminada](/docs/workspace/close-and-delete-worktrees/#get-a-deleted-branch-back).

## Si LeapMux no puede crear el worktree {#if-leapmux-cannot-create-the-worktree}

- **La ruta ya existe:** Ya hay una carpeta con ese nombre. Elija otro nombre de rama o seleccione **Use Existing Worktree**.
- **La rama ya existe:** Elija otro nombre. Para usar una rama que ya tiene un worktree, seleccione **Use Existing Worktree**.

## Páginas relacionadas {#related}

- [Cerrar y eliminar worktrees](/docs/workspace/close-and-delete-worktrees/): cierre la última pestaña, elimine un worktree y encuentre los antiguos.
- [Archivos y diffs](/docs/workspace/files-and-diffs/): lea los cambios de un checkout antes de confirmarlos.
- [Ejecutar agentes en paralelo](/docs/guides/parallel-agents/): un ejemplo completo con un worktree para cada agente.
- [Comandos de Git y de archivos](/docs/reference/commands/git-and-files/): cree e inspeccione worktrees desde un script.
