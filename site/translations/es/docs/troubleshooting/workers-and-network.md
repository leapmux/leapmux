---
title: "Resolver problemas de máquinas y red"
description: "Soluciones para una máquina sin conexión, un Worker que no puede registrarse, una conexión SSH que falla y un Hub que no funciona detrás de un proxy inverso."
type: docs
weight: 3
source_blob: 1d51752091f28ba7c8454146abee1de3d23904e3
---

Use esta página cuando LeapMux no pueda conectarse a una de sus máquinas o cuando un Hub no funcione detrás de un proxy inverso. Cada sección empieza por el síntoma que usted observa.

Muchas comprobaciones funcionan solo en un equipo concreto, así que cada una indica dónde debe hacerse. Un Worker es el programa de LeapMux en la máquina que ejecuta sus agentes. Un Hub es el servidor que lo conecta a usted con sus Workers.

## Una máquina aparece sin conexión {#a-machine-shows-offline}

La máquina tiene un punto rojo en la sección **Workers**, o el lanzador no la ofrece. Su Worker no tiene conexión con el Hub.

El Worker vuelve a intentarlo automáticamente, al menos una vez cada cuatro minutos. No lo reinicie todavía, porque sus agentes aún pueden estar trabajando, y un reinicio los finaliza. Haga estas comprobaciones en orden:

1. **En su equipo:** Haga clic en **Refresh Status** debajo del nombre de la máquina. Si dispone de la línea de comandos, ejecute `leapmux worker list`. Si el punto se vuelve verde, o si la columna `ONLINE` indica `true`, la máquina funciona correctamente.
2. **Junto a la máquina:** Compruebe que está encendida, que no está en suspensión y que tiene conexión a la red.
3. **En la máquina:** Ejecute `leapmux daemon worker status` y lea estas líneas:
   - `Registration: Unregistered`: Consulte [El Worker no está registrado](#the-worker-is-unregistered).
   - `Worker: Stopped` o `Worker: Failed`: Ejecute `leapmux daemon worker start`.
   - `Hub:` muestra una dirección incorrecta: [Registre de nuevo el Worker](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub) con la correcta.
   - `Connection: Disconnected`: Lea `Last error` y continúe con la siguiente comprobación.
4. **En la máquina:** Abra la dirección del Hub, por ejemplo con `curl -sI https://hub.example.com/`. Si no recibe respuesta, un firewall, un proxy o el DNS de la máquina bloquea el acceso, o bien el Hub no está en ejecución. La máquina necesita conexiones salientes al puerto del Hub, y ninguna entrante.
5. **En la máquina:** Ejecute `leapmux daemon worker logs -n 100` y busque el último mensaje en esta tabla.

| Qué indica el log | Causa | Qué hacer |
| --- | --- | --- |
| `connection refused`, `no such host` o un tiempo de espera agotado | La máquina no puede acceder al Hub. | Haga la comprobación 4. Si el Hub escucha solo en `127.0.0.1`, las demás máquinas necesitan la [dirección del proxy del Hub](/docs/self-hosting/reverse-proxy/). |
| `no such host` o un tiempo de espera agotado, en Linux, cuando la dirección del Hub termina en `.local` | En Linux, el comando `leapmux` busca los nombres solo en `/etc/hosts` y en el DNS. Un nombre `.local` suele provenir de mDNS, el sistema de nombres de la red local. El comando no usa mDNS. | Añada la dirección IP y el nombre del Hub a `/etc/hosts` en la máquina, por ejemplo, `192.168.1.20 nas.local`. |
| `x509: certificate …` | La máquina no confía en el certificado del Hub. | Use un certificado público o añada su propia autoridad de certificación al sistema de la máquina. |
| `HTTP 401` o `HTTP 403` | El Hub no conoce el Worker, o un proxy lo rechaza. | Consulte [HTTP 401 o HTTP 403](#http-401-or-http-403). |
| `HTTP 426 Upgrade Required` | El proxy no reenvía las conexiones WebSocket. | Reenvíelas en las rutas que empiezan por `/ws/`. Consulte [Proxy inverso](/docs/self-hosting/reverse-proxy/#what-the-proxy-must-do). |
| `disconnected from hub, reconnecting...` una y otra vez, siempre tras el mismo intervalo | El proxy cierra demasiado pronto las conexiones inactivas. | Establezca su tiempo de espera en un minuto o más. |
| `the hub refused this worker's public keys` | El Hub tiene otras claves para este Worker. | Consulte [El Hub rechazó las claves](#the-hub-refused-the-keys-of-a-worker). |
| `the hub reports that this worker was deleted` | Alguien eliminó el Worker. | [Regístrelo de nuevo](/docs/machines/outbound-worker/). |

Si el log no muestra ningún intento nuevo durante más de cuatro minutos, reinicie el Worker con `leapmux daemon worker restart`. Esto detiene sus agentes y shells. Después, los agentes vuelven a iniciarse automáticamente.

Las comprobaciones en la máquina son diferentes para dos tipos de máquinas:

- **Una máquina a la que LeapMux se conecta por SSH:** Vaya a [Una máquina no se conecta por SSH](#a-machine-does-not-connect-over-ssh).
- **Un Worker en un contenedor:** Ejecute `docker logs <container>` en lugar de `leapmux daemon worker logs`.

### HTTP 401 o HTTP 403 {#http-401-or-http-403}

El Worker conserva su registro y vuelve a intentarlo. Primero, averigüe qué componente lo rechaza.

- **Lo rechaza un proxy:** Es el motivo habitual del código 403. El proxy exige un inicio de sesión en `/ws/worker`. Desactive esta exigencia para `/ws/`, porque el Worker envía su propio token al Hub.
- **El Hub no conoce el token:** Después de cinco rechazos con el código 401, el log lo indica. Esto tiene una de estas causas:
  - El Worker pertenece a otro Hub.
  - Alguien lo eliminó hace más de siete días.
  - La base de datos del Hub se restauró a partir de una copia de seguridad más antigua.
  - Un administrador cambió el pepper de los tokens o sustituyó `encryption.key`. Esto afecta a todos los Workers del Hub.

Si el Hub ya no conoce el token, registre de nuevo el Worker:

1. **En la aplicación:** Si la lista **Workers** todavía muestra la máquina, seleccione **Deregister…** en su menú.
2. **En la máquina:** Ejecute `leapmux daemon worker stop`.
3. **En la máquina:** Elimine `credentials.json` del directorio de datos, que de forma predeterminada es `~/.local/share/leapmux/worker`.
4. [Registre la máquina](/docs/machines/outbound-worker/) de nuevo.

No elimine `worker.db`. Ese archivo contiene los títulos de sus espacios de trabajo y la memoria compartida. Si en el paso 1 LeapMux le pide que acepte la eliminación de la única copia, acéptela: la máquina vuelve a aportar su copia después de que usted la registre de nuevo.

### El Worker no está registrado {#the-worker-is-unregistered}

`start` o `run` muestra “the Worker is unregistered”. La máquina no tiene ningún registro en el directorio de datos que usa el comando.

- Si nunca registró la máquina, [regístrela](/docs/machines/outbound-worker/).
- Si usó `--data-dir` o `--config` con `register`, indique ahora la misma opción.
- Si ejecutó `register` con otra cuenta, por ejemplo mediante `sudo`, use esa cuenta o vuelva a registrar la máquina con la correcta.

### El Hub rechazó las claves de un Worker {#the-hub-refused-the-keys-of-a-worker}

El Hub guarda las claves de un Worker en el momento del registro. Si las claves del archivo `credentials.json` del Worker cambian más adelante, el Hub rechaza el Worker, y el Worker se detiene.

- **Un Worker que usted registró:** [Regístrelo de nuevo](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub) en el mismo Hub.
- **El Worker de LeapMux Desktop, `solo` o `dev`:** Reinicie LeapMux. LeapMux registra automáticamente un Worker nuevo.

## Una máquina está en línea, pero muestra “Connection interrupted” {#a-machine-is-online-but-says-connection-interrupted}

El Hub ve la máquina, pero su ventana perdió su propia conexión con ella. Esto ocurre después de una suspensión o de un cambio de red. Haga clic en **Retry Connection** debajo del nombre de la máquina. Si esto no lo soluciona, vuelva a cargar la página. Los agentes siguen trabajando durante ese tiempo.

## LeapMux muestra “Worker public key changed” {#leapmux-says-worker-public-key-changed}

La máquina presenta una clave distinta de la anterior. LeapMux no le envía nada hasta que usted decida. Seleccione primero **Reject**. Después, ejecute `leapmux daemon worker status` en la máquina y [compare las claves](/docs/machines/workers/#when-the-key-of-a-machine-changed).

## No puedo registrar un Worker {#i-cannot-register-a-worker}

Lea el mensaje de `leapmux daemon worker register`. La sección [Cuando falla el registro](/docs/machines/outbound-worker/#when-registration-fails) explica los mensajes.

## Una máquina no se conecta por SSH {#a-machine-does-not-connect-over-ssh}

LeapMux ejecuta el comando `ssh` en uno de sus equipos. Se trata de su propio equipo o del Worker que la lista muestra después de `via`. Haga allí esta comprobación:

```bash
ssh -o BatchMode=yes <machine> true
```

Si el comando muestra un error, el problema está en su configuración de SSH, no en LeapMux. LeapMux Desktop puede pedir una contraseña, por lo que, con esa aplicación, un error relacionado con una contraseña no tiene importancia. Si el comando no muestra nada, busque el texto que LeapMux muestra debajo del nombre de la máquina:

- **“Sign-in required”:** LeapMux necesita su contraseña o su frase de contraseña, y nunca la pide durante un intento automático. Haga clic en **Sign In**.
- **“Permission denied”:** La máquina rechazó su clave, o LeapMux no pudo pedir una contraseña. Solo LeapMux Desktop la pide. Con `leapmux up` o con otro Worker, use una clave sin frase de contraseña o cargue la clave en `ssh-agent`.
- **“SSH host key changed”:** Consulte la sección [SSH host key changed (la clave de host cambió)](/docs/machines/ssh-hosts/#ssh-host-key-changed).
- **“OpenSSH client ('ssh') was not found on PATH”:** Instale OpenSSH en el equipo que ejecuta `ssh` y reinicie LeapMux allí.
- **“unsupported remote platform” o “unsupported remote OS”:** Por SSH, LeapMux admite Linux (`amd64`, `arm64`) y macOS en Apple Silicon. Para Windows, [instale LeapMux en la máquina](/docs/machines/outbound-worker/).
- **“is mounted noexec” o “is not writable”:** Elija otra carpeta en **Remote dir**, dentro de las [opciones avanzadas](/docs/machines/ssh-options/#advanced-options).
- **“direct transport mode requires a valid http(s) Hub URL”:** LeapMux no tiene ninguna dirección que la máquina pueda abrir. Establezca **Transport** en **Auto** o [añada una dirección](/docs/machines/ssh-options/#direct-in-solo-mode).
- **“identity_file … must reside inside …”:** Mueva la clave privada a `~/.ssh` o defina `IdentityFile` en su configuración de SSH.

### LeapMux Desktop no pide ninguna contraseña {#leapmux-desktop-does-not-ask-for-a-password}

Abra **Preferences → Desktop → Interactive SSH authentication**. La sección **Diagnostics** muestra lo que encontró LeapMux.

- **Las preguntas están desactivadas:** Active **Enable interactive SSH prompts**. Compruebe también que **Require non-interactive SSH only** está desactivado en las opciones de la máquina.
- **OpenSSH es anterior a la versión 8.5:** Actualice OpenSSH y haga clic en **Refresh**.
- **“SSH agent: Not detected”:** Una aplicación que se inicia desde el escritorio no siempre ve `SSH_AUTH_SOCK`. Defina `IdentityAgent` en `~/.ssh/config` o exporte `SSH_AUTH_SOCK` en el perfil de su shell de inicio de sesión. Después, haga clic en **Refresh**. Esto también se aplica a los agentes SSH de 1Password, Secretive y Bitwarden.
- **No aparece la opción de guardar una contraseña en Linux:** LeapMux necesita el programa `secret-tool` y un almacén de contraseñas en ejecución, como GNOME Keyring.

### LeapMux vuelve a pedir una contraseña guardada {#leapmux-asks-again-for-a-saved-password}

LeapMux usa una contraseña guardada solo para la misma clave del servidor y la misma pregunta. Cuando el servidor rechaza la contraseña una vez, LeapMux no vuelve a enviarla. Haga clic en **Sign In** y escriba de nuevo la contraseña. Para eliminar la antigua, seleccione **Forget Saved Password** en el menú de la máquina.

### La aplicación web indica que no puede ejecutar SSH {#the-web-app-says-that-it-cannot-run-ssh}

Un navegador no puede ejecutar `ssh`. La sección [Elegir la máquina que ejecuta ssh](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh) muestra tres formas de añadir una.

### Mis agentes remotos se detuvieron después de eliminar una máquina {#my-remote-agents-stopped-after-i-removed-a-machine}

**Remove SSH Host…** también finaliza los agentes, a menos que desmarque **Deregister linked LeapMux Worker**. Para cerrar solo la conexión, seleccione **Disconnect SSH**.

## La página se carga, pero las terminales no se conectan {#the-page-loads-but-terminals-do-not-connect}

La aplicación se abre en la dirección de su proxy, pero las terminales permanecen vacías y los cambios de otras ventanas no aparecen. El proxy no reenvía correctamente las conexiones WebSocket.

En el servidor, consulte el log del Hub con `leapmux daemon hub logs`:

- **`websocket upgrade failed` con `is not authorized for Host`:** El proxy cambia el encabezado `Host` o elimina el puerto. Transmita el encabezado sin cambios. Si usa nginx en un puerto distinto del 443, utilice `$http_host` en lugar de `$host`.
- **Ningún mensaje:** El proxy no reenvía la conexión. Compare su archivo con los [archivos probados](/docs/self-hosting/reverse-proxy/).

## Debo iniciar sesión una y otra vez detrás de un proxy {#i-must-sign-in-again-and-again-behind-a-proxy}

1. Observe la dirección en su navegador. Si **Secure cookies** está activado, o si **Public base URL** tiene el mismo host con `https://`, el inicio de sesión funciona solo en una dirección con `https://`. Con `http://`, el navegador rechaza la cookie.
2. Complete [el paso de los tres ajustes del Hub](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies). Siga el orden de ese paso. Después, todos los usuarios deben iniciar sesión una vez más.
3. Si la sesión caduca solo tras algunos días sin uso, aumente la [duración de la sesión](/docs/self-hosting/configuration-reference/#hub-settings).

## Todas las sesiones muestran la dirección del proxy {#all-sessions-show-the-address-of-the-proxy}

La lista de sesiones muestra la misma dirección para todos los usuarios, o una contraseña incorrecta de un usuario bloquea a los demás. El Hub todavía no confía en su proxy.

1. Añada la dirección del proxy en **Preferences → Administration → Network Access → Trusted reverse proxies**. Para un Hub en un contenedor, es [el gateway de la red de Docker](/docs/self-hosting/reverse-proxy/#other-setups). Si **Secure cookies** está desactivado y **Public base URL** no tiene `https://`, todos los usuarios que acceden a LeapMux a través de este proxy deben volver a iniciar sesión después de este cambio.
2. Si nada cambia, compruebe qué encabezado escribe el proxy. El Hub lee `X-Forwarded-For`, a menos que usted seleccione `Forwarded` en **Header of the trusted proxies**, en la misma página. Si el proxy escribe solo el otro encabezado, el Hub no conoce la dirección de ningún usuario.

## Páginas relacionadas {#related}

- [Sus máquinas (Workers)](/docs/machines/workers/): qué significa cada estado y cada botón.
- [Resolver problemas de servicios y contenedores](/docs/troubleshooting/services-and-containers/): un Hub o un Worker que no se inicia.
- [Resolver problemas de inicio de sesión y datos](/docs/troubleshooting/auth-and-data/): las cuentas, las llaves de acceso y la base de datos.
