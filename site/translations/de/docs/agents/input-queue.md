---
title: "Nachrichten einreihen, planen und zum Nachsteuern nutzen"
description: "So senden Sie Nachrichten, während ein Agent arbeitet: sofort, eingereiht oder geplant. Sie können die Warteschlange auch anhalten und Sendefehler beheben."
type: docs
weight: 4
source_blob: bed94fbad8663cf38277a3f72bdc54e476c7af6a
---

Sie können einem Agent Nachrichten senden, während er arbeitet. Diese Seite erklärt, wann der Agent sie liest und wie Sie das ändern.

| Wann der Agent die Nachricht lesen soll | Vorgehen |
| --- | --- |
| Sofort, während des laufenden Durchgangs | Drücken Sie `⌘Enter` / `Ctrl+Enter` oder klicken Sie auf **Send** |
| Nach dem Ende des Durchgangs | Drücken Sie `⌥⌘Enter` / `Ctrl+Alt+Enter` |
| Zu einer bestimmten Zeit | Klicken Sie auf die Kalender-Schaltfläche neben **Send** |
| Erst wenn Sie es erlauben | Klicken Sie auf **Pause Queue** |

Dies sind die Standard-Tastenkürzel. Die Seite [Tastenkürzel](/docs/preferences/keyboard-shortcuts/) zeigt die Tastenkürzel, die nach einer Änderung der Composer-Einstellungen gelten.

## Eine Nachricht senden, während der Agent arbeitet {#send-a-message-while-the-agent-works}

{{< video-clip src="input-queue-steering" alt="Eine Folgenachricht kommt in die Warteschlange, während der Agent arbeitet, rückt nach oben, wird bearbeitet und geht dann mit Steer in den laufenden Durchgang" caption="Reihen Sie eine Nachricht ein, verschieben Sie sie nach oben, bearbeiten Sie sie und senden Sie sie mit Steer in den laufenden Durchgang." >}}

Beim Agent *nachsteuern* bedeutet: Sie senden eine Nachricht in den laufenden Durchgang. Der Agent liest sie bei seinem nächsten Schritt und verliert seine Arbeit nicht. Steuern Sie beim Agent nach, um ihn zu korrigieren oder ein Detail zu ergänzen.

Die *Eingabewarteschlange* ist die Liste der wartenden Nachrichten. Die erste Nachricht startet einen neuen Durchgang, wenn der vorherige Durchgang beendet ist und keine Hintergrundaufgabe des Agents läuft. Verwenden Sie die Warteschlange für die nächste Aufgabe.

1. Geben Sie Ihre Nachricht ein, während der Agent arbeitet.
2. Um beim Agent nachzusteuern, drücken Sie `⌘Enter` / `Ctrl+Enter`. Die Nachricht erscheint im Chat.
3. Um die Nachricht stattdessen einzureihen, drücken Sie `⌥⌘Enter` / `Ctrl+Alt+Enter`. Die Nachricht erscheint in der Liste über dem Composer mit dem Hinweis **Queued**.

**Send and Steer** im Menü **+** des Composers vertauscht die beiden Tastenkombinationen. Wenn Sie es ausschalten, reiht `⌘Enter` / `Ctrl+Enter` die Nachricht ein, und über die Tastenkombination mit `⌥` / `Alt` steuern Sie nach.

LeapMux speichert die Warteschlange auf dem Rechner, auf dem der Agent läuft. Die Nachrichten bleiben erhalten, wenn Sie die Seite neu laden, LeapMux auf einem anderen Gerät öffnen oder LeapMux neu starten.

Auf der Befehlszeile sendet `leapmux agent send` die Nachricht in den laufenden Durchgang, so wie `⌘Enter` / `Ctrl+Enter` standardmäßig in der App. Wenn der Agent die Nachricht jetzt nicht annehmen kann, wartet sie in der Warteschlange. Die Ausgabe zeigt dann den Grund und den Befehl, mit dem die Nachricht den Agent früher erreicht.

Diese Optionen ändern die Zustellung:

- `--queue` reiht die Nachricht ein, sodass der Agent sie nach dem laufenden Durchgang liest.
- `--at +10m` plant die Nachricht.
- `--steer` schlägt fehl, wenn der laufende Durchgang die Nachricht nicht annehmen kann. Die Nachricht wartet dann in der Warteschlange.
- `--preempt` unterbricht den laufenden Durchgang und sendet die Nachricht als Nächstes. Das funktioniert bei jedem Agent, und die Arbeit, die der Durchgang nicht abgeschlossen hat, geht verloren.

Mit `--wait` wartet der Befehl auf die Antwort auf Ihre Nachricht. Eine solche Nachricht kommt in die Warteschlange, es sei denn, Sie fügen `--steer` oder `--preempt` hinzu.

## Die wartenden Nachrichten ändern {#change-the-messages-that-wait}

{{< screenshot src="input-queue" alt="Drei eingereihte Nachrichten über dem Composer. Zwei haben die Schaltflächen Move Up, Move Down, Edit, Delete und Steer. Die dritte ist geplant und zeigt ihr Datum und ihre Uhrzeit. Der Composer zeigt Pause Queue, Interrupt, die Kalender-Schaltfläche und Send" caption="Die Eingabewarteschlange über dem Composer. Die letzte Nachricht ist für einen späteren Zeitpunkt geplant." >}}

Jede Nachricht in der Warteschlange hat diese Bedienelemente:

| Bedienelement | Wirkung |
| --- | --- |
| **Steer** | Sendet die Nachricht in den laufenden Durchgang. |
| **Move Up**, **Move Down** | Ändert die Reihenfolge. Sie können die Nachricht auch an eine andere Stelle ziehen. |
| **Edit** | Holt die Nachricht zurück in den Composer, in dem Sie ihren Text oder ihren Sendezeitpunkt ändern. |
| **Take Over** | Ersetzt **Edit**, solange eine Nachricht der Warteschlange bereits in einem Composer geöffnet ist, zum Beispiel auf einem anderen Gerät. |
| **Delete** | Entfernt die Nachricht. Klicken Sie auf die Schaltfläche und klicken Sie zur Bestätigung noch einmal darauf. |

Bei leerem Composer sendet `⌘Enter` / `Ctrl+Enter` die erste Nachricht, die der Agent annehmen kann, in den laufenden Durchgang. Wenn die Warteschlange angehalten ist, setzt das Tastenkürzel sie zuerst fort. Wenn die Nachricht **Preempt** und nicht **Steer** zeigt, bewirkt es dasselbe wie **Preempt**. Siehe [Die Nachricht zeigt „Preempt“ und nicht „Steer“](#the-message-shows-preempt-and-not-steer).

Wenn ein Agent eine Nachricht, die Sie in den laufenden Durchgang gesendet haben, ungelesen verwirft, zum Beispiel nach einer Unterbrechung, stellt LeapMux die Nachricht zurück in die Warteschlange und weist im Chat darauf hin.

## Eine Nachricht planen {#schedule-a-message}

1. Geben Sie die Nachricht ein und klicken Sie auf die Kalender-Schaltfläche neben **Send** (**Schedule Send**).
2. Wählen Sie ein Datum und eine Uhrzeit aus und klicken Sie auf **Schedule**.
3. Klicken Sie auf **Send**.

{{< screenshot src="schedule-send-popover" alt="Ein Popup mit dem Feld Send not earlier than, einem Datum und einer Uhrzeit und den Schaltflächen Clear Schedule, Cancel und Schedule" caption="Für die Uhrzeit gilt die Zeitzone Ihres Browsers." >}}

Die Nachricht wartet bis zu diesem Zeitpunkt in der Warteschlange. Dann reiht sie sich bei den anderen wartenden Nachrichten ein, sodass ein noch laufender Durchgang zuerst endet. Der Rechner des Agents muss eingeschaltet sein. Wenn er zu diesem Zeitpunkt ausgeschaltet ist, wird die Nachricht gesendet, sobald LeapMux dort wieder läuft.

## Die Warteschlange anhalten und fortsetzen {#pause-and-resume-the-queue}

Klicken Sie auf **Pause Queue**, wenn Sie Nachrichten vorbereiten möchten, ohne sie zu senden. Der laufende Durchgang geht weiter, die Schaltfläche **Send** heißt nun **Queue**, und alle neuen Nachrichten warten. **Resume Queue** setzt die Warteschlange fort.

In diesen Fällen hält LeapMux die Warteschlange selbst an, und ein Hinweis über dem Composer nennt den Grund:

- Sie oder ein anderer Agent haben den Agent unterbrochen.
- Der Agent läuft nicht mehr.
- LeapMux wurde neu gestartet, während der Agent arbeitete, zum Beispiel für eine Aktualisierung.
- Eine Nachricht hat den Agent nicht oder möglicherweise nicht erreicht.
- Der Agent benötigt eine neue Anmeldung. Siehe [Eine Anmeldung erneuern](#recover-a-login).
- Eine [Automatisierungsausführung](/docs/automations/runs/) wurde beendet. Eine Nachricht eines anderen Agents wartet dort, bis Sie die Warteschlange selbst fortsetzen.

Lesen Sie den Grund, prüfen Sie die wartenden Nachrichten und klicken Sie im Hinweis auf **Resume**.

## Automatische Wiederholungen {#automatic-retries}

LeapMux kann einen Agent nach einem Fehler auffordern, weiterzumachen. Das sehen Sie als geplante Nachricht in der Warteschlange:

- **Auto-retry (usage limit):** Der Agent hat das Limit Ihres Tarifs erreicht und gemeldet, wann das Limit zurückgesetzt wird. Die Nachricht wird kurz nach diesem Zeitpunkt gesendet.
- **Auto-retry (server error):** Ein vorübergehender Fehler des Modelldienstes hat den Durchgang beendet. Die Nachricht wird nach etwa 10 Sekunden gesendet. Nach weiteren Fehlern wartet LeapMux länger, bis zu etwa 3 Minuten.

Sie können eine solche Nachricht wie Ihre eigenen bearbeiten oder löschen. Ein erfolgreicher Durchgang entfernt sie. LeapMux begrenzt die Anzahl der Wiederholungen nicht. Löschen Sie die Nachricht, wenn der Agent nicht weitermachen soll.

## Nachrichten von anderen Agents {#messages-from-other-agents}

Ein anderer Agent kann mit `leapmux agent send` eine Nachricht senden. Der Chat und die Warteschlange zeigen das Symbol und den Titel des Tabs, der sie gesendet hat. Sie können eine solche Nachricht verschieben, in den laufenden Durchgang senden und löschen, aber nicht bearbeiten. Eine Nachricht, die mit `/` beginnt, wird als Befehl ausgeführt, wie bei Ihren eigenen Nachrichten.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### Eine Nachricht hat den Agent nicht erreicht {#a-message-did-not-reach-the-agent}

Die Nachricht zeigt **Failed** oder **Delivery uncertain**, und die Nachrichten dahinter warten. Lesen Sie die Fehlermeldung in der Nachricht. Klicken Sie dann auf **Retry** (den kreisförmigen Pfeil) oder löschen Sie die Nachricht.

**Delivery uncertain** bedeutet, dass der Agent die Nachricht möglicherweise erhalten hat. Sehen Sie zuerst im Chat nach, denn eine Wiederholung kann die Nachricht ein zweites Mal senden. LeapMux bittet Sie, eine solche Wiederholung zu bestätigen.

### Eine Nachricht mit einer Datei wartet, obwohl Sie damit nachgesteuert haben {#a-message-with-a-file-waits-although-you-steered-it}

Diese Agents nehmen während eines Durchgangs nur bestimmte Dateitypen an. Eine Nachricht mit einer anderen Datei wartet auf den nächsten Durchgang.

- Claude Code, Grok Build, ZCode und Hermes nehmen Textdateien und Bilder an.
- Command Code nimmt nur Textdateien an.

Bei ZCode und Hermes speichert LeapMux ein Bild, das Sie in den laufenden Durchgang senden, in `.leapmux/uploads/` im Stammverzeichnis des Git-Worktrees oder, außerhalb von Git, im Arbeitsverzeichnis. Der Agent liest dann die Datei.

### Die Nachricht zeigt „Preempt“ und nicht „Steer“ {#the-message-shows-preempt-and-not-steer}

Der Agent kann im Moment während seines Durchgangs keine Nachricht annehmen, zum Beispiel während GitHub Copilot seinen Kontext komprimiert. Ihre Nachricht wartet in der Warteschlange. **Preempt** (vorziehen) macht sie zur nächsten Nachricht, die der Agent liest:

- **Während eines Durchgangs:** LeapMux unterbricht den Durchgang. Die Arbeit, die der Durchgang nicht abgeschlossen hat, geht verloren.
- **Während der Agent seinen Kontext komprimiert:** LeapMux unterbricht die Komprimierung nicht. Die Nachricht zeigt **Next, waiting for the compaction to end**. Wenn die Komprimierung endet und der Durchgang weitergeht, unterbricht LeapMux den Durchgang.

Solange die vorgezogene Nachricht noch wartet, können Sie das Vorziehen abbrechen: Bearbeiten oder löschen Sie die Nachricht oder halten Sie die Warteschlange an. Wenn Sie eine andere Nachricht vorziehen, tritt diese an die Stelle der ersten. Wenn Sie zuvor mit einer Nachricht nachgesteuert haben, die der Agent noch nicht gelesen hat, kann er diese Nachricht zuerst lesen.

Zwei Tastenkürzel bewirken dasselbe wie **Preempt**:

- **Bei leerem Composer:** `⌘Enter` / `Ctrl+Enter`. Das Tastenkürzel wirkt auf die erste Nachricht, die **Preempt** zeigt.
- **Mit Text im Composer:** `⌥⌘Enter` / `Ctrl+Alt+Enter`, aber nur, solange **Send and Steer** ausgeschaltet ist. Das Tastenkürzel sendet Ihren Text und zieht ihn vor.

### Eine Anmeldung erneuern {#recover-a-login}

Wenn Codex eine neue Anmeldung benötigt, stoppt seine Warteschlange, und ein Hinweis über dem Composer bietet **Recover Login** an.

1. Melden Sie sich auf dem Rechner, auf dem der Agent läuft, wieder bei Codex an.
2. Klicken Sie im Hinweis auf **Recover Login**. Ein Dialog öffnet sich, in dem **This tab** ausgewählt ist. Um jeden Codex-Tab auf diesem Rechner einzuschließen, der die neue Anmeldung benötigt, wählen Sie **This Worker** aus. Für alle Ihre Rechner wählen Sie **All Workers** aus.
3. Klicken Sie im Dialog auf **Recover Login**. Das stoppt die Arbeit, die in diesen Tabs noch läuft, und startet den Agent mit der neuen Anmeldung neu.

Danach läuft die Warteschlange weiter, es sei denn, Sie haben sie selbst angehalten. Eine Nachricht, die zuvor fehlgeschlagen ist, wartet, bis Sie auf **Retry** klicken.

### Die Warteschlange nimmt keine Nachrichten mehr an {#the-queue-takes-no-more-messages}

Eine Warteschlange fasst höchstens 100 Nachrichten und 100 MiB an Dateien. Löschen Sie eine Nachricht oder warten Sie, bis der Agent eine liest.

## Verwandte Seiten {#related}

- [Mit einem Agent chatten](/docs/agents/chat/): Hängen Sie Dateien an und stoppen Sie einen Durchgang.
- [Neu starten, fortsetzen und forken](/docs/agents/restart-and-fork/): was ein Neustart mit der Warteschlange macht.
- [In einem Skript auf einen Agent warten](/docs/cli/waits-and-events/): Senden Sie eine Nachricht und lesen Sie die Antwort über die Befehlszeile.
- [`leapmux agent queue`](/docs/reference/commands/agents/#leapmux-agent-queue): Lesen und ändern Sie die Warteschlange über die Befehlszeile.
