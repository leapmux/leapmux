---
title: "Terminales"
description: "Abra un shell en una pestaña, muestre la terminal Quake sobre las pestañas con una tecla, reinicie un shell terminado y elija los shells que ofrece LeapMux."
type: docs
weight: 9
source_blob: 0cfa45752272b95fe2f2c92b44c3fc95f853e81e
---

Una pestaña de terminal ejecuta un shell en la misma máquina que sus agentes. Esta página muestra cómo abrir una, cómo mostrar un shell sobre sus pestañas con una sola tecla y qué ocurre cuando un shell termina.

El shell lee sus archivos de perfil, por lo que tiene el indicador (prompt), los alias y el `PATH` que usted conoce. También funcionan los programas que usan la pantalla completa, como `vim`, `htop` y `tmux`.

## Abrir una terminal {#open-a-terminal}

1. Haga clic en **New Terminal** en la [barra de pestañas](/docs/workspace/open-a-tab/), o presione `⌘T` / `Ctrl+T`. Se abre el lanzador.
2. Compruebe la carpeta y cámbiela si es necesario. El lanzador se abre con [la carpeta de la pestaña actual](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab).
3. Escriba un primer comando o deje el campo vacío.
4. Presione `Enter`, o haga clic en **Open Terminal** o **Run in Terminal**.

La terminal se abre en el lugar del lanzador. Si escribió un comando, el shell lo ejecuta después de leer sus archivos de perfil. El shell permanece abierto cuando el comando termina.

{{< screenshot src="new-terminal-dialog" alt="Lanzador de una terminal con botones para el Worker, el shell, la carpeta, Scratch, el modo de Git y Options, el comando git status -sb, la casilla Keep Draft y el botón Run in Terminal" caption="Compruebe el shell y la carpeta encima del campo del primer comando." >}}

Los botones situados encima del campo tienen estos usos:

| Botón | Uso |
| --- | --- |
| Worker | La máquina que ejecuta el shell |
| Shell | Otro shell, como `bash` |
| Carpeta | La carpeta en la que se inicia el shell |
| **Scratch** | [Una carpeta nueva y vacía](/docs/agents/start-an-agent/#work-without-a-project) para el shell |
| Modo de Git | Otra rama o [un worktree](/docs/workspace/worktrees-and-branches/) |
| **Options** | Un título, o una pestaña padre para una [pestaña hija](/docs/workspace/open-a-tab/#open-a-child-tab) |

Presione `Shift+Enter` para escribir un comando de varias líneas. Marque **Keep Draft** para abrir la terminal en segundo plano y mantener abierto el formulario para la siguiente.

Para abrir un shell sin el formulario, abra el menú de la flecha de la barra de pestañas y seleccione un shell en **Terminals**. Este shell también se inicia en la carpeta de la pestaña actual.

## Terminal Quake {#quake-terminal}

La terminal Quake es un shell en un panel que se desliza sobre sus pestañas. Úsela para ejecutar un comando corto, como `git status`, sin abrir una pestaña nueva. El nombre procede de la consola del juego Quake.

1. Seleccione una pestaña. El shell se inicia en la carpeta de esta pestaña.
2. Presione ``⌃` `` / ``Ctrl+` ``. Use la tecla situada debajo de `Esc` y, en un Mac, la tecla Control, no la tecla Comando. Se abre el panel.
3. Vuelva a presionar las mismas teclas para ocultar el panel.

{{< screenshot src="quake-terminal" alt="Panel de terminal transparente que cubre la parte superior de tres tiles y muestra la salida de git diff --stat" caption="La terminal Quake cubre una parte de sus tiles mientras la usa." >}}

Cada carpeta tiene su propia terminal Quake. Todas las pestañas que trabajan en una carpeta muestran el mismo shell, en todos sus dispositivos. Las teclas muestran u ocultan el panel solo en el dispositivo que usa. Los comandos `leapmux terminal quake open`, `close` y `toggle` actúan en todas las ventanas abiertas de LeapMux que tienen una pestaña en la carpeta.

El shell sigue en ejecución mientras el panel está oculto. Termina cuando usted escribe `exit`, o cuando cierra o archiva la última pestaña que usa la carpeta. La siguiente vez que presione las teclas, se iniciará un shell nuevo.

Puede definir la posición, el tamaño y la velocidad del panel en **Preferences → Terminal**.

## Copiar, pegar y desplazarse {#copy-paste-and-scroll}

- **Copiar:** Seleccione el texto. LeapMux lo copia de inmediato.
- **Pegar:** Presione `⌘V` / `Ctrl+Shift+V`.
- **Desplazarse:** Use la rueda de desplazamiento, o presione `⌥PageUp` y `⌥PageDown` / `Alt+PageUp` y `Alt+PageDown`. Una terminal conserva las últimas 1000 líneas.
- **Cambiar el nombre de la pestaña:** Haga doble clic en su nombre. Cuando un programa define un título de ventana, lo muestra solo la descripción emergente de la pestaña.
- **Fuente y colores:** Defina el tamaño del texto y el fondo en **Preferences → Terminal**, y el tema de color en **Preferences → Appearance**.

Cuando selecciona texto con un ratón, se abre una pequeña barra de herramientas junto a la selección:

- **Quote** y **Paste into Chat** añaden el texto al borrador de su mensaje para un agente, como bloque de código.
- **Comment** crea un [borrador de comentario](/docs/guides/review-a-change/) sobre el texto. Envíelo junto con sus demás comentarios.
- **Ask in Side Chat…** hace una pregunta sobre el texto en un [chat paralelo](/docs/agents/side-chats/).

{{< screenshot src="terminal-selection" alt="Una pestaña de terminal con la salida de una prueba fallida. Hay una línea seleccionada, y la pequeña barra de herramientas que está junto a ella tiene cinco botones. El último es Ask in Side Chat." >}}

La barra de herramientas requiere un ratón, porque una terminal no permite seleccionar texto con el dedo. Algunos programas, como `vim`, pueden capturar las acciones del ratón. En Windows y Linux, mantenga presionada la tecla `Shift` para seleccionar texto en un programa de este tipo. En macOS, no se puede seleccionar texto mientras el programa captura las acciones del ratón.

{{< screenshot src="terminal-pane" alt="Pestaña de terminal con la salida en color de git status y de go test" caption="Una pestaña de terminal junto al diff de un archivo." >}}

Un punto en una pestaña de terminal le indica que ocurrió algo mientras miraba otra pestaña:

- Un programa hizo sonar la campana o envió una notificación.
- El shell terminó.
- El shell no se inició.

## Qué ocurre cuando termina el shell {#when-the-shell-ends}

Un shell sigue en ejecución aunque usted cierre el navegador, cambie a otro espacio de trabajo o pierda la conexión. LeapMux muestra la pantalla actual cuando usted vuelve. Para conocer los eventos que ponen fin a un shell, como un reinicio del Worker, consulte [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/).

Después de que el shell termina, la pestaña permanece abierta y muestra la última salida con el código de salida. El nombre de la pestaña aparece tachado.

- Presione `Enter` para iniciar un shell nuevo en la misma carpeta. LeapMux conserva la salida anterior encima y no vuelve a ejecutar el primer comando.
- Presione `Ctrl+D` para cerrar la pestaña.

Cuando cierra una pestaña de terminal, LeapMux detiene el shell y todos los programas que este inició. LeapMux [le pregunta antes](/docs/workspace/tabs/#close-a-tab) cuando un programa todavía está en ejecución.

## Usar el comando leapmux en una terminal {#use-the-leapmux-command-in-a-terminal}

Con el comando `leapmux`, usted controla sus espacios de trabajo desde el shell. Todas las terminales lo tienen, con su propio inicio de sesión, excepto en la versión `.AppImage` de LeapMux Desktop. En ella, [instale primero el comando](/docs/getting-started/installation/#install-the-leapmux-command). Por ejemplo, este comando muestra el estado de la pestaña:

```sh
leapmux tab get
```

Una terminal Quake pertenece a una carpeta y no a una pestaña. Por eso, en esa terminal, un comando como `leapmux tab get` necesita un destino. Consulte [Comandos dentro de una pestaña](/docs/cli/inside-a-tab/).

Para abrir terminales, ejecutar comandos en ellas y leer su salida desde un script, consulte [Esperar a agentes, terminales y eventos](/docs/cli/waits-and-events/) y [los comandos de terminal](/docs/reference/commands/terminals/).

## Elegir los shells que ofrece LeapMux {#choose-the-shells-that-leapmux-offers}

El [Worker](/docs/machines/workers/), que es el programa que ejecuta sus terminales, busca shells cuando se inicia. Ofrece primero su shell predeterminado y, después, cada uno de los siguientes que encuentra en el `PATH` del Worker: `sh`, `bash`, `zsh`, `fish`, `nu`, `elvish`, `pwsh` y `powershell`.

El shell predeterminado es el primero de los siguientes que exista:

1. El valor de `LEAPMUX_DEFAULT_SHELL`
2. El valor de `SHELL`
3. El shell de inicio de sesión de su cuenta, o PowerShell en Windows

Para ofrecer otra lista, defina `LEAPMUX_SHELLS` en el entorno del Worker. Separe los shells con `:`, o con `;` en Windows. Cada uno es un nombre o una ruta completa. Por ejemplo, con `LEAPMUX_SHELLS=/bin/bash:fish`, el Worker ofrece el shell predeterminado, `/bin/bash` y `fish`.

El Worker lee estas variables solo cuando se inicia. Un Worker que se ejecuta como servicio no ve las variables de su shell. La página [Ejecutar como servicio](/docs/self-hosting/services/) muestra cómo proporcionarle variables.

## Si algo sale mal {#if-something-goes-wrong}

### Falta un shell en la lista {#a-shell-is-missing-from-the-list}

El Worker busca shells solo cuando se inicia, y solo en su propio `PATH`. Hasta que el Worker se reinicie, puede abrir una terminal y escribir el nombre del shell nuevo. Para que el Worker vuelva a buscar ahora, [reinícielo](/docs/machines/workers/). El reinicio pone fin a todos los shells y a todos los turnos en curso en esa máquina, así que espere hasta que terminen su trabajo.

### La tecla de la terminal Quake no hace nada {#the-key-for-the-quake-terminal-does-nothing}

En un teclado japonés, esta tecla puede cambiar el método de entrada. Elija otra tecla para **Toggle Quake Terminal** en **Preferences → Keyboard Shortcuts**.

### El nombre de la pestaña aparece atenuado {#the-name-of-the-tab-is-faded}

La máquina está sin conexión, o su dispositivo perdió la conexión. El shell puede seguir en ejecución. LeapMux vuelve a mostrar su salida cuando se restablece la conexión.

## Páginas relacionadas {#related}

- [Iniciar un agente](/docs/agents/start-an-agent/): cómo elegir una carpeta y los demás campos del lanzador.
- [Atajos de teclado](/docs/preferences/keyboard-shortcuts/): todas las teclas que funcionan en una terminal.
- [Preferencias](/docs/preferences/settings/): las fuentes, los colores y la terminal Quake.
