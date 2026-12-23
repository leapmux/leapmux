---
title: "OAuth-API"
description: "Jede OAuth-2.1-Anfrage, die ein LeapMux-Hub annimmt: Autorisierungscode mit PKCE, Geräteautorisierung, Erneuern, Widerrufen, Step-up und alle Fehlercodes."
type: docs
weight: 4
llms_full: false
source_blob: 1d660e99497ecfb46e9727913a21f2fab4630803
---

Diese Seite legt fest, wie ein Programm den Zugriff auf ein Konto eines LeapMux-Hubs erhält, erneuert und beendet. Um Ihre erste App zu schreiben, beginnen Sie mit der Seite [Eine App für LeapMux entwickeln](/docs/guides/build-an-app/). Administratoren finden die Regeln für Apps auf der Seite [App-Autorisierung](/docs/self-hosting/app-authorization/).

Der Hub ist ein OAuth-2.1-Autorisierungsserver. Er implementiert PKCE (RFC 7636), native Apps (RFC 8252), Geräteautorisierung (RFC 8628), Widerruf (RFC 7009), dynamische Registrierung (RFC 7591) und die Metadatendokumente von RFC 8414 und RFC 9728.

Die Beispiele verwenden den Hub `https://hub.example.com`.

## Einen Ablauf wählen {#choose-a-flow}

| Ihr Ziel | Ablauf |
| --- | --- |
| Zugriff erhalten, wenn das Programm einen Browser auf demselben Computer öffnen kann oder auf einem Webserver läuft | [Autorisierungscode mit PKCE](#authorization-code-with-pkce) |
| Zugriff auf einem Computer ohne Browser erhalten, zum Beispiel auf einem Server oder in einem Container | [Geräteautorisierung](#device-authorization) |
| Eine sicherheitsrelevante Aktion mit Zugangsdaten ausführen, die Sie bereits haben | [Step-up](#step-up) (zusätzliche Bestätigung der Identität) |

```mermaid
sequenceDiagram
  autonumber
  participant App as Ihre App
  participant Browser as Browser des Benutzers
  participant Hub as LeapMux-Hub

  rect rgba(59, 130, 246, 0.08)
    note over App,Hub: Autorisierungscode mit PKCE
    App->>Browser: /oauth/authorize mit einer Code-Challenge öffnen
    Browser->>Hub: Der Benutzer meldet sich an und erlaubt die App
    Hub-->>Browser: Weiterleitung zur App mit einem Code
    Browser-->>App: code, state
    App->>Hub: POST /oauth/token mit dem Code und dem Verifier
    Hub-->>App: access_token, refresh_token
  end

  rect rgba(16, 185, 129, 0.08)
    note over App,Hub: Geräteautorisierung
    App->>Hub: POST /oauth/device-authorization
    Hub-->>App: device_code, user_code, verification_uri
    Browser->>Hub: Der Benutzer gibt den Code ein und erlaubt die App
    loop Alle 5 Sekunden
      App->>Hub: POST /oauth/token mit dem Gerätecode
      Hub-->>App: authorization_pending, danach die Token
    end
  end
```

## Endpunkte {#endpoints}

| Endpunkt | Body | Wer ihn aufruft |
| --- | --- | --- |
| `GET /.well-known/oauth-authorization-server` | | Alle |
| `GET /.well-known/oauth-protected-resource` | | Alle |
| `POST /oauth/register` | JSON, höchstens 16 KiB | Alle, wenn der Hub es erlaubt |
| `GET /oauth/authorize` | | Der Browser des Benutzers |
| `POST /oauth/consent` | Formular | Die Zustimmungsseite des Hubs |
| `POST /oauth/device-authorization` | Formular | Die App |
| `GET` und `POST /oauth/device` | Formular | Der Browser des Benutzers |
| `POST /oauth/token` | Formular | Die App |
| `POST /oauth/step-up` | Formular (optional) | Die App mit ihrem Zugriffstoken |
| `GET /oauth/credential` | | Die App mit ihrem Zugriffstoken |
| `POST /oauth/revoke` | Formular | Die App |
| `GET /oauth/apps/<client-id>/icon` | | Die Zustimmungsseite, für eine verifizierte App |

„Formular“ bedeutet `application/x-www-form-urlencoded`.

**Der Hub sendet keine CORS-Header.** JavaScript auf einer Seite eines anderen Ursprungs kann diese Endpunkte und die API nicht aufrufen. Bei einer Web-App muss Ihr eigener Server den Hub aufrufen, und zwar mit einer Confidential-App.

Ein Proxy vor dem Hub muss `/oauth/` und `/.well-known/` durchlassen.

## Endpunkte ermitteln (Discovery) {#discovery}

Lesen Sie zuerst `/.well-known/oauth-authorization-server` und entnehmen Sie diesem Dokument die Adresse jedes Endpunkts.

- `code_challenge_methods_supported` ist immer `["S256"]`.
- `response_types_supported` ist immer `["code"]`.
- `authorization_response_iss_parameter_supported` ist `false`. Die Antwort in der Weiterleitung hat keinen Parameter `iss` (RFC 9207).
- `registration_endpoint` existiert nur, wenn der Hub die [dynamische Registrierung](#dynamic-registration) erlaubt.

Der Hub antwortet mit `503`, wenn er seine eigene Adresse nicht kennt. Der Administrator muss dann `public_url` festlegen.

## App-Registrierung {#app-registration}

Jede Anfrage benötigt eine `client_id`. Sie erhalten sie, wenn Sie [die App registrieren](/docs/preferences/account/#register-your-own-app).

| Typ | Secret | Verwendung |
| --- | --- | --- |
| Public (`none`) | Keines. PKCE schützt die App. | Ein Programm, das Benutzer installieren, zum Beispiel ein Befehl oder eine Desktop-App |
| Confidential (`client_secret_basic` oder `client_secret_post`) | Der Hub zeigt es ein einziges Mal an, bei der Registrierung. | Ein Server, den Sie betreiben |

Eine Confidential-App authentifiziert sich bei jedem Aufruf von `/oauth/token`, `/oauth/device-authorization` und `/oauth/revoke`. Sie sendet das Secret mit HTTP Basic oder als `client_secret` im Formular. Eine Public-App darf kein Secret senden. Der Hub lehnt es ab.

### Weiterleitungsadressen {#redirect-addresses}

Der Hub prüft diese Regeln bei der Registrierung:

- Höchstens 16 Adressen, ohne Duplikate.
- Jede Adresse ist absolut, ohne `#`, `*` oder Zeilenumbrüche.
- `https://` für jeden Host, außer auf dem Computer des Benutzers. Dort sind auch `http://127.0.0.1` und `http://localhost` möglich. Eine IPv6-Adresse wie `http://[::1]` ist nicht möglich.
- Eine App kann auch ein eigenes Schema verwenden, zum Beispiel `com.example.app:/callback`. Das Schema muss einen Punkt enthalten, und die Adresse hat keinen Host.

Bei der Autorisierung muss die Adresse mit einer registrierten Adresse übereinstimmen. Es gibt eine Ausnahme (RFC 8252): Bei `127.0.0.1` und `localhost` passt jeder Port. Registrieren Sie also `http://127.0.0.1/callback` und verwenden Sie einen freien Port.

### Dynamische Registrierung {#dynamic-registration}

`POST /oauth/register` erstellt eine App ohne einen Administrator. Dies ist standardmäßig deaktiviert, und der Hub antwortet dann mit `403` `access_denied`. Eine über diesen Endpunkt registrierte App ist für alle sichtbar und nicht verifiziert. Sie kann nicht um eine `admin:`-Berechtigung bitten, und sie kann Step-up erst verwenden, wenn ein Administrator es erlaubt.

| Feld der Anfrage | Erforderlich | Wert |
| --- | --- | --- |
| `client_name` | Ja | Der Name auf der Zustimmungsseite, höchstens 128 Bytes. |
| `scope` | Ja | Die Berechtigungen, um die die App bitten darf, durch Leerzeichen getrennt. |
| `redirect_uris` | Bei `authorization_code` | Siehe [Weiterleitungsadressen](#redirect-addresses). |
| `grant_types` | Nein | Standardwert: `["authorization_code", "refresh_token"]`. Der dritte Wert ist `urn:ietf:params:oauth:grant-type:device_code`. |
| `token_endpoint_auth_method` | Nein | `none` (Standardwert), `client_secret_basic` oder `client_secret_post`. |
| `client_uri` | Nein | Die Homepage der App, höchstens 512 Bytes. |

Die Antwort ist `201`. Sie wiederholt die akzeptierten Werte und ergänzt `client_id`, `client_id_issued_at` (Unix-Zeit in Sekunden) und bei einer Confidential-App `client_secret`. In der Antwort führt `scope` auch die Berechtigungen auf, die in anderen Berechtigungen enthalten sind.

## Autorisierungscode mit PKCE {#authorization-code-with-pkce}

1. Erstellen Sie einen zufälligen `code_verifier` mit 43 bis 128 Zeichen aus `A-Z a-z 0-9 - . _ ~` und einen zufälligen `state`.
2. Öffnen Sie diese Adresse im Browser des Benutzers:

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

3. Der Benutzer meldet sich an, weist seine Identität nach, wenn der Hub danach fragt, und erlaubt die App oder lehnt sie ab. Der Browser öffnet dann Ihre Weiterleitungsadresse:

   ```text
   <redirect_uri>?code=<code>&state=<state>
   <redirect_uri>?error=access_denied&error_description=...&state=<state>
   ```

4. Prüfen Sie, ob `state` mit Ihrem Wert übereinstimmt.
5. Tauschen Sie den Code innerhalb von {{< duration authorization-code-ttl >}} ein:

   ```text
   POST /oauth/token

   grant_type=authorization_code
   client_id=<client-id>
   code=<code>
   code_verifier=<code_verifier>
   redirect_uri=<the same address as in step 2>
   ```

   Die Antwort ist [die Token-Antwort](#the-token-response).

Regeln für die Parameter:

- `state`, `code_challenge` und `code_challenge_method=S256` sind erforderlich.
- `scope` ist optional. Ohne diesen Parameter bittet die App um alle Berechtigungen aus ihrer Registrierung, außer um `admin:`-Berechtigungen und `worker:setup`. Diese müssen Sie ausdrücklich angeben.
- `installation_name` ist optional und hat höchstens 128 Bytes. Der Benutzer sieht den Namen unter **Preferences → Apps**.

Wenn die `client_id` oder die `redirect_uri` nicht gültig ist, zeigt der Hub eine Fehlerseite an und leitet nicht weiter.

**Ein Code funktioniert ein einziges Mal.** Wenn jemand einen bereits verwendeten Code mit dem richtigen Verifier noch einmal sendet, antwortet der Hub mit `invalid_grant` und macht außerdem die Zugangsdaten ungültig, die beim ersten Einlösen des Codes ausgestellt wurden. Wiederholen Sie diese Anfrage deshalb nicht. Wenn die Antwort verloren geht, beginnen Sie wieder bei Schritt 1.

## Geräteautorisierung {#device-authorization}

Dieser Ablauf funktioniert nur für eine Hub-weite App. Bei einer privaten App antwortet der Hub mit `400` `invalid_client`. Die App muss den Grant-Typ `urn:ietf:params:oauth:grant-type:device_code` haben.

1. Starten Sie den Ablauf:

   ```text
   POST /oauth/device-authorization

   client_id=<client-id>
   scope=<permissions, optional>
   installation_name=<name of this computer, optional>
   ```

   | Feld der Antwort | Wert |
   | --- | --- |
   | `device_code` | Das Secret für die nächsten Anfragen. Zeigen Sie es nicht an. |
   | `user_code` | Der Code für den Benutzer, zum Beispiel `ABC-DEF`. |
   | `verification_uri` | Die Seite, auf der der Benutzer den Code eingibt. |
   | `verification_uri_complete` | Dieselbe Seite, auf der der Code bereits eingetragen ist. |
   | `expires_in` | `600` Sekunden. |
   | `interval` | `5` Sekunden. |

2. Zeigen Sie dem Benutzer `verification_uri` und `user_code` an.
3. Fragen Sie alle `interval` Sekunden nach dem Token:

   ```text
   POST /oauth/token

   grant_type=urn:ietf:params:oauth:grant-type:device_code
   client_id=<client-id>
   device_code=<device_code>
   ```

Solange die App ihre Token noch nicht erhalten hat, antwortet der Hub mit `400` und einem dieser Codes:

| `error` | Was zu tun ist |
| --- | --- |
| `authorization_pending` | Fahren Sie fort. |
| `slow_down` | Warten Sie zwischen zwei Anfragen 5 Sekunden länger und fahren Sie fort. |
| `access_denied` | Brechen Sie ab. Der Benutzer hat abgelehnt. |
| `expired_token` | Brechen Sie ab. Innerhalb von {{< duration device-code-ttl >}} hat niemand geantwortet. |
| `invalid_grant` | Brechen Sie ab und beginnen Sie von vorn. Der Code wurde bereits verwendet, oder der Hub kennt ihn nicht. Auch ein Neustart des Hubs beendet jede offene Anfrage. |

## Die Token-Antwort {#the-token-response}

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

- `expires_in` und `refresh_expires_in` sind in Sekunden angegeben.
- `scope` führt auf, was die Zugangsdaten jetzt erlauben: die Berechtigungen, die der Benutzer erteilt hat, begrenzt durch die Registrierung der App. Ein Administrator kann die Registrierung jederzeit enger fassen.

Senden Sie das Zugriffstoken im Header `Authorization: Bearer <access_token>`. In der Adresse oder in einem Formular akzeptiert der Hub es nicht.

## Ein Token erneuern {#refresh-a-token}

```text
POST /oauth/token

grant_type=refresh_token
client_id=<client-id>
refresh_token=<refresh_token>
scope=<optional, to give up permissions>
```

Die Antwort hat dieselben Felder wie die Token-Antwort, aber ohne `user_id` und `username`. Behalten Sie diese beiden aus der ersten Antwort.

- **Jede Erneuerung gibt Ihnen ein neues Refresh-Token.** Speichern Sie es, bevor Sie das neue Zugriffstoken verwenden. Das alte Refresh-Token ist ungültig.
- **Sie können eine verlorene Anfrage wiederholen.** Innerhalb von 60 Sekunden ergibt dasselbe alte Refresh-Token noch einmal dieselben neuen Token.
- **Nach 60 Sekunden gilt ein altes Refresh-Token als gestohlen.** Der Hub macht die Zugangsdaten dann ungültig. Verwenden Sie deshalb nie ein und dasselbe Refresh-Token auf zwei Computern.
- **`scope` kann Berechtigungen nur entfernen.** Für mehr Berechtigungen starten Sie eine neue Autorisierung.
- **Zugangsdaten gelten nicht unbegrenzt.** Die Zugangsdaten laufen ab, wenn sie {{< duration refresh-token >}} lang nicht erneuert werden, und spätestens {{< duration absolute-cap >}} nach der Zustimmung des Benutzers. Der Hub antwortet dann mit `invalid_grant`.

## Zugangsdaten beschreiben {#describe-a-credential}

`GET /oauth/credential` mit dem Zugriffstoken teilt einer App mit, welche Zugangsdaten sie hat. Dafür ist keine Berechtigung erforderlich.

| Feld | Wert |
| --- | --- |
| `token_id`, `client_id` | Die Zugangsdaten und die App, zu der sie gehören. |
| `user_id` | Das Konto. |
| `username` | Nur mit der Berechtigung `account:read`. |
| `scope` | Die Berechtigungen. |
| `expires_in` | Sekunden, bis das Zugriffstoken abläuft. |

## Zugangsdaten widerrufen {#revoke-a-credential}

```text
POST /oauth/revoke

token=<access or refresh token>
client_id=<client-id>
```

Der Hub macht die Zugangsdaten ungültig. Das Zugriffstoken und das Refresh-Token funktionieren danach nicht mehr. Er antwortet mit `200` und einem leeren Body. Auch bei einem Token, das er nicht kennt, antwortet er mit `200`, damit niemand Token durchprobieren kann.

In diesen Fällen lehnt er die Anfrage ab:

- `400` `invalid_request`: `token` fehlt, oder bei einer Public-App fehlt `client_id`.
- `400` `invalid_grant`: Das Token gehört zu einer anderen Public-App.
- `401` `invalid_client`: Das Secret ist falsch oder fehlt, oder das Token gehört zu einer anderen Confidential-App.

## Step-up {#step-up}

Eine sicherheitsrelevante Aktion erfordert eine [erhöhte Berechtigung](/docs/security/authentication/#why-leapmux-asks-for-your-password-again): Der Benutzer muss seine Identität in einem Browser erneut nachweisen. Ohne erhöhte Berechtigung antwortet die API mit `400`, dem Code `failed_precondition` und dem Header `Leapmux-Elevation-Required: 1`. Wenn die [Registrierung Step-up erlaubt](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation), kann die App darum bitten. Die App erhält kein neues Token. Für die bestehenden Zugangsdaten der App gilt die erhöhte Berechtigung {{< duration elevation-window >}} lang. Jede sicherheitsrelevante Aktion verlängert diese Zeit, auf insgesamt höchstens {{< duration elevation-cap >}}.

Bei [sechs Administratoraktionen](/docs/security/authentication/#elevation-on-the-command-line), zum Beispiel dem Erstellen eines Kontos, hilft Step-up einer App nicht. Die Antwort hat dann keinen solchen Header.

Der Weg hängt davon ab, wie die App ihre Zugangsdaten erhalten hat.

**Mit einem Gerätecode oder von einem Administrator:**

1. Senden Sie `POST /oauth/step-up` mit dem Zugriffstoken im Header `Authorization`. Die Antwort hat dieselben Felder wie bei der [Geräteautorisierung](#device-authorization).
2. Zeigen Sie dem Benutzer die Seite und den Code an.
3. Fragen Sie `/oauth/token` mit dem Gerätecode ab, bis die Antwort `{"elevated": true}` ist.
4. Wiederholen Sie die Aktion.

**Mit einem Autorisierungscode:**

1. Öffnen Sie `/oauth/authorize` wie unter [Autorisierungscode mit PKCE](#authorization-code-with-pkce) beschrieben, ohne `scope` und mit `step_up=token:<token_id>`.
2. Tauschen Sie den Code bei `/oauth/token` ein. Senden Sie dabei auch das Zugriffstoken der Zugangsdaten im Header `Authorization`. Eine Confidential-App sendet ihr Secret hier im Formular.
3. Die Antwort ist `{"elevated": true}`. Wiederholen Sie die Aktion.

Antworten auf einen Step-up-Code bei `/oauth/token`:

| Antwort | Bedeutung |
| --- | --- |
| `401` `invalid_token` | Das Zugriffstoken fehlt oder ist ungültig. Der Code bleibt gültig, Sie können es also erneut versuchen. |
| `400` `invalid_grant` | Das Zugriffstoken gehört zu anderen Zugangsdaten, oder die Zugangsdaten gelten nicht mehr. |

Antworten von `/oauth/step-up`:

| Antwort | Bedeutung |
| --- | --- |
| `401` `invalid_token` | Das Zugriffstoken fehlt, ist falsch oder gilt nicht mehr. |
| `403` `unauthorized_client` | Die App darf Step-up nicht verwenden. |
| `400` `browser_step_up_required` | Die Zugangsdaten stammen aus einem Autorisierungscode. Verwenden Sie den zweiten Weg. |
| `400` `unsupported_credential` | Die Zugangsdaten, die ein Worker für seine Tabs verwahrt, können keine erhöhte Berechtigung erhalten. |

LeapMux Desktop verwendet denselben Weg für seine Sitzung, mit `step_up=session:<session_id>`. Der Anmeldecode von LeapMux Desktop ergibt ein Sitzungs-Cookie und `{"signed_in": true}` anstelle von Token.

## Fehler {#errors}

Die meisten Fehler sind JSON, wie in RFC 6749:

```json
{ "error": "invalid_grant", "error_description": "code expired or already consumed" }
```

| Status | Body | Wann |
| --- | --- | --- |
| `400` | JSON mit `invalid_request`, `invalid_grant`, `invalid_scope`, `unauthorized_client`, `unsupported_grant_type` oder einem Code aus den Tabellen oben | Die Anfrage ist in dieser Form nicht möglich. |
| `400` | JSON mit `invalid_client_metadata` oder `invalid_redirect_uri` | `/oauth/register` lehnt ein Feld ab. |
| `400` | Text | Die Formulardaten sind fehlerhaft, oder der Code auf `/oauth/device` ist unbekannt. |
| `401` | JSON mit `invalid_client` oder `invalid_token`, dazu der Header `WWW-Authenticate` | Der Hub akzeptiert die App oder das Zugriffstoken nicht. |
| `401` | Text, `not authenticated` | Ein `POST` an `/oauth/consent` oder `/oauth/device` ohne Anmeldung. |
| `403` | JSON mit `access_denied` oder `unauthorized_client` | Die Registrierung ist deaktiviert, oder die App darf Step-up nicht verwenden. |
| `403` | Seite oder Text | Der Benutzer muss zuerst seine Identität bestätigen, oder er darf keine `admin:`-Berechtigung erteilen. |
| `405` | Text, `method not allowed` | Falsche HTTP-Methode. |
| `413` | JSON mit `invalid_client_metadata` | Die Registrierung ist größer als 16 KiB. |
| `429` | JSON mit `slow_down` | Zu viele Anfragen von einer IP-Adresse. Der Hub erlaubt 600 in 10 Minuten für alle `/oauth/`-Endpunkte, die keine Anmeldung in einem Browser erfordern. |
| `500` | Text, `internal server error` | Ein Fehler im Hub. Versuchen Sie es erneut. |
| `503` | JSON mit `server_error` | Der Hub kennt seine eigene Adresse nicht. |

Die Fehler bei `/oauth/authorize` gehen als `error` und `error_description` an Ihre Weiterleitungsadresse, außer bei einer falschen `client_id` oder `redirect_uri`. Neben den Codes oben kann `error` auch `access_denied` oder `unsupported_response_type` sein.

## Verwandte Seiten {#related}

- Die Seite [Eine App für LeapMux entwickeln](/docs/guides/build-an-app/) zeigt von Anfang bis Ende, wie eine App diese Anfragen verwendet.
- Die Seite [App-Autorisierung](/docs/self-hosting/app-authorization/) führt jede Berechtigung auf.
- Die Seite [Zugriff beenden](/docs/security/end-access/) erklärt, wie ein Benutzer den Zugriff Ihrer App beendet.
