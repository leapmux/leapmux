---
title: "Resolver problemas de LeapMux Desktop"
description: "Soluciones cuando Connect sigue desactivado, la pantalla de inicio muestra un error, los agentes se detienen con la ventana o falta el comando leapmux."
type: docs
weight: 1
source_blob: 4e3e5fc670d8ecc6278343ab4fced998ed59a90e
---

Esta página le ayuda cuando LeapMux Desktop no se inicia, no se conecta o detiene sus agentes. Haga todas las comprobaciones en el equipo que presenta el problema.

La **pantalla de inicio** es la primera pantalla de LeapMux Desktop, con las tarjetas **Solo** y **Distributed**.

## La pantalla de inicio solicita acceso total al disco (macOS) {#the-start-screen-asks-for-full-disk-access-macos}

La pantalla de inicio muestra la tarjeta **Full Disk Access required**, y no puede hacer clic en **Connect**.

En modo Solo, LeapMux Desktop ejecuta sus agentes en este Mac y muestra las carpetas de su carpeta personal. macOS bloquea algunas de estas carpetas hasta que usted conceda acceso a LeapMux Desktop.

1. En la tarjeta, haga clic en **Open System Settings**. Se abre la página de acceso total al disco (Full Disk Access).
2. Active **LeapMux Desktop** en la lista.
3. Vuelva a LeapMux Desktop. Se reinicia automáticamente un momento después, y **Connect** funciona.

No necesita este acceso para **Distributed**, porque en ese caso sus agentes se ejecutan en otras máquinas. La excepción es el ajuste **Run local Worker on this device**, que también ejecuta agentes en este Mac. Si falta el acceso, **Preferences → Desktop** muestra una advertencia con el botón **Open Settings**. Después de conceder el acceso, salga de LeapMux Desktop y vuelva a abrirlo.

## La pantalla de inicio muestra “the data directory is in use by another instance” {#the-start-screen-says-the-data-directory-is-in-use-by-another-instance}

LeapMux ya se está ejecutando en este equipo, normalmente porque usted lo inició con `leapmux up`. LeapMux Desktop en modo Solo usa los mismos datos que `leapmux up`, por lo que solo uno de los dos puede ejecutarse a la vez.

Para ver la instancia en ejecución, escriba este comando en una terminal:

```sh
leapmux daemon solo status
```

Después, elija una de estas opciones:

- **Conservar la instancia en ejecución.** Seleccione **Distributed** en la pantalla de inicio, escriba `http://127.0.0.1:4327`, haga clic en **Connect** e inicie sesión. También puede abrir esta dirección en un navegador web. Verá los mismos espacios de trabajo.
- **Usar LeapMux Desktop.** Esto detiene los agentes y las terminales de la instancia en ejecución. Ejecute estos dos comandos y vuelva a hacer clic en **Connect**:

  ```sh
  leapmux down
  leapmux daemon solo disable
  ```

  El segundo comando elimina el servicio en segundo plano. Si no lo ejecuta, el servicio se inicia de nuevo cuando usted inicia sesión en el equipo o cuando el equipo arranca, y vuelve a aparecer este error.

Si `leapmux daemon solo status` no muestra ninguna instancia en ejecución, o si nunca instaló el comando `leapmux`, sigue activa una parte de una ejecución anterior de LeapMux Desktop. Reinicie el equipo.

## La pantalla de inicio muestra “cannot reach Hub” {#the-start-screen-says-cannot-reach-hub}

LeapMux Desktop no encontró ningún Hub en la dirección que escribió para **Distributed**.

1. Abra la misma dirección en un navegador web de este equipo.
2. Si el navegador no muestra ninguna página de LeapMux, el Hub no está en ejecución o su red no llega hasta él. Compruebe su VPN y pregunte a la persona que administra el Hub.
3. Si el navegador muestra la página, compare las dos direcciones. LeapMux Desktop usa `https://` cuando se omite la primera parte. Para un Hub sin HTTPS, escriba la dirección completa, como `http://192.168.1.20:4327`.

## La aplicación se abre en el modo equivocado o con el Hub equivocado {#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub}

Al iniciarse, LeapMux Desktop se conecta a la última opción que usted eligió. Para elegir de nuevo, haga clic en el botón **Menu** (☰) y, después, en **Switch Mode…**. Si ve la página de inicio de sesión de un Hub, haga clic en **Switch Mode…** al final de la página. Aparece la pantalla de inicio.

El cambio de modo detiene los agentes y las terminales que LeapMux Desktop ejecuta en este equipo. Si alguno de ellos sigue trabajando, LeapMux pide confirmación antes.

## Mis agentes se detuvieron al cerrar la ventana {#my-agents-stopped-when-i-closed-the-window}

Al cerrar la ventana, se cierra LeapMux Desktop, y los agentes que ejecuta se detienen con él. Para evitarlo:

1. Abra **Preferences → Desktop**.
2. Active **Menu bar icon** en macOS o **Tray icon** en Windows y Linux.

A partir de ese momento, cerrar la ventana solo la oculta. Para volver a verla, seleccione **Show LeapMux** en el menú del icono.

Sus conversaciones no se han perdido. Abra LeapMux Desktop y seleccione la pestaña del agente. LeapMux no repite un turno que quedó interrumpido. Si ve **Resume** encima del composer, que es el campo de mensaje del chat, haga clic en ese botón. Después, envíe un mensaje como “Continúe donde se detuvo”. La página [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/) enumera todos los demás casos, como la suspensión y el cierre de sesión.

## El icono de la bandeja no aparece en Linux {#the-tray-icon-does-not-appear-on-linux}

**Preferences → Desktop** muestra “LeapMux could not create a tray icon on this desktop” debajo de **Tray icon**. Su sistema no tiene ninguna biblioteca para este tipo de iconos.

1. Instale la biblioteca. En Debian y Ubuntu, ejecute `sudo apt install libayatana-appindicator3-1`.
2. En **Preferences → Desktop**, desactive **Tray icon** y vuelva a activarlo.

Hasta que aparezca el icono, al cerrar la ventana también se cierra LeapMux Desktop.

## El lanzador muestra “No agents available” {#the-launcher-shows-no-agents-available}

El lanzador es el formulario que abre una pestaña. LeapMux Desktop no instala agentes. Encuentra los agentes que funcionan en su propio shell en este equipo. En Windows, este shell es PowerShell, por lo que LeapMux no encuentra un agente que usted instaló solo en WSL.

Abra una pestaña de terminal en LeapMux e inicie allí su agente, por ejemplo con `claude`. Si funciona, haga clic en **Refresh Agents and Models** en el menú de agentes del lanzador. Si el shell no encuentra el comando, consulte [Resolver problemas de agentes y terminales](/docs/troubleshooting/agents-and-terminals/).

## Una terminal indica que no se encuentra `leapmux` {#a-terminal-says-that-leapmux-is-not-found}

Esta sección trata de su propia terminal, fuera de LeapMux. Lo que debe hacer depende de cómo instaló LeapMux Desktop:

- **macOS:** Abra **Preferences → Developer Tools**. En la fila de este equipo, active el interruptor de la columna **Terminal**. Después, abra una ventana de terminal nueva.
- **Windows y el paquete `.deb` en Linux:** El instalador añade el comando. Abra una ventana de terminal nueva.
- **El archivo `.AppImage` en Linux:** No contiene el comando, por lo que tampoco lo incluyen las pestañas de terminal de LeapMux. [Instale también el comando `leapmux`](/docs/getting-started/installation/#install-the-leapmux-command).

## LeapMux Desktop no se abre {#leapmux-desktop-does-not-open}

Inicie la aplicación desde una terminal. En macOS y Linux, muestra allí sus errores.

{{< tabs >}}
{{< tab name="macOS" >}}
```sh
"/Applications/LeapMux Desktop.app/Contents/MacOS/LeapMux Desktop"
```
{{< /tab >}}
{{< tab name="Linux" >}}
```sh
leapmux-desktop
```

Si usa el archivo `.AppImage`, ejecute el propio archivo. Si indica que no encuentra `fusermount`, añada la opción `--appimage-extract-and-run`.

Si la salida contiene ``version `GLIBC_2.39' not found``, su sistema es demasiado antiguo para LeapMux Desktop. La página [Instalar LeapMux](/docs/getting-started/installation/#install-leapmux-desktop) indica qué sistemas son compatibles y qué puede usar en uno más antiguo.
{{< /tab >}}
{{< tab name="Windows" >}}
En Windows, la aplicación no muestra nada en una terminal. En su lugar, lea su [archivo de log](#where-the-log-of-leapmux-desktop-is). Después, vuelva a ejecutar el [instalador](/download/#windows). La aplicación necesita Microsoft Edge WebView2, y el instalador lo añade si falta.
{{< /tab >}}
{{< /tabs >}}

Adjunte la salida y el [archivo de log](#where-the-log-of-leapmux-desktop-is) a su [informe](/docs/troubleshooting/#report-a-problem).

## Dónde está el log de LeapMux Desktop {#where-the-log-of-leapmux-desktop-is}

LeapMux Desktop escribe un archivo de log en cada inicio. En modo Solo, el archivo también contiene los mensajes del Hub y del Worker que se ejecutan dentro de la aplicación.

Para abrir la carpeta, haga clic en el botón **Menu** (☰), seleccione **About LeapMux Desktop…** y haga clic en **Open Log Folder**. El cuadro de diálogo también muestra la ruta del archivo actual. La pantalla de inicio muestra la misma ruta y el mismo botón debajo de un error.

Si la aplicación no se abre, abra usted mismo la carpeta:

| Sistema | Carpeta |
| --- | --- |
| macOS y Linux | `~/.local/state/leapmux/desktop/logs` |
| Windows | `%LOCALAPPDATA%\leapmux\state\desktop\logs` |

Si ordena los archivos por nombre, el más reciente es el último. LeapMux Desktop conserva los archivos del inicio actual y de los diez inicios anteriores. De cada inicio, conserva unos 12 MiB, en archivos que terminan en `.log`, `.log.1` y `.log.2`. El archivo `.log` es el más reciente de los tres.

LeapMux no escribe en este archivo ninguna contraseña, ningún token ni ningún texto de sus chats. El archivo sí contiene los nombres de carpetas y ramas, y las direcciones de su Hub y de sus túneles. También contiene mensajes de error de los agentes y de Git, y LeapMux no puede comprobar lo que escribe otro programa. Lea el archivo antes de enviárselo a alguien.

### Mensajes de la ventana {#messages-of-the-window}

El archivo de log no contiene los mensajes de la propia ventana, como un error al dibujar un chat. El Web Inspector los muestra, y solo mientras la aplicación está en ejecución.

1. Haga clic en el botón **Menu** (☰) y seleccione **Open Web Inspector**. También puede presionar `⌥⌘I` / `Ctrl+Alt+I`.
2. Seleccione la pestaña **Console** del inspector.
3. Para obtener más detalles, active **Debug logging** en **Preferences → Advanced**.
4. Repita los pasos que causan el problema y copie los mensajes.

Si usa `leapmux up` en lugar de la aplicación, `leapmux daemon solo logs` muestra el log.
