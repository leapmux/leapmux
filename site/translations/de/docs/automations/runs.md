---
title: "Ausführungen, Bereinigung und Änderungen durch Agents"
description: "Ausführungen von Automatisierungen: Zeitlimits, Benachrichtigungen, Bereinigung von Worktrees und Branches, Ordnervertrauen und Wiederherstellung."
type: docs
weight: 3
source_blob: 2ab0b408ba3e47849bbba4b137c7b7e36d8f7c0a
---

Jedes Mal, wenn eine Automatisierung startet, öffnet LeapMux eine Ausführung im Workspace der Automatisierung. Diese Seite erklärt, was zu einer Ausführung gehört, wie die Bereinigung mit ihren Dateien und Branches umgeht, wie Benachrichtigungen funktionieren und wie Sie Änderungen prüfen oder rückgängig machen, die ein Agent an einer Automatisierung vorgenommen hat.

## Ausführungen prüfen {#inspect-runs}

In der linken Seitenleiste hat jede Automatisierung eine eigene Workspace-Zeile. Um im Tab der Automatisierung die Ansicht **Runs** zu öffnen, wählen Sie im Menü **`⋯`** des Workspaces **Show Runs…**. Sie können auch unter [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/) auf einer Automatisierungskarte auf **Show Runs** klicken.

{{< screenshot src="automations-in-the-sidebar" alt="Die linke Seitenleiste mit der Workspace-Zeile einer Automatisierung, den Tabs ihrer Ausführungen und einer Hinweiskarte der Automatisierung unter Workspaces" caption="Jede Automatisierung hat ihren eigenen Workspace in der Seitenleiste und Hinweise unter Workspaces." >}}

Wenn der Workspace keine Tabs enthält, klicken Sie auf seinen Namen, um den Tab der Automatisierung zu öffnen. Schon vor der ersten Ausführung zeigt **Runs** den Zeitplan und den Zeitpunkt der nächsten Ausführung oder Prüfung. Klicken Sie auf **Run Now**, um eine Ausführung zu starten.

Öffnen Sie **Configuration**, um die Automatisierung zu bearbeiten, und **Versions**, um Änderungen zu vergleichen. Öffnen Sie eine Ausführung, um den Chat oder die Terminalausgabe in einem eigenen Tab zu sehen. Wenn Sie den Tab der Automatisierung schließen, bleiben der Zeitplan und die aktiven Ausführungen unverändert.

{{< screenshot src="automation-workspace" alt="Zeitplan und nächste Ausführung von Review Dependabot PRs im Tab der Automatisierung" caption="Die Auswahl des Workspaces startet keine Ausführung." >}}

{{< screenshot src="automation-runs" alt="Ansicht Runs mit einer Liste der letzten Ausführungen samt Status, Laufzeit und Schaltflächen zum Öffnen, Stoppen, Anhalten oder sofortigen Starten" caption="Prüfen Sie die letzten Ausführungen, halten Sie die Automatisierung an, setzen Sie diese fort oder starten Sie sofort eine Ausführung." >}}

Das Badge mit dem Uhrsymbol zeigt, wie lange der Start der Ausführung zurückliegt. Sie sehen es am Haupt-Tab in der Seitenleiste und in der Ansicht **Runs**. Bewegen Sie den Mauszeiger über das Badge, um die genaue Uhrzeit zu sehen.

Jede Zeile zeigt den Status der Ausführung, den Auslöser (einen Zeitplan, eine Prüfung, ein Webhook-Ereignis oder einen manuellen Start), die Laufzeit sowie alle Ordner und Branches, die die Bereinigung behalten hat. Sie können Ausführungen auch mit `leapmux automation runs <automation>` auflisten und prüfen sowie angenommene, abgelehnte, deduplizierte oder durch das Ratenlimit begrenzte Webhook-Ereignisse mit `leapmux automation webhook deliveries <automation>` prüfen.

## Was zu einer Ausführung gehört und wann sie endet {#what-belongs-to-a-run-and-when-it-ends}

Eine Ausführung im Terminal öffnet einen Terminal-Tab. Exit-Code 0 bedeutet Erfolg, jeder andere Exit-Code bedeutet einen Fehler. Mit **Open** sehen Sie die Terminalausgabe, ohne den Befehl erneut auszuführen. Um den Befehl zu wiederholen, wählen Sie **Run Now**.

Zu einer Ausführung mit einem Agent gehören ihr Haupt-Agent-Tab und jeder Agent- oder Terminal-Tab, den dieser auf demselben Worker öffnet – direkt oder über einen weiteren untergeordneten Tab. Ein Agent, den eine Ausführung auf einem anderen Rechner öffnet, läuft eigenständig und gehört nicht zur Ausführung.

- **Zeitlimit:** **A run stops after** begrenzt, wie lange eine Ausführung arbeitet. Der Timer pausiert, während die Ausführung auf Ihre Antwort auf eine Genehmigungsanfrage oder eine Frage wartet. Wenn Sie die Warteschlange des Agents manuell anhalten, läuft der Timer weiter.
- **Nach dem Ende einer Ausführung:** Nach einer Ausführung mit einem Agent bleibt das Programm des Agents noch 10 Minuten geöffnet oder bis zum Zeitlimit, falls dieses früher erreicht ist. Danach stoppt LeapMux das Programm. Sie können die Unterhaltung weiterhin lesen, und eine Nachricht von Ihnen startet das Programm in derselben Unterhaltung wieder.
- **Wecker innerhalb einer Ausführung:** Wenn ein Agent eine Folgeaktion über einen eigenen eingebauten Wecker oder ein Sleep im Hintergrund plant, läuft dieser Wecker im Prozess des Agents und geht verloren, sobald LeapMux das Programm stoppt. Verwenden Sie stattdessen `leapmux agent send <agent> "<message>" --at <time>`: LeapMux speichert geplante Nachrichten in der Warteschlange und wertet eine ausstehende geplante Nachricht als aktive Arbeit der Ausführung.
- **Eine Ausführung übernehmen:** Wenn Sie dem Agent einer Ausführung eine Nachricht senden, beendet LeapMux das Zeitlimit der Ausführung, hält das Agent-Programm der Ausführung auch nach ihrem Ende geöffnet und schließt diese Ausführung von der automatischen Bereinigung aus. Nach dem Ende einer Ausführung hat **Failover to Another Agent…** im Menü ihres Tabs dieselbe Wirkung, und die Ausführung wird mit dem neuen Agent fortgesetzt. Solange diese Ausführung arbeitet, gelten die [Regeln für sich überschneidende Ausführungen](#overlapping-runs) unten.
- **Einen geschlossenen Tab wieder öffnen:** Wenn Sie den Haupt-Tab einer Ausführung mit einem Agent schließen, endet die Ausführung. Wenn Sie [den Tab wieder öffnen](/docs/workspace/tabs/#reopen-a-closed-tab), gehört er wieder zu derselben Ausführung, und das Programm seines Agents startet erst, wenn Sie eine Nachricht senden. Nach dem Ende einer Ausführung gilt dasselbe für jeden Agent-Tab, den die Ausführung geöffnet hat, solange der eigene Tab der Ausführung geöffnet ist.
- **Nachrichten von einem anderen Agent:** Eine Nachricht, die ein anderer Agent an eine beendete Ausführung sendet, wartet in der Warteschlange, bis Sie die Ausführung selbst fortsetzen, denn nur Sie können eine beendete Ausführung fortsetzen.
- **Einen Tab anheften:** Wenn Sie für den Tab einer Ausführung **Pin Tab** wählen, bleibt diese Ausführung von der automatischen Bereinigung ausgeschlossen.

## Sich überschneidende Ausführungen {#overlapping-runs}

Was geschieht, während bereits eine Ausführung arbeitet, hängt davon ab, was als Nächstes zu starten versucht und ob sich die Ausführungen einen Ordner teilen:

| Was zu starten versucht | Dasselbe Ereignis oder dieselbe manuelle Ausführung | Anderes Ereignis oder andere manuelle Ausführung, gemeinsamer Ordner | Anderes Ereignis oder andere manuelle Ausführung, **Create New Worktree** oder **Scratch** |
| --- | --- | --- | --- |
| Prüfung | Wartet, bis die Ausführung endet, und wartet dann 30 Minuten | Wartet und läuft dann sofort nach dem Ende der Ausführung | Läuft im eigenen Intervall weiter |
| Zeitplan | Trägt **Skipped** ein und geht zum nächsten geplanten Zeitpunkt über | Trägt **Skipped** ein und geht zum nächsten geplanten Zeitpunkt über | Startet parallel eine eigene Ausführung |
| **Run Now** | Lehnt den Start einer zweiten manuellen Ausführung ab | Lehnt den Start ab | Startet parallel eine manuelle Ausführung |
| **Run Now with Text…** (nur mit Agent) | Stellt Ihren Text in die Warteschlange der laufenden manuellen Ausführung ein | Lehnt den Start ab | Startet parallel eine manuelle Ausführung |

- **Gemeinsame Ordner:** Ausführungen teilen sich in jedem Modus außer **Create New Worktree** und **Scratch** einen Ordner – dazu gehören **Use Current State**, **Create New Branch**, **Switch to Branch**, **Use Existing Worktree** und jeder Ordner ohne Git. In einem gemeinsamen Ordner arbeitet immer nur eine Ausführung gleichzeitig.
- **Beendete Ausführungen mit geöffnetem Agent-Programm:** Sobald eine Ausführung beendet ist, blockiert sie keine neuen Ausführungen mehr, auch wenn ihr Agent-Programm noch geöffnet ist. Bevor die nächste Ausführung desselben Ereignisses oder derselben manuellen Ausführung – oder in einem gemeinsamen Ordner eine beliebige Ausführung – startet, stoppt LeapMux dieses geöffnete Programm zuerst.

## Benachrichtigungen und Aufmerksamkeit {#notifications-and-attention}

Unter [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/) gilt:

- Eine Frage, eine Genehmigungsanfrage, eine fehlgeschlagene Ausführung und eine Ausführung, die ihr Zeitlimit erreicht, erreichen Sie unabhängig davon, ob die Automatisierung auf **Quiet** oder **Tell Me** steht.
- Eine Ausführung, die auf Ihre Antwort wartet, erscheint auch dann in **Tabs That Need You**, wenn ihr Tab stummgeschaltet ist.
- Eine fehlgeschlagene Ausführung erscheint beim eigenen Eintrag der Automatisierung, nicht beim Tab der Ausführung. Dieser Eintrag verschwindet nur, wenn Sie die Ausführung über den Eintrag öffnen, den Eintrag verwerfen, eine Nachricht senden, um die Ausführung fortzusetzen, den Tab der Ausführung schließen oder die Automatisierung löschen.
- Drei fehlgeschlagene Ausführungen in Folge halten die Automatisierung an, und drei ungelöste Ausführungen in Folge halten ein Prüfereignis an.
- Drei Prüffehler in Folge zeigen eine Benachrichtigung unter **Tabs That Need You** an, während die Prüfung ihr Intervall beibehält. Ein **Only if**-Fehler zeigt sofort eine Benachrichtigung an, ohne die Automatisierung anzuhalten.

## Bereinigung alter Ausführungen {#cleanup-of-old-runs}

Jeder Worker hat eine Aufbewahrungseinstellung, die festlegt, wie viele beendete Ausführungen pro Automatisierung erhalten bleiben. Öffnen Sie das Menü **`⋯`** eines Rechners unter **Workers** und wählen Sie **Automation Runs…**, um **Keep a number** oder **Keep all** festzulegen.

Wenn die Bereinigung eine alte Ausführung entfernt, schließt sie die Tabs der Ausführung und löscht die Ordner, die die Ausführung erstellt hat, nach folgenden Regeln:

- **Nicht committete Änderungen und eindeutige Commits bleiben erhalten:** Die Bereinigung behält einen Worktree, wenn er geänderte oder neue verfolgte Dateien, nicht verfolgte Dateien oder Commits enthält, die in keinem anderen lokalen Branch, Tag oder Remote-Tracking-Branch vorkommen. Die Ansicht **Runs** zeigt, warum der Ordner erhalten blieb.
- **Von Git ignorierte Dateien werden mit dem Worktree gelöscht:** Die Bereinigung löscht ignorierte Dateien zusammen mit einem sauberen Worktree ohne Rückfrage, einschließlich Plänen und Ledgern in `.leapmux`. Auch ein Git-Klon innerhalb eines ignorierten Ordners wird mitsamt seinen Commits gelöscht.
- **Branches:** Bei **Create New Worktree** löscht die Bereinigung den Branch der Ausführung, sofern dadurch keine eindeutigen Commits verloren gehen. Bei **Create New Branch** wendet die Bereinigung dieselbe Regel an und löscht den Branch der Ausführung, sobald der Checkout nicht mehr auf diesem Branch steht und keine eindeutigen Commits verloren gehen.
- **Scratch-Ordner:** Die Bereinigung löscht einen von der Ausführung erstellten Scratch-Ordner, es sei denn, Sie haben die Ausführung übernommen, ihren Tab angeheftet oder beim Schließen des letzten Tabs **Keep** gewählt.
- **Ordner, die nicht zur Ausführung gehören:** Die Bereinigung löscht nie den Haupt-Checkout, einen Ordner, den ein Agent lediglich ausgewählt hat, oder einen Worktree, den ein Agent direkt mit `git worktree add` oder `leapmux worktree create` erstellt hat.

## Ordnervertrauen für eine Ausführung {#folder-trust-for-a-run}

Einige Agents (GitHub Copilot, Hermes, Grok Build und ZCode) fragen bei jedem neuen Ordner, ob Sie ihm vertrauen, bevor sie Projekt-MCP-Server, Skills oder Hooks laden. Da jede Ausführung einen neuen Worktree oder Scratch-Ordner erstellt, hält LeapMux eine Ausführung nie für diese Frage an:

- Ist der Ordner der Ausführung ein Worktree eines Repositorys, dessen oberstem Ordner Sie in diesem Agent-Programm bereits vertraut haben, vertraut LeapMux dem neuen Worktree in diesem Programm automatisch.
- Andernfalls – auch bei **Scratch**-Ordnern oder wenn nur einem Unterordner vertraut wurde – vertraut LeapMux dem neuen Ordner nicht. Die Ausführung läuft ohne die Projektbestandteile weiter, die Vertrauen erfordern, und die Liste der Ausführungen zeigt einen Hinweis mit dem Ordner, dem Sie einmal in einem normalen Tab vertrauen können.
- Durch das Vertrauen in den Worktree einer Ausführung wird ein Eintrag zur eigenen Vertrauensliste dieses Agent-Programms hinzugefügt. Die Bereinigung entfernt den Eintrag, wenn das Programm das Entfernen unterstützt; andernfalls bleibt der Eintrag anschließend in der Konfigurationsliste dieses Programms stehen.

## Wenn ein Agent eine Automatisierung ändert {#when-an-agent-changes-an-automation}

Ein Agent in einem Tab kann jede Automatisierung auf Ihren Workern sofort erstellen, bearbeiten, anhalten oder löschen – auch Automatisierungen, die Sie selbst erstellt haben.

- Jede Änderung durch einen Agent erscheint in **Tabs That Need You** als **New Automation**, **Changed Automation** oder **Deleted Automation**.
- Klicken Sie auf **Review…** (oder auf **Restore…**, wenn eine gelöschte Automatisierung mehrere Versionen hatte), um jedes geänderte Feld zu sehen – einschließlich **Changes since version 1** und **Load Earlier Versions**, wenn ein Agent eine Automatisierung mehrfach bearbeitet hat.
- Klicken Sie auf **Restore** – oder führen Sie `leapmux automation restore <automation>` aus –, um eine frühere Version oder eine gelöschte Automatisierung wiederherzustellen.
- Klicken Sie auf **Show Source**, um den Markdown-Quelltext einer Anweisung zu prüfen.
- **Acknowledge** schließt den Hinweis und löscht die früheren Versionen der Änderung. Klicken Sie darauf, um den aktuellen Zustand beizubehalten.

## Verwandte Seiten {#related}

- [Eine Automatisierung erstellen](/docs/automations/create-an-automation/): Zeitpläne, Prüfungen und Ausführungsoptionen konfigurieren.
- [Worktrees schließen und löschen](/docs/workspace/close-and-delete-worktrees/): wie sich das manuelle Löschen von Worktrees von der Bereinigung von Automatisierungen unterscheidet.
- [Vertrauensmodell](/docs/security/trust-model/): was Agents mit Automatisierungen tun dürfen und was nicht.
