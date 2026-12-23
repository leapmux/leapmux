---
title: "Tiles und schwebende Fenster"
description: "Agent, Diff und Terminal nebeneinander: Teilen Sie eine Tile, erstellen Sie ein Raster, lassen Sie einen Tab schweben und blenden Sie die Seitenleisten aus."
type: docs
weight: 4
source_blob: 48444649fb6dd794c9eb95fa7185fb251807c59f
---

Eine Tile ist ein Bereich des Fensters mit eigener Tab-Leiste und zeigt immer nur einen Tab. Diese Seite zeigt, wie Sie das Fenster in mehrere Tiles aufteilen und wie Sie einen Tab darüber schweben lassen, sodass Sie mehrere Tabs gleichzeitig sehen.

LeapMux speichert das Layout jedes Workspaces. Es zeigt dasselbe Layout auf [allen Ihren Geräten](/docs/workspace/workspaces/#use-a-workspace-on-several-devices), außer auf einem Smartphone, das immer nur eine Tile zeigt.

{{< screenshot src="tabs-tiling-layout" alt="Ein Workspace mit drei Tiles: links ein Coding-Agent, oben rechts ein Datei-Diff und unten rechts ein Terminal" caption="Drei Tiles zeigen einen Agent, den Diff seiner Änderung und ein Terminal." >}}

## Zwei Tabs nebeneinander anordnen {#put-two-tabs-side-by-side}

1. Klicken Sie am rechten Ende der Tab-Leiste auf **Split Vertically**. Rechts öffnet sich eine neue Tile mit dem Text „No tabs in this tile.“ (Keine Tabs in dieser Tile.)
2. Ziehen Sie einen Tab auf die Tab-Leiste der neuen Tile. Um dort stattdessen einen neuen Tab zu öffnen, klicken Sie auf die Tile. Die Tile zeigt dann den Launcher, also das Formular, das einen Tab öffnet.

Der Name einer Teilung beschreibt die Trennlinie:

| Schaltfläche | Ergebnis | Tastenkürzel |
| --- | --- | --- |
| **Split Vertically** | Zwei Tiles nebeneinander | `⇧⌘\` / `Ctrl+Shift+\` |
| **Split Horizontally** | Zwei Tiles übereinander | `⌘\` / `Ctrl+\` |

Die Tabs der alten Tile bleiben in der linken oder der oberen Tile. Sie können eine Tile weiter teilen, bis zu drei Ebenen tief. Danach hat die Tile keine Schaltflächen zum Teilen mehr. Für ein schwebendes Fenster gilt diese Grenze nicht.

{{< video-clip src="tiling-floating-layout" alt="Animierte Vorführung: Eine Tile wird erst vertikal und dann horizontal geteilt, Datei-Tabs werden in die neuen Tiles gezogen, der Agent-Tab wird in ein schwebendes Fenster ausgelagert, das Fenster wird nach unten rechts verschoben und durchscheinend gemacht, der Tab wird durch Ziehen wieder angedockt, und die Tests laufen im Quake-Terminal" caption="Teilen Sie die Tiles, verschieben Sie Tabs hinein und lassen Sie den Agent darüber schweben." >}}

Eine Tile, die weniger als 172 Pixel breit ist, hat anstelle der anderen Schaltflächen nur die Schaltfläche **`…`**. Ihr Menü öffnet einen neuen Tab, teilt oder schließt die Tile und enthält **Make a 2×2 Grid**. Einen Befehl, um einen Tab in ein schwebendes Fenster auszulagern, enthält es nicht. Drücken Sie dafür `⇧⌘O` / `Ctrl+Shift+O`.

## Die Größe einer Tile ändern {#change-the-size-of-a-tile}

Ziehen Sie an der Trennlinie zwischen zwei Tiles. Eine Tile behält mindestens 5 % des Platzes, den sie sich mit ihren Nachbarn teilt.

## Ein Raster erstellen {#make-a-grid}

Ein Raster teilt eine Tile in einem Schritt in Zeilen und Spalten auf.

1. Klicken Sie am rechten Ende der Tab-Leiste auf **Make Grid**.
2. Klicken Sie auf die Zelle, die der gewünschten Größe entspricht, zum Beispiel 2 × 2. Für ein größeres Raster geben Sie die Anzahl der Zeilen und Spalten ein, jeweils bis zu 20, und klicken Sie auf **Create**.

{{< screenshot src="tile-grid-popover" alt="Rasterauswahl mit 6 mal 9 Zellen, von denen 3 mal 4 markiert sind, und zwei Felder für Zeilen und Spalten mit einer Schaltfläche Create" caption="Wählen Sie die Größe mit der Maus aus oder geben Sie die Zeilen und Spalten ein." >}}

Die Tabs der alten Tile werden in die Zelle oben links verschoben. Die anderen Zellen sind leer.

## Eine Tile schließen {#close-a-tile}

1. Klicken Sie am rechten Ende der Tab-Leiste auf **Close Tile**. Ein Raster hat eine einzige Schaltfläche **Close Grid** in seiner Zelle oben rechts. Die Schaltfläche schließt das gesamte Raster.
2. Wenn die Tile Tabs enthält, öffnet sich der Dialog **Close Tabs**. Wählen Sie, was mit den Tabs geschieht:
   - **Move Tabs** behält die Tabs. Die Tabs werden in die benachbarte Tile verschoben oder in die eine Tile, die das Raster ersetzt.
   - **Close N Tabs** schließt die Tabs. Dadurch stoppen ihre Agents und Shells.

Die letzte Tile eines Workspaces können Sie nicht schließen.

## Einen Tab über den Tiles schweben lassen {#float-a-tab-above-the-tiles}

Ein schwebendes Fenster zeigt einen Tab über den Tiles, innerhalb des LeapMux-Fensters.

{{< screenshot src="floating-window" alt="Ein Workspace mit drei Tiles und einem transparenten schwebenden Terminal-Fenster über der unteren rechten Ecke" caption="Ein Terminal schwebt über den Tiles. Sie können den Text dahinter lesen." >}}

1. Wählen Sie den Tab aus.
2. Klicken Sie am rechten Ende der Tab-Leiste auf **Pop Out to Floating Window** oder drücken Sie `⇧⌘O` / `Ctrl+Shift+O`.

Um den Tab zurückzuholen, klicken Sie auf **Pop In to Main Window** oder drücken Sie dieselben Tasten noch einmal, während das schwebende Fenster den Fokus hat.

| Ihr Ziel | Vorgehen |
| --- | --- |
| Das Fenster verschieben | Ziehen Sie es an der Titelleiste. Das Fenster rastet an einem nahen Rand ein. |
| Seine Größe ändern | Ziehen Sie an einem Rand oder einer Ecke |
| Das Fenster transparent machen | Drehen Sie das Mausrad über seiner Titelleiste. Die Deckkraft lässt sich auf bis zu 20 % verringern. |
| Mehrere Tabs darin zeigen | Ziehen Sie Tabs auf seine Tab-Leiste oder teilen Sie es |
| Das Fenster schließen | Klicken Sie in seiner Titelleiste auf **×**. Wenn es Tabs enthält, wählen Sie zwischen **Move Tabs** und **Close N Tabs**. |

Wenn Sie den letzten Tab aus einem schwebenden Fenster verschieben, schließt sich das Fenster.

## Den Launcher in einer kleinen Tile verwenden {#use-the-launcher-in-a-small-tile}

Eine leere Tile zeigt den Launcher, wenn Sie auf die Tile klicken. Eine kleine Tile hat keinen Platz für das Formular und zeigt daher nur die Schaltflächen **Agent**, **Terminal** und **Browser**. Eine sehr kleine Tile oder eine Tile, deren Formular Sie bereits teilweise ausgefüllt haben, zeigt nur eine Schaltfläche: **New Tab** oder **Resume Draft**. Klicken Sie auf eine Schaltfläche, und LeapMux öffnet das Formular über allen Tiles. Drücken Sie `Esc` oder klicken Sie auf **Exit Full View**, um zur Tile zurückzukehren.

Um das große Formular in einer beliebigen Tile zu verwenden, drücken Sie `⇧⌘F` / `Ctrl+Shift+F`.

## Die Seitenleisten ein- oder ausblenden {#show-or-hide-the-sidebars}

Die linke Seitenleiste enthält Ihre Workspaces und Ihre Worker. Die rechte Seitenleiste enthält die Dateien, die Artifacts und die Hintergrundaufgaben des aktuellen Tabs.

- **Ein- oder ausblenden:** Drücken Sie `⇧⌘[` / `Ctrl+Shift+[` für die linke Seitenleiste und `⇧⌘]` / `Ctrl+Shift+]` für die rechte. Die beiden Schaltflächen für die Seitenleisten in der Titelleiste haben dieselbe Wirkung.
- **Die Breite ändern:** Ziehen Sie am Rand der Seitenleiste.

LeapMux blendet die Seitenleisten auch aus, wenn sie mehr als die Hälfte des Fensters benötigen. Die Seitenleisten erscheinen wieder, sobald das Fenster breit genug ist.

## Das Layout auf einem Smartphone {#layout-on-a-phone}

Ein Fenster, das weniger als 768 Pixel breit ist, zeigt immer nur eine Tile. Es hat keine Teilungen, keine Raster und keine schwebenden Fenster. Das Layout des Workspaces ändert sich nicht. Ein größeres Fenster zeigt daher weiterhin alle Tiles.

Wischen Sie nach rechts, um die linke Seitenleiste zu öffnen, und nach links, um die rechte zu öffnen. Siehe [Ein Smartphone oder einen anderen Computer verwenden](/docs/machines/phone-and-other-devices/).

{{< video-clip src="phone-agent" alt="Animierte Vorführung von LeapMux im Browser eines Smartphones: Ein Agent fragt, welche Jitter-Strategie er verwenden soll, der Benutzer antwortet mit zwei Fingertipps, und der Agent bearbeitet den Code, baut das Modul und beendet seine Antwort mit einem Diagramm des Backoffs" caption="Auf einem Smartphone antworten Sie einem Agent mit zwei Fingertipps." >}}

## Verwandte Seiten {#related}

- [Tabs](/docs/workspace/tabs/): Verschieben und schließen Sie Tabs und öffnen Sie geschlossene Tabs wieder.
- [Terminals](/docs/workspace/terminals/#quake-terminal): Zeigen Sie mit einem Tastenkürzel eine Shell über Ihren Tiles an.
- [Layout-Befehle](/docs/reference/commands/layout-and-windows/): Teilen Sie Tiles und verschieben Sie Fenster mit einem Skript.
