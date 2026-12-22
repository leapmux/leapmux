---
title: "Worker verwalten"
description: "Registrieren Sie einen LeapMux-Worker per Skript, schützen Sie seine Dateien, wechseln Sie den Hub, entfernen Sie den Worker und steuern Sie SSH-Verbindungen."
type: docs
weight: 7
source_blob: a00c3d4eb54751aaac3d60ff987ae0825d3aa7ce
---

Diese Seite richtet sich an die Person, die einen Hub betreibt oder Rechner mit einem Skript vorbereitet. Sie erklärt, wie Sie einen Rechner per Skript registrieren, welche Dateien ein Worker aufbewahrt, wie Sie einen Worker mit einem anderen Hub verbinden oder entfernen und was ein Administrator sehen kann.

Ein Worker ist das LeapMux-Programm auf einem Rechner. Er führt dort die Agents und Terminals aus. Zwei andere Seiten helfen dem Benutzer eines Rechners: Die Seite [Einen Rechner ohne SSH-Zugang hinzufügen](/docs/machines/outbound-worker/) zeigt die Registrierung in der App, und die Seite [Ihre Rechner (Worker)](/docs/machines/workers/) erklärt die Liste **Workers**.

Drei Fakten helfen Ihnen bei der Planung:

- **Der Worker verbindet sich mit dem Hub.** Nichts verbindet sich mit dem Worker, daher benötigt der Rechner keinen offenen Port. Der Worker funktioniert auch hinter einer Firewall und in einem privaten Netzwerk.
- **Ein Worker gehört zu einem Konto.** Dies ist das Konto, das seinen Registrierungsschlüssel erstellt hat. Kein anderer Benutzer kann den Worker verwenden, auch kein Administrator. In einem Team registriert jede Person ihre eigenen Worker.
- **Agents laufen unter dem Betriebssystemkonto des Workers.** Sie können alles lesen und ändern, was dieses Konto lesen und ändern kann. Verwenden Sie ein separates Konto, das nicht `root` ist und `sudo` nicht ohne Passwort verwenden kann. Wie Sie dies prüfen, zeigt die Seite [Vertrauensmodell](/docs/security/trust-model/#what-an-agent-can-reach).

LeapMux Desktop und `leapmux up` bringen einen eigenen Worker mit, der keine Registrierung benötigt.

## Per Skript registrieren {#register-from-a-script}

Der Befehl `leapmux` muss auf dem Rechner [installiert](/docs/getting-started/installation/) sein, hier auf `build-box`. Führen Sie diese Befehle auf Ihrem eigenen Computer aus. Melden Sie sich dort zuerst mit dem Konto an, das den Worker verwenden wird:

```bash
leapmux worker key create --json | jq -r .data.key \
  | ssh build-box leapmux daemon worker register --hub https://hub.example.com \
      --name build-box --registration-key-stdin
ssh -t build-box leapmux daemon worker start --startup=boot --yes
```

- **Der Schlüssel** funktioniert einmal und ist fünf Minuten lang gültig. `--registration-key-stdin` liest ihn von der Standardeingabe. So erscheint er weder in der Prozessliste noch im Verlauf der Shell.
- **Der zweite Befehl** installiert den Dienst und startet ihn. `--yes` akzeptiert den Dienst. Unter macOS und Linux kann `sudo` trotzdem nach einem Passwort fragen, und mit `ssh -t` können Sie es eingeben.
- **Wenn `ssh` den Befehl `leapmux`** auf dem Rechner nicht findet, geben Sie den vollständigen Pfad des Programms an.

Prüfen Sie danach die Verbindung mit `leapmux worker ping name:build-box`. Wenn der erste Befehl einen Fehler ausgibt, siehe [Wenn die Registrierung fehlschlägt](/docs/machines/outbound-worker/#when-registration-fails).

## Adressen für `--hub` {#addresses-for---hub}

| Form | Beispiel | Verwendung |
| --- | --- | --- |
| `https://` oder `http://` | `https://hub.example.com` | Ein Hub auf einem anderen Rechner |
| `unix:<path>` | `unix:/run/leapmux/hub.sock` | Ein Hub auf demselben Mac- oder Linux-Rechner |
| `npipe:<name>` | `npipe:leapmux-hub` | Ein Hub auf demselben Windows-Rechner |

Nur `register` akzeptiert diese Option. Um später eine andere Adresse zu verwenden, [registrieren Sie den Worker erneut](#move-a-worker-to-another-hub).

## Dateien eines Workers {#files-of-a-worker}

Der Worker bewahrt diese Dateien in seinem Datenverzeichnis auf, standardmäßig `~/.local/share/leapmux/worker`:

| Datei | Inhalt | Schützen | Sichern |
| --- | --- | --- | --- |
| `credentials.json` | Die Adresse des Hubs, das Token des Workers und seine privaten Schlüssel | Ja. Wer eine Kopie hat, kann als dieser Worker auftreten. | Ja |
| `worker.db` | Die Unterhaltungen und die Terminalausgabe, unverschlüsselt | Ja. Die Datei kann Quellcode und Passwörter enthalten. | Um den Verlauf zu behalten |
| `lifecycle/` | Sperren | Nicht ändern | Nein |

Das Statusverzeichnis, standardmäßig `~/.local/state/leapmux/worker`, enthält die Logs, die gespeicherten Optionen des Dienstes und die Schlüssel anderer Worker, denen dieser Worker vertraut. Während einer nicht abgeschlossenen Registrierung enthält es außerdem `pending-registration.json` mit privaten Schlüsseln.

Wenn Sie ein anderes Datenverzeichnis verwenden, ist das Statusverzeichnis `~/.local/state/leapmux/instances/<hash>`. `leapmux daemon worker status` gibt den Pfad des Logs aus, sodass Sie das Verzeichnis finden.

Wie Sie eine Sicherung erstellen, zeigt die Seite [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/).

## Einen Worker mit einem anderen Hub verbinden {#move-a-worker-to-another-hub}

Verwenden Sie dieselben Schritte, um die Adresse des Hubs zu ändern oder einem Worker neue Schlüssel zu geben. Der Worker wird zu einem neuen Worker, und seine alten Tabs werden nicht übernommen. Seine Agents und Shells enden.

[Erstellen Sie zuerst einen Registrierungsschlüssel](/docs/machines/outbound-worker/#get-the-commands) auf dem neuen Hub. Führen Sie danach diese Befehle auf dem Rechner aus:

```bash
leapmux daemon worker stop
leapmux daemon worker deregister
leapmux daemon worker register --hub https://new-hub.example.com --registration-key <key>
leapmux daemon worker start
```

`deregister` muss den alten Hub erreichen. Wenn es den alten Hub nicht mehr gibt oder wenn er den Worker nicht kennt, löschen Sie anstelle des zweiten Befehls `credentials.json` im Datenverzeichnis. Wenn der alte Hub den Worker noch anzeigt, entfernen Sie ihn auch dort.

## Einen Worker entfernen {#remove-a-worker}

Wenn Sie einen Worker abmelden, beendet der Hub alles, was darauf läuft, und sperrt seinen Zugriff sofort. Sie können dies nicht rückgängig machen. Die Datei `worker.db` bleibt auf dem Rechner.

- **In der App:** Öffnen Sie im Abschnitt **Workers** das Menü des Workers und wählen Sie **Deregister…**.
- **Auf dem Rechner:** Führen Sie `leapmux daemon worker stop` und danach `leapmux daemon worker deregister` aus.
- **Als Administrator,** für den Worker eines beliebigen Benutzers: Führen Sie `leapmux admin worker deregister <worker>` aus.

Ein Worker, der online ist, löscht seine Registrierung und beendet sich. Ein Worker, der offline ist, tut dasselbe bei seiner nächsten Verbindung, wenn er sich innerhalb von sieben Tagen verbindet. Danach kennt der Hub ihn nicht mehr, und der Worker [versucht weiterhin, sich zu verbinden](/docs/troubleshooting/workers-and-network/#http-401-or-http-403), bis Sie ihn stoppen.

Um auch den Hintergrunddienst zu entfernen, führen Sie auf dem Rechner `leapmux daemon worker disable` aus.

Zwei Arten von Workern sind anders:

- **Ein Rechner, mit dem sich LeapMux über SSH verbindet,** hat [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove) anstelle von **Deregister…**.
- **Der Worker von LeapMux Desktop oder `leapmux up`** hat kein **Deregister…**, solange er online ist. LeapMux registriert ihn selbst.

## SSH-Verbindungen steuern {#control-ssh-connections}

Ein Worker kann sich [über SSH](/docs/machines/ssh-hosts/) mit anderen Rechnern verbinden. Er verwendet dann die SSH-Schlüssel und die SSH-Konfiguration seines eigenen Betriebssystemkontos. Der Hub führt niemals `ssh` aus, und er speichert weder SSH-Schlüssel noch eine Liste dieser Rechner.

Um dies auf einem Worker zu verbieten, starten Sie ihn mit `--ssh-enabled=false` oder tragen Sie `ssh_enabled: false` in seine Konfigurationsdatei ein.

| Worker | Verbindet weitere Rechner | Können Sie es ändern? |
| --- | --- | --- |
| Ein Worker, den Sie registriert haben | Ja | Ja, mit `ssh_enabled` |
| Der Worker von `solo` oder `dev` und von LeapMux Desktop | Ja | Nein |
| Ein Worker, den LeapMux über SSH gestartet hat | Nein | Nein |

Setzen Sie die Variablen `LEAPMUX_SSH_CONFIG` und `LEAPMUX_SSH_KNOWN_HOSTS`, um andere SSH-Dateien zu verwenden. In einem Netzwerk ohne Internet gibt `LEAPMUX_SSH_WORKER_BINARY` das Programm an, das LeapMux auf den anderen Rechner kopiert. Die [CLI-Referenz](/docs/reference/cli-reference/) führt diese Variablen auf. Tragen Sie sie für einen Hintergrunddienst in dessen [Umgebungsdatei](/docs/self-hosting/services/) ein.

## Wie ein Worker seine Verbindung aufrechterhält {#how-a-worker-keeps-its-connection}

Der Hub sendet jedem Worker alle 10 Sekunden einen Ping. Nach zwei Pings ohne Antwort schließt er die Verbindung. Der Worker schließt sie, wenn 30 Sekunden lang kein Ping eintrifft.

Der Worker verbindet sich danach von selbst wieder, solange er läuft. Vor dem ersten Versuch wartet er 1 Sekunde und verdoppelt die Zeit nach jedem Fehlschlag, bis auf höchstens 3 Minuten. Jede Wartezeit kann bis zu 20 % kürzer oder länger sein, damit sich nicht viele Worker im selben Moment verbinden. Seine Agents arbeiten in dieser Zeit weiter.

## Die Worker aller Benutzer ansehen {#see-the-workers-of-all-users}

Ein Administrator kann jeden Worker sehen und entfernen. Führen Sie diese Befehle in einer Shell außerhalb von LeapMux aus, nach [einer Anmeldung mit Administratorberechtigungen](/docs/self-hosting/admin-cli/):

| Befehl | Wirkung |
| --- | --- |
| `leapmux admin worker list` | Listet die Worker auf. Fügen Sie `--user alice` für einen einzelnen Benutzer hinzu oder `--status all`, um entfernte Worker einzuschließen. |
| `leapmux admin worker get <worker>` | Zeigt einen einzelnen Worker, auch einen entfernten. |
| `leapmux admin worker deregister <worker>` | Entfernt einen Worker. |
| `leapmux admin worker reg-key list` | Listet die gültigen Registrierungsschlüssel auf. Fügen Sie `--include-expired` für die übrigen hinzu. |
| `leapmux admin worker reg-key revoke <reg-key>` | Macht einen Schlüssel ungültig. |
| `leapmux admin worker reg-key purge-expired` | Löscht abgelaufene und widerrufene Schlüssel. |

In der Liste bedeutet der Status `active`, dass der Worker registriert ist. Die Spalte `ONLINE` zeigt, ob er gerade verbunden ist, und `LAST SEEN` zeigt den Zeitpunkt seiner letzten Verbindung.

Ein Administrator kann keinen Schlüssel für einen anderen Benutzer erstellen. Jeder Benutzer erstellt seine eigenen Schlüssel.

## Verwandte Seiten {#related}

- [Ihre Rechner (Worker)](/docs/machines/workers/): die Zustände eines Rechners, das Stoppen und Neustarten sowie ein geänderter Schlüssel.
- [Probleme mit Rechnern und Netzwerk beheben](/docs/troubleshooting/workers-and-network/): warum ein Rechner offline ist.
- [Browser auf einem Worker](/docs/self-hosting/worker-browser/): einen Rechner für Browser-Tabs vorbereiten.
- [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/): die Dateien eines Workers sichern und eine neue Version installieren.
