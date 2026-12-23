---
title: "API de OAuth"
description: "Cada solicitud OAuth 2.1 que acepta un Hub: código de autorización con PKCE, autorización de dispositivo, renovación, revocación, step-up y códigos de error."
type: docs
weight: 4
llms_full: false
source_blob: 1d660e99497ecfb46e9727913a21f2fab4630803
---

Esta página especifica cómo un programa obtiene y renueva el acceso a una cuenta de un Hub de LeapMux, y cómo le pone fin. Para escribir su primera aplicación, empiece por [Crear una aplicación basada en LeapMux](/docs/guides/build-an-app/). Si es administrador, encontrará las reglas para las aplicaciones en [Autorización de aplicaciones](/docs/self-hosting/app-authorization/).

El Hub es un servidor de autorización de OAuth 2.1. Implementa PKCE (RFC 7636), aplicaciones nativas (RFC 8252), autorización de dispositivo (RFC 8628), revocación (RFC 7009), registro dinámico (RFC 7591) y los documentos de metadatos de RFC 8414 y RFC 9728.

Los ejemplos usan el Hub `https://hub.example.com`.

## Elegir un flujo {#choose-a-flow}

| Qué quiere hacer | Flujo |
| --- | --- |
| Obtener acceso cuando el programa puede abrir un navegador en el mismo equipo, o cuando se ejecuta en un servidor web | [Código de autorización con PKCE](#authorization-code-with-pkce) |
| Obtener acceso en un equipo sin navegador, como un servidor o un contenedor | [Autorización de dispositivo](#device-authorization) |
| Realizar una acción sensible con una credencial que ya tiene | [Step-up](#step-up) (confirmación adicional de la identidad) |

```mermaid
sequenceDiagram
  autonumber
  participant App as Su aplicación
  participant Browser as Navegador del usuario
  participant Hub as Hub de LeapMux

  rect rgba(59, 130, 246, 0.08)
    note over App,Hub: Código de autorización con PKCE
    App->>Browser: Abre /oauth/authorize con un code challenge
    Browser->>Hub: El usuario inicia sesión y permite la aplicación
    Hub-->>Browser: Redirige a la aplicación con un código
    Browser-->>App: code, state
    App->>Hub: POST /oauth/token con el código y el verificador
    Hub-->>App: access_token, refresh_token
  end

  rect rgba(16, 185, 129, 0.08)
    note over App,Hub: Autorización de dispositivo
    App->>Hub: POST /oauth/device-authorization
    Hub-->>App: device_code, user_code, verification_uri
    Browser->>Hub: El usuario introduce el código y permite la aplicación
    loop Cada 5 segundos
      App->>Hub: POST /oauth/token con el código de dispositivo
      Hub-->>App: authorization_pending, y después los tokens
    end
  end
```

## Endpoints {#endpoints}

| Endpoint | Cuerpo | Quién lo llama |
| --- | --- | --- |
| `GET /.well-known/oauth-authorization-server` | | Cualquiera |
| `GET /.well-known/oauth-protected-resource` | | Cualquiera |
| `POST /oauth/register` | JSON, 16 KiB como máximo | Cualquiera, si el Hub lo permite |
| `GET /oauth/authorize` | | El navegador del usuario |
| `POST /oauth/consent` | Formulario | La página de consentimiento del Hub |
| `POST /oauth/device-authorization` | Formulario | La aplicación |
| `GET` y `POST /oauth/device` | Formulario | El navegador del usuario |
| `POST /oauth/token` | Formulario | La aplicación |
| `POST /oauth/step-up` | Formulario (opcional) | La aplicación, con su token de acceso |
| `GET /oauth/credential` | | La aplicación, con su token de acceso |
| `POST /oauth/revoke` | Formulario | La aplicación |
| `GET /oauth/apps/<client-id>/icon` | | La página de consentimiento, para una aplicación verificada |

“Formulario” significa `application/x-www-form-urlencoded`.

**El Hub no envía encabezados CORS.** El código JavaScript de una página de otro origen no puede llamar a estos endpoints ni a la API. Para una aplicación web, llame al Hub desde su propio servidor, con una aplicación Confidential.

Un proxy situado delante del Hub debe dejar pasar `/oauth/` y `/.well-known/`.

## Descubrimiento {#discovery}

Lea primero `/.well-known/oauth-authorization-server` y tome de ahí la dirección de cada endpoint.

- `code_challenge_methods_supported` es siempre `["S256"]`.
- `response_types_supported` es siempre `["code"]`.
- `authorization_response_iss_parameter_supported` es `false`. La respuesta de la redirección no tiene ningún parámetro `iss` (RFC 9207).
- `registration_endpoint` existe solo cuando el Hub permite el [registro dinámico](#dynamic-registration).

El Hub responde `503` cuando no conoce su propia dirección. En ese caso, el administrador debe definir `public_url`.

## Registro de la aplicación {#app-registration}

Todas las solicitudes necesitan un `client_id`. Lo obtiene cuando [registra la aplicación](/docs/preferences/account/#register-your-own-app).

| Tipo | Secreto | Uso |
| --- | --- | --- |
| Public (`none`) | Ninguno. PKCE protege la aplicación. | Un programa que instalan los usuarios, como un comando o una aplicación de escritorio |
| Confidential (`client_secret_basic` o `client_secret_post`) | El Hub lo muestra una sola vez, durante el registro. | Un servidor que usted gestiona |

Una aplicación Confidential se autentica en cada llamada a `/oauth/token`, `/oauth/device-authorization` y `/oauth/revoke`. Envía el secreto con HTTP Basic, o como `client_secret` en el formulario. Una aplicación Public no debe enviar ningún secreto. El Hub la rechaza si lo hace.

### Direcciones de redirección {#redirect-addresses}

El Hub comprueba estas reglas durante el registro:

- 16 direcciones como máximo, sin duplicados.
- Cada dirección es absoluta, sin `#`, `*` ni saltos de línea.
- `https://` para todos los hosts, excepto en el equipo del usuario. Allí también se admiten `http://127.0.0.1` y `http://localhost`. No se admite una dirección IPv6, como `http://[::1]`.
- Una aplicación también puede usar un esquema propio, como `com.example.app:/callback`. El esquema debe contener un punto, y la dirección no tiene host.

Durante la autorización, la dirección debe ser igual a una de las registradas. Hay una excepción (RFC 8252): para `127.0.0.1` y `localhost`, coincide cualquier puerto. Por lo tanto, registre `http://127.0.0.1/callback` y use un puerto libre.

### Registro dinámico {#dynamic-registration}

`POST /oauth/register` crea una aplicación sin la intervención de un administrador. Está desactivado de forma predeterminada, y en ese caso el Hub responde `403` `access_denied`. Una aplicación creada con este endpoint es visible para todos los usuarios y está sin verificar. No puede solicitar un permiso `admin:`, y no puede usar step-up hasta que un administrador lo permita.

| Campo de la solicitud | Obligatorio | Valor |
| --- | --- | --- |
| `client_name` | Sí | El nombre que aparece en la página de consentimiento, de 128 bytes como máximo. |
| `scope` | Sí | Los permisos que la aplicación puede solicitar, separados por espacios. |
| `redirect_uris` | Con `authorization_code` | Consulte [Direcciones de redirección](#redirect-addresses). |
| `grant_types` | No | Valor predeterminado: `["authorization_code", "refresh_token"]`. El tercer valor es `urn:ietf:params:oauth:grant-type:device_code`. |
| `token_endpoint_auth_method` | No | `none` (predeterminado), `client_secret_basic` o `client_secret_post`. |
| `client_uri` | No | La página principal de la aplicación, de 512 bytes como máximo. |

La respuesta es `201`. Repite los valores aceptados y añade `client_id`, `client_id_issued_at` (hora Unix en segundos) y, para una aplicación Confidential, `client_secret`. En la respuesta, `scope` también enumera los permisos incluidos en otros permisos.

## Código de autorización con PKCE {#authorization-code-with-pkce}

1. Cree un `code_verifier` aleatorio de 43 a 128 caracteres de `A-Z a-z 0-9 - . _ ~`, y un `state` aleatorio.
2. Abra esta dirección en el navegador del usuario:

   ```text
   https://hub.example.com/oauth/authorize
     ?client_id=<client-id>
     &response_type=code
     &redirect_uri=<registered address>
     &state=<state>
     &code_challenge=<BASE64URL(SHA256(code_verifier))>
     &code_challenge_method=S256
     &scope=<permissions, separated by spaces>
     &installation_name=<name of this computer>
   ```

3. El usuario inicia sesión, demuestra su identidad si el Hub lo pide, y permite o rechaza la aplicación. Después, el navegador abre la dirección de redirección de su aplicación:

   ```text
   <redirect_uri>?code=<code>&state=<state>
   <redirect_uri>?error=access_denied&error_description=...&state=<state>
   ```

4. Compruebe que `state` sea igual al valor que usted creó.
5. Canjee el código en un plazo de {{< duration authorization-code-ttl >}}:

   ```text
   POST /oauth/token

   grant_type=authorization_code
   client_id=<client-id>
   code=<code>
   code_verifier=<code_verifier>
   redirect_uri=<the same address as in step 2>
   ```

   El Hub devuelve [la respuesta con los tokens](#the-token-response).

Reglas para los parámetros:

- `state`, `code_challenge` y `code_challenge_method=S256` son obligatorios.
- `scope` es opcional. Sin este parámetro, la aplicación solicita todo lo que figura en su registro, excepto los permisos `admin:` y `worker:setup`. Solicite estos últimos por su nombre.
- `installation_name` es opcional, de 128 bytes como máximo. El usuario lo ve en **Preferences → Apps**.

Si el `client_id` o el `redirect_uri` no es válido, el Hub muestra una página de error y no redirige.

**Un código funciona una sola vez.** Si alguien vuelve a enviar un código usado con el verificador correcto, el Hub responde `invalid_grant` y también invalida la credencial del primer canje. Por eso, no repita esta solicitud. Si se pierde su respuesta, vuelva a empezar en el paso 1.

## Autorización de dispositivo {#device-authorization}

Este flujo funciona solo con una aplicación registrada para todo el Hub. El Hub responde `400` `invalid_client` para una aplicación privada. La aplicación debe tener el tipo de concesión `urn:ietf:params:oauth:grant-type:device_code`.

1. Inicie el flujo:

   ```text
   POST /oauth/device-authorization

   client_id=<client-id>
   scope=<permissions, optional>
   installation_name=<name of this computer, optional>
   ```

   | Campo de la respuesta | Valor |
   | --- | --- |
   | `device_code` | El secreto para las solicitudes siguientes. No lo muestre. |
   | `user_code` | El código para el usuario, como `ABC-DEF`. |
   | `verification_uri` | La página en la que el usuario introduce el código. |
   | `verification_uri_complete` | La misma página con el código ya introducido. |
   | `expires_in` | `600` segundos. |
   | `interval` | `5` segundos. |

2. Muestre `verification_uri` y `user_code` al usuario.
3. Solicite el token cada `interval` segundos:

   ```text
   POST /oauth/token

   grant_type=urn:ietf:params:oauth:grant-type:device_code
   client_id=<client-id>
   device_code=<device_code>
   ```

Hasta que la aplicación reciba sus tokens, el Hub responde `400` con uno de estos códigos:

| `error` | Qué hacer |
| --- | --- |
| `authorization_pending` | Continúe. |
| `slow_down` | Espere 5 segundos más entre solicitudes y continúe. |
| `access_denied` | Detenga el flujo. El usuario rechazó la solicitud. |
| `expired_token` | Detenga el flujo. Nadie respondió en un plazo de {{< duration device-code-ttl >}}. |
| `invalid_grant` | Detenga el flujo y vuelva a empezar. El código ya se usó, o el Hub no lo conoce. Un reinicio del Hub también pone fin a todas las solicitudes abiertas. |

## La respuesta con los tokens {#the-token-response}

```json
{
  "access_token": "lmx_a...",
  "token_type": "Bearer",
  "refresh_token": "lmx_a...",
  "expires_in": 3600,
  "refresh_expires_in": 7776000,
  "scope": "workspace:read worker:read",
  "token_id": "...",
  "user_id": "...",
  "username": "alice"
}
```

- `expires_in` y `refresh_expires_in` están en segundos.
- `scope` enumera lo que la credencial puede hacer ahora: los permisos que concedió el usuario, limitados por el registro de la aplicación. Un administrador puede reducir los permisos del registro en cualquier momento.

Envíe el token de acceso en el encabezado `Authorization: Bearer <access_token>`. El Hub no lo acepta en la dirección ni en un formulario.

## Renovar un token {#refresh-a-token}

```text
POST /oauth/token

grant_type=refresh_token
client_id=<client-id>
refresh_token=<refresh_token>
scope=<optional, to give up permissions>
```

La respuesta tiene los mismos campos que la respuesta con los tokens, pero sin `user_id` ni `username`. Conserve estos dos valores de la primera respuesta.

- **Cada renovación le da un token de actualización nuevo.** Guárdelo antes de usar el nuevo token de acceso. El anterior deja de ser válido.
- **Puede repetir una solicitud perdida.** Durante 60 segundos, el mismo token de actualización anterior vuelve a dar los mismos tokens nuevos.
- **Después de 60 segundos, el uso de un token de actualización anterior parece un robo.** En ese caso, el Hub invalida la credencial. Por eso, nunca use un mismo token de actualización en dos equipos.
- **`scope` solo puede quitar permisos.** Para obtener más permisos, inicie una autorización nueva.
- **Una credencial tiene una duración limitada.** Deja de ser válida después de {{< duration refresh-token >}} sin una renovación y, a más tardar, {{< duration absolute-cap >}} después de que el usuario la permitiera. A partir de ese momento, el Hub responde `invalid_grant`.

## Describir una credencial {#describe-a-credential}

`GET /oauth/credential` con el token de acceso proporciona a una aplicación los datos de su credencial. No necesita ningún permiso.

| Campo | Valor |
| --- | --- |
| `token_id`, `client_id` | La credencial, y la aplicación que la tiene. |
| `user_id` | La cuenta. |
| `username` | Solo con el permiso `account:read`. |
| `scope` | Los permisos. |
| `expires_in` | Los segundos que faltan para que caduque el token de acceso. |

## Revocar una credencial {#revoke-a-credential}

```text
POST /oauth/revoke

token=<access or refresh token>
client_id=<client-id>
```

El Hub invalida la credencial, por lo que el token de acceso y el token de actualización dejan de funcionar. Responde `200` con un cuerpo vacío. También responde `200` para un token que no conoce, para que nadie pueda probar tokens.

Rechaza la solicitud en estos casos:

- `400` `invalid_request`: Falta `token`, o falta `client_id` para una aplicación Public.
- `400` `invalid_grant`: El token pertenece a otra aplicación Public.
- `401` `invalid_client`: El secreto es incorrecto o falta, o el token pertenece a otra aplicación Confidential.

## Step-up {#step-up}

Una acción sensible requiere [elevación de privilegios](/docs/security/authentication/#why-leapmux-asks-for-your-password-again): el usuario debe volver a demostrar su identidad en un navegador. Sin ella, la API responde `400` con el código `failed_precondition` y el encabezado `Leapmux-Elevation-Required: 1`. Si el [registro permite step-up](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation), la aplicación puede solicitar la elevación. La aplicación no recibe ningún token nuevo. Su credencial existente obtiene la elevación durante {{< duration elevation-window >}}, y cada acción sensible prolonga este tiempo, hasta un total de {{< duration elevation-cap >}}.

Step-up no permite que una aplicación realice [seis acciones de administrador](/docs/security/authentication/#elevation-on-the-command-line), como crear una cuenta. En ese caso, la respuesta no incluye este encabezado.

El procedimiento depende de cómo obtuvo la aplicación su credencial.

**Con un código de dispositivo, o a través de un administrador:**

1. Envíe `POST /oauth/step-up` con el token de acceso en el encabezado `Authorization`. La respuesta tiene los mismos campos que la [autorización de dispositivo](#device-authorization).
2. Muestre la página y el código al usuario.
3. Haga solicitudes a `/oauth/token` con el código de dispositivo hasta que la respuesta sea `{"elevated": true}`.
4. Repita la acción.

**Con un código de autorización:**

1. Abra `/oauth/authorize` como en [Código de autorización con PKCE](#authorization-code-with-pkce), sin `scope` y con `step_up=token:<token_id>`.
2. Canjee el código en `/oauth/token`. Envíe también el token de acceso de la credencial en el encabezado `Authorization`. Aquí, una aplicación Confidential envía su secreto en el formulario.
3. La respuesta es `{"elevated": true}`. Repita la acción.

Respuestas a un código de step-up en `/oauth/token`:

| Respuesta | Significado |
| --- | --- |
| `401` `invalid_token` | El token de acceso falta o no es válido. El código sigue siendo válido, por lo que puede volver a intentarlo. |
| `400` `invalid_grant` | El token de acceso pertenece a otra credencial, o la credencial ya no es válida. |

Respuestas de `/oauth/step-up`:

| Respuesta | Significado |
| --- | --- |
| `401` `invalid_token` | El token de acceso falta, es incorrecto o ya no es válido. |
| `403` `unauthorized_client` | La aplicación no puede usar step-up. |
| `400` `browser_step_up_required` | La credencial procede de un código de autorización. Use el segundo procedimiento. |
| `400` `unsupported_credential` | La credencial que un Worker guarda para sus pestañas no puede obtener la elevación. |

LeapMux Desktop usa el mismo procedimiento para su sesión, con `step_up=session:<session_id>`. Su código de inicio de sesión da una cookie de sesión y `{"signed_in": true}` en lugar de tokens.

## Errores {#errors}

La mayoría de los errores están en formato JSON, como en RFC 6749:

```json
{ "error": "invalid_grant", "error_description": "code expired or already consumed" }
```

| Estado | Cuerpo | Cuándo |
| --- | --- | --- |
| `400` | JSON con `invalid_request`, `invalid_grant`, `invalid_scope`, `unauthorized_client`, `unsupported_grant_type` o un código de las tablas anteriores | No se puede procesar la solicitud tal como está. |
| `400` | JSON con `invalid_client_metadata` o `invalid_redirect_uri` | `/oauth/register` rechaza un campo. |
| `400` | Texto | El formulario está mal formado, o el código de `/oauth/device` es desconocido. |
| `401` | JSON con `invalid_client` o `invalid_token`, y el encabezado `WWW-Authenticate` | No se acepta la aplicación o el token de acceso. |
| `401` | Texto, `not authenticated` | Una solicitud `POST` a `/oauth/consent` o `/oauth/device` sin haber iniciado sesión. |
| `403` | JSON con `access_denied` o `unauthorized_client` | El registro está desactivado, o la aplicación no puede usar step-up. |
| `403` | Página o texto | El usuario debe confirmar antes su identidad, o no puede conceder un permiso `admin:`. |
| `405` | Texto, `method not allowed` | Método HTTP incorrecto. |
| `413` | JSON con `invalid_client_metadata` | El registro ocupa más de 16 KiB. |
| `429` | JSON con `slow_down` | Demasiadas solicitudes desde una misma dirección IP. El Hub permite 600 en 10 minutos para todos los endpoints `/oauth/` que no necesitan un inicio de sesión en un navegador. |
| `500` | Texto, `internal server error` | Un fallo dentro del Hub. Vuelva a intentarlo. |
| `503` | JSON con `server_error` | El Hub no conoce su propia dirección. |

Los errores de `/oauth/authorize` llegan a su dirección de redirección como `error` y `error_description`, excepto cuando el `client_id` o el `redirect_uri` es incorrecto. Además de los códigos anteriores, `error` puede ser `access_denied` o `unsupported_response_type`.

## Páginas relacionadas {#related}

- La página [Crear una aplicación basada en LeapMux](/docs/guides/build-an-app/) usa estas solicitudes de principio a fin.
- La página [Autorización de aplicaciones](/docs/self-hosting/app-authorization/) enumera todos los permisos.
- La página [Revocar el acceso](/docs/security/end-access/) explica cómo un usuario pone fin al acceso de la aplicación de usted.
