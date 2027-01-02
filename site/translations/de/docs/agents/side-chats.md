---
title: "In einem Nebenchat fragen"
description: "Stellen Sie einem Coding-Agent neben der Unterhaltung eine Frage, sehen Sie den Weg zur Antwort, wählen Sie das Modell und finden Sie die Frage wieder."
type: docs
weight: 3
source_blob: 0cbd64a3e666defed2f9c306cb95d4288f0ae576
---

Ein Nebenchat beantwortet eine Frage, ohne die Unterhaltung zu verändern. Der Agent setzt seinen Durchgang fort, und Ihre Frage und die Antwort gelangen weder in seinen Chatverlauf noch in seine Eingabewarteschlange.

## Eine Frage stellen {#ask-a-question}

1. Markieren Sie etwas, das Sie nicht verstehen: Text in einem Chat, Zeilen einer Datei oder eines Diffs, einen Teil eines Artefakts oder die Ausgabe in einem Terminal.
2. Klicken Sie in der kleinen Symbolleiste, die erscheint, auf **Ask in Side Chat…**. Über oder unter dem markierten Text öffnet sich eine Karte, je nachdem, wo genug Platz ist. In einer Datei oder einem Diff öffnet sich die Karte unter den markierten Zeilen.
3. Schreiben Sie Ihre Frage und klicken Sie auf **Ask**. Unter der Antwort können Sie eine Folgefrage stellen.

{{< screenshot src="side-chat-selection" alt="Markierter Text in der Antwort eines Agents. Die Beschriftung der letzten Schaltfläche in der kleinen Symbolleiste darüber lautet Ask in Side Chat und nennt den Namen des Agents." >}}

Um ohne Auswahl eine Frage zur Arbeit eines Agents zu stellen, geben Sie `/btw <question>` in seinen Composer ein und senden Sie die Frage, oder klicken Sie unter dem Composer auf **/btw**. Die Karte öffnet sich dann über dem Composer. Auch das Menü einer Nachricht, das Menü des Ziels einer Sitzung und das Popover eines [ausgewählten Seitenelements](/docs/workspace/browser/#ask-about-an-element) enthalten **Ask in Side Chat…**.

Klicken Sie in einem [Computer-Tab](/docs/workspace/computer/#ask-about-an-element) mit **Point & Ask** auf ein Element oder wählen Sie einen Bereich aus. Klicken Sie auf **Ask in Side Chat…**, um die Karte neben der Auswahl zu öffnen. Die Karte enthält Ihre Notiz und die Beschreibung des Elements oder den erkannten Text aus dem ausgewählten Bereich. Ein Nebenchat erhält kein Bild. Er kann weder die Steuerung übernehmen noch den Bildschirm erfassen oder den Desktop aufzeichnen, selbst wenn der Agent die Steuerung hat.

{{< screenshot src="side-chat" alt="Ein Nebenchat über dem Composer eines Agents. Er zeigt die Frage, die Antwort und die Schaltflächen zum Kopieren der Antwort und zum Einfügen in den Chat, während der Agent arbeitet." >}}

## Die Antwort lesen {#read-the-answer}

Unter jeder Antwort finden Sie diese Schaltflächen:

- **Copy** kopiert die Antwort in Ihre Zwischenablage.
- **Paste into Chat** fügt die Antwort in Ihren Nachrichtenentwurf im Composer ein.
- **Add as Comment** beginnt einen [Kommentarentwurf](/docs/guides/review-a-change/) zu dem Text, den Sie markiert haben. Sie können den Kommentar ändern, bevor Sie ihn speichern. Bei einem Nebenchat ohne Auswahl, zum Beispiel einem mit `/btw` gestarteten, fehlt diese Schaltfläche.

Während der Nebenchat arbeitet, zeigt die Karte, was er gerade tut, zum Beispiel die Datei, die er liest. Eine Schaltfläche über der Antwort nennt die Anzahl der Schritte, zum Beispiel **3 steps**. Klicken Sie darauf, um den Denkprozess, die Anmerkungen und jede Datei zu sehen, die der Nebenchat gelesen hat. Bei sehr vielen Schritten speichert der Worker keine weiteren mehr, und die Karte weist Sie darauf hin. Die Schritte bleiben so lange im Nebenchat wie die Antwort. Die Schaltflächen unter der Antwort verwenden nur die Antwort.

{{< screenshot src="side-chat-steps" alt="Ein schwebender Nebenchat über der Nachricht, die er zitiert. Seine aufgeklappten Schritte zeigen den Denkprozess, eine Anmerkung und eine Datei, die der Nebenchat gelesen hat. Die Antwort steht unter den Schritten, und die Karte verdeckt weder die Nachricht noch den Composer." >}}

Ein Klick außerhalb der Karte schließt die Karte nicht. Wenn Sie die Seite neu laden, schließen sich alle Karten, und ein neues `/btw` ersetzt die Karte über dem Composer. Sie finden diese Nebenchats im Tab **Side Chats** wieder. Um den Nebenchat einer Karte dort zu öffnen, klicken Sie im Titel der Karte auf **Open in Side Chats**. Eine schwebende Karte schließt sich dann, und der Tab behält den Text, den Sie nicht gesendet haben.

Um eine schwebende Karte zu verschieben, ziehen Sie sie an ihrem Titel. Um ihre Größe zu ändern, ziehen Sie an einer Kante oder Ecke. Um die Karte transparent zu machen, drehen Sie das Mausrad über dem Titel. Die Deckkraft lässt sich bis auf 20 % verringern.

Die Antwort läuft auch dann weiter, wenn Sie die Karte schließen, den Tab wechseln oder die Seite neu laden. Die Antwort stoppt, wenn LeapMux auf dem Rechner des Agents stoppt oder wenn LeapMux den Ordner des Agents löscht, zum Beispiel seinen Worktree. Klicken Sie auf **Retry**, um die Frage erneut zu stellen. Wenn ein Nebenchat noch antwortet, [fragt LeapMux Desktop nach, bevor es sich beendet](/docs/machines/keep-agents-running/#the-window-the-app-and-the-computer).

## Einen Nebenchat wiederfinden {#find-a-side-chat-again}

Klicken Sie in der Tab-Leiste auf den Pfeil neben den Schaltflächen für neue Tabs und wählen Sie **Side Chats** aus. Der Tab listet die Nebenchats dieses Workspaces von allen Workern auf, die online sind. Der Nebenchat mit der neuesten Frage steht zuerst. Um die Nebenchats aller Workspaces zu sehen, wählen Sie **All** aus. Wählen Sie einen Nebenchat aus, um ihn zu lesen, eine Folgefrage zu stellen oder ihn zu löschen. **Show in File**, **Show in Chat**, **Show Artifact** oder **Show Terminal** führt zu der Stelle, um die es in der Frage geht.

{{< screenshot src="side-chats-tab" alt="Der Tab Side Chats. Die Liste links zeigt vier Fragen: eine zu Zeilen einer Datei, eine zu einer Chatnachricht, eine zur Ausgabe in einem Terminal und eine mit /btw gestellte. Die rechte Seite zeigt die Unterhaltung zur Datei, die Schaltfläche Show in File und das Feld für eine Folgefrage." >}}

Der Worker bewahrt einen Nebenchat nach dessen letzter Frage 30 Tage lang auf und löscht ihn dann. Eine geöffnete Karte in einer Datei erscheint in jeder Ansicht, die die Version ihrer Zeilen enthält, zum Beispiel in einem Diff und in der Datei auf dem Datenträger. In einer Ansicht ohne diese Version zeigt die Leiste unter der Datei **1 side chat in another version**. Klicken Sie dort auf **Show**, um zur Karte zu gelangen. Wenn die Zeilen einer Karte den Text, den Sie markiert haben, nicht mehr enthalten, zum Beispiel nach einer Änderung durch den Agent, bleibt die Karte an ihrer Zeile und zeigt **Anchor moved** und den markierten Text.

## Wer antwortet {#who-answers}

LeapMux startet für jede Frage eine separate Sitzung mit reinem Lesezugriff, und Ihr Agent bemerkt nichts davon. **About:** in der Karte zeigt den Agent, um den es in der Frage geht. Über einem Composer ist es immer der Agent dieses Composers. Die Sitzung arbeitet im Ordner dieses Agents und erhält seine letzten Nachrichten. Wenn Sie Text markiert haben, erhält sie auch diesen Text und die Zeilen darum herum. Die Sitzung verwendet die strengste Einstellung für reinen Lesezugriff, die es für sie gibt, und der Worker lehnt jede Genehmigungsanfrage der Sitzung ab.

In den zwei Menüs neben **About:** wählen Sie das Modell und den Denkaufwand der Sitzung aus. Ein neuer Nebenchat beginnt mit den Einstellungen Ihres Agents, eine Folgefrage mit denen der letzten Antwort. Das Modell kann auch von einem anderen Coding-Agent stammen, zum Beispiel von Codex bei einer Frage zu einem Claude-Code-Agent. Die Frage nutzt dann den Tarif oder die Credits dieses Coding-Agents. Die Zeile unter jeder Antwort zeigt das Modell, das geantwortet hat, und seinen Denkaufwand. Die Einstellungen Ihres Agents ändern sich nie.

{{< screenshot src="side-chat-models" alt="Das Modellmenü in einem Nebenchat. Es listet die Coding-Agents auf. Unter Claude Code zeigt es die Modelle, mit einem Häkchen neben Sonnet." >}}

- Unter **About:** können Sie einen anderen Agent auswählen. Eine Folgefrage braucht einen Agent auf dem Worker, der den Nebenchat speichert.
- Ein Agent auf einem anderen Worker als dem der Datei erhält den markierten Text, aber nicht die Zeilen darum herum.
- Hermes kann nicht antworten, weil er in einem gemeinsamen Gateway läuft und nicht in einer eigenen Sitzung. Bei einer Frage zu einem Hermes-Agent wählt die App einen anderen Coding-Agent auf demselben Rechner. Wählen Sie auf der Befehlszeile mit `--provider` einen anderen Coding-Agent aus.
- Ein Nebenchat kann höchstens 50 Fragen enthalten, und ein Worker beantwortet höchstens vier Fragen gleichzeitig.

Auf der Befehlszeile kann der Besitzer des Workers `leapmux agent btw <agent> "<question>"` ausführen. `--provider`, `--model` und `--effort` legen den Coding-Agent, das Modell und den Denkaufwand für die Antwort fest.

## Verwandte Seiten {#related}

- [Mit einem Agent chatten](/docs/agents/chat/): Senden Sie Nachrichten und Dateien und lesen Sie, was der Agent tut.
- [Eine Änderung prüfen und Kommentare senden](/docs/guides/review-a-change/): Lesen Sie einen Diff und senden Sie dem Agent Ihre Anmerkungen.
