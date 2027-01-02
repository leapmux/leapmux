---
title: "Modelo de confianza"
description: "Qué puede ver y qué no un Hub de LeapMux, por qué el cifrado no protege de un Hub comprometido y a qué pueden acceder un agente, una pestaña y una máquina SSH."
type: docs
weight: 1
source_blob: e296ddcfcc2ba4b60bb1c0dfb629d849deed47c9
---

Esta página indica qué puede ver el Hub, frente a qué no protege el cifrado y a qué puede acceder un agente. El Hub es el servidor situado entre su aplicación y sus máquinas. La página de inicio de LeapMux lo llama servidor de retransmisión.

En resumen:

- **Un Hub que solo retransmite mensajes no puede leer su trabajo.** La aplicación y el Worker, que es el programa que ejecuta sus agentes, cifran de extremo a extremo los chats, las terminales y los archivos.
- **El cifrado no ofrece protección frente a un Hub comprometido.** El Hub decide quién es usted. Un Hub controlado por un atacante puede actuar en nombre de usted en sus máquinas.
- **Un agente puede hacer todo lo que puede hacer la cuenta de su Worker.** Un worktree separa archivos. No es un sandbox (entorno aislado).

Por eso, use un Hub que administre usted mismo o uno a cuyo operador confiaría sus máquinas.

```mermaid
flowchart LR
    Frontend["Frontend (navegador o LeapMux Desktop)"]
    Hub["Hub (cuentas, disposiciones, retransmisión)"]
    Worker["Worker (agentes, terminales, archivos)"]

    Frontend <-->|"HTTPS"| Hub
    Hub <-->|"HTTPS y WebSocket"| Worker
    Frontend -.->|"Canal cifrado de extremo a extremo, retransmitido por el Hub"| Worker
```

La línea de puntos es el canal cifrado. Pasa por el Hub, pero el Hub no puede leerlo. El Hub puede leer el resto del tráfico de las líneas continuas, como su inicio de sesión y la disposición de sus espacios de trabajo.

## Qué puede ver y qué no puede ver el Hub {#what-the-hub-can-and-cannot-see}

En esta tabla, “el Hub” se refiere a cualquiera que pueda leer su memoria RAM, sus logs o su base de datos junto con su archivo de claves.

| El Hub **puede** ver | El Hub **no puede** ver |
| --- | --- |
| Su nombre de usuario, su nombre para mostrar y su dirección de correo electrónico, y el hash de su contraseña | Sus chats con agentes: los prompts, las respuestas, las llamadas a herramientas y sus resultados |
| Sus inicios de sesión: la hora, la dirección IP y el navegador o la aplicación | Lo que escribe en una terminal y la salida de esta |
| Sus llaves de acceso (la parte pública), los proveedores de inicio de sesión vinculados, las aplicaciones conectadas y sus permisos | El contenido de los archivos y los diffs |
| El ID, el número de versión, la hora y la clase de tamaño de cada cambio en el título de un espacio de trabajo o en la memoria compartida, y qué máquina lo hizo | Los títulos de los espacios de trabajo y de las pestañas, y los nombres, las rutas y las ramas de sus repositorios |
| Si un cambio de este tipo corresponde a un título o a la memoria compartida | Las entradas, las instrucciones y los roles de la [memoria compartida](/docs/workspace/shared-memory/) |
| La disposición de sus espacios de trabajo: el tipo, la posición y el Worker de cada pestaña, y el tamaño de los tiles y las ventanas | Las páginas de sus pestañas de navegador |
| Qué vista muestra una pestaña de archivo o de artefacto, como un diff | Sus artefactos y los títulos de estos |
| Sus Workers: el ID, las claves públicas, la dirección IP, el estado de conexión y la hora de la última conexión | El nombre, el nombre de host y el sistema operativo de un Worker |
| El orden de las ubicaciones, los cambios en ese orden, y el Worker y el ID de cada ubicación | El checkout o la carpeta que corresponde a ese ID. Para cada espacio de trabajo, el Worker proporciona a la aplicación un ID de ubicación distinto a través del canal cifrado. |
| Que un espacio de trabajo tiene una carpeta anclada, y en qué Worker | La ruta de esa carpeta |
| Las preferencias de su cuenta y cuál de sus clientes está activo | Su uso de tokens y sus costos |
| Cuándo un cliente pide al Hub que cierre un recordatorio de instalación en sus otros dispositivos | Qué archivos de un Worker necesitan reparación |
| Los metadatos de entrada de webhooks (el Worker de destino, el ID del evento, la marca de tiempo y el tamaño del texto cifrado) y qué Worker mantiene una concesión de escucha de mensajería | Las cargas útiles de los webhooks Sealed Mailbox, el texto de las notificaciones de Web Push y los tokens, los destinos y las listas de permitidos de los canales de mensajería |
| La hora y el tamaño de cada mensaje cifrado | El contenido de cualquier mensaje cifrado |
| Nada sobre sus consultas de búsqueda ni sobre los archivos de índice locales | Sus consultas de búsqueda, los resultados de búsqueda y los índices de búsqueda locales del Worker |

### Cómo protege LeapMux los títulos de los espacios de trabajo {#how-leapmux-protects-workspace-titles}

Cada una de sus máquinas guarda los títulos de todos sus espacios de trabajo y la [memoria compartida](/docs/workspace/shared-memory/) completa. El Hub no guarda ninguna de las dos cosas. Se limita a retransmitir los cambios: la máquina que hace un cambio lo cifra para las demás máquinas de usted, y solo ellas pueden descifrarlo. El Hub elimina el cambio cifrado cuando todas las máquinas lo tienen, o después de {{< duration account-store-retention >}}. El Hub conserva un cambio más tiempo cuando ninguna de las máquinas registradas actualmente lo tiene, porque una máquina que vuelva a conectarse todavía puede necesitarlo.

Este cifrado protege los títulos y la memoria compartida frente a un Hub que solo lee su propia memoria RAM, su base de datos y su tráfico. Tiene estos límites:

- **Un Hub que actúa en contra de usted puede hacerse pasar por usted,** así que puede leer, modificar y eliminar todos estos datos. Algunos métodos no dejan rastro: una hora falsa, una lista falsa de espacios de trabajo eliminados, un texto antiguo que reaparece y una copia incompleta.
- **Puede dar a sus máquinas una clave falsa** de una máquina que nunca han visto y, a continuación, leer lo que envían a esa máquina. También puede registrar en nombre de usted una máquina propia, que a partir de ese momento lo recibe todo. La aplicación no puede avisarle de que una clave es falsa. Para comprobar una máquina nueva, compare la línea `Key SHA-256` que muestra en ella `leapmux daemon worker status` con la salida de `leapmux daemon worker cross-worker-pins list` en otra máquina.
- **Una máquina que usted eliminó** conserva la copia que tiene. No recibe ningún cambio posterior.
- **Cada máquina lo contiene todo.** LeapMux guarda un chat solo en la máquina de su agente, y un [chat paralelo](/docs/agents/side-chats/#find-a-side-chat-again), con el texto que usted seleccionó, solo en la máquina del agente que respondió a la primera pregunta de ese chat paralelo. Sin embargo, guarda los títulos y la memoria compartida en todas las máquinas de usted. La opción que [rechaza el acceso desde sus otros Workers](/docs/self-hosting/managing-workers/#refuse-your-other-workers) no cambia esto.

### Índices de búsqueda locales en un Worker {#local-search-indexes-on-a-worker}

Cada Worker mantiene dos archivos de índice SQLite locales y descartables en su directorio de datos con permisos de archivo `0600`: `search.db` (chats y artefactos) y `search-code.db` (código de espacios de trabajo). La búsqueda en la memoria compartida, los borradores de comentarios de revisión y las automatizaciones se realiza directamente en cada Worker sin escribir ese contenido en `search.db`. El Hub nunca recibe consultas de búsqueda, resultados ni contenido de los índices en texto plano; todas las llamadas RPC de búsqueda viajan por el canal cifrado de extremo a extremo entre la aplicación o la CLI y cada Worker.

- **Borrado físico:** Cuando usted elimina o purga un chat o un artefacto, o cuando ejecuta **Clear Search Data…**, el Worker elimina las filas indexadas, vacía las tablas de vocabulario, optimiza el índice FTS5 y realiza un checkpoint del WAL para que no queden bytes eliminados en `search.db` ni en `search.db-wal`.
- **Restablecimiento por cambio de propietario:** Si un Worker se vuelve a registrar en otra cuenta, el Worker detecta el cambio de propietario, elimina ambos archivos de índice locales y los reconstruye para el nuevo propietario.

## Frente a qué no protege el cifrado {#what-the-encryption-does-not-protect-you-from}

El Worker no puede comprobar quién abre un canal. El Hub gestiona su inicio de sesión e indica al Worker quién es usted. Por lo tanto, el cifrado no ofrece protección frente a lo siguiente:

- **Un Hub comprometido o malicioso.** Puede abrir en nombre de usted un canal propio con su Worker y, a continuación, leer archivos y ejecutar comandos. También puede enviar código modificado a su navegador web.
- **Un administrador del Hub.** Un administrador puede restablecerle la contraseña e iniciar sesión como si fuera usted, o emitir un token para su cuenta.
- **Su proveedor de inicio de sesión.** Quien controle su cuenta en GitHub, Google u otro proveedor vinculado puede iniciar sesión como si fuera usted.
- **Una sesión o una credencial robadas.** Quien copie la cookie de sesión de su navegador o el archivo de credenciales del comando `leapmux` puede actuar en nombre de usted hasta que [revoque ese acceso](/docs/security/end-access/).
- **Una persona con acceso a la máquina del Worker.** El Worker guarda sus conversaciones y la salida de sus terminales en un [archivo sin cifrar](/docs/security/encryption-and-data/#on-a-worker). Ese archivo contiene también los títulos de todos sus espacios de trabajo y la memoria compartida.

LeapMux Desktop y el comando `leapmux` eliminan uno de estos riesgos. Ejecutan el código que usted instaló, por lo que un Hub no puede enviarles código modificado. Los demás riesgos se mantienen.

### Qué demuestra la clave de un Worker {#what-the-key-of-a-worker-proves}

Cada Worker tiene su propia clave. Su aplicación recuerda la clave desde la primera conexión. Si más adelante la clave es distinta, LeapMux no se conecta y le pide que la compruebe. La página [Sus máquinas (Workers)](/docs/machines/workers/) muestra los pasos.

La clave tiene límites:

- **En la primera conexión,** LeapMux no tiene ninguna clave anterior con la que comparar. Acepta la clave que anuncia el Hub, por lo que un Hub comprometido puede darle una clave falsa. Para comprobarla, compare el valor SHA-256 de **Preferences → Advanced → Trusted Worker keys** con la línea `Key SHA-256` de `leapmux daemon worker status` en la máquina. La página [Sus máquinas (Workers)](/docs/machines/workers/#when-the-key-of-a-machine-changed) contiene el comando para cada tipo de máquina.
- **En un navegador web,** el código que compara las claves procede del Hub.
- **Un Hub comprometido** puede, aun así, actuar en nombre de usted en el Worker auténtico, sin otra clave.

## A qué puede acceder un agente {#what-an-agent-can-reach}

Los [permisos del sistema operativo](/docs/getting-started/operating-system-permissions/) se aplican a los programas que ejecutan sus agentes. En macOS, un shell o un agente puede heredar el permiso Acceso total al disco (Full Disk Access) del programa que lo inicia.

Un agente es un programa de la máquina del Worker. Se ejecuta con la cuenta del sistema operativo del Worker:

- Puede leer y modificar todos los archivos de esa cuenta, incluso fuera de las carpetas que usted seleccionó. Los [permisos](/docs/agents/permissions/) determinan cuándo le pregunta antes de actuar.
- Puede leer las credenciales de esa cuenta: las claves SSH, los tokens de Git, el archivo de claves del Worker y el inicio de sesión guardado del comando `leapmux`.
- Puede leer la base de datos del Worker. Esa base de datos contiene también los títulos de todos los espacios de trabajo de usted y la memoria compartida completa, con las entradas que guardaron los agentes de usted en otras máquinas.
- Puede convertirse en `root` cuando esa cuenta puede usar `sudo` sin contraseña o cuando pertenece al grupo `docker`.
- En el [modo Solo](#solo-mode), también puede conectarse al socket local de LeapMux sin iniciar sesión, en cuyo caso es administrador.

Solo el sistema operativo puede impedirlo. Ejecute el Worker con una cuenta propia, o en un contenedor o una máquina virtual.

La primera cuenta de un servidor en la nube a menudo puede usar `sudo` sin contraseña. Para comprobar una cuenta, ejecute estos comandos en el shell de esa cuenta:

```bash
sudo -k
sudo -n true
```

El primer comando hace que `sudo` olvide una contraseña que usted haya escrito antes. Si el segundo muestra un error, esta cuenta no puede usar `sudo` sin contraseña. Si no muestra nada, sí puede. En ese caso, use otra cuenta para el Worker.

En una pestaña de agente o de terminal, el comando `leapmux` no necesita iniciar sesión. El Worker tiene una sola credencial para todas sus pestañas, un token de delegación, y la usa para estos comandos. Este token actúa en nombre del propietario del Worker:

- **Da acceso** a todos los espacios de trabajo del propietario, y a los agentes, las terminales, los archivos y las pestañas de navegador de **todos** los Workers del propietario. Una pestaña también puede [leer artefactos en otro Worker](/docs/workspace/artifacts/#read-from-another-worker), ocultarlos, restaurarlos y cambiar el título o el resumen de un grupo.
- **No puede** administrar el Hub, cambiar la contraseña ni el perfil de la cuenta, registrar un Worker ni anular su registro, configurar las herramientas de desarrollo, ni crear, renombrar, archivar o eliminar sus espacios de trabajo normales. A través del Worker, un agente **sí puede** crear, renombrar y eliminar el espacio de trabajo de una [automatización](/docs/automations/).
- **No deja que un agente decida sobre sus propios permisos.** Un agente no puede responder a sus propias solicitudes, cambiar sus permisos ni enviarse a sí mismo un comando de barra (slash command) que ejecute su proveedor. Tampoco pueden hacerlo por él las terminales, los agentes ni las automatizaciones que ese agente haya abierto o modificado, en ningún Worker. En cambio, un agente sí puede decidir por cualquier otro agente, excepto los que lo abrieron, ya sea directamente o a través de otro agente: puede responder a las solicitudes y cambiar los permisos de un agente que él mismo haya abierto, y también de un agente que haya abierto usted.
- **Deja que un agente modifique roles, instrucciones, ajustes de la memoria y valores predeterminados de inicio de inmediato, con revisión posterior y restauración.** LeapMux no aprueba automáticamente esos comandos, por lo que un agente en modo **Smart** sigue pidiendo primero permiso de shell; un agente con **Bypass permissions** los aplica de inmediato. Cada cambio añade una tarjeta de revisión en [Pestañas que requieren su atención](/docs/workspace/attention/) (incluso mientras la memoria compartida está desactivada) con diffs acumulados, versiones anteriores recuperables durante {{< duration account-store-retention >}} y un botón **Restore** en un solo clic (que incluye la restauración de las entradas eliminadas junto con un rol). Un agente no puede descartar ni posponer una tarjeta de revisión.
- **Deja que un agente cree o modifique automatizaciones de inmediato.** Un agente puede crear, editar, pausar o eliminar cualquier automatización de sus Workers — incluidas las automatizaciones que usted creó — y puede dar a una automatización un comando de comprobación o **Bypass permissions**. Un comando de comprobación se ejecuta con su cuenta del sistema operativo y sin una solicitud de aprobación, también cuando lo creó un agente; una comprobación que llama a `gh` usa su inicio de sesión habitual de `gh` en esa máquina. Ese cambio surte efecto antes de que usted lo revise. La lista [Pestañas que requieren su atención](/docs/workspace/attention/) muestra cada **New Automation**, **Changed Automation** y **Deleted Automation** con sus versiones anteriores para que usted pueda ver qué hizo un agente y restaurar una versión anterior.
- **Una automatización de ordenación de la memoria** tiene permiso para ejecutar `leapmux memory check` y `leapmux memory tidy-next`, y para inspeccionar entradas en todos los repositorios de ese Worker. Un agente también puede crear una automatización de ese tipo. Un mensaje de otro agente puede llegar a una ejecución de ordenación activa, que posee esos permisos.
- **Deja que un agente abra otro agente con permisos más amplios que los propios,** como **Bypass permissions**. La solicitud de aprobación del comando `leapmux` es la única oportunidad que usted tiene de rechazarlo, así que no elija un permiso con el que se ejecuten todos los comandos `leapmux` sin una solicitud. Para la memoria compartida no necesita un permiso así: mientras está activada, el propio LeapMux permite los comandos `leapmux memory` simples, como `leapmux memory list`. Sigue apareciendo una solicitud para un comando que contenga una tubería, una variable, la opción `--file` o un segundo comando. Cuando el agente está en una máquina Windows, aparecen todas las solicitudes.
- **Deja de ser válido** cuando ya no queda ningún agente ni ninguna terminal abiertos en el Worker, o {{< duration access-token >}} después de la última vez que el Worker lo renovó. Después de anular el registro de este Worker, el token no da acceso a ningún otro Worker, y nadie puede renovarlo.

Estos límites evitan accidentes. No detienen un programa hostil, porque un programa así puede usar un inicio de sesión que usted haya guardado en la máquina, o escribir en una terminal que usted haya abierto. Por lo tanto, no ejecute `leapmux auth login` con permisos `admin:` en una cuenta del sistema operativo que también ejecuta agentes.

Para mantener una máquina fuera del alcance de los agentes de sus otros Workers, [desactive ese acceso](/docs/self-hosting/managing-workers/#refuse-your-other-workers) en esa máquina.

Si dos proyectos no deben tener acceso el uno al otro, asigne a cada uno su propia cuenta de LeapMux y su propio Worker con su propia cuenta del sistema operativo. No basta con dos Workers de una misma cuenta, porque cada uno de ellos contiene los títulos y la memoria compartida de ambos proyectos.

## Modo Solo {#solo-mode}

En el modo Solo, el Hub y un Worker se ejecutan en su equipo, y una única cuenta con el nombre `solo` es propietaria de todo.

- **Los programas de su cuenta del sistema operativo no necesitan iniciar sesión.** Se conectan mediante un socket local, y LeapMux comprueba que el otro extremo se ejecuta con la misma cuenta. Cada uno de estos programas es administrador de LeapMux con todos los permisos.
- **Nadie puede acceder a LeapMux Desktop a través de la red** hasta que usted añada una dirección en **Preferences → Administration → Network Access**. `leapmux up` escucha en `127.0.0.1:4327`, una dirección a la que pueden acceder solo los programas del mismo equipo.
- **Un navegador web siempre necesita la contraseña.** Esto también se aplica en el mismo equipo.

{{< callout type="warning" >}}
Mientras la cuenta `solo` no tenga contraseña, cualquier persona que pueda acceder al puerto puede elegir una y apoderarse de su LeapMux. Establezca la contraseña antes de añadir una dirección a la que puedan acceder otros equipos.

Una página web que usted abra no puede aprovechar esta situación: hasta que la cuenta tenga una contraseña, LeapMux responde solo en `localhost`, en una dirección IP y en las direcciones que usted configuró.
{{< /callout >}}

Si otra persona estableció la contraseña antes que usted, reemplácela en el equipo que ejecuta LeapMux. Esto cierra la sesión en todos los navegadores. En LeapMux Desktop, abra **Preferences → Account** y haga clic en **Change Password**. Con `leapmux up`, use [`leapmux recover reset-password solo`](/docs/self-hosting/recover/#reset-a-password).

En los modos `hub` y `dev`, el socket local no da ese acceso. En ellos, todos los usuarios deben iniciar sesión.

## Máquinas por SSH {#machines-over-ssh}

Cuando [añade una máquina por SSH](/docs/machines/ssh-hosts/), un Worker de su propiedad ejecuta el programa `ssh` e inicia LeapMux en la otra máquina. Ese Worker es el gateway. El Hub nunca ejecuta `ssh`, y nunca recibe su lista de máquinas SSH, sus claves ni su configuración de SSH.

LeapMux comprueba dos identidades, y una no sustituye a la otra:

- **La clave de host SSH** demuestra que el gateway se comunica con la máquina correcta. OpenSSH la compara con `known_hosts`. Antes de aceptar una clave nueva, LeapMux se la muestra. Rechaza una clave que ha cambiado. La configuración de SSH de la cuenta del gateway puede desactivar esta comprobación. Consulte [Claves de host](/docs/machines/ssh-options/#host-keys).
- **La clave del Worker** demuestra que su aplicación se comunica con el Worker correcto a través del Hub.

Un gateway añade un riesgo. Un Hub comprometido puede actuar en nombre de usted, por lo que también puede pedir a su gateway que se conecte a otras máquinas con las claves SSH de la cuenta del gateway. LeapMux, por su parte, no acepta ninguna opción de SSH que ejecute un comando, y no reenvía su agente SSH a menos que usted lo active. Sin embargo, OpenSSH sí lee el archivo `~/.ssh/config` de la cuenta, y ese archivo puede ejecutar comandos, por ejemplo, con `ProxyCommand`.

En un Worker que no se conecta a ninguna otra máquina, desactive el gateway con `--ssh-enabled=false`. Consulte [Controlar las conexiones SSH](/docs/self-hosting/managing-workers/#control-ssh-connections).

## Contenido que usted no escribió {#content-that-you-did-not-write}

- **Repositorios de Git.** Git puede ejecutar programas indicados en el archivo `.git/config` de un repositorio. Cuando LeapMux lee un repositorio, desactiva el monitor del sistema de archivos y los programas de diff externos. No desactiva los filtros, y los agentes y las terminales ejecutan Git sin esta protección. Por eso, no abra una carpeta de repositorio que haya recibido como archivo comprimido de alguien en quien no confía. Un `git clone` normal no copia ese archivo de configuración.
- **Artefactos HTML.** LeapMux muestra un artefacto HTML sin sus scripts. Cuando usted hace clic en **Run Preview**, el script se ejecuta de forma aislada, sin acceso a la red, a sus archivos ni a LeapMux. La página [Artefactos](/docs/workspace/artifacts/) describe la vista previa.
- **La memoria compartida.** Un agente que sigue el texto de un desconocido, como una incidencia o una página web, puede guardar ese texto como una entrada, y después otros agentes la leen. Los cambios de alto impacto (como las entradas de **You**, de **Role** y **Confirmed**) añaden una tarjeta de revisión en [Pestañas que requieren su atención](/docs/workspace/attention/). Los ámbitos de la memoria no aíslan a unos agentes de otros: un agente que puede ejecutar comandos también puede leer y modificar las entradas de otro repositorio. Cada entrada muestra qué agente la escribió, y usted puede deshacer o restaurar cada cambio durante {{< duration account-store-retention >}}. Consulte [Revisar qué cambian los agentes](/docs/workspace/shared-memory/#review-what-agents-change).
- **Roles de repositorio (`.leapmux/conf/roles.yaml`).**
  - Un rol de `.leapmux/conf/roles.yaml` puede iniciar un agente con **Bypass permissions**, incluso cuando otra persona escribió el archivo. LeapMux no pide ninguna confirmación adicional.
  - El lanzador muestra los permisos antes de iniciar el agente, y `leapmux role get` los imprime. `leapmux agent open --role <role>` muestra su nota solo después de que se inicia el agente; los inicios desde `leapmux workspace apply`, una bifurcación o una automatización no muestran ninguna nota.
  - Un agente puede escribir `.leapmux/conf/roles.yaml` y luego iniciar otro agente con un rol de ese archivo. La solicitud de aprobación de ese comando muestra el nombre del rol, no sus permisos.
- **Automatizaciones.** La salida de un comando de comprobación y el texto de **Run Now with Text…** llegan al agente marcados como datos. Esa marca no protege al agente frente a una instrucción oculta en texto no confiable, así que una comprobación no debe imprimir texto de desconocidos. Consulte [Comprobaciones y condiciones](/docs/automations/checks/).
- **Páginas web y perfiles persistentes.** Una pestaña de navegador se ejecuta en la máquina del Worker y accede a la red de esa máquina. Cuando usted inicia sesión allí, un agente puede leer lo que envía, incluida [la contraseña](/docs/workspace/browser/#sign-in-for-an-agent). Un agente no puede observar ni controlar una pestaña de navegador que usa un perfil persistente hasta que usted le ceda el control; después de que usted devuelve la pestaña, el agente puede acceder a las páginas y las cookies de ese perfil hasta que usted recupere el control o cierre la pestaña.
- **Integraciones externas de notificaciones.** Cuando usted suscribe un dispositivo a **Web Push**, cada Worker suscrito envía las cargas útiles push cifradas según RFC 8291 directamente al endpoint push del proveedor de su navegador; el Hub no ve el texto de la notificación. Cuando usted activa un **Messaging channel** para Slack, Discord o Telegram, cada Worker en línea envía sus propios títulos de alertas configurados, resúmenes y solicitudes de aprobación y preguntas que no piden un secreto directamente a esa plataforma externa por HTTPS REST, mientras que el único Worker con la concesión de escucha activa recibe las respuestas entrantes de los ID de usuario incluidos en la lista de permitidos de esa plataforma y las dirige al Worker propietario de la solicitud. Las solicitudes que piden un secreto nunca incluyen botones de aprobación y envían solo un enlace.

## Páginas relacionadas {#related}

- La página [Inicio de sesión y elevación de privilegios](/docs/security/authentication/) contiene la duración de cada credencial y la lista de comprobación para administradores.
- La página [Cifrado y datos](/docs/security/encryption-and-data/) indica dónde se almacena cada secreto.
- La página [Criptografía](/docs/security/cryptography/) especifica el handshake y sus límites.
