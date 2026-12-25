---
title: "Häufige Fragen"
description: "Häufige Fragen zu LeapMux kurz beantwortet: Kosten, Abonnements, Telemetrie, unterstützte Computer und Agents, Worktrees, Smartphones, andere Rechner und Daten."
type: docs
weight: 5
source_blob: 05dda64ec972fcbce79b75706a9f100e90b42e3f
---

Diese Seite gibt kurze Antworten auf häufige Fragen. Jede Antwort verweist auf die Seite mit den Einzelheiten.

## Kosten, Lizenz und Datenschutz {#cost-license-and-privacy}

### Verwendet LeapMux mein Claude- oder ChatGPT-Abonnement? {#does-leapmux-use-my-claude-or-chatgpt-subscription}

Ja. LeapMux führt das Agent-Programm aus, das Sie installiert haben und bei dem Sie angemeldet sind. Ein Abonnement oder ein API-Schlüssel funktioniert daher wie bisher. LeapMux selbst bietet kein Abonnement an und verkauft keine Tokens. Die Seite [Einen Agent starten](/docs/agents/start-an-agent/) zeigt, was Sie benötigen.

### Ist LeapMux kostenlos, und welche Lizenz hat es? {#is-leapmux-free-and-what-is-its-license}

LeapMux ist kostenlos, auch für die Arbeit innerhalb Ihres Unternehmens. Die Lizenz FSL-1.1-ALv2 ist quellverfügbar (source-available) und nicht Open Source. Sie dürfen LeapMux anderen nicht in einem kommerziellen Produkt anbieten, das mit LeapMux konkurriert. Jede Version steht nach zwei Jahren unter Apache 2.0. Die Seite [Rechtliches](/docs/reference/legal/) erklärt die Lizenz.

### Sendet LeapMux Telemetriedaten? {#does-leapmux-send-telemetry}

Nein. Die Software sendet keine Nutzungsberichte, keine Analysedaten und keine Absturzberichte an das Projekt. Die Seite [Datenschutz](/privacy/) führt die wenigen Anfragen auf, die einige Funktionen an andere Unternehmen senden.

### Kann der Hub meinen Code oder meine Chats lesen? {#can-the-hub-read-my-code-or-my-chats}

Der Hub ist der Server, der die Nachrichten zwischen Ihrer App und dem Rechner des Agents weiterleitet. Ein Hub, der diese Nachrichten nur beobachtet, kann sie nicht lesen, weil sie Ende-zu-Ende-verschlüsselt sind. Ein Hub, den jemand übernommen hat, kann in Ihrem Namen handeln. Die Seite [Vertrauensmodell](/docs/security/trust-model/) erklärt, warum.

## Installieren und einrichten {#install-and-set-up}

### Benötige ich einen Server? {#do-i-need-a-server}

Nein. LeapMux Desktop führt alles auf einem einzigen Computer aus. Ein Server hilft, wenn mehrere Personen LeapMux verwenden oder wenn Sie einen Rechner ohne SSH-Zugang verwenden müssen, während Ihr eigener Computer ausgeschaltet ist: siehe [Ein Setup wählen](/docs/getting-started/choose-a-setup/).

### Auf welchen Computern läuft LeapMux? {#which-computers-can-run-leapmux}

LeapMux läuft auf Macs mit Apple Silicon, unter Windows und unter Linux. Für einen Mac mit Intel-Prozessor gibt es keinen Download. Die Seite [LeapMux installieren](/docs/getting-started/installation/) führt die Systeme und die Prozessoren auf.

### Soll ich die Desktop-App oder einen Browser verwenden? {#should-i-use-the-desktop-app-or-a-browser}

Beide zeigen dieselbe Oberfläche. Die Desktop-App erfordert auf Ihrem eigenen Computer keine Anmeldung, und ein Browser funktioniert auf jedem Gerät. Wenn jemand anderes Ihren Hub betreibt, ist die Desktop-App sicherer, weil [sie keinen Code von diesem Hub ausführt](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from).

### Wie unterscheidet sich LeapMux von tmux und anderen Tools? {#how-does-leapmux-compare-with-tmux-and-other-tools}

`tmux` zeigt das Terminal jedes Agents. LeapMux zeigt einen Chat mit dem Diff jeder Bearbeitung und kann jedem Agent einen eigenen Git-Worktree geben. Die Seite [Vergleich](/compare/) behandelt sechs Tools und nennt die Fälle, in denen das jeweilige Tool die bessere Wahl ist.

### Welche Coding-Agents funktionieren mit LeapMux? {#which-coding-agents-work-with-leapmux}

LeapMux hat eine Chat-Ansicht für {{< agent-provider-count >}} Agents. Jeder andere Agent läuft in einem Terminal-Tab. Die Seite [Funktionsmatrix der Agents](/docs/reference/agent-feature-matrix/) zeigt, welche Funktionen bei welchem Agent funktionieren.

{{< agent-logos >}}

### Wie installiere ich einen Agent, und wie melde ich mich an? {#how-do-i-install-an-agent-and-sign-in}

Installieren Sie das Programm des Agents auf dem Rechner, auf dem der Agent laufen soll. Starten Sie es einmal in einem Terminal und melden Sie sich dort an. LeapMux verwendet diese Anmeldung. Unter [Unterstützte Agents](/agents/) finden Sie eine Seite für jeden Agent.

### Warum erscheint mein Agent nicht im Launcher? {#why-does-my-agent-not-appear-in-the-launcher}

LeapMux hat das Programm des Agents auf dem ausgewählten Rechner nicht gefunden. Prüfen Sie, ob der Befehl des Agents, zum Beispiel `claude`, dort in einem neuen Terminal funktioniert (unter Windows in PowerShell und nicht in WSL). Klicken Sie dann auf die Schaltfläche zum Aktualisieren neben dem Suchfeld der Agent-Liste. Die Seite [Probleme mit Agents und Terminals beheben](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) erklärt die anderen Ursachen.

### Wo trage ich einen API-Schlüssel oder eine andere Umgebungsvariable ein? {#where-do-i-put-an-api-key-or-another-environment-variable}

Tragen Sie die Variable in die Startdatei Ihrer Shell ein, zum Beispiel in `~/.zshrc`, und zwar auf dem Rechner, auf dem der Agent läuft. LeapMux startet jeden Agent über Ihre Shell. Ein neuer Agent erhält die Variable daher sofort, und ein laufender Agent erhält sie nach **Restart Agent…**. Falls das nicht geschieht, lesen Sie die Seite [Probleme mit Agents und Terminals beheben](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent).

### Kann ich zwei Konten oder einen anderen API-Endpunkt für einen Agent verwenden? {#can-i-use-two-accounts-or-another-api-endpoint-for-one-agent}

LeapMux hat dafür keine Einstellung, weil jeder Agent das Konto und den Endpunkt seines eigenen Programms verwendet. Legen Sie einen anderen Endpunkt in der Konfiguration dieses Programms oder mit einer Variablen in der Startdatei Ihrer Shell fest. Um gleichzeitig ein zweites Konto zu verwenden, führen Sie den Agent auf einem [zweiten Rechner](/docs/machines/ssh-hosts/) aus.

### Wie aktualisiere oder entferne ich LeapMux? {#how-do-i-update-or-remove-leapmux}

LeapMux Desktop aktualisiert sich nicht selbst. Installieren Sie die neue Version über die alte oder führen Sie `brew upgrade` aus, wenn Sie LeapMux mit Homebrew installiert haben. Die Seite [LeapMux installieren](/docs/getting-started/installation/) enthält die Schritte für jedes System, auch für das Entfernen.

## Mit Agents arbeiten {#work-with-agents}

### Was kann ein Agent tun, ohne mich zu fragen? {#what-can-an-agent-do-without-asking-me}

Das hängt vom Agent und von seinem Modus ab, den der Launcher vor dem Start anzeigt. LeapMux schaltet Genehmigungen nie von sich aus ab, aber bei einigen Agents, zum Beispiel Pi, gibt es keine Genehmigungen. Die Seite [Berechtigungen und Genehmigungen](/docs/agents/permissions/) erklärt die Modi.

### Überschreiben sich meine Agents gegenseitig die Dateien? {#do-my-agents-overwrite-each-others-files}

Das kann geschehen, wenn sie im selben Ordner arbeiten. Wählen Sie im Launcher **Create New Worktree**, um einem Agent eigene Dateien und einen eigenen Branch zu geben. Die Seite [Worktrees und Branches](/docs/workspace/worktrees-and-branches/) zeigt, wie das geht.

### Warum hat mein neuer Worktree keine `.env` und kein `node_modules`? {#why-does-my-new-worktree-have-no-env-and-no-node_modules}

Ein neuer Worktree enthält nur die Dateien, die Sie committet haben, und LeapMux kopiert die ignorierten Dateien nicht. Bitten Sie den Agent, zuerst `.env` zu kopieren und die Abhängigkeiten zu installieren. Der Abschnitt [Einen neuen Worktree vorbereiten](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) enthält eine Nachricht, die Sie einfügen können.

### Wie sende ich dem Agent Kommentare zu einer Änderung? {#how-do-i-send-comments-on-a-change-to-the-agent}

Öffnen Sie den Diff, wählen Sie die Zeilen aus, klicken Sie auf **Comment** und schreiben Sie Ihren Kommentar. Mit einer einzigen Schaltfläche senden Sie dem Agent alle Ihre Kommentare. Die Seite [Eine Änderung prüfen und Kommentare senden](/docs/guides/review-a-change/) zeigt jeden Schritt.

### Wie zeige ich dem Agent eine defekte Schaltfläche? {#how-do-i-show-the-agent-a-broken-button}

Öffnen Sie die Seite in einem Browser-Tab von LeapMux, zeigen Sie auf die Schaltfläche und senden Sie sie mit einer Anmerkung an den Agent. Die Seite [Auf ein Seitenelement zeigen und es korrigieren lassen](/docs/guides/fix-a-page-element/) zeigt jeden Schritt.

### Wie öffne ich einen Pull Request? {#how-do-i-open-a-pull-request}

LeapMux hat keine Funktion für Pull Requests. Bitten Sie den Agent, den Pull Request zu öffnen, oder führen Sie ein Tool wie `gh pr create` in einem Terminal-Tab aus. Die Seite [Eine Änderung prüfen und Kommentare senden](/docs/guides/review-a-change/) zeigt den Weg vom Diff zum Pull Request.

### Woran erkenne ich, dass ein Agent mich braucht? {#how-do-i-know-that-an-agent-needs-me}

Die linke Seitenleiste führt jeden Tab auf, der auf Sie wartet, und `⇧⌘A` / `Ctrl+Shift+A` bringt Sie zum nächsten. LeapMux spielt außerdem einen Ton ab, wenn ein Agent fertig ist oder Sie etwas fragt. Push-Nachrichten an ein Smartphone sendet LeapMux nicht. Siehe [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/).

### Wie entferne ich alte Worktrees, die meine Festplatte füllen? {#how-do-i-remove-old-worktrees-that-fill-my-disk}

In einem LeapMux-Terminal gibt `leapmux worktree list` die Worktrees eines Repositorys aus, und `leapmux worktree remove <path>` löscht einen davon zusammen mit seinem Branch. Der Befehl verweigert das Löschen, wenn dabei nicht committete Änderungen oder Commits verloren gingen, die es sonst nirgends gibt. Der Abschnitt [Alte Worktrees aufräumen](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees) zeigt, wie Sie das in der App erledigen.

## Andere Geräte, Rechner und Personen {#other-devices-machines-and-people}

### Laufen meine Agents weiter, wenn LeapMux geschlossen wird oder mein Laptop in den Ruhezustand wechselt? {#do-my-agents-keep-running-when-i-close-leapmux-or-when-my-laptop-sleeps}

Wenn Sie das Fenster von LeapMux Desktop schließen, stoppen seine Agents, es sei denn, Sie haben **Tray icon** aktiviert (**Menu bar icon** auf einem Mac). Wenn der Computer, auf dem ein Agent läuft, in den Ruhezustand wechselt, wartet der Agent, bis der Computer wieder aufwacht. Die Seite [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/) behandelt jeden Fall.

### Was ist nach einem Neustart des Computers wieder da? {#what-comes-back-after-i-restart-the-computer}

Ihre Workspaces, Tabs und Chats sind wieder da, und jeder Agent setzt seine Unterhaltung fort. Eine Shell und die Programme darin enden mit dem Neustart, aber der Tab behält den letzten Bildschirminhalt. Die Seite [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/) enthält die Einzelheiten.

### Kann ich LeapMux auf meinem Smartphone verwenden? {#can-i-use-leapmux-from-my-phone}

Ja, im Webbrowser des Smartphones. Das Smartphone muss den Computer erreichen können, auf dem LeapMux läuft, und Sie legen vorher ein Passwort fest. Die Seite [Ein Smartphone oder einen anderen Computer verwenden](/docs/machines/phone-and-other-devices/) enthält die Schritte.

### Kann ich einen Rechner hinter NAT oder einer Firewall verwenden? {#can-i-use-a-machine-behind-nat-or-a-firewall}

Ja. Der Rechner baut eine ausgehende Verbindung zu einem Hub auf, den Sie betreiben. Sie öffnen also keinen Port auf dem Rechner. Die Seite [Einen Rechner ohne SSH-Zugang hinzufügen](/docs/machines/outbound-worker/) enthält die Schritte.

### Können andere Personen meine LeapMux-Instanz verwenden? {#can-other-people-use-my-leapmux}

LeapMux Desktop und `leapmux up` haben ein einziges Konto für eine Person. Für mehrere Personen betreiben Sie einen Hub und erstellen für jede Person ein Konto. Die Personen können die Workspaces der anderen nicht sehen: siehe [Einen Hub auf Ihrem Server betreiben](/docs/guides/host-a-hub/).

## Daten und Probleme {#data-and-problems}

### Wo speichert LeapMux meine Daten? {#where-does-leapmux-keep-my-data}

Auf Ihren eigenen Rechnern: unter macOS und Linux in `~/.local/share/leapmux` und unter Windows in `%LOCALAPPDATA%\leapmux\data`. Auf dem Rechner, auf dem Ihre Agents laufen, liegen die Chats und die Ausgabe der Terminals. Die Seite [Verschlüsselung und Daten](/docs/security/encryption-and-data/) führt auf, was wo liegt.

### Ist LeapMux bereit für die tägliche Arbeit? {#is-leapmux-ready-for-daily-work}

LeapMux ist eine Vorabversion, und eine neue Version kann Befehle und Einstellungen ändern. Sichern Sie Ihre Daten, bevor Sie LeapMux aktualisieren. Die Seite [Aktualisieren, sichern und entfernen](/docs/self-hosting/upgrade-backup-remove/) zeigt, wie das geht.

### Was mache ich, wenn etwas nicht funktioniert? {#what-do-i-do-when-something-does-not-work}

Suchen Sie das Symptom unter [Fehlerbehebung](/docs/troubleshooting/). Dort steht auch, wo die Logs liegen. Wenn Ihnen die Seite nicht hilft, melden Sie den Fehler in den [GitHub Issues](https://github.com/leapmux/leapmux/issues) oder stellen Sie eine Frage in den [GitHub Discussions](https://github.com/leapmux/leapmux/discussions).
