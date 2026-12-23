---
title: "LeapMux y tmux"
description: "Compare LeapMux con tmux para agentes de programación: un espacio de trabajo con chats, diffs y worktrees, o terminales simples, y cuándo conviene cada uno."
weight: 1
source_blob: f1944155640dbb3441fe8fbc8124641e67c80365
---

`tmux` es un multiplexor de terminales. Mantiene activos los shells en una máquina, y muchos usuarios ejecutan cada agente de programación en uno de sus paneles. LeapMux es un espacio de trabajo para agentes de programación, con un chat para cada agente, diffs y worktrees de Git.

La información sobre `tmux` de esta página procede de su manual y su repositorio, consultados el {{< compare-checked >}}.

## La diferencia principal {#the-main-difference}

`tmux` muestra la terminal de cada programa y no sabe de qué programa se trata. Puede marcar una ventana en la que suena la campana de la terminal. La versión de desarrollo también puede mostrar un estado como `blocked`, cuando el agente lo notifica mediante el protocolo OSC 7501.

LeapMux usa el protocolo nativo de cada agente. Por eso muestra un chat, el diff de cada edición y las solicitudes de aprobación de los agentes que las tienen. Sabe si un agente trabaja o espera su respuesta, y enumera los agentes que esperan.

## Correspondencia de conceptos {#how-the-concepts-map}

{{< compare-table tool="tmux" >}}

Para las teclas y los comandos de uso diario, consulte [Sus tareas diarias de tmux](/docs/getting-started/migrating/#your-daily-tmux-tasks).

## Cuándo elegir tmux {#choose-tmux-when}

- Quiere una herramienta pequeña que se pueda instalar en casi cualquier máquina Unix, sin aplicación y sin página web.
- Usted trabaja en una terminal por SSH y no quiere nada más.
- Usted ejecuta uno o dos agentes, y la interfaz de terminal de cada uno es suficiente.
- Necesita una herramienta que sea estable desde hace muchos años. LeapMux es software en versión preliminar.
- Necesita una licencia de código abierto permisiva. `tmux` usa la licencia ISC, y LeapMux es software de [código fuente disponible (source-available)](/docs/reference/legal/).

## Cuándo elegir LeapMux {#choose-leapmux-when}

- Usted ejecuta varios agentes y pierde de vista cuál espera su respuesta.
- Quiere que LeapMux cree un worktree de Git para cada agente y le avise antes de eliminar trabajo sin confirmar.
- Quiere leer los diffs en una misma interfaz para todos los agentes y citar líneas de un diff en sus mensajes al agente.
- Sus agentes se ejecutan en una máquina detrás de NAT y no quiere abrir un puerto SSH.
- Quiere acceder a sus agentes desde un navegador, también en un teléfono.
- Quiere scripts que esperen a un agente y lean su respuesta en formato JSON, en lugar de extraerla de la pantalla.

## Usar ambos {#use-both}

Puede iniciar `tmux` en una pestaña de terminal de LeapMux, porque la pestaña es una terminal completa. Mantenga una sesión de `tmux` para los trabajos largos del shell y ejecute sus agentes como pestañas de LeapMux.

## Migrar desde tmux {#move-from-tmux}

La página [Migrar desde tmux u otra herramienta](/docs/getting-started/migrating/) indica los pasos. Puede continuar una conversación que inició con un agente en `tmux`.
