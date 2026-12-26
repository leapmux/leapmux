---
title: "Tabs, die Ihre Aufmerksamkeit erfordern"
description: "Wartende Agents in jedem Workspace finden, in der Seitenleiste antworten, über das gemeinsame Gedächtnis entscheiden und hören, wenn ein Durchgang endet."
type: docs
weight: 4
source_blob: 41b4c8deae10f8690a37ffd834ee7034423d9d23
---

LeapMux listet die Tabs, die Ihre Aufmerksamkeit erfordern, in der linken Seitenleiste direkt unter der Überschrift **Workspaces** auf. Diese Seite zeigt, wie Sie die Liste lesen, wie Sie einem Agent direkt in der Liste antworten und wie Sie einen Eintrag vorübergehend ausblenden.

## Die Liste lesen {#read-the-list}

Die Liste umfasst alle Ihre Workspaces, die nicht archiviert sind. Die dringendsten Einträge stehen zuerst:

1. Agents, die auf eine Berechtigung, eine Antwort oder die Genehmigung eines Plans warten.
2. Fragen zum [gemeinsamen Gedächtnis](#answer-a-question-about-the-memory). Die Agents arbeiten weiter, während diese Fragen offen sind.
3. Fehler und beendete Terminals.
4. Abgeschlossene Durchgänge und neue Aktivität in Terminals. Ein Durchgang ist die Arbeit eines Agents von Ihrer Nachricht bis zu seiner letzten Antwort.

Klicken Sie auf einen Eintrag, um zu dessen Tab zu wechseln, oder drücken Sie `⇧⌘A` / `Ctrl+Shift+A` für den nächsten. Die Liste zeigt höchstens vier Einträge. Klicken Sie auf **Show N More**, um die übrigen zu sehen.

Einen Fehler oder eine Statusmeldung eines Tabs, der auf Ihrem Bildschirm zu sehen ist, zeigt die Liste nicht. Auch die abgeschlossenen Durchgänge eines [untergeordneten Tabs](/docs/workspace/open-a-tab/#open-a-child-tab) zeigt sie nicht.

Klicken Sie auf die Glocke neben **Workspaces**, um die Liste aus- oder einzublenden. Die Glocke verschwindet, wenn die Liste leer ist.

## Einem Agent antworten {#answer-an-agent}

Wenn ein Agent um eine Berechtigung bittet, zeigt sein Eintrag den Befehl oder die Datei. Klicken Sie auf **Allow** oder **Deny**, um die Anfrage zu beantworten. Der Pfeil neben **Allow** öffnet ein Menü. Die Einträge darin erlauben die Aktion und ändern danach den Berechtigungsmodus der Sitzung. Der Abschnitt [In der Seitenleiste antworten](/docs/agents/permissions/#answer-from-the-sidebar) erklärt jede Schaltfläche.

Bei einer Frage oder einem Plan klicken Sie auf den Eintrag und antworten Sie im Chat.

## Eine Frage zum Gedächtnis beantworten {#answer-a-question-about-the-memory}

Wenn für das Gedächtnis der Modus **Smart** eingestellt ist, fragt ein Agent Sie, bevor er einen Eintrag für alle Agents oder für eine Rolle hinzufügt und bevor er einen Eintrag ändert, den Sie bestätigt haben. Die Frage in der Liste zeigt den neuen Text und bei einer Änderung auch den aktuellen.

- **Allow** speichert die Änderung, und **Deny** lehnt sie ab.
- Der Pfeil neben **Allow** bietet zwei weitere Möglichkeiten. Mit **Edit Before Allowing…** können Sie zuerst den Text korrigieren. **Allow for This Workspace Only** (nur für diesen Workspace erlauben) speichert den Text für die Agents dieses Workspaces, und für alle anderen Agents ändert sich nichts.
- Um zu sehen, warum der Agent fragt, oder um mit einer Begründung abzulehnen, klicken Sie auf die Frage.

Zwei weitere Fragen stellt LeapMux selbst: ob Sie einen bestätigten Eintrag behalten möchten, dessen Inhalt jetzt in `AGENTS.md` steht, und ob Sie das Gedächtnis eines Repositorys behalten möchten, dessen Remote sich geändert hat. Wie Sie weniger dieser Fragen erhalten, beschreibt der Abschnitt [Festlegen, was Agents ändern dürfen](/docs/workspace/shared-memory/#decide-what-agents-may-change).

## Einen Eintrag ausblenden oder entfernen {#hide-or-remove-an-item}

- Die Schaltfläche mit dem Wecker, **Snooze for 30 Minutes**, blendet eine Anfrage für 30 Minuten aus. Über den Pfeil daneben können Sie auch **2 Hours** oder **Until Tomorrow at 9:00** auswählen. Der Eintrag erscheint schon früher wieder, wenn in dem Tab etwas Neues geschieht. Der Agent bemerkt das Ausblenden nicht und wartet weiterhin auf Ihre Antwort.
- **×** entfernt einen Eintrag, der keine Antwort verlangt. Eine Anfrage oder eine Frage bleibt in der Liste, bis jemand sie beantwortet oder der Agent sie abbricht.
- **Clear Done** entfernt die abgeschlossenen Durchgänge und die neue Aktivität aus der Liste. Ein Eintrag, den Sie mit **Snooze** ausgeblendet haben, erscheint trotzdem wieder. Die Schaltfläche erscheint, wenn die Liste mehr als vier Einträge hat.

## Sehen, was Sie noch nicht geprüft haben {#see-what-you-did-not-review}

Wenn drei oder mehr Workspaces Änderungen enthalten, die Sie nicht [als angesehen markiert](/docs/guides/review-a-change/) haben, nennt ein Hinweis unter **In Progress** die Anzahl der Zeilen, die Sie noch prüfen müssen. Klicken Sie auf den Hinweis und wählen Sie einen Workspace, um die Liste seiner geänderten Dateien zu öffnen. Ein [angehefteter Workspace](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) zählt nicht mit.

## Hören, wenn ein Durchgang endet {#hear-when-a-turn-ends}

LeapMux spielt einen Ton ab, wenn ein Agent einen Durchgang beendet, auf Ihre Antwort wartet oder sich beendet. Den Ton ändern Sie unter **Preferences → Notifications → Turn-end sound**. Eine durchgestrichene Glocke neben **Workspaces** bedeutet, dass der Ton ausgeschaltet ist.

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

Für die Fragen zum Gedächtnis gibt es eigene Befehle: `leapmux memory requests` listet die Fragen auf, und mit `leapmux memory approve <change>`, `deny` und `snooze` können Sie eine Frage beantworten oder ausblenden.

`leapmux tab list --attention` gibt auch die abgeschlossenen Durchgänge untergeordneter Tabs aus. Diese Durchgänge erscheinen nicht in der Seitenleiste.

## Verwandte Seiten {#related}

- [Berechtigungen und Genehmigungen](/docs/agents/permissions/): Entscheiden Sie, wie oft ein Agent bei Ihnen nachfragt.
- [Workspaces](/docs/workspace/workspaces/): Finden Sie einen Tab in der Seitenleiste und gruppieren Sie Ihre Workspaces nach Repository.
- [Tastenkürzel](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): Finden Sie mit der Befehlspalette eine Genehmigungsanfrage, einen Tab oder eine Datei.
