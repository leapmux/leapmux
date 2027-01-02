---
title: "Autorización de aplicaciones"
description: "Registre un programa que solicita acceso a su Hub de LeapMux, elija qué puede solicitar, aválelo y retírelo cuando ya no confíe en él."
type: docs
weight: 10
source_blob: d44b1225168391e90b76bedfef26a345caee0c56
---

Esta página muestra a los administradores cómo registrar una aplicación para todos los usuarios del Hub, cómo limitarla y cómo retirarla. Una aplicación es un programa que usa la cuenta de un usuario después de que ese usuario lo permita. El comando `leapmux` y LeapMux Desktop también funcionan así.

- Para permitir o desconectar una aplicación en su propia cuenta, consulte [Cuenta y aplicaciones conectadas](/docs/preferences/account/#connected-apps).
- Para desarrollar una aplicación, consulte [Crear una aplicación basada en LeapMux](/docs/guides/build-an-app/).
- Para que los usuarios inicien sesión con GitHub o con una cuenta de empresa, consulte [Proveedores de inicio de sesión](/docs/self-hosting/sign-in-providers/).

## Quién puede registrar una aplicación {#who-can-register-an-app}

| Registro | Quién puede crearlo | Quién puede ver y permitir la aplicación |
| --- | --- | --- |
| Privado | Cualquier usuario, en **Preferences → Apps** | Solo el usuario que la registró |
| Para todo el Hub | Los administradores, en **Preferences → Administration → Hub-Wide Apps** | Todos los usuarios del Hub |

Para los demás usuarios, una aplicación privada no existe. El Hub no la incluye en ninguna lista, y un enlace a ella muestra el mismo mensaje que una aplicación desconocida.

## Registrar una aplicación para todos los usuarios {#register-an-app-for-everybody}

1. Abra **Preferences → Administration → Hub-Wide Apps** y haga clic en **Register a Hub-Wide App**.
2. Escriba el nombre que verán los usuarios cuando la aplicación solicite acceso.
3. Escriba las direcciones de redirección, una en cada línea. El Hub devuelve a los usuarios solo a estas direcciones. La página [API de OAuth](/docs/reference/oauth-api/#redirect-addresses) contiene las reglas.
4. Seleccione el tipo. **Public** es para un programa que instalan los usuarios. **Confidential** es para un servidor capaz de guardar un secreto.
5. Seleccione los permisos que la aplicación puede solicitar. Cuando un permiso incluye otro, el formulario también selecciona y bloquea ese otro permiso. Para quitarlo, desmarque primero el permiso que lo incluye.
6. Haga clic en **Register**. En el caso de una aplicación Confidential, copie el secreto en ese momento y haga clic en **Done**. El Hub no puede volver a mostrar el secreto.

La aplicación aparece en la lista con su ID de cliente. Entregue este ID al desarrollador. Para modificar la aplicación más adelante, haga clic en **Edit** junto a ella.

La misma operación con un comando:

```bash
leapmux admin app register "Release board" \
  --redirect-uri https://board.example.com/callback \
  --scope "workspace:read worker:read" \
  --type confidential
```

{{< screenshot src="preferences-apps" alt="La categoría Apps de Preferences: una lista vacía de aplicaciones conectadas y, bajo App registrations, tres aplicaciones integradas. Cada aplicación muestra sus distintivos, su ID de cliente, sus permisos y sus botones." caption="Cada registro muestra sus permisos y si un administrador avala la aplicación." >}}

## Permisos {#permissions}

Un permiso forma parte del registro de la aplicación y del consentimiento de cada usuario. El registro es el límite superior. El usuario ve los permisos que solicita la aplicación y permite todos o ninguno.

- **Un permiso nunca añade un derecho.** Una aplicación puede hacer solo lo que puede hacer el usuario que la permite.
- **Un límite más estricto se aplica de inmediato.** Cuando quita un permiso de un registro, todas las credenciales existentes lo pierden en la siguiente solicitud. Cuando vuelve a añadirlo, las credenciales que lo tenían lo recuperan.
- **Los permisos que empiezan por `admin:` requieren un administrador** en ambos lados: uno que registre la aplicación y uno que la permita.
- **Hay acciones que una aplicación no puede realizar con ningún permiso.** La sección [Qué no puede hacer nunca una aplicación](/docs/security/authentication/#what-an-app-can-never-do) las enumera.

Esta tabla muestra el texto que lee un usuario cuando la aplicación solicita acceso, con la traducción entre paréntesis. La mayoría de estos permisos actúan sobre un Worker, a través del canal cifrado. La página [Crear una aplicación basada en LeapMux](/docs/guides/build-an-app/#what-works-over-https) indica cuáles puede usar una aplicación con una solicitud HTTPS normal.

| Permiso | Texto de la página de consentimiento | Incluye |
| --- | --- | --- |
| `account:read` | Read your profile: your username, your email address and whether you are an administrator. (Leer su perfil: su nombre de usuario, su dirección de correo electrónico y si es administrador.) | |
| `account:write` | Change your profile and your account settings, including your password. (Modificar su perfil y los ajustes de su cuenta, incluida su contraseña.) | `account:read` |
| `workspace:read` | Read your workspaces, your tabs and your layout. (Leer sus espacios de trabajo, sus pestañas y su disposición.) | `worker:read` |
| `workspace:write` | Create, rename, move and close your workspaces and tabs. Closing a tab stops its agent or terminal. (Crear, renombrar, mover y cerrar sus espacios de trabajo y pestañas. Al cerrar una pestaña, se detiene su agente o su terminal.) | `workspace:read` |
| `worker:read` | List your workers with their system information and their SSH machines, and connect to one. (Enumerar sus Workers, con la información del sistema y las máquinas SSH de cada uno, y conectarse a uno.) | |
| `worker:admin` | Rename and deregister your workers, and manage the keys that let a machine join. (Renombrar sus Workers y anular su registro, y administrar las claves que permiten que una máquina se una.) | `worker:read` |
| `worker:setup` | Inspect and update command-line tools, shell startup files and agent skills on your workers. (Inspeccionar y actualizar las herramientas de línea de comandos, los archivos de inicio del shell y las skills de los agentes en sus Workers.) | `worker:read` |
| `worker:exec` | Run arbitrary commands on your machines without opening a terminal. (Ejecutar comandos arbitrarios en sus máquinas sin abrir una terminal.) | `worker:read` |
| `agent:read` | Read your coding-agent sessions, including every message in them. (Leer las sesiones de sus agentes de programación, incluidos todos sus mensajes.) | `worker:read` |
| `agent:write` | Send prompts to your coding agents and answer their permission requests. (Enviar prompts a sus agentes de programación y responder a sus solicitudes de permiso.) | `agent:read` |
| `memory:read` | Read the shared memory of your agents, including its instructions and roles. (Leer la memoria compartida de sus agentes, incluidos sus instrucciones y roles.) | `worker:read` |
| `memory:write` | Change the shared memory of your agents, including the instructions that every agent follows on all your machines. (Modificar la memoria compartida de sus agentes, incluidas las instrucciones que siguen todos los agentes en todas sus máquinas.) | `memory:read` |
| `automation:read` | Read your Automations, their events and their runs. (Leer sus automatizaciones, sus eventos y sus ejecuciones.) | `worker:read` |
| `automation:write` | Create and change Automations. They start agents and run commands on your machines later, also when this app is not connected. (Crear y modificar automatizaciones. Estas inician agentes y ejecutan comandos en sus máquinas más adelante, también cuando esta aplicación no está conectada.) | `automation:read`, `worker:exec` |
| `automation:fire` | Start your automations through their Doorbell endpoints. (Iniciar sus automatizaciones mediante sus endpoints Doorbell.) | |
| `automation:deposit` | Send sealed events to your automations. (Enviar eventos sellados a sus automatizaciones.) | |
| `artifact:read` | Read your saved artifacts and their revision history. (Leer sus artefactos guardados y su historial de revisiones.) | `worker:read` |
| `artifact:write` | Publish, revise, link, hide, or restore your saved artifacts, and open or close artifact viewer tabs. (Publicar, modificar, vincular, ocultar o restaurar sus artefactos guardados, y abrir o cerrar las pestañas que los muestran.) | `artifact:read` |
| `terminal:read` | Read the output of your terminal sessions. (Leer la salida de sus sesiones de terminal.) | `worker:read` |
| `terminal:write` | Open and control your terminal sessions, including running arbitrary commands. (Abrir y controlar sus sesiones de terminal, incluida la ejecución de comandos arbitrarios.) | `terminal:read`, `worker:exec` |
| `file:read` | Browse and read files on your machines. (Explorar y leer archivos en sus máquinas.) | `worker:read` |
| `file:write` | Create and replace files on your machines. (Crear y reemplazar archivos en sus máquinas.) | `file:read` |
| `git:read` | Read the git state of your repositories: status, branches, diffs and history. (Leer el estado de Git de sus repositorios: estado, ramas, diffs e historial.) | `worker:read` |
| `git:write` | Commit, push, and create or delete branches in your repositories. (Confirmar cambios, enviarlos al repositorio remoto y crear o eliminar ramas en sus repositorios.) | `git:read` |
| `tunnel:open` | Open network connections from inside your private network to any address it can reach. (Abrir conexiones de red desde el interior de su red privada hacia cualquier dirección accesible desde ella.) | `worker:read` |
| `browser:read` | See the pages in your browser tabs, including their text, screenshots, console messages and network requests. (Ver las páginas de sus pestañas de navegador, incluidos su texto, capturas de pantalla, mensajes de la consola y solicitudes de red.) | `worker:read` |
| `browser:write` | Take control of your browser tabs, open pages, click, type, upload files and run scripts in them. (Tomar el control de sus pestañas de navegador, abrir páginas, hacer clic, escribir, subir archivos y ejecutar scripts en ellas.) | `browser:read` |
| `computer:read` | See your desktop screens, window and accessibility metadata, recordings, and Computer Use audit logs on opted-in Workers. (Ver las pantallas de su escritorio, los metadatos de ventanas y de accesibilidad, las grabaciones y los logs de auditoría de Computer Use en los Workers que habilitaron esta función.) | `worker:read` |
| `computer:write` | Click and type, start programs, and control applications on opted-in Workers. (Hacer clic, escribir, iniciar programas y controlar aplicaciones en los Workers que habilitaron esta función.) | `computer:read` |
| `computer:admin` | Change Computer Use policy settings, such as mode restrictions and the stop shortcut, within your local opt-in limit. (Cambiar los ajustes de la política de Computer Use, como las restricciones de modo y el atajo de detención, dentro de su límite local habilitado.) | `computer:write` |
| `admin:read` | Read this hub's administration: every account, setting, worker and credential. (Leer los datos de administración de este Hub: todas las cuentas, ajustes, Workers y credenciales.) | |
| `admin:users` | Administer every account on this hub, including resetting passwords. (Administrar todas las cuentas de este Hub, incluido el restablecimiento de contraseñas.) | `admin:read` |
| `admin:settings` | Change this hub's settings, including its security policy and its sign-in providers. (Cambiar los ajustes de este Hub, incluidos su política de seguridad y sus proveedores de inicio de sesión.) | `admin:read` |
| `admin:workers` | Administer every worker on this hub. (Administrar todos los Workers de este Hub.) | `admin:read` |
| `admin:apps` | Register, edit, vouch, retire and delete the hub's app registrations. (Registrar, editar, avalar, retirar y eliminar los registros de aplicaciones del Hub.) | `admin:read` |

`worker:exec`, `terminal:write`, `agent:write`, `automation:write`, `file:write`, `browser:write`, `computer:write`, `computer:admin` y `worker:setup` permiten que una aplicación actúe en una máquina con los derechos de la cuenta del Worker. `file:write` es uno de estos permisos, porque una aplicación puede escribir un archivo que ejecuta el shell de usted. `automation:write` también puede iniciar agentes y ejecutar comandos después de que la aplicación se desconecte. `computer:read`, `computer:write` y `computer:admin` nunca se incluyen en el conjunto predeterminado de permisos y requieren una habilitación local explícita en la máquina del Worker. Para una aplicación que solo ejecuta comandos, elija `worker:exec`, porque no da acceso a las terminales. `memory:write` no ejecuta nada por sí mismo, pero los agentes de usted siguen las instrucciones que escribe una aplicación con este permiso.

Dos acciones en una [pestaña de navegador](/docs/cli/agent-browser/) requieren un segundo permiso: `file:read` para subir un archivo del Worker, y `tunnel:open` para usar la red de otro Worker.

## Avalar una aplicación {#vouch-for-an-app}

{{< screenshot src="oauth-consent" alt="La página Authorize an unverified app? de una aplicación con el nombre Deploy Bot. Muestra una advertencia roja, la cuenta, la dirección a la que vuelve la aplicación y una lista de permisos con marcas de verificación. Los botones son Deny y Allow." caption="Lo que ve un usuario cuando nadie ha avalado la aplicación." >}}

Todo registro nuevo está sin verificar. Mientras no se verifique, la página de consentimiento muestra una advertencia y no muestra el icono de la aplicación. Cuando sepa quién gestiona la aplicación y qué hace, haga clic en **Vouch** junto a ella, o ejecute:

```bash
leapmux admin app verify <client-id>
```

La advertencia desaparece, y la lista de aplicaciones muestra quién avaló la aplicación. Para retirar el aval, haga clic en **Withdraw Vouch** o ejecute `leapmux admin app unverify <client-id>`.

## Permitir que una aplicación solicite elevación de privilegios {#let-an-app-ask-for-elevation}

Una acción sensible requiere [elevación de privilegios](/docs/security/authentication/#why-leapmux-asks-for-your-password-again): el usuario vuelve a demostrar su identidad en un navegador. De forma predeterminada, una aplicación nueva no puede solicitarla. Si una aplicación de confianza la necesita, haga clic en **Allow Step-Up** o ejecute:

```bash
leapmux admin app allow-elevation <client-id>
```

{{< callout type="warning" >}}
Después de que un usuario confirme, la aplicación puede usar todos sus permisos para acciones sensibles durante {{< duration elevation-window >}}. Cada uso prolonga el tiempo, hasta un total de {{< duration elevation-cap >}}. Junto con `account:write`, esto incluye el cambio de la contraseña.
{{< /callout >}}

**Refuse Step-Up**, o `leapmux admin app deny-elevation <client-id>`, revierte esta autorización. También pone fin a una elevación en curso con la siguiente solicitud de la aplicación.

## Retirar o eliminar una aplicación {#end-an-app}

- **Retire** pone fin al registro y a todas sus credenciales, para todos los usuarios del Hub. Úselo cuando ya no confíe en una aplicación. No requiere elevación, por lo que puede hacerlo de inmediato.

  ```bash
  leapmux admin app revoke <client-id>
  ```

- **Delete** elimina un registro por completo. Está disponible solo como comando, y solo para una aplicación que nunca obtuvo una credencial:

  ```bash
  leapmux admin app delete <client-id>
  ```

No puede retirar, eliminar ni editar las tres aplicaciones integradas: el comando `leapmux`, LeapMux Desktop y la aplicación que contiene los tokens de `leapmux admin api-token issue`. Lo único que puede cambiar es si pueden solicitar elevación.

## Permitir que las aplicaciones se registren solas {#let-apps-register-themselves}

Algunos programas se registran por sí mismos en el Hub (RFC 7591). Esta función está desactivada, porque, de lo contrario, cualquiera que pueda acceder al Hub podría crear una aplicación con un nombre de apariencia fiable. Si la necesita, actívela:

```bash
leapmux admin settings set open_app_registration true
```

Una aplicación que se registra por sí misma es visible para todos los usuarios. Empieza sin verificar, no puede solicitar un permiso `admin:` y no puede solicitar elevación hasta que un administrador lo permita.

## Modo Solo {#solo-mode}

En modo Solo, una aplicación también recibe solo los permisos que usted permite. Sin embargo, un programa que se ejecuta con su cuenta del sistema operativo en el mismo equipo no necesita ningún permiso. Tiene [acceso completo](/docs/security/trust-model/#solo-mode).

## Páginas relacionadas {#related}

- [API de OAuth](/docs/reference/oauth-api/) especifica las solicitudes y las respuestas.
- La página [Inicio de sesión y elevación de privilegios](/docs/security/authentication/) explica las duraciones, y la página [Revocar el acceso](/docs/security/end-access/) muestra cómo poner fin al acceso.
- [`leapmux admin app`](/docs/reference/commands/admin/#leapmux-admin-app-register) enumera todas las opciones.
