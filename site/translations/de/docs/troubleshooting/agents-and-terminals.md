---
title: "Probleme mit Agents und Terminals beheben"
description: "Hilfe bei einem Agent, der fehlt, nicht startet oder nicht antwortet, einem beendeten Terminal, einer fehlenden Shell und dem Fehler „no Hub selected“ im Tab."
type: docs
weight: 2
source_blob: d4a80b4954a4f33a01d6009e3dffa59fd8a6275d
---

Diese Seite hilft, wenn ein Agent oder ein Terminal nicht startet, nicht antwortet oder sich anders verhält als in Ihrer eigenen Shell. Führen Sie jede Prüfung auf dem Rechner aus, auf dem der Agent läuft. Am schnellsten geht das in einem Terminal-Tab von LeapMux auf diesem Rechner, außer wenn ein Schritt Ihr eigenes Terminal verlangt.

## Mein Agent erscheint nicht im Launcher {#my-agent-does-not-appear-in-the-launcher}

Das Menü für den Agent und das Modell zeigt **No agents available**, oder ein installierter Agent fehlt in der Liste. Wenn das Menü **Agents unavailable** zeigt, konnte LeapMux den Rechner nicht abfragen: Prüfen Sie, ob der Rechner online ist.

LeapMux führt einen Agent nur auf, wenn die Login-Shell des Rechners den Befehl dieses Agents findet. Unter Windows ist diese Shell standardmäßig PowerShell. Einen Agent, den Sie nur in WSL installiert haben, findet LeapMux daher nicht. Installieren Sie einen solchen Agent auch in Windows. Die [Funktionsmatrix der Agents](/docs/reference/agent-feature-matrix/#commands-that-leapmux-looks-for) nennt den Befehl jedes Agents.

1. Öffnen Sie **Preferences → Agents** (oder wählen Sie **Check Agents…** im Menü des Rechners unter **Workers** aus) und klappen Sie den Rechner auf, um seine Login-Shell, `PATH`, gefundene ausführbare Dateien und den Hinweis zu sehen. Über die Befehlszeile führen Sie `leapmux doctor --provider <provider>` (oder `leapmux doctor --provider all`) aus.
2. Sehen Sie sich im Launcher die erste Schaltfläche über dem Nachrichtenfeld an. Sie muss den Rechner zeigen, auf dem Sie den Agent installiert haben.
3. Öffnen Sie einen Terminal-Tab auf diesem Rechner und führen Sie den Befehl des Agents aus, zum Beispiel `claude --version`.
4. Wenn die Shell den Befehl nicht findet, installieren Sie den Agent dort. Wenn der Agent bereits installiert ist, fügen Sie sein Verzeichnis in Ihrem Shell-Profil zu `PATH` hinzu, zum Beispiel in `~/.zshrc` oder `~/.bashrc`.
5. Öffnen Sie im Launcher das Menü für den Agent und das Modell und klicken Sie auf **Refresh Agents and Models**.

Das Menü führt den Agent jetzt auf. `leapmux agent providers` gibt dieselbe Liste aus.

Wenn der Agent weiterhin fehlt, prüfen Sie diese Ursachen:

- **Ein Alias oder ein Wrapper:** Ein Alias, eine Funktion oder ein Skript kann den Befehl ersetzen. Dieser Ersatz muss den Agent im Vordergrund ausführen, jedes Argument weitergeben, dem Agent die Standardeingabe und die Standardausgabe überlassen und den Exit-Status des Agents zurückgeben.
- **Die Eingabeaufforderung unter Windows:** LeapMux kann keinen Agent über die Eingabeaufforderung (Command Prompt) starten. Wenn Sie `LEAPMUX_DEFAULT_SHELL` darauf gesetzt haben, entfernen Sie die Variable oder setzen Sie sie auf PowerShell, und zwar für den Prozess, der LeapMux ausführt.
- **Eine weniger verbreitete Shell:** LeapMux liest die Profile von Bash, Zsh, Fish, POSIX sh, Dash, BusyBox ash, posh, Ksh 93, mksh, Csh, Tcsh, Elvish, Nushell, Xonsh, Yash, Windows PowerShell 5.1 und PowerShell 7. Verwenden Sie eine aktuelle Version von Nushell.
- **Keine Login-Shell:** Die Option `use_login_shell` ist standardmäßig aktiviert. Wenn sie deaktiviert ist, liest LeapMux kein Login-Profil. Die Seite [Konfigurationsreferenz](/docs/self-hosting/configuration-reference/) beschreibt die Option.
- **ZCode:** LeapMux sucht auch nach der Desktop-App von ZCode. Die Seite [ZCode in LeapMux](/agents/zcode/) erklärt, wie Sie einen anderen Speicherort festlegen.

## Der Agent startet nicht {#the-agent-fails-to-start}

Der Tab zeigt eine Meldung wie **Claude Code failed to start** und darunter einen Fehler.

1. Öffnen Sie **Preferences → Agents** (oder wählen Sie **Check Agents…** im Menü des Rechners unter **Workers** aus) oder führen Sie über die Befehlszeile `leapmux doctor --provider <provider>` aus, um Bereitschaftsstatus, Anmeldestatus, Fehler und Hinweis zu sehen.
2. Lesen Sie den Fehler. In den meisten Fällen stammt er vom Agent selbst.
3. Öffnen Sie einen Terminal-Tab auf demselben Rechner und im selben Ordner und starten Sie den Agent dort, zum Beispiel mit `claude`.
4. Beheben Sie, was der Agent meldet. Die üblichen Ursachen sind eine abgelaufene Anmeldung und ein Ordner, der nicht mehr vorhanden ist.
5. Kehren Sie zum Tab des Agents zurück und wählen Sie unter dem Fehler **Restart Agent…**.

Der Tab behält seinen Chat und seine Einstellungen. Die Seite [Neu starten, fortsetzen und forken](/docs/agents/restart-and-fork/) beschreibt, was zu tun ist, wenn der Agent die Unterhaltung nicht fortsetzen kann.

Wenn der Worker meldet, dass sich der ausgewählte Git-Worktree geändert hat, bewahren Sie Ihre Dateien auf. Prüfen Sie den Pfad des Checkouts und den ausgewählten Branch. Der Worker prüft die Datei `leapmux/worktree-id` im Git-Verwaltungsverzeichnis des Worktrees. Fehlt die Datei oder hat sich ihr Inhalt geändert, verweigert der Worker den Neustart des Tabs. Öffnen Sie den Checkout nach der Prüfung in einem neuen Tab.

Wenn ein Scratch-Ordner aus der Liste verschwindet, behalten Sie den alten Ordner. Fehlt eine Markierungsdatei oder hat sie sich geändert, kann der Worker den Ordner nicht mehr überprüfen. Erstellen Sie einen [neuen Scratch-Ordner](/docs/agents/start-an-agent/#work-without-a-project). Kopieren Sie Ihre Dateien einschließlich aller benötigten Pläne und hochgeladenen Dateien, ohne `.leapmux/scratch-token` im neuen Ordner zu ersetzen. Wenn Sie nur `.leapmux/tmp` löschen, bleibt das Token erhalten.

Fehlt die Datei [`scratch-base-id`](/docs/self-hosting/managing-workers/#files-of-a-worker), können registrierte Scratch-Ordner in der Liste fehlen. An einer leeren Liste allein erkennen Sie nicht, ob Ordner registriert wurden.

Verschieben Sie das Basisverzeichnis nur, wenn Sie sicher wissen, dass der Worker beim Anlegen des ersten Scratch-Ordners vor dem Schreiben der Markierungsdatei stoppte und kein späterer Versuch erfolgreich war. Stoppen Sie den Worker. Verschieben Sie das gesamte Verzeichnis `scratch` an einen anderen Ort und bewahren Sie den Inhalt auf. Starten Sie den Worker und legen Sie erneut einen Scratch-Ordner an.

### Der Start dauert länger als fünf Minuten {#the-start-takes-longer-than-five-minutes}

LeapMux beendet einen Agent, der nach fünf Minuten noch nicht bereit ist. Geben Sie einem langsamen Rechner mehr Zeit. Das neue Limit gilt nach einem Neustart von LeapMux, und **ein Neustart beendet jede Shell und jeden Durchgang eines Agents auf diesem Rechner**.

Für LeapMux Desktop und `leapmux up` öffnen Sie **Preferences → Administration → Limits & Timeouts** und setzen **Agent startup timeout** auf `600` Sekunden. Starten Sie LeapMux dann neu.

Für einen Worker, der als eigener Dienst läuft, führen Sie diesen Befehl auf dem Rechner des Workers in Ihrem eigenen Terminal aus:

```sh
leapmux daemon worker restart --agent-startup-timeout 10m
```

## Die erste Nachricht an ZCode schlägt fehl {#the-first-message-to-zcode-fails}

ZCode meldet, dass kein Modellanbieter konfiguriert ist oder dass LeapMux keine Zugangsdaten hat. ZCode hat dann keine Anmeldung, die LeapMux auf diesem Rechner verwenden kann.

1. Öffnen Sie die Desktop-App von ZCode auf dem Rechner, auf dem der Agent läuft.
2. Melden Sie sich an und senden Sie dort eine Nachricht.
3. Wählen Sie in LeapMux im Menü des Tabs **Restart Agent…**.

## Ein Befehl oder ein API-Schlüssel funktioniert in meinem Terminal, aber nicht in einem Agent {#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent}

LeapMux startet jeden Agent über Ihre Login-Shell. Der Agent erhält daher die Variablen aus Ihrem Shell-Profil. Eine Variable, die Sie nur in einem einzelnen Terminalfenster gesetzt haben, erhält er nicht.

1. Tragen Sie die Variable in Ihr Shell-Profil ein, zum Beispiel `export MY_API_KEY=...` in `~/.zshrc`.
2. Öffnen Sie einen neuen Terminal-Tab in LeapMux und führen Sie `printenv MY_API_KEY` aus. Die Shell gibt den Wert aus.
3. Wählen Sie im Menü des Agent-Tabs **Restart Agent…**. Der neue Prozess liest das Profil erneut.

## Meine Nachricht wartet, und der Agent tut nichts {#my-message-waits-and-the-agent-does-nothing}

Sehen Sie über dem Composer nach. Dort steht einer dieser Gründe:

- **Eine Genehmigungsanfrage oder eine Frage ist offen.** Der Agent wartet auf Ihre Antwort. Die nächste Nachricht wird gesendet, wenn der Durchgang beendet ist.
- **Queue paused because the agent was interrupted.** (Warteschlange angehalten, weil der Agent unterbrochen wurde.) Sie oder ein anderer Agent haben ihn unterbrochen, und LeapMux hält die Warteschlange nach jeder Unterbrechung an. Klicken Sie auf **Resume**, um die wartenden Nachrichten zu senden.
- **Queue paused because LeapMux restarted while the agent worked.** (Warteschlange angehalten, weil LeapMux während der Arbeit des Agents neu gestartet wurde.) Der Agent wiederholt den Durchgang nicht, den der Neustart beendet hat. Klicken Sie auf **Resume** und senden Sie eine Nachricht wie „Mach dort weiter, wo du aufgehört hast“.
- **Queue paused because the agent stopped.** (Warteschlange angehalten, weil der Agent beendet wurde.) Lesen Sie den Fehler im Chat, starten Sie den Agent neu und klicken Sie auf **Resume**.
- **Queue paused because an input may not have reached the agent.** (Warteschlange angehalten, weil eine Eingabe den Agent möglicherweise nicht erreicht hat.) Lesen Sie die letzten Nachrichten des Chats, bevor Sie auf **Retry** klicken, denn ein erneuter Versuch kann die Nachricht zweimal senden.

Die Seite [Nachrichten einreihen, planen und zum Nachsteuern nutzen](/docs/agents/input-queue/) erklärt jeden Zustand der Warteschlange.

## Der Agent startet neu, nachdem ich eine Einstellung geändert habe {#the-agent-restarts-after-i-change-a-setting}

Das ist normal. Die meisten Einstellungen gelten sofort für den laufenden Agent, aber jeder Agent hat einige, die einen neuen Prozess erfordern. LeapMux startet den Agent dann im selben Tab neu, und die Unterhaltung geht weiter. Wenn der neue Prozess nicht startet, lesen Sie den Abschnitt [Der Agent startet nicht](#the-agent-fails-to-start).

## Ich kann ein Bild aus dem Chat nicht kopieren {#i-cannot-copy-an-image-from-the-chat}

Öffnen Sie LeapMux über HTTPS oder auf localhost. Erlauben Sie dem Browser, in die Zwischenablage zu schreiben. Wenn der Browser das Bild nicht kopieren kann, klicken Sie auf **Download Image**. Falls der Download fehlschlägt, prüfen Sie, ob der Browser Downloads erlaubt und am Zielort genügend Speicherplatz frei ist.

## Ein Terminal nimmt keine Eingaben an und zeigt „Press Enter to restart“ {#a-terminal-takes-no-input-and-shows-press-enter-to-restart}

Die letzte Zeile des Terminals ist eine dieser beiden:

```text
[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]
[Worker disconnected - Press Enter to restart or Ctrl+D to close]
```

Die erste Zeile bedeutet, dass die Shell beendet wurde, zum Beispiel nach `exit`. Die zweite Zeile bedeutet, dass LeapMux auf diesem Rechner beendet oder neu gestartet wurde. Die alte Ausgabe bleibt auf dem Bildschirm.

Drücken Sie **Enter**, um eine neue Shell im selben Verzeichnis zu starten. Drücken Sie `Ctrl+D`, um den Tab zu schließen.

## Meine Shell erscheint nicht im Launcher {#my-shell-does-not-appear-in-the-launcher}

Der Launcher führt eine Shell, die Sie installiert haben, nicht auf, oder er zeigt **No shells available**.

LeapMux sucht in den Verzeichnissen von `PATH` nach `sh`, `bash`, `zsh`, `fish`, `nu`, `elvish`, `pwsh` und `powershell` und fügt Ihre Standard-Shell hinzu. LeapMux tut dies einmal und behält das Ergebnis bis zu seinem nächsten Neustart.

- **Eine Shell, die Sie gerade erst installiert haben:** Starten Sie LeapMux auf diesem Rechner neu. Dies beendet die laufenden Shells und die laufenden Durchgänge der Agents.
- **Eine andere Shell:** Setzen Sie `LEAPMUX_DEFAULT_SHELL` in der Umgebung des Prozesses, der LeapMux ausführt, auf den Namen oder den Pfad der Shell.
- **Ihre eigene Liste:** Setzen Sie `LEAPMUX_SHELLS` in derselben Umgebung. LeapMux bietet dann die Shells dieser Liste und Ihre Standard-Shell an. Trennen Sie die Einträge wie in `PATH`.

## `leapmux` meldet „no Hub selected“ {#leapmux-says-no-hub-selected}

Der Befehl gibt diesen Fehler aus:

```text
error: not_logged_in: no Hub selected
```

**In einem Tab von LeapMux** erhält der Befehl seine Verbindung aus zwei Variablen, `LEAPMUX_CONTROL_SOCK` und `LEAPMUX_CONTROL_TOKEN`. Der Fehler bedeutet, dass diese Variablen fehlen.

1. Führen Sie `env | grep LEAPMUX_CONTROL` aus. Der Befehl gibt mehrere Zeilen aus, wenn die Variablen vorhanden sind.
2. Wenn der Befehl nichts ausgibt, hat ein Skript oder eine verschachtelte Shell die Variablen entfernt. Öffnen Sie einen neuen Terminal-Tab und führen Sie den Befehl dort aus.
3. Wenn die Variablen auch im neuen Tab fehlen, konnte LeapMux die Verbindung für seine Tabs nicht einrichten. Die Seite [Fehlerbehebung](/docs/troubleshooting/) zeigt, wo das Log dieses Rechners liegt, und das Log nennt den Grund. Unter macOS und Linux sind die üblichen Gründe die Zugriffsrechte des Datenverzeichnisses und ein zu langer Pfad.

**In Ihrem eigenen Terminal** melden Sie sich einmal an:

```sh
leapmux auth login --hub https://hub.example.com
```

Ersetzen Sie die Adresse durch die Adresse, die Sie in Ihrem Browser öffnen. Fügen Sie auf einem Rechner ohne Browser `--device-code` hinzu. Die Details enthält die Seite [Die Befehlszeile verwenden](/docs/cli/cli-guide/).

## Verwandte Seiten {#related}

- [Unterstützte Agents](/agents/): die Einrichtungsschritte und die Grenzen jedes Agents.
- [Berechtigungen und Genehmigungen](/docs/agents/permissions/): warum ein Agent fragt oder warum er nicht fragt.
- [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/): was endet, wenn der Computer neu startet oder in den Ruhezustand wechselt oder wenn Sie sich vom Computer abmelden.
- [Fehlerbehebung](/docs/troubleshooting/): die anderen Symptome und was Sie einer Problemmeldung beifügen.
