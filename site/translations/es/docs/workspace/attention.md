---
title: "Pestañas que requieren su atención"
description: "Encuentre en cualquier espacio de trabajo el agente que le espera, respóndale en la barra lateral, decida sobre la memoria compartida y oiga el fin de un turno."
type: docs
weight: 4
source_blob: 9a24adf6b8e5947f399cff3d330224dc9c8b234e
---

LeapMux enumera las pestañas que requieren su atención justo debajo del encabezado **Workspaces** de la barra lateral izquierda. Esta página muestra cómo leer la lista, cómo responder a un agente desde ella y cómo ocultar un elemento durante un tiempo.

## Leer la lista {#read-the-list}

La lista abarca todos sus espacios de trabajo que no están archivados. Muestra primero los elementos más urgentes:

1. Agentes que esperan un permiso, una respuesta o la aprobación de un plan.
2. Preguntas sobre la [memoria compartida](#review-changes-to-memory-roles-and-launch-defaults) (repositorios remotos modificados y entradas confirmadas que ahora figuran en `AGENTS.md`), [alertas de automatizaciones](/docs/automations/runs/#notifications-and-attention) y tarjetas de revisión posteriores al cambio para automatizaciones, roles, instrucciones, ajustes de la memoria, valores predeterminados de inicio y entradas de la memoria de alto impacto. Los agentes siguen trabajando mientras estos elementos esperan.
3. Errores, y terminales que finalizaron.
4. Turnos completados, ejecuciones de automatizaciones terminadas configuradas en **Tell Me**, y actividad nueva en las terminales. Un turno es el trabajo de un agente desde que usted envía un mensaje hasta la última respuesta del agente.

Haga clic en un elemento para ir a su pestaña, o presione `⇧⌘A` / `Ctrl+Shift+A` para ir al siguiente. La lista muestra cuatro elementos como máximo. Haga clic en **Show N More** para ver el resto.

La lista no muestra los errores ni las novedades de una pestaña que está en su pantalla. También omite las [pestañas silenciadas y delegadas](/docs/workspace/tabs/#tab-notifications), salvo cuando una pestaña hija delegada espera respuesta a una solicitud de aprobación o a una pregunta y su pestaña padre se detiene o permanece inactiva, o cuando una [ejecución de una automatización](/docs/automations/runs/#notifications-and-attention) espera su respuesta.

Haga clic en la campana situada junto a **Workspaces** para ocultar o mostrar la lista. La campana desaparece cuando la lista está vacía.

## Responder a un agente {#answer-an-agent}

Cuando un agente pide un permiso, el elemento de la lista muestra el comando o el archivo. Haga clic en **Allow** o en **Deny** para responder. La flecha situada junto a **Allow** abre un menú. Sus opciones permiten la acción y, después, cambian el modo de permisos de la sesión. La sección [Responder desde la barra lateral](/docs/agents/permissions/#answer-from-the-sidebar) explica cada botón.

**Review…** aparece en lugar de **Allow** cuando el texto es demasiado largo para la lista, y siempre que el agente quiere modificar un archivo. Este botón abre un cuadro de diálogo con el texto completo o con el cambio. Allí puede permitir o rechazar la acción.

Si se trata de una pregunta o de un plan, haga clic en el elemento y responda en el chat.

## Revisar los cambios en la memoria, los roles y los valores predeterminados de inicio {#review-changes-to-memory-roles-and-launch-defaults}

Cuando un agente crea, edita o elimina un rol, edita instrucciones, modifica los ajustes de la memoria, cambia los [valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults) o modifica una entrada de la memoria de alto impacto (**You**, **Role**, **Confirmed**, un movimiento hacia **You** o hacia un **Role**, o un cambio de ordenación por una rama eliminada), el cambio se aplica de inmediato y añade aquí una tarjeta de revisión, incluso mientras la memoria compartida está desactivada. Estas tarjetas usan el mismo modelo de revisión posterior al cambio que las automatizaciones:

- **Review…** abre un cuadro de diálogo con el estado actual, los cambios acumulados desde la versión 1 y cada versión anterior con su propio botón **Restore**.
- **Restore** (o **Restore…** cuando existe más de una versión anterior) revierte el cambio a una versión anterior. Al restaurar un **Deleted Role**, se restauran tanto el rol como todas las entradas eliminadas junto con él.
- **Delete** elimina una entrada o un rol recién creados (y abre primero **Review…** cuando un rol nuevo ya tiene entradas o ediciones posteriores).
- **×** (Dismiss) quita la tarjeta y mantiene el estado actual; **Snooze** oculta la tarjeta hasta que venza el plazo o hasta que un agente vuelva a editar el mismo destino. Solo usted puede descartar o posponer una tarjeta.
- Las tarjetas que seleccionan **Bypass** o un agente que se ejecuta sin preguntar muestran una advertencia ámbar en la barra lateral y en **Review…**.

{{< screenshot src="launch-defaults-approval-dialog" alt="Cuadro de diálogo de revisión para Launch defaults modificados, que muestra la advertencia de Bypass, la tabla de valores predeterminados actuales para New agent tabs, Agents that an agent opens y New automations, Earlier versions con Restore y Dismiss." caption="Changed Launch Defaults en Review… muestra la advertencia de Bypass, los valores predeterminados actuales y Restore para cada versión." >}}

Cuando la memoria compartida está activada, LeapMux también hace aquí dos preguntas antes de aplicar el cambio: si quiere eliminar una entrada confirmada que ahora figura en `AGENTS.md` en la rama predeterminada (**Keep** / **Delete**), y si quiere conservar la memoria de un repositorio cuyo repositorio remoto de Git cambió (**Start Empty** / **Review…**). Consulte [Revisar qué cambian los agentes](/docs/workspace/shared-memory/#review-what-agents-change).

## Ocultar o quitar un elemento {#hide-or-remove-an-item}

- El icono del despertador, **Snooze for 30 Minutes** (posponer), oculta una solicitud durante 30 minutos. La flecha situada al lado ofrece también **2 Hours** y **Until Tomorrow at 9:00**. El elemento vuelve antes a la lista cuando ocurre algo nuevo en la pestaña. El agente no recibe ningún aviso de que usted pospuso la solicitud, y sigue esperando su respuesta.
- **×** quita un elemento que no pregunta nada. Una solicitud o una pregunta permanece en la lista hasta que alguien la responda o el agente la cancele.
- **Clear Done** quita de la lista los turnos completados y la actividad nueva. Un elemento que usted ocultó con **Snooze** vuelve a aparecer de todos modos. El botón aparece cuando la lista tiene más de cuatro elementos, incluye al menos un turno completado y está expandida o tiene solo turnos completados entre los elementos ocultos.

## Ver qué le queda por revisar {#see-what-you-did-not-review}

Cuando tres o más espacios de trabajo tienen cambios que usted no ha [marcado como vistos](/docs/guides/review-a-change/), un aviso debajo de **In Progress** indica cuántas líneas le quedan por revisar. Haga clic en el aviso y seleccione un espacio de trabajo para abrir la lista de archivos modificados de ese espacio de trabajo. Un [espacio de trabajo anclado](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) no se cuenta.

## Oír un sonido cuando termina un turno {#hear-when-a-turn-ends}

LeapMux reproduce un sonido cuando un agente termina un turno, espera su respuesta o finaliza su ejecución. Una [pestaña silenciada](/docs/workspace/tabs/#tab-notifications) no produce ningún sonido, y una pestaña delegada suena solo cuando una solicitud de aprobación o una pregunta de esa pestaña requiere que usted responda. **Preferences → Notifications → Turn-end sound** cambia el sonido. Una campana tachada junto a **Workspaces** significa que el sonido está desactivado.

Solo la última ventana que usted usó reproduce el sonido. Cada pestaña de su navegador web y cada ventana de escritorio cuentan como una ventana, sin importar qué espacio de trabajo muestre. Para silenciar un dispositivo, siga estos pasos en ese dispositivo:

1. Abra **Preferences → Notifications**.
2. Haga clic en **Account default** junto a **Turn-end sound** y seleccione **Override on This Device**. Sin este paso, la opción que elija a continuación se aplica a todos sus dispositivos.
3. Seleccione **None**.

## Usar la línea de comandos {#use-the-command-line}

Muestre la lista, oculte el elemento de una pestaña durante dos horas o quite el elemento:

```sh
leapmux tab list --attention
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

Las tarjetas de revisión y las preguntas sobre la memoria tienen sus propios comandos. `leapmux memory notices` enumera las tarjetas de revisión activas, mientras que `leapmux memory dismiss <notice>`, `revert <notice>` y `snooze <notice>` actúan sobre ellas. Además, `leapmux role restore <role>` restaura un rol y sus entradas eliminadas, y `leapmux memory requests`, `approve`, `deny` y `snooze` gestionan las preguntas sobre cambios de repositorio remoto y coincidencias con archivos.

`leapmux tab list --attention` también muestra las [pestañas silenciadas y delegadas](/docs/workspace/tabs/#tab-notifications), que la lista de la barra lateral omite. Añada `--json` para ver el modo de cada pestaña.

## Páginas relacionadas {#related}

- [Permisos y aprobaciones](/docs/agents/permissions/): decida con qué frecuencia le pregunta un agente.
- [Espacios de trabajo](/docs/workspace/workspaces/): encuentre una pestaña en la barra lateral y agrupe sus espacios de trabajo por repositorio.
- [Atajos de teclado](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): encuentre una solicitud de aprobación, una pestaña o un archivo con la paleta de comandos.
