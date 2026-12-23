---
title: "LeapMux und Herdr"
description: "LeapMux im Vergleich mit Herdr, der quelloffenen App und dem Multiplexer für Coding-Agents: Chat oder Terminal, Relay oder SSH und wann welches Tool besser ist."
weight: 3
source_blob: 136d56d0c3b2e8554c47a2eb33e291105f50d33e
---

Herdr ist eine Sammlung quelloffener Programme für Coding-Agents in Terminals. Die Herdr-App ist eine native Desktop-App. Herdr TUI ist ein älteres, separates Programm, das in einem Terminal läuft. LeapMux erfüllt eine ähnliche Aufgabe auf andere Weise: Es kommuniziert mit jedem Agent über dessen Protokoll und erreicht Rechner hinter NAT über ein Relay, das Sie hosten.

Die Aussagen über Herdr auf dieser Seite geben den Stand seiner Website, seiner Dokumentation und seiner Repositorys vom {{< compare-checked >}} wieder.

## Der wichtigste Unterschied {#the-main-difference}

Herdr führt jeden Agent in einem echten Terminal aus und lässt die Oberfläche des Agents unverändert. Andere Rechner erreicht Herdr über SSH, ohne Konto und ohne Relay. Ein Agent kann das Layout, die Panels und die Menüs der Herdr-App umgestalten.

LeapMux zeigt für jeden Agent dieselbe Chat-Oberfläche, mit dem Diff jeder Änderung und den Genehmigungsanfragen der Agents, die solche Anfragen stellen. Auch LeapMux verbindet sich ohne Konto über SSH mit anderen Rechnern. Wenn ein Rechner hinter NAT liegt, baut er eine ausgehende Verbindung zu einem Relay-Server auf, den Sie hosten. Der Datenverkehr über das Relay ist Ende-zu-Ende-verschlüsselt. Was das Relay trotzdem sehen kann, beschreibt die Seite [Vertrauensmodell](/docs/security/trust-model/).

Beide Tools richten einen SSH-Host für Sie ein, und bei beiden laufen die Agents dort weiter, wenn Ihr Computer im Ruhezustand ist.

## Die Konzepte im Vergleich {#how-the-concepts-map}

{{< compare-table tool="herdr" >}}

## Wann Herdr die richtige Wahl ist {#choose-herdr-when}

- Sie möchten jeden Agent in seiner eigenen, unveränderten Terminal-Oberfläche.
- Sie möchten eine App für iPhone, iPad oder Android, mit einer Liste der Agents, die auf Sie warten, und mit Diktierfunktion. LeapMux hat keine Smartphone-App, funktioniert aber im Browser eines Smartphones.
- Sie möchten, dass sich das Smartphone über SSH direkt mit jedem Rechner verbindet, ohne einen Server dazwischen. Mit LeapMux verbindet sich ein Smartphone über die Webadresse Ihres LeapMux-Servers.
- Sie möchten den Client selbst verändern, mit Layouts und Mods, die ein Agent schreibt, oder mit Plugins von Herdr TUI.
- Sie benötigen eine Open-Source-Lizenz. Herdr verwendet die Apache-2.0-Lizenz, und LeapMux ist [quellverfügbar (source-available)](/docs/reference/legal/).

## Wann LeapMux die richtige Wahl ist {#choose-leapmux-when}

- Sie möchten eine einheitliche Chat-Oberfläche für {{< agent-provider-count >}} Agents, mit Diffs, aus denen Sie in Ihren Nachrichten an den Agent zitieren können.
- Ihre Agents laufen auf einem Rechner hinter NAT, und Sie möchten darauf keinen SSH-Port öffnen.
- Sie möchten die vollständige Oberfläche in einem Browser, ohne etwas auf dem Computer zu installieren, vor dem Sie sitzen.
- Sie möchten, dass mehrere Personen einen Server verwenden, jeweils mit eigener Anmeldung und privaten Workspaces.
- Sie möchten Browser-Tabs, die Sie und ein Agent gemeinsam steuern, und Berichte, die als [Artifacts](/docs/workspace/artifacts/) erhalten bleiben.
- Sie möchten ein Skript, das für die Antwort eines Agents ein JSON-Schema vorschreibt. Beide Tools haben Befehle, die auf einen Agent warten und JSON ausgeben.
- Sie möchten, dass keine Nutzungsberichte gesendet werden. Die Herdr-App sendet einen anonymen Bericht pro Tag, sofern Sie das nicht deaktivieren, und LeapMux sendet keinen.

## Von Herdr umsteigen {#move-from-herdr}

LeapMux öffnet die Worktrees von Herdr unverändert, weil sie gewöhnliche Git-Worktrees sind. Die Seite [Von tmux oder einem anderen Tool umsteigen](/docs/getting-started/migrating/) beschreibt die Schritte.
