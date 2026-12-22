---
title: "OAuth API"
description: "Every OAuth 2.1 request that a LeapMux Hub accepts: authorization code with PKCE, device authorization, refresh, revocation, step-up, and all error codes."
type: docs
weight: 4
llms_full: false
---

This page specifies how a program gets, renews, and ends access to an account of a LeapMux Hub. To write your first app, start with [Build an App on LeapMux](/docs/guides/build-an-app/). An administrator finds the rules for apps in [App Authorization](/docs/self-hosting/app-authorization/).

The Hub is an OAuth 2.1 authorization server. It implements PKCE (RFC 7636), native apps (RFC 8252), device authorization (RFC 8628), revocation (RFC 7009), dynamic registration (RFC 7591), and the metadata documents of RFC 8414 and RFC 9728.

The examples use the Hub `https://hub.example.com`.

## Choose a flow

| You want to | Flow |
| --- | --- |
| Get access when the program can open a browser on the same computer, or runs on a web server | [Authorization code with PKCE](#authorization-code-with-pkce) |
| Get access on a computer without a browser, such as a server or a container | [Device authorization](#device-authorization) |
| Do a sensitive action with a credential that you already have | [Step-up](#step-up) |

```mermaid
sequenceDiagram
  autonumber
  participant App as Your app
  participant Browser as Browser of the user
  participant Hub as LeapMux Hub

  rect rgba(59, 130, 246, 0.08)
    note over App,Hub: Authorization code with PKCE
    App->>Browser: Open /oauth/authorize with a code challenge
    Browser->>Hub: The user signs in and allows the app
    Hub-->>Browser: Redirect to the app with a code
    Browser-->>App: code, state
    App->>Hub: POST /oauth/token with the code and the verifier
    Hub-->>App: access_token, refresh_token
  end

  rect rgba(16, 185, 129, 0.08)
    note over App,Hub: Device authorization
    App->>Hub: POST /oauth/device-authorization
    Hub-->>App: device_code, user_code, verification_uri
    Browser->>Hub: The user enters the code and allows the app
    loop Every 5 seconds
      App->>Hub: POST /oauth/token with the device code
      Hub-->>App: authorization_pending, then the tokens
    end
  end
```

## Endpoints

| Endpoint | Body | Who calls it |
| --- | --- | --- |
| `GET /.well-known/oauth-authorization-server` | | Everybody |
| `GET /.well-known/oauth-protected-resource` | | Everybody |
| `POST /oauth/register` | JSON, at most 16 KiB | Everybody, if the Hub allows it |
| `GET /oauth/authorize` | | The browser of the user |
| `POST /oauth/consent` | Form | The consent page of the Hub |
| `POST /oauth/device-authorization` | Form | The app |
| `GET` and `POST /oauth/device` | Form | The browser of the user |
| `POST /oauth/token` | Form | The app |
| `POST /oauth/step-up` | Form (optional) | The app, with its access token |
| `GET /oauth/credential` | | The app, with its access token |
| `POST /oauth/revoke` | Form | The app |
| `GET /oauth/apps/<client-id>/icon` | | The consent page, for a verified app |

"Form" means `application/x-www-form-urlencoded`.

**The Hub sends no CORS headers.** JavaScript on a page of another origin cannot call these endpoints or the API. For a web app, call the Hub from your own server, with a confidential app.

A proxy in front of the Hub must let `/oauth/` and `/.well-known/` through.

## Discovery

Read `/.well-known/oauth-authorization-server` first, and take the address of each endpoint from it.

- `code_challenge_methods_supported` is always `["S256"]`.
- `response_types_supported` is always `["code"]`.
- `authorization_response_iss_parameter_supported` is `false`. The answer in the redirect has no `iss` parameter (RFC 9207).
- `registration_endpoint` exists only when the Hub allows [dynamic registration](#dynamic-registration).

The Hub answers `503` when it does not know its own address. The administrator must then set `public_url`.

## App registration

Every request needs a `client_id`. You get it when you [register the app](/docs/preferences/account/#register-your-own-app).

| Type | Secret | Use it for |
| --- | --- | --- |
| Public (`none`) | None. PKCE protects the app. | A program that people install, such as a command or a desktop app |
| Confidential (`client_secret_basic` or `client_secret_post`) | The Hub shows it one time, at the registration. | A server that you run |

A confidential app authenticates on every call to `/oauth/token`, `/oauth/device-authorization`, and `/oauth/revoke`. It sends the secret with HTTP Basic, or as `client_secret` in the form. A public app must not send a secret. The Hub refuses it.

### Redirect addresses

The Hub checks these rules at the registration:

- At most 16 addresses, without duplicates.
- Each address is absolute, without `#`, `*`, or line breaks.
- `https://` for every host, except on the computer of the user. There, `http://127.0.0.1` and `http://localhost` are possible too. An IPv6 address, such as `http://[::1]`, is not possible.
- An app can also use a scheme of its own, such as `com.example.app:/callback`. The scheme must contain a dot, and the address has no host.

At the authorization, the address must be equal to a registered one. There is one exception (RFC 8252): for `127.0.0.1` and `localhost`, every port matches. So register `http://127.0.0.1/callback`, and use a free port.

### Dynamic registration

`POST /oauth/register` creates an app without an administrator. It is off by default, and the Hub then answers `403` `access_denied`. An app from this endpoint is visible to everybody and unverified. It cannot ask for an `admin:` permission, and it cannot use step-up until an administrator allows it.

| Field of the request | Required | Value |
| --- | --- | --- |
| `client_name` | Yes | The name on the consent page, at most 128 bytes. |
| `scope` | Yes | The permissions that the app may ask for, separated by spaces. |
| `redirect_uris` | With `authorization_code` | See [Redirect addresses](#redirect-addresses). |
| `grant_types` | No | Default: `["authorization_code", "refresh_token"]`. The third value is `urn:ietf:params:oauth:grant-type:device_code`. |
| `token_endpoint_auth_method` | No | `none` (default), `client_secret_basic`, or `client_secret_post`. |
| `client_uri` | No | The home page of the app, at most 512 bytes. |

The answer is `201`. It repeats the accepted values and adds `client_id`, `client_id_issued_at` (Unix time in seconds), and for a confidential app `client_secret`. `scope` in the answer also lists the permissions that others include.

## Authorization code with PKCE

1. Create a random `code_verifier` of 43 to 128 characters from `A-Z a-z 0-9 - . _ ~`, and a random `state`.
2. Open this address in the browser of the user:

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

3. The user signs in, proves the identity if the Hub asks for it, and allows or denies the app. The browser then opens your redirect address:

   ```text
   <redirect_uri>?code=<code>&state=<state>
   <redirect_uri>?error=access_denied&error_description=...&state=<state>
   ```

4. Check that `state` is equal to your value.
5. Exchange the code within {{< duration authorization-code-ttl >}}:

   ```text
   POST /oauth/token

   grant_type=authorization_code
   client_id=<client-id>
   code=<code>
   code_verifier=<code_verifier>
   redirect_uri=<the same address as in step 2>
   ```

   The answer is [the token response](#the-token-response).

Rules for the parameters:

- `state`, `code_challenge`, and `code_challenge_method=S256` are required.
- `scope` is optional. Without it, the app asks for everything in its registration, except `admin:` permissions and `worker:setup`. Ask for those by name.
- `installation_name` is optional, at most 128 bytes. The user sees it in **Preferences → Apps**.

If the `client_id` or the `redirect_uri` is not valid, the Hub shows an error page and does not redirect.

**A code works one time.** If somebody sends a used code again with the correct verifier, the Hub answers `invalid_grant` and also ends the credential from the first exchange. So do not repeat this request. If its answer is lost, start again at step 1.

## Device authorization

This flow works only for a Hub-wide app. The Hub answers `400` `invalid_client` for a private app. The app must have the grant type `urn:ietf:params:oauth:grant-type:device_code`.

1. Start the flow:

   ```text
   POST /oauth/device-authorization

   client_id=<client-id>
   scope=<permissions, optional>
   installation_name=<name of this computer, optional>
   ```

   | Field of the answer | Value |
   | --- | --- |
   | `device_code` | The secret for the next requests. Do not show it. |
   | `user_code` | The code for the user, such as `ABC-DEF`. |
   | `verification_uri` | The page where the user enters the code. |
   | `verification_uri_complete` | The same page with the code already filled in. |
   | `expires_in` | `600` seconds. |
   | `interval` | `5` seconds. |

2. Show `verification_uri` and `user_code` to the user.
3. Ask for the token every `interval` seconds:

   ```text
   POST /oauth/token

   grant_type=urn:ietf:params:oauth:grant-type:device_code
   client_id=<client-id>
   device_code=<device_code>
   ```

Until the app receives its tokens, the Hub answers `400` with one of these codes:

| `error` | What to do |
| --- | --- |
| `authorization_pending` | Continue. |
| `slow_down` | Wait 5 seconds longer between two requests, and continue. |
| `access_denied` | Stop. The user refused. |
| `expired_token` | Stop. Nobody answered within {{< duration device-code-ttl >}}. |
| `invalid_grant` | Stop, and start again. The code was already used, or the Hub does not know it. A restart of the Hub also ends every open request. |

## The token response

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

- `expires_in` and `refresh_expires_in` are seconds.
- `scope` lists what the credential can do now: the permissions that the user allowed, limited by the registration of the app. An administrator can make the registration smaller at any time.

Send the access token in the header `Authorization: Bearer <access_token>`. The Hub does not accept it in the address or in a form.

## Refresh a token

```text
POST /oauth/token

grant_type=refresh_token
client_id=<client-id>
refresh_token=<refresh_token>
scope=<optional, to give up permissions>
```

The answer has the same fields as the token response, but without `user_id` and `username`. Keep these two from the first answer.

- **Each refresh gives you a new refresh token.** Save it before you use the new access token. The old one is invalid.
- **You can repeat a lost request.** Within 60 seconds, the same old refresh token gives the same new tokens again.
- **After 60 seconds, an old refresh token looks like a theft.** The Hub then ends the credential. So never use one refresh token on two computers.
- **`scope` can only remove permissions.** For more permissions, start a new authorization.
- **A credential has an end.** It ends after {{< duration refresh-token >}} without a refresh, and at the latest {{< duration absolute-cap >}} after the user allowed it. The Hub then answers `invalid_grant`.

## Describe a credential

`GET /oauth/credential` with the access token tells an app what its credential is. It needs no permission.

| Field | Value |
| --- | --- |
| `token_id`, `client_id` | The credential, and the app that holds it. |
| `user_id` | The account. |
| `username` | Only with the permission `account:read`. |
| `scope` | The permissions. |
| `expires_in` | Seconds until the access token ends. |

## Revoke a credential

```text
POST /oauth/revoke

token=<access or refresh token>
client_id=<client-id>
```

The Hub ends the credential, so the access token and the refresh token stop working. It answers `200` with an empty body. It also answers `200` for a token that it does not know, so that nobody can test tokens.

It refuses the request in these cases:

- `400` `invalid_request`: `token` is missing, or `client_id` is missing for a public app.
- `400` `invalid_grant`: The token belongs to another public app.
- `401` `invalid_client`: The secret is wrong or missing, or the token belongs to another confidential app.

## Step-up

A sensitive action needs [elevation](/docs/security/authentication/#why-leapmux-asks-for-your-password-again): the user must prove the identity again in a browser. Without it, the API answers `400` with the code `failed_precondition` and the header `Leapmux-Elevation-Required: 1`. If the [registration allows step-up](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation), the app can ask for it. The app gets no new token. Its existing credential gets the right for {{< duration elevation-window >}}, and each sensitive action extends this time, up to {{< duration elevation-cap >}} in total.

Step-up does not help an app with [six administrator actions](/docs/security/authentication/#elevation-on-the-command-line), such as creating an account. The answer then has no such header.

The way depends on how the app got its credential.

**With a device code, or from an administrator:**

1. Send `POST /oauth/step-up` with the access token in the `Authorization` header. The answer has the same fields as [device authorization](#device-authorization).
2. Show the page and the code to the user.
3. Ask `/oauth/token` with the device code until the answer is `{"elevated": true}`.
4. Repeat the action.

**With an authorization code:**

1. Open `/oauth/authorize` as in [Authorization code with PKCE](#authorization-code-with-pkce), without `scope`, and with `step_up=token:<token_id>`.
2. Exchange the code at `/oauth/token`. Also send the access token of the credential in the `Authorization` header. A confidential app sends its secret in the form here.
3. The answer is `{"elevated": true}`. Repeat the action.

Answers to a step-up code at `/oauth/token`:

| Answer | Meaning |
| --- | --- |
| `401` `invalid_token` | The access token is missing or invalid. The code stays valid, so you can try again. |
| `400` `invalid_grant` | The access token belongs to another credential, or the credential ended. |

Answers of `/oauth/step-up`:

| Answer | Meaning |
| --- | --- |
| `401` `invalid_token` | The access token is missing, wrong, or ended. |
| `403` `unauthorized_client` | The app may not use step-up. |
| `400` `browser_step_up_required` | The credential came from an authorization code. Use the second way. |
| `400` `unsupported_credential` | The credential that a Worker holds for its tabs cannot get elevation. |

LeapMux Desktop uses the same way for its session, with `step_up=session:<session_id>`. Its sign-in code gives a session cookie and `{"signed_in": true}` instead of tokens.

## Errors

Most errors are JSON, as in RFC 6749:

```json
{ "error": "invalid_grant", "error_description": "code expired or already consumed" }
```

| Status | Body | When |
| --- | --- | --- |
| `400` | JSON with `invalid_request`, `invalid_grant`, `invalid_scope`, `unauthorized_client`, `unsupported_grant_type`, or a code from the tables above | The request is not possible as it is. |
| `400` | JSON with `invalid_client_metadata` or `invalid_redirect_uri` | `/oauth/register` refuses a field. |
| `400` | Text | The form is damaged, or the code on `/oauth/device` is unknown. |
| `401` | JSON with `invalid_client` or `invalid_token`, and the header `WWW-Authenticate` | The app or the access token is not accepted. |
| `401` | Text, `not authenticated` | A `POST` to `/oauth/consent` or `/oauth/device` without a sign-in. |
| `403` | JSON with `access_denied` or `unauthorized_client` | Registration is off, or the app may not use step-up. |
| `403` | Page or text | The user must confirm the identity first, or may not give an `admin:` permission. |
| `405` | Text, `method not allowed` | Wrong HTTP method. |
| `413` | JSON with `invalid_client_metadata` | The registration is larger than 16 KiB. |
| `429` | JSON with `slow_down` | Too many requests from one IP address. The Hub allows 600 in 10 minutes for all `/oauth/` endpoints that need no sign-in in a browser. |
| `500` | Text, `internal server error` | A failure inside the Hub. Try again. |
| `503` | JSON with `server_error` | The Hub does not know its own address. |

The errors at `/oauth/authorize` go to your redirect address as `error` and `error_description`, except for a wrong `client_id` or `redirect_uri`. Besides the codes above, `error` can be `access_denied` or `unsupported_response_type`.

## Related

- [Build an App on LeapMux](/docs/guides/build-an-app/) uses these requests from start to end.
- [App Authorization](/docs/self-hosting/app-authorization/) lists every permission.
- [End Access](/docs/security/end-access/) explains how a user ends the access of your app.
