---
title: "Worker verwalten"
description: "Verwalten Sie LeapMux-Worker: per Skript registrieren, Dateien schützen, Hub wechseln, entfernen, SSH steuern und als Administrator alle Worker auflisten."
type: docs
weight: 7
source_blob: 2e755c7e88789a4cb168115acccdf6bc81e8a9d9
---

Diese Seite richtet sich an Personen, die einen Hub betreiben oder Rechner mit einem Skript vorbereiten. Sie erklärt, wie Sie einen Rechner per Skript registrieren, welche Dateien ein Worker aufbewahrt, wie Sie einen Worker mit einem anderen Hub verbinden oder ihn entfernen und was ein Administrator sehen kann.

Ein Worker ist das LeapMux-Programm auf einem Rechner. Er führt dort die Agents und Terminals aus. Zwei andere Seiten helfen dem Benutzer eines Rechners: Die Seite [Einen Rechner ohne SSH-Zugang hinzufügen](/docs/machines/outbound-worker/) zeigt die Registrierung in der App, und die Seite [Ihre Rechner (Worker)](/docs/machines/workers/) erklärt die Liste **Workers**.

Drei Fakten helfen Ihnen bei der Planung:

- **Der Worker verbindet sich mit dem Hub.** Zum Worker selbst baut nichts eine Verbindung auf, daher benötigt der Rechner keinen offenen Port. Der Worker funktioniert auch hinter einer Firewall und in einem privaten Netzwerk.
- **Ein Worker gehört zu genau einem Konto.** Dies ist das Konto, das den Code des Workers genehmigt oder dessen Registrierungsschlüssel erstellt hat. Kein anderer Benutzer kann den Worker verwenden, auch kein Administrator. In einem Team registriert jede Person ihre eigenen Worker.
- **Agents laufen unter dem Betriebssystemkonto des Workers.** Sie können alles lesen und ändern, was dieses Konto lesen und ändern kann. Verwenden Sie ein separates Konto, das nicht `root` ist und `sudo` nicht ohne Passwort verwenden kann. Wie Sie dies prüfen, zeigt die Seite [Vertrauensmodell](/docs/security/trust-model/#what-an-agent-can-reach).

LeapMux Desktop und `leapmux up` bringen einen eigenen Worker mit, der keine Registrierung benötigt.

## Per Skript registrieren {#register-from-a-script}

Einen neuen Rechner genehmigt eine Person im Browser. Ein Skript verwendet stattdessen einen Registrierungsschlüssel. Der Befehl `leapmux` muss auf dem Rechner [installiert](/docs/getting-started/installation/) sein, hier auf `build-box`. Führen Sie diese Befehle auf Ihrem eigenen Computer aus. Melden Sie sich dort zuerst mit dem Konto an, das den Worker verwenden wird:

```bash
leapmux worker key create --json | jq -r .data.key \
  | ssh build-box leapmux daemon worker register --hub https://hub.example.com \
      --name build-box --registration-key-stdin
ssh -t build-box leapmux daemon worker start --startup=boot --yes
```

- **Der erste Befehl** fordert Sie auf, Ihre Identität im Browser nachzuweisen, wenn Sie dies nicht erst kürzlich getan haben. Bevor ein Skript ohne Sie läuft, führen Sie einmal `leapmux worker key create` aus und weisen Sie Ihre Identität nach. Der Nachweis gilt {{< duration elevation-window >}} lang. Ein Skript, das später läuft, benötigt daher einen neuen Nachweis. Siehe [erhöhte Berechtigung](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).
- **Der Schlüssel** funktioniert nur einmal und ist {{< duration registration-key-ttl >}} lang gültig. `--registration-key-stdin` liest ihn von der Standardeingabe. So erscheint er weder in der Prozessliste noch im Verlauf der Shell. Keine Option nimmt den Schlüssel direkt als Wert entgegen.
- **Der letzte Befehl** installiert den Dienst und startet ihn. `--yes` bestätigt die Installation des Dienstes. Unter macOS und Linux kann `sudo` trotzdem nach einem Passwort fragen, und mit `ssh -t` können Sie es eingeben.
- **Wenn `ssh` den Befehl `leapmux` nicht findet,** geben Sie den vollständigen Pfad des Programms auf dem Rechner an.

Prüfen Sie danach die Verbindung mit `leapmux worker ping name:build-box`. Wenn der erste Befehl einen Fehler ausgibt, finden Sie Hilfe unter [Wenn die Registrierung fehlschlägt](/docs/machines/outbound-worker/#when-registration-fails).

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
| `worker.db` | Die Unterhaltungen, die Terminalausgabe, die Titel aller Workspaces und das gemeinsame Gedächtnis, unverschlüsselt | Ja. Die Datei kann Quellcode und Passwörter enthalten. | Um den Verlauf zu behalten. Wenn Sie nur einen Rechner haben, ist diese Datei auch die einzige Kopie der Titel und des Gedächtnisses. |
| `scratch/` | Aufbewahrte Scratch-Ordner und ihre Markierungsdateien | Ja. Die Ordner können persönliche Dateien enthalten. | Zusammen mit `worker.db` und beiden Markierungsdateien |
| `lifecycle/` | Sperrdateien | Nicht ändern | Nein |

Sichern Sie das gesamte Verzeichnis `scratch/` zusammen mit `worker.db` und stellen Sie beides zusammen wieder her. Behalten Sie den Namen bei, den der Worker für jeden Scratch-Ordner erzeugt. Anhand dieses Namens findet der Worker den Ordner in der Datenbank. Er prüft die gemeinsame Datei `scratch-base-id` und das Token, das für jeden Ordner separat in der Datei `.leapmux/scratch-token` gespeichert ist.

Ein eigenständiger Worker mit `--data-dir /srv/leapmux/worker` speichert zum Beispiel für einen Scratch-Ordner diese Dateien. Im letzten Pfad beginnt der automatisch erzeugte Ordnername mit `Ab12`.

```text
/srv/leapmux/worker/worker.db
/srv/leapmux/worker/scratch/scratch-base-id
/srv/leapmux/worker/scratch/Ab12Cd34Ef56Gh78Ij90Kl12Mn34Op56Qr78St90Uv12Wx34/.leapmux/scratch-token
```

Wenn Sie Git später initialisieren, bleibt das Token im Scratch-Ordner. Git kann `.leapmux/scratch-token` als nicht verfolgte Datei anzeigen. Prüfen Sie vor dem Commit, welche Dateien gestaged sind.

Das Statusverzeichnis, standardmäßig `~/.local/state/leapmux/worker`, enthält die Logs, die gespeicherten Optionen des Dienstes und die Schlüssel anderer Worker, denen dieser Worker vertraut. Während einer nicht abgeschlossenen Registrierung enthält es außerdem `pending-registration.json` mit privaten Schlüsseln.

Wenn Sie ein anderes Datenverzeichnis verwenden, ist das Statusverzeichnis `~/.local/state/leapmux/instances/<hash>`. `leapmux daemon worker status` gibt den Pfad des Logs aus, sodass Sie das Verzeichnis finden.

Wie Sie eine Sicherung erstellen, zeigt die Seite [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/).

## Einen Worker mit einem anderen Hub verbinden {#move-a-worker-to-another-hub}

Gehen Sie genauso vor, um die Adresse des Hubs zu ändern oder einem Worker neue Schlüssel zu geben. Der Worker wird zu einem neuen Worker, und seine alten Tabs werden nicht übernommen. Seine Agents und Shells werden beendet.

Führen Sie diese Befehle auf dem Rechner aus. Der dritte gibt eine Adresse aus. Führen Sie dort den Schritt [Den Code genehmigen](/docs/machines/outbound-worker/#approve-the-code) aus, bevor Sie den Worker starten:

```bash
leapmux daemon worker stop
leapmux daemon worker deregister
leapmux daemon worker register --hub https://new-hub.example.com
leapmux daemon worker start
```

Um Ihr gemeinsames Gedächtnis zu einem anderen Hub mitzunehmen, [speichern Sie es zuerst in einer Datei](/docs/workspace/shared-memory/#keep-a-backup) und importieren Sie diese Datei dort.

`deregister` muss den alten Hub erreichen. Wenn es den alten Hub nicht mehr gibt oder wenn er den Worker nicht kennt, löschen Sie `credentials.json` im Datenverzeichnis, statt den zweiten Befehl auszuführen. Wenn der alte Hub den Worker noch anzeigt, entfernen Sie ihn auch dort.

## Einen Worker entfernen {#remove-a-worker}

Wenn Sie einen Worker abmelden, beendet der Hub alles, was darauf läuft, und sperrt seinen Zugriff sofort. Sie können dies nicht rückgängig machen. Die Datei `worker.db` bleibt auf dem Rechner, mit ihrer Kopie der Workspace-Titel und des [gemeinsamen Gedächtnisses](/docs/workspace/shared-memory/). Spätere Änderungen daran erhält der Rechner nicht.

- **In der App:** Öffnen Sie im Abschnitt **Workers** das Menü des Workers und wählen Sie **Deregister…**.
- **Auf der Befehlszeile,** für einen Ihrer Worker: Führen Sie `leapmux worker deregister <worker>` aus.
- **Auf dem Rechner:** Führen Sie `leapmux daemon worker stop` und danach `leapmux daemon worker deregister` aus.
- **Als Administrator,** für den Worker eines beliebigen Benutzers: Führen Sie `leapmux admin worker deregister <worker>` aus.

Ein Worker, der online ist, löscht seine Registrierung und beendet sich. Ein Worker, der offline ist, tut dasselbe bei seiner nächsten Verbindung, wenn er sich innerhalb von sieben Tagen verbindet. Nach Ablauf dieser Frist kennt der Hub ihn nicht mehr, und der Worker [versucht weiterhin, sich zu verbinden](/docs/troubleshooting/workers-and-network/#http-401-or-http-403), bis Sie ihn stoppen.

Um auch den Hintergrunddienst zu entfernen, führen Sie auf dem Rechner `leapmux daemon worker disable` aus.

{{< callout type="warning" >}}
Wenn Sie den einzigen Rechner eines Kontos entfernen, verliert das Konto seine Workspace-Titel und sein gemeinsames Gedächtnis. LeapMux bittet Sie deshalb, dem zuzustimmen. Auf der Befehlszeile fügen Sie `--remove-only-copy` hinzu.
{{< /callout >}}

Solange `worker.db` vorhanden ist, können Sie beides zurückholen: Registrieren Sie denselben Rechner erneut mit demselben Konto, und er bringt seine Kopie mit. Die App und die Befehle weisen auch darauf hin, wenn der Rechner Änderungen hat, die er noch nicht gesendet hat.

Für zwei Arten von Workern gilt etwas anderes:

- **Bei einem Rechner, mit dem sich LeapMux über SSH verbindet,** steht im Menü [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove) anstelle von **Deregister…**.
- **Beim Worker von LeapMux Desktop oder `leapmux up`** fehlt der Menüpunkt **Deregister…**, solange der Worker online ist. LeapMux registriert ihn selbst.

## SSH-Verbindungen steuern {#control-ssh-connections}

Ein Worker kann sich [über SSH](/docs/machines/ssh-hosts/) mit anderen Rechnern verbinden. Er verwendet dann die SSH-Schlüssel und die SSH-Konfiguration seines eigenen Betriebssystemkontos. Der Hub führt niemals `ssh` aus, und er speichert weder SSH-Schlüssel noch eine Liste dieser Rechner.

Um dies auf einem Worker zu verbieten, starten Sie ihn mit `--ssh-enabled=false` oder tragen Sie `ssh_enabled: false` in seine Konfigurationsdatei ein.

| Worker | Verbindet weitere Rechner | Änderbar? |
| --- | --- | --- |
| Ein Worker, den Sie registriert haben | Ja | Ja, mit `ssh_enabled` |
| Der Worker von `solo` oder `dev` und von LeapMux Desktop | Ja | Nein |
| Ein Worker, den LeapMux über SSH gestartet hat | Nein | Nein |

Setzen Sie die Variablen `LEAPMUX_SSH_CONFIG` und `LEAPMUX_SSH_KNOWN_HOSTS`, um andere SSH-Dateien zu verwenden. In einem Netzwerk ohne Internet gibt `LEAPMUX_SSH_WORKER_BINARY` das Programm an, das LeapMux auf den anderen Rechner kopiert. Die [CLI-Referenz](/docs/reference/cli-reference/) führt diese Variablen auf. Tragen Sie sie für einen Hintergrunddienst in dessen [Umgebungsdatei](/docs/self-hosting/services/) ein.

## Zugriffe von Ihren anderen Workern ablehnen {#refuse-your-other-workers}

Die Agents und Terminals auf einem Ihrer Worker können jeden anderen Worker Ihres Kontos verwenden. Sie können dort Dateien lesen, Terminals öffnen und Agents starten. Wenn ein Rechner für sie unerreichbar bleiben muss, deaktivieren Sie diesen Zugriff auf dem betreffenden Rechner:

```bash
leapmux daemon worker start --accept-worker-calls=false
```

Sie können auch `accept_worker_calls: false` in die Konfigurationsdatei des Workers eintragen, oder in `solo.yaml` für [den Worker von `solo`](/docs/self-hosting/configuration-reference/#the-worker-of-solo-and-dev).

Schalten Sie für den Worker, den LeapMux Desktop [für einen Remote-Hub auf Ihrem Computer ausführt](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub), die Einstellung **Preferences → Desktop → Let agents on your other machines use this computer** aus. LeapMux wendet diese Änderung ohne Neustart an. Die Agents auf Ihrem Computer laufen also weiter. Beim Ausschalten beendet LeapMux sofort die Tunnel und Verbindungen, die Ihre anderen Worker zu Ihrem Computer geöffnet haben.

Wenn die Option deaktiviert ist, lehnt der Worker jeden Befehl und jeden Tunnel von einem Agent oder einem Terminal auf einem anderen Worker ab. Er lehnt auch einen Browser-Tab auf einem anderen Worker ab, der [das Netzwerk dieses Workers verwendet](/docs/workspace/browser/#use-the-network-of-another-machine), auch dann, wenn Sie den Tab selbst geöffnet haben. Folgendes verhindert die Option nicht:

- **Ihre eigene Nutzung:** Sie können diesen Worker weiterhin in der App und mit dem Befehl `leapmux` außerhalb von LeapMux verwenden.
- **Ein Programm, das Ihre eigene Anmeldung verwendet:** Dieser Worker kann ein solches Programm nicht von Ihnen unterscheiden. Führen Sie `leapmux auth login` deshalb nicht auf einem Rechner aus, dessen Agents keinen Zugriff auf diesen Worker haben dürfen.
- **Das Schließen eines Tabs:** Tabs schließt der Hub. Ein Agent oder ein Terminal auf einem anderen Worker kann deshalb weiterhin einen Tab dieses Workers schließen. Der Agent oder die Shell in diesem Tab wird dann beendet.
- **Die Titel und das gemeinsame Gedächtnis:** Der Rechner erhält beides weiterhin, weil jeder Rechner des Kontos beides speichert. Ein Agent auf einem anderen Rechner kann daher einen Eintrag speichern, den die Agents auf diesem Rechner lesen und befolgen.
- **Die andere Richtung:** Die Agents auf diesem Worker können Ihre anderen Worker weiterhin verwenden. Um auch das zu verhindern, deaktivieren Sie die Option auf den anderen Workern.

Ein Worker, den LeapMux über SSH gestartet hat, hat diese Option nicht.

## Wie ein Worker seine Verbindung aufrechterhält {#how-a-worker-keeps-its-connection}

Der Hub sendet jedem Worker alle 10 Sekunden einen Ping. Nach zwei Pings ohne Antwort schließt er die Verbindung. Der Worker schließt sie, wenn 30 Sekunden lang kein Ping eintrifft.

Der Worker versucht danach von selbst, sich wieder zu verbinden, solange er läuft. Vor dem ersten Versuch wartet er 1 Sekunde. Nach jedem Fehlschlag verdoppelt er die Wartezeit, auf höchstens 3 Minuten. Jede Wartezeit kann bis zu 20 % kürzer oder länger sein, damit sich nicht viele Worker im selben Moment verbinden. Seine Agents arbeiten in dieser Zeit weiter.

## Die Worker aller Benutzer ansehen {#see-the-workers-of-all-users}

Ein Administrator kann jeden Worker sehen und entfernen. Führen Sie diese Befehle nach [einer Anmeldung mit Administratorberechtigungen](/docs/self-hosting/admin-cli/) in einer Shell außerhalb von LeapMux aus:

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
- [Browser auf einem Worker](/docs/self-hosting/worker-browser/): Bereiten Sie einen Rechner für Browser-Tabs vor.
- [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/): Sichern Sie die Dateien eines Workers und installieren Sie eine neue Version.
