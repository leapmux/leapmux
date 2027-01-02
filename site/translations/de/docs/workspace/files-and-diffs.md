---
title: "Dateien und Diffs"
description: "Sehen Sie Änderungen eines Agents, vergleichen Sie Dateiversionen, senden Sie ihm Zeilen mit Kommentar und öffnen Sie Markdown, Bilder und HTML als Vorschau."
type: docs
weight: 8
source_blob: f13d0de58103e759800523c9cee9936c7da5a5c7
---

Der Abschnitt **Files** der rechten Seitenleiste zeigt den Ordner des aktiven Tabs auf dem Rechner, auf dem dieser Tab läuft. Verwenden Sie ihn, um zu sehen, was ein Agent geändert hat, um eine Datei zu lesen und um dem Agent Zeilen mit einem Kommentar zurückzusenden.

Sie können hier keine Datei bearbeiten. Bitten Sie einen Agent darum oder verwenden Sie einen Editor in einem [Terminal-Tab](/docs/workspace/terminals/).

## Sehen, was ein Agent geändert hat {#see-what-an-agent-changed}

1. Wählen Sie den Tab des Agents aus. **Files** zeigt dann den Ordner dieses Agents.
2. Wählen Sie oben im Abschnitt **Changes**. Die Liste zeigt jede Datei, die vom letzten Commit abweicht, und jede neue Datei.
3. Klicken Sie auf eine Datei. Sie öffnet sich in einem Tab als Diff zwischen dem letzten Commit (`HEAD`) und der Datei auf dem Datenträger.
4. Klicken Sie auf **Split**, um die beiden Versionen nebeneinander zu sehen, oder auf **Unified**, um sie in einer Spalte zu sehen. **Preferences → Appearance → Diff view** legt das Layout der nächsten Diffs fest, die Sie öffnen.

{{< screenshot src="file-browser-diff" alt="Der Abschnitt Files mit dem Filter Changes, der drei geänderte Dateien mit der Anzahl der hinzugefügten und gelöschten Zeilen auflistet. Daneben ist ein Diff von backoff.go geöffnet." caption="Der Filter Changes listet die Dateien auf, die vom letzten Commit abweichen. Ein Klick öffnet den Diff." >}}

Der Diff folgt der Datei: Wenn der Agent die Datei noch einmal ändert, zeigt der geöffnete Tab die neue Version.

Wie Sie eine Änderung von Anfang bis Ende prüfen, einschließlich des Commits, beschreibt die Seite [Eine Änderung prüfen und Kommentare senden](/docs/guides/review-a-change/).

### Gestagte und nicht gestagte Änderungen {#staged-and-unstaged-changes}

Der Filter, den Sie oben im Abschnitt auswählen, legt fest, was ein Klick öffnet. **Branch** und **Changes** zeigen die aktuelle Anzahl der Dateien:

| Filter | Dateien in der Liste | Ein Klick öffnet |
| --- | --- | --- |
| **All** | Jede Datei | Die Datei, wie sie auf dem Datenträger vorliegt |
| **Branch** | Dateien, die vom Basis-Branch abweichen: Commits, nicht committete Änderungen und neue Dateien | Die Ausgangsversion des Branches im Vergleich mit der Datei auf dem Datenträger |
| **Changes** | Dateien mit nicht committeten Änderungen und neue Dateien | `HEAD` im Vergleich mit der Datei auf dem Datenträger |

Wenn das Repository gestagte Änderungen enthält, zeigt **Changes** unter der Filterleiste die Schaltflächen **All**, **Staged** und **Unstaged**. **Staged** zeigt nur gestagte Dateien und öffnet `HEAD` im Vergleich mit der gestagten Kopie; **Unstaged** zeigt nur nicht gestagte Dateien und öffnet `HEAD` im Vergleich mit der Datei auf dem Datenträger.

Im Tab zeigt **Base** die Ausgangsversion des Branches, **HEAD** die zuletzt committete Version und **Working** die Datei auf dem Datenträger.

Wenn eine Datei sowohl gestagte als auch nicht gestagte Änderungen enthält, erscheinen zwei weitere Schaltflächen. **vs Working** vergleicht `HEAD` mit der Datei auf dem Datenträger. **vs Staged** vergleicht `HEAD` mit der gestagten Kopie, also mit dem Inhalt des nächsten Commits.

{{< screenshot src="file-browser-split-diff" alt="Ein Diff in der Ansicht Split. Die Symbolleiste darüber zeigt Base, HEAD, Working, Unified, Split, vs Working, vs Staged und Mark Viewed." caption="Mit den Schaltflächen über einer Datei wählen Sie die Version, das Layout und den Vergleich aus." >}}

### Alles, was ein Branch ändert {#everything-that-a-branch-changes}

Wählen Sie **Branch**, wenn ein Agent seine Arbeit committet. Der Text über der Liste zeigt die Anzahl der Dateien und den Basis-Branch, zum Beispiel **4 changed since main**. Klicken Sie darauf, um [einen anderen Basis-Branch zu wählen](/docs/guides/review-a-change/#choose-the-base-branch).

- **Mark Viewed** (als angesehen markieren) über einem Diff markiert eine Datei, die Sie gelesen haben. Die Markierung gilt für den Inhalt, den die Datei jetzt hat. Nach der nächsten Änderung zeigt der Tab der Datei **Changed since last review**, und **Since Last Review** zeigt nur diese Änderung.
- Sowohl **Branch** als auch **Changes** starten in **Tree View** und teilen sich den Umschalter zwischen **Tree View** und **Flat List**. In **Branch** sortiert **Sort By → Review Risk** Dateien für eine Prüfung: zuerst Datenbankschemas und API-Definitionen, dann Build- und Lock-Dateien, danach Quellcode, Tests und Dokumente.
- Mit **Comment** in der Symbolleiste einer Auswahl schreiben Sie einen Kommentarentwurf in Markdown mit optionalen Dateianhängen für Diffs (auch über gelöschte und hinzugefügte Zeilen zusammen), Quelldateien, gerendertes Markdown, HTML-Vorschauen, Artefakte, Chat-Nachrichten oder Terminalausgaben. Kommentare in Code und Diffs erscheinen inline unter den kommentierten Zeilen; Kommentare in gerendertem Text, Artefakten und Chat-Nachrichten erscheinen als Hervorhebung mit einer Markierung. Ein Kommentar zu einer Terminalausgabe erscheint nur in **Drafts**. Öffnen Sie **Drafts** in der Titelleiste oder unter einer Datei, um Ihre Entwürfe zu filtern, anzuspringen, zu bearbeiten oder an einen ausgewählten Agent zu senden. Ein Kommentar zu Zeilen erscheint in jeder Ansicht, die die Version dieser Zeilen enthält. Ein Kommentar zu einer hinzugefügten Zeile in einem Diff mit der Datei auf dem Datenträger erscheint zum Beispiel auch in **Working**. Der Editor eines Kommentars, den Sie nicht gespeichert haben, folgt derselben Regel und behält seinen Text. Wenn die Zeilen eines Kommentars den Text, den Sie kommentiert haben, nicht mehr enthalten, zum Beispiel nach einer Änderung durch den Agent, bleibt der Kommentar an seiner Zeile und zeigt **Anchor moved** und den kommentierten Text. Solange die Datei geöffnet ist, zeigt **Drafts** dasselbe Badge. Wenn eine Ansicht einen Kommentar nicht zeigen kann, nennt die Leiste unter der Datei den Grund: **1 comment in another version**, **1 comment on a line not shown here** oder **1 comment past the shown part**. Ein nicht gespeicherter Kommentar erscheint dort als **1 unsaved comment**. Klicken Sie dort auf **Show**, um zum Kommentar zu gelangen.

Ihre Markierungen als angesehen gehören zum Branch, während Ihre Kommentarentwürfe im gesamten Workspace tabübergreifend erhalten bleiben – auch für Ordner außerhalb von Git und Checkouts ohne Branch (detached HEAD). Sie sehen beides auf jedem Gerät, und `leapmux git review` verwendet dieselben Branch-Kommentare und Markierungen. Eine Änderung auf einem anderen Gerät oder auf der Befehlszeile erscheint sofort. Das Markieren einer Datei als angesehen setzt weiterhin einen ausgecheckten Branch voraus, sodass **Mark Viewed** bei einem detached HEAD deaktiviert ist.

{{< screenshot src="branch-review-comments" alt="Der Abschnitt Files mit dem Filter Branch, der 3 changed since main und 1 of 3 viewed anzeigt, neben einem Diff von backoff.go mit Mark Viewed, einem Kommentarentwurf zu den Zeilen 18–19 und der Schaltfläche Send 2 Comments." caption="Der Filter Branch listet jede auf dem Branch geänderte Datei auf, verfolgt Viewed-Markierungen und sammelt Kommentarentwürfe zum gemeinsamen Senden." >}}

## Zeilen an einen Agent senden {#send-lines-to-an-agent}

1. Ziehen Sie über die Zeilennummern einer Datei oder eines Diffs nach unten, um ganze Zeilen zu markieren. Sie können auch einen Teil des Textes markieren.
2. Klicken Sie in der kleinen Symbolleiste, die erscheint, auf **Quote**. Zeigen Sie zuerst auf die Schaltfläche, um zu sehen, welcher Agent die Zeilen erhält.
3. Der Composer, das Nachrichtenfeld unter dem Chat, enthält nun den Pfad, die Zeilennummern und die Zeilen. Schreiben Sie Ihren Kommentar darunter und senden Sie die Nachricht.

LeapMux wählt einen Agent, der auf Ihrem Bildschirm zu sehen ist und im selben Checkout arbeitet, also in derselben Kopie des Repositorys. Gibt es keinen solchen Agent, wählt es den Agent, den Sie zuletzt verwendet haben.

**Paste into Chat** in derselben Symbolleiste fügt denselben Text ohne Zitatzeichen ein. **Copy** kopiert ihn in Ihre Zwischenablage.

Um eine Frage zu den Zeilen zu stellen, ohne dem Agent eine Nachricht zu senden, klicken Sie auf **Ask in Side Chat…**. Der [Nebenchat](/docs/agents/side-chats/) öffnet sich unter den Zeilen.

{{< screenshot src="side-chat-inline" alt="Ein Diff einer Go-Datei mit einem Nebenchat unter zwei hinzugefügten Zeilen. Er zeigt zwei Fragen mit ihren Antworten und das Feld für eine Folgefrage." >}}

Um auf eine ganze Datei zu verweisen, öffnen Sie ihr Menü **`⋯`** und wählen Sie **Mention in Chat**. Dadurch wird der Pfad in Ihre Nachricht eingefügt, zum Beispiel `@src/app.ts`.

## Eine Datei finden {#find-a-file}

Tippen Sie in das Suchfeld über der Dateiliste, um in **All**, **Branch** oder **Changes** nach Dateiname oder Pfad zu filtern. In **All** findet die Suche auch passende Dateien in nicht geöffneten Ordnern; mit `Escape` leeren Sie den Filter.

LeapMux liest den Ordner jedes Mal neu ein, wenn ein Agent einen Durchgang beendet. Um ihn zu einem anderen Zeitpunkt neu einzulesen, klicken Sie auf **Refresh** (`⌘R` / `Ctrl+R`).

Alles Weitere erledigen die Symbole in der Kopfzeile des Abschnitts:

- **Locate Active File** zeigt die Datei des aktiven Tabs im Baum.
- **Collapse All** schließt alle Ordner.
- **Hide Hidden Files** und **Show Hidden Files** (`⇧⌘H` / `Ctrl+Shift+H`) blenden Dateien wie `.env` aus und ein. Standardmäßig zeigt LeapMux sie an.
- **Sort By** sortiert die Dateien nach Name, Änderungsdatum, Größe, Typ oder (in **Branch**) **Review Risk**.
- **Tree View** und **Flat List** wechseln die Ansicht von **Branch** und **Changes** und merken sich Ihre Auswahl für beide Tabs.

Ein Agent kann [mehr als einen Ordner](/docs/agents/start-an-agent/) haben. In diesem Fall wählen Sie in einem Menü über dem Baum den Ordner aus, den **Files** zeigt.

Die Farbe eines Symbols zeigt den Status einer Datei. Grün steht für eine neue oder gestagte Datei, Gelb für eine geänderte Datei und Rot für einen Merge-Konflikt. Die Zahlen neben einem Namen zählen die Änderungen: `+16 -9 *1` bedeutet 16 hinzugefügte Zeilen, 9 gelöschte Zeilen und 1 neue Datei.

Ein Ordner mit mehr als 256 Einträgen zeigt die ersten 256 in alphabetischer Reihenfolge.

### Aktionen für eine Datei oder einen Ordner {#actions-on-a-file-or-a-folder}

Das Menü **`⋯`** einer Zeile enthält diese Aktionen:

- **Mention in Chat** fügt den Pfad in Ihre Nachricht an einen Agent ein.
- **Open as Child Tab…** öffnet die Datei in der Seitenleiste unter einem anderen Tab.
- **Open a Terminal Tab Here** startet eine Shell in dem Ordner.
- **Copy Path** und **Copy Relative Path** kopieren den Pfad.
- **Download** speichert die Datei auf Ihrem Gerät. LeapMux Desktop hat stattdessen **Save As…** und **Save to Downloads**.

{{< screenshot src="file-context-menu" alt="Das Menü einer Datei im Abschnitt Files mit ihrer Größe und ihrem Änderungsdatum, Mention in Chat, Open as Child Tab, Copy Path, Copy Relative Path und Download." caption="Das Menü einer Datei zeigt auch ihre Größe und den Zeitpunkt der letzten Änderung." >}}

## Eine Datei lesen {#read-a-file}

| Typ | Was Sie sehen | Grenzwert |
| --- | --- | --- |
| Text und Code | Den Text mit Zeilennummern und Farben | Das erste MiB und höchstens 16.384 Zeilen |
| Markdown | **Rendered View**, **Side-by-Side View** oder **Source View** | Das erste MiB |
| Bild | Das Bild, das Sie zoomen und verschieben können | 5,25 MiB |
| SVG | Das Bild, den Quelltext oder beides | 5,25 MiB |
| HTML | **Preview** oder **Source** | 10 MiB für die Vorschau |
| Jede andere Datei | Eine Schaltfläche zum Herunterladen und **Show Anyway** für die Bytes | |

LeapMux schneidet eine Zeile nach 1.000 Zeichen ab. Eine Schaltfläche an dieser Stelle zeigt den Rest der Zeile.

{{< screenshot src="file-viewer-markdown" alt="Eine README-Datei in der Side-by-Side-Ansicht, mit dem gerenderten Text links und dem Markdown-Quelltext rechts. Drei Symbole oben rechts wechseln die Ansicht." caption="Mit drei Symbolen wechseln Sie bei einer Markdown- oder SVG-Datei zwischen der gerenderten Ansicht, beiden Ansichten und dem Quelltext." >}}

In **Rendered View** und **Side-by-Side View** zeigt eine lange Markdown-Datei mit zwei oder mehr Überschriften oben rechts ein schwebendes Panel **Contents**. Es hebt beim Scrollen den aktuellen Abschnitt hervor, und mit einem Klick springen Sie direkt zu dieser Überschrift. In einem breiten Bereich öffnet sich das Panel aufgeklappt; **Minimize Table of Contents** klappt es zu einer Symbolschaltfläche **Show Table of Contents** ein und merkt sich Ihre Wahl für andere Dateien. In einem schmalen Bereich öffnet es sich minimiert.

Um ein Bild zu zoomen, halten Sie `⌘` oder `Ctrl` gedrückt und drehen Sie das Mausrad, oder zoomen Sie mit zwei Fingern. Ziehen Sie das Bild, um es zu verschieben.

### HTML-Dateien {#html-files}

Eine HTML-Datei öffnet sich als Seite ohne Skripte. Klicken Sie auf **Run Preview**, um ein einfaches Skript in einer isolierten Vorschau auszuführen. Wenn sich die Datei ändert, stoppt LeapMux das Skript und zeigt die neue Version.

Die Vorschau unterstützt nur einen Teil von HTML und CSS. Um die vollständige Seite zu sehen, klicken Sie auf das Globus-Symbol, **Open in Offline Browser Tab**. Die Seite läuft dann in einem echten Browser ohne Netzwerkverbindung. Sie ist eine Kopie des aktuellen Stands und übernimmt keine späteren Änderungen. Wenn eine Seite einen Server benötigt, öffnen Sie Ihren Entwicklungsserver in einem [Browser-Tab](/docs/workspace/browser/).

## Eine Version einer Datei aufbewahren {#keep-a-version-of-a-file}

**Save as Artifact** oben in einer Datei speichert den Inhalt als [Artefakt](/docs/workspace/artifacts/). Ein Artefakt bewahrt jede Version auf, die Sie speichern, auch nachdem sich die Datei geändert hat oder verschwunden ist. Klicken Sie in einem Diff zuerst auf **Working** oder **HEAD**, weil LeapMux eine Version der Datei speichert und nicht den Diff.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **Die Filter fehlen:** Der Ordner liegt nicht in einem Git-Repository. Wenn Sie den Ordner in einem Launcher ausgewählt und den Tab noch nicht geöffnet haben, klicken Sie zuerst auf **Refresh**.
- **Sie sehen Ihre letzten Änderungen nicht:** Klicken Sie auf **Refresh**.
- **Sie möchten die gestagte Kopie als Datei lesen:** Dafür gibt es keine Schaltfläche. Führen Sie `leapmux file open <path> --view-mode staged` in einem Terminal-Tab aus.
- **Eine Datei ist verschwunden, während ihr Tab geöffnet war:** Lassen Sie den Tab geöffnet. Er zeigt die Datei wieder an, sobald sie wieder vorhanden ist.
- **Sie benötigen eine Datei aus dem Scratch-Ordner eines Agents, den Sie geschlossen haben:** Klicken Sie auf **New Agent**, öffnen Sie das Ordnermenü und wählen Sie **Previous Scratch Folders**. Wählen Sie den Ordner aus und öffnen Sie den Agent. **Files** zeigt dann diesen Ordner.

## Verwandte Seiten {#related}

- [Eine Änderung prüfen und Kommentare senden](/docs/guides/review-a-change/): vom Diff bis zum Commit.
- [Worktrees und Branches](/docs/workspace/worktrees-and-branches/): wo die Änderungen jedes Agents liegen und wie Sie sie pushen.
- [Artefakte](/docs/workspace/artifacts/): Speichern, vergleichen und zitieren Sie Ergebnisse.
