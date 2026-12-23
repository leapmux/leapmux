---
title: "Probleme mit LeapMux Desktop beheben"
description: "Hilfe, wenn Connect deaktiviert bleibt, der Startbildschirm einen Fehler zeigt, Agents mit dem Fenster beendet werden oder der Befehl leapmux fehlt."
type: docs
weight: 1
source_blob: 4e3e5fc670d8ecc6278343ab4fced998ed59a90e
---

Diese Seite hilft, wenn LeapMux Desktop nicht startet, keine Verbindung herstellt oder Ihre Agents beendet. Führen Sie jede Prüfung auf dem Computer aus, auf dem das Problem auftritt.

Der **Startbildschirm** ist der erste Bildschirm von LeapMux Desktop, mit den Karten **Solo** und **Distributed**.

## Der Startbildschirm verlangt den Festplattenvollzugriff (macOS) {#the-start-screen-asks-for-full-disk-access-macos}

Der Startbildschirm zeigt die Karte **Full Disk Access required** (Festplattenvollzugriff erforderlich), und Sie können nicht auf **Connect** klicken.

Im Solo-Modus führt LeapMux Desktop Ihre Agents auf diesem Mac aus und zeigt die Ordner Ihres Home-Verzeichnisses an. macOS sperrt einige dieser Ordner, bis Sie LeapMux Desktop den Zugriff gewähren.

1. Klicken Sie auf der Karte auf **Open System Settings**. Die Seite für den Festplattenvollzugriff öffnet sich.
2. Aktivieren Sie **LeapMux Desktop** in der Liste.
3. Kehren Sie zu LeapMux Desktop zurück. Die App startet kurz darauf von selbst neu, und **Connect** funktioniert.

Für **Distributed** benötigen Sie diesen Zugriff nicht, weil Ihre Agents dann auf anderen Rechnern laufen. Die Ausnahme ist die Einstellung **Run local Worker on this device**, die ebenfalls Agents auf diesem Mac ausführt. Wenn der Zugriff fehlt, zeigt **Preferences → Desktop** eine Warnung mit der Schaltfläche **Open Settings**. Beenden Sie LeapMux Desktop, nachdem Sie den Zugriff gewährt haben, und öffnen Sie die App erneut.

## Der Startbildschirm meldet „the data directory is in use by another instance“ {#the-start-screen-says-the-data-directory-is-in-use-by-another-instance}

LeapMux läuft bereits auf diesem Computer, meistens weil Sie es mit `leapmux up` gestartet haben. LeapMux Desktop verwendet im Solo-Modus dieselben Daten wie `leapmux up`. Deshalb kann immer nur eines von beiden laufen.

Um die laufende Instanz zu sehen, geben Sie diesen Befehl in einem Terminal ein:

```sh
leapmux daemon solo status
```

Wählen Sie dann eine der beiden Möglichkeiten:

- **Die laufende Instanz behalten.** Wählen Sie auf dem Startbildschirm **Distributed**, geben Sie `http://127.0.0.1:4327` ein, klicken Sie auf **Connect** und melden Sie sich an. Sie können diese Adresse auch in einem Webbrowser öffnen. Sie sehen dieselben Workspaces.
- **LeapMux Desktop verwenden.** Dies beendet die Agents und Terminals der laufenden Instanz. Führen Sie diese beiden Befehle aus und klicken Sie dann erneut auf **Connect**:

  ```sh
  leapmux down
  leapmux daemon solo disable
  ```

  Der zweite Befehl entfernt den Hintergrunddienst. Ohne diesen Befehl startet der Dienst wieder, wenn Sie sich am Computer anmelden oder wenn der Computer startet, und Sie sehen diesen Fehler erneut.

Wenn `leapmux daemon solo status` keine laufende Instanz zeigt oder Sie den Befehl `leapmux` nie installiert haben, läuft noch ein Teil einer früheren Instanz von LeapMux Desktop. Starten Sie den Computer neu.

## Der Startbildschirm meldet „cannot reach Hub“ {#the-start-screen-says-cannot-reach-hub}

LeapMux Desktop hat unter der Adresse, die Sie für **Distributed** eingegeben haben, keinen Hub gefunden.

1. Öffnen Sie dieselbe Adresse in einem Webbrowser auf diesem Computer.
2. Wenn der Browser keine Seite von LeapMux zeigt, läuft der Hub nicht, oder Ihr Netzwerk erreicht ihn nicht. Prüfen Sie Ihr VPN und fragen Sie die Person, die den Hub betreibt.
3. Wenn der Browser die Seite zeigt, vergleichen Sie die beiden Adressen. LeapMux Desktop verwendet `https://`, wenn Sie den ersten Teil weglassen. Geben Sie für einen Hub ohne HTTPS die vollständige Adresse ein, zum Beispiel `http://192.168.1.20:4327`.

## Die App öffnet sich im falschen Modus oder mit dem falschen Hub {#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub}

LeapMux Desktop stellt beim Start die Verbindung her, die Sie zuletzt gewählt haben. Um neu zu wählen, klicken Sie auf die Schaltfläche **Menu** (☰) und dann auf **Switch Mode…**. Wenn Sie die Anmeldeseite eines Hubs sehen, klicken Sie am Ende der Seite auf **Switch Mode…**. Danach erscheint der Startbildschirm.

Ein Wechsel des Modus beendet die Agents und Terminals, die LeapMux Desktop auf diesem Computer ausführt. LeapMux fragt vorher nach, wenn eines davon noch arbeitet.

## Meine Agents wurden beendet, als ich das Fenster geschlossen habe {#my-agents-stopped-when-i-closed-the-window}

Das Schließen des Fensters beendet LeapMux Desktop und damit auch die Agents, die die App ausführt. So verhindern Sie das:

1. Öffnen Sie **Preferences → Desktop**.
2. Aktivieren Sie **Menu bar icon** unter macOS oder **Tray icon** unter Windows und Linux.

Von nun an wird das Fenster beim Schließen nur ausgeblendet. Um es wieder zu sehen, wählen Sie im Menü des Symbols **Show LeapMux**.

Ihre Unterhaltungen sind nicht verloren. Öffnen Sie LeapMux Desktop und wählen Sie den Tab des Agents aus. Einen Durchgang, der abgebrochen wurde, wiederholt LeapMux nicht. Wenn Sie über dem Composer, dem Nachrichtenfeld des Chats, **Resume** sehen, klicken Sie darauf. Senden Sie dann eine Nachricht wie „Mach dort weiter, wo du aufgehört hast“. Die Seite [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/) führt alle anderen Fälle auf, zum Beispiel den Ruhezustand und das Abmelden.

## Das Tray-Symbol erscheint unter Linux nicht {#the-tray-icon-does-not-appear-on-linux}

**Preferences → Desktop** zeigt unter **Tray icon** die Meldung „LeapMux could not create a tray icon on this desktop“ (LeapMux konnte auf diesem Desktop kein Tray-Symbol erstellen). Ihrem System fehlt eine Bibliothek für solche Symbole.

1. Installieren Sie die Bibliothek. Führen Sie unter Debian und Ubuntu `sudo apt install libayatana-appindicator3-1` aus.
2. Deaktivieren Sie **Tray icon** in **Preferences → Desktop** und aktivieren Sie die Einstellung dann wieder.

Solange das Symbol nicht erscheint, wird LeapMux Desktop beendet, wenn Sie das Fenster schließen.

## Der Launcher zeigt „No agents available“ {#the-launcher-shows-no-agents-available}

Der Launcher ist das Formular, mit dem Sie einen Tab öffnen. LeapMux Desktop installiert keine Agents. Die App findet die Agents, die in Ihrer eigenen Shell auf diesem Computer funktionieren. Unter Windows ist diese Shell PowerShell. Einen Agent, den Sie nur in WSL installiert haben, findet LeapMux daher nicht.

Öffnen Sie in LeapMux einen Terminal-Tab und starten Sie dort Ihren Agent, zum Beispiel mit `claude`. Wenn das funktioniert, klicken Sie im Agent-Menü des Launchers auf **Refresh Agents and Models**. Wenn die Shell den Befehl nicht findet, lesen Sie die Seite [Probleme mit Agents und Terminals beheben](/docs/troubleshooting/agents-and-terminals/).

## Ein Terminal meldet, dass `leapmux` nicht gefunden wurde {#a-terminal-says-that-leapmux-is-not-found}

Dieser Abschnitt betrifft Ihr eigenes Terminal außerhalb von LeapMux. Was zu tun ist, hängt davon ab, wie Sie LeapMux Desktop installiert haben:

- **macOS:** Öffnen Sie **Preferences → Developer Tools**. Aktivieren Sie in der Zeile dieses Computers den Schalter in der Spalte **Terminal**. Öffnen Sie dann ein neues Terminalfenster.
- **Windows und das `.deb`-Paket unter Linux:** Das Installationsprogramm fügt den Befehl hinzu. Öffnen Sie ein neues Terminalfenster.
- **Die `.AppImage`-Datei unter Linux:** Sie enthält den Befehl nicht. Daher fehlt er auch in einem Terminal-Tab in LeapMux. [Installieren Sie den Befehl `leapmux`](/docs/getting-started/installation/#install-the-leapmux-command) zusätzlich.

## LeapMux Desktop lässt sich nicht öffnen {#leapmux-desktop-does-not-open}

Starten Sie die App aus einem Terminal. Unter macOS und Linux gibt sie ihre Fehler dann dort aus.

{{< tabs >}}
{{< tab name="macOS" >}}
```sh
"/Applications/LeapMux Desktop.app/Contents/MacOS/LeapMux Desktop"
```
{{< /tab >}}
{{< tab name="Linux" >}}
```sh
leapmux-desktop
```

Bei der `.AppImage`-Datei führen Sie die Datei selbst aus. Wenn sie meldet, dass sie kein `fusermount` findet, fügen Sie die Option `--appimage-extract-and-run` hinzu.

Wenn die Ausgabe ``version `GLIBC_2.39' not found`` enthält, ist Ihr System zu alt für LeapMux Desktop. Die Seite [LeapMux installieren](/docs/getting-started/installation/#install-leapmux-desktop) zeigt, welche Systeme unterstützt werden und was Sie auf einem älteren System verwenden können.
{{< /tab >}}
{{< tab name="Windows" >}}
Unter Windows gibt die App in einem Terminal nichts aus. Lesen Sie stattdessen ihre [Logdatei](#where-the-log-of-leapmux-desktop-is). Führen Sie dann das [Installationsprogramm](/download/#windows) erneut aus. Die App benötigt Microsoft Edge WebView2, und das Installationsprogramm installiert diese Komponente, wenn sie fehlt.
{{< /tab >}}
{{< /tabs >}}

Fügen Sie die Ausgabe und die [Logdatei](#where-the-log-of-leapmux-desktop-is) Ihrer [Problemmeldung](/docs/troubleshooting/#report-a-problem) bei.

## Wo das Log von LeapMux Desktop liegt {#where-the-log-of-leapmux-desktop-is}

LeapMux Desktop schreibt für jeden Start eine Logdatei. Im Solo-Modus enthält die Datei auch die Meldungen des Hubs und des Workers, die in der App laufen.

Um den Ordner zu öffnen, klicken Sie auf die Schaltfläche **Menu** (☰), wählen Sie **About LeapMux Desktop…** und klicken Sie auf **Open Log Folder**. Der Dialog zeigt auch den Pfad der aktuellen Datei. Der Startbildschirm zeigt denselben Pfad und dieselbe Schaltfläche unterhalb einer Fehlermeldung.

Wenn sich die App nicht öffnen lässt, öffnen Sie den Ordner selbst:

| System | Ordner |
| --- | --- |
| macOS und Linux | `~/.local/state/leapmux/desktop/logs` |
| Windows | `%LOCALAPPDATA%\leapmux\state\desktop\logs` |

Wenn Sie die Dateien nach Namen sortieren, ist die neueste Datei die letzte. LeapMux Desktop behält die Dateien des aktuellen Starts und der zehn Starts davor. Für jeden Start behält die App etwa 12 MiB, in Dateien mit den Endungen `.log`, `.log.1` und `.log.2`. Die Datei `.log` ist die neueste der drei.

LeapMux schreibt kein Passwort, kein Token und keinen Text Ihrer Chats in diese Datei. Die Datei enthält jedoch die Namen von Ordnern und Branches sowie die Adressen Ihres Hubs und Ihrer Tunnel. Sie enthält auch Fehlermeldungen von Agents und von Git, und LeapMux kann nicht prüfen, was ein anderes Programm schreibt. Lesen Sie die Datei, bevor Sie sie an jemanden senden.

### Meldungen des Fensters {#messages-of-the-window}

Die Logdatei enthält nicht die Meldungen des Fensters selbst, zum Beispiel einen Fehler beim Darstellen eines Chats. Der Web Inspector zeigt diese Meldungen an, aber nur, solange die App läuft.

1. Klicken Sie auf die Schaltfläche **Menu** (☰) und wählen Sie **Open Web Inspector**. Sie können auch `⌥⌘I` / `Ctrl+Alt+I` drücken.
2. Wählen Sie im Inspector den Tab **Console**.
3. Für mehr Details aktivieren Sie **Debug logging** in **Preferences → Advanced**.
4. Wiederholen Sie die Schritte, die das Problem verursachen, und kopieren Sie die Meldungen.

Wenn Sie LeapMux stattdessen mit `leapmux up` ausführen, gibt `leapmux daemon solo logs` das Log aus.
