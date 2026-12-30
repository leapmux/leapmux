---
title: "Revocar el acceso"
description: "Qué hacer si roban un dispositivo con LeapMux y cómo revocar el acceso de una aplicación, un navegador, un Worker, un usuario o todas las credenciales del Hub."
type: docs
weight: 3
source_blob: e8f88c8fec1344b6b7e496a4ac219f2c1677a4d6
---

Esta página muestra qué hacer cuando roban un dispositivo y cómo revocar cualquier otro acceso a su cuenta o a un Hub.

## Robo de un dispositivo {#a-device-was-stolen}

Realice estos pasos en otro dispositivo, en este orden. Si el dispositivo robado usaba LeapMux únicamente en el modo Solo, su Hub también estaba en él, y solo el paso 6 es útil.

1. **Elimine la llave de acceso del dispositivo.** Abra **Preferences → Account**. En **Passkeys**, haga clic en **Remove** junto a la llave de acceso. Empiece por este paso, porque una llave de acceso sigue funcionando después de cambiar la contraseña. Si es su única llave de acceso y no tiene contraseña, LeapMux le pide aquí una contraseña nueva.
2. **Anule el registro del Worker del dispositivo,** si ejecutaba uno. En la sección **Workers** de la barra lateral, abra el menú de la máquina y seleccione **Deregister…**. Sin este paso, quien tenga los archivos del dispositivo todavía puede obtener credenciales que actúan en nombre de usted. Después de este paso, el dispositivo no recibe ningún cambio posterior de los títulos de sus espacios de trabajo ni de la [memoria compartida](/docs/workspace/shared-memory/). Conserva la copia que tiene. Si era su única máquina, [usted pierde ambas cosas](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles), así que la aplicación le pide una confirmación adicional.
3. **Cambie su contraseña.** En **Password**, escriba una nueva y haga clic en **Change Password**. Esto cierra todas las demás sesiones y revoca todas las credenciales de aplicación y todos los tokens de servicio, incluso los que el ladrón haya creado mientras tanto.
4. **Revise su cuenta.** Asegúrese de que la dirección de correo electrónico, las llaves de acceso y las cuentas vinculadas son suyas, de que **Sessions** muestra solo la sesión con la marca **This session** y de que conoce todas las máquinas que aparecen en **Workers**.
5. **Revise sus automatizaciones en todos los Workers.** Revise las automatizaciones de cada máquina y pause o elimine todas las que no reconozca. Una automatización sigue ejecutándose en su Worker después de que usted revoque el acceso de una aplicación o de un dispositivo.
6. **Revoque el acceso que LeapMux no controla.** El dispositivo también contenía el inicio de sesión de sus agentes de programación, sus claves SSH y sus tokens de Git. Revoque cada uno de ellos en el proveedor correspondiente y elimine de sus demás máquinas la clave SSH del dispositivo.

**Si no puede iniciar sesión,** o si LeapMux no acepta ninguna verificación de su identidad, [recupere su cuenta](/docs/preferences/account/) con el enlace **Can't sign in?** de la página de inicio de sesión. El enlace existe solo cuando el Hub puede enviar correo electrónico. Una recuperación realiza a la vez los pasos 1 y 3. Realice después el paso 2.

**Un administrador** también puede realizar los pasos 1 a 3 por usted:

```bash
leapmux admin worker list --user alice
leapmux admin worker deregister <worker>
leapmux admin user reset-password alice
```

`reset-password` pide una contraseña nueva, elimina todas las llaves de acceso y revoca todas las sesiones, las credenciales de aplicación, los tokens de servicio y los tokens de delegación del usuario. Si el dispositivo era la única máquina del usuario, añada `--remove-only-copy` a `admin worker deregister`. A partir de ese momento, el usuario ya no tiene en LeapMux ni títulos de espacios de trabajo ni memoria compartida.

El disco de un Worker robado contiene, sin cifrar, conversaciones, salida de terminales, los títulos de todos los espacios de trabajo de usted y la memoria compartida. Use el cifrado de disco del sistema operativo en cada Worker.

## Revocar un tipo de acceso {#end-one-kind-of-access}

| Qué desea revocar | En la aplicación | Con un comando |
| --- | --- | --- |
| Una aplicación en un equipo, o un token de servicio | **Preferences → Apps → Revoke** | Para el comando `leapmux`: `leapmux auth logout` en ese equipo |
| Una aplicación en todas partes | **Preferences → Apps → Disconnect** | |
| Uno de sus navegadores, o LeapMux Desktop en un equipo | **Preferences → Account → Sessions → Sign Out** | `leapmux auth revoke-session <session>` |
| Todos sus demás navegadores y aplicaciones de escritorio | **Preferences → Account → Sessions → Sign Out All Others** | |
| Todos sus navegadores y aplicaciones, excepto el navegador o la aplicación que usa ahora | **Preferences → Account → Change Password** | `leapmux auth change-password` |
| Un Worker | **Deregister…** en el menú de la máquina | `leapmux worker deregister <worker>` |
| Un navegador de otro usuario | | `leapmux admin session revoke <session>` |
| Todos los navegadores y aplicaciones de un usuario | | `leapmux admin session revoke-user <user>` |
| Todos los navegadores, aplicaciones y llaves de acceso de un usuario | | `leapmux admin user reset-password <user>` |
| Todas las credenciales del Hub | | [Rotar el pepper](/docs/security/encryption-and-data/#end-every-credential-at-once) |

La revocación es inmediata. El Hub también cierra todas las conexiones abiertas de esa credencial, por lo que una aplicación no puede seguir leyendo a través de un canal que abrió antes. Un cambio realizado con `leapmux recover` llega a un Hub en ejecución en unos segundos.

- **Una contraseña nueva** no elimina sus llaves de acceso. Tampoco revoca el acceso de un Worker, que tiene su propia credencial.
- **La eliminación de una llave de acceso** no cierra una sesión que ya se inició con ella. Ciérrela en **Sessions**.
- **El cierre de una sesión** no elimina la contraseña ni la llave de acceso con la que se inició. Quien tenga una de ellas puede volver a iniciar sesión, por lo que cerrar la sesión no basta después de un robo.

## Páginas relacionadas {#related}

- La página [Inicio de sesión y elevación de privilegios](/docs/security/authentication/) explica cada credencial y cuánto tarda en caducar por sí sola.
- La página [Cuenta y aplicaciones conectadas](/docs/preferences/account/) muestra dónde se encuentran en LeapMux las llaves de acceso, la contraseña y las aplicaciones.
- La página [Administrar un Hub en ejecución](/docs/self-hosting/admin-cli/) contiene los comandos para usuarios y tokens.
