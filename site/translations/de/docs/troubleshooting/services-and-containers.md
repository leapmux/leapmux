---
title: "Probleme mit Diensten und Containern beheben"
description: "Ein Dienst oder Container startet nicht, läuft nach einem Neustart nicht mehr oder ist nicht erreichbar? Suchen Sie die Meldung und folgen Sie den Schritten."
type: docs
weight: 5
source_blob: bcd27c3ccf72c29341fe37c16e760c29428b1f55
---

Diese Seite hilft, wenn LeapMux als Hintergrunddienst oder in einem Container läuft und nicht startet, nicht stoppt oder nicht erreichbar ist. Für die App auf Ihrem Computer siehe [Probleme mit LeapMux Desktop beheben](/docs/troubleshooting/desktop-app/).

## Zuerst den Grund lesen {#read-the-reason-first}

Führen Sie diesen Befehl auf dem Rechner des Dienstes aus, und zwar unter dem Konto, unter dem LeapMux läuft. Ersetzen Sie `hub` für einen anderen [Modus](/docs/self-hosting/run-modes/) durch `solo`, `worker` oder `dev`:

```bash
leapmux daemon hub status
```

Nach einem Fehler lautet die erste Zeile `Hub: Failed`, und `Reason:` zeigt die Meldung. Suchen Sie diese Meldung weiter unten. Wenn Sie LeapMux mit `--config` oder `--data-dir` gestartet haben, geben Sie dieselbe Option auch hier an. Ohne diese Option prüft der Befehl eine andere Instanz.

Bei einem Container lesen Sie dessen Log:

```bash
docker logs <container>
```

## Ein Dienst startet nicht {#a-service-does-not-start}

### „Startup wait expired“ {#startup-wait-expired}

LeapMux war nicht innerhalb einer Minute bereit. Der Start kann trotzdem noch weiterlaufen, zum Beispiel während LeapMux eine große Datenbank aktualisiert.

1. Führen Sie `leapmux daemon hub status` aus, bis der Befehl `ready` oder einen Fehler zeigt.
2. Wenn der Rechner immer so langsam ist, warten Sie beim nächsten Mal länger: `leapmux daemon hub start --timeout 5m`.

### „login startup requires an active desktop session“ oder „Failed to connect to bus“ {#login-startup-requires-an-active-desktop-session-or-failed-to-connect-to-bus}

Sie haben den Start bei der Anmeldung auf einem Linux-Rechner gewählt, und Ihr Konto hat dort keine grafische Desktop-Sitzung. Eine Anmeldung über SSH zählt nicht. Verwenden Sie den Start beim Hochfahren. Damit läuft LeapMux auch, während niemand angemeldet ist:

```bash
leapmux daemon hub start --startup=boot
```

Wenn das Konto eine Desktop-Sitzung hat, sehen Sie „Failed to connect to bus“ in einer Shell, die Sie mit `sudo` oder `su` gestartet haben. Melden Sie sich direkt mit dem Konto an, zum Beispiel mit `ssh`, und führen Sie den Befehl erneut aus.

### „noninteractive setup requires“ oder „interactive prompts are disabled“ {#noninteractive-setup-requires-or-interactive-prompts-are-disabled}

Der erste Start stellt zwei Fragen. Ein Skript, ein CI-Job oder ein Coding-Agent kann sie nicht beantworten. Geben Sie die Antworten im Befehl an:

```bash
leapmux daemon worker start --startup=boot --yes
```

Unter macOS und Linux benötigt der Start beim Hochfahren außerdem `sudo`. Ein Skript kann ihn nur verwenden, wenn `sudo` kein Passwort verlangt. Erlauben Sie `sudo` ohne Passwort nicht für das Konto eines Workers, weil dann jeder Agent zu `root` werden könnte. Führen Sie den Befehl mit `ssh -t` aus und geben Sie das Passwort ein.

### „address already in use“ {#address-already-in-use}

Ein anderes Programm verwendet Port 4327. Oft ist es eine bereits laufende LeapMux-Instanz.

1. Finden Sie das Programm:
   - macOS und Linux: `sudo lsof -nP -iTCP:4327 -sTCP:LISTEN`
   - Windows: `netstat -ano | findstr 4327`
2. Wenn es LeapMux in einem anderen Modus ist, stoppen Sie die Instanz, die Sie nicht benötigen, zum Beispiel mit `leapmux down`. Der Dienst dieser Instanz startet wieder, wenn Sie sich das nächste Mal am Computer anmelden oder den Computer starten. Um das zu verhindern, führen Sie auch `leapmux daemon solo disable` aus.
3. Wenn Sie beide Programme benötigen, geben Sie LeapMux in seiner [Konfigurationsdatei](/docs/self-hosting/configuration/) einen anderen Port. Behalten Sie die Adresse vor dem Port bei. Ohne die Adresse nimmt LeapMux Verbindungen aus jedem Netzwerk an:

   ```yaml
   listen:
     - "127.0.0.1:4400"
   ```

4. Starten Sie LeapMux erneut. Wenn ein Reverse-Proxy auf den Hub verweist, ändern Sie den Port auch dort.

In Docker ändern Sie nur den Port des Hosts: `-p 127.0.0.1:4400:4327`.

### „another Hub is already running“ {#another-hub-is-already-running}

Die Datenbank erlaubt jeweils nur einen Hub. Nach einem Absturz oder einem Stromausfall gilt der alte Hub bis zu 30 Sekunden lang noch als laufend.

1. Warten Sie 30 Sekunden und starten Sie den Hub erneut.
2. Wenn die Meldung wieder erscheint, verwendet ein zweiter Hub dieselbe Datenbank. Finden und stoppen Sie ihn.

### „the data directory is in use by another instance“ {#the-data-directory-is-in-use-by-another-instance}

LeapMux läuft bereits mit diesen Dateien. Auf Ihrem eigenen Computer verwenden LeapMux Desktop im Solo-Modus und `leapmux up` dieselben Dateien. Beenden Sie die App, bevor Sie `leapmux up` ausführen. Die Seite [Probleme mit LeapMux Desktop beheben](/docs/troubleshooting/desktop-app/) beschreibt den umgekehrten Fall.

### „the data directory … belongs to …“ {#the-data-directory--belongs-to-}

Jedes Datenverzeichnis gehört zu einem Modus und zu einem Betriebssystemkonto. Die Meldung hat eine dieser Ursachen:

- **Sie haben ein anderes Konto verwendet,** zum Beispiel `root` über `sudo`. Führen Sie den Befehl unter dem Konto aus, mit dem das Verzeichnis erstellt wurde.
- **Sie haben einen anderen Modus verwendet,** zum Beispiel `hub` mit dem Verzeichnis von `solo`. Geben Sie jedem Modus mit `--data-dir` ein eigenes Verzeichnis.
- **Sie haben nur einen Teil eines Verzeichnisses verschoben.** Lassen Sie bei `solo` und `dev` die Verzeichnisse `hub/` und `worker/` zusammen in ihrem übergeordneten Verzeichnis.

Sie können [ein vollständiges Verzeichnis](/docs/self-hosting/services/#move-the-data-directory) an einen anderen Pfad verschieben. Um die Daten unter einem anderen Konto zu verwenden, [stellen Sie eine Sicherung wieder her](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub).

### „The program of the service … does not exist any more“ oder „The service runs …, not …“ {#the-program-of-the-service--does-not-exist-any-more-or-the-service-runs--not-}

Der Dienst merkt sich den vollständigen Pfad seines Programms, und Sie führen jetzt ein anderes Programm aus, meistens nach einer Aktualisierung.

- **Das gespeicherte Programm existiert nicht mehr:** Geben Sie `y` ein. Der Dienst führt dann das Programm aus, das Sie für diesen Befehl verwendet haben.
- **Das gespeicherte Programm existiert noch:** Der Dienst verwendet es weiterhin. Um zu wechseln, stoppen Sie den Dienst, führen Sie den Befehl aus, den LeapMux ausgibt, und starten Sie den Dienst wieder.

Siehe [Wenn das Programm einen neuen Pfad hat](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path).

### „boot startup needs sudo“ oder „is not in the sudoers file“ {#boot-startup-needs-sudo-or-is-not-in-the-sudoers-file}

Der Start beim Hochfahren benötigt `sudo`, um den Dienst zu installieren und zu starten, und Ihr Konto kann es nicht verwenden. `sudo` selbst kann auch „Sorry, user … may not run sudo“ ausgeben.

- **Ein Konto ohne dieses Recht:** Bitten Sie einen Administrator, dem Konto das Recht zu erteilen. Unter Debian und Ubuntu erteilt `sudo usermod -aG sudo alice` dem Konto `alice` dieses Recht. Melden Sie sich danach erneut als `alice` an.
- **Das Konto eines Hubs, dem dieses Recht absichtlich entzogen wurde,** wie auf der Seite [Einen Hub auf Ihrem Server betreiben](/docs/guides/host-a-hub/): Geben Sie dem Konto das Recht nicht zurück. Verwenden Sie stattdessen ein anderes Konto, um [den Computer neu zu starten](/docs/self-hosting/services/#everyday-commands).

Führen Sie nicht `sudo leapmux` aus, weil der Dienst dann als `root` laufen würde.

### Windows lehnt das Passwort ab {#windows-refuses-the-password}

Windows speichert das Passwort, das Sie für den Dienst angegeben haben. Nachdem Sie das Passwort Ihres Kontos geändert haben, kann Windows LeapMux nicht mehr starten. Geben Sie das neue Passwort an:

```powershell
leapmux daemon worker stop
leapmux daemon worker enable
leapmux daemon worker start
```

`enable` fragt nach dem Passwort. Wenn Windows fragt, ob Ihr Konto ein Anmelderecht erhalten darf, stimmen Sie zu.

### „The native definition is missing“ oder „differs from the saved configuration“ {#the-native-definition-is-missing-or-differs-from-the-saved-configuration}

Ein anderes Programm oder eine manuelle Änderung hat den Dienst im Betriebssystem entfernt oder geändert. Installieren Sie ihn mit diesen Befehlen erneut:

```bash
leapmux daemon hub stop
leapmux daemon hub enable
leapmux daemon hub start
```

## LeapMux läuft nach einem Neustart des Computers oder einem Absturz nicht {#leapmux-does-not-run-after-a-reboot-or-a-crash}

1. Führen Sie `leapmux daemon hub status` aus und lesen Sie diese Zeilen:
   - `Startup: Login` bedeutet, dass LeapMux wartet, bis Sie sich am Computer anmelden. Ändern Sie dies mit `leapmux daemon hub restart --startup=boot`.
   - `Configured: false` bedeutet, dass kein Dienst installiert ist. Führen Sie `leapmux daemon hub start` aus.
   - `Hub: Failed` bedeutet, dass der Start fehlgeschlagen ist oder dass LeapMux abgestürzt ist. Der Grund steht darunter.
2. Beheben Sie die Ursache und führen Sie `leapmux daemon hub start` aus.

LeapMux [startet nach einem Absturz oder einem fehlgeschlagenen Start nicht von selbst neu](/docs/self-hosting/services/#after-a-crash).

## Ein Befehl verweigert die Ausführung, weil LeapMux läuft {#a-command-refuses-because-leapmux-runs}

`start` funktioniert nur, wenn LeapMux gestoppt ist. Um eine laufende Instanz neu zu starten, verwenden Sie `leapmux daemon hub restart`. Auch `disable` und `leapmux daemon worker deregister` erfordern eine gestoppte Instanz. Führen Sie daher zuerst `stop` aus.

## „Shutdown could not be confirmed.“ {#shutdown-could-not-be-confirmed}

LeapMux wurde nicht innerhalb von drei Minuten beendet. Der Vorgang kann trotzdem noch weiterlaufen.

1. Führen Sie `leapmux daemon hub status` aus. Wenn der Befehl `Stopped` zeigt, starten Sie LeapMux erneut.
2. Wenn LeapMux noch läuft, lesen Sie das Ende des Logs mit `leapmux daemon hub logs` und führen Sie `stop` noch einmal aus.

## Ein anderer Computer kann LeapMux nicht öffnen {#another-computer-cannot-open-leapmux}

Der Browser des anderen Computers zeigt „connection refused“, oder er wartet ohne Antwort.

1. Prüfen Sie, ob `leapmux daemon <mode> status` den Wert `Running` zeigt.
2. Prüfen Sie die Adresse. `solo` und jeder Hub mit `listen: 127.0.0.1:4327` antworten nur auf demselben Rechner:
   - Für `solo` [fügen Sie eine Netzwerkadresse hinzu](/docs/machines/phone-and-other-devices/).
   - Bei einem Hub hinter einem Proxy öffnen Sie stattdessen die HTTPS-Adresse des Proxys.
3. Prüfen Sie, ob die Firewall des Rechners den Port zulässt.

## Ein Container stoppt sofort {#a-container-stops-immediately}

### „LEAPMUX_MODE must be one of: hub, worker, dev, solo“ {#leapmux_mode-must-be-one-of-hub-worker-dev-solo}

Der Container weiß nicht, was er ausführen soll. Fügen Sie `-e LEAPMUX_MODE=hub` oder einen anderen Modus hinzu. Die vollständigen Befehle enthält die Seite [In einem Container ausführen](/docs/self-hosting/containers/).

### „The Worker is unregistered“ {#the-worker-is-unregistered}

Das Volume enthält keine Registrierung dieses Workers. Entweder haben Sie ihn nicht registriert, oder der Container verwendet ein anderes Volume. [Registrieren Sie den Worker](/docs/self-hosting/containers/#run-a-worker) mit demselben Volume und starten Sie den Container erneut.

### „UID … cannot write …“ {#uid--cannot-write-}

Der Container läuft nicht unter dem Konto, dem das Verzeichnis in der Meldung gehört.

- **Ein Verzeichnis Ihres Hosts:** Starten Sie den Container mit `--user root`, `LEAPMUX_UID` und `LEAPMUX_GID` und übergeben Sie ihm die IDs des Eigentümers. Siehe [Den Benutzer des Containers wählen](/docs/self-hosting/containers/#choose-the-user-of-the-container).
- **Ein Volume, das zuvor von einer anderen UID verwendet wurde:** Verwenden Sie wieder diese UID, oder beginnen Sie mit einem neuen Volume. Den Eigentümer mit `chown` zu ändern, hilft nicht, weil LeapMux seine Daten an die UID bindet, die sie erstellt hat.

Für ein leeres Verzeichnis Ihres Hosts gibt es eine dritte Möglichkeit: `sudo chown -R 1000:1000 <directory>`.

### „unable to setgid to root“, „Operation not permitted“ oder „Read-only file system“ {#unable-to-setgid-to-root-operation-not-permitted-or-read-only-file-system}

Ihre Plattform hat dem Container Rechte entzogen, die er zum Starten benötigt. Der Abschnitt [Die Rechte des Containers einschränken](/docs/self-hosting/containers/#restrict-the-container) führt die Optionen für jeden Fall auf.

## Ein Container läuft, funktioniert aber nicht {#a-container-runs-but-it-does-not-work}

### Der Port antwortet nicht {#the-port-does-not-answer}

Der Modus `solo` nimmt Verbindungen nur innerhalb des Containers an. Verwenden Sie `LEAPMUX_MODE=dev` für einen Hub und einen Worker in einem Container. Wenn der Modus `hub` oder `dev` ist, prüfen Sie mit `docker ps`, ob der Port veröffentlicht ist, zum Beispiel `127.0.0.1:4327->4327/tcp`. Der Port in diesem Beispiel antwortet nur auf demselben Rechner.

### Der Launcher zeigt „No agents available“ {#the-launcher-shows-no-agents-available}

Die offiziellen Images enthalten keinen Coding-Agent. [Erstellen Sie ein Image, das einen enthält](/docs/self-hosting/containers/#add-a-coding-agent).

### Der Hub verwendet SQLite statt meiner Datenbank {#the-hub-uses-sqlite-instead-of-my-database}

Eine Variable wie `LEAPMUX_HUB_STORAGE_TYPE` hat keine Wirkung. Setzen Sie die Optionen von `storage` in der Konfigurationsdatei `/home/leapmux/.config/leapmux/hub/hub.yaml`:

```yaml
storage:
  type: postgres
  postgres:
    dsn: "postgres://leapmux:<password>@db:5432/leapmux?sslmode=require"
```

### `docker exec` kann LeapMux nicht erreichen {#docker-exec-cannot-reach-leapmux}

Wenn der Container den Benutzer mit `LEAPMUX_UID` wechselt, läuft `docker exec` als `root`, und LeapMux lehnt den Befehl ab. Geben Sie das Konto an:

```bash
docker exec --user leapmux <container> leapmux daemon worker status
```

### Die Konten und Workspaces sind im neuen Container verschwunden {#the-accounts-and-workspaces-are-gone-in-the-new-container}

Der neue Container verwendet ein anderes oder gar kein Volume. `docker inspect <container>` zeigt das Volume unter `Mounts`. Starten Sie den Container erneut mit dem alten Volume unter `/home/leapmux`.

## Verwandte Seiten {#related}

- [Als Dienst ausführen](/docs/self-hosting/services/): Start, Einstellungen und Logs.
- [Probleme mit Rechnern und Netzwerk beheben](/docs/troubleshooting/workers-and-network/): Ein Rechner ist offline, oder ein Proxy verursacht Probleme.
- [Probleme mit Anmeldung und Daten beheben](/docs/troubleshooting/auth-and-data/): Der Hub startet nach einer Wiederherstellung nicht, oder niemand kann sich anmelden.
