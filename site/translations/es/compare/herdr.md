---
title: "LeapMux y Herdr"
description: "Compare LeapMux con Herdr, la aplicación y multiplexor de código abierto para agentes: chat o terminal, retransmisión o SSH, y cuándo conviene elegir cada uno."
weight: 3
source_blob: 136d56d0c3b2e8554c47a2eb33e291105f50d33e
---

Herdr es un conjunto de programas de código abierto para agentes de programación que se ejecutan en terminales. La aplicación Herdr es una aplicación de escritorio nativa. Herdr TUI es un programa independiente y más antiguo que se ejecuta dentro de una terminal. LeapMux cumple una función similar de otra manera: usa el protocolo de cada agente y accede a las máquinas detrás de NAT mediante un servidor de retransmisión alojado por usted.

La información sobre Herdr de esta página procede de su sitio web, su documentación y sus repositorios, consultados el {{< compare-checked >}}.

## La diferencia principal {#the-main-difference}

Herdr ejecuta cada agente en una terminal real y conserva la interfaz del agente tal como es. Accede a otras máquinas por SSH, sin cuenta y sin servidor de retransmisión. Un agente puede reescribir la disposición, los paneles y los menús de la aplicación Herdr.

LeapMux muestra la misma interfaz de chat para todos los agentes, con el diff de cada edición y las solicitudes de aprobación de los agentes que las tienen. También se conecta a otras máquinas por SSH sin necesidad de una cuenta. Cuando una máquina está detrás de NAT, es ella la que establece una conexión saliente con un servidor de retransmisión alojado por usted. El tráfico que pasa por ese servidor está cifrado de extremo a extremo, y la página [Modelo de confianza](/docs/security/trust-model/) indica qué puede ver aún el servidor de retransmisión.

Ambas herramientas configuran un host SSH por usted, y en ambas los agentes siguen en ejecución en ese host cuando su equipo se suspende.

## Correspondencia de conceptos {#how-the-concepts-map}

{{< compare-table tool="herdr" >}}

## Cuándo elegir Herdr {#choose-herdr-when}

- Quiere cada agente en su propia interfaz de terminal, sin modificaciones.
- Quiere una aplicación para iPhone, iPad o Android, con una lista de los agentes que requieren su atención y con dictado. LeapMux no tiene aplicación para teléfonos, pero funciona en el navegador del teléfono.
- Quiere que el teléfono se conecte directamente a cada máquina por SSH, sin ningún servidor intermedio. Un teléfono accede a LeapMux mediante la dirección web de su servidor de LeapMux.
- Quiere modificar el propio cliente, mediante disposiciones y mods escritos por un agente o mediante plugins de Herdr TUI.
- Necesita una licencia de código abierto. Herdr usa la licencia Apache 2.0, y LeapMux es software de [código fuente disponible (source-available)](/docs/reference/legal/).

## Cuándo elegir LeapMux {#choose-leapmux-when}

- Quiere una sola interfaz de chat para {{< agent-provider-count >}} agentes, con diffs que puede citar en sus mensajes al agente.
- Sus agentes se ejecutan en una máquina detrás de NAT y no quiere abrir un puerto SSH en ella.
- Quiere la interfaz completa en un navegador, sin instalar nada en el equipo que tiene delante.
- Quiere que varias personas usen un mismo servidor, cada una con su propio inicio de sesión y sus espacios de trabajo privados.
- Quiere pestañas de navegador que usted y un agente controlen de forma conjunta, e informes que se conserven como [artefactos](/docs/workspace/artifacts/).
- Quiere un script que exija un esquema JSON para la respuesta de un agente. Ambas herramientas tienen comandos que esperan a un agente e imprimen JSON.
- No quiere informes de uso. La aplicación Herdr envía un informe anónimo al día a menos que lo desactive, y LeapMux no envía ninguno.

## Migrar desde Herdr {#move-from-herdr}

LeapMux abre los worktrees de Herdr tal como están, porque son worktrees de Git normales. La página [Migrar desde tmux u otra herramienta](/docs/getting-started/migrating/) indica los pasos.
