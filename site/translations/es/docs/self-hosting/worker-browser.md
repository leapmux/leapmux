---
title: "Navegador en un Worker"
description: "Prepare una máquina para las pestañas de navegador: qué navegador ejecuta un Worker, qué necesita cada plataforma, a qué accede una página y qué límites hay."
type: docs
weight: 8
source_blob: 360ed08422231d592e1cd8270ea38cab47bfef9c
---

Una [pestaña de navegador](/docs/workspace/browser/) necesita un navegador en su Worker. El Worker descarga uno cuando alguien abre la primera pestaña de navegador, por lo que en macOS y en Windows (x64) usted no tiene que hacer nada. En Linux, el navegador necesita además bibliotecas del sistema, y un contenedor necesita una imagen con navegador. Esta página muestra cómo preparar una máquina de este tipo, a qué puede acceder una página y cómo establecer límites.

## Qué navegador se ejecuta {#which-browser-runs}

El Worker ejecuta uno de estos navegadores:

1. El navegador que usted define con `--browser-executable <path>`.
2. De lo contrario, una versión fija de Chrome for Testing. El Worker la descarga (unos 200 MB), la compara con una suma de comprobación SHA-256 conocida y la guarda en `~/.cache/leapmux/browser/chrome/`. En Windows, el directorio es `%LOCALAPPDATA%\leapmux\cache\browser\chrome`.

El Worker nunca elige automáticamente una versión instalada de Chrome, Chromium o Edge. Chrome for Testing es una aplicación independiente, y las políticas que su organización define para Chrome no se le aplican.

## Preparar la máquina {#prepare-the-machine}

| Plataforma | Preparación |
| --- | --- |
| macOS, y Windows en x64 | Nada |
| Debian y Ubuntu (x64 o arm64) | Siga los pasos que aparecen a continuación |
| Otro Linux con glibc, como Fedora | Instale las dependencias del paquete Chromium de la distribución |
| Alpine Linux | Ejecute `apk add chromium` y después defina `--browser-executable /usr/bin/chromium` |
| Un contenedor | Use una imagen `-browser`; consulte [Contenedores](#containers) |
| Cualquier otra plataforma | Instale Chromium o Chrome y después defina `--browser-executable <path>` |

En Debian y Ubuntu, abra una terminal en la máquina del Worker con la cuenta que ejecuta el Worker. Ejecute este comando para descargar Chrome for Testing, instalar las bibliotecas que faltan, configurar el sandbox y comprobar que el navegador se inicia.

```sh
leapmux daemon worker browser setup
```

Cuando la pestaña de navegador muestre un comando de configuración, haga clic en **Run in Terminal** para ejecutarlo en el Worker, o haga clic en **Copy** para ejecutarlo usted mismo. La terminal se abre en una ventana flotante junto a la pestaña y la pestaña repite la comprobación automáticamente cuando termina el comando. En un teléfono, la terminal se abre en el mismo tile y la pestaña vuelve a comprobar el estado al regresar a ella.

Revise los cambios en el sistema antes de responder **Yes**. Si rechaza los cambios o no usa una terminal, el programa de configuración muestra los comandos que debe ejecutar. Repita la configuración para comprobar el resultado. Si la comprobación tiene éxito, aparece la versión del navegador.

Si usó `browser install --dir <path>`, indique el mismo directorio en `browser setup --dir`. Asigne a `--browser-executable` la ruta del ejecutable que muestra el programa de configuración. Sin `--dir`, el programa comprueba el navegador que haya configurado de forma explícita sin reemplazarlo.

### El sandbox en Ubuntu 23.10 y versiones posteriores {#the-sandbox-on-ubuntu-2310-and-later}

Ubuntu puede restringir los espacios de nombres de usuario que Chrome necesita para su sandbox. En los sistemas con esta restricción, el paquete `.deb` de LeapMux Desktop instala el perfil predeterminado de AppArmor. Para otras instalaciones o si usa una caché personalizada, ejecute `leapmux daemon worker browser setup` en la máquina del Worker.

El perfil permite que Chrome for Testing cree espacios de nombres de usuario. Cualquier otro programa del directorio del navegador de LeapMux también puede crearlos si su ruta coincide con el patrón del perfil. Consulte [Pestañas de navegador en Ubuntu](/docs/getting-started/operating-system-permissions/#browser-tabs-on-ubuntu) para ver los comandos que eliminan el perfil y qué ocurre al eliminar el paquete `.deb`.

### Otras formas de ejecutar el navegador {#other-ways-to-run-the-browser}

**Pruebe primero con una versión de Google Chrome o Chromium que ya tenga instalada.** Así, el sandbox sigue activado. LeapMux prueba una versión específica de Chrome for Testing. La versión que tiene instalada puede ser distinta. LeapMux necesita Chrome o Chromium, así que Firefox no funciona. No hemos probado el paquete snap de Chromium.

1. Localice el ejecutable en la máquina del Worker. En Ubuntu 24.04 y 26.04, recomendamos instalar Google Chrome desde su paquete. El sandbox funciona sin el perfil de AppArmor de LeapMux.
2. Añada la ruta al archivo de configuración que indica la tabla siguiente. Por ejemplo, use `browser_executable: /opt/google/chrome/chrome`.
3. Reinicie LeapMux como indica la tabla y vuelva a abrir la pestaña de navegador.

**Sin el sandbox**

{{< callout type="warning" >}}
Sin el sandbox, una página maliciosa puede aprovechar un error del navegador para ejecutar comandos con la cuenta del Worker. Así puede leer el código y las credenciales de esa cuenta. Desactive el sandbox solo en un contenedor o donde el sandbox no pueda ejecutarse.
{{< /callout >}}

Añada `browser_no_sandbox: true` al archivo que corresponda a su instalación. Para un contenedor, use en su lugar la variable de entorno.

| Tipo de instalación | Archivo de configuración o variable de entorno | Cómo reiniciar |
| --- | --- | --- |
| Servicio del Worker | `~/.config/leapmux/worker/worker.yaml` | Ejecute `leapmux daemon worker restart`. |
| Servicio en modo Solo iniciado con `leapmux up` | `~/.config/leapmux/solo/solo.yaml` | Ejecute `leapmux daemon solo restart`. |
| LeapMux Desktop en modo Solo | `~/.config/leapmux/solo/solo.yaml` | En el menú del icono de la bandeja o de la barra de menús, seleccione **Quit LeapMux** y vuelva a abrir LeapMux Desktop. Si cierra la ventana, el Worker puede seguir en ejecución. |
| Contenedor | `LEAPMUX_WORKER_BROWSER_NO_SANDBOX=true` para un Worker o `LEAPMUX_HUB_BROWSER_NO_SANDBOX=true` para el modo Solo | Vuelva a crear el contenedor con la nueva variable. |

En Windows, sustituya `~/.config` por `%APPDATA%`. Para usar rutas personalizadas, consulte [Configuración](/docs/self-hosting/configuration/).

Para un servicio, puede omitir el archivo y ejecutar `leapmux daemon worker restart --browser-no-sandbox` o `leapmux daemon solo restart --browser-no-sandbox`. El servicio guarda la opción, que tiene prioridad sobre el archivo. Para volver a activar el sandbox, reinicie el servicio con `--browser-no-sandbox=false`.

El Worker local de LeapMux Desktop en modo Distributed no dispone de ninguno de los dos ajustes. En Ubuntu, ejecute `leapmux daemon worker browser setup` en esta máquina y vuelva a la pestaña de navegador.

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

- **“Chrome for Testing needs libraries that this system lacks”:** Ejecute el comando que aparece en la pestaña, o siga las instrucciones de [Preparar la máquina](#prepare-the-machine).
- **Un texto sobre AppArmor y `kernel.apparmor_restrict_unprivileged_userns=1`:** Consulte [El sandbox en Ubuntu 23.10 y versiones posteriores](#the-sandbox-on-ubuntu-2310-and-later).
- **“The browser refuses to run as root with its sandbox”:** Ejecute el Worker con un usuario distinto de `root`.
- **“No browser is installed”:** Ejecute `leapmux daemon worker browser install`, o defina `--browser-executable`.
- **El botón New Browser está desactivado:** Sitúe el puntero sobre él para leer el motivo. LeapMux lo desactiva solo cuando ningún Worker en línea puede ejecutar un navegador.

Cuando vuelve a la pestaña de navegador, esta repite la comprobación. Si dejó la pestaña abierta, haga clic en **Check Again**.

## Páginas relacionadas {#related}

- [Pestañas de navegador](/docs/workspace/browser/): cómo las usa una persona.
- [Dejar que un agente use el navegador](/docs/cli/agent-browser/): qué puede leer y hacer un agente.
- [Modelo de confianza](/docs/security/trust-model/): a qué puede acceder un agente en una máquina.
