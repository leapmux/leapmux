---
title: "Instalar LeapMux"
description: "Instale LeapMux Desktop o el comando leapmux en macOS, Windows y Linux. Consulte los requisitos y cómo abrirlo por primera vez, actualizarlo y desinstalarlo."
type: docs
weight: 3
source_blob: 9cf69debdc6eccdd683d890207253298ae5b447b
---

Esta página describe todas las formas de instalar LeapMux en un equipo. Para instalarlo e iniciar enseguida sus primeros agentes, siga los pasos de [Inicio rápido](/docs/getting-started/quick-start/).

- **LeapMux Desktop:** una aplicación con su propia ventana. Elíjala para el equipo en el que trabaja.
- **El comando `leapmux`:** LeapMux se ejecuta en segundo plano, y usted lo usa en un navegador web. Elíjalo para un servidor o para un equipo en el que los agentes deban ejecutarse sin una aplicación abierta.

Ambos muestran la misma interfaz. La página [Elegir un tipo de instalación](/docs/getting-started/choose-a-setup/) los compara.

## Requisitos {#requirements}

| Sistema | LeapMux Desktop | El comando `leapmux` |
| --- | --- | --- |
| macOS con Apple silicon | Sí | Sí |
| macOS con Intel | No | Solo [compilado a partir del código fuente](#other-ways-to-install) |
| Windows en x64 | Sí | Sí |
| Linux en x64 o ARM64 | Sí | Sí |

También necesita:

- Al menos un [agente de programación compatible](/agents/), instalado y con la sesión iniciada en el equipo que lo ejecuta. LeapMux no instala ningún agente. En Windows, instale el agente en el propio Windows, porque LeapMux no encuentra un agente que esté solo en WSL.
- Git, si quiere asignar a cada agente su propio worktree.

## Instalar LeapMux Desktop {#install-leapmux-desktop}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [Descargue el archivo `.dmg`](/download/#macos) y ábralo.
2. Arrastre **LeapMux Desktop** a la carpeta Aplicaciones (Applications).

Con [Homebrew](https://brew.sh/), ejecute este comando en su lugar:

{{< install-command kind="homebrew-desktop" >}}
{{< /tab >}}

{{< tab name="Windows" >}}
1. [Descargue el archivo `.msi`](/download/#windows).
2. El instalador no tiene firma de código. Para comprobar el archivo antes de ejecutarlo, abra PowerShell en la carpeta de la descarga y calcule su suma de comprobación SHA-256:

   ```powershell
   Get-FileHash .\LeapMuxDesktop_*_x64.msi
   ```

   El valor que aparece debajo de `Hash` debe coincidir con la suma de comprobación de la [página de descargas](/download/#windows). La diferencia entre mayúsculas y minúsculas no importa.
3. Ejecute el archivo. LeapMux se instala para su cuenta, sin permisos de administrador. Si Windows advierte de un editor desconocido, haga clic en “Más información” (More info) y, después, en “Ejecutar de todas formas” (Run anyway).

El instalador también añade el comando `leapmux` a su `PATH`.
{{< /tab >}}

{{< tab name="Linux" >}}
LeapMux Desktop necesita la versión 2.39 o posterior de glibc, la biblioteca de C del sistema. Ubuntu 24.04, Debian 13 y las versiones posteriores cumplen este requisito. Para ver la versión de glibc de su sistema, ejecute `ldd --version`. En un sistema más antiguo, [instale en su lugar el comando `leapmux`](#install-the-leapmux-command) y use LeapMux en el navegador web. El comando no necesita glibc.

Hay dos paquetes, y puede [descargar ambos](/download/#linux):

- **`.deb`, para Debian y Ubuntu:** Este paquete también instala el comando `leapmux`. En la carpeta de la descarga, ejecute:

  ```sh
  sudo apt install ./leapmux-desktop_*.deb
  ```

- **`.AppImage`, para otras distribuciones:** un solo archivo que se ejecuta sin instalación. En la carpeta de la descarga, ejecute:

  ```sh
  chmod +x leapmux-desktop_*.AppImage
  ./leapmux-desktop_*.AppImage
  ```

  Si la AppImage indica que no encuentra `fusermount`, añada la opción `--appimage-extract-and-run` al segundo comando.

La AppImage no contiene el comando `leapmux`. Sus agentes funcionan, pero no pueden iniciar otros agentes ni enviarles mensajes, y las [Agent Skills](/docs/cli/agent-skills/) no funcionan. Para disponer de estas funciones, [instale también el comando `leapmux`](#install-the-leapmux-command).
{{< /tab >}}
{{< /tabs >}}

## Abrir LeapMux Desktop por primera vez {#open-leapmux-desktop-for-the-first-time}

{{< screenshot src="launcher-view" alt="La pantalla de inicio de LeapMux Desktop con las tarjetas Solo y Distributed" caption="La pantalla de inicio. La opción Solo ejecuta todo en este equipo." >}}

Haga clic en **Solo** para iniciar LeapMux en este equipo. En macOS, si la aplicación le solicita acceso, [conceda acceso total al disco (Full Disk Access)](/docs/getting-started/operating-system-permissions/#full-disk-access) a **LeapMux Desktop**. También puede activar **Computer Use**. Haga clic en **Launch** para reiniciar la aplicación una vez.

Para usar el Hub de su equipo de trabajo, haga clic en **Distributed**. Escriba la dirección en **Hub URL** y haga clic en **Connect**. Para cambiar su elección, haga clic en **Back** o presione `Escape`.

LeapMux recuerda su elección. Para cambiarla más adelante, haga clic en el botón **Menu**, en la parte superior izquierda, y seleccione **Switch Mode…**.

En macOS, la aplicación no instala el comando `leapmux` para la terminal de su sistema. Para añadirlo, abra **Preferences → Developer Tools** y active el interruptor **Terminal**. La página [Configurar las herramientas de desarrollo](/docs/cli/developer-tools/) explica estas herramientas.

## Instalar el comando `leapmux` {#install-the-leapmux-command}

En macOS y Linux, el script de instalación descarga el programa, verifica su suma de comprobación SHA-256 e instala `leapmux` y su nombre corto `lmx` en `~/.local/bin`. En macOS, ambos comandos apuntan a un archivo dentro de `LeapMux Service.app` en esa carpeta. Al actualizar, el instalador reemplaza el ejecutable independiente por un enlace. La aplicación incluye LeapMux Computer Use. En Linux, el instalador coloca `leapmux-computer-use` junto a los comandos.

{{< install-command kind="install-script" >}}

Puede [leer el script](/install.sh) antes de ejecutarlo. Tres variables cambian lo que hace. Defínalas para `sh`, como en `curl … | LEAPMUX_CHANNEL=prerelease sh`:

- `LEAPMUX_INSTALL_DIR` indica otra carpeta para el programa.
- `LEAPMUX_CHANNEL` selecciona `stable` o `prerelease`. Sin esta variable, el script instala la versión estable más reciente, o la versión preliminar más reciente mientras no exista ninguna versión estable.
- `LEAPMUX_VERSION` instala una versión concreta: un número de versión como `1.2.3`, o la etiqueta de una versión preliminar como `prerelease-20261222-083440`. Búsquela en la [lista de versiones](https://github.com/leapmux/leapmux/releases). Solo las tres versiones preliminares más recientes siguen disponibles. No combine esta variable con `LEAPMUX_CHANNEL`.

Con [Homebrew](https://brew.sh/), ejecute este comando en su lugar:

{{< install-command kind="homebrew-cli" >}}

En Windows, o si prefiere no usar un script, [use un archivo comprimido](/download/#install-from-an-archive).

Compruebe la instalación:

```sh
leapmux --version
```

Después, inicie LeapMux y responda a sus dos preguntas:

```sh
leapmux up
```

La página [Inicio rápido](/docs/getting-started/quick-start/#install-and-open-leapmux) explica las preguntas y la primera visita en el navegador. Para un servidor que usan varias personas, continúe con [Elegir un tipo de instalación](/docs/getting-started/choose-a-setup/#a-team).

## Actualizar {#update}

LeapMux no se actualiza por sí solo. Una actualización detiene los agentes que estén trabajando en ese momento. Normalmente, sus espacios de trabajo y conversaciones se conservan.

{{< callout type="warning" >}}
LeapMux es software en versión preliminar, y es posible que una versión nueva no pueda leer la base de datos de la anterior. Si necesita sus conversaciones, salga de LeapMux o ejecute `leapmux down`, y copie la carpeta `~/.local/share/leapmux/solo` antes de la actualización. En Windows, la carpeta es `%LOCALAPPDATA%\leapmux\data\solo`.
{{< /callout >}}

- **LeapMux Desktop:** Salga de la aplicación, descargue el instalador más reciente e instálelo sobre la versión anterior. Con Homebrew, ejecute `brew upgrade`.
- **El comando `leapmux`:** Ejecute de nuevo el script de instalación, o ejecute `brew upgrade`. Después, reinicie LeapMux, porque la versión anterior sigue en ejecución:

  ```sh
  leapmux down
  leapmux up
  ```

En el caso de un servidor, lea primero [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/). Esa página explica la copia de seguridad, el orden de las máquinas y cómo volver a la versión anterior.

Un paquete de Homebrew pertenece a un solo canal de versiones. Un paquete con el sufijo `@prerelease` recibe solo versiones preliminares. Para cambiar al canal estable, desinstale ese paquete antes de instalar el otro.

## Desinstalar {#remove}

1. Elimine lo que LeapMux guardó fuera de sus propias carpetas:
   - **Developer Tools:** En **Preferences → Developer Tools**, desactive **Terminal** y **Coding agents**.
   - **Start at login:** En LeapMux Desktop, abra **Preferences → Desktop** y desactive **Start at login**. Si usa la misma cuenta en otros equipos, seleccione primero **Override on This Device** junto al ajuste. Así, los demás equipos lo conservan.
   - **Contraseñas y frases de contraseña de SSH guardadas:** En el almacén de contraseñas de su sistema operativo, como el llavero de macOS (Keychain), elimine las entradas de `LeapMux SSH Credentials`.
2. Si usa `leapmux up`, detenga LeapMux y elimine su servicio en segundo plano:

   ```sh
   leapmux down
   leapmux daemon solo disable
   ```

3. Salga de LeapMux Desktop y elimine el programa:
   - **macOS:** Mueva **LeapMux Desktop** a la Papelera (Trash). Si activó Computer Use, cada Worker conserva su copia de **LeapMux Computer Use** en su directorio de datos. Para eliminar solo esa copia, elimine `LeapMux Computer Use.app` de ese directorio. En modo Solo, el directorio predeterminado del Worker es `~/.local/share/leapmux/solo/worker`. Para revocar el acceso, desactive [los dos permisos](/docs/getting-started/operating-system-permissions/#computer-use) en Ajustes del Sistema (System Settings).
   - **Windows:** Desinstale **LeapMux Desktop** en la configuración de Windows.
   - **Debian y Ubuntu:** Ejecute `sudo apt remove leapmux-desktop`.
   - **`.AppImage`:** Elimine el archivo.
   - **Script de instalación:** En `~/.local/bin`, elimine `leapmux` y `lmx`. En macOS, elimine también `LeapMux Service.app`. En Linux, elimine también `leapmux-computer-use`.
   - **Homebrew:** Ejecute `brew uninstall` con el nombre del paquete. En un Mac, si elimina uno de los paquetes, se conservan el otro paquete y los datos que comparten.
4. Para eliminar también sus espacios de trabajo, conversaciones y logs, elimine las carpetas de datos. Este paso no se puede deshacer.
   - **macOS y Linux:** `~/.config/leapmux`, `~/.local/share/leapmux`, `~/.local/state/leapmux` y `~/.cache/leapmux`
   - **Windows:** `%APPDATA%\leapmux` y `%LOCALAPPDATA%\leapmux`

   Para eliminar solo los logs de LeapMux Desktop, elimine la carpeta `desktop/logs` en `~/.local/state/leapmux`, o en `%LOCALAPPDATA%\leapmux\state` en Windows.
5. La ventana de LeapMux Desktop guarda una copia de los mensajes y del código que usted ha visto. Elimine también estas carpetas:
   - **macOS:** `~/Library/WebKit/dev.leapmux.desktop` y `~/Library/Caches/dev.leapmux.desktop`
   - **Linux:** `~/.local/share/dev.leapmux.desktop`
   - **Windows:** `%LOCALAPPDATA%\dev.leapmux.desktop`

Si usó LeapMux en un navegador web, borre en ese navegador los datos del sitio que corresponden a la dirección de LeapMux.

Los worktrees que creó LeapMux son worktrees normales de Git. Permanecen en su disco hasta que usted los elimine.

## Otras formas de instalar {#other-ways-to-install}

- **Contenedor:** La página [Ejecutar en un contenedor](/docs/self-hosting/containers/) muestra las imágenes para un servidor. Una imagen no contiene ningún agente de programación, por lo que debe añadir uno.
- **Compilar a partir del código fuente:** El archivo [CONTRIBUTING.md](https://github.com/leapmux/leapmux/blob/main/CONTRIBUTING.md) enumera las herramientas y los comandos de compilación.

## Si algo sale mal {#if-something-goes-wrong}

- **La pantalla de inicio no le permite continuar, o la aplicación no se abre:** Consulte [Resolver problemas de LeapMux Desktop](/docs/troubleshooting/desktop-app/).
- **Su terminal no encuentra `leapmux`:** Abra una ventana de terminal nueva. Si el problema continúa, añada a su `PATH` la carpeta que mostró el script de instalación.
- **`leapmux up` no se inicia:** Consulte [Resolver problemas de servicios y contenedores](/docs/troubleshooting/services-and-containers/).
