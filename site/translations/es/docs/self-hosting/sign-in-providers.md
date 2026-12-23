---
title: "Proveedores de inicio de sesión"
description: "Permita que los usuarios inicien sesión en su Hub con GitHub, Google, Apple o una cuenta de empresa (OpenID Connect), y mantenga vigente el secreto de cliente."
type: docs
weight: 9
source_blob: cb67998902dc594c17e8db3ac290a8987c4c4df2
---

Esta página muestra cómo añadir un proveedor, como GitHub o la cuenta de su empresa, para que los usuarios inicien sesión en su Hub sin una contraseña de LeapMux. El modo Solo tiene una única cuenta y ningún proveedor.

## Antes de empezar {#before-you-start}

- El Hub tiene una dirección con HTTPS, y el ajuste `public_url` contiene esa dirección. El proveedor redirige a los usuarios a esa dirección. Consulte [Proxy inverso](/docs/self-hosting/reverse-proxy/).
- Usted es administrador, y su comando `leapmux` tiene una [sesión iniciada con permisos de administrador](/docs/self-hosting/admin-cli/#sign-in). Necesita `admin:settings`. Las preferencias no tienen ninguna página para los proveedores.
- Puede registrar una aplicación en el proveedor.

**Decida quién puede crear una cuenta.** De forma predeterminada, un usuario necesita una cuenta que ya exista. Si cualquier usuario del proveedor puede obtener una cuenta nueva, abra el registro de usuarios:

```bash
leapmux admin settings set signup_enabled true
```

Con el registro de usuarios cerrado, un proveedor funciona solo para los usuarios que ya tienen una cuenta con la misma dirección de correo electrónico verificada. Consulte [Cuentas y direcciones de correo electrónico](#accounts-and-email-addresses).

## Añadir un proveedor {#add-a-provider}

El proveedor necesita la dirección de callback de LeapMux, y esa dirección contiene un ID que crea LeapMux. Por eso, primero se crea la aplicación con una dirección de callback temporal, que se corrige al final.

1. Registre una aplicación en el proveedor. Seleccione una aplicación web. Si el formulario exige una dirección de callback, escriba `https://hub.example.com/` por ahora.
2. Copie el ID de cliente y el secreto de cliente del proveedor.
3. Añada el proveedor a su Hub con el comando correspondiente a su tipo. Reemplace los valores.

{{< tabs >}}
{{< tab name="GitHub" >}}
```bash
leapmux admin idp add --type github \
  --client-id <client-id> --client-secret <client-secret>
```
{{< /tab >}}
{{< tab name="Google" >}}
```bash
leapmux admin idp add --type google \
  --client-id <client-id> --client-secret <client-secret>
```
{{< /tab >}}
{{< tab name="Apple" >}}
```bash
leapmux admin idp add --type apple \
  --client-id <services-id> --client-secret <signed-jwt>
```
{{< /tab >}}
{{< tab name="Cuenta de empresa (OIDC)" >}}
```bash
leapmux admin idp add --type oidc --name "Example SSO" \
  --issuer-url https://login.example.com \
  --client-id <client-id> --client-secret <client-secret> \
  --trust-email=true
```
{{< /tab >}}
{{< /tabs >}}

4. Copie el ID que muestra el comando.
5. En el proveedor, establezca este valor como dirección de callback, con su nombre de host y el ID:

   ```text
   https://hub.example.com/auth/idp/<provider-id>/callback
   ```

6. Abra la página de inicio de sesión de su Hub en una ventana privada del navegador. Muestra un botón para el proveedor. Haga clic en él e inicie sesión como un usuario que tiene una cuenta en el Hub, o como un usuario nuevo si el registro de usuarios está abierto.

El proveedor funciona de inmediato, sin reiniciar el Hub.

Para Google, Apple y OIDC, el Hub lee primero `<issuer-url>/.well-known/openid-configuration`. Por eso, el Hub necesita acceso a esa dirección, también más adelante.

### Los cuatro tipos {#the-four-types}

| `--type` | Para | Nombre predeterminado | Ámbitos (scopes) predeterminados | Confía en la dirección de correo electrónico |
| --- | --- | --- | --- | --- |
| `github` | GitHub | `GitHub` | `read:user user:email` | Sí |
| `google` | Google | `Google` | `openid profile email` | Sí |
| `apple` | Iniciar sesión con Apple | `Apple` | `openid name email` | Sí |
| `oidc` | Cualquier otro proveedor de OpenID Connect, como Okta, Keycloak o Auth0 | Debe definir `--name` | `openid profile email` | Debe definir `--trust-email` |

Puede añadir varios proveedores de un mismo tipo. Cada uno tiene su propio ID, su propio botón y su propia dirección de callback. Si define `--scopes`, conserve el ámbito de la dirección de correo electrónico.

El Hub rechaza un inicio de sesión sin una dirección de correo electrónico verificada. Por tanto, un proveedor de OpenID Connect debe enviar el claim `email_verified` con el valor `true`, incluso con `--trust-email=false`. No todos los proveedores de empresa envían este claim, así que compruébelo primero.

[`leapmux admin idp add`](/docs/reference/commands/admin/#leapmux-admin-idp-add) enumera todas las opciones.

### Iniciar sesión con Apple {#sign-in-with-apple}

- **Use `--type apple`, no `oidc`.** Apple envía su respuesta como un formulario (`response_mode=form_post`), y solo este tipo lo solicita de forma predeterminada. Para otro proveedor que necesite un formulario, añada `--response-mode form_post`.
- **HTTPS es obligatorio.** El navegador envía la cookie para este tipo de respuesta solo por HTTPS.
- **El secreto de cliente caduca.** Apple usa un token (JWT) que usted mismo firma con ES256, y que es válido durante 6 meses como máximo. Antes de que caduque, [reemplace el secreto](#replace-a-client-secret).

## Cuentas y direcciones de correo electrónico {#accounts-and-email-addresses}

`--trust-email` determina si LeapMux da por válida la dirección de correo electrónico que indica el proveedor:

| | `--trust-email=true` | `--trust-email=false` |
| --- | --- | --- |
| El usuario tiene una cuenta con la misma dirección verificada | El Hub vincula el proveedor a esa cuenta e inicia la sesión del usuario. | El Hub no vincula la cuenta. |
| El usuario es nuevo, y el registro de usuarios está abierto | El usuario elige un nombre de usuario. La dirección de la cuenta nueva se considera verificada. | El usuario elige un nombre de usuario. Si el Hub puede enviar correo electrónico, el usuario debe confirmar la dirección. |
| El usuario es nuevo, y el registro de usuarios está cerrado | El Hub rechaza el inicio de sesión. | El Hub rechaza el inicio de sesión. |

{{< callout type="warning" >}}
Use `--trust-email=true` solo para un proveedor que realmente compruebe las direcciones de correo electrónico, como el de su propia empresa. Con un proveedor que no las comprueba, o en el que cualquiera puede crear una organización, un desconocido puede indicar la dirección de otro usuario y entrar en la cuenta de ese usuario.
{{< /callout >}}

Un usuario que ya inició sesión no puede añadir un proveedor en las preferencias. **Preferences → Account → Linked accounts** muestra los vínculos y solo permite quitarlos.

## Administrar los proveedores {#manage-providers}

```bash
leapmux admin idp list
leapmux admin idp disable <provider-id>
leapmux admin idp enable <provider-id>
```

Un proveedor desactivado no tiene botón, y nadie puede iniciar sesión con él. Los vínculos se conservan, por lo que `enable` lo restablece todo.

### Reemplazar un secreto de cliente {#replace-a-client-secret}

```bash
leapmux admin idp rotate-secret <provider-id> --client-secret <new-secret>
```

El secreto nuevo funciona de inmediato. El ID, la dirección de callback y todos los vínculos se conservan.

### Cambiar otro valor {#change-another-value}

Puede cambiar solo el secreto, y activar o desactivar el proveedor. Para otro valor, como el nombre, los ámbitos o `--trust-email`, elimine el proveedor y vuelva a añadirlo. Tendrá un ID nuevo, así que cambie también la dirección de callback en el proveedor.

### Eliminar un proveedor {#remove-a-provider}

{{< callout type="warning" >}}
Esta acción elimina todos los vínculos entre las cuentas y el proveedor. Un proveedor nuevo con los mismos ajustes no recupera los vínculos.
{{< /callout >}}

```bash
leapmux admin idp remove <provider-id>
```

El Hub rechaza la operación cuando algún usuario no tiene otra forma de iniciar sesión. Dé primero una contraseña a cada uno de estos usuarios, con [`leapmux admin user reset-password`](/docs/self-hosting/admin-cli/#reset-a-password). Con `--force`, el comando elimina el proveedor de todos modos, y estos usuarios se quedan sin acceso hasta que recuperen su cuenta o usted restablezca su contraseña.

## Si algo sale mal {#if-something-goes-wrong}

### El proveedor muestra un error sobre la dirección de redirección {#the-provider-shows-an-error-about-the-redirect-address}

La dirección de callback configurada en el proveedor es distinta de la que envía el Hub. Compare el esquema, el host, el puerto y el ID. `leapmux admin idp list` muestra el ID.

Si la dirección empieza por `http://localhost`, el Hub no conoce su dirección pública. Defina `public_url` y vuelva a intentarlo:

```bash
leapmux admin settings set public_url https://hub.example.com
```

### `add` muestra “issuer validation failed” {#add-says-issuer-validation-failed}

El Hub no puede leer la configuración del proveedor. Compruebe `--issuer-url`, y compruebe que el Hub puede acceder a esta dirección:

```bash
curl https://login.example.com/.well-known/openid-configuration
```

Para Google y Apple, omita `--issuer-url`.

### La página muestra “sign-up is disabled; no existing account linked to this identity” {#the-page-says-sign-up-is-disabled-no-existing-account-linked-to-this-identity}

Ninguna cuenta tiene la dirección de correo electrónico verificada de este usuario, y el registro de usuarios está cerrado. Realice una de estas acciones. En los dos últimos casos, el proveedor necesita `--trust-email=true`, y el Hub vincula la cuenta en el siguiente inicio de sesión.

- **Para todos los usuarios nuevos:** Abra el registro de usuarios con `leapmux admin settings set signup_enabled true`.
- **Para un solo usuario nuevo:** Cree una cuenta con `leapmux admin user create <username> --email <address> --email-verified`.
- **Para una cuenta sin dirección de correo electrónico,** como la del primer administrador creado con `leapmux recover create-admin`: Añada la dirección con `leapmux admin user update <user> --email <address> --email-verified true`.

### La página indica que el proveedor no devolvió una dirección de correo electrónico {#the-page-says-that-the-provider-did-not-return-an-email-address}

Falta el ámbito de la dirección de correo electrónico, o el proveedor no indica una dirección verificada para este usuario. Conserve `user:email` para GitHub, y `openid email` para los demás tipos. Un proveedor de OpenID Connect debe enviar además el claim `email_verified` con el valor `true`.

### El inicio de sesión con Apple dejó de funcionar después de unos meses {#sign-in-with-apple-stopped-after-some-months}

El secreto de cliente caducó. Firme un token nuevo y [reemplace el secreto](#replace-a-client-secret).

### Todos los inicios de sesión con un proveedor fallan después de cambiar la clave de cifrado {#every-sign-in-with-a-provider-fails-after-a-change-of-the-encryption-key}

El Hub en ejecución no conoce la clave nueva. Reinicie el Hub. La sección [Rotar la clave de cifrado](/docs/security/encryption-and-data/#rotate-the-encryption-key) indica el orden correcto.

## Páginas relacionadas {#related}

- La página [Cuenta y aplicaciones conectadas](/docs/preferences/account/) muestra el inicio de sesión desde el punto de vista del usuario.
- La página [Administrar un Hub en ejecución](/docs/self-hosting/admin-cli/) contiene los comandos para las cuentas y los ajustes.
- La página [Autorización de aplicaciones](/docs/self-hosting/app-authorization/) trata la dirección contraria: programas que usan una cuenta de su Hub.
