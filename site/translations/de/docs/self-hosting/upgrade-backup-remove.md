---
title: "Aktualisieren, sichern und entfernen"
description: "LeapMux-Hub und Worker sichern, wiederherstellen, in der richtigen Reihenfolge aktualisieren, zur alten Version zurückkehren und vollständig entfernen."
type: docs
weight: 12
source_blob: 26b3275ae658f611a57df798ec4ff713f0c7e036
---

Diese Seite zeigt, wie Sie die Daten eines Hubs sichern, eine neue Version installieren und LeapMux von einem Server entfernen. Für LeapMux auf Ihrem eigenen Computer siehe die Abschnitte [Aktualisieren](/docs/getting-started/installation/#update) und [Entfernen](/docs/getting-started/installation/#remove) der Installationsseite.

Die Beispiele verwenden einen Hub, der als [Dienst](/docs/self-hosting/services/) mit den Standardverzeichnissen und SQLite läuft. Melden Sie sich mit dem Konto an, unter dem der Hub läuft, nicht als `root`. Für Docker siehe [den Abschnitt zu Containern](#containers).

Wenn dieses Konto `sudo` nicht verwenden kann, wie nach der Anleitung [Einen Hub auf Ihrem Server betreiben](/docs/guides/host-a-hub/), führen Sie jeden `sudo`-Befehl dieser Seite mit einem anderen Konto aus. Führen Sie mit diesem anderen Konto auch `sudo reboot` anstelle von `leapmux daemon hub start` und `leapmux daemon hub restart` aus. Der Hub [startet dann mit dem Server](/docs/self-hosting/services/#everyday-commands).

## Einen Hub sichern {#back-up-a-hub}

Eine Sicherung eines Hubs besteht aus zwei Teilen, und jeder ist ohne den anderen nutzlos:

- **Die Datenbank** enthält die Konten, die Workspaces und die Einstellungen.
- **`encryption.key`** ist der Schlüssel, der die Datenbank entschlüsselt. Ohne ihn startet der Hub nicht.

Sie können die Sicherung erstellen, während der Hub läuft. Das Befehlszeilenprogramm von SQLite schreibt eine vollständige Kopie einer Datenbank, die gerade verwendet wird. Installieren Sie es zuerst, zum Beispiel mit `sudo apt install sqlite3`.

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/hub/hub.db ".backup $HOME/leapmux-backup/hub.db"
cp ~/.local/share/leapmux/hub/encryption.key ~/leapmux-backup/
```

Verschlüsseln Sie das Verzeichnis und bewahren Sie es auf einem anderen Rechner auf. Wer beide Dateien hat, kann alles lesen, was der Hub verschlüsselt.

{{< callout type="warning" >}}
Kopieren Sie `hub.db` nicht mit `cp`, während der Hub läuft. [Bei SQLite können Änderungen noch in anderen Dateien liegen](https://www.sqlite.org/howtocorrupt.html), und die Kopie kann beschädigt sein. Verwenden Sie den Befehl oben oder stoppen Sie den Hub zuerst.
{{< /callout >}}

- **PostgreSQL oder MySQL:** Verwenden Sie das Tool der Datenbank, zum Beispiel `pg_dump` oder `mysqldump`, und kopieren Sie gleichzeitig `encryption.key`.
- **Ein anderes Datenverzeichnis oder `encryption_key_path`:** Verwenden Sie die Pfade aus Ihrer Konfigurationsdatei. `leapmux recover db path --config <file>` gibt den Pfad der SQLite-Datenbank aus.
- **Die Konfigurationsdatei:** Kopieren Sie auch `~/.config/leapmux/hub/hub.yaml`, wenn Sie eine haben.
- **`leapmux up` und der Modus `dev`:** Die Dateien liegen in `~/.local/share/leapmux/solo/hub/` und `~/.local/share/leapmux/dev/hub/`.

## Einen Worker sichern {#back-up-a-worker}

Der Hub speichert die Unterhaltungen Ihrer Agents nicht. Die Unterhaltungen liegen auf jedem Worker in `~/.local/share/leapmux/worker/`:

| Datei | Ohne Sicherung |
| --- | --- |
| `credentials.json` | Sie müssen [den Rechner erneut registrieren](/docs/machines/outbound-worker/), und er wird zu einem neuen Worker |
| `worker.db` | Die Unterhaltungen, die Terminalausgabe und die gespeicherten SSH-Hosts sind verloren. Wenn das Konto keinen anderen Rechner hat, sind auch seine Workspace-Titel und sein gemeinsames Gedächtnis verloren. |

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/worker/worker.db ".backup $HOME/leapmux-backup/worker.db"
cp ~/.local/share/leapmux/worker/credentials.json ~/leapmux-backup/
```

Schützen Sie beide Dateien. Wer `credentials.json` hat, kann als dieser Worker auftreten, und `worker.db` ist nicht verschlüsselt. Ihre Repositorys und die Anmeldungen Ihrer Agents sind nicht in dieser Sicherung enthalten.

Unter macOS können Sie `LeapMux Computer Use.app` bei der Sicherung eines Workers auslassen. Wenn der Worker die Begleit-App startet, kopiert er sie aus LeapMux Desktop. Wenn Sie das Datenverzeichnis löschen, wird die Kopie entfernt. Die [macOS-Berechtigungen](/docs/workspace/computer-setup/#permissions-for-macos) bleiben bestehen.

Einige Worker bewahren diese Dateien in einem anderen Verzeichnis auf:

- **`leapmux up` und der Modus `dev`:** `~/.local/share/leapmux/solo/worker/` und `~/.local/share/leapmux/dev/worker/`
- **Ein Rechner, mit dem sich LeapMux über SSH verbindet:** `~/.local/share/leapmux/ssh-worker/hubs/<id>/` auf diesem Rechner

## Einen Hub wiederherstellen {#restore-a-hub}

Sie können die Sicherung auf demselben Server oder auf einem neuen wiederherstellen. [Installieren Sie auf einem neuen Server zuerst LeapMux und schreiben Sie die Konfigurationsdatei](/docs/guides/host-a-hub/). Erstellen Sie keinen Administrator und starten Sie den Hub nicht.

1. Stoppen Sie auf demselben Server den Hub und verschieben Sie die alten Dateien an einen anderen Ort. Dies entfernt auch `hub.db-wal` und `hub.db-shm`, die zur alten Datenbank gehören:

   ```bash
   leapmux daemon hub stop
   mkdir -p ~/hub-before-restore
   mv ~/.local/share/leapmux/hub/hub.db* ~/.local/share/leapmux/hub/encryption.key ~/hub-before-restore/
   ```

2. Kopieren Sie die beiden Dateien derselben Sicherung in das Datenverzeichnis:

   ```bash
   install -d -m 0700 ~/.local/share/leapmux/hub
   install -m 0600 ~/leapmux-backup/hub.db ~/leapmux-backup/encryption.key \
     ~/.local/share/leapmux/hub/
   ```

3. Starten Sie den Hub:

   ```bash
   leapmux daemon hub start --startup=boot
   ```

4. Melden Sie sich an. Wenn der Hub dieselbe Adresse wie zuvor hat, verbinden sich seine Worker innerhalb weniger Minuten von selbst wieder.

Die Sicherung eines Hubs enthält weder die Workspace-Titel noch das [gemeinsame Gedächtnis](/docs/workspace/shared-memory/). Beides ist auf den Workern gespeichert. Nach der Wiederherstellung bringen die Worker einander über den Hub auf den neuesten Stand, ohne dass Sie etwas tun müssen. Wenn zwei Rechner vor diesem Abgleich denselben Eintrag geändert haben, gilt die spätere Änderung. Ein Workspace, den jemand nach der Sicherung erstellt hat, ist verloren. Seine Einträge bleiben im gemeinsamen Gedächtnis. Dort können Sie die Einträge verschieben oder löschen.

Kopieren Sie nur diese Dateien, kein ganzes Datenverzeichnis eines anderen Kontos. Das Verzeichnis `lifecycle/` gehört dem Konto, das es erstellt hat, und ein anderes Konto kann es nicht verwenden.

- **PostgreSQL oder MySQL:** Laden Sie Ihren Dump mit dem Tool der Datenbank und stellen Sie `encryption.key` wieder her.
- **Ein Worker, den Sie nach der Sicherung registriert haben:** Der wiederhergestellte Hub kennt ihn nicht und lehnt ihn mit `HTTP 401` ab. [Entfernen Sie seine alte Registrierung und registrieren Sie ihn erneut](/docs/troubleshooting/workers-and-network/#http-401-or-http-403).
- **`another Hub is already running`:** Die Sicherung ist weniger als 30 Sekunden alt. Warten Sie und starten Sie den Hub erneut.

Um einen Worker wiederherzustellen, stoppen Sie ihn, verschieben Sie die alten Dateien `worker.db*` an einen anderen Ort, kopieren Sie `credentials.json` und `worker.db` in sein Datenverzeichnis und starten Sie ihn. Verwenden Sie dieselbe `credentials.json` niemals auf zwei Rechnern. Ein anderer Rechner desselben Kontos bringt die Titel und das gemeinsame Gedächtnis auf den neuesten Stand. Lassen Sie daher einen online. Ohne einen anderen Rechner gilt der Stand der Sicherung.

## Aktualisieren {#upgrade}

{{< callout type="warning" >}}
Sichern Sie zuerst den Hub und die Worker und bewahren Sie das alte Programm auf. Solange es von LeapMux nur Vorabversionen gibt, kann eine neue Version die Struktur der Datenbank ändern, ohne die vorhandenen Daten zu konvertieren. Das alte Programm und die Sicherung sind dann der einzige Weg zurück.
{{< /callout >}}

LeapMux garantiert nicht, dass verschiedene Versionen zusammenarbeiten. Aktualisieren Sie zuerst den Hub und danach ohne lange Pause alle seine Worker. Ein Neustart des Hubs stoppt Ihre Agents nicht. Ein Neustart eines Workers stoppt die Agents und Shells auf diesem Rechner. Die Agents starten danach wieder, aber ein Durchgang, den der Neustart abgebrochen hat, wird nicht fortgesetzt.

Führen Sie diese Schritte auf dem Server des Hubs aus und danach auf jedem Worker, dort mit `worker` anstelle von `hub`:

1. Erstellen Sie die Sicherung wie oben gezeigt.
2. Bewahren Sie eine Kopie des alten Programms auf:

   ```bash
   cp "$(command -v leapmux)" ~/leapmux-old
   ```

3. Installieren Sie die neue Version auf demselben Weg wie zuvor. Mit dem Installationsskript und dem Verzeichnis `/usr/local/bin`:

   ```bash
   curl -fsSL https://leapmux.dev/install.sh \
     | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
   ```

4. Starten Sie den Dienst neu. LeapMux aktualisiert seine Datenbank während des Starts:

   ```bash
   leapmux daemon hub restart
   ```

   Wenn das Konto `sudo` nicht verwenden kann, führen Sie stattdessen `sudo reboot` mit einem anderen Konto aus.

5. Prüfen Sie für den Hub die Versionen. `cli` ist das Programm auf diesem Rechner, und `hub` ist der laufende Hub:

   ```bash
   leapmux version --hub https://hub.example.com
   ```

Laden Sie danach die offenen Browserfenster neu. Im Abschnitt **Workers** kennzeichnet eine Markierung jeden Rechner, dessen Version von der des Hubs abweicht.

### Wenn das Programm einen neuen Pfad hat {#when-the-program-has-a-new-path}

Der Dienst merkt sich den vollständigen Pfad des Programms. Mit dem Installationsskript und mit Homebrew bleibt dieser Pfad gleich, und ein Neustart genügt. Der Pfad ändert sich, wenn Sie die neue Version in ein anderes Verzeichnis entpacken.

`start`, `restart` und `leapmux up` vergleichen das gespeicherte Programm mit dem, das Sie ausführen:

- **Das gespeicherte Programm ist nicht mehr vorhanden:** LeapMux weist darauf hin, zeigt den geänderten Dienst und fragt nach. Geben Sie `y` ein. Der Dienst führt dann das Programm aus, das Sie für diesen Befehl verwendet haben. Ein Start bei der Anmeldung oder beim Hochfahren kann diese Änderung nicht vornehmen. Führen Sie `restart` deshalb direkt nach der Aktualisierung aus.
- **Das gespeicherte Programm ist noch vorhanden:** Der Dienst behält es, damit eine Testversion niemals Ihren Dienst übernimmt. LeapMux gibt beide Pfade und den Befehl zum Umstellen aus.

Stoppen Sie zum Umstellen den Dienst und führen Sie `enable` und `start` mit dem neuen Programm aus. Zum Beispiel mit der neuen Version in `/opt/leapmux-new`:

```bash
leapmux daemon hub stop
/opt/leapmux-new/leapmux daemon hub enable
/opt/leapmux-new/leapmux daemon hub start
```

### Andere Rechner {#other-machines}

- **Rechner über SSH:** Öffnen Sie im Abschnitt **Workers** das Menü des Rechners. Siehe [Ihre Rechner (Worker)](/docs/machines/workers/).
- **LeapMux Desktop:** Installieren Sie die neue Version der App. Siehe [LeapMux installieren](/docs/getting-started/installation/).

## Zur alten Version zurückkehren {#go-back-to-the-old-version}

Wenn die neue Version nicht funktioniert, stellen Sie das alte Programm und die Sicherung wieder her:

1. Stoppen Sie den Dienst mit `leapmux daemon hub stop`.
2. Stellen Sie das alte Programm wieder her:

   ```bash
   sudo install -m 0755 ~/leapmux-old /usr/local/bin/leapmux
   ```

   Wenn Sie ein anderes Konto als das des Hubs verwenden, geben Sie den vollständigen Pfad der Kopie an, zum Beispiel `/home/leapmux/leapmux-old`.

3. [Stellen Sie die Sicherung wieder her](#restore-a-hub), weil das alte Programm mit einer Datenbank, die eine neuere Version bereits geändert hat, möglicherweise nicht funktioniert. Sie verlieren alle Änderungen seit der Sicherung.

Verlassen Sie sich nicht darauf, dass Sie die alte Version erneut herunterladen können: Nur die drei neuesten Vorabversionen bleiben verfügbar.

## Container {#containers}

Für eine neue Version benötigen Sie einen neuen Container. Bei einem Neustart bleibt das alte Image in Verwendung, auch bei einem Neustart über die App. Die Namen sind dieselben wie auf der Seite [In einem Container ausführen](/docs/self-hosting/containers/).

Sichern Sie den Hub. Docker kann Dateien aus einem gestoppten Container kopieren. Schreiben Sie für einen Worker im Pfad und im Namen `worker` anstelle von `hub`:

```bash
docker stop leapmux-hub
docker cp leapmux-hub:/home/leapmux/.local/share/leapmux/hub ./hub-backup
docker start leapmux-hub
```

Aktualisieren Sie mit demselben Volume:

```bash
docker tag {{< container-image >}} leapmux-old
docker pull {{< container-image >}}
docker stop leapmux-hub
docker rm leapmux-hub
```

Der erste Befehl bewahrt das alte Image unter dem Namen `leapmux-old` auf, damit Sie zu diesem Image zurückkehren können.

Führen Sie danach den `docker run`-Befehl des Hubs mit denselben Optionen erneut aus. Führen Sie bei Compose stattdessen `docker compose pull` und `docker compose up -d` aus. Führen Sie bei [einem eigenen Image](/docs/self-hosting/containers/#add-a-coding-agent) `docker build --pull -t my-leapmux .` anstelle von `docker pull` aus.

Um die Sicherung wiederherzustellen, kopieren Sie die beiden Dateien in ein neues Volume, hier `leapmux-restored`. Starten Sie danach den Hub mit diesem Volume:

```bash
docker run --rm --user root \
  -v leapmux-restored:/home/leapmux -v "$PWD/hub-backup:/backup:ro" \
  {{< container-image >}} sh -c '
    install -d -o 1000 -g 1000 -m 0700 /home/leapmux/.local/share/leapmux/hub
    install -o 1000 -g 1000 -m 0600 /backup/hub.db /backup/encryption.key \
      /home/leapmux/.local/share/leapmux/hub/'
```

## LeapMux von einem Server entfernen {#remove-leapmux-from-a-server}

{{< callout type="warning" >}}
Schritt 4 löscht die Konten, die Workspaces, die Schlüssel und die Unterhaltungen dieser Instanz. Ohne eine Sicherung können Sie dies nicht rückgängig machen.
{{< /callout >}}

1. Notieren Sie den Pfad nach `Full log:`. Sie benötigen ihn in Schritt 4:

   ```bash
   leapmux daemon hub status
   ```

2. Stoppen Sie LeapMux:

   ```bash
   leapmux daemon hub stop
   ```

   Verwenden Sie für einen Worker in jedem Befehl `worker` anstelle von `hub`. Melden Sie ihn nach dem Stoppen außerdem mit `leapmux daemon worker deregister` von seinem Hub ab.

3. Entfernen Sie den Dienst:

   ```bash
   leapmux daemon hub disable
   ```

   Ein Dienst, der mit dem Computer startet, benötigt für diesen Schritt `sudo`. Wenn das Konto dieses Recht nicht hat, führen Sie zuerst mit einem anderen Konto `sudo usermod -aG sudo leapmux` aus. Melden Sie sich danach mit dem Konto des Hubs neu an, weil eine bestehende Anmeldung ihre alten Rechte behält.

4. Löschen Sie das Datenverzeichnis und das Statusverzeichnis. Standardmäßig sind dies `~/.local/share/leapmux/<mode>` und `~/.local/state/leapmux/<mode>`. Wenn Sie ein anderes Datenverzeichnis gewählt haben, ist das Statusverzeichnis das Verzeichnis über `logs/` im Pfad aus Schritt 1.
5. Wenn keine andere Instanz sie verwendet, löschen Sie die Konfigurationsdateien in `~/.config/leapmux`, die Downloads in `~/.cache/leapmux` und das Programm: `sudo rm -f /usr/local/bin/leapmux /usr/local/bin/lmx /usr/local/bin/leapmux-computer-use`.

Führen Sie für einen Container `docker rm -f leapmux-hub` und danach `docker volume rm leapmux-hub` aus, um die Daten zu löschen.

## Verwandte Seiten {#related}

- [Verschlüsselung und Daten](/docs/security/encryption-and-data/): was in jeder Datei steht und wie Sie den Schlüssel ändern.
- [Probleme mit Diensten und Containern beheben](/docs/troubleshooting/services-and-containers/): LeapMux startet nach einer Aktualisierung nicht.
- [Zugriff wiederherstellen](/docs/self-hosting/recover/): Niemand kann sich anmelden.
