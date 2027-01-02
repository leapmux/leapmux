---
title: "Tabs, die Ihre Aufmerksamkeit erfordern"
description: "Wartende Agents aller Workspaces finden, Genehmigungsanfragen in der Seitenleiste klären, Änderungen prüfen und den Ton am Durchgangsende pro Gerät ausschalten."
type: docs
weight: 4
source_blob: 771e5d95040ec7f7fbebaa9d82958d20bb0f943b
---

In der linken Seitenleiste sehen Sie unter **Workspaces**, welche Agents auf eine Antwort warten. Dort können Sie einen Befehl genehmigen, ohne den Chat zu verlassen, den Sie gerade lesen.

{{< screenshot src="attention-list" alt="Unter Workspaces bittet Check retries im Workspace Refunds um die Erlaubnis, go test ./... auszuführen. Trace retention wartet im Workspace Telemetry auf eine Antwort." caption="Klicken Sie auf Allow oder Deny, um den Befehl zu erlauben oder abzulehnen. Klicken Sie auf Trace retention, um die Frage im Chat zu beantworten." >}}

## Die Liste lesen {#read-the-list}

Klicken Sie auf einen Tab in der Liste, um ihn zu öffnen. Mit `⌘J` / `Ctrl+J` wechseln Sie zum nächsten Tab in der Liste. Wenn unter Windows oder Linux ein Terminal den Fokus hat, drücken Sie `Ctrl+Shift+J`. Das Tastenkürzel überspringt Einträge ohne Tab, zum Beispiel Fragen zum gemeinsamen Gedächtnis.

Die Glocke neben **Workspaces** zeigt die Anzahl der Einträge an. Klicken Sie auf die Glocke, um die Liste aus- oder einzublenden. Die Glocke verschwindet, wenn die Liste leer ist.

Die Liste umfasst alle nicht archivierten Workspaces. Sie zeigt zunächst höchstens vier Einträge. Klicken Sie auf **Show N More**, um die übrigen zu sehen.

| Reihenfolge | Was die Liste zeigt |
| --- | --- |
| 1 | Agents, die auf eine Berechtigung, eine Antwort oder die Genehmigung eines Plans warten |
| 2 | [Fragen zum gemeinsamen Gedächtnis](#review-changes-to-memory-roles-and-launch-defaults), [Hinweise zu Automatisierungen](/docs/automations/runs/#notifications-and-attention) und Prüfkarten für Änderungen von Agents |
| 3 | Fehler und beendete Terminals |
| 4 | Abgeschlossene Durchgänge, beendete Ausführungen von Automatisierungen mit der Einstellung **Tell Me** und neue Terminalausgaben |

Ein Durchgang beginnt mit Ihrer Nachricht und endet mit der letzten Antwort des Agents. Wenn Sie einen Tab bereits sehen, lässt die Liste dessen Fehler und Statusmeldungen aus. Anfragen, die Ihre Antwort erfordern, erscheinen weiterhin.

Die Liste überspringt normalerweise [stummgeschaltete und delegierte Tabs](/docs/workspace/tabs/#tab-notifications). In zwei Fällen kann dennoch eine Antwort von Ihnen nötig sein.

- Ein delegierter untergeordneter Tab wartet auf eine Berechtigung oder eine Antwort, und der übergeordnete Tab stoppt oder bleibt inaktiv.
- Eine [Ausführung einer Automatisierung](/docs/automations/runs/#notifications-and-attention) wartet auf Ihre Antwort, auch wenn Sie den zugehörigen Tab stummgeschaltet haben.

## Overview öffnen {#open-overview}

Drücken Sie `⇧⌘O` / `Ctrl+Shift+O`, wählen Sie **Toggle Overview** in der Befehlspalette oder wählen Sie **Overview** im Menü des Workspace-Abschnitts. Wählen Sie **Current Workspace** oder **All Workspaces**, um den Umfang der Ansicht zu ändern.

Klicken Sie auf **Open in Tab**, damit Overview neben Ihrer Arbeit sichtbar bleibt. Der Tab behält den gewählten Umfang der Ansicht und den gewählten Zeitraum bei.

Overview zeigt die Einträge, die Ihre Aufmerksamkeit brauchen, die gerade arbeitenden Agents und eine Zusammenfassung der letzten Aktivitäten. Wählen Sie unter **Since you were away (digest)** den Zeitraum **Last Visit**, **1h**, **24h** oder **7d**. Die Zusammenfassung zählt abgeschlossene Durchgänge, To-dos und Automatisierungsläufe und zeigt die erfasste Nutzung der verbundenen Worker.

{{< screenshot src="workspace-overview" alt="Overview mit den Abschnitten Needs attention, Active & working und Since you were away (digest)." >}}

Verwenden Sie auf der Befehlszeile `leapmux tree` für den aktuellen Stand und `leapmux digest --since 24h` für die letzten Aktivitäten.

## Einem Agent antworten {#answer-an-agent}

Lesen Sie vor Ihrer Entscheidung den Befehl oder den Dateinamen unter dem Tab-Titel.

- Mit **Allow** genehmigen Sie die Aktion. Mit **Deny** lehnen Sie die Aktion ab. Mit **Deny & Stop** beenden Sie zusätzlich den Durchgang.
- Über den Pfeil neben **Allow** können Sie die Aktion genehmigen und den Berechtigungsmodus für den Rest der Sitzung ändern.
- Bei Dateiänderungen erscheint **Review…** anstelle von **Allow**. Das gilt auch, wenn die Seitenleiste die Anfrage nicht vollständig anzeigen kann. Prüfen Sie die Anfrage im Dialog, bevor Sie entscheiden. Wenn LeapMux nicht alle Argumente der Anfrage kennt, klicken Sie auf **Open Chat**.

Bei einer Frage oder einem Plan klicken Sie auf den Tab-Titel und antworten Sie im Chat. Wie weit die einzelnen Genehmigungen reichen, erfahren Sie im Abschnitt [In der Seitenleiste antworten](/docs/agents/permissions/#answer-from-the-sidebar).

## Änderungen an Gedächtnis, Rollen und Startstandards prüfen {#review-changes-to-memory-roles-and-launch-defaults}

Wenn eine Prüfkarte erscheint, ist die Änderung bereits wirksam. Der Agent kann weiterarbeiten, während Sie die Änderung prüfen.

Eine Karte erscheint, wenn ein Agent eine Rolle, Anweisungen, Einstellungen des Gedächtnisses oder [Startstandards](/docs/agents/permissions/#launch-defaults) ändert. Das gilt auch, wenn das gemeinsame Gedächtnis deaktiviert ist. Weitere Karten erscheinen für [weitreichende Änderungen an Einträgen im Gedächtnis](/docs/workspace/shared-memory/#review-what-agents-change) und [Änderungen an Automatisierungen](/docs/automations/runs/#when-an-agent-changes-an-automation).

Klicken Sie auf **Review…**, um den aktuellen Stand mit Version 1 zu vergleichen und frühere Versionen zu prüfen. Auf der Karte und im Dialog erscheint eine bernsteinfarbene Warnung, wenn die Änderung **Bypass** oder einen Agent auswählt, der ohne Rückfrage arbeitet.

{{< screenshot src="launch-defaults-approval-dialog" alt="Der Dialog Changed Launch Defaults zeigt eine bernsteinfarbene Bypass-Warnung, die aktuellen Standardwerte und für jede frühere Version eine Schaltfläche Restore." caption="Prüfen Sie die aktuellen Berechtigungen, bevor Sie entscheiden, ob Sie eine frühere Version wiederherstellen möchten." >}}

Nur Sie können eine Prüfkarte schließen oder zurückstellen. Eine Karte mit der Aufschrift **Deleted Automation** können Sie nicht zurückstellen. Wenn Sie die Prüfkarte einer Automatisierung schließen, werden die für diese Änderung gespeicherten früheren Versionen gelöscht.

- Um die Änderung beizubehalten, klicken Sie auf der Karte auf **×** oder im Dialog auf **Dismiss**.
- Um eine Änderung rückgängig zu machen, klicken Sie auf **Restore**. Wenn mehrere frühere Versionen verfügbar sind, klicken Sie auf **Restore…** und wählen Sie eine aus. Wenn Sie eine gelöschte Rolle wiederherstellen, erhalten Sie auch alle Einträge zurück, die zusammen mit der Rolle gelöscht wurden.
- Um einen neuen Eintrag oder eine neue Rolle zu entfernen, klicken Sie auf **Delete**. Wenn eine neue Rolle bereits Einträge hat oder weiter bearbeitet wurde, öffnet sich zuerst der Prüfdialog.

Wenn das gemeinsame Gedächtnis aktiviert ist, müssen Sie in zwei Fällen eine Frage beantworten, bevor LeapMux eine Änderung vornimmt.

- Wenn ein Agent die Aufgabe gestartet hat, einen bestätigten Eintrag in `AGENTS.md` oder `CLAUDE.md` zu übernehmen, fragt LeapMux Sie, sobald der Text im Standard-Branch steht. Wählen Sie für den Eintrag im Gedächtnis **Keep** oder **Delete**. Die Datei bleibt unverändert.
- Wenn ein Git-Checkout auf ein anderes Remote-Repository verweist, wählen Sie **Start Empty** oder klicken Sie auf **Review…**, um die Repositorys zu vergleichen, bevor Sie das gemeinsame Gedächtnis beibehalten.

## Einen Eintrag ausblenden oder entfernen {#hide-or-remove-an-item}

Klicken Sie auf den Wecker, um eine Anfrage für 30 Minuten auszublenden. Für eine andere Dauer klicken Sie auf den Pfeil neben dem Wecker und wählen Sie **2 Hours** oder **Until Tomorrow at 9:00**.

{{< screenshot src="attention-snooze" alt="Das Menü neben dem Wecker für Trace retention bietet 30 Minutes, 2 Hours und Until Tomorrow at 9:00 an." caption="Wenn Sie die Anfrage zurückstellen, wird sie ausgeblendet. Der Agent wartet weiterhin auf Ihre Antwort." >}}

Ein zurückgestellter Eintrag kann früher wieder erscheinen, wenn im Tab etwas Neues geschieht oder ein Agent denselben Eintrag erneut bearbeitet.

- Klicken Sie auf **×**, um eine Statusmeldung zu schließen. Eine Anfrage bleibt in der Liste, bis jemand sie beantwortet oder der Agent sie zurückzieht.
- Klicken Sie auf **Clear Done**, um abgeschlossene Durchgänge und neue Terminalausgaben aus der Liste zu entfernen. Zurückgestellte Einträge erscheinen trotzdem wieder.

**Clear Done** erscheint, wenn die Liste mehr als vier Einträge enthält, darunter mindestens einen abgeschlossenen Durchgang oder eine neue Terminalausgabe. Wenn die Liste Einträge anderer Art ausblendet, klicken Sie zuerst auf **Show N More**.

## Sehen, was Sie noch nicht geprüft haben {#see-what-you-did-not-review}

Wenn mindestens drei Workspaces Änderungen enthalten, die Sie noch nicht [als angesehen markiert](/docs/guides/review-a-change/) haben, zeigt ein Hinweis im Abschnitt **Workspaces** die Anzahl der ungeprüften Zeilen an. Klicken Sie auf den Hinweis und wählen Sie einen Workspace aus, um dessen geänderte Dateien zu sehen. [Angeheftete Workspaces](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) zählen nicht mit.

## Hören, wenn ein Durchgang endet {#hear-when-a-turn-ends}

LeapMux kann einen Ton abspielen, wenn ein Agent einen Durchgang abschließt, auf eine Antwort wartet oder sich beendet. Der Ton erklingt höchstens einmal pro Minute und nur dort, wo Sie LeapMux zuletzt verwendet haben, also in einem einzigen Browser-Tab oder Desktop-Fenster.

Ein stummgeschalteter Tab löst keinen Ton aus. Bei einem delegierten Tab hören Sie den Ton nur, wenn Sie selbst eine Genehmigungsanfrage oder eine Frage beantworten müssen. In welchen weiteren Fällen LeapMux stumm bleibt, erfahren Sie im Abschnitt [Benachrichtigungen (Notifications)](/docs/preferences/settings/#notifications).

Eine durchgestrichene Glocke neben **Workspaces** bedeutet, dass der Ton ausgeschaltet ist. Um nur ein Gerät stummzuschalten, ändern Sie die Einstellung auf diesem Gerät.

1. Öffnen Sie **Preferences → Notifications**.
2. Klicken Sie neben **Turn-end sound** auf **Account default** und wählen Sie **Override on This Device**. Wenn Sie diesen Schritt überspringen, ändern Sie den Ton für das gesamte Konto.
3. Wählen Sie **None**.

{{< screenshot src="attention-sound" alt="Das Menü Account default neben Turn-end sound zeigt Use Account Default und Override on This Device." caption="Wählen Sie zuerst Override on This Device und dann None." >}}

## Die Befehlszeile verwenden {#use-the-command-line}

Listen Sie die Tabs auf, die Ihre Aufmerksamkeit erfordern. Der Befehl zeigt auch stummgeschaltete und delegierte Tabs an und überspringt zurückgestellte Tabs. Fügen Sie `--json` hinzu, um den Benachrichtigungsmodus jedes Tabs zu sehen.

```sh
leapmux tab list --attention
```

Ersetzen Sie `<tab>` durch eine Tab-ID. Der erste Befehl stellt den Tab für zwei Stunden zurück. Der zweite schließt eine Statusmeldung. Eine Anfrage, die noch eine Antwort erfordert, können Sie nicht schließen.

```sh
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

Verwenden Sie diese [Befehle](/docs/reference/commands/memory/) für Fragen und Prüfkarten zum gemeinsamen Gedächtnis, zu Rollen und zu Startstandards. Für Prüfkarten zu Automatisierungen gibt es [eigene Befehle](/docs/reference/commands/automations/).

| Aufgabe | Befehl |
| --- | --- |
| Prüfkarten auflisten | `leapmux memory notices` |
| Eine Karte schließen oder eine Änderung rückgängig machen | `leapmux memory dismiss <notice>` oder `leapmux memory revert <notice>` |
| Eine gelöschte Rolle und ihre Einträge wiederherstellen | `leapmux role restore <role>` |
| Fragen auflisten | `leapmux memory requests` |
| Eine Frage beantworten | `leapmux memory approve <change>` oder `leapmux memory deny <change>` |
| Eine Karte oder Frage zurückstellen | `leapmux memory snooze <id>` |

## Verwandte Seiten {#related}

- [Berechtigungen und Genehmigungen](/docs/agents/permissions/): Entscheiden Sie, wie oft ein Agent bei Ihnen nachfragt.
- [Workspaces](/docs/workspace/workspaces/): Finden Sie einen Tab in der Seitenleiste und gruppieren Sie Ihre Workspaces nach Repository.
- [Tastenkürzel](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): Finden Sie mit der Befehlspalette eine Genehmigungsanfrage, einen Tab oder eine Datei.
