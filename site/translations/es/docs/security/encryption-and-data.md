---
title: "Cifrado y datos"
description: "Qué datos almacena LeapMux en el Hub, en un Worker y en el navegador, cuáles cifra, cómo proteger el archivo de claves y cómo rotar las claves."
type: docs
weight: 4
source_blob: 7fc4881b03a9e63333c25204230eb345c296287b
---

Esta página enumera los datos que LeapMux almacena en disco, indica cómo se protege cada parte y muestra cómo cambiar las claves de un Hub. Para los datos en tránsito por el Hub, consulte [Modelo de confianza](/docs/security/trust-model/).

## Dónde se almacenan los datos {#where-data-is-stored}

### En el Hub {#on-the-hub}

El Hub almacena sus datos en una sola base de datos. De forma predeterminada, es el archivo `hub.db` de su directorio de datos. El Hub cifra una parte de los datos. La clave está en un archivo separado, `encryption.key`. Por eso, el cifrado es útil cuando alguien copia únicamente la base de datos. No es útil cuando alguien copia el directorio de datos completo.

**Cifrados con `encryption.key`:**

- Hashes de contraseñas, claves públicas de las llaves de acceso y preferencias de las cuentas
- La dirección IP y el navegador de cada sesión
- El historial de cambios de la disposición
- Los proveedores de inicio de sesión con sus secretos de cliente, y las aplicaciones registradas
- Los nombres y los permisos de las credenciales de aplicación
- Todos los ajustes del Hub

El Hub calcula el hash de una contraseña con Argon2id antes de cifrar ese hash.

**Cifrados por sus máquinas,** de modo que el Hub no puede descifrarlos, ni siquiera con `encryption.key`. El Hub los elimina después de {{< duration account-store-retention >}}, [con una excepción](/docs/security/trust-model/#how-leapmux-protects-workspace-titles):

- Cada cambio en el título de un espacio de trabajo o en la [memoria compartida](/docs/workspace/shared-memory/), hasta que todas sus máquinas lo tengan
- Una copia completa para una máquina que espera una, con todos los títulos, todas las entradas y sus versiones anteriores

La sección [Cómo protege LeapMux los títulos de los espacios de trabajo](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) indica los límites de este cifrado.

**Almacenados solo como resumen criptográfico,** de modo que nadie puede recuperar el secreto. El resumen es HMAC-SHA256 con el pepper de `encryption.key`:

- Secretos de sesión, credenciales de aplicación, tokens de delegación y códigos de autorización
- Credenciales de Worker y claves de registro
- Secretos de aplicaciones Confidential

**Sin cifrar,** porque el Hub busca, ordena o comprueba estos valores:

- Nombres de usuario, nombres para mostrar, direcciones de correo electrónico e identidades en los proveedores vinculados
- ID, fechas y horas, contadores y claves públicas de los Workers
- La disposición actual: el tipo, el Worker y el lugar de cada pestaña, la vista de las pestañas de archivo y de artefacto, y el tamaño de los tiles y las ventanas
- El ID y el número de versión de cada título y de cada objeto de la memoria compartida. Se conservan sin límite de tiempo, incluso después de una eliminación.

Los códigos de dispositivo, los códigos de Workers nuevos y los inicios de sesión sin terminar existen solo en la memoria, y un reinicio del Hub los invalida.

Dos secretos de un solo uso tienen un resumen criptográfico sin el pepper (SHA-256): el enlace para recuperar una cuenta y una clave de registro que un Worker ya usó. Ambos son valores aleatorios largos.

### En un Worker {#on-a-worker}

| Datos | Archivo | Protección |
| --- | --- | --- |
| Conversaciones, chats paralelos con el texto que usted seleccionó y los pasos que llevaron a cada respuesta, salida de las terminales, artefactos, datos de los worktrees, uso, la lista de máquinas SSH, los títulos de **todos** sus espacios de trabajo y la memoria compartida completa | `worker.db` en el directorio de datos | Sin cifrar. Solo la cuenta del Worker puede leer el archivo (modo `0600`). |
| La clave del Worker y su credencial del Hub | `credentials.json` en el directorio de datos | Sin cifrar, modo `0600`. Trátelo como una contraseña. |
| Los mismos secretos, mientras un registro no se ha completado | `pending-registration.json` en el directorio de estado | Sin cifrar, modo `0600`. LeapMux elimina el archivo cuando se completa el registro o cuando el Hub rechaza el registro. |

El Worker elimina un [chat paralelo](/docs/agents/side-chats/#find-a-side-chat-again) 30 días después de la última pregunta.

Las conversaciones, los chats paralelos y la salida de las terminales pueden contener código fuente y contraseñas. Active el cifrado de disco del sistema operativo en cada Worker. Cada Worker contiene también los títulos y la memoria compartida de toda su cuenta de LeapMux, como describe la sección [Dónde guarda LeapMux la memoria y los títulos](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles).

Una máquina en la que LeapMux inició un Worker por SSH almacena los mismos archivos dentro de `~/.local/share/leapmux/ssh-worker/`. La lista de máquinas SSH contiene direcciones, opciones y las rutas de los archivos de clave. Nunca contiene una clave privada, una frase de contraseña ni una contraseña.

### En su equipo {#on-your-computer}

| Datos | Lugar | Protección |
| --- | --- | --- |
| El inicio de sesión del comando `leapmux` | Un archivo por cada Hub en el [directorio de estado del comando](/docs/reference/cli-reference/) | Sin cifrar, modo `0600`. Trátelo como una contraseña. |
| Las contraseñas y las frases de contraseña de SSH que usted decidió guardar en LeapMux Desktop | El almacén de contraseñas del sistema operativo: el Llavero de macOS (Keychain), el Administrador de credenciales de Windows (Credential Manager) o Secret Service en Linux | Protegidas por el sistema operativo. Sin un almacén de este tipo, LeapMux no guarda nada. |
| Las máquinas SSH que el comando `leapmux` usa sin un Hub | `ssh-hosts.json` en el [directorio de configuración del comando](/docs/reference/cli-reference/) | Sin cifrar, modo `0600`. No contiene ninguna clave ni contraseña. |
| Los ajustes de LeapMux Desktop y un índice de las contraseñas de SSH guardadas | Dos archivos JSON con el modo `0600` | Sin cifrar. No contienen ninguna contraseña ni el texto de ninguna pregunta de SSH. |
| Los [archivos de log de LeapMux Desktop](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) | La carpeta `desktop/logs` de la [carpeta de estado](/docs/reference/cli-reference/#files-and-directories) | Sin cifrar, modo `0600`. LeapMux no escribe en ellos ninguna contraseña, ningún token ni ningún texto de un chat. |

### En el navegador {#in-the-browser}

Su navegador web y LeapMux Desktop conservan datos para que la aplicación se abra con rapidez. Estos datos no están cifrados. Cada cuenta tiene sus propios datos.

| Datos | Cuánto tiempo se conservan sin uso |
| --- | --- |
| Los mensajes y el código que ha visto | 7 días, o hasta que termine su sesión u otra cuenta inicie sesión |
| Los mensajes que escribió pero no envió | 7 días |
| Títulos de pestañas y de espacios de trabajo, repositorios de sus espacios de trabajo, pestañas cerradas, borradores de pestañas nuevas, nombres de Workers, carpetas que abrió y cifras de uso | 30 días |
| Las claves de sus Workers y los ajustes de este navegador | 1 año |

Cuando termina su sesión u otra cuenta inicia sesión, LeapMux elimina los mensajes y el código que ha visto. Las demás entradas se conservan hasta que transcurra su plazo. LeapMux puede eliminar datos solo mientras está abierto. Por lo tanto, en un navegador en el que nunca vuelva a abrir LeapMux, todo permanece más tiempo.

### Eliminar los datos al cerrar sesión {#delete-the-data-when-you-log-out}

Cuando usted selecciona **Log Out…**, LeapMux le pregunta qué hacer con los datos que se conservan. Marque **Also delete this data from this browser** antes de dejar un equipo compartido. En LeapMux Desktop, la casilla es **Also delete this data from this app**.

- **Qué elimina LeapMux:** todas las entradas de su cuenta que figuran en la tabla, excepto la última fila. No puede recuperar un mensaje no enviado.
- **Qué se conserva:** las claves de sus Workers, porque protegen su próxima conexión, y los ajustes de este navegador. Si ancló o desancló un checkout y el Hub todavía no ha confirmado esa acción, el cambio también se conserva. Los datos de otras cuentas y de otros Hubs no cambian.
- **Sus otras pestañas del navegador:** en todas las demás pestañas de este navegador con la misma cuenta, también se cierra la sesión y se eliminan los datos.
- **Si falla la eliminación:** LeapMux cierra la sesión de todos modos, y un mensaje indica que los datos siguen ahí.

Con **Don't ask again**, LeapMux aplica su elección a todos los cierres de sesión posteriores en este dispositivo. Para cambiarla, abra **Preferences → Advanced → When you log out**.

LeapMux pregunta solo cuando usted decide cerrar la sesión. Cuando una sesión caduca, o cuando usted la termina desde otro dispositivo, se eliminan solo los mensajes y el código que ha visto.

Para eliminar también las claves de sus Workers y los ajustes, borre en el navegador los datos del sitio del Hub. En el caso de LeapMux Desktop, elimine las carpetas de su ventana, que se enumeran en [Desinstalar](/docs/getting-started/installation/#remove).

## El archivo de claves del Hub {#the-key-file-of-the-hub}

`encryption.key` es un archivo de texto con dos tipos de secretos:

- **Claves de cifrado,** cada una con un número de versión. El Hub cifra los datos nuevos con la versión más alta. Conserva las versiones anteriores para leer los datos más antiguos.
- **El pepper,** un único secreto para todos los resúmenes criptográficos de las credenciales.

```text
1:<key 1, in Base64>
2:<key 2, in Base64>
# HMAC pepper for Hub credential digests (regenerate via: leapmux recover encryption-key rotate-pepper)
pepper:<pepper, in Base64>
```

El Hub crea el archivo la primera vez que se inicia, en su directorio de datos, con el modo `0600`. En los modos Solo y dev, ese directorio es `hub/`, dentro del directorio de datos. Para almacenar el archivo en otro lugar, establezca `encryption_key_path` en el archivo de configuración. La variable de entorno `LEAPMUX_HUB_ENCRYPTION_KEY_PATH` y, para `leapmux daemon hub`, la opción `--encryption-key-path` hacen lo mismo. Se recomienda el archivo de configuración: los [comandos de recuperación](/docs/self-hosting/recover/) lo leen y no tienen esa opción.

{{< callout type="warning" >}}
Quien tenga `encryption.key` y la base de datos puede leer todo lo que cifra el Hub. Quien pierda `encryption.key` pierde estos datos de forma permanente. Guarde una copia de ambos, juntos, en un lugar seguro. La página [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/) contiene los comandos.
{{< /callout >}}

LeapMux cifra con XChaCha20-Poly1305. Cada valor cifrado está vinculado a su tabla, su columna y su fila, por lo que nadie puede trasladarlo a otro lugar de la base de datos sin que se detecte.

## Rotar la clave de cifrado {#rotate-the-encryption-key}

Rote la clave cuando sus normas de seguridad lo exijan o cuando se marche una persona que podía leer el archivo. Los usuarios notan solo los dos breves reinicios: las sesiones, los Workers y las credenciales siguen funcionando. La clave antigua todavía permite leer cualquier copia de la base de datos anterior a la rotación.

Ejecute los comandos en el host del Hub con la cuenta que ejecuta el Hub. La sección [Seleccionar el Hub](/docs/self-hosting/recover/#select-the-hub) indica si debe añadir `--config` o `--data-dir` a cada comando `leapmux recover`. En el modo Solo, añada siempre `--data-dir` y reinicie con `leapmux daemon solo restart`, o salga de LeapMux Desktop y vuelva a abrirlo.

{{% steps %}}

### Generar una nueva versión activa de la clave {#generate-a-new-active-key-version}

```bash
leapmux recover encryption-key rotate
```

El comando muestra el nuevo número de versión, por ejemplo, `Added encryption key version 2.`

### Reiniciar el Hub {#restart-the-hub}

```bash
leapmux daemon hub restart
```

El Hub lee el archivo de claves solo al iniciarse. No omita este paso. Si realiza antes el paso siguiente, el Hub en ejecución no puede leer los datos que ese paso escribe, y las solicitudes fallan hasta que lo reinicie.

### Volver a cifrar las filas persistentes existentes {#re-encrypt-existing-persistent-rows}

```bash
leapmux recover encryption-key reencrypt
```

El comando pasa todos los datos de las versiones anteriores a la nueva. Si se detiene a mitad del proceso, ejecútelo de nuevo. El comando continúa con el resto.

### Eliminar la versión retirada de la clave (opcional) {#remove-the-retired-key-version-optional}

```bash
leapmux recover encryption-key remove 1
leapmux daemon hub restart
```

El comando se niega a eliminar una versión que todavía protege datos. Una copia de seguridad más antigua sigue necesitando la clave antigua, así que conserve el archivo `encryption.key` de esa copia de seguridad junto a su base de datos.

{{% /steps %}}

## Revocar todas las credenciales a la vez {#end-every-credential-at-once}

Rote el pepper cuando alguien haya podido copiar `encryption.key` o la base de datos. Todos los resúmenes criptográficos dejan de ser válidos, por lo que todas las credenciales quedan revocadas.

{{< callout type="warning" >}}
Esta acción no se puede deshacer. Después del reinicio, la sesión queda cerrada en todos los navegadores, el Hub rechaza todos los Workers, y ya no es válida ninguna credencial de aplicación, ningún token de delegación, ningún secreto de aplicación ni ninguna clave de registro.
{{< /callout >}}

```bash
leapmux recover encryption-key rotate-pepper --yes
leapmux daemon hub restart
```

A continuación, vuelva a ponerlo todo en funcionamiento:

1. Inicie sesión de nuevo, en el navegador y con `leapmux auth login`, e indique a sus usuarios que hagan lo mismo. Las contraseñas y las llaves de acceso siguen funcionando.
2. Registre de nuevo cada Worker. Elimine su entrada antigua con `leapmux admin worker deregister <worker>` y detenga el Worker. Si una cuenta tiene solo esta máquina, añada `--remove-only-copy`. Los títulos de los espacios de trabajo y la memoria compartida de esa cuenta vuelven con la máquina, así que conserve el archivo `worker.db`. Elimine `credentials.json` en la máquina del Worker y [regístrelo de nuevo](/docs/machines/outbound-worker/). El Worker recibe un nuevo ID. El Worker del modo Solo y el de LeapMux Desktop hacen todo esto automáticamente.
3. Emita tokens nuevos para sus scripts con [`leapmux admin api-token issue`](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script).
4. Registre de nuevo cada aplicación Confidential, porque su secreto ya no es válido.

Si alguien ha podido copiar el archivo de claves, [rote también la clave de cifrado](#rotate-the-encryption-key). Un pepper nuevo no cambia lo que se puede leer con la clave de cifrado antigua.

## Si ha perdido el archivo de claves {#if-you-lost-the-key-file}

El Hub nunca se inicia si falta la clave o si esta es incorrecta cuando su base de datos ya contiene datos cifrados. Tampoco crea nunca un archivo de claves nuevo para una base de datos así. La página [Resolver problemas de inicio de sesión y datos](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) muestra los mensajes e indica qué hacer.

- **Tiene una copia de seguridad:** Restaure `encryption.key` y la base de datos de la misma copia de seguridad.
- **No tiene ninguna copia de la clave:** Los datos cifrados se han perdido. Traslade la base de datos antigua a otro lugar, inicie el Hub con una vacía, cree de nuevo las cuentas y registre de nuevo cada Worker.

## Páginas relacionadas {#related}

- La página [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/) contiene los comandos para hacer una copia de seguridad y para restaurarla.
- La página [Recuperar el acceso](/docs/self-hosting/recover/) enumera todos los comandos que funcionan sin un Hub en ejecución y explica cómo encuentran el Hub.
- La página [Revocar el acceso](/docs/security/end-access/) muestra cómo revocar una sola credencial en lugar de todas.
