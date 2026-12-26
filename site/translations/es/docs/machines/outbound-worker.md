---
title: "Añadir una máquina sin acceso SSH"
description: "Ejecute agentes en una máquina detrás de un firewall, en Windows o en un servidor siempre encendido: registre la máquina en su Hub e inicie LeapMux en ella."
type: docs
weight: 5
source_blob: 33109230b5b24f4e5ce2c64132cc4b5665a398ac
---

Añada una máquina a la que no pueda acceder con `ssh`, por ejemplo, una estación de trabajo de la oficina o un equipo con Windows. Usted instala LeapMux en la máquina, y la máquina se conecta por sí misma a su Hub. No necesita abrir ningún puerto en ella.

Use este método también para un servidor que debe seguir accesible cuando su propio equipo está apagado. Si puede acceder a la máquina con `ssh`, [añadirla por SSH](/docs/machines/ssh-hosts/) requiere menos trabajo.

```mermaid
flowchart LR
  You["Su equipo o teléfono"]
  Hub["Su Hub"]
  Machine["La máquina nueva"]

  You -->|"HTTPS"| Hub
  Machine -->|"HTTPS"| Hub
```

Ambos lados se conectan al Hub, y el Hub transmite el tráfico cifrado entre ellos. La máquina pertenece a la cuenta de LeapMux que la añade. Ningún otro usuario puede usarla, ni siquiera un administrador, por lo que cada usuario añade sus propias máquinas.

## Antes de empezar {#before-you-start}

- **Un Hub al que la máquina pueda acceder.** Es uno de estos dos:
  - **Un Hub en un servidor,** en el que usted tiene una cuenta. Puede usar la máquina nueva incluso mientras su propio equipo está apagado. La página [Alojar un Hub en su servidor](/docs/guides/host-a-hub/) muestra cómo instalar uno.
  - **LeapMux en su propio equipo,** en modo Solo. Primero [añada una dirección de red](/docs/machines/phone-and-other-devices/) que la máquina nueva pueda abrir. Puede usar la máquina nueva solo mientras LeapMux se ejecuta en su equipo.
- **El comando `leapmux`** en la máquina nueva. Consulte [Instalar LeapMux](/docs/getting-started/installation/). El script de instalación le indica que ejecute `leapmux up`. No lo ejecute allí, porque inicia un segundo LeapMux.
- **Su agente de programación** en la máquina nueva, por ejemplo, `claude` o `codex`, con la sesión ya iniciada en él.
- **Una cuenta del sistema operativo que no sea `root`** y que no pueda usar `sudo` sin una contraseña. Un agente puede hacer todo lo que puede hacer esta cuenta. La sección [A qué puede acceder un agente](/docs/security/trust-model/#what-an-agent-can-reach) muestra cómo comprobar la cuenta.

Compruebe en la máquina nueva que el Hub responde. Escriba la dirección de su propio Hub. En Windows, escriba `curl.exe` en lugar de `curl`:

```bash
curl -sI https://hub.example.com/
```

## Añadir la máquina {#add-the-machine}

{{% steps %}}

### Obtener los comandos {#get-the-commands}

En LeapMux, haga clic en **+** en la sección **Workers** de la barra lateral izquierda. Se abre **Register Worker**. Escriba un nombre en **Worker name**, por ejemplo, `gpu-box`. Para Windows, seleccione **PowerShell**.

{{< screenshot src="register-worker-dialog" alt="El cuadro de diálogo Register Worker con un campo para el nombre del Worker, una elección entre POSIX y PowerShell, un comando para registrar la máquina, un campo para el código que muestra ese comando y un comando para iniciar el Worker" caption="El cuadro de diálogo muestra los tres pasos para la máquina nueva." >}}

El primer comando no contiene ningún secreto, así que puede enviarlo a la máquina por cualquier medio.

### Ejecutar el comando en la máquina {#run-the-command-on-the-machine}

Copie el primer comando y ejecútelo en la máquina nueva. Para PowerShell, el comando es más largo. Para los demás shells, tiene este aspecto:

```bash
leapmux daemon worker register --hub 'https://hub.example.com' --name 'gpu-box'
```

En modo Solo, compruebe la dirección que sigue a `--hub`. Si contiene `127.0.0.1` o `localhost`, sustitúyala por la dirección de red de su equipo, por ejemplo, `http://192.168.1.20:4327`.

El comando muestra una dirección y un código de seis caracteres, y queda a la espera. Si no puede acceder al Hub, lo vuelve a intentar durante un máximo de cinco minutos.

### Aprobar el código {#approve-the-code}

Escriba el código en el cuadro de diálogo, o abra la dirección en un navegador en el que tenga la sesión iniciada. LeapMux muestra la dirección IP de la máquina y la hora de la solicitud. Compare ambos datos con los de su máquina y haga clic en **Approve**. Es posible que LeapMux le pida antes que [demuestre su identidad](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).

{{< callout type="warning" >}}
Apruebe un comando solo si lo ha ejecutado usted mismo. Nunca apruebe un código que le haya enviado otra persona. La máquina se convierte en uno de sus Workers, y puede acceder a sus espacios de trabajo y a sus demás máquinas.
{{< /callout >}}

A continuación, el comando muestra `Approved by` seguido de su nombre de usuario, y `Worker registered.` Si muestra otro nombre de usuario, el Worker pertenece ahora a esa persona. Ejecute `leapmux daemon worker deregister` en la máquina y no inicie el Worker.

El código es válido durante {{< duration registration-code-ttl >}}. Cuando el Hub puede enviar correo electrónico y su dirección está verificada, también le escribe para informarle de cada Worker nuevo.

### Iniciar LeapMux en la máquina {#start-leapmux-on-the-machine}

Ejecute el segundo comando en la máquina:

```bash
leapmux daemon worker start
```

El comando hace dos preguntas:

1. **Cuándo se inicia LeapMux:** Presione `Enter` para aceptar la respuesta sugerida. Con esa respuesta, LeapMux se inicia en un equipo personal cuando usted inicia sesión en él. En un servidor Linux sin escritorio, se inicia con la máquina y se ejecuta aunque nadie haya iniciado sesión. Si quiere este comportamiento en otra máquina, escriba `2`.
2. **Si instalar o no el servicio:** Escriba `y`. Si solo presiona `Enter`, no cambia nada.

En Windows, el comando pide después la contraseña de su cuenta. En macOS y Linux, `sudo` puede pedir su contraseña si LeapMux va a iniciarse con la máquina.

{{< callout type="warning" >}}
No escriba `sudo` delante del comando. De lo contrario, LeapMux y todos sus agentes se ejecutarían como `root`.
{{< /callout >}}

### Comprobar que está en línea {#check-that-it-is-online}

El cuadro de diálogo de LeapMux muestra ahora “gpu-box is online”. Haga clic en **Close**. La máquina tiene un punto verde en **Workers**.

### Abrir un agente en la máquina {#open-an-agent-there}

Inicie un agente nuevo. En el lanzador, haga clic en el botón que muestra el nombre de una máquina y seleccione la máquina nueva en el menú **Worker**. Después, seleccione una carpeta de esa máquina, escriba un mensaje y haga clic en **Send**.

{{% /steps %}}

La máquina vuelve a conectarse automáticamente después de un fallo de red o de un reinicio.

Una máquina nueva recibe [los títulos de sus espacios de trabajo y la memoria compartida](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles) de otra de sus máquinas. Mantenga en línea una de las que ya tenía hasta que **Preferences → Memory** muestre la máquina nueva como **Up to date** (al día).

## Desde la línea de comandos {#from-the-command-line}

No necesita el cuadro de diálogo. Ejecute en la máquina nueva los dos comandos de los pasos anteriores y abra la dirección que muestra el primero.

Después, compruebe la conexión desde su propio equipo e inicie un agente. Sustituya la carpeta por un repositorio de la máquina nueva. Si tiene más de un espacio de trabajo, añada `--workspace <title>`. En modo Solo, omita el primer comando:

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:gpu-box
leapmux agent open --worker name:gpu-box --provider claude --dir /home/dev/my-project \
  --worktree fix-login --message "Find out why the login test fails, and fix it."
```

Para preparar muchas máquinas sin tener que aprobar cada una, consulte [Registrar un Worker desde un script](/docs/self-hosting/managing-workers/#register-from-a-script).

## Si algo sale mal {#if-something-goes-wrong}

### Cuando falla el registro {#when-registration-fails}

Si el primer comando se detuvo antes de mostrar un resultado, por ejemplo, después de `Ctrl+C` o de un fallo de red, vuelva a ejecutarlo. Si el Hub ya registró la máquina, LeapMux completa ese registro. De lo contrario, muestra un código nuevo.

| El mensaje dice | Causa | Qué hacer |
| --- | --- | --- |
| “no machine waits with this code” (en el cuadro de diálogo) | El código tiene un error de escritura o ha caducado. | Compruebe el código o vuelva a ejecutar el comando. |
| “A machine at an unknown address asked” (en el cuadro de diálogo) | El Hub está detrás de un proxy inverso y no puede leer la dirección de la máquina. | Compruebe que la hora de la solicitud coincide con la hora en que usted ejecutó el comando, y apruebe un comando solo si lo ha ejecutado usted mismo. El administrador puede corregir [los encabezados del proxy](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers). |
| “This LeapMux Hub has no owner yet” | El Hub todavía no tiene ningún administrador o, en modo Solo, ninguna contraseña. Mientras sea así, responde solo en las direcciones que enumera el mensaje. | Realice una de las acciones que enumera el mensaje y vuelva a ejecutar el comando. |
| “nobody approved the registration before its code expired” | El código es válido durante {{< duration registration-code-ttl >}}. | Vuelva a ejecutar el comando y apruebe el código nuevo. |
| “registration key invalid or already consumed” | Una clave de registro, que usan solo los scripts, funciona una sola vez y es válida durante {{< duration registration-key-ttl >}}. | Cree una clave nueva y ejecute el comando con ella. |
| “a pending registration for Hub … exists” | Un intento anterior con otro Hub no se completó. | Para descartarlo, elimine el archivo que indica el mensaje y vuelva a ejecutar el comando. Para completarlo, ejecute el comando con la dirección del otro Hub. |
| “this worker is already registered” | La máquina ya tiene un registro. | Inicie LeapMux en ella o [vuelva a registrarla](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub). |
| “this account already has … workers registered” | Alcanzó el límite de su Hub. | [Elimine una máquina antigua](/docs/machines/workers/#remove-a-machine) o pida al administrador que aumente [el límite](/docs/self-hosting/configuration/#limits-for-each-user). |

### Cuando la máquina no se inicia o sigue sin conexión {#when-the-machine-does-not-start-or-stays-offline}

- **El comando de inicio rechaza en Linux el arranque al iniciar sesión:** Este tipo de arranque necesita una sesión de escritorio activa. Vuelva a ejecutar el comando y elija `2`.
- **El comando de inicio dice “the Worker is unregistered”:** Registró la máquina con otra cuenta o con `sudo`. Consulte [El Worker no está registrado](/docs/troubleshooting/workers-and-network/#the-worker-is-unregistered).
- **La máquina sigue sin conexión:** Ejecute en ella `leapmux daemon worker status` y siga [las comprobaciones para una máquina sin conexión](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline).

## Páginas relacionadas {#related}

- [Sus máquinas (Workers)](/docs/machines/workers/): el estado de cada máquina y cómo detenerla, reiniciarla o eliminarla.
- [Administrar los Workers](/docs/self-hosting/managing-workers/): los archivos de la máquina y cómo trasladarla a otro Hub.
- [Ejecutar como servicio](/docs/self-hosting/services/): el arranque, el estado y los logs en la máquina.
- [Acceder a un servicio de otra máquina](/docs/machines/tunnels/): abra una base de datos o un servidor de desarrollo de esta máquina.
