---
title: "Navegador en un Worker"
description: "Prepare una máquina para las pestañas de navegador: qué navegador ejecuta un Worker, qué necesita cada plataforma, a qué accede una página y qué límites hay."
type: docs
weight: 8
source_blob: ecab471f82766016e467c9932828294907c8de81
---

Una [pestaña de navegador](/docs/workspace/browser/) necesita un navegador en su Worker. El Worker descarga uno cuando alguien abre la primera pestaña de navegador, por lo que en macOS y en Windows (x64) usted no tiene que hacer nada. En Linux, el navegador necesita además bibliotecas del sistema, y un contenedor necesita una imagen con navegador. Esta página muestra cómo preparar una máquina de este tipo, a qué puede acceder una página y cómo establecer límites.

## Qué navegador se ejecuta {#which-browser-runs}

El Worker ejecuta uno de estos navegadores:

1. El navegador que usted define con `--browser-executable <path>`.
2. De lo contrario, una versión fija de Chrome for Testing. El Worker la descarga (unos 200 MB), la compara con una suma de comprobación SHA-256 conocida y la guarda en `~/.cache/leapmux/browser/chrome/`. En Windows, el directorio es `%LOCALAPPDATA%\leapmux\cache\browser\chrome`.

El Worker nunca ejecuta un Chrome, Chromium o Edge que encuentre en la máquina. Chrome for Testing es una aplicación independiente, y las políticas que su organización define para Chrome no se le aplican.

## Preparar la máquina {#prepare-the-machine}

| Plataforma | Preparación |
| --- | --- |
| macOS, y Windows en x64 | Nada |
| Debian y Ubuntu (x64 o arm64) | Siga los pasos que aparecen a continuación |
| Otro Linux con glibc, como Fedora | Instale las dependencias del paquete Chromium de la distribución |
| Alpine Linux | Ejecute `apk add chromium` y después defina `--browser-executable /usr/bin/chromium` |
| Un contenedor | Use una imagen `-browser`; consulte [Contenedores](#containers) |
| Cualquier otra plataforma | Instale Chromium o Chrome y después defina `--browser-executable <path>` |

En Debian y Ubuntu, ejecute estos comandos en la máquina del Worker, con el usuario que ejecuta el Worker:

1. Descargue ahora el navegador, porque el paso siguiente lee su lista de bibliotecas.

   ```sh
   leapmux daemon worker browser install
   ```

2. Instale las bibliotecas que necesita. Este comando requiere `sudo`.

   ```sh
   sudo apt-get install --no-install-recommends $(leapmux daemon worker browser deps)
   ```

3. Inicie el navegador una vez, igual que lo hace el Worker. El comando muestra la versión del navegador, o el motivo por el que no puede iniciarse.

   ```sh
   leapmux daemon worker browser check
   ```

4. Si la comprobación informa de un problema con el sandbox, continúe con la sección siguiente.

Si instala el navegador en otro directorio con `install --dir <path>`, indique también en `--browser-executable` la ruta que muestra el comando. El Worker no encuentra allí el navegador por sí solo.

### El sandbox en Ubuntu 23.10 y versiones posteriores {#the-sandbox-on-ubuntu-2310-and-later}

Un navegador ejecuta cada página en un sandbox (entorno aislado), para que una página maliciosa no pueda acceder al resto de la máquina. Ubuntu 23.10 y las versiones posteriores bloquean este sandbox para un navegador que no procede de un paquete (`kernel.apparmor_restrict_unprivileged_userns=1`). En ese caso, el navegador no se inicia.

Permita el sandbox con un perfil de AppArmor para el navegador. La guía de Chromium, [AppArmor User Namespace Restrictions](https://chromium.googlesource.com/chromium/src/+/main/docs/security/apparmor-userns-restrictions.md), describe el perfil. La ruta del navegador contiene su versión, así que escriba el perfil para todas las versiones que están dentro de `~/.cache/leapmux/browser/chrome/`.

{{< callout type="warning" >}}
**No desactive el sandbox para ahorrarse este trabajo.** Sin el sandbox, una página maliciosa puede aprovechar un error del navegador para ejecutar comandos con el usuario del Worker. Así, puede leer el código y las credenciales de ese usuario. Use `--browser-no-sandbox` solo en un contenedor, o donde el sandbox no pueda ejecutarse.
{{< /callout >}}

### Contenedores {#containers}

Use una imagen de LeapMux cuya etiqueta termine en `-browser`. Contiene un navegador, sus bibliotecas y fuentes para chino, japonés, coreano y emojis. Un contenedor con la configuración predeterminada no puede ejecutar el sandbox de un navegador, por lo que esta imagen lo desactiva. En ese caso, una página maliciosa puede acceder a todo el contenido del contenedor. Consulte [Ejecutar en un contenedor](/docs/self-hosting/containers/).

En una imagen propia, instale un navegador y ejecute el Worker con `--browser-no-sandbox`.

## Definir una opción {#set-an-option}

Defina cada opción en la línea de comandos de `leapmux daemon worker start`, como clave del archivo de configuración o como variable de entorno. Después, reinicie el Worker. El Worker integrado del modo Solo lee las mismas claves de `solo.yaml`. La página [Referencia de configuración](/docs/self-hosting/configuration-reference/) enumera todas las formas y los valores predeterminados.

| Qué quiere hacer | Opción |
| --- | --- |
| Desactivar las pestañas de navegador en este Worker | `--browser-enabled=false` |
| Prohibir la descarga del navegador | `--browser-download=false` |
| Ejecutar otro navegador | `--browser-executable <path>` |
| Mantener en ejecución más de 15 minutos un navegador que no se usa | `--browser-idle-timeout 4h` |
| Permitir más de 16 pestañas de navegador, o menos | `--browser-max-sessions 32` |
| No ofrecer nunca una ventana de navegador en este Mac | `--browser-window off` |

En modo Distributed, el Worker que LeapMux Desktop ejecuta en su equipo usa los valores predeterminados. No tiene opciones para el navegador.

## A qué puede acceder una página {#what-a-page-can-reach}

Una página accede a lo mismo que su Worker, porque todas las conexiones se inician en el Worker:

- **Permitido:** `localhost` del Worker, la red privada del Worker e Internet.
- **Rechazado:** las direcciones de enlace local (link-local), que incluyen la dirección de metadatos de los proveedores de nube (`169.254.169.254`), los nombres de estos servicios de metadatos y las direcciones de multidifusión.

Por tanto, una página puede abrir un servicio interno que no requiere iniciar sesión. Coloque un Worker en una red en la que los agentes y sus páginas puedan usar todo aquello a lo que tienen acceso.

Otras tres reglas se aplican a cada pestaña de navegador:

- **Un nombre conserva su tipo de dirección.** Cuando un nombre público apunta más tarde a `localhost` o a la red privada, el Worker rechaza la conexión. Esto detiene un ataque conocido como DNS rebinding.
- **Sin UDP:** El navegador no usa QUIC ni conexiones UDP para WebRTC.
- **Sin tráfico propio:** El Worker desactiva las solicitudes que Chrome for Testing envía a Google por iniciativa propia.

### Detrás de un proxy HTTP {#behind-an-http-proxy}

El navegador usa el proxy de la variable `HTTPS_PROXY` o `HTTP_PROXY` del Worker. Usa el proxy para todos los hosts excepto `localhost` y las direcciones del propio Worker. Enumere los hosts de su red privada en `NO_PROXY` para acceder a ellos directamente.

El proxy, y no el Worker, resuelve la dirección de cada nombre. El Worker no puede comprobar estas direcciones, así que configure el proxy para que rechace los hosts a los que una página no debe acceder.

### La red de otro Worker {#the-network-of-another-worker}

Un usuario puede ejecutar el navegador en un Worker y enviar sus conexiones desde otro Worker del mismo usuario. En ese caso, el otro Worker aplica las reglas de esta sección. No necesita ningún navegador, y `--browser-enabled=false` en él no impide este uso. Para impedirlo, [desactive en ese Worker el acceso desde sus otros Workers](/docs/self-hosting/managing-workers/#refuse-your-other-workers).

## Qué recursos usa un navegador {#what-a-browser-uses}

Un solo navegador compartido atiende todas las pestañas de navegador efímeras de un Worker. Cada perfil persistente activo ejecuta su propio proceso aislado de Chromium con un `--user-data-dir` dedicado dentro del directorio de datos del Worker. Un proceso de navegador se inicia cuando alguien abre una pestaña, y se detiene después de 15 minutos sin ninguna pestaña en uso. Como valor aproximado, 16 pestañas usan alrededor de 1,3 GB de memoria.

- **El número de pestañas:** El Worker permite 16 pestañas de navegador. Una pestaña cuenta desde su primer uso después de iniciarse el Worker hasta que se cierra, aunque su navegador se haya detenido.
- **Perfiles persistentes:** Los directorios de perfil se guardan dentro del directorio de datos del Worker y sobreviven a las detenciones por inactividad del navegador, a los cierres inesperados y a los reinicios del Worker. LeapMux elimina un directorio de perfil solo cuando usted elimina el perfil. Las pestañas con perfil persistente mantienen exactamente las mismas protecciones de red, subida de archivos, navegación y alternancia de control que las pestañas efímeras.
- **Grabaciones:** En conjunto, las grabaciones de un Worker usan como máximo 500 MB. Este límite no se puede cambiar.
- **Archivos de una pestaña:** Las descargas y las grabaciones de una pestaña permanecen en el directorio de datos del Worker hasta que se cierra la pestaña, incluso después de un reinicio.

Después de un cierre inesperado, el navegador vuelve a iniciarse únicamente cuando alguien usa una pestaña.

## La ventana del navegador en un Mac {#the-browser-window-on-a-mac}

En macOS, un usuario puede mostrar una página en una ventana en la pantalla de la máquina. El ajuste `--browser-window` tiene tres valores:

- `auto`, el valor predeterminado, ofrece la ventana para LeapMux Desktop y para los modos Solo y dev, pero no para un Worker independiente.
- `on` la ofrece para todos los Workers.
- `off` no la ofrece nunca.

En Linux y Windows, el navegador no tiene ventana, sea cual sea el valor. En un Mac sin una sesión iniciada en su pantalla, como uno al que se accede solo por SSH, el navegador se ejecuta sin ventana.

## Si algo sale mal {#if-something-goes-wrong}

Una pestaña de navegador muestra **This Worker cannot run a browser** (este Worker no puede ejecutar un navegador) junto con el motivo. Los motivos más frecuentes son:

- **“Chrome for Testing needs libraries that this system lacks”:** Ejecute el comando que aparece en la pestaña, o el paso 2 de [Preparar la máquina](#prepare-the-machine).
- **Un texto sobre AppArmor y `kernel.apparmor_restrict_unprivileged_userns=1`:** Consulte [El sandbox en Ubuntu 23.10 y versiones posteriores](#the-sandbox-on-ubuntu-2310-and-later).
- **“The browser refuses to run as root with its sandbox”:** Ejecute el Worker con un usuario distinto de `root`.
- **“No browser is installed, and --browser-download=false forbids the download”:** Ejecute `leapmux daemon worker browser install`, o defina `--browser-executable`.
- **El botón New Browser está desactivado:** Sitúe el puntero sobre él para leer el motivo. LeapMux lo desactiva solo cuando ningún Worker en línea puede ejecutar un navegador.

Después de corregir la causa, haga clic en **Check Again** en la pestaña.

## Páginas relacionadas {#related}

- [Pestañas de navegador](/docs/workspace/browser/): cómo las usa una persona.
- [Dejar que un agente use el navegador](/docs/cli/agent-browser/): qué puede leer y hacer un agente.
- [Modelo de confianza](/docs/security/trust-model/): a qué puede acceder un agente en una máquina.
