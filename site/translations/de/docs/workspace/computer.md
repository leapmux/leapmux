---
title: "Computer-Tabs"
description: "Den Desktop eines Worker-Rechners neben Ihren Agents streamen, die Steuerung mit einem Agent teilen, Secrets privat eingeben und auf Elemente zeigen."
type: docs
weight: 11
source_blob: e96e55118366ea459656a880a4afc002bd928a69
---

Ein **Computer tab** (Computer-Tab) zeigt den Desktop eines Worker-Rechners neben Ihren Agents. Sie und ein Agent nutzen ihn gemeinsam: Eine Seite steuert den Desktop, und die andere sieht zu.

{{< screenshot src="computer-agent-control" alt="Ein Computer-Tab mit einem Desktop, auf dem eine Anwendung Rechnungen zeigt. In der Zeile über dem Desktop steht, welcher Agent diesen Computer steuert, neben der Schaltfläche Take Control. Der Cursor des Agents steht auf der Schaltfläche Export CSV der Anwendung." caption="Ein Agent arbeitet auf dem Desktop. Sie sehen zu, bis Sie die Steuerung übernehmen." >}}

Computer Use ist auf jedem Worker standardmäßig deaktiviert. Um es einzuschalten, [richten Sie zuerst den Rechner des Workers ein](/docs/workspace/computer-setup/).

## Einen Computer-Tab öffnen {#open-a-computer-tab}

1. Klicken Sie in der [Tab-Leiste](/docs/workspace/open-a-tab/) auf **New Computer** oder drücken Sie `⇧⌘U` / `Ctrl+Shift+U`.
2. Wählen Sie den Worker (**Host Worker**) und den Sitzungsmodus (**Session mode**) aus und klicken Sie auf **Open Computer**.

| Sitzungsmodus | Was er zeigt | Wo er funktioniert |
| --- | --- | --- |
| **Physical** | Den Desktop des angemeldeten Benutzers. Ein Worker kann nur einen solchen Tab gleichzeitig haben. | macOS, Windows und Linux mit X11, nicht mit Wayland |
| **Virtual** | Einen isolierten Desktop ohne Bildschirm | Nur Linux, dort ist er der Standard |

Bevor Sie den physischen Desktop öffnen, schließen Sie alles, was ein Agent oder ein anderer Betrachter des Tabs nicht sehen darf. Der Abschnitt [Ihre Secrets schützen](#protect-your-secrets) beschreibt, was sie sehen können.

Ein virtueller Desktop ist am Anfang leer. Seine Anwendungen haben eigene Einstellungen, ohne Ihre Anmeldungen. Ein Agent startet dort die Programme.

## Steuerung teilen und zurückgeben {#share-control-and-hand-it-back}

Die Zeile über dem Desktop sagt, wer die Steuerung hat.

| Text der Zeile | Was Sie tun können |
| --- | --- |
| **An agent controls this computer.** | Zusehen |
| **You control this computer. Agents wait.** | Den Desktop verwenden. Ein Agent kann nicht handeln, aber den Bildschirm weiterhin lesen. |
| **Local user controls this computer. Remote actions are paused.** | Zusehen, die Steuerung übernehmen oder sie einem Agent geben. |
| **Nobody controls this virtual desktop. The agent can start at any time.** | Zusehen oder die Steuerung übernehmen. |

In einem neuen Tab hat bei einem physischen Desktop der lokale Benutzer die Steuerung. Das ist die Person am Rechner des Workers. Vor einem virtuellen Desktop sitzt niemand. Deshalb arbeitet ein Agent dort auch ohne einen Klick von Ihnen.

- **Take Control** wirkt sofort, auch während ein Agent handelt.
- **Resume Agent** gibt die Steuerung dem Agent unter **To:**. Bei einem virtuellen Desktop braucht der Agent diesen Klick nur, nachdem er Sie um Hilfe gebeten hat.
- **Hand Back** gibt die Steuerung dem Agent unter **To:**. Wenn Sie keinen ausgewählt haben, hat bei einem physischen Desktop der lokale Benutzer die Steuerung, und bei einem virtuellen Desktop hat sie niemand.

{{< screenshot src="computer-user-control" alt="In der Zeile über dem Desktop steht „You control this computer. Agents wait.“ neben den Schaltflächen Private Entry und Hand Back." caption="Nachdem Sie die Steuerung übernommen haben, bietet die Zeile Private Entry und Hand Back an." >}}

Ein Agent, der 5 Minuten lang keine Anfrage sendet, verliert die Steuerung. Klicken Sie bei einem physischen Desktop auf **Resume Agent**, um sie ihm zurückzugeben. Bei einem virtuellen Desktop übernimmt der Agent die Steuerung mit seiner nächsten Aktion wieder. Wenn Sie Ihre Ansicht schließen, während Sie die Steuerung haben, verlieren Sie die Steuerung nach 5 Minuten. Bei einem virtuellen Desktop kann der Agent dann wieder handeln.

Wenn Sie unter **To:** einen anderen Agent auswählen, verliert der bisherige Agent sofort die Steuerung, und das Bild läuft weiter. Klicken Sie bei einem physischen Desktop auf **Resume Agent**, damit der neue Agent beginnt. Bei einem virtuellen Desktop kann der neue Agent auch ohne einen Klick von Ihnen beginnen.

Während Sie die Steuerung haben, Private Entry verwenden oder aufzeichnen, kann kein Agent den Tab schließen oder einen anderen Agent für den Tab auswählen. Das gilt auch für einen `leapmux`-Befehl in einem Terminal-Tab von LeapMux.

Alle Ansichten eines Tabs zeigen denselben Bildschirm. Während Sie die Steuerung haben, können Sie den Bildschirm nur in der Ansicht auswählen, in der Sie die Steuerung übernommen haben.

### Den Desktop verwenden {#use-the-desktop}

Klicken Sie zuerst auf **Take Control**.

- **Touchscreen:** Tippen Sie, um zu klicken, und wischen Sie, um zu scrollen. Wenn die Schaltfläche **1:1** den Desktop in Originalgröße zeigt, verschieben Sie das Bild mit zwei Fingern. Mit einem Finger können Sie weder ziehen noch einen Rechtsklick ausführen.
- **Tastenkürzel von LeapMux:** Diese Tastenkürzel bleiben in LeapMux. Um sie an den Desktop zu senden, wählen Sie im Menü **More Computer Options** den Eintrag **Send LeapMux Shortcuts to Desktop**. Tastenkürzel Ihres Systems und Ihres Webbrowsers, zum Beispiel `Ctrl+W`, bleiben immer auf Ihrem Rechner.
- **Option auf einem Mac:** `⌥` mit einem Buchstaben gibt das Zeichen Ihrer Tastatur ein, zum Beispiel `€`. Von einem Mac aus können Sie deshalb kein Tastenkürzel senden, das nur aus `Alt` und einem Buchstaben besteht.
- **Programme mit Administratorrechten unter Windows:** Windows lehnt die Eingaben von LeapMux in einem solchen Programm ab. Der lokale Benutzer muss dieses Programm direkt am Rechner verwenden.

## Die Steuerung am Rechner stoppen {#stop-control-at-the-machine}

Eine Person am Rechner des Workers kann die Steuerung des physischen Desktops mit dem Stopp-Tastenkürzel beenden: `⌃⌥Esc` unter macOS und `Ctrl+Alt+Esc` unter Windows und Linux. Ein Agent oder ein Betrachter kann es nicht aus der Ferne drücken. Die Maus und die anderen Tasten des Rechners stoppen die Steuerung nicht.

Ein türkisgrüner Rahmen markiert den Bildschirm, den Sie oder ein Agent steuern. Die Anzeige am oberen Bildschirmrand zeigt, wer die Steuerung hat und mit welchem Tastenkürzel sich die Steuerung beenden lässt. Während Private Entry färben sich der Rahmen und der Punkt bernsteinfarben.

Unter Linux ist die Anzeige auf Screenshots und in Aufnahmen des physischen Desktops zu sehen. Ein Klick auf die Anzeige erreicht die Anwendung darunter.

{{< callout type="warning" >}}
**Das Stopp-Tastenkürzel funktioniert nicht in jeder Situation.** Unter macOS hat es keine Wirkung, solange ein Passwortfeld den Fokus hat. Klicken Sie zuerst außerhalb des Feldes. Unter Windows hat es möglicherweise keine Wirkung, solange ein Programm mit Administratorrechten den Fokus hat. Um die Steuerung in jeder Situation zu stoppen, führen Sie am Rechner `leapmux daemon worker computer disable` aus.
{{< /callout >}}

## Wann LeapMux die Sitzung anhält {#when-leapmux-pauses-the-session}

LeapMux hält die Sitzung in diesen Fällen an:

- Der lokale Benutzer drückt das Stopp-Tastenkürzel.
- Der angemeldete Benutzer meldet sich ab, oder der Rechner wechselt in die Sitzung eines anderen Benutzers.
- Der Bildschirm, den der Tab zeigt, wird getrennt, oder seine Größe oder seine Position ändert sich. Unter Windows und Linux hält die Änderung eines beliebigen Bildschirms die Sitzung an.
- Auf einem Mac stoppt jemand die Bildschirmaufnahme in der Menüleiste.
- Unter Linux kann LeapMux keine Tastatur mehr lesen und das Stopp-Tastenkürzel deshalb nicht erkennen.
- LeapMux Computer Use stoppt oder verliert die Verbindung zum Worker.

Eine Pause entzieht Ihnen oder dem Agent die Steuerung und lässt jede gedrückte Taste und Maustaste los. Sie stoppt auch den Ton und die Aufzeichnung, und keine Ansicht zeigt den Desktop mehr.

Der Tab zeigt den Grund. Nach einer Pause fährt LeapMux nie von selbst fort:

1. Führen Sie den Schritt am Rechner aus, zum Beispiel die erneute Anmeldung.
2. Klicken Sie auf **Hand Back / Resume**. Nach einer Pause ist dieser Klick auch bei einem virtuellen Desktop nötig. Die Steuerung geht dann an dieselbe Seite wie nach **Hand Back**. Im Modus `observe` heißt die Schaltfläche **Resume Viewing**.

### Wenn das System zeitweise kein Bild liefert {#when-the-system-gives-no-picture-for-a-time}

Ein Sperrbildschirm oder eine Abfrage des Systems hält die Sitzung nicht an. Wer die Steuerung hat, kann beides wie jedes andere Fenster verwenden. Das System selbst kann aber das Bild entziehen oder die Eingaben ablehnen:

- **Windows:** Windows zeigt seinen separaten Bildschirm für eine Berechtigung oder für die Sperre.
- **macOS:** Der Bildschirm ist im Ruhezustand, macOS liefert kein Bild seines Sperrbildschirms, oder LeapMux Computer Use hat die Berechtigung verloren, alle Anwendungen zu steuern.
- **Linux:** Der Sperrbildschirm des Rechners läuft auf einer anderen Konsole.

Der Tab zeigt dann den Grund über dem letzten Bild, und die Sitzung läuft von selbst weiter, sobald das System es erlaubt. Wer die Steuerung hatte, behält sie. Bis die Sitzung weiterläuft, zeigt eine Aufzeichnung das letzte Bild.

Während jemand Ihren physischen Desktop aus der Ferne ansieht oder aufzeichnet, bleibt Ihr Bildschirm eingeschaltet, und Ihr Computer sperrt sich nicht von selbst. Das gilt für macOS, GNOME und KDE. Sperren Sie den Computer selbst, wenn Sie ihn verlassen, oder schließen Sie die Ansicht.

## Ihre Secrets schützen {#protect-your-secrets}

**LeapMux verbirgt keine Anwendung.** Ein Agent und ein Betrachter sehen alles auf dem Desktop, und auch eine Aufzeichnung zeigt alles, selbst einen geöffneten Passwortmanager. Ein Agent, der die Steuerung hat, kann im Passwortmanager auch klicken und tippen.

- **Schließen oder sperren Sie Ihren Passwortmanager**, bevor Sie den Desktop teilen.
- **Agents können den Wert eines Passwortfelds nicht lesen.** Wenn die Anwendung das Passwort auf dem Bildschirm anzeigt, können sie es sehen.
- **LeapMux liest ein kopiertes Passwort nicht**, wenn die Anwendung es in der Zwischenablage als privat gekennzeichnet hat. Ohne diese Kennzeichnung kann ein Agent es lesen.

### Private Entry {#private-entry}

Verwenden Sie Private Entry, um ein Secret selbst einzugeben. In dieser Zeit zeigt nur Ihre Ansicht den Desktop, und kein Agent kann den Bildschirm lesen oder handeln.

{{< callout type="warning" >}}
**Private Entry verdeckt den Bildschirm am Rechner des Workers nicht.** Eine Person davor sieht den Desktop weiterhin. Nachdem Sie Private Entry beendet haben, sehen auch die anderen Betrachter und die Agents den Desktop wieder. Bevor Sie Private Entry beenden, schließen Sie alles, was sie nicht sehen dürfen.
{{< /callout >}}

1. Klicken Sie auf **Take Control** und dann auf **Private Entry**. Der Ton und die Aufzeichnung stoppen.
2. Geben Sie das Secret ein.
3. Klicken Sie auf **Exit Private Entry**. Sie behalten die Steuerung, bis Sie auf **Hand Back** klicken. Um wieder aufzuzeichnen, starten Sie eine neue Aufzeichnung.

Private Entry endet auch, wenn Ihre Ansicht die Verbindung verliert. Sie verlieren dann die Steuerung.

## Eine Frage zu einem Element stellen {#ask-about-an-element}

1. Klicken Sie in der Symbolleiste auf **Point & Ask** (ein Fadenkreuz) oder drücken Sie `⇧⌘E` / `Ctrl+Shift+E`.
2. Klicken Sie auf ein Element oder ziehen Sie einen Bereich auf. Drücken Sie `Esc`, um abzubrechen.
3. Schreiben Sie eine Notiz. Um die Auswahl an den Agent zu senden, wählen Sie unter **To:** den Agent aus und klicken Sie auf **Send**. Um neben der Auswahl eine private Frage zu stellen, klicken Sie auf **Ask in Side Chat…**.

Ein [Nebenchat](/docs/agents/side-chats/) erhält Ihre Notiz und den Text der Auswahl. Er erhält kein Bild und kann weder den Desktop steuern noch einen Screenshot erstellen oder eine Aufzeichnung starten. Wenn Sie einen Bereich aufziehen, liest LeapMux Computer Use auf dem Worker den Text im ausgewählten Bildausschnitt. LeapMux Computer Use speichert das Bild nicht für den Nebenchat. Wenn LeapMux Computer Use keinen Text findet oder das Bild nicht lesen kann, wählen Sie einen anderen Bereich aus.

{{< screenshot src="computer-pick-popover" alt="Ein Popover unter der ausgewählten Schaltfläche Export CSV. Es zeigt die Rolle und den Namen der Schaltfläche, ihre Anwendung, ein Bild der Schaltfläche, eine Notiz, das Menü To und die Schaltfläche Send." caption="Das Popover zeigt das Element und sein Bild. Der Agent erhält beides zusammen mit Ihrer Notiz." >}}

Um das Bild des Elements als [Artefakt](/docs/workspace/artifacts/) zu behalten, klicken Sie auf **Save Crop as Artifact**.

## Aufzeichnen und nachsehen {#record-and-review}

- **Save Screenshot as Artifact** speichert ein einzelnes Bild des Desktops.
- **Start Recording** zeichnet den Desktop ohne Ton auf, bis Sie auf **Stop Recording** klicken, bis die Sitzung angehalten wird oder bis Private Entry beginnt. Wenn Sie einen anderen Bildschirm auswählen, behält die Aufzeichnung die Größe ihres ersten Bildes, mit schwarzen Balken.
- **Activity & Recordings** spielt die Aufzeichnungen ab und speichert ein Bild oder einen Clip als Artefakt. Bei der Wiedergabe markiert ein Ring jeden Klick eines Agents, und ein Rahmen markiert den Bereich, der sich geändert hat.

{{< screenshot src="computer-recording-player" alt="Der Player mit einer Aufzeichnung. Ein Ring markiert einen Klick auf die Schaltfläche Export CSV, und ein Rahmen markiert den Bereich, der sich geändert hat. Die Liste Action timeline neben dem Bild zeigt den Zeitpunkt des Klicks." caption="Klicken Sie in der Liste auf eine Aktion, um zu ihrem Zeitpunkt zu springen." >}}

**Activity & Recordings** zeigt außerdem 90 Tage lang, wer die Steuerung hatte, sowie jede Aktion eines Agents, jede Pause und jede Änderung der Richtlinie. Diese Liste enthält nie den Text, den jemand eingegeben hat.

Die Aufzeichnungen der Computer-Tabs und Browser-Tabs teilen sich auf jedem Rechner 500 MB. Wenn der Platz voll ist, löscht LeapMux alte Aufzeichnungen, zuerst die von Agents. Wenn Sie den Computer-Tab schließen, löscht LeapMux seine Aufzeichnungen. Artefakte bleiben erhalten.

## Einen Agent den Desktop verwenden lassen {#let-an-agent-use-the-desktop}

1. Bitten Sie den Agent, einen Computer-Tab zu öffnen, oder wählen Sie den Agent unter **To:** in einem Tab aus, den Sie geöffnet haben.
2. Klicken Sie bei einem physischen Desktop auf **Resume Agent**.
3. Der Agent kann Sie um Hilfe bitten, zum Beispiel bei einer Anmeldung. Der Tab zeigt dann seine Bitte, und Sie erhalten eine Benachrichtigung in LeapMux und in Ihren verbundenen Messaging-Kanälen. Klicken Sie auf **Take Control**, führen Sie den Schritt aus und klicken Sie auf **Hand Back**.

{{< callout type="warning" >}}
**Während Sie die Steuerung haben, kann ein Agent den Bildschirm weiterhin sehen.** Er sieht Ihren Benutzernamen, einen Einmalcode und die Seiten nach der Anmeldung, aber nicht den Wert eines Passwortfelds. Starten Sie [Private Entry](#private-entry) vor einem solchen Schritt.
{{< /callout >}}

Ein Agent verwendet die Befehle von [`leapmux computer`](/docs/reference/commands/computer/). Auf einem Linux-Desktop kann er jedes Programm auf dem Rechner des Workers mit Ihren Rechten starten, und die Berechtigung `computer:write` erlaubt dies.

Agents lesen die Namen der Schaltflächen und der Felder. Das ist schneller und genauer als ein Bild. Unter Linux zeigen manche Anwendungen, zum Beispiel Firefox, diese Namen nur, wenn ein Agent die Anwendung mit `leapmux computer app open` startet. Führen Sie `leapmux guide computer` aus, um die Liste dieser Anwendungen zu sehen.

Wenn die nächsten Schritte feststehen, fassen Sie die Befehle in einem Batch zusammen. Für ein Formular mit einem Feld namens Parcel und einer Schaltfläche namens Submit führen Sie zum Beispiel diesen Befehl in einer Unix-Shell aus.

```sh
printf '%s\n' 'fill --name Parcel "Blue crate"' 'click --name Submit --role button --diff' | leapmux computer run
```

Für jede Zeile sucht LeapMux die darin angegebene Beschriftung. Eine genaue Übereinstimmung hat Vorrang vor einer teilweisen Übereinstimmung. Wenn mehrere Bedienelemente passen, stoppt der Batch und listet ihre Refs auf. Wählen Sie mit einer Ref eines der Bedienelemente aus. Ein Diff zeigt, welche Bedienelemente hinzugekommen sind, welche verschwunden sind und welche sich geändert haben.

- Prüfen Sie mit `leapmux computer wait --app "System Settings" --focused`, ob Ihre Tastatureingaben an die Systemeinstellungen (System Settings) gehen. Ohne `--focused` genügt auch ein sichtbares Fenster der App im Hintergrund.
- Mit `leapmux computer find Parcel --wait 5s --context` finden Sie ein Element anhand seiner Beschriftung oder seines Werts. Das Ergebnis enthält auch das übergeordnete Element und die Position des gefundenen Elements. Lesen Sie den Wert mit `leapmux computer read e5 --value` aus. Ersetzen Sie `e5` durch die Ref aus dem Ergebnis.
- Verwenden Sie `leapmux computer snapshot -i` für gängige interaktive Bedienelemente. Fügen Sie `--within e5` hinzu, um die Ausgabe auf einen Teilbaum zu beschränken. Verwenden Sie für benutzerdefinierte Bedienelemente einen vollständigen Snapshot.
- Fügen Sie `find` die Option `--offscreen` hinzu, um auch Bedienelemente außerhalb des sichtbaren Bereichs zu finden. Bei einer Aktion mit einer als `offscreen` markierten Ref fordert LeapMux die Anwendung auf, zum Bedienelement zu scrollen. Manche Anwendungen erstellen Bedienelemente erst, wenn diese sichtbar werden.
- Geben Sie zum Ziehen den Start- und den Zielpunkt als Refs oder Positionen an. Sie können auch für beide Punkte eine Beschriftung angeben, wie in `leapmux computer drag --from-name Amber --to-name Sent`.
- Lesen Sie mit `leapmux computer ocr --region 100,150,720,400 --plain` den Text in einem Rechteck. Die Zahlen geben in Desktop-Koordinaten den linken Rand, den oberen Rand, die Breite und die Höhe an. Lassen Sie `--plain` weg, um die Refs und die Desktop-Koordinaten beizubehalten.

`fill` meldet nur dann `confirmed`, wenn LeapMux den angeforderten Text im Zielfeld liest. Eine Änderung des Bildschirmbilds allein reicht dafür nicht aus. LeapMux liest nie den Inhalt eines Passwortfelds.

Bei Werten im ISO-Format wie `2027-01-15`, `2027-01`, `14:30` oder `2027-01-15T14:30` prüft `fill` vor der Eingabe zwei Dinge anhand der Tabelle. Der Befehl prüft den Browser und die Reihenfolge der Teilfelder, die über die Bedienungshilfen zugänglich sind. Y steht für das Jahr, M für den Monat, D für den Tag, h für die Stunde, m für die Minute und P für AM/PM. Nach der Eingabe liest der Befehl das gesamte Ergebnis aus.

| System und Browser | Datum | Monat | Uhrzeit | Lokales Datum und lokale Uhrzeit | Muster für Textfelder |
|---|---|---|---|---|---|
| macOS Safari | MDY, DMY, YMD | — | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| macOS Chrome | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Windows Edge | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Linux Chrome | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Linux Firefox (snap) | MDY, DMY, YMD | YYYY-MM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |

Wenn eine Anwendung keine solchen Namen hat, kann ein Agent den Text im Bild erkennen. LeapMux Computer Use erledigt das auf dem Rechner des Workers. Das Bild verlässt den Rechner dafür also nie.

## Verwandte Seiten {#related}

- [Computer Use einrichten](/docs/workspace/computer-setup/): Bereiten Sie einen Rechner vor und schalten Sie Computer Use ein oder aus.
- [Browser-Tabs](/docs/workspace/browser/): Teilen Sie eine Webseite statt eines Desktops.
