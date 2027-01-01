---
title: "Chatear con un agente"
description: "Envíe mensajes y archivos a un agente, deténgalo, lea diffs y llamadas a herramientas, siga sus objetivos y subagentes y cambie su modelo o nivel de esfuerzo."
type: docs
weight: 2
source_blob: b84415b4f6a395ace0e5c9ecb5dcdc1573a286c0
---

Esta página explica cómo enviar mensajes y archivos a un agente, cómo detenerlo, cómo leer su trabajo y cómo cambiar sus ajustes.

{{< screenshot src="coding-agent-chat" alt="Una pestaña de agente con un diff de un archivo de Go, un comando de pruebas debajo, una solicitud de aprobación con los botones Deny y Allow encima del composer, y la barra de estado con la rama, el modelo, el nivel de esfuerzo y el modo" caption="Un agente modificó un archivo y ahora pregunta antes de ejecutar las pruebas." >}}

## Enviar un mensaje {#send-a-message}

El composer es el campo de mensaje situado debajo del chat. Escriba su mensaje y presione `⌘Enter` / `Ctrl+Enter`, o haga clic en **Send**. El agente inicia un turno: el trabajo que va desde el mensaje de usted hasta la última respuesta del agente.

- El composer da formato al texto Markdown mientras usted escribe, como `**bold**`, listas y bloques de código. `Enter` inicia una línea nueva. Los comandos y el código, como `cp ~/a ~/b` o `*.ts`, se mantienen tal como usted los escribe, y el agente recibe exactamente esos caracteres.
- Para enviar solo con `Enter`, abra el menú **+** del composer y desactive **Send with ⌘⏎** (**Send with Ctrl+⏎** en Windows y Linux). La página [Atajos de teclado](/docs/preferences/keyboard-shortcuts/) enumera todas las teclas del composer.
- Un mensaje que empieza por `/` ejecuta un comando del agente. Dos comandos funcionan en todos los agentes: `/clear` inicia una sesión nueva en la misma pestaña con un contexto vacío, y `/compact` pide al agente que resuma la conversación para liberar contexto. El chat conserva los mensajes anteriores.
- Escriba `/`, `$` (en los agentes que lo usan, como Codex), `@`, `:` o `&` en el composer para abrir el autocompletado de skills, elementos y archivos del espacio de trabajo, códigos cortos de emoji y caracteres Unicode. También puede presionar `⇧⌘P` / `Ctrl+Shift+P` y escribir `/` para buscar y preparar o ejecutar una skill desde la paleta de comandos.
- `@` encuentra una pestaña, un espacio de trabajo o un archivo por su nombre. A partir de dos caracteres, también [busca](/docs/workspace/search/) en el contenido de los artefactos, la memoria compartida y las automatizaciones que hay en el Worker del agente.
- Para insertar un emoji, presione `⇧⌘.` / `Ctrl+Shift+.` o seleccione **Insert Emoji** en la paleta de comandos. Para insertar un carácter Unicode, presione `⌥⌘.` / `Ctrl+Alt+.` o seleccione **Insert Unicode Character**.
- En un chat o en un borrador de agente, también puede seleccionar `/emoji` o `/unicode` en las sugerencias de comandos de barra. Si el agente ofrece una skill con el mismo nombre, la skill tiene prioridad. Para abrir el selector, use el atajo de teclado o la opción correspondiente de la paleta de comandos.
- En el selector, puede alternar entre **Emoji** y **Unicode**. Explore una categoría o busque por nombre. En Unicode, también puede escribir un punto de código como `U+2192` o una entidad como `&middot;`. Haga clic en un resultado o presione `Enter` para insertarlo en la posición del cursor o sustituir el texto seleccionado. El tono de piel que elija se aplica tanto al selector como a las sugerencias de códigos cortos de emoji.
- Al escribir un código corto de emoji completo, como `:laugh:`, o una entidad de carácter HTML visible, como `&middot;`, se sustituye automáticamente por el carácter correspondiente. Presione `Backspace` una vez justo después para restaurar el texto que escribió. Puede desactivar esta opción en **Preferences → Chat & Composer → Auto-replace emoji and entity shortcodes**.

También puede enviar un mensaje mientras el agente trabaja. La página [Poner en cola y programar mensajes, y reorientar al agente](/docs/agents/input-queue/) explica cuándo lo lee el agente.

## Preguntar en un chat paralelo {#ask-in-a-side-chat}

Un chat paralelo responde a una pregunta sin modificar la conversación. El agente continúa el turno, y tanto la pregunta como la respuesta quedan fuera del historial y de la cola de entrada del agente.

1. Seleccione algo que no entienda: texto de un chat, líneas de un archivo o de un diff, una parte de un artefacto o la salida de una terminal.
2. Haga clic en **Ask in Side Chat…** en la pequeña barra de herramientas que aparece. Se abre una tarjeta encima del texto seleccionado, o debajo si no hay espacio suficiente. En un archivo o en un diff, la tarjeta se abre debajo de las líneas seleccionadas.
3. Escriba su pregunta y haga clic en **Ask**. Debajo de la respuesta, puede hacer una pregunta de seguimiento.

Para preguntar sobre el trabajo de un agente sin seleccionar nada, escriba `/btw <question>` en el composer de ese agente y envíe la pregunta, o haga clic en **/btw** debajo del composer. En ese caso, la tarjeta se abre encima del composer. El menú de un mensaje, el menú del objetivo de una sesión y el cuadro de un [elemento seleccionado de una página](/docs/workspace/browser/#ask-about-an-element) también tienen la opción **Ask in Side Chat…**.

{{< screenshot src="side-chat" alt="Un chat paralelo encima del composer de un agente. Muestra la pregunta, la respuesta y los botones para copiar la respuesta y para pegarla en el chat, mientras el agente trabaja." >}}

Debajo de cada respuesta encontrará estos botones:

- **Copy** copia la respuesta en su portapapeles.
- **Paste into Chat** añade la respuesta al borrador de su mensaje en el composer.
- **Add as Comment** inicia un [borrador de comentario](/docs/guides/review-a-change/) sobre el texto que seleccionó. Puede modificar el comentario antes de guardarlo. Un chat paralelo sin una selección, como el que se inicia con `/btw`, no tiene este botón.

Mientras el chat paralelo trabaja, la tarjeta muestra lo que hace en ese momento, como el archivo que lee. Un botón encima de la respuesta indica el número de pasos, como **3 steps**. Haga clic en él para ver los razonamientos, los comentarios y cada archivo que leyó el chat paralelo. Si hay muchísimos pasos, el Worker deja de guardarlos, y la tarjeta se lo indica. Los pasos se conservan en el chat paralelo tanto tiempo como la respuesta. Los botones debajo de la respuesta usan solo la respuesta.

Un clic fuera de la tarjeta no la cierra. Al recargar la página, se cierran todas las tarjetas, y un nuevo `/btw` sustituye la tarjeta que está encima del composer. Puede volver a encontrar estos chats paralelos en la pestaña **Side Chats**. Para mover una tarjeta flotante, arrástrela por el título; para cambiar su tamaño, arrastre un borde o una esquina. Gire la rueda de desplazamiento sobre el título para hacer la tarjeta transparente, hasta un mínimo del 20 % de opacidad. La respuesta continúa aunque usted cierre la tarjeta, cambie de pestaña o recargue la página.

### Volver a encontrar un chat paralelo {#find-a-side-chat-again}

En la barra de pestañas, haga clic en la flecha situada junto a los botones para abrir pestañas nuevas y seleccione **Side Chats**. La pestaña muestra los chats paralelos de este espacio de trabajo en todos los Workers en línea, empezando por el que tiene la pregunta más reciente. Para ver los chats paralelos de todos los espacios de trabajo, seleccione **All**. Seleccione un chat paralelo para leerlo, hacer una pregunta de seguimiento o eliminarlo. **Show in File**, **Show in Chat**, **Show Artifact** o **Show Terminal** lleva al lugar al que se refiere la pregunta.

{{< screenshot src="side-chats-tab" alt="La pestaña Side Chats. La lista de la izquierda muestra una pregunta con su archivo y sus líneas. La parte derecha muestra la conversación, el botón Show in File y el campo para una pregunta de seguimiento." >}}

El Worker conserva un chat paralelo durante 30 días después de la última pregunta y luego lo elimina. Una tarjeta abierta en un archivo pertenece a una sola versión del archivo. Cuando usted consulta otra versión, la barra situada debajo del archivo muestra **1 side chat in another version**. Haga clic en **Show** en esa barra para volver.

### Quién responde {#who-answers}

Para cada pregunta, LeapMux inicia una sesión aparte y de solo lectura, de la que su agente no tiene conocimiento. **About:**, en la tarjeta, muestra el agente sobre el que trata la pregunta. Encima de un composer, es siempre el agente de ese composer. La sesión trabaja en la carpeta de ese agente y recibe los mensajes recientes del agente. Si usted seleccionó texto, también recibe ese texto y las líneas que lo rodean. La sesión usa el ajuste de solo lectura más estricto que existe para ella, y el Worker rechaza todas las solicitudes de aprobación de la sesión.

Los dos menús junto a **About:** permiten elegir el modelo y el nivel de esfuerzo de la sesión. Un chat paralelo nuevo empieza con los ajustes de su agente, y una pregunta de seguimiento empieza con los de la última respuesta. El modelo también puede ser de otro agente de programación, como Codex para una pregunta sobre un agente de Claude Code. En ese caso, la pregunta usa el plan o el crédito de ese agente de programación. La línea debajo de cada respuesta muestra el modelo que respondió y su nivel de esfuerzo. Los ajustes de su agente nunca cambian.

- Puede elegir otro agente en **About:**. Una pregunta de seguimiento necesita un agente en el Worker que guarda el chat paralelo.
- Un agente de un Worker distinto del que contiene el archivo recibe el texto seleccionado, pero no las líneas que lo rodean.
- Hermes no puede responder, porque se ejecuta en un gateway compartido y no en una sesión propia. Para una pregunta sobre un agente de Hermes, LeapMux elige otro agente de programación en la misma máquina.
- Un chat paralelo puede tener como máximo 50 preguntas, y un Worker responde como máximo a cuatro preguntas al mismo tiempo.

En la línea de comandos, el propietario del Worker puede ejecutar `leapmux agent btw <agent> "<question>"`. `--provider`, `--model` y `--effort` permiten elegir el agente de programación, el modelo y el nivel de esfuerzo de la respuesta.

## Adjuntar archivos {#attach-files}

Use uno de estos métodos:

- Abra el menú **+** y seleccione **Attach File…**.
- Pegue una imagen o un archivo en el composer.
- Arrastre archivos al chat.

El texto y los archivos de un mismo mensaje pueden sumar como máximo 10 MiB, con un máximo de 100 archivos. Un agente puede tener un límite menor. LeapMux le avisa cuando el agente no puede leer un tipo de archivo. La [matriz de funciones](/docs/reference/agent-feature-matrix/) muestra qué agentes leen archivos de texto, imágenes, PDF y otros archivos.

Cuando [responde a una pregunta](/docs/agents/permissions/#answer-a-question), o rechaza una acción o un plan, puede adjuntar archivos de cualquier tipo.

### Cómo leen los agentes un PDF {#how-an-agent-reads-a-pdf}

Algunos agentes, como Codex, no pueden recibir un PDF. Para estos agentes, LeapMux guarda el PDF en la máquina del agente y le indica la ruta. Después, el agente abre el archivo con sus propias herramientas, y es posible que le pida permiso a usted.

LeapMux también guarda cada archivo que usted adjunta a una respuesta o a un rechazo, para todos los agentes, y le indica la ruta al agente.

LeapMux guarda el archivo en `.leapmux/uploads/`, en la raíz del worktree de Git. Fuera de Git, usa el directorio de trabajo del agente.

- Otros programas de la misma cuenta del sistema operativo pueden leer el archivo.
- LeapMux intenta que Git ignore la carpeta. Revise lo que añade al área de preparación antes de confirmar los cambios.
- El archivo se conserva después de cerrar la pestaña. Elimínelo cuando ninguna sesión lo necesite. Un mensaje anterior que apunta a un archivo eliminado deja de funcionar.

## Detener el agente {#stop-the-agent}

Haga clic en **Interrupt** en el composer. El agente detiene su turno, y el chat y los archivos modificados quedan como están. Mientras el agente espera su aprobación, la misma acción está en el botón cuadrado de la esquina de la solicitud de aprobación.

Una interrupción también pausa la cola del agente, para que ningún mensaje en espera inicie un turno nuevo. Durante la pausa, el botón **Send** muestra **Queue**, y los mensajes nuevos también quedan en espera. Haga clic en **Resume**, encima del composer, para enviar los mensajes en espera.

Si el agente continúa, vuelva a hacer clic en **Interrupt**. Si eso no sirve, [reinicie el agente](/docs/agents/restart-and-fork/). La página [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/) compara una interrupción con las demás formas de detener un agente.

## Leer lo que hace el agente {#read-what-the-agent-does}

El chat muestra cada mensaje del agente y cada llamada a una herramienta con su resultado: comandos, archivos modificados, búsquedas y páginas web. Un archivo modificado se muestra como un diff, que puede ver en una vista unificada o en una vista dividida.

Sitúe el puntero sobre un mensaje o una llamada a una herramienta para ver sus botones, o haga clic con el botón derecho para abrir un menú:

- **Expand** muestra completa una salida larga, que al principio aparece contraída.
- **Quote** pone el texto en el composer para que pueda responder a ese texto.
- **Copy Markdown** copia el texto de un mensaje.
- **Copy Raw JSON** copia los datos originales del agente.

Los enlaces de mención (archivos con `@`, pestañas, ramas, entradas de la memoria compartida, artefactos y skills) se muestran como chips interactivos en los mensajes. Sitúe el puntero sobre un chip para ver sus detalles, o haga clic en él para abrir ese archivo, esa pestaña, esa entrada de la memoria compartida o los detalles de la skill.

Para ir a un prompt o a un error, consulte [Encontrar un punto en un chat largo](/docs/agents/transcript-navigation/).

### Imágenes y diagramas {#images-and-diagrams}

Haga clic en una imagen del chat para abrirla en el visor ampliado. Para acercarla o alejarla, use los controles de zoom o haga el gesto de pinza con dos dedos. Arrástrela para moverla. Presione `Esc` para volver al chat. Si la imagen es un enlace, al hacer clic en ella se abre el enlace.

**Copy Image** copia la imagen en formato PNG. Si es una animación, copia un solo fotograma. **Download Image** guarda la imagen. Si una herramienta devuelve una imagen animada, la descarga incluye todos los fotogramas. Ambos botones aparecen en el encabezado del visor ampliado y en las pestañas de archivos e imágenes.

Para mantener una imagen junto al chat, haga clic en **Open in Tab** en el visor ampliado. Puede hacerlo con las imágenes que devuelven las herramientas y con los archivos de imagen de la máquina del agente. Si la herramienta indica la ruta completa de un archivo, la pestaña muestra el archivo que está en el disco.

Si una herramienta devuelve una imagen de más de 5,25 MiB, LeapMux muestra un marcador de posición. LeapMux no carga imágenes desde direcciones web. Muestra un enlace.

En un diagrama de Mermaid, haga clic en **Expand Diagram**. En el encabezado, use **Copy Source** para copiar el texto del diagrama o **Download SVG** para descargar el dibujo. **Open in Tab** abre el diagrama de la conversación. Para guardar una versión, haga clic en **Turn into Artifact** en el chat. Consulte [Artefactos](/docs/workspace/artifacts/) para gestionar las versiones guardadas.

## Seguir los objetivos, las tareas pendientes y los subagentes {#follow-goals-to-dos-and-subagents}

Dos secciones de la barra lateral derecha muestran el trabajo del agente activo. Cada una aparece cuando tiene algo que mostrar. Mientras el agente trabaja, el final del chat también muestra contadores, como `2 background tasks`. Haga clic en uno para ver la misma lista.

{{< screenshot src="agent-goals-subagents" alt="La sección Goals & To-dos con el botón Set a Goal, una tarea en curso, una tarea pendiente y una tarea completada" caption="Goals & To-dos muestra el plan del agente mientras trabaja." >}}

**Goals & To-dos** contiene dos elementos:

- **La lista de tareas pendientes:** los pasos que el agente escribió para sí mismo.
- **El objetivo de la sesión:** una meta que el agente comprueba después de cada turno y en la que trabaja hasta cumplirla. Haga clic en **Set a Goal**. El menú del objetivo ofrece **Pause**, **Resume**, **Replace Goal…** y **Clear Goal**, cuando el agente los admite. No todos los agentes tienen objetivos.

**Background tasks** enumera los subagentes, los comandos en segundo plano y los flujos de trabajo del agente. También enumera los demás agentes que son pestañas hijas de esta pestaña. Haga clic en un subagente para leer su chat en su propia pestaña. Puede cerrar esa pestaña y volver a abrirla desde la lista.

Algunos agentes aceptan mensajes en la pestaña de un subagente. En los demás, la pestaña es de solo lectura. [La matriz de funciones](/docs/reference/agent-feature-matrix/) muestra cuáles los aceptan.

## Cambiar los ajustes durante una sesión {#change-the-settings-during-a-session}

{{< screenshot src="composer-plus-menu" alt="El menú + del composer, abierto, con Attach File, Model, Effort, Extended Thinking, Fast Mode, Output Style, Permission Mode, la rama, Agent Info, Restart Agent, Smart permissions, Bypass permissions y los interruptores Send with, Send and Steer y Show Status Bar" caption="El menú + contiene todos los ajustes del agente." >}}

La barra de estado situada debajo del composer muestra la rama, el modelo, el nivel de esfuerzo y el modo del agente. Haga clic en uno de ellos para cambiarlo. El menú **+** contiene los mismos ajustes y todos los demás, y también funciona cuando **Show Status Bar** está desactivado.

También puede cambiar un ajuste desde el teclado, en el composer de un chat o de un borrador de agente:

- **Escriba el valor.** `/opus`, `/xhigh` o `/bypass` encuentra la opción con ese nombre. Presione `Enter` para aplicarla.
- **Escriba primero el ajuste.** Escriba `/model`, `/effort` o `/permissions` y presione `Enter` para abrir la lista de sus opciones. Siga escribiendo para buscar en la lista, por ejemplo `/model opus`.
- **Active o desactive el modo Plan** con `/plan`.

El menú emergente muestra solo los ajustes que tiene el agente. Algunos agentes tienen también otros ajustes, como `/mode`. LeapMux elimina el comando escrito y no envía ningún mensaje, y el prompt que sigue al comando se conserva. Si el agente tiene un comando propio con el nombre de un ajuste que usted puede cambiar, como `/model`, LeapMux muestra el ajuste en su lugar.

La [paleta de comandos](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) encuentra los mismos ajustes.

La mayoría de los cambios se aplican de inmediato. En el caso de unos pocos ajustes, LeapMux reinicia el programa del agente, y la conversación continúa.

**Agent Info**, en el menú **+**, muestra la sesión y qué parte del contexto está ocupada. En Claude Code, el 100 % es el tamaño a partir del cual el agente compacta el contexto, y no toda la ventana de contexto. Cuando el agente los indica, **Agent Info** también muestra los límites de uso y el costo de la sesión.

La página [Permisos y aprobaciones](/docs/agents/permissions/) explica el modo, **Smart permissions** y **Bypass permissions**.

### Nivel de esfuerzo {#effort}

El nivel de esfuerzo determina cuánto piensa el modelo antes de responder. Un agente nuevo usa el nivel de su propia configuración. En ese caso, la barra de estado muestra, por ejemplo, **Low (configured)**, o **Configured** cuando el agente no indica ningún nivel. Cuando usted cambia esa configuración, el agente la sigue.

Cuando elige un nivel, ese nivel se mantiene. **Auto** también es una opción: usa el nivel de esfuerzo predeterminado del modelo, y no el nivel que usted configuró. Pi y Oh My Pi dan a **Auto** un significado propio, que explican sus [páginas](/agents/). Si cambia a un modelo que no tiene el nivel elegido, la configuración del agente vuelve a decidir.

## Usar la línea de comandos {#use-the-command-line}

```sh
leapmux agent send <agent> "Run the tests" --wait
leapmux agent interrupt <agent>
leapmux agent set <agent> --model <model> --effort high
```

`leapmux agent list` muestra los agentes y sus ID. Consulte [`leapmux agent send`](/docs/reference/commands/agents/#leapmux-agent-send) y [`leapmux agent set`](/docs/reference/commands/agents/#leapmux-agent-set).

## Páginas relacionadas {#related}

- [Poner en cola y programar mensajes, y reorientar al agente](/docs/agents/input-queue/): envíe mensajes mientras el agente trabaja.
- [Permisos y aprobaciones](/docs/agents/permissions/): responda a las solicitudes del agente.
- [Revisar un cambio y enviar comentarios](/docs/guides/review-a-change/): lea un diff y envíe sus notas al agente.
