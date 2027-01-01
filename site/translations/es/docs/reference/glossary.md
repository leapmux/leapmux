---
title: "Glosario"
description: "Qué significan los términos de LeapMux y su documentación, de agente a worktree. Cada entrada ofrece una definición breve y enlaza a la página que la amplía."
type: docs
weight: 6
source_blob: 77e500fe005979cffe5ae28f3ea00e374b21d50b
---

Esta página define los términos que usan LeapMux y su documentación. Cada entrada enlaza a la página con los detalles.

## A {#a}

### Active client (cliente activo) {#active-client}

La ventana o la pestaña del navegador que usó por última vez, una sola entre todos sus dispositivos. Solo el cliente activo reproduce el sonido cuando un agente termina un turno. Consulte [Oír un sonido cuando termina un turno](/docs/workspace/attention/#hear-when-a-turn-ends).

### Agent (agente) {#agent}

Un programa que escribe código y ejecuta comandos por usted, como Claude Code o Codex. LeapMux ejecuta {{< agent-provider-count >}} agentes diferentes, cada uno en su propia pestaña de agente, y usa el comando que usted instaló en la máquina. Consulte [Chatear con un agente](/docs/agents/chat/).

### Agent Skill {#agent-skill}

Un archivo de instrucciones que enseña a un agente una tarea, como la forma de repartir el trabajo entre varios agentes. LeapMux incluye un conjunto de Agent Skills. Consulte [Agent Skills](/docs/cli/agent-skills/).

### App (aplicación) {#app}

Un programa que solicita acceso a su cuenta de LeapMux, como el comando `leapmux` o una herramienta que escribió usted. Usted concede o deniega sus permisos en una [página de consentimiento](#consent-page). Consulte [Cuenta y aplicaciones conectadas](/docs/preferences/account/).

### App registration (registro de una aplicación) {#app-registration}

La entrada de un Hub que describe una [aplicación](#app): su nombre, las direcciones a las que puede volver y los permisos que puede solicitar. Una aplicación propia es visible solo para usted, y una aplicación para todo el Hub, registrada por un administrador, es visible para todos los usuarios. Consulte [Autorización de aplicaciones](/docs/self-hosting/app-authorization/).

### Approval prompt (solicitud de aprobación) {#approval-prompt}

El mensaje situado encima del composer en el que un agente pregunta si puede hacer algo, como ejecutar un comando. El agente espera hasta que usted responda. Consulte [Permisos y aprobaciones](/docs/agents/permissions/#answer-an-approval-prompt).

### Artifact (artefacto) {#artifact}

Un documento que un agente o un script guarda en LeapMux, como un informe, un diagrama, una tabla, una imagen o una página web. Cada cambio crea una versión nueva. Consulte [Artefactos](/docs/workspace/artifacts/).

### Artifact group (grupo de artefactos) {#artifact-group}

Una carpeta de [artefactos](#artifact) relacionados, como las capturas de pantalla y el informe de una ejecución de pruebas. Puede contener subgrupos, y cada artefacto en su interior conserva sus propias versiones. Consulte [Grupos de artefactos](/docs/workspace/artifact-groups/).

### Automation (automatización) {#automation}

Una tarea periódica en uno de sus Workers que inicia un agente de programación según una programación horaria o cuando falla un comando de comprobación. Cada automatización tiene su propio espacio de trabajo y mantiene una lista de sus ejecuciones. Consulte [Automatizaciones](/docs/automations/).

## B {#b}

### Branch prefix (prefijo de la rama) {#branch-prefix}

El inicio fijo de los nombres de rama que genera una [automatización](#automation) para cada ejecución cuando se usa **Create New Worktree** o **Create New Branch**, como `automation/ci`. Consulte [Crear una automatización](/docs/automations/create-an-automation/).

### Browser tab (pestaña de navegador) {#browser-tab}

Una pestaña que muestra una página web. El navegador se ejecuta en una de sus máquinas, por lo que la página puede proceder del `localhost` de esa máquina, y tanto usted como un agente pueden usarla. Consulte [Pestañas de navegador](/docs/workspace/browser/).

## C {#c}

### Channel (canal) {#channel}

La conexión cifrada entre su aplicación y un Worker. El Hub retransmite sus datos, pero no puede leerlos. Consulte [Criptografía](/docs/security/cryptography/).

### Checkout {#checkout}

Un directorio con una copia de trabajo de un repositorio de Git. Es el checkout principal, creado con `git clone`, o un [worktree](#worktree) vinculado. Consulte [Worktrees y ramas](/docs/workspace/worktrees-and-branches/).

### Child tab (pestaña hija) {#child-tab}

Una pestaña que pertenece a otra pestaña, por ejemplo, un segundo agente que abrió el primero. La barra lateral la muestra debajo de su pestaña padre, y al cerrar la pestaña padre también se cierra la pestaña hija. Consulte [Abrir una pestaña](/docs/workspace/open-a-tab/#open-a-child-tab).

### Composer {#composer}

El campo de mensaje situado debajo de un chat, con su menú **+**, su botón **Send** y la barra de estado. Consulte [Chatear con un agente](/docs/agents/chat/).

### Condition (condición) {#condition}

Un comando de shell **Only if** opcional en una [automatización](#automation) que se ejecuta antes de cada ejecución programada o activada por una comprobación. El código de salida `0` permite la ejecución, `1` la omite y `2` o superior indica un error. Consulte [Comprobaciones y condiciones](/docs/automations/checks/).

### Connected app (aplicación conectada) {#connected-app}

Una [aplicación](#app) a la que usted permitió usar su cuenta. Tiene una credencial distinta para cada máquina en la que se ejecuta, por lo que usted puede revocar el acceso de una sola máquina. Consulte [Cuenta y aplicaciones conectadas](/docs/preferences/account/#connected-apps).

### Consent page (página de consentimiento) {#consent-page}

La página en la que su Hub muestra lo que solicita una [aplicación](#app), con los botones **Deny** y **Allow**. Consulte [Cuenta y aplicaciones conectadas](/docs/preferences/account/#decide-whether-to-allow-an-app).

## D {#d}

### Delegation token (token de delegación) {#delegation-token}

La credencial con la que el comando `leapmux` funciona en las pestañas de un Worker sin iniciar sesión. El Worker tiene una para todos sus agentes y terminales. Esta credencial actúa en nombre de usted en todos sus Workers y espacios de trabajo, pero no puede cambiar su cuenta ni administrar el Hub o un Worker. Deja de ser válida cuando se cierra la última pestaña de agente o de terminal del Worker. Consulte [Inicio de sesión y elevación de privilegios](/docs/security/authentication/).

### Distributed mode (modo Distributed) {#distributed-mode}

La forma de ejecutar LeapMux con un Hub en un equipo y Workers en otros. Lo contrario es el [modo Solo](#solo-mode). Consulte [Elegir un tipo de instalación](/docs/getting-started/choose-a-setup/).

### Draft (borrador) {#draft}

Una pestaña nueva que todavía no ha iniciado. LeapMux conserva su texto y sus opciones en este navegador durante un máximo de 30 días. Consulte [Abrir una pestaña](/docs/workspace/open-a-tab/#drafts).

## E {#e}

### Effort (nivel de esfuerzo) {#effort}

El ajuste que determina cuánto piensa un agente antes de actuar. Los niveles posibles dependen del modelo. Consulte [Chatear con un agente](/docs/agents/chat/#effort).

### Elevation (elevación de privilegios) {#elevation}

El plazo de {{< duration elevation-window >}} después de confirmar su identidad, durante el cual LeapMux permite cambios sensibles, como una contraseña nueva. Usted confirma su identidad con su contraseña o su llave de acceso. Una cuenta que no tiene ninguna de las dos vuelve a iniciar sesión en su proveedor vinculado. La confirmación también se llama “step-up”. Consulte [Inicio de sesión y elevación de privilegios](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).

### End-to-end encryption (cifrado de extremo a extremo) {#end-to-end-encryption}

El cifrado desde su aplicación hasta su Worker, para que el Hub situado entre ambos no pueda leer sus chats, terminales ni archivos. Usa algoritmos que también resisten los ataques con computación cuántica. Consulte [Modelo de confianza](/docs/security/trust-model/).

### Event (evento) {#event}

Una programación horaria o un comando de comprobación debajo de **Starts on** que inicia una [ejecución](#run) de una [automatización](#automation). Varios eventos en una misma automatización actúan como OR. Consulte [Crear una automatización](/docs/automations/create-an-automation/).

## F {#f}

### Floating window (ventana flotante) {#floating-window}

Una ventana dentro de LeapMux, situada sobre los tiles, que usted puede mover y redimensionar. Contiene pestañas y puede tener sus propios tiles. Consulte [Tiles y ventanas flotantes](/docs/workspace/layout/#float-a-tab-above-the-tiles).

### Frontend {#frontend}

La parte de LeapMux que usted ve: la página web en su navegador o la ventana de LeapMux Desktop. Consulte [Cómo funciona LeapMux](/docs/getting-started/how-it-works/).

## G {#g}

### Gateway Worker (gateway SSH) {#gateway-worker}

El Worker que abre la conexión SSH con otra máquina. Usa las claves SSH y la configuración de SSH del equipo en el que se ejecuta. Consulte [Añadir una máquina por SSH](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh).

### Git mode (modo de Git) {#git-mode}

La opción del lanzador que decide dónde trabaja una pestaña nueva: en la carpeta que seleccionó, en otra rama o en un [worktree](#worktree). **Use Current State** es la opción predeterminada. Consulte [Worktrees y ramas](/docs/workspace/worktrees-and-branches/#the-five-git-modes).

### Grid (cuadrícula) {#grid}

Un tile dividido en filas y columnas, hasta un máximo de 20 por 20. Consulte [Tiles y ventanas flotantes](/docs/workspace/layout/#make-a-grid).

## H {#h}

### Hub {#hub}

El servidor que conecta sus navegadores con sus Workers. Contiene las cuentas, los espacios de trabajo y la disposición. El Hub ve sus chats, sus archivos, los títulos de sus espacios de trabajo y la memoria compartida solo en forma cifrada. Consulte [Cómo funciona LeapMux](/docs/getting-started/how-it-works/).

## I {#i}

### Input queue (cola de entrada) {#input-queue}

La lista de mensajes que esperan a un agente. Puede cambiar su orden, editarlos, programarlos y pausar la cola. Consulte [Poner en cola y programar mensajes, y reorientar al agente](/docs/agents/input-queue/).

## L {#l}

### Landmark (punto de referencia) {#landmark}

Un lugar de un chat al que puede saltar, como uno de sus mensajes, un error o el final de un turno. Consulte [Encontrar un punto en un chat largo](/docs/agents/transcript-navigation/).

### Launch defaults (valores predeterminados de inicio) {#launch-defaults}

Sus ajustes iniciales para toda la cuenta de agente, modelo, nivel de esfuerzo y permisos en **Preferences → Agents** para nuevas pestañas de agente, agentes abiertos por otros agentes y nuevas automatizaciones. Consulte [Valores predeterminados de inicio](/docs/agents/permissions/#launch-defaults).

### Launcher (lanzador) {#launcher}

El formulario que abre un agente, una terminal o una pestaña de navegador. En él se eligen la máquina, la carpeta y las opciones. Consulte [Iniciar un agente](/docs/agents/start-an-agent/).

### `leapmux` command (comando) {#leapmux-command}

La línea de comandos de LeapMux. Hace en un shell lo que usted hace en la aplicación, y `lmx` es su nombre corto. Una pestaña de LeapMux ya incluye este comando, excepto con el archivo `.AppImage` de LeapMux Desktop. Consulte [Usar la línea de comandos](/docs/cli/cli-guide/).

### LeapMux Desktop {#leapmux-desktop}

La aplicación para macOS, Windows y Linux. Puede ejecutarlo todo en su equipo o conectarse a un Hub de otro equipo. Consulte [Instalar LeapMux](/docs/getting-started/installation/).

### Local Worker (Worker local) {#local-worker}

El Worker que LeapMux Desktop puede ejecutar en su equipo mientras usted usa un Hub remoto. Se activa con **Run local Worker on this device**. Consulte [Preferencias](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub).

## N {#n}

### Network Worker (Worker de red) {#network-worker}

Un segundo Worker que proporciona su red a una pestaña de navegador, mientras que el propio navegador se ejecuta en otro Worker. Consulte [Pestañas de navegador](/docs/workspace/browser/#use-the-network-of-another-machine).

## P {#p}

### Permission (permiso) {#permission}

Una acción que una [aplicación](#app) puede realizar con su cuenta, como `file:read` o `terminal:write`. El término técnico es “scope”. Un permiso nunca da a una aplicación más derechos de los que tiene usted. Consulte [Autorización de aplicaciones](/docs/self-hosting/app-authorization/#permissions).

### Permission mode (modo de permisos) {#permission-mode}

El ajuste de un agente que decide cuándo le pregunta antes de actuar. Cada agente tiene sus propios modos. Consulte [Permisos y aprobaciones](/docs/agents/permissions/).

### Permission preset (preajuste de permisos) {#permission-preset}

Una opción que define todos los ajustes de permisos de un agente en un solo paso, sea cual sea el nombre que el agente les dé. Dos ejemplos son **Smart permissions** y **Bypass permissions**. Consulte [Permisos y aprobaciones](/docs/agents/permissions/).

### Pin (anclaje) {#pin}

Una marca que mantiene algo en su sitio. Una pestaña anclada permanece al principio de su lista, y usted no puede cerrarla antes de desanclarla: consulte [Pestañas](/docs/workspace/tabs/#pin-a-tab). Un espacio de trabajo anclado aparece por encima de los demás espacios de trabajo: consulte [Espacios de trabajo](/docs/workspace/workspaces/#find-your-way-in-the-sidebar). Un checkout anclado permanece en la barra lateral después de cerrar su última pestaña: consulte [Espacios de trabajo](/docs/workspace/workspaces/#pin-a-repository-or-a-folder). Una clave fijada es la clave de un Worker en la que confía su dispositivo: consulte [Sus máquinas (Workers)](/docs/machines/workers/).

### Primary folder (carpeta principal) {#primary-folder}

La carpeta en la que se inicia un agente cuando usted le da más de una. El modo de Git se aplica solo a esta carpeta. Consulte [Iniciar un agente](/docs/agents/start-an-agent/#give-the-agent-more-folders).

### Provider (proveedor) {#provider}

El tipo de agente, como Claude Code o Codex. Un proveedor de inicio de sesión es otra cosa: un servicio como GitHub, con cuya cuenta se inicia sesión en un Hub. Consulte la [Matriz de funciones de los agentes](/docs/reference/agent-feature-matrix/) y [Proveedores de inicio de sesión](/docs/self-hosting/sign-in-providers/).

### PTY {#pty}

Una pseudoterminal, la parte del sistema operativo que permite que un programa como LeapMux ejecute un shell real. Cada pestaña de terminal usa una. Consulte [Terminales](/docs/workspace/terminals/).

## Q {#q}

### Quake terminal (terminal Quake) {#quake-terminal}

Un shell que se abre y se cierra sobre cualquier pestaña con ``⌃` `` / ``Ctrl+` ``. Todas las pestañas que trabajan en la misma carpeta de una máquina comparten uno. Consulte [Terminales](/docs/workspace/terminals/#quake-terminal).

## R {#r}

### Random delay (retraso aleatorio) {#random-delay}

Una ventana opcional tras la hora programada de un evento de [automatización](#automation) durante la cual LeapMux elige un momento de inicio al azar para cada ejecución. Consulte [Distribuir las ejecuciones con Start (retraso aleatorio)](/docs/automations/create-an-automation/#spread-runs-with-start-random-delay).

### Registration key (clave de registro) {#registration-key}

Una clave que permite que una máquina se una a un Hub sin una aprobación en el navegador. Está destinada a los scripts. Funciona una sola vez y es válida durante {{< duration registration-key-ttl >}}. Consulte [Registrar un Worker desde un script](/docs/self-hosting/managing-workers/#register-from-a-script).

### Role (rol) {#role}

Un trabajo que usted define para los agentes, como “Reviewer” (revisor), en su cuenta o en `.leapmux/conf/roles.yaml` dentro de un repositorio. Contiene instrucciones, una descripción opcional en **When to use it** y una lista ordenada de agentes (programa, modelo, nivel de esfuerzo, permisos, opciones, máquinas y sistemas operativos). Los roles de cuenta también tienen memoria compartida del ámbito de rol; los roles de repositorio, no. Consulte [Asignar un rol a un agente](/docs/workspace/shared-memory/#give-an-agent-a-role).

### Run (ejecución) {#run}

Una ejecución de una [automatización](#automation), incluidas su pestaña de agente principal, cualquier pestaña hija que abra en el mismo Worker y el worktree o la carpeta Scratch temporales que crea. Consulte [Ejecuciones, limpieza y cambios hechos por agentes](/docs/automations/runs/).

## S {#s}

### Scratch folder (carpeta Scratch) {#scratch-folder}

Una carpeta nueva que LeapMux crea para un experimento fuera de un repositorio. Sus archivos permanecen en la máquina después de cerrar la pestaña, hasta que usted decida eliminar la carpeta. Consulte [Iniciar un agente](/docs/agents/start-an-agent/#work-without-a-project).

### Scroll rail (riel de desplazamiento) {#scroll-rail}

El borde derecho de un chat largo, con pequeñas marcas para los [puntos de referencia](#landmark). Consulte [Encontrar un punto en un chat largo](/docs/agents/transcript-navigation/#jump-with-the-scroll-rail).

### Service (servicio) {#service}

Un programa que el sistema operativo inicia automáticamente, cuando usted inicia sesión en el sistema o cuando arranca el equipo. LeapMux puede ejecutarse como servicio. Consulte [Ejecutar como servicio](/docs/self-hosting/services/).

### Session (sesión) {#session}

La conversación guardada de un agente. Permanece en la máquina del agente, y usted puede continuarla después de un reinicio. Consulte [Reiniciar, reanudar y bifurcar](/docs/agents/restart-and-fork/).

En su cuenta, una sesión es el inicio de sesión de un navegador, o el de LeapMux Desktop en un equipo. Consulte [Cerrar la sesión de otro dispositivo](/docs/preferences/account/#sign-out-another-device).

### Shared memory (memoria compartida) {#shared-memory}

Los datos y las instrucciones que leen todos sus agentes, sea cual sea su proveedor. Cada dato es una entrada. Cada una de sus máquinas contiene la memoria completa. Consulte [Memoria compartida y roles](/docs/workspace/shared-memory/).

### Side chat (chat paralelo) {#side-chat}

Una pregunta a un agente que queda fuera de la conversación de ese agente, con la respuesta y las preguntas de seguimiento. Consulte [Preguntar en un chat paralelo](/docs/agents/chat/#ask-in-a-side-chat).

### Snapshot (instantánea) {#snapshot}

Un estado guardado de un momento concreto. En los worktrees, es el resultado combinado de varias ramas que usted quiere probar: consulte [Verificar el trabajo en paralelo antes de fusionarlo](/docs/guides/verify-parallel-work/). En una pestaña de navegador, es la descripción en texto de la página que lee un agente: consulte [Dejar que un agente use el navegador](/docs/cli/agent-browser/).

### Solo mode (modo Solo) {#solo-mode}

La forma de ejecutar LeapMux para una sola persona, con el Hub y un Worker juntos en un mismo programa en un solo equipo. Tanto LeapMux Desktop como `leapmux up` pueden hacerlo. Consulte [Elegir un tipo de instalación](/docs/getting-started/choose-a-setup/).

### SSH bridge (puente SSH) {#ssh-bridge}

La conexión a través de la cual una máquina que añadió por SSH accede al Hub. Funciona dentro de la conexión SSH, por lo que la máquina no necesita una conexión propia con el Hub. Consulte [Opciones de SSH y claves de host](/docs/machines/ssh-options/#transport).

### SSH host (host SSH) {#ssh-host}

Una máquina a la que LeapMux accede por SSH. LeapMux instala allí su Worker automáticamente. Consulte [Añadir una máquina por SSH](/docs/machines/ssh-hosts/).

### Start screen (pantalla de inicio) {#start-screen}

La primera pantalla de LeapMux Desktop, en la que se elige **Solo** o **Distributed**. Consulte [Instalar LeapMux](/docs/getting-started/installation/).

### Steer (reorientar al agente) {#steer}

Enviar un mensaje al turno en curso de un agente, para que el agente lo lea antes de que termine el turno. Consulte [Poner en cola y programar mensajes, y reorientar al agente](/docs/agents/input-queue/).

### Subagent (subagente) {#subagent}

Un agente auxiliar que otro agente inicia por su cuenta para una parte de su trabajo. Se ejecuta dentro del agente. Usted puede leer su chat y, con algunos agentes, también puede enviarle un mensaje. Consulte [Chatear con un agente](/docs/agents/chat/#follow-goals-to-dos-and-subagents).

## T {#t}

### Tab (pestaña) {#tab}

Un elemento de un tile, de uno de estos nueve tipos: Agent, Terminal, Browser, File, Image, Artifact, Artifact Group, Artifacts Library o Usage. Consulte [Pestañas](/docs/workspace/tabs/).

### Tile {#tile}

Un área de la ventana, con su propia barra de pestañas. Muestra una pestaña a la vez. Puede dividir un tile en dos tiles o en una [cuadrícula](#grid). Consulte [Tiles y ventanas flotantes](/docs/workspace/layout/).

### Trust on first use (confianza en el primer uso) {#trust-on-first-use}

La regla según la cual su dispositivo confía en la clave de una máquina en la primera conexión y rechaza una clave distinta más adelante. A menudo se abrevia como TOFU. LeapMux la usa para los Workers, y SSH la usa para los hosts SSH. Consulte [Sus máquinas (Workers)](/docs/machines/workers/#when-the-key-of-a-machine-changed).

### Tunnel (túnel) {#tunnel}

Una conexión que permite que un programa de su equipo acceda a un servicio de red de otra máquina, como una base de datos o un servidor de desarrollo. Consulte [Acceder a un servicio de otra máquina](/docs/machines/tunnels/).

### Turn (turno) {#turn}

El trabajo de un agente, desde el mensaje de usted hasta la última respuesta del agente. Consulte [Chatear con un agente](/docs/agents/chat/).

## W {#w}

### Worker {#worker}

El programa que ejecuta sus agentes y terminales en una máquina. Guarda los chats y lee los archivos de esa máquina. Consulte [Sus máquinas (Workers)](/docs/machines/workers/).

### Working folder (carpeta de trabajo) {#working-folder}

La carpeta en la que trabaja un agente o una terminal. Cada pestaña tiene la suya, por lo que un mismo espacio de trabajo puede usar muchas. Consulte [Abrir una pestaña](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab).

### Workspace (espacio de trabajo) {#workspace}

Un conjunto de pestañas para un trabajo concreto, con un título y una disposición propios. Las pestañas pueden usar cualquier carpeta de cualquiera de sus máquinas. El título se guarda en sus Workers, y el Hub no puede leerlo. Sus espacios de trabajo tienen el mismo aspecto en cada dispositivo en el que inicia sesión. Consulte [Espacios de trabajo](/docs/workspace/workspaces/).

### Worktree {#worktree}

Un segundo directorio de trabajo del mismo repositorio de Git, con su propia rama. Con un worktree para cada agente, varios agentes pueden modificar el mismo proyecto sin que ninguno cambie los archivos de los demás. Consulte [Worktrees y ramas](/docs/workspace/worktrees-and-branches/).
