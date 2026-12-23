---
title: "LeapMux y T3 Code"
description: "Compare LeapMux con T3 Code, la interfaz de código abierto para agentes de programación: acceso remoto, cifrado, disposición y cuándo conviene elegir cada una."
weight: 5
source_blob: a226f182c308a3330793bc584a0b74459abf23a0
---

T3 Code es una interfaz de código abierto para agentes de programación. Un servidor de T3 Code se ejecuta en la máquina donde está su código, y una aplicación de escritorio, una aplicación web y aplicaciones para teléfonos muestran los mismos hilos. LeapMux tiene una estructura similar. La diferencia principal es la forma de acceder a su máquina desde fuera: usted aloja el servidor de retransmisión de LeapMux, y el tráfico que pasa por él está cifrado de extremo a extremo.

La información sobre T3 Code de esta página procede de su sitio web, su documentación y su repositorio, consultados el {{< compare-checked >}}.

## La diferencia principal {#the-main-difference}

T3 Code está diseñado para trabajar en una sola conversación a la vez. Cada tarea es un hilo, y un hilo puede tener su propio worktree de Git, terminales, un navegador y el pull request que produce. Para el acceso desde otro dispositivo, T3 Code ofrece T3 Connect. Este servicio del proveedor de T3 Code requiere una cuenta y usa un túnel de Cloudflare. La documentación de T3 Connect describe el cifrado de cada conexión de red, y no un cifrado desde su dispositivo hasta su máquina. Sin T3 Connect, T3 Code funciona a través de una LAN, Tailscale o SSH.

LeapMux está diseñado para trabajar con muchos agentes en una sola pantalla. Las pestañas comparten la ventana en tiles divididos, cuadrículas y ventanas flotantes. En un solo equipo no necesita un servidor aparte. Para el acceso desde fuera, usted aloja un servidor de retransmisión, y cada máquina establece una conexión saliente con él. Su aplicación y la máquina crean un canal cifrado de extremo a extremo a través de ese servidor. La página [Modelo de confianza](/docs/security/trust-model/) indica qué puede ver aún el servidor de retransmisión.

Ambas herramientas configuran un host SSH por usted, y ambas transmiten las pestañas de navegador desde la máquina del agente hasta su dispositivo.

## Correspondencia de conceptos {#how-the-concepts-map}

{{< compare-table tool="t3-code" >}}

## Cuándo elegir T3 Code {#choose-t3-code-when}

- Quiere aplicaciones nativas para iOS y Android, con un aviso cuando un agente termina o necesita una respuesta. LeapMux no tiene aplicación para teléfonos, pero funciona en el navegador del teléfono.
- Quiere acceso remoto sin alojar nada. T3 Connect requiere una cuenta y es gratuito para un máximo de tres máquinas.
- Quiere revisar y fusionar pull requests, y administrar issues, en la misma aplicación que sus agentes.
- Quiere un agente que no es compatible con LeapMux. T3 Code tiene 9 agentes integrados y también ejecuta agentes del registro de ACP. LeapMux es compatible con {{< agent-provider-count >}} agentes.
- Quiere cambiar de agente en medio de una conversación, por ejemplo, de Claude a Codex. En LeapMux, cada pestaña conserva su agente, y usted traspasa el trabajo a una pestaña nueva.
- Quiere trasladar una conversación a otra máquina junto con sus cambios sin confirmar.
- Quiere que un worktree nuevo ejecute un script de preparación. LeapMux crea el worktree solo a partir de Git.
- Desarrolla aplicaciones móviles y quiere simuladores de dispositivos junto a la conversación.
- Necesita una licencia de código abierto. T3 Code usa la licencia MIT, y LeapMux es software de [código fuente disponible (source-available)](/docs/reference/legal/).

## Cuándo elegir LeapMux {#choose-leapmux-when}

- Sus agentes se ejecutan en una máquina detrás de NAT y quiere alojar su propio servidor de retransmisión, con cifrado de extremo a extremo entre su aplicación y esa máquina. Con T3 Code, se usa T3 Connect, el servicio del proveedor de T3 Code, o una VPN como Tailscale.
- Quiere muchos agentes en una sola pantalla, uno junto a otro y en ventanas flotantes.
- Quiere que varias personas usen un mismo servidor, cada una con su propio inicio de sesión y sus espacios de trabajo privados. T3 Code puede compartir un hilo con un invitado, que no necesita cuenta. Es una función experimental, y el enlace funciona durante 24 horas.
- Quiere que las aprobaciones estén activadas para un agente nuevo. En T3 Code, un hilo nuevo comienza con acceso completo, y un ajuste cambia ese comportamiento. LeapMux nunca desactiva las aprobaciones por sí mismo, pero [unos pocos agentes](/docs/agents/permissions/#what-a-new-agent-can-do), como Pi, nunca piden aprobación.
- No quiere informes de uso. T3 Code envía eventos de uso a menos que los desactive, y LeapMux no envía ninguno.
- Quiere saber qué funciona con cada agente antes de empezar. Cada celda de la [Matriz de funciones de los agentes](/docs/reference/agent-feature-matrix/) está respaldada por una prueba de extremo a extremo superada.

## Migrar desde T3 Code {#move-from-t3-code}

LeapMux abre los worktrees de T3 Code tal como están, porque son worktrees de Git normales. La página [Migrar desde tmux u otra herramienta](/docs/getting-started/migrating/) indica los pasos.
