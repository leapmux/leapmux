---
title: "Artefakt-Gruppen"
description: "Bündeln Sie Screenshots, Berichte und Tabellen eines Agents in einer Gruppe: Galerie durchblättern, als ZIP-Datei herunterladen und Ordner veröffentlichen."
type: docs
weight: 12
source_blob: 99d975eff6b2a136fa9cd80ab0607f4a832ca4f3
---

Eine **Artefakt-Gruppe** ist ein Ordner mit zusammengehörigen [Artefakten](/docs/workspace/artifacts/), zum Beispiel den Screenshots und dem Bericht eines Testlaufs. Sie kann Untergruppen enthalten, und jedes Artefakt darin behält seine eigenen Versionen.

## Eine Gruppe von einem Agent erhalten {#get-a-group-from-an-agent}

1. Bitten Sie um mehrere zusammengehörige Ergebnisse, zum Beispiel:

   ```text
   Take screenshots of each checkout step on a desktop and on a phone, and publish them as one artifact group.
   ```

2. Im Chat erscheint eine Karte für die gesamte Gruppe mit kleinen Vorschaubildern der ersten Bilder. Klicken Sie auf ein Vorschaubild, um das Bild über dem Chat anzuzeigen. Für die Vorschau einer anderen Datei klicken Sie auf **View Contents** und dann auf den Dateinamen. Klicken Sie auf der Karte auf **Open in Tab**, um die Galerie zu sehen.

In der Vorschau können Sie durch die gesamte Gruppe einschließlich der Untergruppen blättern. Klicken Sie dazu auf **Previous Item** oder **Next Item** oder drücken Sie `[` oder `]`. Mit `Esc` kehren Sie zum Chat zurück.

Wenn der Agent eine Datei ändert und den Ordner erneut veröffentlicht, erhält die Datei eine neue Version, und die Gruppe bleibt dieselbe. Ein geöffneter Tab zeigt die Änderung ohne Neuladen an.

## Eine Gruppe durchsehen {#look-through-a-group}

Der Tab einer Gruppe öffnet sich mit der Galerie. Eine Liste links zeigt die Untergruppen und Artefakte der Gruppe. In einer schmalen Kachel erscheint die Liste über der Galerie. Auf einem Smartphone ersetzt ein Menü oben die Liste.

- **Auswählen, was Sie sehen:** **This Folder** zeigt die Untergruppen und Artefakte eines Ordners. **All Items** zeigt die Artefakte aller Untergruppen zusammen. Die Schaltflächen unter dem Titel zeigen nur eine Art, zum Beispiel die Bilder. **List** zeigt Zeilen statt Vorschaubildern.
- **Ein Artefakt öffnen:** Klicken Sie auf seine Karte. Der Tab zeigt dann das Artefakt mit seinen Versionen, wie ein [eigener Tab](/docs/workspace/artifacts/#read-and-compare). **Open in Tab** öffnet einen solchen Tab.
- **Zum nächsten Artefakt wechseln:** Klicken Sie auf **Previous Item** oder **Next Item**, oder drücken Sie `[` oder `]`. Sie blättern durch die Artefakte, die die Galerie angezeigt hat. Filtern Sie die Galerie also zuerst nach Bildern, um nur diese zu sehen. `Esc` führt zurück zur Galerie.
- **Eine Untergruppe öffnen:** Klicken Sie in der Galerie oder in der Liste darauf. **Open Group in Tab** öffnet die Untergruppe in einem eigenen Tab.

Der Pfad über einem Artefakt oder einer Untergruppe beginnt mit **Gallery**. Klicken Sie darauf, um zur obersten Ebene der Gruppe zurückzukehren. Wenn im Pfad nicht genug Platz für die Ordnernamen ist, öffnen Sie **Parent Folders** (⋯) und wählen Sie einen Ordner aus.

## Eine Gruppe aufbewahren, verlinken und ausblenden {#keep-link-and-hide-a-group}

- **Eine Kopie aufbewahren:** Klicken Sie in der Galerie auf **Download Archive**. Die ZIP-Datei enthält die neueste Version jedes Artefakts in den Ordnern der Gruppe.
- **Die Gruppe verlinken:** Klicken Sie auf **Copy Group Link**. Der Link lässt sich nur mit Ihrem eigenen Konto öffnen.
- **Die Gruppe wiederfinden:** Der Abschnitt **Artifacts** und die **Artifacts Library** zeigen eine Gruppe als eine Zeile an. Klicken Sie in der Bibliothek auf den Pfeil in der Zeile, um den Inhalt zu sehen. Eine Suche findet auch eine Datei innerhalb einer Gruppe.
- **Die Gruppe ausblenden:** Wählen Sie die Zeile in der Bibliothek aus und klicken Sie auf **Hide**. Dadurch wird alles in der Gruppe ausgeblendet. Links im Chat funktionieren weiterhin.

## Einen Ordner mit einem Befehl veröffentlichen {#publish-a-folder-from-a-command}

Ein Agent verwendet diese Befehle während seines Durchgangs, und Sie können sie in einem Terminal-Tab verwenden.

1. Veröffentlichen Sie einen Ordner. Ersetzen Sie `<folder>` durch seinen Pfad. Jeder Ordner darin wird zu einer Untergruppe.

   ```sh
   leapmux artifact group publish <folder> --title "Test run" --json
   ```

   Die Antwort enthält die `groupId`.

2. Veröffentlichen Sie denselben Ordner erneut, nachdem Sie Dateien geändert haben. Ersetzen Sie `<group>` durch die `groupId`.

   ```sh
   leapmux artifact group revise <group> <folder> --json
   ```

   Jede geänderte Datei erhält eine neue Version. Eine neue Datei wird zu einem neuen Artefakt in der Gruppe.

3. Prüfen Sie das Ergebnis:

   ```sh
   leapmux artifact group get <group> --json
   ```

Diese Optionen sind in einem Skript hilfreich:

- **Dateien ausschließen:** Übergeben Sie `--exclude "*.log"`. LeapMux schließt `.git` immer aus.
- **Einzeln veröffentlichte Artefakte gruppieren:** Übergeben Sie `--artifact <artifact>` für jedes Artefakt, mit oder ohne Ordner. Jedes Artefakt wird mit allen seinen Versionen in die Gruppe verschoben. Es behält seinen Dateinamen oder verwendet seinen Titel, wenn es keinen Dateinamen hat. Wenn die Gruppe diesen Namen bereits enthält, fügt LeapMux eine Nummer hinzu, zum Beispiel `screenshot-2.png`.
- **Entfernte Dateien:** Ein Artefakt bleibt in der Gruppe, wenn seine Datei nicht mehr im Ordner vorhanden ist. Übergeben Sie `--prune`, um es aus der Gruppe zu entfernen.
- **Eine Datei:** `leapmux artifact publish <file> --group <group>` fügt der Gruppe ein Artefakt hinzu.
- **Keine Karte im Chat:** Übergeben Sie `--no-card`.
- **ZIP-Datei:** `leapmux artifact group get <group> --output <file>` lädt die Gruppe herunter.

Sie können [eine Gruppe auf einem anderen Worker lesen](/docs/workspace/artifacts/#read-from-another-worker) und mit `leapmux artifact group revise <group> --worker <worker> --title "Final results"` ihren Titel oder ihre Zusammenfassung ändern. Veröffentlichen Sie Dateien über einen Tab auf dem Worker, auf dem die Gruppe gespeichert ist.

Die [Befehlsreferenz für Artefakte](/docs/reference/commands/artifacts/) führt jede Option und das Format eines Manifests auf, das jeder Datei einen eigenen Titel gibt.

## Verwandte Seiten {#related}

- [Artefakte](/docs/workspace/artifacts/#limits): Versionen, Zitate, Exporte und alle Grenzwerte.
- [Probleme mit Artefakten beheben](/docs/troubleshooting/artifacts/): eine zu große Gruppe und eine Version, die LeapMux ablehnt.
