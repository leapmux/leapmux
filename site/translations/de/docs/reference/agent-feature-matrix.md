---
title: "Funktionsmatrix der Agents"
description: "Vergleichen Sie die Coding-Agents von LeapMux in einer Tabelle: welche Funktionen jeder Agent unterstützt und über welchen Befehl LeapMux ihn findet."
type: docs
weight: 3
llms_full: false
source_blob: 105dbbc500b5620ce576660348150ee8dfc22b0e
---

Diese Seite zeigt, welche Funktionen von LeapMux mit den einzelnen Coding-Agents funktionieren. LeapMux führt {{< agent-provider-count >}} Coding-Agents aus. Jeder davon hat einen Chat und zeigt seine Tool-Aufrufe an, während er arbeitet.

{{< agent-logos >}}

Wenn Sie nur einen Agent sehen möchten, öffnen Sie seine Seite, zum Beispiel [Claude Code](/agents/claude-code/) oder [Codex](/agents/codex/). Jede Seite enthält die Schritte zur Einrichtung, den Berechtigungsmodus eines neuen Agents und die Einschränkungen dieses Agents. Die Seite [Unterstützte Agents](/agents/) führt alle Agents auf.

## So lesen Sie die Matrix {#how-to-read-the-matrix}

- Ein Symbol in jeder Zelle gibt an, ob die Funktion unterstützt wird. Die Legende über der ersten Tabelle erklärt die Symbole.
- Klicken Sie auf den Namen einer Funktion, um ihre Definition unter den Tabellen zu lesen.
- Klicken Sie auf ein `†`, um einen Hinweis zu diesem Agent oder zu dieser Funktion des Agents zu lesen.

Die Maintainer von LeapMux geben die Unterstützung in jeder Zelle an, und ein automatisierter End-to-End-Test belegt sie. Ein Hinweis nennt die Version des Agents, wenn eine Einschränkung für diese Version gilt.

## Funktionsmatrix {#feature-matrix}

{{< matrix >}}

## Befehle, nach denen LeapMux sucht {#commands-that-leapmux-looks-for}

LeapMux führt einen Agent im Launcher auf, wenn auf dem Rechner, auf dem Ihre Agents laufen, einer dieser Befehle vorhanden ist. Jeder Agent ist mit seiner Seite verlinkt.

{{< agent-commands >}}

LeapMux sucht den Befehl über Ihre Login-Shell. Ein Befehl aus Ihrem Shell-Profil zählt also ebenfalls. Wenn ein Agent nicht erscheint, lesen Sie die Seite [Probleme mit Agents und Terminals beheben](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher).
