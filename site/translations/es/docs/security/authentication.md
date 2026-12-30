---
title: "Inicio de sesión y elevación de privilegios"
description: "Quién puede iniciar sesión en un Hub de LeapMux, por qué vuelve a pedirle la contraseña, qué credenciales pueden actuar en su nombre y cuánto dura cada una."
type: docs
weight: 2
source_blob: 15b66a04c1edbcd1b31623d9c00368a50625f69c
---

Esta página responde a tres preguntas: quién puede iniciar sesión, por qué LeapMux vuelve a pedirle la contraseña en ocasiones, y qué puede actuar en su nombre y durante cuánto tiempo.

¿Ha sufrido el robo de un dispositivo? Vaya a [Revocar el acceso](/docs/security/end-access/).

## Quién puede iniciar sesión {#who-can-sign-in}

| Cómo se ejecuta LeapMux | Quién tiene acceso |
| --- | --- |
| Modo Solo | Una única cuenta con el nombre `solo`. Los programas de su cuenta del sistema operativo no necesitan iniciar sesión. Un navegador web necesita la contraseña. Consulte [Modo Solo](/docs/security/trust-model/#solo-mode). |
| Un Hub para varias personas | Todos los usuarios que tienen una cuenta. |

En un Hub nuevo, el primer visitante crea la primera cuenta, y esta cuenta es la del administrador. Por eso, [cree el administrador](/docs/self-hosting/recover/#create-the-first-administrator) antes de que otras personas puedan acceder al Hub. Después, el registro de usuarios queda cerrado. Un administrador [crea cada cuenta](/docs/self-hosting/admin-cli/#create-an-account) o abre el registro de usuarios para todo el mundo.

Un usuario inicia sesión con uno de estos métodos:

- **Una contraseña:** de 8 a 128 caracteres ASCII imprimibles.
- **Una llave de acceso:** Funciona en un navegador web, en la dirección indicada en `public_url`. Esa dirección necesita un nombre de dominio y HTTPS. Un Hub sin `public_url` acepta llaves de acceso solo en `http://localhost`. Las llaves de acceso no funcionan en LeapMux Desktop ni en el modo Solo.
- **Un proveedor de inicio de sesión,** como GitHub o la cuenta de su empresa. Un administrador [añade el proveedor](/docs/self-hosting/sign-in-providers/).

Cuando el Hub puede enviar correo electrónico, un usuario nuevo debe confirmar su dirección de correo electrónico antes de que la cuenta funcione. Los administradores están exentos.

Una sesión termina cuando nadie la usa durante 7 días. El ajuste `session_duration_seconds` cambia este plazo.

## Por qué LeapMux vuelve a pedirle la contraseña {#why-leapmux-asks-for-your-password-again}

LeapMux le pide que demuestre de nuevo su identidad antes de una acción sensible, aunque ya haya iniciado sesión. Esto es la **elevación de privilegios**. Limita lo que otra persona puede hacer con el navegador que usted dejó abierto o con una copia de su cookie de sesión. Sin una verificación, esa persona no puede cambiarle la contraseña ni administrar el Hub, pero sí puede usar sus agentes, terminales y archivos.

Una verificación es válida durante **{{< duration elevation-window >}}**. Cada acción sensible amplía el plazo, pero nunca más allá de {{< duration elevation-cap >}} después de la verificación. Un inicio de sesión con contraseña o con llave de acceso cuenta como verificación durante {{< duration fresh-authentication-window >}}.

{{< screenshot src="preferences-admin" alt="La página Network Access, dentro de Administration en Preferences. Un aviso en la parte superior indica que la sesión está verificada hasta una hora determinada y tiene un botón End Now." caption="Haga clic en End Now cuando deje un equipo compartido." >}}

### Qué requiere elevación {#what-needs-elevation}

- Cambiar o establecer una contraseña, cambiar la dirección de correo electrónico y desvincular un proveedor de inicio de sesión
- Añadir una llave de acceso, cambiarle el nombre y eliminarla
- Permitir que una aplicación use su cuenta
- Registrar un Worker: aprobar su código, crear una clave de registro, conectar una máquina SSH por primera vez o activar **Run local Worker on this device**
- Registrar una aplicación, editarla, avalarla y cambiar si puede solicitar la elevación
- La administración del Hub, incluso solo para consultarla

Algunas acciones solo quitan el acceso. No requieren elevación, porque usted debe poder realizarlas con rapidez: **Revoke**, **Disconnect** y **Retire** para una aplicación, **Sign Out** para una sesión, **Deny** para el código de un Worker nuevo y **Deregister…** para un Worker.

### Cómo demostrar su identidad {#how-you-prove-your-identity}

| Su cuenta tiene | Usted demuestra su identidad con |
| --- | --- |
| Una contraseña | La contraseña |
| Una llave de acceso | La llave de acceso |
| Solo un proveedor de inicio de sesión vinculado | Un nuevo inicio de sesión en ese proveedor |
| Nada de lo anterior | No es posible. En un plazo de {{< duration fresh-authentication-window >}} después de iniciar sesión, puede añadir una primera contraseña o llave de acceso si su dirección de correo electrónico está verificada. |

En el modo Distributed, LeapMux Desktop abre su navegador web para esta verificación.

Un proveedor de inicio de sesión ofrece una verificación débil. Demuestra solo que su navegador mantiene la sesión iniciada en ese proveedor. A GitHub, por ejemplo, no se le puede indicar que vuelva a pedir la contraseña. Añada una contraseña o una llave de acceso para disponer de una segunda comprobación real.

### Elevación en la línea de comandos {#elevation-on-the-command-line}

Un comando nunca le pide la contraseña en la terminal. Cuando requiere elevación, abre su navegador, o bien muestra una dirección y un código corto que usted introduce en cualquier navegador. Después de que usted confirme allí, el comando continúa.

- **Una credencial no puede confirmarse a sí misma.** Solo un navegador con la sesión iniciada puede confirmar. Por lo tanto, quien robe el archivo de credenciales no puede iniciar una nueva elevación, pero sí puede usar una que todavía sea válida.
- **Un script no tiene a nadie que confirme.** Un comando que requiere elevación falla de inmediato cuando se ejecuta sin una terminal. Planifique los trabajos automatizados de modo que no requieran elevación.
- **Una pestaña de LeapMux nunca obtiene la elevación.** La credencial de un agente o de una terminal no se puede elevar.

Seis comandos de administrador aceptan solo una sesión del navegador o un inicio de sesión con `leapmux auth login`, porque crean cuentas o permiten tomar el control de ellas:

- `admin user create`, `reset-password`, `grant-admin` y `revoke-admin`
- `admin user update` con `--email` o `--email-verified`
- `admin api-token issue`, porque un token de una cuenta actúa en nombre de su propietario

En estos comandos, el Hub rechaza los tokens de servicio y las demás aplicaciones, incluso con elevación.

## Qué puede actuar en su nombre y durante cuánto tiempo {#what-can-act-as-you-and-for-how-long}

| Credencial | Quién la tiene | A qué da acceso | Cuánto dura |
| --- | --- | --- | --- |
| Sesión | Su navegador o LeapMux Desktop. [**Sessions**](/docs/preferences/account/#sign-out-another-device) muestra cada una. | Todo lo que hay en su cuenta | 7 días sin uso |
| Credencial de aplicación | El comando `leapmux` después de iniciar sesión, o una [aplicación conectada](/docs/preferences/account/#connected-apps) | Los [permisos](/docs/self-hosting/app-authorization/) que usted concedió | {{< duration refresh-token digits >}} sin uso y, como máximo, {{< duration absolute-cap digits >}} |
| Token de servicio | Un script. Un administrador [lo emite](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script) | Los permisos que eligió el administrador | El tiempo indicado en `--ttl`, como máximo {{< duration absolute-cap digits >}}. Una contraseña nueva de la cuenta lo invalida antes. |
| Token de delegación | Un Worker, para el comando `leapmux` en sus pestañas de agente y de terminal | [Todos los Workers y espacios de trabajo del propietario](/docs/security/trust-model/#what-an-agent-can-reach), sin la administración | {{< duration access-token digits >}}. El Worker lo renueva mientras una de estas pestañas está abierta. |
| Credencial de Worker | Un Worker, en `credentials.json` | La conexión de ese Worker y nuevos tokens de delegación para su propietario | Hasta que usted anule el registro del Worker |

Una credencial de aplicación tiene dos secretos. El token de acceso funciona durante {{< duration access-token >}}. El token de actualización permite obtener uno nuevo. Si alguien usa un token de actualización antiguo más de 60 segundos después de su reemplazo, el Hub lo considera un robo y revoca la credencial.

Algunos secretos son válidos solo durante poco tiempo:

- **El código de autorización** de una aplicación funciona durante {{< duration authorization-code-ttl >}}.
- **Un código de dispositivo** funciona durante {{< duration device-code-ttl >}}.
- **El código de un Worker nuevo** funciona durante {{< duration registration-code-ttl >}}. No da ningún acceso hasta que usted lo apruebe.
- **La clave de registro** de un Worker funciona durante {{< duration registration-key-ttl >}}.

### Qué no puede hacer nunca una aplicación {#what-an-app-can-never-do}

Una aplicación recibe una parte de los derechos que tiene usted. Nunca recibe un derecho que usted no tenga. Ningún permiso para su cuenta permite que una aplicación realice estas acciones:

- Añadir o eliminar una llave de acceso
- Cambiar su dirección de correo electrónico
- Desvincular un proveedor de inicio de sesión
- Revocar el acceso de otra aplicación
- Ver sus sesiones o cerrar una de ellas. El comando `leapmux` es la excepción: después de `leapmux auth login`, puede hacer ambas cosas.

Una aplicación con un permiso `admin:` actúa en nombre de un administrador, por lo que puede hacer más cosas en el Hub. Por ejemplo, puede retirar otras aplicaciones, eliminar cuentas o quitar un proveedor de inicio de sesión.

Su contraseña no figura en esta lista. Una aplicación con el permiso `account:write` puede cambiarla si su registro permite la elevación y usted confirma en el navegador. Cuando usted revoca el acceso de la aplicación, la contraseña nueva se mantiene. Conceda `account:write` y la elevación a la vez solo a una aplicación a la que confiaría toda su cuenta.

Los permisos `memory:write` y `automation:write` exigen la misma precaución. Una aplicación con `memory:write` puede escribir las [instrucciones](/docs/workspace/shared-memory/) que siguen los agentes de usted en todas las máquinas, y una aplicación con `automation:write` puede programar [automatizaciones](/docs/automations/) que ejecutan comandos e inician agentes incluso después de que la aplicación se desconecte.

Los endpoints de entrada de webhooks de automatización aceptan solo tokens Bearer de OAuth con `automation:fire` (para endpoints Doorbell) o `automation:deposit` (para endpoints Sealed Mailbox) y rechazan siempre las cookies de sesión del navegador. Administrar las suscripciones de Web Push y los canales de mensajería en un Worker requiere una sesión directa del propietario con `worker:admin`; los agentes dentro de las pestañas no pueden crear, modificar ni eliminar canales de notificación.

Cuando el Hub puede enviar correo electrónico y su dirección está verificada, el Hub le escribe cada vez que una aplicación obtiene una credencial para su cuenta y cada vez que se registra un Worker. Un Worker conserva su acceso cuando usted cambia la contraseña, así que [anule el registro](/docs/machines/workers/#remove-a-machine) de los Workers que no reconozca.

## Protección contra los intentos de adivinar credenciales {#protection-against-guessing}

- **Límites de frecuencia:** El Hub limita las contraseñas incorrectas, los captchas rechazados por reCAPTCHA v3 o Turnstile, las verificaciones de identidad fallidas, los cambios de la dirección de correo electrónico, los códigos incorrectos de Workers nuevos y las solicitudes sin inicio de sesión. Algunos límites se aplican por dirección IP. En IPv6, un límite cuenta cada red /64 como una sola dirección. Detrás de un proxy inverso, configure `trusted_proxy_ranges`. De lo contrario, el Hub ve una sola dirección para todos los usuarios, y las contraseñas incorrectas de una persona pueden bloquear el acceso de todos.
- **Nombres de usuario y direcciones de correo electrónico:** Un inicio de sesión rechazado tarda lo mismo, exista o no el nombre de usuario. Cuando el Hub puede enviar correo electrónico, el registro de un usuario con una dirección que ya tiene una cuenta da la misma respuesta que con una dirección nueva, y el Hub escribe al propietario de la dirección. Sin embargo, el registro de usuarios sí indica si un nombre de usuario ya está en uso.
- **Llaves de acceso:** Un inicio de sesión con una llave de acceso no pide ningún nombre de usuario, por lo que un desconocido no puede usarlo para averiguar qué cuentas tienen una llave de acceso. El Hub rechaza con el mismo mensaje una llave de acceso desconocida, una llave de acceso eliminada y la llave de acceso de una cuenta eliminada. El motivo figura en el log del Hub.
- **Captcha:** Un captcha protege el inicio de sesión, el registro de usuarios y la recuperación de cuentas. El captcha integrado necesita HTTPS, así que establezca `public_url` en la dirección HTTPS. Sin ese ajuste, el Hub acepta un inicio de sesión sin captcha y escribe una advertencia en su log.

La página [Referencia de configuración](/docs/self-hosting/configuration-reference/#rate-limits) contiene los valores y las reglas exactas.

## Lista de comprobación para administradores {#checklist-for-administrators}

1. Ofrezca el acceso al Hub mediante HTTPS y configure `public_url`, `secure_cookies` y `trusted_proxy_ranges`. Consulte [Proxy inverso](/docs/self-hosting/reverse-proxy/).
2. Cree el administrador antes de que otras personas puedan acceder al Hub.
3. Haga una copia de seguridad conjunta de la base de datos y de `encryption.key`, y guarde esa copia cifrada. Consulte [Actualizar, hacer copias de seguridad y desinstalar](/docs/self-hosting/upgrade-backup-remove/).
4. No guarde un inicio de sesión con permisos `admin:` en una cuenta del sistema operativo que también ejecute agentes.
5. Trate una clave de registro y el archivo `credentials.json` de un Worker como si fueran contraseñas.
6. Ejecute cada Worker con una cuenta que no sea `root` y que no pueda usar `sudo` sin contraseña. Consulte [A qué puede acceder un agente](/docs/security/trust-model/#what-an-agent-can-reach).
7. Muestre a sus usuarios cómo [comprobar una clave de Worker que ha cambiado](/docs/machines/workers/).
8. Cuando una persona se marche, ejecute `leapmux admin user delete <user>`. Este comando revoca todas las credenciales del usuario, anula el registro de todos sus Workers y elimina los espacios de trabajo.

## Páginas relacionadas {#related}

- La página [Revocar el acceso](/docs/security/end-access/) muestra cómo revocar cada tipo de acceso y qué hacer después de un robo.
- La página [Cuenta y aplicaciones conectadas](/docs/preferences/account/) muestra cada paso en la aplicación: llaves de acceso, recuperación y permisos de las aplicaciones.
- La página [Modelo de confianza](/docs/security/trust-model/) indica qué puede ver el Hub y qué no protege el cifrado.
- La página [Administrar un Hub en ejecución](/docs/self-hosting/admin-cli/) contiene los comandos para cuentas y tokens.
