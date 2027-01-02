---
title: "Tastenkürzel"
description: "Die LeapMux-Tastenkürzel für macOS, Windows und Linux, die Kombinationen, die ein Webbrowser selbst nutzt, die Sendetasten und wie Sie ein Tastenkürzel ändern."
type: docs
weight: 2
llms_full: false
source_blob: 6af37bc80679d85141ba7e480330f8ec51f7787f
---

Diese Seite führt die Tastenkürzel von LeapMux auf und zeigt, wie Sie sie ändern. Auch eine Schaltfläche oder ein Menüeintrag in LeapMux zeigt das aktuelle Tastenkürzel an.

## Diese Tastenkürzel zuerst lernen {#learn-these-first}

| Ihr Ziel | macOS | Windows / Linux |
| --- | --- | --- |
| Einen neuen Agent öffnen | `⌘N` | `Ctrl+N` |
| Ein neues Terminal öffnen | `⌘T` | `Ctrl+T` |
| Eine Shell für zwischendurch über einem beliebigen Tab öffnen oder schließen | ``⌃` `` | ``Ctrl+` `` |
| Zum nächsten Tab springen, der Sie braucht | `⌘J` | `Ctrl+J` |
| Tabs, Dateien und Befehle suchen | `⌘K` | `Ctrl+K` |
| Eine Nachricht senden, auch während der Agent arbeitet | `⌘Enter` | `Ctrl+Enter` |
| Die Kachel in zwei Spalten teilen | `⇧⌘\` | `Ctrl+Shift+\` |

Unter macOS steht `⌘` für Command, `⇧` für Shift, `⌥` für Option und `⌃` für Control.

## Tastenkombinationen, die ein Webbrowser selbst verwendet {#keys-that-a-web-browser-keeps-for-itself}

Wenn Sie LeapMux in einem Webbrowser verwenden, reagiert der Browser selbst auf einige Tastenkombinationen und gibt sie nie an LeapMux weiter. Welche Tastenkombinationen das genau sind, hängt vom Browser ab. Chrome und Edge verwenden alle diese Kombinationen selbst:

| Tastenkombination | Was der Browser tut | Was Sie in LeapMux verwenden |
| --- | --- | --- |
| `⌘N` / `Ctrl+N` | Öffnet ein Browserfenster | Die Schaltfläche **New Agent** in der Tab-Leiste |
| `⌘T` / `Ctrl+T` | Öffnet einen Browser-Tab | Die Schaltfläche **New Terminal** in der Tab-Leiste |
| `⌘W` / `Ctrl+W` | Schließt den Browser-Tab, der LeapMux zeigt | Das **×** auf dem LeapMux-Tab |
| `⇧⌘T` / `Ctrl+Shift+T` | Öffnet einen geschlossenen Browser-Tab wieder | **Reopen Closed Tab** im Kontextmenü eines Tabs |
| `⇧⌘N` / `Ctrl+Shift+N` | Öffnet ein privates Fenster | **Reopen Closed Tab** im Kontextmenü eines Tabs |
| `Ctrl+PageUp`, `Ctrl+PageDown` (Windows und Linux) | Wechselt den Browser-Tab | `Ctrl+Shift+[`, `Ctrl+Shift+]` |

Um alle Tastenkürzel nutzen zu können, wählen Sie eine dieser Möglichkeiten:

- Verwenden Sie LeapMux Desktop.
- Installieren Sie LeapMux in Chrome oder Edge über das Menü des Browsers als App. Im Fenster einer installierten App gibt der Browser diese Tastenkombinationen an LeapMux weiter.
- [Weisen Sie dem Befehl ein anderes Tastenkürzel zu](#change-a-shortcut).

## Mit der Befehlspalette alles finden {#find-anything-with-the-command-palette}

Die Befehlspalette ist ein einziges Suchfeld für alles, was Sie öffnen können. Drücken Sie `⌘K` / `Ctrl+K` oder drücken Sie zweimal schnell hintereinander `Shift`. Dieses Tastenkürzel hat auch in einem Terminal oder einem Browser-Tab Vorrang. Auch im Terminal können Sie die Befehlspalette öffnen, indem Sie zweimal Shift drücken.

Geben Sie einige Buchstaben ein, wählen Sie einen Eintrag mit `↑` und `↓` aus und drücken Sie `Enter`. Die Palette durchsucht Folgendes:

- Die Genehmigungsanfragen und Fragen, die auf Sie warten, aus allen Workspaces. Ein Eintrag öffnet den Tab und zeigt die Anfrage. Er beantwortet die Anfrage nie.
- Die letzten Einträge Ihres Navigationsverlaufs, direkt unter den Anfragen, die auf Sie warten.
- Ihre Workspaces und geöffneten Tabs, auch die Tabs nach dem neunten.
- Die Dateien, die der aktive Branch ändert.
- Die Einträge des [gemeinsamen Gedächtnisses](/docs/workspace/shared-memory/), sobald Sie mindestens ein Wort eingegeben haben.
- Die Skills und Befehle des Ziel-Agents.
- Die [Einstellungen](/docs/agents/chat/#change-the-settings-during-a-session) des Ziel-Agents oder Ziel-Entwurfs, sobald Sie mindestens einen Buchstaben eingegeben haben. `opus` oder `xhigh` findet die Option selbst. `model` findet **Switch Model…**. Dieser Eintrag öffnet die Liste der Modelle. Drücken Sie `Esc`, um von dieser Liste zur Suche zurückzukehren.
- Die Befehle von LeapMux. Ein Eintrag zeigt auch das Tastenkürzel seines Befehls.

Beginnen Sie Ihre Suche mit einem Präfix, um die Liste einzugrenzen:

- `/` durchsucht nur Skills, Befehle und Einstellungen des Ziel-Agents. Klicken Sie auf **Change…**, um einen anderen Ziel-Agent oder Entwurf auszuwählen. Drücken Sie `Enter`, um einen Skill im Composer vorzubereiten, oder drücken Sie `⌘Enter` / `Ctrl+Enter` (oder klicken Sie auf **Run**), um ihn sofort auszuführen oder in die Warteschlange zu stellen. Integrierte Befehle wie `/compact` und `/clear` werden mit `Enter` sofort ausgeführt, wenn der aktive Agent gerade nicht arbeitet und sein Composer leer ist.
- `>` durchsucht nur Befehle von LeapMux und Einstellungen des Ziel-Agents.
- `@` durchsucht nur Workspaces, Tabs, das gemeinsame Gedächtnis und geänderte Dateien des Branches.

Wenn ein anderes Tool auf zweimaliges Drücken von `Shift` reagiert, öffnen Sie **Preferences → Keyboard Shortcuts** und schalten Sie **Open the command palette with Shift Shift** aus. Diese Änderung gilt nur für das Gerät, das Sie gerade verwenden.

## Eine Nachricht senden {#send-a-message}

Der Composer ist das Nachrichtenfeld unter einem Chat. Mit den Standardeinstellungen verwendet er diese Tastenkürzel:

| Tastenkürzel | Wirkung |
| --- | --- |
| `⌘Enter` / `Ctrl+Enter` | Sendet die Nachricht. Während der Agent arbeitet, geht die Nachricht in den laufenden Durchgang. |
| `⌥⌘Enter` / `Ctrl+Alt+Enter` | Stellt die Nachricht in die Warteschlange. Der Agent liest sie nach dem laufenden Durchgang. |
| `Enter` | Beginnt eine neue Zeile. |

Zwei Schalter im Menü **+** des Composers ändern diese Tastenkürzel. Der erste heißt **Send with ⌘⏎** unter macOS und **Send with Ctrl+⏎** unter Windows und Linux. Der zweite heißt **Send and Steer** und entscheidet, ob das primäre Tastenkürzel in den laufenden Durchgang sendet.

| Send with ⌘⏎ | Send and Steer | In den laufenden Durchgang | In die Warteschlange | Neue Zeile |
| --- | --- | --- | --- | --- |
| Ein | Ein | `⌘Enter` / `Ctrl+Enter` | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `Enter` |
| Ein | Aus | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `⌘Enter` / `Ctrl+Enter` | `Enter` |
| Aus | Ein | `Enter` | `⌥Enter` / `Alt+Enter` | `Shift+Enter` |
| Aus | Aus | `⌥Enter` / `Alt+Enter` | `Enter` | `Shift+Enter` |

Die Schaltfläche **Send** bewirkt dasselbe wie das primäre Tastenkürzel.

Manchmal kann ein Agent während seines Durchgangs keine Nachricht lesen. Solange **Send and Steer** eingeschaltet ist, wartet die Nachricht dann in der Warteschlange. Solange es ausgeschaltet ist, bewirkt die Tastenkombination mit `⌥` / `Alt` dasselbe wie [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer), und der Agent liest die Nachricht als nächste.

### Eine wartende Nachricht jetzt senden {#send-a-waiting-message-now}

Solange der Composer leer ist, wirkt `⌘Enter` / `Ctrl+Enter` auf die Warteschlange. Die Tastenkombination setzt eine angehaltene Warteschlange fort. Außerdem sendet sie eine Nachricht in den laufenden Durchgang: die erste Nachricht, die der Agent jetzt annehmen kann. Wenn diese Nachricht [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer) und nicht **Steer** zeigt, bewirkt die Tastenkombination dasselbe wie diese Schaltfläche.

Wenn die Warteschlange darauf wartet, dass Sie sich wieder beim Agent anmelden, öffnet dieselbe Tastenkombination den Dialog **Recover Login**. In diesem Dialog bestätigt sie nichts.

## Alle Standard-Tastenkürzel {#all-default-shortcuts}

Aktionen, die in **Preferences → Keyboard Shortcuts** aufgeführt sind, haben hier denselben Namen. „Unbound“ (nicht belegt) bedeutet, dass die Aktion kein Tastenkürzel hat, bis Sie ihr eines zuweisen.

{{< table-filter placeholder="Tastenkürzel nach Aktion, Taste oder Abschnitt filtern..." class="lm-table-filter--shortcuts" >}}

### App und Workspaces {#app-and-workspaces}

| Aktion | macOS | Windows / Linux | Hinweise |
| --- | --- | --- | --- |
| Open Preferences | `⌘,` | `Ctrl+,` | |
| Open Usage | `⌘U` | `Ctrl+U` | Unter Windows und Linux erhält stattdessen ein fokussiertes Terminal diese Tastenkombination. |
| Command Palette | `⌘K` | `Ctrl+K` | [Durchsucht Tabs, Dateien und Befehle](#find-anything-with-the-command-palette). Zweimal `Shift` bewirkt dasselbe. |
| Search Everywhere… | `⇧⌘F` | `Ctrl+Shift+F` | Öffnet [Global Search](/docs/workspace/search/). Unter Windows und Linux verwendet ein fokussiertes Terminal `Ctrl+Shift+F` stattdessen für die Terminalsuche. Ein erweiterbarer Launcher schaltet mit dieser Tastenkombination die Vollansicht um. |
| Find in Active Pane | `⌘F` | `Ctrl+F` | Öffnet die [Suchleiste](/docs/workspace/search/#find-inside-one-tab) im aktiven Chat, in der aktiven Datei, im aktiven Artefakt oder im aktiven Terminal. Unter Windows und Linux erhält stattdessen ein fokussiertes Terminal `Ctrl+F`. |
| Next Search Result | `F4` | `F4` | Springt zum nächsten Ergebnis in Global Search. |
| Previous Search Result | `⇧F4` | `Shift+F4` | Springt zum vorherigen Ergebnis in Global Search. |
| New Workspace | `⌥⌘N` | `Ctrl+Alt+N` | Öffnet den Launcher. Der Workspace entsteht mit dem ersten Tab. |
| New Scratch Agent | Unbound | Unbound | Öffnet den Launcher mit einem [Scratch-Ordner](/docs/agents/start-an-agent/#work-without-a-project). |
| New Scratch Terminal | Unbound | Unbound | Bewirkt dasselbe für ein Terminal. |
| New Automation… | Unbound | Unbound | Öffnet das Formular zum Erstellen einer neuen [Automatisierung](/docs/automations/). |
| Open Side Chats | Unbound | Unbound | Öffnet die Liste Ihrer [Nebenchats](/docs/agents/side-chats/#find-a-side-chat-again). |
| Open Memory | Unbound | Unbound | Öffnet das [gemeinsame Gedächtnis](/docs/workspace/shared-memory/). |
| Ein Menü, eine Suche oder einen Dialog schließen | `Esc` | `Esc` | Schließt immer nur eines davon. Diese Taste können Sie nicht ändern. |

### Tabs {#tabs}

| Aktion | macOS | Windows / Linux | Hinweise |
| --- | --- | --- | --- |
| New Agent | `⌘N` | `Ctrl+N` | Öffnet den Launcher mit [dem Ordner des aktuellen Tabs](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab). |
| New Terminal | `⌘T` | `Ctrl+T` | Bewirkt dasselbe für ein Terminal. |
| Configure Browser Tab | `⇧⌘B` | `Ctrl+Shift+B` | Öffnet das Formular für einen neuen Browser-Tab. |
| Configure Computer Tab | `⇧⌘U` | `Ctrl+Shift+U` | Öffnet das Formular für einen neuen [Computer-Tab](/docs/workspace/computer/). |
| Close Active Tab | `⌘W` | `Ctrl+W` | |
| Reopen Closed Tab | `⇧⌘T` oder `⇧⌘N` | `Ctrl+Shift+T` oder `Ctrl+Shift+N` | |
| Switch to Tab 1 bis 9 | `⌘1` bis `⌘9` | `Ctrl+1` bis `Ctrl+9` oder `Alt+1` bis `Alt+9` | Zählt die Tabs der fokussierten Kachel in der angezeigten Reihenfolge, einschließlich Entwürfen. Die Ziffern des Ziffernblocks funktionieren hier nicht. |
| Previous Tab | `⇧⌘[` oder `⌘PageUp` | `Ctrl+Shift+[` oder `Ctrl+PageUp` | In LeapMux Desktop wechselt auch `Ctrl+Shift+Tab` zum vorherigen Tab. |
| Next Tab | `⇧⌘]` oder `⌘PageDown` | `Ctrl+Shift+]` oder `Ctrl+PageDown` | In LeapMux Desktop wechselt auch `Ctrl+Tab` zum nächsten Tab. |
| Jump to Next Tab Needing Attention | `⌘J` | `Ctrl+J` | Durchsucht alle Workspaces. Fragen und Genehmigungsanfragen kommen zuerst. Wenn unter Windows oder Linux ein Terminal den Fokus hat, drücken Sie `Ctrl+Shift+J`. |
| Toggle Floating Tab | Unbound | Unbound | Verschiebt den Tab in ein schwebendes Fenster oder zurück in das Hauptfenster. |
| Locate Active Tab | Unbound | Unbound | Zeigt den aktuellen Tab in der Seitenleiste. |
| Toggle Pin Tab | Unbound | Unbound | Heftet den aktiven Tab an oder hebt das Anheften auf. |

### Navigation {#navigation}

| Aktion | macOS | Windows / Linux | Hinweise |
| --- | --- | --- | --- |
| Go Back | `⌘[`, `⌘←`, `⌃-` oder `BrowserBack` | `Alt+←` oder `BrowserBack` | Geht schrittweise durch besuchte Tabs, Workspaces und Stellen innerhalb von Tabs zurück. Unter macOS funktioniert `⌘←` außerhalb von Textfeldern, Editoren und Terminals. |
| Go Forward | `⌘]`, `⌘→`, `⌃⇧-` oder `BrowserForward` | `Alt+→` oder `BrowserForward` | Geht schrittweise im Navigationsverlauf vorwärts. Unter macOS funktioniert `⌘→` außerhalb von Textfeldern, Editoren und Terminals. |
| Show Navigation History… | Unbound | Unbound | Öffnet die Liste des Navigationsverlaufs. Klicken Sie in der Titelleiste mit der rechten Maustaste auf **Go Back** oder **Go Forward** oder halten Sie die Schaltfläche gedrückt, um die Liste mit der Maus zu öffnen. |

`BrowserBack` und `BrowserForward` funktionieren überall, außer wenn LeapMux in Firefox läuft. Die Zurück- und Vorwärts-Tasten einer Maus funktionieren auf jeder Plattform. Unter Windows und Linux werden `Ctrl+[` und `Ctrl+]` an ein fokussiertes Terminal weitergeleitet. Was der Navigationsverlauf wiederherstellt, beschreibt der Abschnitt [Vor- und zurücknavigieren](/docs/workspace/tabs/#navigate-back-and-forward).

### Launcher {#launcher}

Diese Tastenkürzel funktionieren im Launcher, dem Formular, mit dem Sie einen Agent, ein Terminal, einen Browser-Tab oder einen Computer-Tab öffnen.

| Aktion | macOS | Windows / Linux | Hinweise |
| --- | --- | --- | --- |
| Den Tab öffnen | `⌘Enter` | `Ctrl+Enter` | |
| Den Tab öffnen und den Launcher geöffnet lassen | `⌥⌘Enter` | `Ctrl+Alt+Enter` | Für Agents und Terminals. Der Tab öffnet sich im Hintergrund. |
| Im ersten Befehl eines Terminals eine neue Zeile beginnen | `⇧Enter` | `Shift+Enter` | |
| Refresh New Tab | `⌘R` oder `F5` | `Ctrl+R` oder `F5` | Aktualisiert die Rechner, Agents, Modelle, Branches und Dateien. |
| Toggle Launcher Full View | `⇧⌘F` | `Ctrl+Shift+F` | Vergrößert den Launcher einer kleinen Kachel. |
| Den Launcher schließen | `Esc` | `Esc` | Wenn Sie etwas eingegeben haben, zeigt LeapMux für einige Sekunden **Undo**. |

### Layout und Ansicht {#layout-and-view}

| Aktion | macOS | Windows / Linux | Hinweise |
| --- | --- | --- | --- |
| Split Tile Horizontally | `⌘\` | `Ctrl+\` | Erzeugt zwei Zeilen. |
| Split Tile Vertically | `⇧⌘\` | `Ctrl+Shift+\` | Erzeugt zwei Spalten. |
| Toggle Left Sidebar | `⌥⌘[` | `Ctrl+Alt+[` | |
| Toggle Right Sidebar | `⌥⌘]` | `Ctrl+Alt+]` | |
| Toggle Overview | `⇧⌘O` | `Ctrl+Shift+O` | Zeigt arbeitende Agents, Einträge, die Ihre Aufmerksamkeit brauchen, und die Zusammenfassung. |
| Scroll Active Tab Up One Page | `⌥PageUp` | `Alt+PageUp` | Für Agent-Tabs und Terminal-Tabs. |
| Scroll Active Tab Down One Page | `⌥PageDown` | `Alt+PageDown` | Für Agent-Tabs und Terminal-Tabs. |

### Tab-Leiste und Liste der Workspaces {#tab-bar-and-workspace-list}

Diese Tasten funktionieren, solange die Tab-Leiste oder eine Zeile in der linken Seitenleiste den Fokus hat. Sie können diese Tasten nicht ändern.

| Wo der Fokus ist | Taste | Wirkung |
| --- | --- | --- |
| Ein Tab | `←`, `→`, `Home`, `End` | Verschiebt den Fokus auf einen anderen Tab. `Enter` öffnet diesen Tab. |
| Ein Tab | `Delete` | Schließt den Tab. |
| Ein Workspace | `Space`, `→`, `←` | Klappt die Liste seiner Tabs auf oder zu. |
| Ein Workspace, Checkout, Ordner oder Tab in der Seitenleiste | `⌥↑` / `Alt+↑`, `⌥↓` / `Alt+↓` | Verschiebt die Zeile in der [manuellen Reihenfolge](/docs/workspace/workspaces/#arrange-the-rows) um eine Position nach oben oder unten. |
| Ein Workspace | `F2` | Benennt den Workspace um. |
| Ein Workspace | `Shift+F10` | Öffnet das Menü des Workspaces. |

### Dateien {#files}

| Aktion | macOS | Windows / Linux | Hinweise |
| --- | --- | --- | --- |
| Refresh Directory Tree | `⌘R` oder `F5` | `Ctrl+R` oder `F5` | Ein fokussierter Browser-Tab erhält diese Tastenkürzel stattdessen. Ein fokussiertes Terminal erhält `F5` und unter Windows und Linux auch `Ctrl+R`. |
| Toggle Hidden Files | `⇧⌘H` | `Ctrl+Shift+H` | Blendet Dateien ein oder aus, deren Name mit einem Punkt beginnt. |

### Chat {#chat}

| Aktion | macOS | Windows / Linux | Hinweise |
| --- | --- | --- | --- |
| Insert Emoji | `⇧⌘.` | `Ctrl+Shift+.` | Öffnet die [Zeichenauswahl](/docs/agents/chat/#send-a-message) in einem Chat oder einem Agent-Entwurf. Sie können auch in der Befehlspalette **Insert Emoji** oder aus den Vorschlägen für Slash-Befehle `/emoji` auswählen. |
| Insert Unicode Character | `⌥⌘.` | `Ctrl+Alt+.` | Öffnet dieselbe Zeichenauswahl im Modus **Unicode**. Sie können auch in der Befehlspalette **Insert Unicode Character** oder aus den Vorschlägen für Slash-Befehle `/unicode` auswählen. |
| Resume Queue and Steer or Preempt | `⌘Enter` | `Ctrl+Enter` | Nur, solange der Composer leer ist. |
| Go to Previous Prompt | `⌥⌘↑` | `Ctrl+Alt+↑` | |
| Go to Next Prompt | `⌥⌘↓` | `Ctrl+Alt+↓` | |
| Go to Previous Landmark That Needs You | `⌥⇧⌘↑` | `Ctrl+Alt+Shift+↑` | Ein Durchgang, der auf Sie wartet, gestoppt wurde oder fehlgeschlagen ist. |
| Go to Next Landmark That Needs You | `⌥⇧⌘↓` | `Ctrl+Alt+Shift+↓` | |
| Go to Next Error | `⌥⌘E` | `Ctrl+Alt+E` | |
| Toggle Chat Outline | `⌘O` | `Ctrl+O` | |
| Go Back in Chat | `⌥⌘B` | `Ctrl+Alt+B` | Kehrt zu der Stelle zurück, an der Sie waren, bevor Sie begonnen haben, durch den Chat zu springen. |
| Send Message | Unbound | Unbound | Fügt ein weiteres Tastenkürzel hinzu, das eine Nachricht sendet. |

### Terminal {#terminal}

| Aktion | macOS | Windows / Linux | Hinweise |
| --- | --- | --- | --- |
| Toggle Quake Terminal | ``⌃` `` | ``Ctrl+` `` | Verwendet auch unter macOS die Taste Control, weil macOS mit ``⌘` `` das Fenster wechselt. |
| Find in Terminal | `⌘F` | `Ctrl+Shift+F` | Öffnet die Suchleiste des Terminals. Unter Windows und Linux bleibt `Ctrl+F` bei der Shell. |
| Open Quake Terminal | Unbound | Unbound | |
| Close Quake Terminal | Unbound | Unbound | |
| Send Ctrl+K to Terminal | | `Ctrl+Shift+K` | Sendet `Ctrl+K` an das Programm im Terminal. Unter macOS drücken Sie direkt `Ctrl+K`. |
| Go to Line Start | `⌘←` | | |
| Go to Line End | `⌘→` | | |
| Go to Previous Word | `⌥←` | | |
| Go to Next Word | `⌥→` | | |

### Browser-Tabs {#browser-tabs}

| Aktion | macOS | Windows / Linux | Hinweise |
| --- | --- | --- | --- |
| Select Element | `⇧⌘E` | `Ctrl+Shift+E` | Startet oder stoppt die Elementauswahl in einem fokussierten Browser-Tab. |

### Computer-Tabs {#computer-tabs}

| Aktion | macOS | Windows / Linux | Hinweise |
| --- | --- | --- | --- |
| Point & Ask | `⇧⌘E` | `Ctrl+Shift+E` | Startet oder stoppt Point & Ask in einem fokussierten [Computer-Tab](/docs/workspace/computer/). |

### LeapMux Desktop {#leapmux-desktop}

| Aktion | macOS | Windows / Linux | Hinweise |
| --- | --- | --- | --- |
| Open in External App | `⇧⌘E` | `Ctrl+Shift+E` | [Öffnet den Ordner des Tabs in Ihrem Editor](/docs/preferences/settings/#open-a-folder-in-your-editor). |
| Zoom In | `⌘=` oder `⌘Num+` | `Ctrl+=` oder `Ctrl+Num+` | |
| Zoom Out | `⌘-` oder `⌘Num-` | `Ctrl+-` oder `Ctrl+Num-` | |
| Actual Size | `⌘0` oder `⌘Num0` | `Ctrl+0` oder `Ctrl+Num0` | |
| Open Web Inspector | `⌥⌘I` oder `F12` | `Ctrl+Alt+I` oder `F12` | |
| Quit Application | `⌘Q` | `Ctrl+Q` | |

### Textbearbeitung im Composer {#text-editing-in-the-composer}

Diese Tasten können Sie nicht ändern.

| Wo der Cursor ist | Taste | Wirkung |
| --- | --- | --- |
| Beliebiger Text | `⌘E` / `Ctrl+E` | Schaltet Inline-Code ein oder aus. |
| Markierter Text oder Cursor in einem Link | `⇧⌘K` / `Ctrl+Shift+K` | Fügt dem markierten Text einen Link hinzu oder bearbeitet den aktuellen Link. |
| Der Rand von Inline-Code | `←`, `→` | Bewegt den Cursor in den Code hinein oder aus ihm heraus. Die Position des Cursors zeigt, ob Sie innerhalb oder außerhalb des Codes schreiben. |
| Beliebiger Text | `Shift+Tab` | Schaltet den Plan-Modus ein oder aus, wenn der Agent ihn unterstützt. |
| Das Ende einer gerade eingegebenen Formatierung, zum Beispiel von fettem Text oder einem Link | `Backspace` oder `⌘Z` / `Ctrl+Z` | Stellt die Zeichen wieder her, die Sie eingegeben haben. |
| Ein geöffnetes Autovervollständigungs-Popup (`/`, `$`, `@`, `:`, `&`) | `↑`, `↓`, `Tab`, `Enter`, `Esc` | Wechselt zwischen den Treffern, übernimmt den hervorgehobenen Eintrag oder schließt das Popup. Wenn Sie eine Einstellung des Agents übernehmen, zum Beispiel `/model opus`, gilt sie sofort. |
| Ein Popup für Erwähnungen mit Kategorie-Tabs oder ein Emoji-Popup | `⌥←`, `⌥→` / `Alt+←`, `Alt+→` | Wechselt die Kategorie der Erwähnungen oder den Hautton des Emojis. |
| Eine im Composer ausgewählte Erwähnung | `Shift+F10` | Zeigt die verfügbaren Aktionen für die Erwähnung an. |
| Unmittelbar nach einem automatisch ersetzten Emoji (`:laugh:`) oder einer HTML-Entität (`&middot;`) | `Backspace` | Stellt den ursprünglichen Shortcode oder Entitätstext in einem Schritt wieder her. |
| Ein Listeneintrag, ein Zitat oder ein Codeblock | `Tab` | Erhöht die Einrückung um eine Ebene. |
| Der Anfang eines Listeneintrags oder eines Zitats | `Backspace` | Verringert die Einrückung um eine Ebene. |
| Eine Überschrift | `Tab` | Stuft die Überschrift um eine Ebene herab. |
| Der Anfang einer Überschrift | `Backspace` | Stuft die Überschrift um eine Ebene herauf. Eine Überschrift der Ebene 1 wird zu einem normalen Absatz. |
| Eine Tabelle | `Tab` | Geht zur nächsten Zelle. In der letzten Zelle fügt die Taste eine Zeile hinzu. |
| Ein leerer Listeneintrag | `Enter` | Rückt den Eintrag um eine Ebene aus der Liste heraus. In der Mitte einer Liste wird die Liste dadurch geteilt. |
| Die erste oder letzte Zeile eines Codeblocks oder einer Tabelle | `↑`, `↓` | Bewegt den Cursor zum Text darüber oder darunter. Wenn dort keine Zeile für Text ist, fügt die Taste eine Zeile hinzu, die wieder verschwindet, wenn Sie sie leer lassen. |
| Ein leerer Codeblock | `Backspace` | Macht aus dem Block einen normalen Absatz. |

Um einen Vorschlag für ein Emoji oder ein Zeichen (`:` und `&`) zu übernehmen, drücken Sie zuerst `↑` oder `↓` und dann `Enter`. Andernfalls behält `Enter` seine übliche Funktion.

## Ein Tastenkürzel ändern {#change-a-shortcut}

1. Öffnen Sie **Preferences → Keyboard Shortcuts**.
2. Suchen Sie die Zeile des Befehls und klicken Sie in der Spalte **Binding** auf sein Tastenkürzel. Die Schaltfläche zeigt **Press Keys…**.
3. Drücken Sie die neue Tastenkombination. Um abzubrechen, drücken Sie `Esc`.

LeapMux speichert das neue Tastenkürzel sofort, für jedes Gerät Ihres Kontos. Die Spalte **Source** wechselt von „Default“ zu „Custom“.

{{< screenshot src="preferences-keyboard-shortcuts" alt="Die Kategorie Keyboard Shortcuts in Preferences: eine Tabelle mit den Spalten Command, Binding und Source" caption="Klicken Sie in der Spalte Binding auf ein Tastenkürzel, um es zu ändern, auf das × daneben, um es zu entfernen, oder auf das +, um ein weiteres Tastenkürzel hinzuzufügen." >}}

- **Ein zweites Tastenkürzel hinzufügen:** Klicken Sie auf das **+** hinter dem letzten Tastenkürzel und drücken Sie die neue Kombination. Der Befehl behält seine anderen Tastenkürzel.
- **Wenn ein Befehl zwei Tastenkürzel hat:** Jedes Tastenkürzel hat eine eigene Schaltfläche. Ihr neues Tastenkürzel ersetzt nur das Tastenkürzel, auf das Sie geklickt haben.
- **Ein Tastenkürzel entfernen:** Klicken Sie auf das **×** daneben. Die anderen Tastenkürzel des Befehls bleiben erhalten. Ein Befehl ohne Tastenkürzel zeigt „Unbound“. Klicken Sie auf diese Schaltfläche, um dem Befehl wieder ein Tastenkürzel zuzuweisen.
- **Zum Standard zurückkehren:** Klicken Sie in der Zeile auf **Reset**. Der Befehl erhält wieder alle seine Standard-Tastenkürzel.
- **Wenn ein anderer Befehl die Kombination bereits verwendet:** LeapMux lehnt sie ab und zeigt diesen Befehl an, aber nur, wenn beide Befehle dieselbe [Bedingung](#limit-a-shortcut-to-one-situation) haben. Wenn sich die Bedingungen unterscheiden, nimmt LeapMux die Kombination an, und die Tastenkombination kann weiterhin den anderen Befehl ausführen. Wählen Sie in diesem Fall eine andere Kombination.
- **Wenn die Kombination kein `⌘`, `Ctrl`, `⌥` / `Alt` oder `⇧` enthält:** Sie funktioniert nicht, solange der Cursor in einem Textfeld ist. Die Tasten `F1` bis `F12` funktionieren dort immer.

## Zwei Tastenkombinationen nacheinander verwenden oder eine Bedingung festlegen {#use-two-keys-in-sequence-or-set-a-condition}

In der Tabelle in Preferences können Sie pro Tastenkürzel nur eine einzige Tastenkombination festlegen. Um einem Befehl eine Folge aus zwei Tastenkombinationen zuzuweisen oder um [ein Tastenkürzel auf eine Situation zu beschränken](#limit-a-shortcut-to-one-situation), legen Sie die Einstellung `keybindings` mit dem [Befehl `leapmux`](/docs/cli/cli-guide/) fest.

{{< callout type="warning" >}}
`settings set` ersetzt die vollständige Liste Ihrer eigenen Tastenkürzel. Führen Sie zuerst `leapmux settings get keybindings --json` aus und kopieren Sie jeden Eintrag, den Sie behalten möchten.
{{< /callout >}}

Dieses Beispiel gibt einem Befehl eine Tastenfolge, fügt einem anderen Befehl ein zweites Tastenkürzel hinzu und entfernt das Tastenkürzel eines dritten:

```bash
leapmux settings set keybindings '[
  { "command": "app.toggleHiddenFiles", "key": "F8 $mod+h" },
  { "command": "app.openPreferences", "key": "$mod+Comma" },
  { "command": "app.openPreferences", "key": "F9" },
  { "command": "app.closeActiveTab", "key": "" }
]'
```

- `command` ist eine ID aus der [Tabelle unten](#command-ids).
- `key` enthält die Kombination. `$mod` ist unter macOS Command und unter Windows und Linux Ctrl. Ein Leerzeichen trennt die beiden Schritte einer Folge. Führen Sie den zweiten Schritt innerhalb einer Sekunde aus.
- Die Einträge eines Befehls ersetzen alle seine Standard-Tastenkürzel. Schreiben Sie einen Eintrag für jedes Tastenkürzel, das der Befehl haben soll, auch für ein Standard-Tastenkürzel, das Sie behalten möchten. Ein einzelner Eintrag mit leerem `key` lässt den Befehl ohne Tastenkürzel.

Schreiben Sie Buchstaben klein und diese Tasten mit ihrem Namen: `Comma`, `Backslash`, `BracketLeft`, `BracketRight`, `ArrowUp`, `PageUp`, `Numpad0` für eine Ziffer des Ziffernblocks und `grave` für die Taste unter `Esc`. Die Liste kann 200 Einträge enthalten. Einen Eintrag für `Escape` ignoriert LeapMux.

### Ein Tastenkürzel auf eine Situation beschränken {#limit-a-shortcut-to-one-situation}

Ein Eintrag kann in `when` eine Bedingung haben, zum Beispiel `"when": "activeTabType == \"terminal\" && !dialogOpen"`. Ohne `when` verwendet der Eintrag die Standardbedingung seines Befehls. Sie können `&&`, `||`, `!`, `==`, `!=` und Klammern verwenden.

| Name | Wert |
| --- | --- |
| `activeTabType` | `"agent"`, `"terminal"`, `"browser"`, `"computer"`, `"file"`, `"image"`, `"artifact"`, `"artifact-group"`, `"artifacts"` oder `"usage"` |
| `platform` | `"mac"`, `"windows"` oder `"linux"` |
| `isDesktop` | Wahr in LeapMux Desktop |
| `dialogOpen` | Wahr, solange ein Dialog geöffnet ist |
| `sidebarVisible` | Wahr, solange die linke Seitenleiste geöffnet ist |
| `draftTabActive` | Wahr, solange der aktuelle Tab ein Launcher ist |
| `launcherExpandable` | Wahr, solange der Launcher seine größere Ansicht öffnen kann |
| `inputFocused` | Wahr, solange der Cursor in einem beliebigen Textfeld ist |
| `editorFocused` | Wahr, solange der Cursor in einem Markdown-Editor ist |
| `chatInputFocused` | Wahr, solange der Cursor im Composer ist |
| `chatInputEmpty` | Wahr, solange der Composer leer ist |
| `terminalFocused` | Wahr, solange ein Terminal den Fokus hat |
| `browserFocused` | Wahr, solange die Seite eines Browser-Tabs den Fokus hat |
| `browserPaneFocused` | Wahr, solange ein beliebiger Teil eines Browser-Tabs den Fokus hat, zum Beispiel seine Symbolleiste |
| `computerPaneFocused` | Wahr, solange ein beliebiger Teil eines Computer-Tabs den Fokus hat, zum Beispiel seine Symbolleiste |

### Befehls-IDs {#command-ids}

| Gruppe | IDs |
| --- | --- |
| App und Workspaces | `app.openPreferences`, `app.openUsage`, `app.commandPalette`, `app.openGlobalSearch`, `app.findInPane`, `app.searchNextResult`, `app.searchPreviousResult`, `app.newWorkspace`, `app.newScratchAgent`, `app.newScratchTerminal`, `app.newAutomation` |
| Tabs | `app.newAgent`, `app.newTerminal`, `app.configureBrowserTab`, `app.configureComputerTab`, `app.closeActiveTab`, `app.reopenClosedTab`, `app.switchToTab1` bis `app.switchToTab9`, `app.previousTab`, `app.nextTab`, `app.nextAttentionTab`, `app.toggleFloatingTab`, `app.locateActiveTab`, `app.togglePinTab` |
| Navigation | `app.goBack`, `app.goForward`, `app.showNavigationHistory` |
| Launcher | `app.refreshNewTab`, `app.toggleLauncherFullView` |
| Layout und Ansicht | `app.splitTileHorizontal`, `app.splitTileVertical`, `app.toggleLeftSidebar`, `app.toggleRightSidebar`, `app.scrollActiveTabPageUp`, `app.scrollActiveTabPageDown` |
| Dateien | `app.refreshDirectoryTree`, `app.toggleHiddenFiles` |
| Chat | `chat.insertEmoji`, `chat.insertUnicode`, `chat.sendMessage`, `chat.advanceInputQueue`, `chat.previousPrompt`, `chat.nextPrompt`, `chat.previousAttention`, `chat.nextAttention`, `chat.nextError`, `chat.toggleOutline`, `chat.navigateBack` |
| Terminal | `terminal.toggleQuake`, `terminal.openQuake`, `terminal.closeQuake`, `terminal.find`, `terminal.sendCtrlK`, `terminal.lineStart`, `terminal.lineEnd`, `terminal.wordLeft`, `terminal.wordRight` |
| Browser-Tabs | `browser.selectElement` |
| Computer-Tabs | `computer.selectElement` |
| LeapMux Desktop | `app.openInExternalApp`, `app.zoomInWebview`, `app.zoomOutWebview`, `app.resetWebviewZoom`, `app.openWebInspector`, `app.quit` |

## Wenn ein Tastenkürzel nichts bewirkt oder versehentlich ausgelöst wird {#if-a-shortcut-does-nothing-or-runs-by-accident}

- **Ein Webbrowser hat die Tastenkombination abgefangen.** Siehe [Tastenkombinationen, die ein Webbrowser selbst verwendet](#keys-that-a-web-browser-keeps-for-itself).
- **Sie haben `AltGr` gedrückt.** Mit `AltGr` geben Sie ein Zeichen ein, zum Beispiel `€`. LeapMux führt damit deshalb kein Tastenkürzel aus. Für ein Tastenkürzel mit `Ctrl+Alt` drücken Sie `Ctrl` und die linke Taste `Alt`.
- **Eine Eingabemethode ist aktiv.** LeapMux führt kein Tastenkürzel aus, während Sie chinesischen, japanischen, koreanischen oder anderen Text zusammensetzen. Das `Enter`, mit dem Sie den Text bestätigen, sendet die Nachricht nicht.

Tastenkürzel mit einem Buchstaben oder einer Ziffer richten sich nach der Position der Taste. Die Tastenkürzel bleiben deshalb bei jeder Tastaturbelegung an derselben Stelle. LeapMux zeigt den Buchstaben, den eine US-Tastatur an dieser Position hat. Auf einer französischen Tastatur erscheint zum Beispiel die Taste `A` als `Q`.

## Verwandte Seiten {#related}

- Die Seite [Einstellungen](/docs/preferences/settings/) führt jede andere Einstellung auf.
- Die Seite [Nachrichten einreihen, planen und zum Nachsteuern nutzen](/docs/agents/input-queue/) erklärt, was mit einer Nachricht geschieht, während der Agent arbeitet.
- Die Seite [Terminals](/docs/workspace/terminals/) erklärt das Quake-Terminal.
