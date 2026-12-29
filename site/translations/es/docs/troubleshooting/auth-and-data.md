---
title: "Resolver problemas de inicio de sesión y datos"
description: "Qué hacer si se rechaza la contraseña, falla una llave de acceso o un proveedor, una aplicación pierde acceso, faltan espacios de trabajo o el Hub no se inicia."
type: docs
weight: 4
source_blob: 5d1cef14b6621d53266047d14f934d143535ac6a
---

Esta página le ayuda cuando no puede iniciar sesión, cuando una aplicación pierde su acceso o cuando faltan datos. Algunas soluciones requieren la intervención del administrador del Hub. El administrador ejecuta los comandos `leapmux admin` en cualquier equipo, como muestra la página [Administrar un Hub en ejecución](/docs/self-hosting/admin-cli/).

## El Hub rechaza mi contraseña {#the-hub-refuses-my-password}

El mensaje es `invalid credentials`. El Hub no indica si lo incorrecto es el nombre de usuario o la contraseña.

1. Compruebe el nombre de usuario. Contiene solo letras minúsculas, dígitos y guiones. Si siempre ha iniciado sesión con una llave de acceso o con un proveedor, es posible que su cuenta no tenga contraseña. Inicie sesión de la misma forma que antes.
2. Si la página muestra **Can't sign in?**, haga clic en esa opción para [recuperar su cuenta](/docs/preferences/account/#recover-your-account) por correo electrónico.
3. En caso contrario, pida una contraseña nueva al administrador. El administrador ejecuta `leapmux admin user reset-password <user>`. Este comando cierra todas sus sesiones y elimina sus llaves de acceso.

Si el mensaje es `too many attempts`, espere el tiempo que indica.

Si ningún administrador puede iniciar sesión, use [`leapmux recover reset-password`](/docs/self-hosting/recover/#reset-a-password) en el host del Hub. No es necesario detener el Hub.

## Después de iniciar sesión, vuelve a aparecer la página de inicio de sesión {#after-i-sign-in-the-sign-in-page-appears-again}

El ajuste `secure_cookies` está activado, pero usted abrió el Hub con `http://`. El navegador rechaza la cookie. Abra el Hub con `https://`. Si el Hub no dispone de HTTPS, configure un [proxy inverso](/docs/self-hosting/reverse-proxy/).

## LeapMux me pide que cree el primer administrador {#leapmux-asks-me-to-create-the-first-administrator}

La página “Welcome to LeapMux” significa que el Hub no tiene ninguna cuenta.

- **El Hub es nuevo:** Rellene el formulario. Esta cuenta es la del administrador, así que créela antes de que otras personas puedan acceder al Hub.
- **El Hub ya tenía cuentas:** Se inició con un directorio de datos vacío. No cree ninguna cuenta. Consulte [Mis espacios de trabajo y cuentas han desaparecido tras un reinicio](#my-workspaces-and-accounts-are-gone-after-a-restart).

## No puedo crear una cuenta {#i-cannot-create-an-account}

La página de inicio de sesión no tiene el enlace **Sign Up**, o la página muestra “Sign-up disabled”. El registro de usuarios está desactivado de forma predeterminada. El administrador debe hacer una de estas dos cosas:

- Crear una cuenta para usted: `leapmux admin user create <username>`.
- Abrir el registro de usuarios para todos: `leapmux admin settings set signup_enabled true`.

## LeapMux muestra solo “Verify Your Email” {#leapmux-shows-only-verify-your-email}

El Hub envía correos electrónicos, por lo que usted debe confirmar su dirección antes de poder usar LeapMux.

1. Busque el correo electrónico, también en la carpeta de correo no deseado. El código es válido durante 30 minutos y para 5 intentos.
2. Escriba el código o haga clic en el enlace del correo electrónico.
3. Si el correo electrónico no llega, haga clic en **Resend Code** después de un minuto. Si sigue sin llegar, avise al administrador. Los ajustes de correo electrónico del Hub pueden ser incorrectos.

El administrador también puede confirmar la dirección: `leapmux admin user update <user> --email-verified true`.

## La opción de llave de acceso falta o está desactivada {#the-passkey-option-is-missing-or-disabled}

| Síntoma | Motivo | Solución |
| --- | --- | --- |
| **Passkey** está desactivado y menciona una página segura | La dirección empieza por `http://`. | Abra el Hub con `https://` o en `http://localhost`. |
| Falta **Passkey**, o el mensaje es `origin is not allowed for passkey ceremonies` | Abrió el Hub en una dirección distinta de la indicada en `public_url`. | Abra el Hub en esa dirección. Si el ajuste es incorrecto, el administrador lo corrige: `leapmux admin settings set public_url https://hub.example.com`. |
| Falta **Passkey**, y la dirección es una dirección IP | Las llaves de acceso necesitan un nombre de host, y `127.0.0.1` también es una dirección IP. | Asigne al Hub un nombre de host. En su propio equipo, use `http://localhost:<port>`. |
| Falta **Passkey** en LeapMux Desktop | La aplicación de escritorio no puede usar llaves de acceso. | Haga clic en **Sign In with Your Browser**. |
| Falta **Passkey** en modo Solo | El modo Solo tiene únicamente una contraseña. | Use la contraseña. |

## Mi navegador no ofrece mi llave de acceso {#my-browser-does-not-offer-my-passkey}

Hace clic en **Sign In with Passkey**, pero su navegador no muestra ninguna llave de acceso para el Hub, o no muestra la de su cuenta.

- **La llave de acceso está en otro dispositivo.** En la ventana de su navegador, seleccione otro dispositivo, como su teléfono o su llave de seguridad.
- **La llave de acceso se creó en este dispositivo o en esta llave de seguridad.** Puede ser una llave de acceso que el navegador encuentra solo después de que usted escriba un nombre de usuario, y LeapMux no lo pide. [Vuelva a crearla](#create-a-passkey-again).

Si no tiene otra forma de iniciar sesión, use **Can't sign in?** en la página de inicio de sesión o pida al administrador que restablezca su contraseña. Ambas opciones eliminan sus llaves de acceso.

### Volver a crear una llave de acceso {#create-a-passkey-again}

1. Inicie sesión de otra forma, por ejemplo, con su contraseña.
2. Abra **Preferences → Account**. En **Passkeys**, haga clic en **Remove** junto a la llave de acceso antigua. Si es su única llave de acceso y no tiene contraseña, LeapMux le pide en este paso una contraseña nueva.
3. Haga clic en **Add Passkey** y siga los pasos de su navegador.

Si omite el paso 2, LeapMux muestra “This device or security key already has a passkey for your account”.

Cuando LeapMux muestra “This device or security key cannot create the passkey”, el dispositivo no puede almacenar una llave de acceso, o no pide un PIN, una huella dactilar ni su rostro. Establezca un PIN para la llave de seguridad o use otro dispositivo.

## Mi llave de acceso ya no funciona {#my-passkey-does-not-work-any-more}

Si el mensaje es `the Hub did not accept this passkey`, primero inténtelo de nuevo. El Hub le da cinco minutos para seleccionar la llave de acceso. Si el mensaje vuelve a aparecer, su cuenta ya no tiene esta llave de acceso. Elimínela en el gestor de llaves de acceso de su navegador o de su dispositivo, para que el navegador no vuelva a ofrecerla.

La recuperación de la cuenta y el restablecimiento de la contraseña por parte de un administrador eliminan todas las llaves de acceso. Inicie sesión con la contraseña nueva y [vuelva a añadir la llave de acceso](/docs/preferences/account/#add-a-passkey).

Si perdió el dispositivo que contenía su única llave de acceso, use **Can't sign in?** en la página de inicio de sesión o pida al administrador que restablezca su contraseña.

## Falla el inicio de sesión con GitHub, Google u otro proveedor {#a-sign-in-with-github-google-or-another-provider-fails}

| Síntoma | Solución |
| --- | --- |
| Falta el botón del proveedor | El administrador comprueba la salida de `leapmux admin idp list`. Es posible que el proveedor esté desactivado o que nadie lo haya añadido. |
| `sign-up is disabled; no existing account linked to this identity` | No tiene ninguna cuenta que corresponda a esta identidad. El administrador [crea o vincula una](/docs/self-hosting/sign-in-providers/#if-something-goes-wrong). |
| `invalid or expired signup token` en **Complete Sign Up** | Dispone de cinco minutos para elegir un nombre de usuario. Empiece de nuevo desde la página de inicio de sesión. |
| `a different browser started this sign-in` | Complete el inicio de sesión en el navegador en el que lo empezó. |
| Una página de error del proveedor sobre la dirección de redirección | El administrador corrige [la dirección de callback](/docs/self-hosting/sign-in-providers/#the-provider-shows-an-error-about-the-redirect-address). |

Un reinicio del Hub cancela todos los inicios de sesión que no se hayan completado. Empiece de nuevo desde la página de inicio de sesión.

## LeapMux me pide una y otra vez que verifique mi identidad {#leapmux-asks-again-and-again-to-verify-my-identity}

LeapMux pide esta verificación antes de una acción sensible, y una respuesta es válida durante {{< duration elevation-window >}}. Si no acepta ninguna respuesta, su cuenta no tiene ningún medio de verificación.

- **“This account has nothing to verify with yet”:** Cierre la sesión y vuelva a iniciarla. En un plazo de {{< duration fresh-authentication-window >}}, abra **Preferences → Account** y establezca una contraseña. Su dirección de correo electrónico debe estar verificada, o su cuenta debe tener un proveedor vinculado.
- **“Your passkey is the only thing this account can verify with”:** (Su llave de acceso es el único medio de verificación de esta cuenta.) La página que muestra el mensaje no puede usar llaves de acceso. Siga la tabla de [La opción de llave de acceso falta o está desactivada](#the-passkey-option-is-missing-or-disabled). Un proveedor vinculado no sirve de ayuda mientras tenga una llave de acceso.

## `leapmux auth login` abre una página que no se carga {#leapmux-auth-login-opens-a-page-that-does-not-load}

El navegador de este equipo debe poder acceder a la dirección que indicó con `--hub`. Abra esa dirección en el navegador. Si tampoco se carga allí, compruebe la dirección y su VPN.

Si el equipo no tiene navegador, inicie sesión con un código. El código se escribe en un navegador de otro dispositivo:

```bash
leapmux auth login --hub https://hub.example.com --device-code
```

Si la dirección que se muestra para la página del código es incorrecta, por ejemplo `http://localhost:4327/oauth/device`, el Hub no conoce su dirección pública. El administrador la corrige, lo que también ayuda a otras aplicaciones que no encuentran el Hub:

```bash
leapmux admin settings set public_url https://hub.example.com
```

## Una aplicación o un comando no tiene permiso {#an-app-or-a-command-has-no-permission}

El mensaje es `this app was not granted the ... permission` o `permission_denied`.

**Para el comando `leapmux`,** vuelva a iniciar sesión e indique todos los permisos que necesita. El nuevo inicio de sesión sustituye al anterior, así que indique también los que ya tenía. `leapmux auth status` los muestra.

```bash
leapmux auth login --hub <url> --scope "<permissions>"
```

**Para otra aplicación,** consulte sus permisos en **Preferences → Apps → Connected apps**. Después, vuelva a empezar el inicio de sesión de la aplicación y conceda el permiso que falta.

- Un permiso que empieza por `admin:` no tiene ningún efecto en una cuenta que no es de administrador.
- `the application owner disabled identity verification for this credential` significa que esta aplicación no puede realizar acciones sensibles. El propietario de la aplicación puede [permitirlo](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation). Si es una aplicación para todo el Hub, el propietario es un administrador.
- `this credential cannot verify your identity` significa que una aplicación, un token para un script o una pestaña no puede realizar esta acción. Hágala en su navegador, o en una terminal fuera de LeapMux después de ejecutar `leapmux auth login`.
- Un comando en una pestaña de LeapMux [tiene menos permisos](/docs/cli/inside-a-tab/) que el mismo comando en su propia terminal.

## Una aplicación perdió su acceso (`invalid_grant`) {#an-app-lost-its-access-invalid_grant}

Vuelva a permitir la aplicación. El texto que sigue a `invalid_grant` indica el motivo:

| Texto | Motivo |
| --- | --- |
| `token revoked` | Alguien desconectó la aplicación, un administrador la retiró, la contraseña de la cuenta cambió o la aplicación no renovó su acceso durante {{< duration refresh-token >}}. |
| `refresh reuse detected; token revoked` | Dos programas usaron la misma credencial, por ejemplo un archivo de credenciales copiado. Si no lo copió usted, lo hizo otra persona. Use un inicio de sesión propio en cada equipo. |
| `this credential reached its maximum lifetime` | El acceso se concedió hace {{< duration absolute-cap >}}. |
| `code expired or already consumed` | El inicio de sesión tardó más de {{< duration authorization-code-ttl >}}, o un programa usó el código dos veces. |

## Una aplicación no puede registrarse a sí misma (`403`) {#an-app-cannot-register-itself-403}

`/oauth/register` responde `403` porque el Hub no permite que los programas se registren a sí mismos. [Registre usted la aplicación](/docs/preferences/account/#register-your-own-app) o pida al administrador que [lo permita](/docs/self-hosting/app-authorization/#let-apps-register-themselves).

## Mis espacios de trabajo y cuentas han desaparecido tras un reinicio {#my-workspaces-and-accounts-are-gone-after-a-restart}

El Hub se inició con otro directorio de datos, o un contenedor perdió sus datos. A menudo, los datos antiguos todavía existen.

1. Detenga el Hub y no cree cuentas en el Hub vacío.
2. Encuentre el directorio de datos que el Hub usa ahora. `leapmux daemon hub status` muestra comandos que lo contienen después de `--data-dir`. En el caso de un contenedor, `docker inspect <container>` muestra los volúmenes.
3. Inicie de nuevo el Hub con el directorio antiguo: el mismo `--data-dir`, el mismo archivo de configuración o el mismo volumen.

Un contenedor conserva solo los datos que están en un volumen. La página [Ejecutar en un contenedor](/docs/self-hosting/containers/) muestra qué rutas necesitan uno. Las conversaciones y las terminales están en el Worker, así que un Worker en un contenedor también necesita un volumen.

## El Hub no se inicia después de una restauración {#the-hub-does-not-start-after-a-restore}

El log del Hub muestra el motivo:

- `encryption key file ... is missing, but the database already contains encrypted data`: El archivo `encryption.key` no está en su lugar.
- `verify keyring: ...`: El archivo `encryption.key` no corresponde a esta base de datos.
- `another Hub is already running`: La copia de seguridad tiene menos de 30 segundos de antigüedad. Espere y vuelva a iniciar el Hub.

Para los dos primeros mensajes, restaure el archivo de claves correcto. El Hub no modificó los datos cifrados.

1. Tome `encryption.key` de la misma copia de seguridad que la base de datos.
2. Colóquelo en el directorio de datos del Hub o en la ruta indicada en `encryption_key_path`. En modo Solo, se trata del directorio `hub/` dentro del directorio de datos.
3. Inicie el Hub.

**Si no existe ninguna copia de la clave,** nadie puede leer los datos cifrados de esta base de datos, y el Hub no se inicia con ella. Mueva la base de datos antigua a otro lugar e inicie el Hub con una vacía. Vuelva a crear las cuentas. Detenga cada Worker, elimine `credentials.json` de su directorio de datos y [regístrelo de nuevo](/docs/machines/outbound-worker/). Los espacios de trabajo y las pestañas anteriores no se recuperan, y tampoco la memoria compartida de las cuentas anteriores. Un usuario que tenga [un archivo exportado de la memoria](/docs/workspace/shared-memory/#keep-a-backup) puede importarlo.

## El almacenamiento local del navegador o de la aplicación está dañado {#local-browser-or-app-storage-is-corrupted}

Cuando el almacenamiento local de IndexedDB está dañado, es posible que las preferencias de este dispositivo, los borradores o el contenido en caché dejen de cargarse. Sus espacios de trabajo del Hub, los agentes en ejecución y las terminales permanecen intactos.

Esta acción elimina los datos únicamente locales de todas las cuentas en este navegador o en LeapMux Desktop, incluidos los borradores de mensajes no enviados, los borradores de pestañas, el historial de pestañas cerradas, las preferencias específicas de este dispositivo, la disposición de la barra lateral y los vínculos de uso entre Workers. También se pierde el título de un espacio de trabajo nuevo si ningún Worker lo tiene todavía. LeapMux vuelve a leer los demás títulos desde sus Workers.

1. Haga clic en el botón **Menu** (☰) y seleccione **Troubleshooting…** (en macOS con LeapMux Desktop, también puede abrir **LeapMux Desktop → Troubleshooting…**).
2. Deje desmarcada la casilla **Also delete trusted Worker keys**, salvo que el propio almacenamiento de claves de Workers de confianza esté dañado. Si la marca, se eliminan las claves de Workers de confianza y LeapMux volverá a confiar en cada Worker en el primer contacto.
3. Haga clic en **Reset Local Storage** y vuelva a hacer clic para confirmar.

LeapMux elimina sus propias bases de datos locales de IndexedDB y recarga la ventana. Si otra pestaña o ventana bloquea la eliminación, cierre las demás pestañas de LeapMux e inténtelo de nuevo.

## Páginas relacionadas {#related}

- La página [Cuenta y aplicaciones conectadas](/docs/preferences/account/) muestra la forma habitual de hacer cada una de estas tareas.
- La página [Recuperar el acceso](/docs/self-hosting/recover/) explica qué puede hacer sin iniciar sesión.
- La página [Cifrado y datos](/docs/security/encryption-and-data/) explica `encryption.key`.
- La página [Solución de problemas](/docs/troubleshooting/) contiene los demás síntomas y muestra cómo notificar un problema.
