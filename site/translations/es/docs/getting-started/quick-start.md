---
title: "Inicio rápido"
description: "Instale LeapMux y ejecute en unos cinco minutos dos agentes en paralelo, cada uno en su worktree de Git. Después, revise un cambio y termine el trabajo."
type: docs
weight: 2
source_blob: 28be10180eb182b6663e308e8285a739b4351072
---

En unos cinco minutos, instalará LeapMux y ejecutará dos agentes de programación en paralelo en un mismo repositorio. Después, revisará un cambio y terminará el trabajo. Cada agente trabaja en su propia carpeta y en su propia rama, de modo que ninguno sobrescribe los archivos del otro.

## Antes de empezar {#before-you-begin}

Necesita lo siguiente:

- **Un equipo compatible:** un Mac con Apple silicon, un PC con Windows (x64) o un equipo con Linux (x64 o ARM64).
- **Un agente de programación que funcione en su terminal:** Abra una ventana de terminal nueva y ejecute el comando de su agente, como `claude --version` o `codex --version`. Inicie sesión en el agente allí, porque LeapMux usa esa sesión y su suscripción. En Windows, use PowerShell para esta comprobación. LeapMux no encuentra un agente que usted haya instalado solo en WSL. Consulte los [agentes compatibles](/agents/).
- **Un repositorio de Git:** Está en este equipo y tiene al menos un commit.

## Ejecutar dos agentes {#run-two-agents}

{{% steps %}}

### Instalar y abrir LeapMux {#install-and-open-leapmux}

Siga las instrucciones de la pestaña de su sistema operativo. Para usar un navegador web en lugar de la aplicación de escritorio, siga las de la última pestaña.

LeapMux Desktop se abre con una pantalla de inicio. Deje seleccionada en ella la opción **Solo**. El modo Solo ejecuta todo en este equipo y no necesita ninguna cuenta.

{{< screenshot src="launcher-view" alt="La primera pantalla de LeapMux con las tarjetas Solo y Distributed y el botón Connect. La tarjeta Solo está seleccionada." caption="La pantalla de inicio de LeapMux Desktop." >}}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [Descargue LeapMux para macOS](/download/#macos), abra el archivo `.dmg` y arrastre **LeapMux Desktop** a la carpeta Aplicaciones (Applications). Si usa Homebrew, ejecute este comando en su lugar:

   {{< install-command kind="homebrew-desktop" >}}

2. Abra **LeapMux Desktop**. La primera vez, la pantalla de inicio muestra también la tarjeta **Full Disk Access required** (se requiere acceso total al disco). LeapMux necesita este permiso para leer las carpetas de su carpeta personal.
3. Haga clic en **Open System Settings** y active **LeapMux Desktop** en la lista. Después, LeapMux se reinicia automáticamente.
4. Haga clic en **Connect**.
{{< /tab >}}

{{< tab name="Windows" >}}
1. [Descargue LeapMux para Windows](/download/#windows) y ejecute el archivo `.msi`. No necesita permisos de administrador.
2. El instalador no tiene firma de código. Si Windows advierte de un editor desconocido, puede [comprobar el archivo](/docs/getting-started/installation/#install-leapmux-desktop). Después, haga clic en “Más información” (More info) y en “Ejecutar de todas formas” (Run anyway).
3. Abra **LeapMux Desktop** desde el menú Inicio (Start) y haga clic en **Connect**.
{{< /tab >}}

{{< tab name="Linux" >}}
1. En Debian o Ubuntu, [descargue el paquete `.deb`](/download/#linux). Para otra distribución, use la [AppImage](/docs/getting-started/installation/#install-leapmux-desktop).
2. En la carpeta de la descarga, instale el paquete:

   ```sh
   sudo apt install ./leapmux-desktop_*.deb
   ```

3. Abra **LeapMux Desktop** desde el menú de su escritorio y haga clic en **Connect**.
{{< /tab >}}

{{< tab name="Navegador web" >}}
1. En macOS o Linux, instale el comando `leapmux`. Para Windows, use el [archivo comprimido](/download/#install-from-an-archive).

   {{< install-command kind="install-script" >}}

2. Inicie LeapMux:

   ```sh
   leapmux up
   ```

   Si su terminal no encuentra `leapmux`, ejecute `~/.local/bin/leapmux up`.

3. El comando pregunta cuándo se debe iniciar LeapMux automáticamente. Presione Enter para aceptar la respuesta sugerida: cuando usted inicie sesión o, en un servidor Linux sin escritorio, cuando se inicie el equipo.
4. En `Apply this configuration? [y/N]`, escriba `y`. Si solo presiona Enter, LeapMux no se inicia. En Windows, LeapMux también le pide la contraseña de su cuenta de Windows.
5. Cuando el comando muestre `Solo started.`, abra `http://127.0.0.1:4327` en su navegador.
6. Escriba dos veces una contraseña nueva para la cuenta `solo` y haga clic en **Set Password**.

En un servidor, es posible que `sudo` le pida su contraseña en el paso 4. Antes del paso 5, ejecute `ssh -L 4327:127.0.0.1:4327 <user>@<server>` en su propio equipo y deje abierta esa terminal. Después, abra la dirección en su propio navegador.
{{< /tab >}}
{{< /tabs >}}

Ahora aparece el encabezado **Start Working** con un formulario debajo. La documentación llama lanzador a este formulario.

### Iniciar el primer agente {#start-the-first-agent}

En el formulario, deje seleccionada la opción **Agent**. La fila situada encima del campo de mensaje indica dónde trabaja el agente. La fila situada debajo indica qué agente usa.

{{< screenshot src="quick-start-launcher" alt="El formulario con el encabezado Start Working: el repositorio payments-api está seleccionado, el botón de la rama muestra Create New Worktree, el nombre de la rama es explore y el campo de mensaje contiene el mensaje para el agente" caption="El formulario antes de hacer clic en **Send**." >}}

1. Haga clic en el botón de carpeta situado encima del campo de mensaje. Muestra el nombre de su carpeta personal.
2. Haga clic en su carpeta personal para abrirla y continúe hasta su repositorio. También puede escribir la ruta en el cuadro situado encima de la lista. Después, haga clic en **Use Folder**. Aparece un botón de rama, como `main · Use Current State`.
3. Haga clic en el botón de la rama y seleccione **Create New Worktree**.
4. En **Branch name**, sustituya el nombre sugerido por `explore`.
5. Compruebe el agente que aparece debajo del campo de mensaje. Para usar otro agente o modelo, haga clic en su nombre.
6. Escriba este mensaje y haga clic en **Send**:

   ```text
   Read this repository, and tell me in five sentences what it does. Do not change any file.
   ```

Se abre un chat, y el agente empieza a leer archivos. La barra lateral izquierda muestra un espacio de trabajo nuevo, que contiene sus pestañas. El título de ese espacio de trabajo es el comienzo de su mensaje. LeapMux elige el nombre del agente, como `Agent Gabe`.

Un worktree es una segunda carpeta del mismo repositorio, con su propia rama. LeapMux lo crea junto a su repositorio, en `<repository>-worktrees/explore`.

Dos elementos pueden requerir su respuesta:

- **Una solicitud de aprobación encima del campo de mensaje:** Un agente puede preguntar antes de ejecutar un comando o modificar un archivo. Haga clic en **Allow** o en **Deny**. Consulte [Permisos y aprobaciones](/docs/agents/permissions/).
- **Una barra en la parte superior de LeapMux Desktop:** Ofrece herramientas para usar fuera de LeapMux. Haga clic en **Not Now**. Puede [configurarlas más adelante](/docs/cli/developer-tools/).

### Iniciar el segundo agente {#start-the-second-agent}

1. En la barra de pestañas situada encima del chat, haga clic en **New Agent** (el icono con las estrellas). El formulario se abre de nuevo con el mismo repositorio.
2. Haga clic en el botón de la rama y seleccione **Create New Worktree**.
3. En **Branch name**, sustituya el nombre sugerido por `readme-fix`.
4. Escriba este mensaje y haga clic en **Send**:

   ```text
   Improve one unclear sentence in the README file. Do not change any other file, and do not commit.
   ```

La barra de pestañas contiene ahora dos pestañas. Ambos agentes trabajan al mismo tiempo.

### Mostrar ambos agentes uno junto al otro {#show-both-agents-side-by-side}

1. En el extremo derecho de la barra de pestañas, haga clic en **Split Vertically** (el icono con dos columnas). A la derecha se abre un tile nuevo y vacío. Un tile es un área de la ventana con su propia barra de pestañas.
2. Arrastre la pestaña del segundo agente a la barra de pestañas del tile nuevo.

{{< screenshot src="quick-start-split" alt="La ventana de LeapMux con dos tiles: el primer agente describe el repositorio a la izquierda, y el segundo agente muestra su cambio en el archivo README a la derecha" caption="Dos agentes en un mismo repositorio, cada uno con su propio tile, su carpeta y su rama." >}}

El campo de mensaje de la parte inferior de la ventana pertenece al chat en el que hizo clic por última vez. La documentación llama composer a este campo de mensaje.

### Revisar el cambio {#review-the-change}

1. Espere hasta que aparezca la línea “Turn ended” (turno finalizado) debajo de la respuesta del segundo agente y haga clic en su chat.
2. En la barra lateral derecha, en **Files**, seleccione **Changed**. La lista muestra los archivos que difieren del último commit de este worktree.
3. Haga clic en el archivo README. Se abre en una pestaña nueva que cubre el chat y que muestra el texto anterior y el nuevo.

Si quiere una corrección, haga clic en la pestaña del agente para volver a ver el chat y envíe un mensaje. También puede [enviar líneas del diff con una nota](/docs/guides/review-a-change/).

### Terminar el trabajo {#finish-the-work}

1. Vuelva a la pestaña del segundo agente y envíe este mensaje:

   ```text
   Commit your change with a clear message.
   ```

2. Cuando vuelva a aparecer “Turn ended”, cierre la pestaña del archivo README y, después, la pestaña del agente. Se abre el cuadro de diálogo **Close Last Tab**, porque ninguna otra pestaña usa este worktree.
3. Si el cuadro de diálogo muestra **Push**, haga clic en ese botón para enviar la rama a `origin`. El cuadro de diálogo permanece abierto.
4. Haga clic en uno de estos botones, y vuelva a hacer clic en él para confirmar:
   - **Close Anyway** conserva la carpeta y la rama en su disco.
   - **Delete Worktree** elimina la carpeta y la rama. Si no envió la rama al repositorio remoto ni la fusionó, pierde sus commits.
5. Cierre la pestaña del primer agente. Ese agente no modificó nada, así que haga clic en **Delete Worktree** y confirme.

LeapMux no tiene ningún botón para crear un pull request. Pida al agente que abra uno antes de cerrar su pestaña.

### Mantener los agentes en marcha {#keep-the-agents-running}

Los agentes trabajan solo mientras LeapMux está en ejecución y el equipo no está suspendido.

- **En LeapMux Desktop:** LeapMux se cierra cuando usted cierra su ventana, y sus agentes se detienen. Para mantenerlos en marcha, haga clic en el botón **Menu**, en la parte superior izquierda, y abra **Preferences → Desktop**. Active **Menu bar icon** en macOS, o **Tray icon** en Windows y Linux.
- **En un navegador web:** Puede cerrar el navegador, y sus agentes siguen en marcha. Si eligió iniciar LeapMux al iniciar sesión, LeapMux se detiene cuando usted cierra la sesión del equipo.

Cuando vuelve a iniciar LeapMux, sus pestañas y conversaciones aparecen de nuevo. La página [Qué se detiene y qué sigue en marcha](/docs/machines/keep-agents-running/) enumera todos los casos.

{{% /steps %}}

## Si algo sale mal {#if-something-goes-wrong}

- **Falta su agente, o aparece “No agents available” (no hay agentes disponibles):** Compruebe que el comando del agente funciona en una ventana de terminal nueva. Después, abra el menú de agentes situado debajo del campo de mensaje y haga clic en el botón de actualización, en la parte superior de la lista. La página [Resolver problemas de agentes y terminales](/docs/troubleshooting/agents-and-terminals/) contiene más comprobaciones.
- **No aparece ningún botón de rama:** La carpeta que seleccionó no es la carpeta raíz de un repositorio de Git. Seleccione la carpeta que contiene `.git`.
- **En un Mac, no puede hacer clic en Connect:** LeapMux todavía no tiene acceso total al disco. Repita el paso 3 de la pestaña de macOS.
- **Un agente no puede compilar ni probar su proyecto:** Un worktree nuevo contiene solo los archivos de su último commit, por lo que no tiene la carpeta `node_modules` ni el archivo `.env`. La sección [Preparar un worktree nuevo](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) muestra un mensaje que pide al agente que los añada.

## Siguientes pasos {#next-steps}

- [Ejecutar agentes en paralelo](/docs/guides/parallel-agents/): asigne una tarea más grande a varios agentes.
- [Revisar un cambio y enviar comentarios](/docs/guides/review-a-change/): cite líneas de un diff al agente y envíe el resultado al repositorio remoto.
- [Cómo funciona LeapMux](/docs/getting-started/how-it-works/): conozca los pocos términos que usa el resto de la documentación.
- [Elegir un tipo de instalación](/docs/getting-started/choose-a-setup/): añada otra máquina, un teléfono o varias personas.
