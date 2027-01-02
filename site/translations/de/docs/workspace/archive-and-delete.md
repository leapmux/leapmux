---
title: "Einen Workspace archivieren oder löschen"
description: "Einen Workspace archivieren, um Chatverläufe zu behalten, oder löschen: was auf dem Datenträger und im Gedächtnis bleibt und wie Sie ihn zurückholen."
type: docs
weight: 7
source_blob: 049b2ed21e8db546a38b0854c3cdff8d70a651c0
---

Wenn die Arbeit in einem Workspace abgeschlossen ist, archivieren oder löschen Sie ihn. Diese Seite vergleicht beide Möglichkeiten und zeigt, was jeweils erhalten bleibt.

## Archivieren oder löschen {#archive-or-delete}

Archivieren Sie einen Workspace, wenn Sie seine Chatverläufe behalten möchten. Löschen Sie ihn, wenn Sie die Chatverläufe nicht benötigen.

| | **Archive** (Archivieren) | **Delete** (Löschen) |
| --- | --- | --- |
| Laufende Agents und Terminals | Stoppen | Stoppen |
| Tabs, Chatverläufe und Layout | Bleiben erhalten, schreibgeschützt | Gehen verloren |
| [Nebenchats](/docs/agents/side-chats/#find-a-side-chat-again) | Bleiben erhalten | Bleiben nach ihrer letzten Frage 30 Tage lang erhalten. Löschen Sie sie unter **All** im Tab **Side Chats**. |
| Einträge im [gemeinsamen Gedächtnis](/docs/workspace/shared-memory/) | Bleiben erhalten, aber kein Agent erhält sie | Sie entscheiden |
| Dateien, Branches und Worktrees | Bleiben auf dem Datenträger | Bleiben auf dem Datenträger, außer einem Scratch-Ordner, den Sie zum Löschen auswählen |
| Wiederherstellung | **Unarchive** | Nicht möglich |

{{< callout type="warning" >}}
Das Löschen eines Workspaces können Sie nicht rückgängig machen.
{{< /callout >}}

1. Öffnen Sie das Menü **`⋯`** des Workspaces.
2. Wählen Sie **Archive** oder **Delete**.
3. Bestätigen Sie den Dialog.

Sie können den Workspace auch auf den Abschnitt **Archived** ziehen. Dann öffnet sich derselbe Dialog.

Wenn ein Rechner in diesem Moment offline ist, stoppen seine Agents und Terminals, sobald er sich wieder verbindet.

## Mit einem archivierten Workspace weiterarbeiten {#continue-an-archived-workspace}

Ein archivierter Workspace wird in den Abschnitt **Archived** verschoben. Sie können seine Chatverläufe lesen, aber keine Nachricht senden, keinen Tab öffnen und keinen Branch wechseln.

Um die Arbeit fortzusetzen, wählen Sie im Menü des Workspaces **Unarchive**. LeapMux startet die Agents des Workspaces wieder und setzt ihre Warteschlangen fort, mit Ausnahme von Agents beendeter [Automatisierungsausführungen](/docs/automations/runs/), die gestoppt bleiben. Bei einem Automatisierungs-Workspace beendet das Wiederherstellen aus dem Archiv nur das Anhalten, das durch das Archivieren ausgelöst wurde; jedes andere Anhalten bleibt bestehen. Der Durchgang, den das Archivieren gestoppt hat, läuft nicht weiter. Fordern Sie den Agent daher auf, weiterzumachen. Um in einem Terminal eine neue Shell zu starten, drücken Sie darin `Enter`.

Das Menü **`⋯`** neben **Archived** enthält zwei weitere Befehle. **Unarchive All** holt jeden archivierten Workspace zurück. **Empty Archive…** löscht jeden archivierten Workspace, löscht jede Automatisierung, die zu einem archivierten Workspace gehört, und verschiebt die Einträge dieser Workspaces im gemeinsamen Gedächtnis nach **Deleted**. Das Löschen eines einzelnen Automatisierungs-Workspaces löscht auch dessen Automatisierung und stoppt deren Zeitplan und Prüfungen.

## Festlegen, was mitgelöscht wird {#decide-what-a-deletion-takes-with-it}

Beim Löschen fragt der Dialog nach zwei Dingen, sofern der Workspace sie hat:

- **Seine Einträge im gemeinsamen Gedächtnis.** Sie können die Einträge zu einem Repository des Workspaces verschieben oder löschen. Gelöschte Einträge bleiben im Gedächtnis {{< duration account-store-retention >}} lang unter **Deleted**. Die Anweisungen des Workspaces werden mit ihm gelöscht.
- **Sein [Scratch-Ordner](/docs/agents/start-an-agent/#work-without-a-project).** Mit einem Kontrollkästchen löschen Sie auch den Ordner. Das löscht jede Datei in dem Ordner, und Sie können es nicht rückgängig machen. Das Löschen stoppt auch jeden [Nebenchat](/docs/agents/side-chats/), der in dem Ordner noch antwortet. Solange der Rechner offline ist, fehlt das Kontrollkästchen.

Die Worktrees eines gelöschten Workspaces bleiben auf dem Datenträger. Wie Sie sie entfernen, beschreibt der Abschnitt [Alte Worktrees aufräumen](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees).

## Die Befehlszeile verwenden {#use-the-command-line}

```sh
leapmux workspace archive <workspace>
leapmux workspace unarchive <workspace>
leapmux workspace delete <workspace>
```

`leapmux workspace delete` löscht auch die Einträge des Workspaces. Um einige davon zu behalten, verschieben Sie diese vorher mit `leapmux memory move <entry> --to repository`.

## Verwandte Seiten {#related}

- [Workspaces](/docs/workspace/workspaces/): Erstellen Sie einen Workspace und finden Sie ihn in der Seitenleiste.
- [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/): die anderen Ereignisse, die einen Agent stoppen.
- [Worktrees schließen und löschen](/docs/workspace/close-and-delete-worktrees/): Entfernen Sie die Dateien abgeschlossener Arbeit.
