---
title: "Einen Tab öffnen"
description: "Öffnen Sie einen Agent, ein Terminal oder eine Webseite in einem neuen Tab: Launcher verwenden, Ordner wählen, Tabs unterordnen und Entwürfe wiederfinden."
type: docs
weight: 2
source_blob: fcc2025d52131ba8e489304317a1402f22fd2257
---

Ein neuer Agent, ein neues Terminal oder eine neue Webseite startet in einem eigenen Tab. Diese Seite zeigt, wie Sie einen Tab öffnen, in welchem Ordner er startet und wie Sie einen Hilfs-Tab unter seinem übergeordneten Tab einordnen.

Wie Sie einen geöffneten Tab schließen, wieder öffnen oder verschieben, beschreibt die Seite [Tabs](/docs/workspace/tabs/).

## Den Launcher verwenden {#use-the-launcher}

1. Klicken Sie in der Tab-Leiste einer Kachel auf **New Agent**, **New Terminal**, **New Browser** oder **New Computer**. Der **Launcher** öffnet sich in der Kachel. Der Launcher ist das Formular, mit dem Sie einen Tab starten.
2. Füllen Sie das Formular aus.
3. Klicken Sie auf die Schaltfläche des Formulars, zum Beispiel **Open Terminal**. Der neue Tab ersetzt das Formular.

In der manuellen Reihenfolge folgt ein neuer Tab direkt auf den Tab, aus dem Sie ihn geöffnet haben, wenn beide nicht angeheftet sind und zur selben Liste gehören. Andernfalls steht er am Ende seiner Liste. Eine [automatische Sortierung](/docs/workspace/workspaces/#arrange-the-rows) kann ihn an einer anderen Stelle einordnen.

Eine schmale Kachel und ein Smartphone haben anstelle der vier Schaltflächen eine einzige Schaltfläche **+**. Klicken Sie darauf und wählen Sie im Launcher **Agent**, **Terminal**, **Browser** oder **Computer**.

{{< screenshot src="tab-bar-more-menu" alt="Schmale Kachel mit einer Schaltfläche + und einem geöffneten Menü, das Agents, Terminals mit drei Shells, Browser, Side Chats, Reopen Closed Tab und zwei Optionen unter Advanced auflistet" caption="Eine schmale Kachel zeigt die Schaltfläche + und das geöffnete Pfeilmenü." >}}

Der Pfeil neben den Schaltflächen öffnet ein Menü. Wenn Sie dort einen Agent oder eine Shell auswählen, startet der Agent oder die Shell sofort im Ordner des aktuellen Tabs.

Das Tastenkürzel für einen Agent ist `⌘N` / `Ctrl+N` und für ein Terminal `⌘T` / `Ctrl+T`. Verwenden Sie in einem Webbrowser die Schaltflächen, weil die meisten Browser [diese Tastenkürzel selbst verwenden](/docs/preferences/keyboard-shortcuts/#keys-that-a-web-browser-keeps-for-itself).

Um einen Tab zu öffnen, der einem vorhandenen gleicht, klicken Sie mit der rechten Maustaste auf diesen Tab und wählen Sie **New Tab with Same Settings**:

- Bei einem Agent startet LeapMux eine neue Unterhaltung mit demselben Agent, Ordner, Modell, Denkaufwand und denselben Berechtigungen. Um auch die Unterhaltung zu behalten, verwenden Sie [**Fork Agent…**](/docs/agents/restart-and-fork/).
- Bei einem Terminal startet LeapMux dieselbe Shell im selben Ordner. Den ersten Befehl führt es nicht noch einmal aus.

### Der Ordner eines neuen Tabs {#the-folder-of-a-new-tab}

Die Stelle, an der Sie einen Tab öffnen, bestimmt seinen Rechner und seinen Ordner:

| Wo Sie den Tab öffnen | Wo er startet |
| --- | --- |
| In der Tab-Leiste oder mit einem Tastenkürzel wie `⌘N` / `Ctrl+N` | Im Ordner des aktuellen Tabs dieser Kachel |
| Im Menü eines Tabs | Im Ordner dieses Tabs |
| Im Menü eines Checkouts in der linken Seitenleiste | Im obersten Ordner des Checkouts |
| Im Menü eines Ordners | In diesem Ordner |
| In einer leeren Kachel oder in einem Tab ohne Ordner wie **Usage** | In dem Ordner, den Sie auf diesem Rechner zuletzt im Launcher ausgewählt haben |

Ein Terminal aus dem Menü eines Ordners startet seine Shell in diesem Ordner. Der Tab selbst behält aber den Ordner des Tabs, aus dem Sie ihn geöffnet haben. Wenn Sie in diesem Terminal-Tab **New Agent** verwenden, startet der Agent daher im Ordner des Tabs und nicht im Ordner der Shell.

Der Launcher zeigt den Ordner an, sodass Sie vor dem Start einen anderen auswählen können. Wenn der aktuelle Tab in einem Worktree liegt, startet der neue Tab mit **Use Current State** im selben Worktree.

Wenn der Ordner des aktuellen Tabs nicht mehr vorhanden ist, zeigt der Launcher den Ordner, den Sie auf diesem Rechner zuletzt ausgewählt haben. Wenn der Rechner offline ist, wählt der Launcher einen Rechner aus, der online ist, und zeigt den Ordner, den Sie dort zuletzt ausgewählt haben. Wenn Sie noch keinen Ordner ausgewählt haben, zeigt er Ihr Home-Verzeichnis.

LeapMux merkt sich einen Ordner nur, wenn Sie ihn im Launcher auswählen. Ein Tab, der im Ordner eines anderen Tabs startet, ändert daran nichts.

## Einen untergeordneten Tab öffnen {#open-a-child-tab}

Ein untergeordneter Tab ist ein Tab, den die Seitenleiste unter seinem übergeordneten Tab zeigt. Verwenden Sie ihn für einen Helfer bei einer längeren Aufgabe, zum Beispiel für einen Reviewer oder einen Testlauf. Ein untergeordneter Tab kann einen anderen Rechner, ein anderes Repository oder einen anderen Branch verwenden als sein übergeordneter Tab.

1. Klicken Sie mit der rechten Maustaste auf den Tab eines Agents oder eines Terminals. Halten Sie den Tab auf einem Touchscreen gedrückt.
2. Wählen Sie **New Child Tab…**.
3. Wählen Sie im Launcher **Agent**, **Terminal** oder **File** und öffnen Sie den Tab.

Um die Gruppe eines geöffneten Tabs zu ändern, verwenden Sie dasselbe Menü:

- **Make Child Tab…** ordnet den Tab einem anderen Tab unter. Sie können die Zeile in der Seitenleiste auch auf die Mitte eines Agents oder Terminals ziehen. Ziehen Sie die Zeile an den oberen oder unteren Rand, um [die Reihenfolge zu ändern](/docs/workspace/tabs/#move-a-tab).
- **Change Tab Parent…** wählt einen anderen übergeordneten Tab aus.
- **Move to Top Level** löst den Tab von seinem übergeordneten Tab.

Nur ein Agent oder ein Terminal kann ein übergeordneter Tab sein. Ein untergeordneter Tab, den Sie in der App öffnen, verwendet den Benachrichtigungsmodus **Normal**. Ein untergeordneter Tab, den ein Agent oder ein Skript mit `--child` oder `--parent` öffnet, startet im Modus **Delegated to Parent**, sodass der übergeordnete Tab die Meldungen des untergeordneten Tabs behandelt, bis Sie übernehmen oder der übergeordnete Tab stoppt (siehe [Tabs](/docs/workspace/tabs/#tab-notifications)). Wenn Sie einen untergeordneten Tab auf die oberste Ebene oder ohne seinen übergeordneten Tab in einen anderen Workspace verschieben, wechselt ein delegierter Tab zurück zu **Normal**.

Wenn Sie einen übergeordneten Tab schließen, schließt LeapMux auch alle seine untergeordneten Tabs. Der Dialog **Close Tabs** listet sie vorher auf, zusammen mit der Arbeit, die dadurch gestoppt wird. Um einen untergeordneten Tab geöffnet zu lassen, verschieben Sie ihn auf die oberste Ebene, bevor Sie den übergeordneten Tab schließen.

## Entwürfe {#drafts}

Ein Entwurf ist ein Tab, den Sie noch nicht gestartet haben. Wenn Sie im Launcher etwas eingeben und zu einem anderen Tab wechseln, behält LeapMux den Entwurf in der Tab-Leiste. Ein Punkt kennzeichnet einen Entwurf mit Änderungen.

- Entwürfe bleiben bis zu 30 Tage in diesem Browser erhalten, auch nach einem Neuladen. Andere Geräte zeigen sie nicht an.
- Eine Datei, die Sie an einen Entwurf angehängt haben, bleibt nach einem Neuladen nicht erhalten.
- Wenn Sie etwas für einen Agent eingegeben haben und dann ein Terminal öffnen, behält LeapMux den nicht verwendeten Text als geschlossenen Entwurf. Klicken Sie in der Meldung auf **Restore** oder verwenden Sie [**Reopen Closed Tab**](/docs/workspace/tabs/#reopen-a-closed-tab).
- `Esc` schließt den Entwurf. **Undo** und **Reopen Closed Tab** holen einen Entwurf mit Änderungen zurück.

Wenn Sie eine Kachel mit bearbeiteten Entwürfen schließen, fragt LeapMux, was mit ihnen geschehen soll. Wählen Sie **Move Drafts to Surviving Tile**, um sie zu behalten.

Sie können weiterschreiben, während der Hub eine Änderung am Layout prüft. Nur ein Start, der die neue Kachel benötigt, wartet auf die Bestätigung. In einer anderen, unveränderten Kachel können Sie einen Tab öffnen.

Wenn der Hub die Änderung ablehnt, kehrt der Entwurf mit Ihren Änderungen in seine ursprüngliche Kachel zurück. Wenn LeapMux nicht bestätigen kann, wo der Tab geöffnet werden soll, prüfen Sie die Kachel, bevor Sie auf **Use This Tile** klicken und den Tab starten.

## Wenn LeapMux nicht bestätigt hat, dass ein Tab geöffnet wurde {#if-leapmux-did-not-confirm-that-a-tab-opened}

Die Verbindung kann abbrechen, während ein Tab geöffnet wird. Der Agent oder die Shell kann dann laufen, obwohl Sie keinen Tab sehen. Starten Sie den Agent oder die Shell daher nicht ein zweites Mal. Öffnen Sie den Launcher, suchen Sie **Pending launches** und klicken Sie auf **Retry Same Launch**. LeapMux fragt das Ergebnis des ersten Starts ab und sendet Ihre Nachricht oder Ihren Befehl nicht noch einmal.

## Verwandte Seiten {#related}

- [Einen Agent starten](/docs/agents/start-an-agent/): die Felder des Launchers für einen Agent.
- [Tabs](/docs/workspace/tabs/): Wechseln Sie zwischen Tabs, schließen oder verschieben Sie einen Tab oder öffnen Sie ihn wieder.
- [Workspace- und Tab-Befehle](/docs/reference/commands/workspaces-and-tabs/): Öffnen Sie einen Tab mit einem Skript.
