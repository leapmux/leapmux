---
title: "Workspaces"
description: "Workspaces erstellen, Tabs in der Seitenleiste finden, Workspaces nach Repository gruppieren, Ordner anheften und mehrere Geräte verwenden."
type: docs
weight: 1
source_blob: 7eee982d8486bbd0aed7d49de821ff8d8370e968
---

Ein **Workspace** enthält die Tabs einer Aufgabe, zum Beispiel einer neuen Funktion oder einer Fehlerbehebung. Seine Tabs können beliebige Ordner auf allen Ihren Rechnern verwenden. Diese Seite zeigt, wie Sie einen Workspace erstellen, wie Sie einen Tab darin finden und wie Sie die Seitenleiste übersichtlich halten.

Sie sehen jeweils nur einen Workspace. Die Agents und Terminals Ihrer anderen Workspaces laufen weiter. Ein Workspace gehört zu Ihrem Konto, und Sie können ihn nicht für eine andere Person freigeben. [Seinen Titel speichern Ihre Rechner](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles), und der Hub kann ihn nicht lesen.

## Einen Workspace erstellen {#create-a-workspace}

Ein Workspace beginnt mit seinem ersten Tab. LeapMux erstellt den Workspace, wenn sich dieser Tab öffnet.

1. Klicken Sie in der linken Seitenleiste neben **Workspaces** auf **New Workspace** (**+**) oder drücken Sie `⌥⌘N` / `Ctrl+Alt+N`. Der Launcher öffnet sich mit einer Begrüßung über dem Formular. Für jeden neuen Entwurf wählt LeapMux die Begrüßung zufällig aus.
2. Wählen Sie den Rechner und den Ordner aus und [öffnen Sie den ersten Tab](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-launcher" alt="Der Launcher mit den Schaltflächen für den Rechner, den Ordner und Scratch, einer Nachricht für den Agent und dem Hinweis, dass sich der erste Tab in einem neuen Workspace öffnet" caption="Der erste Tab öffnet sich in einem neuen Workspace." >}}

Der neue Workspace öffnet sich, und die Seitenleiste zeigt seinen Titel. Als Titel verwendet LeapMux die erste dieser Angaben, die vorhanden ist:

1. Der Anfang Ihrer Nachricht an den Agent.
2. Der erste Befehl eines Terminals.
3. Der Branch eines neuen Worktrees.
4. Der Name des Ordners.

Um den Titel zu ändern, doppelklicken Sie darauf. Dafür muss einer Ihrer Rechner online sein. Wenn Sie zu einem anderen Workspace wechseln, bevor Sie den Tab öffnen, erstellt LeapMux keinen Workspace. Den Text, den Sie im Launcher eingegeben haben, behält LeapMux.

Das Menü **`⋯`** neben **Workspaces** bietet weitere Möglichkeiten für den Start:

- **In einem Repository:** Wählen Sie unter **New Workspace In** ein Repository aus. Der Launcher startet dann in diesem Ordner, mit dem [Git-Modus](/docs/workspace/worktrees-and-branches/#the-five-git-modes), den Sie dort zuletzt verwendet haben. Das Menü listet bis zu acht Repositorys auf, die Ihre geöffneten Tabs verwenden.
- **Ohne Projekt:** Wählen Sie **New Scratch Agent** oder **New Scratch Terminal**. Der Launcher verwendet dann einen [Scratch-Ordner](/docs/agents/start-an-agent/#work-without-a-project). Die Schaltfläche mit dem Kistensymbol neben **Workspaces** hat dieselbe Funktion wie **New Scratch Agent**. In einer breiten Seitenleiste trägt diese Schaltfläche die Beschriftung **Scratch**.
- **Nach Zeitplan oder Prüfung:** Wählen Sie **New Automation…**, um eine [Automatisierung](/docs/automations/) mit eigenem Workspace zu erstellen.

{{< screenshot src="workspace-section-menu" alt="Menü des Abschnitts Workspaces mit New Workspace, New Scratch Agent, New Scratch Terminal, New Automation…, Repositorys unter New Workspace In, Filter Workspaces, Compact Indentation, Sortieroptionen für Workspaces, Checkouts und Ordner sowie Tabs, Collapse All, Expand All, Locate Active Tab und Memory…" caption="Das Menü öffnet sich neben Workspaces." >}}

## Sich in der Seitenleiste zurechtfinden {#find-your-way-in-the-sidebar}

Die Seitenleiste zeigt zuerst die angehefteten Workspaces unter **Pinned**. Eine Linie trennt sie von den übrigen Workspaces. Unter jedem Workspace gruppiert LeapMux die Tabs nach ihrem Ort:

- Ein **Checkout** ist eine Arbeitskopie eines Repositorys. Seine Zeile zeigt das Repository und den Branch, zum Beispiel `payments-api · main`.
- Ein **Ordner** ohne Git zeigt seinen Pfad.
- Ein **Scratch-Ordner** zeigt `Scratch` und den Namen seines Rechners.
- **Viewers** enthält die Tabs, die zu keinem Ordner gehören, zum Beispiel ein Bild.

Viele Workspaces haben nur einen einzigen Ort. Die Zeile des Workspaces zeigt dann auch den Ort, zum Beispiel `Fix the login · fix-login`, und die Tabs folgen direkt darunter. Wenn der Ort genauso heißt wie der Titel, zeigt die Zeile den Namen nur einmal.

{{< screenshot src="sidebar-workspaces" alt="Linke Seitenleiste mit drei Workspaces, von denen einer mit drei Checkouts und deren Tabs geöffnet ist, dem Abschnitt Archived, zwei Workern und dem Abschnitt Usage" caption="Jeder Workspace listet seine Tabs unter dem Repository und dem Branch auf, die sie verwenden." >}}

Ein Häkchen kennzeichnet den Tab, den Sie gerade ansehen. Das Badge rechts in der Workspace-Zeile zeigt die Anzahl der geöffneten Tabs. **No tabs** bedeutet, dass im Workspace noch ein Checkout oder Ordner angeheftet ist. Bei **Empty** ist kein Tab geöffnet und nichts angeheftet.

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
| Die Workspaces ausblenden, die Sie gerade nicht benötigen | Wählen Sie **Filter Workspaces** im Menü von **Workspaces** und geben Sie einen Teil des Titels ein (oder des Repository-Namens, wenn **Group by Repository** aktiviert ist) |
| Die Reihenfolge ändern | Öffnen Sie das Menü neben **Workspaces** und wählen Sie unter **Sort By** eine Ebene aus |
| Mehr Platz für die Titel schaffen | Wählen Sie **Compact Indentation** im Menü von **Workspaces**. Die Einstellung wirkt sich auch auf **Files** aus. |
| Einen abgeschlossenen Workspace aus der Liste nehmen | [Archivieren oder löschen Sie ihn](/docs/workspace/archive-and-delete/) |

Die Liste unter der Überschrift **Workspaces** enthält die [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/), aus allen Workspaces.

### Die Zeilen anordnen {#arrange-the-rows}

Öffnen Sie das Menü **`⋯`** neben **Workspaces** oder **Archived**. Wählen Sie unter **Sort By** eine Ebene aus. Jede Ebene ist zunächst auf **Manual** eingestellt.

| Ebene | Was Sie anordnen können | Weitere Optionen |
| --- | --- | --- |
| **Workspaces** | Workspaces im selben Abschnitt und in derselben Gruppe, mit angehefteten Workspaces zuerst | **Name**, **Recently active**, **Created** |
| **Checkouts and Folders** | Orte im selben Workspace, einschließlich leerer angehefteter Orte | **Checkouts first**, **Name**, **Worker** |
| **Tabs** | Tabs am selben Ort oder unter demselben übergeordneten Tab, mit angehefteten Tabs zuerst | **Title**, **Type**, **Created** |

Wählen Sie zum Beispiel **Title** für **Tabs** und lassen Sie **Checkouts and Folders** auf **Manual**. Ziehen Sie einen Ordner über einen Checkout. Die Tabs des Ordners bewegen sich mit und bleiben alphabetisch sortiert. Die Tabs behalten ihre Kacheln und Ordner.

Ziehen Sie auf einem Touchscreen am Ziehgriff rechts in einer Zeile. Wischen Sie über die Beschriftung, um zu scrollen. Fokussieren Sie mit der Tastatur eine Zeile und drücken Sie `⌥↑` oder `⌥↓` / `Alt+↑` oder `Alt+↓`. Um einen Workspace zu verschieben, leeren Sie zuerst den Filter. Ein Filter hindert Sie nicht daran, in einem sichtbaren Workspace [Tabs anzuordnen](/docs/workspace/tabs/#move-a-tab).

Solange Sie die Orte noch nicht selbst angeordnet haben, listet LeapMux Checkouts vor Ordnern auf. Sobald Sie die Orte angeordnet haben, steht ein neuer Ort am Ende. Ein Branch-Wechsel lässt den Checkout an seiner Stelle. Ein nicht angehefteter Ort verschwindet, wenn der letzte Tab auf oberster Ebene diesen Ort verlässt.

In einem geöffneten archivierten Workspace können Sie die Reihenfolge von Orten und Tabs ändern. Den übergeordneten Tab, die Kachel oder den Workspace eines Tabs können Sie nicht ändern, und Sie können keinen Tab anheften oder sein Anheften aufheben. Beim Anordnen der Zeilen bleiben Agents, Terminals und Automatisierungen gestoppt.

## Die Workspaces nach Repository gruppieren {#group-the-workspaces-by-repository}

Um die Workspaces jedes Repositorys zusammen anzuzeigen, öffnen Sie das Menü **`⋯`** neben **Workspaces** und wählen Sie unter **Sort By** die Option **Workspaces → Group by Repository**.

{{< screenshot src="workspaces-by-repository" alt="Die Seitenleiste mit einer Gruppe für jedes Repository und darunter den Gruppen Several repositories und No repository" caption="Jeder Workspace steht in der Gruppe seines Repositorys." >}}

Zu welcher Gruppe ein Workspace gehört, bestimmen die Ordner seiner Tabs und seine [angehefteten Ordner](#pin-a-repository-or-a-folder). Sie können ihn daher nicht in eine andere Gruppe ziehen. Auf die Repositorys folgen drei weitere Gruppen:

- **Several repositories** (mehrere Repositorys) enthält die Workspaces mit Tabs oder angehefteten Ordnern in mehr als einem Repository.
- **No repository** (kein Repository) enthält die Workspaces, deren Ordner nicht zu einem Git-Repository gehören.
- **Repository not known** (unbekanntes Repository) erscheint nur, solange ein Rechner offline ist, und nur, wenn dieser Browser dessen Ordner noch nie gesehen hat.

Klicken Sie auf die Überschrift einer Gruppe, um die Gruppe zuzuklappen. Angeheftete Workspaces bleiben unter **Pinned**, und das Archiv hat keine Gruppen. `leapmux workspace list --by-repository` gibt dieselben Gruppen aus.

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

## Einen Workspace auf mehreren Geräten verwenden {#use-a-workspace-on-several-devices}

Sie sehen dieselben Workspaces in jedem Browser und jeder LeapMux-Desktop-Instanz, wenn Sie sich dort mit Ihrem Konto beim selben Hub anmelden. Der Hub gibt die manuelle Reihenfolge an alle Ihre Geräte weiter. Auf jedem Gerät gelten für **Workspaces** und **Archived** dieselben drei Sortieroptionen dieses Geräts. Wählen Sie wieder **Manual**, um Änderungen an der Reihenfolge zu sehen, die ein anderes Gerät vorgenommen hat.

| Auf allen Geräten gleich | Auf jedem Gerät getrennt |
| --- | --- |
| Workspaces, ihre Titel und die angehefteten Elemente | Der Workspace, die Kachel und der Tab, die Sie ansehen |
| Tabs, ihre Titel und die manuelle Reihenfolge auf allen drei Ebenen | Text, den Sie eingegeben, aber nicht gesendet haben |
| Kacheln, ihre Größen und schwebende Fenster | [Entwürfe](/docs/workspace/open-a-tab/#drafts) |
| Agents, Terminals und ihre Ausgabe | Die drei Sortieroptionen, die Filter und die Gruppen der Seitenleiste |
| Das [gemeinsame Gedächtnis](/docs/workspace/shared-memory/) | Die Liste der geschlossenen Tabs |

Wie Sie die Workspaces Ihres Computers auf einem Smartphone oder auf einem anderen Computer öffnen, beschreibt die Seite [Ein Smartphone oder einen anderen Computer verwenden](/docs/machines/phone-and-other-devices/).

Den [Ton am Ende eines Durchgangs](/docs/workspace/attention/#hear-when-a-turn-ends) spielt nur das Fenster ab, das Sie zuletzt verwendet haben.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### LeapMux hat den neuen Workspace nicht bestätigt {#leapmux-did-not-confirm-the-new-workspace}

Die Verbindung zum Hub kann abbrechen, während LeapMux einen Workspace erstellt. Der Launcher zeigt dann den Fehler und behält Ihren Text. Starten Sie den Tab noch einmal. Wenn der Workspace bereits vorhanden ist, verwendet LeapMux ihn, sodass Sie keinen zweiten erhalten.

Wenn sich der Workspace ohne Layout öffnet, klicken Sie auf **Retry Load**.

### Ein Workspace hat keinen Titel {#a-workspace-has-no-title}

Die Titel liegen auf Ihren Rechnern. Ein Browser, der einen Titel bereits geladen hat, zeigt ihn auch offline weiter an; andernfalls zeigt die Zeile, wenn kein Rechner online ist, wie viele Tabs jeder Art der Workspace hat, zum Beispiel „2 agents, 1 terminal“. Sie können den Workspace trotzdem öffnen. Starten Sie einen Ihrer Rechner, um die Titel wieder zu sehen.

### Ein angehefteter Ort zeigt eine Warnung {#a-pinned-location-shows-a-warning}

Zeigen Sie auf die Zeile, um den gespeicherten Pfad und den Grund zu sehen. Verwenden Sie dann das Menü der Zeile.

| Beschriftung | Bedeutung | Was zu tun ist |
| --- | --- | --- |
| **Missing** | Der Ordner befindet sich nicht unter dem gespeicherten Pfad. | Verschieben Sie den Ordner dorthin zurück und wählen Sie **Retry**. |
| **Inaccessible** | LeapMux kann den Ordner nicht lesen. | Korrigieren Sie die Berechtigungen und wählen Sie **Retry**. |
| **Replaced** | Unter dem Pfad liegt ein anderer Ordner oder ein anderes Repository. | Öffnen Sie dort einen Tab, heften Sie die neue Zeile an und heben Sie das Anheften der alten auf. |

Wenn der Worker offline ist, steht rechts in der Zeile eines angehefteten Ordners oder Checkouts **Offline**. Sie können das Anheften trotzdem aufheben. Wenn dieses Gerät den Ort bereits identifiziert hat, können Sie ihn zwischen anderen bekannten Orten verschieben. Ein angehefteter Ort, der nur **Pinned location** zeigt, hat keinen Ziehgriff. Starten Sie den Worker, um den Ort zu identifizieren oder dort einen Tab zu öffnen.

Wenn ein Workspace die Schaltfläche **Retry Pin Change** zeigt, hat der Hub das letzte Anheften oder Aufheben nicht bestätigt. Klicken Sie auf die Schaltfläche, um die Änderung noch einmal zu senden.

### Ein zweites Gerät zeigt eine Änderung nicht an {#a-second-device-does-not-show-a-change}

1. Prüfen Sie, ob beide Geräte denselben Hub und dasselbe Konto verwenden.
2. Prüfen Sie, ob beide Geräte denselben Workspace zeigen.
3. Laden Sie auf dem Gerät, das den alten Stand zeigt, die Seite neu oder starten Sie dort LeapMux Desktop neu.

## Verwandte Seiten {#related}

- [Tabs](/docs/workspace/tabs/): Schließen und verschieben Sie Tabs, öffnen Sie geschlossene Tabs wieder oder geben Sie einem Checkout einen eigenen Workspace.
- [Einen Workspace archivieren oder löschen](/docs/workspace/archive-and-delete/): Räumen Sie alte Workspaces auf.
- [Worktrees und Branches](/docs/workspace/worktrees-and-branches/): Geben Sie jedem Agent eine eigene Kopie des Repositorys.
- [Workspace- und Tab-Befehle](/docs/reference/commands/workspaces-and-tabs/): Nutzen Sie ein Skript, um Workspaces zu erstellen, aufzulisten und zu archivieren.
