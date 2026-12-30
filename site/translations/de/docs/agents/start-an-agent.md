---
title: "Einen Agent starten"
description: "Starten Sie einen oder gleich mehrere Coding-Agents in LeapMux: Wählen Sie Ordner, Git-Worktree, Modell und Berechtigungen und senden Sie die erste Nachricht."
type: docs
weight: 1
source_blob: 4900dfb9417f3dabd0bda37dcb403cc3a4c7aba6
---

Starten Sie einen Coding-Agent in einem Ordner Ihrer Wahl, mit oder ohne erste Nachricht.

## Bevor Sie beginnen {#before-you-begin}

Sie benötigen:

- Das Befehlszeilenprogramm des Agents auf dem Rechner, auf dem der Agent laufen soll. Starten Sie das Programm einmal in einem Terminal und melden Sie sich an. LeapMux verwendet diese Anmeldung. Die [Seiten der Agents](/agents/) zeigen die Einrichtung jedes Agents.
- Einen Ordner für den Agent, zum Beispiel ein Git-Repository. Für eine Aufgabe ohne Projekt verwenden Sie einen [Scratch-Ordner](#work-without-a-project).

## Einen einzelnen Agent starten {#start-one-agent}

{{< screenshot src="new-agent-dialog" alt="Der Launcher mit den Modi Agent, Terminal und Browser, einer Reihe von Schaltflächen für den Rechner, den Ordner, den Git-Modus und die Optionen, einem Nachrichtenfeld mit einer ersten Aufgabe und einer Fußzeile mit dem Agent, dem Denkaufwand, dem Berechtigungsmodus, Keep Draft und Send" caption="Der Launcher: Über dem Nachrichtenfeld steht, wo der Agent läuft, und darunter, wie er läuft." >}}

1. Klicken Sie in der Tab-Leiste auf **New Agent**. Eine schmale Kachel und ein Smartphone zeigen stattdessen eine einzige Schaltfläche **+**. In LeapMux Desktop können Sie auch `⌘N` / `Ctrl+N` drücken. Der Launcher öffnet sich. Eine leere Kachel, die den Fokus hat, zeigt ihn bereits.
2. Sehen Sie sich die Reihe von Schaltflächen über dem Nachrichtenfeld an. Die erste Schaltfläche zeigt den Namen des Rechners, auf dem der Agent läuft. Bei Ihrem eigenen Computer ist das sein Hostname. Klicken Sie auf die Schaltfläche, um einen anderen Rechner auszuwählen.
3. Die zweite Schaltfläche zeigt [den Ordner des aktuellen Tabs](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). Um ihn zu ändern, klicken Sie auf die Schaltfläche und wählen Sie einen Ordner aus. Klicken Sie auf einen Ordner unter **Pinned** oder **Recent** oder suchen Sie ihn im Verzeichnisbaum und klicken Sie auf **Use Folder**.
4. Bei einem Git-Repository zeigt die nächste Schaltfläche den Branch und den Git-Modus, zum Beispiel `main · Use Current State`. Klicken Sie darauf und wählen Sie aus, wo der Agent arbeitet:
   - Mit **Use Current State** arbeitet der Agent in dem Ordner, den Sie ausgewählt haben.
   - **Create New Worktree** legt eine separate Kopie des Repositorys auf einem neuen Branch an. Verwenden Sie diesen Modus, wenn zwei Agents an einem Repository arbeiten. Die Seite [Worktrees und Branches](/docs/workspace/worktrees-and-branches/) erklärt alle Git-Modi.
5. Klicken Sie unter dem Nachrichtenfeld auf das Bedienelement, das einen Agent und ein Modell zeigt, zum Beispiel `Claude Code · Sonnet`. Wählen Sie den Agent und sein Modell aus.
6. Geben Sie die Aufgabe ein und klicken Sie auf **Send**. Um Dateien hinzuzufügen, klicken Sie auf die Schaltfläche mit der Büroklammer oder fügen Sie sie aus der Zwischenablage in das Feld ein. Um den Agent ohne Aufgabe zu starten, lassen Sie das Feld leer und klicken Sie auf **Open Without Sending**.

Aus dem Launcher wird ein Chat. Sie sehen Ihre Nachricht, und der Agent beginnt zu arbeiten.

Wenn die Liste in Schritt 5 Ihren Agent nicht enthält, installieren Sie sein Programm auf diesem Rechner und klicken Sie neben dem Suchfeld der Liste auf die Schaltfläche zum Aktualisieren. Die Seite [Probleme mit Agents und Terminals beheben](/docs/troubleshooting/agents-and-terminals/) erklärt, warum ein Agent sonst noch fehlen kann.

{{< screenshot src="launcher-model-picker" alt="Die geöffnete Liste unter dem Nachrichtenfeld des Launchers. Sie hat das Feld Search agent or model mit einer Schaltfläche zum Aktualisieren daneben und eine Zeile für jeden Agent. Die Zeile von Claude Code ist aufgeklappt und zeigt fünf Modelle, und ein Häkchen zeigt, dass Sonnet ausgewählt ist." caption="Die Schaltfläche neben dem Suchfeld sucht noch einmal nach den Agents auf dem Rechner und fragt jeden Agent, welche Modelle er derzeit anbietet." >}}

In Schritt 3 blendet das Auge über dem Verzeichnisbaum versteckte Dateien ein, und das Haus öffnet Ihr Home-Verzeichnis. Unter Windows wählen Sie das Laufwerk in einem Menü neben dem Pfad aus.

Um einen Agent sofort mit seinen Standardeinstellungen zu starten, öffnen Sie das Pfeilmenü neben **New Agent** (**More Options**) und klicken Sie auf das Symbol des Agents. Auch dann startet er im Ordner des aktuellen Tabs.

## Modell, Denkaufwand und Berechtigungen auswählen {#choose-the-model-the-effort-and-the-permissions}

Die Bedienelemente unter dem Nachrichtenfeld legen fest, wie der Agent arbeitet. Welche Bedienelemente Sie sehen, hängt vom Agent und vom Modell ab:

- **Agent und Modell:** Suchen Sie in der Liste oder wählen Sie ganz oben ein zuletzt verwendetes Modell aus. Wenn Sie in den [Startstandards](/docs/agents/permissions/#launch-defaults) einen Standard-Agent und ein Standardmodell festlegen, wählt ein neuer Launcher beide automatisch aus, sofern sie auf dem Ziel-Worker installiert sind.
- **Denkaufwand:** wie viel das Modell nachdenkt, bevor es antwortet. Ein neuer Agent verwendet den Denkaufwand aus Ihren Startstandards, sofern festgelegt, und andernfalls seine eigene Konfiguration. Siehe [Denkaufwand](/docs/agents/chat/#effort).
- **Modus:** wie der Agent arbeitet, zum Beispiel im Plan-Modus. Bei den meisten Agents entscheidet der Modus auch, was der Agent ohne Rückfrage tut. Ein neuer Agent startet mit den Berechtigungen aus Ihren [Startstandards](/docs/agents/permissions/#launch-defaults).
- **More Agent Options** (die Schaltfläche **…**): **Smart permissions**, **Bypass permissions** und die anderen Einstellungen des Agents. In einer schmalen Kachel und bei einigen Agents finden Sie hier auch den Modus.

Mit der Schaltfläche **No Role** (keine Rolle) über dem Nachrichtenfeld weisen Sie dem Agent eine [Rolle](/docs/workspace/shared-memory/#give-an-agent-a-role) aus Ihrem Konto oder aus `.leapmux/conf/roles.yaml` im Repository zu, zum Beispiel „Reviewer“. Die Schaltfläche erscheint, wenn mindestens eine Rolle vorhanden ist oder solange das gemeinsame Gedächtnis aktiviert ist. Eine Rolle enthält Anweisungen für den Agent und wählt den ersten aufgeführten Agent aus, der auf dem Rechner funktioniert; klicken Sie im Rollenmenü auf einen Eintrag unter **Agents of** `<role>`, um einen anderen Agent der Rolle auszuwählen.

Alle diese Einstellungen können Sie später ändern, nur den Agent selbst nicht. Die Rolle ändern Sie im Menü des Tabs, die anderen Einstellungen im Chat.

## Mehrere Agents aus einem Entwurf starten {#start-several-agents-from-one-draft}

**Keep Draft** benötigt einen Workspace. Der Launcher mit der Überschrift **Start Working**, der einen Workspace erstellt, zeigt diese Option nicht. Der Launcher eines [Forks](/docs/agents/restart-and-fork/#fork-a-conversation) zeigt sie ebenfalls nicht.

1. Wählen Sie **Keep Draft** aus, bevor Sie senden.
2. Geben Sie die erste Aufgabe ein und klicken Sie auf **Send**. Der Agent startet in einem Tab im Hintergrund. Der Launcher bleibt mit leerem Nachrichtenfeld geöffnet und behält den Ordner, den Agent und die Einstellungen.
3. Geben Sie die nächste Aufgabe ein und senden Sie sie.

Mit **Create New Worktree** schlägt der Launcher für jeden Agent einen neuen Branch-Namen vor, sodass jeder einen eigenen Worktree erhält. Um den Entwurf nur für einen einzigen Start zu behalten, drücken Sie `⌥⌘Enter` / `Ctrl+Alt+Enter`.

## Dem Agent weitere Ordner geben {#give-the-agent-more-folders}

Ein Agent kann in mehr als einem Ordner arbeiten, zum Beispiel in einer API und in ihrem Client.

1. Klicken Sie auf das **+** neben dem Ordner (**Add Folder**), wählen Sie einen zweiten Ordner aus und klicken Sie auf **Use Folder**.
2. Prüfen Sie in der neuen Zeile den vollständigen Pfad. **Remove** nimmt den Ordner wieder heraus.

{{< screenshot src="agent-directories" alt="Der Launcher mit dem Ordner payments-api und in einer Zeile darunter einem zweiten Ordner telemetry-store mit den Schaltflächen Make Primary und Remove" caption="Der Ordner in der ersten Zeile ist der Hauptordner. Die Zeilen darunter zeigen die anderen Ordner." >}}

Der Ordner in der ersten Zeile ist der Hauptordner. Der Agent startet darin, und der Git-Modus gilt für diesen Ordner. **Make Primary** vertauscht die beiden Ordner. Sie können bis zu 32 Ordner hinzufügen.

Die Berechtigungen des Agents gelten weiterhin. Er kann also nachfragen, bevor er in einem hinzugefügten Ordner eine Datei liest oder ändert.

Hermes, Pi und Grok Build arbeiten immer nur in einem einzigen Ordner. Wenn Sie Hermes oder Pi auswählen, nachdem Sie einen Ordner hinzugefügt haben, klicken Sie auf **Use Primary Only**. Grok Build startet mit mehr als einem Ordner nicht.

## Ohne Projekt arbeiten {#work-without-a-project}

Ein Scratch-Ordner ist ein neuer Ordner, den LeapMux für einen einzelnen Agent oder ein einzelnes Terminal anlegt. Klicken Sie im Launcher neben dem Ordner auf **Scratch**. Damit wird die Auswahl Ihrer bisherigen Ordner aufgehoben. Wenn Sie Ordner hinzugefügt oder den Git-Modus geändert hatten, bietet eine Meldung **Undo** an. Um wieder einen Ihrer eigenen Ordner zu verwenden, klicken Sie noch einmal auf **Scratch**.

Die Dateien bleiben auf diesem Rechner erhalten, wenn Sie den Tab schließen. Um sie wiederzufinden, klicken Sie in der Meldung, die beim Schließen des Tabs erscheint, auf **View Folders** oder wählen Sie in der Ordnerliste **Previous Scratch Folders** aus. Die Liste zeigt das Alter jedes Ordners.

Bei Tabs, die Sie selbst öffnen, löscht LeapMux einen Scratch-Ordner nur auf Ihren Wunsch. Klicken Sie unter **Previous Scratch Folders** neben dem Ordner auf **Delete** oder aktivieren Sie das Kontrollkästchen, wenn Sie [den Workspace löschen](/docs/workspace/archive-and-delete/#decide-what-a-deletion-takes-with-it). Beides löscht jede Datei in dem Ordner, und Sie können das nicht rückgängig machen. Bei einem Scratch-Ordner, den eine [Automatisierungsausführung](/docs/automations/runs/#cleanup-of-old-runs) erstellt hat, löscht die automatische Bereinigung den Ordner zusammen mit der Ausführung, sofern Sie den Tab nicht übernommen oder angeheftet haben.

Der neue Ordner enthält einen Unterordner namens `.leapmux`. Daran erkennt LeapMux den Scratch-Ordner, wenn Sie ihn erneut öffnen. Wenn ein Tool einen leeren Ordner benötigt, legen Sie dafür einen Unterordner an.

**Behalten Sie `.leapmux`, wenn Sie den Scratch-Ordner erneut öffnen möchten.** Wenn Sie diesen Unterordner löschen, löschen Sie auch alle dort gespeicherten Pläne und hochgeladenen Dateien. Um temporäre Dateien zu entfernen, löschen Sie nur `.leapmux/tmp`.

Ein Scratch-Ordner hat keinen Git-Modus, und Sie können keine Unterhaltung darin fortsetzen oder dorthin forken.

## Den Titel festlegen oder den Agent unter einem anderen Tab öffnen {#set-the-title-or-open-the-agent-under-another-tab}

Klicken Sie in der Reihe über dem Nachrichtenfeld auf **Options**. Dort finden Sie die Einstellungen, die bei den meisten Starts nicht nötig sind:

- **Placement:** **Top-level** oder **Child tab**, um den Agent unter einem anderen Tab zu öffnen.
- **Title:** der Name des Tabs. LeapMux schlägt einen Namen vor.
- **Resume an existing session:** eine frühere Unterhaltung fortsetzen. Siehe [Eine alte Sitzung fortsetzen](/docs/agents/restart-and-fork/#resume-an-old-session).
- **Start without the memory of the workspace:** Der Agent erhält weder die Anweisungen noch die Einträge dieses Workspaces. Nutzen Sie dies, wenn Sie eine unabhängige Meinung möchten. Der Agent erhält weiterhin die Anweisungen und Einträge des Repositorys, seiner Rolle und der Ebene **You**, und die übrigen kann er mit einem Befehl lesen. Das Kontrollkästchen erscheint, solange das [gemeinsame Gedächtnis](/docs/workspace/shared-memory/) aktiviert ist, aber nicht im Launcher eines neuen Workspaces.

Bei Muse Code kommt hier **Folder trust** hinzu. Damit legen Sie fest, ob Muse Code die Konfiguration des Projekts lädt.

## Einen Agent über die Befehlszeile starten {#start-an-agent-from-the-command-line}

Um die verfügbaren Agents eines Rechners samt ihren Modellen, Modellanbietern und den Standardwerten ihrer Optionen anzuzeigen, führen Sie diesen Befehl aus:

```sh
leapmux agent providers --options
```

Übergeben Sie einen Anbieternamen (zum Beispiel `leapmux agent providers claude --options`), um einen einzelnen Agent zu prüfen, oder fügen Sie `--refresh` hinzu, um den Agent live abzufragen.

Dieser Befehl legt zum Repository in `~/src/shop` einen Worktree für den Branch `fix-login` an, startet Claude Code darin und sendet die erste Nachricht:

```sh
leapmux agent open --provider claude --dir ~/src/shop --worktree fix-login --message "Fix the failing login test"
```

Fügen Sie `--role <role>` hinzu, um dem Agent eine Rolle zuzuweisen, und `--role-agent <number>`, um einen bestimmten Agent aus der Liste der Rolle auszuwählen. `leapmux agent open --role <role>` gibt auf stderr einen Hinweis mit dem Programm, dem Modell, dem Denkaufwand, den Berechtigungen, den Optionen und dem Rechner aus, die für den Start verwendet wurden. Das Ergebnis zeigt die ID des Agents. Andere Befehle, zum Beispiel `leapmux agent send`, verwenden diese ID. Alle Optionen finden Sie unter [`leapmux agent open`](/docs/reference/commands/agents/#leapmux-agent-open).

## Verwandte Seiten {#related}

- [Mit einem Agent chatten](/docs/agents/chat/): was Sie tun können, wenn der Agent läuft.
- [Berechtigungen und Genehmigungen](/docs/agents/permissions/): was der Agent ohne Rückfrage tut.
- [Agents parallel ausführen](/docs/guides/parallel-agents/): Teilen Sie eine Aufgabe auf mehrere Agents auf.
- [Einen Tab öffnen](/docs/workspace/open-a-tab/): Entwürfe, untergeordnete Tabs und ein Start, der nicht abgeschlossen wurde.
