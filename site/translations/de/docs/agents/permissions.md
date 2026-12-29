---
title: "Berechtigungen und Genehmigungen"
description: "Was ein neuer Agent ohne Rückfrage tut, wie Sie ihn öfter oder seltener nachfragen lassen und wie Sie auf Genehmigungsanfragen, Fragen und Pläne antworten."
type: docs
weight: 4
source_blob: 7b13ec1a8d91d2e92e0e4b07866af0b44829675c
---

Ein Agent fragt Sie, bevor er etwas tut, das sein Berechtigungsmodus nicht erlaubt. Diese Seite erklärt, was ein neuer Agent ohne Rückfrage tut, wie Sie das ändern und wie Sie dem Agent antworten.

{{< callout type="warning" >}}
Ein Worktree trennt Dateien. Er ist keine Sandbox. Ein Agent läuft unter Ihrem Betriebssystemkonto. Wenn er nicht nachfragt und keine eigene Sandbox hat, kann er alles lesen, ändern und versenden, was auch Sie lesen, ändern und versenden können.
{{< /callout >}}

## Startstandards {#launch-defaults}

Öffnen Sie **Preferences → Agents**, um unter **Launch defaults** den Standard-Agent, das Standardmodell, den Denkaufwand und die Berechtigungen für neue Agents auf Ihren Rechnern festzulegen:

| Zeile | Standardwert | Gilt für |
| --- | --- | --- |
| **New agent tabs** | **Smart**-Berechtigungen | Agents, die Sie im Launcher oder mit `leapmux agent open` öffnen |
| **Agents that an agent opens** | **Smart**-Berechtigungen | Untergeordnete Agents und prüfende Agents, die ein anderer Agent öffnet |
| **New automations** | **Smart**-Berechtigungen | Die Vorauswahl im Formular **New Automation**. Bestehende Automatisierungen behalten ihre eigenen Einstellungen. |

Wenn zwei oder mehr Worker online sind, können Sie mit **Models from** die installierten Agents und Modelle eines anderen Workers prüfen, ohne die Einstellungen zu verlassen. In jeder Zeile können Sie optional einen Agent und ein Modell wählen (lassen Sie **Not set** ausgewählt, um Ihren zuletzt verwendeten Agent beizubehalten), nach Auswahl eines Agents optional einen Denkaufwand sowie Berechtigungen (**Agent’s Default**, **Smart** oder **Bypass**).

Wenn LeapMux einen neuen Agent öffnet, bestimmt es jede Einstellung in dieser Reihenfolge:

1. Eine ausdrückliche Auswahl, die Sie im Launcher, im Formular für Automatisierungen oder über die Befehlszeile (`--provider`, `--model`, `--effort` oder `--permissions`) treffen.
2. Die Einstellungen des ausgewählten Agents in der [Rolle](/docs/workspace/shared-memory/#give-an-agent-a-role), falls dieser Agent welche festlegt.
3. Die passende Zeile unter **Launch defaults**. Ist der Standard-Agent auf dem Ziel-Worker nicht installiert, verwendet LeapMux einen anderen verfügbaren Agent und behält die Berechtigungen der Zeile bei. Fehlt ein gespeichertes Modell oder ein gespeicherter Denkaufwand auf diesem Worker, überspringt LeapMux die Einstellung sauber.
4. Das eigene Standardmodell, der eigene Denkaufwand und der eigene Standardmodus des Agents, einschließlich des Falls, dass **Smart** für einen Agent gewählt ist, der keinen **Smart**-Modus hat.

LeapMux wählt **Bypass permissions** nie von selbst aus. Es startet einen Agent nur dann mit **Bypass permissions**, wenn Sie **Bypass** unter **Launch defaults**, in einer Rolle (einschließlich einer Rolle in `.leapmux/conf/roles.yaml`; siehe [Vertrauensmodell](/docs/security/trust-model/#content-that-you-did-not-write)), im Launcher oder in einem Befehl auswählen. Ein Agent kann **Launch defaults** mit `leapmux agent defaults` ändern. Die Änderung gilt sofort und erstellt eine Karte **Changed Launch Defaults** in [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/), in der Sie den Diff prüfen, jede frühere Version {{< duration account-store-retention >}} lang wiederherstellen oder die Karte schließen können. Karten, die **Bypass** oder einen Agent auswählen, der ohne Rückfrage arbeitet, zeigen in der Seitenleiste und in **Review…** eine bernsteinfarbene Warnung.

## Was ein neuer Agent tun kann {#what-a-new-agent-can-do}

Wenn **Smart** ausgewählt ist (Standard), startet jeder Agent, der einen **Smart**-Modus bietet, in diesem Modus. Mit **Agent’s Default** oder wenn ein Agent keinen **Smart**-Modus hat, startet er in seinem eigenen Standardmodus. Zwei Agents arbeiten trotzdem ohne Rückfrage: Pi immer, und OpenCode so lange, bis Sie **Permissions** auf **Ask Before Changes** setzen oder Regeln schreiben, die eine Rückfrage verlangen.

{{< agent-start-modes >}}

Wenn Ihre Installation von Claude Code, Antigravity CLI oder GitHub Copilot den Modus **Smart** ablehnt, fällt der Agent auf seinen eigenen Standardmodus zurück, der öfter nachfragt. Auch eine [fortgesetzte Sitzung](/docs/agents/restart-and-fork/#resume-an-old-session) kann in einem anderen Modus starten.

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
- Der Plan-Modus ist bei Muse Code nicht verfügbar. In Antigravity CLI verhindert er keine Dateiänderungen.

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
- Um die Aktion abzulehnen, klicken Sie auf **Deny**. Die meisten Agents arbeiten ohne diese Aktion weiter. GitHub Copilot, Grok Build und OpenCode beenden stattdessen ihren Durchgang.
- Um sie mit einer Begründung abzulehnen, geben Sie den Grund in den Composer ein oder hängen Sie eine Datei an und klicken Sie auf **Send Feedback**. Der Agent liest den Grund und arbeitet weiter.
- Um stattdessen den Durchgang zu stoppen, klicken Sie auf die quadratische Schaltfläche **Interrupt** in der Ecke der Anfrage.

Solange das [gemeinsame Gedächtnis](/docs/workspace/shared-memory/) aktiviert ist, genehmigt LeapMux von sich aus die Befehle, mit denen ein Agent das Gedächtnis liest und dessen Einträge ändert, zum Beispiel `leapmux memory create`. Für eine [Automatisierung zum Aufräumen des Gedächtnisses](/docs/workspace/shared-memory/#tidy-up-regularly) oder wenn Sie die Befehle selbst ausführen, genehmigt LeapMux außerdem `leapmux memory check` und `leapmux memory tidy-next`. Sie sehen dafür keine Anfrage, solange der Befehl allein steht, also ohne Pipe, ohne Variable, ohne die Option `--file` und ohne einen zweiten Befehl. Befehle, die Rollen, Anweisungen, Einstellungen des Gedächtnisses oder Startstandards ändern, werden nicht automatisch genehmigt; ein Agent im Modus **Smart** fragt daher zuerst nach der Shell-Berechtigung. Bei einem Agent auf einem Windows-Rechner sehen Sie dennoch jede Anfrage.

Neben diesen Schaltflächen zeigen viele Anfragen ein Minuszeichen, **Smart** und **Bypass**. **Smart** und **Bypass** ändern zusammen mit Ihrer Genehmigung den Modus der Sitzung. Das Minuszeichen (**Unchanged**) behält den Modus bei.

Wenn ein Agent keine Möglichkeit bietet, eine Aktion abzulehnen, zeigt LeapMux **Cancel**. Damit lehnen Sie die Aktion ab und beenden den Durchgang.

LeapMux [speichert jede Datei](/docs/agents/chat/#how-an-agent-reads-a-pdf) einer Ablehnung oder einer Antwort auf dem Rechner des Agents und übergibt dem Agent den Pfad.

### In der Seitenleiste antworten {#answer-from-the-sidebar}

Die [Liste unter **Workspaces**](/docs/workspace/attention/) zeigt die Anfragen aller Ihrer Agents, jeweils mit dem Befehl oder der Datei. Unter einem Befehl oder einer Datei zeigt die Liste auch die weiteren Argumente der Anfrage, etwa ein Zeitlimit. Gehört die Anfrage zu einem anderen Ordner als dem des Agents, zeigt sie auch diesen Ordner. Hermes sendet den Grund seiner Anfrage mit. Wenn der Grund etwas über den Befehl aussagt, zeigt die Liste ihn als Satz unter dem Befehl. Andernfalls zeigt ihn nur der Dialog von **Review…**. Den Tab müssen Sie dafür nicht öffnen.

- **Allow** erlaubt nur diese eine Aktion und erteilt nie eine der dauerhaften Berechtigungen, die der Chat anbietet. Einige Genehmigungen gelten trotzdem über die jeweilige Anfrage hinaus. Ein Agent merkt sich zum Beispiel einen Ordner, dem Sie vertrauen, und Codex behält eine zusätzliche Berechtigung bis zum Ende des Durchgangs. Der Text über der Schaltfläche weist dann darauf hin, zum Beispiel mit „Allow holds for this turn.“ (die Genehmigung gilt für diesen Durchgang).
- Der Pfeil neben **Allow** öffnet ein Menü mit **Allow and Use Smart Permissions** und **Allow and Use Bypass Permissions**. Beide Einträge erlauben die Aktion und ändern danach den Modus der Sitzung. Das Menü zeigt nur die Modi, die der Agent hat und noch nicht verwendet.
- **Review…** steht an der Stelle von **Allow**, wenn Sie vor der Entscheidung mehr sehen müssen. Die Schaltfläche öffnet einen Dialog mit dem gesamten Inhalt, und darunter stehen **Deny** und **Allow**. Das geschieht in drei Fällen:
  - Die Liste kann den Text nicht vollständig zeigen. Dank dieser Schaltfläche erlauben Sie nie einen Befehl, von dem Sie nur einen Teil gesehen haben. In eine breitere Seitenleiste passen auch längere Befehle.
  - Der Agent will eine Datei ändern. Die Liste zeigt nur den Pfad und die Anzahl der geänderten Zeilen, und der Dialog zeigt die Änderung selbst.
  - LeapMux kennt nicht alle Argumente der Anfrage. Der Dialog weist dann darauf hin, und **Open Chat** öffnet den Chat.
- **Deny** lehnt die Aktion ab. Wenn die Ablehnung auch den Durchgang beendet, heißt die Schaltfläche **Deny & Stop**. Wenn der Agent weiterarbeiten soll, klicken Sie auf den Eintrag und lehnen Sie die Aktion im Chat mit einer Begründung ab.

Die Liste und der Dialog zeigen jedes unsichtbare Zeichen als sichtbare Zeichenfolge, etwa `\u{200b}`. In einem Befehl, einem Pfad, einem Argument und im Text einer Codedatei gilt das auch für Leerzeichen, die eine Shell nicht als Leerzeichen behandelt, etwa ein geschütztes Leerzeichen (`\u{a0}`).

Der Dialog zeigt eine Änderung so, wie der Agent sie gesendet hat. Die Datei auf der Festplatte kann inzwischen anders aussehen. Manche Tools senden nur den Pfad der Datei. Der Dialog weist dann darauf hin, dass LeapMux die Änderung nicht zeigen kann. Im Chat sehen Sie, was der Agent zuvor getan hat.

Eine Schaltfläche ist deaktiviert, wenn die Anfrage keine solche Antwort anbietet oder wenn Sie für die Entscheidung die vollständige Anfrage lesen müssen. Klicken Sie dann auf den Eintrag und antworten Sie im Chat.
## Eine Frage beantworten {#answer-a-question}

{{< screenshot src="question-prompt-banner" alt="Eine Frage des Agents mit drei Optionen, einem Feld mit dem Text Type a custom answer und den Schaltflächen Stop, Use Recommended und Submit" caption="Wählen Sie eine Option aus oder geben Sie eine eigene Antwort ein." >}}

Wählen Sie eine Option aus, geben Sie eine Antwort in den Composer ein oder hängen Sie eine Datei an und klicken Sie auf **Submit**. Wenn eine Frage nur eine Option zulässt, ersetzt Ihr Text oder Ihre Datei die Option. Wenn sie mehrere Optionen zulässt, erhält der Agent Ihren Text und Ihre Dateien zusammen mit den Optionen.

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
     - Codex, GitHub Copilot und Oh My Pi behalten die Berechtigungen, die sie jetzt haben, auch wenn das **Bypass permissions** ist.
     - Antigravity CLI verwendet den Modus **Default**, der vor Dateiänderungen und Befehlen nachfragt.
     - Devin verwendet den Modus **Code**, der Dateien im Ordner ändert und vor Befehlen oder Änderungen außerhalb des Ordners nachfragt.
     - ZCode verwendet den Modus **Build**, der Dateien ändert, Befehle ausführt und vor riskanten Aktionen nachfragt.
     - Qoder CLI verwendet den Modus **Accept Edits**, der Dateien ohne Rückfrage ändert.
   - Grok Build, DeepSeek Harness und Pi zeigen keine solche Auswahl. Diese Agents arbeiten mit den Berechtigungen weiter, die sie jetzt haben.
3. Um die Arbeit mit einem leeren Kontext zu beginnen, der nur den Plan enthält, schalten Sie **Clear Context** ein. Die Zahl daneben zeigt, wie voll der Kontext jetzt ist.
4. Klicken Sie auf **Approve**. Um den Plan zu ändern, geben Sie in den Composer ein, was falsch ist, oder hängen Sie eine Datei an, und klicken Sie auf **Send Feedback**. **Reject** lehnt den Plan ohne Begründung ab. In beiden Fällen bleibt der Agent im Plan-Modus.

OpenCode, Command Code und Hermes schreiben einen Plan und bitten nicht um eine Genehmigung. Ändern Sie in OpenCode und Command Code den Modus selbst, um die Arbeit zu beginnen.

## Einem Agent ein Passwort oder einen Schlüssel geben {#give-an-agent-a-password-or-a-key}

Einige Agents können nach einem Secret fragen, zum Beispiel nach dem `sudo`-Passwort, das Hermes für einen Befehl benötigt. Das Feld verbirgt den Wert, bis Sie auf **Show Value** klicken.

- Ihr Browser behält den Wert nur, bis Sie ihn senden oder die Seite neu laden.
- LeapMux sendet den Wert einmal an den Agent und speichert ihn nicht. Der Chat zeigt **Secret sent**.
- LeapMux hat keine Kontrolle darüber, was der Agent mit dem Wert tut.

Senden Sie ein Passwort nie als normale Nachricht. Jede Nachricht bleibt im Chat gespeichert.

## Die Befehlszeile verwenden {#use-the-command-line}

Starten Sie einen Agent mit einer Voreinstellung oder ändern Sie die Voreinstellung eines laufenden Agents:

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

`--permissions` schlägt fehl, wenn der Agent die Voreinstellung nicht hat, und `--permissions default` verwendet den eigenen Standardmodus des Agents. Ohne `--provider`, `--model`, `--effort` oder `--permissions` verwendet `leapmux agent open` Ihre Startstandards (`leapmux agent defaults`). `leapmux agent providers` führt die Voreinstellungen jedes Agents auf.

Antworten Sie einem Agent über ein Terminal oder ein Skript:

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
leapmux agent deny <agent> --message "The build fails" --attach build.log
```

`leapmux agent requests` gibt jede Anfrage vollständig aus, auch einen langen Befehl und die Änderung einer Datei.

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
