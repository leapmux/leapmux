---
title: "Administrar un Hub en ejecución"
description: "Tareas del administrador de un Hub con leapmux admin: cambiar ajustes, crear cuentas, restablecer contraseñas, revocar accesos y emitir tokens para scripts."
type: docs
weight: 11
source_blob: 3ed0e788b9a1e3a7cdcc1988ed019591c998b275
---

Esta página muestra las tareas habituales de un administrador. Todas usan `leapmux admin`, que actúa sobre un Hub en ejecución desde cualquier equipo.

La aplicación cubre parte de estas tareas: **Preferences → Administration** permite cambiar los ajustes del Hub y sus [aplicaciones para todo el Hub](/docs/self-hosting/app-authorization/). Para las cuentas, las sesiones, los Workers de otros usuarios, los tokens y los proveedores de inicio de sesión se necesitan los comandos de esta página.

Si el Hub no se inicia o si ningún administrador puede iniciar sesión, consulte [Recuperar el acceso](/docs/self-hosting/recover/). Para crear el primer administrador de un Hub nuevo, consulte [Crear el primer administrador](/docs/self-hosting/recover/#create-the-first-administrator).

## Iniciar sesión {#sign-in}

En el equipo que ejecuta LeapMux en modo Solo, omita esta sección. Allí los comandos no requieren iniciar sesión.

{{< callout type="warning" >}}
Un inicio de sesión nuevo reemplaza al que está guardado para el mismo Hub, junto con sus permisos. Si inicia sesión solo con permisos `admin:`, sus demás comandos `leapmux` dejan de funcionar. Por eso, guarde el inicio de sesión de administrador en una carpeta aparte, como se muestra aquí.
{{< /callout >}}

1. En un shell fuera de LeapMux, cree un segundo comando con sus propios ajustes y su propio inicio de sesión. Para conservarlo, añada la línea al archivo de inicio de su shell:

   ```bash
   alias leapmux-admin='LEAPMUX_CONTROL_CONFIG_DIR=~/.leapmux-admin leapmux'
   ```

2. Inicie sesión con los permisos que necesite. Se abre su navegador web, y allí usted confirma el inicio de sesión:

   ```bash
   leapmux-admin auth login --hub https://hub.example.com \
     --scope "admin:read admin:settings admin:users admin:workers admin:apps"
   ```

3. Compruebe el resultado:

   ```bash
   leapmux-admin admin user list
   ```

   El primer comando de administración vuelve a abrir su navegador, porque la administración requiere [elevación de privilegios](/docs/security/authentication/#why-leapmux-asks-for-your-password-again). Haga clic allí en **Verify**. A continuación, el comando muestra la lista de cuentas.

En un equipo sin navegador web, añada `--device-code` al paso 2. El comando muestra una dirección y un código para el navegador de otro dispositivo.

En el resto de esta página se escribe `leapmux admin`. Use `leapmux-admin admin` si creó el segundo comando.

`leapmux admin` no se ejecuta dentro de una pestaña de LeapMux, para que un agente no administre el Hub por accidente. No guarde un inicio de sesión de administrador en una cuenta que ejecute agentes, porque un agente puede leer los archivos de esa cuenta.

## Cambiar un ajuste {#change-a-setting}

```bash
leapmux admin settings list
leapmux admin settings get smtp
leapmux admin settings set signup_enabled true
```

Un ajuste con varios campos se escribe en JSON. `set` cambia solo los campos que usted indique:

```bash
leapmux admin settings set smtp '{"host": "smtp.example.com", "from_address": "leapmux@example.com"}'
```

Indique un secreto con `set-secret`. El Hub lo cifra, y ningún comando vuelve a mostrarlo:

```bash
leapmux admin settings set-secret smtp '{"password": "<password>"}'
```

`leapmux admin settings reset <key>` restaura el valor predeterminado. La respuesta de cada comando indica si el cambio se aplica de inmediato (`hot`) o después de un reinicio (`restart`). La página [Referencia de configuración](/docs/self-hosting/configuration-reference/) enumera todas las claves.

## Crear una cuenta {#create-an-account}

```bash
leapmux admin user create alice --email alice@example.com
```

El comando solicita una contraseña. Comunique esta contraseña al usuario y pídale que la cambie en **Preferences → Account**.

- Si el Hub envía correo electrónico, añada `--email-verified` cuando sepa que la dirección es correcta. De lo contrario, el usuario debe confirmarla en el primer inicio de sesión.
- Para crear otro administrador, añada `--admin`.

En lugar de usar esta contraseña, los usuarios también pueden iniciar sesión con un [proveedor](/docs/self-hosting/sign-in-providers/), como GitHub.

## Modificar una cuenta {#change-an-account}

```bash
leapmux admin user get alice
leapmux admin user update alice --display-name "Alice Kim"
leapmux admin user grant-admin alice
leapmux admin user revoke-admin alice
```

Un Hub conserva siempre al menos un administrador. No permite quitar el último. Para quitarse a sí mismo los permisos de administrador, añada `--force`.

## Restablecer una contraseña {#reset-a-password}

{{< callout type="warning" >}}
Esta acción cierra todas las sesiones del usuario, revoca todas sus credenciales de aplicación y elimina todas sus llaves de acceso. Si restablece su propia contraseña, su propio inicio de sesión también deja de ser válido.
{{< /callout >}}

```bash
leapmux admin user reset-password alice
```

El comando solicita la contraseña nueva. Los Workers del usuario siguen conectados, porque tienen credenciales propias.

## Revocar el acceso {#end-access}

| Tarea | Comando |
| --- | --- |
| Cerrar una sesión | `leapmux admin session revoke <session>` |
| Cerrar todas las sesiones y revocar todas las credenciales de aplicación de un usuario | `leapmux admin session revoke-user alice` |
| Revocar una credencial de aplicación o un token de servicio | `leapmux admin api-token revoke <token>` |
| Revocar un token de delegación, la credencial de las pestañas de un Worker | `leapmux admin delegation-token revoke <token>` |
| Eliminar un Worker | `leapmux admin worker deregister <worker>` |
| Cancelar una clave de registro sin usar | `leapmux admin worker reg-key revoke <key>` |
| Eliminar una cuenta | `leapmux admin user delete alice` |

Busque el ID con el comando `list` del mismo grupo, por ejemplo `leapmux admin session list --user alice`.

`user delete` también elimina los espacios de trabajo del usuario y quita del Hub todos los Workers de ese usuario. Los archivos de esas máquinas se conservan. Para eliminar a un administrador, añada `--force`.

En caso de robo, siga las instrucciones de [Robo de un dispositivo](/docs/security/end-access/#a-device-was-stolen).

## Emitir un token para un script {#issue-a-token-for-a-script}

Un script, como un trabajo de CI, no puede iniciar sesión con un navegador. Un administrador emite un token para el script con `leapmux admin api-token issue`.

La sección [Crear un token](/docs/guides/run-in-ci/#1-create-a-token) de la página “Ejecutar agentes desde CI” contiene los comandos. Sirven para cualquier script si cambia la cuenta, el nombre y los permisos. Usan un inicio de sesión propio, porque `leapmux-admin` tiene solo permisos `admin:`, y un inicio de sesión no puede emitir un token que permita más que él mismo.

Se aplican estas reglas:

- **Cuenta:** Un token da acceso solo a los Workers y espacios de trabajo de su propia cuenta. Una cuenta nueva como `ci-bot` no tiene ningún Worker, por lo que su token no da acceso a nada. Primero, registre un Worker con esa cuenta.
- **Duración:** Indique siempre `--ttl`, la duración en segundos. El token no se renueva automáticamente. Una contraseña nueva para la cuenta lo invalida. Sin `--ttl`, dura lo que todavía pueda durar el inicio de sesión de usted, con un máximo de {{< duration absolute-cap >}}. Únicamente en modo Solo, un token sin `--ttl` funciona durante {{< duration access-token >}} y tiene un token de actualización para la [API de OAuth](/docs/reference/oauth-api/#refresh-a-token).
- **Permisos:** Permita solo lo que el script necesita. [Autorización de aplicaciones](/docs/self-hosting/app-authorization/) explica cada permiso. Sin `--scope`, el token recibe todos los permisos excepto los permisos `admin:` y `worker:setup`.
- **Uso:** El script inicia sesión con `leapmux auth login --hub <url> --with-token`. Este comando lee el token de la entrada estándar.
- **Fin:** El script no debe ejecutar `leapmux auth logout`, porque ese comando invalida el token en el Hub.
- **Administración:** No incluya comandos `leapmux admin` en un script. Requieren elevación, y una persona debe confirmarla en un navegador. El Hub rechaza [seis de ellos](/docs/security/authentication/#elevation-on-the-command-line) para cualquier token de servicio.

Cuando el Hub puede enviar correo electrónico, el propietario de la cuenta recibe un mensaje por cada token nuevo.

## Consultar los Workers y la red {#look-at-workers-and-the-network}

```bash
leapmux admin worker list
leapmux admin network status
```

- `worker list` muestra los Workers de todos los usuarios. El estado `active` significa que el Worker está registrado. La columna `ONLINE` indica si está conectado en este momento, y `LAST SEEN` indica la hora de su última conexión.
- `network status` muestra cada dirección en la que escucha el Hub, el origen de la dirección y un error si el Hub no pudo abrirla.

## Cambiar el captcha y los límites de frecuencia {#change-the-captcha-and-the-rate-limits}

```bash
leapmux admin captcha get
leapmux admin captcha set --provider turnstile --site-key <site-key> --secret <secret>
leapmux admin captcha disable
```

`--provider` acepta `altcha` (el valor predeterminado), `recaptcha_v3` y `turnstile`. Al cambiar de proveedor, el captcha también se activa. Si omite `--provider`, `set` modifica los valores del proveedor actual y no activa el captcha.

```bash
leapmux admin rate-limit list
leapmux admin rate-limit set login_anonymous --max-attempts 5 --window 900
```

`set` no activa un límite que usted haya desactivado. Para eso, use `leapmux admin rate-limit enable <operation>`. La página [Referencia de configuración](/docs/self-hosting/configuration-reference/) indica qué contabiliza cada límite.

## Cómo escribir un ID {#how-to-write-an-id}

- **Un usuario:** el nombre de usuario, el ID o los primeros caracteres del ID (4 como mínimo). `username:<name>` e `id:<id>` admiten solo una de estas formas.
- **Una aplicación, un proveedor de inicio de sesión o un token de API:** el ID, los primeros caracteres del ID (4 como mínimo) o el nombre.
- **Un Worker, una sesión, una clave de registro o un token de delegación:** el ID o sus primeros caracteres (4 como mínimo). Aquí no se puede usar un nombre.

## Páginas relacionadas {#related}

- [`leapmux admin`](/docs/reference/commands/admin/) enumera todos los comandos y opciones.
- El procedimiento de [Recuperar el acceso](/docs/self-hosting/recover/) funciona sin un Hub en ejecución.
- [Inicio de sesión y elevación de privilegios](/docs/security/authentication/) explica por qué un comando abre el navegador.
- La página [Administrar los Workers](/docs/self-hosting/managing-workers/) muestra cómo registrar un Worker desde un script y cómo eliminarlo.
