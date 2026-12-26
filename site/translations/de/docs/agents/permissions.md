---
title: "Berechtigungen und Genehmigungen"
description: "Was ein neuer Agent ohne Rückfrage tut, wie Sie ihn öfter oder seltener nachfragen lassen und wie Sie auf Genehmigungsanfragen, Fragen und Pläne antworten."
type: docs
weight: 4
source_blob: 746d53e5fa7095ee148db21da6410820d50881a9
---

Ein Agent fragt Sie, bevor er etwas tut, das sein Berechtigungsmodus nicht erlaubt. Diese Seite erklärt, was ein neuer Agent ohne Rückfrage tut, wie Sie das ändern und wie Sie dem Agent antworten.

{{< callout type="warning" >}}
Ein Worktree trennt Dateien. Er ist keine Sandbox. Ein Agent läuft unter Ihrem Betriebssystemkonto. Wenn er nicht nachfragt und keine eigene Sandbox hat, kann er alles lesen, ändern und versenden, was auch Sie lesen, ändern und versenden können.
{{< /callout >}}

## Was ein neuer Agent tun kann {#what-a-new-agent-can-do}

Ein neuer Agent startet in einem dieser Modi, sofern Sie keinen anderen auswählen. LeapMux wählt **Bypass permissions** nie von selbst aus. Zwei Agents arbeiten trotzdem ohne Rückfrage: Pi immer, und OpenCode so lange, bis Sie **Permissions** auf **Ask Before Changes** setzen oder Regeln schreiben, die eine Rückfrage verlangen.

{{< agent-start-modes >}}

Wenn Ihre Installation von Claude Code oder GitHub Copilot den Modus in dieser Tabelle ablehnt, startet der Agent mit **Default** oder **Manual**. Diese Modi fragen öfter nach. Auch eine [fortgesetzte Sitzung](/docs/agents/restart-and-fork/#resume-an-old-session) kann in einem anderen Modus starten.

## Festlegen, wie oft der Agent nachfragt {#choose-how-much-the-agent-asks}

Jeder Agent hat eigene Namen für seine Modi. LeapMux ergänzt zwei Voreinstellungen, die bei jedem Agent mit einem solchen Modus gleich heißen: **Smart permissions** und **Bypass permissions**.

| Auswahl | Was ohne Rückfrage ausgeführt wird | Wann Sie diese Auswahl verwenden |
| --- | --- | --- |
| Ein Modus, der nachfragt, zum Beispiel **Default** oder **Manual** | Was die Regeln des Agents erlauben | Wenn Sie jede riskante Aktion sehen möchten. |
| **Smart permissions** | Was eine Sicherheitsprüfung des Agents als sicher einstuft | Wenn Sie weniger Rückfragen möchten. |
| **Bypass permissions** | Alles | Wenn der Agent in einem Container oder auf einem Rechner arbeitet, dessen Verlust Sie hinnehmen können. |
| Plan-Modus | Dateien lesen und einen Plan schreiben | Wenn Sie den Plan sehen möchten, bevor der Agent Dateien ändert. |

- Nicht jeder Agent hat **Smart permissions**. Die [Funktionsmatrix](/docs/reference/agent-feature-matrix/#feature-smart-permissions-shortcut) zeigt, welche Agents diese Voreinstellung bieten. Die Prüfung ist ein Teil des Agents. Sie verwendet oft ein Modell, das Fehler machen und Tokens verbrauchen kann.
- **Bypass permissions** ist bei jedem Agent außer Pi verfügbar. Einige Agents wenden ihre eigenen Verbotsregeln trotzdem an.
- Der Plan-Modus ist bei Muse Code und Oh My Pi nicht verfügbar. In Antigravity CLI verhindert er keine Dateiänderungen.

{{< callout type="warning" >}}
**Bypass permissions** bleibt eingeschaltet, bis Sie den Modus verlassen. Der Agent kann dann ohne Rückfrage Dateien löschen und jeden beliebigen Befehl ausführen.
{{< /callout >}}

### Den Modus ändern {#change-the-mode}

- **Vor dem Start:** Wählen Sie den Modus unter dem Nachrichtenfeld des Launchers aus. Wenn Sie dort keinen Modus sehen, öffnen Sie **More Agent Options** (**…**). Dieses Menü enthält auch **Smart permissions** und **Bypass permissions**.
- **Während einer Sitzung:** Wählen Sie den Modus in der Statusleiste unter dem Composer aus oder öffnen Sie das Menü **+**.
- **Plan-Modus:** Wählen Sie ihn wie die anderen Modi aus oder drücken Sie `Shift+Tab` im Composer. Bei Qoder CLI, Hermes und Pi funktioniert das Tastenkürzel nicht. Bei Hermes geben Sie `/plan` und die Aufgabe ein. Pi benötigt für seinen Befehl `/plan` eine [Erweiterung](/agents/pi/).

Bei einigen Agents gibt der Modus nur an, wie der Agent arbeitet, und eine zweite Einstellung entscheidet, wann er nachfragt. Die [Tabelle der Startmodi](#what-a-new-agent-can-do) zeigt diese Einstellung hinter dem Modus, zum Beispiel **Approvals** bei Grok Build. Sie finden diese Einstellung im Launcher unter **…** und während einer Sitzung im Menü **+**. Die Statusleiste zeigt nur den Modus. Sie sehen dort also nicht, ob **Bypass permissions** bei einem solchen Agent eingeschaltet ist.

Um **Bypass permissions** zu verlassen, ändern Sie die Einstellung, die entscheidet, wann der Agent nachfragt. Bei den meisten Agents ist das der Modus. Bei einem Agent mit einer zweiten Einstellung genügt es nicht, nur den Modus zu ändern: Ändern Sie die zweite Einstellung. Ändern Sie in Codex **Approval Policy** und auch **Permissions**.

## Eine Genehmigungsanfrage beantworten {#answer-an-approval-prompt}

Die Anfrage **Permission required** erscheint über dem Composer, zusammen mit dem Befehl oder der Änderung, die der Agent ausführen möchte. Der Agent wartet auf Sie.

- Um die Aktion zu erlauben, klicken Sie auf **Allow**. Wenn die Anfrage **Once**, **Session** oder eine längere Dauer anbietet, wählen Sie zuerst aus, wie lange Ihre Genehmigung gilt. Der Agent kann eine längere Genehmigung als Regel in seiner eigenen Konfiguration speichern.
- Um die Aktion abzulehnen, klicken Sie auf **Deny**. Der Agent arbeitet ohne sie weiter.
- Um sie mit einer Begründung abzulehnen, geben Sie den Grund in den Composer ein und klicken Sie auf **Send Feedback**.
- Um stattdessen den Durchgang zu stoppen, klicken Sie auf die quadratische Schaltfläche **Interrupt** in der Ecke der Anfrage.

Solange das [gemeinsame Gedächtnis](/docs/workspace/shared-memory/) aktiviert ist, genehmigt LeapMux von sich aus die Befehle, mit denen ein Agent das Gedächtnis liest und dessen Einträge ändert, zum Beispiel `leapmux memory create`. Sie sehen dafür keine Anfrage, solange der Befehl allein steht, also ohne Pipe, ohne Variable, ohne die Option `--file` und ohne einen zweiten Befehl. Bei einem Agent auf einem Windows-Rechner sehen Sie dennoch jede Anfrage. Welche Änderungen Ihre Entscheidung erfordern, bestimmen weiterhin die Regeln des Gedächtnisses.

Neben diesen Schaltflächen zeigen viele Anfragen ein Minuszeichen, **Smart** und **Bypass**. **Smart** und **Bypass** ändern zusammen mit Ihrer Genehmigung den Modus der Sitzung. Das Minuszeichen (**Unchanged**) behält den Modus bei.

Wenn ein Agent keine Möglichkeit bietet, eine Aktion abzulehnen, zeigt LeapMux **Cancel**. Damit lehnen Sie die Aktion ab und beenden den Durchgang.

### In der Seitenleiste antworten {#answer-from-the-sidebar}

Die [Liste unter **Workspaces**](/docs/workspace/attention/) zeigt die Anfragen aller Ihrer Agents, jeweils mit dem Befehl oder der Datei. Den Tab müssen Sie dafür nicht öffnen.

- **Allow** erlaubt nur diese eine Aktion. Eine Genehmigung, die länger gilt, erteilen Sie damit nie.
- Der Pfeil neben **Allow** öffnet ein Menü mit **Allow and Use Smart Permissions** und **Allow and Use Bypass Permissions**. Beide Einträge erlauben die Aktion und ändern danach den Modus der Sitzung. Das Menü zeigt nur die Modi, die der Agent hat und noch nicht verwendet.
- **Deny** lehnt die Aktion ab. Wenn die Ablehnung auch den Durchgang beendet, heißt die Schaltfläche **Cancel**.

Eine Schaltfläche ist deaktiviert, wenn die Anfrage keine solche Antwort anbietet oder wenn Sie für die Entscheidung die vollständige Anfrage lesen müssen. Klicken Sie dann auf den Eintrag und antworten Sie im Chat.

## Eine Frage beantworten {#answer-a-question}

{{< screenshot src="question-prompt-banner" alt="Eine Frage des Agents mit drei Optionen, einem Feld mit dem Text Type a custom answer und den Schaltflächen Stop, Use Recommended und Submit" caption="Wählen Sie eine Option aus oder geben Sie eine eigene Antwort ein." >}}

Wählen Sie eine Option aus oder geben Sie eine Antwort in den Composer ein und klicken Sie auf **Submit**. Wenn eine Frage nur eine Option zulässt, ersetzt Ihr Text die Option. Wenn sie mehrere Optionen zulässt, erhält der Agent Ihren Text zusammen mit den Optionen.

- **Use Recommended** beantwortet jede offene Frage mit „Go with the recommended option.“ (die empfohlene Option verwenden). Wenn eine Frage keinen Text annimmt, wählt die Schaltfläche die Optionen aus, die der Agent als empfohlen markiert hat. Wenn er keine markiert hat, ist die Schaltfläche deaktiviert.
- **Stop** verweigert die Antwort.

Einige Fragen halten den Agent nicht auf. Dann weist eine Zeile über dem Composer darauf hin, dass der Agent eine Frage gestellt hat. Klicken Sie auf **Answer**, wenn Sie bereit sind. **Skip** schließt die Frage ohne Antwort.

## Einen Plan genehmigen {#approve-a-plan}

Im Plan-Modus schreibt der Agent einen Plan und bittet Sie mit **Plan ready for review** um Ihre Genehmigung.

1. Lesen Sie den Plan im Chat.
2. Wählen Sie neben den Schaltflächen die Berechtigungen aus. Sie gelten für die Arbeit nach Ihrer Genehmigung:
   - **Smart** ist bereits ausgewählt, wenn der Agent es anbietet. Die Sitzung geht dann mit **Smart permissions** weiter.
   - **Bypass** führt alles ohne Rückfrage aus.
   - Das Minuszeichen (**Unchanged**) wählt den Modus aus, den der Agent nach einem Plan verwendet:
     - Claude Code kehrt zu dem Modus zurück, der vor dem Plan aktiv war, auch wenn das **Bypass permissions** ist. Wenn Claude Code im Plan-Modus gestartet wurde, kehrt es zum Modus **Default** zurück, der bei Ihnen nachfragt.
     - Codex und GitHub Copilot behalten die Berechtigungen, die sie jetzt haben, auch wenn das **Bypass permissions** ist.
     - Qoder CLI verwendet den Modus **Accept Edits**, der Dateien ohne Rückfrage ändert.
   - Grok Build, DeepSeek Harness und Pi zeigen keine solche Auswahl. Diese Agents arbeiten mit den Berechtigungen weiter, die sie jetzt haben.
3. Um die Arbeit mit einem leeren Kontext zu beginnen, der nur den Plan enthält, schalten Sie **Clear Context** ein. Die Zahl daneben zeigt, wie voll der Kontext jetzt ist.
4. Klicken Sie auf **Approve**. Um den Plan zu ändern, geben Sie in den Composer ein, was falsch ist, und klicken Sie auf **Send Feedback**. **Reject** lehnt den Plan ohne Begründung ab. In beiden Fällen bleibt der Agent im Plan-Modus.

OpenCode, Command Code und Hermes schreiben einen Plan und bitten nicht um eine Genehmigung. Ändern Sie in OpenCode und Command Code den Modus selbst, um die Arbeit zu beginnen.

## Einem Agent ein Passwort oder einen Schlüssel geben {#give-an-agent-a-password-or-a-key}

Einige Agents können nach einem Secret fragen, zum Beispiel nach dem `sudo`-Passwort, das Hermes für einen Befehl benötigt. Das Feld verbirgt den Wert, bis Sie auf **Show Value** klicken.

- Ihr Browser behält den Wert nur, bis Sie ihn senden oder die Seite neu laden.
- LeapMux sendet den Wert einmal an den Agent und speichert ihn nicht. Der Chat zeigt **Secret sent**.
- LeapMux hat keine Kontrolle darüber, was der Agent mit dem Wert tut.

Senden Sie ein Passwort nie als normale Nachricht. Jede Nachricht bleibt im Chat gespeichert.

OpenCode speichert die Secrets, die Sie ihm geben. Um sie zu sehen und zu entfernen, öffnen Sie das Menü **+** und wählen Sie **Stored Secrets…** aus.

## Die Befehlszeile verwenden {#use-the-command-line}

Starten Sie einen Agent mit einer Voreinstellung oder ändern Sie die Voreinstellung eines laufenden Agents:

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

`--permissions` schlägt fehl, wenn der Agent die Voreinstellung nicht hat. Mit `--prefer-permissions smart` startet `leapmux agent open` den Agent in diesem Fall in seinem normalen Modus. `leapmux agent providers` führt die Voreinstellungen jedes Agents auf.

Antworten Sie einem Agent über ein Terminal oder ein Skript:

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
```

Um eine Aktion zu erlauben und danach den Modus der Sitzung zu ändern, geben Sie zusätzlich die Voreinstellung an:

```sh
leapmux agent approve <agent> --permissions smart
```

Ein Agent kann seine eigenen Anfragen nicht genehmigen und seine eigenen Berechtigungen nicht ändern. Auch Terminals und Agents, die er geöffnet hat, können dies nicht für ihn tun. Für einen anderen Agent kann er jedoch beides tun, sofern dieser ihn nicht geöffnet hat. Außerdem kann er einen Agent mit weiter reichenden Berechtigungen als seinen eigenen öffnen. Wie Sie das Öffnen eines solchen Agents ablehnen, erklärt die Seite [Vertrauensmodell](/docs/security/trust-model/#what-an-agent-can-reach). Verwenden Sie für Fragen und Secrets [`leapmux agent answer`](/docs/reference/commands/agents/#leapmux-agent-answer). Dieser Befehl fragt ein Secret mit verdeckter Eingabe ab und akzeptiert kein Secret als Teil des Befehls.

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

- **LeapMux sendet Ihre Genehmigung mit „Clear Context“ nicht:** LeapMux konnte den Plan des Agents nicht lesen, und ein neuer Kontext würde den Plan nicht enthalten. Schalten Sie **Clear Context** aus und genehmigen Sie den Plan erneut.
- **„Smart permissions“ fehlt:** Ihr Agent bietet diese Voreinstellung nicht an, oder Ihr Konto oder dessen Administrator erlaubt sie nicht.
- **Der Agent arbeitet nicht weiter, und Sie sehen keine Anfrage:** Möglicherweise wartet ein anderer Agent oder ein Subagent auf Sie. Die Seitenleiste listet die Tabs auf, die auf Sie warten. Siehe [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/).
- **macOS fragt nach dem Zugriff auf einen Ordner:** Diese Frage kommt von macOS und nicht vom Agent. Die Seite [LeapMux installieren](/docs/getting-started/installation/) erklärt, wie Sie diese Frage ein für alle Mal beantworten.

## Verwandte Seiten {#related}

- [Mit einem Agent chatten](/docs/agents/chat/): Stoppen Sie einen Agent und ändern Sie seine anderen Einstellungen.
- [Worktrees und Branches](/docs/workspace/worktrees-and-branches/): Geben Sie jedem Agent eine eigene Kopie der Dateien.
- [Funktionsmatrix](/docs/reference/agent-feature-matrix/): Genehmigungen, Fragen und Plan-Modus bei jedem Agent.
