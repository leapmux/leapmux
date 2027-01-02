---
title: "Poner en cola y programar mensajes, y reorientar al agente"
description: "Envíe mensajes mientras un agente trabaja: envíelos al turno en curso o póngalos en la cola, prográmelos, pause la cola y corrija un mensaje que falló."
type: docs
weight: 4
source_blob: bed94fbad8663cf38277a3f72bdc54e476c7af6a
---

Puede enviar mensajes a un agente mientras trabaja. Esta página explica cuándo los lee el agente y cómo cambiarlo.

| Cuándo quiere que el agente lea el mensaje | Haga esto |
| --- | --- |
| Ahora, durante el turno en curso | Presione `⌘Enter` / `Ctrl+Enter`, o haga clic en **Send** |
| Cuando termine el turno | Presione `⌥⌘Enter` / `Ctrl+Alt+Enter` |
| A una hora determinada | Haga clic en el botón de calendario situado junto a **Send** |
| No antes de que usted lo permita | Haga clic en **Pause Queue** |

Estas son las teclas predeterminadas. La página [Atajos de teclado](/docs/preferences/keyboard-shortcuts/) muestra las teclas que se usan cuando usted cambia los ajustes del composer.

## Enviar un mensaje mientras el agente trabaja {#send-a-message-while-the-agent-works}

{{< video-clip src="input-queue-steering" alt="Un mensaje de seguimiento entra en la cola mientras el agente trabaja, sube de posición, se edita y después pasa al turno en curso con Steer" caption="Ponga un mensaje en cola, súbalo de posición, edítelo y páselo al turno en curso." >}}

*Reorientar* al agente (steer) significa enviar un mensaje al turno en curso. El agente lo lee en su siguiente paso y no pierde su trabajo. Reoriente al agente para corregirlo o para añadir un detalle.

La *cola de entrada* es la lista de los mensajes en espera. El primer mensaje inicia un turno nuevo cuando el turno anterior ha terminado y el agente no tiene ninguna tarea en segundo plano en ejecución. Use la cola para la siguiente tarea.

1. Escriba su mensaje mientras el agente trabaja.
2. Para reorientar al agente, presione `⌘Enter` / `Ctrl+Enter`. El mensaje aparece en el chat.
3. Si prefiere poner el mensaje en cola, presione `⌥⌘Enter` / `Ctrl+Alt+Enter`. El mensaje aparece en la lista situada encima del composer, con la nota **Queued**.

**Send and Steer**, en el menú **+** del composer, intercambia las dos combinaciones de teclas. Cuando lo desactiva, `⌘Enter` / `Ctrl+Enter` pone el mensaje en cola, y la combinación con `⌥` / `Alt` reorienta al agente.

LeapMux guarda la cola en la máquina del agente. Los mensajes se conservan cuando recarga la página, abre LeapMux en otro dispositivo o reinicia LeapMux.

En la línea de comandos, `leapmux agent send` envía el mensaje al turno en curso, como hace `⌘Enter` / `Ctrl+Enter` de forma predeterminada en la aplicación. Si el agente no puede aceptar el mensaje en ese momento, el mensaje espera en la cola. En ese caso, la salida indica el motivo y el comando con el que el mensaje llega antes al agente.

Estas opciones cambian la entrega:

- `--queue` pone el mensaje en cola, de modo que el agente lo lee después del turno en curso.
- `--at +10m` programa el mensaje.
- `--steer` falla si el turno en curso no puede aceptar el mensaje. En ese caso, el mensaje espera en la cola.
- `--preempt` interrumpe el turno en curso y envía el mensaje a continuación. Funciona con todos los agentes, y el trabajo que quede sin terminar en ese turno se pierde.

Con `--wait`, el comando espera la respuesta a su mensaje. Ese mensaje se pone en cola, a menos que añada `--steer` o `--preempt`.

## Cambiar los mensajes en espera {#change-the-messages-that-wait}

{{< screenshot src="input-queue" alt="Tres mensajes en cola encima del composer. Dos tienen los botones Move Up, Move Down, Edit, Delete y Steer. El tercero está programado y muestra su fecha y su hora. El composer muestra Pause Queue, Interrupt, el botón de calendario y Send" caption="La cola de entrada, encima del composer. El último mensaje está programado." >}}

Cada mensaje de la cola tiene estos controles:

| Control | Qué hace |
| --- | --- |
| **Steer** | Envía el mensaje al turno en curso. |
| **Move Up**, **Move Down** | Cambia el orden. También puede arrastrar el mensaje. |
| **Edit** | Devuelve el mensaje al composer, donde puede cambiar su texto o su hora. |
| **Take Over** | Sustituye a **Edit** mientras un mensaje de la cola ya está en un composer, por ejemplo en otro dispositivo. |
| **Delete** | Elimina el mensaje. Haga clic en este control y vuelva a hacer clic para confirmar. |

Con el composer vacío, `⌘Enter` / `Ctrl+Enter` envía al turno en curso el primer mensaje que el agente puede aceptar. Cuando la cola está en pausa, esa combinación primero la reanuda. Cuando el mensaje muestra **Preempt** y no **Steer**, la combinación hace lo mismo que **Preempt**. Consulte [El mensaje muestra Preempt y no Steer](#the-message-shows-preempt-and-not-steer).

Si un agente descarta un mensaje enviado al turno en curso antes de leerlo, por ejemplo después de una interrupción, LeapMux devuelve el mensaje a la cola y lo indica en el chat.

## Programar un mensaje {#schedule-a-message}

1. Escriba el mensaje y haga clic en el botón de calendario situado junto a **Send** (**Schedule Send**).
2. Seleccione una fecha y una hora, y haga clic en **Schedule**.
3. Haga clic en **Send**.

{{< screenshot src="schedule-send-popover" alt="Una ventana emergente con el campo Send not earlier than, una fecha y una hora, y los botones Clear Schedule, Cancel y Schedule" caption="La hora corresponde a la zona horaria de su navegador." >}}

El mensaje espera en la cola hasta esa hora. Después se une a los demás mensajes en espera, por lo que un turno que siga en curso termina primero. La máquina del agente debe estar encendida. Si está apagada a esa hora, el mensaje se enviará cuando LeapMux vuelva a ejecutarse en ella.

## Pausar y reanudar la cola {#pause-and-resume-the-queue}

Haga clic en **Pause Queue** cuando quiera preparar mensajes sin enviarlos. El turno en curso continúa, el botón **Send** muestra **Queue** y todos los mensajes nuevos esperan. **Resume Queue** vuelve a poner en marcha la cola.

LeapMux pausa la cola automáticamente en estos casos, y un aviso situado encima del composer indica el motivo:

- Usted u otro agente interrumpió al agente.
- El agente se detuvo.
- LeapMux se reinició mientras el agente trabajaba, por ejemplo, para instalar una actualización.
- Un mensaje no llegó al agente, o es posible que no llegara.
- El agente necesita un nuevo inicio de sesión. Consulte [Recuperar el inicio de sesión](#recover-a-login).
- Terminó una [ejecución de una automatización](/docs/automations/runs/). Un mensaje de otro agente espera allí hasta que usted reanude la cola manualmente.

Lea el motivo, revise los mensajes en espera y haga clic en **Resume** en el aviso.

## Reintentos automáticos {#automatic-retries}

LeapMux puede pedir a un agente que continúe después de un error. Verá esta petición como un mensaje programado en la cola:

- **Auto-retry (usage limit):** El agente alcanzó el límite de uso del plan de usted e indicó cuándo se restablece ese límite. El mensaje se envía poco después de esa hora.
- **Auto-retry (server error):** Un error temporal del servicio del modelo puso fin al turno. El mensaje se envía al cabo de unos 10 segundos. Si se producen más errores, LeapMux espera más tiempo, hasta unos 3 minutos.

Puede editar o eliminar un mensaje de este tipo como si fuera suyo. Un turno que se completa correctamente lo elimina. LeapMux no limita el número de reintentos. Elimine el mensaje cuando no quiera que el agente continúe.

## Mensajes de otros agentes {#messages-from-other-agents}

Otro agente puede enviar un mensaje con `leapmux agent send`. El chat y la cola muestran el icono y el título de la pestaña que lo envió. Puede mover un mensaje de este tipo, enviarlo al turno en curso y eliminarlo, pero no puede editarlo. Un mensaje que empieza por `/` se ejecuta como un comando, igual que uno escrito por usted.

## Si algo sale mal {#if-something-goes-wrong}

### Un mensaje no llegó al agente {#a-message-did-not-reach-the-agent}

El mensaje muestra **Failed** o **Delivery uncertain**, y los mensajes posteriores quedan en espera. Lea el error en el mensaje. Después, haga clic en **Retry** (la flecha circular) o elimine el mensaje.

**Delivery uncertain** significa que es posible que el agente haya recibido el mensaje. Revise primero el chat, porque un reintento puede enviar el mensaje por segunda vez. LeapMux le pide que confirme un reintento de este tipo.

### Un mensaje con un archivo queda en espera, aunque usted lo envió al turno en curso {#a-message-with-a-file-waits-although-you-steered-it}

Estos agentes aceptan solo algunos tipos de archivos durante un turno. Un mensaje con otro tipo de archivo espera hasta el turno siguiente.

- Claude Code, Grok Build, ZCode y Hermes aceptan archivos de texto e imágenes.
- Command Code acepta solo archivos de texto.

En el caso de ZCode y Hermes, LeapMux guarda una imagen enviada al turno en curso en `.leapmux/uploads/`, en la raíz del worktree de Git o, fuera de Git, en el directorio de trabajo. Después, el agente lee el archivo.

### El mensaje muestra Preempt y no Steer {#the-message-shows-preempt-and-not-steer}

En este momento, el agente no puede aceptar un mensaje durante su turno, por ejemplo mientras GitHub Copilot compacta su contexto. Su mensaje espera en la cola. **Preempt** (adelantar) lo convierte en el siguiente mensaje que lee el agente:

- **Durante un turno:** LeapMux interrumpe el turno. El trabajo que quede sin terminar en ese turno se pierde.
- **Mientras el agente compacta su contexto:** LeapMux no interrumpe la compactación. El mensaje muestra **Next, waiting for the compaction to end**. Cuando la compactación termina y el turno continúa, LeapMux interrumpe el turno.

Para cancelar el adelanto de un mensaje que todavía está en espera, edítelo o elimínelo, o pause la cola. Cuando adelanta otro mensaje, este ocupa el lugar del primero. Si el agente todavía no ha leído un mensaje enviado al turno en curso, puede leer antes ese mensaje.

Dos combinaciones de teclas hacen lo mismo que **Preempt**:

- **Con el composer vacío:** `⌘Enter` / `Ctrl+Enter`. Actúa sobre el primer mensaje que muestra **Preempt**.
- **Con texto en el composer:** `⌥⌘Enter` / `Ctrl+Alt+Enter`, pero solo mientras **Send and Steer** está desactivado. Envía su texto y lo adelanta.

### Recuperar el inicio de sesión {#recover-a-login}

Cuando Codex necesita un nuevo inicio de sesión, su cola se detiene, y un aviso situado encima del composer ofrece **Recover Login**.

1. Vuelva a iniciar sesión en Codex en la máquina que ejecuta el agente.
2. Haga clic en **Recover Login** en el aviso. Se abre un cuadro de diálogo con **This tab** seleccionado. Para incluir todas las pestañas de Codex de esta máquina que necesitan el nuevo inicio de sesión, seleccione **This Worker**. Para incluir todas sus máquinas, seleccione **All Workers**.
3. Haga clic en **Recover Login** en el cuadro de diálogo. Esta acción detiene el trabajo que sigue en ejecución en esas pestañas y reinicia el agente con el nuevo inicio de sesión.

Después, la cola continúa, excepto si la había pausado usted. Un mensaje que falló antes espera hasta que haga clic en **Retry**.

### La cola no acepta más mensajes {#the-queue-takes-no-more-messages}

Una cola contiene como máximo 100 mensajes y 100 MiB de archivos. Elimine un mensaje, o espere hasta que el agente lea uno.

## Páginas relacionadas {#related}

- [Chatear con un agente](/docs/agents/chat/): adjunte archivos y detenga un turno.
- [Reiniciar, reanudar y bifurcar](/docs/agents/restart-and-fork/): qué ocurre con la cola durante un reinicio.
- [Esperar a un agente en un script](/docs/cli/waits-and-events/): envíe un mensaje y lea la respuesta desde la línea de comandos.
- [`leapmux agent queue`](/docs/reference/commands/agents/#leapmux-agent-queue): lea y cambie la cola desde la línea de comandos.
