---
title: "LeapMux und tmux"
description: "LeapMux im Vergleich mit tmux für Coding-Agents: ein Workspace mit Chats, Diffs und Worktrees oder einfache Terminals – und wann welches Tool besser ist."
weight: 1
source_blob: f1944155640dbb3441fe8fbc8124641e67c80365
---

`tmux` ist ein Terminal-Multiplexer. Es lässt Shells auf einem Rechner dauerhaft laufen, und viele nutzen es für ihre Coding-Agents, mit einem Pane für jeden Agent. LeapMux ist ein Workspace für Coding-Agents, mit einem Chat für jeden Agent, Diffs und Git-Worktrees.

Die Aussagen über `tmux` auf dieser Seite geben den Stand seines Handbuchs und seines Repositorys vom {{< compare-checked >}} wieder.

## Der wichtigste Unterschied {#the-main-difference}

`tmux` zeigt das Terminal jedes Programms und weiß nicht, um welches Programm es sich handelt. Es kann ein Fenster markieren, in dem ein Programm den Signalton (Bell) auslöst. Die Entwicklungsversion kann auch einen Status wie `blocked` anzeigen, wenn der Agent ihn über das Protokoll OSC 7501 meldet.

LeapMux kommuniziert mit jedem Agent über dessen natives Protokoll. Es zeigt daher einen Chat, den Diff jeder Änderung und die Genehmigungsanfragen der Agents, die solche Anfragen stellen. Es erkennt, ob ein Agent arbeitet oder auf Sie wartet, und listet die wartenden Agents auf.

## Die Konzepte im Vergleich {#how-the-concepts-map}

{{< compare-table tool="tmux" >}}

Die Tastenkürzel und Befehle für den Alltag finden Sie unter [Ihre täglichen tmux-Aufgaben](/docs/getting-started/migrating/#your-daily-tmux-tasks).

## Wann tmux die richtige Wahl ist {#choose-tmux-when}

- Sie möchten ein kleines Tool, das sich auf fast jedem Unix-Rechner installieren lässt, ohne App und ohne Webseite.
- Sie arbeiten über SSH in einem Terminal und brauchen nichts weiter.
- Sie führen einen oder zwei Agents aus, und deren eigene Terminal-Oberfläche genügt Ihnen.
- Sie benötigen ein Tool, das seit vielen Jahren stabil ist. LeapMux ist eine Vorabversion.
- Sie benötigen eine permissive Open-Source-Lizenz. `tmux` verwendet die ISC-Lizenz, und LeapMux ist [quellverfügbar (source-available)](/docs/reference/legal/).

## Wann LeapMux die richtige Wahl ist {#choose-leapmux-when}

- Sie führen mehrere Agents aus und verlieren den Überblick darüber, welcher davon auf Sie wartet.
- Sie möchten, dass LeapMux für jeden Agent einen Git-Worktree erstellt und Sie warnt, bevor es Arbeit löscht, die noch nicht committet ist.
- Sie möchten die Diffs aller Agents in derselben Oberfläche lesen und Zeilen eines Diffs in Ihren Nachrichten an den Agent zitieren.
- Ihre Agents laufen auf einem Rechner hinter NAT, und Sie möchten keinen SSH-Port öffnen.
- Sie möchten Ihre Agents von einem Browser aus erreichen, auch auf einem Smartphone.
- Sie möchten Skripte, die auf einen Agent warten und seine Antwort als JSON lesen statt vom Bildschirm.

## Beide verwenden {#use-both}

Sie können `tmux` in einem Terminal-Tab von LeapMux starten, weil der Tab ein vollwertiges Terminal ist. Behalten Sie eine `tmux`-Sitzung für lange Shell-Jobs bei und führen Sie Ihre Agents als LeapMux-Tabs aus.

## Von tmux umsteigen {#move-from-tmux}

Die Seite [Von tmux oder einem anderen Tool umsteigen](/docs/getting-started/migrating/) beschreibt die Schritte. Eine Unterhaltung, die Sie in `tmux` mit einem Agent begonnen haben, können Sie fortsetzen.
