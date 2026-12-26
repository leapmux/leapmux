---
title: "Cómo funciona LeapMux"
description: "Los tres componentes de LeapMux, los términos de la documentación (Hub, Worker, Frontend, espacio de trabajo, tile, pestaña y checkout) y dónde están sus datos."
type: docs
weight: 4
source_blob: b312247284aacc4755245e3857f878c6bb6e7236
---

Esta página explica los componentes de LeapMux y los términos que usa el resto de la documentación. No necesita leerla para empezar: en un solo equipo, LeapMux ejecuta todos los componentes por usted.

## Los tres componentes {#the-three-parts}

Toda instalación de LeapMux tiene los mismos tres componentes:

- **Frontend:** la aplicación que usted ve. Es LeapMux Desktop o una página en su navegador web.
- **Worker:** el programa que ejecuta sus agentes y terminales. Se ejecuta en el equipo donde está su código. Una misma instalación puede tener varios Workers, uno en cada equipo.
- **Hub:** el servidor situado entre ambos. Gestiona el inicio de sesión, recuerda sus espacios de trabajo y disposiciones, y transmite los mensajes entre el Frontend y los Workers.

```mermaid
flowchart LR
  FE["Frontend (aplicación de escritorio o navegador)"]
  Hub["Hub (inicio de sesión, disposiciones, retransmisión)"]
  W1["Worker en su equipo portátil (agentes, terminales, archivos)"]
  W2["Worker en un servidor (agentes, terminales, archivos)"]

  FE <--> Hub
  Hub <--> W1
  Hub <--> W2
```

El lugar donde se ejecuta cada componente depende del tipo de instalación:

- **Modo Solo:** El Hub y un Worker se ejecutan juntos en un mismo equipo. LeapMux Desktop funciona así cuando se selecciona **Solo**, al igual que `leapmux up`. Este modo tiene una única cuenta, para una sola persona.
- **Modo Distributed:** El Hub se ejecuta en un servidor, y cada equipo con código ejecuta su propio Worker. Varias personas pueden usar un mismo Hub.

También puede añadir más equipos a una instalación en modo Solo. Si necesita ayuda para decidir, consulte [Elegir un tipo de instalación](/docs/getting-started/choose-a-setup/).

## Qué muestra la ventana {#what-you-see-in-the-window}

La ventana tiene tres columnas:

- **Barra lateral izquierda:** las secciones **Workspaces**, **Archived**, **Workers** y **Usage**.
- **Centro:** las pestañas de un espacio de trabajo, organizadas en tiles.
- **Barra lateral derecha:** las secciones **Files**, **Artifacts**, **Goals & To-dos** y **Background tasks** de la pestaña que está usando.

Cuatro términos describen cómo se organiza su trabajo:

| Término | Qué es | Cuándo termina |
| --- | --- | --- |
| Espacio de trabajo (workspace) | El contenedor de un trabajo concreto, con sus propias pestañas y su propia disposición. Las pestañas pueden usar cualquier carpeta de cualquier máquina. | Al archivarlo o eliminarlo. |
| Tile | Un área del centro con su propia barra de pestañas. Puede dividir el tile para ver varias pestañas a la vez. | Al cerrarlo. Sus pestañas pueden pasar a otro tile. |
| Pestaña | Un agente, una terminal, una página web, un archivo, una imagen o un artefacto (artifact). El panel de uso y la lista de artefactos también son pestañas. | Al cerrarla. |
| Checkout | Una carpeta con una copia de trabajo de un repositorio: su propia carpeta o un worktree de Git. Cada agente trabaja en un solo checkout. | Al eliminar la carpeta. Si cierra una pestaña, la carpeta se conserva, a menos que elija eliminar el worktree. |

Otros dos términos describen partes de la ventana. El **lanzador** (launcher) es el formulario para abrir una pestaña. El **composer** es el campo de mensaje situado debajo de un chat.

Los agentes, las terminales y los archivos pertenecen a un único Worker, que se selecciona al abrir la pestaña. Puede usarlos solo mientras ese Worker está en ejecución y conectado.

Un espacio de trabajo pertenece a una sola cuenta. Los demás usuarios del mismo Hub no pueden abrirlo, y ningún ajuste permite compartirlo.

## Dónde se guardan sus datos {#where-your-data-lives}

- **En el Worker:** sus repositorios, las conversaciones con sus agentes, la salida de sus terminales y sus artefactos. Cada Worker contiene también los títulos de todos los espacios de trabajo de usted y la [memoria compartida](/docs/workspace/shared-memory/) de sus agentes.
- **En el Hub:** las cuentas, las disposiciones y las preferencias.
- **En el navegador o en la aplicación de escritorio:** una copia de los mensajes ya vistos y los últimos títulos de sus espacios de trabajo, para que todo se abra con rapidez.

Si usa LeapMux en un solo equipo, todos estos datos permanecen en él. La página [Cifrado y datos](/docs/security/encryption-and-data/) enumera todos los archivos y explica cómo los protege LeapMux.

## Qué protege el cifrado {#what-encryption-protects}

El Frontend y el Worker cifran todo lo que se envían entre sí. El Hub retransmite los mensajes cifrados, por lo que un Hub que solo observa no puede leer sus chats, terminales ni archivos. Tampoco puede leer los títulos de sus espacios de trabajo ni la memoria compartida, aunque transmite ambas cosas de un Worker a los demás. Sin embargo, sí ve nombres y horas, como su nombre de usuario y la hora de cada mensaje. El Hub también comprueba quién es usted, de modo que el cifrado no ofrece protección frente a un Hub controlado por un atacante. La página [Modelo de confianza](/docs/security/trust-model/) indica los límites exactos.

## Qué se conserva tras un reinicio {#what-survives-a-restart}

Después de reiniciar LeapMux, sus espacios de trabajo, pestañas y conversaciones vuelven a aparecer, y puede continuar con un mensaje nuevo. LeapMux no repite el turno que quedó interrumpido por el reinicio. Una terminal muestra su última pantalla, pero el programa que se ejecutaba en ella ya no está activo. Presione Enter en la terminal para iniciar un shell nuevo. La página [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/) describe todos los demás casos, como la suspensión del equipo y el cierre de sesión.

## Siguientes pasos {#next-steps}

- [Elegir un tipo de instalación](/docs/getting-started/choose-a-setup/): decida dónde se ejecutan el Hub y los Workers.
- [Iniciar un agente](/docs/agents/start-an-agent/): conozca cada opción del formulario de un agente nuevo.
- [Worktrees y ramas](/docs/workspace/worktrees-and-branches/): asigne a cada agente su propio checkout y envíe su trabajo al repositorio remoto.
- [Glosario](/docs/reference/glossary/): busque cualquier otro término.
