---
title: "Zugriff wiederherstellen"
description: "Erstellen Sie mit leapmux recover den ersten Administrator eines Hubs, setzen Sie ein Passwort zurück und reparieren Sie die Schlüssel oder die Datenbank."
type: docs
weight: 13
source_blob: b38231b9c49830d7675716970d54c93ff7bad08c
---

`leapmux recover` repariert einen Hub, ohne dass Sie sich anmelden müssen. Verwenden Sie diesen Befehl, um den ersten Administrator zu erstellen, oder wenn sich kein Administrator anmelden kann. Solange der Hub läuft und sich ein Administrator anmelden kann, verwenden Sie stattdessen [`leapmux admin`](/docs/self-hosting/admin-cli/).

Die Befehle öffnen die Datenbank und die Schlüsseldatei direkt. Führen Sie sie auf dem Host des Hubs aus, mit dem Betriebssystemkonto, unter dem der Hub läuft. Wer dieses Konto verwenden kann, hat die volle Kontrolle über den Hub. Beschränken Sie deshalb den Zugriff auf dieses Konto.

## Den Hub auswählen {#select-the-hub}

Jeder Befehl muss die richtige Datenbank finden. Dies hängt davon ab, wie der Hub läuft:

| Der Hub | Jedem Befehl hinzufügen |
| --- | --- |
| `leapmux daemon hub` mit dem Standard-Datenverzeichnis und der Standarddatenbank SQLite | Nichts |
| `leapmux daemon hub` mit einer Konfigurationsdatei, die `data_dir`, `storage` oder `encryption_key_path` festlegt | `--config <file>` |
| `leapmux daemon hub` mit eigenem `--data-dir` | Dasselbe `--data-dir` |
| `leapmux up` oder LeapMux Desktop im Solo-Modus | `--data-dir ~/.local/share/leapmux/solo/hub` |
| `leapmux daemon dev` | `--data-dir ~/.local/share/leapmux/dev/hub` |

- **Ohne `--config`** öffnet ein Befehl `hub.db` und `encryption.key` im Datenverzeichnis. Er bricht ab, wenn die Standard-Konfigurationsdatei, zum Beispiel `~/.config/leapmux/hub/hub.yaml`, oder eine Variable mit dem Präfix `LEAPMUX_HUB_` eine andere Datenbank, eine andere Schlüsseldatei oder ein anderes Datenverzeichnis festlegt. Die Meldung enthält den genauen Befehl, den Sie stattdessen ausführen müssen. Eine Konfigurationsdatei, die nur andere Optionen wie `listen` festlegt, führt nicht zum Abbruch.
- **Mit `--config`** liest ein Befehl die Datei und die Variablen mit dem Präfix `LEAPMUX_HUB_`, so wie es der Hub tut. Nur auf diesem Weg erreichen Sie einen Hub mit PostgreSQL, MySQL oder einem anderen Datenbankserver. Fügen Sie im Solo- und im Dev-Modus auch `--data-dir` hinzu, weil der Hub seine Dateien dort in `hub/` hat.

Ein Befehl kennt weder eine Konfigurationsdatei an einem anderen Ort noch die Datenbankoptionen, die Sie `leapmux daemon hub start` übergeben haben. Übergeben Sie ihm diese Datei mit `--config` oder schreiben Sie die Optionen zuerst in eine Konfigurationsdatei.

{{< callout type="warning" >}}
Im Solo- und im Dev-Modus bewahrt der Hub seine Dateien im Verzeichnis `hub/` innerhalb des Datenverzeichnisses auf.

Das Verzeichnis darüber, ohne `/hub`, ist der falsche Ort. Ein Befehl bricht dort ab, und seine Meldung enthält den genauen Befehl, den Sie stattdessen ausführen müssen.
{{< /callout >}}

## Den ersten Administrator erstellen {#create-the-first-administrator}

Tun Sie dies auf einem neuen Hub, bevor andere Personen ihn erreichen können. Andernfalls wird die erste Person, die den Hub öffnet, zum Administrator.

```bash
leapmux recover create-admin alice
```

Der Befehl fragt nach einem Passwort und gibt `Created administrator "alice"` aus, zusammen mit der Angabe, welche Datenbank das Konto enthält. Er funktioniert vor dem ersten Start des Hubs und auch, während der Hub läuft. Melden Sie sich danach mit diesem Konto im Browser an.

- Übergeben Sie das Passwort in einem Skript mit `--password-stdin` über die Standardeingabe. Ein Passwort in `--password` ist für andere Benutzer des Rechners sichtbar.
- Der Befehl verweigert die Ausführung, wenn es bereits einen Administrator gibt. Erstellen Sie weitere Konten mit [`leapmux admin user create`](/docs/self-hosting/admin-cli/#create-an-account).

## Ein Passwort zurücksetzen {#reset-a-password}

{{< callout type="warning" >}}
Dies löscht jeden Passkey des Kontos, beendet jede Sitzung und macht alle Zugangsdaten von Apps ungültig.
{{< /callout >}}

```bash
leapmux recover reset-password alice
```

Der Befehl fragt nach dem neuen Passwort. Sie müssen den Hub nicht stoppen. Ein laufender Hub beendet die alten Sitzungen innerhalb weniger Sekunden.

Das Konto des Solo-Modus heißt `solo`:

```bash
leapmux recover reset-password solo --data-dir ~/.local/share/leapmux/solo/hub
```

## Alle Befehle {#all-commands}

| Befehl | Der Hub darf laufen | Wirkung |
| --- | --- | --- |
| `create-admin <username>` | Ja | Erstellt den ersten Administrator. |
| `reset-password <user>` | Ja | Legt ein neues Passwort fest und beendet jeden Zugriff des Kontos. |
| `encryption-key rotate` | Ja. Starten Sie ihn nach dem Befehl neu. | Fügt `encryption.key` eine neue Schlüsselversion hinzu. |
| `encryption-key reencrypt` | Ja, aber erst nach dem Neustart, der auf `rotate` folgt | Stellt alle Daten auf die neueste Schlüsselversion um. |
| `encryption-key remove <version>` | Ja. Starten Sie ihn nach dem Befehl neu. | Entfernt eine alte Schlüsselversion, die keine Daten schützt. |
| `encryption-key rotate-pepper --yes` | Ja. Die Änderung wird mit dem nächsten Neustart wirksam. | Macht alle Zugangsdaten auf dem Hub ungültig. |
| `db path` | Ja | Gibt den Pfad der SQLite-Datei aus. Der Befehl gibt diesen Pfad auch aus, wenn der Hub eine andere Datenbank verwendet. |
| `db version` | Ja | Gibt die aktuelle und die neueste Version des Datenbankschemas aus. |
| `db migrate` | Stoppen Sie ihn zuerst | Aktualisiert das Schema auf die neueste Version. Der Hub tut dies bei jedem Start selbst, daher benötigen Sie diesen Befehl selten. |

Die vollständigen Abläufe für die Schlüsselbefehle finden Sie unter [Den Verschlüsselungsschlüssel rotieren](/docs/security/encryption-and-data/#rotate-the-encryption-key) und [Alle Zugangsdaten auf einmal ungültig machen](/docs/security/encryption-and-data/#end-every-credential-at-once). Die Seite [`leapmux recover`](/docs/reference/commands/recover/) führt jede Option auf.

{{< callout type="warning" >}}
`leapmux recover db migrate --to <version>` mit einer älteren Version kehrt zu diesem Schema zurück und kann Daten löschen. `--to 0` löscht jede Tabelle. Der Befehl verweigert beides, bis Sie `--yes` hinzufügen. Erstellen Sie zuerst eine [Sicherung](/docs/self-hosting/upgrade-backup-remove/).
{{< /callout >}}

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **`... selects the ..., but this command would use the ...`:** Der Hub verwendet eine andere Datenbank als dieser Befehl. Führen Sie den Befehl aus, den der Hinweis zeigt.
- **`encryption key file ... is missing, but the database already contains encrypted data`:** `create-admin` erstellt für eine vorhandene Datenbank niemals einen neuen Schlüssel. [Stellen Sie die Schlüsseldatei wieder her](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore).
- **`no encryption key file at ...`:** Der Befehl sucht im falschen Verzeichnis, oder der Hub wurde nie gestartet. Prüfen Sie das Verzeichnis unter [Den Hub auswählen](#select-the-hub).
- **`verify keyring`:** Die Schlüsseldatei gehört nicht zu dieser Datenbank. Siehe [Der Hub startet nach einer Wiederherstellung nicht](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore).
- **`an administrator already exists`:** Verwenden Sie `reset-password` für diesen Administrator.

## Verwandte Seiten {#related}

- Die Seite [Einen laufenden Hub verwalten](/docs/self-hosting/admin-cli/) beschreibt die alltäglichen Aufgaben.
- Die Seite [Verschlüsselung und Daten](/docs/security/encryption-and-data/) erklärt die Schlüsseldatei.
- Die Seite [Probleme mit Anmeldung und Daten beheben](/docs/troubleshooting/auth-and-data/) hilft bei einer fehlgeschlagenen Anmeldung.
