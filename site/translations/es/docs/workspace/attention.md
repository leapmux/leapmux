---
title: "Pestañas que requieren su atención"
description: "Encuentre en cualquier espacio de trabajo el agente que le espera, respóndale en la barra lateral, decida sobre la memoria compartida y oiga el fin de un turno."
type: docs
weight: 4
source_blob: 41b4c8deae10f8690a37ffd834ee7034423d9d23
---

LeapMux enumera las pestañas que requieren su atención justo debajo del encabezado **Workspaces** de la barra lateral izquierda. Esta página muestra cómo leer la lista, cómo responder a un agente desde ella y cómo ocultar un elemento durante un tiempo.

## Leer la lista {#read-the-list}

La lista abarca todos sus espacios de trabajo que no están archivados. Muestra primero los elementos más urgentes:

1. Agentes que esperan un permiso, una respuesta o la aprobación de un plan.
2. Preguntas sobre la [memoria compartida](#answer-a-question-about-the-memory). Los agentes siguen trabajando mientras estas preguntas esperan respuesta.
3. Errores, y terminales que finalizaron.
4. Turnos completados, y actividad nueva en las terminales. Un turno es el trabajo de un agente desde que usted envía un mensaje hasta la última respuesta del agente.

Haga clic en un elemento para ir a su pestaña, o presione `⇧⌘A` / `Ctrl+Shift+A` para ir al siguiente. La lista muestra cuatro elementos como máximo. Haga clic en **Show N More** para ver el resto.

La lista no muestra los errores ni las novedades de una pestaña que está en su pantalla. Tampoco muestra los turnos completados de una [pestaña hija](/docs/workspace/open-a-tab/#open-a-child-tab).

Haga clic en la campana situada junto a **Workspaces** para ocultar o mostrar la lista. La campana desaparece cuando la lista está vacía.

## Responder a un agente {#answer-an-agent}

Cuando un agente pide un permiso, el elemento de la lista muestra el comando o el archivo. Haga clic en **Allow** o en **Deny** para responder. La flecha situada junto a **Allow** abre un menú. Sus opciones permiten la acción y, después, cambian el modo de permisos de la sesión. La sección [Responder desde la barra lateral](/docs/agents/permissions/#answer-from-the-sidebar) explica cada botón.

Si se trata de una pregunta o de un plan, haga clic en el elemento y responda en el chat.

## Responder a una pregunta sobre la memoria {#answer-a-question-about-the-memory}

En el modo **Smart** de la memoria, un agente le pregunta antes de añadir una entrada para todos los agentes o para un rol, y antes de modificar una entrada que usted confirmó. El elemento de la lista muestra el texto nuevo y, si se trata de una modificación, también el actual.

- **Allow** guarda el cambio, y **Deny** lo rechaza.
- La flecha situada junto a **Allow** ofrece otras dos opciones. **Edit Before Allowing…** le permite corregir antes el texto. **Allow for This Workspace Only** guarda el texto para los agentes de este espacio de trabajo, y todos los demás agentes conservan lo que tienen.
- Para ver por qué pregunta el agente, o para rechazar el cambio e indicar el motivo, haga clic en el elemento.

El propio LeapMux hace además otras dos preguntas: si quiere conservar una entrada confirmada que ahora figura en `AGENTS.md`, y si quiere conservar la memoria de un repositorio cuyo repositorio remoto cambió. La sección [Decidir qué pueden cambiar los agentes](/docs/workspace/shared-memory/#decide-what-agents-may-change) muestra cómo recibir menos preguntas de este tipo.

## Ocultar o quitar un elemento {#hide-or-remove-an-item}

- El icono del despertador, **Snooze for 30 Minutes** (posponer), oculta una solicitud durante 30 minutos. La flecha situada al lado ofrece también **2 Hours** y **Until Tomorrow at 9:00**. El elemento vuelve antes a la lista cuando ocurre algo nuevo en la pestaña. El agente no recibe ningún aviso de que usted pospuso la solicitud, y sigue esperando su respuesta.
- **×** quita un elemento que no pregunta nada. Una solicitud o una pregunta permanece en la lista hasta que alguien la responda o el agente la cancele.
- **Clear Done** quita de la lista los turnos completados y la actividad nueva. Un elemento que usted ocultó con **Snooze** vuelve a aparecer de todos modos. El botón aparece cuando la lista tiene más de cuatro elementos.

## Ver qué le queda por revisar {#see-what-you-did-not-review}

Cuando tres o más espacios de trabajo tienen cambios que usted no ha [marcado como vistos](/docs/guides/review-a-change/), un aviso debajo de **In Progress** indica cuántas líneas le quedan por revisar. Haga clic en el aviso y seleccione un espacio de trabajo para abrir la lista de archivos modificados de ese espacio de trabajo. Un [espacio de trabajo anclado](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) no se cuenta.

## Oír un sonido cuando termina un turno {#hear-when-a-turn-ends}

LeapMux reproduce un sonido cuando un agente termina un turno, espera su respuesta o finaliza su ejecución. **Preferences → Notifications → Turn-end sound** cambia el sonido. Una campana tachada junto a **Workspaces** significa que el sonido está desactivado.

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

Las preguntas sobre la memoria tienen sus propios comandos: `leapmux memory requests` las enumera, y `leapmux memory approve <change>`, `deny` y `snooze` responden a una pregunta o la ocultan.

`leapmux tab list --attention` también muestra los turnos completados de las pestañas hijas. Estos turnos no aparecen en la barra lateral.

## Páginas relacionadas {#related}

- [Permisos y aprobaciones](/docs/agents/permissions/): decida con qué frecuencia le pregunta un agente.
- [Espacios de trabajo](/docs/workspace/workspaces/): encuentre una pestaña en la barra lateral y agrupe sus espacios de trabajo por repositorio.
- [Atajos de teclado](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): encuentre una solicitud de aprobación, una pestaña o un archivo con la paleta de comandos.
