---
title: "LeapMux und T3 Code"
description: "LeapMux im Vergleich mit T3 Code, der quelloffenen Oberfläche für Coding-Agents: Fernzugriff, Verschlüsselung, Layout und wann welches Tool besser ist."
weight: 5
source_blob: a226f182c308a3330793bc584a0b74459abf23a0
---

T3 Code ist eine quelloffene Oberfläche für Coding-Agents. Ein T3-Code-Server läuft auf dem Rechner, auf dem Ihr Code liegt, und eine Desktop-App, eine Web-App und Smartphone-Apps zeigen dieselben Threads. LeapMux ist ähnlich aufgebaut. Der wichtigste Unterschied ist der Weg, auf dem Sie Ihren Rechner von außen erreichen: Sie hosten das LeapMux-Relay selbst, und der Datenverkehr darüber ist Ende-zu-Ende-verschlüsselt.

Die Aussagen über T3 Code auf dieser Seite geben den Stand seiner Website, seiner Dokumentation und seines Repositorys vom {{< compare-checked >}} wieder.

## Der wichtigste Unterschied {#the-main-difference}

Bei T3 Code steht immer eine einzelne Unterhaltung im Mittelpunkt. Jede Aufgabe ist ein Thread, und ein Thread kann einen eigenen Git-Worktree, Terminals, einen Browser und den Pull Request haben, der daraus entsteht. Für den Zugriff von einem anderen Gerät bietet T3 Code den Dienst T3 Connect an. Dieser Dienst des Anbieters erfordert ein Konto und verwendet einen Cloudflare-Tunnel. Die Dokumentation des Dienstes beschreibt die Verschlüsselung jeder einzelnen Netzwerkverbindung, aber keine Verschlüsselung von Ihrem Gerät bis zu Ihrem Rechner. Ohne T3 Connect funktioniert T3 Code über ein LAN, Tailscale oder SSH.

LeapMux ist auf viele Agents auf einem Bildschirm ausgelegt. Die Tabs teilen sich das Fenster in aufgeteilten Kacheln, Rastern und schwebenden Fenstern. Auf einem einzelnen Computer benötigt LeapMux keinen separaten Server. Für den Zugriff von außen hosten Sie einen Relay-Server, und jeder Rechner baut eine ausgehende Verbindung zu ihm auf. Ihre App und der Rechner richten über das Relay einen Ende-zu-Ende-verschlüsselten Kanal ein. Was das Relay trotzdem sehen kann, beschreibt die Seite [Vertrauensmodell](/docs/security/trust-model/).

Beide Tools richten einen SSH-Host für Sie ein, und beide übertragen Browser-Tabs vom Rechner des Agents auf Ihr Gerät.

## Die Konzepte im Vergleich {#how-the-concepts-map}

{{< compare-table tool="t3-code" >}}

## Wann T3 Code die richtige Wahl ist {#choose-t3-code-when}

- Sie möchten native Apps für iOS und Android, die Sie benachrichtigen, wenn ein Agent fertig ist oder eine Antwort benötigt. LeapMux hat keine Smartphone-App, funktioniert aber im Browser eines Smartphones.
- Sie möchten Fernzugriff, ohne etwas selbst zu hosten. T3 Connect erfordert ein Konto und ist für bis zu drei Rechner kostenlos.
- Sie möchten Pull Requests in derselben App prüfen und mergen, in der Ihre Agents laufen, und dort auch Issues verwalten.
- Sie möchten einen Agent, den LeapMux nicht unterstützt. T3 Code hat 9 integrierte Agents und führt auch Agents aus der ACP-Registry aus. LeapMux unterstützt {{< agent-provider-count >}} Agents.
- Sie möchten den Agent mitten in einer Unterhaltung wechseln, zum Beispiel von Claude zu Codex. In LeapMux behält jeder Tab seinen Agent, und Sie übergeben die Arbeit an einen neuen Tab.
- Sie möchten eine Unterhaltung zusammen mit ihren nicht committeten Änderungen auf einen anderen Rechner verschieben.
- Sie möchten, dass in einem neuen Worktree ein Setup-Skript ausgeführt wird. LeapMux erstellt den Worktree ausschließlich aus Git.
- Sie entwickeln mobile Apps und möchten Gerätesimulatoren neben der Unterhaltung.
- Sie benötigen eine Open-Source-Lizenz. T3 Code verwendet die MIT-Lizenz, und LeapMux ist [quellverfügbar (source-available)](/docs/reference/legal/).

## Wann LeapMux die richtige Wahl ist {#choose-leapmux-when}

- Ihre Agents laufen auf einem Rechner hinter NAT, und Sie möchten das Relay selbst hosten, mit Ende-zu-Ende-Verschlüsselung zwischen Ihrer App und diesem Rechner. Bei T3 Code verwenden Sie den Dienst T3 Connect des Anbieters oder ein VPN wie Tailscale.
- Sie möchten viele Agents auf einem Bildschirm, nebeneinander und in schwebenden Fenstern.
- Sie möchten, dass mehrere Personen einen Server verwenden, jeweils mit eigener Anmeldung und privaten Workspaces. T3 Code kann einen einzelnen Thread für einen Gast freigeben, der kein Konto benötigt. Diese Funktion ist experimentell, und der Link funktioniert 24 Stunden lang.
- Sie möchten, dass ein neuer Agent standardmäßig um Genehmigung bittet. Ein neuer Thread in T3 Code startet mit Vollzugriff. Das können Sie mit einer Einstellung ändern. LeapMux deaktiviert Genehmigungen nie von sich aus, aber [einige wenige Agents](/docs/agents/permissions/#what-a-new-agent-can-do), zum Beispiel Pi, fragen nie nach.
- Sie möchten, dass keine Nutzungsberichte gesendet werden. T3 Code sendet Nutzungsereignisse, sofern Sie das nicht deaktivieren, und LeapMux sendet keine.
- Sie möchten wissen, was mit jedem Agent funktioniert, bevor Sie beginnen. Jede Zelle der [Funktionsmatrix der Agents](/docs/reference/agent-feature-matrix/) ist durch einen bestandenen End-to-End-Test belegt.

## Von T3 Code umsteigen {#move-from-t3-code}

LeapMux öffnet die Worktrees von T3 Code unverändert, weil sie gewöhnliche Git-Worktrees sind. Die Seite [Von tmux oder einem anderen Tool umsteigen](/docs/getting-started/migrating/) beschreibt die Schritte.
