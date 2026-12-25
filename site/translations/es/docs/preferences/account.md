---
title: "Cuenta y aplicaciones conectadas"
description: "Inicie sesión en LeapMux, añada una llave de acceso, cambie su contraseña o su correo, recupere su cuenta y controle qué aplicaciones pueden usarla."
type: docs
weight: 3
source_blob: 168a53db1ab5161761d7547e29bb7e4a33cd7c94
---

Esta página explica cómo iniciar sesión, cómo proteger y recuperar su cuenta, y cómo controlar las aplicaciones que pueden usarla.

Una cuenta es privada. Nadie más puede abrir sus espacios de trabajo, agentes o terminales, y usted no puede compartirlos con otra cuenta.

## Qué cuenta usa {#which-account-you-use}

| Cómo ejecuta LeapMux | Su cuenta | Inicio de sesión |
| --- | --- | --- |
| LeapMux Desktop en modo Solo | `solo`, que existe desde el principio | No tiene que iniciar sesión. |
| Un navegador con `leapmux up` | `solo`, que existe desde el principio | Usted elige la contraseña en la primera visita. |
| Un Hub que alguien administra para un equipo de trabajo | Su propia cuenta | Usa una contraseña, una llave de acceso o un proveedor como GitHub. |

Un Hub es el servidor que conecta sus navegadores con sus máquinas.

En modo Solo, **Preferences → Account** muestra solo **Password**, **Recovery Key** y **Sessions**. Las secciones de esta página sobre el correo electrónico, las llaves de acceso y la recuperación de una cuenta se aplican a un Hub para un equipo de trabajo. Si olvida la contraseña de la cuenta `solo`, consulte [Recuperar el acceso](/docs/self-hosting/recover/).

## Iniciar sesión {#sign-in}

{{< screenshot src="login-page" alt="La página de inicio de sesión con la elección entre Password y Passkey, el campo Username, el campo Password y el botón para iniciar sesión" caption="La página de inicio de sesión de un Hub." >}}

1. Abra la dirección de su Hub.
2. Seleccione **Password** o **Passkey**. Si su Hub ofrece un proveedor, como GitHub o Google, puede usar en su lugar el botón del proveedor, en la parte superior.
3. Con una contraseña, escriba su nombre de usuario y su contraseña, y haga clic en **Sign In**. Con una llave de acceso, haga clic en **Sign In with Passkey** y seleccione la llave de acceso en su navegador. En este caso no necesita ningún nombre de usuario, porque una llave de acceso pertenece a una sola cuenta.

En LeapMux Desktop, haga clic en **Sign In with Your Browser**. Se abre su navegador web para el inicio de sesión, y después usted vuelve a la aplicación.

La sesión permanece abierta mientras use LeapMux al menos una vez cada 7 días. El administrador del Hub puede cambiar este período. También puede [cerrar la sesión de otro dispositivo](#sign-out-another-device).

Para cerrar sesión, haga clic en el botón **Menu** (☰) y seleccione **Log Out…**. LeapMux le pregunta si quiere también [eliminar sus datos de este navegador](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out), lo que resulta útil en un equipo compartido. Un mensaje no enviado existe solo en este navegador, así que lo pierde si elimina los datos.

### Crear una cuenta {#create-an-account}

El enlace **Sign Up** aparece en la página de inicio de sesión solo cuando el administrador lo permite. En caso contrario, pida una cuenta al administrador.

- **Username:** De 1 a 32 caracteres. Use letras de `a` a `z`, dígitos de `0` a `9` y guiones simples entre ellos. Los nombres `solo` y `admin` están reservados.
- **Password:** De 8 a 128 caracteres. Se permiten espacios, por lo que una frase es una buena opción. No se permiten letras que no sean ASCII, como `é`.

Cuando el Hub puede enviar correo electrónico, le envía un código de 6 caracteres. Escriba el código, o haga clic en el enlace del correo. Hasta entonces, no puede usar LeapMux. El código es válido durante 30 minutos y permite 5 intentos incorrectos. Para obtener uno nuevo, haga clic en **Resend Code** cuando haya pasado un minuto.

## Añadir una llave de acceso {#add-a-passkey}

Una llave de acceso le permite iniciar sesión con su huella dactilar, su rostro o una llave de seguridad en lugar de una contraseña.

1. Abra **Preferences → Account** en su navegador web.
2. En **Passkeys**, haga clic en **Add Passkey**.
3. Dé un nombre a la llave de acceso, como `Work laptop`, y haga clic en **Continue**.
4. Siga los pasos de su navegador. Después, la nueva llave de acceso aparece en la lista.

Cuando usted inicia sesión, su navegador muestra el nombre de usuario junto a cada llave de acceso. Si no le ofrece su llave de acceso, consulte [Mi navegador no ofrece mi llave de acceso](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey).

Las llaves de acceso funcionan solo en un navegador web, y solo cuando la dirección del Hub tiene un nombre y usa HTTPS. Una dirección como `https://192.168.1.20` no puede usar llaves de acceso. `http://localhost` sí puede. En LeapMux Desktop, haga clic en **Open in Browser** para continuar en su navegador.

**Disable Passkey Sign-In** elimina todas sus llaves de acceso. Cuando elimina su última llave de acceso y no tiene contraseña, LeapMux le pide que establezca primero una contraseña.

## Cambiar su contraseña, su correo electrónico o su nombre {#change-your-password-email-or-name}

{{< screenshot src="preferences-account" alt="La categoría Account de Preferences. Un aviso en la parte superior indica que la sesión está verificada y tiene un botón End Now. Debajo están las secciones Profile y Email." caption="Preferences → Account en un Hub con inicio de sesión." >}}

Abra **Preferences → Account**.

- **Profile:** Cambie su nombre de usuario o su nombre para mostrar, y haga clic en **Save Profile**.
- **Email:** Escriba la dirección nueva y haga clic en **Change Email**. Cuando el Hub puede enviar correo electrónico, su dirección anterior se mantiene hasta que confirme la nueva. La dirección de un administrador cambia de inmediato, así que [confírmela](#confirm-your-email-address) después.
- **Password:** Escriba la contraseña nueva y haga clic en **Change Password**. Si su cuenta todavía no tiene contraseña, el botón es **Set Password**. La sesión de este navegador permanece abierta. Se cierra la sesión en todos sus demás navegadores y aplicaciones de escritorio, y todas las aplicaciones conectadas deben volver a pedir acceso.
- **Linked accounts:** Consulte los proveedores con los que inicia sesión, y haga clic en **Unlink** para eliminar uno. No puede eliminar su única forma de iniciar sesión, así que establezca primero una contraseña. No puede añadir un proveedor aquí.

LeapMux le pide que confirme su identidad antes de un cambio sensible. No vuelve a pedírselo durante {{< duration elevation-window >}}. Haga clic en **End Now**, en la parte superior de la página, para terminar antes este período, por ejemplo en un equipo compartido. La página [Inicio de sesión y elevación de privilegios](/docs/security/authentication/) contiene las reglas exactas.

### Confirmar su dirección de correo electrónico {#confirm-your-email-address}

Puede recuperar su cuenta solo mediante una dirección confirmada. **Preferences → Account** muestra `verified` o `unverified` junto a su dirección. Cuando muestra `unverified` y el Hub puede enviar correo electrónico, confirme la dirección:

1. En LeapMux Desktop, haga clic en **Open in Browser** debajo de la dirección. En un navegador web, continúe con el paso 2.
2. Haga clic en **Resend Code**. El Hub envía un código a la dirección.
3. Si ve **Enter the Code**, haga clic en ese enlace. Después, escriba el código y haga clic en **Verify**.

## Guardar su clave de recuperación {#save-your-recovery-key}

Sus dispositivos cifran los títulos de sus espacios de trabajo, y el Hub almacena solo los títulos cifrados. Cuando inicia sesión en un dispositivo nuevo, uno de sus Workers entrega a ese dispositivo la clave de los títulos, que sirve para descifrarlos. La clave de recuperación (Recovery Key) es una copia de la clave de los títulos para cuando no haya ningún Worker disponible.

1. Abra **Preferences → Account**.
2. En **Recovery Key**, haga clic en **Download Recovery Key**. Su navegador guarda el archivo `leapmux-recovery-key.txt`.
3. Guarde el archivo en un lugar seguro, por ejemplo, en un gestor de contraseñas. LeapMux no puede restaurarlo.

La clave de recuperación descifra únicamente los títulos. No es una contraseña, por lo que nadie puede iniciar sesión con ella, y tampoco sirve para [recuperar su cuenta](#recover-your-account). Sin embargo, quien tenga el archivo y los datos del Hub puede leer los títulos.

**Download Recovery Key** está desactivado hasta que su cuenta tenga un espacio de trabajo. También está desactivado en un dispositivo que no tiene la actual clave de los títulos.

Cuando usted elimina un Worker y queda otro, uno de sus dispositivos crea una [nueva clave de los títulos](/docs/self-hosting/managing-workers/#remove-a-worker), para que el Worker eliminado no pueda leer los títulos nuevos. A continuación, el navegador con el que descargó la clave de recuperación muestra un aviso encima de los botones. Descargue de nuevo la clave de recuperación y elimine el archivo anterior.

### Un dispositivo no puede leer los títulos {#a-device-cannot-read-the-titles}

Cuando un dispositivo no tiene la clave de los títulos, la barra lateral muestra **Locked workspace** (espacio de trabajo bloqueado) en lugar de un título, además de un aviso encima de la lista. Aun así, puede abrir esos espacios de trabajo y usar sus pestañas. No puede crear ni renombrar un espacio de trabajo en ese dispositivo.

- **Inicie uno de sus Workers.** El dispositivo obtiene de él la clave de los títulos, y los títulos aparecen.
- **No es posible iniciar ningún Worker:** Haga clic en **Import Recovery Key…** en el aviso. Copie la línea completa de su archivo en el campo y haga clic en **Import**.
- **También perdió la clave de recuperación:** Haga clic en **Start Over…** (empezar de nuevo). LeapMux crea una nueva clave de los títulos, y usted puede volver a crear y renombrar espacios de trabajo.

{{< callout type="warning" >}}
Después de **Start Over**, no puede leer los títulos de los espacios de trabajo que ya existen, a menos que vuelva a conectarse un Worker que todavía tenga la antigua clave de los títulos. Esos espacios de trabajo y sus pestañas se conservan, y usted puede renombrarlos.
{{< /callout >}}

El aviso también puede indicar que su dispositivo tiene una clave más antigua. Eso significa que otro dispositivo creó una nueva clave de los títulos (por ejemplo, después de que usted eliminara un Worker) o que usted importó una clave de recuperación antigua. Inicie un Worker o importe su clave de recuperación actual.

En la línea de comandos, `leapmux workspace recovery-key export --output <file>` escribe la clave de recuperación en un archivo, y `leapmux workspace recovery-key import <file>` la lee de un archivo. `leapmux workspace recovery-key start-over --yes` hace lo mismo que **Start Over…**.

## Cerrar la sesión de otro dispositivo {#sign-out-another-device}

Abra **Preferences → Account**. **Sessions** muestra cada navegador y cada LeapMux Desktop que tiene una sesión abierta en su cuenta. Para cada sesión verá el último uso, el momento en que se inició, el momento en que termina si no se vuelve a usar y la dirección desde la que se inició. La marca **This session** indica la que usa ahora.

- **Sign Out** cierra una sesión.
- **Sign Out All Others** cierra todas las sesiones excepto la que usa ahora. Sus aplicaciones conectadas conservan el acceso.

Después de que usted confirme, la sesión termina de inmediato. LeapMux no le pide aquí su contraseña. Los agentes de sus demás máquinas siguen en ejecución. En la línea de comandos, `leapmux auth sessions` muestra la lista, y `leapmux auth revoke-session <session>` cierra una sesión.

Alguien que tenga su contraseña, o una llave de acceso en ese dispositivo, puede volver a iniciar sesión. Si le robaron un dispositivo, siga los pasos de la página [Revocar el acceso](/docs/security/end-access/).

En modo Solo, la lista muestra los navegadores y los teléfonos que iniciaron sesión a través de la red. LeapMux Desktop en el mismo equipo no está en la lista, porque no necesita iniciar sesión.

## Recuperar su cuenta {#recover-your-account}

Puede recuperar su cuenta después de perder su contraseña, su llave de acceso o su proveedor. El Hub debe poder enviar correo electrónico, y su cuenta necesita una dirección con la marca `verified` en **Preferences → Account**. Si la marca es `unverified`, [confirme la dirección](#confirm-your-email-address) ahora.

{{< callout type="warning" >}}
Una recuperación elimina todas sus llaves de acceso, cierra la sesión en todos sus navegadores y revoca el acceso de todas las aplicaciones conectadas. Si elige una llave de acceso nueva en lugar de una contraseña nueva, también se elimina su contraseña anterior. Los proveedores vinculados se conservan.
{{< /callout >}}

1. En la página de inicio de sesión, haga clic en **Can't sign in?**.
2. Escriba su dirección de correo electrónico o su nombre de usuario, y haga clic en **Send Recovery Link**.
3. Abra el enlace del correo en el plazo de una hora. El enlace funciona una sola vez.
4. Establezca una contraseña nueva o añada una llave de acceso nueva.

La página muestra el mismo mensaje cuando ninguna cuenta coincide, así que compruebe la ortografía si no llega ningún correo. Cuando el enlace **Can't sign in?** no existe, o su dirección no está confirmada, pida al administrador que restablezca su contraseña.

## Aplicaciones conectadas {#connected-apps}

Una aplicación conectada es un programa que puede usar su cuenta sin su contraseña, como el comando `leapmux` después de `leapmux auth login`. Una aplicación obtiene solo los permisos que usted concede, también en modo Solo. LeapMux Desktop no es una aplicación conectada, porque inicia sesión igual que un navegador.

### Decidir si permite una aplicación {#decide-whether-to-allow-an-app}

{{< screenshot src="oauth-consent" alt="La página Authorize an unverified app? de una aplicación con el nombre Deploy Bot. Muestra una advertencia en rojo, la cuenta, la dirección a la que vuelve la aplicación y una lista de permisos con marcas de verificación. Los botones son Deny y Allow." caption="Los permisos marcados son los que pide la aplicación." >}}

Cuando un programa pide acceso, su Hub muestra esta página en el navegador. Compruebe tres cosas antes de hacer clic en **Allow**. Cuando el programa le da un código que debe escribir, la página tiene el título “Authorize an app”, y el botón es **Authorize**.

1. **¿Inició usted este proceso?** Si no es así, haga clic en **Deny**. El título “Authorize an unverified app?” significa que ningún administrador ha comprobado la aplicación.
2. **¿Es suya la cuenta?** Compruebe también que conoce la dirección a la que vuelve la aplicación.
3. **¿Necesita la aplicación estos permisos?** Los de esta tabla dan a una aplicación control sobre sus máquinas.

| Permiso | Qué puede hacer la aplicación |
| --- | --- |
| `terminal:write` | Abrir terminales y ejecutar cualquier comando. Incluye `terminal:read` y `worker:exec`. |
| `worker:exec` | Ejecutar cualquier programa sin una terminal. |
| `agent:write` | Enviar prompts a sus agentes y responder a sus solicitudes de aprobación. Así, un agente puede ejecutar comandos para la aplicación. |
| `file:write` | Crear y reemplazar archivos. Incluye `file:read`. |
| `browser:write` | Actuar en sus pestañas de navegador y tomar el control de ellas. |
| `tunnel:open` | Acceder a cualquier servicio de la red de su máquina. |

Una aplicación con `account:write` puede cambiar su perfil y los ajustes de su cuenta. También puede cambiar su contraseña, pero solo cuando usted lo confirma en el navegador. Consulte [Qué no puede hacer nunca una aplicación](/docs/security/authentication/#what-an-app-can-never-do).

Los permisos que empiezan por `admin:` controlan todo el Hub. Solo un administrador puede concederlos.

Cuando su dirección de correo electrónico está confirmada, el Hub le envía un correo cada vez que una aplicación obtiene acceso.

### Revocar el acceso de una aplicación {#end-the-access-of-an-app}

Abra **Preferences → Apps**. **Connected apps** muestra cada aplicación y, debajo, las máquinas donde se ejecuta la aplicación. Para cada máquina verá un nombre, los permisos, el último uso y la fecha en que la añadió. El comando `leapmux` usa como nombre el del sistema operativo, a menos que usted haya ejecutado `leapmux auth login` con `--device-name`. Cuando dos máquinas tienen el mismo nombre, las fechas permiten distinguirlas.

- **Revoke** revoca el acceso desde una sola máquina. La aplicación sigue funcionando en sus demás máquinas.
- **Disconnect** revoca el acceso de la aplicación desde todas las máquinas.

Un cuadro de diálogo le pregunta si está seguro, y después el acceso termina de inmediato. LeapMux no le pide aquí su contraseña. `leapmux auth credentials` muestra la misma lista en una terminal.

Si perdió un dispositivo, esto no basta, porque la sesión del navegador de ese dispositivo [permanece abierta](#sign-out-another-device). La página [Revocar el acceso](/docs/security/end-access/) contiene los pasos para un dispositivo robado.

### Registrar su propia aplicación {#register-your-own-app}

Se registra una aplicación cuando se escribe un programa que pide a los usuarios acceso a sus cuentas de LeapMux. Un script propio no necesita ningún registro: use el comando `leapmux`.

{{< screenshot src="preferences-apps" alt="La categoría Apps de Preferences con una lista vacía de aplicaciones conectadas y, en App registrations, tres aplicaciones integradas con sus permisos" caption="Preferences → Apps, tal como la ve un administrador." >}}

1. Abra **Preferences → Apps**.
2. En **App registrations**, haga clic en **Register an App**.
3. Escriba un nombre y las direcciones exactas a las que puede volver la aplicación, y seleccione los permisos que puede pedir. Cuando un permiso incluye otro, el formulario selecciona ambos.
4. Seleccione el tipo de la aplicación. **Public** es para un programa que instalan los usuarios. **Confidential** es para un servidor que puede guardar un secreto.
5. Haga clic en **Register**. En el caso de una aplicación Confidential, copie el secreto ahora. El Hub no puede volver a mostrarlo.

Solo usted puede ver y usar la aplicación. Un administrador puede registrar una aplicación para todos los usuarios del Hub.

Puede editar los permisos más tarde. LeapMux revoca de inmediato un permiso eliminado, y vuelve a preguntar a cada usuario antes de conceder uno nuevo. **Retire** retira la aplicación y revoca todo el acceso que tiene.

La página [Crear una aplicación basada en LeapMux](/docs/guides/build-an-app/) continúa con la primera llamada al Hub.

## Páginas relacionadas {#related}

- [Usar la línea de comandos](/docs/cli/cli-guide/) explica cómo iniciar sesión desde una terminal.
- [Inicio de sesión y elevación de privilegios](/docs/security/authentication/) explica cuánto dura una sesión.
- [Autorización de aplicaciones](/docs/self-hosting/app-authorization/) explica a los administradores las reglas para las aplicaciones.
