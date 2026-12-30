---
title: "LeapMux und Orca"
description: "LeapMux im Vergleich mit Orca, der quelloffenen Desktop-App für parallele Coding-Agents: Remote-Rechner, Agents, Relays und wann welches Tool besser ist."
weight: 2
source_blob: d7e9bab88d689f649e172200c66b512462d342c6
---

Orca ist eine quelloffene Desktop-App, die mehrere Coding-Agents nebeneinander ausführt, jeden in einem eigenen Git-Worktree. LeapMux erfüllt dieselbe Aufgabe. Der wichtigste Unterschied ist das Relay: Bei LeapMux hosten Sie es selbst, und es verbindet Rechner hinter NAT mit der Desktop-App und mit jedem Browser.

Die Aussagen über Orca auf dieser Seite geben den Stand seiner Website, seiner Dokumentation und seines Repositorys vom {{< compare-checked >}} wieder.

## Der wichtigste Unterschied {#the-main-difference}

Orca vereint einen größeren Teil der Entwicklungsarbeit in einer App. Es hat einen Code-Editor, Notizen an Diff-Zeilen, Pull Requests, Issues, Plugins und Bots, die Aufträge aus Chat-Apps annehmen. Es hat Smartphone-Apps und einen Webclient, den Sie mit Ihrem eigenen Orca-Server koppeln.

LeapMux konzentriert sich stärker auf die Agents und die Rechner. Auf einem einzelnen Computer benötigt es keinen separaten Server. Für Rechner hinter NAT hosten Sie einen Relay-Server, und jeder Rechner baut eine ausgehende Verbindung zu ihm auf. Der Datenverkehr zwischen Ihrem Bildschirm und dem Rechner ist Ende-zu-Ende-verschlüsselt, mit einem hybriden Post-Quanten-Handshake. Was das Relay sehen kann und was nicht, beschreibt die Seite [Vertrauensmodell](/docs/security/trust-model/).

Beide Tools führen Agents auf Ihrem Computer aus, richten einen Remote-Rechner über SSH ein und zeigen Browser-Tabs, die Agents steuern können.

## Die Konzepte im Vergleich {#how-the-concepts-map}

{{< compare-table tool="orca" >}}

## Wann Orca die richtige Wahl ist {#choose-orca-when}

- Sie möchten mehr Agents. Orca kann 42 Agents einrichten und hat für 20 davon einen strukturierten Chat. LeapMux unterstützt {{< agent-provider-count >}} Agents.
- Sie möchten Apps für iOS und Android, mit Push-Benachrichtigungen und Diktierfunktion. Die Apps von Orca befinden sich in der Betaphase. LeapMux hat keine Smartphone-App, funktioniert aber im Browser eines Smartphones.
- Sie möchten Bots, die Aufträge aus Slack, Discord, Telegram, GitHub oder Linear oder über einen Webhook annehmen. LeapMux bietet geplante und prüfungsbasierte [Automatisierungen](/docs/automations/), aber keine Chat-Integrationen oder Webhooks.
- Sie möchten einen Editor, Notizen an Diff-Zeilen, Pull Requests oder Plugins in derselben App.
- Sie möchten, dass in einem neuen Worktree ein Setup-Skript ausgeführt wird oder dass er ignorierte Dateien wie `.env` erhält. LeapMux erstellt den Worktree ausschließlich aus Git.
- Sie benötigen eine Open-Source-Lizenz. Orca verwendet die MIT-Lizenz, und LeapMux ist [quellverfügbar (source-available)](/docs/reference/legal/).
- Sie möchten ein bereits veröffentlichtes Produkt mit einer großen Community. LeapMux ist eine Vorabversion.

## Wann LeapMux die richtige Wahl ist {#choose-leapmux-when}

- Ihre Agents laufen auf einem Rechner hinter NAT, und Sie möchten ihn ohne VPN von jedem Browser aus erreichen. Orca hat ebenfalls einen Webclient, aber dieser benötigt eine Netzwerkverbindung zum Orca-Server, zum Beispiel über Tailscale.
- Sie möchten das Relay selbst hosten. Orca hat ebenfalls ein Ende-zu-Ende-verschlüsseltes Relay. Orca betreibt es selbst, es erfordert ein Orca-Konto, und nur die Smartphone-App verwendet es.
- Ihre Agents laufen auf SSH-Hosts, und Sie möchten dort denselben Chat wie auf Ihrem eigenen Computer. In Orca ist ein Chat auf einem SSH-Host eine Ansicht des Terminals, in dem der Agent läuft, und nicht dessen strukturierter Chat.
- Sie möchten, dass ein neuer Agent standardmäßig um Genehmigung bittet. Orca startet die meisten Agents ohne Genehmigungsanfragen. Das können Sie mit einer Einstellung ändern. LeapMux deaktiviert Genehmigungen nie von sich aus, aber [einige wenige Agents](/docs/agents/permissions/#what-a-new-agent-can-do), zum Beispiel Pi, fragen nie nach.
- Sie möchten, dass mehrere Personen einen Server verwenden, jeweils mit eigener Anmeldung und privaten Workspaces.
- Sie möchten, dass keine Nutzungsberichte gesendet werden. Orca sendet Ereignisse zur Produktnutzung, sofern Sie das nicht deaktivieren, und LeapMux sendet keine.
- Sie möchten wissen, was mit jedem Agent funktioniert, bevor Sie beginnen. Jede Zelle der [Funktionsmatrix der Agents](/docs/reference/agent-feature-matrix/) ist durch einen bestandenen End-to-End-Test belegt.

## Von Orca umsteigen {#move-from-orca}

LeapMux öffnet die Worktrees von Orca unverändert, weil sie gewöhnliche Git-Worktrees sind. Die Seite [Von tmux oder einem anderen Tool umsteigen](/docs/getting-started/migrating/) beschreibt die Schritte.
