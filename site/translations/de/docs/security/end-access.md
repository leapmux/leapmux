---
title: "Zugriff beenden"
description: "Was beim Diebstahl eines Geräts zu tun ist und wie Sie den Zugriff von Apps, Browsern, Workern und Benutzern beenden oder alle Zugangsdaten des Hubs widerrufen."
type: docs
weight: 3
source_blob: e8f88c8fec1344b6b7e496a4ac219f2c1677a4d6
---

Diese Seite zeigt, was zu tun ist, wenn ein Gerät gestohlen wurde, und wie Sie jeden anderen Zugriff auf Ihr Konto oder auf einen Hub beenden.

## Ein Gerät wurde gestohlen {#a-device-was-stolen}

Führen Sie diese Schritte auf einem anderen Gerät und in dieser Reihenfolge aus. Wenn LeapMux auf dem Gerät nur im Solo-Modus lief, befand sich auch der Hub auf dem Gerät. Dann hilft nur Schritt 6.

1. **Entfernen Sie den Passkey des Geräts.** Öffnen Sie **Preferences → Account**. Klicken Sie unter **Passkeys** neben dem Passkey auf **Remove**. Tun Sie dies zuerst, weil ein Passkey auch nach einer Änderung des Passworts funktioniert. Wenn es Ihr einziger Passkey ist und Sie kein Passwort haben, fragt LeapMux hier nach einem neuen Passwort.
2. **Melden Sie den Worker des Geräts ab,** falls dort einer lief. Öffnen Sie im Abschnitt **Workers** der Seitenleiste das Menü des Rechners und wählen Sie **Deregister…**. Ohne diesen Schritt kann jemand mit den Dateien des Geräts weiterhin Zugangsdaten erhalten und damit in Ihrem Namen handeln. Nach dem Abmelden erhält das Gerät keine späteren Änderungen an den Titeln Ihrer Workspaces und am [gemeinsamen Gedächtnis](/docs/workspace/shared-memory/) mehr. Die Kopie, die es bereits hat, behält es. Wenn es Ihr einziger Rechner war, [verlieren Sie beides](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles). Die App fragt deshalb noch einmal nach.
3. **Ändern Sie Ihr Passwort.** Geben Sie unter **Password** ein neues Passwort ein und klicken Sie auf **Change Password**. Das beendet jede andere Sitzung und macht alle Zugangsdaten von Apps und jedes Diensttoken ungültig, auch jene, die der Dieb in der Zwischenzeit erstellt hat.
4. **Überprüfen Sie Ihr Konto.** Stellen Sie sicher, dass die E-Mail-Adresse, die Passkeys und die verknüpften Konten Ihnen gehören, dass **Sessions** nur die Sitzung mit der Markierung **This session** zeigt und dass Sie jeden Rechner unter **Workers** kennen.
5. **Prüfen Sie Ihre Automatisierungen auf jedem Worker.** Sehen Sie die Automatisierungen auf jedem Rechner durch und halten Sie jede an oder löschen Sie jede, die Sie nicht kennen. Eine Automatisierung läuft auf ihrem Worker weiter, nachdem Sie den Zugriff einer App oder eines Geräts beendet haben.
6. **Beenden Sie den Zugriff, den LeapMux nicht kontrolliert.** Auf dem Gerät befanden sich auch SSH-Schlüssel, Git-Token und die Anmeldungen Ihrer Coding-Agents. Widerrufen Sie alle diese Zugangsdaten beim jeweiligen Anbieter und entfernen Sie den SSH-Schlüssel des Geräts von Ihren anderen Rechnern.

**Wenn Sie sich nicht anmelden können** oder wenn LeapMux keinen Nachweis Ihrer Identität akzeptiert, [stellen Sie Ihr Konto wieder her](/docs/preferences/account/). Klicken Sie dafür auf der Anmeldeseite auf den Link **Can't sign in?**. Diesen Link gibt es nur, wenn der Hub E-Mails senden kann. Eine Wiederherstellung erledigt die Schritte 1 und 3 zusammen. Führen Sie danach Schritt 2 aus.

**Ein Administrator** kann die Schritte 1 bis 3 ebenfalls für Sie ausführen:

```bash
leapmux admin worker list --user alice
leapmux admin worker deregister <worker>
leapmux admin user reset-password alice
```

`reset-password` fragt nach einem neuen Passwort, löscht alle Passkeys des Benutzers und beendet alle seine Sitzungen. Außerdem macht der Befehl alle Zugangsdaten von Apps, alle Diensttoken und alle Delegierungstoken des Benutzers ungültig. Fügen Sie bei `admin worker deregister` die Option `--remove-only-copy` hinzu, wenn das Gerät der einzige Rechner des Benutzers war. Der Benutzer hat danach in LeapMux keine Workspace-Titel und kein gemeinsames Gedächtnis mehr.

Die Festplatte eines gestohlenen Workers enthält Unterhaltungen, Terminalausgaben, die Titel aller Ihrer Workspaces und das gemeinsame Gedächtnis, alles ohne Verschlüsselung. Verwenden Sie auf jedem Worker die Festplattenverschlüsselung des Betriebssystems.

## Eine einzelne Art von Zugriff beenden {#end-one-kind-of-access}

| Was Sie beenden möchten | In der App | Mit einem Befehl |
| --- | --- | --- |
| Eine App auf einem Computer oder ein Diensttoken | **Preferences → Apps → Revoke** | Für den Befehl `leapmux`: `leapmux auth logout` auf diesem Computer |
| Eine App überall | **Preferences → Apps → Disconnect** | |
| Einen Ihrer Browser oder LeapMux Desktop auf einem Computer | **Preferences → Account → Sessions → Sign Out** | `leapmux auth revoke-session <session>` |
| Alle Ihre anderen Browser und Desktop-Apps | **Preferences → Account → Sessions → Sign Out All Others** | |
| Alle Ihre Browser und Apps, mit Ausnahme des Browsers oder der App, die Sie gerade verwenden | **Preferences → Account → Change Password** | `leapmux auth change-password` |
| Einen Worker | **Deregister…** im Menü des Rechners | `leapmux worker deregister <worker>` |
| Einen Browser eines anderen Benutzers | | `leapmux admin session revoke <session>` |
| Alle Browser und Apps eines Benutzers | | `leapmux admin session revoke-user <user>` |
| Alle Browser, Apps und Passkeys eines Benutzers | | `leapmux admin user reset-password <user>` |
| Alle Zugangsdaten auf dem Hub | | [Den Pepper rotieren](/docs/security/encryption-and-data/#end-every-credential-at-once) |

Der Zugriff endet sofort. Der Hub schließt auch jede offene Verbindung, die die betroffenen Zugangsdaten verwendet. Eine App kann daher nicht über einen Kanal weiterlesen, den sie vorher geöffnet hat. Eine Änderung durch `leapmux recover` erreicht einen laufenden Hub innerhalb weniger Sekunden.

- **Ein neues Passwort** entfernt Ihre Passkeys nicht. Es beendet auch nicht den Zugriff eines Workers, denn ein Worker hat eigene Zugangsdaten.
- **Das Entfernen eines Passkeys** beendet keine Anmeldung, die mit diesem Passkey bereits erfolgt ist. Beenden Sie diese Anmeldung unter **Sessions**.
- **Das Beenden einer Sitzung** entfernt weder das Passwort noch den Passkey, mit dem sie gestartet wurde. Wer eines davon hat, kann sich erneut anmelden. Nach einem Diebstahl reicht dieser Schritt daher nicht aus.

## Verwandte Seiten {#related}

- Die Seite [Anmeldung und erhöhte Berechtigung](/docs/security/authentication/) erklärt alle Zugangsdaten und wie lange sie von sich aus gelten.
- Die Seite [Konto und verbundene Apps](/docs/preferences/account/) zeigt die Passkeys, das Passwort und die Apps in der App.
- Die Seite [Einen laufenden Hub verwalten](/docs/self-hosting/admin-cli/) enthält die Befehle für Benutzer und Token.
