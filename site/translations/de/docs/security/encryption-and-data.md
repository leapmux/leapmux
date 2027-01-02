---
title: "Verschlüsselung und Daten"
description: "Welche Daten LeapMux auf Hub, Worker und im Browser speichert, was davon verschlüsselt ist und wie Sie die Schlüsseldatei schützen und die Schlüssel rotieren."
type: docs
weight: 4
source_blob: 7fc4881b03a9e63333c25204230eb345c296287b
---

Diese Seite führt die Daten auf, die LeapMux auf einem Datenträger speichert, beschreibt den Schutz jedes Teils und zeigt, wie Sie die Schlüssel eines Hubs wechseln. Zu Daten auf ihrem Weg durch den Hub siehe [Vertrauensmodell](/docs/security/trust-model/).

## Wo Daten gespeichert werden {#where-data-is-stored}

### Auf dem Hub {#on-the-hub}

Der Hub speichert seine Daten in einer einzigen Datenbank. Standardmäßig ist das die Datei `hub.db` in seinem Datenverzeichnis. Einen Teil der Daten verschlüsselt der Hub. Der Schlüssel liegt in einer separaten Datei, `encryption.key`. Die Verschlüsselung hilft daher, wenn jemand nur die Datenbank kopiert. Sie hilft nicht, wenn jemand das gesamte Datenverzeichnis kopiert.

**Mit `encryption.key` verschlüsselt:**

- Passwort-Hashes, öffentliche Schlüssel von Passkeys und Kontoeinstellungen
- Die IP-Adresse und der Browser jeder Sitzung
- Der Verlauf der Layoutänderungen
- Anmeldeanbieter mit ihren Client-Secrets und registrierte Apps
- Die Namen und Berechtigungen der Zugangsdaten von Apps
- Alle Einstellungen des Hubs

Der Hub hasht ein Passwort mit Argon2id, bevor er den Hash verschlüsselt.

**Von Ihren Rechnern verschlüsselt,** sodass der Hub diese Daten nicht entschlüsseln kann, auch nicht mit `encryption.key`. Der Hub löscht sie, sobald sie {{< duration account-store-retention >}} alt sind, [mit einer Ausnahme](/docs/security/trust-model/#how-leapmux-protects-workspace-titles):

- Jede Änderung eines Workspace-Titels oder des [gemeinsamen Gedächtnisses](/docs/workspace/shared-memory/), bis jeder Ihrer Rechner sie hat
- Eine vollständige Kopie für einen Rechner, der auf eine solche Kopie wartet, mit allen Titeln, allen Einträgen und deren früheren Versionen

Der Abschnitt [Wie LeapMux die Titel von Workspaces schützt](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) beschreibt die Grenzen dieser Verschlüsselung.

**Nur als Digest gespeichert,** sodass niemand das Secret daraus wiederherstellen kann. Der Digest ist HMAC-SHA256 mit dem Pepper aus `encryption.key`:

- Sitzungs-Secrets, Zugangsdaten von Apps, Delegierungstoken und Autorisierungscodes
- Zugangsdaten von Workern und Registrierungsschlüssel
- Secrets von Confidential-Apps

**Nicht verschlüsselt,** weil der Hub diese Werte durchsucht, sortiert oder prüft:

- Benutzernamen, Anzeigenamen, E-Mail-Adressen und Identitäten bei verknüpften Anbietern
- IDs, Zeitstempel, Zähler und öffentliche Schlüssel von Workern
- Das aktuelle Layout: der Typ, der Worker und die Position jedes Tabs, die Ansicht von Datei- und Artefakt-Tabs und die Größe von Kacheln und Fenstern
- Die ID und die Versionsnummer jedes Titels und jedes Objekts im gemeinsamen Gedächtnis. Diese Angaben bleiben unbefristet gespeichert, auch nach dem Löschen.

Gerätecodes, Codes neuer Worker und nicht abgeschlossene Anmeldungen existieren nur im Arbeitsspeicher. Ein Neustart des Hubs macht sie ungültig.

Zwei Secrets, die nur einmal funktionieren, haben einen Digest ohne Pepper (SHA-256): der Link für die Kontowiederherstellung und ein Registrierungsschlüssel, den ein Worker bereits verwendet hat. Beide sind lange Zufallswerte.

### Auf einem Worker {#on-a-worker}

| Daten | Datei | Schutz |
| --- | --- | --- |
| Unterhaltungen, Nebenchats mit dem von Ihnen markierten Text und den Schritten zu jeder Antwort, Terminalausgabe, Artefakte, Worktree-Einträge, Nutzungsdaten, die Liste der SSH-Rechner, die Titel **aller** Ihrer Workspaces und das vollständige gemeinsame Gedächtnis | `worker.db` im Datenverzeichnis | Nicht verschlüsselt. Nur das Konto des Workers kann die Datei lesen (Dateimodus `0600`). |
| Der Schlüssel des Workers und seine Hub-Zugangsdaten | `credentials.json` im Datenverzeichnis | Nicht verschlüsselt, Dateimodus `0600`. Behandeln Sie die Datei wie ein Passwort. |
| Dieselben Secrets, solange eine Registrierung nicht abgeschlossen ist | `pending-registration.json` im Statusverzeichnis | Nicht verschlüsselt, Dateimodus `0600`. LeapMux löscht die Datei, wenn die Registrierung abgeschlossen ist oder wenn der Hub die Registrierung ablehnt. |

Der Worker löscht einen [Nebenchat](/docs/agents/side-chats/#find-a-side-chat-again) 30 Tage nach dessen letzter Frage.

Unterhaltungen, Nebenchats und Terminalausgaben können Quellcode und Passwörter enthalten. Aktivieren Sie auf jedem Worker die Festplattenverschlüsselung des Betriebssystems. Jeder Worker speichert außerdem die Titel und das gemeinsame Gedächtnis Ihres gesamten Kontos, wie der Abschnitt [Wo LeapMux das Gedächtnis und die Titel speichert](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles) beschreibt.

Ein Rechner, auf dem LeapMux einen Worker über SSH gestartet hat, speichert dieselben Dateien unter `~/.local/share/leapmux/ssh-worker/`. Die Liste der SSH-Rechner enthält Adressen, Optionen und die Pfade von Schlüsseldateien. Sie enthält nie einen privaten Schlüssel, eine Passphrase oder ein Passwort.

### Auf Ihrem Computer {#on-your-computer}

| Daten | Speicherort | Schutz |
| --- | --- | --- |
| Die Anmeldung des Befehls `leapmux` | Eine Datei für jeden Hub im [Statusverzeichnis des Befehls](/docs/reference/cli-reference/) | Nicht verschlüsselt, Dateimodus `0600`. Behandeln Sie die Datei wie ein Passwort. |
| SSH-Passwörter und Passphrasen, die LeapMux Desktop auf Ihren Wunsch speichert | Der Passwortspeicher des Betriebssystems: der macOS-Schlüsselbund (Keychain), die Anmeldeinformationsverwaltung (Credential Manager) von Windows oder Secret Service unter Linux | Durch das Betriebssystem geschützt. Ohne einen solchen Speicher speichert LeapMux nichts. |
| Die SSH-Rechner, die der Befehl `leapmux` ohne Hub verwendet | `ssh-hosts.json` im [Konfigurationsverzeichnis des Befehls](/docs/reference/cli-reference/) | Nicht verschlüsselt, Dateimodus `0600`. Die Datei enthält keinen Schlüssel und kein Passwort. |
| Einstellungen von LeapMux Desktop und ein Index der gespeicherten SSH-Passwörter | Zwei JSON-Dateien mit Dateimodus `0600` | Nicht verschlüsselt. Die Dateien enthalten kein Passwort und keinen Text einer SSH-Abfrage. |
| Die [Logdateien von LeapMux Desktop](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) | Der Ordner `desktop/logs` im [Statusverzeichnis](/docs/reference/cli-reference/#files-and-directories) | Nicht verschlüsselt, Dateimodus `0600`. LeapMux schreibt kein Passwort, kein Token und keinen Text eines Chats in diese Dateien. |

### Im Browser {#in-the-browser}

Ihr Webbrowser und LeapMux Desktop bewahren Daten auf, damit die App schnell startet. Diese Daten sind nicht verschlüsselt. Jedes Konto hat seine eigenen Daten.

| Daten | Wie lange sie ohne Nutzung gespeichert bleiben |
| --- | --- |
| Nachrichten und Code, die Sie angesehen haben | 7 Tage oder bis Ihre Sitzung endet oder sich jemand mit einem anderen Konto anmeldet |
| Nicht gesendete Nachrichten | 7 Tage |
| Titel von Tabs und Workspaces, die Repositorys Ihrer Workspaces, geschlossene Tabs, Entwürfe neuer Tabs, Namen von Workern, Ordner, die Sie geöffnet haben, und Nutzungszahlen | 30 Tage |
| Die Schlüssel Ihrer Worker und die Einstellungen dieses Browsers | 1 Jahr |

Wenn Ihre Sitzung endet oder sich jemand mit einem anderen Konto anmeldet, löscht LeapMux die Nachrichten und den Code, die Sie angesehen haben. Die anderen Einträge bleiben gespeichert, bis ihre Zeit abgelaufen ist. LeapMux kann Daten nur löschen, während es geöffnet ist. In einem Browser, in dem Sie LeapMux nie wieder öffnen, bleibt deshalb alles länger gespeichert.

### Die Daten beim Abmelden löschen {#delete-the-data-when-you-log-out}

Wenn Sie **Log Out…** auswählen, fragt LeapMux, was mit den Daten geschehen soll, die sonst gespeichert bleiben. Aktivieren Sie **Also delete this data from this browser**, bevor Sie einen gemeinsam genutzten Computer verlassen. In LeapMux Desktop heißt das Kontrollkästchen **Also delete this data from this app**.

- **Was LeapMux löscht:** alle Daten Ihres Kontos aus der Tabelle, außer denen in der letzten Zeile. Eine nicht gesendete Nachricht können Sie nicht zurückholen.
- **Was erhalten bleibt:** die Schlüssel Ihrer Worker, weil diese Schlüssel Ihre nächste Verbindung schützen, und die Einstellungen dieses Browsers. Wenn Sie einen Checkout angeheftet oder sein Anheften aufgehoben haben und der Hub dies noch nicht bestätigt hat, bleibt auch diese Änderung erhalten. Die Daten anderer Konten und anderer Hubs ändern sich nicht.
- **Ihre anderen Browser-Tabs:** Jeder andere Tab dieses Browsers mit demselben Konto meldet sich ebenfalls ab und löscht seine Daten.
- **Wenn das Löschen fehlschlägt:** LeapMux meldet Sie trotzdem ab, und eine Meldung weist darauf hin, dass die Daten noch vorhanden sind.

Mit **Don't ask again** wendet LeapMux Ihre Auswahl auf jedes spätere Abmelden auf diesem Gerät an. Um dies zu ändern, öffnen Sie **Preferences → Advanced → When you log out**.

LeapMux fragt nur, wenn Sie sich selbst abmelden. Wenn Ihre Sitzung abläuft oder wenn Sie diese Sitzung von einem anderen Gerät aus beenden, löscht LeapMux nur die Nachrichten und den Code, die Sie angesehen haben.

Um auch die Schlüssel Ihrer Worker und die Einstellungen zu löschen, löschen Sie im Browser die Websitedaten des Hubs. Löschen Sie bei LeapMux Desktop die Ordner seines Fensters, die der Abschnitt [Entfernen](/docs/getting-started/installation/#remove) aufführt.

## Die Schlüsseldatei des Hubs {#the-key-file-of-the-hub}

`encryption.key` ist eine Textdatei mit zwei Arten von Secrets:

- **Verschlüsselungsschlüssel,** jeder mit einer Versionsnummer. Der Hub verschlüsselt neue Daten mit der höchsten Version. Ältere Versionen behält er, um ältere Daten zu lesen.
- **Der Pepper,** ein einziges Secret für alle Digests von Zugangsdaten.

```text
1:<key 1, in Base64>
2:<key 2, in Base64>
# HMAC pepper for Hub credential digests (regenerate via: leapmux recover encryption-key rotate-pepper)
pepper:<pepper, in Base64>
```

Der Hub erstellt die Datei beim ersten Start in seinem Datenverzeichnis, mit Dateimodus `0600`. Im Solo- und im Dev-Modus ist das der Ordner `hub/` innerhalb des Datenverzeichnisses. Um die Datei an einem anderen Ort zu speichern, legen Sie `encryption_key_path` in der Konfigurationsdatei fest. Die Umgebungsvariable `LEAPMUX_HUB_ENCRYPTION_KEY_PATH` und bei `leapmux daemon hub` die Option `--encryption-key-path` bewirken dasselbe. Bevorzugen Sie die Konfigurationsdatei: Die [Wiederherstellungsbefehle](/docs/self-hosting/recover/) lesen diese Datei und haben keine solche Option.

{{< callout type="warning" >}}
Wer `encryption.key` und die Datenbank hat, kann alles lesen, was der Hub verschlüsselt. Wer `encryption.key` verliert, verliert diese Daten endgültig. Bewahren Sie von beiden zusammen eine Kopie an einem sicheren Ort auf. Die Seite [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/) enthält die Befehle.
{{< /callout >}}

LeapMux verschlüsselt mit XChaCha20-Poly1305. Jeder verschlüsselte Wert ist an seine Tabelle, Spalte und Zeile gebunden. Niemand kann ihn daher unbemerkt an eine andere Stelle in der Datenbank verschieben.

## Den Verschlüsselungsschlüssel rotieren {#rotate-the-encryption-key}

Rotieren Sie den Schlüssel, wenn Ihre Sicherheitsrichtlinien es verlangen oder wenn eine Person ausscheidet, die die Datei lesen konnte. Benutzer bemerken nur die zwei kurzen Neustarts: Sitzungen, Worker und Zugangsdaten funktionieren weiter. Mit dem alten Schlüssel lässt sich weiterhin jede Kopie der Datenbank lesen, die vor der Rotation entstanden ist.

Führen Sie die Befehle auf dem Rechner des Hubs aus, und zwar unter dem Konto, unter dem der Hub läuft. Der Abschnitt [Den Hub auswählen](/docs/self-hosting/recover/#select-the-hub) zeigt, ob Sie bei jedem `leapmux recover`-Befehl `--config` oder `--data-dir` angeben müssen. Im Solo-Modus geben Sie immer `--data-dir` an. Für den Neustart verwenden Sie dort `leapmux daemon solo restart`, oder Sie beenden LeapMux Desktop und öffnen es wieder.

{{% steps %}}

### Eine neue aktive Schlüsselversion erzeugen {#generate-a-new-active-key-version}

```bash
leapmux recover encryption-key rotate
```

Der Befehl gibt die neue Versionsnummer aus, zum Beispiel `Added encryption key version 2.`

### Den Hub neu starten {#restart-the-hub}

```bash
leapmux daemon hub restart
```

Der Hub liest die Schlüsseldatei nur beim Start. Überspringen Sie diesen Schritt nicht. Wenn Sie den nächsten Schritt zuerst ausführen, kann der laufende Hub die Daten nicht lesen, die der nächste Schritt schreibt. Anfragen schlagen dann fehl, bis Sie den Hub neu starten.

### Vorhandene gespeicherte Zeilen neu verschlüsseln {#re-encrypt-existing-persistent-rows}

```bash
leapmux recover encryption-key reencrypt
```

Der Befehl stellt alle Daten von älteren Versionen auf die neue um. Wenn er mittendrin abbricht, führen Sie ihn erneut aus. Er fährt mit dem Rest fort.

### Die außer Betrieb genommene Schlüsselversion entfernen (optional) {#remove-the-retired-key-version-optional}

```bash
leapmux recover encryption-key remove 1
leapmux daemon hub restart
```

Der Befehl weigert sich, eine Version zu entfernen, die noch Daten schützt. Eine ältere Sicherung benötigt weiterhin den alten Schlüssel. Bewahren Sie daher die Datei `encryption.key` dieser Sicherung neben der zugehörigen Datenbank auf.

{{% /steps %}}

## Alle Zugangsdaten auf einmal ungültig machen {#end-every-credential-at-once}

Rotieren Sie den Pepper, wenn jemand `encryption.key` oder die Datenbank kopiert haben könnte. Dadurch wird jeder Digest ungültig, und damit verlieren alle Zugangsdaten ihre Gültigkeit.

{{< callout type="warning" >}}
Sie können diesen Vorgang nicht rückgängig machen. Nach dem Neustart ist jeder Browser abgemeldet, jeder Worker wird abgelehnt, und alle App-Zugangsdaten, Delegierungstoken, App-Secrets und Registrierungsschlüssel sind ungültig.
{{< /callout >}}

```bash
leapmux recover encryption-key rotate-pepper --yes
leapmux daemon hub restart
```

Stellen Sie danach alles wieder her:

1. Melden Sie sich erneut an, sowohl im Browser als auch mit `leapmux auth login`, und fordern Sie Ihre Benutzer auf, dasselbe zu tun. Passwörter und Passkeys funktionieren weiterhin.
2. Registrieren Sie jeden Worker erneut. Entfernen Sie seinen alten Eintrag mit `leapmux admin worker deregister <worker>` und stoppen Sie den Worker. Wenn ein Konto nur diesen einen Rechner hat, fügen Sie `--remove-only-copy` hinzu. Die Workspace-Titel und das gemeinsame Gedächtnis des Kontos kommen mit dem Rechner zurück. Behalten Sie daher dessen `worker.db`. Löschen Sie `credentials.json` auf dem Rechner und [registrieren Sie den Worker erneut](/docs/machines/outbound-worker/). Er erhält eine neue ID. Im Solo-Modus und in LeapMux Desktop erledigt der Worker dies selbst.
3. Stellen Sie mit [`leapmux admin api-token issue`](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script) neue Token für Ihre Skripte aus.
4. Registrieren Sie jede Confidential-App erneut, weil ihr Secret ungültig ist.

Wenn jemand die Schlüsseldatei kopiert haben könnte, [rotieren Sie auch den Verschlüsselungsschlüssel](#rotate-the-encryption-key). Ein neuer Pepper ändert nichts daran, was der alte Verschlüsselungsschlüssel lesen kann.

## Wenn Sie die Schlüsseldatei verloren haben {#if-you-lost-the-key-file}

Der Hub startet nie, wenn seine Datenbank bereits verschlüsselte Daten enthält und der Schlüssel fehlt oder falsch ist. Er erstellt für eine solche Datenbank auch nie eine neue Schlüsseldatei. Die Seite [Probleme mit Anmeldung und Daten beheben](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) zeigt die Meldungen und das weitere Vorgehen.

- **Sie haben eine Sicherung:** Stellen Sie `encryption.key` und die Datenbank aus derselben Sicherung wieder her.
- **Sie haben keine Kopie des Schlüssels:** Die verschlüsselten Daten sind verloren. Verschieben Sie die alte Datenbank an einen anderen Ort, starten Sie den Hub mit einer leeren Datenbank, erstellen Sie die Konten neu und registrieren Sie jeden Worker erneut.

## Verwandte Seiten {#related}

- Die Seite [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/) enthält die Befehle zum Sichern und Wiederherstellen.
- Die Seite [Zugriff wiederherstellen](/docs/self-hosting/recover/) führt jeden Offline-Befehl auf und beschreibt, wie er den Hub findet.
- Die Seite [Zugriff beenden](/docs/security/end-access/) zeigt, wie Sie einzelne statt aller Zugangsdaten ungültig machen.
