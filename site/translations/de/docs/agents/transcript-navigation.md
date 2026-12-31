---
title: "Eine Stelle in einem langen Chat finden"
description: "Ihre Prompts, die Fehler und die erste neue Nachricht in einem langen Chat finden: mit der Kopfzeile, der Gliederung, der Scroll-Leiste und Tastenkürzeln."
type: docs
weight: 6
source_blob: 67830f5eed1132d9766cb66a1cff778487a7629e
---

Diese Seite zeigt, wie Sie in einem langen Chat eine Stelle finden: einen Ihrer Prompts, einen Fehler oder die erste Nachricht, die für Sie neu ist. Das alles funktioniert für den ganzen Chat, auch für alte Nachrichten, die der Browser noch nicht geladen hat.

LeapMux markiert die wichtigen Stellen eines Chats. Eine markierte Stelle ist ein *Orientierungspunkt* (Landmark): Ihre Prompts und Antworten, das Ende jedes Durchgangs, Fehler, Berichte von Subagents und Komprimierungen des Kontexts.

{{< video-clip src="transcript-navigation" alt="Der Mauszeiger bewegt sich über die Scroll-Leiste und öffnet eine Liste der Stellen in seiner Nähe, springt mit einem Klick zu einer davon, wechselt mit den Pfeilschaltflächen der Kopfzeile zwischen Prompts, öffnet die Gliederung, filtert sie nach Needs you und kehrt mit der Schaltfläche Back zurück" caption="Springen Sie mit der Scroll-Leiste, wechseln Sie mit der Kopfzeile zwischen Prompts, filtern Sie die Gliederung und gehen Sie zurück." >}}

## Zwischen Ihren Prompts wechseln {#move-between-your-prompts}

Die Kopfzeile über dem Chat zeigt den Prompt, zu dem die Nachrichten auf dem Bildschirm gehören. Wenn auf einen Prompt mehrere Durchgänge folgten, zeigt sie auch den Durchgang, zum Beispiel `turn 2 of 3`. An ihrem rechten Ende befinden sich drei Schaltflächen:

- **Previous Prompt** (Pfeil nach oben) und **Next Prompt** (Pfeil nach unten) gehen jeweils einen Prompt zurück oder weiter. Die Tastenkürzel sind `⌥⌘↑` / `Ctrl+Alt+↑` und `⌥⌘↓` / `Ctrl+Alt+↓`. Nach dem letzten Prompt führt der Pfeil nach unten zum Ende des Chats.
- **Go Back in Chat** (gebogener Pfeil, `⌥⌘B` / `Ctrl+Alt+B`) kehrt zu der Stelle zurück, an der Sie waren, bevor Sie begonnen haben, durch den Chat zu springen, während das globale **Go Back** (`⌘[` / `Alt+←`) jeweils einen Sprung zurückgeht. **Go Back in Chat** ist blaugrün, wenn es eine Stelle gibt, zu der Sie zurückkehren können.

Mit `⌥⌘E` / `Ctrl+Alt+E` springen Sie zum nächsten Fehler. Die Seite [Tastenkürzel](/docs/preferences/keyboard-shortcuts/) führt alle Tastenkürzel für einen Chat auf und erklärt, wie Sie sie ändern.

## Mit der Gliederung suchen und filtern {#search-and-filter-with-the-outline}

Klicken Sie auf die Kopfzeile oder drücken Sie `⌥⌘O` / `Ctrl+Alt+O`, um die Gliederung (**Outline**) zu öffnen. Sie führt Ihre Prompts auf, den neuesten zuerst. Klicken Sie auf eine Zeile, um dorthin zu springen.

{{< screenshot src="transcript-outline-panel" alt="Die Gliederung über dem rechten Teil eines Chats mit 21 Prompts, den Filtern All, Needs you, Errors und Reports, dem Feld Filter prompts und einer Liste von Prompts mit Uhrzeit, Dauer und Anzahl der Durchgänge" caption="Die Gliederung zeigt zu jedem Prompt die Uhrzeit, die Dauer und die Durchgänge." >}}

- Um einen Prompt anhand seines Textes zu finden, geben Sie den Text in **Filter prompts** ein.
- Um zu sehen, was nach einem Prompt geschah, klicken Sie auf den Pfeil daneben.
- Um nur bestimmte Orientierungspunkte zu sehen, wählen Sie einen Filter aus:
  - **Needs you** zeigt beendete, unterbrochene und fehlgeschlagene Durchgänge sowie Fehler des Agents.
  - **Errors** zeigt, was fehlgeschlagen ist: Durchgänge, einzelne Schritte und Fehler des Agents.
  - **Reports** zeigt die Berichte von Subagents.

Eine Komprimierung des Kontexts erscheint unter **All**, unterhalb des Prompts, auf den sie folgte.

Auf einem Smartphone und in einer schmalen Kachel öffnet sich die Gliederung über die ganze Breite des Chats. Tippen Sie außerhalb der Gliederung, um sie zu schließen.

## Zwischen Überschriften in einer Nachricht springen {#jump-between-headings-in-a-message}

Eine lange Markdown-Nachricht, ein Plan, ein Bericht oder ein Inline-Markdown-Artefakt mit zwei oder mehr Überschriften zeigt oben rechts eine schwebende Schaltfläche **Show Table of Contents**. Klicken Sie darauf, um das Panel **Contents** zu öffnen, die aktive Überschrift beim Scrollen durch diese Nachricht zu verfolgen und direkt zu einem beliebigen Abschnitt zu springen. Klicken Sie auf **Minimize Table of Contents** oder drücken Sie `Escape`, um das Panel wieder einzuklappen.

## Mit der Scroll-Leiste springen {#jump-with-the-scroll-rail}

Die Scroll-Leiste ist der rechte Rand eines Chats, der länger als die Kachel ist. Solange sich der Chat nicht bewegt, blendet LeapMux die Leiste aus. Sie erscheint, wenn Sie im Chat scrollen oder den Mauszeiger auf den rechten Rand bewegen. Die Leiste zeigt den ganzen Chat mit kleinen Markierungen:

| Markierung | Was sie zeigt |
| --- | --- |
| Quadrate rechts (blaugrün) | Ihre Prompts und Ihre Antworten. |
| Quadrate links | Durchgänge, die beendet wurden (grün), unterbrochen wurden (bernsteinfarben) oder fehlgeschlagen sind (rot), und Fehler des Agents (rot). |
| Schattierung in der Mitte | Andere Ereignisse, zum Beispiel Berichte von Subagents und fehlgeschlagene Schritte. |
| Kurze Linie | Hier beginnt ein neuer Tag. |
| Blaugrüne Linie mit einem Punkt | Die Stelle, an der Sie aufgehört haben zu lesen. |
| Grauer Block | Der Teil des Chats, der auf dem Bildschirm ist. |

{{< screenshot src="transcript-scroll-rail-lens" alt="Ein langer Chat mit Markierungen an seinem rechten Rand und neben dem Mauszeiger eine Liste, die zwei Prompts und zwei beendete Durchgänge mit ihren Uhrzeiten zeigt" caption="Neben der Scroll-Leiste öffnet sich eine Liste der Orientierungspunkte in der Nähe des Mauszeigers." >}}

Mit einer Maus:

1. Bewegen Sie den Mauszeiger auf den rechten Rand des Chats. Die Scroll-Leiste erscheint, und eine Liste zeigt die Orientierungspunkte in der Nähe des Mauszeigers.
2. Klicken Sie auf eine Zeile der Liste, um dorthin zu springen. Solange der Mauszeiger auf der Liste steht, blättern Sie mit dem Mausrad Zeile für Zeile durch die Liste.

Auf einem Touchscreen oder mit gedrückter Maustaste:

1. Scrollen Sie auf einem Touchscreen ein wenig im Chat. Die Scroll-Leiste erscheint dann für etwa eine Sekunde.
2. Drücken Sie auf die Leiste und bewegen Sie den Finger oder den Mauszeiger nach oben oder unten. Der Chat bewegt sich dabei noch nicht.
3. Wenn viele Orientierungspunkte dicht beieinanderliegen, bewegen Sie den Finger oder den Mauszeiger seitlich von der Leiste weg. Die Liste zeigt dann **Fine steps**, und jede Bewegung verschiebt die Auswahl um eine kürzere Strecke.
4. Lassen Sie los, um zur ausgewählten Zeile zu springen. Um an der aktuellen Stelle zu bleiben, lassen Sie auf **Stay here** los.

Ziehen Sie den grauen Block, um wie mit einer normalen Bildlaufleiste zu scrollen.

## Dort weiterlesen, wo Sie aufgehört haben {#continue-where-you-stopped-reading}

LeapMux merkt sich in jedem Agent-Tab, wie weit Sie gelesen haben. Wenn Sie nach mindestens 10 Minuten zurückkehren und neue Nachrichten eingetroffen sind, zeigt die Kopfzeile **New since** mit der Uhrzeit. Klicken Sie darauf, um zur ersten neuen Nachricht zu springen. Das **×** daneben entfernt die Markierung.

{{< screenshot src="transcript-read-position" alt="Ein Chat mit einer Schaltfläche in der Kopfzeile, die New since und eine Uhrzeit zeigt, einer blaugrünen Linie auf der Scroll-Leiste und einer Trennlinie mit demselben Text über dem ersten neuen Prompt" caption="Dieselbe Markierung steht in der Kopfzeile, im Chat und auf der Scroll-Leiste." >}}

Eine Linie mit demselben Text trennt im Chat und in der Gliederung die alten Nachrichten von den neuen. Ein archivierter Workspace zeigt diese Markierungen nicht.

## Die Befehlszeile verwenden {#use-the-command-line}

[`leapmux agent landmarks`](/docs/reference/commands/agents/#leapmux-agent-landmarks) führt dieselben Orientierungspunkte für ein Skript auf. [`leapmux agent search`](/docs/reference/commands/agents/#leapmux-agent-search) durchsucht den Text der Chats.

## Verwandte Seiten {#related}

- [Mit einem Agent chatten](/docs/agents/chat/): Tool-Aufrufe, Bilder und Subagents im Chat.
- [Artefakte](/docs/workspace/artifacts/): Gehen Sie von einem gespeicherten Artefakt zurück zu seiner Nachricht.
- [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/): Finden Sie den Agent, der auf Sie wartet, gleich in welchem Workspace.
