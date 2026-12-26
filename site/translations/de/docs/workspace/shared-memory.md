---
title: "Gemeinsames Gedächtnis und Rollen"
description: "Ein Gedächtnis für die Agents aller Anbieter: Fakten speichern, Änderungen durch Agents steuern, Rollen zuweisen und vorhandene Notizen importieren."
type: docs
weight: 5
source_blob: df5b25b065d402a5876950c7833114af622b6652
---

Das gemeinsame Gedächtnis enthält Fakten und Anweisungen, die jeder Agent in LeapMux liest, unabhängig von seinem Anbieter. Diese Seite zeigt, wie Sie es aktivieren, wie Sie mit den Einträgen arbeiten und wo LeapMux die Einträge speichert.

Ein **Eintrag** ist ein einzelner Fakt, zum Beispiel „Die Testdatenbank benötigt Port 5433“. Die meisten Einträge speichern die Agents, und Sie können eigene hinzufügen. Die **Anweisungen** sind die Regeln, die nur Sie schreiben, zum Beispiel „Nie auf main pushen“.

## Das gemeinsame Gedächtnis aktivieren {#turn-the-shared-memory-on}

In einem neuen Konto ist das gemeinsame Gedächtnis deaktiviert.

1. Öffnen Sie **Preferences → Memory**.
2. Schalten Sie **Shared memory** ein.

Der Text am Schalter beschreibt, was sich ändert:

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, GitHub Copilot, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. (Agents, die LeapMux startet, haben ein gemeinsames Gedächtnis. Solange es aktiviert ist, starten Claude Code, Codex, GitHub Copilot und Muse Code in LeapMux ohne ihr eigenes Gedächtnis. Außerhalb von LeapMux ändert sich nichts. Bei einem Agent, der bereits läuft, ändert sich das eigene Gedächtnis erst beim nächsten Start.)

Alle anderen Agents behalten ihre Einstellungen. Wenn Sie zum Beispiel das Gedächtnis von Grok Build oder Oh My Pi aktiviert haben, bleibt es auch in LeapMux aktiv.

Wenn Sie das gemeinsame Gedächtnis später deaktivieren, behält LeapMux die Einträge.

{{< screenshot src="memory-preferences" alt="Der Abschnitt Memory mit dem Schalter Shared memory, der Auswahl zwischen Smart und Bypass, dem Import und den Rechnern, die das Gedächtnis speichern" caption="Unter Preferences → Memory schalten Sie das gemeinsame Gedächtnis ein." >}}

## Einträge lesen und ändern {#read-and-change-the-entries}

Öffnen Sie das Menü **`⋯`** neben **Workspaces** und wählen Sie **Memory…**. Sie können auch **Open Memory** in der [Befehlspalette](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette) auswählen.

{{< screenshot src="memory" alt="Links die Ebenen des Gedächtnisses, rechts die Anweisungen und die Einträge eines Repositorys" caption="Rechts stehen die Einträge eines Repositorys." >}}

Die Liste links zeigt die Ebenen. Eine **Ebene** legt fest, welche Agents einen Eintrag erhalten:

| Ebene | Welche Agents den Eintrag erhalten |
| --- | --- |
| **You** (Sie) | Jeder Agent auf jedem Rechner |
| Ein Repository | Jeder Agent, der in diesem Repository arbeitet, auf jedem Ihrer Rechner |
| Ein Workspace | Jeder Agent in diesem Workspace |
| Eine Rolle | Jeder Agent mit dieser [Rolle](#give-an-agent-a-role) |

Wenn zwei Einträge einander widersprechen, weist LeapMux den Agent an, dem spezifischeren zu folgen: Der Workspace hat Vorrang vor der Rolle, die Rolle vor dem Repository und das Repository vor **You**. `AGENTS.md` hat Vorrang vor einem Eintrag ohne die Markierung **Confirmed** (bestätigt).

- **Add Entry** fügt der angezeigten Ebene einen Eintrag hinzu.
- **Edit** ändert einen Eintrag. Die Markierung **Confirmed** zeigt danach, dass Sie den Text genehmigt haben. Das Textfeld funktioniert wie der Composer des Chats, aber `Enter` beginnt darin immer eine neue Zeile. Zum Speichern drücken Sie `⌘Enter` / `Ctrl+Enter`.
- **Move to** verschiebt einen Eintrag auf eine andere Ebene. Um mehrere Einträge auf einmal zu verschieben, wählen Sie diese vorher aus.
- **Undo** macht die letzte Änderung eines Eintrags mit der Markierung **New** (neu) rückgängig. Diese Änderung hat ein Agent vorgenommen, nachdem Sie das Gedächtnis zuletzt angesehen haben.
- **History…** zeigt die früheren Versionen und wer sie jeweils geschrieben hat.
- **Deleted** (gelöscht) am Ende der Liste enthält die Einträge, die Sie wiederherstellen können.

LeapMux bewahrt gelöschte Einträge und frühere Versionen {{< duration account-store-retention >}} lang auf. Eine Ebene enthält höchstens 500 Einträge, und ein Eintrag enthält höchstens 4.096 Byte Text.

Ein laufender Agent erhält eine Änderung zusammen mit seiner nächsten Eingabe. Was ihm derzeit vorliegt, zeigt die Zeile **Memory** in [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session).

## Festlegen, was Agents ändern dürfen {#decide-what-agents-may-change}

Unter **Preferences → Memory → When an agent changes the memory** gibt es zwei Modi:

- **Smart** ist der Standard. Fakten über ein Repository oder einen Workspace speichert ein Agent ohne Rückfrage. Er fragt Sie, bevor ein Eintrag für alle Agents oder für eine Rolle gilt und bevor er einen bestätigten Eintrag ändert.
- Mit **Bypass** können Agents Einträge ohne Rückfrage speichern, ändern und löschen.

Der Modus ändert nichts daran, was ein Agent ausführen darf. Siehe dazu [Berechtigungen und Genehmigungen](/docs/agents/permissions/). In beiden Modi lehnt LeapMux einen Text ab, in dem es ein Passwort, ein Token oder einen Schlüssel erkennt. Agents können die Anweisungen, die Rollen und diese Einstellungen nie ändern.

{{< screenshot src="memory-question" alt="Die Frage eines Agents, der einen Eintrag hinzufügen möchte, mit den Schaltflächen Deny und Allow und dem Menü neben Allow" caption="Ein Agent fragt nach, bevor er einen Eintrag für alle Agents hinzufügt." >}}

Eine solche Frage erscheint in der [Liste der Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/). Der Agent wartet nicht auf Ihre Antwort. Er arbeitet weiter und erhält Ihre Antwort zusammen mit seiner nächsten Eingabe.

- **Allow** speichert den Eintrag und bestätigt ihn.
- **Allow for This Workspace Only** (nur für diesen Workspace erlauben) im Menü neben **Allow** speichert den Text als Eintrag dieses Workspaces. Wenn der Agent einen vorhandenen Eintrag ändern möchte, bleibt dieser für alle Agents außerhalb dieses Workspaces unverändert. Eine Meldung weist darauf hin, dass der alte Eintrag erhalten bleibt, und ihre Schaltfläche **Undo** löscht den neuen.
- Mit **Edit Before Allowing…** im selben Menü können Sie zuerst den Text ändern. Um den Eintrag auf einer anderen Ebene zu speichern, antworten Sie stattdessen mit dem Befehl `leapmux memory approve <change> --level <level>`. Der Befehl `leapmux memory requests` listet die Änderungen auf, die auf Ihre Antwort warten.
- **Deny** speichert nichts. Um dem Agent den Grund mitzuteilen, klicken Sie auf die Frage selbst und geben Sie den Grund in den Dialog ein.

## Einem Agent eine Rolle zuweisen {#give-an-agent-a-role}

Mit einer Rolle, zum Beispiel „Reviewer“, legen Sie einmal fest, welche Aufgabe ein Agent übernimmt. Die Rolle kann das Programm, das Modell, den Denkaufwand und die Berechtigungen eines neuen Agents vorgeben. Jeder Agent mit dieser Rolle erhält deren Anweisungen und Einträge.

1. Öffnen Sie das Gedächtnis und wählen Sie links in der Liste **New Role…**.
2. Geben Sie den Namen und die Anweisungen ein. Unter **Starts with** (startet mit) kann jede Auswahl auf **Not set** (nicht festgelegt) bleiben. Der Launcher behält dann seine zuletzt verwendete Auswahl bei.
3. Klicken Sie im Launcher über dem Nachrichtenfeld auf **No Role** (keine Rolle) und wählen Sie die Rolle aus.

Der Launcher übernimmt die Vorgaben der Rolle. Um einem laufenden Agent eine andere Rolle zuzuweisen, klicken Sie mit der rechten Maustaste auf seinen Tab und wählen Sie **Role**. Der Agent erhält die neuen Anweisungen zusammen mit seiner nächsten Eingabe, behält aber sein Programm und sein Modell.

Eine Rolle funktioniert auch dann, wenn das gemeinsame Gedächtnis deaktiviert ist. Agents mit dieser Rolle erhalten dann die Anweisungen, aber nicht die Einträge. Mit einem Befehl kann jeder Agent auch dann alle Rollen und deren Anweisungen lesen, aber nichts anderes aus dem Gedächtnis.

Für eine unabhängige Meinung kann ein neuer Agent auch [ohne das Gedächtnis des Workspaces starten](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab).

## Vorhandene Notizen importieren {#import-the-notes-that-you-have}

Viele Agent-Programme legen eigene Notizen an. Andere Agents sehen diese Notizen erst, nachdem Sie sie importiert haben.

1. Öffnen Sie **Preferences → Memory** und klicken Sie auf **Import Their Memories…**.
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

## Einträge in AGENTS.md übernehmen {#write-entries-into-agentsmd}

Übernehmen Sie einen Fakt in `AGENTS.md`, wenn auch Ihr Team und die Agents außerhalb von LeapMux ihn benötigen.

1. Öffnen Sie das Repository im Gedächtnis und klicken Sie auf **Incorporate into AGENTS.md…**. Der Launcher öffnet sich mit dieser Aufgabe und mit einem neuen Worktree.
2. Wählen Sie den Agent aus und klicken Sie auf **Send**. Der Agent schreibt die Einträge, die weiterhin zutreffen, auf einem eigenen Branch in die Datei.
3. Prüfen Sie den Branch und mergen Sie ihn.

LeapMux löscht einen Eintrag, sobald der Standard-Branch dessen Text enthält. Wenn nicht Sie, sondern ein Agent die Aufgabe gestartet hat, fragt LeapMux Sie vorher bei jedem Eintrag mit der Markierung **Confirmed**, außer im Modus **Bypass**. Einen gelöschten Eintrag finden Sie noch {{< duration account-store-retention >}} lang unter **Deleted**.

## Wo LeapMux das Gedächtnis und die Titel speichert {#where-leapmux-keeps-the-memory-and-the-titles}

Jeder Ihrer Rechner speichert das vollständige gemeinsame Gedächtnis und die Titel aller Ihrer Workspaces im Klartext in der Datei `worker.db` seines Workers. Der Hub leitet lediglich Änderungen von einem Rechner an die anderen weiter, in einer Form, die er nicht lesen kann. Was damit geschützt ist, beschreibt die Seite [Vertrauensmodell](/docs/security/trust-model/#how-leapmux-protects-workspace-titles).

- **Mindestens ein Rechner muss online sein.** Andernfalls zeigt die App die letzten Titel und Einträge, die sie kennt, und Sie können diese nicht ändern.
- **Ein neuer Rechner** erhält seine Kopie von einem anderen Rechner, der online ist. Bis dahin kann er nur neue Einträge und die Titel neuer Workspaces speichern. Wenn es Ihre anderen Rechner nicht mehr gibt, [entfernen Sie diese](/docs/machines/workers/#remove-a-machine). Der neue Rechner arbeitet dann mit dem weiter, was er hat.
- **Ein Rechner, der offline war,** erhält die Änderungen, sobald er wieder online ist. Wenn er länger als {{< duration account-store-retention >}} offline war, erhält er eine vollständige Kopie.
- **Ein Rechner, den Sie entfernen,** behält die Kopie auf seinem Datenträger und erhält keine weiteren Änderungen. Wenn es Ihr einziger Rechner war, verlieren Sie das Gedächtnis und die Titel, es sei denn, Sie [registrieren denselben Rechner erneut](/docs/self-hosting/managing-workers/#remove-a-worker).

**Preferences → Memory → Where LeapMux keeps it** führt die Rechner auf und zeigt, welche davon auf dem neuesten Stand sind.

### Eine Sicherung anlegen {#keep-a-backup}

Ein zweiter Rechner dient als vollständige Sicherung. Wenn Sie nur einen Rechner haben, führen Sie von Zeit zu Zeit eine dieser Aktionen aus:

- **Speichern Sie das Gedächtnis in einer Datei.** Wählen Sie **Export All…** im Menü **`⋯`** einer beliebigen Ebene. Die Datei enthält die Einträge, die Anweisungen, die Rollen und die verknüpften Repositorys. Frühere Versionen, gelöschte Einträge und Titel enthält sie nicht. Um die Datei wieder einzulesen, klicken Sie auf **Import Their Memories…** und wählen Sie in der Liste der Programme **Exported File…**.
- **[Sichern Sie den Worker](/docs/self-hosting/upgrade-backup-remove/).** Nur eine Kopie von `worker.db` enthält auch die Titel Ihrer Workspaces.

## Einschränkungen einzelner Agents {#limits-of-single-agents}

- **Command Code** erhält das Gedächtnis, kann aber nur mit **Bypass permissions** einen Eintrag speichern. In seinem anderen Modus lehnt Command Code jeden Befehl ab, der eine Berechtigung erfordert.
- **Codex und Muse Code** müssen `leapmux` außerhalb ihrer Sandbox ausführen, solange deren Netzwerk ausgeschaltet ist, und bitten dafür um Erlaubnis. Einen einfachen `leapmux memory`-Befehl [genehmigt LeapMux von sich aus](/docs/agents/permissions/#answer-an-approval-prompt), außer auf einem Windows-Rechner. Alle anderen Anfragen sehen Sie.
- **Die Subagents eines Programms** erhalten das Gedächtnis nicht von selbst, außer bei Codex, Antigravity CLI und DeepSeek Harness. Mit `leapmux memory list` können die Subagents es lesen.

## Die Befehlszeile verwenden {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "The test database needs port 5433." --title "Port of the test database"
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

- [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/): Beantworten Sie die Fragen Ihrer Agents.
- [Einen Agent starten](/docs/agents/start-an-agent/): Wählen Sie das Programm, das Modell und die Rolle aus.
- [Einen Workspace archivieren oder löschen](/docs/workspace/archive-and-delete/): Entscheiden Sie, was mit den Einträgen eines Workspaces geschieht.
