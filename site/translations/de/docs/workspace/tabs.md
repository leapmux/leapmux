---
title: "Tabs"
description: "Wechseln, schließen und verschieben Sie die Tabs eines Workspaces, benennen Sie Tabs um, öffnen Sie geschlossene wieder und finden Sie verschwundene Tabs."
type: docs
weight: 3
source_blob: 6e6fa239f3be1ef846ae0225719944796c15dd61
---

Ein Tab zeigt ein Element an, etwa eine Unterhaltung mit einem Agent oder eine Datei. Diese Seite zeigt, wie Sie zwischen den Tabs eines Workspaces wechseln und wie Sie Tabs schließen, wieder öffnen und verschieben. Wie Sie einen neuen Tab starten, beschreibt die Seite [Einen Tab öffnen](/docs/workspace/open-a-tab/).

Tabs liegen in Kacheln. Eine Kachel ist ein rechteckiger Bereich des Fensters mit eigener Tab-Leiste und zeigt immer nur einen Tab. Um mehrere Tabs gleichzeitig zu sehen, [teilen Sie die Kachel](/docs/workspace/layout/).

## Arten von Tabs {#types-of-tabs}

| Art | Was der Tab zeigt |
| --- | --- |
| Agent | [Eine Unterhaltung mit einem Coding-Agent](/docs/agents/chat/) |
| Terminal | [Eine Shell](/docs/workspace/terminals/) |
| Browser | [Eine echte Webseite, die Sie und Ihre Agents verwenden](/docs/workspace/browser/) |
| Computer | [Ein Desktop, den Sie und Ihre Agents verwenden](/docs/workspace/computer/) |
| Datei | [Eine Datei oder ihr Git-Diff, schreibgeschützt](/docs/workspace/files-and-diffs/) |
| Bild | Ein Bild aus der Antwort eines Agents |
| Artefakt | [Eine Version eines Berichts, eines Diagramms oder einer Datei](/docs/workspace/artifacts/) |
| Artifact Group (Artefakt-Gruppe) | [Ein Ordner mit zusammengehörigen Artefakten](/docs/workspace/artifact-groups/) |
| Artifacts Library | [Alle Ihre Artefakte](/docs/workspace/artifacts/) |
| Usage (Nutzung) | [Tokens, Kosten und Limits](/docs/agents/usage/). Ein Workspace hat höchstens einen solchen Tab. |
| Side Chats (Nebenchats) | [Ihre Fragen neben den Unterhaltungen Ihrer Agents](/docs/agents/side-chats/#find-a-side-chat-again). Ein Workspace hat höchstens einen solchen Tab. |
| Memory | [Gemeinsame Einträge, Anweisungen und Rollen](/docs/workspace/shared-memory/). Ein Workspace hat höchstens einen solchen Tab. |
| Automation (Automatisierung) | [Ausführungen, Konfiguration und Versionen einer gespeicherten Automatisierung](/docs/automations/runs/) |
| Previous Attempt | [Die schreibgeschützte Unterhaltung vor einem Wechsel des Agents](/docs/agents/restart-and-fork/#switch-agents-with-failover) |
| Overview | [Laufende Arbeiten und letzte Aktivitäten](/docs/workspace/attention/#open-overview). Ein Workspace hat höchstens einen solchen Tab. |
| Search | [Eine Suchanfrage und ihre Ergebnisse](/docs/workspace/search/#compare-searches). Sie können mehrere Suchanfragen in verschiedenen Kacheln vergleichen. |

Die [Einstellungen](/docs/preferences/settings/) öffnen sich in einem Tab des aktuellen Fensters. Auf einem breiten Bildschirm bleibt der Tab neben dem Workspace sichtbar, wenn Sie den Workspace wechseln.

## Zwischen Tabs wechseln {#switch-between-tabs}

- **In derselben Kachel:** Klicken Sie auf den Tab. Die Tastenkürzel `⇧⌘[` und `⇧⌘]` / `Ctrl+Shift+[` und `Ctrl+Shift+]` wechseln zum vorherigen und zum nächsten Tab. In LeapMux Desktop bewirken `Ctrl+Shift+Tab` und `Ctrl+Tab` dasselbe.
- **Im Verlauf vor- und zurückgehen:** Drücken Sie `⌘[` und `⌘]` unter macOS oder `Alt+←` und `Alt+→` unter Windows und Linux, oder verwenden Sie **Go Back** und **Go Forward** in der Titelleiste. Siehe [Vor- und zurücknavigieren](#navigate-back-and-forward).
- **In einer anderen Kachel oder einem anderen Workspace:** Klicken Sie in der linken Seitenleiste auf den Tab.
- **Auf einem Smartphone:** Tippen Sie oben auf den Namen des aktuellen Tabs, um die Tabs dieser Kachel zu sehen. Für einen Tab einer anderen Kachel öffnen Sie die linke Seitenleiste.

Wenn eine Tab-Leiste mehr Tabs enthält, als hineinpassen, scrollen Sie darin mit dem Mausrad.

In der Tab-Leiste ist der ausgewählte Tab unterstrichen. In der Seitenleiste und in der Liste auf dem Smartphone kennzeichnet ein Häkchen den aktuellen Tab.

Ein Punkt auf einem Tab kennzeichnet etwas, das Sie noch nicht gesehen haben. Der Punkt verschwindet, wenn Sie den Tab öffnen.

Ein Skript oder ein Agent kann [auf seinem Tab einen Status anzeigen](/docs/cli/inside-a-tab/). Wenn das Skript oder der Agent den Fortschritt in Prozent meldet, füllt sich das Badge entsprechend. Tippen Sie auf einem Smartphone auf den Tab-Namen, um den im Ring dargestellten Fortschritt als Prozentzahl zu sehen.

Bewegen Sie den Mauszeiger über den Tab-Titel oder das Status-Badge, um den vollständigen Titel, den Status und den Fortschritt zu sehen. Sie sehen auch, ob der Tab angeheftet ist und wie viele Tabs ihm direkt untergeordnet sind.

Bewegen Sie bei einem Agent den Mauszeiger über das Symbol, den Titel oder das Status-Badge des Tabs in der Tab-Leiste, der Tab-Liste oder der Seitenleiste. **Agent Info** zeigt die Sitzungsdetails und das Status-Badge, sofern vorhanden, ohne dass Sie den Tab wechseln müssen. Bewegen Sie den Mauszeiger auf die Karte und klicken Sie neben dem gewünschten Wert auf die Kopierschaltfläche.

Wenn ein [untergeordneter Tab](/docs/workspace/open-a-tab/#open-a-child-tab) einen anderen Checkout oder Ordner als der übergeordnete Tab verwendet, zeigt die Seitenleiste vor dem Titel des untergeordneten Tabs ein Branch- oder Ordnersymbol. Bewegen Sie den Mauszeiger über das Symbol, um den Pfad zu sehen. Wenn der Workspace nicht archiviert ist, klicken Sie auf das Symbol, um das Menü für diesen Checkout oder Ordner zu öffnen.

## Vor- und zurücknavigieren {#navigate-back-and-forward}

LeapMux führt einen Verlauf der Stellen, die Sie über Workspaces, Tabs und Ansichten innerhalb von Tabs hinweg besuchen, damit Sie darin vor- und zurücknavigieren können.

### Schrittweise vor- und zurückgehen {#step-back-and-forward}

- **Tastatur:** Drücken Sie `⌘[` und `⌘]` unter macOS oder `Alt+←` und `Alt+→` unter Windows und Linux. Unter macOS gehen `⌘←` und `⌘→` außerhalb von Textfeldern, Editoren und Terminals ebenfalls zurück und vor, und `⌃-` und `⌃⇧-` funktionieren überall. Die Hardware-Tasten `BrowserBack` und `BrowserForward` funktionieren überall, außer wenn LeapMux in Firefox läuft.
- **Maus:** Klicken Sie auf die Seitentasten für Zurück und Vorwärts an Ihrer Maus.
- **Titelleiste und Menü:** Klicken Sie in der Titelleiste auf **Go Back** und **Go Forward**. In LeapMux Desktop unter macOS enthält das Menü **Go** in der Menüleiste dieselben Befehle.
- **Auf einem Smartphone:** Öffnen Sie das Menü oben links für **Go Back**, **Go Forward** und **Navigation History…**, oder verwenden Sie die Pfeile **Go Back** und **Go Forward** oben in der Tab-Liste.

### Zu einer früheren Stelle springen {#jump-to-an-earlier-place}

Klicken Sie in der Titelleiste mit der rechten Maustaste auf **Go Back** oder **Go Forward** oder halten Sie die Schaltfläche gedrückt, um **Navigation History** zu öffnen. Klicken Sie dann auf einen beliebigen Eintrag, um direkt dorthin zu springen. Spätere Einträge erscheinen über der Trennlinie, der aktuelle Eintrag hat ein Häkchen und ältere Einträge stehen darunter. Wenn die Liste mehr als 8 Einträge enthält, erscheint oben ein Filterfeld.

{{< screenshot src="navigation-history-popover" alt="Die Titelleiste mit den Pfeilen Go Back und Go Forward neben der geöffneten Liste Navigation History: Über der Trennlinie steht Test shell, backoff.go mit den Zeilen L12-L16 ist mit einem Häkchen als aktuell markiert, und darunter stehen Check retries und Telemetry." caption="Klicken Sie in der Titelleiste mit der rechten Maustaste auf Go Back oder Go Forward oder halten Sie die Schaltfläche gedrückt, um zu einer der zuletzt besuchten Stellen zu springen." >}}

Sie können auch die [Befehlspalette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) öffnen (`⌘K` / `Ctrl+K` oder zweimal `Shift`) und einen Eintrag unter **Navigation History** auswählen, direkt unter den Einträgen, die Ihre Aufmerksamkeit erfordern. Um die Liste **Navigation History** über die Tastatur zu öffnen, weisen Sie **Show Navigation History…** unter **Preferences → Keyboard Shortcuts** ein Tastenkürzel zu.

{{< screenshot src="command-palette-navigation-history" alt="Die Befehlspalette mit dem Abschnitt Navigation History ganz oben: backoff.go unter Payments #L12-L16 ist hervorgehoben, gefolgt von Check retries und Telemetry, über den Abschnitten Workspaces and tabs und Commands." caption="Zuletzt besuchte Stellen erscheinen oben in der Befehlspalette mit ihrem Workspace und der Position im Tab." >}}

### Was der Verlauf wiederherstellt {#what-history-restores}

- **Workspaces, Tabs und Entwürfe:** Beim Vor- und Zurückgehen wechselt LeapMux zwischen Workspaces, öffnet Entwürfe und fokussiert den besuchten Tab. Wenn der Ziel-Tab bereits in einer anderen geteilten Kachel sichtbar ist, fokussiert LeapMux diese Kachel und hebt sie kurz mit einem Rahmen hervor.
- **Positionen in Tabs:** Der Verlauf stellt Ihre Position innerhalb eines Tabs wieder her, einschließlich Scrollpositionen und Sprüngen im Chat, Positionen in Dateien (Pfade, ausgewählte Zeilen, Diffs und Scrollpositionen), Dateien in Artefakt-Gruppen, Nutzungsansichten sowie des ausgewählten Nebenchats. Um nur zu der Stelle zurückzukehren, an der Sie im aktuellen Chat zu springen begonnen haben, verwenden Sie **Go Back in Chat** (`⌥⌘B` / `Ctrl+Alt+B`).
- **Browser-Tabs:** Solange ein [Browser-Tab](/docs/workspace/browser/) den Fokus hat, gehen Sie zuerst im eigenen Verlauf dieser Webseite zurück oder vor. Sobald die Seite den Anfang oder das Ende ihres Verlaufs erreicht, führt der nächste Schritt im LeapMux-Verlauf weiter.

### Lokal für jedes Fenster {#local-to-each-window}

Der Navigationsverlauf bleibt lokal in jedem Fenster und Webbrowserprofil und wird nicht zwischen Geräten synchronisiert. LeapMux hält bis zu 100 Einträge im Arbeitsspeicher und speichert die letzten 50 Einträge über das Neuladen der Seite in diesem Fenster hinweg.

## Tab-Benachrichtigungen {#tab-notifications}

Klicken Sie mit der rechten Maustaste auf einen Agent- oder Terminal-Tab und öffnen Sie **Notifications**, um festzulegen, wie LeapMux Sie für diesen Tab benachrichtigt:

- **Normal:** Zeigt den Punkt für ungelesene Inhalte, Einträge in der [Liste der Statusmeldungen](/docs/workspace/attention/) sowie Desktop-Benachrichtigungen für Terminals an und spielt den Ton am Ende eines Durchgangs ab. Tabs, die Sie in der App öffnen, starten in diesem Modus, einschließlich untergeordneter Tabs.
- **Delegated to Parent:** Verfügbar für einen [untergeordneten Tab](/docs/workspace/open-a-tab/#open-a-child-tab). Unterdrückt den Punkt für ungelesene Inhalte, Einträge in der Liste der Statusmeldungen, den Ton am Ende eines Durchgangs und Desktop-Benachrichtigungen für Terminals, solange der übergeordnete Tab aktiv ist. Wenn der untergeordnete Tab bei einer Genehmigungsanfrage oder einer Frage auf eine Antwort wartet und der übergeordnete Tab stoppt oder inaktiv bleibt, zeigt LeapMux Ihnen diese Anfrage an. Wenn Sie eine Nachricht senden oder in den Tab tippen, wechselt der Tab zurück zu **Normal**. Wenn Sie den Tab auf die oberste Ebene oder ohne seinen übergeordneten Tab in einen anderen Workspace verschieben, wechselt er ebenfalls zu **Normal**.
- **Muted:** Unterdrückt jede Benachrichtigung für den Tab, einschließlich Genehmigungsanfragen und Meldungen von `leapmux notify` aus diesem Tab, bis Sie den Modus wieder ändern. Eine [Prüfkarte oder Frage zu Gedächtnis, Rollen oder Startstandards](/docs/workspace/attention/#review-changes-to-memory-roles-and-launch-defaults) und eine wartende [Automatisierungsausführung](/docs/automations/runs/#notifications-and-attention) erscheinen trotzdem in der Liste, weil nur Sie sie prüfen oder beantworten können.

Ein stummgeschalteter Tab zeigt neben seinem Titel in der Seitenleiste und in der Tab-Leiste eine durchgestrichene Glocke. Ein delegierter Tab zeigt neben seinem Titel einen Rückkehrpfeil.

## Einen Tab umbenennen {#rename-a-tab}

Doppelklicken Sie auf einen Agent- oder Terminal-Tab, geben Sie einen Namen ein und drücken Sie `Enter`. Andere Tabs übernehmen ihren Namen von dem, was sie zeigen. Sie können sie daher nicht umbenennen.

Ein neuer Agent-Tab hat einen automatisch erzeugten Namen, zum Beispiel `Agent Gabe`. Wenn der Agent einen Plan speichert, erhält der Tab den Titel des Plans. Einen Namen, den Sie eingegeben haben, ändert LeapMux nie.

## Einen Tab anheften {#pin-a-tab}

Heften Sie einen Tab an, damit er am Anfang seiner Liste bleibt und vor dem Schließen geschützt ist. Klicken Sie mit der rechten Maustaste in der Tab-Leiste oder in der linken Seitenleiste auf den Tab und wählen Sie **Pin Tab** aus. Sie können **Toggle Pin Tab** auch unter **Preferences → Keyboard Shortcuts** ein Tastenkürzel zuweisen.

- **Reihenfolge:** Wenn Sie einen Tab anheften, steht er in der manuellen Reihenfolge am Ende der angehefteten Tabs derselben Ebene. Eine automatische Sortierung gilt weiterhin innerhalb der jeweiligen Gruppe von Tabs.
- **Schmale Kacheln:** Normale Kacheln zeigen weiterhin den vollständigen Tab-Titel neben dem Stecknadel-Symbol an. Schmale Kacheln, die nur Symbole anzeigen, zeigen sowohl das Tab-Symbol als auch das Stecknadel-Symbol an.
- **Schließschutz:** Angeheftete Tabs blenden **×** aus, ignorieren Mittelklick und `Delete` und deaktivieren **Close** im Tab-Menü. LeapMux schließt auch keinen übergeordneten Tab, keine Kachel, kein schwebendes Fenster und keinen Worktree, solange ein Tab darin angeheftet ist, und die automatische [Bereinigung von Automatisierungen](/docs/automations/runs/#cleanup-of-old-runs) behält eine Ausführung, deren Tab angeheftet ist. **Close All Viewers** überspringt angeheftete Viewer-Tabs. Wenn Sie einen Workspace löschen, werden auch seine angehefteten Tabs geschlossen.
- **Tabs verschieben:** Verwenden Sie **Move to Tile**, ziehen Sie die Zeile in der Seitenleiste auf einen anderen Workspace oder wählen Sie **Move Tabs**, wenn Sie eine Kachel schließen. Der Tab bleibt in der neuen Kachel angeheftet.

Um das Anheften eines Tabs aufzuheben, klicken Sie mit der rechten Maustaste darauf und wählen Sie **Unpin Tab** aus, oder drücken Sie Ihr Tastenkürzel für **Toggle Pin Tab**. Sie können den Tab dann wieder schließen. In der manuellen Reihenfolge wandert er an den Anfang der nicht angehefteten Tabs.

Einen Tab eines archivierten Workspaces können Sie nicht anheften, und Sie können sein Anheften nicht aufheben. Heben Sie zuerst die Archivierung des Workspaces auf.

## Einen Tab schließen {#close-a-tab}

Klicken Sie auf dem Tab auf **×** oder klicken Sie mit der mittleren Maustaste auf den Tab. Sie können auch `⌘W` / `Ctrl+W` drücken. Ein Webbrowser kann mit diesem Tastenkürzel jedoch seine eigene Seite schließen.

Wenn sich der Tab schließt, stoppt sein Agent oder seine Shell. Ihre Dateien bleiben auf dem Datenträger. Mit einem Computer-Tab endet auch sein virtueller Desktop. Dessen Anwendungen werden ebenfalls beendet, und Sie verlieren die darin nicht gespeicherte Arbeit.

In diesen Fällen fragt LeapMux Sie vorher:

| Dialog | Wann er sich öffnet |
| --- | --- |
| **Close Tab** | Der Agent arbeitet noch, oder im Terminal läuft noch ein Programm. Oder ein Computer-Tab hat einen virtuellen Desktop oder eine Aufzeichnung. |
| **Close Last Tab** | Der Tab ist der letzte eines Worktrees oder der letzte eines Branches mit Arbeit, die verloren gehen kann. Siehe [Den letzten Tab eines Checkouts schließen](/docs/workspace/close-and-delete-worktrees/#close-the-last-tab-of-a-checkout). |
| **Close Tabs** | Der Tab hat [untergeordnete Tabs](/docs/workspace/open-a-tab/#open-a-child-tab), oder Sie schließen eine Kachel, die Tabs enthält. |

{{< screenshot src="busy-tab-close-dialog" alt="Dialog Close Tab mit dem Text This agent is still working. Closing the tab stops it. und den Schaltflächen Cancel und Close Anyway" caption="LeapMux fragt nach, bevor es einen Agent stoppt, der noch arbeitet." >}}

In den ersten beiden Dialogen erfordert **Close Anyway** einen zweiten Klick, damit Sie einen Tab nicht versehentlich schließen.

Einen Tab eines archivierten Workspaces können Sie nicht schließen. Heben Sie zuerst die Archivierung des Workspaces auf.

## Einen geschlossenen Tab wieder öffnen {#reopen-a-closed-tab}

Um den zuletzt geschlossenen Tab wieder zu öffnen, verwenden Sie eine dieser Möglichkeiten:

- Öffnen Sie das Pfeilmenü der Tab-Leiste und wählen Sie **Reopen Closed Tab**.
- Klicken Sie mit der rechten Maustaste auf einen Tab und wählen Sie **Reopen Closed Tab**.
- Drücken Sie `⇧⌘T` / `Ctrl+Shift+T`. Ein Webbrowser verwendet dieses Tastenkürzel selbst. Verwenden Sie dort ein Menü.
- Klicken Sie auf **Undo** in der Meldung, die 5 Sekunden lang erscheint, nachdem Sie einen Tab geschlossen haben. LeapMux zeigt diese Meldung nur, wenn es den Tab ohne Dialog geschlossen hat.

Wiederholen Sie dies, um den Tab wieder zu öffnen, den Sie davor geschlossen haben. Jeder Browser führt eine eigene Liste: die letzten 20 geschlossenen Tabs jedes Workspaces, bis zu 30 Tage lang.

| Geschlossener Tab | Was Sie zurückerhalten |
| --- | --- |
| Agent | Die Unterhaltung im selben Ordner |
| Agent einer beendeten [Automatisierungsausführung](/docs/automations/runs/#what-belongs-to-a-run-and-when-it-ends) | Die Unterhaltung. Das Programm des Agents startet, wenn Sie eine Nachricht senden. |
| Agent ohne Unterhaltung | Einen Entwurf mit denselben Einstellungen |
| Terminal | Eine neue Shell im selben Ordner, ohne die alte Ausgabe |
| Browser | Dieselbe Adresse |
| Datei, Bild oder Artefakt | Dieselbe Ansicht |
| Artefakt-Gruppe | Die Galerie der Gruppe |
| Memory oder Overview | Die Ansicht mit ihrer ursprünglichen Auswahl |
| Automatisierung | Die Ausführungen der gespeicherten Automatisierung |
| Previous Attempt | Dieselbe Unterhaltung, sofern sie noch verfügbar ist |
| Search | Eine neue Suche mit leerem Suchfeld |
| Übergeordneter Tab mit seinen untergeordneten Tabs | Alle diese Tabs in derselben Gruppe |

LeapMux kann einen Tab nicht wieder öffnen, solange sein Rechner offline ist. Ein Tab, dessen Worktree Sie zusammen mit ihm gelöscht haben, steht nicht in der Liste.

## Einen Tab verschieben {#move-a-tab}

Die Seitenleiste bestimmt die Reihenfolge. Lesen Sie die Liste von oben nach unten, einschließlich der untergeordneten Tabs zugeklappter Gruppen. Jede Kachel zeigt ihre eigenen Tabs in dieser Reihenfolge, mit allen ihren angehefteten Tabs zuerst. Ein angehefteter untergeordneter Tab kann daher in der Tab-Leiste vor seinem übergeordneten Tab erscheinen. Die Liste auf einem Smartphone verwendet dieselbe Reihenfolge.

Ein Entwurf bleibt neben dem Tab, aus dem Sie ihn geöffnet haben. Entwürfe haben keine Zeile in der Seitenleiste. Wenn ein Entwurf einen Tab öffnet, erhält der neue Tab eine eigene Zeile in der Seitenleiste.

| Ihr Ziel | Vorgehen |
| --- | --- |
| Die Reihenfolge ändern | [Wählen Sie für Tabs die Option Manual](/docs/workspace/workspaces/#arrange-the-rows). Ziehen Sie eine Zeile in der Seitenleiste an den oberen oder unteren Rand einer anderen Zeile unter demselben übergeordneten Tab oder am selben Ort. Angeheftete und nicht angeheftete Tabs bleiben getrennt. |
| Einen übergeordneten Tab mit seinen untergeordneten Tabs in der Liste verschieben | Ziehen Sie den übergeordneten Tab. Die Einfügelinie nach einem anderen übergeordneten Tab erscheint unterhalb aller seiner untergeordneten Tabs. |
| Einen Tab einem anderen unterordnen | Legen Sie den Tab auf der Mitte eines Agents oder Terminals ab, sobald **Make Child of** und der Titel erscheinen. |
| In eine andere Kachel oder ein schwebendes Fenster verschieben | Klicken Sie mit der rechten Maustaste auf den Tab, wählen Sie **Move to Tile** und dann ein Ziel anhand seiner Position und seines aktuellen Tabs aus. Um ein Ziel hinzuzufügen, [teilen Sie zuerst eine Kachel](/docs/workspace/layout/). Die Reihenfolge in der Seitenleiste bleibt unverändert. |
| In einen anderen Workspace verschieben | Ziehen Sie die Zeile in der Seitenleiste auf diesen Workspace. Prüfen Sie danach die Zuordnungen zu übergeordneten Tabs. |

Tippen Sie auf einem Smartphone oben auf den aktuellen Tab und wählen Sie **Arrange in Sidebar**. Ziehen Sie am Ziehgriff rechts. Halten Sie einen Tab gedrückt, um sein Menü zu öffnen. Fokussieren Sie mit der Tastatur eine Zeile in der Seitenleiste und drücken Sie `⌥↑` oder `⌥↓` / `Alt+↑` oder `Alt+↓`. Drücken Sie `Esc`, um das Ziehen abzubrechen.

### Einen Checkout in einen eigenen Workspace verschieben {#move-a-checkout-to-its-own-workspace}

Geben Sie einem Checkout einen eigenen Workspace, wenn ein Workspace zwei Aufgaben enthält. Öffnen Sie in der Seitenleiste das Menü **`⋯`** des Checkouts und wählen Sie einen dieser Befehle:

- **Move Checkout to New Workspace** verschiebt alle Tabs des Checkouts in einen neuen Workspace und öffnet diesen. Der Titel ist der Name des Branches. Wenn der Checkout auf dem Standard-Branch oder auf keinem Branch steht, ist der Titel der Name des Repository-Ordners.
- **Archive Checkout Tabs…** verschiebt die Tabs ebenfalls und archiviert danach den neuen Workspace. Die Agents und Terminals in diesen Tabs stoppen.

Das Menü enthält diese Befehle nur, wenn der Workspace auch Tabs an einem anderen Ort hat. Wenn LeapMux einen Tab nicht verschieben kann, gibt eine Meldung an, wie viele Tabs nicht verschoben wurden. Der neue Workspace öffnet sich dann, und LeapMux archiviert ihn nicht.

Auf der Befehlszeile verschiebt `leapmux workspace move-checkout <workspace> <path>` die Tabs eines Checkouts. Fügen Sie `--archive` hinzu, um den neuen Workspace zu archivieren.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### Die Reihenfolge hat sich geändert {#the-order-changed}

LeapMux zeigt eine Verschiebung an, bevor der Hub sie bestätigt. Wenn der Hub eine Verschiebung ablehnt, stellt LeapMux die Reihenfolge wieder her und behält spätere Verschiebungen bei, die weiterhin gelten. Wenn Sie „The order changed“ (Die Reihenfolge hat sich geändert) sehen, prüfen Sie die Zeilen und verschieben Sie den Tab erneut.

Wenn der Hub eine Verschiebung nicht bestätigt hat, prüfen Sie die aktuelle Reihenfolge, bevor Sie es noch einmal versuchen. Prüfen Sie beim Verschieben eines Checkouts beide Workspaces und die Zuordnungen zu übergeordneten Tabs. LeapMux lässt den neuen Workspace geöffnet, wenn es nicht jede Änderung bestätigen kann.

Sie können einen Entwurf weiter bearbeiten, während LeapMux dessen Kachel prüft (siehe [Entwürfe](/docs/workspace/open-a-tab/#drafts)).

### Ein Ort hat keinen Ziehgriff {#a-location-has-no-grip}

Ihr Gerät fragt beim Worker über den verschlüsselten Kanal nach, um jeden Checkout oder Ordner zu identifizieren. Der Hub speichert die Reihenfolge anhand von IDs und benötigt die Pfade nicht. Wenn der Worker offline ist, können Sie nur Orte verschieben, die dieses Gerät bereits kennt. Starten Sie den Worker, um die übrigen zu identifizieren. Für einen angehefteten Ort, der weiterhin eine Warnung zeigt, siehe [Ein angehefteter Ort zeigt eine Warnung](/docs/workspace/workspaces/#a-pinned-location-shows-a-warning).

### Ein Tab ist verschwunden {#a-tab-is-gone}

Prüfen Sie die folgenden Ursachen der Reihe nach:

1. **Der Tab ist in einem anderen Workspace.** Suchen Sie ihn in der linken Seitenleiste unter den anderen Workspaces.
2. **Der Tab ist in einer anderen Kachel oder in einem schwebenden Fenster.** Klicken Sie in der Seitenleiste auf die Zeile des Tabs, um zu ihm zu wechseln.
3. **Sie haben den Tab geschlossen.** Wählen Sie **Reopen Closed Tab** auf dem Gerät, auf dem Sie ihn geschlossen haben. Wenn ein Agent oder ein Skript den Tab geschlossen hat, steht er nicht in der Liste. Starten Sie dann einen neuen Agent im selben Ordner und [setzen Sie die alte Sitzung fort](/docs/agents/restart-and-fork/).
4. **Der Workspace ist archiviert.** Suchen Sie den Workspace im Abschnitt **Archived** und heben Sie seine Archivierung auf.

### Der Rechner eines Tabs ist offline {#the-machine-of-a-tab-is-offline}

Sie können den Tab schließen. LeapMux fragt dann nicht nach, weil es weder den Agent noch die Dateien prüfen kann. Der Agent oder die Shell stoppt, sobald sich der Rechner wieder verbindet.

## Verwandte Seiten {#related}

- [Kacheln und schwebende Fenster](/docs/workspace/layout/): Zeigen Sie mehrere Tabs gleichzeitig an.
- [Einen Tab öffnen](/docs/workspace/open-a-tab/): der Launcher, der Ordner eines neuen Tabs, untergeordnete Tabs und Entwürfe.
- [Workspace- und Tab-Befehle](/docs/reference/commands/workspaces-and-tabs/): Verschieben und schließen Sie Tabs mit einem Skript.
