---
title: "Ejecuciones, limpieza y cambios hechos por agentes"
description: "Cómo funcionan las ejecuciones de automatizaciones: límites de tiempo, notificaciones, limpieza de worktrees y ramas, confianza en carpetas y restauración."
type: docs
weight: 3
source_blob: 2ab0b408ba3e47849bbba4b137c7b7e36d8f7c0a
---

Cada vez que se inicia una automatización, LeapMux abre una ejecución en el espacio de trabajo de esa automatización. Esta página explica qué pertenece a una ejecución, cómo trata la limpieza sus archivos y ramas, cómo funcionan las notificaciones y cómo revisar o deshacer los cambios que un agente haya hecho en una automatización.

## Inspeccionar las ejecuciones {#inspect-runs}

En la barra lateral izquierda, cada automatización tiene su propia fila de espacio de trabajo. Para abrir la vista **Runs** en la pestaña de la automatización, abra el menú **`⋯`** del espacio de trabajo y seleccione **Show Runs…**. También puede hacer clic en **Show Runs** en una tarjeta de automatización de [Pestañas que requieren su atención](/docs/workspace/attention/).

{{< screenshot src="automations-in-the-sidebar" alt="La barra lateral izquierda con una fila de espacio de trabajo de una automatización, sus pestañas de ejecución y una tarjeta de alerta de automatización debajo de Workspaces" caption="Cada automatización tiene su propio espacio de trabajo en la barra lateral y muestra alertas debajo de Workspaces." >}}

Si el espacio de trabajo no tiene pestañas, haga clic en su nombre para abrir la pestaña de la automatización. Incluso antes de la primera ejecución, **Runs** muestra el horario e indica cuándo tendrá lugar la próxima ejecución o comprobación. Haga clic en **Run Now** para iniciar una ejecución.

Abra **Configuration** para editar la automatización y **Versions** para comparar los cambios. Abra una ejecución para ver el chat o la salida de la terminal en una pestaña aparte. Cerrar la pestaña de la automatización no afecta al horario ni a las ejecuciones en curso.

{{< screenshot src="automation-workspace" alt="El horario y la próxima ejecución de Review Dependabot PRs en la pestaña de la automatización" caption="Al seleccionar el espacio de trabajo no se inicia ninguna ejecución." >}}

{{< screenshot src="automation-runs" alt="La vista Runs con la lista de ejecuciones recientes, su estado, el tiempo transcurrido y botones para abrir, detener, pausar o ejecutar ahora" caption="Inspeccione las ejecuciones recientes, pause o reanude la automatización, o inicie una ejecución ahora." >}}

En la barra lateral, la pestaña principal de cada ejecución muestra un distintivo con un reloj. El distintivo también aparece en la vista **Runs** e indica cuánto tiempo ha pasado desde que se inició la ejecución. Coloque el puntero sobre el distintivo para ver la hora exacta.

Cada fila muestra el estado de la ejecución, qué la inició (una programación horaria, una comprobación, un evento de webhook o un inicio manual), cuánto tiempo duró y cualquier carpeta o rama que la limpieza haya conservado. También puede listar e inspeccionar ejecuciones con `leapmux automation runs <automation>`, e inspeccionar los eventos de webhook aceptados, rechazados, descartados por duplicado o restringidos por límite de frecuencia con `leapmux automation webhook deliveries <automation>`.

## Qué pertenece a una ejecución y cuándo termina {#what-belongs-to-a-run-and-when-it-ends}

Una ejecución en terminal abre una sola pestaña de terminal. El código de salida 0 indica que el comando se ejecutó correctamente. Cualquier otro código indica un fallo. **Open** muestra la salida de la terminal sin volver a ejecutar el comando. Para repetirlo, seleccione **Run Now**.

A una ejecución de agente pertenecen la pestaña principal del agente y todas las pestañas de agente o de terminal que la ejecución abre en el mismo Worker, directamente o a través de otra pestaña hija. Un agente que una ejecución abre en otra máquina funciona por su cuenta y no pertenece a la ejecución.

- **Límite de tiempo:** **A run stops after** limita cuánto tiempo trabaja una ejecución. El temporizador se pausa mientras la ejecución espera su respuesta a una solicitud de aprobación o a una pregunta. Si usted pausa manualmente la cola del agente, el temporizador sigue avanzando.
- **Después de terminar una ejecución:** Cuando termina una ejecución de agente, el programa del agente sigue abierto durante 10 minutos o hasta el límite de tiempo de la ejecución, lo que ocurra primero. Después, LeapMux detiene el programa. Usted puede seguir leyendo la conversación, y un mensaje suyo vuelve a iniciar el programa y la continúa.
- **Alarmas dentro de una ejecución:** Si un agente programa un seguimiento con su propia alarma integrada o con una espera en segundo plano, esa alarma se ejecuta dentro del proceso del agente y desaparece cuando LeapMux detiene el programa. Use `leapmux agent send <agent> "<message>" --at <time>` en su lugar: LeapMux guarda los mensajes programados en la cola y considera un mensaje programado pendiente como trabajo activo de la ejecución.
- **Asumir el control de una ejecución:** Cuando usted envía un mensaje al agente de una ejecución, LeapMux cancela el límite de tiempo de la ejecución, mantiene abierto el programa del agente después de que la ejecución termine y la excluye de la limpieza automática. Cuando una ejecución termina, **Failover to Another Agent…**, en el menú de su pestaña, tiene el mismo efecto, y la ejecución continúa con el nuevo agente. Mientras esa ejecución trabaja, sigue las [reglas de ejecuciones superpuestas](#overlapping-runs) que se indican a continuación.
- **Volver a abrir una pestaña cerrada:** Cuando usted cierra la pestaña principal de una ejecución de agente, la ejecución termina. Si [vuelve a abrir la pestaña](/docs/workspace/tabs/#reopen-a-closed-tab), esta pertenece de nuevo a la misma ejecución, y el programa de su agente no se inicia hasta que usted envíe un mensaje. Cuando una ejecución termina, lo mismo se aplica a cada pestaña de agente que la ejecución abrió, siempre que la pestaña propia de la ejecución esté abierta.
- **Mensajes de otro agente:** Un mensaje que otro agente envía a una ejecución terminada espera en la cola hasta que usted la reanude, porque solo usted puede continuar una ejecución terminada.
- **Anclar una pestaña:** Seleccionar **Pin Tab** en una pestaña de ejecución evita que esa ejecución se elimine con la limpieza automática.

## Ejecuciones superpuestas {#overlapping-runs}

Lo que ocurre mientras una ejecución ya está trabajando depende de qué intenta iniciarse a continuación y de si las ejecuciones comparten carpeta:

| Qué intenta iniciarse | Mismo evento o ejecución manual | Otro evento o ejecución manual, carpeta compartida | Otro evento o ejecución manual, **Create New Worktree** o **Scratch** |
| --- | --- | --- | --- |
| Comprobación | Espera hasta que la ejecución termine y después espera 30 minutos | Espera y después se ejecuta de inmediato al terminar la ejecución | Sigue ejecutándose en su propio intervalo |
| Programación horaria | Registra **Skipped** y pasa a la siguiente hora prevista | Registra **Skipped** y pasa a la siguiente hora prevista | Inicia su propia ejecución en paralelo |
| **Run Now** | Rechaza iniciar una segunda ejecución manual | Rechaza iniciar otra ejecución | Inicia una ejecución manual en paralelo |
| **Run Now with Text…** (solo para agentes) | Pone su texto en la cola de la ejecución manual en curso | Rechaza iniciar otra ejecución | Inicia una ejecución manual en paralelo |

- **Carpetas compartidas:** Las ejecuciones comparten carpeta en todos los modos excepto **Create New Worktree** y **Scratch** — esto incluye **Use Current State**, **Create New Branch**, **Switch to Branch**, **Use Existing Worktree** y cualquier carpeta que no sea de Git. En una carpeta compartida trabaja solo una ejecución a la vez.
- **Ejecuciones terminadas con el programa del agente abierto:** Cuando una ejecución termina, deja de bloquear nuevas ejecuciones, aunque el programa de su agente siga abierto. Antes de iniciar la siguiente ejecución del mismo evento o ejecución manual, o de cualquier ejecución en una carpeta compartida, LeapMux detiene primero ese programa abierto.

## Notificaciones y atención {#notifications-and-attention}

En [Pestañas que requieren su atención](/docs/workspace/attention/):

- Las preguntas, las solicitudes de aprobación, las ejecuciones fallidas y las ejecuciones que alcanzan su límite de tiempo llegan a usted tanto si la automatización está configurada en **Quiet** como en **Tell Me**.
- Una ejecución que espera su respuesta aparece en **Tabs That Need You** incluso cuando su pestaña está silenciada.
- Una ejecución fallida aparece en la entrada propia de la automatización, no en la pestaña de la ejecución. Esa entrada se borra solo cuando usted abre la ejecución desde la entrada, descarta la entrada, envía un mensaje para continuar la ejecución, cierra la pestaña de la ejecución o elimina la automatización.
- Tres ejecuciones fallidas seguidas pausan la automatización, y tres ejecuciones sin resolver seguidas pausan un evento de comprobación.
- Tres errores de comprobación seguidos muestran una alerta en **Tabs That Need You** mientras la comprobación mantiene su intervalo. Un error de **Only if** muestra una alerta de inmediato sin pausar la automatización.

## Limpieza de ejecuciones antiguas {#cleanup-of-old-runs}

Cada Worker tiene un ajuste de retención que controla cuántas ejecuciones terminadas se conservan por automatización. Abra el menú **`⋯`** de una máquina debajo de **Workers** y seleccione **Automation Runs…** para elegir **Keep a number** o **Keep all**.

Cuando la limpieza elimina una ejecución antigua, cierra las pestañas de la ejecución y elimina las carpetas que la ejecución creó, según estas reglas:

- **Los cambios sin confirmar y los commits únicos se conservan:** La limpieza conserva un worktree cuando tiene archivos rastreados modificados o nuevos, archivos sin rastrear o commits que ninguna otra rama local, etiqueta o rama de seguimiento remoto contiene. La vista **Runs** indica por qué se conservó la carpeta.
- **Los archivos que Git ignora se eliminan con el worktree:** La limpieza elimina los archivos ignorados junto con un worktree limpio sin preguntar, incluidos los planes y los ledgers en `.leapmux`. Un clon de Git dentro de una carpeta ignorada también se elimina, junto con sus commits.
- **Ramas:** Para **Create New Worktree**, la limpieza elimina la rama de la ejecución cuando no se perdería ningún commit único. Para **Create New Branch**, la limpieza aplica la misma regla y elimina la rama de la ejecución cuando el checkout ya no está en ella y no se perdería ningún commit único.
- **Carpetas Scratch:** La limpieza elimina una carpeta Scratch creada por la ejecución, a menos que usted haya asumido el control de la ejecución, haya anclado su pestaña o haya elegido **Keep** al cerrar la última pestaña.
- **Carpetas que no pertenecen a la ejecución:** La limpieza nunca elimina el checkout principal, una carpeta que un agente solo seleccionó ni un worktree que un agente creó directamente con `git worktree add` o `leapmux worktree create`.

## Confianza en carpetas para una ejecución {#folder-trust-for-a-run}

Algunos agentes (GitHub Copilot, Hermes, Grok Build y ZCode) preguntan si confiar en cada carpeta nueva antes de cargar servidores MCP, skills o hooks del proyecto. Como cada ejecución crea un worktree nuevo o una carpeta Scratch nueva, LeapMux nunca detiene una ejecución para hacer esa pregunta:

- Si la carpeta de la ejecución es un worktree de un repositorio en cuya carpeta superior usted ya confió en ese programa de agente, LeapMux confía automáticamente en el nuevo worktree dentro de ese programa.
- En caso contrario — incluidas las carpetas **Scratch**, o cuando solo se confió en una subcarpeta — LeapMux no confía en la carpeta nueva. La ejecución continúa sin los elementos del proyecto que requieren confianza, y la lista de ejecuciones muestra un aviso con la carpeta en la que debe confiar una vez en una pestaña normal.
- Confiar en el worktree de una ejecución añade una entrada a la lista de confianza propia de ese programa de agente. La limpieza elimina la entrada cuando el programa admite eliminarla; en caso contrario, la entrada permanece después en la lista de configuración de ese programa.

## Cuando un agente cambia una automatización {#when-an-agent-changes-an-automation}

Un agente en una pestaña puede crear, editar, pausar o eliminar de inmediato cualquier automatización de sus Workers, incluidas las automatizaciones que usted creó.

- Cada cambio hecho por un agente aparece en **Tabs That Need You** como **New Automation**, **Changed Automation** o **Deleted Automation**.
- Haga clic en **Review…** (o en **Restore…** cuando una automatización eliminada tenía varias versiones) para ver cada campo modificado, incluidos **Changes since version 1** y **Load Earlier Versions** cuando un agente editó una automatización varias veces.
- Haga clic en **Restore** — o ejecute `leapmux automation restore <automation>` — para recuperar una versión anterior o una automatización eliminada.
- Haga clic en **Show Source** para ver el código Markdown de una instrucción.
- **Acknowledge** borra la alerta y elimina las versiones anteriores del cambio. Haga clic en este botón para mantener el estado actual.

## Páginas relacionadas {#related}

- [Crear una automatización](/docs/automations/create-an-automation/): configure programaciones, comprobaciones y opciones de ejecución.
- [Cerrar y eliminar worktrees](/docs/workspace/close-and-delete-worktrees/): cómo se compara la eliminación manual de worktrees con la limpieza de automatizaciones.
- [Modelo de confianza](/docs/security/trust-model/): qué pueden y qué no pueden hacer los agentes con las automatizaciones.
