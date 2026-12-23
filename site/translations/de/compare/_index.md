---
title: "Vergleich"
description: "LeapMux im Vergleich mit tmux, Orca, Herdr, cmux, T3 Code und Paseo: was jedes Tool ist, wie viele Agents es ausführt und wann es die bessere Wahl ist."
breadcrumbs: false
cascade:
  type: docs
source_blob: 324ea5122a03ff9993096acada021f8e87c87197
---

LeapMux ist eines von mehreren Tools, die Coding-Agents parallel ausführen. Dieser Abschnitt vergleicht es mit sechs davon. Auf jeder Seite erfahren Sie, wann das andere Tool die bessere Wahl ist.

{{< cards >}}
  {{< card link="/compare/tmux/" title="LeapMux und tmux" icon="terminal" subtitle="Ein Terminal-Multiplexer, den viele für ihre Agents nutzen." >}}
  {{< card link="/compare/orca/" title="LeapMux und Orca" icon="view-grid" subtitle="Eine quelloffene Desktop-App für parallele Agents in Git-Worktrees." >}}
  {{< card link="/compare/herdr/" title="LeapMux und Herdr" icon="collection" subtitle="Eine App und ein Terminal-Multiplexer für Agents in Terminals, beide quelloffen." >}}
  {{< card link="/compare/cmux/" title="LeapMux und cmux" icon="desktop-computer" subtitle="Eine native Mac-App für Terminals, Agent-Chats und Browser-Tabs." >}}
  {{< card link="/compare/t3-code/" title="LeapMux und T3 Code" icon="chat-alt-2" subtitle="Eine quelloffene Oberfläche für Agents auf dem Desktop, im Web und auf dem Smartphone." >}}
  {{< card link="/compare/paseo/" title="LeapMux und Paseo" icon="device-mobile" subtitle="Eine quelloffene Umgebung für Agents auf dem Desktop, im Web und auf dem Smartphone." >}}
{{< /cards >}}

## Die kurze Antwort {#the-short-answer}

Wählen Sie **LeapMux**, wenn Ihre Agents auf Ihren eigenen Rechnern laufen, einige dieser Rechner hinter NAT liegen und Sie das Relay selbst hosten möchten. LeapMux ist auch die richtige Wahl für mehrere Personen auf einem Server, jeweils mit eigener Anmeldung und privaten Workspaces.

In diesen Fällen ist ein anderes Tool die bessere Wahl:

- **Sie benötigen eine Open-Source-Lizenz.** Alle sechs Tools haben eine für ihre Apps. LeapMux ist quellverfügbar (source-available).
- **Sie möchten eine native Smartphone-App.** Orca, Herdr, cmux, T3 Code und Paseo haben eine, und die Apps von Orca und cmux befinden sich in der Betaphase. LeapMux funktioniert im Browser eines Smartphones.
- **Sie möchten Pull Requests und einen Editor neben Ihren Agents.** Orca, T3 Code und Paseo haben beides. LeapMux hat keines von beiden: Den Pull Request erstellt ein Agent oder `gh`.
- **Sie möchten ein Setup-Skript für jeden neuen Worktree.** Orca, T3 Code und Paseo führen eines aus. Orca und Paseo kopieren außerdem Dateien, die Git ignoriert, zum Beispiel `.env`. LeapMux erstellt den Worktree ausschließlich aus Git.
- **Sie möchten ein fertiges Produkt mit einer großen Community.** LeapMux ist eine Vorabversion und ändert sich häufig.

## Die Anzahl der Agents {#the-number-of-agents}

LeapMux hat eine Chat-Ansicht für {{< agent-provider-count >}} Agents, und jede Zelle der [Funktionsmatrix der Agents](/docs/reference/agent-feature-matrix/) ist durch einen automatisierten End-to-End-Test belegt. Jeder andere Agent für die Befehlszeile läuft in einem Terminal-Tab. Einige der Tools unterstützen mehr Agents:

- Orca kann 42 Agents einrichten und hat für 20 davon einen strukturierten Chat.
- Paseo hat 11 integrierte Agents und einen Katalog mit 37 oder mehr Agents, die das Agent Client Protocol (ACP) verwenden.
- T3 Code hat 9 integrierte Agents und kann jeden Agent aus der ACP-Registry ausführen.
- Herdr, cmux und `tmux` führen beliebige Agents in einem Terminal aus. Die Terminal-App von Herdr zeigt den Status von 27 Agents an, und cmux zeigt Agents, die ACP verwenden, als Chat an.

## Was die einzelnen Tools sind {#what-each-tool-is}

{{< compare-table >}}

Die Aussagen über die anderen Tools geben den Stand ihrer eigenen Websites, Dokumentationen und Repositorys vom {{< compare-checked >}} wieder. Diese Produkte ändern sich. Prüfen Sie daher deren Websites, bevor Sie sich entscheiden.

## Nächste Schritte {#next-steps}

- [Schnellstart](/docs/getting-started/quick-start/): Bringen Sie in etwa fünf Minuten zwei Agents nebeneinander zum Laufen.
- [Von tmux oder einem anderen Tool umsteigen](/docs/getting-started/migrating/): Nehmen Sie Ihre Arbeit mit.
- [Vertrauensmodell](/docs/security/trust-model/): Lesen Sie, was das Relay sehen kann und was nicht.
