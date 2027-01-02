---
title: "Permisos del sistema operativo"
description: "Conceda a LeapMux acceso a los archivos y al escritorio en macOS, Linux o Windows. Vea qué programa lo necesita y qué hacer con un servicio en segundo plano."
type: docs
weight: 7
source_blob: 9372b9ec0a3d03199c70912e892db6daf4577845
---

Conceda los permisos en el equipo que ejecuta sus agentes. Un equipo que solo muestra un espacio de trabajo remoto no necesita ninguno de estos permisos.

| Sistema | Archivos | Computer Use, si lo activa | Servicio en segundo plano |
| --- | --- | --- | --- |
| [macOS](#macos) | Acceso total al disco (Full Disk Access) para el programa que ejecuta el Worker | Permisos para que LeapMux Computer Use grabe la pantalla y controle todas las aplicaciones | Conceda a LeapMux Service acceso a los archivos antes de depender del arranque con el sistema. |
| [Linux](#linux) | La cuenta necesita acceso a los archivos. | Solo el escritorio físico de X11 necesita acceso al teclado. | El arranque al iniciar sesión usa su cuenta. Si elige el arranque con el sistema, necesita `sudo` para instalar el servicio. |
| [Windows](#windows) | Por lo general, ningún permiso adicional | Use un escritorio con una sesión iniciada. Por lo general, no necesita permisos adicionales. | El arranque al iniciar sesión usa su escritorio. Si elige el arranque con el sistema, necesita una contraseña y el servicio no tiene escritorio. |

Un Hub por sí solo no ejecuta agentes. No necesita acceso a los archivos ni a las pantallas de los agentes.

## macOS {#macos}

Conceda acceso solo al programa que lo necesite. Con Acceso total al disco (Full Disk Access), tanto ese programa como los agentes y shells que inicia pueden leer y modificar archivos protegidos en todo el Mac.

- Seleccione **LeapMux Desktop** para **Solo** o para un Worker local en modo Distributed.
- Seleccione **LeapMux Service** para un Worker que ejecute como servicio con el comando `leapmux`. Si usa ambos programas para ejecutar agentes, debe conceder el permiso a cada uno por separado.
- Conceda los dos permisos opcionales de acceso al escritorio solo a **LeapMux Computer Use**. Un agente que tiene el control puede responder a las solicitudes del sistema y a las de contraseña.

### Dos cuadros de diálogo similares {#two-similar-dialogs}

Acceso total al disco (Full Disk Access) conserva su nombre. En macOS 27.3 y versiones posteriores, el permiso Accesibilidad (Accessibility) aparece como Anulación de las protecciones del sistema y las apps (System & App Protection Override) para LeapMux Computer Use. Ninguno de los dos permisos incluye el otro.

| Permiso | Programa | Primera opción que debe elegir | Botón final |
| --- | --- | --- | --- |
| Acceso total al disco (Full Disk Access) | LeapMux Desktop o LeapMux Service | Eludir protecciones del sistema (**Bypass System Protections**) | Activar acceso completo al disco (**Turn On Full Disk Access**) |
| Anulación de las protecciones del sistema y las apps (System & App Protection Override) | LeapMux Computer Use | Anular protecciones del sistema (**Override System Protections**) | Permitir la anulación de las protecciones del sistema y las apps (**Allow System & App Protection Override**) |

[Apple explica las advertencias](https://support.apple.com/en-us/149699). En macOS 27.0 a 27.2, el permiso de control se llama Control de dispositivos y acceso a datos (Device Control and Data Access). En versiones anteriores, abra Accesibilidad (Accessibility). Si su Mac está gestionado por una organización, el administrador puede controlar estos ajustes.

### Acceso total al disco (Full Disk Access) {#full-disk-access}

En LeapMux Desktop, haga clic en **Solo**. Si la pantalla de inicio le solicita permiso, haga clic en **Open System Settings**. Para un servicio, use la ruta que muestra el comando. En ambos casos se abre Privacidad y seguridad (Privacy & Security).

1. Abra Acceso total al disco (**Full Disk Access**) y haga clic en **+**.
2. En Aplicaciones (Applications), seleccione **LeapMux Desktop**. Si configura el servicio, presione `⇧⌘G`, escriba la ruta que mostró el comando y presione `Return`. Haga clic en Añadir (**Add**).
3. Haga clic en Eludir protecciones del sistema (**Bypass System Protections**). No elija Seleccionar carpetas (**Choose Folders**).

{{< screenshot src="settings-fda-choice" alt="Cuadro de diálogo de acceso a los archivos con las opciones Bypass System Protections y Choose Folders." >}}

4. Lea las tres advertencias. Desplácese hacia abajo para verlas todas. Haga clic en **OK** junto a cada advertencia y, después, en Activar acceso completo al disco (**Turn On Full Disk Access**).

{{< screenshot src="settings-fda-warnings" alt="Las tres advertencias que aparecen antes de activar Acceso total al disco (Full Disk Access)." >}}

Escriba la contraseña del Mac y presione `Return`. Si macOS le pregunta cuándo cerrar la aplicación, haga clic en **Quit Later**. Compruebe que el interruptor esté activado.

{{< screenshot src="settings-fda-granted" alt="Acceso total al disco (Full Disk Access) activado para LeapMux Desktop." >}}

Si hizo clic en Seleccionar carpetas (**Choose Folders**), haga clic en **Done** en Archivos y carpetas (Files & Folders). Haga clic una vez en **Back** para volver a Acceso total al disco (Full Disk Access). Haga clic en **+** y vuelva a añadir el programa.

En la pantalla de inicio también puede activar **Computer Use** antes de hacer clic en **Launch**. Cuando abre LeapMux Desktop desde esa pantalla, la aplicación se reinicia una vez. Si hizo clic en **Quit Now**, vuelva a abrir LeapMux Desktop. Con el permiso Acceso total al disco (Full Disk Access), **Solo** se inicia directamente.

Para el Worker local en modo Distributed, cierre LeapMux Desktop después de conceder acceso a los archivos y vuelva a abrirlo.

### Computer Use {#computer-use}

Las dos descargas para macOS incluyen LeapMux Computer Use. Si usa solo el comando, acepte la opción que se le ofrece al configurar el servicio o [active Computer Use](/docs/workspace/computer-setup/#turn-computer-use-on) en una terminal local.

Cada Worker ejecuta la aplicación complementaria de su propio paquete. El Worker copia la aplicación en su directorio de datos. Si alterna entre LeapMux Desktop y el servicio en el mismo directorio, el siguiente Worker actualiza esa copia para que coincida con la de su paquete. Ambas copias comparten las mismas entradas en Ajustes del Sistema (System Settings).

#### Grabar la pantalla {#record-the-screen}

1. En el cuadro de diálogo de macOS, haga clic en **Open System Settings**. Si no aparece el cuadro de diálogo, abra Privacidad y seguridad → Grabación de pantalla y del audio del sistema (**Privacy & Security → Screen & System Audio Recording**). En versiones anteriores, el permiso se llama Grabación de pantalla (Screen Recording).

{{< screenshot src="settings-dialog" alt="Solicitud de permiso de LeapMux Computer Use para grabar la pantalla." >}}

2. Active **LeapMux Computer Use**. Si macOS le pide la contraseña del Mac, escríbala y presione `Return`.

3. Seleccione **Quit & Reopen** si macOS se lo pide.

Cuando macOS solicite acceso directo a la pantalla, haga clic en **Allow**. Para comprobar este permiso, LeapMux Computer Use captura una imagen y la descarta de inmediato. macOS puede solicitar el permiso una vez por cada Worker y volver a solicitarlo al cabo de un mes aproximadamente. Haga clic en **Allow** o deje que lo haga el agente que tiene el control.

#### Controlar todas las aplicaciones {#control-all-apps}

1. En Privacidad y seguridad (Privacy & Security), abra Anulación de las protecciones del sistema y las apps (**System & App Protection Override**).

2. Haga clic en **+**. En **Recently Requested**, seleccione **LeapMux Computer Use**. El icono muestra una pantalla y una chispa. LeapMux Desktop también puede aparecer en esta lista.

{{< screenshot src="settings-recent" alt="LeapMux Computer Use en la sección Recently Requested." >}}

3. Haga clic en Anular protecciones del sistema (**Override System Protections**). No elija Seleccionar apps (**Choose Apps**). Si seleccionó aplicaciones individuales, seleccione LeapMux Computer Use y haga clic en **−**. Vuelva a empezar en el paso 2.

{{< screenshot src="settings-choice" alt="Seleccione Anular protecciones del sistema (Override System Protections) para controlar todas las aplicaciones." >}}

4. Lea las cinco advertencias. Desplácese hacia abajo y haga clic en **OK** junto a cada una.
5. Haga clic en Permitir la anulación de las protecciones del sistema y las apps (**Allow System & App Protection Override**). Escriba la contraseña del Mac y presione `Return`.

Compruebe que la entrada diga **Control your entire Mac and all apps**. Mientras el Worker esté en marcha, ejecute `leapmux daemon worker computer check`. Busque la línea `Physical mode: available`.

Si LeapMux Computer Use no aparece en una de las dos listas, ejecute `leapmux daemon worker computer check`. Busque en la salida la ruta del directorio de datos del Worker. Añada `/LeapMux Computer Use.app` al final de esa ruta. Haga clic en **+** y, si aparece un menú, seleccione **Choose App…**. Presione `⇧⌘G`, escriba la ruta y presione `Return`. Haga clic en Añadir (**Add**). En modo Solo, la ruta predeterminada es `~/.local/share/leapmux/solo/worker/LeapMux Computer Use.app`.

## Linux {#linux}

Elija el arranque al iniciar sesión si el Worker necesita acceso al escritorio, al llavero o al audio. En Fedora, el Worker puede acceder a los archivos de su carpeta personal sin permisos adicionales tanto al iniciar sesión como al arrancar el sistema. Al arrancar con el sistema, el Worker no dispone de una sesión de escritorio ni de un bus de usuario. Conectarse al llavero al iniciar sesión no lo desbloquea.

Un escritorio virtual usa Sway o Xvfb. No necesita acceso al teclado físico. Para el escritorio físico, ejecute el Worker en la sesión de X11 del usuario que inició sesión. Instale Pango con Cairo para el indicador de control. LeapMux no puede controlar un escritorio físico de Wayland.

LeapMux Computer Use lee las pulsaciones del teclado para detectar el [atajo de detención](/docs/workspace/computer/#stop-control-at-the-machine). Si una cuenta pertenece al grupo `input`, los programas que se ejecutan con esa cuenta pueden leer lo que se escribe en otras aplicaciones. Solo si el Worker no puede leer las pulsaciones de un teclado, pida al administrador que añada la cuenta del Worker a ese grupo.

Ejecute `leapmux daemon worker computer check` en la propia máquina para ver el comando que corresponde a su cuenta. Cierre todas las sesiones y vuelva a iniciar sesión. Si eligió el arranque con el sistema, reinicie el equipo. Repita la comprobación y busque la línea `Physical mode: available`. Es posible que un shell de SSH no tenga acceso a ninguna pantalla aunque el Worker en ejecución sí lo tenga. Use el resultado del Worker en ejecución.

### Pestañas de navegador en Ubuntu {#browser-tabs-on-ubuntu}

Chrome for Testing usa un perfil de AppArmor para su sandbox. Cualquier otro programa del directorio del navegador de LeapMux también puede crear espacios de nombres de usuario si su ruta coincide con el patrón del perfil. Restrinja el acceso de escritura a ese directorio.

El paquete `.deb` de LeapMux Desktop instala el perfil predeterminado. En otras instalaciones, ejecute `leapmux daemon worker browser setup` con la cuenta del Worker. Si usó `browser install --dir`, indique el mismo directorio en `browser setup --dir`. Revise los comandos antes de aprobarlos. Si rechaza la solicitud o ejecuta la configuración sin una terminal, el programa muestra los comandos.

Al eliminar el paquete `.deb`, también se elimina el perfil predeterminado compartido, incluso si el comando lo instaló primero. Si alguno de los Workers restantes lo necesita, vuelva a ejecutar la configuración.

Si elimina el perfil, es posible que el navegador no se inicie. Para eliminar la excepción, ejecute estos comandos en orden. Si usa un directorio personalizado, sustituya la ruta en ambos comandos por la que mostró el programa de configuración.

```sh
sudo apparmor_parser -R /etc/apparmor.d/leapmux-browser
sudo rm /etc/apparmor.d/leapmux-browser
```

Consulte los demás requisitos en [Navegador en un Worker](/docs/self-hosting/worker-browser/).

### SELinux al arrancar el sistema {#selinux-at-boot}

En Fedora, si tiene una sesión gráfica, un servicio que arranca al iniciar sesión puede ejecutarse desde una carpeta personal. Si necesita el arranque con el sistema y el servicio falla con el código `203/EXEC`, consulte el log de auditoría de SELinux. Si SELinux bloqueó la ejecución desde la carpeta personal, instale una copia de confianza fuera de esa carpeta.

Ambos métodos reemplazan `/usr/local/bin/leapmux`. Compruebe el origen y el destino antes de ejecutar los comandos.

Si usa el script de instalación, ejecute los mismos comandos para instalar y para actualizar.

```sh
curl -fsSL https://leapmux.dev/install.sh -o install.sh
sudo env LEAPMUX_INSTALL_DIR=/usr/local/bin sh install.sh
```

Si usa Homebrew, repita esta copia después de cada actualización.

```sh
sudo install -o root -g root -m 0755 "$(brew --prefix)/bin/leapmux" /usr/local/bin/leapmux
```

Use `/usr/local/bin/leapmux` para `enable`, `start` y `restart` con las mismas opciones.

## Windows {#windows}

Para Computer Use, elija el arranque al iniciar sesión para que el Worker se ejecute en su sesión de escritorio. Para el modo Solo, ejecute `leapmux up --startup=login`. Para un Worker registrado, ejecute `leapmux daemon worker start --startup=login`. El arranque al iniciar sesión no requiere la contraseña de la cuenta ni la aprobación de un administrador.

También puede abrir LeapMux Desktop o ejecutar un Worker en primer plano en su sesión de escritorio. Para ejecutarlo en primer plano, deje la terminal abierta.

- Para el modo Solo, ejecute `leapmux daemon solo run`.
- Para un Worker registrado, ejecute `leapmux daemon worker run`.

{{< callout type="warning" >}}
Cuando aprueba el arranque con el sistema, Windows concede a la cuenta seleccionada el derecho Iniciar sesión como servicio (**Log on as a service**). La cuenta conserva este derecho incluso después de eliminar el servicio.

Si aprueba el arranque con el sistema para otro usuario, Windows ejecuta la copia de LeapMux de ese usuario con todos los privilegios de administrador durante la instalación. Apruebe la solicitud solo si confía en ese usuario y en su copia de LeapMux.
{{< /callout >}}

Elija el arranque con el sistema para trabajar sin supervisión. Necesita la contraseña de su cuenta y la aprobación de un administrador. El servicio de Windows se ejecuta en la sesión 0, que no tiene escritorio interactivo. Cambiar los permisos no le da acceso a un escritorio.

Si Seguridad de Windows bloquea una operación de escritura, abra **Protection history → Protected folder access blocked**. Compruebe qué programa figura en **App or process blocked**. Permita el acceso solo a un programa de confianza. Seleccione **Actions → Allow on device** y confirme la acción. Permitir el acceso a LeapMux no concede acceso a un programa independiente que ejecute un agente.

Cuando un Hub está a la escucha de conexiones de otros equipos, Seguridad de Windows puede solicitar acceso a la red. Para uso local, haga clic en **Cancel**. Para uso remoto, compruebe el programa y las redes en “Show more”. Permita el acceso solo a las redes que necesite.
