---
title: "Terminals"
description: "Öffnen Sie eine Shell in einem Tab, blenden Sie das Quake-Terminal per Tastenkürzel ein, starten Sie beendete Shells neu und bestimmen Sie die Shell-Auswahl."
type: docs
weight: 9
source_blob: 0cfa45752272b95fe2f2c92b44c3fc95f853e81e
---

In einem Terminal-Tab läuft eine Shell auf demselben Rechner wie Ihre Agents. Diese Seite zeigt, wie Sie ein Terminal öffnen, wie Sie eine Shell mit einem Tastenkürzel über Ihren Tabs anzeigen und was geschieht, wenn eine Shell endet.

Die Shell liest Ihre Profildateien. Sie hat daher den Prompt, die Aliasse und den `PATH`, die Sie kennen. Auch Programme, die den gesamten Bildschirm verwenden, funktionieren, zum Beispiel `vim`, `htop` und `tmux`.

## Ein Terminal öffnen {#open-a-terminal}

1. Klicken Sie in der [Tab-Leiste](/docs/workspace/open-a-tab/) auf **New Terminal** oder drücken Sie `⌘T` / `Ctrl+T`. Der Launcher öffnet sich.
2. Prüfen Sie den Ordner und ändern Sie ihn bei Bedarf. Im Launcher ist [der Ordner des aktuellen Tabs](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab) vorausgewählt.
3. Geben Sie einen ersten Befehl ein oder lassen Sie das Feld leer.
4. Drücken Sie `Enter` oder klicken Sie auf **Open Terminal** oder **Run in Terminal**.

Das Terminal öffnet sich anstelle des Launchers. Wenn Sie einen Befehl eingegeben haben, führt die Shell ihn aus, nachdem sie Ihre Profildateien gelesen hat. Die Shell bleibt geöffnet, wenn der Befehl endet.

{{< screenshot src="new-terminal-dialog" alt="Launcher für ein Terminal mit Schaltflächen für den Worker, die Shell, den Ordner, Scratch, den Git-Modus und Options, dem Befehl git status -sb, dem Kontrollkästchen Keep Draft und der Schaltfläche Run in Terminal" caption="Prüfen Sie die Shell und den Ordner über dem Feld für den ersten Befehl." >}}

Die Schaltflächen über dem Feld haben diese Funktionen:

| Schaltfläche | Verwendung |
| --- | --- |
| Worker | Der Rechner, auf dem die Shell läuft |
| Shell | Eine andere Shell, zum Beispiel `bash` |
| Ordner | Der Ordner, in dem die Shell startet |
| **Scratch** | [Ein neuer, leerer Ordner](/docs/agents/start-an-agent/#work-without-a-project) für die Shell |
| Git-Modus | Ein anderer Branch oder [ein Worktree](/docs/workspace/worktrees-and-branches/) |
| **Options** | Ein Titel oder ein übergeordneter Tab für einen [untergeordneten Tab](/docs/workspace/open-a-tab/#open-a-child-tab) |

Drücken Sie `Shift+Enter`, um einen mehrzeiligen Befehl einzugeben. Aktivieren Sie **Keep Draft**, um das Terminal im Hintergrund zu öffnen und das Formular für das nächste Terminal geöffnet zu lassen.

Um eine Shell ohne das Formular zu öffnen, öffnen Sie das Pfeilmenü der Tab-Leiste und wählen Sie unter **Terminals** eine Shell aus. Auch diese Shell startet im Ordner des aktuellen Tabs.

## Quake-Terminal {#quake-terminal}

Das Quake-Terminal ist eine Shell in einem Panel, das sich über Ihre Tabs schiebt. Verwenden Sie es für einen kurzen Befehl wie `git status`, ohne einen neuen Tab zu öffnen. Der Name stammt von der Konsole des Spiels Quake.

1. Wählen Sie einen Tab aus. Die Shell startet im Ordner dieses Tabs.
2. Drücken Sie ``⌃` `` / ``Ctrl+` ``. Verwenden Sie die Taste unter `Esc` und auf einem Mac die Taste Control, nicht die Taste Command. Das Panel öffnet sich.
3. Drücken Sie dieselben Tasten, um das Panel auszublenden.

{{< screenshot src="quake-terminal" alt="Transparentes Terminal-Panel, das den oberen Teil von drei Kacheln verdeckt und die Ausgabe von git diff --stat zeigt" caption="Das Quake-Terminal verdeckt einen Teil Ihrer Kacheln, während Sie es verwenden." >}}

Jeder Ordner hat ein eigenes Quake-Terminal. Alle Tabs, die im selben Ordner arbeiten, zeigen dieselbe Shell, und zwar auf allen Ihren Geräten. Das Tastenkürzel blendet das Panel nur auf dem Gerät ein oder aus, das Sie verwenden. Die Befehle `leapmux terminal quake open`, `close` und `toggle` wirken in jedem geöffneten LeapMux-Fenster, das einen Tab in dem Ordner hat.

Die Shell läuft weiter, während das Panel ausgeblendet ist. Sie endet, wenn Sie `exit` eingeben oder wenn Sie den letzten Tab, der den Ordner verwendet, schließen oder archivieren. Wenn Sie das Tastenkürzel erneut drücken, startet eine neue Shell.

Die Position, die Größe und die Geschwindigkeit des Panels können Sie unter **Preferences → Terminal** festlegen.

## Kopieren, einfügen und scrollen {#copy-paste-and-scroll}

- **Kopieren:** Markieren Sie den Text. LeapMux kopiert ihn sofort.
- **Einfügen:** Drücken Sie `⌘V` / `Ctrl+Shift+V`.
- **Scrollen:** Verwenden Sie das Mausrad oder drücken Sie `⌥PageUp` und `⌥PageDown` / `Alt+PageUp` und `Alt+PageDown`. Ein Terminal behält die letzten 1.000 Zeilen.
- **Den Tab umbenennen:** Doppelklicken Sie auf seinen Namen. Wenn ein Programm einen Fenstertitel setzt, zeigt ihn nur der Tooltip des Tabs.
- **Schrift und Farben:** Legen Sie die Größe des Textes und den Hintergrund unter **Preferences → Terminal** fest und das Farbschema unter **Preferences → Appearance**.

Wenn Sie Text mit der Maus markieren, öffnet sich neben der Auswahl eine kleine Symbolleiste:

- **Quote** und **Paste into Chat** fügen den Text als Codeblock in Ihren Nachrichtenentwurf für einen Agent ein.
- **Comment** schreibt einen [Kommentarentwurf](/docs/guides/review-a-change/) zum Text. Senden Sie ihn zusammen mit Ihren anderen Kommentaren.
- **Ask in Side Chat…** stellt eine Frage zum Text in einem [Nebenchat](/docs/agents/side-chats/).

{{< screenshot src="terminal-selection" alt="Ein Terminal-Tab mit der Ausgabe eines fehlgeschlagenen Tests. Eine Zeile ist markiert, und die kleine Symbolleiste daneben hat fünf Schaltflächen. Die letzte ist Ask in Side Chat." >}}

Die Symbolleiste erfordert eine Maus, weil Sie in einem Terminal mit dem Finger keinen Text markieren können. Einige Programme, zum Beispiel `vim`, können die Maus selbst auslesen. Halten Sie unter Windows und Linux `Shift` gedrückt, um in einem solchen Programm Text zu markieren. Unter macOS können Sie keinen Text markieren, während das Programm die Maus ausliest.

{{< screenshot src="terminal-pane" alt="Terminal-Tab mit der farbigen Ausgabe von git status und go test" caption="Ein Terminal-Tab steht neben dem Diff einer Datei." >}}

Ein Punkt auf einem Terminal-Tab zeigt an, dass etwas geschehen ist, während Sie einen anderen Tab angesehen haben:

- Ein Programm hat den Signalton (Bell) ausgelöst oder eine Benachrichtigung gesendet.
- Die Shell ist beendet.
- Die Shell konnte nicht gestartet werden.

## Wenn die Shell endet {#when-the-shell-ends}

Eine Shell läuft weiter, wenn Sie den Browser schließen, zu einem anderen Workspace wechseln oder die Verbindung verlieren. LeapMux zeigt den aktuellen Bildschirminhalt, wenn Sie zurückkehren. Welche Ereignisse eine Shell beenden, zum Beispiel ein Neustart des Workers, beschreibt die Seite [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/).

Nach dem Ende der Shell bleibt der Tab geöffnet und zeigt die letzte Ausgabe mit dem Exit-Code. Der Name des Tabs ist durchgestrichen.

- Drücken Sie `Enter`, um eine neue Shell im selben Ordner zu starten. LeapMux lässt die alte Ausgabe darüber stehen und führt den ersten Befehl nicht noch einmal aus.
- Drücken Sie `Ctrl+D`, um den Tab zu schließen.

Wenn Sie einen Terminal-Tab schließen, stoppt LeapMux die Shell und alle Programme, die sie gestartet hat. LeapMux [fragt Sie vorher](/docs/workspace/tabs/#close-a-tab), wenn noch ein Programm läuft.

## Den Befehl leapmux in einem Terminal verwenden {#use-the-leapmux-command-in-a-terminal}

Mit dem Befehl `leapmux` steuern Sie Ihre Workspaces aus der Shell. In jedem Terminal steht der Befehl mit eigener Anmeldung bereit, außer in der `.AppImage`-Version von LeapMux Desktop. Dort müssen Sie zuerst [den Befehl installieren](/docs/getting-started/installation/#install-the-leapmux-command). Dieser Befehl zeigt zum Beispiel den Status des Tabs:

```sh
leapmux tab get
```

Ein Quake-Terminal gehört zu einem Ordner und nicht zu einem Tab. Ein Befehl wie `leapmux tab get` benötigt dort daher ein Ziel. Siehe [Befehle in einem Tab](/docs/cli/inside-a-tab/).

Wie Sie mit einem Skript Terminals öffnen, Befehle darin ausführen und ihre Ausgabe lesen, beschreiben die Seiten [Auf Agents, Terminals und Ereignisse warten](/docs/cli/waits-and-events/) und [Terminal-Befehle](/docs/reference/commands/terminals/).

## Die Shells auswählen, die LeapMux anbietet {#choose-the-shells-that-leapmux-offers}

Der [Worker](/docs/machines/workers/), also das Programm, das Ihre Terminals ausführt, sucht bei seinem Start nach Shells. Er bietet zuerst Ihre Standard-Shell an und dann jede dieser Shells, die er in seinem `PATH` findet: `sh`, `bash`, `zsh`, `fish`, `nu`, `elvish`, `pwsh` und `powershell`.

Die Standard-Shell ist die erste vorhandene in dieser Reihenfolge:

1. Der Wert von `LEAPMUX_DEFAULT_SHELL`
2. Der Wert von `SHELL`
3. Die Login-Shell Ihres Kontos oder PowerShell unter Windows

Um eine andere Liste anzubieten, setzen Sie `LEAPMUX_SHELLS` in der Umgebung des Workers. Trennen Sie die Shells mit `:` oder unter Windows mit `;`. Jeder Eintrag ist ein Name oder ein vollständiger Pfad. Mit `LEAPMUX_SHELLS=/bin/bash:fish` bietet der Worker zum Beispiel die Standard-Shell, `/bin/bash` und `fish` an.

Der Worker liest diese Variablen nur bei seinem Start. Ein Worker, der als Dienst läuft, sieht die Variablen Ihrer Shell nicht. Die Seite [Als Dienst ausführen](/docs/self-hosting/services/) zeigt, wie Sie ihm Variablen übergeben.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### Eine Shell fehlt in der Liste {#a-shell-is-missing-from-the-list}

Der Worker sucht nur bei seinem Start nach Shells und nur in seinem eigenen `PATH`. Öffnen Sie bis zu seinem nächsten Start ein Terminal und geben Sie den Namen der neuen Shell ein. Damit der Worker sofort erneut sucht, [starten Sie ihn neu](/docs/machines/workers/). Der Neustart beendet alle Shells und alle laufenden Durchgänge auf diesem Rechner. Warten Sie daher, bis deren Arbeit abgeschlossen ist.

### Das Tastenkürzel für das Quake-Terminal bewirkt nichts {#the-key-for-the-quake-terminal-does-nothing}

Auf einer japanischen Tastatur kann dieses Tastenkürzel die Eingabemethode wechseln. Wählen Sie unter **Preferences → Keyboard Shortcuts** ein anderes Tastenkürzel für **Toggle Quake Terminal**.

### Der Name des Tabs ist blass {#the-name-of-the-tab-is-faded}

Der Rechner ist offline, oder Ihr Gerät hat die Verbindung verloren. Die Shell kann noch laufen. LeapMux zeigt ihre Ausgabe wieder an, sobald die Verbindung wiederhergestellt ist.

## Verwandte Seiten {#related}

- [Einen Agent starten](/docs/agents/start-an-agent/): wie Sie einen Ordner auswählen und die anderen Felder des Launchers ausfüllen.
- [Tastenkürzel](/docs/preferences/keyboard-shortcuts/): alle Tastenkombinationen, die in einem Terminal funktionieren.
- [Einstellungen](/docs/preferences/settings/): Schriften, Farben und das Quake-Terminal.
