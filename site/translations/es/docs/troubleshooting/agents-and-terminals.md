---
title: "Resolver problemas de agentes y terminales"
description: "Soluciones para un agente que falta, no se inicia o no responde, una terminal que finalizó, un shell que falta y el error “no Hub selected” en una pestaña."
type: docs
weight: 2
source_blob: d4a80b4954a4f33a01d6009e3dffa59fd8a6275d
---

Esta página le ayuda cuando un agente o una terminal no se inicia, no responde o se comporta de forma distinta a como lo hace en su propio shell. Haga cada comprobación en la máquina que ejecuta el agente. La forma más rápida es usar una pestaña de terminal de LeapMux en esa máquina, salvo cuando un paso le pida que use su propia terminal.

## Mi agente no aparece en el lanzador {#my-agent-does-not-appear-in-the-launcher}

El menú del agente y del modelo muestra **No agents available**, o no incluye un agente que usted instaló. Si muestra **Agents unavailable**, LeapMux no pudo consultar la máquina: compruebe que está en línea.

LeapMux muestra un agente solo cuando el shell de inicio de sesión de la máquina encuentra el comando de ese agente. En Windows, este shell es PowerShell de forma predeterminada, por lo que LeapMux no encuentra un agente que usted instaló solo en WSL. Instale ese agente también en Windows. La [matriz de funciones de los agentes](/docs/reference/agent-feature-matrix/#commands-that-leapmux-looks-for) indica el comando de cada agente.

1. Abra **Preferences → Agents** (o seleccione **Check Agents…** en el menú de la máquina en **Workers**) y despliegue la máquina para ver su shell de inicio de sesión, su `PATH`, los ejecutables encontrados y la indicación. Desde la línea de comandos, ejecute `leapmux doctor --provider <provider>` (o `leapmux doctor --provider all`).
2. En el lanzador, observe el primer botón situado encima del campo de mensaje. Debe mostrar la máquina en la que instaló el agente.
3. Abra una pestaña de terminal en esa máquina y ejecute el comando del agente, por ejemplo `claude --version`.
4. Si el shell no encuentra el comando, instale el agente allí. Si el agente ya está instalado, añada su directorio a `PATH` en el perfil de su shell, como `~/.zshrc` o `~/.bashrc`.
5. En el lanzador, abra el menú del agente y del modelo, y haga clic en **Refresh Agents and Models**.

El menú ya muestra el agente. `leapmux agent providers` muestra la misma lista.

Si el menú sigue sin mostrarlo, compruebe estas causas:

- **Un alias o un wrapper:** Un alias, una función o un script puede sustituir al comando. Debe ejecutar el agente en primer plano, pasarle todos los argumentos, ceder al agente la entrada y la salida estándar y devolver su código de salida.
- **Símbolo del sistema en Windows:** LeapMux no puede iniciar un agente mediante el Símbolo del sistema (Command Prompt). Si asignó ese valor a `LEAPMUX_DEFAULT_SHELL`, elimine la variable o asígnele PowerShell en el proceso que ejecuta LeapMux.
- **Un shell poco común:** LeapMux lee los perfiles de Bash, Zsh, Fish, POSIX sh, Dash, BusyBox ash, posh, Ksh 93, mksh, Csh, Tcsh, Elvish, Nushell, Xonsh, Yash, Windows PowerShell 5.1 y PowerShell 7. Use una versión actual de Nushell.
- **Sin shell de inicio de sesión:** La opción `use_login_shell` está activada de forma predeterminada. Si está desactivada, LeapMux no lee ningún perfil de inicio de sesión. La página [Referencia de configuración](/docs/self-hosting/configuration-reference/) describe esta opción.
- **ZCode:** LeapMux también busca la aplicación de escritorio de ZCode. La página [ZCode en LeapMux](/agents/zcode/) explica cómo indicar otra ubicación.

## El agente no se inicia {#the-agent-fails-to-start}

La pestaña muestra un mensaje como **Claude Code failed to start**, con un error debajo.

1. Abra **Preferences → Agents** (o seleccione **Check Agents…** en el menú de la máquina en **Workers**), o ejecute `leapmux doctor --provider <provider>` desde la línea de comandos, para ver el estado de disponibilidad, el estado de inicio de sesión, el error y la indicación.
2. Lea el error. En la mayoría de los casos, procede del propio agente.
3. Abra una pestaña de terminal en la misma máquina y en la misma carpeta, e inicie allí el agente, por ejemplo con `claude`.
4. Corrija lo que indique el agente. Las causas habituales son un inicio de sesión caducado y una carpeta que ya no existe.
5. Vuelva a la pestaña del agente y seleccione **Restart Agent…** debajo del error.

La pestaña conserva su chat y sus ajustes. La página [Reiniciar, reanudar y bifurcar](/docs/agents/restart-and-fork/) explica qué hacer cuando el agente no puede continuar la conversación.

Si el Worker indica que el worktree de Git seleccionado ha cambiado, conserve sus archivos. Compruebe la ruta del checkout y la rama que seleccionó. El Worker comprueba el archivo `leapmux/worktree-id` en el directorio de administración de Git del worktree. Si falta el archivo o ha cambiado su contenido, el Worker se niega a reiniciar la pestaña. Una vez verificado el checkout, ábralo en una pestaña nueva.

Si una carpeta Scratch desaparece de la lista, conserve la carpeta anterior. Si falta un marcador o ha cambiado, el Worker no puede verificar la carpeta. Cree una [carpeta Scratch nueva](/docs/agents/start-an-agent/#work-without-a-project). Copie sus archivos, incluidos los planes y los archivos subidos que necesite, sin reemplazar el archivo `.leapmux/scratch-token` de la carpeta nueva. Si borra solo `.leapmux/tmp`, el token queda intacto.

Si falta [`scratch-base-id`](/docs/self-hosting/managing-workers/#files-of-a-worker), es posible que las carpetas Scratch registradas no aparezcan en la lista. Una lista vacía por sí sola no permite saber si se registraron carpetas.

Mueva el directorio base a otra ubicación solo si sabe que el Worker se detuvo antes de escribir el marcador al intentar crear la primera carpeta Scratch y que ningún intento posterior tuvo éxito. Detenga el Worker. Mueva todo el directorio `scratch` a otra ubicación y conserve su contenido. Inicie el Worker y vuelva a crear una carpeta Scratch.

### El inicio tarda más de cinco minutos {#the-start-takes-longer-than-five-minutes}

LeapMux detiene un agente que no está listo después de cinco minutos. Conceda más tiempo a una máquina lenta. El nuevo límite se aplica después de un reinicio, y **un reinicio finaliza todos los shells y todos los turnos de los agentes en esa máquina**.

Para LeapMux Desktop y `leapmux up`, abra **Preferences → Administration → Limits & Timeouts** y establezca **Agent startup timeout** en `600` segundos. Después, reinicie LeapMux.

Para un Worker que se ejecuta como un servicio independiente, abra su propia terminal en la máquina de ese Worker y ejecute este comando:

```sh
leapmux daemon worker restart --agent-startup-timeout 10m
```

## Falla el primer mensaje a ZCode {#the-first-message-to-zcode-fails}

ZCode indica que no hay ningún proveedor de modelos configurado o que LeapMux no tiene ninguna credencial. En ese caso, ZCode no tiene en esta máquina un inicio de sesión que LeapMux pueda usar.

1. Abra la aplicación de escritorio de ZCode en la máquina que ejecuta el agente.
2. Inicie sesión y envíe un mensaje desde ella.
3. En LeapMux, seleccione **Restart Agent…** en el menú de la pestaña.

## Un comando o una clave de API funciona en mi terminal, pero no en un agente {#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent}

LeapMux inicia cada agente mediante su shell de inicio de sesión. Por tanto, el agente recibe las variables del perfil de su shell. No recibe una variable que usted haya definido solo en una ventana de terminal.

1. Añada la variable al perfil de su shell, por ejemplo `export MY_API_KEY=...` en `~/.zshrc`.
2. Abra una nueva pestaña de terminal en LeapMux y ejecute `printenv MY_API_KEY`. El shell muestra el valor.
3. Seleccione **Restart Agent…** en el menú de la pestaña del agente. El nuevo proceso vuelve a leer el perfil.

## Mi mensaje está en espera y el agente no hace nada {#my-message-waits-and-the-agent-does-nothing}

Mire encima del composer. Allí aparece uno de estos motivos:

- **Hay una solicitud de aprobación o una pregunta pendiente.** El agente espera su respuesta. El siguiente mensaje se envía cuando termina el turno.
- **Queue paused because the agent was interrupted.** Usted u otro agente lo interrumpió, y LeapMux pone la cola en pausa después de cada interrupción. Haga clic en **Resume** para enviar los mensajes en espera.
- **Queue paused because LeapMux restarted while the agent worked.** El agente no repite el turno que finalizó con el reinicio. Haga clic en **Resume** y envíe un mensaje como “Continúe donde se detuvo”.
- **Queue paused because the agent stopped.** (Cola en pausa porque el agente se detuvo.) Lea el error en el chat, reinicie el agente y haga clic en **Resume**.
- **Queue paused because an input may not have reached the agent.** (Cola en pausa porque es posible que un mensaje no haya llegado al agente.) Lea los últimos mensajes del chat antes de hacer clic en **Retry**, porque un reintento puede enviar el mensaje dos veces.

La página [Poner en cola y programar mensajes, y reorientar al agente](/docs/agents/input-queue/) explica cada estado de la cola.

## El agente se reinicia cuando cambio un ajuste {#the-agent-restarts-after-i-change-a-setting}

Es normal. La mayoría de los ajustes se aplican al agente en ejecución, pero cada agente tiene algunos que necesitan un proceso nuevo. En ese caso, LeapMux reinicia el agente en la misma pestaña y la conversación continúa. Si el nuevo proceso no se inicia, consulte [El agente no se inicia](#the-agent-fails-to-start).

## No puedo copiar una imagen del chat {#i-cannot-copy-an-image-from-the-chat}

Abra LeapMux mediante HTTPS o en localhost. Permita que el navegador escriba en el portapapeles. Si el navegador no puede copiar la imagen, haga clic en **Download Image**. Si la descarga falla, compruebe que el navegador permite las descargas y que hay suficiente espacio libre en el destino.

## Una terminal no admite entrada y muestra “Press Enter to restart” {#a-terminal-takes-no-input-and-shows-press-enter-to-restart}

La última línea de la terminal es una de estas:

```text
[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]
[Worker disconnected - Press Enter to restart or Ctrl+D to close]
```

La primera línea significa que el shell finalizó, por ejemplo después de `exit`. La segunda línea significa que LeapMux se detuvo o se reinició en esa máquina. La salida anterior permanece en la pantalla.

Presione **Enter** para iniciar un shell nuevo en el mismo directorio. Presione `Ctrl+D` para cerrar la pestaña.

## Mi shell no aparece en el lanzador {#my-shell-does-not-appear-in-the-launcher}

El lanzador no incluye un shell que usted instaló, o muestra **No shells available**.

LeapMux busca `sh`, `bash`, `zsh`, `fish`, `nu`, `elvish`, `pwsh` y `powershell` en `PATH`, y añade su shell predeterminado. Lo hace una sola vez y conserva el resultado hasta que se reinicie.

- **Un shell que acaba de instalar:** Reinicie LeapMux en esa máquina. Esto finaliza sus shells en ejecución y los turnos de sus agentes.
- **Otro shell:** Asigne a `LEAPMUX_DEFAULT_SHELL` el nombre o la ruta del shell en el entorno del proceso que ejecuta LeapMux.
- **Su propia lista:** Defina `LEAPMUX_SHELLS` en el mismo entorno. Así, LeapMux ofrece los shells de esta lista y su shell predeterminado. Separe las entradas igual que en `PATH`.

## `leapmux` indica “no Hub selected” {#leapmux-says-no-hub-selected}

El comando muestra este error:

```text
error: not_logged_in: no Hub selected
```

**En una pestaña de LeapMux**, el comando obtiene su conexión de dos variables, `LEAPMUX_CONTROL_SOCK` y `LEAPMUX_CONTROL_TOKEN`. El error significa que faltan.

1. Ejecute `env | grep LEAPMUX_CONTROL`. Si las variables están definidas, el comando muestra varias líneas.
2. Si no muestra nada, un script o un shell anidado las eliminó. Abra una nueva pestaña de terminal y ejecute el comando allí.
3. Si la nueva pestaña tampoco tiene las variables, LeapMux no pudo crear la conexión para sus pestañas. La página [Solución de problemas](/docs/troubleshooting/) indica dónde está el log de esa máquina, y el log indica el motivo. En macOS y Linux, los motivos habituales son los permisos del directorio de datos y una ruta demasiado larga.

**En su propia terminal**, inicie sesión una vez:

```sh
leapmux auth login --hub https://hub.example.com
```

Sustituya la dirección por la que abre en su navegador. Añada `--device-code` en una máquina sin navegador. La página [Usar la línea de comandos](/docs/cli/cli-guide/) contiene los detalles.

## Páginas relacionadas {#related}

- [Agentes compatibles](/agents/): los pasos de configuración y los límites de cada agente.
- [Permisos y aprobaciones](/docs/agents/permissions/): por qué un agente pide aprobación, o por qué no lo hace.
- [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/): qué finaliza cuando el equipo se reinicia o se suspende, o cuando usted cierra la sesión del equipo.
- [Solución de problemas](/docs/troubleshooting/): los demás síntomas y qué debe adjuntar a un informe.
