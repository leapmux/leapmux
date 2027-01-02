---
title: "Glossar"
description: "Was die Begriffe in LeapMux und seiner Dokumentation bedeuten, von Agent bis Worktree. Jeder Eintrag enthält eine kurze Definition und einen Link."
type: docs
weight: 6
source_blob: 215f29a95ac1fbcf8297f9ac09294519ddc8ac5d
---

Diese Seite definiert die Begriffe, die LeapMux und seine Dokumentation verwenden. Jeder Eintrag verweist auf die Seite mit den Einzelheiten.

## A {#a}

### Active client (aktiver Client) {#active-client}

Das eine Fenster oder der eine Tab Ihres Webbrowsers, in dem Sie LeapMux zuletzt verwendet haben, gleich auf welchem Ihrer Geräte. Nur der aktive Client spielt den Ton ab, wenn ein Agent einen Durchgang beendet. Siehe [Hören, wenn ein Durchgang endet](/docs/workspace/attention/#hear-when-a-turn-ends).

### Agent {#agent}

Ein Programm, das für Sie Code schreibt und Befehle ausführt, zum Beispiel Claude Code oder Codex. LeapMux führt {{< agent-provider-count >}} verschiedene Agents aus, jeden in einem eigenen Agent-Tab, und verwendet den Befehl, den Sie auf dem Rechner installiert haben. Siehe [Mit einem Agent chatten](/docs/agents/chat/).

### Agent Skill {#agent-skill}

Eine Datei mit Anweisungen, die einem Agent eine Aufgabe beibringt, zum Beispiel wie er Arbeit auf mehrere Agents aufteilt. LeapMux enthält eine Reihe von Agent Skills. Siehe [Agent Skills](/docs/cli/agent-skills/).

### App {#app}

Ein Programm, das um Zugriff auf Ihr LeapMux-Konto bittet, zum Beispiel der Befehl `leapmux` oder ein Tool, das Sie geschrieben haben. Sie erteilen oder verweigern ihm die Berechtigungen auf einer [Zustimmungsseite](#consent-page). Siehe [Konto und verbundene Apps](/docs/preferences/account/).

### App registration (App-Registrierung) {#app-registration}

Der Eintrag auf einem Hub, der eine [App](#app) beschreibt: ihren Namen, die Adressen, zu denen sie zurückkehren darf, und die Berechtigungen, um die sie bitten darf. Eine App, die Sie selbst registriert haben, ist nur für Sie sichtbar, und eine Hub-weite App eines Administrators ist für alle sichtbar. Siehe [App-Autorisierung](/docs/self-hosting/app-authorization/).

### Approval prompt (Genehmigungsanfrage) {#approval-prompt}

Die Nachricht über dem Composer, in der ein Agent fragt, ob er etwas tun darf, zum Beispiel einen Befehl ausführen. Der Agent wartet, bis Sie antworten. Siehe [Berechtigungen und Genehmigungen](/docs/agents/permissions/#answer-an-approval-prompt).

### Artifact (Artefakt) {#artifact}

Ein Dokument, das ein Agent oder ein Skript in LeapMux speichert, zum Beispiel ein Bericht, ein Diagramm, eine Tabelle, ein Bild oder eine Webseite. Jede Änderung erzeugt eine neue Version. Siehe [Artefakte](/docs/workspace/artifacts/).

### Artifact group (Artefakt-Gruppe) {#artifact-group}

Ein Ordner mit zusammengehörigen [Artefakten](#artifact), zum Beispiel den Screenshots und dem Bericht eines Testlaufs. Er kann Untergruppen enthalten, und jedes Artefakt darin behält seine eigenen Versionen. Siehe [Artefakt-Gruppen](/docs/workspace/artifact-groups/).

### Automation (Automatisierung) {#automation}

Eine wiederkehrende Aufgabe auf einem Ihrer Worker, die einen Coding-Agent nach einem Zeitplan oder bei einem fehlgeschlagenen Prüfbefehl startet. Jede Automatisierung hat ihren eigenen Workspace und führt eine Liste ihrer Ausführungen. Siehe [Automatisierungen](/docs/automations/).

## B {#b}

### Branch prefix (Branch-Präfix) {#branch-prefix}

Der feste Anfang der Branch-Namen, die eine [Automatisierung](#automation) bei Verwendung von **Create New Worktree** oder **Create New Branch** für jede Ausführung erzeugt, zum Beispiel `automation/ci`. Siehe [Eine Automatisierung erstellen](/docs/automations/create-an-automation/).

### Browser tab (Browser-Tab) {#browser-tab}

Ein Tab, der eine Webseite zeigt. Der Browser läuft auf einem Ihrer Rechner. Die Seite kann daher vom `localhost` dieses Rechners kommen, und sowohl Sie als auch ein Agent können sie verwenden. Siehe [Browser-Tabs](/docs/workspace/browser/).

## C {#c}

### Channel (Kanal) {#channel}

Die verschlüsselte Verbindung zwischen Ihrer App und einem Worker. Der Hub leitet die Daten des Kanals weiter, kann sie aber nicht lesen. Siehe [Kryptografie](/docs/security/cryptography/).

### Checkout {#checkout}

Ein Verzeichnis mit einer Arbeitskopie eines Git-Repositorys. Es ist entweder der Haupt-Checkout, den `git clone` erstellt hat, oder ein verknüpfter [Worktree](#worktree). Siehe [Worktrees und Branches](/docs/workspace/worktrees-and-branches/).

### Child tab (untergeordneter Tab) {#child-tab}

Ein Tab, der zu einem anderen Tab gehört, zum Beispiel ein zweiter Agent, den der erste Agent geöffnet hat. Die Seitenleiste zeigt ihn unter seinem übergeordneten Tab. Wenn Sie den übergeordneten Tab schließen, wird auch der untergeordnete Tab geschlossen. Siehe [Einen Tab öffnen](/docs/workspace/open-a-tab/#open-a-child-tab).

### Composer {#composer}

Das Nachrichtenfeld unter einem Chat, mit dem Menü **+**, der Schaltfläche **Send** und der Statusleiste. Siehe [Mit einem Agent chatten](/docs/agents/chat/).

### Condition (Bedingung) {#condition}

Ein optionaler **Only if**-Shell-Befehl einer [Automatisierung](#automation), der vor jeder geplanten oder durch eine Prüfung ausgelösten Ausführung läuft. Exit-Code `0` erlaubt die Ausführung, `1` überspringt sie und `2` oder höher ist ein Fehler. Siehe [Prüfungen und Bedingungen](/docs/automations/checks/).

### Connected app (verbundene App) {#connected-app}

Eine [App](#app), der Sie erlaubt haben, Ihr Konto zu verwenden. Sie hat für jeden Rechner, auf dem sie läuft, eigene Zugangsdaten. Sie können daher den Zugriff eines einzelnen Rechners beenden. Siehe [Konto und verbundene Apps](/docs/preferences/account/#connected-apps).

### Consent page (Zustimmungsseite) {#consent-page}

Die Seite, auf der Ihr Hub zeigt, worum eine [App](#app) bittet, mit den Schaltflächen **Deny** und **Allow**. Siehe [Konto und verbundene Apps](/docs/preferences/account/#decide-whether-to-allow-an-app).

## D {#d}

### Delegation token (Delegierungstoken) {#delegation-token}

Die Zugangsdaten, mit denen der Befehl `leapmux` in den Tabs eines Workers ohne Anmeldung funktioniert. Der Worker hat ein einziges Token für alle seine Agents und Terminals. Das Token handelt auf allen Ihren Workern und in allen Ihren Workspaces in Ihrem Namen, aber es kann weder Ihr Konto ändern noch den Hub oder einen Worker verwalten. Es wird ungültig, wenn der letzte Agent oder das letzte Terminal auf dem Worker geschlossen wird. Siehe [Anmeldung und erhöhte Berechtigung](/docs/security/authentication/).

### Distributed mode (Distributed-Modus) {#distributed-mode}

Die Art, LeapMux mit einem Hub auf einem Computer und Workern auf anderen Computern zu betreiben. Das Gegenteil ist der [Solo-Modus](#solo-mode). Siehe [Ein Setup wählen](/docs/getting-started/choose-a-setup/).

### Draft (Entwurf) {#draft}

Ein neuer Tab, den Sie noch nicht gestartet haben. LeapMux speichert den Text und die gewählten Optionen des Entwurfs in diesem Browser, höchstens 30 Tage lang. Siehe [Einen Tab öffnen](/docs/workspace/open-a-tab/#drafts).

## E {#e}

### Effort (Denkaufwand) {#effort}

Die Einstellung dafür, wie viel ein Agent nachdenkt, bevor er handelt. Die möglichen Stufen hängen vom Modell ab. Siehe [Mit einem Agent chatten](/docs/agents/chat/#effort).

### Elevation (erhöhte Berechtigung) {#elevation}

Die {{< duration elevation-window >}} nach der Bestätigung Ihrer Identität, in denen LeapMux sicherheitsrelevante Änderungen wie ein neues Passwort erlaubt. Sie bestätigen mit Ihrem Passwort oder Ihrem Passkey. Bei einem Konto, das weder ein Passwort noch einen Passkey hat, melden Sie sich erneut beim verknüpften Anbieter an. Die Bestätigung heißt auch Step-up. Siehe [Anmeldung und erhöhte Berechtigung](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).

### End-to-end encryption (Ende-zu-Ende-Verschlüsselung) {#end-to-end-encryption}

Die Verschlüsselung von Ihrer App bis zu Ihrem Worker, sodass der Hub dazwischen Ihre Chats, Terminals und Dateien nicht lesen kann. Sie verwendet Algorithmen, die auch Quantencomputern standhalten. Siehe [Vertrauensmodell](/docs/security/trust-model/).

### Event (Ereignis) {#event}

Ein Zeitplan oder ein Prüfbefehl unter **Starts on**, der eine [Ausführung](#run) einer [Automatisierung](#automation) startet. Mehrere Ereignisse in einer Automatisierung wirken wie ein ODER. Siehe [Eine Automatisierung erstellen](/docs/automations/create-an-automation/).

## F {#f}

### Floating window (schwebendes Fenster) {#floating-window}

Ein Fenster innerhalb von LeapMux, das über den Kacheln liegt und das Sie verschieben und in der Größe ändern können. Es enthält Tabs und kann eigene Kacheln haben. Siehe [Kacheln und schwebende Fenster](/docs/workspace/layout/#float-a-tab-above-the-tiles).

### Frontend {#frontend}

Der Teil von LeapMux, den Sie sehen: die Webseite in Ihrem Browser oder das Fenster von LeapMux Desktop. Siehe [So funktioniert LeapMux](/docs/getting-started/how-it-works/).

## G {#g}

### Gateway Worker (Gateway-Worker) {#gateway-worker}

Der Worker, der die SSH-Verbindung zu einem anderen Rechner öffnet. Er verwendet die SSH-Schlüssel und die SSH-Konfiguration seines eigenen Computers. Siehe [Einen Rechner über SSH hinzufügen](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh).

### Git mode (Git-Modus) {#git-mode}

Die Auswahl im Launcher, die festlegt, wo ein neuer Tab arbeitet: in dem Ordner, den Sie ausgewählt haben, auf einem anderen Branch oder in einem [Worktree](#worktree). **Use Current State** ist der Standard. Siehe [Worktrees und Branches](/docs/workspace/worktrees-and-branches/#the-five-git-modes).

### Grid (Raster) {#grid}

Eine Kachel, die in Zeilen und Spalten geteilt ist, höchstens 20 mal 20. Siehe [Kacheln und schwebende Fenster](/docs/workspace/layout/#make-a-grid).

## H {#h}

### Hub {#hub}

Der Server, der Ihre Browser mit Ihren Workern verbindet. Er speichert die Konten, die Workspaces und das Layout. Ihre Chats, Ihre Dateien, die Titel Ihrer Workspaces und das gemeinsame Gedächtnis sieht er nur in verschlüsselter Form. Siehe [So funktioniert LeapMux](/docs/getting-started/how-it-works/).

## I {#i}

### Input queue (Eingabewarteschlange) {#input-queue}

Die Liste der Nachrichten, die auf einen Agent warten. Sie können ihre Reihenfolge ändern, sie bearbeiten, sie planen und die Warteschlange anhalten. Siehe [Nachrichten einreihen, planen und zum Nachsteuern nutzen](/docs/agents/input-queue/).

## L {#l}

### Landmark (Orientierungspunkt) {#landmark}

Eine Stelle in einem Chat, zu der Sie springen können, zum Beispiel eine Ihrer Nachrichten, ein Fehler oder das Ende eines Durchgangs. Siehe [Eine Stelle in einem langen Chat finden](/docs/agents/transcript-navigation/).

### Launch defaults (Startstandards) {#launch-defaults}

Ihre kontoweiten Einstellungen für Start-Agent, Modell, Denkaufwand und Berechtigungen unter **Preferences → Agents** für neue Agent-Tabs, Agents, die von anderen Agents geöffnet werden, und neue Automatisierungen. Siehe [Startstandards](/docs/agents/permissions/#launch-defaults).

### Launcher {#launcher}

Das Formular, das einen Agent, ein Terminal oder einen Browser-Tab öffnet. Darin wählen Sie den Rechner, den Ordner und die Optionen. Siehe [Einen Agent starten](/docs/agents/start-an-agent/).

### `leapmux` command (Befehl) {#leapmux-command}

Die Befehlszeile von LeapMux. Damit erledigen Sie in einer Shell, was Sie in der App tun, und `lmx` ist der Kurzname. In einem Tab in LeapMux ist der Befehl bereits vorhanden, außer bei der `.AppImage`-Datei von LeapMux Desktop. Siehe [Die Befehlszeile verwenden](/docs/cli/cli-guide/).

### LeapMux Desktop {#leapmux-desktop}

Die App für macOS, Windows und Linux. Sie kann alles auf Ihrem Computer ausführen oder sich mit einem Hub auf einem anderen Computer verbinden. Siehe [LeapMux installieren](/docs/getting-started/installation/).

### Local Worker (lokaler Worker) {#local-worker}

Der Worker, den LeapMux Desktop auf Ihrem Computer ausführen kann, während Sie einen Remote-Hub verwenden. Sie aktivieren ihn mit **Run local Worker on this device**. Siehe [Einstellungen](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub).

## N {#n}

### Network Worker (Netzwerk-Worker) {#network-worker}

Ein zweiter Worker, dessen Netzwerk ein Browser-Tab verwendet, während der Browser selbst auf einem anderen Worker läuft. Siehe [Browser-Tabs](/docs/workspace/browser/#use-the-network-of-another-machine).

## P {#p}

### Permission (Berechtigung) {#permission}

Eine einzelne Sache, die eine [App](#app) mit Ihrem Konto tun darf, zum Beispiel `file:read` oder `terminal:write`. Der Fachbegriff ist „Scope“. Eine Berechtigung gibt einer App nie mehr Rechte, als Sie selbst haben. Siehe [App-Autorisierung](/docs/self-hosting/app-authorization/#permissions).

### Permission mode (Berechtigungsmodus) {#permission-mode}

Die Einstellung eines Agents, die festlegt, wann er Sie fragt, bevor er handelt. Jeder Agent hat eigene Modi. Siehe [Berechtigungen und Genehmigungen](/docs/agents/permissions/).

### Permission preset (Voreinstellung für Berechtigungen) {#permission-preset}

Eine Auswahl, die alle Berechtigungseinstellungen eines Agents in einem Schritt festlegt, unabhängig davon, wie der Agent sie nennt. Beispiele sind **Smart permissions** und **Bypass permissions**. Siehe [Berechtigungen und Genehmigungen](/docs/agents/permissions/).

### Pin (Anheften, Pinnen) {#pin}

Eine Markierung, die etwas an seinem Platz hält. Ein angehefteter Tab bleibt am Anfang seiner Liste, und Sie können ihn erst schließen, wenn Sie das Anheften aufgehoben haben: siehe [Tabs](/docs/workspace/tabs/#pin-a-tab). Ein angehefteter Workspace steht über den anderen Workspaces: siehe [Workspaces](/docs/workspace/workspaces/#find-your-way-in-the-sidebar). Ein angehefteter Checkout bleibt auch dann in der Seitenleiste, wenn sein letzter Tab geschlossen wurde: siehe [Workspaces](/docs/workspace/workspaces/#pin-a-repository-or-a-folder). Ein gepinnter Schlüssel ist der Schlüssel eines Workers, dem Ihr Gerät vertraut: siehe [Ihre Rechner (Worker)](/docs/machines/workers/).

### Primary folder (Hauptordner) {#primary-folder}

Der Ordner, in dem ein Agent startet, wenn Sie ihm mehr als einen geben. Der Git-Modus gilt nur für diesen Ordner. Siehe [Einen Agent starten](/docs/agents/start-an-agent/#give-the-agent-more-folders).

### Provider (Anbieter) {#provider}

Die Art eines Agents, zum Beispiel Claude Code oder Codex. Ein Anmeldeanbieter ist etwas anderes: ein Dienst wie GitHub, mit dessen Konto Sie sich bei einem Hub anmelden. Siehe [Funktionsmatrix der Agents](/docs/reference/agent-feature-matrix/) und [Anmeldeanbieter](/docs/self-hosting/sign-in-providers/).

### PTY {#pty}

Ein Pseudoterminal: der Teil des Betriebssystems, mit dem ein Programm wie LeapMux eine echte Shell ausführen kann. Jeder Terminal-Tab verwendet eines. Siehe [Terminals](/docs/workspace/terminals/).

## Q {#q}

### Quake terminal (Quake-Terminal) {#quake-terminal}

Eine Shell, die Sie mit ``⌃` `` / ``Ctrl+` `` über jedem Tab öffnen und schließen. Alle Tabs, die im selben Ordner eines Rechners arbeiten, teilen sich eine. Siehe [Terminals](/docs/workspace/terminals/#quake-terminal).

## R {#r}

### Random delay (zufällige Verzögerung) {#random-delay}

Ein optionales Zeitfenster nach dem geplanten Zeitpunkt eines [Automatisierungs](#automation)-Ereignisses, innerhalb dessen LeapMux für jede Ausführung einen zufälligen Startzeitpunkt wählt. Siehe [Ausführungen mit Start (zufällige Verzögerung) verteilen](/docs/automations/create-an-automation/#spread-runs-with-start-random-delay).

### Registration key (Registrierungsschlüssel) {#registration-key}

Ein Schlüssel, mit dem ein Rechner einem Hub ohne Genehmigung im Browser beitreten kann. Er ist für Skripte vorgesehen. Er funktioniert ein einziges Mal und ist {{< duration registration-key-ttl >}} lang gültig. Siehe [Per Skript registrieren](/docs/self-hosting/managing-workers/#register-from-a-script).

### Role (Rolle) {#role}

Eine von Ihnen definierte Aufgabe für Agents, zum Beispiel „Reviewer“, in Ihrem Konto oder in `.leapmux/conf/roles.yaml` in einem Repository. Eine Rolle enthält Anweisungen, eine optionale Beschreibung unter **When to use it** und eine geordnete Liste von Agents (Programm, Modell, Denkaufwand, Berechtigungen, Optionen, Rechner und Betriebssysteme). Kontorollen haben außerdem gemeinsames Gedächtnis auf Rollenebene; Repository-Rollen nicht. Siehe [Einem Agent eine Rolle zuweisen](/docs/workspace/shared-memory/#give-an-agent-a-role).

### Run (Ausführung) {#run}

Ein einzelner Durchlauf einer [Automatisierung](#automation), einschließlich ihres Haupt-Agent-Tabs, aller untergeordneten Tabs, die sie auf demselben Worker öffnet, sowie des temporären Worktrees oder Scratch-Ordners, den sie erstellt. Siehe [Ausführungen, Bereinigung und Änderungen durch Agents](/docs/automations/runs/).

## S {#s}

### Scratch folder (Scratch-Ordner) {#scratch-folder}

Ein neuer Ordner, den LeapMux für ein Experiment außerhalb eines Repositorys erstellt. Seine Dateien bleiben auch nach dem Schließen des Tabs auf dem Rechner, bis Sie sich entscheiden, den Ordner zu löschen. Siehe [Einen Agent starten](/docs/agents/start-an-agent/#work-without-a-project).

### Scroll rail (Scroll-Leiste) {#scroll-rail}

Der rechte Rand eines langen Chats mit kleinen Markierungen für die [Orientierungspunkte](#landmark). Siehe [Eine Stelle in einem langen Chat finden](/docs/agents/transcript-navigation/#jump-with-the-scroll-rail).

### Service (Dienst) {#service}

Ein Programm, das das Betriebssystem von selbst startet, wenn Sie sich am Computer anmelden oder wenn der Computer hochfährt. LeapMux kann als Dienst laufen. Siehe [Als Dienst ausführen](/docs/self-hosting/services/).

### Session (Sitzung) {#session}

Die gespeicherte Unterhaltung eines Agents. Sie bleibt auf dem Rechner des Agents, und Sie können sie nach einem Neustart fortsetzen. Siehe [Neu starten, fortsetzen und forken](/docs/agents/restart-and-fork/).

Bei Ihrem Konto ist eine Sitzung die Anmeldung eines Browsers oder von LeapMux Desktop auf einem Computer. Siehe [Ein anderes Gerät abmelden](/docs/preferences/account/#sign-out-another-device).

### Shared memory (gemeinsames Gedächtnis) {#shared-memory}

Die Fakten und Anweisungen, die alle Ihre Agents lesen, unabhängig von deren Anbieter. Ein einzelner Fakt ist ein Eintrag. Jeder Ihrer Rechner speichert das vollständige Gedächtnis. Siehe [Gemeinsames Gedächtnis und Rollen](/docs/workspace/shared-memory/).

### Side chat (Nebenchat) {#side-chat}

Eine Frage an einen Agent, die nicht in seine Unterhaltung gelangt, mit der Antwort und den Folgefragen. Siehe [In einem Nebenchat fragen](/docs/agents/side-chats/).

### Snapshot {#snapshot}

Ein gespeicherter Zustand zu einem bestimmten Zeitpunkt. Bei Worktrees ist es das kombinierte Ergebnis mehrerer Branches, das Sie testen möchten: siehe [Parallele Arbeit vor dem Merge prüfen](/docs/guides/verify-parallel-work/). Bei einem Browser-Tab ist es die Textbeschreibung der Seite, die ein Agent liest: siehe [Den Browser einem Agent überlassen](/docs/cli/agent-browser/).

### Solo mode (Solo-Modus) {#solo-mode}

Die Art, LeapMux für eine Person zu betreiben, mit dem Hub und einem Worker zusammen in einem Programm auf einem Computer. Das ist sowohl mit LeapMux Desktop als auch mit `leapmux up` möglich. Siehe [Ein Setup wählen](/docs/getting-started/choose-a-setup/).

### SSH bridge (SSH-Brücke) {#ssh-bridge}

Die Verbindung, über die ein Rechner, den Sie über SSH hinzugefügt haben, den Hub erreicht. Sie läuft innerhalb der SSH-Verbindung, sodass der Rechner keine eigene Verbindung zum Hub benötigt. Siehe [SSH-Optionen und Host-Schlüssel](/docs/machines/ssh-options/#transport).

### SSH host (SSH-Host) {#ssh-host}

Ein Rechner, den LeapMux über SSH erreicht. LeapMux installiert seinen Worker dort selbst. Siehe [Einen Rechner über SSH hinzufügen](/docs/machines/ssh-hosts/).

### Start screen (Startbildschirm) {#start-screen}

Der erste Bildschirm von LeapMux Desktop, auf dem Sie **Solo** oder **Distributed** wählen. Siehe [LeapMux installieren](/docs/getting-started/installation/).

### Steer (nachsteuern) {#steer}

Eine Nachricht in den laufenden Durchgang eines Agents senden, damit der Agent sie liest, bevor der Durchgang endet. Siehe [Nachrichten einreihen, planen und zum Nachsteuern nutzen](/docs/agents/input-queue/).

### Subagent {#subagent}

Ein Helfer, den ein Agent selbst für einen Teil seiner Arbeit startet. Er läuft innerhalb des Agents. Sie können seinen Chat lesen, und bei einigen Agents können Sie ihm auch eine Nachricht senden. Siehe [Mit einem Agent chatten](/docs/agents/chat/#follow-goals-to-dos-and-subagents).

## T {#t}

### Tab {#tab}

Ein Element in einer Kachel mit einem von zehn Typen: Agent, Terminal, Browser, File (Datei), Image (Bild), Artifact (Artefakt), Artifact Group (Artefakt-Gruppe), Artifacts Library (Artefakt-Bibliothek), Usage (Nutzung) oder Side Chats (Nebenchats). Siehe [Tabs](/docs/workspace/tabs/).

### Tile (Kachel) {#tile}

Ein Bereich des Fensters mit eigener Tab-Leiste. Er zeigt immer nur einen Tab an. Sie können eine Kachel in zwei Kacheln oder in ein [Raster](#grid) teilen. Siehe [Kacheln und schwebende Fenster](/docs/workspace/layout/).

### Trust on first use (Vertrauen bei der ersten Verwendung) {#trust-on-first-use}

Die Regel, dass Ihr Gerät dem Schlüssel eines Rechners bei der ersten Verbindung vertraut und später einen anderen Schlüssel ablehnt. Oft wird sie als TOFU abgekürzt. LeapMux verwendet sie für Worker, und SSH verwendet sie für SSH-Hosts. Siehe [Ihre Rechner (Worker)](/docs/machines/workers/#when-the-key-of-a-machine-changed).

### Tunnel {#tunnel}

Eine Verbindung, über die ein Programm auf Ihrem Computer einen Netzwerkdienst auf einem anderen Rechner erreicht, zum Beispiel eine Datenbank oder einen Entwicklungsserver. Siehe [Einen Dienst auf einem anderen Rechner erreichen](/docs/machines/tunnels/).

### Turn (Durchgang) {#turn}

Die Arbeit eines Agents von Ihrer Nachricht bis zu seiner letzten Antwort. Siehe [Mit einem Agent chatten](/docs/agents/chat/).

## W {#w}

### Worker {#worker}

Das Programm, das Ihre Agents und Terminals auf einem Rechner ausführt. Es speichert die Chats und liest die Dateien dieses Rechners. Siehe [Ihre Rechner (Worker)](/docs/machines/workers/).

### Working folder (Arbeitsordner) {#working-folder}

Der Ordner, in dem ein Agent oder ein Terminal arbeitet. Jeder Tab hat einen eigenen Arbeitsordner, sodass ein einzelner Workspace viele verwenden kann. Siehe [Einen Tab öffnen](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab).

### Workspace {#workspace}

Eine Gruppe von Tabs für eine Aufgabe, mit eigenem Titel und eigenem Layout. Die Tabs können beliebige Ordner auf allen Ihren Rechnern verwenden. Den Titel speichern Ihre Worker, und der Hub kann ihn nicht lesen. Ihre Workspaces sehen auf jedem Gerät, auf dem Sie sich anmelden, gleich aus. Siehe [Workspaces](/docs/workspace/workspaces/).

### Worktree {#worktree}

Ein zweites Arbeitsverzeichnis desselben Git-Repositorys mit eigenem Branch. Mit einem Worktree für jeden Agent können mehrere Agents dasselbe Projekt ändern, ohne gegenseitig ihre Dateien zu ändern. Siehe [Worktrees und Branches](/docs/workspace/worktrees-and-branches/).
