---
title: "Crear una aplicación basada en LeapMux"
description: "Registre una aplicación, obtenga un token con el permiso de un usuario y haga su primera llamada a un Hub con curl. Vea también qué funciona por HTTPS y qué no."
type: docs
weight: 8
source_blob: a616653965c2113bfdae0564d8ca0728180a3639
---

Esta guía le lleva desde cero hasta una llamada que funciona: una aplicación que muestra los espacios de trabajo de un usuario. Usa solo `curl` y `openssl`, de modo que puede ver cada solicitud.

No necesita una aplicación para un script propio. En ese caso, use el [comando `leapmux`](/docs/cli/cli-guide/). Necesita una aplicación cuando otros usuarios permiten que su programa use sus cuentas de LeapMux.

LeapMux todavía no tiene ninguna versión estable. Una versión nueva puede cambiar las llamadas de esta página.

## Antes de empezar {#before-you-start}

- Un Hub que pueda abrir en un navegador. Puede ser su propio equipo: ejecute `leapmux up` y use `http://localhost:4327` como dirección. LeapMux Desktop en modo Solo no tiene una dirección de este tipo de forma predeterminada.
- Una cuenta en ese Hub.
- Un shell con `curl` y `openssl`.

## 1. Registrar la aplicación {#1-register-the-app}

1. En LeapMux, abra **Preferences → Apps** y haga clic en **Register an App**.
2. Escriba un nombre, como `My first app`.
3. En el campo de las direcciones de redirección, escriba `http://127.0.0.1/callback`. Omita el puerto: para `127.0.0.1` y `localhost`, LeapMux acepta cualquier puerto, de modo que su aplicación puede usar uno libre cada vez que se inicia. Para cualquier otro host, la dirección debe coincidir exactamente, incluido el puerto.
4. Conserve el tipo **Public** y seleccione los permisos `workspace:read` y `worker:read`.
5. Haga clic en **Register** y confirme su identidad si LeapMux se lo pide.

La aplicación aparece en la lista. Debajo de su nombre se muestra el ID de cliente, una cadena larga de letras y dígitos. Cópielo.

## 2. Solicitar permiso {#2-ask-for-permission}

Sustituya los dos primeros valores y ejecute esto en su shell:

```bash
HUB=https://hub.example.com
CLIENT_ID=<your-client-id>

REDIRECT=http://127.0.0.1:8976/callback
VERIFIER=$(openssl rand -hex 32)
CHALLENGE=$(printf '%s' "$VERIFIER" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')
STATE=$(openssl rand -hex 16)

echo "$HUB/oauth/authorize?response_type=code&client_id=$CLIENT_ID&redirect_uri=$REDIRECT&state=$STATE&code_challenge=$CHALLENGE&code_challenge_method=S256"
```

1. Abra en su navegador la dirección que se muestra. Es posible que LeapMux le pida primero que inicie sesión o que confirme su identidad. Después, muestra el nombre de su aplicación y marca los dos permisos.
2. Haga clic en **Allow**.
3. El navegador muestra ahora un error, porque ningún programa escucha en el puerto 8976. Es lo esperado. Una aplicación real escucha en ese puerto. Observe la barra de direcciones:

   ```text
   http://127.0.0.1:8976/callback?code=2gNL67mf...&state=9f1c...
   ```

4. Copie el texto situado entre `code=` y `&state`. Dispone de {{< duration authorization-code-ttl >}} para el paso siguiente.

Una aplicación real comprueba además que `state` sea igual al valor que envió.

## 3. Obtener un token {#3-get-a-token}

```bash
CODE=<the-code-that-you-copied>

curl -sS "$HUB/oauth/token" \
  -d grant_type=authorization_code \
  -d client_id="$CLIENT_ID" \
  -d code="$CODE" \
  -d code_verifier="$VERIFIER" \
  -d redirect_uri="$REDIRECT"
```

La respuesta está en formato JSON. Copie el valor de `access_token`. Empieza por `lmx_a` y es válido durante {{< duration access-token >}}. Con `refresh_token` se obtiene uno nuevo, como describe la sección [Renovar un token](/docs/reference/oauth-api/#refresh-a-token).

## 4. Hacer una llamada {#4-make-a-call}

```bash
TOKEN=<your-access-token>

curl -sS "$HUB/leapmux.v1.WorkspaceService/ListWorkspaces" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{}'
```

La respuesta muestra sus espacios de trabajo que no están archivados:

```json
{"workspaces":[{"id":"6Je27Zdn...","createdBy":"UB6oYRKf...","archiveState":"WORKSPACE_ARCHIVE_STATE_ACTIVE","createdAt":"2026-12-22T09:03:14.744Z"}]}
```

La respuesta no contiene ningún título, porque [solo los Workers guardan los títulos](/docs/security/trust-model/#how-leapmux-protects-workspace-titles). Un Worker los devuelve a través del canal cifrado, con el método `ListWorkspaceInfo`. El comando `leapmux workspace list` hace esto por usted cuando uno de sus Workers está en línea.

Todas las llamadas tienen esta forma ([protocolo Connect](https://connectrpc.com/docs/protocol/)):

- **Método:** siempre `POST`.
- **Ruta:** `/leapmux.v1.<Service>/<Method>`. Los archivos de [`proto/leapmux/v1`](https://github.com/leapmux/leapmux/tree/main/proto/leapmux/v1) enumeran todos los servicios, métodos y campos.
- **Cuerpo:** un objeto JSON con los campos de la solicitud. Envíe `{}` cuando no necesite ninguno. Un cuerpo vacío es un error.
- **Respuesta:** un objeto JSON con nombres como `createdAt`. Los campos vacíos no aparecen, por lo que una cuenta sin espacios de trabajo devuelve `{}`. Un número de 64 bits es una cadena.

También puede generar un cliente tipado a partir de estos archivos con una biblioteca de Connect para su lenguaje.

## Qué funciona por HTTPS {#what-works-over-https}

El Hub responde solo a las llamadas que puede gestionar por sí mismo. Los agentes, las terminales y los archivos están en un Worker, y un programa accede a ellos solo a través del canal cifrado de extremo a extremo.

| Permiso | Por HTTPS | A través del canal cifrado |
| --- | --- | --- |
| `account:read`, `account:write` | El perfil y las preferencias de la cuenta | Nada |
| `workspace:read`, `workspace:write` | Los espacios de trabajo, la disposición y qué pestañas existen | Los títulos de los espacios de trabajo, las notificaciones y el texto de estado de una pestaña |
| `worker:read` | La lista de Workers y cuáles están en línea | El nombre y el sistema de un Worker, y el propio canal |
| `worker:admin` | Las claves de registro y la eliminación de un Worker | Un nombre nuevo, un reinicio y las máquinas por SSH |
| `memory:read`, `memory:write` | Nada | La [memoria compartida](/docs/workspace/shared-memory/) y los roles |
| `automation:read`, `automation:write` | Nada | Las [automatizaciones](/docs/automations/), sus eventos y sus ejecuciones |
| `agent:*`, `artifact:*`, `browser:*`, `file:*`, `terminal:*` | Cerrar una pestaña de ese tipo, junto con `workspace:write` y `worker:read` | Todo lo demás |
| `computer:*` | Nada | Todo |
| `git:*`, `tunnel:open`, `worker:exec`, `worker:setup` | Nada | Todo |
| `admin:*` | Todo, excepto [seis acciones](/docs/security/authentication/#elevation-on-the-command-line), como la creación de una cuenta. El usuario debe ser administrador, y la mayoría de las llamadas requieren [step-up](/docs/reference/oauth-api/#step-up) (una confirmación adicional de la identidad). | |

LeapMux no tiene ninguna biblioteca de cliente para el canal cifrado. Para estas llamadas, haga que su aplicación ejecute el [comando `leapmux`](/docs/cli/cli-guide/) con el token del usuario. Ejecute este ejemplo en un shell fuera de LeapMux. La primera línea asigna a la aplicación una carpeta para sus propios ajustes y su propio inicio de sesión:

```bash
export LEAPMUX_CONTROL_CONFIG_DIR="$PWD/leapmux-app"
printf '%s' "$TOKEN" | leapmux auth login --hub "$HUB" --with-token
leapmux worker list
```

El último comando muestra los Workers del usuario. Sus nombres llegan a través del canal cifrado, y `worker:read` lo permite. Un comando como `leapmux agent list` necesita también `agent:read`. El inicio de sesión caduca con el token de acceso, así que repítalo después de cada renovación.

[`leapmux rpc`](/docs/reference/commands/auth-and-session/) llama directamente a un método de un Worker.

## Si algo sale mal {#if-something-goes-wrong}

| Respuesta | Motivo |
| --- | --- |
| `401` con `unauthenticated` | El token es incorrecto o ha caducado. Renuévelo. |
| `403` con `this app was not granted the ... permission` | El usuario no concedió este permiso, o no figura en el registro de la aplicación. Vuelva a empezar en el paso 2 con los permisos correctos. |
| `403` con `this app's authorization does not cover ...` | [Ninguna aplicación puede hacer esto.](/docs/security/authentication/#what-an-app-can-never-do) |
| `200` con una página HTML | El Hub no tiene este método. Compruebe que el nombre esté bien escrito. Para un método de un Worker, use el canal cifrado. |
| `invalid_grant` en el paso 3 | El código se generó hace más de {{< duration authorization-code-ttl >}}, ya se usó o pertenece a otro `VERIFIER`. Vuelva a empezar en el paso 2. |

## Siguientes pasos {#next-steps}

- La página [API de OAuth](/docs/reference/oauth-api/) contiene todas las solicitudes y el flujo para un equipo sin navegador.
- La página [Autorización de aplicaciones](/docs/self-hosting/app-authorization/) explica cada permiso y cómo un administrador pone su aplicación a disposición de todos los usuarios.
- La página [Esperar a agentes, terminales y eventos](/docs/cli/waits-and-events/) muestra cómo esperar a un agente con el comando `leapmux`.
