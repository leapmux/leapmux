---
title: "Worktrees schließen und löschen"
description: "Entscheiden Sie, was mit der Arbeit geschieht, wenn Sie den letzten Tab eines Git-Worktrees schließen, und löschen Sie Worktrees, ohne Commits zu verlieren."
type: docs
weight: 7
source_blob: 81431f5cca5adf4ce63f7e7f82e0adbf4ec0aa90
---

Diese Seite zeigt, was Sie verlieren können, wenn Sie einen [Worktree](/docs/workspace/worktrees-and-branches/) schließen oder löschen, und wie Sie die Worktrees finden und löschen, die Sie nicht mehr benötigen.

## Den letzten Tab eines Checkouts schließen {#close-the-last-tab-of-a-checkout}

Wenn Sie den letzten Tab eines Worktrees schließen, fragt LeapMux, was mit der Arbeit geschehen soll. Es öffnet dazu den Dialog **Close Last Tab**.

{{< screenshot src="close-last-tab-dialog" alt="Dialog Close Last Tab eines Worktrees mit nicht committeten Änderungen, dem Kontrollkästchen für erzwungenes Löschen, dem Kontrollkästchen Pin checkout in this workspace und den Schaltflächen Cancel, Commit and Push, Force Delete Worktree und Close Anyway" caption="Der Dialog zeigt, was Sie verlieren können, bevor Sie den Tab schließen." >}}

Beim Haupt-Checkout öffnet sich der Dialog nur, wenn Sie den letzten Tab eines Branches schließen und eine dieser Bedingungen zutrifft:

- Der Checkout enthält nicht committete Änderungen.
- Der Branch enthält Commits, die nicht gepusht sind.
- Der Upstream-Branch existiert nicht mehr.
- LeapMux konnte nicht alle Dateien prüfen, zum Beispiel in einem Sparse-Checkout.

| Schaltfläche | Wirkung |
| --- | --- |
| **Cancel** | Lässt den Tab offen. |
| **Commit and Push** oder **Push** | Sichert die Arbeit auf `origin`. Der Dialog bleibt offen. |
| **Close Anyway** | Schließt den Tab. Die Dateien und der Branch bleiben auf dem Datenträger. |
| **Delete Worktree** oder **Force Delete Worktree** | Schließt den Tab und löscht den Ordner und dessen Branch. Der [nächste Abschnitt](#delete-a-worktree) beschreibt, was Sie verlieren. |

**Close Anyway** und die Schaltfläche zum Löschen erfordern einen zweiten Klick. Aktivieren Sie **Pin checkout in this workspace**, um die Zeile in der Seitenleiste zu behalten, nachdem der Tab geschlossen ist.

Wenn Sie einen Tab mit untergeordneten Tabs schließen, listet der Dialog **Close Tabs** jeden Worktree auf, der dadurch seinen letzten Tab verliert. LeapMux behält jeden Worktree, es sei denn, Sie wählen für ihn **Delete Worktree** oder **Force Delete**.

In diesen Fällen schließt sich der Tab ohne den Dialog **Close Last Tab**. Die Dateien und der Branch bleiben auf dem Datenträger:

- Der Rechner ist offline.
- Der Tab wurde in einem Unterordner des Checkouts gestartet und nicht in dessen oberstem Ordner.
- Der Haupt-Checkout enthält keine nicht committeten Änderungen, und LeapMux kann die nicht gepushten Commits nicht zählen, weil das Repository keine abgerufenen Branches von `origin` enthält.

## Einen Worktree löschen {#delete-a-worktree}

{{< callout type="warning" >}}
Das Löschen entfernt auch die Dateien, die Git ignoriert, zum Beispiel `.env`. LeapMux warnt Sie nicht davor.
{{< /callout >}}

1. Öffnen Sie das Menü **`⋯`** des Worktrees in der linken Seitenleiste und wählen Sie **Delete Worktree…**.
2. Lesen Sie, was der Dialog zeigt: die nicht committeten Änderungen, die Commits, die Sie verlieren können, und die Tabs, die geschlossen werden.
3. Klicken Sie auf **Delete Worktree** und klicken Sie zur Bestätigung noch einmal darauf.

LeapMux schließt die Tabs des Worktrees, stoppt jeden [Nebenchat](/docs/agents/side-chats/), der dort noch antwortet, und löscht dann den Ordner und dessen Branch.

### Wann Sie Arbeit verlieren können {#when-you-can-lose-work}

Wenn durch das Löschen Arbeit verloren gehen kann, listet der Dialog die Gründe auf, und Sie müssen ein Kontrollkästchen aktivieren, bevor Sie den Worktree löschen können. Das geschieht in diesen Fällen:

- Der Worktree enthält nicht committete Änderungen.
- Der Branch enthält Commits, die kein anderer lokaler Branch, kein Tag und kein Remote-Tracking-Branch enthält. Ein Squash-Merge erstellt einen neuen Commit und sichert daher die Commits des Branches nicht.
- Der Worktree enthält ein Submodul oder ein anderes Git-Repository.
- LeapMux konnte nicht alle Dateien prüfen, oder es konnte die Commits nicht prüfen.

{{< screenshot src="delete-branch-dialog" alt="Dialog Delete Worktree mit nicht committeten Änderungen, einer Warnung, dass das Löschen erzwungen werden muss, einem Kontrollkästchen zur Bestätigung und den Schaltflächen Cancel, „Commit and Push“, „Close Tabs, Keep Worktree“ und „Force Delete Worktree“" caption="LeapMux löscht die Arbeit erst, nachdem Sie das Kontrollkästchen aktiviert haben." >}}

Wählen Sie eine dieser Möglichkeiten:

- **Commit and Push** oder **Push** sichert die Arbeit auf `origin`. Danach können Sie den Worktree löschen, ohne das Löschen zu erzwingen.
- **Close Tabs, Keep Worktree** schließt die Tabs und behält den Ordner.
- **Force Delete Worktree** löscht den Ordner mit seinem gesamten Inhalt und den Branch. Aktivieren Sie vor dem Klicken das Kontrollkästchen, das angibt, was Sie verlieren. Eine Änderung, die Sie nicht committet haben, können Sie nicht zurückholen.

### Einen gelöschten Branch zurückholen {#get-a-deleted-branch-back}

Nach dem Löschen zeigt eine Meldung die ID des letzten Commits des Branches. Mit dieser ID können Sie den Branch und seine Commits wiederherstellen:

1. Klicken Sie in der Meldung auf **Copy Commit ID**, bevor sie sich schließt.
2. Führen Sie `git branch <branch> <commit-id>` im Repository aus.

Das funktioniert, bis Git die Commits einige Zeit nach dem Löschen entfernt.

## Alte Worktrees aufräumen {#clean-up-old-worktrees}

LeapMux löscht alte Worktrees Ihrer eigenen Tabs nicht von sich aus. Ein Worktree bleibt auch dann auf dem Datenträger, wenn Sie seine Tabs mit **Close Anyway** schließen oder seinen Workspace löschen. Die Seitenleiste zeigt nur die Worktrees, die einen Tab haben oder angeheftet sind. Bei [Automatisierungsausführungen](/docs/automations/runs/#cleanup-of-old-runs) behält die automatische Bereinigung jeden Worktree mit geänderten oder neuen Dateien oder eindeutigen Commits und löscht saubere Worktrees zusammen mit Dateien, die Git ignoriert, einschließlich Plänen und Ledgern in `.leapmux`.

So löschen Sie einen einzelnen alten Worktree in der App:

1. Klicken Sie auf **New Terminal** und wählen Sie den Ordner des Repositorys aus.
2. Klicken Sie auf die Schaltfläche, die den Branch und den Git-Modus zeigt, und wählen Sie **Use Existing Worktree**.
3. Wählen Sie den Worktree in der Liste aus und klicken Sie auf **Open Terminal**.
4. Schließen Sie den Tab, klicken Sie im Dialog auf **Delete Worktree** und klicken Sie zur Bestätigung noch einmal darauf. Wenn auf der Schaltfläche **Force Delete Worktree** steht, [können Sie Arbeit verlieren](#when-you-can-lose-work).

Um mehrere Worktrees zu prüfen und zu löschen, verwenden Sie die Befehle. Öffnen Sie einen Terminal-Tab im Repository und listen Sie dessen Worktrees auf:

```sh
leapmux worktree list
```

Prüfen Sie dann einen Worktree und entfernen Sie ihn. Ersetzen Sie den Beispielpfad durch einen Pfad aus der Liste:

```sh
leapmux worktree inspect ~/code/shop-worktrees/fix-login
leapmux worktree remove ~/code/shop-worktrees/fix-login
```

`inspect` zeigt die nicht committeten Änderungen, die nicht gepushten Commits und die Commits, die durch das Löschen verloren gehen. `remove` löscht den Ordner und dessen Branch. In diesen Fällen verweigert der Befehl das Löschen und ändert nichts:

- Ein Tab verwendet den Worktree. Auch ein Tab eines archivierten Workspaces zählt.
- Der Worktree enthält nicht committete Änderungen.
- Der Branch enthält Commits, die kein anderer lokaler Branch, kein Tag und kein Remote-Tracking-Branch enthält. Ein Squash-Merge erstellt einen neuen Commit und sichert daher die Commits des Branches nicht.

Fügen Sie `--keep-branch` hinzu, um nur den Ordner zu löschen. Fügen Sie `--force` hinzu, um den Worktree und dessen Branch zusammen mit der gesamten Arbeit darin zu löschen. `remove` gibt die Commit-ID aus, die der Branch hatte, und den Befehl, der den Branch wiederherstellt. Das funktioniert, bis Git die Commits einige Zeit nach dem Löschen entfernt. Siehe [`leapmux worktree remove`](/docs/reference/commands/git-and-files/#leapmux-worktree-remove).

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### LeapMux kann den Worktree nicht löschen {#leapmux-cannot-delete-the-worktree}

Der Dialog zeigt den Grund. In diesen Fällen hilft auch erzwungenes Löschen nicht:

| Grund | Was zu tun ist |
| --- | --- |
| Ein Tab, den das Löschen schließen würde, ist angeheftet. | [Heben Sie zuerst das Anheften des Tabs auf](/docs/workspace/tabs/#pin-a-tab). |
| Der Worktree ist gesperrt. | Führen Sie `git worktree unlock <path>` aus. |
| Er enthält einen anderen Worktree. | Löschen Sie zuerst den inneren Worktree. |
| Ein Agent verwendet ihn als zusätzlichen Ordner. | Schließen Sie diesen Agent. |
| Er hat keinen Branch (detached HEAD). | Wählen Sie zuerst **Switch to Branch…**. |
| LeapMux kennt ihn nicht. | Öffnen Sie ein Terminal in seinem obersten Ordner und versuchen Sie es erneut. |

### Der Worktree ist nach dem Löschen noch vorhanden {#the-worktree-is-still-there-after-the-deletion}

LeapMux prüft den Worktree noch einmal, nachdem die Tabs geschlossen sind. Wenn ein Agent in der Zwischenzeit einen Commit erstellt oder eine Datei geändert hat, behält LeapMux den Worktree und zeigt den Grund. LeapMux behält den Worktree auch, wenn ein Nebenchat im Ordner nicht innerhalb von 10 Sekunden stoppt. Folgen Sie den Schritten unter [Alte Worktrees aufräumen](#clean-up-old-worktrees).

Wenn zu viele Genehmigungen ausstehen, kann der Worker eine neue Prüfung ablehnen. Schließen Sie eine laufende Prüfung ab oder lassen Sie sie ablaufen. Fordern Sie dann eine neue Prüfung an.

Lassen Sie die Dateien im Git-Verwaltungsverzeichnis des verknüpften Worktrees unverändert. Der Worker erkennt den ausgewählten Worktree an `leapmux/worktree-id`. Jede Datei `leapmux/removal-<digest>-<suffix>` kennzeichnet einen einzelnen Löschvorgang. Der Worker kann das Löschen vorbereiten, ohne den Worktree für einen Tab zu registrieren.

Wenn der Worker nach einer Unterbrechung den Abbruch fortsetzt und der Worktree bereits entfernt ist, bleibt ein noch vorhandener Branch erhalten. Prüfen Sie den Branch, bevor Sie entscheiden, ob Sie ihn löschen.

### Die Verbindung ist beim Pushen oder Löschen abgebrochen {#the-connection-failed-during-a-push-or-a-deletion}

LeapMux kann nicht wissen, ob Git den Vorgang abgeschlossen hat. Sehen Sie sich den Remote-Branch oder den Ordner an, bevor Sie es erneut versuchen.

## Verwandte Seiten {#related}

- [Worktrees und Branches](/docs/workspace/worktrees-and-branches/): Erstellen Sie einen Worktree und committen und pushen Sie die Änderungen.
- [Einen Workspace archivieren oder löschen](/docs/workspace/archive-and-delete/): was ein Workspace auf dem Datenträger behält.
- [Git- und Dateibefehle](/docs/reference/commands/git-and-files/): Prüfen und entfernen Sie Worktrees mit einem Skript.
