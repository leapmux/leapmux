---
title: "Von tmux oder einem anderen Tool umsteigen"
description: "Von tmux zu LeapMux in sechs Schritten: Agents, Shells und Skripte übertragen, tmux-Aufgaben nachschlagen und Worktrees aus Orca, Herdr oder Paseo mitnehmen."
type: docs
weight: 6
source_blob: e90725e157139f08c690d32c8be3e75a77738696
---

Diese Seite zeigt, wie Sie Ihre Arbeit aus `tmux` in LeapMux übertragen, eine Sitzung nach der anderen. Sie können `tmux` dabei geöffnet lassen. Wenn Sie Orca, Herdr, cmux, T3 Code oder Paseo verwenden, gehen Sie zu [Von einem anderen Tool umsteigen](#move-from-another-tool).

## Bevor Sie beginnen {#before-you-start}

- Installieren und öffnen Sie LeapMux. Der [Schnellstart](/docs/getting-started/quick-start/) zeigt, wie das geht, und erklärt die Teile des Fensters.
- Verschaffen Sie sich einen Überblick über Ihre `tmux`-Sitzungen. `tmux ls` gibt sie aus.

Diese Begriffe ändern sich:

| tmux | LeapMux |
| --- | --- |
| Sitzung (session) | Workspace |
| Fenster (window) | Tab |
| Pane | Kachel, die einen oder mehrere Tabs enthält |
| Server | Die LeapMux-App oder der LeapMux-Dienst: Beide lassen Ihre Agents und Shells weiterlaufen |

Am meisten ändert sich, wie Sie einen Agent sehen. In `tmux` sehen Sie das Terminal des Agents. In LeapMux sehen Sie einen Chat mit dem Diff jeder Änderung. LeapMux bietet diesen Chat für {{< agent-provider-count >}} [unterstützte Agents](/agents/), und jeder andere Agent läuft wie bisher in einem Terminal-Tab.

## Ihre Arbeit übertragen {#move-your-work}

{{% steps %}}

### Den Launcher öffnen {#open-the-launcher}

Drücken Sie `⌥⌘N` / `Ctrl+Alt+N` oder klicken Sie in der linken Seitenleiste neben **Workspaces** auf **New Workspace** (**+**). Es öffnet sich der Launcher, das Formular, mit dem Sie einen Tab öffnen. Für den ersten Tab, den Sie dort öffnen, erstellt LeapMux einen Workspace.

### Den Agent in tmux beenden {#end-the-agent-in-tmux}

Lassen Sie den Agent seinen Durchgang abschließen und beenden Sie ihn dann in `tmux`. Der Agent bewahrt die Unterhaltung auf der Festplatte auf. Führen Sie dieselbe Unterhaltung nicht gleichzeitig in zwei Programmen, denn das kann die Unterhaltung beschädigen.

### Die Unterhaltung in LeapMux fortsetzen {#continue-the-conversation-in-leapmux}

1. Lassen Sie im Launcher **Agent** ausgewählt. Wählen Sie unter dem Nachrichtenfeld den Agent aus, den Sie in `tmux` verwendet haben.
2. Klicken Sie auf die Ordnerschaltfläche über dem Nachrichtenfeld, wählen Sie den Ordner aus, in dem Sie den Agent ausgeführt haben, und klicken Sie auf **Use Folder**.
3. Klicken Sie auf **Options**.
4. Wählen Sie Ihre Unterhaltung unter **Resume an existing session** aus.
5. Geben Sie eine Nachricht wie `What did we do last?` ein und klicken Sie auf **Send**.

Der Agent antwortet auf der Grundlage der früheren Unterhaltung. Der Chat kann ohne die alten Nachrichten beginnen, aber der Agent erinnert sich weiterhin an sie.

Die linke Seitenleiste zeigt den neuen Workspace. Doppelklicken Sie auf seinen Titel und geben Sie den Namen Ihrer `tmux`-Sitzung ein.

### Ihre Shells öffnen {#open-your-shells}

Klicken Sie in der Tab-Leiste auf **New Terminal**, wählen Sie einen Ordner aus und klicken Sie auf **Open Terminal**. Eine Shell öffnet sich in einem neuen Tab. Starten Sie dort Ihren Server oder Ihre Log-Anzeige.

### Die Kacheln anordnen {#arrange-the-tiles}

Klicken Sie rechts in der Tab-Leiste auf **Split Vertically**, um zwei Kacheln nebeneinander zu erhalten, oder auf **Split Horizontally**, um sie übereinander anzuordnen. Die neue Kachel ist leer. Klicken Sie mit der rechten Maustaste auf einen Tab, wählen Sie **Move to Tile** und dann die leere Kachel aus. Sie können auch auf die Kachel klicken und darin einen neuen Tab öffnen.

### Die alte Sitzung schließen {#close-the-old-session}

Wenn alles in LeapMux läuft, schließen Sie die `tmux`-Sitzung. Dieser Befehl stoppt jedes Programm, das noch darin läuft:

```bash
tmux kill-session -t <session>
```

{{% /steps %}}

Ein `tmux`-Server lässt Ihre Programme weiterlaufen, auch wenn Sie die Sitzung verlassen. Wenn Sie dasselbe mit LeapMux erreichen möchten, lesen Sie die Seite [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/), bevor Sie das Fenster zum ersten Mal schließen.

## Ihre täglichen tmux-Aufgaben {#your-daily-tmux-tasks}

`prefix` ist die Präfixtaste von `tmux`, standardmäßig `Ctrl+B`. Bei jedem Tastenkürzel steht zuerst die Variante für macOS und dann die für Windows und Linux. Die Befehle laufen in einem Terminal-Tab von LeapMux, und `leapmux tree` gibt die ID jedes Workspaces, jeder Kachel und jedes Tabs aus. Ein Befehl ist für Ihr eigenes Terminalprogramm außerhalb von LeapMux gedacht: `leapmux terminal attach` zeigt dort ein Terminal von LeapMux.

| Aufgabe | tmux | LeapMux-App | Befehl |
| --- | --- | --- | --- |
| Eine Sitzung starten | `tmux new -s api` | `⌥⌘N` / `Ctrl+Alt+N` | `leapmux workspace create api` |
| Auflisten, was läuft | `tmux ls` | Die linke Seitenleiste | `leapmux tree` |
| Verlassen und weiterlaufen lassen | `prefix d` | Schließen Sie das Fenster, nachdem Sie gelesen haben, [was weiterläuft](/docs/machines/keep-agents-running/) | `Ctrl+]` verlässt `leapmux terminal attach` |
| Zurückkehren | `tmux attach -t api` | Öffnen Sie LeapMux und klicken Sie auf den Workspace | `leapmux terminal attach <terminal>` |
| Ein Fenster mit einer Shell öffnen | `prefix c` | `⌘T` / `Ctrl+T` | `leapmux terminal open` |
| Zum nächsten Fenster wechseln | `prefix n` | `⌘]` / `Ctrl+]` | `leapmux tab reveal <tab>` |
| Nebeneinander teilen | `prefix %` | `⇧⌘\` / `Ctrl+Shift+\` | `leapmux tile split <tile>` |
| Übereinander teilen | `prefix "` | `⌘\` / `Ctrl+\` | `leapmux tile split <tile> --direction horizontal` |
| Ein Fenster umbenennen | `prefix ,` | Doppelklicken Sie auf den Tab | `leapmux tab rename <tab> <title>` |
| Zurückscrollen | `prefix [` | Scrollen Sie, oder drücken Sie `⌥PageUp` / `Alt+PageUp` | `leapmux terminal read <terminal> --scrollback` |
| Ein Pane schließen | `prefix x` | `⌘W` / `Ctrl+W` | `leapmux tab close <tab>` |
| Kurz eine Shell öffnen | `tmux display-popup` | ``⌃` `` / ``Ctrl+` `` | `leapmux terminal quake open` |
| Das Pane finden, das Ihre Aufmerksamkeit erfordert | Eine Glockenmarkierung am Fenster | `⇧⌘A` / `Ctrl+Shift+A` | `leapmux tree --attention` |

Ein Webbrowser behält einige dieser Tastenkürzel für sich, zum Beispiel das für einen neuen Tab. Die Seite [Tastenkürzel](/docs/preferences/keyboard-shortcuts/) führt alle auf und zeigt, wie Sie eines ändern.

In einem Terminal-Tab unter Windows und Linux wechselt `Ctrl+]` zum nächsten Tab und verlässt deshalb `leapmux terminal attach` nicht. Wenn Sie diesen Befehl in einem Terminal-Tab ausführen, fügen Sie `--detach ctrl-b` hinzu. Dann trennen Sie die Verbindung mit `Ctrl+B`.

Einige Teile von `tmux` haben in LeapMux keine Entsprechung:

- LeapMux hat keine Präfixtaste und liest `.tmux.conf` nicht.
- Eine Kachel hat keinen Zoom. Drücken Sie `⇧⌘O` / `Ctrl+Shift+O`, um einen Tab in einem schwebenden Fenster über den Kacheln anzuzeigen.
- Sie können nicht in mehrere Terminals gleichzeitig tippen.

## Ihre Skripte ersetzen {#replace-your-scripts}

Ein Skript für `tmux` tippt in ein Pane, wartet eine bestimmte Zeit und liest den Bildschirm. Ein `leapmux`-Befehl wartet selbst auf das Ergebnis. Führen Sie diese Beispiele in einem Terminal-Tab von LeapMux aus. Dort steht der Befehl sofort bereit. Die Seite [Die Befehlszeile verwenden](/docs/cli/cli-guide/) erklärt, wie Sie ihn in anderen Terminals nutzen. Das `.AppImage`-Paket für Linux enthält keinen Befehl `leapmux`, daher müssen Sie dort [den Befehl zusätzlich installieren](/docs/getting-started/installation/#install-the-leapmux-command).

Dieses `tmux`-Skript führt die Tests in einem Pane aus und wartet immer 60 Sekunden:

```bash
tmux send-keys -t api 'make test; echo DONE' Enter
sleep 60
tmux capture-pane -p -t api
```

In LeapMux erledigen diese Befehle dieselbe Arbeit. Der zweite Befehl endet, sobald das Terminal `DONE` zeigt. Andernfalls schlägt er nach 10 Minuten fehl:

```bash
T=$(leapmux terminal open -q)
leapmux terminal run "$T" 'make test; echo DONE' --wait --regex '^DONE$' --timeout 10m
leapmux terminal read "$T" --scrollback
```

Ein Agent benötigt kein Terminal. Ersetzen Sie `<agent>` durch den Titel oder die ID seines Tabs. Der Befehl gibt die Antwort aus, wenn der Agent fertig ist:

```bash
leapmux agent send <agent> 'Run the tests and fix the first failure' --wait
```

## Von einem anderen Tool umsteigen {#move-from-another-tool}

Die Worktrees von Orca, Herdr, cmux, T3 Code und Paseo sind gewöhnliche Git-Worktrees. LeapMux kann sie dort öffnen, wo sie liegen.

{{< callout type="warning" >}}
Löschen oder archivieren Sie die Aufgabe im alten Tool nicht, bevor Sie fertig sind. Orca und Paseo löschen sonst den zugehörigen Worktree, und Orca löscht auch den Branch.
{{< /callout >}}

1. Führen Sie `git worktree list` in Ihrem Repository aus. Der Befehl gibt den Ordner jedes Worktrees aus.
2. Beenden Sie den Agent im alten Tool.
3. Klicken Sie in LeapMux in der Tab-Leiste auf **New Agent** und wählen Sie den Ordner des Worktrees aus.
4. Klicken Sie auf **Options** und suchen Sie die Unterhaltung unter **Resume an existing session**. Die Unterhaltung erscheint dort, wenn der Agent sie an seinem üblichen Ort gespeichert hat. Beginnen Sie andernfalls eine neue Unterhaltung.

Diese Punkte unterscheiden sich je nach Tool:

- **Orca:** Ein Workspace in Orca ist ein einzelner Worktree. Ein Workspace in LeapMux kann Tabs aus mehreren Worktrees und Repositorys enthalten. LeapMux führt kein Setup-Skript aus `orca.yaml` aus. Bitten Sie daher den Agent, die Abhängigkeiten zu installieren.
- **Herdr:** Ein Space oder ein Workspace wird zu einem Workspace, und ein Pane wird zu einer Kachel. Ein Agent wird zu einem Chat. Wenn Sie seine Terminaloberfläche behalten möchten, starten Sie ihn in einem Terminal-Tab.
- **cmux:** Deaktivieren Sie zuerst „Clean Up Agent Worktrees“ in den Einstellungen von cmux. Diese Einstellung entfernt die Worktrees von Agents, die fertig sind, und ist standardmäßig aktiviert. In Skripten ersetzt `leapmux agent send --wait` den Befehl `cmux chat send`.
- **T3 Code:** Ein Thread wird zu einem Agent-Tab. LeapMux führt kein Setup-Skript aus `t3.json` aus.
- **Paseo:** Eine Sitzung wird zu einem Agent-Tab. LeapMux führt keinen Setup-Hook aus `paseo.json` aus und kopiert keine der Dateien, die in `.worktreeinclude` stehen.

Die Seiten unter [Vergleich](/compare/) beschreiben jedes Tool ausführlich und nennen die Fälle, in denen es die bessere Wahl ist.

## Den Umstieg Ihrem Agent überlassen {#let-your-agent-do-it}

Fügen Sie diesen Prompt in den Coding-Agent ein, den Sie zurzeit verwenden:

{{< copy-prompt label="Ihren Coding-Agent bitten, den Umstieg zu planen" >}}
Lies https://leapmux.dev/agent-guide.md. Sieh dir dann meine Git-Repositorys, meine installierten CLIs für Coding-Agents und meine Skripte für tmux oder Worktrees an. Empfiehl mir ein LeapMux-Setup, hilf mir bei der Installation und sag mir, wie jedes meiner Skripte mit dem Befehl leapmux aussieht. Ändere nichts, bevor ich zustimme.
{{< /copy-prompt >}}

## Nächste Schritte {#next-steps}

- [Agents parallel ausführen](/docs/guides/parallel-agents/): Teilen Sie eine Aufgabe auf mehrere Agents und Worktrees auf.
- [Einen Rechner über SSH hinzufügen](/docs/machines/ssh-hosts/): Ersetzen Sie `ssh` und eine `tmux`-Sitzung auf dem anderen Rechner.
- [Tastenkürzel](/docs/preferences/keyboard-shortcuts/): Lernen Sie die ersten Tastenkürzel und ändern Sie die übrigen.
