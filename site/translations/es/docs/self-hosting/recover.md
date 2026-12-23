---
title: "Recuperar el acceso"
description: "Cree el primer administrador de un Hub, restablezca una contraseña cuando nadie pueda iniciar sesión y repare las claves o la base de datos."
type: docs
weight: 13
source_blob: b38231b9c49830d7675716970d54c93ff7bad08c
---

`leapmux recover` repara un Hub sin necesidad de iniciar sesión. Úselo para crear el primer administrador, o cuando ningún administrador pueda iniciar sesión. Mientras el Hub esté en ejecución y un administrador pueda iniciar sesión, use [`leapmux admin`](/docs/self-hosting/admin-cli/) en su lugar.

Los comandos abren directamente la base de datos y el archivo de claves. Ejecútelos en el host del Hub, con la cuenta del sistema operativo que ejecuta el Hub. Cualquiera que pueda usar esta cuenta controla el Hub, así que restrinja el acceso a ella.

## Seleccionar el Hub {#select-the-hub}

Cada comando debe encontrar la base de datos correcta. Esto depende de cómo se ejecuta el Hub:

| El Hub | Añada a cada comando |
| --- | --- |
| `leapmux daemon hub` con el directorio de datos predeterminado y la base de datos predeterminada, SQLite | Nada |
| `leapmux daemon hub` con un archivo de configuración que define `data_dir`, `storage` o `encryption_key_path` | `--config <file>` |
| `leapmux daemon hub` con su propio `--data-dir` | El mismo `--data-dir` |
| `leapmux up`, o LeapMux Desktop en modo Solo | `--data-dir ~/.local/share/leapmux/solo/hub` |
| `leapmux daemon dev` | `--data-dir ~/.local/share/leapmux/dev/hub` |

- **Sin `--config`,** un comando abre `hub.db` y `encryption.key` en el directorio de datos. Se detiene cuando el archivo de configuración predeterminado, como `~/.config/leapmux/hub/hub.yaml`, o una variable `LEAPMUX_HUB_` selecciona otra base de datos, otro archivo de claves u otro directorio de datos. El mensaje contiene el comando exacto que se debe ejecutar en su lugar. Un archivo de configuración que define solo otras opciones, como `listen`, no detiene ningún comando.
- **Con `--config`,** un comando lee el archivo y las variables `LEAPMUX_HUB_`, igual que el Hub. Es la única forma de acceder a un Hub que usa PostgreSQL, MySQL u otro servidor de bases de datos. En los modos Solo y dev, añada también `--data-dir`, porque el Hub tiene sus archivos en `hub/`.

Un comando no detecta un archivo de configuración que esté en otra ubicación, ni las opciones de almacenamiento que usted indicó en `leapmux daemon hub start`. Indíquele ese archivo con `--config`, o escriba antes esas opciones en un archivo de configuración.

{{< callout type="warning" >}}
En los modos Solo y dev, el Hub guarda sus archivos en el directorio `hub/`, dentro del directorio de datos.

El directorio superior, sin `/hub`, no es el lugar correcto. Allí el comando se detiene, y su mensaje contiene el comando exacto que se debe ejecutar en su lugar.
{{< /callout >}}

## Crear el primer administrador {#create-the-first-administrator}

En un Hub nuevo, haga esto antes de que otras personas puedan acceder a él. De lo contrario, la primera persona que abra el Hub se convierte en el administrador.

```bash
leapmux recover create-admin alice
```

El comando solicita una contraseña y muestra `Created administrator "alice"` junto con la base de datos que contiene la cuenta. Funciona antes del primer inicio del Hub, y también mientras el Hub está en ejecución. Después, inicie sesión con esta cuenta en el navegador.

- En un script, proporcione la contraseña por la entrada estándar con `--password-stdin`. Una contraseña en `--password` es visible para otros usuarios de la máquina.
- El comando no se ejecuta cuando ya existe un administrador. Cree las demás cuentas con [`leapmux admin user create`](/docs/self-hosting/admin-cli/#create-an-account).

## Restablecer una contraseña {#reset-a-password}

{{< callout type="warning" >}}
Esta acción elimina todas las llaves de acceso de la cuenta, cierra todas sus sesiones y revoca todas sus credenciales de aplicación.
{{< /callout >}}

```bash
leapmux recover reset-password alice
```

El comando solicita la contraseña nueva. No es necesario detener el Hub. Un Hub en ejecución cierra las sesiones antiguas en pocos segundos.

La cuenta del modo Solo tiene el nombre `solo`:

```bash
leapmux recover reset-password solo --data-dir ~/.local/share/leapmux/solo/hub
```

## Todos los comandos {#all-commands}

| Comando | ¿Puede estar el Hub en ejecución? | Qué hace |
| --- | --- | --- |
| `create-admin <username>` | Sí | Crea el primer administrador. |
| `reset-password <user>` | Sí | Establece una contraseña nueva y revoca todos los accesos de la cuenta. |
| `encryption-key rotate` | Sí. Reinícielo después del comando. | Añade una nueva versión de la clave a `encryption.key`. |
| `encryption-key reencrypt` | Sí, pero solo después del reinicio que sigue a `rotate` | Pasa todos los datos a la versión más reciente de la clave. |
| `encryption-key remove <version>` | Sí. Reinícielo después del comando. | Elimina una versión antigua de la clave que no protege ningún dato. |
| `encryption-key rotate-pepper --yes` | Sí. Surte efecto a partir del siguiente reinicio. | Invalida todas las credenciales del Hub. |
| `db path` | Sí | Muestra la ruta del archivo SQLite. Muestra esta ruta incluso cuando el Hub usa otra base de datos. |
| `db version` | Sí | Muestra la versión actual y la más reciente del esquema de la base de datos. |
| `db migrate` | Deténgalo antes | Actualiza el esquema a la versión más reciente. El Hub lo hace por sí mismo en cada inicio, por lo que rara vez necesitará este comando. |

Las secciones [Rotar la clave de cifrado](/docs/security/encryption-and-data/#rotate-the-encryption-key) y [Revocar todas las credenciales a la vez](/docs/security/encryption-and-data/#end-every-credential-at-once) contienen los procedimientos completos de los comandos de claves. [`leapmux recover`](/docs/reference/commands/recover/) enumera todas las opciones.

{{< callout type="warning" >}}
`leapmux recover db migrate --to <version>` con una versión anterior vuelve a ese esquema y puede eliminar datos. `--to 0` elimina todas las tablas. El comando rechaza ambas operaciones hasta que usted añada `--yes`. Haga antes una [copia de seguridad](/docs/self-hosting/upgrade-backup-remove/).
{{< /callout >}}

## Si algo sale mal {#if-something-goes-wrong}

- **`... selects the ..., but this command would use the ...`:** El Hub usa una base de datos distinta de la de este comando. Ejecute el comando que muestra la indicación.
- **`encryption key file ... is missing, but the database already contains encrypted data`:** `create-admin` nunca crea una clave nueva para una base de datos existente. [Restaure el archivo de claves](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore).
- **`no encryption key file at ...`:** El comando busca en el directorio equivocado, o el Hub nunca se inició. Compruebe el directorio en [Seleccionar el Hub](#select-the-hub).
- **`verify keyring`:** El archivo de claves no pertenece a esta base de datos. Consulte [El Hub no se inicia después de una restauración](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore).
- **`an administrator already exists`:** Use `reset-password` para ese administrador.

## Páginas relacionadas {#related}

- La página [Administrar un Hub en ejecución](/docs/self-hosting/admin-cli/) contiene las tareas cotidianas.
- La página [Cifrado y datos](/docs/security/encryption-and-data/) explica el archivo de claves.
- La página [Resolver problemas de inicio de sesión y datos](/docs/troubleshooting/auth-and-data/) ayuda cuando falla un inicio de sesión.
