---
title: "Añadir una máquina por SSH"
description: "Ejecute agentes y terminales en una máquina Linux o Mac a la que pueda acceder con ssh. LeapMux se copia en ella, por lo que no necesita instalar nada antes."
type: docs
weight: 3
source_blob: 6a61665159b802cc2b7229b8beb7938cf0502cb6
---

Conecte una máquina a la que pueda acceder con `ssh` y ejecute en ella agentes y terminales. No necesita instalar LeapMux antes, porque LeapMux se copia a sí mismo en la máquina.

LeapMux usa el comando `ssh`, el archivo `~/.ssh/config` y las claves SSH de su propio equipo. Así, los agentes, las terminales, los archivos y los worktrees de Git funcionan en la máquina igual que en su propio equipo. Los agentes siguen en marcha allí mientras su equipo está suspendido.

{{< video-clip src="remote-workers-ssh" alt="Demostración animada: en la barra lateral aparece un Worker con conexión saliente ya existente, se abre Connect SSH Host, se selecciona una máquina Linux de la configuración SSH, se verifica su huella digital SHA-256, LeapMux copia e inicia un Worker en ella y se abre allí una terminal que ejecuta uname y git status" caption="Seleccione una máquina de su configuración SSH, compruebe su clave y abra una terminal en ella." >}}

## Antes de empezar {#before-you-start}

- LeapMux se ejecuta en su equipo, como LeapMux Desktop en modo Solo o con `leapmux up`. Para otro tipo de instalación, consulte [Elegir la máquina que ejecuta ssh](#choose-the-machine-that-runs-ssh).
- `ssh <machine>` funciona en una terminal de su equipo. También funciona un host de salto definido en su `~/.ssh/config`.
- La máquina ejecuta Linux (`amd64` o `arm64`) o macOS en Apple Silicon. Para Windows, o para una máquina a la que no pueda acceder con `ssh`, consulte [Añadir una máquina sin acceso SSH](/docs/machines/outbound-worker/).
- Su agente de programación, por ejemplo, `claude` o `codex`, está instalado en la máquina, y usted ya inició sesión en él.

## Conectar la máquina {#connect-the-machine}

{{% steps %}}

### Abrir el formulario {#open-the-form}

En la sección **Workers** de la barra lateral izquierda, haga clic en `>_` (**Connect SSH Host**).

### Elegir la máquina {#choose-the-machine}

Haga clic en un nombre de **From ~/.ssh/config**. Si la máquina no está en la lista, escríbala en **SSH host**, por ejemplo, `gpu-box`, `alice@10.0.0.42` o `alice@10.0.0.42:2222`.

### Probar la conexión {#test-the-connection}

Haga clic en **Test Connection**. LeapMux muestra el sistema operativo de la máquina y los agentes de programación que encontró.

{{< screenshot src="ssh-host-dialog" alt="El cuadro de diálogo Connect SSH Host con dos máquinas de la configuración SSH, la máquina seleccionada ml-train y un resultado verde de la prueba con linux amd64 y los agentes detectados agy, claude y codex" caption="La prueba muestra el sistema operativo y los agentes que LeapMux encontró." >}}

### Comprobar la clave de la máquina {#check-the-key-of-the-machine}

Si su equipo nunca se conectó a esta máquina, se abre **Verify SSH Host Key**. Compare la huella digital con la que le proporciona el administrador de su servidor o su consola en la nube. Si son iguales, haga clic en **Trust & Test**. Si son diferentes, haga clic en **Cancel**, porque es posible que otro servidor responda en lugar del suyo. LeapMux añade una clave de confianza al archivo `known_hosts` de su equipo.

### Conectar {#connect}

Haga clic en **Save & Connect**. Es posible que LeapMux le pida primero que [demuestre su identidad](/docs/security/authentication/#why-leapmux-asks-for-your-password-again). A continuación, LeapMux copia su propio programa en la máquina y lo inicia. La máquina aparece en **Workers** con un punto verde y un distintivo **SSH**.

### Abrir un agente en la máquina {#open-an-agent-there}

Inicie un agente o una terminal nuevos. En el lanzador, haga clic en el botón que muestra el nombre de una máquina y seleccione la máquina nueva en el menú **Worker**. Después, seleccione una carpeta de esa máquina.

{{% /steps %}}

**Save** guarda la máquina sin conectarla. La máquina aparece en **Workers**, donde puede conectarla con un clic.

## Contraseñas, frases de contraseña y llaves de seguridad {#passwords-passphrases-and-security-keys}

Cuando SSH necesita una contraseña, una frase de contraseña, un código de un solo uso o un toque en una llave de seguridad, LeapMux Desktop se lo pide. Para ello, su equipo necesita OpenSSH 8.5 o posterior. Usted elige durante cuánto tiempo conserva LeapMux una contraseña o una frase de contraseña:

- **Use once:** LeapMux la olvida de inmediato.
- **Until LeapMux quits** para una frase de contraseña, o **This session** para una contraseña: LeapMux la conserva en la memoria. De forma predeterminada, LeapMux la olvida después de 12 horas, o después de 4 horas sin uso.
- **El almacén de contraseñas de su sistema operativo**, por ejemplo, el llavero de macOS (Keychain): LeapMux la conserva hasta que usted la elimine. Para eliminar una contraseña, seleccione **Forget Saved Password** en el menú de la máquina. Esta acción no elimina una frase de contraseña guardada. Para eliminar una, abra el almacén de contraseñas y quite la entrada de `LeapMux SSH Credentials` cuya cuenta empieza por `key-v1`.

LeapMux nunca ofrece guardar un código de un solo uso ni un PIN. Para cambiar los dos plazos o desactivar las preguntas, abra [**Preferences → Desktop → Interactive SSH authentication**](/docs/preferences/settings/#choose-how-long-leapmux-keeps-an-ssh-key-unlocked).

Con `leapmux up` y con el comando `leapmux`, LeapMux nunca pregunta. En ese caso, necesita una clave que funcione sin preguntas, por ejemplo, mediante `ssh-agent`. Este comando debe ejecutarse correctamente en el equipo que ejecuta `ssh`:

```bash
ssh -o BatchMode=yes <machine> true
```

LeapMux también usa el agente SSH de su sistema o de su gestor de contraseñas. La página [Modelo de confianza](/docs/security/trust-model/) explica cómo protege LeapMux estos secretos.

## Volver a conectar {#reconnect}

Después de una suspensión o de un fallo de red, LeapMux vuelve a conectarse automáticamente. Espera más tiempo después de cada fallo, pero nunca mucho más de un minuto. Para intentarlo de inmediato, haga clic en **Retry Now** o **Reconnect** debajo del nombre de la máquina.

- **Sign-in required:** Un intento automático nunca pide una contraseña. Haga clic en **Sign In**.
- **La máquina se reinició:** LeapMux vuelve a conectarse e inicia su propio programa en ella. Los agentes se inician de nuevo y conservan sus conversaciones, pero [un turno que el reinicio interrumpió no continúa](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop). Si la máquina sigue teniendo un punto verde, pero no responde, seleccione **Reconnect SSH** en su menú.
- **LeapMux se reinició en su equipo:** Haga clic en **Reconnect**. Para conectar la máquina cada vez que se inicia LeapMux, active **Auto-connect when LeapMux starts** en sus [opciones avanzadas](/docs/machines/ssh-options/#advanced-options).

## Desconectar, detener o eliminar {#disconnect-stop-or-remove}

Seleccione la acción en el menú de la máquina:

| Acción | Agentes y terminales de la máquina | La máquina en LeapMux |
| --- | --- | --- |
| **Disconnect SSH** | Siguen en marcha | Permanece, pero sin conexión. Con el [transporte **Direct**](/docs/machines/ssh-options/#transport), sigue en línea. |
| **Restart Worker…** | Se detienen, y los agentes se inician de nuevo | Permanece |
| **Stop Worker…** | Se detienen | Permanece. LeapMux vuelve a conectarse solo cuando usted lo indica. |
| **Remove SSH Host…** | Se detienen | Desaparece |

{{< callout type="warning" >}}
**Remove SSH Host…** finaliza los agentes y las terminales de una máquina conectada. Para conservarlos, desmarque **Deregister linked LeapMux Worker** en el cuadro de diálogo. Si la máquina no está conectada, sus agentes siguen en marcha, pero usted no puede verlos. Seleccione **Stop remote Worker daemon** para finalizarlos.

Si es su única máquina, al eliminarla pierde también [los títulos de sus espacios de trabajo y la memoria compartida](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles).
{{< /callout >}}

## Actualizar LeapMux en la máquina {#update-leapmux-on-the-machine}

LeapMux muestra **Update available** cuando puede instalar una versión más reciente en la máquina. La actualización finaliza los agentes y los shells de la máquina, y después los agentes se inician de nuevo.

1. Haga clic en **Update** debajo del nombre de la máquina.
2. Deje seleccionada la opción **Refresh remote LeapMux binary before restarting**.
3. Compare las versiones y haga clic en **Update & Restart**. Cuando hay trabajo en curso, el botón muestra **Stop Work, Update and Restart**.

Si el botón muestra **Downgrade & Restart**, usted instalaría una versión más antigua que la que tiene ahora la máquina. En algunas compilaciones de desarrollo, LeapMux no puede determinar qué versión es más antigua. En ese caso, el cuadro de diálogo se lo advierte.

## Elegir la máquina que ejecuta `ssh` {#choose-the-machine-that-runs-ssh}

Un navegador web no puede ejecutar `ssh`, y el Hub nunca lo ejecuta. Un Worker lo ejecuta por usted. LeapMux llama “gateway SSH” a este Worker. El gateway necesita las claves SSH y debe estar en línea mientras usted usa la máquina remota.

| Cómo usa LeapMux | Qué ejecuta `ssh` |
| --- | --- |
| LeapMux Desktop en modo Solo o `leapmux up` | Su equipo. No necesita hacer nada. |
| LeapMux Desktop conectado a un Hub en otra máquina | Su equipo, después de que haga clic en **Run Local Worker on This Device** en **Connect SSH Host** |
| Un navegador web conectado a un Hub en otra máquina | [Otro Worker](/docs/machines/outbound-worker/) que tenga las claves SSH de usted |

Si varios Workers pueden ejecutar `ssh`, seleccione uno en **Connect via Worker**. Después, la lista **Workers** muestra `via <gateway>` debajo de cada máquina SSH.

Si no tiene otro Worker, use el comando `leapmux` en su equipo. La máquina permanece conectada hasta que usted presione `Ctrl+C`:

```bash
leapmux auth login --hub https://hub.example.com
leapmux ssh bridge <host>
```

## Desde la línea de comandos {#from-the-command-line}

Estos comandos hacen lo mismo. Ejecútelos en una terminal fuera de LeapMux. En una pestaña de LeapMux, funcionan solo `leapmux ssh list` y `leapmux ssh get`.

```bash
leapmux ssh config list
leapmux ssh test gpu-box
leapmux ssh connect gpu-box --auto-connect
leapmux ssh list
leapmux ssh disconnect gpu-box
```

Para ejecutar un solo comando en la máquina, añádale `--ssh <host>`. Consulte [Ejecutar comandos en otra máquina](/docs/cli/remote-commands/).

## Si algo sale mal {#if-something-goes-wrong}

### SSH host key changed (la clave de host cambió) {#ssh-host-key-changed}

La máquina muestra una clave distinta de la anterior. Alguien reinstaló el servidor, u otro servidor responde en su lugar. LeapMux rechaza la conexión, y ningún botón permite omitir esta comprobación.

1. Compare la huella digital que aparece en **Presented** con la que le proporciona el administrador de su servidor o su consola en la nube.
2. Si son iguales, ejecute el comando `ssh-keygen -R` del cuadro de diálogo en el equipo que ejecuta `ssh`.
3. Vuelva a conectar la máquina y compruebe la clave nueva.

### El botón para confiar en la clave está desactivado {#the-button-to-trust-the-key-is-disabled}

El botón muestra **Trust & Test** o **Trust & Connect**. Está desactivado cuando la clave del host de salto es desconocida, porque LeapMux puede añadir solo la clave de la máquina final. Ejecute `ssh <jump-host>` una vez en una terminal del equipo que ejecuta `ssh` y acepte allí la clave.

### La máquina no puede ejecutar el programa {#the-machine-cannot-run-the-program}

Algunas máquinas bloquean los programas de la carpeta personal con la opción de montaje `noexec`. Elija otra carpeta en **Remote dir**, en las [opciones avanzadas](/docs/machines/ssh-options/#advanced-options). También puede instalar `leapmux` en la máquina usted mismo y seleccionar **Existing** como [origen del binario](/docs/machines/ssh-options/#binary-source) antes de la primera conexión.

### Reset SSH Worker registration? (restablecer el registro) {#reset-ssh-worker-registration}

LeapMux accedió a la máquina, pero el Hub ya no la conoce. Esto ocurre, por ejemplo, después de restaurar el Hub desde una copia de seguridad antigua.

Un restablecimiento finaliza los agentes y los shells de la máquina, elimina su registro antiguo y la registra de nuevo. Primero, compruebe que el cuadro de diálogo muestra la máquina correcta y que usa el Hub correcto. Después, haga clic en **Reset Registration** y confirme. Si no está seguro, haga clic en **Cancel**.

Para otros errores, consulte [Resolver problemas de máquinas y red](/docs/troubleshooting/workers-and-network/).

## Páginas relacionadas {#related}

- [Opciones de SSH y claves de host](/docs/machines/ssh-options/): otro puerto, otra clave u otra carpeta, y la forma en que la máquina accede a LeapMux.
- [Sus máquinas (Workers)](/docs/machines/workers/): qué significan los puntos y el menú de una máquina.
- [Acceder a un servicio de otra máquina](/docs/machines/tunnels/): abra una base de datos o un servidor de desarrollo de esta máquina.
- [Comandos para SSH](/docs/reference/commands/workers-and-events/#leapmux-ssh): todas las opciones de `leapmux ssh`.
