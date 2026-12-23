---
title: "In einem Container ausführen"
description: "Führen Sie einen LeapMux-Hub oder -Worker mit Docker oder Compose aus: Administrator erstellen, Coding-Agent hinzufügen, Daten behalten, Benutzer wählen."
type: docs
weight: 4
source_blob: 595d65fc3909a202a95414c720f42279ea031bb9
---

Diese Seite zeigt, wie Sie einen [Hub, einen Worker oder beides](/docs/self-hosting/run-modes/) in einem Container ausführen. Die Images sind öffentlich, für x64 und ARM64: `{{< container-image >}}`.

Beachten Sie zuerst diese Punkte:

- **Die Images enthalten keinen Coding-Agent.** Ein Container mit einem Worker benötigt [ein eigenes Image](#add-a-coding-agent), das einen hinzufügt.
- **Die erste Person, die einen neuen Hub öffnet, wird sein Administrator.** Deshalb erstellen Sie in den folgenden Schritten den Administrator, bevor Sie den Hub starten.
- **Das Volume enthält alles, was erhalten bleiben muss:** die Datenbank, die Schlüssel und die Anmeldungen Ihrer Agents. Ohne das Volume startet ein neuer Container leer.

## Einen Hub ausführen {#run-a-hub}

{{< tabs >}}
{{< tab name="Docker" selected=true >}}
1. Erstellen Sie den Administrator. Ersetzen Sie `alice`. Der Befehl fragt nach einem Passwort und gibt `Created administrator "alice"` aus:

   ```bash
   docker run --rm -it -v leapmux-hub:/home/leapmux \
     {{< container-image >}} \
     leapmux recover create-admin alice
   ```

2. Starten Sie den Hub mit demselben Volume:

   ```bash
   docker run -d --name leapmux-hub --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=hub \
     -v leapmux-hub:/home/leapmux \
     {{< container-image >}}
   ```
{{< /tab >}}

{{< tab name="Compose" >}}
1. Erstellen Sie die Datei `compose.yaml`:

   ```yaml
   services:
     hub:
       image: {{< container-image >}}
       restart: unless-stopped
       stop_grace_period: 3m
       environment:
         LEAPMUX_MODE: hub
       ports:
         - "127.0.0.1:4327:4327"
       volumes:
         - leapmux-hub:/home/leapmux

   volumes:
     leapmux-hub:
   ```

2. Erstellen Sie den Administrator. Ersetzen Sie `alice`. Der Befehl fragt nach einem Passwort:

   ```bash
   docker compose run --rm hub leapmux recover create-admin alice
   ```

3. Starten Sie den Hub:

   ```bash
   docker compose up -d
   ```
{{< /tab >}}
{{< /tabs >}}

Öffnen Sie danach `http://localhost:4327` auf demselben Rechner und melden Sie sich an. Die Adresse `127.0.0.1` in den Optionen hält den Port für andere Rechner geschlossen. Um den Hub von dort zu erreichen, schalten Sie ihm [einen Reverse-Proxy](/docs/self-hosting/reverse-proxy/) mit HTTPS vor und behalten Sie `127.0.0.1` bei. Der Hub sieht den Proxy dann unter [einer Adresse des Docker-Netzwerks](/docs/self-hosting/reverse-proxy/#other-setups), und Sie müssen dieser Adresse vertrauen.

Die Option `--stop-timeout 180` gibt LeapMux drei Minuten Zeit, um seine Daten zu speichern. Standardmäßig beendet Docker einen Container nach 10 Sekunden zwangsweise.

## Einen Coding-Agent hinzufügen {#add-a-coding-agent}

Ein Worker startet die Agents, die er in seinem eigenen Container findet. In den offiziellen Images zeigt der Launcher daher „No agents available“ (keine Agents verfügbar). Erstellen Sie ein Image, das Ihren Agent hinzufügt. Dieses `Dockerfile` fügt Codex hinzu:

```dockerfile
FROM {{< container-image >}}
USER root
RUN apk add --no-cache nodejs npm && npm install -g @openai/codex
USER 1000:1000
```

```bash
docker build -t my-leapmux .
```

- Fügen Sie die Compiler und Tools Ihrer Projekte auf dieselbe Weise hinzu.
- Installieren Sie Programme in Systemverzeichnisse, wie es `npm install -g` hier tut. Das Volume überdeckt das Home-Verzeichnis. Ein neues Image kann ein Programm dort deshalb nicht aktualisieren.
- Behalten Sie die letzte Zeile bei. LeapMux und Ihre Agents laufen dann nicht als `root`.
- Ein Agent, der Alpine Linux nicht unterstützt, benötigt `{{< container-image ubuntu >}}` und `apt-get`.

## Einen Hub und einen Worker zusammen ausführen {#run-a-hub-and-a-worker-together}

Der Modus `dev` führt beide in einem Container aus, mit Konten und Anmeldung. Verwenden Sie das Image `my-leapmux` aus dem vorherigen Abschnitt.

1. Erstellen Sie den Administrator. In diesem Modus bewahrt der Hub seine Daten in `dev/hub` auf:

   ```bash
   docker run --rm -it -v leapmux-dev:/home/leapmux my-leapmux \
     leapmux recover create-admin alice \
     --data-dir /home/leapmux/.local/share/leapmux/dev/hub
   ```

2. Starten Sie den Container:

   ```bash
   docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=dev \
     -v leapmux-dev:/home/leapmux \
     my-leapmux
   ```

3. Öffnen Sie `http://localhost:4327` und melden Sie sich an. Öffnen Sie einen Terminal-Tab und melden Sie sich dort bei Ihrem Agent an, zum Beispiel mit `codex login --device-auth`. Das Volume bewahrt diese Anmeldung auf.

Im Modus `dev` kann jede Person, die die Adresse öffnen kann, ein Konto erstellen. Um dies zu verhindern, deaktivieren Sie **Open sign-up** unter **Preferences → Administration → Sign-Up & Access**.

Verwenden Sie den Modus `solo` nicht in einem Container. LeapMux nimmt dann nur auf `127.0.0.1` innerhalb des Containers Verbindungen an, sodass der veröffentlichte Port nicht antwortet.

## Einen Worker ausführen {#run-a-worker}

Ein Worker verbindet sich mit Ihrem Hub. Sein Container veröffentlicht daher keinen Port.

1. Klicken Sie in LeapMux im Abschnitt **Workers** auf **+**. Lassen Sie den Dialog geöffnet, weil er den Registrierungsschlüssel enthält.
2. Registrieren Sie den Worker in einem temporären Container. Kopieren Sie die Adresse und den Schlüssel aus dem Dialog:

   ```bash
   docker run --rm -v leapmux-worker:/home/leapmux my-leapmux \
     leapmux daemon worker register --hub https://hub.example.com \
     --registration-key <key> --name docker-1
   ```

3. Starten Sie den Worker mit demselben Volume:

   ```bash
   docker run -d --name leapmux-worker --restart unless-stopped --stop-timeout 180 \
     -e LEAPMUX_MODE=worker \
     -v leapmux-worker:/home/leapmux \
     my-leapmux
   ```

Der Worker erscheint mit einem grünen Punkt im Abschnitt **Workers**.

## Ein Image wählen {#choose-an-image}

| Image | Inhalt |
| --- | --- |
| `{{< container-image >}}` | Alpine Linux mit Git, Bash und Zsh |
| `{{< container-image ubuntu >}}` | Ubuntu mit denselben Tools |
| `{{< container-image browser >}}` | Alpine Linux mit einem Browser, etwa 1 GB größer |
| `{{< container-image ubuntu-browser >}}` | Ubuntu mit einem Browser, etwa 1 GB größer |

- **Für Browser-Tabs** verwenden Sie auf dem Worker ein Image mit einem Browser. Es führt den Browser ohne dessen Sandbox aus, weil diese in einem normalen Container nicht verfügbar ist. Eine schädliche Seite kann dann im Container mit den Rechten des Kontos `leapmux` handeln. Siehe [Browser auf einem Worker](/docs/self-hosting/worker-browser/).
- **`dev`** ist der neueste Build des Entwicklungs-Branches. Er ändert sich häufig.
- **Stabile Versionen** erhalten außerdem die Image-Tags `latest`, `<version>` und `<major>`. Hängen Sie für die anderen Images der Tabelle deren Zusatz an, zum Beispiel `latest-ubuntu`. Verwenden Sie im Produktivbetrieb das Image-Tag `<version>`, damit eine Aktualisierung nur stattfindet, wenn Sie sich dafür entscheiden. Vor der ersten stabilen Version gibt es nur `dev`.

## Den Container konfigurieren {#configure-the-container}

Die Variable `LEAPMUX_MODE` ist erforderlich. Ihr Wert ist `hub`, `worker` oder `dev`. Alle anderen Optionen und Dateien sind dieselben wie auf einem Host. Legen Sie eine Option auf eine dieser Arten fest:

- **Als Variable:** zum Beispiel `-e LEAPMUX_HUB_LOG_LEVEL=debug`. Das Präfix ist `LEAPMUX_HUB_` für `hub` und `dev` und `LEAPMUX_WORKER_` für `worker`. Eine `storage`-Option können Sie nicht mit einer Variablen festlegen.
- **In der Konfigurationsdatei:** zum Beispiel `/home/leapmux/.config/leapmux/hub/hub.yaml` im Volume. Verwenden Sie die Datei für die Adresse einer externen Datenbank.

Um eine Konfigurationsdatei des Hosts zu verwenden, fügen Sie `docker run` diese Option hinzu:

```bash
-v "$PWD/hub.yaml:/home/leapmux/.config/leapmux/hub/hub.yaml:ro"
```

{{< callout type="warning" >}}
Fügen Sie bei einer externen Datenbank `--config /home/leapmux/.config/leapmux/hub/hub.yaml` zu `create-admin` hinzu und stellen Sie diesem Container dieselbe Konfigurationsdatei bereit. Ohne die Datei erstellt der Befehl das Konto in einer SQLite-Datei. Der Hub hat dann keinen Administrator, und die erste Person, die ihn öffnet, wird Administrator.
{{< /callout >}}

Behalten Sie das Volume auch bei einer externen Datenbank, weil es die Datei `encryption.key` enthält. Wenn Sie mehrere Volumes bevorzugen, binden Sie unter jedem dieser Pfade eines ein:

| Pfad | Enthält |
| --- | --- |
| `/home/leapmux/.local/share/leapmux` | Datenbanken, Verschlüsselungsschlüssel und die Identität eines Workers |
| `/home/leapmux/.local/state/leapmux` | Logs, nicht abgeschlossene Registrierungen und die Schlüssel anderer Worker |
| `/home/leapmux/.config/leapmux` | Konfigurationsdateien |
| `/home/leapmux/.cache/leapmux` | Downloads, die LeapMux wiederholen kann |

Die Anmeldung eines Agents liegt außerhalb dieser Pfade, zum Beispiel in `/home/leapmux/.codex`. Für einen Worker ist ein einziges Volume unter `/home/leapmux` einfacher.

## Mit einem laufenden Container arbeiten {#work-with-a-running-container}

```bash
docker logs -f leapmux-hub
docker exec leapmux-hub leapmux daemon hub status
docker stop leapmux-hub
docker start leapmux-hub
```

Verwenden Sie Docker, um LeapMux zu stoppen, zu starten oder neu zu starten. Die Befehle `leapmux daemon <mode> start`, `restart` und `enable` installieren einen Dienst des Betriebssystems, aber in einem Container gibt es keine Betriebssystemdienste.

Einen Worker können Sie in der App mit **Restart Worker…** neu starten. Dies installiert kein neues Image. Wie Sie einen Container aktualisieren und sichern, zeigt die Seite [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/).

Ein Programm wie Kubernetes kann `/livez` und `/readyz` auf Port 4327 abfragen. Siehe [Health-Endpunkte](/docs/self-hosting/configuration-reference/#health-endpoints). Legen Sie `terminationGracePeriodSeconds: 180` fest, um dieselben drei Minuten zu gewähren.

## Den Benutzer des Containers wählen {#choose-the-user-of-the-container}

LeapMux läuft unter dem Konto `leapmux` mit der UID 1000 und der GID 1000. Bei benannten Volumes müssen Sie nichts tun.

Wichtig wird dies, wenn Sie ein Verzeichnis des Hosts einbinden, zum Beispiel Ihren Quellcode. Die Agents müssen dann Dateien schreiben, die Ihnen gehören. Sie haben zwei Möglichkeiten:

- **Ihr Verzeichnis gehört der UID 1000:** Binden Sie es ein. Dies ist auf den meisten Linux-Rechnern das erste Konto. `id -u` gibt Ihre UID aus.
- **Ihr Verzeichnis gehört einer anderen UID:** Starten Sie den Container als `root` und übergeben Sie LeapMux Ihre IDs. LeapMux wechselt zu diesen IDs, bevor es startet:

  ```bash
  docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
    --user root -e LEAPMUX_UID="$(id -u)" -e LEAPMUX_GID="$(id -g)" \
    -p 127.0.0.1:4327:4327 \
    -e LEAPMUX_MODE=dev \
    -v leapmux-dev:/home/leapmux \
    -v "$HOME/src:/home/leapmux/src" \
    my-leapmux
  ```

Beachten Sie bei der zweiten Möglichkeit diese Regeln:

- **Verwenden Sie dieselben Optionen für jeden Container des Volumes,** auch für `create-admin` und `register`.
- **Beginnen Sie mit einem neuen Volume.** LeapMux bindet seine Daten an die UID, die sie erstellt hat, und lehnt die Daten unter einer anderen UID ab.
- **Fügen Sie `docker exec` die Option `--user leapmux` hinzu,** weil `docker exec` in diesem Container als `root` läuft.
- **Verwenden Sie kein schreibgeschütztes Root-Dateisystem.** LeapMux schreibt die neuen IDs in `/etc/passwd` und `/etc/group`.
- **Wählen Sie eine UID, die das Image nicht verwendet.** Zum Beispiel gehört 65534 zu `nobody`.

Verwenden Sie `--user 1001:1001` oder eine andere UID nicht allein. Das Image hat dafür kein Konto. LeapMux findet deshalb kein Home-Verzeichnis, und der Container stoppt.

{{< callout type="warning" >}}
Mit `--user root` und ohne `LEAPMUX_UID` und `LEAPMUX_GID` laufen LeapMux und alle Agents im Container als `root`. Sie können jede Datei eines eingebundenen Verzeichnisses ändern. Wenn ein Agent dies wirklich benötigt, binden Sie das Volume unter `/root` ein, weil LeapMux seine Dateien dann dort aufbewahrt.
{{< /callout >}}

## Die Rechte des Containers einschränken {#restrict-the-container}

Manche Plattformen entziehen einem Container Rechte. LeapMux benötigt dann weitere Optionen. Wenn mehrere Zeilen zutreffen, kombinieren Sie die Optionen:

| Sie verwenden | Zusätzlich festlegen |
| --- | --- |
| `--cap-drop ALL` | `--security-opt no-new-privileges`. In Kubernetes ist dies `allowPrivilegeEscalation: false`. |
| `--read-only` | `--tmpfs /run:exec,uid=1000,gid=1000` und `--tmpfs /tmp` |
| `--cap-drop ALL` sowie `LEAPMUX_UID` oder `LEAPMUX_GID` | `--cap-add` für `CHOWN`, `SETUID` und `SETGID`. Die Ubuntu-Images benötigen außerdem `DAC_READ_SEARCH`. |
| `--cap-drop ALL`, und LeapMux läuft als `root` | `--cap-add CHOWN` |

Die Images geben ihren Benutzer als Zahl an. Kubernetes akzeptiert deshalb `runAsNonRoot: true` ohne `runAsUser`.

Wenn Ihr eigenes Image LeapMux über ein Skript startet, verwenden Sie darin nicht `#!/command/with-contenv`. Diese Zeile setzt `HOME` auf `/root` zurück, und LeapMux kann seine Dateien dann nicht schreiben.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

Führen Sie zuerst `docker logs <container>` aus. Die Seite [Probleme mit Diensten und Containern beheben](/docs/troubleshooting/services-and-containers/) erklärt die Meldungen.

## Verwandte Seiten {#related}

- [Checkliste für den Produktivbetrieb](/docs/self-hosting/production-checklist/): was ein Hub für ein Team benötigt.
- [Worker verwalten](/docs/self-hosting/managing-workers/): Registrierung per Skript und die Dateien eines Workers.
- [Konfiguration](/docs/self-hosting/configuration/): Optionen, Adressen und Datenbanken.
