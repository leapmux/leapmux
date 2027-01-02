---
title: "LeapMux installieren"
description: "Installieren Sie LeapMux Desktop oder den Befehl leapmux unter macOS, Windows und Linux: Anforderungen, erster Start, Aktualisierung und Entfernung."
type: docs
weight: 3
source_blob: 9cf69debdc6eccdd683d890207253298ae5b447b
---

Diese Seite beschreibt alle Wege, LeapMux auf einem Computer zu installieren. Wenn Sie LeapMux installieren und sofort Ihre ersten Agents starten möchten, folgen Sie dem [Schnellstart](/docs/getting-started/quick-start/).

- **LeapMux Desktop:** eine App mit eigenem Fenster. Wählen Sie die App für den Computer, an dem Sie arbeiten.
- **Der Befehl `leapmux`:** LeapMux läuft im Hintergrund, und Sie verwenden es in einem Webbrowser. Wählen Sie diesen Weg für einen Server oder für einen Computer, auf dem Agents ohne geöffnete App laufen müssen.

Beide zeigen dieselbe Oberfläche. Die Seite [Ein Setup wählen](/docs/getting-started/choose-a-setup/) vergleicht sie.

## Anforderungen {#requirements}

| System | LeapMux Desktop | Der Befehl `leapmux` |
| --- | --- | --- |
| macOS auf Apple Silicon | Ja | Ja |
| macOS auf Intel | Nein | Nur als [Build aus dem Quellcode](#other-ways-to-install) |
| Windows auf x64 | Ja | Ja |
| Linux auf x64 oder ARM64 | Ja | Ja |

Außerdem benötigen Sie:

- Mindestens einen [unterstützten Coding-Agent](/agents/). Er muss auf dem Computer installiert sein, auf dem er laufen soll, und Sie müssen dort bei ihm angemeldet sein. LeapMux installiert keinen Agent. Installieren Sie den Agent unter Windows in Windows selbst, denn LeapMux findet keinen Agent, der nur in WSL vorhanden ist.
- Git, wenn Sie jedem Agent einen eigenen Worktree geben möchten.

## LeapMux Desktop installieren {#install-leapmux-desktop}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [Laden Sie die `.dmg`-Datei herunter](/download/#macos) und öffnen Sie sie.
2. Ziehen Sie **LeapMux Desktop** in den Ordner „Programme“ (Applications).

Mit [Homebrew](https://brew.sh/) führen Sie stattdessen diesen Befehl aus:

{{< install-command kind="homebrew-desktop" >}}
{{< /tab >}}

{{< tab name="Windows" >}}
1. [Laden Sie die `.msi`-Datei herunter](/download/#windows).
2. Das Installationsprogramm ist nicht signiert. Wenn Sie die Datei vor dem Ausführen prüfen möchten, öffnen Sie PowerShell im Download-Ordner und berechnen Sie die SHA-256-Prüfsumme der Datei:

   ```powershell
   Get-FileHash .\LeapMuxDesktop_*_x64.msi
   ```

   Der Wert unter `Hash` muss mit der Prüfsumme auf der [Download-Seite](/download/#windows) übereinstimmen. Groß- und Kleinschreibung spielen keine Rolle.
3. Führen Sie die Datei aus. Die Datei installiert LeapMux für Ihr Konto, ohne Administratorrechte. Wenn Windows vor einem unbekannten Herausgeber warnt, klicken Sie auf „Weitere Informationen“ (More info) und dann auf „Trotzdem ausführen“ (Run anyway).

Das Installationsprogramm fügt auch den Befehl `leapmux` zu Ihrem `PATH` hinzu.
{{< /tab >}}

{{< tab name="Linux" >}}
LeapMux Desktop benötigt glibc, die C-Bibliothek des Systems, in Version 2.39 oder neuer. Ubuntu 24.04, Debian 13 und neuere Versionen erfüllen diese Anforderung. Um die glibc-Version Ihres Systems zu sehen, führen Sie `ldd --version` aus. Auf einem älteren System [installieren Sie stattdessen den Befehl `leapmux`](#install-the-leapmux-command) und verwenden Sie LeapMux im Webbrowser. Der Befehl benötigt keine glibc.

Es gibt zwei Pakete, und Sie können [beide herunterladen](/download/#linux):

- **`.deb`, für Debian und Ubuntu:** Dieses Paket installiert auch den Befehl `leapmux`. Führen Sie im Download-Ordner diesen Befehl aus:

  ```sh
  sudo apt install ./leapmux-desktop_*.deb
  ```

- **`.AppImage`, für andere Distributionen:** eine einzelne Datei, die ohne Installation läuft. Führen Sie im Download-Ordner diese Befehle aus:

  ```sh
  chmod +x leapmux-desktop_*.AppImage
  ./leapmux-desktop_*.AppImage
  ```

  Wenn das AppImage meldet, dass es kein `fusermount` findet, ergänzen Sie den zweiten Befehl um die Option `--appimage-extract-and-run`.

Das AppImage enthält den Befehl `leapmux` nicht. Ihre Agents funktionieren, aber sie können andere Agents nicht starten und ihnen keine Nachrichten senden, und die [Agent Skills](/docs/cli/agent-skills/) funktionieren nicht. Wenn Sie diese Funktionen nutzen möchten, [installieren Sie zusätzlich den Befehl `leapmux`](#install-the-leapmux-command).
{{< /tab >}}
{{< /tabs >}}

## LeapMux Desktop zum ersten Mal öffnen {#open-leapmux-desktop-for-the-first-time}

{{< screenshot src="launcher-view" alt="Der Startbildschirm von LeapMux Desktop mit den Karten Solo und Distributed" caption="Der Startbildschirm. Solo führt alles auf diesem Computer aus." >}}

Klicken Sie auf **Solo**, um LeapMux auf diesem Computer zu starten. Wenn die App unter macOS um Zugriff bittet, gewähren Sie **LeapMux Desktop** den [Festplattenvollzugriff (Full Disk Access)](/docs/getting-started/operating-system-permissions/#full-disk-access). Sie können auch **Computer Use** einschalten. Klicken Sie auf **Launch**, um die App einmal neu zu starten.

Um den Hub Ihres Teams zu verwenden, klicken Sie auf **Distributed**. Geben Sie die Adresse unter **Hub URL** ein und klicken Sie auf **Connect**. Klicken Sie auf **Back** oder drücken Sie `Escape`, um Ihre Auswahl zu ändern.

LeapMux merkt sich Ihre Auswahl. Um sie später zu ändern, klicken Sie oben links auf die Schaltfläche **Menu** und wählen Sie **Switch Mode…** aus.

Unter macOS installiert die App den Befehl `leapmux` nicht für Ihr eigenes Terminal. Wenn Sie ihn dort nutzen möchten, öffnen Sie **Preferences → Developer Tools** und aktivieren Sie den Schalter **Terminal**. Die Seite [Entwicklertools einrichten](/docs/cli/developer-tools/) erklärt diese Tools.

## Den Befehl `leapmux` installieren {#install-the-leapmux-command}

Unter macOS und Linux lädt das Installationsskript das Programm herunter, prüft seine SHA-256-Prüfsumme und installiert `leapmux` und den Kurznamen `lmx` in `~/.local/bin`. Unter macOS verweisen beide Befehle auf das Programm in `LeapMux Service.app` in diesem Ordner. Bei einem Update ersetzt das Skript eine eigenständige ausführbare Datei durch einen Link. Die App enthält LeapMux Computer Use. Unter Linux installiert das Skript `leapmux-computer-use` im selben Ordner wie die Befehle:

{{< install-command kind="install-script" >}}

Sie können [das Skript lesen](/install.sh), bevor Sie es ausführen. Drei Variablen ändern sein Verhalten. Setzen Sie die Variablen für `sh`, wie in `curl … | LEAPMUX_CHANNEL=prerelease sh`:

- `LEAPMUX_INSTALL_DIR` gibt einen anderen Ordner für das Programm an.
- `LEAPMUX_CHANNEL` wählt `stable` oder `prerelease` aus. Ohne diese Variable installiert das Skript die neueste stabile Version oder, solange es keine stabile Version gibt, die neueste Vorabversion.
- `LEAPMUX_VERSION` installiert eine bestimmte Version: eine Versionsnummer wie `1.2.3` oder das Tag einer Vorabversion wie `prerelease-20261222-083440`. Sie finden beides in der [Liste der Releases](https://github.com/leapmux/leapmux/releases). Nur die drei neuesten Vorabversionen bleiben verfügbar. Kombinieren Sie diese Variable nicht mit `LEAPMUX_CHANNEL`.

Mit [Homebrew](https://brew.sh/) führen Sie stattdessen diesen Befehl aus:

{{< install-command kind="homebrew-cli" >}}

Unter Windows oder ohne Skript [verwenden Sie eine Archivdatei](/download/#install-from-an-archive).

Prüfen Sie die Installation:

```sh
leapmux --version
```

Starten Sie dann LeapMux und beantworten Sie die beiden Fragen:

```sh
leapmux up
```

Die Seite [Schnellstart](/docs/getting-started/quick-start/#install-and-open-leapmux) erklärt die Fragen und den ersten Aufruf im Browser. Für einen Server, den mehrere Personen verwenden, fahren Sie mit der Seite [Ein Setup wählen](/docs/getting-started/choose-a-setup/#a-team) fort.

## Aktualisieren {#update}

LeapMux aktualisiert sich nicht selbst. Eine Aktualisierung stoppt die Agents, die in diesem Moment arbeiten. Ihre Workspaces und Unterhaltungen bleiben normalerweise erhalten.

{{< callout type="warning" >}}
LeapMux ist eine Vorabversion, und eine neue Version kann möglicherweise die Datenbank der alten nicht lesen. Wenn Sie Ihre Unterhaltungen benötigen, beenden Sie LeapMux oder führen Sie `leapmux down` aus, und kopieren Sie vor der Aktualisierung den Ordner `~/.local/share/leapmux/solo`. Unter Windows ist es der Ordner `%LOCALAPPDATA%\leapmux\data\solo`.
{{< /callout >}}

- **LeapMux Desktop:** Beenden Sie die App, laden Sie das neueste Installationsprogramm herunter und installieren Sie die neue Version über die alte. Mit Homebrew führen Sie `brew upgrade` aus.
- **Der Befehl `leapmux`:** Führen Sie das Installationsskript erneut aus, oder führen Sie `brew upgrade` aus. Starten Sie danach LeapMux neu, weil die alte Version noch läuft:

  ```sh
  leapmux down
  leapmux up
  ```

Lesen Sie für einen Server zuerst die Seite [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/). Diese Seite erklärt die Sicherung, die Reihenfolge der Rechner und die Rückkehr zur alten Version.

Ein Homebrew-Paket gehört zu genau einem Release-Kanal. Ein Paket mit dem Suffix `@prerelease` erhält nur Vorabversionen. Wenn Sie zum stabilen Kanal wechseln möchten, deinstallieren Sie dieses Paket, bevor Sie das andere installieren.

## Entfernen {#remove}

1. Entfernen Sie, was LeapMux außerhalb seiner eigenen Ordner gespeichert hat:
   - **Developer Tools (Entwicklertools):** Deaktivieren Sie unter **Preferences → Developer Tools** die Schalter **Terminal** und **Coding agents**.
   - **Start at login:** Öffnen Sie in LeapMux Desktop **Preferences → Desktop** und deaktivieren Sie **Start at login**. Wenn Sie dasselbe Konto auf anderen Computern verwenden, wählen Sie neben der Einstellung zuerst **Override on This Device** aus. Die anderen Computer behalten dann diese Einstellung.
   - **Gespeicherte SSH-Passwörter und Passphrasen:** Löschen Sie im Passwortspeicher Ihres Betriebssystems, zum Beispiel im macOS-Schlüsselbund (Keychain), die Einträge von `LeapMux SSH Credentials`.
2. Wenn Sie `leapmux up` verwenden, stoppen Sie LeapMux und entfernen Sie den Hintergrunddienst:

   ```sh
   leapmux down
   leapmux daemon solo disable
   ```

3. Beenden Sie LeapMux Desktop und entfernen Sie das Programm:
   - **macOS:** Verschieben Sie **LeapMux Desktop** in den Papierkorb (Trash). Wenn Sie Computer Use eingeschaltet haben, behält jeder Worker seine Kopie von **LeapMux Computer Use** in seinem Datenverzeichnis. Um nur diese Kopie zu entfernen, löschen Sie dort `LeapMux Computer Use.app`. Im Solo-Modus ist das Standardverzeichnis des Workers `~/.local/share/leapmux/solo/worker`. Um den Zugriff zu widerrufen, deaktivieren Sie in den Systemeinstellungen (System Settings) [beide Berechtigungen](/docs/getting-started/operating-system-permissions/#computer-use).
   - **Windows:** Deinstallieren Sie **LeapMux Desktop** in den Windows-Einstellungen.
   - **Debian und Ubuntu:** Führen Sie `sudo apt remove leapmux-desktop` aus.
   - **`.AppImage`:** Löschen Sie die Datei.
   - **Installationsskript:** Löschen Sie in `~/.local/bin` die Dateien `leapmux` und `lmx`. Entfernen Sie unter macOS außerdem `LeapMux Service.app`. Löschen Sie unter Linux außerdem `leapmux-computer-use`.
   - **Homebrew:** Führen Sie `brew uninstall` mit dem Namen des Pakets aus. Wenn Sie auf dem Mac eines der beiden Pakete entfernen, bleiben das andere Paket und die gemeinsamen Daten erhalten.
4. Wenn Sie auch Ihre Workspaces, Unterhaltungen und Logs löschen möchten, löschen Sie die Datenordner. Diesen Schritt können Sie nicht rückgängig machen.
   - **macOS und Linux:** `~/.config/leapmux`, `~/.local/share/leapmux`, `~/.local/state/leapmux` und `~/.cache/leapmux`
   - **Windows:** `%APPDATA%\leapmux` und `%LOCALAPPDATA%\leapmux`

   Wenn Sie nur die Logs von LeapMux Desktop löschen möchten, löschen Sie den Ordner `desktop/logs` in `~/.local/state/leapmux` oder unter Windows in `%LOCALAPPDATA%\leapmux\state`.
5. Das Fenster von LeapMux Desktop bewahrt eine Kopie der Nachrichten und des Codes auf, die Sie angesehen haben. Löschen Sie auch diese Ordner:
   - **macOS:** `~/Library/WebKit/dev.leapmux.desktop` und `~/Library/Caches/dev.leapmux.desktop`
   - **Linux:** `~/.local/share/dev.leapmux.desktop`
   - **Windows:** `%LOCALAPPDATA%\dev.leapmux.desktop`

Wenn Sie LeapMux in einem Webbrowser verwendet haben, löschen Sie in diesem Browser die Websitedaten der Adresse von LeapMux.

Die Worktrees, die LeapMux erstellt hat, sind normale Git-Worktrees. Sie bleiben auf Ihrer Festplatte, bis Sie sie löschen.

## Andere Installationswege {#other-ways-to-install}

- **Container:** Die Seite [In einem Container ausführen](/docs/self-hosting/containers/) zeigt die Images für einen Server. Ein Image enthält keinen Coding-Agent, daher müssen Sie einen hinzufügen.
- **Build aus dem Quellcode:** Die Datei [CONTRIBUTING.md](https://github.com/leapmux/leapmux/blob/main/CONTRIBUTING.md) führt die Tools und die Build-Befehle auf.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **Sie kommen auf dem Startbildschirm nicht weiter, oder die App öffnet sich nicht:** Siehe [Probleme mit LeapMux Desktop beheben](/docs/troubleshooting/desktop-app/).
- **Ihr Terminal findet `leapmux` nicht:** Öffnen Sie ein neues Terminalfenster. Wenn das nicht hilft, fügen Sie den Ordner, den das Installationsskript ausgegeben hat, zu Ihrem `PATH` hinzu.
- **`leapmux up` startet nicht:** Siehe [Probleme mit Diensten und Containern beheben](/docs/troubleshooting/services-and-containers/).
