---
title: "Administrar los Workers"
description: "Registre un Worker desde un script, proteja sus archivos, trasládelo o elimínelo, controle sus conexiones SSH y consulte todos los Workers como administrador."
type: docs
weight: 7
source_blob: 2e755c7e88789a4cb168115acccdf6bc81e8a9d9
---

Esta página está dirigida a la persona que administra un Hub o que prepara máquinas con un script. Explica cómo registrar una máquina desde un script, qué archivos guarda un Worker, cómo trasladar o eliminar un Worker y qué puede ver un administrador.

Un Worker es el programa de LeapMux en una máquina. Ejecuta allí los agentes y las terminales. Otras dos páginas ayudan al usuario de una máquina: [Añadir una máquina sin acceso SSH](/docs/machines/outbound-worker/) muestra cómo registrarla en la aplicación, y [Sus máquinas (Workers)](/docs/machines/workers/) explica la lista **Workers**.

Al planificar, tenga en cuenta tres aspectos:

- **El Worker se conecta al Hub.** Nada se conecta al Worker, así que la máquina no necesita ningún puerto abierto. Funciona detrás de un firewall y en una red privada.
- **Un Worker pertenece a una sola cuenta.** Es la cuenta que aprobó su código o que creó su clave de registro. Ningún otro usuario puede usar el Worker, ni siquiera un administrador. Si varias personas usan el Hub, cada una registra sus propios Workers.
- **Los agentes se ejecutan con la cuenta del sistema operativo del Worker.** Pueden leer y modificar todo lo que esa cuenta puede leer y modificar. Use una cuenta aparte que no sea `root` y que no pueda usar `sudo` sin contraseña. La página [Modelo de confianza](/docs/security/trust-model/#what-an-agent-can-reach) muestra cómo comprobarlo.

LeapMux Desktop y `leapmux up` incluyen su propio Worker, que no necesita registro.

## Registrar un Worker desde un script {#register-from-a-script}

Una persona aprueba una máquina nueva en el navegador. Un script, en cambio, usa una clave de registro. El comando `leapmux` debe estar [instalado](/docs/getting-started/installation/) en la máquina (en este ejemplo, `build-box`). Ejecute estos comandos en su propio equipo. Antes, inicie sesión en él con la cuenta desde la que se usará el Worker:

```bash
leapmux worker key create --json | jq -r .data.key \
  | ssh build-box leapmux daemon worker register --hub https://hub.example.com \
      --name build-box --registration-key-stdin
ssh -t build-box leapmux daemon worker start --startup=boot --yes
```

- **El primer comando** le pide que demuestre su identidad en el navegador si no lo ha hecho recientemente. Antes de que un script se ejecute sin usted, ejecute una vez `leapmux worker key create` y demuestre su identidad. La verificación es válida durante {{< duration elevation-window >}}, así que un script que se ejecute más tarde necesita una nueva. Consulte la sección sobre la [elevación de privilegios](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).
- **La clave** funciona una sola vez y es válida durante {{< duration registration-key-ttl >}}. `--registration-key-stdin` la lee de la entrada estándar, por lo que no aparece ni en la lista de procesos ni en el historial del shell. Ninguna opción admite la propia clave como valor.
- **El último comando** instala el servicio y lo inicia. `--yes` confirma la instalación del servicio. En macOS y Linux, `sudo` puede solicitar una contraseña de todos modos, y `ssh -t` le permite escribirla.
- **Si `ssh` no encuentra `leapmux`** en la máquina, escriba la ruta completa del programa.

Después, compruebe la conexión con `leapmux worker ping name:build-box`. Si el primer comando muestra un error, consulte [Cuando falla el registro](/docs/machines/outbound-worker/#when-registration-fails).

## Direcciones para `--hub` {#addresses-for---hub}

| Forma | Ejemplo | Uso |
| --- | --- | --- |
| `https://` o `http://` | `https://hub.example.com` | Un Hub en otra máquina |
| `unix:<path>` | `unix:/run/leapmux/hub.sock` | Un Hub en el mismo Mac o en la misma máquina Linux |
| `npipe:<name>` | `npipe:leapmux-hub` | Un Hub en la misma máquina Windows |

Solo `register` acepta esta opción. Para usar otra dirección más adelante, [vuelva a registrar el Worker](#move-a-worker-to-another-hub).

## Archivos de un Worker {#files-of-a-worker}

El Worker guarda estos archivos en su directorio de datos, que de forma predeterminada es `~/.local/share/leapmux/worker`:

| Archivo | Contenido | ¿Protegerlo? | ¿Hacer una copia de seguridad? |
| --- | --- | --- | --- |
| `credentials.json` | La dirección del Hub, el token del Worker y sus claves privadas | Sí. Una copia puede actuar como este Worker. | Sí |
| `worker.db` | Las conversaciones, la salida de las terminales, los títulos de todos los espacios de trabajo y la memoria compartida, sin cifrar | Sí. Pueden contener código fuente y contraseñas. | Para conservar el historial. Si tiene una sola máquina, este archivo es además la única copia de los títulos y de la memoria compartida. |
| `scratch/` | Las carpetas Scratch que se conservan y sus marcadores | Sí. Las carpetas pueden contener archivos personales. | Junto con `worker.db` y ambos marcadores |
| `lifecycle/` | Bloqueos | No lo modifique | No |

Incluya todo el directorio `scratch/` junto con `worker.db` tanto en la copia de seguridad como en la restauración. Conserve el nombre que el Worker genera para cada carpeta Scratch. El Worker usa ese nombre para localizar la carpeta en la base de datos. Comprueba el archivo compartido `scratch-base-id` y un token distinto para cada carpeta, guardado en el archivo `.leapmux/scratch-token` de esa carpeta.

Por ejemplo, un Worker independiente con `--data-dir /srv/leapmux/worker` guarda estos archivos para una carpeta Scratch. En la última ruta, el nombre que el Worker genera para la carpeta empieza por `Ab12`.

```text
/srv/leapmux/worker/worker.db
/srv/leapmux/worker/scratch/scratch-base-id
/srv/leapmux/worker/scratch/Ab12Cd34Ef56Gh78Ij90Kl12Mn34Op56Qr78St90Uv12Wx34/.leapmux/scratch-token
```

Si inicializa Git más adelante, el token permanece en la carpeta Scratch. Git puede mostrar `.leapmux/scratch-token` como un archivo sin seguimiento. Revise los archivos preparados (staged) antes de confirmar los cambios.

El directorio de estado, que de forma predeterminada es `~/.local/state/leapmux/worker`, contiene los logs, las opciones guardadas del servicio y las claves de otros Workers en los que confía este Worker. Mientras un registro está sin terminar, contiene también `pending-registration.json`, que incluye claves privadas.

Si usa otro directorio de datos, el directorio de estado es `~/.local/state/leapmux/instances/<hash>`. `leapmux daemon worker status` muestra la ruta del log, que le permite localizar ese directorio.

La página [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/) muestra cómo hacer una copia de seguridad.

## Trasladar un Worker a otro Hub {#move-a-worker-to-another-hub}

Siga también estos pasos para cambiar la dirección del Hub o para dar claves nuevas a un Worker. El Worker se convierte en un Worker nuevo, y sus pestañas antiguas no se trasladan a él. Sus agentes y shells finalizan.

Ejecute estos comandos en la máquina. El tercero muestra una dirección. Ábrala y siga los pasos de [Aprobar el código](/docs/machines/outbound-worker/#approve-the-code) antes de iniciar el Worker:

```bash
leapmux daemon worker stop
leapmux daemon worker deregister
leapmux daemon worker register --hub https://new-hub.example.com
leapmux daemon worker start
```

Para llevar su memoria compartida a otro Hub, primero [guárdela en un archivo](/docs/workspace/shared-memory/#keep-a-backup) y después impórtela allí.

`deregister` debe poder conectarse al Hub antiguo. Si el Hub antiguo ya no existe o no conoce el Worker, elimine `credentials.json` del directorio de datos en lugar de ejecutar el segundo comando. Si el Hub antiguo todavía muestra el Worker, elimínelo también allí.

## Eliminar un Worker {#remove-a-worker}

Cuando anula el registro de un Worker, el Hub finaliza todo lo que se ejecuta en él y cierra su acceso de inmediato. Esta acción no se puede deshacer. El archivo `worker.db` permanece en la máquina, con su copia de los títulos de los espacios de trabajo y de la [memoria compartida](/docs/workspace/shared-memory/). La máquina no recibe ningún cambio posterior de estos datos.

- **En la aplicación:** Abra el menú del Worker en la sección **Workers** y seleccione **Deregister…**.
- **En la línea de comandos,** para uno de sus Workers: Ejecute `leapmux worker deregister <worker>`.
- **En la máquina:** Ejecute `leapmux daemon worker stop` y después `leapmux daemon worker deregister`.
- **Como administrador,** para el Worker de cualquier usuario: Ejecute `leapmux admin worker deregister <worker>`.

Un Worker que está en línea elimina su registro y finaliza. Un Worker que está sin conexión hace lo mismo en su siguiente conexión, si se conecta en un plazo de siete días. Pasado ese plazo, el Hub ya no lo conoce, y el Worker [sigue intentando conectarse](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) hasta que usted lo detenga.

Para eliminar también el servicio en segundo plano, ejecute `leapmux daemon worker disable` en la máquina.

{{< callout type="warning" >}}
Cuando elimina la única máquina de una cuenta, la cuenta pierde los títulos de sus espacios de trabajo y su memoria compartida. Por eso, LeapMux le pide que lo acepte. En la línea de comandos, añada `--remove-only-copy`.
{{< /callout >}}

Puede recuperar estos datos mientras exista el archivo `worker.db`: vuelva a registrar la misma máquina con la misma cuenta, y la máquina aportará su copia. La aplicación y los comandos indican también si la máquina tiene cambios que todavía no ha enviado.

Con dos tipos de Workers, el procedimiento es diferente:

- **Una máquina a la que LeapMux se conecta por SSH** tiene [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove) en lugar de **Deregister…**.
- **El Worker de LeapMux Desktop o de `leapmux up`** no tiene **Deregister…** mientras está en línea. LeapMux lo registra por sí mismo.

## Controlar las conexiones SSH {#control-ssh-connections}

Un Worker puede conectarse a otras máquinas [por SSH](/docs/machines/ssh-hosts/). Para ello, usa las claves SSH y la configuración de SSH de su propia cuenta del sistema operativo. El Hub nunca ejecuta `ssh`, y no guarda claves SSH ni una lista de estas máquinas.

Para prohibirlo en un Worker, inícielo con `--ssh-enabled=false`, o escriba `ssh_enabled: false` en su archivo de configuración.

| Worker | Se conecta a otras máquinas | ¿Se puede cambiar? |
| --- | --- | --- |
| Un Worker que usted registró | Sí | Sí, con `ssh_enabled` |
| El Worker de `solo` o `dev`, y el de LeapMux Desktop | Sí | No |
| Un Worker que LeapMux inició por SSH | No | No |

Defina las variables `LEAPMUX_SSH_CONFIG` y `LEAPMUX_SSH_KNOWN_HOSTS` para usar otros archivos de SSH. En una red sin Internet, `LEAPMUX_SSH_WORKER_BINARY` indica el programa que LeapMux copia a la otra máquina. La página [Referencia de la CLI](/docs/reference/cli-reference/) enumera estas variables. Para un servicio en segundo plano, escríbalas en su [archivo de entorno](/docs/self-hosting/services/).

## Rechazar el acceso desde sus otros Workers {#refuse-your-other-workers}

Los agentes y las terminales de uno de sus Workers pueden usar todos los demás Workers de su cuenta. Pueden leer archivos en ellos, abrir terminales e iniciar agentes. Si una máquina debe quedar fuera del alcance de esos agentes y terminales, desactive este acceso en ella:

```bash
leapmux daemon worker start --accept-worker-calls=false
```

También puede escribir `accept_worker_calls: false` en el archivo de configuración del Worker, o en `solo.yaml` para [el Worker de `solo`](/docs/self-hosting/configuration-reference/#the-worker-of-solo-and-dev).

Para el Worker que LeapMux Desktop [ejecuta en su equipo para un Hub remoto](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub), desactive **Preferences → Desktop → Let agents on your other machines use this computer**. LeapMux aplica este cambio sin reiniciar, por lo que los agentes de su equipo siguen en ejecución. Cuando usted desactiva el ajuste, LeapMux cierra de inmediato los túneles y las conexiones que sus otros Workers tienen abiertos.

Con la opción desactivada, el Worker rechaza todos los comandos y todos los túneles de un agente o una terminal de otro Worker. También rechaza una pestaña de navegador de otro Worker que [use la red de este](/docs/workspace/browser/#use-the-network-of-another-machine), aunque la pestaña la haya abierto usted mismo. La opción no impide lo siguiente:

- **Su propio uso:** Usted puede seguir usando este Worker en la aplicación y con el comando `leapmux` fuera de LeapMux.
- **Un programa que usa el inicio de sesión de usted:** Este Worker no puede distinguir entre un programa así y usted. Por lo tanto, no ejecute `leapmux auth login` en una máquina cuyos agentes no deban acceder a este Worker.
- **El cierre de una pestaña:** Es el Hub el que cierra las pestañas, por lo que un agente o una terminal de otro Worker puede cerrar de todos modos una pestaña de este Worker. En ese caso, termina el agente o el shell de esa pestaña.
- **Los títulos y la memoria compartida:** La máquina los sigue recibiendo, porque todas las máquinas de la cuenta los contienen. Por lo tanto, un agente de otra máquina puede guardar una entrada que los agentes de esta máquina leen y siguen.
- **El sentido inverso:** Los agentes de este Worker pueden seguir usando los demás Workers de su cuenta. Para impedir también esto, desactive la opción en esos Workers.

Un Worker que LeapMux inició por SSH no tiene esta opción.

## Cómo mantiene un Worker su conexión {#how-a-worker-keeps-its-connection}

El Hub envía un ping a cada Worker cada 10 segundos. Cierra la conexión después de dos pings sin respuesta. El Worker la cierra cuando no llega ningún ping durante 30 segundos.

A continuación, el Worker intenta volver a conectarse automáticamente mientras siga en ejecución. Espera 1 segundo antes del primer intento y duplica el tiempo después de cada fallo, hasta un máximo de 3 minutos. Cada espera puede ser hasta un 20 % más corta o más larga, para evitar que muchos Workers se conecten al mismo tiempo. Durante este tiempo, sus agentes siguen trabajando.

## Ver los Workers de todos los usuarios {#see-the-workers-of-all-users}

Un administrador puede ver y eliminar cualquier Worker. Ejecute estos comandos en un shell fuera de LeapMux, después de [iniciar sesión con permisos de administrador](/docs/self-hosting/admin-cli/):

| Comando | Qué hace |
| --- | --- |
| `leapmux admin worker list` | Enumera los Workers. Añada `--user alice` para un solo usuario, o `--status all` para incluir los eliminados. |
| `leapmux admin worker get <worker>` | Muestra un Worker, aunque se haya eliminado. |
| `leapmux admin worker deregister <worker>` | Elimina un Worker. |
| `leapmux admin worker reg-key list` | Enumera las claves de registro válidas. Añada `--include-expired` para ver las demás. |
| `leapmux admin worker reg-key revoke <reg-key>` | Invalida una clave. |
| `leapmux admin worker reg-key purge-expired` | Elimina las claves caducadas y revocadas. |

En la lista, el estado `active` significa que el Worker está registrado. La columna `ONLINE` indica si está conectado en este momento, y `LAST SEEN` indica la hora de su última conexión.

Un administrador no puede crear una clave para otro usuario. Cada usuario crea sus propias claves.

## Páginas relacionadas {#related}

- [Sus máquinas (Workers)](/docs/machines/workers/): los estados de una máquina, cómo detenerla y reiniciarla, y qué hacer ante una clave modificada.
- [Resolver problemas de máquinas y red](/docs/troubleshooting/workers-and-network/): por qué una máquina está sin conexión.
- [Navegador en un Worker](/docs/self-hosting/worker-browser/): cómo preparar una máquina para las pestañas de navegador.
- [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/): cómo guardar los archivos de un Worker e instalar una versión nueva.
