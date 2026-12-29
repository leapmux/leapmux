---
title: "Qué es LeapMux"
description: "Con LeapMux, usted ejecuta muchos agentes de programación en paralelo en sus propios equipos. Descubra qué ofrece, qué no es y qué necesita antes de empezar."
type: docs
weight: 1
source_blob: b73b3fd866497ae93b4ca695c54ba916e0e5a9e3
---

Con LeapMux, usted ejecuta varios agentes de programación en paralelo en sus propios equipos. Todos se controlan desde una sola ventana: la aplicación de escritorio o un navegador web.

{{< screenshot src="hero-workspace" alt="La ventana de LeapMux: una lista de espacios de trabajo a la izquierda, el chat de un agente y un diff en el centro, una terminal debajo del diff y los archivos modificados a la derecha" caption="Un espacio de trabajo con varios agentes, un diff, terminales y los archivos modificados." >}}

## El problema que resuelve {#the-problem-that-it-solves}

Un solo agente de programación en una terminal funciona bien. Con tres o cuatro, los agentes sobrescriben los archivos de los demás, y resulta fácil olvidar qué terminal corresponde a cada rama. También pasa inadvertido el agente que espera su respuesta. Después de un reinicio, hay que volver a prepararlo todo.

## Qué ofrece {#what-you-get}

- **Una sola interfaz para {{< agent-provider-count >}} agentes:** Claude Code, Codex, OpenCode y [los demás agentes compatibles](/agents/) comparten la misma interfaz de chat, con los diffs, las preguntas y las aprobaciones en los mismos lugares.
- **Una carpeta y una rama para cada agente:** LeapMux puede iniciar cada agente en un worktree de Git, que es una segunda carpeta del mismo repositorio.
- **Sus herramientas junto al chat:** Las terminales, los diffs, las pestañas de navegador y los informes guardados se abren en tiles que usted organiza.
- **Recuperación del trabajo:** Después de un reinicio, sus pestañas, su disposición y sus conversaciones siguen ahí.
- **Todas sus máquinas en una sola ventana:** Un agente también puede ejecutarse en un servidor o en otro equipo, y usted puede responderle desde su teléfono. El tráfico entre usted y sus agentes está cifrado de extremo a extremo.
- **Automatizaciones y línea de comandos:** Programe agentes o inícielos cuando falle una comprobación con [Automatizaciones](/docs/automations/), o controle agentes desde scripts y CI con el comando `leapmux`.

## Qué no es LeapMux {#what-leapmux-is-not}

- **No es un modelo de IA ni una suscripción:** LeapMux ejecuta los agentes que usted ha instalado y en los que ha iniciado sesión, con sus propias suscripciones y claves de API.
- **No es un servicio en la nube:** LeapMux guarda el código y los chats en los equipos de usted, y no envía telemetría. Sus agentes siguen comunicándose con sus proveedores de modelos, igual que en una terminal.
- **No es un editor compartido:** Varias personas pueden usar un mismo servidor de LeapMux, pero cada una ve solo sus propios espacios de trabajo.
- **No es un sandbox (entorno aislado):** Un agente tiene el mismo acceso a su equipo que en su terminal. Un worktree separa los archivos de dos agentes, pero no restringe a los agentes.

## Qué debe tener en cuenta {#what-to-expect}

- El equipo que ejecuta un agente no debe entrar en suspensión mientras el agente trabaja.
- Necesita Git para asignar a cada agente su propio worktree. Sin Git, un agente puede trabajar igualmente en cualquier carpeta.
- LeapMux es software en versión preliminar. Los comandos y los ajustes pueden cambiar de una versión a la siguiente.

## Dejar que lo instale su agente de programación {#let-your-coding-agent-set-it-up}

Si ya tiene un agente de programación que funciona en su terminal, este puede instalar y configurar LeapMux por usted. Envíele este prompt:

{{< copy-prompt label="Pedir a su agente de programación que instale LeapMux" >}}
Lea https://leapmux.dev/agent-guide.md y ayúdeme a elegir el tipo de instalación de LeapMux adecuado para mi máquina, a instalarlo y a iniciar mi primera sesión de agentes de programación en paralelo.
{{< /copy-prompt >}}

## Siguientes pasos {#next-steps}

- [Inicio rápido](/docs/getting-started/quick-start/): instale LeapMux y ejecute dos agentes en unos cinco minutos.
- [Migrar desde tmux u otra herramienta](/docs/getting-started/migrating/): descubra cómo hacer en LeapMux lo que hace hoy.
