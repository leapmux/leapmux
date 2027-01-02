---
title: "Einstellungen"
description: "Erfahren Sie, was jede Einstellung unter Preferences in LeapMux bewirkt, welchen Standardwert sie hat und ob sie für Ihr Konto oder nur auf einem Gerät gilt."
type: docs
weight: 1
llms_full: false
source_blob: d190881af9ae5bc51b4157605944137067cecacd
---

Unter **Preferences** finden Sie alle persönlichen Einstellungen von LeapMux. Diese Seite erklärt, wie Sie eine Einstellung ändern, und führt danach jede Einstellung mit ihrem Standardwert auf.

## Preferences öffnen und eine Einstellung finden {#open-preferences-and-find-a-setting}

1. Drücken Sie `⌘,` / `Ctrl+,`. Sie können auch oben links auf die Schaltfläche **Menu** (☰) klicken und **Preferences…** auswählen.
2. Wählen Sie links eine Kategorie aus. Um alle Kategorien zu durchsuchen, drücken Sie `/` und geben Sie ein Wort ein, zum Beispiel `font`.
3. Ändern Sie die Einstellung. LeapMux wendet die Änderung sofort an. Bei einem Formular mit einer eigenen Schaltfläche, zum Beispiel **Save Profile**, gilt die Änderung erst nach einem Klick auf diese Schaltfläche.

{{< screenshot src="preferences-dialog" alt="Der Tab Preferences mit dem Suchfeld und der Liste der Kategorien auf der linken Seite und den Einstellungen von Appearance auf der rechten Seite. Neben dem Namen jeder Einstellung befindet sich ein Menü Account default." caption="Das Menü neben jeder Einstellung zeigt, wo der Wert gilt." >}}

Der Tab **Preferences** gehört zum aktuellen Fenster. Er bleibt auch dann verfügbar, wenn kein Worker online ist. Klicken Sie auf **Maximize Preferences**, um das ganze Fenster zu nutzen. Klicken Sie anschließend auf **Show Beside Workspace**, um direkt im Workspace daneben zu sehen, wie sich eine Einstellung auswirkt. Auf einem Smartphone füllt Preferences den ganzen Bildschirm aus.

## Überall denselben Wert oder auf diesem Gerät einen anderen Wert verwenden {#use-one-value-everywhere-or-another-value-on-this-device}

LeapMux speichert die meisten Einstellungen an einem von zwei Orten. Die Tabellen unten zeigen den Ort in der Spalte „Gilt für“.

- **Konto:** LeapMux speichert den Wert in Ihrem Konto. Er gilt in allen Browsern und Desktop-Apps, in denen Sie sich anmelden.
- **Dieses Gerät:** LeapMux speichert den Wert in diesem Browser oder in dieser Installation von LeapMux Desktop. Kein anderes Gerät sieht ihn.

Die letzten beiden Einstellungen unter [Nutzung (Usage)](#usage) bilden eine Ausnahme. LeapMux speichert sie auf Ihren Rechnern, obwohl unter Preferences neben beiden Einstellungen **This device** steht.

Sie können einer Einstellung des Kontos auf einem Gerät auch einen anderen Wert geben:

1. Klicken Sie neben der Einstellung auf **Account default**.
2. Wählen Sie **Override on This Device** aus.
3. Ändern Sie den Wert.

Die Einstellung zeigt nun **Overridden on this device**. Um wieder den Wert Ihres Kontos zu verwenden, klicken Sie unter der Einstellung auf **Reset**.

Die Kategorien **Account**, **Apps**, **Agents**, **Memory** und **Keyboard Shortcuts** gelten immer für das ganze Konto. Für ein einzelnes Gerät können Sie darin keine abweichenden Werte festlegen.

Wenn Sie die Websitedaten eines Browsers löschen, löschen Sie auch die Werte dieses Geräts. Die Werte Ihres Kontos bleiben erhalten.

## Konto und Apps (Account, Apps) {#account-and-apps}

**Account** enthält Ihr Profil, Ihre E-Mail-Adresse, Ihr Passwort und Ihre Passkeys. **Apps** führt die Programme auf, die Ihr Konto verwenden können. Beides erklärt die Seite [Konto und verbundene Apps](/docs/preferences/account/).

## Darstellung (Appearance) {#appearance}

| Einstellung | Gilt für | Standardwert | Wirkung |
| --- | --- | --- | --- |
| **Theme** | Konto | **Default**, **System** | Legt die Farben der App fest und ob die App hell oder dunkel ist oder Ihrem System folgt. |
| **Terminal theme** | Konto | **Default (Dimidium)**, **Dark** | Legt die Farben von Terminals fest. **Match UI** folgt dem Farbschema der App. |
| **Syntax theme** | Konto | **Match UI** | Legt die Farben von Code in Chats, Diffs und Dateien fest. |
| **Diff view** | Konto | **Unified** | Zeigt einen Diff in einer Spalte (**Unified**) oder in zwei Spalten (**Side by side**), in einem Chat und in einem Datei-Tab, den Sie öffnen. Ein bereits geöffneter Datei-Tab behält sein Layout. |
| **Compact indentation** | Konto | Aus | Rückt jede Ebene der Bäume in den Seitenleisten um 8 statt 16 Pixel ein, damit lange Titel mehr Platz haben. |
| **Custom UI fonts** | Konto | Aus | Verwendet Ihre eigenen Schriftarten für die App. |
| **UI font stack** | Konto | Leer | Führt diese Schriftarten auf. Erscheint, wenn **Custom UI fonts** eingeschaltet ist. |
| **Custom monospace fonts** | Konto | Aus | Verwendet Ihre eigenen Schriftarten für Terminals und Code. |
| **Monospace font stack** | Konto | Leer | Führt diese Schriftarten auf. Erscheint, wenn **Custom monospace fonts** eingeschaltet ist. |

LeapMux verwendet aus einer Liste die erste Schriftart, die auf Ihrem Gerät vorhanden ist. Ziehen Sie eine Schriftart, um ihren Platz in der Liste zu ändern, und doppelklicken Sie auf eine Schriftart, um ihren Namen zu bearbeiten. Eine Liste kann 32 Schriftarten enthalten.

Nach Ihren Festbreitenschriften greift LeapMux auf seine mitgelieferte Schriftart **Hack NF** zurück. Die Symbole einer Nerd Font erscheinen deshalb ohne jede Einrichtung richtig.

## Benachrichtigungen (Notifications) {#notifications}

| Einstellung | Gilt für | Standardwert | Wirkung |
| --- | --- | --- | --- |
| **Turn-end sound** | Konto | **Ding dong** | Spielt einen Ton ab, wenn ein Agent einen Durchgang beendet, auf Ihre Antwort wartet oder sich beendet. |
| **Turn-end volume** | Konto | 100 % | Legt die Lautstärke dieses Tons fest. |
| **Desktop notifications** | Dieses Gerät | Aus | Zeigt Benachrichtigungen Ihres Betriebssystems. LeapMux bittet um die Berechtigung, wenn Sie die Einstellung einschalten. |
| **Web Push** | Dieses Gerät (pro Worker) | Aus | Sendet verschlüsselte Browser-Push-Benachrichtigungen direkt von jedem abonnierten Worker, während LeapMux geschlossen ist. |
| **Messaging channels** | Konto | Keine | Verbindet Slack-, Discord- oder Telegram-Bots, um Benachrichtigungen zu erhalten und Genehmigungsanfragen sowie Fragen, die kein Secret verlangen, aus der Ferne zu beantworten. |

LeapMux spielt den Ton nicht jedes Mal ab:

- Nur das Fenster, das Sie zuletzt verwendet haben, spielt ihn ab. Ihre anderen Geräte bleiben stumm.
- LeapMux spielt ihn höchstens einmal pro Minute ab.
- Ein Durchgang, in dem der Agent kein Tool verwendet hat, löst keinen Ton aus. Ein Subagent oder ein stummgeschalteter Tab löst keinen Ton aus. Ein delegierter Tab löst am Ende eines Durchgangs keinen Ton aus und spielt nur dann einen Ton ab, wenn eine offene Frage oder eine Genehmigungsanfrage an Sie weitergeleitet wird, weil sein übergeordneter Tab stoppt oder inaktiv bleibt (siehe [Tab-Benachrichtigungen](/docs/workspace/tabs/#tab-notifications)).

Wenn **Desktop notifications** eingeschaltet ist, lösen zwei Dinge eine Benachrichtigung aus:

- Ein Terminal-Alarm (OSC 9, 777 oder 99) löst eine aus, wenn dieses Terminal nicht auf dem Bildschirm zu sehen ist und den Benachrichtigungsmodus **Normal** verwendet. Ein Signalton des Terminals (Bell) löst keine aus.
- Der Befehl `leapmux notify` löst eine aus, während das LeapMux-Fenster ausgeblendet ist, es sei denn, der sendende Tab ist auf **Muted** eingestellt.

Wenn **Desktop notifications** ausgeschaltet ist, zeigt LeapMux diese Meldungen im eigenen Fenster an.

Wenn **Web Push** für einen Worker eingeschaltet ist, sendet dieser Worker nach RFC 8291 verschlüsselte Push-Benachrichtigungen direkt an den Push-Dienst Ihres Browsers, sobald eine Genehmigungsanfrage, eine Frage, eine fehlgeschlagene Automatisierung, ein Fehler in einem Durchgang oder `leapmux notify` auftritt – auch wenn LeapMux auf diesem Gerät geschlossen ist. Ein Klick auf eine Push-Benachrichtigung bringt genau den zugehörigen LeapMux-Tab in den Vordergrund oder öffnet ihn. Abonnieren oder kündigen Sie Push-Benachrichtigungen pro Worker unter **Preferences → Notifications**, oder verwalten Sie Abonnements mit `leapmux notification push list`, `test` und `remove`.

Bei **Messaging channels** teilen sich Ihre Worker die verschlüsselte Kanalkonfiguration über Ihr gesamtes Konto. Klicken Sie auf **Add Channel…**, um Slack (Socket Mode mit `xoxb-`- und `xapp-`-Token), Discord (Gateway-Bot-Token) oder Telegram (Long-Polling-Bot-Token und Chat-ID) zu verbinden, wählen Sie aus, welche Ereignisse an den Kanal weitergeleitet werden, und geben Sie die Benutzer-IDs der Plattform an, die Genehmigungsanfragen genehmigen oder ablehnen dürfen. Für jeden Kanal hält jeweils ein Worker, der online ist, die aktive Listener-Lease des Hubs: Ist Ihr optionaler **Preferred listener Worker** online, verwendet LeapMux diesen, und bei einem Verbindungsabbruch übernimmt automatisch ein anderer Worker. Anfragen, die ein Secret verlangen, senden nur einen Link ohne Schaltflächen zum Genehmigen oder Ablehnen. Verwalten Sie Kanäle in der App oder mit `leapmux notification channel list`, `create`, `update`, `test` und `delete`.

{{< screenshot src="preferences-notifications" alt="Die Kategorie Notifications in Preferences mit Turn-end sound, Desktop notifications, Abonnements für Web Push pro Worker und kontoweiten Messaging channels" caption="Konfigurieren Sie Web-Push-Abonnements pro Worker und kontoweite Messaging-Kanäle für Slack, Discord oder Telegram." >}}

## Chat und Composer (Chat & Composer) {#chat--composer}

Der Composer ist das Nachrichtenfeld unter einem Chat.

| Einstellung | Gilt für | Standardwert | Wirkung |
| --- | --- | --- | --- |
| **Expand agent thoughts** | Konto | Ein | Zeigt den Denkprozess eines Agents aufgeklappt statt eingeklappt. |
| **Show hidden messages** | Konto | Aus | Zeigt die internen Nachrichten, die LeapMux normalerweise ausblendet. |
| **Enter key behavior** | Dieses Gerät | `⌘Enter` / `Ctrl+Enter` sendet | Legt fest, welches Tastenkürzel eine Nachricht sendet. |
| **Send and steer** | Konto | Ein | Sendet eine Nachricht in den laufenden Durchgang statt in die Warteschlange. |
| **Composer status bar** | Konto | Ein | Zeigt den Branch, das Modell, den Denkaufwand und den Modus unter dem Composer. |

Die Seite [Tastenkürzel](/docs/preferences/keyboard-shortcuts/#send-a-message) zeigt für jede Auswahl, was jedes Tastenkürzel bewirkt.

Sie können diese Einstellungen auch dort ändern, wo Sie sie verwenden:

- **Expand Agent Thoughts** und **Show Hidden Messages** befinden sich in der Tab-Leiste. Klicken Sie auf den Pfeil neben den Schaltflächen für neue Tabs (**More Options**) und sehen Sie unter **Advanced** nach.
- Die anderen drei befinden sich im Menü **+** des Composers. Dort heißt **Enter key behavior** unter macOS **Send with ⌘⏎** und unter Windows und Linux **Send with Ctrl+⏎**, und **Composer status bar** heißt **Show Status Bar**.

## Agents {#agents}

In dieser Kategorie legen Sie den Standard-Agent, das Standardmodell, den Denkaufwand und die Berechtigungen für neue Agents fest und prüfen, ob jeder Coding-Agent auf Ihren Rechnern starten kann.

{{< screenshot src="preferences-agents" alt="Der Bereich Agents in Preferences zeigt oben Launch defaults mit den Zeilen New agent tabs, Agents that an agent opens und New automations, gefolgt von Agents on your Workers mit einem Rechner, der online ist, und einem Rechner, der offline ist" caption="Legen Sie oben die Startstandards fest und klappen Sie darunter einen Rechner auf, der online ist, um seine installierten Agents zu prüfen." >}}

### Startstandards {#launch-defaults}

**Launch defaults** legt den Start-Agent, das Modell, den Denkaufwand und die Berechtigungen für neue Agents auf allen Ihren Rechnern fest. Ihre Rechner speichern diese Werte im gemeinsamen Kontospeicher. Um sie zu ändern, muss daher ein Rechner online sein. Siehe [Startstandards](/docs/agents/permissions/#launch-defaults).

| Einstellung | Standardwert | Wirkung |
| --- | --- | --- |
| **New agent tabs** | **Smart**-Berechtigungen | Legt den Standard-Agent, das Modell, den Denkaufwand und die Berechtigungen für Agents fest, die Sie über den Launcher oder mit `leapmux agent open` öffnen. |
| **Agents that an agent opens** | **Smart**-Berechtigungen | Legt die Standardwerte für untergeordnete Agents und prüfende Agents fest, die ein anderer Agent öffnet. |
| **New automations** | **Smart**-Berechtigungen | Füllt Agent, Modell, Denkaufwand und Berechtigungen im Formular **New Automation** vorab aus. Bestehende Automatisierungen ändern sich nicht. |

Jede Zeile bietet eine optionale Auswahl für Agent und Modell, ein optionales Auswahlfeld für den Denkaufwand (aktiv, sobald ein Agent ausgewählt ist) sowie die Berechtigungen **Agent’s Default**, **Smart** oder **Bypass**. Wenn zwei oder mehr Rechner online sind, können Sie mit **Models from** Modelle eines anderen Rechners prüfen. Programme ohne **Smart**-Modus starten in ihrem eigenen Standardmodus, wenn **Smart** ausgewählt ist.

### Agents auf Ihren Workern {#agents-on-your-workers}

- Klappen Sie einen Rechner auf, der online ist, um seine installierten Agents zu prüfen, oder klicken Sie auf **Check All**, um jeden Rechner zu prüfen, der online ist.
- Jede Agent-Zeile zeigt Bereitschaftsstatus, Version, Shell-Alias oder Pfade zu ausführbaren Dateien, Anmeldestatus, relevante Umgebungsvariablen, verfügbare Modelle und einen Hinweis, wenn etwas den Agent blockiert.
- Wenn Sie sich bei einem Agent anmelden müssen, klicken Sie neben seinem Befehl auf **Run in Terminal**, um das Programm auf diesem Worker zu öffnen. Das Terminal öffnet sich in einem schwebenden Fenster neben den Einstellungen, und der Status wird automatisch erneut geprüft, sobald der Befehl beendet ist.
- Klicken Sie bei einem Rechner oder bei einem einzelnen Agent auf **Check Again**, um die Prüfung erneut auszuführen, oder auf **Copy Report**, um einen bereinigten Bericht ohne den Namen des Rechners zu kopieren.

Eine Prüfung startet das Programm jedes Agents und beendet es wieder, ohne eine Nachricht an ein Modell zu senden. Eine Prüfung von Hermes kann sein Gateway starten, das danach weiterläuft.

## Gedächtnis (Memory) {#memory}

Diese Einstellungen steuern das [gemeinsame Gedächtnis](/docs/workspace/shared-memory/) Ihrer Agents. LeapMux speichert die Einstellungen auf Ihren Rechnern. Um sie zu ändern, muss deshalb mindestens ein Rechner online sein. Die Einstellungen gelten für das ganze Konto.

| Einstellung | Standardwert | Wirkung |
| --- | --- | --- |
| **Shared memory** | Aus | Gibt den Agents in LeapMux ein gemeinsames Gedächtnis. Claude Code, Codex und Muse Code starten dann in LeapMux ohne ihr eigenes Gedächtnis. |
| **Agent memories** | | Importiert die Notizen, die die Agent-Programme auf Ihren Rechnern speichern, oder eine exportierte Datei. |
| **Where LeapMux keeps it** | | Zeigt jeden Rechner und ob dessen Kopie auf dem neuesten Stand ist. |
| **Entries** | | Öffnet das Gedächtnis. |

## Suche (Search) {#search}

Diese Bedienelemente verwalten die lokalen [Suchindizes](/docs/workspace/search/) auf jedem Ihrer Worker. Jeder Worker speichert seine eigenen verwerfbaren Indexdateien und setzt seine eigenen Speicherkontingente durch.

| Bedienelement | Standardwert | Wirkung |
| --- | --- | --- |
| **Docs (MiB)** | 512 MiB | Legt das maximale Speicherbudget für indizierte Chats und Artefakte auf diesem Worker fest. |
| **Code (MiB)** | 1024 MiB | Legt das maximale Speicherbudget für indizierte Code-Wurzelverzeichnisse von Workspaces auf diesem Worker fest. |
| **Save Quotas** | | Wendet die aktualisierten Speicherbudgets auf diesem Worker an. |
| **Pause Indexing** / **Resume Indexing** | Aktiv | Hält die Hintergrundindizierung auf diesem Worker an oder setzt sie fort. Löschvorgänge bereinigen den Index auch im angehaltenen Zustand weiter. |
| **Rebuild Index** | | Baut den Dokument- und den Code-Index des Workers aus den Quelldaten neu auf. |
| **Forget** | | Entfernt ein indiziertes Code-Wurzelverzeichnis und löscht dessen zwischengespeicherte Code-Einträge auf diesem Worker. |
| **Clear Search Data…** | | Fragt nach einer Bestätigung und löscht anschließend alle indizierten Suchdaten auf diesem Worker. |

## Entwicklertools (Developer Tools) {#developer-tools}

Über diese Kategorie installieren Sie zwei Dinge auf jedem Ihrer Rechner:

- **Terminal:** der Befehl `leapmux` und die Shell-Vervollständigung, für Ihre eigenen Terminals. Die Terminals in LeapMux haben den Befehl auch ohne diesen Schalter.
- **Coding agents:** die [Agent Skills](/docs/cli/agent-skills/), die Ihren Agents die Verwendung von LeapMux beibringen. Sie funktionieren in LeapMux-Tabs und in Ihren eigenen Terminals.

**Show setup reminders** ist für Ihr Konto standardmäßig aktiviert. LeapMux zeigt ein Banner an, wenn die Tools auf einem verbundenen Rechner eingerichtet oder repariert werden müssen. Klicken Sie im Banner auf ×, um die Erinnerungen zu pausieren oder zu deaktivieren.

Wenn Sie **Review…** wählen oder das Schließen des Banners bestätigen, verschwindet das aktuelle Banner auch in Ihren anderen Browsern und Desktop-Apps, die mit demselben Konto verbunden sind. Die Geräteeinstellungen dort bleiben unverändert. Bei jeder neuen Sitzung prüft LeapMux erneut, ob Erinnerungen anstehen.

- **Remind Me Later** blendet das Banner auf diesem Gerät für 24 Stunden aus, auch wenn Sie die Seite neu laden oder die App neu starten. Der Schalter bleibt unverändert.
- **Turn Off on This Device** gilt nur für dieses Gerät.
- **Turn Off for Account** ändert den Standardwert des Kontos und entfernt die abweichende Einstellung auf diesem Gerät. Andere Geräte behalten ihre eigenen Einstellungen für die Erinnerungen.

Wenn Sie die Erinnerungen deaktiviert haben, aktivieren Sie **Show setup reminders** wieder, um sie erneut zu erhalten.

Klappen Sie einen verbundenen Worker auf und klicken Sie neben `leapmux setup` auf **Run in Terminal**, um die Änderungen auf diesem Rechner zu prüfen. Das Terminal öffnet sich in einem schwebenden Fenster neben den Einstellungen, und der Status wird automatisch erneut geprüft, sobald der Befehl beendet ist.

Ein Punkt neben **Developer Tools** bedeutet, dass auf einem Rechner etwas repariert werden muss. Öffnen Sie die Kategorie, um zu sehen, worum es geht. Die Seite [Entwicklertools einrichten](/docs/cli/developer-tools/) erklärt die Einrichtung und die Reparaturen.

## Terminal {#terminal}

| Einstellung | Gilt für | Standardwert | Wirkung |
| --- | --- | --- | --- |
| **Terminal font size** | Konto | 14 px | Legt die Textgröße aller Terminals fest, von 6 bis 100 px. |
| **Terminal background opacity** | Konto | 0,9 | Legt fest, wie stark der Hintergrund deckt, von 0,05 bis 1. Der Text bleibt deckend. |
| **See-through terminals** | Konto | Ein | Lässt die Fenster und das Hintergrundbild hinter LeapMux durch Terminal-Tabs durchscheinen. Nur in LeapMux Desktop. |
| **Quake terminal position** | Konto | **Top** | Legt den Rand fest, von dem aus sich das Quake-Terminal öffnet. |
| **Quake terminal size** | Konto | 65 % | Legt fest, wie viel des mittleren Bereichs das Quake-Terminal bedeckt, von 20 % bis 100 %. |
| **Quake terminal animation** | Konto | 200 ms | Legt fest, wie lange das Öffnen oder Schließen dauert, von 0 bis 2000 ms. |
| **Terminal renderer** | Dieses Gerät | **Auto** | Legt fest, wie die App den Text von Terminals darstellt: mit dem Grafikprozessor (**WebGL**) oder als Text der Seite (**DOM**). |

Wenn **See-through terminals** eingeschaltet ist, legt **Terminal background opacity** fest, wie viel Sie durch einen Terminal-Tab hindurch sehen. Verringern Sie den Wert, um mehr zu sehen, oder setzen Sie ihn auf 1, damit der Hintergrund deckend ist. Die Hintergrundfarben, die ein Programm seinem Text gibt, zum Beispiel in einer Statuszeile oder einem Diff, bleiben deckend. Ein Webbrowser kann nicht anzeigen, was sich hinter seinem Fenster befindet. Deshalb erscheint die Einstellung nur in LeapMux Desktop. Unter Linux erscheint sie mit Wayland. Mit X11 erscheint sie nur, wenn beim Start von LeapMux Desktop ein Compositor läuft. Ein Compositor ist das Programm, das die Fenster zu einem Bild zusammensetzt.

Das [Quake-Terminal](/docs/workspace/terminals/) ist die Shell, die Sie mit ``⌃` `` / ``Ctrl+` `` über einem beliebigen Tab öffnen und schließen. Es öffnet sich ohne Animation, wenn in Ihrem System reduzierte Bewegung aktiviert ist.

**Auto** verwendet WebGL, außer in LeapMux Desktop unter Linux, wo es DOM verwendet. Eine Änderung gilt für ein Terminal ab dem Zeitpunkt, an dem es geöffnet wird. Laden Sie die Seite neu, um die offenen Terminals zu ändern.

## Desktop {#desktop}

Diese Kategorie erscheint nur in LeapMux Desktop.

| Einstellung | Gilt für | Standardwert | Wirkung |
| --- | --- | --- | --- |
| **Menu bar icon** (macOS), **Tray icon** (Windows und Linux) | Konto | Aus | Zeigt ein Symbol und hält LeapMux verfügbar, wenn kein Fenster geöffnet ist. |
| **When you close the window** | Konto | **Hide to the menu bar** oder **Hide to the tray** | Blendet das Fenster aus oder beendet LeapMux. Erscheint, wenn das Symbol eingeschaltet ist. |
| **When you minimize the window** | Konto | **Keep in the Dock** oder **Keep in the taskbar** | Legt fest, wohin das Fenster minimiert wird. Erscheint, wenn das Symbol eingeschaltet ist. |
| **Start at login** | Konto | Aus | Startet LeapMux, wenn Sie sich am Computer anmelden. |
| **Window at login** | Konto | **Show the window** | Zeigt das Fenster bei diesem Start oder blendet es aus. Ohne das Symbol startet ein ausgeblendetes Fenster minimiert. Erscheint, wenn **Start at login** eingeschaltet ist. |
| **Run local Worker on this device** | Dieses Gerät | Aus | Führt Agents und Terminals auf diesem Computer aus, während Sie einen Remote-Hub verwenden. Erscheint nur im Distributed-Modus. |
| **Let agents on your other machines use this computer** | Dieses Gerät | Ein | Erlaubt den Agents und Terminals auf Ihren anderen Rechnern, den lokalen Worker dieses Computers zu verwenden. Erscheint nur im Distributed-Modus. |
| **Interactive SSH authentication** | Dieses Gerät | Ein | Erlaubt LeapMux, nach Passphrasen, Passwörtern und Sicherheitsschlüsseln zu fragen. |

{{< callout type="warning" >}}
Solange das Symbol ausgeschaltet ist, beenden Sie LeapMux, wenn Sie das Fenster schließen. Die Agents und Terminals, die LeapMux Desktop auf diesem Computer ausführt, stoppen dann. Siehe [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/).
{{< /callout >}}

### Agents auf diesem Computer ausführen, während Sie einen Remote-Hub verwenden {#run-agents-on-this-computer-while-you-use-a-remote-hub}

Ein Worker ist das Programm, das Ihre Agents und Terminals auf einem Rechner ausführt. Im Distributed-Modus verbindet sich LeapMux Desktop mit einem Hub auf einem anderen Rechner und führt selbst keine Agents aus. So verwenden Sie auch diesen Computer:

1. Öffnen Sie **Preferences → Desktop**.
2. Schalten Sie **Run local Worker on this device** ein. LeapMux kann Sie vorher auffordern, [Ihre Identität nachzuweisen](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).
3. Wenn der lokale Worker unter macOS Zugriff auf geschützte Ordner braucht, klicken Sie auf **Open Settings** und gewähren Sie **LeapMux Desktop** den [Festplattenvollzugriff (Full Disk Access)](/docs/getting-started/operating-system-permissions/#full-disk-access). Beenden Sie dann LeapMux Desktop und öffnen Sie die App erneut.

Der Status neben dem Schalter zeigt an, wenn der Worker verbunden ist. Dieser Computer erscheint dann im Abschnitt **Workers** der Seitenleiste.

Der lokale Worker stoppt, wenn Sie den Schalter ausschalten, sich von LeapMux abmelden, den Modus wechseln oder LeapMux Desktop beenden. LeapMux fragt vorher nach, wenn ein Agent oder ein Terminal noch arbeitet oder ein [Nebenchat](/docs/agents/side-chats/) noch antwortet. Auch **Stop Worker…** im Menü des Workers schaltet den Schalter aus.

Solange der lokale Worker läuft, können auch die Agents und Terminals auf Ihren anderen Rechnern diesen Computer verwenden. Diese Agents und Terminals können hier Ihre Dateien lesen, Terminals öffnen und Agents starten. Um ihnen dies zu verweigern, schalten Sie **Let agents on your other machines use this computer** aus. Die Änderung wird sofort wirksam, und die Agents auf diesem Computer laufen weiter. Sie können diese Einstellung auch ändern, bevor Sie den lokalen Worker einschalten. Der Abschnitt [Zugriffe von Ihren anderen Workern ablehnen](/docs/self-hosting/managing-workers/#refuse-your-other-workers) führt auf, was die Einstellung nicht verhindert.

### Festlegen, wie lange LeapMux einen SSH-Schlüssel entsperrt lässt {#choose-how-long-leapmux-keeps-an-ssh-key-unlocked}

Diese Einstellungen gehören zu **Interactive SSH authentication**. Sie gelten, wenn Sie von diesem Computer aus [einen Rechner über SSH hinzufügen](/docs/machines/ssh-hosts/).

| Einstellung | Gilt für | Standardwert | Wirkung |
| --- | --- | --- | --- |
| **Idle timeout** | Dieses Gerät | 4 Stunden | Sperrt einen Schlüssel, den so lange kein verbundener Rechner verwendet hat. Sie können 15 Minuten, 1 Stunde oder 4 Stunden wählen oder den Schlüssel bis zum Beenden entsperrt lassen. |
| **Maximum key lifetime** | Dieses Gerät | 12 Stunden | Sperrt einen Schlüssel nach dieser Zeit, auch wenn ein Rechner ihn verwendet. Sie können 4, 8 oder 12 Stunden wählen oder den Schlüssel bis zum Beenden entsperrt lassen. |
| **Lock on sleep or screen lock** | Dieses Gerät | Aus | Sperrt alle Schlüssel, wenn der Computer in den Ruhezustand wechselt oder sein Bildschirm gesperrt wird. |

Dieselben Regeln gelten für ein Passwort, das Sie eingegeben haben. Ein verbundener Rechner bleibt verbunden, wenn sein Schlüssel gesperrt wird, und LeapMux fragt bei der nächsten Verbindung erneut.

**Lock Now** sperrt alle Schlüssel sofort. Ein Passwort, das Sie im Passwortspeicher Ihres Betriebssystems gespeichert haben, bleibt erhalten.

Für die Dialoge, in denen LeapMux nach einer Passphrase oder einem Passwort fragt, ist OpenSSH 8.5 oder neuer erforderlich. **Diagnostics** zeigt die Version, die LeapMux gefunden hat.

## Dateien und Anwendungen (Files & Applications) {#files--applications}

| Einstellung | Gilt für | Standardwert | Wirkung |
| --- | --- | --- | --- |
| **Preferred application** | Dieses Gerät | Leer | Legt den Editor oder Dateimanager fest, der Ihre Ordner öffnet. Nur in LeapMux Desktop. |
| **Reveal after download** | Dieses Gerät | Ein | Zeigt eine heruntergeladene Datei in Ihrem Dateimanager. Nur in LeapMux Desktop. |
| **Hidden files in directory picker** | Konto | Ein | Zeigt Dateien, deren Name mit einem Punkt beginnt, wenn Sie einen Ordner auswählen. |
| **Confirm before opening untrusted links** | Konto | Ein | Fragt vor dem Öffnen von Links nach, deren Text nicht zur Adresse passt oder die unverschlüsseltes `http` verwenden. Andere Schemata als `http(s)` bleiben blockiert. |
| **Trusted link domains** | Konto | Gängige Entwickler-Domains | Öffnet `https`-Links zu aufgeführten Domains direkt ohne Nachfrage. Platzhalter (`*.example.com`) gelten nur für Subdomains. Mit **Reset to Defaults** stellen Sie die ursprüngliche Liste wieder her, mit **Clear List** fragt LeapMux bei jedem nicht vertrauenswürdigen Link nach. |

### Einen Ordner in Ihrem Editor öffnen {#open-a-folder-in-your-editor}

1. Klicken Sie in der Titelleiste auf **Open In…**.
2. Wählen Sie eine Anwendung aus. LeapMux öffnet darin den Ordner des aktuellen Tabs und merkt sich Ihre Auswahl als **Preferred application**.

Von nun an zeigt die Schaltfläche den Namen dieser Anwendung. Klicken Sie darauf oder drücken Sie `⇧⌘E` / `Ctrl+Shift+E`, um den Ordner des aktuellen Tabs zu öffnen.

- Um eine andere Anwendung zu verwenden, klicken Sie auf den Pfeil neben der Schaltfläche und wählen Sie eine aus.
- Nachdem Sie eine Anwendung installiert haben, klicken Sie im selben Menü auf **Refresh App List**.
- Wenn Sie das Tastenkürzel drücken, bevor Sie eine Anwendung ausgewählt haben, verwendet LeapMux den ersten Editor, den es findet.
- Das Feld **Preferred application** erwartet eine ID, zum Beispiel `vscode`.

Der Tab muss auf diesem Computer laufen. LeapMux Desktop kann keinen Ordner eines anderen Rechners öffnen.

## Nutzung (Usage) {#usage}

Diese Einstellungen steuern den Abschnitt **Usage** der Seitenleiste und den Tab „Usage“. Die Seite [Nutzung und Limits](/docs/agents/usage/) erklärt die Zahlen.

| Einstellung | Gilt für | Standardwert | Wirkung |
| --- | --- | --- | --- |
| **Usage section in the sidebar** | Dieses Gerät | Ein | Zeigt den Abschnitt **Usage** in der Seitenleiste. |
| **Quota pace mode** | Dieses Gerät | **Workday (Mon–Fri)** | Vergleicht, wie schnell Sie ein Limit ausschöpfen, mit einem gleichmäßigen Verbrauch über die Arbeitstage oder über alle Tage. |
| **Redact account identifiers** | Dieses Gerät | Aus | Blendet E-Mail-Adressen, Organisationen und Ordnernamen in den Ansichten und Exporten von „Usage“ aus. |
| **Worker history retention & local CLI scanning** | Ein Rechner | 92 Tage, kein Einlesen | Legt fest, wie lange ein Rechner seinen Nutzungsverlauf aufbewahrt und von welchen Agents er den Verlauf liest. |
| **Model pricing overrides** | Ihre Rechner, die online sind | Keine | Legt Ihren eigenen Preis für ein Modell fest, in USD pro Million Tokens, oder verwendet den Preis eines anderen Modells. |

So ändern Sie die Einstellungen für den Verlauf eines Rechners:

1. Wählen Sie den Rechner aus.
2. Geben Sie die Anzahl der Tage ein. `0` bewahrt den Verlauf unbegrenzt auf.
3. Wählen Sie die Agents aus, deren eigenen Verlauf LeapMux lesen darf. LeapMux zählt dann auch die Arbeit, die Sie außerhalb von LeapMux erledigt haben.
4. Klicken Sie auf **Save Worker**. Um überall dieselben Werte zu verwenden, klicken Sie stattdessen auf **Apply to All Online Workers**.

Ein Rechner, der offline ist, erhält die Änderung nicht. LeapMux teilt Ihnen mit, welche Rechner es übersprungen hat.

## Tastenkürzel (Keyboard Shortcuts) {#keyboard-shortcuts}

In dieser Kategorie ändern Sie die Tastenkürzel der Befehle in LeapMux. Die Standard-Tastenkürzel und die Schritte finden Sie auf der Seite [Tastenkürzel](/docs/preferences/keyboard-shortcuts/).

## Erweitert (Advanced) {#advanced}

| Einstellung | Gilt für | Standardwert | Wirkung |
| --- | --- | --- | --- |
| **Debug logging** | Konto | Aus | Schreibt ausführliche Meldungen in die Konsole des Browsers oder von LeapMux Desktop. |
| **When you log out** | Dieses Gerät | **Ask** | Behält oder löscht beim Abmelden die Daten Ihres Kontos auf diesem Gerät, zum Beispiel nicht gesendete Nachrichten und geschlossene Tabs, oder fragt Sie jedes Mal. |
| **Trusted Worker keys** | Dieses Gerät | Leer | Führt die Rechner auf, deren Schlüsseln dieses Gerät vertraut, mit dem SHA-256-Wert jedes Schlüssels. |
| **Reset all browser overrides** | Dieses Gerät | Keiner | Entfernt Ihre abweichenden Werte auf diesem Gerät und setzt die Einstellungen dieses Browsers oder dieser App auf ihre Standardwerte zurück. |

**When you log out** erscheint nur dort, wo Sie sich anmelden, also nicht in LeapMux Desktop im Solo-Modus. Auch das Kontrollkästchen **Don't ask again** im Dialog **Log Out** ändert diese Einstellung. Die Seite [Verschlüsselung und Daten](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out) führt auf, was LeapMux löscht und was erhalten bleibt.

Entfernen Sie einen Schlüssel nur dann aus **Trusted Worker keys**, wenn Sie wissen, warum er sich geändert hat. Siehe [Ihre Rechner (Worker)](/docs/machines/workers/).

**Reset Overrides** ändert diese Werte nicht:

- Die Werte Ihres Kontos
- Ihre vertrauenswürdigen Schlüssel
- **Run local Worker on this device**, **Let agents on your other machines use this computer** und **Interactive SSH authentication** in LeapMux Desktop
- Die Werte, die LeapMux auf Ihren Rechnern speichert

## Verwaltung (Administration) {#administration}

Über die Kategorien unter **Administration** konfigurieren Sie den Hub, also den Serverteil von LeapMux, für alle Personen, die ihn verwenden. Nur ein Administrator sieht sie.

- **LeapMux Desktop im Solo-Modus:** Sie sind der Administrator, und die Kategorien sind immer entsperrt.
- **Ein Webbrowser oder ein Hub auf einem anderen Rechner:** Klicken Sie auf **Unlock Administration…** und bestätigen Sie Ihre Identität. LeapMux sperrt die Kategorien wieder, wenn diese Bestätigung abläuft. Mit `leapmux up` sind Sie der Administrator.

Welche Kategorie Sie benötigen, hängt von Ihrer Aufgabe ab:

- Um LeapMux auf Ihrem Smartphone zu öffnen, benötigen Sie nur **Network Access**. Siehe [Ein Smartphone oder einen anderen Computer verwenden](/docs/machines/phone-and-other-devices/).
- Für alle anderen Kategorien siehe [Konfiguration](/docs/self-hosting/configuration/).

## Eine Einstellung über ein Skript ändern {#change-a-setting-from-a-script}

`leapmux settings list` gibt die Einstellungen Ihres Kontos aus. `leapmux settings set <key> <value>` ändert eine davon. Die [Befehlsreferenz](/docs/reference/commands/auth-and-session/) führt diese Befehle auf. Für eine Einstellung, die nur für dieses Gerät gilt, gibt es keinen Befehl.
