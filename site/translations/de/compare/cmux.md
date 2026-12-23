---
title: "LeapMux und cmux"
description: "LeapMux im Vergleich mit cmux, der nativen Mac-App für Terminals, Agent-Chats und Browser-Tabs: Plattformen, Remote-Rechner und wann welches Tool besser ist."
weight: 4
source_blob: 11ed6bd1b454d5497b9892908938709ee372de9a
---

cmux ist eine native Mac-App mit Terminals, Agent-Chats und Chromium-Browser-Tabs. LeapMux erfüllt eine ähnliche Aufgabe auf andere Weise: Es ist ein Server mit einer Weboberfläche und läuft unter macOS, Linux und Windows.

Diese Seite beschreibt cmux NEXT, die Version, die cmux.com als Hauptdownload anbietet. Sie ist eine Vorschauversion und ändert sich täglich. Die ältere Version heißt cmux classic und unterscheidet sich in mehreren Punkten. Die Aussagen über cmux geben den Stand seiner Website, seiner Dokumentation und seines Repositorys vom {{< compare-checked >}} wieder.

## Der wichtigste Unterschied {#the-main-difference}

cmux vereint alles in einer App auf Ihrem Mac. Jeder beliebige Agent läuft in einem eigenen Terminal. Ein Agent, der das Agent Client Protocol (ACP) verwendet, kann auch als Chat laufen, der seine Tool-Aufrufe und Diffs zeigt. cmux zeichnet einen Ring um jedes Pane, das Ihre Aufmerksamkeit erfordert. Ein Assistent namens Chief kann Agents starten und überwachen.

LeapMux trennt die Oberfläche von den Rechnern. Dieselbe Oberfläche läuft in der Desktop-App und in jedem Browser. Die Agents laufen auf Ihrem Computer, auf SSH-Hosts oder auf Rechnern hinter NAT, die eine ausgehende Verbindung zu einem Relay-Server aufbauen, den Sie hosten. LeapMux zeigt für jeden Agent, den es unterstützt, dieselbe Chat-Oberfläche.

Beide Tools erstellen Git-Worktrees, richten einen Remote-Rechner über SSH ein und zeigen Browser-Tabs, die Agents steuern können. In beiden Tools können Agents auch dann weiterlaufen, wenn Sie das Fenster schließen.

## Die Konzepte im Vergleich {#how-the-concepts-map}

{{< compare-table tool="cmux" >}}

## Wann cmux die richtige Wahl ist {#choose-cmux-when}

- Sie arbeiten auf einem Mac und möchten eine native App. cmux ist in Swift geschrieben, baut auf einem Rust-Kern auf und liest Ihre Ghostty-Konfiguration.
- Sie möchten auf Ihrem Mac Browser-Tabs mit Chrome-Erweiterungen und mit den Cookies Ihres eigenen Chrome-Browsers. LeapMux führt seinen Browser auf dem Rechner des Agents aus und importiert keine Cookies.
- Sie möchten sofort sehen, welches Pane Ihre Aufmerksamkeit erfordert. cmux zeichnet einen Ring darum. LeapMux zeigt einen Punkt auf dem Tab, und die linke Seitenleiste listet die Tabs auf, die auf Sie warten.
- Sie möchten, dass der Anbieter die Rechner hostet, auf denen Ihre Agents laufen. cmux verkauft Cloud-Rechner, und LeapMux hostet nichts.
- Sie möchten eine iPhone-App. Die App von cmux befindet sich in der Betaphase. LeapMux hat keine Smartphone-App, funktioniert aber im Browser eines Smartphones.
- Sie benötigen eine Open-Source-Lizenz. Die cmux-App verwendet die GPL 3.0 oder höher. LeapMux ist [quellverfügbar (source-available)](/docs/reference/legal/).

## Wann LeapMux die richtige Wahl ist {#choose-leapmux-when}

- Sie arbeiten unter Linux oder Windows, oder Sie möchten die vollständige Oberfläche in einem Browser. Die cmux-App benötigt einen Mac. Das Terminal-Programm `cmux-tui` läuft unter macOS und Linux und hat ein Web-Frontend. Die Website von cmux führt auch Windows auf, aber wir haben keinen Windows-Build gefunden.
- Ihre Agents laufen auf einem Rechner hinter NAT, und Sie möchten ihn von jedem Browser aus über ein Relay erreichen, das Sie hosten. Die cmux-App erreicht Ihre Rechner über SSH oder Tailscale. Das separate Programm `cmux-tui` kann auch Iroh oder ein verschlüsseltes Relay verwenden, das Sie selbst bauen und hosten.
- Sie möchten alle Serverkomponenten ohne kommerzielle Lizenz hosten. Der größte Teil der Serversoftware von cmux steht unter der BUSL 1.1. Sie verlangt für den Produktiveinsatz eine kommerzielle Lizenz, auch wenn Sie die Software selbst hosten. LeapMux erlaubt die interne Nutzung in einem Unternehmen.
- Sie möchten, dass mehrere Personen einen Server verwenden, jeweils mit eigener Anmeldung und privaten Workspaces.
- Sie möchten, dass ein neuer Agent standardmäßig um Genehmigung bittet. Ein neuer Chat in cmux startet mit Vollzugriff. Das können Sie mit einer Einstellung ändern. LeapMux deaktiviert Genehmigungen nie von sich aus, aber [einige wenige Agents](/docs/agents/permissions/#what-a-new-agent-can-do), zum Beispiel Pi, fragen nie nach.
- Sie möchten wissen, was mit jedem der {{< agent-provider-count >}} unterstützten Agents funktioniert, bevor Sie beginnen. Jede Zelle der [Funktionsmatrix der Agents](/docs/reference/agent-feature-matrix/) ist durch einen bestandenen End-to-End-Test belegt.

## Beide verwenden {#use-both}

Behalten Sie cmux als Ihr Terminal und verwenden Sie den Befehl `leapmux` in einem cmux-Pane, um Agents auf Ihren LeapMux-Rechnern zu starten und zu steuern. Der Befehl funktioniert in jedem Terminal. Die Seite [Die Befehlszeile verwenden](/docs/cli/cli-guide/) zeigt, wie Sie ihn installieren und sich anmelden.

## Von cmux umsteigen {#move-from-cmux}

LeapMux öffnet die Worktrees von cmux unverändert, weil sie gewöhnliche Git-Worktrees sind. Die Seite [Von tmux oder einem anderen Tool umsteigen](/docs/getting-started/migrating/) beschreibt die Schritte.
