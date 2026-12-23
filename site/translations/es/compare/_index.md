---
title: "Comparación"
description: "Compare LeapMux con tmux, Orca, Herdr, cmux, T3 Code y Paseo: qué es cada herramienta, cuántos agentes ejecuta y cuándo conviene elegir cada una."
breadcrumbs: false
cascade:
  type: docs
source_blob: 324ea5122a03ff9993096acada021f8e87c87197
---

LeapMux es una de las herramientas que ejecutan agentes de programación en paralelo. Esta sección compara LeapMux con otras seis. Cada página indica cuándo la otra herramienta es la mejor opción.

{{< cards >}}
  {{< card link="/compare/tmux/" title="LeapMux y tmux" icon="terminal" subtitle="Un multiplexor de terminales en el que muchos usuarios ejecutan sus agentes." >}}
  {{< card link="/compare/orca/" title="LeapMux y Orca" icon="view-grid" subtitle="Una aplicación de escritorio de código abierto para agentes en paralelo en worktrees de Git." >}}
  {{< card link="/compare/herdr/" title="LeapMux y Herdr" icon="collection" subtitle="Una aplicación y un multiplexor de terminales, de código abierto, para agentes que se ejecutan en terminales." >}}
  {{< card link="/compare/cmux/" title="LeapMux y cmux" icon="desktop-computer" subtitle="Una aplicación nativa para Mac con terminales, chats con agentes y pestañas de navegador." >}}
  {{< card link="/compare/t3-code/" title="LeapMux y T3 Code" icon="chat-alt-2" subtitle="Una interfaz de código abierto para agentes en el escritorio, la web y el teléfono." >}}
  {{< card link="/compare/paseo/" title="LeapMux y Paseo" icon="device-mobile" subtitle="Un entorno de código abierto para agentes en el escritorio, la web y el teléfono." >}}
{{< /cards >}}

## En pocas palabras {#the-short-answer}

Elija **LeapMux** si sus agentes se ejecutan en máquinas propias, algunas de esas máquinas están detrás de NAT y quiere alojar su propio servidor de retransmisión. También es la opción adecuada para varias personas en un mismo servidor, cada una con su propio inicio de sesión y sus espacios de trabajo privados.

Otra herramienta es la mejor opción en estos casos:

- **Necesita una licencia de código abierto.** Las aplicaciones de las seis herramientas tienen una. LeapMux es software de código fuente disponible (source-available).
- **Quiere una aplicación nativa para teléfonos.** Orca, Herdr, cmux, T3 Code y Paseo tienen una, y las de Orca y cmux están en fase beta. LeapMux funciona en el navegador del teléfono.
- **Quiere pull requests y un editor junto a sus agentes.** Orca, T3 Code y Paseo ofrecen ambas cosas. LeapMux no ofrece ninguna de las dos: el pull request lo abre un agente o `gh`.
- **Quiere un script de preparación para cada worktree nuevo.** Orca, T3 Code y Paseo ejecutan uno. Orca y Paseo también copian los archivos que Git ignora, como `.env`. LeapMux crea el worktree solo a partir de Git.
- **Quiere un producto terminado con una gran comunidad.** LeapMux es software en versión preliminar y cambia con frecuencia.

## Número de agentes {#the-number-of-agents}

LeapMux tiene una vista de chat para {{< agent-provider-count >}} agentes, y cada celda de la [Matriz de funciones de los agentes](/docs/reference/agent-feature-matrix/) está respaldada por una prueba automatizada de extremo a extremo. Cualquier otro agente de línea de comandos se ejecuta en una pestaña de terminal. Algunas de las herramientas son compatibles con más agentes:

- Orca configura 42 agentes y tiene un chat estructurado para 20 de ellos.
- Paseo tiene 11 agentes integrados y un catálogo de al menos 37 agentes que usan el Agent Client Protocol (ACP).
- T3 Code tiene 9 agentes integrados y ejecuta cualquier agente del registro de ACP.
- Herdr, cmux y `tmux` ejecutan cualquier agente en una terminal. La aplicación de terminal de Herdr muestra el estado de 27 agentes, y cmux muestra como chat los agentes que usan ACP.

## Qué es cada herramienta {#what-each-tool-is}

{{< compare-table >}}

La información sobre las demás herramientas procede de sus propios sitios web, su documentación y sus repositorios, consultados el {{< compare-checked >}}. Estos productos cambian, así que consulte sus sitios web antes de decidir.

## Siguientes pasos {#next-steps}

- [Inicio rápido](/docs/getting-started/quick-start/): ejecute dos agentes en paralelo en unos cinco minutos.
- [Migrar desde tmux u otra herramienta](/docs/getting-started/migrating/): traslade su trabajo a LeapMux.
- [Modelo de confianza](/docs/security/trust-model/): consulte qué puede ver el servidor de retransmisión y qué no.
