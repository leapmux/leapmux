---
title: "Was ist LeapMux?"
description: "LeapMux führt viele Coding-Agents nebeneinander auf Ihren eigenen Computern aus. Erfahren Sie, was es bietet, was es nicht ist und was Sie vorab benötigen."
type: docs
weight: 1
source_blob: b73b3fd866497ae93b4ca695c54ba916e0e5a9e3
---

LeapMux führt mehrere Coding-Agents nebeneinander auf Computern aus, die Ihnen gehören. Sie steuern alle Agents aus einem einzigen Fenster: in der Desktop-App oder in einem Webbrowser.

{{< screenshot src="hero-workspace" alt="Das LeapMux-Fenster: links eine Liste der Workspaces, in der Mitte der Chat eines Agents und ein Diff, unter dem Diff ein Terminal und rechts die geänderten Dateien" caption="Ein Workspace mit mehreren Agents, einem Diff, Terminals und den geänderten Dateien." >}}

## Welches Problem LeapMux löst {#the-problem-that-it-solves}

Ein einzelner Coding-Agent in einem Terminal funktioniert gut. Drei oder vier Agents überschreiben sich gegenseitig die Dateien, und Sie wissen nicht mehr, welches Terminal zu welchem Branch gehört. Außerdem übersehen Sie den Agent, der auf Ihre Antwort wartet. Nach einem Neustart müssen Sie alles noch einmal einrichten.

## Was LeapMux bietet {#what-you-get}

- **Eine Oberfläche für {{< agent-provider-count >}} Agents:** Claude Code, Codex, OpenCode und [die anderen unterstützten Agents](/agents/) verwenden dieselbe Chat-Oberfläche, mit Diffs, Fragen und Genehmigungen an denselben Stellen.
- **Ein Ordner und ein Branch für jeden Agent:** LeapMux kann jeden Agent in einem Git-Worktree starten. Das ist ein zweiter Ordner desselben Repositorys.
- **Ihre Tools neben dem Chat:** Terminals, Diffs, Browser-Tabs und gespeicherte Berichte öffnen sich in Kacheln, die Sie selbst anordnen.
- **Arbeit, die erhalten bleibt:** Nach einem Neustart sind Ihre Tabs, Ihr Layout und Ihre Unterhaltungen noch da.
- **Alle Ihre Rechner in einem Fenster:** Ein Agent kann auch auf einem Server oder einem anderen Computer laufen, und Sie können ihm von Ihrem Smartphone aus antworten. Der Datenverkehr zwischen Ihnen und Ihren Agents ist Ende-zu-Ende-verschlüsselt.
- **Automatisierungen und Befehlszeile:** Planen Sie Agents mit [Automatisierungen](/docs/automations/) oder starten Sie diese, wenn eine Prüfung fehlschlägt, oder steuern Sie Agents aus Skripten und CI mit dem Befehl `leapmux`.

## Was LeapMux nicht ist {#what-leapmux-is-not}

- **Kein KI-Modell und kein Abonnement:** LeapMux führt die Agents aus, die Sie installiert haben und bei denen Sie angemeldet sind, mit Ihren eigenen Abonnements und API-Schlüsseln.
- **Kein Cloud-Dienst:** LeapMux bewahrt Ihren Code und Ihre Chats auf Ihren eigenen Computern auf und sendet keine Telemetrie. Ihre Agents kommunizieren weiterhin mit den Anbietern ihrer Modelle, genau wie in einem Terminal.
- **Kein gemeinsamer Editor:** Ein Team kann einen LeapMux-Server gemeinsam verwenden, aber jede Person sieht nur ihre eigenen Workspaces.
- **Keine Sandbox:** Ein Agent hat denselben Zugriff auf Ihren Computer wie in Ihrem Terminal. Ein Worktree trennt die Dateien zweier Agents, aber er schränkt die Agents nicht ein.

## Was Sie beachten sollten {#what-to-expect}

- Der Computer, auf dem ein Agent läuft, darf nicht in den Ruhezustand wechseln, solange der Agent arbeitet.
- Sie benötigen Git, um jedem Agent einen eigenen Worktree zu geben. Aber auch ohne Git kann ein Agent in jedem beliebigen Ordner arbeiten.
- LeapMux ist eine Vorabversion. Befehle und Einstellungen können sich von einer Version zur nächsten ändern.

## Die Einrichtung Ihrem Coding-Agent überlassen {#let-your-coding-agent-set-it-up}

Wenn in Ihrem Terminal bereits ein Coding-Agent funktioniert, kann er LeapMux für Sie einrichten. Geben Sie ihm diesen Prompt:

{{< copy-prompt label="Ihren Coding-Agent bitten, LeapMux einzurichten" >}}
Lies https://leapmux.dev/agent-guide.md und hilf mir, das richtige LeapMux-Setup für meinen Rechner zu wählen, LeapMux zu installieren und meine erste Sitzung mit parallelen Coding-Agents zu starten.
{{< /copy-prompt >}}

## Nächste Schritte {#next-steps}

- [Schnellstart](/docs/getting-started/quick-start/): Installieren Sie LeapMux und führen Sie in etwa fünf Minuten zwei Agents aus.
- [Von tmux oder einem anderen Tool umsteigen](/docs/getting-started/migrating/): Erfahren Sie, wie Sie Ihre gewohnten Arbeitsschritte mit LeapMux erledigen.
