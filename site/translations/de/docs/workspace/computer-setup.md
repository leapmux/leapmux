---
title: "Computer Use einrichten"
description: "Die Begleit-App installieren, die Berechtigungen erteilen und Computer Use auf einem Worker einschalten, damit Sie und Ihre Agents den Desktop im Tab öffnen."
type: docs
weight: 11
source_blob: 5b11e3630653a4cc753eeb38e2e6549c6ac7efce
---

Diese Seite zeigt, wie Sie den Rechner eines Workers für [Computer-Tabs](/docs/workspace/computer/) vorbereiten. Richten Sie Computer Use einmal auf jedem Rechner ein, auf dem ein Worker läuft.

Computer Use ist auf jedem Worker standardmäßig deaktiviert. Sie können Computer Use nur mit einem Befehl auf dem Rechner des Workers oder durch eine Änderung in LeapMux Desktop einschalten.

## Was Sie brauchen {#what-you-need}

Computer Use braucht ein zweites Programm auf dem Rechner des Workers, **LeapMux Computer Use**. Diese Begleit-App erfasst den Bildschirm und gibt die Eingaben ein. Beide Downloads, der für die Desktop-App und der für den Befehl, enthalten die Begleit-App. Im Container-Image fehlt sie.

- **macOS:** Sie brauchen macOS 14 oder neuer und [zwei Berechtigungen](/docs/getting-started/operating-system-permissions/#computer-use) für LeapMux Computer Use.
- **Windows:** Führen Sie den Worker in der Desktop-Sitzung des angemeldeten Benutzers aus. Wählen Sie für einen Worker im Hintergrund den [Start bei der Anmeldung](/docs/getting-started/operating-system-permissions/#windows).
- **Linux:** Installieren Sie für einen isolierten Desktop `sway` oder `Xvfb`. Für den Desktop des angemeldeten Benutzers brauchen Sie eine X11-Sitzung und zum Zeichnen der Steuerungsanzeige Pango mit Cairo. Für das [Stopp-Tastenkürzel](/docs/getting-started/operating-system-permissions/#linux) braucht LeapMux die Berechtigung, die Eingaben einer Tastatur zu lesen. LeapMux Computer Use braucht glibc 2.39 oder neuer, wie in Ubuntu 24.04 und Debian 13.

LeapMux installiert nie einen Dienst mit höheren Rechten und wechselt nie in die Sitzung eines anderen Benutzers.

Ein Worker, den LeapMux über SSH startet, erhält nur das Programm `leapmux`. Wenn Sie Computer Use auf einem Mac ohne LeapMux Desktop verwenden möchten, installieren Sie das [vollständige Paket für den Befehl](/docs/getting-started/installation/#install-the-leapmux-command) und führen Sie den Worker aus diesem Paket aus. Installieren Sie unter Linux das Paket auf diesem Rechner und führen Sie den folgenden Befehl aus:

```bash
leapmux daemon worker computer install --source ~/.local/bin/leapmux-computer-use
```

### Berechtigungen für macOS {#permissions-for-macos}

Befolgen Sie für **LeapMux Computer Use** die [Schritte für macOS](/docs/getting-started/operating-system-permissions/#computer-use). Führen Sie danach `leapmux daemon worker computer check` aus, während der Worker läuft.

### Programme für Linux {#programs-for-linux}

Jedes dieser Programme ergänzt eine Funktion. Der Rest des Computer-Tabs funktioniert auch ohne das Programm.

| Programm | Desktop | Funktion |
| --- | --- | --- |
| `wmctrl` | X11 und `Xvfb` | Verschiebt, vergrößert, verkleinert, fokussiert und schließt Fenster |
| `xclip` | X11 und `Xvfb` | Verwendet die Zwischenablage |
| `parec` | X11 | Gibt den Ton des Desktops wieder |
| `wl-copy`, `wl-paste` | `sway` | Verwendet die Zwischenablage |
| `Xwayland` | `sway` | Führt X11-Anwendungen aus |
| `gtk-launch` | Jeder Desktop | Öffnet eine installierte Anwendung |
| `dbus-daemon` und das Paket `at-spi2-core` | `sway` und `Xvfb` | Liest die Schaltflächen und die Felder von Anwendungen |

Ein Snap startet auf einem virtuellen Desktop nicht. Unter Ubuntu sind Firefox und Chromium Snaps. Installieren Sie für einen virtuellen Desktop deshalb ein anderes Browserpaket, zum Beispiel Google Chrome.

Starten Sie auf einem physischen Desktop Qt-Anwendungen mit der Variablen `QT_LINUX_ACCESSIBILITY_ALWAYS_ON=1`. Ohne sie können Agents die Schaltflächen und die Felder dieser Anwendungen nur lesen, solange ein Screenreader läuft.

## Computer Use einschalten {#turn-computer-use-on}

Computer Use hat zwei Modi. Im Modus `observe` können Sie und Ihre Agents den Desktop ansehen, Screenshots aufnehmen und seinen Text lesen. Im Modus `control` können Sie und Ihre Agents auch Maus und Tastatur verwenden.

{{< callout type="warning" >}}
**Der Modus `control` überlässt Ihren Agents den Desktop.** Ein Agent, der die Steuerung hat, kann jede geöffnete Anwendung mit Ihren Anmeldungen verwenden. Er kann auch Passwort- und Administratorabfragen des Systems beantworten. Wenn er Ihr Passwort kennt, kann er den Bildschirm entsperren. Aktivieren Sie diesen Modus nur auf einem Rechner, auf dem Sie das akzeptieren.
{{< /callout >}}

Prüfen Sie den Befehl im Launcher oder im Computer-Tab. Klicken Sie auf **Run in Terminal**, um den Befehl auf diesem Worker auszuführen, oder auf **Copy**, um ihn selbst auszuführen. Das Terminal öffnet sich in einem schwebenden Fenster neben der Seite, und die Seite prüft automatisch erneut, sobald der Befehl beendet ist. Auf einem Smartphone öffnet sich das Terminal in derselben Kachel.

Um den Modus in einer Shell auf dem Rechner des Workers zu wählen, führen Sie einen dieser Befehle aus:

```bash
# Den Desktop ansehen und steuern
leapmux daemon worker computer enable --mode control

# Oder ihn nur ansehen, Screenshots aufnehmen und seinen Text lesen
leapmux daemon worker computer enable --mode observe
```

Der Befehl ändert die Richtlinie des Workers, der auf diesem Rechner läuft, und gibt das Datenverzeichnis dieses Workers aus. Wenn mehr als ein Worker läuft, ändert der Befehl nichts und listet die Worker auf. Führen Sie ihn dann erneut aus, mit dem `--data-dir` des Workers, den Sie meinen.

Geben Sie `--data-dir` bei jedem Befehl `leapmux daemon worker computer` auf dieser Seite an, wenn der Worker gestoppt ist und ein eigenes Datenverzeichnis hat oder wenn er mit einem anderen `XDG_STATE_HOME` läuft. Ohne diese Option kann der Befehl einen anderen Worker ändern.

Prüfen Sie die Richtlinie, die Begleit-App und was noch fehlt:

```bash
leapmux daemon worker computer check
```

Wenn der Worker läuft, zeigt dieser Befehl, was der Worker meldet. Andernfalls zeigt der Befehl, was ein Worker vorfinden würde, der aus dieser Shell startet. Bei einem Worker, der auf andere Weise startet, kann das Ergebnis anders sein.

Prüfen Sie von einem beliebigen Rechner aus die Berechtigungen und die Video-Encoder Ihrer Worker, die online sind:

```bash
leapmux doctor --computer
```

Sie können jetzt [einen Computer-Tab öffnen](/docs/workspace/computer/#open-a-computer-tab). Wenn noch etwas fehlt, zeigt der Tab es an:

{{< screenshot src="computer-setup-card" alt="Die Karte macOS Computer Use setup in einem Computer-Tab. LeapMux Computer Use ist installiert, läuft und hat die Berechtigung, den Bildschirm aufzunehmen. Die Berechtigung, alle Anwendungen zu steuern, hat ein Kreuz, und der Text darunter nennt die Schritte." caption="Beheben Sie das Problem in jeder Zeile, die ein Kreuz hat, und klicken Sie auf Check Again." >}}

## Computer Use ausschalten {#turn-computer-use-off}

Dieser Befehl schaltet Computer Use in jedem Worker aus, den er auf diesem Rechner findet, und beendet die Sitzungen sofort:

```bash
leapmux daemon worker computer disable
```

Mit `--data-dir` ändert er nur den Worker mit diesem Datenverzeichnis.

Wenn Sie Computer Use unter macOS ausschalten, bleibt die Kopie von LeapMux Computer Use im Datenverzeichnis des Workers. Auch die Berechtigungen in den Systemeinstellungen (System Settings) bleiben erhalten. Deaktivieren Sie die Berechtigungen dort, um den Zugriff zu widerrufen.

Wenn ein Worker die Änderung nicht übernimmt oder wenn der Befehl nicht feststellen kann, welche Worker laufen, ändert der Befehl die anderen Worker trotzdem. Danach zeigt er jedes Problem an und endet mit Exit-Code `1`. Computer Use kann in diesem Fall noch eingeschaltet sein. Starten Sie den Worker neu, bei dem der Befehl fehlgeschlagen ist. Führen Sie den Befehl für einen Worker, der in der Ausgabe nicht erscheint, erneut mit dessen `--data-dir` aus.

## Video auf einem Linux-Worker {#video-on-a-linux-worker}

LeapMux verwendet den Hardware-Encoder des Rechners (VA-API oder NVENC). Wenn der Rechner keinen hat, lädt der Worker eine festgelegte Version der OpenH264-Bibliothek von Cisco herunter. Um stattdessen bei JPEG zu bleiben, verbieten Sie den Download:

```bash
leapmux daemon worker computer enable --allow-openh264-download=false
```

Um den Download wieder zu erlauben, verwenden Sie `--allow-openh264-download=true`. Ohne `--mode` behält der Befehl den Modus bei, den Sie zuvor gewählt haben.

## Verwandte Seiten {#related}

- [Computer-Tabs](/docs/workspace/computer/): Öffnen Sie den Desktop, teilen Sie die Steuerung und zeichnen Sie auf.
- [Ihre Rechner (Worker)](/docs/machines/workers/): Fügen Sie einen weiteren Rechner hinzu.
