---
title: "Einen laufenden Hub verwalten"
description: "Einen LeapMux-Hub mit leapmux admin verwalten: Einstellungen ändern, Konten erstellen, Passwörter zurücksetzen, Zugriff beenden, Token für Skripte ausstellen."
type: docs
weight: 11
source_blob: 3ed0e788b9a1e3a7cdcc1988ed019591c998b275
---

Diese Seite zeigt die häufigsten Aufgaben eines Administrators. Alle verwenden `leapmux admin`. Dieser Befehl arbeitet von jedem Computer aus mit einem laufenden Hub.

Einen Teil dieser Aufgaben können Sie auch in der App erledigen: Unter **Preferences → Administration** ändern Sie die Einstellungen des Hubs und seine [Hub-weiten Apps](/docs/self-hosting/app-authorization/). Für Konten, Sitzungen, Worker anderer Personen, Token und Anmeldeanbieter benötigen Sie die Befehle auf dieser Seite.

Wenn der Hub nicht startet oder wenn sich kein Administrator anmelden kann, verwenden Sie stattdessen die Seite [Zugriff wiederherstellen](/docs/self-hosting/recover/). Wie Sie auf einem neuen Hub den ersten Administrator anlegen, beschreibt der Abschnitt [Den ersten Administrator erstellen](/docs/self-hosting/recover/#create-the-first-administrator).

## Anmelden {#sign-in}

Überspringen Sie diesen Abschnitt auf dem Computer, auf dem LeapMux im Solo-Modus läuft. Dort benötigen die Befehle keine Anmeldung.

{{< callout type="warning" >}}
Eine neue Anmeldung ersetzt die gespeicherte Anmeldung für denselben Hub samt deren Berechtigungen. Wenn Sie sich nur mit `admin:`-Berechtigungen anmelden, funktionieren Ihre anderen `leapmux`-Befehle nicht mehr. Bewahren Sie die Anmeldung als Administrator deshalb in einem eigenen Ordner auf, wie hier gezeigt.
{{< /callout >}}

1. Richten Sie in einer Shell außerhalb von LeapMux einen zweiten Befehl mit eigenen Einstellungen und eigener Anmeldung ein. Fügen Sie die Zeile in die Startdatei Ihrer Shell ein, damit der Befehl dauerhaft verfügbar ist:

   ```bash
   alias leapmux-admin='LEAPMUX_CONTROL_CONFIG_DIR=~/.leapmux-admin leapmux'
   ```

2. Melden Sie sich mit den Berechtigungen an, die Sie benötigen. Ihr Webbrowser öffnet sich, und Sie bestätigen dort die Anmeldung:

   ```bash
   leapmux-admin auth login --hub https://hub.example.com \
     --scope "admin:read admin:settings admin:users admin:workers admin:apps"
   ```

3. Prüfen Sie das Ergebnis:

   ```bash
   leapmux-admin admin user list
   ```

   Der erste Verwaltungsbefehl öffnet Ihren Browser erneut, weil die Verwaltung eine [erhöhte Berechtigung](/docs/security/authentication/#why-leapmux-asks-for-your-password-again) erfordert. Klicken Sie dort auf **Verify**. Danach gibt der Befehl die Liste der Konten aus.

Fügen Sie auf einem Computer ohne Webbrowser in Schritt 2 `--device-code` hinzu. Der Befehl gibt dann eine Adresse und einen Code für einen Browser auf einem anderen Gerät aus.

Der Rest dieser Seite verwendet `leapmux admin`. Verwenden Sie `leapmux-admin admin`, wenn Sie den zweiten Befehl eingerichtet haben.

`leapmux admin` verweigert die Ausführung in einem Tab in LeapMux, damit kein Agent den Hub versehentlich verwaltet. Speichern Sie keine Anmeldung als Administrator unter einem Betriebssystemkonto, unter dem Agents laufen, denn ein Agent kann die Dateien dieses Kontos lesen.

## Eine Einstellung ändern {#change-a-setting}

```bash
leapmux admin settings list
leapmux admin settings get smtp
leapmux admin settings set signup_enabled true
```

Eine Einstellung mit mehreren Feldern erwartet JSON. `set` ändert nur die Felder, die Sie angeben:

```bash
leapmux admin settings set smtp '{"host": "smtp.example.com", "from_address": "leapmux@example.com"}'
```

Ein Secret geben Sie mit `set-secret` an. Der Hub verschlüsselt es, und kein Befehl zeigt es wieder an:

```bash
leapmux admin settings set-secret smtp '{"password": "<password>"}'
```

`leapmux admin settings reset <key>` stellt den Standardwert wieder her. Die Ausgabe jedes Befehls zeigt, ob die Änderung sofort (`hot`) oder nach einem Neustart (`restart`) wirksam wird. Die [Konfigurationsreferenz](/docs/self-hosting/configuration-reference/) führt jeden Schlüssel auf.

## Ein Konto erstellen {#create-an-account}

```bash
leapmux admin user create alice --email alice@example.com
```

Der Befehl fragt nach einem Passwort. Teilen Sie der Person dieses Passwort mit und bitten Sie die Person, es unter **Preferences → Account** zu ändern.

- Wenn der Hub E-Mails sendet, fügen Sie `--email-verified` hinzu, sofern Sie wissen, dass die Adresse stimmt. Andernfalls muss die Person sie bei der ersten Anmeldung bestätigen.
- Um einen weiteren Administrator zu erstellen, fügen Sie `--admin` hinzu.

Statt mit diesem Passwort können sich Personen auch über einen [Anbieter](/docs/self-hosting/sign-in-providers/) wie GitHub anmelden.

## Ein Konto ändern {#change-an-account}

```bash
leapmux admin user get alice
leapmux admin user update alice --display-name "Alice Kim"
leapmux admin user grant-admin alice
leapmux admin user revoke-admin alice
```

Ein Hub behält immer mindestens einen Administrator und weigert sich, den letzten zu entfernen. Um sich selbst die Administratorrechte zu entziehen, fügen Sie `--force` hinzu.

## Ein Passwort zurücksetzen {#reset-a-password}

{{< callout type="warning" >}}
Dies beendet jede Sitzung der Person, macht alle Zugangsdaten ihrer Apps ungültig und löscht jeden ihrer Passkeys. Wenn Sie Ihr eigenes Passwort zurücksetzen, endet auch Ihre eigene Anmeldung.
{{< /callout >}}

```bash
leapmux admin user reset-password alice
```

Der Befehl fragt nach dem neuen Passwort. Die Worker der Person bleiben verbunden, weil sie eigene Zugangsdaten haben.

## Zugriff beenden {#end-access}

| Aufgabe | Befehl |
| --- | --- |
| Eine einzelne Sitzung beenden | `leapmux admin session revoke <session>` |
| Alle Sitzungen einer Person beenden und alle Zugangsdaten ihrer Apps ungültig machen | `leapmux admin session revoke-user alice` |
| Die Zugangsdaten einer einzelnen App oder ein Diensttoken ungültig machen | `leapmux admin api-token revoke <token>` |
| Ein Delegierungstoken ungültig machen, also die Zugangsdaten der Tabs auf einem Worker | `leapmux admin delegation-token revoke <token>` |
| Einen Worker entfernen | `leapmux admin worker deregister <worker>` |
| Einen unbenutzten Registrierungsschlüssel ungültig machen | `leapmux admin worker reg-key revoke <key>` |
| Ein Konto löschen | `leapmux admin user delete alice` |

Die ID finden Sie mit dem Befehl `list` derselben Gruppe, zum Beispiel `leapmux admin session list --user alice`.

`user delete` löscht auch die Workspaces der Person und entfernt alle Worker der Person vom Hub. Die Dateien auf diesen Rechnern bleiben erhalten. Um einen Administrator zu löschen, fügen Sie `--force` hinzu.

Folgen Sie bei einem Diebstahl dem Abschnitt [Ein Gerät wurde gestohlen](/docs/security/end-access/#a-device-was-stolen).

## Ein Token für ein Skript ausstellen {#issue-a-token-for-a-script}

Ein Skript, zum Beispiel ein CI-Job, kann sich nicht mit einem Browser anmelden. Ein Administrator stellt dafür mit `leapmux admin api-token issue` ein Token aus.

Die Befehle finden Sie unter [Ein Token erstellen](/docs/guides/run-in-ci/#1-create-a-token) auf der Seite „Agents aus der CI heraus starten“. Diese Befehle eignen sich für jedes Skript, wenn Sie das Konto, den Namen und die Berechtigungen anpassen. Die Befehle verwenden eine eigene Anmeldung, weil `leapmux-admin` nur `admin:`-Berechtigungen hat und eine Anmeldung kein Token ausstellen kann, das mehr erlaubt als sie selbst.

Es gelten diese Regeln:

- **Konto:** Ein Token erreicht nur die Worker und Workspaces seines eigenen Kontos. Ein neues Konto wie `ci-bot` hat keinen Worker, daher erreicht sein Token nichts. Registrieren Sie zuerst einen Worker mit diesem Konto.
- **Gültigkeitsdauer:** Geben Sie immer `--ttl` an, die Gültigkeitsdauer in Sekunden. Das Token erneuert sich nicht selbst. Ein neues Passwort für das Konto macht es ungültig. Ohne `--ttl` gilt es so lange, wie Ihre eigene Anmeldung noch gelten kann, höchstens {{< duration absolute-cap >}}. Nur im Solo-Modus gilt ein Token ohne `--ttl` {{< duration access-token >}} und hat ein Refresh-Token für die [OAuth-API](/docs/reference/oauth-api/#refresh-a-token).
- **Berechtigungen:** Erlauben Sie nur, was das Skript benötigt. Die Seite [App-Autorisierung](/docs/self-hosting/app-authorization/) erklärt jede Berechtigung. Ohne `--scope` erhält das Token alle Berechtigungen außer den `admin:`-Berechtigungen und `worker:setup`.
- **Verwendung:** Das Skript meldet sich mit `leapmux auth login --hub <url> --with-token` an. Dieser Befehl liest das Token von der Standardeingabe.
- **Ende:** Das Skript darf `leapmux auth logout` nicht ausführen, weil dieser Befehl das Token auf dem Hub ungültig macht.
- **Verwaltung:** Planen Sie in einem Skript keine `leapmux admin`-Befehle ein. Diese Befehle erfordern eine erhöhte Berechtigung, und die muss eine Person in einem Browser bestätigen. [Sechs dieser Befehle](/docs/security/authentication/#elevation-on-the-command-line) verweigert der Hub für jedes Diensttoken.

Wenn der Hub E-Mails senden kann, erhält der Inhaber des Kontos zu jedem neuen Token eine Nachricht.

## Worker und Netzwerk ansehen {#look-at-workers-and-the-network}

```bash
leapmux admin worker list
leapmux admin network status
```

- `worker list` zeigt die Worker aller Personen. Der Status `active` bedeutet, dass der Worker registriert ist. Die Spalte `ONLINE` zeigt, ob er gerade verbunden ist, und `LAST SEEN` zeigt den Zeitpunkt seiner letzten Verbindung.
- `network status` zeigt jede Adresse, auf der der Hub Verbindungen annimmt, woher die Adresse stammt, und einen Fehler, wenn der Hub sie nicht öffnen konnte.

## Das Captcha und die Ratenlimits ändern {#change-the-captcha-and-the-rate-limits}

```bash
leapmux admin captcha get
leapmux admin captcha set --provider turnstile --site-key <site-key> --secret <secret>
leapmux admin captcha disable
```

`--provider` akzeptiert `altcha` (den Standard), `recaptcha_v3` und `turnstile`. Ein Wechsel des Anbieters aktiviert außerdem das Captcha. Wenn Sie `--provider` weglassen, ändert `set` die Werte des aktuellen Anbieters und aktiviert das Captcha nicht.

```bash
leapmux admin rate-limit list
leapmux admin rate-limit set login_anonymous --max-attempts 5 --window 900
```

`set` aktiviert kein Limit, das Sie deaktiviert haben. Verwenden Sie dafür `leapmux admin rate-limit enable <operation>`. Die [Konfigurationsreferenz](/docs/self-hosting/configuration-reference/) zeigt, was jedes Limit zählt.

## Eine ID angeben {#how-to-write-an-id}

- **Ein Benutzer:** der Benutzername, die ID oder mindestens die ersten 4 Zeichen der ID. `username:<name>` und `id:<id>` lassen jeweils nur eine dieser Formen zu.
- **Eine App, ein Anmeldeanbieter oder ein API-Token:** die ID, mindestens ihre ersten 4 Zeichen oder der Name.
- **Ein Worker, eine Sitzung, ein Registrierungsschlüssel oder ein Delegierungstoken:** die ID oder mindestens ihre ersten 4 Zeichen. Ein Name funktioniert hier nicht.

## Verwandte Seiten {#related}

- Die Seite [`leapmux admin`](/docs/reference/commands/admin/) führt alle Befehle und Optionen auf.
- Die Seite [Zugriff wiederherstellen](/docs/self-hosting/recover/) beschreibt den Weg ohne laufenden Hub.
- Die Seite [Anmeldung und erhöhte Berechtigung](/docs/security/authentication/) erklärt, warum ein Befehl den Browser öffnet.
- Die Seite [Worker verwalten](/docs/self-hosting/managing-workers/) zeigt, wie Sie einen Worker per Skript registrieren und wie Sie ihn entfernen.
