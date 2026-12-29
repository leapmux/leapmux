---
title: "LeapMux y Orca"
description: "Compare LeapMux con Orca, la aplicación de escritorio de código abierto: máquinas remotas, agentes, retransmisión y cuándo conviene elegir cada herramienta."
weight: 2
source_blob: d7e9bab88d689f649e172200c66b512462d342c6
---

Orca es una aplicación de escritorio de código abierto que ejecuta varios agentes de programación en paralelo, cada uno en su propio worktree de Git. LeapMux hace lo mismo. La diferencia principal es el servidor de retransmisión: con LeapMux lo aloja usted, y ese servidor conecta las máquinas detrás de NAT con la aplicación de escritorio y con cualquier navegador.

La información sobre Orca de esta página procede de su sitio web, su documentación y su repositorio, consultados el {{< compare-checked >}}.

## La diferencia principal {#the-main-difference}

Orca reúne más tareas de desarrollo en una sola aplicación. Tiene un editor de código, notas en las líneas de un diff, pull requests, issues, plugins y bots que reciben tareas desde aplicaciones de chat. Tiene aplicaciones para teléfonos y un cliente web que usted empareja con su propio servidor de Orca.

LeapMux se centra más en los agentes y en las máquinas. En un solo equipo no necesita un servidor aparte. Para las máquinas detrás de NAT, usted aloja un servidor de retransmisión, y cada máquina establece una conexión saliente con él. El tráfico entre su pantalla y la máquina está cifrado de extremo a extremo con un handshake poscuántico híbrido. La página [Modelo de confianza](/docs/security/trust-model/) indica qué puede ver el servidor de retransmisión y qué no.

Ambas herramientas ejecutan agentes en su equipo, configuran una máquina remota por SSH y muestran pestañas de navegador que los agentes pueden controlar.

## Correspondencia de conceptos {#how-the-concepts-map}

{{< compare-table tool="orca" >}}

## Cuándo elegir Orca {#choose-orca-when}

- Quiere más agentes. Orca configura 42 agentes y tiene un chat estructurado para 20 de ellos. LeapMux es compatible con {{< agent-provider-count >}} agentes.
- Quiere aplicaciones para iOS y Android, con notificaciones push y dictado. Las aplicaciones de Orca están en fase beta. LeapMux no tiene aplicación para teléfonos, pero funciona en el navegador del teléfono.
- Quiere bots que reciban tareas desde Slack, Discord, Telegram, GitHub o Linear, o desde un webhook. LeapMux tiene [automatizaciones](/docs/automations/) programadas y basadas en comprobaciones, pero no tiene integraciones con chats ni webhooks.
- Quiere un editor, notas en las líneas de un diff, pull requests o plugins en la misma aplicación.
- Quiere que un worktree nuevo ejecute un script de preparación o reciba archivos ignorados, como `.env`. LeapMux crea el worktree solo a partir de Git.
- Necesita una licencia de código abierto. Orca usa la licencia MIT, y LeapMux es software de [código fuente disponible (source-available)](/docs/reference/legal/).
- Quiere un producto ya lanzado y con una gran comunidad. LeapMux es software en versión preliminar.

## Cuándo elegir LeapMux {#choose-leapmux-when}

- Sus agentes se ejecutan en una máquina detrás de NAT y quiere acceder a ella desde cualquier navegador sin una VPN. Orca también tiene un cliente web, pero este necesita una ruta de red hasta el servidor de Orca, como Tailscale.
- Quiere alojar su propio servidor de retransmisión. Orca también tiene un servidor de retransmisión con cifrado de extremo a extremo. Lo opera Orca, requiere una cuenta de Orca y lo usa solo la aplicación para teléfonos.
- Sus agentes se ejecutan en hosts SSH y quiere allí el mismo chat que en su propio equipo. En Orca, un chat en un host SSH es una vista de la terminal del agente, no su chat estructurado.
- Quiere que las aprobaciones estén activadas para un agente nuevo. Orca inicia la mayoría de los agentes sin solicitudes de aprobación, y un ajuste cambia ese comportamiento. LeapMux nunca desactiva las aprobaciones por sí mismo, pero [unos pocos agentes](/docs/agents/permissions/#what-a-new-agent-can-do), como Pi, nunca piden aprobación.
- Quiere que varias personas usen un mismo servidor, cada una con su propio inicio de sesión y sus espacios de trabajo privados.
- No quiere informes de uso. Orca envía eventos de uso del producto a menos que los desactive, y LeapMux no envía ninguno.
- Quiere saber qué funciona con cada agente antes de empezar. Cada celda de la [Matriz de funciones de los agentes](/docs/reference/agent-feature-matrix/) está respaldada por una prueba de extremo a extremo superada.

## Migrar desde Orca {#move-from-orca}

LeapMux abre los worktrees de Orca tal como están, porque son worktrees de Git normales. La página [Migrar desde tmux u otra herramienta](/docs/getting-started/migrating/) indica los pasos.
