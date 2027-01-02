---
title: "Was stoppt und was weiterläuft"
description: "Was mit Agents, Terminals und wartenden Nachrichten beim Schließen des Fensters, Beenden, Ruhezustand und Abmelden geschieht, und wie Agents weiterlaufen."
type: docs
weight: 1
source_blob: 7b8598cad9b05c01810ba0322e901c4f21224ac8
---

Diese Seite beschreibt, welche Aktionen Ihre Agents und Terminals stoppen, was danach wiederhergestellt wird und wie Sie dafür sorgen, dass sie weiterlaufen.

Agents und Terminals laufen auf einem Computer und nicht in dem Fenster, das sie anzeigt. Sie laufen weiter, solange LeapMux auf diesem Computer läuft und der Computer wach ist. Standardmäßig beendet das Schließen des Fensters von LeapMux Desktop auch LeapMux. Das [können Sie ändern](#keep-agents-running-with-the-tray-icon).

## Das Fenster, die App und der Computer {#the-window-the-app-and-the-computer}

Diese Tabelle betrifft die Agents und Terminals auf dem Computer, vor dem Sie sitzen. In den Zeilen zu LeapMux Desktop läuft die App im Solo-Modus. Auf dem Startbildschirm der App ist das die Auswahl **Solo**.

| Was geschieht | Agents und Terminals | Was Sie tun können |
| --- | --- | --- |
| Sie schließen einen Webbrowser, der LeapMux anzeigt | Laufen weiter | |
| Sie schließen das Fenster von LeapMux Desktop | Stoppen | Aktivieren Sie das [Tray-Symbol](#keep-agents-running-with-the-tray-icon) |
| Sie schließen das Fenster bei aktiviertem Tray-Symbol | Laufen weiter | |
| Sie beenden LeapMux Desktop oder wählen **Switch Mode…** aus | Stoppen | Verwenden Sie den [Hintergrunddienst](#keep-agents-running-with-leapmux-up) |
| Der Computer wechselt in den Ruhezustand | Pausieren, bis er wieder aufwacht | [Halten Sie den Computer wach](#when-the-computer-sleeps) |
| Der Computer verliert seine Netzwerkverbindung | Laufen weiter, aber ein Agent kann sein Modell nicht erreichen | Senden Sie Ihre Nachricht erneut, wenn das Netzwerk wieder verfügbar ist |
| Sie melden sich vom Computer ab | Stoppen | Verwenden Sie den Hintergrunddienst mit Start beim Hochfahren |
| Sie starten den Computer neu | Stoppen | Lassen Sie den Dienst oder die App automatisch starten |
| Sie aktualisieren LeapMux | Stoppen, weil LeapMux neu startet | Aktualisieren Sie, wenn kein Agent arbeitet |

Wenn noch ein Agent arbeitet, ein Befehl läuft oder ein [Nebenchat](/docs/agents/side-chats/) antwortet, fragt LeapMux Desktop nach, bevor es sich beendet. Der Dialog listet die Tabs mit laufender Arbeit und die Nebenchats auf, und **Quit Anyway** stoppt sie.

Agents auf [einem anderen Rechner](#agents-on-another-machine) stoppen nicht, wenn Sie auf diesem Computer die App beenden, sich abmelden oder den Computer neu starten.

## Aktionen in LeapMux {#actions-in-leapmux}

| Aktion | Was stoppt | Wie es weitergeht |
| --- | --- | --- |
| **Interrupt** | Der aktuelle Durchgang. Die Warteschlange des Agents wird angehalten. | Klicken Sie über dem Composer auf **Resume** |
| **Pause Queue** | Nichts. Neue Nachrichten warten. | Klicken Sie auf **Resume Queue** |
| Zu einem anderen Tab oder Workspace wechseln | Nichts | |
| Einen Agent-Tab schließen | Der Agent | Wählen Sie im Menü eines Tabs **Reopen Closed Tab** aus |
| Einen Terminal-Tab schließen | Die Shell und ihre Befehle | Ein wieder geöffneter Tab startet eine neue Shell |
| Einen Workspace archivieren | Jeder Agent und jedes Terminal darin | Heben Sie die Archivierung auf, und die Agents des Workspaces starten wieder |
| Einen Workspace löschen | Jeder Agent und jedes Terminal darin, und zwar endgültig. Die Dateien bleiben auf dem Datenträger. | Das können Sie nicht rückgängig machen |
| **Restart Worker…** | Alles auf diesem Rechner | Die Agents starten von selbst wieder |
| **Stop Worker…** | Alles auf diesem Rechner | [Starten Sie den Worker wieder](/docs/machines/workers/#stop-or-restart-a-machine) |

Wenn der Rechner offline ist, während Sie einen Tab schließen oder einen Workspace archivieren oder löschen, stoppen die betroffenen Agents und Terminals, sobald er sich wieder verbindet.

Beim Schließen eines Tabs kann LeapMux außerdem fragen, was mit dem Worktree des Tabs geschehen soll. Siehe [Worktrees schließen und löschen](/docs/workspace/close-and-delete-worktrees/).

## Was nach einem Stopp wiederhergestellt wird {#what-comes-back-after-a-stop}

Wenn LeapMux wieder startet, stellt es Ihre Arbeit wieder her:

- **Workspaces und Layout:** Jeder Workspace, jeder Tab und jede Teilung ist wieder da.
- **Agents:** Jeder Agent startet wieder und setzt dieselbe Unterhaltung fort.
- **Ein abgebrochener Durchgang:** LeapMux wiederholt ihn nicht und hält die Warteschlange dieses Agents an. Klicken Sie über dem Composer auf **Resume** und senden Sie eine Nachricht wie „Mach dort weiter, wo du aufgehört hast“.
- **Nachrichten in der Warteschlange:** Die Nachrichten bleiben in der Warteschlange des Agents. Eine Warteschlange, die Sie angehalten haben, bleibt angehalten.
- **Terminals:** Der Tab zeigt seinen letzten Bildschirminhalt. Drücken Sie `Enter`, um eine neue Shell zu starten. LeapMux führt den vorherigen Befehl nicht erneut aus.
- **Browser-Tabs:** Der Tab öffnet seine letzte Adresse wieder, wenn Sie ihn verwenden. Seine anderen Seiten und seine Anmeldungen sind verloren. Dasselbe geschieht, wenn auf diesem Rechner 15 Minuten lang niemand einen Browser-Tab verwendet. Siehe [Browser-Tabs](/docs/workspace/browser/).
- **Automatisierungen:** Zeitpläne und Prüfungen laufen auf dem Worker weiter, sobald er wieder startet. Ob ein verpasster Zeitplan eine Ausführung startet, hängt von der Einstellung **Missed** der Automatisierung ab. Siehe [Automatisierungen](/docs/automations/).
- **Dateien:** Ein Stopp ändert keine Datei. Die Arbeit eines Agents bleibt in seinem Ordner oder Worktree.

LeapMux startet keinen Agent, dessen letzter Start fehlgeschlagen ist. Der Tab des Agents zeigt den Fehler. Siehe [Neu starten, fortsetzen und forken](/docs/agents/restart-and-fork/).

## Agents mit dem Tray-Symbol weiterlaufen lassen {#keep-agents-running-with-the-tray-icon}

Gehen Sie so vor, wenn Sie in LeapMux Desktop arbeiten und dessen Fenster schließen möchten.

1. Öffnen Sie **Preferences → Desktop**.
2. Aktivieren Sie **Menu bar icon** unter macOS oder **Tray icon** unter Windows und Linux.
3. Prüfen Sie, ob **When you close the window** auf **Hide to the menu bar** oder **Hide to the tray** eingestellt ist. Das ist die Standardeinstellung.
4. Schließen Sie das Fenster. Das Symbol von LeapMux bleibt in der Menüleiste oder im Tray, und Ihre Agents laufen weiter.

Um das Fenster wieder zu öffnen, öffnen Sie das Menü des Symbols und wählen Sie **Show LeapMux** aus. Unter Windows öffnet auch ein Klick auf das Symbol das Fenster. **Quit LeapMux** im selben Menü stoppt Ihre Agents.

Damit LeapMux startet, wenn Sie sich am Computer anmelden, aktivieren Sie zusätzlich **Start at login**.

Unter Linux benötigt das Tray-Symbol die Bibliothek `libayatana-appindicator3`. Ohne sie beendet das Schließen des Fensters LeapMux weiterhin.

## Agents mit `leapmux up` weiterlaufen lassen {#keep-agents-running-with-leapmux-up}

Gehen Sie so vor, wenn Agents ohne geöffnete App laufen müssen, zum Beispiel wenn Sie in einem Webbrowser, auf einem Smartphone oder auf der Befehlszeile arbeiten. `leapmux up` führt LeapMux als Hintergrunddienst Ihres Betriebssystems aus. Dafür ist der Befehl `leapmux` erforderlich. Siehe [Installation](/docs/getting-started/installation/).

1. Beenden Sie LeapMux Desktop. Die App im Solo-Modus und der Dienst verwenden dieselben Daten. Daher kann immer nur eines von beiden laufen. Wenn die App geöffnet ist, schlägt `leapmux up` mit „the data directory is in use by another instance“ fehl.
2. Starten Sie den Dienst:

   ```bash
   leapmux up
   ```

3. Wählen Sie, wann LeapMux startet:
   - `1` startet LeapMux, wenn Sie sich am Computer anmelden. Es stoppt, wenn Sie sich vom Computer abmelden.
   - `2` startet LeapMux mit dem Computer. Es läuft weiter, auch wenn niemand angemeldet ist. Unter macOS und Linux fragt LeapMux nach Ihrem Passwort für `sudo`. Auf einem Linux-Rechner ohne grafische Oberfläche funktioniert nur diese Auswahl.
4. Geben Sie `y` ein, um die Konfiguration zu übernehmen. Unter Windows fragt LeapMux außerdem nach dem Passwort Ihres Windows-Kontos.
5. Öffnen Sie `http://127.0.0.1:4327` in einem Webbrowser. Legen Sie beim ersten Besuch ein Passwort für das Konto `solo` fest. Sie sehen dieselben Workspaces wie in der App.

Um LeapMux Desktop mit diesem Dienst zu verwenden, öffnen Sie die App. Die App kann zuerst einen Fehler anzeigen, weil sie versucht, LeapMux selbst zu starten. Wählen Sie auf dem Startbildschirm **Distributed** aus, geben Sie `http://127.0.0.1:4327` ein und klicken Sie auf **Connect**. Klicken Sie dann auf **Sign In with Your Browser** und melden Sie sich als `solo` an. Sie können die App nun jederzeit beenden, und die Agents laufen weiter.

Um wieder nur die App zu verwenden, führen Sie diese Befehle aus. Öffnen Sie dann die App und wählen Sie auf dem Startbildschirm **Solo** aus.

```bash
leapmux down
leapmux daemon solo disable
```

Nach einem Absturz startet der Dienst nicht von selbst neu. Die Seite [Als Dienst ausführen](/docs/self-hosting/services/) erklärt Status, Logs und Start im Einzelnen.

## Wenn der Computer in den Ruhezustand wechselt {#when-the-computer-sleeps}

Ein Computer im Ruhezustand hält seine Agents und Befehle an. Die Agents und Befehle laufen weiter, wenn der Computer aufwacht. Ein Durchgang kann mit einem Fehler enden, weil die Verbindung zum Modell während des Ruhezustands abgebrochen ist. Senden Sie Ihre Nachricht dann erneut.

In diesen Fällen hält LeapMux den Computer wach:

- **Ein Agent arbeitet:** während eines Durchgangs und solange ein Subagent oder ein Hintergrundbefehl des Agents läuft. Das gilt auch für einen langen Build, der nichts ausgibt.
- **Ein Terminal ist aktiv:** während ein Programm darin etwas ausgibt oder während Sie tippen.
- **Jemand verwendet den Desktop des Computers:** während ein Betrachter ihn in einem [Computer-Tab](/docs/workspace/computer/) auf dem Bildschirm hat, während Sie ihn aufzeichnen oder während ein Agent darauf handelt.

Etwa eine Minute nach dem Ende dieser Arbeit kann der Computer wieder in den Ruhezustand wechseln.

{{< callout type="info" >}}
LeapMux setzt kein Zeitlimit. Ein Hintergrundbefehl, der nie endet, zum Beispiel ein Entwicklungsserver, hält den Computer so lange wach, bis der Befehl stoppt. Dasselbe gilt für einen Durchgang, der hängen bleibt. Stoppen Sie solche Befehle und Durchgänge, bevor Sie einen Laptop im Akkubetrieb unbeaufsichtigt lassen.
{{< /callout >}}

In diesen Fällen kann der Computer trotzdem in den Ruhezustand wechseln:

- Sie klappen den Deckel zu oder versetzen den Computer selbst in den Ruhezustand.
- Ein Agent wartet auf Ihre Antwort. Während ein Subagent wartet, kann der Computer auch zwischen den Nachrichten der anderen Subagents in den Ruhezustand wechseln.
- Eine geplante Nachricht oder eine automatische Wiederholung steht noch aus.
- Außer einem [Nebenchat](/docs/agents/side-chats/), der eine Frage beantwortet, arbeitet nichts.
- Ein Befehl in einem Terminal gibt eine Minute lang nichts aus.
- Auf dem Computer läuft Linux ohne systemd oder mit der Desktop-Umgebung GNOME. GNOME entscheidet selbst über den Ruhezustand.
- Ein Windows-Laptop läuft im Akkubetrieb. Viele Laptops wechseln dann kurz nach Ablauf der Zeit, die in den Energieeinstellungen festgelegt ist, in den Ruhezustand, obwohl ein Agent arbeitet.

Wenn die Arbeit in einem solchen Fall weiterlaufen muss, ändern Sie die Energieeinstellungen des Computers oder führen Sie die Agents auf einem Rechner aus, der wach bleibt.

## Agents auf einem anderen Rechner {#agents-on-another-machine}

Ein Agent auf einem anderen Rechner ist nicht von Ihrem Computer abhängig.

| Wie der Rechner verbunden ist | Wenn Ihr Computer in den Ruhezustand wechselt oder LeapMux beendet wird |
| --- | --- |
| [Über SSH](/docs/machines/ssh-hosts/) | Seine Agents laufen weiter. Sie erreichen die Agents wieder, wenn Ihr Computer die Verbindung wiederherstellt. |
| [Mit einer eigenen Verbindung zu einem Hub](/docs/machines/outbound-worker/) | Seine Agents laufen weiter. Wenn der Hub auf einem Server läuft, erreichen Sie die Agents weiterhin von jedem anderen Gerät aus. |

## Verwandte Seiten {#related}

- [Ein Smartphone oder einen anderen Computer verwenden](/docs/machines/phone-and-other-devices/): Sehen Sie nach Ihren Agents, während sie laufen.
- [Nachrichten einreihen, planen und zum Nachsteuern nutzen](/docs/agents/input-queue/): was mit einer wartenden Nachricht geschieht.
- [Fehlerbehebung](/docs/troubleshooting/): Ein Agent oder ein Tab wurde nicht wiederhergestellt.
