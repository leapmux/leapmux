---
title: "Mit einem Agent chatten"
description: "Einem Coding-Agent Nachrichten und Dateien senden, ihn stoppen, Tool-Aufrufe und Diffs lesen, Ziele und Subagents verfolgen und Modell oder Denkaufwand ändern."
type: docs
weight: 2
source_blob: 1c2da3d54896765678fe3840716166f7d6f1a2ac
---

Diese Seite zeigt, wie Sie einem Agent Nachrichten und Dateien senden, wie Sie ihn stoppen, wie Sie seine Arbeit verfolgen und wie Sie seine Einstellungen ändern.

{{< screenshot src="coding-agent-chat" alt="Ein Agent-Tab mit dem Diff einer Go-Datei, darunter ein Testbefehl, über dem Composer eine Genehmigungsanfrage mit den Schaltflächen Deny und Allow und die Statusleiste mit Branch, Modell, Denkaufwand und Modus" caption="Ein Agent hat eine Datei geändert und fragt nun nach, bevor er die Tests ausführt." >}}

## Eine Nachricht senden {#send-a-message}

Der Composer ist das Nachrichtenfeld unter dem Chat. Geben Sie Ihre Nachricht ein und drücken Sie `⌘Enter` / `Ctrl+Enter` oder klicken Sie auf **Send**. Der Agent beginnt einen Durchgang, also die Arbeit von Ihrer Nachricht bis zu seiner letzten Antwort.

- Der Composer formatiert Markdown während der Eingabe, zum Beispiel `**bold**`, Listen und Codeblöcke. `Enter` beginnt eine neue Zeile. Befehle und Code, zum Beispiel `cp ~/a ~/b` oder `*.ts`, bleiben so, wie Sie sie eingeben, und der Agent erhält genau diese Zeichen.
- Wenn Sie mit `Enter` allein senden möchten, öffnen Sie das Menü **+** des Composers und schalten Sie **Send with ⌘⏎** aus (**Send with Ctrl+⏎** unter Windows und Linux). Die Seite [Tastenkürzel](/docs/preferences/keyboard-shortcuts/) führt alle Tastenkombinationen des Composers auf.
- Eine Nachricht, die mit `/` beginnt, führt einen Befehl des Agents aus. Zwei Befehle funktionieren bei jedem Agent: `/clear` startet im selben Tab eine neue Sitzung mit leerem Kontext, und `/compact` weist den Agent an, die Unterhaltung zusammenzufassen, um Kontext freizugeben. Die früheren Nachrichten bleiben im Chat erhalten.
- Geben Sie `/`, `$` (bei Agents, die es verwenden, zum Beispiel Codex), `@`, `:` oder `&` im Composer ein, um die Autovervollständigung für Skills, Workspace-Elemente und Dateien, Emoji-Shortcodes und Unicode-Zeichen zu öffnen. Sie können auch `⇧⌘P` / `Ctrl+Shift+P` drücken und `/` eingeben, um in der Befehlspalette einen Skill zu suchen und vorzubereiten oder auszuführen.
- `@` findet einen Tab, einen Workspace oder eine Datei anhand des Namens. Ab zwei Zeichen [durchsucht](/docs/workspace/search/) es auch den Inhalt der Artefakte, des gemeinsamen Gedächtnisses und der Automatisierungen auf dem Worker des Agents.
- Um ein Emoji einzufügen, drücken Sie `⇧⌘.` / `Ctrl+Shift+.` oder wählen Sie in der Befehlspalette **Insert Emoji** aus. Für ein Unicode-Zeichen drücken Sie `⌥⌘.` / `Ctrl+Alt+.` oder wählen **Insert Unicode Character** aus.
- In einem Chat oder einem Agent-Entwurf können Sie auch `/emoji` oder `/unicode` aus den Vorschlägen für Slash-Befehle auswählen. Wenn der Agent einen gleichnamigen Skill anbietet, hat der Skill Vorrang. Öffnen Sie die Zeichenauswahl dann mit dem Tastenkürzel oder dem Befehl in der Befehlspalette.
- Wechseln Sie in der Zeichenauswahl zwischen **Emoji** und **Unicode**. Durchsuchen Sie eine Kategorie oder suchen Sie nach einem Namen. Bei Unicode können Sie auch einen Codepunkt wie `U+2192` oder eine HTML-Zeichenentität wie `&middot;` eingeben. Klicken Sie auf einen Treffer oder drücken Sie `Enter`, um das Zeichen an der Cursorposition einzufügen oder den markierten Text zu ersetzen. Der gewählte Hautton gilt sowohl für die Zeichenauswahl als auch für die Vorschläge zu Emoji-Shortcodes.
- Wenn Sie einen vollständigen Emoji-Shortcode wie `:laugh:` oder eine sichtbare HTML-Zeichenentität wie `&middot;` eingeben, ersetzt der Composer die Eingabe automatisch durch das entsprechende Zeichen. Drücken Sie unmittelbar danach einmal `Backspace`, um den eingegebenen Text wiederherzustellen. Sie können das unter **Preferences → Chat & Composer → Auto-replace emoji and entity shortcodes** ausschalten.

Sie können auch eine Nachricht senden, während der Agent arbeitet. Die Seite [Nachrichten einreihen, planen und zum Nachsteuern nutzen](/docs/agents/input-queue/) erklärt, wann der Agent sie liest.

## Eine Nebenfrage stellen {#ask-a-side-question}

Geben Sie `/btw <question>` in den Composer ein und senden Sie die Frage, oder klicken Sie unter dem Composer auf **/btw**. Die Antwort erscheint Stück für Stück in einem Bereich über dem Composer, während der Agent seinen Durchgang fortsetzt. Klicken Sie auf **Copy**, um die Antwort zu kopieren, auf **Insert into Draft**, um sie in den aktuellen Entwurf einzufügen, oder auf **Dismiss**, um den Bereich zu schließen.

Der Worker startet eine separate Hilfssitzung mit reinem Lesezugriff. Frage und Antwort gelangen weder in den Chatverlauf noch in die Eingabewarteschlange. Jeder unterstützte Agent läuft mit den strengsten verfügbaren Einstellungen für reinen Lesezugriff, Plan-Modus, Ask-Modus oder nicht dauerhafte Sitzungen, und der Worker lehnt jede Genehmigungsanfrage aus der Hilfssitzung ab. Nebenfragen funktionieren mit allen unterstützten Agents – einschließlich Claude Code mit OAuth oder API-Schlüsseln – außer Hermes. Hermes ist ausgeschlossen, da er sich mit einem gemeinsamen Daemon-Gateway statt mit einer isolierten Hilfssitzung verbindet.

{{< screenshot src="side-question" alt="Der Bereich für die Nebenfrage über dem Composer mit der gestreamten Antwort und den Schaltflächen Copy, Insert into Draft und Dismiss." >}}

Der Besitzer des Workers kann auch `leapmux agent btw <agent> "<question>"` ausführen.

## Dateien anhängen {#attach-files}

Verwenden Sie eine dieser Möglichkeiten:

- Öffnen Sie das Menü **+** und wählen Sie **Attach File…** aus.
- Fügen Sie ein Bild oder eine Datei aus der Zwischenablage in den Composer ein.
- Ziehen Sie Dateien auf den Chat.

Der Text und die Dateien einer Nachricht dürfen zusammen höchstens 10 MiB groß sein, und eine Nachricht kann höchstens 100 Dateien enthalten. Bei einem Agent kann ein kleineres Limit gelten. LeapMux weist Sie darauf hin, wenn der Agent einen Dateityp nicht lesen kann. Die [Funktionsmatrix](/docs/reference/agent-feature-matrix/) zeigt, welche Agents Textdateien, Bilder, PDFs und andere Dateien lesen.

Wenn Sie [eine Frage beantworten](/docs/agents/permissions/#answer-a-question) oder eine Aktion oder einen Plan ablehnen, können Sie Dateien jeden Typs anhängen.

### Wie ein Agent eine PDF-Datei liest {#how-an-agent-reads-a-pdf}

Einige Agents, zum Beispiel Codex, können keine PDF-Dateien empfangen. Für diese Agents speichert LeapMux die PDF-Datei auf dem Rechner des Agents und übergibt dem Agent den Pfad. Der Agent öffnet die Datei dann mit seinen eigenen Tools und kann Sie dafür um Erlaubnis bitten.

LeapMux speichert bei jedem Agent auch jede Datei, die Sie an eine Antwort oder eine Ablehnung anhängen, und übergibt dem Agent den Pfad.

LeapMux speichert die Datei in `.leapmux/uploads/` im Stammverzeichnis des Git-Worktrees. Außerhalb von Git verwendet LeapMux das Arbeitsverzeichnis des Agents.

- Andere Programme desselben Betriebssystemkontos können die Datei lesen.
- LeapMux versucht, den Ordner von Git auszuschließen. Prüfen Sie vor dem Commit, welche Dateien gestaged sind.
- Die Datei bleibt erhalten, wenn Sie den Tab schließen. Löschen Sie die Datei, wenn keine Sitzung sie mehr benötigt. Eine frühere Nachricht, die auf eine gelöschte Datei verweist, funktioniert nicht mehr.

## Den Agent stoppen {#stop-the-agent}

Klicken Sie im Composer auf **Interrupt**. Der Agent bricht seinen Durchgang ab, und der Chat und die geänderten Dateien bleiben, wie sie sind. Während der Agent auf Ihre Genehmigung wartet, erreichen Sie dieselbe Aktion über die quadratische Schaltfläche in der Ecke der Genehmigungsanfrage.

Eine Unterbrechung hält auch die Warteschlange des Agents an, damit keine wartende Nachricht einen neuen Durchgang startet. Die Schaltfläche **Send** heißt dann **Queue**, und auch eine neue Nachricht wartet. Klicken Sie über dem Composer auf **Resume**, um die wartenden Nachrichten zu senden.

Wenn der Agent weiterarbeitet, klicken Sie noch einmal auf **Interrupt**. Wenn das nicht hilft, [starten Sie den Agent neu](/docs/agents/restart-and-fork/). Die Seite [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/) vergleicht eine Unterbrechung mit den anderen Möglichkeiten, einen Agent zu stoppen.

## Nachvollziehen, was der Agent tut {#read-what-the-agent-does}

Der Chat zeigt jede Nachricht des Agents und jeden Tool-Aufruf mit seinem Ergebnis: Befehle, geänderte Dateien, Suchen und Webseiten. Eine geänderte Datei erscheint als Diff, bei dem Sie zwischen einer einspaltigen und einer zweispaltigen Ansicht umschalten können.

Zeigen Sie auf eine Nachricht oder einen Tool-Aufruf, um die Schaltflächen dafür zu sehen, oder klicken Sie mit der rechten Maustaste darauf, um ein Menü zu öffnen:

- **Expand** zeigt eine lange, zunächst eingeklappte Ausgabe vollständig an.
- **Quote** fügt den Text in den Composer ein, damit Sie darauf antworten können.
- **Copy Markdown** kopiert den Text einer Nachricht.
- **Copy Raw JSON** kopiert die Originaldaten des Agents.

Erwähnungslinks (`@`-Dateien, Tabs, Branches, Einträge des gemeinsamen Gedächtnisses, Artefakte und Skills) erscheinen in Nachrichten als interaktive Chips. Zeigen Sie auf einen Chip, um seine Details zu sehen, oder klicken Sie darauf, um diese Datei, diesen Tab, diesen Eintrag im gemeinsamen Gedächtnis oder die Skill-Details zu öffnen.

Wie Sie zu einem Prompt oder einem Fehler springen, beschreibt die Seite [Eine Stelle in einem langen Chat finden](/docs/agents/transcript-navigation/).

### Bilder und Diagramme {#images-and-diagrams}

Klicken Sie im Chat auf ein Bild, um es in der Großansicht zu öffnen. Nutzen Sie die Zoomsteuerung oder zoomen Sie mit zwei Fingern. Ziehen Sie das Bild, um es zu verschieben. Drücken Sie `Esc`, um zum Chat zurückzukehren. Ist das Bild verlinkt, öffnet ein Klick darauf den Link.

**Copy Image** kopiert das Bild als PNG. Bei einer Animation wird ein einzelnes Bild kopiert. **Download Image** speichert das Bild. Liefert ein Tool eine Animation, enthält der Download alle Einzelbilder. Beide Schaltflächen finden Sie in der Kopfzeile der Großansicht und in Datei- und Bild-Tabs.

Klicken Sie in der Großansicht auf **Open in Tab**, um ein Bild neben dem Chat anzuzeigen. Das gilt für Bilder in Tool-Ergebnissen und für Bilddateien auf dem Rechner des Agents. Gibt das Tool den vollständigen Pfad zu einer Datei an, zeigt der Tab die Datei auf dem Datenträger.

Ist ein Bild im Ergebnis eines Tools größer als 5,25 MiB, zeigt LeapMux einen Platzhalter an. LeapMux lädt kein Bild von einer Webadresse, sondern zeigt einen Link an.

Klicken Sie bei einem Mermaid-Diagramm auf **Expand Diagram**. In der Kopfzeile kopieren Sie mit **Copy Source** den Quelltext des Diagramms oder laden mit **Download SVG** die Zeichnung herunter. **Open in Tab** öffnet das Diagramm aus der Unterhaltung. Um eine Version zu speichern, klicken Sie im Chat auf **Turn into Artifact**. Wie Sie gespeicherte Versionen verwalten, beschreibt die Seite [Artefakte](/docs/workspace/artifacts/).

## Ziele, To-dos und Subagents verfolgen {#follow-goals-to-dos-and-subagents}

Zwei Abschnitte der rechten Seitenleiste zeigen die Arbeit des aktiven Agents. Jeder Abschnitt erscheint, wenn es darin etwas zu sehen gibt. Während der Agent arbeitet, erscheinen auch am Ende des Chats Zähler, zum Beispiel `2 background tasks`. Klicken Sie auf einen Zähler, um dieselbe Liste zu sehen.

{{< screenshot src="agent-goals-subagents" alt="Der Abschnitt Goals & To-dos mit der Schaltfläche Set a Goal, einem To-do in Arbeit, einem offenen To-do und einem erledigten To-do" caption="Goals & To-dos zeigt den Plan des Agents, während er arbeitet." >}}

**Goals & To-dos** enthält zwei Dinge:

- **Die To-do-Liste:** die Schritte, die der Agent für sich selbst notiert hat.
- **Das Ziel der Sitzung:** ein Ziel, das der Agent nach jedem Durchgang prüft und an dem er arbeitet, bis es erreicht ist. Klicken Sie auf **Set a Goal**. Das Menü des Ziels bietet **Pause**, **Resume**, **Replace Goal…** und **Clear Goal**, sofern der Agent diese Aktionen unterstützt. Nicht jeder Agent kennt Ziele.

**Background tasks** führt die Subagents, die Hintergrundbefehle und die Workflows des Agents auf. Der Abschnitt führt auch die anderen Agents auf, die untergeordnete Tabs dieses Tabs sind. Klicken Sie auf einen Subagent, um seinen Chat in einem eigenen Tab zu lesen. Sie können diesen Tab schließen und über die Liste wieder öffnen.

Einige Agents nehmen im Tab eines Subagents Nachrichten an. Bei den anderen ist der Tab schreibgeschützt. [Die Funktionsmatrix](/docs/reference/agent-feature-matrix/) zeigt, bei welchen Agents das möglich ist.

## Die Einstellungen während einer Sitzung ändern {#change-the-settings-during-a-session}

{{< screenshot src="composer-plus-menu" alt="Das geöffnete Plus-Menü des Composers mit Attach File, Model, Effort, Extended Thinking, Fast Mode, Output Style, Permission Mode, dem Branch, Agent Info, Restart Agent, Smart permissions, Bypass permissions und den Schaltern Send with, Send and Steer und Show Status Bar" caption="Das Menü + enthält jede Einstellung des Agents." >}}

Die Statusleiste unter dem Composer zeigt den Branch, das Modell, den Denkaufwand und den Modus des Agents. Klicken Sie auf eine dieser Angaben, um sie zu ändern. Das Menü **+** enthält dieselben Einstellungen und alle weiteren, und es funktioniert auch, wenn **Show Status Bar** ausgeschaltet ist.

Sie können eine Einstellung auch über die Tastatur ändern, im Composer eines Chats oder eines Agent-Entwurfs:

- **Geben Sie den Wert ein.** `/opus`, `/xhigh` oder `/bypass` findet die Option mit diesem Namen. Drücken Sie `Enter`, um sie anzuwenden.
- **Geben Sie zuerst die Einstellung ein.** Geben Sie `/model`, `/effort` oder `/permissions` ein und drücken Sie `Enter`, um die Liste ihrer Optionen zu öffnen. Geben Sie weitere Zeichen ein, um die Liste zu durchsuchen, zum Beispiel `/model opus`.
- **Schalten Sie den Plan-Modus ein oder aus**, indem Sie `/plan` eingeben.

Das Popup zeigt nur die Einstellungen, die der Agent hat. Einige Agents haben auch andere Einstellungen, zum Beispiel `/mode`. LeapMux entfernt den eingegebenen Befehl und sendet keine Nachricht, und ein Prompt nach dem Befehl bleibt erhalten. Wenn der Agent einen eigenen Befehl mit dem Namen einer Einstellung hat, die Sie ändern können, zum Beispiel `/model`, zeigt LeapMux stattdessen die Einstellung.

Die [Befehlspalette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) findet dieselben Einstellungen.

Die meisten Änderungen gelten sofort. Bei einigen wenigen Einstellungen startet LeapMux das Programm des Agents neu, und die Unterhaltung geht weiter.

**Agent Info** im Menü **+** zeigt die Sitzung und wie voll der Kontext ist. Bei Claude Code stehen 100 % für die Größe, bei der es den Kontext komprimiert, und nicht für das ganze Kontextfenster. **Agent Info** zeigt auch die Nutzungslimits und die Kosten der Sitzung, wenn der Agent sie meldet.

Die Seite [Berechtigungen und Genehmigungen](/docs/agents/permissions/) erklärt den Modus, **Smart permissions** und **Bypass permissions**.

### Denkaufwand {#effort}

Der Denkaufwand (Effort) legt fest, wie viel das Modell nachdenkt, bevor es antwortet. Ein neuer Agent verwendet die Stufe aus seiner eigenen Konfiguration. Die Statusleiste zeigt dann zum Beispiel **Low (configured)** oder, wenn der Agent keine Stufe meldet, **Configured**. Wenn Sie diese Konfiguration ändern, richtet sich der Agent danach.

Wenn Sie eine Stufe auswählen, bleibt diese Stufe erhalten. Auch **Auto** ist eine Auswahl: Damit gilt der Standard-Denkaufwand des Modells und nicht die Stufe aus Ihrer Konfiguration. Pi und Oh My Pi geben **Auto** eine eigene Bedeutung, die ihre [Seiten](/agents/) erklären. Wenn Sie zu einem Modell wechseln, das Ihre Stufe nicht hat, entscheidet wieder die Konfiguration des Agents.

## Die Befehlszeile verwenden {#use-the-command-line}

```sh
leapmux agent send <agent> "Run the tests" --wait
leapmux agent interrupt <agent>
leapmux agent set <agent> --model <model> --effort high
```

`leapmux agent list` zeigt die Agents und ihre IDs. Siehe [`leapmux agent send`](/docs/reference/commands/agents/#leapmux-agent-send) und [`leapmux agent set`](/docs/reference/commands/agents/#leapmux-agent-set).

## Verwandte Seiten {#related}

- [Nachrichten einreihen, planen und zum Nachsteuern nutzen](/docs/agents/input-queue/): Senden Sie Nachrichten, während der Agent arbeitet.
- [Berechtigungen und Genehmigungen](/docs/agents/permissions/): Beantworten Sie die Anfragen des Agents.
- [Eine Änderung prüfen und Kommentare senden](/docs/guides/review-a-change/): Lesen Sie einen Diff und senden Sie dem Agent Ihre Anmerkungen.
