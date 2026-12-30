---
title: "LeapMux und Paseo"
description: "LeapMux im Vergleich mit Paseo, der quelloffenen Umgebung für Coding-Agents: Konten, Relays, SSH, Agents und wann welches Tool die bessere Wahl ist."
weight: 6
source_blob: e79b0caf241fb407aa574742f53db92066fa140a
---

Paseo ist eine quelloffene Entwicklungsumgebung für Coding-Agents. Ein Daemon läuft auf dem Rechner, auf dem Ihr Code liegt. Eine Desktop-App, eine Web-App, Smartphone-Apps und eine Befehlszeile verbinden sich mit dem Daemon. Von den Tools auf diesen Seiten hat Paseo mit LeapMux die größte Ähnlichkeit: Beide lassen die Agents auf Rechnern laufen, die Sie auswählen, und beide haben ein Relay, das Ende-zu-Ende-verschlüsselten Datenverkehr überträgt.

Die Aussagen über Paseo auf dieser Seite geben den Stand seiner Website, seiner Dokumentation und seiner Repositorys vom {{< compare-checked >}} wieder.

## Der wichtigste Unterschied {#the-main-difference}

Paseo verbindet Ihre Geräte mit einem oder mehreren Daemons. Ein Daemon kann mehrere Konten enthalten, und Sie können Teammitglieder mit eingeschränkten Berechtigungen einladen. Alle Konten eines Daemons teilen sich dessen Workspaces. Ein separates Programm, Paseo Hub, startet Agents über GitHub, Linear, Slack, Discord und Webhooks sowie nach Zeitplänen. Paseo hat außerdem einen Editor, Kommentare zu Diffs, Pull Requests, Sprachfunktionen und Plugins.

LeapMux benötigt keinen separaten Server, weder auf einem einzelnen Computer noch für Rechner, die Sie über SSH erreichen. Für Rechner hinter NAT und für mehrere Personen hosten Sie einen Server. Ihre Geräte und die Rechner, auf denen Agents laufen, verbinden sich mit ihm, und jede Person meldet sich an und hat private Workspaces. LeapMux hat einen Dateibetrachter, aber keinen Editor, und es hat keine Plugins. Es hat Browser-Tabs, die auch in einem Webbrowser funktionieren, gespeicherte Berichte und schwebende Fenster.

Keines der beiden Tools sendet Nutzungsberichte.

## Die Konzepte im Vergleich {#how-the-concepts-map}

{{< compare-table tool="paseo" >}}

## Wann Paseo die richtige Wahl ist {#choose-paseo-when}

- Sie möchten mehr Agents. Paseo hat 11 integrierte Agents, einen Katalog mit 37 oder mehr ACP-Agents und benutzerdefinierte Anbieter. LeapMux unterstützt {{< agent-provider-count >}} Agents.
- Sie möchten native Apps für iOS und Android, mit Spracheingabe und Push-Benachrichtigungen. LeapMux hat keine Smartphone-App, funktioniert aber im Browser eines Smartphones.
- Sie möchten Fernzugriff, ohne etwas selbst zu hosten. Paseo betreibt ein Relay, das kein Konto erfordert.
- Sie möchten, dass Teammitglieder dieselben Workspaces sehen und verwenden. LeapMux-Workspaces sind immer privat.
- Sie möchten einen Editor, Kommentare zu Diffs und Pull Requests im selben Fenster wie den Agent.
- Sie möchten Agents, die über GitHub, Linear, Slack oder Discord starten, oder Sie möchten Plugins oder ein TypeScript-SDK. LeapMux bietet geplante und prüfungsbasierte [Automatisierungen](/docs/automations/) auf Ihren Rechnern, aber keine Webhooks oder Chat-Integrationen.
- Sie möchten, dass in einem neuen Worktree ein Setup-Skript ausgeführt wird oder dass er ignorierte Dateien wie `.env` erhält. LeapMux erstellt den Worktree ausschließlich aus Git.
- Sie benötigen eine Open-Source-Lizenz. Paseo verwendet die Apache-2.0-Lizenz, und LeapMux ist [quellverfügbar (source-available)](/docs/reference/legal/).

## Wann LeapMux die richtige Wahl ist {#choose-leapmux-when}

- Sie möchten, dass ein selbst gehostetes Relay der normale Weg zu einem Rechner hinter NAT ist. Paseo kann ebenfalls ein Relay verwenden, das Sie hosten, aber das Standard-Relay betreibt Paseo selbst. In einer neuen Installation von Paseo ist das Relay deaktiviert.
- Sie möchten, dass mehrere Personen einen Server verwenden, jeweils mit privaten Workspaces und eigener Anmeldung, zum Beispiel mit einem Passkey oder über die Anmeldung Ihres Unternehmens.
- Sie möchten einen Rechner über SSH hinzufügen, ohne das Tool vorher dort zu installieren. Für SSH benötigt Paseo einen Daemon, den Sie auf diesem Rechner installiert und gestartet haben.
- Sie möchten Browser-Tabs in einem Webbrowser oder auf einem Smartphone, die Sie und ein Agent gemeinsam steuern. Die Browser-Tabs von Paseo funktionieren nur in dessen Desktop-App.
- Sie möchten einen Schlüsselaustausch, der auch vor zukünftigen Quantencomputern schützt. LeapMux verwendet einen hybriden Post-Quanten-Handshake, und das Relay von Paseo verwendet X25519. Die Einzelheiten beschreibt die Seite [Kryptografie](/docs/security/cryptography/).
- Sie möchten wissen, was mit jedem Agent funktioniert, bevor Sie beginnen. Jede Zelle der [Funktionsmatrix der Agents](/docs/reference/agent-feature-matrix/) ist durch einen bestandenen End-to-End-Test belegt.

## Von Paseo umsteigen {#move-from-paseo}

LeapMux öffnet die Worktrees von Paseo unverändert, weil sie gewöhnliche Git-Worktrees sind. Die Seite [Von tmux oder einem anderen Tool umsteigen](/docs/getting-started/migrating/) beschreibt die Schritte.
