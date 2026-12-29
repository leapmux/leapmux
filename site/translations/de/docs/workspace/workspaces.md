---
title: "Workspaces"
description: "Erstellen Sie Workspaces, finden Sie wartende Tabs, heften Sie Repositorys an, archivieren oder löschen Sie alte Arbeit und arbeiten Sie auf mehreren Geräten."
type: docs
weight: 1
source_blob: 3b83e516b2926382b25b0139a6c37a1337afd93a
---

Ein **Workspace** enthält die Tabs einer Aufgabe, zum Beispiel einer neuen Funktion oder einer Fehlerbehebung. Diese Seite zeigt, wie Sie einen Workspace erstellen, wie Sie einen Tab darin finden und wie Sie alte Workspaces archivieren oder löschen.

Sie sehen jeweils nur einen Workspace. Die Agents und Terminals Ihrer anderen Workspaces laufen weiter. Ein Workspace gehört zu Ihrem Konto, und Sie können ihn nicht für eine andere Person freigeben.

## Einen Workspace erstellen {#create-a-workspace}

1. Öffnen Sie das Menü **`⋯`** neben **Workspaces** in der linken Seitenleiste.
2. Wählen Sie **New Workspace…** oder drücken Sie `⌥⌘N` / `Ctrl+Alt+N`.
3. Behalten Sie den vorgeschlagenen Titel bei oder geben Sie einen eigenen ein. Der [Hub](/docs/getting-started/how-it-works/) kann den Titel lesen. Geben Sie daher kein Secret und keinen privaten Pfad darin an.
4. Klicken Sie auf **Create**.

Der neue Workspace öffnet sich und zeigt den Launcher. Das ist das Formular, in dem Sie [den ersten Tab öffnen](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-section-menu" alt="Menü des Abschnitts Workspaces mit New Workspace, vier Repositorys unter New Workspace In, Filter Workspaces, Sort By, Collapse All, Expand All und Locate Active Tab" caption="Das Menü öffnet sich neben Workspaces." >}}

Es gibt zwei kürzere Wege:

- **Über den Launcher:** Wenn Sie keinen geöffneten Workspace haben, zeigt LeapMux den Launcher unter der Überschrift **Start a Workspace**. Öffnen Sie dort einen Tab. LeapMux erstellt den Workspace und gibt ihm einen Titel aus drei zufälligen Wörtern.
- **In einem Repository:** Wählen Sie im selben Menü unter **New Workspace In** ein Repository aus und klicken Sie auf **Create**. Der Launcher startet dann in diesem Ordner, mit dem [Git-Modus](/docs/workspace/worktrees-and-branches/#the-five-git-modes), den Sie dort zuletzt verwendet haben. Das Menü listet bis zu acht Repositorys auf, die Ihre geöffneten Tabs verwenden.

## Sich in der Seitenleiste zurechtfinden {#find-your-way-in-the-sidebar}

Unter jedem Workspace gruppiert die Seitenleiste die Tabs nach ihrem Ort:

- Ein **Checkout** ist eine Arbeitskopie eines Repositorys. Seine Zeile zeigt das Repository und den Branch, zum Beispiel `payments-api · main`.
- Ein **Ordner** ohne Git zeigt seinen Pfad.
- **Viewers** enthält die Tabs, die zu keinem Ordner gehören, zum Beispiel ein Bild.

{{< screenshot src="sidebar-workspaces" alt="Linke Seitenleiste mit drei Workspaces, von denen einer mit drei Checkouts und deren Tabs geöffnet ist, dem Abschnitt Archived, zwei Workern und dem Abschnitt Usage" caption="Jeder Workspace listet seine Tabs unter dem Repository und dem Branch auf, die sie verwenden." >}}

Ein Häkchen kennzeichnet den Tab, den Sie gerade ansehen. Das Badge rechts in der Workspace-Zeile zeigt die Anzahl der geöffneten Tabs. **No tabs** bedeutet, dass im Workspace noch ein Checkout oder Ordner angeheftet ist. Bei **Empty** ist kein Tab geöffnet und nichts angeheftet.

| Ihr Ziel | Vorgehen |
| --- | --- |
| Zu einem Workspace wechseln | Klicken Sie auf seinen Titel |
| Zu einem Tab in einem beliebigen Workspace wechseln | Klicken Sie auf den Tab |
| Den aktuellen Tab in der Seitenleiste anzeigen | Klicken Sie auf das Fadenkreuz neben **Workspaces** |
| Einen anderen Tab der Tab-Leiste in der Seitenleiste anzeigen | Klicken Sie mit der rechten Maustaste auf den Tab und wählen Sie **Locate in Sidebar** |
| Einen Workspace umbenennen | Doppelklicken Sie auf seinen Titel |
| Das Menü einer Zeile öffnen | Klicken Sie auf **`⋯`** oder klicken Sie mit der rechten Maustaste auf die Zeile |
| Die Workspaces ausblenden, die Sie gerade nicht benötigen | Wählen Sie **Filter Workspaces** im Menü von **Workspaces** und geben Sie einen Teil des Titels ein |
| Die Reihenfolge ändern | Wählen Sie **Sort By** im Menü von **Workspaces** |

Um die Workspaces in eine eigene Reihenfolge zu bringen, lassen Sie **Sort By → Manual** ausgewählt und ziehen Sie die Zeilen an die gewünschte Stelle. Solange ein Filter oder eine andere Sortierung aktiv ist, können Sie keine Zeile an eine andere Stelle ziehen.

## Sehen, welche Tabs Ihre Aufmerksamkeit erfordern {#see-which-tabs-need-you}

LeapMux zeigt unter der Überschrift **Workspaces** eine Liste der Statusmeldungen. Sie umfasst alle Ihre Workspaces, die nicht archiviert sind, und beginnt mit den dringendsten Einträgen:

1. Agents, die auf eine Berechtigung, eine Antwort oder die Genehmigung eines Plans warten.
2. Fehler und beendete Terminals.
3. Abgeschlossene Durchgänge und neue Aktivität in Terminals. Ein Durchgang ist die Arbeit eines Agents von Ihrer Nachricht bis zu seiner letzten Antwort.

Klicken Sie auf einen Eintrag, um zu dessen Tab zu wechseln, oder drücken Sie `⇧⌘A` / `Ctrl+Shift+A` für den nächsten. Die Liste zeigt zwei Einträge. Klicken Sie auf **Show N More**, um die übrigen zu sehen.

Eine Anfrage bleibt in der Liste, bis Sie sie beantworten oder der Agent sie abbricht. Um einen anderen Eintrag zu entfernen, klicken Sie auf **×**. Wenn die Liste mehr als zwei Einträge hat, entfernt **Clear Done** alle Einträge der dritten Gruppe.

Einen Fehler oder eine Statusmeldung eines Tabs, der auf Ihrem Bildschirm zu sehen ist, zeigt die Liste nicht. Außerdem lässt die Liste [stummgeschaltete und delegierte Tabs](/docs/workspace/tabs/#tab-notifications) aus, es sei denn, ein delegierter untergeordneter Tab wartet bei einer Genehmigungsanfrage oder einer Frage auf eine Antwort und sein übergeordneter Tab stoppt oder bleibt inaktiv.

Klicken Sie auf die Glocke neben **Workspaces**, um die Liste aus- oder einzublenden. Die Glocke verschwindet, wenn die Liste leer ist. Eine durchgestrichene Glocke bedeutet, dass der Ton am Ende eines Durchgangs ausgeschaltet ist.

## Ein Repository oder einen Ordner anheften {#pin-a-repository-or-a-folder}

Die Seitenleiste zeigt einen Checkout nur, solange ein Tab ihn verwendet. Heften Sie den Checkout an, damit seine Zeile bleibt, auch wenn Sie den letzten Tab schließen.

1. Öffnen Sie in der Seitenleiste das Menü **`⋯`** des Checkouts oder des Ordners.
2. Wählen Sie **Pin Checkout** oder **Pin Folder**. Die Zeile zeigt eine Stecknadel.

{{< screenshot src="checkout-pins" alt="Menü eines angehefteten Checkouts in der Seitenleiste mit New Tab Here, Inspect Changes, Unpin und den Befehlen für Branches und Worktrees" caption="Dieses Menü gehört zu einem angehefteten Checkout." >}}

Das Menü eines angehefteten Checkouts enthält diese Befehle:

- **New Tab Here** öffnet den Launcher für diesen Ort. Jede Zeile hat diesen Befehl.
- **Inspect Changes** zeigt die geänderten Dateien des Checkouts im Abschnitt **Files**. Dafür benötigen Sie keinen geöffneten Tab.
- **Unpin** hebt das Anheften auf. Der Befehl ändert keine Datei und schließt keinen Tab.

Ein angehefteter Checkout bleibt angeheftet, wenn Sie seinen Branch wechseln. Das Anheften gibt Ihren Agents keinen Zugriff auf den Ordner.

Sie können ein Repository auch anheften, wenn Sie einen Workspace dafür erstellen. Aktivieren Sie dazu **Pin this checkout** im Dialog.

{{< screenshot src="new-workspace-dialog" alt="Dialog New Workspace mit dem Titel Rate limit middleware, dem Pfad eines Repositorys und dem Kontrollkästchen Pin this checkout" caption="Der Dialog zeigt den Pfad und das Kontrollkästchen zum Anheften nur, wenn Sie im Menü ein Repository ausgewählt haben." >}}

## Einen Workspace archivieren oder löschen {#archive-or-delete-a-workspace}

Archivieren Sie einen Workspace, wenn Sie seine Chatverläufe behalten möchten. Löschen Sie ihn, wenn Sie die Chatverläufe nicht benötigen.

| | **Archive** (Archivieren) | **Delete** (Löschen) |
| --- | --- | --- |
| Laufende Agents und Terminals | Stoppen | Stoppen |
| Tabs, Chatverläufe und Layout | Bleiben erhalten, schreibgeschützt | Gehen verloren |
| Dateien, Branches und Worktrees | Bleiben auf dem Datenträger | Bleiben auf dem Datenträger |
| Wiederherstellung | **Unarchive** | Nicht möglich |

{{< callout type="warning" >}}
Das Löschen eines Workspaces können Sie nicht rückgängig machen.
{{< /callout >}}

1. Öffnen Sie das Menü **`⋯`** des Workspaces.
2. Wählen Sie **Archive** oder **Delete**.
3. Bestätigen Sie den Dialog.

Sie können den Workspace auch auf den Abschnitt **Archived** ziehen. Dann öffnet sich derselbe Dialog.

Wenn ein Rechner in diesem Moment offline ist, stoppen seine Agents und Terminals, sobald er sich wieder verbindet.

Ein archivierter Workspace wird in den Abschnitt **Archived** verschoben. Sie können seine Chatverläufe lesen, aber keine Nachricht senden, keinen Tab öffnen und keinen Branch wechseln.

Um die Arbeit fortzusetzen, wählen Sie im Menü des Workspaces **Unarchive**. LeapMux startet die Agents des Workspaces wieder und setzt ihre Warteschlangen fort. Der Durchgang, den das Archivieren gestoppt hat, läuft nicht weiter. Fordern Sie den Agent daher auf, weiterzumachen. Um in einem Terminal eine neue Shell zu starten, drücken Sie darin `Enter`.

Das Menü **`⋯`** neben **Archived** enthält zwei weitere Befehle. **Unarchive All** holt jeden archivierten Workspace zurück. **Empty Archive…** löscht jeden archivierten Workspace.

Die Worktrees eines gelöschten Workspaces bleiben auf dem Datenträger. Wie Sie sie entfernen, beschreibt der Abschnitt [Alte Worktrees aufräumen](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees). Welche anderen Ereignisse einen Agent stoppen, beschreibt die Seite [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/).

## Einen Workspace auf mehreren Geräten verwenden {#use-a-workspace-on-several-devices}

Sie sehen dieselben Workspaces in jedem Browser und jeder LeapMux-Desktop-Instanz, wenn Sie sich dort mit Ihrem Konto beim selben Hub anmelden. Eine Änderung auf einem Gerät erscheint sofort auf den anderen. Wenn zwei Geräte im selben Moment dasselbe ändern, bleibt die spätere Änderung erhalten.

| Auf allen Geräten gleich | Auf jedem Gerät getrennt |
| --- | --- |
| Workspaces, ihre Titel, ihre Reihenfolge und die angehefteten Elemente | Der Workspace, die Kachel und der Tab, die Sie ansehen |
| Tabs und ihre Titel | Text, den Sie eingegeben, aber nicht gesendet haben |
| Kacheln, ihre Größen und schwebende Fenster | [Entwürfe](/docs/workspace/open-a-tab/#drafts) und die Liste der geschlossenen Tabs |
| Agents, Terminals und ihre Ausgabe | Die Sortierung, die Filter und die zugeklappten Gruppen der Seitenleiste |

Wie Sie die Workspaces Ihres Computers auf einem Smartphone oder auf einem anderen Computer öffnen, beschreibt die Seite [Ein Smartphone oder einen anderen Computer verwenden](/docs/machines/phone-and-other-devices/).

LeapMux spielt den Ton am Ende eines Durchgangs nur in dem Fenster ab, das Sie zuletzt verwendet haben. Jeder Browser-Tab und jedes Desktop-Fenster zählt als ein Fenster, unabhängig davon, welchen Workspace es zeigt. Um ein einzelnes Gerät stummzuschalten, führen Sie diese Schritte auf diesem Gerät aus:

1. Öffnen Sie **Preferences → Notifications**.
2. Klicken Sie neben **Turn-end sound** auf **Account default** und wählen Sie **Override on This Device**. Ohne diesen Schritt gilt Ihre nächste Auswahl für alle Ihre Geräte.
3. Wählen Sie **None**.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### LeapMux hat den neuen Workspace nicht bestätigt {#leapmux-did-not-confirm-the-new-workspace}

Die Verbindung zum Hub kann abbrechen, während LeapMux einen Workspace erstellt. Der Workspace kann vorhanden sein, obwohl der Dialog einen Fehler zeigt. Klicken Sie auf **Retry Same Creation**. LeapMux sendet dieselbe Anfrage noch einmal, sodass Sie keinen zweiten Workspace erhalten.

Wenn sich der Workspace ohne Layout öffnet, klicken Sie auf **Retry Load**.

### Ein angehefteter Ort zeigt eine Warnung {#a-pinned-location-shows-a-warning}

Zeigen Sie auf die Zeile, um den gespeicherten Pfad und den Grund zu sehen. Verwenden Sie dann das Menü der Zeile.

| Beschriftung | Bedeutung | Was zu tun ist |
| --- | --- | --- |
| **Missing** | Der Ordner befindet sich nicht unter dem gespeicherten Pfad. | Verschieben Sie den Ordner dorthin zurück und wählen Sie **Retry**. |
| **Inaccessible** | LeapMux kann den Ordner nicht lesen. | Korrigieren Sie die Berechtigungen und wählen Sie **Retry**. |
| **Replaced** | Unter dem Pfad liegt ein anderer Ordner oder ein anderes Repository. | Öffnen Sie dort einen Tab, heften Sie die neue Zeile an und heben Sie das Anheften der alten auf. |

Wenn der Worker offline ist, steht rechts in der Zeile eines angehefteten Ordners oder Checkouts **Offline**. Sie können das Anheften trotzdem aufheben. Sobald der Worker wieder verbunden ist, können Sie dort wieder einen Tab öffnen.

Wenn ein Workspace die Schaltfläche **Retry Pin Change** zeigt, hat der Hub das letzte Anheften oder Aufheben nicht bestätigt. Klicken Sie auf die Schaltfläche, um die Änderung noch einmal zu senden.

### Ein zweites Gerät zeigt eine Änderung nicht an {#a-second-device-does-not-show-a-change}

1. Prüfen Sie, ob beide Geräte denselben Hub und dasselbe Konto verwenden.
2. Prüfen Sie, ob beide Geräte denselben Workspace zeigen.
3. Laden Sie auf dem Gerät, das den alten Stand zeigt, die Seite neu oder starten Sie dort LeapMux Desktop neu.

## Verwandte Seiten {#related}

- [Tabs](/docs/workspace/tabs/): Schließen und verschieben Sie die Tabs eines Workspaces und öffnen Sie geschlossene Tabs wieder.
- [Worktrees und Branches](/docs/workspace/worktrees-and-branches/): Geben Sie jedem Agent eine eigene Kopie des Repositorys.
- [Workspace- und Tab-Befehle](/docs/reference/commands/workspaces-and-tabs/): Erstellen, archivieren und exportieren Sie Workspaces mit einem Skript.
