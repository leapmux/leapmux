---
title: "Pestañas que requieren su atención"
description: "Vea qué agentes esperan en sus espacios de trabajo, apruebe o deniegue en la barra lateral, revise cambios y silencie el sonido de fin de turno por dispositivo."
type: docs
weight: 4
source_blob: 771e5d95040ec7f7fbebaa9d82958d20bb0f943b
---

Debajo de **Workspaces**, en la barra lateral izquierda, puede ver qué agentes esperan una respuesta. Allí puede aprobar un comando sin salir del chat que está leyendo.

{{< screenshot src="attention-list" alt="Debajo de Workspaces, Check retries pide permiso para ejecutar go test ./... en Refunds. Trace retention espera una respuesta en Telemetry." caption="Haga clic en Allow o en Deny para permitir o rechazar el comando. Haga clic en Trace retention para responder a la pregunta en el chat." >}}

## Leer la lista {#read-the-list}

Haga clic en una pestaña de la lista para abrirla o presione `⌘J` / `Ctrl+J` para ir a la siguiente pestaña de la lista. En Windows o Linux, si una terminal tiene el foco, presione `Ctrl+Shift+J`. El atajo omite los elementos que no tienen pestaña, como las preguntas sobre la memoria compartida.

La campana junto a **Workspaces** indica el número de elementos. Haga clic en la campana para ocultar o mostrar la lista. La campana desaparece cuando la lista está vacía.

La lista abarca todos los espacios de trabajo sin archivar. Al principio muestra cuatro elementos como máximo. Haga clic en **Show N More** para ver el resto.

| Orden | Qué aparece |
| --- | --- |
| 1 | Agentes que esperan un permiso, una respuesta o la aprobación de un plan |
| 2 | [Preguntas sobre la memoria compartida](#review-changes-to-memory-roles-and-launch-defaults), [alertas de automatizaciones](/docs/automations/runs/#notifications-and-attention) y tarjetas de revisión de los cambios que hacen los agentes |
| 3 | Errores y terminales que han finalizado |
| 4 | Turnos completados, ejecuciones finalizadas de automatizaciones con la opción **Tell Me** y nueva salida de las terminales |

Un turno empieza con su mensaje y termina con la última respuesta del agente. Si una pestaña ya está visible, la lista omite los errores y las novedades de esa pestaña. Las solicitudes que requieren su respuesta siguen apareciendo.

Por lo general, la lista omite las [pestañas silenciadas y delegadas](/docs/workspace/tabs/#tab-notifications). Aun así, puede que tenga que responder en dos casos.

- Una pestaña hija delegada espera un permiso o una respuesta y su pestaña padre se detiene o permanece inactiva.
- Una [ejecución de una automatización](/docs/automations/runs/#notifications-and-attention) espera su respuesta, incluso si ha silenciado la pestaña de esa ejecución.

## Abrir Overview {#open-overview}

Presione `⇧⌘O` / `Ctrl+Shift+O`, seleccione **Toggle Overview** en la paleta de comandos o seleccione **Overview** en el menú de la sección de espacios de trabajo. Seleccione **Current Workspace** o **All Workspaces** para cambiar el alcance de la vista.

Haga clic en **Open in Tab** para mantener Overview a la vista junto a su trabajo. La pestaña conserva el alcance y el intervalo de tiempo que seleccionó.

Overview reúne los elementos que requieren su atención, los agentes que están trabajando y un resumen de la actividad reciente. En **Since you were away (digest)**, seleccione **Last Visit**, **1h**, **24h** o **7d**. El resumen cuenta los turnos completados, las tareas pendientes y las ejecuciones de automatizaciones, e incluye el uso registrado por los Workers conectados.

{{< screenshot src="workspace-overview" alt="Overview con las secciones Needs attention, Active & working y Since you were away (digest)." >}}

Desde la línea de comandos, use `leapmux tree` para ver el estado actual y `leapmux digest --since 24h` para ver la actividad reciente.

## Responder a un agente {#answer-an-agent}

Antes de decidir, lea el comando o el nombre del archivo que aparece debajo del título de la pestaña.

- **Allow** aprueba la acción. **Deny** la rechaza. **Deny & Stop** también pone fin al turno.
- La flecha junto a **Allow** ofrece varias opciones para aprobar la acción y cambiar el modo de permisos durante el resto de la sesión.
- **Review…** sustituye a **Allow** cuando el agente quiere modificar un archivo o cuando la barra lateral no puede mostrar la solicitud completa. Revise la solicitud en el cuadro de diálogo antes de decidir. Si LeapMux no conoce todos los argumentos, haga clic en **Open Chat**.

Si se trata de una pregunta o de un plan, haga clic en el título de la pestaña y responda en el chat. Consulte [Responder desde la barra lateral](/docs/agents/permissions/#answer-from-the-sidebar) para conocer el alcance de cada aprobación.

## Revisar los cambios en la memoria, los roles y los valores predeterminados de inicio {#review-changes-to-memory-roles-and-launch-defaults}

Cuando aparece una tarjeta de revisión, el cambio ya se ha aplicado. El agente puede seguir trabajando mientras usted lo revisa.

Aparece una tarjeta si un agente modifica un rol, las instrucciones, los ajustes de la memoria o los [valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults), incluso cuando la memoria compartida está desactivada. También aparecen tarjetas para los [cambios de alto impacto en las entradas de la memoria](/docs/workspace/shared-memory/#review-what-agents-change) y los [cambios en las automatizaciones](/docs/automations/runs/#when-an-agent-changes-an-automation).

Haga clic en **Review…** para comparar el estado actual con la versión 1 y consultar las versiones anteriores. Si el cambio selecciona **Bypass** o un agente que trabaja sin preguntar, aparece una advertencia de color ámbar en la tarjeta y en el cuadro de diálogo.

{{< screenshot src="launch-defaults-approval-dialog" alt="Changed Launch Defaults con una advertencia de color ámbar sobre Bypass, los valores predeterminados actuales y un botón Restore para cada versión anterior" caption="Compruebe los permisos actuales antes de decidir si quiere restaurar una versión anterior." >}}

Solo usted puede descartar o posponer una tarjeta de revisión. No puede posponer una tarjeta **Deleted Automation**. Al descartar la tarjeta de revisión de una automatización, se eliminan las versiones anteriores guardadas para ese cambio.

- Para conservar el cambio, haga clic en **×** en la tarjeta o en **Dismiss** en el cuadro de diálogo.
- Para deshacer un cambio, haga clic en **Restore**. Si hay varias versiones anteriores, haga clic en **Restore…** y seleccione una. Al restaurar un rol eliminado, también se restauran las entradas eliminadas junto con él.
- Para eliminar una entrada nueva o un rol nuevo, haga clic en **Delete**. Si el rol nuevo ya tiene entradas o se ha modificado desde su creación, primero se abre el cuadro de diálogo de revisión.

Cuando la memoria compartida está activada, hay dos preguntas que debe responder antes de que LeapMux aplique el cambio.

- Si un agente inició la tarea de añadir una entrada confirmada a `AGENTS.md` o `CLAUDE.md`, LeapMux le pregunta qué hacer cuando el texto se incorpora a la rama predeterminada. Seleccione **Keep** o **Delete** para la entrada de la memoria. El archivo no cambia.
- Si un checkout de Git pasa a apuntar a otro repositorio remoto, seleccione **Start Empty** o haga clic en **Review…** para comparar los repositorios antes de conservar la memoria compartida.

## Ocultar o quitar un elemento {#hide-or-remove-an-item}

Haga clic en el icono del despertador para ocultar una solicitud durante 30 minutos. Para elegir otro plazo, haga clic en la flecha junto al despertador y seleccione **2 Hours** o **Until Tomorrow at 9:00**.

{{< screenshot src="attention-snooze" alt="El menú del despertador de Trace retention ofrece 30 Minutes, 2 Hours y Until Tomorrow at 9:00" caption="Si pospone la solicitud, LeapMux la oculta. El agente sigue esperando su respuesta." >}}

Un elemento pospuesto puede volver a aparecer antes de lo previsto si ocurre algo nuevo en la pestaña o si un agente vuelve a modificar ese elemento.

- Haga clic en **×** para descartar una novedad. Una solicitud permanece en la lista hasta que alguien la responda o el agente la cancele.
- Haga clic en **Clear Done** para quitar de la lista los turnos completados y la nueva salida de las terminales. Los elementos pospuestos vuelven a aparecer de todos modos.

**Clear Done** aparece cuando la lista tiene más de cuatro elementos e incluye al menos un turno completado o nueva salida de una terminal. Si la lista oculta algún elemento de otro tipo, haga clic primero en **Show N More**.

## Ver qué le queda por revisar {#see-what-you-did-not-review}

Cuando tres o más espacios de trabajo tienen cambios que no ha [marcado como vistos](/docs/guides/review-a-change/), un aviso en la sección **Workspaces** indica cuántas líneas quedan por revisar. Haga clic en el aviso y seleccione un espacio de trabajo para ver los archivos modificados. Los [espacios de trabajo anclados](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) no cuentan.

## Oír un sonido cuando termina un turno {#hear-when-a-turn-ends}

LeapMux puede reproducir un sonido cuando un agente termina un turno, espera una respuesta o finaliza su ejecución. Solo la última pestaña del navegador o ventana de escritorio que usó reproduce el sonido, como máximo una vez por minuto.

Una pestaña silenciada no produce ningún sonido. Una pestaña delegada suena solo cuando una pregunta o una solicitud de aprobación requiere su respuesta. Consulte [Notificaciones (Notifications)](/docs/preferences/settings/#notifications) para conocer los demás casos en los que LeapMux no reproduce ningún sonido.

Una campana tachada junto a **Workspaces** indica que el sonido está desactivado. Para silenciar un solo dispositivo, cambie el ajuste en ese dispositivo.

1. Abra **Preferences → Notifications**.
2. Junto a **Turn-end sound**, haga clic en **Account default** y seleccione **Override on This Device**. Si omite este paso, cambiará el sonido de toda la cuenta.
3. Seleccione **None**.

{{< screenshot src="attention-sound" alt="El menú Account default junto a Turn-end sound muestra Use Account Default y Override on This Device" caption="Seleccione Override on This Device antes de seleccionar None." >}}

## Usar la línea de comandos {#use-the-command-line}

Enumere las pestañas que requieren su atención. El comando incluye las pestañas silenciadas y delegadas y omite las pospuestas. Añada `--json` para ver el modo de notificación de cada pestaña.

```sh
leapmux tab list --attention
```

Sustituya `<tab>` por el ID de una pestaña. El primer comando pospone la pestaña durante dos horas. El segundo descarta una novedad. No puede descartar una solicitud que aún requiere una respuesta.

```sh
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

Use estos [comandos](/docs/reference/commands/memory/) para las preguntas y las tarjetas de revisión sobre la memoria compartida, los roles y los valores predeterminados de inicio. Las tarjetas de las automatizaciones tienen [comandos propios](/docs/reference/commands/automations/).

| Tarea | Comando |
| --- | --- |
| Enumerar las tarjetas de revisión | `leapmux memory notices` |
| Descartar una tarjeta o deshacer un cambio | `leapmux memory dismiss <notice>` o `leapmux memory revert <notice>` |
| Restaurar un rol eliminado y sus entradas | `leapmux role restore <role>` |
| Enumerar las preguntas | `leapmux memory requests` |
| Responder a una pregunta | `leapmux memory approve <change>` o `leapmux memory deny <change>` |
| Posponer una tarjeta o una pregunta | `leapmux memory snooze <id>` |

## Páginas relacionadas {#related}

- [Permisos y aprobaciones](/docs/agents/permissions/): decida con qué frecuencia le pregunta un agente.
- [Espacios de trabajo](/docs/workspace/workspaces/): encuentre una pestaña en la barra lateral y agrupe sus espacios de trabajo por repositorio.
- [Atajos de teclado](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): encuentre una solicitud de aprobación, una pestaña o un archivo con la paleta de comandos.
