---
title: "LeapMux herunterladen"
description: "Laden Sie LeapMux Desktop für macOS, Windows oder Linux herunter, oder installieren Sie den Befehl leapmux per Skript, Homebrew, Archivdatei oder Container."
layout: download
# The Markdown export states what the layout renders from data/download.yaml.
markdown_partial: download-markdown.html
source_blob: 6ffc0b31fc077c673e4837e19825ae884882a39f
---

## Aus einer Archivdatei installieren {#install-from-an-archive}

Eine Archivdatei enthält den Befehl `leapmux` für ein bestimmtes System. Die Archivdateien für Linux und Windows enthalten auch `leapmux-computer-use`, das für Computer-Tabs erforderlich ist. Bewahren Sie beide Programme im selben Ordner auf. Verwenden Sie eine Archivdatei unter Windows oder wenn Sie das Installationsskript nicht verwenden können. Laden Sie die Datei für Ihr System aus der Liste oben herunter. Ersetzen Sie in den folgenden Befehlen `<version>`, `<os>` und `<arch>` durch die Teile des Dateinamens.

{{< tabs >}}
{{< tab name="macOS und Linux" selected=true >}}
1. Entpacken Sie die Archivdatei im Download-Ordner und wechseln Sie in den entpackten Ordner:

   ```sh
   tar -xzf leapmux_<version>_<os>_<arch>.tar.gz
   cd leapmux_<version>_<os>_<arch>
   ```

2. Starten Sie LeapMux:

   ```sh
   ./leapmux up
   ```

3. Beantworten Sie die beiden Fragen. Geben Sie bei der zweiten `y` ein, denn Enter allein bricht den Start ab.
4. Öffnen Sie `http://127.0.0.1:4327` in Ihrem Browser und legen Sie ein Passwort fest.

LeapMux startet jedes Mal aus diesem Ordner. Löschen Sie den Ordner daher nicht. Um LeapMux zu stoppen, führen Sie `./leapmux down` aus.
{{< /tab >}}
{{< tab name="Windows" >}}
1. Entpacken Sie die Archivdatei im Download-Ordner und wechseln Sie in den entpackten Ordner:

   ```powershell
   Expand-Archive .\leapmux_<version>_windows_amd64.zip -DestinationPath .\leapmux
   cd .\leapmux\leapmux_<version>_windows_amd64
   ```

2. Starten Sie LeapMux:

   ```powershell
   .\leapmux.exe up
   ```

3. Beantworten Sie die beiden Fragen. Geben Sie bei der zweiten `y` ein, denn Enter allein bricht den Start ab. LeapMux fragt auch nach dem Passwort Ihres Windows-Kontos, weil Windows es benötigt, um LeapMux im Hintergrund zu starten.
4. Öffnen Sie `http://127.0.0.1:4327` in Ihrem Browser und legen Sie ein Passwort fest.

LeapMux startet jedes Mal aus diesem Ordner. Löschen Sie den Ordner daher nicht. Um LeapMux zu stoppen, führen Sie `.\leapmux.exe down` aus.
{{< /tab >}}
{{< tab name="GitHub CLI" >}}
Auf einem Computer ohne Browser können Sie die Archivdatei mit der GitHub CLI herunterladen. Listen Sie zuerst die Releases auf:

```sh
gh release list --repo leapmux/leapmux
```

Laden Sie dann die Archivdatei eines Releases herunter. Ersetzen Sie `<tag>` durch ein Tag aus der Liste:

```sh
gh release download <tag> --repo leapmux/leapmux --pattern 'leapmux_*_linux_amd64.tar.gz'
```

Für ein anderes System muss das Muster auf `linux_arm64.tar.gz`, `darwin_arm64.tar.gz` oder `windows_amd64.zip` enden.
{{< /tab >}}
{{< /tabs >}}

## In einem Container ausführen {#run-in-a-container}

Dieser Befehl führt LeapMux in einem Container aus, den nur dieser Computer erreicht:

```sh
docker run -d --name leapmux \
  -p 127.0.0.1:4327:4327 \
  -v leapmux-home:/home/leapmux \
  -e LEAPMUX_MODE=dev \
  {{< container-image >}}
```

Öffnen Sie `http://127.0.0.1:4327` und erstellen Sie das Administratorkonto. Die erste Person, die eine neue Installation öffnet, erhält dieses Konto. Erstellen Sie es daher, bevor Sie Verbindungen von anderen Computern zulassen.

Das Image enthält keinen Coding-Agent, daher zeigt LeapMux „No agents available“ (keine Agents verfügbar), bis Sie einen hinzufügen. Die Seite [In einem Container ausführen](/docs/self-hosting/containers/) erklärt, wie das geht, und behandelt Aktualisierungen, den Benutzer des Containers und einen Server für ein Team.

## Nächste Schritte {#next-steps}

- [Schnellstart](/docs/getting-started/quick-start/): Führen Sie in etwa fünf Minuten zwei Agents nebeneinander aus.
- [LeapMux installieren](/docs/getting-started/installation/): Informieren Sie sich über die Anforderungen, den ersten Start und darüber, wie Sie LeapMux aktualisieren und entfernen.
- [Unterstützte Agents](/agents/): Erfahren Sie, was mit jedem der {{< agent-provider-count >}} Coding-Agents funktioniert.
