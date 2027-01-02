---
title: "Als Dienst ausführen"
description: "Führen Sie LeapMux unter macOS, Linux oder Windows im Hintergrund aus: automatischer Start, Status, Logs, Einstellungen und das Verschieben der Daten."
type: docs
weight: 3
source_blob: 2b4cc366d328ac6bdc740b5f65fffc40d9007e1c
---

`leapmux daemon <mode> start` installiert LeapMux als Hintergrunddienst Ihres Betriebssystems und startet ihn. Sie können das Terminal danach schließen, und LeapMux läuft weiter. Diese Seite zeigt, wie Sie einen solchen Dienst starten, prüfen, ändern und verschieben.

Die Befehle sind für jeden [Modus](/docs/self-hosting/run-modes/) gleich: `solo`, `hub`, `worker` und `dev`. Die Beispiele verwenden `hub`. Für `solo` sind `leapmux up` und `leapmux down` Kurzformen von `start` und `stop`. Verwenden Sie diese Befehle nicht in einem Container. Siehe [In einem Container ausführen](/docs/self-hosting/containers/).

## LeapMux starten {#start-leapmux}

{{< callout type="warning" >}}
Stellen Sie `leapmux` kein `sudo` voran und arbeiten Sie nicht als `root`. Der Dienst läuft unter dem Konto, das ihn startet. Als `root` hat jeder Agent und jedes Terminal alle Rechte auf dem Rechner. LeapMux selbst ruft `sudo` für die Schritte auf, bei denen dies nötig ist.
{{< /callout >}}

{{< callout type="warning" >}}
Wenn Sie den Start beim Hochfahren genehmigen, erteilt Windows dem ausgewählten Konto das Recht „Anmelden als Dienst“ (**Log on as a service**). Das Konto behält dieses Recht, auch nachdem Sie den Dienst entfernt haben.

Wenn Sie den Start beim Hochfahren für eine andere Person genehmigen, führt Windows bei der Einrichtung die LeapMux-Kopie dieser Person mit vollen Administratorrechten aus. Genehmigen Sie die Anfrage nur, wenn Sie dieser Person und ihrer Kopie von LeapMux vertrauen.
{{< /callout >}}

1. Melden Sie sich am Rechner mit dem Konto an, dem Ihr Code oder Ihr Hub gehört.
2. Wenn Sie einen Worker starten möchten, [registrieren Sie ihn](/docs/machines/outbound-worker/) zuerst.
3. Starten Sie den Modus:

   ```bash
   leapmux daemon hub start
   ```

4. Wählen Sie, wann LeapMux startet. Der nächste Abschnitt vergleicht die beiden Möglichkeiten. Drücken Sie `Enter` für die erste oder geben Sie `2` ein:

   ```text
   When should LeapMux start automatically?

     1. When you log in
        Runs as your account.
        Stops after your last applicable login session ends.

     2. When the computer starts
        Runs as your account even while you are logged out.

   Choose [1]:
   ```

   Auf einem Linux-Server ohne Desktop wählt `Enter` die Möglichkeit `2`, weil die erste Möglichkeit dort nicht funktioniert.

5. LeapMux zeigt den Dienst, den es installieren wird, mit dem Konto, dem Programm, der Konfigurationsdatei und dem Datenverzeichnis. Geben Sie `y` ein, um ihn zu installieren. `Enter` allein ändert nichts.

Der Befehl wartet, bis LeapMux bereit ist. Danach gibt er `Hub started.`, die Adresse, die Sie öffnen können, und die Befehle für diese Instanz aus.

Ein Worker ist bereit, bevor er seinen Hub erreicht. `leapmux daemon worker status` zeigt die Verbindung in einer eigenen Zeile.

## Start bei der Anmeldung oder beim Hochfahren wählen {#choose-login-or-boot-startup}

| | Start bei der Anmeldung | Start beim Hochfahren |
| --- | --- | --- |
| Geeignet für | Ihren eigenen Computer | Einen Server oder einen Computer, der auch dann arbeitet, wenn niemand angemeldet ist |
| Startet | Wenn Sie sich am Computer anmelden | Wenn der Computer startet |
| Stoppt | Wenn Ihre letzte Anmeldesitzung endet | Wenn der Computer herunterfährt |
| `sudo` unter macOS und Linux | Nie | Für `start`, `restart`, `enable` und `disable` |
| Unter Linux | Erfordert einen grafischen Desktop. Eine Anmeldung über SSH zählt nicht. | Funktioniert auf jedem Rechner mit systemd |

Um die Frage zu überspringen, geben Sie die Antwort im Befehl an:

```bash
leapmux daemon hub start --startup=boot
```

Mit dem Start bei der Anmeldung läuft LeapMux weiter, wenn Sie den Bildschirm sperren oder die Verbindung zu einem Remotedesktop trennen.

Wenn LeapMux unter Windows bei der Anmeldung startet, läuft es in Ihrer Sitzung und stoppt, wenn Sie sich von dieser Sitzung abmelden. Dafür brauchen Sie weder ein Passwort noch die Zustimmung eines Administrators. Für den Start beim Hochfahren brauchen Sie das Passwort Ihres Windows-Kontos und die Zustimmung eines Administrators. LeapMux gibt das Passwort an Windows weiter und speichert es nicht.

### Berechtigungen für einen Dienst {#permissions-for-a-service}

Wählen Sie auf einem Mac nur ein Programm, das den Solo-Modus bei der Anmeldung startet. Wenn macOS LeapMux Desktop erneut öffnet und auch den Dienst startet, kann nur eines der beiden Programme dasselbe Datenverzeichnis verwenden.

Unter macOS bieten `enable` und `start` für `worker`, `solo` und `dev` die Einrichtung von [Festplattenvollzugriff (Full Disk Access) und optional Computer Use](/docs/getting-started/operating-system-permissions/#macos) an. Vor der Anmeldung kann macOS keine Abfrage anzeigen. Wenn Ihre Agents geschützte Dateien benötigen, gewähren Sie **LeapMux Service** den Festplattenvollzugriff, bevor der Dienst beim Hochfahren startet. Eine einzelne ausführbare Datei, etwa ein Worker, den LeapMux über SSH kopiert, kann den Zugriff verlieren, wenn ein Update ihren Pfad ändert.

Drücken Sie `Enter`, während der Befehl wartet, um eine Berechtigung zu überspringen. Der Dienst funktioniert weiterhin mit den Berechtigungen, die er hat. Mit `--yes`, über SSH oder ohne Terminal öffnet sich beim Einrichten der Berechtigungen kein Fenster. Führen Sie `leapmux daemon worker status` aus, um zu sehen, welche Berechtigungen fehlen. Ersetzen Sie `worker` durch Ihren Modus.

Wenn Sie Computer Use ablehnen, fragt LeapMux nicht erneut. Um Computer Use einzuschalten, [verwenden Sie den lokalen Befehl](/docs/workspace/computer-setup/#turn-computer-use-on). Wählen Sie unter Windows für Computer Use den Start bei der Anmeldung. Wenn der Dienst beim Hochfahren startet, kann er Ihren Desktop nicht steuern. Siehe [Berechtigungen unter Windows](/docs/getting-started/operating-system-permissions/#windows).

## Befehle für den Alltag {#everyday-commands}

| Befehl | Wirkung |
| --- | --- |
| `leapmux daemon hub status` | Zeigt, ob LeapMux läuft, die Adresse und den Grund des letzten Fehlers |
| `leapmux daemon hub logs -f` | Zeigt das Log und verfolgt es laufend |
| `leapmux daemon hub restart` | Stoppt LeapMux und startet es wieder |
| `leapmux daemon hub stop` | Stoppt LeapMux bis zur nächsten Anmeldung oder bis zum nächsten Hochfahren |
| `leapmux daemon hub start` | Startet es jetzt wieder, mit denselben Einstellungen |
| `leapmux daemon hub enable` | Installiert oder repariert den Dienst, ohne ihn zu starten |
| `leapmux daemon hub disable` | Entfernt den Dienst und löscht seine gespeicherten Optionen. Stoppen Sie LeapMux zuerst. |

Bei `solo`, `worker` und `dev` beendet ein Stopp oder ein Neustart jeden Agent, jede Shell und jeden Befehl auf diesem Rechner. Die Agents starten beim nächsten Start von LeapMux wieder, aber ein abgebrochener Durchgang wird nicht fortgesetzt. Das Stoppen eines `hub` beendet keinen Agent, weil die Agents auf den Workern laufen. Einzelheiten finden Sie auf der Seite [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/).

Verwenden Sie diese Befehle anstelle von `systemctl`, `launchctl` oder den Dienst-Tools von Windows. Sie warten, bis LeapMux bereit ist oder seine Daten gespeichert hat. Die [Referenz zu `leapmux daemon`](/docs/reference/commands/daemon/) führt jede Option auf.

Mit dem Start beim Hochfahren kann ein Konto, das `sudo` nicht verwenden kann, trotzdem `status`, `logs` und `stop` ausführen. Statt `start` oder `restart` zu verwenden, starten Sie den Computer mit einem anderen Konto neu, zum Beispiel mit `sudo reboot`.

## Status und Logs prüfen {#check-status-and-logs}

```bash
leapmux daemon hub status
```

Die erste Zeile zeigt den Zustand, zum Beispiel `Hub: Running` oder `Hub: Failed`. `Full log:` zeigt die Datei des aktuellen Starts. Ein Skript kann `status --json` und den [Exit-Code](/docs/reference/cli-reference/) verwenden: `0`, wenn LeapMux läuft, `8`, wenn es gestoppt ist, und `1`, wenn ein Fehler aufgetreten ist.

```bash
leapmux daemon hub logs -n 200
```

`logs` gibt die letzten Zeilen des aktuellen Starts aus, standardmäßig 100. Wenn LeapMux nicht läuft, gibt der Befehl die Zeilen des letzten Starts aus. Ältere Logs liegen in `~/.local/state/leapmux/<mode>/logs/`, eines für jeden Start. LeapMux bewahrt die Logs des aktuellen Starts und der zehn Starts davor auf. Für jeden Start bewahrt es höchstens 12 MiB auf, sodass ein Hub, der monatelang läuft, seine ältesten Zeilen verliert.

## Nach einem Absturz {#after-a-crash}

LeapMux startet einen Dienst nicht wieder, wenn er abstürzt oder wenn der Start fehlschlägt. Der Dienst bleibt gestoppt, bis Sie sich das nächste Mal anmelden, der Rechner das nächste Mal hochfährt oder Sie den Dienst starten. Ein Hub bleibt zum Beispiel gestoppt, wenn sein PostgreSQL-Server beim Hochfahren des Rechners noch nicht bereit ist.

- Lassen Sie bei einem Hub, den andere Personen verwenden, einen Überwachungsdienst [`/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints) abfragen und starten Sie den Hub selbst, wenn die Prüfung fehlschlägt.
- Nach einem Stromausfall oder einem Absturz kann der alte Hub in der Datenbank bis zu 30 Sekunden lang als laufend gelten. Ein Start in dieser Zeit schlägt mit `another Hub is already running` fehl. Dies geschieht auch, wenn der Rechner innerhalb von 30 Sekunden wieder hochfährt. Warten Sie und führen Sie `leapmux daemon hub start` aus.

Wenn Sie einen automatischen Neustart benötigen, verwenden Sie [einen Container](/docs/self-hosting/containers/) mit einer Neustartrichtlinie oder einen eigenen Supervisor. `leapmux daemon hub run` führt LeapMux für diesen Zweck im Vordergrund aus, ohne Dienst.

## Die Einstellungen eines Dienstes ändern {#change-the-settings-of-a-service}

Tragen Sie Ihre Optionen in die [Konfigurationsdatei](/docs/self-hosting/configuration/) ein und starten Sie neu:

```bash
leapmux daemon hub restart
```

Ein Dienst hat auch eigene Einstellungen. LeapMux speichert sie beim ersten Start:

| Gespeicherte Einstellung | So ändern Sie die Einstellung |
| --- | --- |
| Die Optionen, die Sie `start` oder `restart` übergeben haben, zum Beispiel `--listen` | Geben Sie die Option erneut an: `leapmux daemon hub restart --listen 127.0.0.1:4400`. Die anderen Optionen bleiben erhalten. |
| Start bei der Anmeldung oder beim Hochfahren | `leapmux daemon hub restart --startup=boot` |
| Der Pfad des Programms `leapmux` | Führen Sie `stop`, `enable` und `start` mit dem anderen Programm aus. Nach einer Aktualisierung [genügt normalerweise](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path) ein Neustart. |
| Der `PATH` Ihrer Shell | Führen Sie `stop`, `disable` und `start` aus. Dabei gehen auch die gespeicherten Optionen verloren. |

- Eine gespeicherte Option hat Vorrang vor der Konfigurationsdatei, auch beim nächsten Hochfahren. Verwenden Sie bevorzugt die Konfigurationsdatei, damit Sie alle Optionen an einem Ort finden.
- Jeder neue Wert von `--listen` ersetzt die gesamte gespeicherte Liste.
- LeapMux zeigt jede Änderung des Dienstes und fragt nach, bevor es sie anwendet.

## Dem Dienst Umgebungsvariablen übergeben {#give-the-service-environment-variables}

Ein Dienst sieht keine Variable Ihrer Shell außer `PATH` und, falls gesetzt, `XDG_STATE_HOME` und `XDG_DATA_HOME`. In den folgenden beiden Fällen benötigen Sie keine weitere Variable:

- **API-Schlüssel für Agents:** Ein Worker startet Agents über Ihre Login-Shell. Ein Agent sieht deshalb die Variablen Ihres Shell-Profils, zum Beispiel aus `~/.zshrc` oder `~/.bashrc`.
- **Optionen von LeapMux:** Verwenden Sie die Konfigurationsdatei und keine `LEAPMUX_`-Variablen.

Schreiben Sie für andere Variablen, zum Beispiel für einen Netzwerkproxy, eine YAML-Datei mit einer Zeichenkette für jeden Namen:

```yaml
# /home/alice/.config/leapmux/worker/environment.yaml
HTTPS_PROXY: "http://proxy.example.com:3128"
```

Geben Sie den absoluten Pfad der Datei einmal an. LeapMux speichert den Pfad:

```bash
leapmux daemon worker restart --environment-file /home/alice/.config/leapmux/worker/environment.yaml
```

LeapMux liest die Datei bei jedem Start. Eine spätere Änderung erfordert daher nur einen Neustart. Wenn die Datei ein Secret enthält, erlauben Sie nur Ihrem Konto, sie zu lesen.

- `--environment-file=` ohne Pfad entfernt die Datei aus dem Dienst.
- Wenn Sie der Datei später `PATH` hinzufügen, geben Sie die Option erneut an. Andernfalls gilt weiterhin der gespeicherte `PATH`.
- Die Datei kann das Konto nicht ändern. Sie darf keine der Variablen `HOME`, `USER`, `LOGNAME`, `UID`, `EUID` oder `SUDO_USER` enthalten und auch keine ihrer Windows-Entsprechungen `USERNAME`, `USERPROFILE`, `HOMEDRIVE` oder `HOMEPATH`.

## Die Befehle in einem Skript verwenden {#use-the-commands-in-a-script}

Ein Skript kann die Fragen von `start` nicht beantworten. Geben Sie die Antworten deshalb als Optionen an:

```bash
leapmux daemon worker start --startup=boot --yes
```

- `--yes` bestätigt die Installation des Dienstes. Die Option kann kein Passwort für `sudo` oder für den Start beim Hochfahren unter Windows übergeben. Eine Person muss es eingeben, zum Beispiel über `ssh -t`.
- `--timeout` ändert, wie lange ein Befehl wartet. Standardmäßig wartet er 1 Minute bei `start`, 3 Minuten bei `stop`, 4 Minuten bei `restart` und 3 Sekunden bei `status`. Nach Ablauf der Zeit kann LeapMux das Starten oder Stoppen trotzdem noch fortsetzen. Führen Sie `status` aus, bevor Sie es erneut versuchen.
- Das Betriebssystem beendet LeapMux zwangsweise, wenn das Stoppen mehr als 3 Minuten dauert.

## Das Datenverzeichnis verschieben {#move-the-data-directory}

Sie können eine Instanz auf demselben Rechner an einen anderen Pfad verschieben, zum Beispiel auf einen größeren Datenträger. Für einen anderen Rechner [stellen Sie stattdessen eine Sicherung wieder her](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub).

1. Stoppen und entfernen Sie den Dienst:

   ```bash
   leapmux daemon hub stop
   leapmux daemon hub disable
   ```

2. Verschieben Sie das Verzeichnis. Das neue übergeordnete Verzeichnis muss Ihrem Konto gehören. Kopieren Sie die Daten nicht: Zwei Kopien eines Workers würden dieselbe Identität verwenden. Verschieben Sie bei `solo` und `dev` das gesamte Verzeichnis mit `hub/` und `worker/`.

   ```bash
   sudo install -d -m 0700 -o "$USER" /srv/leapmux
   mv ~/.local/share/leapmux/hub /srv/leapmux/hub
   ```

3. Tragen Sie den neuen Pfad in die Konfigurationsdatei ein, hier `~/.config/leapmux/hub/hub.yaml`:

   ```yaml
   data_dir: /srv/leapmux/hub
   ```

4. Starten Sie den Dienst. Der Befehl stellt seine Fragen erneut, weil die gespeicherten Einstellungen zum alten Pfad gehören:

   ```bash
   leapmux daemon hub start
   ```

Die Logs werden nicht mitverschoben. Bei einem Worker gilt dies auch für die gespeicherten Schlüssel Ihrer anderen Worker. Er vertraut deshalb dem nächsten Schlüssel, den jeder von ihnen präsentiert. Um die alten Schlüssel zu behalten, notieren Sie vor und nach dem Verschieben das Verzeichnis über `logs/` in der Zeile `Full log:`. Stoppen Sie den Worker, kopieren Sie die Datei `cross-worker-pins.json` aus dem alten Verzeichnis in das neue und starten Sie den Worker wieder.

## Mehrere Instanzen ausführen {#run-several-instances}

Das Datenverzeichnis identifiziert eine Instanz. Um zwei Hubs auf einem Rechner auszuführen, geben Sie jedem eine eigene Konfigurationsdatei mit eigenem `data_dir` und `listen`. Übergeben Sie danach jedem Befehl dasselbe `--config`:

```bash
leapmux daemon hub start --config ~/.config/leapmux/hub/test.yaml
leapmux daemon hub status --config ~/.config/leapmux/hub/test.yaml
```

## Namen der Dienste {#names-of-the-services}

Sie benötigen diese Namen nur, um einen Dienst in den Tools Ihres Betriebssystems zu finden. `<id>` hat 16 Zeichen, und `start` gibt den vollständigen Namen nach `Definition:` aus.

| System | Start bei der Anmeldung | Start beim Hochfahren |
| --- | --- | --- |
| macOS (launchd) | `com.leapmux.<mode>.<id>` in `~/Library/LaunchAgents/` | Derselbe Name in `/Library/LaunchDaemons/` |
| Linux (systemd) | `leapmux-<mode>-<id>.service` in `~/.config/systemd/user/` | Derselbe Name in `/etc/systemd/system/` |
| Windows | Die geplante Aufgabe `leapmux-<mode>-<id>` | Der Windows-Dienst `leapmux-<mode>-<id>` |

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

Führen Sie zuerst `leapmux daemon <mode> status` aus. Dieser Befehl zeigt den Grund des letzten Fehlers. Die Seite [Probleme mit Diensten und Containern beheben](/docs/troubleshooting/services-and-containers/) erklärt die Meldungen.

## Verwandte Seiten {#related}

- [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/): Installieren Sie eine neue Version, sichern Sie die Daten oder entfernen Sie LeapMux.
- [Ihre Rechner (Worker)](/docs/machines/workers/): Stoppen Sie einen Worker über die App oder starten Sie ihn neu.
