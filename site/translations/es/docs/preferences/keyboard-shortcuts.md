---
title: "Atajos de teclado"
description: "Los atajos de LeapMux para macOS, Windows y Linux, las teclas que se reserva un navegador web, las teclas para enviar y cómo cambiar un atajo."
type: docs
weight: 2
llms_full: false
source_blob: 6af37bc80679d85141ba7e480330f8ec51f7787f
---

Esta página enumera los atajos de teclado de LeapMux y explica cómo cambiarlos. Un botón o un elemento de menú de LeapMux también muestra su atajo actual.

## Atajos que conviene aprender primero {#learn-these-first}

| Qué quiere hacer | macOS | Windows / Linux |
| --- | --- | --- |
| Abrir un agente nuevo | `⌘N` | `Ctrl+N` |
| Abrir una terminal nueva | `⌘T` | `Ctrl+T` |
| Abrir o cerrar un shell rápido sobre cualquier pestaña | ``⌃` `` | ``Ctrl+` `` |
| Saltar a la siguiente pestaña que requiere su atención | `⌘J` | `Ctrl+J` |
| Buscar pestañas, archivos y comandos | `⌘K` | `Ctrl+K` |
| Enviar un mensaje, incluso mientras el agente trabaja | `⌘Enter` | `Ctrl+Enter` |
| Dividir el tile en dos columnas | `⇧⌘\` | `Ctrl+Shift+\` |

En macOS, `⌘` es Comando, `⇧` es Mayúsculas, `⌥` es Opción y `⌃` es Control.

## Teclas que se reserva un navegador web {#keys-that-a-web-browser-keeps-for-itself}

Cuando usa LeapMux en un navegador web, el navegador responde a algunas teclas y nunca las transmite a LeapMux. Las teclas exactas dependen del navegador. Chrome y Edge se reservan todas estas:

| Tecla | Qué hace el navegador | Qué usar en LeapMux |
| --- | --- | --- |
| `⌘N` / `Ctrl+N` | Abre una ventana del navegador | El botón **New Agent** de la barra de pestañas |
| `⌘T` / `Ctrl+T` | Abre una pestaña del navegador | El botón **New Terminal** de la barra de pestañas |
| `⌘W` / `Ctrl+W` | Cierra la pestaña del navegador que muestra LeapMux | El **×** de la pestaña de LeapMux |
| `⇧⌘T` / `Ctrl+Shift+T` | Vuelve a abrir una pestaña del navegador | **Reopen Closed Tab** en el menú contextual de una pestaña |
| `⇧⌘N` / `Ctrl+Shift+N` | Abre una ventana privada | **Reopen Closed Tab** en el menú contextual de una pestaña |
| `Ctrl+PageUp`, `Ctrl+PageDown` (Windows y Linux) | Cambia de pestaña en el navegador | `Ctrl+Shift+[`, `Ctrl+Shift+]` |

Para disponer de todos los atajos, elija una de estas opciones:

- Use LeapMux Desktop.
- En Chrome o Edge, instale LeapMux como aplicación desde el menú del navegador. El navegador transmite estas teclas a LeapMux en la ventana de una aplicación instalada.
- [Asigne otra tecla al comando](#change-a-shortcut).

## Buscar cualquier cosa con la paleta de comandos {#find-anything-with-the-command-palette}

La paleta de comandos es un único campo de búsqueda para todo lo que usted puede abrir. Presione `⌘K` / `Ctrl+K`, o presione `Shift` dos veces con rapidez. Este atajo tiene prioridad incluso en una terminal o en una pestaña de navegador. En una terminal también puede presionar Shift dos veces.

Escriba unas letras, seleccione una entrada con `↑` y `↓`, y presione `Enter`. La paleta busca lo siguiente:

- Las solicitudes de aprobación y las preguntas que esperan su respuesta, en todos los espacios de trabajo. Una entrada abre la pestaña y muestra la solicitud. Nunca responde a la solicitud.
- Su historial de navegación reciente, justo debajo de las solicitudes que requieren su atención.
- Sus espacios de trabajo y sus pestañas abiertas, incluidas las pestañas posteriores a la novena.
- Los archivos modificados en la rama activa.
- Las entradas de la [memoria compartida](/docs/workspace/shared-memory/), después de escribir al menos una palabra.
- Las skills y los comandos del agente de destino.
- Los [ajustes](/docs/agents/chat/#change-the-settings-during-a-session) del agente o borrador de destino, después de escribir al menos una letra. `opus` o `xhigh` encuentra la opción misma. `model` encuentra **Switch Model…**, que abre la lista de los modelos. Presione `Esc` para volver de esta lista a la búsqueda.
- Los comandos de LeapMux. Una entrada también muestra el atajo de su comando.

Empiece la búsqueda con un prefijo para acotar la lista:

- `/` busca solo skills, comandos y ajustes del agente de destino. Haga clic en **Change…** para elegir otro agente de destino o un borrador. Presione `Enter` para preparar una skill en el composer, o presione `⌘Enter` / `Ctrl+Enter` (o haga clic en **Run**) para ejecutarla o ponerla en cola de inmediato. Los comandos integrados, como `/compact` y `/clear`, se ejecutan de inmediato al presionar `Enter` cuando el agente activo no está trabajando y el composer de ese agente está vacío.
- `>` busca solo comandos de LeapMux y ajustes del agente de destino.
- `@` busca solo espacios de trabajo, pestañas, memoria compartida y archivos modificados de la rama.

Si presionar `Shift` dos veces ya tiene una función en otra herramienta, abra **Preferences → Keyboard Shortcuts** y desactive **Open the command palette with Shift Shift**. Este cambio se aplica solo al dispositivo que usa ahora.

## Enviar un mensaje {#send-a-message}

El composer es el campo de mensaje situado debajo de un chat. Con los ajustes predeterminados, usa estas teclas:

| Tecla | Qué hace |
| --- | --- |
| `⌘Enter` / `Ctrl+Enter` | Envía el mensaje. Mientras el agente trabaja, el mensaje pasa al turno en curso. |
| `⌥⌘Enter` / `Ctrl+Alt+Enter` | Envía el mensaje a la cola. El agente lo lee después del turno en curso. |
| `Enter` | Inicia una línea nueva. |

Dos interruptores del menú **+** del composer cambian estas teclas. El primero es **Send with ⌘⏎** en macOS y **Send with Ctrl+⏎** en Windows y Linux. El segundo es **Send and Steer**, que decide si la tecla principal envía el mensaje al turno en curso.

| Send with ⌘⏎ | Send and Steer | Al turno en curso | A la cola | Línea nueva |
| --- | --- | --- | --- | --- |
| Activado | Activado | `⌘Enter` / `Ctrl+Enter` | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `Enter` |
| Activado | Desactivado | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `⌘Enter` / `Ctrl+Enter` | `Enter` |
| Desactivado | Activado | `Enter` | `⌥Enter` / `Alt+Enter` | `Shift+Enter` |
| Desactivado | Desactivado | `⌥Enter` / `Alt+Enter` | `Enter` | `Shift+Enter` |

El botón **Send** hace lo mismo que la tecla principal.

A veces, un agente no puede leer un mensaje durante su turno. En ese caso, mientras **Send and Steer** está activado, el mensaje espera en la cola. Mientras está desactivado, la combinación con `⌥` / `Alt` hace lo mismo que [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer), y el agente lee ese mensaje a continuación.

### Enviar ahora un mensaje en espera {#send-a-waiting-message-now}

Mientras el composer está vacío, `⌘Enter` / `Ctrl+Enter` actúa sobre la cola. Reanuda una cola en pausa. También envía un mensaje al turno en curso: el primer mensaje que el agente puede aceptar en ese momento. Si ese mensaje muestra [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer) y no **Steer**, la combinación hace lo mismo que ese botón.

Cuando la cola espera a que usted vuelva a iniciar sesión en el agente, la misma combinación abre el cuadro de diálogo **Recover Login**. No confirma nada en ese cuadro de diálogo.

## Todos los atajos predeterminados {#all-default-shortcuts}

Cuando una acción aparece en **Preferences → Keyboard Shortcuts**, las tablas siguientes usan el nombre que se muestra allí. “Unbound” significa que la acción no tiene ninguna tecla hasta que usted le asigne una.

{{< table-filter placeholder="Filtrar atajos por acción, tecla o sección..." class="lm-table-filter--shortcuts" >}}

### Aplicación y espacios de trabajo {#app-and-workspaces}

| Acción | macOS | Windows / Linux | Notas |
| --- | --- | --- | --- |
| Open Preferences | `⌘,` | `Ctrl+,` | |
| Open Usage | `⌘U` | `Ctrl+U` | En Windows y Linux, una terminal que tiene el foco recibe esta combinación en su lugar. |
| Command Palette | `⌘K` | `Ctrl+K` | [Busca pestañas, archivos y comandos](#find-anything-with-the-command-palette). Presionar `Shift` dos veces hace lo mismo. |
| Search Everywhere… | `⇧⌘F` | `Ctrl+Shift+F` | Abre la [búsqueda global](/docs/workspace/search/). En Windows y Linux, una terminal que tiene el foco usa `Ctrl+Shift+F` para buscar en la terminal en su lugar. Un lanzador ampliable usa esta combinación para alternar la vista ampliada. |
| Find in Active Pane | `⌘F` | `Ctrl+F` | Abre la [barra Find](/docs/workspace/search/#find-inside-one-tab) en el chat, el archivo, el artefacto o la terminal activos. En Windows y Linux, una terminal que tiene el foco recibe `Ctrl+F` en su lugar. |
| Next Search Result | `F4` | `F4` | Salta al resultado siguiente de la búsqueda global. |
| Previous Search Result | `⇧F4` | `Shift+F4` | Salta al resultado anterior de la búsqueda global. |
| New Workspace | `⌥⌘N` | `Ctrl+Alt+N` | Abre el lanzador. La primera pestaña crea el espacio de trabajo. |
| New Scratch Agent | Unbound | Unbound | Abre el lanzador con una [carpeta Scratch](/docs/agents/start-an-agent/#work-without-a-project). |
| New Scratch Terminal | Unbound | Unbound | Hace lo mismo para una terminal. |
| New Automation… | Unbound | Unbound | Abre el formulario para crear una [automatización](/docs/automations/) nueva. |
| Open Side Chats | Unbound | Unbound | Abre la lista de sus [chats paralelos](/docs/agents/side-chats/#find-a-side-chat-again). |
| Open Memory | Unbound | Unbound | Abre la [memoria compartida](/docs/workspace/shared-memory/). |
| Cerrar un menú, una búsqueda o un cuadro de diálogo | `Esc` | `Esc` | Cierra uno de ellos cada vez. No puede cambiar esta tecla. |

### Pestañas {#tabs}

| Acción | macOS | Windows / Linux | Notas |
| --- | --- | --- | --- |
| New Agent | `⌘N` | `Ctrl+N` | Abre el lanzador con [la carpeta de la pestaña actual](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). |
| New Terminal | `⌘T` | `Ctrl+T` | Hace lo mismo para una terminal. |
| Configure Browser Tab | `⇧⌘B` | `Ctrl+Shift+B` | Abre el formulario para una pestaña de navegador nueva. |
| Configure Computer Tab | `⇧⌘U` | `Ctrl+Shift+U` | Abre el formulario para una [pestaña de Computer](/docs/workspace/computer/) nueva. |
| Close Active Tab | `⌘W` | `Ctrl+W` | |
| Reopen Closed Tab | `⇧⌘T` o `⇧⌘N` | `Ctrl+Shift+T` o `Ctrl+Shift+N` | |
| Switch to Tab 1 a 9 | De `⌘1` a `⌘9` | De `Ctrl+1` a `Ctrl+9`, o de `Alt+1` a `Alt+9` | Cuenta las pestañas en el orden en que aparecen en el tile que tiene el foco, incluidos los borradores. Los dígitos del teclado numérico no funcionan aquí. |
| Previous Tab | `⇧⌘[` o `⌘PageUp` | `Ctrl+Shift+[` o `Ctrl+PageUp` | En LeapMux Desktop, `Ctrl+Shift+Tab` también lleva a la pestaña anterior. |
| Next Tab | `⇧⌘]` o `⌘PageDown` | `Ctrl+Shift+]` o `Ctrl+PageDown` | En LeapMux Desktop, `Ctrl+Tab` también lleva a la pestaña siguiente. |
| Jump to Next Tab Needing Attention | `⌘J` | `Ctrl+J` | Busca en todos los espacios de trabajo. Las preguntas y las solicitudes de aprobación tienen prioridad. En Windows o Linux, si una terminal tiene el foco, presione `Ctrl+Shift+J`. |
| Toggle Floating Tab | Unbound | Unbound | Mueve la pestaña a una ventana flotante, o de vuelta a la ventana principal. |
| Locate Active Tab | Unbound | Unbound | Muestra la pestaña actual en la barra lateral. |
| Toggle Pin Tab | Unbound | Unbound | Ancla o desancla la pestaña activa. |

### Navegación {#navigation}

| Acción | macOS | Windows / Linux | Notas |
| --- | --- | --- | --- |
| Go Back | `⌘[`, `⌘←`, `⌃-` o `BrowserBack` | `Alt+←` o `BrowserBack` | Retrocede por las pestañas, los espacios de trabajo y los lugares dentro de las pestañas que visitó. En macOS, `⌘←` funciona fuera de campos de texto, editores y terminales. |
| Go Forward | `⌘]`, `⌘→`, `⌃⇧-` o `BrowserForward` | `Alt+→` o `BrowserForward` | Avanza por el historial de navegación. En macOS, `⌘→` funciona fuera de campos de texto, editores y terminales. |
| Show Navigation History… | Unbound | Unbound | Abre la lista del historial de navegación. Haga clic con el botón derecho o mantenga presionado **Go Back** o **Go Forward** en la barra de título para abrirla con el ratón. |

`BrowserBack` y `BrowserForward` funcionan en todas partes, excepto al ejecutar LeapMux en Firefox. Los botones de retroceso y avance del ratón funcionan en todas las plataformas. En Windows y Linux, `Ctrl+[` y `Ctrl+]` pasan directamente a una terminal que tiene el foco. Consulte [Navegar hacia atrás y hacia adelante](/docs/workspace/tabs/#navigate-back-and-forward) para ver qué restaura el historial de navegación.

### Lanzador {#launcher}

Estas teclas funcionan en el lanzador, el formulario que abre un agente, una terminal, una pestaña de navegador o una pestaña de Computer.

| Acción | macOS | Windows / Linux | Notas |
| --- | --- | --- | --- |
| Abrir la pestaña | `⌘Enter` | `Ctrl+Enter` | |
| Abrir la pestaña y mantener abierto el lanzador | `⌥⌘Enter` | `Ctrl+Alt+Enter` | Para agentes y terminales. La pestaña se abre en segundo plano. |
| Iniciar una línea nueva en el primer comando de una terminal | `⇧Enter` | `Shift+Enter` | |
| Refresh New Tab | `⌘R` o `F5` | `Ctrl+R` o `F5` | Actualiza las máquinas, los agentes, los modelos, las ramas y los archivos. |
| Toggle Launcher Full View | `⇧⌘F` | `Ctrl+Shift+F` | Amplía el lanzador de un tile pequeño. |
| Cerrar el lanzador | `Esc` | `Esc` | Si escribió algo, LeapMux muestra **Undo** durante unos segundos. |

### Disposición y vista {#layout-and-view}

| Acción | macOS | Windows / Linux | Notas |
| --- | --- | --- | --- |
| Split Tile Horizontally | `⌘\` | `Ctrl+\` | Crea dos filas. |
| Split Tile Vertically | `⇧⌘\` | `Ctrl+Shift+\` | Crea dos columnas. |
| Toggle Left Sidebar | `⌥⌘[` | `Ctrl+Alt+[` | |
| Toggle Right Sidebar | `⌥⌘]` | `Ctrl+Alt+]` | |
| Toggle Overview | `⇧⌘O` | `Ctrl+Shift+O` | Muestra los agentes que están trabajando, los elementos que requieren su atención y el resumen. |
| Scroll Active Tab Up One Page | `⌥PageUp` | `Alt+PageUp` | Para pestañas de agente y de terminal. |
| Scroll Active Tab Down One Page | `⌥PageDown` | `Alt+PageDown` | Para pestañas de agente y de terminal. |

### Barra de pestañas y lista de espacios de trabajo {#tab-bar-and-workspace-list}

Estas teclas funcionan mientras tiene el foco la barra de pestañas o una fila de la barra lateral izquierda. No puede cambiarlas.

| Dónde está el foco | Tecla | Qué hace |
| --- | --- | --- |
| Una pestaña | `←`, `→`, `Home`, `End` | Mueve el foco a otra pestaña. `Enter` abre esa pestaña. |
| Una pestaña | `Delete` | Cierra la pestaña. |
| Un espacio de trabajo | `Space`, `→`, `←` | Despliega o contrae la lista de sus pestañas. |
| Un espacio de trabajo, un checkout, una carpeta o una pestaña de la barra lateral | `⌥↑` / `Alt+↑`, `⌥↓` / `Alt+↓` | Mueve la fila una posición hacia arriba o hacia abajo en el [orden manual](/docs/workspace/workspaces/#arrange-the-rows). |
| Un espacio de trabajo | `F2` | Cambia el nombre del espacio de trabajo. |
| Un espacio de trabajo | `Shift+F10` | Abre el menú del espacio de trabajo. |

### Archivos {#files}

| Acción | macOS | Windows / Linux | Notas |
| --- | --- | --- | --- |
| Refresh Directory Tree | `⌘R` o `F5` | `Ctrl+R` o `F5` | Una pestaña de navegador que tiene el foco recibe estas teclas en su lugar. Una terminal que tiene el foco recibe `F5`, y también `Ctrl+R` en Windows y Linux. |
| Toggle Hidden Files | `⇧⌘H` | `Ctrl+Shift+H` | Muestra u oculta los archivos cuyo nombre empieza por un punto. |

### Chat {#chat}

| Acción | macOS | Windows / Linux | Notas |
| --- | --- | --- | --- |
| Insert Emoji | `⇧⌘.` | `Ctrl+Shift+.` | Abre el [selector](/docs/agents/chat/#send-a-message) en un chat o en un borrador de agente. También puede seleccionar **Insert Emoji** en la paleta de comandos o `/emoji` en las sugerencias de comandos de barra. |
| Insert Unicode Character | `⌥⌘.` | `Ctrl+Alt+.` | Abre el mismo selector en **Unicode**. También puede seleccionar **Insert Unicode Character** en la paleta de comandos o `/unicode` en las sugerencias de comandos de barra. |
| Resume Queue and Steer or Preempt | `⌘Enter` | `Ctrl+Enter` | Solo mientras el composer está vacío. |
| Go to Previous Prompt | `⌥⌘↑` | `Ctrl+Alt+↑` | |
| Go to Next Prompt | `⌥⌘↓` | `Ctrl+Alt+↓` | |
| Go to Previous Landmark That Needs You | `⌥⇧⌘↑` | `Ctrl+Alt+Shift+↑` | Un turno que espera su respuesta, que se detuvo o que falló. |
| Go to Next Landmark That Needs You | `⌥⇧⌘↓` | `Ctrl+Alt+Shift+↓` | |
| Go to Next Error | `⌥⌘E` | `Ctrl+Alt+E` | |
| Toggle Chat Outline | `⌘O` | `Ctrl+O` | |
| Go Back in Chat | `⌥⌘B` | `Ctrl+Alt+B` | Vuelve al lugar donde estaba antes de empezar a saltar por el chat. |
| Send Message | Unbound | Unbound | Añade otra tecla que envía un mensaje. |

### Terminal {#terminal}

| Acción | macOS | Windows / Linux | Notas |
| --- | --- | --- | --- |
| Toggle Quake Terminal | ``⌃` `` | ``Ctrl+` `` | Usa Control también en macOS, porque macOS usa ``⌘` `` para cambiar de ventana. |
| Find in Terminal | `⌘F` | `Ctrl+Shift+F` | Abre la barra Find de la terminal. En Windows y Linux, el shell conserva `Ctrl+F`. |
| Open Quake Terminal | Unbound | Unbound | |
| Close Quake Terminal | Unbound | Unbound | |
| Send Ctrl+K to Terminal | | `Ctrl+Shift+K` | Envía `Ctrl+K` al programa que se ejecuta en la terminal. En macOS, presione `Ctrl+K` directamente. |
| Go to Line Start | `⌘←` | | |
| Go to Line End | `⌘→` | | |
| Go to Previous Word | `⌥←` | | |
| Go to Next Word | `⌥→` | | |

### Pestañas de navegador {#browser-tabs}

| Acción | macOS | Windows / Linux | Notas |
| --- | --- | --- | --- |
| Select Element | `⇧⌘E` | `Ctrl+Shift+E` | Inicia o detiene el selector de elementos en una pestaña de navegador que tiene el foco. |

### Pestañas de Computer {#computer-tabs}

| Acción | macOS | Windows / Linux | Notas |
| --- | --- | --- | --- |
| Point & Ask | `⇧⌘E` | `Ctrl+Shift+E` | Inicia o detiene Point & Ask en una [pestaña de Computer](/docs/workspace/computer/) que tiene el foco. |

### LeapMux Desktop {#leapmux-desktop}

| Acción | macOS | Windows / Linux | Notas |
| --- | --- | --- | --- |
| Open in External App | `⇧⌘E` | `Ctrl+Shift+E` | [Abre la carpeta de la pestaña en su editor](/docs/preferences/settings/#open-a-folder-in-your-editor). |
| Zoom In | `⌘=` o `⌘Num+` | `Ctrl+=` o `Ctrl+Num+` | |
| Zoom Out | `⌘-` o `⌘Num-` | `Ctrl+-` o `Ctrl+Num-` | |
| Actual Size | `⌘0` o `⌘Num0` | `Ctrl+0` o `Ctrl+Num0` | |
| Open Web Inspector | `⌥⌘I` o `F12` | `Ctrl+Alt+I` o `F12` | |
| Quit Application | `⌘Q` | `Ctrl+Q` | |

### Edición de texto en el composer {#text-editing-in-the-composer}

No puede cambiar estas teclas.

| Dónde está el cursor | Tecla | Qué hace |
| --- | --- | --- |
| Cualquier texto | `⌘E` / `Ctrl+E` | Activa o desactiva el formato de código en línea. |
| Texto seleccionado o cursor en un enlace | `⇧⌘K` / `Ctrl+Shift+K` | Añade un enlace al texto seleccionado o edita el enlace actual. |
| El borde del código en línea | `←`, `→` | Mueve el cursor hacia dentro o hacia fuera del código. La posición del cursor indica en qué lado escribe usted. |
| Cualquier texto | `Shift+Tab` | Activa o desactiva el modo Plan, cuando el agente lo admite. |
| El final de un formato que acaba de escribir, como texto en negrita o un enlace | `Backspace`, o `⌘Z` / `Ctrl+Z` | Recupera los caracteres que usted escribió. |
| Un menú emergente de autocompletado abierto (`/`, `$`, `@`, `:`, `&`) | `↑`, `↓`, `Tab`, `Enter`, `Esc` | Recorre las coincidencias, acepta el elemento resaltado o cierra el menú emergente. Cuando acepta un ajuste del agente, como `/model opus`, se aplica de inmediato. |
| Un menú emergente de menciones con pestañas de categorías o un menú emergente de emojis | `⌥←`, `⌥→` / `Alt+←`, `Alt+→` | Cambia la categoría de las menciones o el tono de piel del emoji. |
| Una mención seleccionada en el composer | `Shift+F10` | Muestra las acciones disponibles para la mención. |
| Justo después de un emoji (`:laugh:`) o una entidad HTML (`&middot;`) reemplazados automáticamente | `Backspace` | Restaura en un solo paso el texto literal del código corto o de la entidad. |
| Un elemento de lista, una cita o un bloque de código | `Tab` | Añade un nivel de sangría. |
| El principio de un elemento de lista o de una cita | `Backspace` | Quita un nivel de sangría. |
| Un encabezado | `Tab` | Reduce el tamaño del encabezado en un nivel. |
| El principio de un encabezado | `Backspace` | Aumenta el tamaño del encabezado en un nivel. Un encabezado de nivel 1 se convierte en un párrafo normal. |
| Una tabla | `Tab` | Pasa a la celda siguiente. En la última celda, añade una fila. |
| Un elemento de lista vacío | `Enter` | Saca el elemento un nivel fuera de la lista. En medio de una lista, esto la divide en dos. |
| La primera o la última línea de un bloque de código, o la primera o la última fila de una tabla | `↑`, `↓` | Mueve el cursor al texto de arriba o de abajo. Si allí no hay ninguna línea para texto, añade una, que desaparece si usted la deja vacía. |
| Un bloque de código vacío | `Backspace` | Convierte el bloque en un párrafo normal. |

Para aceptar una sugerencia de emoji o de carácter (`:` y `&`), presione `↑` o `↓` antes de presionar `Enter`. De lo contrario, `Enter` mantiene su función habitual.

## Cambiar un atajo {#change-a-shortcut}

1. Abra **Preferences → Keyboard Shortcuts**.
2. Busque la fila del comando y haga clic en su tecla en la columna **Binding**. El botón muestra **Press Keys…**.
3. Presione la nueva combinación de teclas. Para cancelar, presione `Esc`.

LeapMux guarda el nuevo atajo de inmediato, para todos los dispositivos de su cuenta. La columna **Source** cambia de “Default” a “Custom”.

{{< screenshot src="preferences-keyboard-shortcuts" alt="La categoría Keyboard Shortcuts de Preferences: una tabla con las columnas Command, Binding y Source" caption="En la columna Binding, haga clic en una tecla para cambiarla, en el × situado junto a ella para quitarla, o en el + para añadir otra tecla." >}}

- **Para añadir una segunda tecla:** Haga clic en el **+** situado después de la última tecla y presione la nueva combinación. El comando conserva sus demás teclas.
- **Cuando un comando tiene dos teclas:** Cada tecla tiene su propio botón. La tecla nueva sustituye solo a aquella en la que hizo clic.
- **Para quitar una tecla:** Haga clic en el **×** situado junto a ella. Las demás teclas del comando se conservan. Un comando sin tecla muestra “Unbound”. Haga clic en ese botón para volver a asignar una tecla al comando.
- **Para volver a los valores iniciales:** Haga clic en **Reset** en la fila. El comando recupera todas sus teclas predeterminadas.
- **Cuando otro comando tiene la combinación:** LeapMux la rechaza y muestra ese comando, pero solo cuando ambos comandos tienen la misma [condición](#limit-a-shortcut-to-one-situation). Cuando las condiciones son distintas, LeapMux acepta la combinación, y la tecla todavía puede ejecutar el otro comando. En ese caso, elija otra combinación.
- **Cuando la combinación no contiene `⌘`, `Ctrl`, `⌥` / `Alt` ni `⇧`:** No funciona mientras el cursor está en un campo de texto. Las teclas de `F1` a `F12` siempre funcionan allí.

## Usar dos teclas en secuencia o definir una condición {#use-two-keys-in-sequence-or-set-a-condition}

La tabla de Preferences registra una sola combinación para cada tecla. Para asignar a un comando una secuencia de dos teclas, o para [limitar un atajo a una situación](#limit-a-shortcut-to-one-situation), defina el ajuste `keybindings` con el [comando `leapmux`](/docs/cli/cli-guide/).

{{< callout type="warning" >}}
`settings set` reemplaza la lista completa de sus atajos personalizados. Ejecute primero `leapmux settings get keybindings --json` y copie todas las entradas que quiera conservar.
{{< /callout >}}

Este ejemplo asigna una secuencia a un comando, añade una segunda tecla a otro comando y quita la tecla de un tercero:

```bash
leapmux settings set keybindings '[
  { "command": "app.toggleHiddenFiles", "key": "F8 $mod+h" },
  { "command": "app.openPreferences", "key": "$mod+Comma" },
  { "command": "app.openPreferences", "key": "F9" },
  { "command": "app.closeActiveTab", "key": "" }
]'
```

- `command` es un ID de la [tabla que aparece más abajo](#command-ids).
- `key` contiene la combinación. `$mod` es Comando en macOS y Ctrl en Windows y Linux. Un espacio separa los dos pasos de una secuencia. Realice el segundo paso antes de que pase un segundo.
- Las entradas de un comando sustituyen todas sus teclas predeterminadas. Escriba una entrada para cada tecla que deba tener el comando, también para una tecla predeterminada que quiera conservar. Una sola entrada con `key` vacío deja el comando sin tecla.

Escriba las letras en minúsculas, y escriba estas teclas por su nombre: `Comma`, `Backslash`, `BracketLeft`, `BracketRight`, `ArrowUp`, `PageUp`, `Numpad0` para un dígito del teclado numérico y `grave` para la tecla situada debajo de `Esc`. La lista puede contener 200 entradas. LeapMux ignora una entrada para `Escape`.

### Limitar un atajo a una situación {#limit-a-shortcut-to-one-situation}

Una entrada puede tener una condición en `when`, como `"when": "activeTabType == \"terminal\" && !dialogOpen"`. Sin `when`, la entrada usa la condición predeterminada de su comando. Puede usar `&&`, `||`, `!`, `==`, `!=` y paréntesis.

| Nombre | Valor |
| --- | --- |
| `activeTabType` | `"agent"`, `"terminal"`, `"browser"`, `"computer"`, `"file"`, `"image"`, `"artifact"`, `"artifact-group"`, `"artifacts"` o `"usage"` |
| `platform` | `"mac"`, `"windows"` o `"linux"` |
| `isDesktop` | Verdadero en LeapMux Desktop |
| `dialogOpen` | Verdadero mientras hay un cuadro de diálogo abierto |
| `sidebarVisible` | Verdadero mientras la barra lateral izquierda está abierta |
| `draftTabActive` | Verdadero mientras la pestaña actual es un lanzador |
| `launcherExpandable` | Verdadero mientras el lanzador puede abrir su vista ampliada |
| `inputFocused` | Verdadero mientras el cursor está en cualquier campo de texto |
| `editorFocused` | Verdadero mientras el cursor está en un editor de Markdown |
| `chatInputFocused` | Verdadero mientras el cursor está en el composer |
| `chatInputEmpty` | Verdadero mientras el composer está vacío |
| `terminalFocused` | Verdadero mientras una terminal tiene el foco |
| `browserFocused` | Verdadero mientras la página de una pestaña de navegador tiene el foco |
| `browserPaneFocused` | Verdadero mientras tiene el foco cualquier parte de una pestaña de navegador, como su barra de herramientas |
| `computerPaneFocused` | Verdadero mientras tiene el foco cualquier parte de una pestaña de Computer, como su barra de herramientas |

### ID de los comandos {#command-ids}

| Grupo | ID |
| --- | --- |
| Aplicación y espacios de trabajo | `app.openPreferences`, `app.openUsage`, `app.commandPalette`, `app.openGlobalSearch`, `app.findInPane`, `app.searchNextResult`, `app.searchPreviousResult`, `app.newWorkspace`, `app.newScratchAgent`, `app.newScratchTerminal`, `app.newAutomation` |
| Pestañas | `app.newAgent`, `app.newTerminal`, `app.configureBrowserTab`, `app.configureComputerTab`, `app.closeActiveTab`, `app.reopenClosedTab`, de `app.switchToTab1` a `app.switchToTab9`, `app.previousTab`, `app.nextTab`, `app.nextAttentionTab`, `app.toggleFloatingTab`, `app.locateActiveTab`, `app.togglePinTab` |
| Navegación | `app.goBack`, `app.goForward`, `app.showNavigationHistory` |
| Lanzador | `app.refreshNewTab`, `app.toggleLauncherFullView` |
| Disposición y vista | `app.splitTileHorizontal`, `app.splitTileVertical`, `app.toggleLeftSidebar`, `app.toggleRightSidebar`, `app.scrollActiveTabPageUp`, `app.scrollActiveTabPageDown` |
| Archivos | `app.refreshDirectoryTree`, `app.toggleHiddenFiles` |
| Chat | `chat.insertEmoji`, `chat.insertUnicode`, `chat.sendMessage`, `chat.advanceInputQueue`, `chat.previousPrompt`, `chat.nextPrompt`, `chat.previousAttention`, `chat.nextAttention`, `chat.nextError`, `chat.toggleOutline`, `chat.navigateBack` |
| Terminal | `terminal.toggleQuake`, `terminal.openQuake`, `terminal.closeQuake`, `terminal.find`, `terminal.sendCtrlK`, `terminal.lineStart`, `terminal.lineEnd`, `terminal.wordLeft`, `terminal.wordRight` |
| Pestañas de navegador | `browser.selectElement` |
| Pestañas de Computer | `computer.selectElement` |
| LeapMux Desktop | `app.openInExternalApp`, `app.zoomInWebview`, `app.zoomOutWebview`, `app.resetWebviewZoom`, `app.openWebInspector`, `app.quit` |

## Si un atajo no hace nada o se ejecuta por accidente {#if-a-shortcut-does-nothing-or-runs-by-accident}

- **Un navegador web se quedó con la tecla.** Consulte [Teclas que se reserva un navegador web](#keys-that-a-web-browser-keeps-for-itself).
- **Presionó `AltGr`.** `AltGr` escribe un carácter, como `€`, por lo que LeapMux no ejecuta ningún atajo con esa tecla. Para un atajo con `Ctrl+Alt`, presione `Ctrl` y la tecla `Alt` izquierda.
- **Hay un método de entrada activo.** LeapMux no ejecuta ningún atajo mientras usted compone texto en chino, japonés, coreano u otro idioma. El `Enter` que confirma el texto no envía el mensaje.

Los atajos con una letra o un dígito usan la posición de la tecla, por lo que permanecen en el mismo lugar en todas las distribuciones de teclado. LeapMux muestra la letra que un teclado de Estados Unidos tiene en esa posición. En un teclado francés, por ejemplo, la tecla `A` se muestra como `Q`.

## Páginas relacionadas {#related}

- [Preferencias](/docs/preferences/settings/) enumera todos los demás ajustes.
- [Poner en cola y programar mensajes, y reorientar al agente](/docs/agents/input-queue/) explica qué ocurre con un mensaje mientras el agente trabaja.
- [Terminales](/docs/workspace/terminals/) explica la terminal Quake.
