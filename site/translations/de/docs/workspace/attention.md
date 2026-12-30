---
title: "Tabs, die Ihre Aufmerksamkeit erfordern"
description: "Wartende Agents in jedem Workspace finden, in der Seitenleiste antworten, über das gemeinsame Gedächtnis entscheiden und hören, wenn ein Durchgang endet."
type: docs
weight: 4
source_blob: 9a24adf6b8e5947f399cff3d330224dc9c8b234e
---

LeapMux listet die Tabs, die Ihre Aufmerksamkeit erfordern, in der linken Seitenleiste direkt unter der Überschrift **Workspaces** auf. Diese Seite zeigt, wie Sie die Liste lesen, wie Sie einem Agent direkt in der Liste antworten und wie Sie einen Eintrag vorübergehend ausblenden.

## Die Liste lesen {#read-the-list}

Die Liste umfasst alle Ihre Workspaces, die nicht archiviert sind. Die dringendsten Einträge stehen zuerst:

1. Agents, die auf eine Berechtigung, eine Antwort oder die Genehmigung eines Plans warten.
2. Fragen zum [gemeinsamen Gedächtnis](#review-changes-to-memory-roles-and-launch-defaults) (geänderte Remotes und bestätigte Einträge, die nun in `AGENTS.md` stehen), [Hinweise zu Automatisierungen](/docs/automations/runs/#notifications-and-attention) sowie nachträgliche Prüfkarten für Automatisierungen, Rollen, Anweisungen, Einstellungen des Gedächtnisses, Startstandards und weitreichende Einträge im Gedächtnis. Die Agents arbeiten weiter, während diese Einträge offen sind.
3. Fehler und beendete Terminals.
4. Abgeschlossene Durchgänge, beendete Automatisierungsausführungen mit der Einstellung **Tell Me** und neue Aktivität in Terminals. Ein Durchgang ist die Arbeit eines Agents von Ihrer Nachricht bis zu seiner letzten Antwort.

Klicken Sie auf einen Eintrag, um zu dessen Tab zu wechseln, oder drücken Sie `⇧⌘A` / `Ctrl+Shift+A` für den nächsten. Die Liste zeigt höchstens vier Einträge. Klicken Sie auf **Show N More**, um die übrigen zu sehen.

Einen Fehler oder eine Statusmeldung eines Tabs, der auf Ihrem Bildschirm zu sehen ist, zeigt die Liste nicht. Außerdem lässt die Liste [stummgeschaltete und delegierte Tabs](/docs/workspace/tabs/#tab-notifications) aus, es sei denn, ein delegierter untergeordneter Tab wartet bei einer Genehmigungsanfrage oder einer Frage auf eine Antwort und sein übergeordneter Tab stoppt oder bleibt inaktiv, oder eine [Automatisierungsausführung](/docs/automations/runs/#notifications-and-attention) wartet auf Ihre Antwort.

Klicken Sie auf die Glocke neben **Workspaces**, um die Liste aus- oder einzublenden. Die Glocke verschwindet, wenn die Liste leer ist.

## Einem Agent antworten {#answer-an-agent}

Wenn ein Agent um eine Berechtigung bittet, zeigt sein Eintrag den Befehl oder die Datei. Klicken Sie auf **Allow** oder **Deny**, um die Anfrage zu beantworten. Der Pfeil neben **Allow** öffnet ein Menü. Die Einträge darin erlauben die Aktion und ändern danach den Berechtigungsmodus der Sitzung. Der Abschnitt [In der Seitenleiste antworten](/docs/agents/permissions/#answer-from-the-sidebar) erklärt jede Schaltfläche.

**Review…** steht an der Stelle von **Allow**, wenn der Text zu lang für die Liste ist, und immer dann, wenn der Agent eine Datei ändern will. Die Schaltfläche öffnet einen Dialog mit dem vollständigen Text oder mit der Änderung. Dort erlauben Sie die Aktion oder lehnen sie ab.

Bei einer Frage oder einem Plan klicken Sie auf den Eintrag und antworten Sie im Chat.

## Änderungen an Gedächtnis, Rollen und Startstandards prüfen {#review-changes-to-memory-roles-and-launch-defaults}

Wenn ein Agent eine Rolle erstellt, bearbeitet oder löscht, Anweisungen bearbeitet, Einstellungen des Gedächtnisses ändert, [Startstandards](/docs/agents/permissions/#launch-defaults) ändert oder einen weitreichenden Eintrag im Gedächtnis ändert (**You**, **Role**, **Confirmed**, eine Verschiebung nach **You** oder in eine **Role** oder eine Aufräumänderung für einen gelöschten Branch), gilt die Änderung sofort und erstellt hier eine Prüfkarte – auch wenn das gemeinsame Gedächtnis deaktiviert ist. Diese Karten verwenden dasselbe nachträgliche Prüfmodell wie Automatisierungen:

- **Review…** öffnet einen Dialog mit dem aktuellen Zustand, den kumulativen Änderungen seit Version 1 und jeder früheren Version mit einer eigenen Schaltfläche **Restore**.
- **Restore** (oder **Restore…**, wenn mehr als eine frühere Version vorhanden ist) stellt eine frühere Version wieder her. Das Wiederherstellen einer **Deleted Role** stellt sowohl die Rolle als auch jeden mit ihr gelöschten Eintrag wieder her.
- **Delete** löscht einen neu erstellten Eintrag oder eine neu erstellte Rolle (und öffnet zuerst **Review…**, wenn eine neue Rolle bereits Einträge oder weitere Bearbeitungen hat).
- **×** (Dismiss) entfernt die Karte und behält den aktuellen Zustand bei; **Snooze** blendet die Karte aus, bis die Frist abläuft oder ein Agent dasselbe Ziel erneut bearbeitet. Nur Sie können eine Karte schließen oder zurückstellen.
- Karten, die **Bypass** oder einen Agent auswählen, der ohne Rückfrage arbeitet, zeigen in der Seitenleiste und in **Review…** eine bernsteinfarbene Warnung.

{{< screenshot src="launch-defaults-approval-dialog" alt="Der Prüfdialog für geänderte Launch defaults mit der Bypass-Warnung, der Tabelle der aktuellen Standardwerte für New agent tabs, Agents that an agent opens und New automations, Earlier versions mit Restore sowie Dismiss." caption="Changed Launch Defaults in Review… zeigt die Bypass-Warnung, die aktuellen Standardwerte und Restore pro Version." >}}

Solange das gemeinsame Gedächtnis aktiviert ist, stellt LeapMux hier außerdem zwei Fragen vor einer Änderung: ob ein bestätigter Eintrag gelöscht werden soll, dessen Inhalt jetzt in `AGENTS.md` auf dem Standard-Branch steht (**Keep** / **Delete**), und ob das Gedächtnis eines Repositorys erhalten bleiben soll, dessen Git-Remote sich geändert hat (**Start Empty** / **Review…**). Siehe [Prüfen, was Agents ändern](/docs/workspace/shared-memory/#review-what-agents-change).

## Einen Eintrag ausblenden oder entfernen {#hide-or-remove-an-item}

- Die Schaltfläche mit dem Wecker, **Snooze for 30 Minutes**, blendet eine Anfrage für 30 Minuten aus. Über den Pfeil daneben können Sie auch **2 Hours** oder **Until Tomorrow at 9:00** auswählen. Der Eintrag erscheint schon früher wieder, wenn in dem Tab etwas Neues geschieht. Der Agent bemerkt das Ausblenden nicht und wartet weiterhin auf Ihre Antwort.
- **×** entfernt einen Eintrag, der keine Antwort verlangt. Eine Anfrage oder eine Frage bleibt in der Liste, bis jemand sie beantwortet oder der Agent sie abbricht.
- **Clear Done** entfernt die abgeschlossenen Durchgänge und die neue Aktivität aus der Liste. Ein Eintrag, den Sie mit **Snooze** ausgeblendet haben, erscheint trotzdem wieder. Die Schaltfläche erscheint, wenn die Liste mehr als vier Einträge hat, mindestens einen abgeschlossenen Durchgang enthält und entweder ausgeklappt ist oder die übrigen Einträge nur aus abgeschlossenen Durchgängen bestehen.

## Sehen, was Sie noch nicht geprüft haben {#see-what-you-did-not-review}

Wenn drei oder mehr Workspaces Änderungen enthalten, die Sie nicht [als angesehen markiert](/docs/guides/review-a-change/) haben, nennt ein Hinweis unter **In Progress** die Anzahl der Zeilen, die Sie noch prüfen müssen. Klicken Sie auf den Hinweis und wählen Sie einen Workspace, um die Liste seiner geänderten Dateien zu öffnen. Ein [angehefteter Workspace](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) zählt nicht mit.

## Hören, wenn ein Durchgang endet {#hear-when-a-turn-ends}

LeapMux spielt einen Ton ab, wenn ein Agent einen Durchgang beendet, auf Ihre Antwort wartet oder sich beendet. Ein [stummgeschalteter Tab](/docs/workspace/tabs/#tab-notifications) löst keinen Ton aus, und ein delegierter Tab löst nur dann einen aus, wenn eine Genehmigungsanfrage oder eine Frage dieses Tabs Ihre Antwort erfordert. Den Ton ändern Sie unter **Preferences → Notifications → Turn-end sound**. Eine durchgestrichene Glocke neben **Workspaces** bedeutet, dass der Ton ausgeschaltet ist.

Nur das Fenster, das Sie zuletzt verwendet haben, spielt den Ton ab. Jeder Browser-Tab und jedes Desktop-Fenster zählt als ein Fenster, unabhängig davon, welchen Workspace es zeigt. Um ein einzelnes Gerät stummzuschalten, führen Sie diese Schritte auf diesem Gerät aus:

1. Öffnen Sie **Preferences → Notifications**.
2. Klicken Sie neben **Turn-end sound** auf **Account default** und wählen Sie **Override on This Device**. Ohne diesen Schritt gilt Ihre nächste Auswahl für alle Ihre Geräte.
3. Wählen Sie **None**.

## Die Befehlszeile verwenden {#use-the-command-line}

Geben Sie die Liste aus, blenden Sie den Eintrag eines Tabs für zwei Stunden aus oder entfernen Sie den Eintrag:

```sh
leapmux tab list --attention
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

Für die Prüfkarten und die Fragen zum Gedächtnis gibt es eigene Befehle: `leapmux memory notices` listet aktive Prüfkarten auf, `leapmux memory dismiss <notice>`, `revert <notice>` und `snooze <notice>` schließen sie, machen Änderungen rückgängig oder stellen sie zurück, `leapmux role restore <role>` stellt eine Rolle samt ihren gelöschten Einträgen wieder her, und `leapmux memory requests`, `approve`, `deny` und `snooze` bearbeiten Fragen zu geänderten Remotes und Dateiübereinstimmungen.

`leapmux tab list --attention` gibt auch [stummgeschaltete und delegierte Tabs](/docs/workspace/tabs/#tab-notifications) aus, die in der Liste der Seitenleiste fehlen. Fügen Sie `--json` hinzu, um den Modus jedes Tabs zu sehen.

## Verwandte Seiten {#related}

- [Berechtigungen und Genehmigungen](/docs/agents/permissions/): Entscheiden Sie, wie oft ein Agent bei Ihnen nachfragt.
- [Workspaces](/docs/workspace/workspaces/): Finden Sie einen Tab in der Seitenleiste und gruppieren Sie Ihre Workspaces nach Repository.
- [Tastenkürzel](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): Finden Sie mit der Befehlspalette eine Genehmigungsanfrage, einen Tab oder eine Datei.
