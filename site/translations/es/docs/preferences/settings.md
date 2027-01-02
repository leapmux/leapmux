---
title: "Preferencias"
description: "Qué hace cada ajuste de Preferences en LeapMux, cuál es su valor predeterminado y si se aplica a su cuenta o a un solo dispositivo."
type: docs
weight: 1
llms_full: false
source_blob: d190881af9ae5bc51b4157605944137067cecacd
---

**Preferences** contiene todos los ajustes personales de LeapMux. Esta página explica cómo cambiar un ajuste y después enumera cada uno con su valor predeterminado.

## Abrir Preferences y encontrar un ajuste {#open-preferences-and-find-a-setting}

1. Presione `⌘,` / `Ctrl+,`. También puede hacer clic en el botón **Menu** (☰), en la parte superior izquierda, y seleccionar **Preferences…**.
2. Seleccione una categoría a la izquierda. Para buscar en todas las categorías, presione `/` y escriba una palabra, como `font`.
3. Cambie el ajuste. LeapMux aplica el cambio de inmediato. Un formulario con su propio botón, como **Save Profile**, espera hasta que haga clic en ese botón.

{{< screenshot src="preferences-dialog" alt="La pestaña Preferences con el cuadro de búsqueda y la lista de categorías a la izquierda, y los ajustes de Appearance a la derecha. Cada ajuste tiene un menú Account default junto a su nombre." caption="El menú situado junto a cada ajuste muestra dónde se aplica el valor." >}}

La pestaña **Preferences** pertenece a la ventana actual. Sigue disponible aunque no haya ningún Worker conectado. Haga clic en **Maximize Preferences** para ocupar toda la ventana. A continuación, haga clic en **Show Beside Workspace** para ver el efecto de un ajuste junto a su trabajo. En un teléfono, Preferences ocupa toda la pantalla.

## Usar un mismo valor en todas partes u otro valor en este dispositivo {#use-one-value-everywhere-or-another-value-on-this-device}

LeapMux almacena la mayoría de los ajustes en uno de dos lugares. Las tablas siguientes muestran el lugar en la columna “Se aplica a”.

- **Cuenta:** LeapMux guarda el valor en su cuenta. Se aplica en todos los navegadores y en todas las aplicaciones de escritorio donde inicia sesión.
- **Este dispositivo:** LeapMux guarda el valor en este navegador o en esta instalación de LeapMux Desktop. Ningún otro dispositivo lo ve.

Los dos últimos ajustes de la sección [Uso (Usage)](#usage) son una excepción. LeapMux los almacena en sus máquinas, aunque Preferences muestra **This device** junto a ellos.

También puede dar a un ajuste de la cuenta un valor distinto en un solo dispositivo:

1. Haga clic en **Account default** junto al ajuste.
2. Seleccione **Override on This Device**.
3. Cambie el valor.

El ajuste muestra ahora **Overridden on this device**. Para volver a usar el valor de su cuenta, haga clic en **Reset** debajo del ajuste.

Las categorías **Account**, **Apps**, **Agents**, **Memory** y **Keyboard Shortcuts** siempre se aplican a toda la cuenta. No puede darles otro valor en un solo dispositivo.

Cuando elimina los datos de sitios de un navegador, también elimina los valores de ese dispositivo. Los valores de su cuenta se conservan.

## Cuenta y aplicaciones (Account, Apps) {#account-and-apps}

**Account** contiene su perfil, su dirección de correo electrónico, su contraseña y sus llaves de acceso. **Apps** enumera los programas que pueden usar su cuenta. La página [Cuenta y aplicaciones conectadas](/docs/preferences/account/) explica ambas categorías.

## Apariencia (Appearance) {#appearance}

| Ajuste | Se aplica a | Valor predeterminado | Qué hace |
| --- | --- | --- | --- |
| **Theme** | Cuenta | **Default**, **System** | Define los colores de la aplicación, y si es clara, oscura o sigue la configuración de su sistema. |
| **Terminal theme** | Cuenta | **Default (Dimidium)**, **Dark** | Define los colores de las terminales. **Match UI** sigue el tema de la aplicación. |
| **Syntax theme** | Cuenta | **Match UI** | Define los colores del código en los chats, los diffs y los archivos. |
| **Diff view** | Cuenta | **Unified** | Muestra un diff en una columna (**Unified**) o en dos columnas (**Side by side**), en un chat y en una pestaña de archivo que usted abra. Una pestaña de archivo que ya está abierta mantiene su disposición. |
| **Compact indentation** | Cuenta | Desactivado | Reduce de 16 a 8 píxeles la sangría de cada nivel de los árboles de las barras laterales, para que los títulos largos tengan más espacio. |
| **Custom UI fonts** | Cuenta | Desactivado | Usa las fuentes que usted elija para la aplicación. |
| **UI font stack** | Cuenta | Vacío | Enumera esas fuentes. Aparece cuando **Custom UI fonts** está activado. |
| **Custom monospace fonts** | Cuenta | Desactivado | Usa las fuentes que usted elija para las terminales y el código. |
| **Monospace font stack** | Cuenta | Vacío | Enumera esas fuentes. Aparece cuando **Custom monospace fonts** está activado. |

LeapMux usa la primera fuente de una lista que esté disponible en su dispositivo. Arrastre una fuente para cambiar su posición en la lista, y haga doble clic en una fuente para editar su nombre. Una lista puede contener 32 fuentes.

Después de sus fuentes monoespaciadas, LeapMux prueba su fuente incorporada **Hack NF**. Por eso, los iconos de una Nerd Font se muestran correctamente sin ninguna configuración.

## Notificaciones (Notifications) {#notifications}

| Ajuste | Se aplica a | Valor predeterminado | Qué hace |
| --- | --- | --- | --- |
| **Turn-end sound** | Cuenta | **Ding dong** | Reproduce un sonido cuando un agente termina un turno, espera su respuesta o finaliza su ejecución. |
| **Turn-end volume** | Cuenta | 100 % | Define el volumen de ese sonido. |
| **Desktop notifications** | Este dispositivo | Desactivado | Muestra notificaciones de su sistema operativo. LeapMux pide el permiso cuando activa este ajuste. |
| **Web Push** | Este dispositivo (por Worker) | Desactivado | Envía notificaciones push cifradas del navegador directamente desde cada Worker suscrito mientras LeapMux está cerrado. |
| **Messaging channels** | Cuenta | Ninguno | Conecta bots de Slack, Discord o Telegram para recibir alertas y responder de forma remota a solicitudes de aprobación y preguntas que no pidan un secreto. |

LeapMux no siempre reproduce el sonido:

- Lo reproduce solo la ventana que usó por última vez. Sus demás dispositivos permanecen en silencio.
- LeapMux lo reproduce como máximo una vez por minuto.
- Un turno en el que el agente no usó ninguna herramienta no produce ningún sonido. Un subagente o una pestaña silenciada no producen ningún sonido. Una pestaña delegada no produce ningún sonido al final de un turno, y suena solo cuando una pregunta pendiente o una solicitud de aprobación se deriva a usted porque la pestaña padre se detiene o permanece inactiva (consulte [Notificaciones de pestañas](/docs/workspace/tabs/#tab-notifications)).

Con **Desktop notifications** activado, dos elementos muestran una notificación:

- Una alerta de terminal (OSC 9, 777 o 99) muestra una cuando esa terminal no está en pantalla y su modo de notificación es **Normal**. La campana de una terminal no muestra ninguna.
- El comando `leapmux notify` muestra una mientras la ventana de LeapMux está oculta, a menos que la pestaña desde la que se envía esté en **Muted**.

Con **Desktop notifications** desactivado, LeapMux muestra estos mensajes en su propia ventana.

Con **Web Push** activado para un Worker, ese Worker envía notificaciones push cifradas según RFC 8291 directamente al servicio push de su navegador cada vez que hay una solicitud de aprobación o una pregunta, falla una automatización, se produce un error de turno o se ejecuta `leapmux notify`, incluso cuando LeapMux está cerrado en ese dispositivo. Hacer clic en una notificación push abre o pone en primer plano la pestaña exacta de LeapMux. Suscríbase o cancele la suscripción por Worker en **Preferences → Notifications**, o administre las suscripciones con `leapmux notification push list`, `test` y `remove`.

Con **Messaging channels**, sus Workers comparten la configuración sellada de canales en toda su cuenta. Haga clic en **Add Channel…** para conectar Slack (Socket Mode con tokens `xoxb-` y `xapp-`), Discord (token de bot de Gateway) o Telegram (token de bot con long polling e ID de chat), elija qué eventos se envían al canal y enumere los ID de usuario de la plataforma autorizados para aprobar o denegar solicitudes de aprobación. Un solo Worker en línea mantiene la concesión de escucha activa del Hub para cada canal a la vez: usa su **Preferred listener Worker** opcional cuando está en línea y realiza la conmutación por error automáticamente cuando ese Worker se desconecta. Las solicitudes que piden un secreto envían solo un enlace, sin botones de aprobación ni denegación. Administre los canales en la aplicación o con `leapmux notification channel list`, `create`, `update`, `test` y `delete`.

{{< screenshot src="preferences-notifications" alt="El panel Notifications de Preferences, que muestra Turn-end sound, Desktop notifications, las suscripciones de Web Push por Worker y Messaging channels para toda la cuenta" caption="Configure las suscripciones de Web Push por Worker y los canales de mensajería de Slack, Discord o Telegram para toda la cuenta." >}}

## Chat y composer (Chat & Composer) {#chat--composer}

El composer es el campo de mensaje situado debajo de un chat.

| Ajuste | Se aplica a | Valor predeterminado | Qué hace |
| --- | --- | --- | --- |
| **Expand agent thoughts** | Cuenta | Activado | Muestra desplegado el razonamiento de un agente, en lugar de contraído. |
| **Show hidden messages** | Cuenta | Desactivado | Muestra los mensajes internos que LeapMux normalmente oculta. |
| **Enter key behavior** | Este dispositivo | `⌘Enter` / `Ctrl+Enter` envía | Elige la tecla que envía un mensaje. |
| **Send and steer** | Cuenta | Activado | Envía un mensaje al turno en curso, en lugar de a la cola. |
| **Composer status bar** | Cuenta | Activado | Muestra la rama, el modelo, el nivel de esfuerzo y el modo debajo del composer. |

La página [Atajos de teclado](/docs/preferences/keyboard-shortcuts/#send-a-message) muestra qué hace cada tecla con cada opción.

También puede cambiar estos ajustes en el lugar donde los usa:

- **Expand Agent Thoughts** y **Show Hidden Messages** están en la barra de pestañas. Haga clic en la flecha (**More Options**) situada junto a los botones de pestaña nueva y busque en **Advanced**.
- Los otros tres están en el menú **+** del composer. Allí, **Enter key behavior** es **Send with ⌘⏎** en macOS y **Send with Ctrl+⏎** en Windows y Linux, y **Composer status bar** es **Show Status Bar**.

## Agentes (Agents) {#agents}

Esta categoría define el agente, el modelo, el nivel de esfuerzo y los permisos predeterminados para agentes nuevos y comprueba si cada agente de programación puede iniciarse en sus máquinas.

{{< screenshot src="preferences-agents" alt="El panel Agents de Preferences, que muestra Launch defaults arriba con filas para New agent tabs, Agents that an agent opens y New automations, seguido de Agents on your Workers con una máquina en línea y una máquina sin conexión" caption="Configure los valores predeterminados de inicio arriba y despliegue una máquina en línea abajo para comprobar sus agentes instalados." >}}

### Valores predeterminados de inicio {#launch-defaults}

**Launch defaults** define el agente, el modelo, el nivel de esfuerzo y los permisos iniciales para agentes nuevos en todas sus máquinas. Sus máquinas guardan estos valores en el almacenamiento compartido de la cuenta, así que una máquina debe estar en línea para cambiarlos. Consulte [Valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults).

| Ajuste | Valor predeterminado | Qué hace |
| --- | --- | --- |
| **New agent tabs** | Permisos **Smart** | Define el agente, el modelo, el nivel de esfuerzo y los permisos predeterminados para los agentes que usted abre desde el lanzador o con `leapmux agent open`. |
| **Agents that an agent opens** | Permisos **Smart** | Define los valores predeterminados para los agentes hijos y los revisores que abre otro agente. |
| **New automations** | Permisos **Smart** | Rellena de antemano el agente, el modelo, el nivel de esfuerzo y los permisos en el formulario **New Automation**. Las automatizaciones existentes no cambian. |

Cada fila ofrece un selector opcional de agente y modelo, un control opcional de nivel de esfuerzo (habilitado una vez elegido un agente) y permisos **Agent’s Default**, **Smart** o **Bypass**. Cuando dos o más máquinas están en línea, **Models from** le permite inspeccionar modelos de otra máquina. Los programas sin modo **Smart** se inician en su modo predeterminado propio cuando se selecciona **Smart**.

### Agentes en sus Workers {#agents-on-your-workers}

- Despliegue una máquina en línea para comprobar sus agentes instalados, o haga clic en **Check All** para comprobar todas las máquinas en línea.
- Cada fila de agente muestra su estado de disponibilidad, su versión, el alias del shell o las rutas de los ejecutables, el estado de inicio de sesión, las variables de entorno relevantes, los modelos disponibles y una indicación cuando algo lo bloquea.
- Si un agente requiere que inicie sesión, haga clic en **Run in Terminal** junto al comando del agente para abrir el programa en ese Worker. La terminal se abre en una ventana flotante junto a Preferencias y el estado se vuelve a comprobar automáticamente cuando termina el comando.
- Haga clic en **Check Again** en una máquina o en un solo agente para volver a ejecutar la comprobación, o en **Copy Report** para copiar un informe con los datos sensibles ocultos y sin el nombre de la máquina.

Una comprobación inicia el programa de cada agente y vuelve a detenerlo sin enviar ningún mensaje a un modelo. Una comprobación de Hermes puede iniciar su gateway, que después permanece en ejecución.

## Memoria (Memory) {#memory}

Estos ajustes controlan la [memoria compartida](/docs/workspace/shared-memory/) de sus agentes. Se guardan en sus máquinas, así que una de ellas debe estar en línea para que usted pueda cambiarlos. Se aplican a toda la cuenta.

| Ajuste | Valor predeterminado | Qué hace |
| --- | --- | --- |
| **Shared memory** | Desactivado | Proporciona una misma memoria a los agentes en LeapMux. Mientras está activado, Claude Code, Codex y Muse Code se inician en LeapMux sin sus propias memorias. |
| **Agent memories** | | Importa las notas que los programas de los agentes guardan en sus máquinas, o un archivo exportado. |
| **Where LeapMux keeps it** | | Muestra cada máquina e indica si su copia está al día. |
| **Entries** | | Abre la memoria. |

## Búsqueda (Search) {#search}

Estos controles gestionan los [índices de búsqueda](/docs/workspace/search/) locales en cada uno de sus Workers. Cada Worker almacena sus propios archivos de índice descartables y aplica sus propias cuotas.

| Control | Valor predeterminado | Qué hace |
| --- | --- | --- |
| **Docs (MiB)** | 512 MiB | Define el límite máximo de disco para chats y artefactos indexados en ese Worker. |
| **Code (MiB)** | 1024 MiB | Define el límite máximo de disco para las raíces de código de espacios de trabajo indexadas en ese Worker. |
| **Save Quotas** | | Aplica los límites de disco actualizados en ese Worker. |
| **Pause Indexing** / **Resume Indexing** | En ejecución | Pausa o reanuda la indexación en segundo plano en ese Worker. Las eliminaciones siguen borrando datos del índice mientras la indexación está en pausa. |
| **Rebuild Index** | | Reconstruye los índices de documentos y de código del Worker a partir de los datos de origen. |
| **Forget** | | Quita una raíz de código indexada y elimina sus entradas de código en caché en ese Worker. |
| **Clear Search Data…** | | Pide confirmación y, a continuación, elimina todos los datos de búsqueda indexados en ese Worker. |

## Herramientas de desarrollo (Developer Tools) {#developer-tools}

Esta categoría instala dos cosas en cada una de sus máquinas:

- **Terminal:** el comando `leapmux` y el autocompletado del shell, para sus propias terminales. Las terminales de LeapMux tienen el comando sin necesidad de este interruptor.
- **Coding agents:** las [Agent Skills](/docs/cli/agent-skills/), que enseñan a sus agentes a usar LeapMux. Funcionan en las pestañas de LeapMux y en sus propias terminales.

El interruptor **Show setup reminders** está activado de forma predeterminada para su cuenta. LeapMux muestra un aviso cuando hay que instalar o reparar las herramientas en una máquina conectada. Haga clic en × en el aviso para pausar o desactivar los recordatorios.

Cuando selecciona **Review…** o confirma que quiere descartar el aviso, este se cierra también en los demás navegadores y aplicaciones de escritorio conectados a la misma cuenta. Los ajustes propios de esos dispositivos no cambian. Al iniciar una nueva sesión, LeapMux vuelve a comprobar si hay recordatorios.

- **Remind Me Later** oculta el aviso en este dispositivo durante 24 horas, incluso si vuelve a cargar la página o reinicia la aplicación. El interruptor no cambia de estado.
- **Turn Off on This Device** afecta solo a este dispositivo.
- **Turn Off for Account** cambia el valor predeterminado de la cuenta y elimina el ajuste específico de este dispositivo. Los demás dispositivos mantienen sus ajustes propios para los recordatorios.

Si desactiva los recordatorios, vuelva a activar **Show setup reminders** para recibirlos de nuevo.

Despliegue los detalles de un Worker conectado y haga clic en **Run in Terminal** junto a `leapmux setup` para revisar los cambios en esa máquina. La terminal se abre en una ventana flotante junto a Preferencias y el estado se vuelve a comprobar automáticamente cuando termina el comando.

Un punto junto a **Developer Tools** significa que algo en una máquina necesita una reparación. Abra la categoría para verlo. La página [Configurar las herramientas de desarrollo](/docs/cli/developer-tools/) explica la instalación y las reparaciones.

## Terminal {#terminal}

| Ajuste | Se aplica a | Valor predeterminado | Qué hace |
| --- | --- | --- | --- |
| **Terminal font size** | Cuenta | 14 px | Define el tamaño del texto de todas las terminales, de 6 a 100 px. |
| **Terminal background opacity** | Cuenta | 0,9 | Define cuánto cubre el fondo, de 0,05 a 1. El texto permanece opaco. |
| **See-through terminals** | Cuenta | Activado | Muestra, a través de las pestañas de terminal, las ventanas y el fondo de escritorio que hay detrás de LeapMux. Solo en LeapMux Desktop. |
| **Quake terminal position** | Cuenta | **Top** | Define el borde desde el que se abre la terminal Quake. |
| **Quake terminal size** | Cuenta | 65 % | Define qué parte de la zona central cubre la terminal Quake, del 20 % al 100 %. |
| **Quake terminal animation** | Cuenta | 200 ms | Define cuánto tarda en abrirse o cerrarse, de 0 a 2000 ms. |
| **Terminal renderer** | Este dispositivo | **Auto** | Elige cómo dibuja la aplicación el texto de las terminales: con el procesador gráfico (**WebGL**) o como texto de la página (**DOM**). |

Cuando **See-through terminals** está activado, **Terminal background opacity** define cuánto se ve a través de una pestaña de terminal. Reduzca el valor para ver más, o establézcalo en 1 para que el fondo sea opaco. Los colores de fondo que un programa aplica a su propio texto, como en una línea de estado o en un diff, permanecen opacos. Un navegador web no puede mostrar lo que hay detrás de su ventana, así que el ajuste aparece solo en LeapMux Desktop. En Linux, aparece con Wayland. Con X11, aparece solo si un gestor de composición ya está en ejecución al iniciar LeapMux Desktop. Un gestor de composición es el programa que combina las ventanas en una sola imagen.

La [terminal Quake](/docs/workspace/terminals/) es el shell que se abre y se cierra sobre cualquier pestaña con ``⌃` `` / ``Ctrl+` ``. Se abre sin animación cuando su sistema tiene activada la reducción de movimiento.

**Auto** usa WebGL, excepto en LeapMux Desktop en Linux, donde usa DOM. Un cambio se aplica a una terminal cuando esta se abre, así que recargue la página para cambiar las terminales abiertas.

## Escritorio (Desktop) {#desktop}

Esta categoría aparece solo en LeapMux Desktop.

| Ajuste | Se aplica a | Valor predeterminado | Qué hace |
| --- | --- | --- | --- |
| **Menu bar icon** (macOS), **Tray icon** (Windows y Linux) | Cuenta | Desactivado | Muestra un icono y mantiene LeapMux disponible cuando no hay ninguna ventana abierta. |
| **When you close the window** | Cuenta | **Hide to the menu bar** o **Hide to the tray** | Oculta la ventana o cierra LeapMux por completo. Aparece cuando el icono está activado. |
| **When you minimize the window** | Cuenta | **Keep in the Dock** o **Keep in the taskbar** | Elige adónde va la ventana. Aparece cuando el icono está activado. |
| **Start at login** | Cuenta | Desactivado | Inicia LeapMux cuando usted inicia sesión en el equipo. |
| **Window at login** | Cuenta | **Show the window** | Muestra u oculta la ventana en ese inicio. Sin el icono, una ventana oculta se inicia minimizada. Aparece cuando **Start at login** está activado. |
| **Run local Worker on this device** | Este dispositivo | Desactivado | Ejecuta agentes y terminales en este equipo mientras usa un Hub remoto. Aparece solo en modo Distributed. |
| **Let agents on your other machines use this computer** | Este dispositivo | Activado | Deja que los agentes y las terminales de sus otras máquinas usen el Worker local de este equipo. Aparece solo en modo Distributed. |
| **Interactive SSH authentication** | Este dispositivo | Activado | Permite que LeapMux pida frases de contraseña, contraseñas y llaves de seguridad. |

{{< callout type="warning" >}}
Mientras el icono está desactivado, LeapMux se cierra por completo al cerrar la ventana. En ese caso, se detienen los agentes y las terminales que LeapMux Desktop ejecuta en este equipo. Consulte [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/).
{{< /callout >}}

### Ejecutar agentes en este equipo mientras usa un Hub remoto {#run-agents-on-this-computer-while-you-use-a-remote-hub}

Un Worker es el programa que ejecuta sus agentes y terminales en una máquina. En modo Distributed, LeapMux Desktop se conecta a un Hub en otra máquina y no ejecuta ningún agente por sí mismo. Para usar también este equipo:

1. Abra **Preferences → Desktop**.
2. Active **Run local Worker on this device**. Es posible que LeapMux le pida primero que [demuestre su identidad](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).
3. En macOS, si el Worker local necesita acceder a carpetas protegidas, haga clic en **Open Settings** y [conceda acceso total al disco (Full Disk Access)](/docs/getting-started/operating-system-permissions/#full-disk-access) a **LeapMux Desktop**. Después, salga de LeapMux Desktop y ábralo de nuevo.

El estado situado junto al interruptor muestra cuándo está conectado el Worker. En ese momento, este equipo aparece en la sección **Workers** de la barra lateral.

El Worker local se detiene cuando usted desactiva el interruptor, cierra la sesión de LeapMux, cambia de modo o sale de LeapMux Desktop. Cuando un agente o una terminal siguen trabajando, o cuando un [chat paralelo](/docs/agents/side-chats/) todavía está respondiendo, LeapMux pregunta antes. **Stop Worker…**, en el menú del Worker, también desactiva el interruptor.

Mientras el Worker local está en ejecución, los agentes y las terminales de sus otras máquinas también pueden usar este equipo. Pueden leer los archivos que usted tiene en él, abrir terminales e iniciar agentes. Para rechazar este acceso, desactive **Let agents on your other machines use this computer**. El cambio se aplica de inmediato, y los agentes de este equipo siguen en ejecución. También puede cambiar este ajuste antes de activar el Worker local. La sección [Rechazar el acceso desde sus otros Workers](/docs/self-hosting/managing-workers/#refuse-your-other-workers) enumera lo que el ajuste no impide.

### Elegir cuánto tiempo mantiene LeapMux desbloqueada una clave SSH {#choose-how-long-leapmux-keeps-an-ssh-key-unlocked}

Estos ajustes pertenecen a **Interactive SSH authentication**. Se aplican cuando [añade una máquina por SSH](/docs/machines/ssh-hosts/) desde este equipo.

| Ajuste | Se aplica a | Valor predeterminado | Qué hace |
| --- | --- | --- | --- |
| **Idle timeout** | Este dispositivo | 4 horas | Bloquea una clave que ninguna máquina conectada ha usado durante este tiempo. Puede elegir 15 minutos, 1 hora, 4 horas o hasta que salga de LeapMux. |
| **Maximum key lifetime** | Este dispositivo | 12 horas | Bloquea una clave después de este tiempo, aunque una máquina la esté usando. Puede elegir 4, 8 o 12 horas, o hasta que salga de LeapMux. |
| **Lock on sleep or screen lock** | Este dispositivo | Desactivado | Bloquea todas las claves cuando el equipo se suspende o se bloquea su pantalla. |

Las mismas reglas se aplican a una contraseña que usted escribió. Una máquina conectada permanece conectada cuando se bloquea su clave, y LeapMux vuelve a preguntar en la siguiente conexión.

**Lock Now** bloquea todas las claves de inmediato. No elimina una contraseña que usted guardó en el almacén de contraseñas de su sistema operativo.

Los cuadros de diálogo en los que LeapMux pide una frase de contraseña o una contraseña necesitan OpenSSH 8.5 o posterior. **Diagnostics** muestra la versión que encontró LeapMux.

## Archivos y aplicaciones (Files & Applications) {#files--applications}

| Ajuste | Se aplica a | Valor predeterminado | Qué hace |
| --- | --- | --- | --- |
| **Preferred application** | Este dispositivo | Vacío | Define el editor o el administrador de archivos que abre sus carpetas. Solo en LeapMux Desktop. |
| **Reveal after download** | Este dispositivo | Activado | Muestra un archivo descargado en su administrador de archivos. Solo en LeapMux Desktop. |
| **Hidden files in directory picker** | Cuenta | Activado | Muestra los archivos cuyo nombre empieza por un punto cuando usted elige una carpeta. |
| **Confirm before opening untrusted links** | Cuenta | Activado | Pregunta antes de abrir enlaces cuyo texto no coincide con la dirección o que usan `http` sin cifrar. Los esquemas distintos de `http(s)` siguen bloqueados. |
| **Trusted link domains** | Cuenta | Dominios habituales de desarrollo | Abre directamente sin preguntar los enlaces `https` a los dominios de la lista. Los comodines (`*.example.com`) coinciden solo con subdominios. Use **Reset to Defaults** para restaurar la lista inicial o **Clear List** para preguntar en cada enlace no confiable. |

### Abrir una carpeta en su editor {#open-a-folder-in-your-editor}

1. Haga clic en **Open In…** en la barra de título.
2. Seleccione una aplicación. LeapMux abre en ella la carpeta de la pestaña actual y recuerda su elección como **Preferred application**.

A partir de ahora, el botón muestra el nombre de esa aplicación. Haga clic en él, o presione `⇧⌘E` / `Ctrl+Shift+E`, para abrir la carpeta de la pestaña actual.

- Para usar otra aplicación, haga clic en la flecha situada junto al botón y seleccione una.
- Después de instalar una aplicación, haga clic en **Refresh App List** en el mismo menú.
- Si presiona el atajo antes de elegir una aplicación, LeapMux usa el primer editor que encuentra.
- El campo **Preferred application** acepta un ID, como `vscode`.

La pestaña debe ejecutarse en este equipo. LeapMux Desktop no puede abrir una carpeta de otra máquina.

## Uso (Usage) {#usage}

Estos ajustes controlan la sección **Usage** de la barra lateral y la pestaña Usage. La página [Uso y límites](/docs/agents/usage/) explica los números.

| Ajuste | Se aplica a | Valor predeterminado | Qué hace |
| --- | --- | --- | --- |
| **Usage section in the sidebar** | Este dispositivo | Activado | Muestra la sección **Usage** en la barra lateral. |
| **Quota pace mode** | Este dispositivo | **Workday (Mon–Fri)** | Compara su uso de un límite con un ritmo uniforme en los días laborables o en todos los días. |
| **Redact account identifiers** | Este dispositivo | Desactivado | Oculta las direcciones de correo electrónico, las organizaciones y los nombres de las carpetas en las vistas de uso y en las exportaciones. |
| **Worker history retention & local CLI scanning** | Una máquina | 92 días, sin análisis | Define cuánto tiempo conserva una máquina su historial de uso y qué historiales de agentes lee. |
| **Model pricing overrides** | Sus máquinas en línea | Ninguno | Define su propio precio para un modelo, en USD por millón de tokens, o usa el precio de otro modelo. |

Para cambiar los ajustes del historial de una máquina:

1. Seleccione la máquina.
2. Escriba el número de días. `0` conserva el historial sin límite.
3. Seleccione los agentes cuyo historial propio puede leer LeapMux. Así, LeapMux cuenta también el trabajo que usted hizo fuera de LeapMux.
4. Haga clic en **Save Worker**. Para usar los mismos valores en todas partes, haga clic en **Apply to All Online Workers** en su lugar.

Una máquina sin conexión no recibe el cambio. LeapMux le indica qué máquinas omitió.

## Atajos de teclado (Keyboard Shortcuts) {#keyboard-shortcuts}

Esta categoría cambia las teclas de los comandos de LeapMux. Consulte [Atajos de teclado](/docs/preferences/keyboard-shortcuts/) para ver los valores predeterminados y los pasos.

## Opciones avanzadas (Advanced) {#advanced}

| Ajuste | Se aplica a | Valor predeterminado | Qué hace |
| --- | --- | --- | --- |
| **Debug logging** | Cuenta | Desactivado | Escribe mensajes detallados en la consola del navegador o de LeapMux Desktop. |
| **When you log out** | Este dispositivo | **Ask** | Cuando usted cierra sesión, conserva o elimina los datos de su cuenta en este dispositivo, como los mensajes no enviados y las pestañas cerradas, o le pregunta cada vez. |
| **Trusted Worker keys** | Este dispositivo | Vacío | Enumera las máquinas en cuyas claves confía este dispositivo, con el valor SHA-256 de cada clave. |
| **Reset all browser overrides** | Este dispositivo | Ninguno | Elimina los valores propios de este dispositivo y devuelve los ajustes de este navegador o de esta aplicación a sus valores predeterminados. |

**When you log out** aparece solo donde usted inicia sesión, por lo que no aparece en LeapMux Desktop en modo Solo. La casilla **Don't ask again** del cuadro de diálogo **Log Out** también cambia este ajuste. La página [Cifrado y datos](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out) enumera lo que LeapMux elimina y lo que se conserva.

Elimine una clave de **Trusted Worker keys** solo cuando sepa por qué cambió. Consulte [Sus máquinas (Workers)](/docs/machines/workers/).

**Reset Overrides** no cambia estos valores:

- Los valores de su cuenta
- Sus claves de confianza
- **Run local Worker on this device**, **Let agents on your other machines use this computer** e **Interactive SSH authentication** en LeapMux Desktop
- Los valores que LeapMux almacena en sus máquinas

## Administración (Administration) {#administration}

Las categorías de **Administration** cambian el Hub, que es la parte de servidor de LeapMux, para todos sus usuarios. Solo un administrador las ve.

- **LeapMux Desktop en modo Solo:** Usted es el administrador, y las categorías siempre están desbloqueadas.
- **Un navegador web o un Hub en otra máquina:** Haga clic en **Unlock Administration…** y confirme su identidad. LeapMux vuelve a bloquear las categorías cuando termina esa confirmación. Con `leapmux up`, usted es el administrador.

La categoría que necesita depende de su tarea:

- Para abrir LeapMux en su teléfono, necesita solo **Network Access**. Consulte [Usar un teléfono u otro equipo](/docs/machines/phone-and-other-devices/).
- Para todas las demás categorías, consulte [Configuración](/docs/self-hosting/configuration/).

## Cambiar un ajuste desde un script {#change-a-setting-from-a-script}

`leapmux settings list` muestra los ajustes de su cuenta. `leapmux settings set <key> <value>` cambia uno. La [referencia de comandos](/docs/reference/commands/auth-and-session/) enumera estos comandos. Un ajuste que se aplica a este dispositivo no tiene ningún comando.
