---
title: "Anmeldeanbieter"
description: "Anmeldung am LeapMux-Hub mit GitHub, Google, Apple oder Ihrem Unternehmenskonto (OpenID Connect) einrichten und das Client-Secret aktuell halten."
type: docs
weight: 9
source_blob: cb67998902dc594c17e8db3ac290a8987c4c4df2
---

Diese Seite zeigt, wie Sie einen Anbieter wie GitHub oder Ihr Unternehmenskonto hinzufügen, damit sich Personen ohne LeapMux-Passwort an Ihrem Hub anmelden können. Der Solo-Modus hat ein einziges Konto und keine Anbieter.

## Bevor Sie beginnen {#before-you-start}

- Der Hub hat eine Adresse mit HTTPS, und die Einstellung `public_url` enthält diese Adresse. Der Anbieter leitet Personen dorthin zurück. Siehe [Reverse-Proxy](/docs/self-hosting/reverse-proxy/).
- Sie sind Administrator und haben sich über den Befehl `leapmux` [mit Administratorberechtigungen angemeldet](/docs/self-hosting/admin-cli/#sign-in). Sie benötigen `admin:settings`. In den Einstellungen gibt es keine Seite für Anbieter.
- Sie können beim Anbieter eine Anwendung registrieren.

**Entscheiden Sie, wer ein Konto erstellen kann.** Standardmäßig benötigt eine Person ein Konto, das bereits vorhanden ist. Wenn jede Person, die ein Konto beim Anbieter hat, ein neues Konto auf dem Hub erhalten darf, öffnen Sie die Registrierung:

```bash
leapmux admin settings set signup_enabled true
```

Bei geschlossener Registrierung funktioniert ein Anbieter nur für Personen, die bereits ein Konto mit derselben bestätigten E-Mail-Adresse haben. Siehe [Konten und E-Mail-Adressen](#accounts-and-email-addresses).

## Einen Anbieter hinzufügen {#add-a-provider}

Der Anbieter benötigt die Callback-Adresse von LeapMux, und diese Adresse enthält eine ID, die LeapMux erstellt. Sie erstellen die Anwendung deshalb zuerst mit einer vorläufigen Callback-Adresse und korrigieren die Adresse am Ende.

1. Registrieren Sie beim Anbieter eine Anwendung. Wählen Sie als Typ „Webanwendung“. Wenn das Formular eine Callback-Adresse verlangt, geben Sie vorläufig `https://hub.example.com/` ein.
2. Kopieren Sie die Client-ID und das Client-Secret vom Anbieter.
3. Fügen Sie Ihrem Hub den Anbieter mit dem Befehl für seinen Typ hinzu. Ersetzen Sie die Werte.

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
{{< tab name="Unternehmenskonto (OIDC)" >}}
```bash
leapmux admin idp add --type oidc --name "Example SSO" \
  --issuer-url https://login.example.com \
  --client-id <client-id> --client-secret <client-secret> \
  --trust-email=true
```
{{< /tab >}}
{{< /tabs >}}

4. Kopieren Sie die ID, die der Befehl ausgibt.
5. Setzen Sie die Callback-Adresse beim Anbieter auf diesen Wert, mit Ihrem Hostnamen und der ID:

   ```text
   https://hub.example.com/auth/idp/<provider-id>/callback
   ```

6. Öffnen Sie die Anmeldeseite Ihres Hubs in einem privaten Browserfenster. Die Seite zeigt eine Schaltfläche für den Anbieter. Klicken Sie darauf und melden Sie sich als eine Person an, die ein Konto auf dem Hub hat, oder als neue Person, wenn die Registrierung offen ist.

Der Anbieter funktioniert sofort, ohne einen Neustart des Hubs.

Bei Google, Apple und OIDC liest der Hub zuerst `<issuer-url>/.well-known/openid-configuration`. Der Hub benötigt deshalb Zugriff auf diese Adresse, auch später.

### Die vier Typen {#the-four-types}

| `--type` | Für | Standardname | Standard-Scopes | Vertraut der E-Mail-Adresse |
| --- | --- | --- | --- | --- |
| `github` | GitHub | `GitHub` | `read:user user:email` | Ja |
| `google` | Google | `Google` | `openid profile email` | Ja |
| `apple` | Mit Apple anmelden | `Apple` | `openid name email` | Ja |
| `oidc` | Jeden anderen OpenID-Connect-Anbieter, zum Beispiel Okta, Keycloak oder Auth0 | Sie müssen `--name` angeben | `openid profile email` | Sie müssen `--trust-email` angeben |

Sie können mehrere Anbieter desselben Typs hinzufügen. Jeder hat eine eigene ID, eine eigene Schaltfläche und eine eigene Callback-Adresse. Wenn Sie `--scopes` angeben, behalten Sie den Scope für die E-Mail-Adresse bei.

Der Hub lehnt eine Anmeldung ohne bestätigte E-Mail-Adresse ab. Ein OpenID-Connect-Anbieter muss deshalb den Claim `email_verified` mit dem Wert `true` senden, auch mit `--trust-email=false`. Nicht jeder Unternehmensanbieter sendet diesen Claim. Prüfen Sie dies daher zuerst.

Die Seite [`leapmux admin idp add`](/docs/reference/commands/admin/#leapmux-admin-idp-add) führt jede Option auf.

### Mit Apple anmelden {#sign-in-with-apple}

- **Verwenden Sie `--type apple`, nicht `oidc`.** Apple sendet seine Antwort als Formular (`response_mode=form_post`), und nur dieser Typ fordert das standardmäßig an. Fügen Sie für einen anderen Anbieter, der ein Formular benötigt, `--response-mode form_post` hinzu.
- **HTTPS ist erforderlich.** Der Browser sendet das Cookie für diese Art von Antwort nur über HTTPS.
- **Das Client-Secret läuft ab.** Apple verwendet ein Token (JWT), das Sie selbst mit ES256 signieren. Es ist höchstens 6 Monate gültig. [Ersetzen Sie das Secret](#replace-a-client-secret), bevor es abläuft.

## Konten und E-Mail-Adressen {#accounts-and-email-addresses}

`--trust-email` entscheidet, ob LeapMux der E-Mail-Adresse vertraut, die der Anbieter sendet:

| | `--trust-email=true` | `--trust-email=false` |
| --- | --- | --- |
| Die Person hat ein Konto mit derselben bestätigten Adresse | Der Hub verknüpft den Anbieter mit diesem Konto und meldet die Person an. | Der Hub verknüpft das Konto nicht. |
| Die Person ist neu, und die Registrierung ist offen | Die Person wählt einen Benutzernamen. Die Adresse des neuen Kontos gilt als bestätigt. | Die Person wählt einen Benutzernamen. Wenn der Hub E-Mails senden kann, muss die Person die Adresse bestätigen. |
| Die Person ist neu, und die Registrierung ist geschlossen | Der Hub lehnt die Anmeldung ab. | Der Hub lehnt die Anmeldung ab. |

{{< callout type="warning" >}}
Verwenden Sie `--trust-email=true` nur für einen Anbieter, der E-Mail-Adressen tatsächlich prüft, zum Beispiel für den Ihres eigenen Unternehmens. Bei einem Anbieter, der dies nicht tut oder bei dem jeder eine Organisation erstellen kann, kann eine fremde Person die Adresse einer anderen Person eintragen und in deren Konto gelangen.
{{< /callout >}}

Eine angemeldete Person kann in den Einstellungen keinen Anbieter hinzufügen. Unter **Preferences → Account → Linked accounts** werden die Verknüpfungen angezeigt und lassen sich nur entfernen.

## Anbieter verwalten {#manage-providers}

```bash
leapmux admin idp list
leapmux admin idp disable <provider-id>
leapmux admin idp enable <provider-id>
```

Ein deaktivierter Anbieter hat keine Schaltfläche, und niemand kann sich mit ihm anmelden. Die Verknüpfungen bleiben erhalten, sodass `enable` alles wiederherstellt.

### Ein Client-Secret ersetzen {#replace-a-client-secret}

```bash
leapmux admin idp rotate-secret <provider-id> --client-secret <new-secret>
```

Das neue Secret funktioniert sofort. Die ID, die Callback-Adresse und alle Verknüpfungen bleiben erhalten.

### Einen anderen Wert ändern {#change-another-value}

Sie können nur das Secret ändern und den Anbieter aktivieren und deaktivieren. Für einen anderen Wert, zum Beispiel den Namen, die Scopes oder `--trust-email`, entfernen Sie den Anbieter und fügen Sie ihn wieder hinzu. Er hat dann eine neue ID. Ändern Sie deshalb auch die Callback-Adresse beim Anbieter.

### Einen Anbieter entfernen {#remove-a-provider}

{{< callout type="warning" >}}
Dies löscht jede Verknüpfung zwischen einem Konto und dem Anbieter. Ein neuer Anbieter mit denselben Einstellungen stellt die Verknüpfungen nicht wieder her.
{{< /callout >}}

```bash
leapmux admin idp remove <provider-id>
```

Der Hub verweigert dies, wenn sich eine Person auf keinem anderen Weg anmelden kann. Legen Sie zuerst mit [`leapmux admin user reset-password`](/docs/self-hosting/admin-cli/#reset-a-password) für jede dieser Personen ein Passwort fest. Mit `--force` entfernt der Befehl den Anbieter trotzdem. Diese Personen sind dann ausgesperrt, bis sie den Zugriff auf ihr Konto wiederherstellen oder Sie ihr Passwort zurücksetzen.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### Der Anbieter zeigt einen Fehler zur Weiterleitungsadresse {#the-provider-shows-an-error-about-the-redirect-address}

Die Callback-Adresse beim Anbieter unterscheidet sich von der Adresse, die der Hub sendet. Vergleichen Sie das Schema, den Host, den Port und die ID. `leapmux admin idp list` gibt die ID aus.

Wenn die Adresse mit `http://localhost` beginnt, kennt der Hub seine öffentliche Adresse nicht. Legen Sie `public_url` fest und versuchen Sie es dann erneut:

```bash
leapmux admin settings set public_url https://hub.example.com
```

### `add` meldet „issuer validation failed“ {#add-says-issuer-validation-failed}

Der Hub kann die Konfiguration des Anbieters nicht lesen. Prüfen Sie `--issuer-url` und prüfen Sie, ob der Hub diese Adresse erreichen kann:

```bash
curl https://login.example.com/.well-known/openid-configuration
```

Lassen Sie `--issuer-url` für Google und Apple weg.

### Die Seite meldet „sign-up is disabled; no existing account linked to this identity“ {#the-page-says-sign-up-is-disabled-no-existing-account-linked-to-this-identity}

Kein Konto hat die bestätigte E-Mail-Adresse dieser Person, und die Registrierung ist geschlossen. Wählen Sie eine dieser Möglichkeiten. Für die letzten beiden benötigt der Anbieter `--trust-email=true`. Der Hub verknüpft das Konto dann bei der nächsten Anmeldung.

- **Für jede neue Person:** Öffnen Sie die Registrierung mit `leapmux admin settings set signup_enabled true`.
- **Für eine einzelne neue Person:** Erstellen Sie ein Konto mit `leapmux admin user create <username> --email <address> --email-verified`.
- **Für ein Konto ohne E-Mail-Adresse,** zum Beispiel den ersten Administrator aus `leapmux recover create-admin`: Fügen Sie die Adresse mit `leapmux admin user update <user> --email <address> --email-verified true` hinzu.

### Die Seite meldet, dass der Anbieter keine E-Mail-Adresse zurückgegeben hat {#the-page-says-that-the-provider-did-not-return-an-email-address}

Der Scope für die E-Mail-Adresse fehlt, oder der Anbieter meldet für diese Person keine bestätigte Adresse. Behalten Sie `user:email` für GitHub und `openid email` für die anderen Typen bei. Ein OpenID-Connect-Anbieter muss außerdem den Claim `email_verified` mit dem Wert `true` senden.

### „Mit Apple anmelden“ funktioniert nach einigen Monaten nicht mehr {#sign-in-with-apple-stopped-after-some-months}

Das Client-Secret ist abgelaufen. Signieren Sie ein neues Token und [ersetzen Sie das Secret](#replace-a-client-secret).

### Nach einer Änderung des Verschlüsselungsschlüssels schlägt jede Anmeldung über einen Anbieter fehl {#every-sign-in-with-a-provider-fails-after-a-change-of-the-encryption-key}

Der laufende Hub kennt den neuen Schlüssel nicht. Starten Sie den Hub neu. Die richtige Reihenfolge finden Sie unter [Den Verschlüsselungsschlüssel rotieren](/docs/security/encryption-and-data/#rotate-the-encryption-key).

## Verwandte Seiten {#related}

- Die Seite [Konto und verbundene Apps](/docs/preferences/account/) zeigt die Anmeldung aus der Sicht des Benutzers.
- Die Seite [Einen laufenden Hub verwalten](/docs/self-hosting/admin-cli/) enthält die Befehle für Konten und Einstellungen.
- Die Seite [App-Autorisierung](/docs/self-hosting/app-authorization/) behandelt die andere Richtung: Programme, die ein Konto Ihres Hubs verwenden.
