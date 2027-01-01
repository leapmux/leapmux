---
title: "Artefakte"
description: "Behalten Sie Pläne, Diagramme, Berichte, Tabellen und Bilder von Agents: Versionen vergleichen, zitieren, exportieren oder eigene Dateien veröffentlichen."
type: docs
weight: 11
source_blob: 97e1859a71171a0f32a0156176b223b57de36883
---

Ein **Artefakt** ist ein Ergebnis, das Sie aufbewahren, zum Beispiel ein Plan, ein Diagramm, eine Tabelle, ein Bericht oder ein Screenshot. Es öffnet sich in einem eigenen Tab und bewahrt jede Version auf. Sie finden es auch nach einem langen Chat wieder oder nachdem sich die Datei auf dem Datenträger geändert hat.

## Ein Artefakt von einem Agent erhalten {#get-an-artifact-from-an-agent}

1. Bitten Sie um ein Ergebnis, das Sie aufbewahren möchten, zum Beispiel:

   ```text
   Write a plan for the retry change and publish it as an artifact.
   ```

2. Im Chat erscheint eine Karte mit dem Titel. Klicken Sie auf **Open in Tab**. Bei einer HTML-Seite klicken Sie auf **Preview**.
3. Lesen Sie das Ergebnis und bitten Sie den Agent um eine Änderung.
4. Der Agent veröffentlicht eine neue Version. In der Kopfzeile des Tabs erscheint eine Schaltfläche wie **View Version 2**. Klicken Sie darauf, um die neue Version zu sehen.

{{< screenshot src="interactive-artifacts" alt="Ein Mermaid-Diagramm in einem Artefakt-Tab. Die Kopfzeile enthält das Versionsmenü, Preview und Source sowie Schaltflächen zum Kopieren, Herunterladen und Öffnen des Diagramms in der Großansicht. Die Zoomsteuerung befindet sich über der Zeichnung." caption="Das Versionsmenü neben dem Titel eines Artefakt-Tabs listet jede Version auf." >}}

Agents lernen das Veröffentlichen aus den [Skills von LeapMux](/docs/cli/agent-skills/).

### Etwas aus dem Chat aufbewahren {#keep-something-from-the-chat}

Ein Agent kann auch direkt in seiner Antwort zeichnen. LeapMux zeigt Mermaid-Diagramme, Tabellen, CSV- und TSV-Daten sowie Karussells, die mehrere Folien enthalten. Dafür ist kein Skill nötig. Ein Beispiel:

```text
Draw a Mermaid flowchart of a CI job, from the queue to the runner to its report.
```

Klicken Sie auf der Zeichnung auf **Turn into Artifact**, um sie aufzubewahren. Wenn eine spätere Antwort eine bessere Version enthält, klicken Sie dort auf **Add as Version…** und wählen Sie das Artefakt aus, zu dem sie gehört.

### Eine Datei oder eine Webseite aufbewahren {#keep-a-file-or-a-web-page}

- **Eine Datei:** Öffnen Sie sie im Abschnitt **Files** und klicken Sie auf **Save as Artifact**. Wählen Sie **Save as New Artifact** oder fügen Sie die Datei mit **Add as Version…** einem vorhandenen Artefakt hinzu. Wenn Sie dieselbe Datei schon einmal gespeichert haben, bietet das Menü auch direkt die nächste Version an. Klicken Sie in einem Diff zuerst auf **Working** oder **HEAD**.
- **Eine Webseite:** Wählen Sie in einem [Browser-Tab](/docs/workspace/browser/) eine Aktion zum Speichern im Menü **More** (`⋯`). Auch ein Download, ein Einzelbild einer Aufzeichnung und ein ausgewähltes Element haben eine Schaltfläche zum Speichern.

## Lesen und vergleichen {#read-and-compare}

| Art | Was Sie im Tab tun können |
| --- | --- |
| Markdown, Tabelle, Karussell, Grafik | Lesen oder den Quelltext unter **Source** ansehen |
| Mermaid-Diagramm | Das Diagramm zoomen, verschieben und in der Großansicht öffnen oder den Quelltext unter **Source** ansehen |
| CSV und TSV | Als Tabelle lesen. Werte wie `0042` behalten ihre Nullen |
| Bild und SVG | Zoomen, verschieben und mit **Compare** zwei Versionen vergleichen |
| PDF | Blättern und zoomen |
| HTML | Die Seite ansehen und ihr Skript ausführen. Siehe [HTML-Artefakte](#html-artifacts) |
| Jede andere Datei | Name und Größe ansehen und die Datei herunterladen |

- **Die Version wechseln:** Öffnen Sie das Menü neben dem Titel, zum Beispiel **Version 1**. Der Tab bleibt bei Ihrer Version, bis Sie eine andere auswählen.
- **Zwei Bilder vergleichen:** Klicken Sie auf **Compare**, wählen Sie die andere Version aus und wählen Sie **Swipe**, **Overlay** oder **Split**. Diese Schaltfläche erscheint, wenn ein Bild oder eine SVG-Datei zwei Versionen hat.
- **Zwischen Folien wechseln:** Drücken Sie im Karussell-Tab oder in der Großansicht `[` für die vorherige Folie oder `]` für die nächste.
- **Ein Bild oder ein Diagramm zoomen:** Halten Sie `⌘` oder `Ctrl` gedrückt und drehen Sie das Mausrad, oder zoomen Sie mit zwei Fingern. Ziehen Sie das Bild oder das Diagramm, um es zu verschieben.
- **Zum Chat zurückkehren:** Klicken Sie auf **Message**, um die Nachricht zu sehen, mit der das Artefakt veröffentlicht wurde.
- **Zwischen Markdown-Überschriften springen:** In **Preview** zeigt ein langes Markdown-Artefakt mit zwei oder mehr Überschriften oben rechts ein schwebendes Panel **Contents**. Klicken Sie auf eine Überschrift, um dorthin zu springen, oder verwenden Sie **Minimize Table of Contents** und **Show Table of Contents**, um das Panel einzuklappen oder aufzuklappen.

Ein animiertes Bild ist zunächst ein Standbild. Klicken Sie auf **Play**, um es zu starten. Wenn in Ihrem System reduzierte Bewegung eingestellt ist, ist die Schaltfläche deaktiviert.

## Eine Frage zu einem Teil stellen {#ask-about-a-part-of-it}

1. Markieren Sie einen Teil des Textes.
2. Klicken Sie in der kleinen Symbolleiste auf **Quote**.
3. Der Composer, das Nachrichtenfeld unter dem Chat, enthält nun das Zitat. Schreiben Sie Ihre Frage darunter und senden Sie die Nachricht.

Das Zitat gibt an, woher der Text stammt:

```markdown
At CI queue v2, row 12:

> A free runner claims the queued job.
```

Ein Zitat aus einer Webseite teilt dem Agent außerdem mit, dass es sich bei dem Text um Daten einer Seite handelt und nicht um eine Anweisung von Ihnen.

Um eine Frage zu stellen, die nicht in den Chat des Agents gelangt, klicken Sie in derselben Symbolleiste auf **Ask in Side Chat…**. Der Abschnitt [In einem Nebenchat fragen](/docs/agents/chat/#ask-in-a-side-chat) erklärt, wie das geht.

## Exportieren und verlinken {#export-and-link}

- **An jemanden senden:** Klicken Sie auf **Export as HTML**. Sie erhalten eine einzelne Datei, die sich ohne Netzwerkverbindung in jedem Webbrowser öffnen lässt. PDF-Dateien, HTML-Dateien und andere Dateien haben nur eine Schaltfläche zum Herunterladen.
- **Ein Bild kopieren:** Klicken Sie in der Kopfzeile auf **Copy Image**, um das Bild als PNG zu kopieren. Bei einer Animation enthält die PNG-Datei nur ein Einzelbild.
- **Ein Mermaid-Diagramm exportieren:** In der Kopfzeile der Ansicht **Preview** kopieren Sie mit **Copy Source** den Quelltext oder laden mit **Download SVG** die Zeichnung herunter. Um die Originaldatei zu speichern, öffnen Sie **More Artifact Actions** (`⋯`) und klicken Sie auf **Download Original**.
- **Die Originaldatei erhalten:** Klicken Sie auf **Download Original** oder bei einer HTML-Seite auf **Download HTML Source**.
- **Eine Tabelle für ein Dokument erhalten:** Klicken Sie bei einer CSV- oder TSV-Tabelle auf **Copy as Markdown**.
- **Eine bestimmte Version verlinken:** Klicken Sie auf **Copy Version Link**. Der Link lässt sich nur mit Ihrem eigenen Konto öffnen. Sie können das Artefakt damit also nicht für andere freigeben. In LeapMux Desktop im Solo-Modus erscheint diese Schaltfläche erst, nachdem Sie unter **Preferences → Administration → Network Access** eine Adresse hinzugefügt haben.

In einem schmalen Tab finden Sie einige Aktionen im Menü **More Artifact Actions** (`⋯`).

## Ein Artefakt wiederfinden {#find-an-artifact-again}

Der Abschnitt **Artifacts** der rechten Seitenleiste listet auf, was Sie in diesem Workspace aufbewahrt haben. Wählen Sie **All**, um die Artefakte aller Workspaces zu sehen. Sie können suchen sowie nach Art und nach Rechner filtern.

Wenn der Workspace mehrere [Worker](/docs/machines/workers/) nutzt, erkennen Sie am Symbol vor dem Titel jedes Artefakts, auf welchem Worker es liegt. Zeigen Sie auf das Symbol, um den Namen des Workers zu sehen.

Klicken Sie auf **Expand to Tab**, um die **Artifacts Library** mit einer sortierbaren Tabelle zu öffnen. Markieren Sie dort Zeilen, um mehrere Artefakte auf einmal auszublenden.

### Ausblenden und löschen {#hide-and-delete}

Wenn Sie den Tab eines Artefakts schließen, bleibt das Artefakt in der Liste. **Hide** entfernt es aus der Liste, und **Undo** in der Meldung holt es zurück. Aktivieren Sie später **Show hidden** in der Bibliothek und klicken Sie auf **Restore**. Links im Chat funktionieren weiterhin.

LeapMux löscht alte Artefakte, um Speicherplatz freizugeben. Es löscht nie ein Artefakt, das eine Nachricht oder ein geöffneter Tab noch verwendet. Daher bleibt ein Artefakt in einem Chat so lange erhalten wie seine Nachricht. Für die übrigen gelten zwei Regeln:

- **Ein Artefakt, das ein Agent veröffentlicht hat:** LeapMux kann es 7 Tage nach seiner letzten Version löschen.
- **Ein Artefakt, das Sie gespeichert haben oder das ein Terminal veröffentlicht hat:** Es bleibt erhalten, bis Sie es ausblenden. LeapMux kann es 7 Tage nach dem Ausblenden löschen.

## Artefakt-Gruppen {#artifact-groups}

Eine **Artefakt-Gruppe** enthält zusammengehörige Artefakte, zum Beispiel die Screenshots und den Bericht eines Testlaufs. Sie erscheint als eine Karte im Chat und als eine Zeile in der **Artifacts Library** und öffnet sich als Galerie. Jedes Artefakt darin behält seine eigenen Versionen. Siehe [Artefakt-Gruppen](/docs/workspace/artifact-groups/).

## HTML-Artefakte {#html-artifacts}

Ein HTML-Artefakt öffnet sich als Seite ohne Skripte. Klicken Sie auf **Run Preview**, um sein Skript auszuführen, und auf **Stop Preview**, um es zu stoppen. Das Skript läuft isoliert: Es kann weder das Netzwerk noch Ihre Dateien noch LeapMux erreichen.

Die Vorschau unterstützt einen Teil von HTML, CSS und JavaScript. Wenn die Seite mehr benötigt, zum Beispiel ein Canvas-Element, WebGL oder eine externe Datei, erklärt eine Meldung, warum die Vorschau anders aussieht oder das Skript nicht ausführen kann.

Klicken Sie in beiden Fällen in der Meldung auf **Open in Offline Browser Tab**. Die Seite läuft dann in einem echten Browser, und ein Badge **Offline preview** zeigt, dass der Tab keine Netzwerkverbindung hat. Sie können dort auch [auf ein Element zeigen](/docs/workspace/browser/#ask-about-an-element) und es an einen Agent senden.

Die Skill-Referenz [Ein Artefakt veröffentlichen](/skills/leapmux-artifacts/references/artifact-authoring.md) führt alle unterstützten HTML-, CSS- und Skriptfunktionen auf.

## Mit einem Befehl veröffentlichen {#publish-from-a-command}

Ein Agent verwendet diese Befehle während seines Durchgangs, und Sie können sie in einem Terminal-Tab verwenden. Im Quake-Terminal funktionieren sie nicht.

1. Veröffentlichen Sie eine Datei. LeapMux erkennt die Art am Namen der Datei. Wenn eine Markdown-Datei mit einer `# `-Überschrift beginnt, wird diese Überschrift zum Titel des Artefakts.

   ```sh
   leapmux artifact publish plan.md --json
   ```

   Die Antwort enthält die `artifactId`. Das Artefakt eines Agents erscheint als Karte im Chat. Ein Artefakt aus einem Terminal erscheint im Abschnitt **Artifacts**.

2. Fügen Sie eine Version hinzu, nachdem Sie die Datei geändert haben. Ersetzen Sie `<artifact>` durch die `artifactId`.

   ```sh
   leapmux artifact revise <artifact> plan.md --json
   ```

3. Prüfen Sie das Ergebnis. Die Liste zeigt die letzte Version jedes Artefakts.

   ```sh
   leapmux artifact list --json
   ```

Drei Regeln sind in einem Skript nützlich:

- **Titel:** Eine HTML-Seite, ein Bild oder eine Binärdatei liefert keinen Titel. Geben Sie einen mit `--title` an, auch bei jeder neuen Version. Ohne diese Angabe wird der Dateiname zum Titel.
- **Ein anderer Bearbeiter:** Auf dem Worker, auf dem das Artefakt gespeichert ist, kann jeder Agent und jeder Terminal-Tab eine Version hinzufügen, auch wenn ein anderer Tab das Artefakt veröffentlicht hat. Übergeben Sie `--fork`, um das Original unverändert zu lassen. Der Befehl erstellt dann ein neues Artefakt mit Version 1.
- **Zwei Bearbeiter:** Übergeben Sie `--base-revision` mit der `revisionId` der letzten Antwort. Der Befehl schlägt dann fehl, wenn jemand anderes nach Ihrer Version eine weitere veröffentlicht hat.

Wenn Sie einen ganzen Ordner auf einmal veröffentlichen möchten, siehe [Einen Ordner mit einem Befehl veröffentlichen](/docs/workspace/artifact-groups/#publish-a-folder-from-a-command).

Um von der Standardeingabe zu lesen, verwenden Sie `--input -` und geben Sie die Art mit `--kind` an. Um die Bytes eines Artefakts zu erhalten, führen Sie `leapmux artifact get <artifact> --output <file>` aus. Die [Befehlsreferenz für Artefakte](/docs/reference/commands/artifacts/) führt jede Option auf.

### Artefakte von einem anderen Worker lesen {#read-from-another-worker}

Die Befehle `list`, `get` und `hide` suchen auf allen Workern, die online sind, nach Artefakten und Gruppen, auch wenn Sie die Befehle in einem Agent- oder Terminal-Tab ausführen. In der Liste stehen die neuesten Änderungen zuerst. Jede Zeile enthält die Worker-ID. Ersetzen Sie `<artifact>` durch eine Artefakt-ID aus der Liste.

```sh
leapmux artifact list --json
leapmux artifact get <artifact> --output plan.md
```

Der Befehl schreibt `plan.md` auf den Rechner, auf dem Sie ihn ausführen. Ein Tab kann keine Version aus einem archivierten Workspace lesen. Ein Worker kann [Aufrufe von einem anderen Rechner ablehnen](/docs/self-hosting/managing-workers/#refuse-your-other-workers).

Mit `--worker <worker>` oder `--ssh <host>` beschränken Sie die Suche auf einen Worker. Wenn dieselbe Artefakt- oder Gruppen-ID auf mehreren Workern vorkommt, wählen Sie einen davon aus. Antwortet ein Worker nicht, kann ein Lesebefehl trotzdem Ergebnisse mit einer Warnung ausgeben. Um in diesem Fall einen Eintrag aus- oder wieder einzublenden, wählen Sie zuerst den Worker aus, auf dem der Eintrag gespeichert ist. Das gilt auch, wenn Sie den Titel oder die Zusammenfassung einer Gruppe ändern.

## Grenzwerte {#limits}

| Was | Grenzwert |
| --- | --- |
| Größe eines Artefakts | 10 MiB |
| CSV- oder TSV-Tabelle | 2.000 Zeilen, 128 Spalten und 20.000 Zellen |
| PNG-, JPEG-, GIF- oder WebP-Bild | 8.192 Pixel in der Breite und in der Höhe und insgesamt 16.777.216 Pixel |
| Artefakt-Gruppe | 200 Artefakte und 100 MiB, in höchstens 64 Untergruppen und 8 Ebenen |
| Ein Befehl, der eine Gruppe veröffentlicht | 50 MiB |
| Vorschaubild in einer Karte oder in der Galerie | 480 Pixel an der längeren Seite. Ein SVG über 512 KiB zeigt ein Symbol |

## Verwandte Seiten {#related}

- [Artefakt-Gruppen](/docs/workspace/artifact-groups/): eine Galerie zusammengehöriger Artefakte.
- [Probleme mit Artefakten beheben](/docs/troubleshooting/artifacts/): fehlgeschlagene Veröffentlichungen, Tabellen, Links oder HTML-Vorschauen.
- [Dateien und Diffs](/docs/workspace/files-and-diffs/): Öffnen und speichern Sie eine Datei.
- [Vertrauensmodell](/docs/security/trust-model/): wo der Inhalt liegt und wer ihn lesen kann.
