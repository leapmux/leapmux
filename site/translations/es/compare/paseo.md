---
title: "LeapMux y Paseo"
description: "Compare LeapMux con Paseo, el entorno de código abierto para agentes de programación: cuentas, retransmisión, SSH, agentes y cuándo conviene elegir cada uno."
weight: 6
source_blob: e79b0caf241fb407aa574742f53db92066fa140a
---

Paseo es un entorno de desarrollo de código abierto para agentes de programación. Un daemon se ejecuta en la máquina donde está su código. Una aplicación de escritorio, una aplicación web, aplicaciones para teléfonos y una línea de comandos se conectan a él. De las herramientas de estas páginas, Paseo es la más parecida a LeapMux: ambas mantienen los agentes en las máquinas que usted elige, y ambas tienen un servidor de retransmisión que transporta tráfico cifrado de extremo a extremo.

La información sobre Paseo de esta página procede de su sitio web, su documentación y sus repositorios, consultados el {{< compare-checked >}}.

## La diferencia principal {#the-main-difference}

Paseo conecta sus dispositivos a uno o varios daemons. Un daemon puede tener varias cuentas, y usted puede invitar a compañeros de trabajo con permisos limitados. Todas las cuentas de un daemon comparten los espacios de trabajo del daemon. Un programa independiente, Paseo Hub, inicia agentes desde GitHub, Linear, Slack, Discord, tareas programadas y webhooks. Paseo también tiene un editor, comentarios en los diffs, pull requests, voz y plugins.

LeapMux no necesita un servidor aparte en un solo equipo ni para las máquinas a las que usted accede por SSH. Para las máquinas detrás de NAT, y para varias personas, usted aloja un servidor. Sus dispositivos y las máquinas que ejecutan agentes se conectan a él, y cada persona inicia sesión y tiene espacios de trabajo privados. LeapMux tiene un visor de archivos, pero no un editor, y no tiene plugins. Tiene pestañas de navegador que también funcionan en un navegador web, informes guardados y ventanas flotantes.

Ninguna de las dos herramientas envía informes de uso.

## Correspondencia de conceptos {#how-the-concepts-map}

{{< compare-table tool="paseo" >}}

## Cuándo elegir Paseo {#choose-paseo-when}

- Quiere más agentes. Paseo tiene 11 agentes integrados, un catálogo de al menos 37 agentes ACP y proveedores personalizados. LeapMux es compatible con {{< agent-provider-count >}} agentes.
- Quiere aplicaciones nativas para iOS y Android, con entrada de voz y notificaciones push. LeapMux no tiene aplicación para teléfonos, pero funciona en el navegador del teléfono.
- Quiere acceso remoto sin alojar nada. Paseo opera un servidor de retransmisión que no requiere cuenta.
- Quiere que sus compañeros de trabajo vean y usen los mismos espacios de trabajo. Los espacios de trabajo de LeapMux son siempre privados.
- Quiere un editor, comentarios en los diffs y pull requests en la misma ventana que el agente.
- Quiere agentes que se inicien desde GitHub, Linear, Slack o Discord, o quiere plugins o un SDK de TypeScript. LeapMux tiene [automatizaciones](/docs/automations/) programadas y basadas en comprobaciones en sus máquinas, pero no tiene webhooks ni integraciones con chats.
- Quiere que un worktree nuevo ejecute un script de preparación o reciba archivos ignorados, como `.env`. LeapMux crea el worktree solo a partir de Git.
- Necesita una licencia de código abierto. Paseo usa la licencia Apache 2.0, y LeapMux es software de [código fuente disponible (source-available)](/docs/reference/legal/).

## Cuándo elegir LeapMux {#choose-leapmux-when}

- Quiere que un servidor de retransmisión alojado por usted sea la forma habitual de acceder a una máquina detrás de NAT. Paseo también puede usar un servidor de retransmisión alojado por usted, pero el predeterminado es el que opera Paseo. Una instalación nueva de Paseo mantiene desactivada la retransmisión.
- Quiere que varias personas usen un mismo servidor, cada una con espacios de trabajo privados y su propio inicio de sesión, como una llave de acceso o el inicio de sesión de su empresa.
- Quiere añadir una máquina por SSH sin instalar antes la herramienta en ella. Para usar SSH, Paseo necesita un daemon que usted haya instalado e iniciado en esa máquina.
- Quiere pestañas de navegador en un navegador web o en un teléfono, controladas de forma conjunta por usted y un agente. Las pestañas de navegador de Paseo funcionan solo en su aplicación de escritorio.
- Quiere un intercambio de claves que también proteja frente a la computación cuántica del futuro. LeapMux usa un handshake poscuántico híbrido, y el servidor de retransmisión de Paseo usa X25519. La página [Criptografía](/docs/security/cryptography/) explica los detalles.
- Quiere saber qué funciona con cada agente antes de empezar. Cada celda de la [Matriz de funciones de los agentes](/docs/reference/agent-feature-matrix/) está respaldada por una prueba de extremo a extremo superada.

## Migrar desde Paseo {#move-from-paseo}

LeapMux abre los worktrees de Paseo tal como están, porque son worktrees de Git normales. La página [Migrar desde tmux u otra herramienta](/docs/getting-started/migrating/) indica los pasos.
