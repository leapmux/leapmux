---
title: "Solución de problemas"
description: "Busque lo que ve en pantalla, haga una comprobación que no cambia nada y abra la página con la solución. Vea dónde están los logs y cómo notificar un problema."
type: docs
weight: 10
sidebar:
  open: false
source_blob: 4a317fad0aa19db18c8896a0ec578f22e352d60f
---

Busque en una de las tablas lo que ve y haga la comprobación que aparece al lado. Después, haga clic en el síntoma para abrir su solución. Ninguna comprobación modifica su instalación.

## Los problemas más frecuentes {#the-most-frequent-problems}

Para estas comprobaciones no necesita ningún comando `leapmux`.

| Síntoma | Qué comprobar primero |
| --- | --- |
| [El lanzador muestra “No agents available” o falta su agente](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | Abra una pestaña de terminal en LeapMux e inicie allí su agente, por ejemplo con `claude`. |
| [Sus agentes se detuvieron al cerrar la ventana](/docs/troubleshooting/desktop-app/#my-agents-stopped-when-i-closed-the-window) | ¿Está activado **Menu bar icon** (macOS) o **Tray icon** en **Preferences → Desktop**? |
| [Un agente no hace nada después de que usted envía un mensaje](/docs/troubleshooting/agents-and-terminals/#my-message-waits-and-the-agent-does-nothing) | Mire encima del composer, el campo de mensaje del chat. ¿El agente le pregunta algo o la cola está en pausa? |
| [Una máquina tiene un punto rojo en la sección **Workers**](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline) | ¿La máquina está encendida y conectada a la red, y no está en suspensión? |
| [LeapMux Desktop no se conecta](/docs/troubleshooting/desktop-app/) | Lea el mensaje que aparece debajo del botón **Connect**. |

## Encontrar la página adecuada {#find-the-right-page}

```mermaid
flowchart TD
  Open{"¿Se abre LeapMux?"}
  Open -- "No, la aplicación de escritorio no se abre" --> Desktop["LeapMux Desktop"]
  Open -- "No, la página web no se abre" --> Services["Servicios y contenedores"]
  Open -- "No puedo iniciar sesión" --> Auth["Inicio de sesión y datos"]
  Open -- "Sí" --> Machine{"¿Está conectada la máquina?"}
  Machine -- "No" --> Network["Máquinas y red"]
  Machine -- "Sí" --> What{"¿Qué no funciona?"}
  What -- "Un agente o una terminal" --> Agents["Agentes y terminales"]
  What -- "Un artefacto o su vista previa" --> Artifacts["Artefactos"]

  click Desktop "/docs/troubleshooting/desktop-app/"
  click Services "/docs/troubleshooting/services-and-containers/"
  click Auth "/docs/troubleshooting/auth-and-data/"
  click Network "/docs/troubleshooting/workers-and-network/"
  click Agents "/docs/troubleshooting/agents-and-terminals/"
  click Artifacts "/docs/troubleshooting/artifacts/"
```

Un punto verde en la sección **Workers** de la barra lateral izquierda significa que la máquina está conectada.

## Saber qué máquina comprobar {#know-which-machine-to-check}

LeapMux tiene tres componentes, que pueden ejecutarse en tres equipos distintos. Una comprobación sirve solo en el equipo correcto.

| Componente | Función | Dónde se ejecuta |
| --- | --- | --- |
| La aplicación | Muestra sus pestañas | El equipo o el teléfono que tiene delante |
| El Worker | Ejecuta sus agentes y terminales | La máquina donde está su código |
| El Hub | Conecta la aplicación con los Workers y guarda su cuenta | Un servidor |

Con LeapMux Desktop en modo Solo, o con `leapmux up`, los tres se ejecutan en un mismo equipo.

Si dispone del [comando `leapmux`](/docs/cli/cli-guide/), empiece por ejecutar `leapmux doctor` en el equipo que tiene delante. Este comando comprueba el Hub, su inicio de sesión, las claves de sus máquinas y cada máquina conectada. Las pestañas de terminal de LeapMux ya incluyen el comando, excepto en la versión `.AppImage` de LeapMux Desktop.

`leapmux doctor` puede mostrar “no local daemon running”. Es normal si usa LeapMux Desktop o si su Hub se ejecuta en otro equipo.

## LeapMux Desktop {#leapmux-desktop}

Haga estas comprobaciones en el equipo que ejecuta la aplicación. Encontrará todas las soluciones en [Resolver problemas de LeapMux Desktop](/docs/troubleshooting/desktop-app/).

| Síntoma | Qué comprobar primero |
| --- | --- |
| [La aplicación no se abre](/docs/troubleshooting/desktop-app/#leapmux-desktop-does-not-open) | En macOS y Linux, inicie la aplicación desde una terminal y lea su salida. |
| [No puede hacer clic en **Connect** y la aplicación solicita acceso total al disco](/docs/troubleshooting/desktop-app/#the-start-screen-asks-for-full-disk-access-macos) | Abra Ajustes del Sistema (System Settings) → Privacidad y seguridad (Privacy & Security) → Acceso total al disco (Full Disk Access). ¿Está activado LeapMux Desktop? |
| [“the data directory is in use by another instance”](/docs/troubleshooting/desktop-app/#the-start-screen-says-the-data-directory-is-in-use-by-another-instance) | `leapmux daemon solo status` |
| [“cannot reach Hub”](/docs/troubleshooting/desktop-app/#the-start-screen-says-cannot-reach-hub) | Abra la misma dirección en un navegador web. |
| [La aplicación se abre con el Hub equivocado](/docs/troubleshooting/desktop-app/#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub) | En la página de inicio de sesión, lea la dirección que aparece después de “Hub:”. |
| [No aparece el icono de la bandeja en Linux](/docs/troubleshooting/desktop-app/#the-tray-icon-does-not-appear-on-linux) | Lea el mensaje que aparece debajo de **Tray icon** en **Preferences → Desktop**. |
| [Su propia terminal no encuentra `leapmux`](/docs/troubleshooting/desktop-app/#a-terminal-says-that-leapmux-is-not-found) | En macOS, consulte la columna **Terminal** en **Preferences → Developer Tools**. ¿Está activado el interruptor de este equipo? |

## Agentes y terminales {#agents-and-terminals}

Encontrará todas las soluciones en [Resolver problemas de agentes y terminales](/docs/troubleshooting/agents-and-terminals/).

| Síntoma | Qué comprobar primero | Dónde |
| --- | --- | --- |
| [Falta un agente en el lanzador](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | `leapmux agent providers --worker name:<worker>` | Cualquier equipo con la sesión iniciada |
| [Un agente no se inicia](/docs/troubleshooting/agents-and-terminals/#the-agent-fails-to-start) | Inicie el mismo agente en una pestaña de terminal y lea el error. | La máquina del agente |
| [Falla el primer mensaje a ZCode](/docs/troubleshooting/agents-and-terminals/#the-first-message-to-zcode-fails) | Abra la aplicación de escritorio de ZCode. ¿Tiene la sesión iniciada en ella? | La máquina del agente |
| [Un comando o una clave de API funciona en su terminal, pero no en un agente](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent) | Ejecute el comando en una nueva pestaña de terminal de LeapMux. | La máquina del agente |
| [Una pestaña ha desaparecido](/docs/workspace/tabs/#a-tab-is-gone) | Abra el menú de la flecha en la barra de pestañas. ¿Puede hacer clic en **Reopen Closed Tab**? | La aplicación |
| [Una terminal no admite entrada y muestra “Press Enter to restart”](/docs/troubleshooting/agents-and-terminals/#a-terminal-takes-no-input-and-shows-press-enter-to-restart) | El shell ha finalizado. Lea las líneas situadas encima del mensaje. | La aplicación |
| [Falta su shell en el lanzador](/docs/troubleshooting/agents-and-terminals/#my-shell-does-not-appear-in-the-launcher) | `leapmux terminal shells --worker name:<worker>` | Cualquier equipo con la sesión iniciada |
| [`leapmux` indica “no Hub selected”](/docs/troubleshooting/agents-and-terminals/#leapmux-says-no-hub-selected) | `leapmux whoami` | La pestaña o la terminal que muestra el error |
| [“This Worker cannot run a browser”](/docs/self-hosting/worker-browser/) | Lea el motivo que aparece debajo de este mensaje en la pestaña. | La aplicación |

## Máquinas y red {#machines-and-network}

Encontrará todas las soluciones en [Resolver problemas de máquinas y red](/docs/troubleshooting/workers-and-network/).

Si una máquina está sin conexión, haga estas comprobaciones en este orden. Sustituya `https://hub.example.com` por la dirección de su Hub.

1. En cualquier equipo con la sesión iniciada, `leapmux worker list` muestra qué máquinas ve el Hub.
2. En la máquina, `leapmux daemon worker status` muestra si el Worker está en ejecución y si está registrado.
3. En la máquina, `leapmux daemon worker logs -n 100` muestra por qué no puede conectarse.
4. En la máquina, `curl -sI https://hub.example.com/` muestra si el Hub responde.

Si añadió la máquina por SSH, en lugar de la segunda y la tercera comprobación, ejecute `leapmux ssh list` en un equipo con la sesión iniciada. Después, consulte [Una máquina no se conecta por SSH](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh).

| Síntoma | Qué comprobar primero | Dónde |
| --- | --- | --- |
| [El Hub rechaza una clave de registro](/docs/machines/outbound-worker/#when-registration-fails) | `leapmux admin worker reg-key list` | El equipo de un administrador |
| [“Worker public key changed”](/docs/troubleshooting/workers-and-network/#leapmux-says-worker-public-key-changed) | `leapmux worker pins list` | El equipo que muestra el mensaje |
| [“SSH host key changed”](/docs/machines/ssh-hosts/#ssh-host-key-changed) | `ssh-keygen -l -F <host>` muestra la clave antigua. | El equipo que abre la conexión SSH |
| [“Connection interrupted” en una máquina](/docs/troubleshooting/workers-and-network/#a-machine-is-online-but-says-connection-interrupted) | ¿Este equipo estuvo en suspensión o cambió de red? | La aplicación |
| [HTTP 401 o 403 en el log de una máquina](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) | `leapmux daemon worker status` | La máquina |
| [La página se carga, pero las terminales permanecen vacías](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect) | `leapmux daemon hub logs -n 100` | El servidor |
| [Debe iniciar sesión una y otra vez detrás de un proxy](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy) | `leapmux admin settings get public_url` | El equipo de un administrador |
| [Todas las sesiones muestran la dirección de su proxy](/docs/troubleshooting/workers-and-network/#all-sessions-show-the-address-of-the-proxy) | Consulte los proxies de confianza en **Preferences → Administration → Network Access**. | La aplicación, como administrador |

## Inicio de sesión y datos {#sign-in-and-data}

Encontrará todas las soluciones en [Resolver problemas de inicio de sesión y datos](/docs/troubleshooting/auth-and-data/).

| Síntoma | Qué comprobar primero | Dónde |
| --- | --- | --- |
| [El Hub rechaza su contraseña](/docs/troubleshooting/auth-and-data/#the-hub-refuses-my-password) | `leapmux admin user get <user>` | El equipo de un administrador |
| [LeapMux le pide que cree el primer administrador](/docs/troubleshooting/auth-and-data/#leapmux-asks-me-to-create-the-first-administrator) | ¿El Hub es nuevo? Si no lo es, se inició con un directorio de datos vacío. | El servidor |
| [La página de inicio de sesión no tiene el enlace **Sign Up**](/docs/troubleshooting/auth-and-data/#i-cannot-create-an-account) | `leapmux admin settings get signup_enabled` | El equipo de un administrador |
| [No puede usar una llave de acceso](/docs/troubleshooting/auth-and-data/#the-passkey-option-is-missing-or-disabled) | ¿La dirección del Hub usa HTTPS y tiene un nombre en lugar de una dirección IP? | La aplicación |
| [Su navegador no ofrece su llave de acceso](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey) | ¿La llave de acceso está en este dispositivo o en otro? | El navegador |
| [Falla un proveedor de inicio de sesión o falta su botón](/docs/troubleshooting/auth-and-data/#a-sign-in-with-github-google-or-another-provider-fails) | `leapmux admin idp list` | El equipo de un administrador |
| [Un comando o una aplicación devuelve `permission_denied`](/docs/troubleshooting/auth-and-data/#an-app-or-a-command-has-no-permission) | `leapmux auth status` | El equipo que ejecuta el comando |
| [Una aplicación devuelve `invalid_grant`](/docs/troubleshooting/auth-and-data/#an-app-lost-its-access-invalid_grant) | `leapmux auth credentials` | Cualquier equipo con la sesión iniciada |
| [Sus espacios de trabajo han desaparecido tras un reinicio](/docs/troubleshooting/auth-and-data/#my-workspaces-and-accounts-are-gone-after-a-restart) | `leapmux daemon hub status`, o `docker inspect <container>` para ver los volúmenes | El servidor |
| [El Hub no se inicia después de restaurar una copia de seguridad](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) | `leapmux daemon hub logs -n 100` | El servidor |
| [El almacenamiento local del navegador o de la aplicación está dañado](/docs/troubleshooting/auth-and-data/#local-browser-or-app-storage-is-corrupted) | Abra **Menu → Troubleshooting…** y restablezca el almacenamiento local. | La aplicación |

## Servicios y contenedores {#services-and-containers}

Haga estas comprobaciones en el equipo donde se ejecuta el servicio o el contenedor. `<mode>` es `solo`, `hub`, `worker` o `dev`. Encontrará todas las soluciones en [Resolver problemas de servicios y contenedores](/docs/troubleshooting/services-and-containers/).

| Síntoma | Qué comprobar primero |
| --- | --- |
| [“Startup wait expired”](/docs/troubleshooting/services-and-containers/#startup-wait-expired) | `leapmux daemon <mode> status` |
| [“Shutdown could not be confirmed.”](/docs/troubleshooting/services-and-containers/#shutdown-could-not-be-confirmed) | `leapmux daemon <mode> status` |
| [LeapMux no se ejecuta tras reiniciar el equipo o tras un cierre inesperado](/docs/troubleshooting/services-and-containers/#leapmux-does-not-run-after-a-reboot-or-a-crash) | `leapmux daemon <mode> status` |
| [El servicio no se inicia después de cambiar su contraseña de Windows](/docs/troubleshooting/services-and-containers/#windows-refuses-the-password) | `leapmux daemon <mode> status` |
| [“the data directory … belongs to …”](/docs/troubleshooting/services-and-containers/#the-data-directory--belongs-to-) | `leapmux daemon <mode> status --data-dir <path>` |
| [El puerto 4327 está en uso](/docs/troubleshooting/services-and-containers/#address-already-in-use) | `sudo lsof -nP -iTCP:4327` en macOS y Linux, o `netstat -ano` en Windows |
| [Otro equipo o un teléfono no puede abrir LeapMux](/docs/troubleshooting/services-and-containers/#another-computer-cannot-open-leapmux) | `leapmux daemon <mode> status` muestra la dirección. Una dirección con `127.0.0.1` funciona solo en el mismo equipo. |
| [Un contenedor se detiene de inmediato o no puede escribir sus datos](/docs/troubleshooting/services-and-containers/#a-container-stops-immediately) | `docker logs <container>` |

## Artefactos {#artifacts}

Encontrará todas las soluciones en [Resolver problemas de artefactos](/docs/troubleshooting/artifacts/).

| Síntoma | Qué comprobar primero | Dónde |
| --- | --- | --- |
| [Un agente no puede publicar un artefacto](/docs/troubleshooting/artifacts/#an-agent-or-a-terminal-cannot-publish-an-artifact) | `leapmux whoami` | Una pestaña de terminal en la misma máquina |
| [Una tabla CSV o TSV muestra un error](/docs/troubleshooting/artifacts/#a-table-shows-an-error-instead-of-rows) | Lea el número de registro que indica el mensaje. | La aplicación |
| [“Cannot open the artifact link”](/docs/troubleshooting/artifacts/#a-revision-link-does-not-open) | ¿Ha iniciado sesión con la cuenta que creó el enlace? | La aplicación |
| [Una vista previa HTML permanece estática](/docs/troubleshooting/artifacts/#an-html-preview-stays-static-or-does-not-run) | Lea el mensaje situado encima de la vista previa. | La aplicación |

## Pedir a un agente que encuentre la causa {#ask-an-agent-to-find-the-cause}

Un agente de LeapMux puede hacer estas comprobaciones por usted. Abra un agente en la máquina que tiene el problema y envíe este prompt. Describa el problema en la última línea.

{{< copy-prompt label="Pida a su agente de programación que diagnostique LeapMux" >}}
Lea https://leapmux.dev/docs/troubleshooting/index.md y averigüe por qué LeapMux no funciona como se espera. Ejecute solo comandos de lectura y no cambie nada. Indíqueme la causa, las pruebas que la demuestran y la solución. El problema es el siguiente:
{{< /copy-prompt >}}

## Encontrar los logs {#find-the-logs}

| Qué se ejecuta | Cómo leer su log |
| --- | --- |
| LeapMux Desktop | Haga clic en el botón **Menu** (☰), seleccione **About LeapMux Desktop…** y haga clic en **Open Log Folder**. [Si la aplicación no se abre](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is), abra usted mismo la carpeta. |
| `leapmux up` | `leapmux daemon solo logs` |
| Un Worker | `leapmux daemon worker logs` |
| Un Hub | `leapmux daemon hub logs` |
| Un contenedor | `docker logs <container>` |

Ejecute el comando en el equipo donde se ejecuta ese componente. Añada `-n 500` para ver más líneas, o `-f` para ver las líneas nuevas a medida que llegan. Los archivos de `leapmux up`, de un Worker y de un Hub están en `~/.local/state/leapmux/<mode>/logs/`, y en Windows, en `%LOCALAPPDATA%\leapmux\state\<mode>\logs`.

Si el log de un servicio en segundo plano no explica el problema, haga que LeapMux escriba más detalles. En ese caso, el log de un Worker también contiene el texto de sus chats y el contenido de archivos, así que no lo publique. En estos pasos, `<mode>` es `solo`, `hub` o `worker`:

1. Espere a que terminen los agentes y las terminales de ese equipo, porque el reinicio del paso 3 los detiene. El reinicio de un Hub no detiene ningún agente.
2. Añada la línea `log_level: debug` al [archivo de configuración](/docs/self-hosting/configuration/#set-a-startup-option) `~/.config/leapmux/<mode>/<mode>.yaml`. Si el archivo no existe, créelo.
3. Ejecute `leapmux daemon <mode> restart`.
4. Repita lo que hizo y vuelva a leer el log.
5. Elimine la línea y reinicie de nuevo. De lo contrario, LeapMux seguirá escribiendo logs de depuración.

## Notificar un problema {#report-a-problem}

[Abra una incidencia en GitHub](https://github.com/leapmux/leapmux/issues) con esta información:

1. Qué hizo, qué esperaba y qué ocurrió en su lugar. Copie el mensaje exacto.
2. La versión. Ejecute `leapmux version`, o haga clic en el botón **Menu** (☰) y seleccione **About LeapMux Desktop…**, o **About…** en un navegador web.
3. Su sistema operativo y la forma en que ejecuta LeapMux: LeapMux Desktop, `leapmux up`, un contenedor o su propio Hub.
4. La parte del log correspondiente al momento del problema.

Antes, elimine las contraseñas, los tokens y las rutas privadas, porque cualquiera puede leer una incidencia.
