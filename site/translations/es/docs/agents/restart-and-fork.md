---
title: "Reiniciar, reanudar y bifurcar"
description: "Reinicie un agente tras una actualización o un nuevo inicio de sesión, reanude una sesión, bifurque una conversación y repare un agente que no se inicia."
type: docs
weight: 6
source_blob: 5989879c168e70379886a66919cce6e0e292e339
---

Esta página explica cómo cargar una versión nueva de un agente, cómo continuar una conversación anterior y cómo probar un segundo enfoque a partir de la misma conversación.

| Qué quiere hacer | Haga esto | Resultado |
| --- | --- | --- |
| Cargar una versión nueva, un nuevo inicio de sesión o una configuración de MCP modificada | [Reiniciar](#restart-an-agent) | La misma pestaña y la misma conversación |
| Continuar una conversación que ahora no tiene pestaña | [Reanudar](#resume-an-old-session) | Una pestaña nueva con la conversación anterior |
| Probar otro enfoque y conservar el primero | [Bifurcar](#fork-a-conversation) | Una pestaña nueva con una copia de la conversación |
| Olvidar la conversación y empezar de nuevo | Enviar `/clear` | La misma pestaña con un contexto vacío |

LeapMux también reanuda los agentes automáticamente. Cuando vuelve a iniciarse después de una parada, cada pestaña de agente muestra su chat, y el agente continúa su conversación con el siguiente mensaje que usted envíe — excepto el agente de una [ejecución de una automatización](/docs/automations/runs/) terminada, que LeapMux no reanuda automáticamente. La página [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/) explica qué hace que se detenga un agente.

## Reiniciar un agente {#restart-an-agent}

Un reinicio termina el programa del agente y lo inicia de nuevo en la misma pestaña. Esto detiene el turno y el trabajo en segundo plano del agente. La pestaña conserva su posición, sus carpetas, sus ajustes, su chat, su borrador y su cola.

1. Haga clic con el botón derecho en la pestaña, o abra el menú **+** del composer, y seleccione **Restart Agent…**. Se abre un cuadro de diálogo con **This tab** seleccionado.
2. Haga clic en **Restart Tab**. Si el agente está ocupado, el cuadro de diálogo lo indica, y el botón es **Stop Work and Restart**. Haga clic en **Cancel** para dejar que el agente termine primero.

LeapMux pide al agente que reanude su conversación. Algunos agentes no comprueban si es posible hasta que usted envía el siguiente mensaje.

Una pestaña de Hermes muestra en su lugar **Restart Hermes Gateway…**, porque todas las pestañas de Hermes usan un mismo servicio en segundo plano. Consulte [Reiniciar el gateway de Hermes](/docs/agents/hermes-gateway/).

Actualice un agente mientras está inactivo, porque una actualización puede sustituir un programa que una conversación usa. LeapMux desactiva las actualizaciones automáticas de algunos agentes mientras se ejecutan, y la [página del agente](/agents/) lo indica. Los demás agentes pueden actualizarse por sí mismos en cualquier momento.

### Reiniciar varios agentes {#restart-several-agents}

En el cuadro de diálogo, seleccione **This Worker** para todas las pestañas del mismo agente en esta máquina, o **All Workers** para todas sus máquinas. Un Worker es el programa que ejecuta sus agentes en una máquina. Después:

1. Abra **View Affected Tabs** y desactive la casilla de cada pestaña que quiera dejar como está.
2. Haga clic en el botón con el número de pestañas, como **Restart 3 Tabs**, o en **Stop Work and Restart**.
3. Cuando un mensaje ofrezca la opción **View Results**, haga clic en ella para ver el resultado de cada pestaña.

El cuadro de diálogo enumera solo agentes del mismo tipo. Excluye los espacios de trabajo archivados y las máquinas sin conexión. También excluye los subagentes, porque un subagente se ejecuta dentro del programa de su agente principal.

En la línea de comandos, enumere los agentes que quiere reiniciar:

```sh
leapmux agent restart <agent> <agent>
```

El comando rechaza un agente ocupado, a menos que usted añada `--allow-busy`. Reinicia los agentes uno tras otro y se detiene en el primer error. En ese caso, el mensaje de error indica qué agentes se reiniciaron y cuáles no.

## Cambiar de agente en la misma pestaña {#switch-agents-with-failover}

Abra el menú de la pestaña del agente y seleccione **Failover to Another Agent…**. Seleccione el nuevo agente, añada una nota de traspaso si hace falta y haga clic en **Fail Over**. Si un turno falla, también aparece **Failover…** encima del composer.

LeapMux inicia el agente de reemplazo antes de detener el agente del proveedor anterior. El nuevo agente mantiene el tile, el worktree, el rol y los mensajes de la cola que se pueden transferir. Las entradas ligadas a una aprobación o una pregunta en la sesión nativa del proveedor anterior quedan en el intento anterior. LeapMux indica que esas entradas no se entregaron.

Abra **Info** y haga clic en **Previous Attempt** para leer el historial anterior. Haga clic en **Open in Tab** para ver ese historial en modo de solo lectura junto al agente de reemplazo. Si cierra el historial, el agente de reemplazo sigue en ejecución. Una búsqueda de la pestaña por el identificador anterior del agente devuelve el agente de reemplazo mientras LeapMux mantenga esa asociación. Una bifurcación crea una pestaña aparte con su propia sesión.

{{< screenshot src="agent-failover" alt="El cuadro de diálogo Failover to Another Agent con la pestaña actual, las opciones de reemplazo, la nota de traspaso y el botón Fail Over." >}}

Para cambiar de proveedor desde la línea de comandos, ejecute `leapmux agent failover <agent> --provider codex`.

## Reanudar una sesión anterior {#resume-an-old-session}

Una sesión es una conversación guardada en los archivos del agente. Puede continuar una sesión que cerró en LeapMux, y también una que inició en una terminal.

1. [Abra el lanzador](/docs/agents/start-an-agent/) y seleccione la máquina, la carpeta y el agente de la sesión anterior.
2. Haga clic en **Options**, encima del campo de mensaje.
3. En **Resume an existing session**, seleccione la sesión. La lista muestra el título y la antigüedad de las últimas sesiones de esta carpeta.
4. Escriba un mensaje y haga clic en **Send**, o haga clic en **Open Without Sending**.

Si la sesión procede de una terminal, cierre allí el agente antes de reanudarla. Dos programas en una misma sesión pueden dañarla. El chat nuevo puede empezar sin los mensajes anteriores, pero el agente los recuerda.

La lista contiene como máximo las 50 sesiones más recientes, y excluye las sesiones que usa una pestaña abierta. Para otra sesión, seleccione **Enter a session ID…**. Cuando LeapMux no encuentra ninguna sesión, muestra un campo para el ID en lugar de la lista. En el caso de un agente que guarda la sesión en un archivo, como Pi, también puede escribir la ruta del archivo.

Una sesión reanudada no siempre se inicia en el modo de un agente nuevo. Claude Code se inicia en **Default**, que le pregunta con más frecuencia que **Auto Mode**. Compruebe el modo debajo del composer.

## Bifurcar una conversación {#fork-a-conversation}

Una bifurcación abre un segundo agente que conoce la misma conversación. A partir de ese momento, los dos agentes son independientes.

1. Espere hasta que el agente termine su turno.
2. Haga clic con el botón derecho en su pestaña y seleccione **Fork Agent…**. El lanzador se abre con los ajustes del agente.
3. Elija qué quiere copiar:
   - **Conversation history** copia la conversación y los ajustes. La bifurcación se ejecuta en la misma máquina.
   - **Settings only** copia el agente, el modelo, las opciones y la carpeta, e inicia una conversación vacía. Puede elegir esta opción también mientras el agente está ocupado, y para otra máquina.
4. Para dar a la bifurcación sus propios archivos, haga clic en el botón que muestra el modo de Git y seleccione **Create New Worktree**.
5. Escriba el primer mensaje y envíelo.

La bifurcación conserva el contexto y el [rol](/docs/workspace/shared-memory/#give-an-agent-a-role) del agente, y puede usar la caché de prompts del servicio de su modelo. No incluye las carpetas que usted añadió al primer agente. Añádalas de nuevo en el lanzador.

Algunos agentes pueden copiar una conversación solo en la misma carpeta. El lanzador lo indica cuando usted elige otra carpeta o un worktree nuevo. Para empezar allí, seleccione **Settings only**.

Desde la línea de comandos:

```sh
leapmux agent fork <agent> "Try it with a queue" --worktree try-queue
leapmux agent fork <agent> --fresh --title reviewer
```

El primer comando copia la conversación en un worktree nuevo. `--fresh` copia solo los ajustes. Consulte [`leapmux agent fork`](/docs/reference/commands/agents/#leapmux-agent-fork).

## Si algo sale mal {#if-something-goes-wrong}

### El agente no se inicia {#the-agent-does-not-start}

La pestaña muestra el nombre del agente y “failed to start”, con el error.

1. Lea el error. A menudo indica que falta el programa o que el agente necesita un inicio de sesión.
2. Corrija el problema en la máquina que ejecuta el agente.
3. Haga clic en **Restart Agent…** debajo del error.

Si el agente no puede reanudar su conversación, LeapMux conserva el chat y no lo sustituye por una sesión vacía. Envíe `/clear` cuando quiera iniciar una sesión nueva en la misma pestaña. La página [Resolver problemas de agentes y terminales](/docs/troubleshooting/agents-and-terminals/) le ayuda cuando no encuentra la causa.

Si la pestaña muestra **Review Instructions**, el agente necesita una respuesta de usted antes de iniciarse.

### El agente está en ejecución, pero no lee sus mensajes {#the-agent-runs-but-it-does-not-read-your-messages}

Un inicio fallido pausa la cola. Revise los mensajes en espera y haga clic en **Resume**, encima del composer. Una pausa que activó usted también se conserva tras un reinicio. Cuando el resultado de un reinicio indica que la entrada de un subagente sigue en pausa, abra esa pestaña y haga clic en **Resume** en ella. Consulte [Pausar y reanudar la cola](/docs/agents/input-queue/#pause-and-resume-the-queue).

### El reinicio no llegó a todas las pestañas {#the-restart-did-not-reach-every-tab}

| Resultado | Qué hacer |
| --- | --- |
| **Skipped** | La pestaña cambió después de la comprobación. Vuelva a intentar el reinicio. |
| **Refused** | LeapMux no reinició esta pestaña, por ejemplo porque no pudo conectarse a la máquina. El texto situado debajo del resultado indica el motivo. |
| **Failed** | Abra la pestaña y lea el error. |
| **Unconfirmed** | LeapMux no conoce el resultado, por ejemplo porque se cortó la conexión. Compruebe primero esa pestaña, porque el reinicio todavía puede producirse. |
| **Not attempted** | LeapMux se detuvo después de un resultado sin confirmar. Vuelva a intentar el reinicio para estas pestañas. |

En el cuadro de diálogo, **Retry Checks** vuelve a buscar las pestañas que LeapMux no pudo comprobar. También puede reiniciar las demás sin ellas.

## Páginas relacionadas {#related}

- [Iniciar un agente](/docs/agents/start-an-agent/): el lanzador y sus opciones.
- [Poner en cola y programar mensajes, y reorientar al agente](/docs/agents/input-queue/): qué ocurre con los mensajes en espera.
- [Sus máquinas (Workers)](/docs/machines/workers/): reinicie todo en una máquina, y no solo un agente.
