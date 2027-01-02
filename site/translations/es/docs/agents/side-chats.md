---
title: "Preguntar en un chat paralelo"
description: "Pregunte a un agente de programación al margen de su conversación, vea cómo encontró la respuesta, elija el modelo y vuelva a encontrar la pregunta."
type: docs
weight: 3
source_blob: 0cbd64a3e666defed2f9c306cb95d4288f0ae576
---

Un chat paralelo responde a una pregunta sin modificar la conversación. El agente continúa el turno, y tanto la pregunta como la respuesta quedan fuera del historial y de la cola de entrada del agente.

## Hacer una pregunta {#ask-a-question}

1. Seleccione algo que no entienda: texto de un chat, líneas de un archivo o de un diff, una parte de un artefacto o la salida de una terminal.
2. Haga clic en **Ask in Side Chat…** en la pequeña barra de herramientas que aparece. Se abre una tarjeta encima o debajo del texto seleccionado, donde haya espacio suficiente. En un archivo o en un diff, la tarjeta se abre debajo de las líneas seleccionadas.
3. Escriba su pregunta y haga clic en **Ask**. Debajo de la respuesta, puede hacer una pregunta de seguimiento.

{{< screenshot src="side-chat-selection" alt="Texto seleccionado en la respuesta de un agente. La etiqueta del último botón de la pequeña barra de herramientas que aparece encima dice Ask in Side Chat e indica el nombre del agente." >}}

Para preguntar sobre el trabajo de un agente sin seleccionar nada, escriba `/btw <question>` en el composer de ese agente y envíe la pregunta, o haga clic en **/btw** debajo del composer. En ese caso, la tarjeta se abre encima del composer. El menú de un mensaje, el menú del objetivo de una sesión y el cuadro de un [elemento seleccionado de una página](/docs/workspace/browser/#ask-about-an-element) también tienen la opción **Ask in Side Chat…**.

En una [pestaña de Computer](/docs/workspace/computer/#ask-about-an-element), use **Point & Ask** para hacer clic en un elemento o seleccionar una región. Haga clic en **Ask in Side Chat…** para abrir la tarjeta junto a la selección. La tarjeta incluye su nota y la descripción del elemento o el texto reconocido en la región. Un chat paralelo no recibe ninguna imagen. El chat paralelo no puede tomar el control, capturar la pantalla ni grabar el escritorio, incluso cuando el agente tiene el control.

{{< screenshot src="side-chat" alt="Un chat paralelo encima del composer de un agente. Muestra la pregunta, la respuesta y los botones para copiar la respuesta y para pegarla en el chat, mientras el agente trabaja." >}}

## Leer la respuesta {#read-the-answer}

Debajo de cada respuesta encontrará estos botones:

- **Copy** copia la respuesta en su portapapeles.
- **Paste into Chat** añade la respuesta al borrador de su mensaje en el composer.
- **Add as Comment** inicia un [borrador de comentario](/docs/guides/review-a-change/) sobre el texto que seleccionó. Puede modificar el comentario antes de guardarlo. Un chat paralelo sin una selección, como el que se inicia con `/btw`, no tiene este botón.

Mientras el chat paralelo trabaja, la tarjeta muestra lo que hace en ese momento, como el archivo que lee. Un botón encima de la respuesta indica el número de pasos, como **3 steps**. Haga clic en él para ver los razonamientos, las observaciones y cada archivo que leyó el chat paralelo. Si hay una cantidad muy grande de pasos, el Worker deja de guardarlos, y la tarjeta se lo indica. Los pasos se conservan en el chat paralelo tanto tiempo como la respuesta. Los botones debajo de la respuesta usan solo la respuesta.

{{< screenshot src="side-chat-steps" alt="Un chat paralelo flotante encima del mensaje que cita. Sus pasos abiertos muestran un razonamiento, una observación y un archivo que leyó el chat paralelo. La respuesta está debajo de los pasos, y la tarjeta no cubre ni el mensaje ni el composer." >}}

Un clic fuera de la tarjeta no la cierra. Al recargar la página, se cierran todas las tarjetas, y un nuevo `/btw` sustituye la tarjeta que está encima del composer. Puede volver a encontrar estos chats paralelos en la pestaña **Side Chats**. Para abrir allí el chat paralelo de una tarjeta, haga clic en **Open in Side Chats** en el título de la tarjeta. Al hacerlo, una tarjeta flotante se cierra, y la pestaña conserva el texto que usted no envió.

Para mover una tarjeta flotante, arrástrela por el título; para cambiar su tamaño, arrastre un borde o una esquina. Gire la rueda de desplazamiento sobre el título para hacer la tarjeta transparente, hasta un mínimo del 20 % de opacidad.

La respuesta continúa aunque usted cierre la tarjeta, cambie de pestaña o recargue la página. La respuesta se detiene cuando LeapMux se detiene en la máquina del agente o cuando LeapMux elimina la carpeta del agente, como su worktree. Haga clic en **Retry** para volver a hacer la pregunta. Mientras un chat paralelo todavía está respondiendo, LeapMux Desktop [pregunta antes de cerrarse](/docs/machines/keep-agents-running/#the-window-the-app-and-the-computer).

## Volver a encontrar un chat paralelo {#find-a-side-chat-again}

En la barra de pestañas, haga clic en la flecha situada junto a los botones para abrir pestañas nuevas y seleccione **Side Chats**. La pestaña muestra los chats paralelos de este espacio de trabajo en todos los Workers en línea, empezando por el que tiene la pregunta más reciente. Para ver los chats paralelos de todos los espacios de trabajo, seleccione **All**. Seleccione un chat paralelo para leerlo, hacer una pregunta de seguimiento o eliminarlo. **Show in File**, **Show in Chat**, **Show Artifact** o **Show Terminal** lleva al lugar al que se refiere la pregunta.

{{< screenshot src="side-chats-tab" alt="La pestaña Side Chats. La lista de la izquierda muestra cuatro preguntas: una sobre líneas de un archivo, otra sobre un mensaje del chat, otra sobre la salida de una terminal y otra hecha con /btw. La parte derecha muestra la conversación sobre el archivo, el botón Show in File y el campo para una pregunta de seguimiento." >}}

El Worker conserva un chat paralelo durante 30 días después de la última pregunta y luego lo elimina. Una tarjeta abierta en un archivo aparece en cada vista que incluye la versión de las líneas de la tarjeta, como un diff y el archivo en el disco. En una vista sin esa versión, la barra situada debajo del archivo muestra **1 side chat in another version**. Haga clic en **Show** en esa barra para ir a la tarjeta. Cuando las líneas de una tarjeta ya no contienen el texto que usted seleccionó, por ejemplo, después de que el agente edite el archivo, la tarjeta permanece en la misma línea y muestra **Anchor moved** y el texto seleccionado.

## Quién responde {#who-answers}

Para cada pregunta, LeapMux inicia una sesión aparte y de solo lectura, de la que su agente no tiene conocimiento. **About:**, en la tarjeta, muestra el agente sobre el que trata la pregunta. Encima de un composer, es siempre el agente de ese composer. La sesión trabaja en la carpeta de ese agente y recibe los mensajes recientes del agente. Si usted seleccionó texto, también recibe ese texto y las líneas que lo rodean. La sesión usa el ajuste de solo lectura más estricto que existe para ella, y el Worker rechaza todas las solicitudes de aprobación de la sesión.

Los dos menús junto a **About:** permiten elegir el modelo y el nivel de esfuerzo de la sesión. Un chat paralelo nuevo empieza con los ajustes de su agente, y una pregunta de seguimiento empieza con los de la última respuesta. El modelo también puede ser de otro agente de programación, como Codex para una pregunta sobre un agente de Claude Code. En ese caso, la pregunta usa el plan o el crédito de ese agente de programación. La línea debajo de cada respuesta muestra el modelo que respondió y su nivel de esfuerzo. Los ajustes de su agente nunca cambian.

{{< screenshot src="side-chat-models" alt="El menú de modelos de un chat paralelo. Muestra la lista de agentes de programación. Debajo de Claude Code aparecen los modelos, con una marca de verificación junto a Sonnet." >}}

- Puede elegir otro agente en **About:**. Una pregunta de seguimiento necesita un agente en el Worker que guarda el chat paralelo.
- Un agente de un Worker distinto del que contiene el archivo recibe el texto seleccionado, pero no las líneas que lo rodean.
- Hermes no puede responder, porque se ejecuta en un gateway compartido y no en una sesión propia. Para una pregunta sobre un agente de Hermes, la aplicación elige otro agente de programación en la misma máquina. En la línea de comandos, elija uno con `--provider`.
- Un chat paralelo puede tener como máximo 50 preguntas, y un Worker responde como máximo a cuatro preguntas al mismo tiempo.

En la línea de comandos, el propietario del Worker puede ejecutar `leapmux agent btw <agent> "<question>"`. `--provider`, `--model` y `--effort` permiten elegir el agente de programación, el modelo y el nivel de esfuerzo de la respuesta.

## Páginas relacionadas {#related}

- [Chatear con un agente](/docs/agents/chat/): envíe mensajes y archivos, y lea lo que hace el agente.
- [Revisar un cambio y enviar comentarios](/docs/guides/review-a-change/): lea un diff y envíe sus notas al agente.
