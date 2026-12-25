---
title: "Preguntas frecuentes"
description: "Respuestas breves a preguntas habituales: precio, suscripciones, telemetría, equipos y agentes compatibles, worktrees, teléfonos, otras máquinas y datos."
type: docs
weight: 5
source_blob: 05dda64ec972fcbce79b75706a9f100e90b42e3f
---

Esta página ofrece respuestas breves a preguntas habituales. Cada respuesta enlaza a la página con los detalles.

## Precio, licencia y privacidad {#cost-license-and-privacy}

### ¿Usa LeapMux mi suscripción a Claude o ChatGPT? {#does-leapmux-use-my-claude-or-chatgpt-subscription}

Sí. LeapMux ejecuta el programa del agente que usted instaló y en el que inició sesión, por lo que una suscripción o una clave de API funciona igual que antes. LeapMux en sí no tiene suscripción ni vende tokens. La página [Iniciar un agente](/docs/agents/start-an-agent/) muestra qué necesita.

### ¿Es gratuito LeapMux y qué licencia tiene? {#is-leapmux-free-and-what-is-its-license}

LeapMux es gratuito, también para el trabajo dentro de su empresa. Su licencia, FSL-1.1-ALv2, es de código fuente disponible (source-available) y no de código abierto. No puede ofrecer LeapMux a terceros en un producto comercial que compita con él. Cada versión pasa a la licencia Apache 2.0 al cabo de dos años. La página [Aviso legal](/docs/reference/legal/) explica la licencia.

### ¿Envía LeapMux datos de telemetría? {#does-leapmux-send-telemetry}

No. El software no envía al proyecto informes de uso, datos analíticos ni informes de cierres inesperados. La página [Privacidad](/privacy/) enumera las pocas solicitudes que algunas funciones hacen a otras empresas.

### ¿Puede el Hub leer mi código o mis chats? {#can-the-hub-read-my-code-or-my-chats}

El Hub es el servidor que transmite los mensajes entre su aplicación y la máquina del agente. Un Hub que solo observa estos mensajes no puede leerlos, porque están cifrados de extremo a extremo. Un Hub del que alguien ha tomado el control puede actuar en nombre de usted, y la página [Modelo de confianza](/docs/security/trust-model/) explica por qué.

## Instalar y configurar {#install-and-set-up}

### ¿Necesito un servidor? {#do-i-need-a-server}

No. LeapMux Desktop lo ejecuta todo en un solo equipo. Un servidor resulta útil cuando varias personas usan LeapMux, o cuando usted debe usar una máquina sin acceso SSH mientras su propio equipo está apagado: consulte [Elegir un tipo de instalación](/docs/getting-started/choose-a-setup/).

### ¿En qué equipos funciona LeapMux? {#which-computers-can-run-leapmux}

LeapMux funciona en equipos Mac con Apple silicon, en Windows y en Linux. No hay ninguna descarga para un Mac con procesador Intel. La página [Instalar LeapMux](/docs/getting-started/installation/) enumera los sistemas y los procesadores.

### ¿Debo usar la aplicación de escritorio o un navegador? {#should-i-use-the-desktop-app-or-a-browser}

Ambos muestran la misma interfaz. En su propio equipo, la aplicación de escritorio no requiere iniciar sesión, y un navegador funciona en cualquier dispositivo. Si otra persona gestiona su Hub, la aplicación de escritorio es más segura, porque [no ejecuta ningún código de ese Hub](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from).

### ¿En qué se diferencia LeapMux de tmux y otras herramientas? {#how-does-leapmux-compare-with-tmux-and-other-tools}

`tmux` muestra la terminal de cada agente. LeapMux muestra un chat con el diff de cada edición, y puede dar a cada agente su propio worktree de Git. La página [Comparación](/compare/) abarca seis herramientas e indica cuándo es mejor elegir cada una.

### ¿Qué agentes de programación funcionan con LeapMux? {#which-coding-agents-work-with-leapmux}

LeapMux tiene una vista de chat para {{< agent-provider-count >}} agentes. Cualquier otro agente se ejecuta en una pestaña de terminal. La [Matriz de funciones de los agentes](/docs/reference/agent-feature-matrix/) muestra qué funciones admite cada agente.

{{< agent-logos >}}

### ¿Cómo instalo un agente e inicio sesión? {#how-do-i-install-an-agent-and-sign-in}

Instale el programa del agente en la máquina que lo ejecuta. Inícielo una vez en una terminal e inicie sesión allí; LeapMux usa ese inicio de sesión. La sección [Agentes compatibles](/agents/) tiene una página para cada agente.

### ¿Por qué no aparece mi agente en el lanzador? {#why-does-my-agent-not-appear-in-the-launcher}

LeapMux no encontró el programa del agente en la máquina que seleccionó. Compruebe que su comando, como `claude`, funciona allí en una terminal nueva (en Windows, en PowerShell y no en WSL) y, después, haga clic en el botón de actualizar situado junto al campo de búsqueda de la lista de agentes. La página [Resolver problemas de agentes y terminales](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) explica las demás causas.

### ¿Dónde defino una clave de API u otra variable de entorno? {#where-do-i-put-an-api-key-or-another-environment-variable}

Defínala en el archivo de inicio de su shell, como `~/.zshrc`, en la máquina que ejecuta el agente. LeapMux inicia cada agente a través de su shell, por lo que un agente nuevo recibe la variable, y un agente en ejecución la recibe después de **Restart Agent…**. Si no es así, consulte [Resolver problemas de agentes y terminales](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent).

### ¿Puedo usar dos cuentas u otro endpoint de API para un agente? {#can-i-use-two-accounts-or-another-api-endpoint-for-one-agent}

LeapMux no tiene ningún ajuste para esto, porque cada agente usa la cuenta y el endpoint de su propio programa. Defina otro endpoint en la configuración de ese programa, o con una variable en el archivo de inicio de su shell. Para usar una segunda cuenta al mismo tiempo, ejecute el agente en una [segunda máquina](/docs/machines/ssh-hosts/).

### ¿Cómo actualizo o desinstalo LeapMux? {#how-do-i-update-or-remove-leapmux}

LeapMux Desktop no se actualiza solo. Instale la versión nueva sobre la anterior, o ejecute `brew upgrade` si lo instaló con Homebrew. La página [Instalar LeapMux](/docs/getting-started/installation/) contiene los pasos para cada sistema, incluidos los de la desinstalación.

## Trabajar con agentes {#work-with-agents}

### ¿Qué puede hacer un agente sin preguntarme? {#what-can-an-agent-do-without-asking-me}

Depende del agente y de su modo, que el lanzador muestra antes de que usted lo inicie. LeapMux nunca desactiva las aprobaciones por sí solo, pero algunos agentes, como Pi, no tienen aprobaciones. La página [Permisos y aprobaciones](/docs/agents/permissions/) explica los modos.

### ¿Se sobrescriben mis agentes los archivos unos a otros? {#do-my-agents-overwrite-each-others-files}

Pueden hacerlo cuando trabajan en la misma carpeta. Seleccione **Create New Worktree** en el lanzador para dar a un agente sus propios archivos y su propia rama. La página [Worktrees y ramas](/docs/workspace/worktrees-and-branches/) muestra cómo hacerlo.

### ¿Por qué mi worktree nuevo no tiene `.env` ni `node_modules`? {#why-does-my-new-worktree-have-no-env-and-no-node_modules}

Un worktree nuevo contiene solo los archivos incluidos en sus commits, y LeapMux no copia los que Git ignora. Pida al agente que primero copie `.env` e instale las dependencias. La sección [Preparar un worktree nuevo](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) contiene un mensaje que puede pegar.

### ¿Cómo envío al agente comentarios sobre un cambio? {#how-do-i-send-comments-on-a-change-to-the-agent}

Abra el diff, seleccione las líneas, haga clic en **Comment** y escriba su comentario. Un solo botón envía todos sus comentarios al agente. La página [Revisar un cambio y enviar comentarios](/docs/guides/review-a-change/) muestra cada paso.

### ¿Cómo muestro al agente un botón que no funciona? {#how-do-i-show-the-agent-a-broken-button}

Abra la página en una pestaña de navegador de LeapMux, señale el botón y envíelo al agente con una nota. La página [Señalar un elemento de la página para corregirlo](/docs/guides/fix-a-page-element/) muestra cada paso.

### ¿Cómo abro un pull request? {#how-do-i-open-a-pull-request}

LeapMux no tiene ninguna función para los pull requests. Pida al agente que abra uno, o ejecute una herramienta como `gh pr create` en una pestaña de terminal. La página [Revisar un cambio y enviar comentarios](/docs/guides/review-a-change/) muestra el camino desde el diff hasta el pull request.

### ¿Cómo sé si un agente me necesita? {#how-do-i-know-that-an-agent-needs-me}

La barra lateral izquierda enumera cada pestaña que espera una respuesta de usted, y `⇧⌘A` / `Ctrl+Shift+A` le lleva a la siguiente. LeapMux también reproduce un sonido cuando un agente termina o le pregunta algo. No envía notificaciones push a un teléfono. Consulte [Pestañas que requieren su atención](/docs/workspace/attention/).

### ¿Cómo elimino los worktrees antiguos que llenan mi disco? {#how-do-i-remove-old-worktrees-that-fill-my-disk}

En una terminal de LeapMux, `leapmux worktree list` muestra los worktrees de un repositorio, y `leapmux worktree remove <path>` elimina uno junto con su rama. El comando se niega a eliminar los cambios sin confirmar y los commits que no existen en ningún otro lugar. La sección [Limpiar los worktrees antiguos](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees) muestra cómo hacerlo en la aplicación.

## Otros dispositivos, máquinas y personas {#other-devices-machines-and-people}

### ¿Siguen en marcha mis agentes cuando cierro LeapMux o cuando mi equipo portátil entra en suspensión? {#do-my-agents-keep-running-when-i-close-leapmux-or-when-my-laptop-sleeps}

Cuando cierra la ventana de LeapMux Desktop, sus agentes se detienen, a menos que active **Tray icon** (**Menu bar icon** en un Mac). Cuando el equipo que ejecuta un agente entra en suspensión, el agente espera hasta que el equipo se reactive. La página [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/) abarca todos los casos.

### ¿Qué se recupera después de reiniciar el equipo? {#what-comes-back-after-i-restart-the-computer}

Sus espacios de trabajo, pestañas y chats vuelven a aparecer, y cada agente continúa su conversación. Un shell y los programas que se ejecutan en él terminan con el reinicio, pero la pestaña conserva la última pantalla. La página [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/) contiene los detalles.

### ¿Puedo usar LeapMux desde mi teléfono? {#can-i-use-leapmux-from-my-phone}

Sí, en el navegador web del teléfono. El teléfono debe poder acceder al equipo que ejecuta LeapMux, y usted debe establecer primero una contraseña. La página [Usar un teléfono u otro equipo](/docs/machines/phone-and-other-devices/) contiene los pasos.

### ¿Puedo usar una máquina detrás de NAT o de un firewall? {#can-i-use-a-machine-behind-nat-or-a-firewall}

Sí. La máquina establece una conexión saliente con un Hub que aloja usted, por lo que no necesita abrir ningún puerto en ella. La página [Añadir una máquina sin acceso SSH](/docs/machines/outbound-worker/) contiene los pasos.

### ¿Pueden otras personas usar mi LeapMux? {#can-other-people-use-my-leapmux}

LeapMux Desktop y `leapmux up` tienen una sola cuenta, para una sola persona. Para varias personas, ejecute un Hub y cree una cuenta para cada una de ellas. Ninguna puede ver los espacios de trabajo de las demás: consulte [Alojar un Hub en su servidor](/docs/guides/host-a-hub/).

## Datos y problemas {#data-and-problems}

### ¿Dónde guarda LeapMux mis datos? {#where-does-leapmux-keep-my-data}

En sus propias máquinas: en `~/.local/share/leapmux` en macOS y Linux, y en `%LOCALAPPDATA%\leapmux\data` en Windows. La máquina que ejecuta sus agentes contiene los chats y la salida de las terminales. La página [Cifrado y datos](/docs/security/encryption-and-data/) enumera qué se guarda en cada lugar.

### ¿Está listo LeapMux para el trabajo diario? {#is-leapmux-ready-for-daily-work}

LeapMux es software en versión preliminar, y una versión nueva puede cambiar comandos y ajustes. Haga una copia de seguridad de sus datos antes de actualizar. La página [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/) muestra cómo hacerlo.

### ¿Qué hago cuando algo no funciona? {#what-do-i-do-when-something-does-not-work}

Busque el síntoma en [Solución de problemas](/docs/troubleshooting/), que también indica dónde están los logs. Si la página no le ayuda, informe del error en [GitHub Issues](https://github.com/leapmux/leapmux/issues), o haga una pregunta en [GitHub Discussions](https://github.com/leapmux/leapmux/discussions).
