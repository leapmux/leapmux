---
title: "Neu starten, fortsetzen und forken"
description: "Einen Agent nach einer Aktualisierung oder neuen Anmeldung neu starten, eine alte Sitzung fortsetzen, eine Unterhaltung forken und Startprobleme beheben."
type: docs
weight: 6
source_blob: 5989879c168e70379886a66919cce6e0e292e339
---

Diese Seite zeigt, wie Sie eine neue Version eines Agents laden, wie Sie eine alte Unterhaltung fortsetzen und wie Sie ausgehend von derselben Unterhaltung eine zweite Richtung ausprobieren.

| Ihr Ziel | Vorgehen | Ergebnis |
| --- | --- | --- |
| Eine neue Version, eine neue Anmeldung oder eine geänderte MCP-Konfiguration laden | [Neu starten](#restart-an-agent) | Derselbe Tab und dieselbe Unterhaltung |
| Eine Unterhaltung fortsetzen, die derzeit keinen Tab hat | [Fortsetzen](#resume-an-old-session) | Ein neuer Tab mit der alten Unterhaltung |
| Eine andere Richtung ausprobieren und die erste behalten | [Forken](#fork-a-conversation) | Ein neuer Tab mit einer Kopie der Unterhaltung |
| Die bisherige Unterhaltung verwerfen und neu beginnen | Senden Sie `/clear` | Derselbe Tab mit einem leeren Kontext |

LeapMux setzt die Sitzungen von Agents auch von selbst fort. Wenn es nach einem Stopp wieder startet, zeigt jeder Agent-Tab seinen Chat, und der Agent setzt seine Unterhaltung mit Ihrer nächsten Nachricht fort – mit Ausnahme des Agents einer beendeten [Automatisierungsausführung](/docs/automations/runs/), den LeapMux nicht automatisch fortsetzt. Die Seite [Was stoppt und was weiterläuft](/docs/machines/keep-agents-running/) erklärt, was einen Agent stoppt.

## Einen Agent neu starten {#restart-an-agent}

Ein Neustart beendet das Programm des Agents und startet es im selben Tab wieder. Das stoppt den Durchgang und die Hintergrundaufgaben des Agents. Der Tab behält seinen Platz, seine Ordner, seine Einstellungen, seinen Chat, seinen Entwurf und seine Warteschlange.

1. Klicken Sie mit der rechten Maustaste auf den Tab oder öffnen Sie das Menü **+** des Composers und wählen Sie **Restart Agent…** aus. Ein Dialog öffnet sich, in dem **This tab** ausgewählt ist.
2. Klicken Sie auf **Restart Tab**. Wenn der Agent beschäftigt ist, weist der Dialog darauf hin, und die Schaltfläche heißt **Stop Work and Restart**. Klicken Sie auf **Cancel**, um den Agent zuerst fertig arbeiten zu lassen.

LeapMux fordert den Agent auf, seine Unterhaltung fortzusetzen. Einige Agents prüfen das erst, wenn Sie die nächste Nachricht senden.

Ein Hermes-Tab zeigt stattdessen **Restart Hermes Gateway…**, weil alle Hermes-Tabs denselben Hintergrunddienst verwenden. Siehe [Das Hermes-Gateway neu starten](/docs/agents/hermes-gateway/).

Aktualisieren Sie einen Agent, wenn er gerade nicht arbeitet, denn eine Aktualisierung kann ein Programm ersetzen, das von einer Unterhaltung verwendet wird. LeapMux schaltet die automatischen Aktualisierungen einiger Agents aus, während diese Agents laufen. Die [Seite des Agents](/agents/) weist darauf hin. Die anderen Agents können sich jederzeit selbst aktualisieren.

### Mehrere Agents neu starten {#restart-several-agents}

Wählen Sie im Dialog **This Worker** für alle Tabs desselben Agents auf diesem Rechner aus oder **All Workers** für alle Ihre Rechner. Ein Worker ist das Programm, das Ihre Agents auf einem Rechner ausführt. Danach:

1. Öffnen Sie **View Affected Tabs** und deaktivieren Sie das Kontrollkästchen jedes Tabs, den der Neustart nicht betreffen soll.
2. Klicken Sie auf die Schaltfläche mit der Anzahl der Tabs, zum Beispiel **Restart 3 Tabs**, oder auf **Stop Work and Restart**.
3. Wenn eine Meldung **View Results** anbietet, klicken Sie darauf, um das Ergebnis jedes Tabs zu sehen.

Der Dialog führt nur Agents desselben Typs auf. Archivierte Workspaces und Rechner, die offline sind, lässt er aus. Er lässt auch Subagents aus, weil ein Subagent im Programm seines Hauptagents läuft.

Geben Sie auf der Befehlszeile die Agents an, die Sie neu starten möchten:

```sh
leapmux agent restart <agent> <agent>
```

Der Befehl lehnt einen beschäftigten Agent ab, es sei denn, Sie fügen `--allow-busy` hinzu. Er startet einen Agent nach dem anderen neu und bricht beim ersten Fehler ab. Die Fehlermeldung gibt dann an, welche Agents neu gestartet wurden und welche nicht.

## Den Agent per Failover wechseln {#switch-agents-with-failover}

Öffnen Sie das Menü des Agent-Tabs und wählen Sie **Failover to Another Agent…**. Wählen Sie den neuen Agent aus, fügen Sie bei Bedarf eine Übergabenotiz hinzu und klicken Sie auf **Fail Over**. Wenn ein Durchgang fehlschlägt, erscheint **Failover…** auch über dem Composer.

LeapMux startet den Ersatz-Agent, bevor es den Agent des bisherigen Anbieters stoppt. Der Ersatz-Agent übernimmt die Kachel, den Worktree, die Rolle und die übertragbaren Nachrichten aus der Eingabewarteschlange. Eingaben, die an eine Genehmigung oder Frage in der nativen Sitzung des bisherigen Anbieters gebunden sind, bleiben beim vorherigen Versuch. LeapMux meldet diese Eingaben als nicht zugestellt.

Öffnen Sie **Info** und klicken Sie auf **Previous Attempt**, um den früheren Chatverlauf zu lesen. Klicken Sie auf **Open in Tab**, um den schreibgeschützten Chatverlauf neben dem Ersatz-Agent anzuzeigen. Wenn Sie den Chatverlauf schließen, läuft der Ersatz-Agent weiter. Solange LeapMux die Zuordnung speichert, führt eine Tab-Abfrage mit der früheren Agent-ID zum Ersatz-Agent. Ein Fork erstellt einen separaten Tab mit einer eigenen Sitzung.

{{< screenshot src="agent-failover" alt="Der Dialog Failover to Another Agent mit dem aktuellen Tab, den Auswahlmöglichkeiten für den Ersatz, der Übergabenotiz und der Schaltfläche Fail Over." >}}

Um den Anbieter über die Befehlszeile zu wechseln, führen Sie `leapmux agent failover <agent> --provider codex` aus.

## Eine alte Sitzung fortsetzen {#resume-an-old-session}

Eine Sitzung ist eine Unterhaltung in den Dateien des Agents. Sie können eine Sitzung fortsetzen, die Sie in LeapMux geschlossen haben, und auch eine, die Sie in einem Terminal begonnen haben.

1. [Öffnen Sie den Launcher](/docs/agents/start-an-agent/) und wählen Sie den Rechner, den Ordner und den Agent der alten Sitzung aus.
2. Klicken Sie über dem Nachrichtenfeld auf **Options**.
3. Wählen Sie unter **Resume an existing session** die Sitzung aus. Die Liste zeigt den Titel und das Alter der letzten Sitzungen in diesem Ordner.
4. Geben Sie eine Nachricht ein und klicken Sie auf **Send** oder klicken Sie auf **Open Without Sending**.

Wenn die Sitzung aus einem Terminal stammt, beenden Sie den Agent dort, bevor Sie die Sitzung fortsetzen. Zwei Programme, die dieselbe Sitzung verwenden, können sie beschädigen. Möglicherweise beginnt der neue Chat ohne die alten Nachrichten, aber der Agent erinnert sich an sie.

Die Liste enthält höchstens die 50 neuesten Sitzungen und lässt jede Sitzung aus, die ein offener Tab verwendet. Für eine andere Sitzung wählen Sie **Enter a session ID…** aus. Wenn LeapMux keine Sitzung findet, zeigt es ein Feld für die ID und keine Liste. Bei einem Agent, der eine Sitzung in einer Datei speichert, zum Beispiel Pi, können Sie auch den Pfad der Datei eingeben.

Eine fortgesetzte Sitzung startet nicht immer im Modus eines neuen Agents. Claude Code startet im Modus **Default**, der öfter nachfragt als **Auto Mode**. Prüfen Sie den Modus unter dem Composer.

## Eine Unterhaltung forken {#fork-a-conversation}

Ein Fork öffnet einen zweiten Agent, der dieselbe Unterhaltung kennt. Danach sind die beiden Agents voneinander unabhängig.

1. Warten Sie, bis der Agent seinen Durchgang beendet hat.
2. Klicken Sie mit der rechten Maustaste auf seinen Tab und wählen Sie **Fork Agent…** aus. Der Launcher öffnet sich mit den Einstellungen des Agents.
3. Wählen Sie aus, was kopiert wird:
   - **Conversation history** kopiert die Unterhaltung und die Einstellungen. Der Fork läuft auf demselben Rechner.
   - **Settings only** kopiert den Agent, das Modell, die Optionen und den Ordner und beginnt eine leere Unterhaltung. Diese Auswahl ist auch für einen anderen Rechner möglich und auch dann, wenn der Agent beschäftigt ist.
4. Um dem Fork eigene Dateien zu geben, klicken Sie auf die Schaltfläche mit dem Git-Modus und wählen Sie **Create New Worktree** aus.
5. Geben Sie die erste Nachricht ein und senden Sie sie.

Der Fork behält den Kontext und die [Rolle](/docs/workspace/shared-memory/#give-an-agent-a-role) des Agents und kann den Prompt-Cache von dessen Modelldienst nutzen. Die Ordner, die Sie dem ersten Agent hinzugefügt haben, übernimmt er nicht. Fügen Sie diese Ordner im Launcher noch einmal hinzu.

Einige Agents können eine Unterhaltung nur in denselben Ordner kopieren. Der Launcher weist darauf hin, wenn Sie einen anderen Ordner oder einen neuen Worktree auswählen. Um dort zu starten, wählen Sie **Settings only** aus.

Über die Befehlszeile:

```sh
leapmux agent fork <agent> "Try it with a queue" --worktree try-queue
leapmux agent fork <agent> --fresh --title reviewer
```

Der erste Befehl kopiert die Unterhaltung in einen neuen Worktree. `--fresh` kopiert nur die Einstellungen. Siehe [`leapmux agent fork`](/docs/reference/commands/agents/#leapmux-agent-fork).

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### Der Agent startet nicht {#the-agent-does-not-start}

Der Tab zeigt den Namen des Agents und „failed to start“ (Start fehlgeschlagen) zusammen mit dem Fehler.

1. Lesen Sie die Fehlermeldung. Oft steht darin, dass das Programm fehlt oder dass der Agent eine Anmeldung benötigt.
2. Beheben Sie das Problem auf dem Rechner, auf dem der Agent läuft.
3. Klicken Sie unter der Fehlermeldung auf **Restart Agent…**.

Wenn der Agent seine Unterhaltung nicht fortsetzen kann, behält LeapMux den Chat und ersetzt ihn nicht durch eine leere Sitzung. Senden Sie `/clear`, wenn Sie im selben Tab eine neue Sitzung beginnen möchten. Die Seite [Probleme mit Agents und Terminals beheben](/docs/troubleshooting/agents-and-terminals/) hilft, wenn Sie die Ursache nicht finden.

Wenn der Tab **Review Instructions** zeigt, benötigt der Agent vor dem Start eine Antwort von Ihnen.

### Der Agent läuft, liest aber Ihre Nachrichten nicht {#the-agent-runs-but-it-does-not-read-your-messages}

Ein fehlgeschlagener Start hält die Warteschlange an. Prüfen Sie die wartenden Nachrichten und klicken Sie über dem Composer auf **Resume**. Wenn Sie die Warteschlange selbst angehalten haben, bleibt sie auch nach einem Neustart angehalten. Wenn das Ergebnis eines Neustarts besagt, dass die Eingabe eines Subagents angehalten bleibt, öffnen Sie dessen Tab und klicken Sie dort auf **Resume**. Siehe [Die Warteschlange anhalten und fortsetzen](/docs/agents/input-queue/#pause-and-resume-the-queue).

### Der Neustart hat nicht jeden Tab erreicht {#the-restart-did-not-reach-every-tab}

| Ergebnis | Was zu tun ist |
| --- | --- |
| **Skipped** | Der Tab hat sich nach der Prüfung geändert. Starten Sie den Vorgang noch einmal von vorn. |
| **Refused** | LeapMux hat diesen Tab nicht neu gestartet, zum Beispiel weil es den Rechner nicht erreichen konnte. Der Text unter dem Ergebnis nennt den Grund. |
| **Failed** | Öffnen Sie den Tab und lesen Sie die Fehlermeldung. |
| **Unconfirmed** | LeapMux kennt das Ergebnis nicht, zum Beispiel weil die Verbindung abgebrochen ist. Prüfen Sie zuerst diesen Tab, denn der Neustart kann noch stattfinden. |
| **Not attempted** | LeapMux hat nach einem unbestätigten Ergebnis abgebrochen. Starten Sie den Vorgang für diese Tabs noch einmal von vorn. |

Im Dialog sucht **Retry Checks** noch einmal nach Tabs, die LeapMux nicht prüfen konnte. Sie können die anderen auch ohne diese Tabs neu starten.

## Verwandte Seiten {#related}

- [Einen Agent starten](/docs/agents/start-an-agent/): der Launcher und seine Optionen.
- [Nachrichten einreihen, planen und zum Nachsteuern nutzen](/docs/agents/input-queue/): was mit den wartenden Nachrichten geschieht.
- [Ihre Rechner (Worker)](/docs/machines/workers/): Starten Sie alles auf einem Rechner neu und nicht nur einen Agent.
