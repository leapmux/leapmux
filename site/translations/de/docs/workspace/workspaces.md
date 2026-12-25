---
title: "Workspaces"
description: "Workspaces erstellen, Tabs in der Seitenleiste finden, Workspaces und Ordner anheften, alte Arbeit archivieren oder löschen und mehrere Geräte verwenden."
type: docs
weight: 1
source_blob: 4a20132d64bcd1e250c2cd20ca33e906d27292d6
---

Ein **Workspace** enthält die Tabs einer Aufgabe, zum Beispiel einer neuen Funktion oder einer Fehlerbehebung. Seine Tabs können beliebige Ordner auf allen Ihren Rechnern verwenden. Diese Seite zeigt, wie Sie einen Workspace erstellen, wie Sie einen Tab darin finden und wie Sie alte Workspaces archivieren oder löschen.

Sie sehen jeweils nur einen Workspace. Die Agents und Terminals Ihrer anderen Workspaces laufen weiter. Ein Workspace gehört zu Ihrem Konto, und Sie können ihn nicht für eine andere Person freigeben. Nur Ihre Geräte und Ihre Worker haben den Schlüssel für seinen Titel. Was damit geschützt ist, beschreibt die Seite [Vertrauensmodell](/docs/security/trust-model/#how-leapmux-protects-workspace-titles).

## Einen Workspace erstellen {#create-a-workspace}

Ein Workspace beginnt mit seinem ersten Tab. LeapMux erstellt den Workspace, wenn sich dieser Tab öffnet.

1. Klicken Sie in der linken Seitenleiste neben **In Progress** auf **New Workspace** (**+**) oder drücken Sie `⌥⌘N` / `Ctrl+Alt+N`. Der Launcher öffnet sich unter der Überschrift **Start Working**. Der Launcher ist das Formular, mit dem Sie einen Tab öffnen.
2. Wählen Sie den Rechner und den Ordner aus und [öffnen Sie den ersten Tab](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-launcher" alt="Der Launcher unter der Überschrift Start Working mit den Schaltflächen für den Rechner, den Ordner und Scratch, einer Nachricht für den Agent und dem Hinweis, dass sich der erste Tab in einem neuen Workspace öffnet" caption="Der erste Tab öffnet sich in einem neuen Workspace." >}}

Der neue Workspace öffnet sich, und die Seitenleiste zeigt seinen Titel. Als Titel verwendet LeapMux die erste dieser Angaben, die vorhanden ist:

1. Der Anfang Ihrer Nachricht an den Agent.
2. Der erste Befehl eines Terminals.
3. Der Branch eines neuen Worktrees.
4. Der Name des Ordners.

Um den Titel zu ändern, doppelklicken Sie darauf. Wenn Sie zu einem anderen Workspace wechseln, bevor Sie den Tab öffnen, erstellt LeapMux keinen Workspace. Den Text, den Sie im Launcher eingegeben haben, behält LeapMux.

Das Menü **`⋯`** neben **Workspaces** bietet weitere Möglichkeiten für den Start:

- **In einem Repository:** Wählen Sie unter **New Workspace In** ein Repository aus. Der Launcher startet dann in diesem Ordner, mit dem [Git-Modus](/docs/workspace/worktrees-and-branches/#the-five-git-modes), den Sie dort zuletzt verwendet haben. Das Menü listet bis zu acht Repositorys auf, die Ihre geöffneten Tabs verwenden.
- **Ohne Projekt:** Wählen Sie **New Scratch Agent** oder **New Scratch Terminal**. Der Launcher verwendet dann einen [Scratch-Ordner](/docs/agents/start-an-agent/#work-without-a-project). Die Schaltfläche mit der Kiste neben **In Progress** bewirkt dasselbe wie **New Scratch Agent**. In einer breiten Seitenleiste, wie auf einem Smartphone, zeigt diese Schaltfläche **+ Scratch**.

{{< screenshot src="workspace-section-menu" alt="Menü des Abschnitts Workspaces mit New Workspace, New Scratch Agent, New Scratch Terminal, vier Repositorys unter New Workspace In, Filter Workspaces, Sort By, Collapse All, Expand All und Locate Active Tab" caption="Das Menü öffnet sich neben Workspaces." >}}

## Sich in der Seitenleiste zurechtfinden {#find-your-way-in-the-sidebar}

Die Seitenleiste zeigt Ihre angehefteten Workspaces unter **Pinned** und die übrigen unter **In Progress**. Unter jedem Workspace gruppiert sie die Tabs nach ihrem Ort:

- Ein **Checkout** ist eine Arbeitskopie eines Repositorys. Seine Zeile zeigt das Repository und den Branch, zum Beispiel `payments-api · main`.
- Ein **Ordner** ohne Git zeigt seinen Pfad.
- Ein **Scratch-Ordner** zeigt `Scratch` und den Namen seines Rechners.
- **Viewers** enthält die Tabs, die zu keinem Ordner gehören, zum Beispiel ein Bild.

Viele Workspaces haben nur einen einzigen Ort. Die Zeile des Workspaces zeigt dann auch den Ort, zum Beispiel `Fix the login · fix-login`, und die Tabs folgen direkt darunter. Wenn der Ort genauso heißt wie der Titel, zeigt die Zeile den Namen nur einmal.

{{< screenshot src="sidebar-workspaces" alt="Linke Seitenleiste mit drei Workspaces, von denen einer mit drei Checkouts und deren Tabs geöffnet ist, dem Abschnitt Archived, zwei Workern und dem Abschnitt Usage" caption="Jeder Workspace listet seine Tabs unter dem Repository und dem Branch auf, die sie verwenden." >}}

Ein Häkchen kennzeichnet den Tab, den Sie gerade ansehen. Die Zahl am Ende einer Workspace-Zeile gibt an, wie viele Tabs darin geöffnet sind.

| Ihr Ziel | Vorgehen |
| --- | --- |
| Zu einem Workspace wechseln | Klicken Sie auf seinen Titel |
| Zu einem Tab in einem beliebigen Workspace wechseln | Klicken Sie auf den Tab |
| Einen Workspace oder einen Tab nach seinem Namen finden | Öffnen Sie die [Befehlspalette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) mit `⇧⌘P` / `Ctrl+Shift+P` |
| Den aktuellen Tab in der Seitenleiste anzeigen | Klicken Sie auf das Fadenkreuz neben **Workspaces** |
| Einen anderen Tab der Tab-Leiste in der Seitenleiste anzeigen | Klicken Sie mit der rechten Maustaste auf den Tab und wählen Sie **Locate in Sidebar** |
| Einen Workspace umbenennen | Doppelklicken Sie auf seinen Titel |
| Einen Workspace oben behalten | Wählen Sie **Pin Workspace** in seinem Menü |
| Das Menü einer Zeile öffnen | Klicken Sie auf **`⋯`** oder klicken Sie mit der rechten Maustaste auf die Zeile |
| Die Workspaces ausblenden, die Sie gerade nicht benötigen | Wählen Sie **Filter Workspaces** im Menü von **Workspaces** und geben Sie einen Teil des Titels ein |
| Die Reihenfolge ändern | Wählen Sie **Sort By** im Menü von **Workspaces** |

Die Liste unter der Überschrift **Workspaces** enthält die [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/), aus allen Workspaces.

Um die Workspaces in eine eigene Reihenfolge zu bringen, lassen Sie **Sort By → Manual** ausgewählt und ziehen Sie die Zeilen an die gewünschte Stelle. Solange ein Filter oder eine andere Sortierung aktiv ist, können Sie keine Zeile an eine andere Stelle ziehen. Ein angehefteter Workspace bleibt über den anderen.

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

## Einen Checkout in einen eigenen Workspace verschieben {#move-a-checkout-to-its-own-workspace}

Geben Sie einem Checkout einen eigenen Workspace, wenn ein Workspace zwei Aufgaben enthält. Öffnen Sie in der Seitenleiste das Menü **`⋯`** des Checkouts und wählen Sie einen dieser Befehle:

- **Move Checkout to New Workspace** verschiebt alle Tabs des Checkouts in einen neuen Workspace und öffnet diesen. Der Titel ist der Name des Branches. Wenn der Checkout auf dem Standard-Branch oder auf keinem Branch steht, ist der Titel der Name des Repository-Ordners.
- **Archive Checkout Tabs…** verschiebt die Tabs ebenfalls und archiviert danach den neuen Workspace. Die Agents und Terminals in diesen Tabs stoppen.

Das Menü enthält diese Befehle nur, wenn der Workspace auch Tabs an einem anderen Ort hat. Wenn LeapMux einen Tab nicht verschieben kann, gibt eine Meldung an, wie viele Tabs nicht verschoben wurden. Der neue Workspace öffnet sich dann, und LeapMux archiviert ihn nicht.

Auf der Befehlszeile verschiebt `leapmux workspace move-checkout <workspace> <path>` die Tabs eines Checkouts. Fügen Sie `--archive` hinzu, um den neuen Workspace zu archivieren.

## Einen Workspace archivieren oder löschen {#archive-or-delete-a-workspace}

Archivieren Sie einen Workspace, wenn Sie seine Chatverläufe behalten möchten. Löschen Sie ihn, wenn Sie die Chatverläufe nicht benötigen.

| | **Archive** (Archivieren) | **Delete** (Löschen) |
| --- | --- | --- |
| Laufende Agents und Terminals | Stoppen | Stoppen |
| Tabs, Chatverläufe und Layout | Bleiben erhalten, schreibgeschützt | Gehen verloren |
| Dateien, Branches und Worktrees | Bleiben auf dem Datenträger | Bleiben auf dem Datenträger, außer einem Scratch-Ordner, den Sie zum Löschen auswählen |
| Wiederherstellung | **Unarchive** | Nicht möglich |

{{< callout type="warning" >}}
Das Löschen eines Workspaces können Sie nicht rückgängig machen.
{{< /callout >}}

1. Öffnen Sie das Menü **`⋯`** des Workspaces.
2. Wählen Sie **Archive** oder **Delete**.
3. Bestätigen Sie den Dialog.

Wenn Sie einen Workspace löschen, der einen [Scratch-Ordner](/docs/agents/start-an-agent/#work-without-a-project) verwendet, enthält der Dialog ein Kontrollkästchen, mit dem Sie auch den Ordner löschen. Das löscht jede Datei in dem Ordner, und Sie können es nicht rückgängig machen. Solange der Rechner offline ist, fehlt das Kontrollkästchen.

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

Den [Ton am Ende eines Durchgangs](/docs/workspace/attention/#hear-when-a-turn-ends) spielt nur das Fenster ab, das Sie zuletzt verwendet haben.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### LeapMux hat den neuen Workspace nicht bestätigt {#leapmux-did-not-confirm-the-new-workspace}

Die Verbindung zum Hub kann abbrechen, während LeapMux einen Workspace erstellt. Der Launcher zeigt dann den Fehler und behält Ihren Text. Starten Sie den Tab noch einmal. Wenn der Workspace bereits vorhanden ist, verwendet LeapMux ihn, sodass Sie keinen zweiten erhalten.

Wenn sich der Workspace ohne Layout öffnet, klicken Sie auf **Retry Load**.

### Eine Zeile zeigt „Locked workspace“ {#a-row-shows-locked-workspace}

Diesem Gerät fehlt der Schlüssel, der den Titel entschlüsselt. Sie können den Workspace trotzdem öffnen und seine Tabs verwenden. Der Abschnitt [Ein Gerät kann die Titel nicht lesen](/docs/preferences/account/#a-device-cannot-read-the-titles) zeigt, wie Sie den Schlüssel erhalten.

### Ein angehefteter Ort zeigt eine Warnung {#a-pinned-location-shows-a-warning}

Zeigen Sie auf die Zeile, um den gespeicherten Pfad und den Grund zu sehen. Verwenden Sie dann das Menü der Zeile.

| Beschriftung | Bedeutung | Was zu tun ist |
| --- | --- | --- |
| **Missing** | Der Ordner befindet sich nicht unter dem gespeicherten Pfad. | Verschieben Sie den Ordner dorthin zurück und wählen Sie **Retry**. |
| **Inaccessible** | LeapMux kann den Ordner nicht lesen. | Korrigieren Sie die Berechtigungen und wählen Sie **Retry**. |
| **Replaced** | Unter dem Pfad liegt ein anderer Ordner oder ein anderes Repository. | Öffnen Sie dort einen Tab, heften Sie die neue Zeile an und heben Sie das Anheften der alten auf. |

Sie können das Anheften einer Zeile auch aufheben, während ihr Rechner offline ist. Wenn ein Workspace die Schaltfläche **Retry Pin Change** zeigt, hat der Hub das letzte Anheften oder Aufheben nicht bestätigt. Klicken Sie auf die Schaltfläche, um die Änderung noch einmal zu senden.

### Ein zweites Gerät zeigt eine Änderung nicht an {#a-second-device-does-not-show-a-change}

1. Prüfen Sie, ob beide Geräte denselben Hub und dasselbe Konto verwenden.
2. Prüfen Sie, ob beide Geräte denselben Workspace zeigen.
3. Laden Sie auf dem Gerät, das den alten Stand zeigt, die Seite neu oder starten Sie dort LeapMux Desktop neu.

## Verwandte Seiten {#related}

- [Tabs](/docs/workspace/tabs/): Schließen und verschieben Sie die Tabs eines Workspaces und öffnen Sie geschlossene Tabs wieder.
- [Worktrees und Branches](/docs/workspace/worktrees-and-branches/): Geben Sie jedem Agent eine eigene Kopie des Repositorys.
- [Workspace- und Tab-Befehle](/docs/reference/commands/workspaces-and-tabs/): Erstellen, archivieren und exportieren Sie Workspaces mit einem Skript.
