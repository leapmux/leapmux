---
title: "Gemeinsames Gedächtnis und Rollen"
description: "Ein Gedächtnis für die Agents aller Anbieter: Fakten speichern, Änderungen von Agents prüfen, Rollen zuweisen und vorhandene Notizen importieren."
type: docs
weight: 5
source_blob: d60ee36ca81a3670d9b9310958c548f4ad37abb4
---

Das gemeinsame Gedächtnis enthält Fakten und Anweisungen, die jeder Agent in LeapMux liest, unabhängig von seinem Anbieter. Diese Seite zeigt, wie Sie es aktivieren, wie Sie mit den Einträgen arbeiten und wo LeapMux die Einträge speichert.

Ein **Eintrag** ist ein einzelner Fakt, zum Beispiel „Die Testdatenbank benötigt Port 5433“. Die meisten Einträge speichern die Agents, und Sie können eigene hinzufügen. Die **Anweisungen** sind die Regeln, die Sie genehmigen oder schreiben, zum Beispiel „Nie auf main pushen“.

## Das gemeinsame Gedächtnis aktivieren {#turn-the-shared-memory-on}

In einem neuen Konto ist das gemeinsame Gedächtnis deaktiviert.

1. Öffnen Sie **Preferences → Memory**.
2. Schalten Sie **Shared memory** ein.

Der Text am Schalter beschreibt, was sich ändert:

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. High-impact changes by agents appear in Tabs That Need You, and every change stays recoverable for 30 days. (Agents, die LeapMux startet, haben ein gemeinsames Gedächtnis. Solange es aktiviert ist, starten Claude Code, Codex und Muse Code in LeapMux ohne ihr eigenes Gedächtnis. Außerhalb von LeapMux ändert sich nichts. Bei einem Agent, der bereits läuft, ändert sich das eigene Gedächtnis erst beim nächsten Start. Weitreichende Änderungen durch Agents erscheinen in Tabs, die Ihre Aufmerksamkeit erfordern, und jede Änderung bleibt 30 Tage lang wiederherstellbar.)

Alle anderen Agents behalten ihre Einstellungen. Wenn Sie zum Beispiel das Gedächtnis von Grok Build oder Oh My Pi aktiviert haben, bleibt es auch in LeapMux aktiv.

Wenn Sie das gemeinsame Gedächtnis später deaktivieren, behält LeapMux die Einträge.

{{< screenshot src="memory-preferences" alt="Der Abschnitt Memory mit dem Schalter Shared memory, dem Import und den Rechnern, die das Gedächtnis speichern" caption="Unter Preferences → Memory schalten Sie das gemeinsame Gedächtnis ein." >}}

## Einträge lesen und ändern {#read-and-change-the-entries}

Öffnen Sie das Menü **`⋯`** neben **Workspaces** und wählen Sie **Memory…**. Sie können auch **Open Memory** in der [Befehlspalette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) auswählen.

{{< screenshot src="memory" alt="Links die Ebenen des Gedächtnisses, rechts die Anweisungen und die Einträge eines Repositorys" caption="Rechts stehen die Einträge eines Repositorys." >}}

LeapMux öffnet **Memory** in einem Tab. Platzieren Sie den Tab neben einem Chat oder einer Datei, um die Anweisungen mit der Arbeit zu vergleichen. Im Tab können Sie den Verlauf eines Eintrags lesen, eine Rolle bearbeiten oder einen Import prüfen. Jeder Workspace kann einen anderen Eintrag desselben gemeinsamen Gedächtnisses anzeigen. Wenn LeapMux keinen Tab öffnen kann, öffnet es einen Dialog.

Die Liste links zeigt die Ebenen. Eine **Ebene** legt fest, welche Agents einen Eintrag erhalten:

| Ebene | Welche Agents den Eintrag erhalten |
| --- | --- |
| **You** (Sie) | Jeder Agent auf jedem Rechner |
| Ein Repository | Jeder Agent, der in diesem Repository arbeitet, auf jedem Ihrer Rechner |
| Ein Workspace | Jeder Agent in diesem Workspace |
| Eine Rolle | Jeder Agent mit dieser [Rolle](#give-an-agent-a-role) |

Wenn zwei Einträge einander widersprechen, weist LeapMux den Agent an, dem spezifischeren zu folgen: Der Workspace hat Vorrang vor der Rolle, die Rolle vor dem Repository und das Repository vor **You**. `AGENTS.md` hat Vorrang vor einem Eintrag ohne die Markierung **Confirmed** (bestätigt).

Die Ebenen ordnen das Gedächtnis, schirmen Ihre Agents aber nicht voneinander ab: Ein Agent, der Befehle ausführen kann, kann auch die Einträge eines anderen Repositorys lesen und ändern. Jede Änderung lässt sich {{< duration account-store-retention >}} lang rückgängig machen.

- **Add Entry** fügt der angezeigten Ebene einen Eintrag hinzu.
- **Edit** ändert einen Eintrag. Die Markierung **Confirmed** zeigt danach, dass Sie den Text genehmigt haben. Das Textfeld funktioniert wie der Composer des Chats, aber `Enter` beginnt darin immer eine neue Zeile. Zum Speichern drücken Sie `⌘Enter` / `Ctrl+Enter`.
- **Move To** verschiebt einen Eintrag auf eine andere Ebene. Um mehrere Einträge auf einmal zu verschieben, wählen Sie diese vorher aus.
- **Undo** macht die letzte Änderung eines Eintrags mit der Markierung **New** (neu) rückgängig. Diese Änderung hat ein Agent vorgenommen, nachdem Sie das Gedächtnis zuletzt angesehen haben.
- **History…** zeigt die früheren Versionen und wer sie jeweils geschrieben hat.
- **Deleted** (gelöscht) am Ende der Liste enthält die Einträge, die Sie wiederherstellen können.

LeapMux bewahrt gelöschte Einträge und frühere Versionen {{< duration account-store-retention >}} lang auf. Eine Ebene enthält höchstens 500 Einträge, und ein Eintrag enthält höchstens 4.096 Byte Text.

Andere Agents sehen von einem langen Eintrag oft nur den Titel und den ersten Satz. Nennen Sie die wichtige Information deshalb in beiden. Die Agents sehen außerdem das Datum, an dem der Eintrag zuletzt geschrieben oder bestätigt wurde. Solange der Branch, auf dem ein Agent den Eintrag geschrieben hat, nicht gemergt ist, sehen sie auch diesen Branch. Eine importierte Notiz behält das Datum, an dem ihr Programm sie geschrieben hat.

Ein laufender Agent erhält eine Änderung zusammen mit seiner nächsten Eingabe. Was ihm derzeit vorliegt, zeigt die Zeile **Memory** in [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session).

## Prüfen, was Agents ändern {#review-what-agents-change}

Änderungen von Agents am gemeinsamen Gedächtnis, an Rollen, Anweisungen, Einstellungen des Gedächtnisses und Startstandards gelten sofort, und frühere Versionen bleiben {{< duration account-store-retention >}} lang wiederherstellbar. LeapMux lehnt einen Text immer ab, wenn es darin ein Passwort, ein Token oder einen Schlüssel erkennt, und entfernt unsichtbare Zeichen, damit Sie und Ihre Agents denselben Text lesen.

Normale unbestätigte Einträge auf **Repository**- oder **Workspace**-Ebene erhalten unter **Memory…** die Markierung **New** und eine Schaltfläche **Undo** zum Rückgängigmachen per Klick. Weitreichende Änderungen erstellen eine Prüfkarte in [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/):

- **Rollen, Anweisungen, Einstellungen des Gedächtnisses und Startstandards:** Jedes Erstellen, Bearbeiten oder Löschen durch einen Agent erstellt eine Karte, auch wenn das gemeinsame Gedächtnis deaktiviert ist.
- **Weitreichende Einträge:** jede Änderung durch einen Agent an einem **You**-Eintrag, einem **Role**-Eintrag oder einem **Confirmed**-Eintrag, jede Verschiebung nach **You** oder in eine **Role**, jede Löschung oder Verschiebung durch das Aufräumen eines gelöschten Branches sowie jede Folgeänderung an einem Eintrag, für den bereits eine aktive Karte besteht.

{{< screenshot src="memory-question" alt="Eine Prüfkarte New Entry: Token rotation unter Tabs That Need You mit den Schaltflächen Review…, Snooze, Dismiss und Delete" caption="Weitreichende Änderungen von Agents erstellen eine Prüfkarte unter Tabs That Need You." >}}

Über jede Karte in [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/) können Sie handeln, ohne den Agent zu unterbrechen:

- **Review…** öffnet einen Dialog mit dem aktuellen Zustand, den kumulativen Änderungen seit Version 1 und jeder früheren Version mit einer eigenen Schaltfläche **Restore**. Mit **Show Source** prüfen Sie den Markdown-Quelltext der Anweisungen. Klicken Sie auf **Acknowledge**, um den aktuellen Zustand beizubehalten und die Karte zu schließen.
- **Restore** (oder **Restore…**, wenn mehr als eine frühere Version vorhanden ist) setzt das Ziel auf eine frühere Version zurück. Das Wiederherstellen einer **Deleted Role** stellt sowohl die Rolle als auch jeden mit ihr gelöschten Eintrag wieder her (Einträge, die Sie bereits wiederhergestellt oder verschoben haben, werden übersprungen).
- **Delete** entfernt einen neu erstellten Eintrag oder eine neu erstellte Rolle. Bei einer neuen Rolle, die bereits Einträge oder weitere Bearbeitungen hat, öffnet **Delete** zuerst den Prüfdialog, damit nichts stillschweigend verloren geht.
- **Snooze** blendet die Karte für 30 Minuten, 2 Stunden oder bis morgen um 9:00 Uhr aus, und **×** (Dismiss) entfernt die Karte und behält den aktuellen Zustand bei. Nur Sie können eine Karte schließen oder zurückstellen, Repositorys verknüpfen oder Notizen importieren.

{{< screenshot src="role-approval-dialog" alt="Der Prüfdialog für eine geänderte Rolle Reviewer mit der Bypass-Warnung, den aktuellen Rollenfeldern, Changes since version 1, Earlier versions mit Schaltflächen Restore pro Version sowie Acknowledge." caption="Bei einer geänderten Rolle zeigt Review… die Bypass-Warnung, kumulative Diffs und Restore pro Version an." >}}

Über die Befehlszeile listet `leapmux memory notices` aktive Prüfkarten auf, `leapmux memory notices <notice>` zeigt Diffs und frühere Versionen, `leapmux memory revert <notice>` oder `leapmux role restore <role>` stellt eine frühere Version wieder her, `leapmux role list --deleted` zeigt wiederherstellbare gelöschte Rollen, und `leapmux memory dismiss <notice>` oder `leapmux memory snooze <notice>` schließt eine Karte oder stellt sie zurück.

## Einem Agent eine Rolle zuweisen {#give-an-agent-a-role}

Mit einer Rolle, zum Beispiel „Reviewer“, legen Sie einmal fest, welche Aufgabe ein Agent übernimmt. Eine Rolle enthält Anweisungen, eine optionale Beschreibung unter **When to use it** und eine geordnete Liste von Agents unter **Starts with** (startet mit). Jeder Agent mit dieser Rolle erhält deren Anweisungen und Einträge.

1. Öffnen Sie das Gedächtnis und wählen Sie links in der Liste **New Role…**.
2. Geben Sie **Name**, eine optionale Beschreibung unter **When to use it** und **Instructions** ein.
3. Wählen Sie unter **Starts with** ein Programm, ein Modell, den Denkaufwand und die Berechtigungen aus, oder lassen Sie eine Auswahl auf **Not set** (nicht festgelegt), damit der Launcher Ihre [Startstandards](/docs/agents/permissions/#launch-defaults) oder seine zuletzt verwendete Auswahl verwendet.
4. Klicken Sie im Launcher über dem Nachrichtenfeld auf **No Role** (keine Rolle) und wählen Sie die Rolle aus.

{{< screenshot src="role-dialog" alt="Das Formular Edit Role mit Name, When to use it, Instructions und Agents unter Starts with" caption="Das Formular Edit Role zeigt den Namen, wann die Rolle verwendet wird, die Anweisungen und die geordnete Liste der Agents unter Starts with." >}}

Der Launcher übernimmt die Vorgaben der Rolle. Um einem laufenden Agent eine andere Rolle zuzuweisen, klicken Sie mit der rechten Maustaste auf seinen Tab und wählen Sie **Role**. Der Agent erhält die neuen Anweisungen zusammen mit seiner nächsten Eingabe, behält aber sein Programm und sein Modell.

Eine Rolle funktioniert auch dann, wenn das gemeinsame Gedächtnis deaktiviert ist. Agents mit dieser Rolle erhalten dann die Anweisungen, aber nicht die Einträge. Mit einem Befehl kann jeder Agent weiterhin alle Rollen und deren Anweisungen lesen sowie Rollen, Anweisungen, Einstellungen des Gedächtnisses oder Startstandards ändern; jede Änderung erstellt eine Prüfkarte in [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/).

Für eine unabhängige Meinung kann ein neuer Agent auch [ohne das Gedächtnis des Workspaces starten](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab).

### Einer Rolle mehrere Agents geben {#give-a-role-several-agents}

Eine Rolle kann unter **Starts with** bis zu 10 Agents nach Priorität geordnet aufführen.

- Klicken Sie auf **Add Agent**, um eine weitere Zeile hinzuzufügen, und ändern Sie die Reihenfolge über den Ziehgriff oder über **Move Up** und **Move Down** im Menü **`⋯`**.
- Öffnen Sie in einer Zeile das Menü **`⋯`**, um **More Agent Options** festzulegen, einzuschränken, auf welchen **Machines** der Agent laufen darf (exakte Namen oder Muster mit `*` und `?`), oder **Systems** auf macOS, Linux oder Windows zu begrenzen.
- Wenn Sie einen einzelnen Agent mit der Rolle öffnen, wählt LeapMux den ersten Agent aus der Liste, der auf diesem Rechner installiert und erlaubt ist. Öffnen Sie im Launcher das Rollenmenü und wählen Sie einen Eintrag unter **Agents of** `<role>` aus, um einen anderen Agent der Rolle auszuwählen.
- Bei einer Kontorolle wählt der Launcher diesen Rechner automatisch aus, wenn jeder Agent der Rolle nur einen einzigen Rechner mit exaktem Namen zulässt. Repository-Rollen ändern den ausgewählten Rechner nicht.
- Agent Skills wie [`/leapmux-review` und `/leapmux-council`](/docs/cli/agent-skills/) lesen **When to use it** und können mehrere einsatzbereite Agents derselben Rolle der Reihe nach öffnen.

### Rollen in einem Repository teilen {#share-roles-in-a-repository}

Legen Sie `.leapmux/conf/roles.yaml` auf der obersten Ebene eines Git-Checkouts ab, um Rollen mit Ihrem Team zu teilen:

```yaml
roles:
  - name: Reviewer
    when: A second opinion on a plan or a large diff.
    instructions: |
      Report only defects that you can prove in the code.
    agents:                         # The preferred one first.
      - provider: codex
        model: gpt-6.2
        effort: xhigh
        permissions: smart          # Or permission_mode.
        options:
          service_tier: fast
        workers: ["gpu-*"]          # Without it: each machine.
        systems: [linux]            # macos, linux, or windows. Without it: each system.
      - provider: claude
        model: opus
        effort: high
```

- **Welcher Ordner zählt:** LeapMux liest `.leapmux/conf/roles.yaml` aus dem Arbeitsordner des Agents, bevor es einen neuen Worktree oder Branch anlegt. Ordner außerhalb von Git und Scratch-Ordner haben keine Repository-Rollen.
- **Gleicher Name an beiden Stellen:** Wenn Sie in Ihrem Konto ebenfalls eine Rolle mit demselben Namen haben (unabhängig von Groß- und Kleinschreibung), hat Ihre Rolle Vorrang, wenn Sie die Rolle über ihren Namen angeben. Beide erscheinen in der Liste, und die vollständige ID `id:repository:<name>` wählt die Repository-Rolle aus.
- **Kein eigenes Gedächtnis:** Eine Repository-Rolle hat kein gemeinsames Gedächtnis auf Rollenebene. Speichern Sie Fakten für das Projekt stattdessen mit `--level repository`.
- **Änderungen gelten für neue Agents:** Ein laufender Agent behält die Anweisungen, mit denen er gestartet ist. Änderungen an `.leapmux/conf/roles.yaml` gelten für neue Agents und für Agents, denen die Rolle erneut zugewiesen wird.
- **Dateigrenzen und Fehler:** Die Datei muss eine reguläre Datei mit höchstens 256 KB sein. Ein Syntax- oder Schemafehler zeigt die betroffene Zeile an, ohne Ihre Kontorollen auszublenden.

Repository-Rollen können **Bypass permissions** ohne zusätzliche Bestätigung festlegen. Siehe [Inhalte, die nicht von Ihnen stammen](/docs/security/trust-model/#content-that-you-did-not-write), bevor Sie Rollen aus einem nicht vertrauenswürdigen Repository verwenden.

## Vorhandene Notizen importieren {#import-the-notes-that-you-have}

Viele Agent-Programme legen eigene Notizen an. Andere Agents sehen diese Notizen erst, nachdem Sie sie importiert haben.

1. Klicken Sie unter **Memory** oder **Preferences → Memory** auf **Import Memories…**.
2. Wählen Sie den Rechner und das Programm aus.
3. Wählen Sie die Notizen aus, legen Sie für jede Notiz eine Ebene fest und klicken Sie auf **Import**.

LeapMux ändert oder löscht nie eine Datei des Programms. Ein zweiter Import erkennt die Notizen, die Sie bereits importiert haben.

| Programm | Wo es seine Notizen speichert |
| --- | --- |
| Claude Code | `~/.claude/projects/<project>/memory/` |
| Codex | `~/.codex/memories/MEMORY.md` |
| ZCode | `~/.zcode/cli/memories/projects/<project>/memory/` |
| Qoder CLI | `~/.qoder/memory/` und `~/.qoder/projects/<project>/memory/` |
| Muse Code | `~/.local/share/muse/memory/` und `.agents/memory/` im Repository |
| Grok Build | `~/.grok/memory-v2/` |
| Oh My Pi | `learned.md` in seinem Ordner `memories` |
| Command Code | `~/.commandcode/taste/` und `.commandcode/taste/` im Repository |
| Hermes | `~/.hermes/memories/` |
| Antigravity CLI | `~/.gemini/antigravity/memory/` |

Die Notizen von GitHub Copilot kann LeapMux nicht importieren, weil dieses Programm sie auf GitHub speichert.

## Regelmäßig aufräumen {#tidy-up-regularly}

Wenn Ihr gemeinsames Gedächtnis wächst, können Sie eine Automatisierung einrichten, die Einträge prüft, Duplikate zusammenführt, veraltete Fakten mit Ihren Repositorys abgleicht und überholte Einträge markiert.

1. Öffnen Sie das Gedächtnis (**`⋯`** neben **Workspaces** → **Memory…**).
2. Klicken Sie in der Seitenleiste von **Memory** auf **Tidy Up Regularly…**. Das Formular **New Automation** öffnet sich vorausgefüllt mit dem Zeitplan zum Aufräumen, der Anweisung und den Rechten.
3. Wählen Sie den Rechner, den Agent und den Zeitplan aus und klicken Sie auf **Create Automation**.

Um die Automatisierung über die Befehlszeile zu erstellen, führen Sie `leapmux memory tidy` aus (`--dry-run` für eine Vorschau).

So funktioniert eine Automatisierung zum Aufräumen des Gedächtnisses:

- **Läuft nur, wenn sich genug geändert hat:** Vor einer geplanten Ausführung prüft LeapMux, ob sich seit dem letzten Aufräumen mindestens 10 Einträge geändert haben. Bei weniger als 10 geänderten Einträgen startet keine Ausführung.
- **Was eine Prüfkarte erstellt:** Der aufräumende Agent bearbeitet oder löscht unbestätigte Einträge direkt, und Änderungen an bestätigten Einträgen, Einträgen auf Benutzerebene, Einträgen auf Rollenebene oder Einträgen gelöschter Branches gelten sofort und erstellen eine Prüfkarte in [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/), damit Sie sie {{< duration account-store-retention >}} lang prüfen oder wiederherstellen können.
- **Kosten:** Jede Ausführung startet eine Sitzung eines Coding-Agents mit Ihrem Abonnement oder API-Schlüssel und liest in Ihren Repositorys, um Fakten zu überprüfen.
- **Sichtbarkeit über Repositorys hinweg:** Ein aufräumender Agent sieht das Gedächtnis aller Ihrer Repositorys auf diesem Rechner und kann daher einen Fakt von einem Repository in ein anderes übertragen.
- **Anhalten oder bei Bedarf starten:** Öffnen Sie das Menü **`⋯`** des Workspaces der Automatisierung in der Seitenleiste, um **Pause** oder **Run Now** zu wählen, oder führen Sie über die Befehlszeile `leapmux automation pause <automation>` oder `leapmux automation run <automation>` aus.

## Einträge in AGENTS.md übernehmen {#write-entries-into-agentsmd}

Übernehmen Sie einen Fakt in `AGENTS.md`, wenn auch Ihr Team und die Agents außerhalb von LeapMux ihn benötigen.

1. Öffnen Sie das Repository im Gedächtnis und klicken Sie auf **Incorporate into AGENTS.md…**. Der Launcher öffnet sich mit dieser Aufgabe und mit einem neuen Worktree.
2. Wählen Sie den Agent aus und klicken Sie auf **Send**. Der Agent schreibt die Einträge, die weiterhin zutreffen, auf einem eigenen Branch in die Datei.
3. Prüfen Sie den Branch und mergen Sie ihn.

LeapMux löscht einen Eintrag, sobald der Standard-Branch dessen Text enthält. Wenn nicht Sie, sondern ein Agent die Aufgabe gestartet hat, fragt LeapMux Sie vorher bei jedem Eintrag mit der Markierung **Confirmed**. Einen gelöschten Eintrag finden Sie noch {{< duration account-store-retention >}} lang unter **Deleted**.

## Wo LeapMux das Gedächtnis und die Titel speichert {#where-leapmux-keeps-the-memory-and-the-titles}

Jeder Ihrer Rechner speichert das vollständige gemeinsame Gedächtnis und die Titel aller Ihrer Workspaces im Klartext in der Datei `worker.db` seines Workers. Der Hub leitet lediglich Änderungen von einem Rechner an die anderen weiter, in einer Form, die er nicht lesen kann. Was damit geschützt ist, beschreibt die Seite [Vertrauensmodell](/docs/security/trust-model/#how-leapmux-protects-workspace-titles).

- **Mindestens ein Rechner muss online sein.** Andernfalls zeigt die App die letzten Titel und Einträge, die sie kennt, und Sie können diese nicht ändern.
- **Ein neuer Rechner** erhält seine Kopie von einem anderen Rechner, der online ist. Bis dahin kann er nur neue Einträge und die Titel neuer Workspaces speichern. Wenn es Ihre anderen Rechner nicht mehr gibt, [entfernen Sie diese](/docs/machines/workers/#remove-a-machine). Der neue Rechner arbeitet dann mit dem weiter, was er hat.
- **Ein Rechner, der offline war,** erhält die Änderungen, sobald er wieder online ist. Wenn er länger als {{< duration account-store-retention >}} offline war, erhält er eine vollständige Kopie.
- **Ein Rechner, den Sie entfernen,** behält die Kopie auf seinem Datenträger und erhält keine weiteren Änderungen. Wenn es Ihr einziger Rechner war, verlieren Sie das Gedächtnis und die Titel, es sei denn, Sie [registrieren denselben Rechner erneut](/docs/self-hosting/managing-workers/#remove-a-worker).

**Preferences → Memory → Where LeapMux keeps it** führt die Rechner auf und zeigt, welche davon auf dem neuesten Stand sind.

### Eine Sicherung anlegen {#keep-a-backup}

Ein zweiter Rechner dient als vollständige Sicherung. Wenn Sie nur einen Rechner haben, führen Sie von Zeit zu Zeit eine dieser Aktionen aus:

- **Speichern Sie das Gedächtnis in einer Datei.** Wählen Sie **Export All…** im Menü **`⋯`** einer beliebigen Ebene. Die Datei enthält die Einträge, die Anweisungen, die Rollen und die verknüpften Repositorys. Frühere Versionen, gelöschte Einträge und Titel enthält sie nicht. Um die Datei wieder einzulesen, klicken Sie auf **Import Memories…** und wählen Sie in der Liste der Programme **Exported File…**.
- **[Sichern Sie den Worker](/docs/self-hosting/upgrade-backup-remove/).** Nur eine Kopie von `worker.db` enthält auch die Titel Ihrer Workspaces.

## Einschränkungen einzelner Agents {#limits-of-single-agents}

- **Command Code** erhält das Gedächtnis, kann aber nur mit **Bypass permissions** einen Eintrag speichern. In seinem anderen Modus lehnt Command Code jeden Befehl ab, der eine Berechtigung erfordert.
- **Codex und Muse Code** müssen `leapmux` außerhalb ihrer Sandbox ausführen, solange deren Netzwerk ausgeschaltet ist, und bitten dafür um Erlaubnis. Einen einfachen `leapmux memory`-Befehl [genehmigt LeapMux von sich aus](/docs/agents/permissions/#answer-an-approval-prompt), außer auf einem Windows-Rechner. Alle anderen Anfragen sehen Sie.
- **Die Subagents eines Programms** erhalten das Gedächtnis nicht von selbst, außer bei Codex, Antigravity CLI und DeepSeek Harness. Mit `leapmux memory list` können die Subagents es lesen.

## Die Befehlszeile verwenden {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "Port 5432 belongs to the main database." --title "The test database needs port 5433" --level repository
leapmux memory tidy --dry-run
leapmux memory export --output memory.md
leapmux agent open --role Reviewer
```

Alle Befehle finden Sie unter [Befehle für Gedächtnis und Rollen](/docs/reference/commands/memory/).

## Wenn etwas nicht funktioniert {#if-something-goes-wrong}

### Zwei Repositorys sollen ihre Einträge gemeinsam nutzen {#two-repositories-should-share-their-entries}

LeapMux erkennt ein Repository an seinem Remote. Wenn Sie das Remote eines Checkouts ändern, fragt LeapMux, ob Sie die Einträge behalten möchten. Bei einem Fork oder einem Mirror wählen Sie **Same Repository As…** im Menü **`⋯`** des Repositorys. Die Agents beider Repositorys lesen dann die Einträge von beiden.

### Ein Eintrag zeigt „Not sent yet“ {#an-entry-shows-not-sent-yet}

Der Eintrag ist noch nicht gesendet, weil dieser Rechner den Hub nicht erreicht oder noch darauf wartet, dass ihm ein anderer Rechner die Kopie des Gedächtnisses sendet. Daher hat noch kein anderer Rechner und kein Agent den Eintrag. LeapMux sendet ihn, sobald die Verbindung wieder besteht oder die Kopie angekommen ist.

## Verwandte Seiten {#related}

- [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/): Prüfen Sie, was Agents geändert haben, und beantworten Sie ihre Fragen.
- [Einen Agent starten](/docs/agents/start-an-agent/): Wählen Sie das Programm, das Modell und die Rolle aus.
- [Einen Workspace archivieren oder löschen](/docs/workspace/archive-and-delete/): Entscheiden Sie, was mit den Einträgen eines Workspaces geschieht.
