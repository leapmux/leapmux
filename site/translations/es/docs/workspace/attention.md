---
title: "Pestañas que requieren su atención"
description: "Encuentre en cualquier espacio de trabajo el agente que le espera, respóndale en la barra lateral, posponga su solicitud y oiga un sonido al terminar un turno."
type: docs
weight: 4
source_blob: baaf7c388f049abbe28cf898a557420795d5f4f8
---

LeapMux enumera las pestañas que requieren su atención justo debajo del encabezado **Workspaces** de la barra lateral izquierda. Esta página muestra cómo leer la lista, cómo responder a un agente desde ella y cómo ocultar un elemento durante un tiempo.

## Leer la lista {#read-the-list}

La lista abarca todos sus espacios de trabajo que no están archivados. Muestra primero los elementos más urgentes:

1. Agentes que esperan un permiso, una respuesta o la aprobación de un plan.
2. Errores, y terminales que finalizaron.
3. Turnos completados, y actividad nueva en las terminales. Un turno es el trabajo de un agente desde que usted envía un mensaje hasta la última respuesta del agente.

Haga clic en un elemento para ir a su pestaña, o presione `⇧⌘A` / `Ctrl+Shift+A` para ir al siguiente. La lista muestra cuatro elementos como máximo. Haga clic en **Show N More** para ver el resto.

La lista no muestra los errores ni las novedades de una pestaña que está en su pantalla. Tampoco muestra los turnos completados de una [pestaña hija](/docs/workspace/open-a-tab/#open-a-child-tab).

Haga clic en la campana situada junto a **Workspaces** para ocultar o mostrar la lista. La campana desaparece cuando la lista está vacía.

## Responder a un agente {#answer-an-agent}

Cuando un agente pide un permiso, el elemento de la lista muestra el comando o el archivo. Haga clic en **Allow** o en **Deny** para responder. La flecha situada junto a **Allow** abre un menú. Sus opciones permiten la acción y, después, cambian el modo de permisos de la sesión. La sección [Responder desde la barra lateral](/docs/agents/permissions/#answer-from-the-sidebar) explica cada botón.

Si se trata de una pregunta o de un plan, haga clic en el elemento y responda en el chat.

## Ocultar o quitar un elemento {#hide-or-remove-an-item}

- El icono del despertador, **Snooze for 30 Minutes** (posponer), oculta una solicitud durante 30 minutos. La flecha situada al lado ofrece también **2 Hours** y **Until Tomorrow at 9:00**. El elemento vuelve antes a la lista cuando ocurre algo nuevo en la pestaña. El agente no recibe ningún aviso de que usted pospuso la solicitud, y sigue esperando su respuesta.
- **×** quita un elemento que no sea una solicitud. Una solicitud permanece en la lista hasta que usted la responda o el agente la cancele.
- **Clear Done** quita todos los turnos completados y toda la actividad nueva. El botón aparece cuando la lista tiene más de cuatro elementos.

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

`leapmux tab list --attention` también muestra los turnos completados de las pestañas hijas. Estos turnos no aparecen en la barra lateral.

## Páginas relacionadas {#related}

- [Permisos y aprobaciones](/docs/agents/permissions/): decida con qué frecuencia le pregunta un agente.
- [Espacios de trabajo](/docs/workspace/workspaces/): encuentre una pestaña en la barra lateral y archive el trabajo antiguo.
- [Atajos de teclado](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): encuentre una solicitud de aprobación, una pestaña o un archivo con la paleta de comandos.
