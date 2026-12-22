---
title: "Matriz de funciones de los agentes"
description: "Compare en una tabla los agentes de programación de LeapMux: qué funciones admite cada uno, cuáles no y con qué comando lo encuentra LeapMux."
type: docs
weight: 3
llms_full: false
source_blob: 105dbbc500b5620ce576660348150ee8dfc22b0e
---

Esta página muestra qué funciones de LeapMux admite cada agente de programación. LeapMux ejecuta {{< agent-provider-count >}} agentes de programación, y todos tienen un chat y muestran sus llamadas a herramientas mientras trabajan.

{{< agent-logos >}}

Para ver un solo agente, abra su página, como [Claude Code](/agents/claude-code/) o [Codex](/agents/codex/). Cada página incluye los pasos de configuración, el modo de permisos de un agente nuevo y los límites de ese agente. La página [Agentes compatibles](/agents/) los enumera todos.

## Cómo leer la matriz {#how-to-read-the-matrix}

- Un símbolo en cada celda indica si la función está disponible. La leyenda situada encima de la primera tabla explica los símbolos.
- Haga clic en el nombre de una función para leer su definición debajo de las tablas.
- Haga clic en un `†` para leer una nota sobre ese agente o sobre esa función del agente.

Los responsables de LeapMux indican la compatibilidad en cada celda, y una prueba automatizada de extremo a extremo la respalda. Una nota indica la versión del agente cuando un límite corresponde a esa versión.

## Matriz de funciones {#feature-matrix}

{{< matrix >}}

## Comandos que busca LeapMux {#commands-that-leapmux-looks-for}

LeapMux muestra un agente en el launcher cuando la máquina que ejecuta sus agentes tiene uno de estos comandos. Cada agente enlaza a su página.

{{< agent-commands >}}

LeapMux busca el comando a través de su shell de inicio de sesión, por lo que también cuenta un comando del perfil de su shell. Si un agente no aparece, consulte [Resolver problemas de agentes y terminales](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher).
