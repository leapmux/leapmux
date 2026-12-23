---
title: "LeapMux y cmux"
description: "Compare LeapMux con cmux, la aplicación de Mac para terminales, chats y pestañas de navegador: plataformas, máquinas remotas y cuándo conviene elegir cada una."
weight: 4
source_blob: 11ed6bd1b454d5497b9892908938709ee372de9a
---

cmux es una aplicación nativa para Mac que reúne terminales, chats con agentes y pestañas de navegador Chromium. LeapMux cumple una función similar de otra manera: es un servidor con una interfaz web y funciona en macOS, Linux y Windows.

Esta página describe cmux NEXT, la versión que cmux.com ofrece como descarga principal. Está en fase preliminar y cambia a diario. La versión anterior es cmux classic, que difiere en varios aspectos. La información sobre cmux procede de su sitio web, su documentación y su repositorio, consultados el {{< compare-checked >}}.

## La diferencia principal {#the-main-difference}

cmux reúne todo en una sola aplicación en su Mac. Cualquier agente se ejecuta en su propia terminal. Un agente que usa el Agent Client Protocol (ACP) también puede ejecutarse como un chat que muestra sus llamadas a herramientas y sus diffs. cmux dibuja un anillo alrededor de cada panel que requiere atención. Un asistente llamado Chief puede iniciar agentes y supervisarlos.

LeapMux separa la interfaz de las máquinas. La misma interfaz funciona en la aplicación de escritorio y en cualquier navegador. Los agentes se ejecutan en su equipo, en hosts SSH o en máquinas detrás de NAT que establecen una conexión saliente con un servidor de retransmisión alojado por usted. LeapMux muestra la misma interfaz de chat para todos los agentes compatibles.

Ambas herramientas crean worktrees de Git, configuran una máquina remota por SSH y muestran pestañas de navegador que los agentes pueden controlar. En ambas, los agentes pueden seguir en ejecución después de cerrar la ventana.

## Correspondencia de conceptos {#how-the-concepts-map}

{{< compare-table tool="cmux" >}}

## Cuándo elegir cmux {#choose-cmux-when}

- Usted trabaja en un Mac y quiere una aplicación nativa. cmux está escrito en Swift sobre un núcleo en Rust y lee la configuración que usted tiene en Ghostty.
- Quiere pestañas de navegador en su Mac con extensiones de Chrome y con las cookies de su propio Chrome. El navegador de LeapMux se ejecuta en la máquina del agente y no importa cookies.
- Quiere ver de inmediato qué panel requiere su atención. cmux dibuja un anillo a su alrededor. LeapMux muestra un punto en la pestaña, y la barra lateral izquierda enumera las pestañas que esperan su respuesta.
- Quiere que el proveedor aloje las máquinas en las que se ejecutan sus agentes. cmux vende máquinas en la nube, y LeapMux no aloja nada.
- Quiere una aplicación para iPhone. La de cmux está en fase beta. LeapMux no tiene aplicación para teléfonos, pero funciona en el navegador del teléfono.
- Necesita una licencia de código abierto. La aplicación cmux usa GPL 3.0 o posterior. LeapMux es software de [código fuente disponible (source-available)](/docs/reference/legal/).

## Cuándo elegir LeapMux {#choose-leapmux-when}

- Usted trabaja en Linux o Windows, o quiere la interfaz completa en un navegador. La aplicación cmux requiere un Mac. El programa de terminal `cmux-tui` funciona en macOS y Linux y tiene una interfaz web. El sitio web de cmux también menciona Windows, pero no encontramos ninguna versión para ese sistema.
- Sus agentes se ejecutan en una máquina detrás de NAT y quiere acceder a ella desde cualquier navegador mediante un servidor de retransmisión alojado por usted. La aplicación cmux accede a sus máquinas por SSH o Tailscale. El programa independiente `cmux-tui` también puede usar Iroh, o un servidor de retransmisión cifrado que usted compila y aloja.
- Quiere alojar todos los componentes del servidor sin una licencia comercial. La mayor parte del software de servidor de cmux usa BUSL 1.1, que exige una licencia comercial para el uso en producción, incluso cuando lo aloja usted. LeapMux permite el uso interno en una empresa.
- Quiere que varias personas usen un mismo servidor, cada una con su propio inicio de sesión y sus espacios de trabajo privados.
- Quiere que las aprobaciones estén activadas para un agente nuevo. En cmux, un chat nuevo comienza con acceso completo, y un ajuste cambia ese comportamiento. LeapMux nunca desactiva las aprobaciones por sí mismo, pero [unos pocos agentes](/docs/agents/permissions/#what-a-new-agent-can-do), como Pi, nunca piden aprobación.
- Quiere saber qué funciona con cada uno de los {{< agent-provider-count >}} agentes compatibles antes de empezar. Cada celda de la [Matriz de funciones de los agentes](/docs/reference/agent-feature-matrix/) está respaldada por una prueba de extremo a extremo superada.

## Usar ambos {#use-both}

Mantenga cmux como su terminal y use el comando `leapmux` en un panel de cmux para iniciar y controlar agentes en sus máquinas de LeapMux. El comando funciona en cualquier terminal. La página [Usar la línea de comandos](/docs/cli/cli-guide/) explica cómo instalarlo e iniciar sesión.

## Migrar desde cmux {#move-from-cmux}

LeapMux abre los worktrees de cmux tal como están, porque son worktrees de Git normales. La página [Migrar desde tmux u otra herramienta](/docs/getting-started/migrating/) indica los pasos.
