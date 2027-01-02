---
title: "Agent Skills"
description: "Bringen Sie Coding-Agents LeapMux bei: Aufgaben aufteilen, zweite Meinung einholen, Arbeit übergeben, Artefakte veröffentlichen. Installation und Updates."
type: docs
weight: 7
source_blob: 195991add38c860587b5760e23da58549c382308
---

Mit den Agent Skills kann ein Agent in LeapMux dasselbe tun wie Sie von Hand: andere Agents starten, auf sie warten, ihre Fragen beantworten und ihre Arbeit zusammenführen. Ein Skill ist eine Textdatei mit Anweisungen, die ein Coding-Agent bei Bedarf liest. LeapMux enthält acht davon.

## Worum Sie einen Agent bitten können {#what-you-can-ask-for}

Installieren Sie zuerst die Skills, wie unter [Die Skills installieren](#install-the-skills) beschrieben. Senden Sie dann einem Agent in LeapMux eine Nachricht wie diese:

| Ihr Ziel | Ihre Nachricht | Was geschieht |
| --- | --- | --- |
| Eine große Aufgabe schneller abschließen | `/leapmux-delegate Add a rate limit to the login: one agent for src/, one for docs/` | Jeder Agent erhält einen eigenen Worktree und erscheint als untergeordneter Tab. Ihr Agent prüft und testet das Gesamtergebnis. |
| Eine zweite Meinung einholen | `/leapmux-review --role Reviewer Review the change on this branch against main` | Ein oder mehrere Agents aus einer [Rolle](/docs/workspace/shared-memory/#give-an-agent-a-role) oder von unterschiedlichen Modellanbietern lesen die Änderung (übergeben Sie `--role <role>`, `--reviewers 2` oder `--provider`). Ihr Agent führt die gemeldeten Probleme zusammen und prüft jedes davon. |
| Eine schwierige Frage klären | `/leapmux-council --role Architect Why does this test fail only on Linux?` | Zwei oder mehr Agents (die Anbieter, die Sie angeben, alle einsatzbereiten Agents einer Rolle bis zu `--members <n>` oder Kandidaten unterschiedlicher Modellanbieter) untersuchen die Frage gleichzeitig. Ihr Agent vergleicht ihre Antworten mit dem Code. |
| Mit einem anderen Agent weiterarbeiten | `/leapmux-handoff --provider codex Finish the tests` | Ein neuer Agent startet mit einer Zusammenfassung der bisherigen Arbeit, und Ihr Agent beendet seine Arbeit. |
| Einen Plan, einen Bericht oder ein Mockup aufbewahren | `/leapmux-artifacts Write a migration plan` | Das Ergebnis öffnet sich als [Artefakt](/docs/workspace/artifacts/) mit Versionen. |
| Aufgaben nach Zeitplan oder bei fehlgeschlagener Prüfung ausführen | `/leapmux-automations Fix CI when main breaks` | Ihr Agent schreibt eine Automatisierung als YAML-Datei, testet ihren Prüfbefehl und speichert sie auf dem Worker. |
| Etwas über LeapMux erfahren oder ein Problem beheben | `/leapmux-help Why is my machine offline?` | Ihr Agent liest diese Dokumentation und führt Prüfungen durch, die nichts ändern. |

Wenn mehrere Agents zusammenarbeiten, kann jeder im [Status neben dem Titel seines Tabs](/docs/cli/inside-a-tab/#tell-the-user-what-happens) anzeigen, woran er gerade arbeitet. Die integrierten Skills löschen diese vorübergehenden Statusmeldungen am Ende jedes Durchgangs. Der Zähler im Tab des koordinierenden Agents bezieht sich nur auf die aktuelle Phase. So bedeutet `2/3 reviews`, dass zwei der drei prüfenden Agents ihren Bericht abgegeben haben. Der koordinierende Agent muss die gemeldeten Probleme noch prüfen.

Der achte Skill, `leapmux`, erklärt den Befehl `leapmux`. Die anderen Skills verwenden ihn. Ein Agent liest ihn auch, wenn Sie um etwas anderes bitten, zum Beispiel „Öffnen Sie ein Terminal und starten Sie den Entwicklungsserver“.

- Wenn Ihr Agent eine Nachricht nicht versteht, die mit `/` beginnt, schreiben Sie einen normalen Satz: „Verwenden Sie den Skill leapmux-delegate, um diese Aufgabe aufzuteilen.“
- Die Agents, die ein Skill startet, folgen Ihren [Startstandards](/docs/agents/permissions/#launch-defaults) für **Agents that an agent opens** (standardmäßig **Smart**-Berechtigungen), es sei denn, eine gewählte Rolle oder eine ausdrückliche Option legt sie fest.
- Wenn Sie weder `--provider` noch `--role` angeben, prüfen `/leapmux-review` und `/leapmux-council` den Text unter **When to use it** in Ihren Rollen, bevor sie auf Kandidaten unterschiedlicher Modellanbieter zurückgreifen.
- Die Skills verwenden den Befehl `leapmux`. Im `.AppImage` von LeapMux Desktop funktionieren sie nicht, weil es den Befehl nicht enthält.

Vollständige Beispiele finden Sie auf den Seiten [Agents parallel ausführen](/docs/guides/parallel-agents/) und [Eine zweite Meinung einholen](/docs/guides/second-opinion-review/).

## Meilensteine in eigenen Skills anzeigen {#show-milestones-in-your-own-skills}

Geben Sie Ihrem Agent die Meilensteine der Aufgabe vor. Die [Anleitung zum Tab-Status](/skills/leapmux/references/tab-status.md) erklärt, wie der Agent die Meilensteine meldet, auch wenn ein Skill einen anderen Skill aufruft oder auf eine Genehmigung wartet. Die CLI enthält die Anleitung auch dann, wenn Sie die Skills noch nie installiert haben.

Sie können die folgende Regel in die Anweisungen für Ihren Agent aufnehmen, zum Beispiel in `AGENTS.md`.

> „Wenn ein Ablaufplan oder ein Auftrag Meilensteine für den Tab vorgibt und `LEAPMUX_CONTROL_SOCK` gesetzt und nicht leer ist, führe `leapmux guide tab-status` aus und befolge die Regeln für Meilensteine. Nur der Agent, der den Auftrag in seinem eigenen Tab ausführt, meldet den Fortschritt.“

Geben Sie dem Agent dann die Meilensteine in einem Skill oder in der Aufgabenbeschreibung vor. Das folgende Beispiel zeigt die Veröffentlichung einer neuen Version.

> „Melde den Fortschritt als `release`. Zeige bei 0 % `Preparing` an. Zeige von 20 % bis 80 % `Verifying` an und berechne den Prozentsatz anhand der Anzahl der abgeschlossenen Prüfungen. Zeige bei 80 % `Publishing` an. Zeige `Released` mit 100 % erst an, wenn die Veröffentlichung erfolgreich war.“

Der Agent führt die Statusbefehle aus. Das Endergebnis bleibt auf dem Tab sichtbar, bis jemand den Eintrag ersetzt oder löscht, der Tab geschlossen wird oder der zugehörige Worker stoppt.

## Die Skills installieren {#install-the-skills}

Aktivieren Sie den Schalter **Coding agents** in **Preferences → Developer Tools** für jeden Rechner, auf dem Agents laufen. Die Seite [Entwicklertools einrichten](/docs/cli/developer-tools/) zeigt die Schritte und beschreibt, wie Sie die Skills reparieren oder entfernen. Starten Sie danach einen neuen Agent, denn ein Agent, der bereits läuft, liest neue Skills nicht immer ein.

{{< screenshot src="preferences-agent-skills" alt="Die Seite Developer Tools in Preferences mit den Schaltern Terminal und Coding agents für einen Rechner" caption="Der Schalter Coding agents installiert alle Skills auf diesem Rechner." >}}

### Nur einige Skills installieren {#install-only-some-of-them}

Mit `leapmux skill install` steuern Sie die Installation genauer:

```sh
# Zwei Skills, für alle Ihre Projekte
leapmux skill install leapmux-review leapmux

# Alle Skills, nur für das Repository im aktuellen Ordner
leapmux skill install --all --scope project

# Alle Skills auf einem anderen Rechner, mit Aktualisierungen
leapmux skill install --all --worker name:build-box --auto-sync
```

LeapMux aktualisiert die Kopien in Ihrem Home-Verzeichnis bei seinem Start in zwei Fällen: wenn der Schalter **Coding agents** für den Rechner aktiviert ist oder wenn Sie die Skills mit `--worker` und `--auto-sync` installiert haben. In allen anderen Fällen, und für ein Repository immer, führen Sie den Befehl nach einer Aktualisierung von LeapMux erneut aus. `leapmux skill status` zeigt, welche Kopien veraltet sind.

### Wo die Skills gespeichert werden {#where-the-skills-go}

| `--target` | Ordner | Verwendung ohne `--target` |
| --- | --- | --- |
| `agents` | `~/.agents/skills` | Immer |
| `claude` | `~/.claude/skills` oder `skills` in `CLAUDE_CONFIG_DIR` | Wenn `~/.claude` vorhanden ist |
| `codex` | `~/.codex/skills` | Wenn der Ordner vorhanden ist |
| `antigravity` | `~/.gemini/config/skills` | Wenn der Ordner vorhanden ist |
| `hermes` | `~/.hermes/skills` oder `skills` in `HERMES_HOME` | Wenn der Ordner vorhanden ist |
| `dir:<path>` | Ein Ordner Ihrer Wahl auf Ihrem eigenen Computer | Nie |

Mit `--scope project` liegen die Ordner im Repository, zum Beispiel `.agents/skills` und `.claude/skills`. Committen Sie diese Ordner, um die Skills mit Ihrem Team zu teilen.

### Ohne LeapMux installieren {#install-without-leapmux}

`npx skills add leapmux/leapmux` installiert die Skills aus dem GitHub-Repository. Dort liegt die neueste Version. Sie kann Funktionen beschreiben, die Ihre LeapMux-Instanz nicht hat.

## Einen Skill ändern {#change-a-skill}

Sie können die installierten Dateien bearbeiten. LeapMux ersetzt keine Datei, die Sie geändert haben, und aktualisiert sie daher auch nicht.

- Um Ihre Kopie mit dem Original zu vergleichen, führen Sie `leapmux skill diff leapmux-review` aus. In der App öffnen Sie in **Developer Tools** die Zeile des Rechners und wählen **View Diff** aus.
- Um zum Original zurückzukehren, wählen Sie in der App **Reset to Bundled** aus oder führen Sie `leapmux skill install leapmux-review --force` aus. Die App speichert zuvor eine Sicherung Ihrer Kopie.
- Um einen Skill zu entfernen, führen Sie `leapmux skill uninstall leapmux-review` aus. Mit `--dry-run` sehen Sie zuerst, was der Befehl entfernt.

## Einen Skill lesen {#read-a-skill}

`leapmux skill show leapmux-review` gibt einen Skill in einer Shell aus. `leapmux guide` gibt den Skill `leapmux` oder einen Abschnitt davon aus. Sie können jeden Skill auch hier lesen:

| Skill | Weitere Seiten des Skills |
| --- | --- |
| [`leapmux`](/skills/leapmux/SKILL.md) | [Agents auswählen](/skills/leapmux/references/choose-agents.md), [Tab-Status](/skills/leapmux/references/tab-status.md), [Agents beaufsichtigen](/skills/leapmux/references/supervise-agents.md), [Worktrees](/skills/leapmux/references/worktree-coordination.md), [Prüfungen zusammengeführter Arbeit](/skills/leapmux/references/integration-verification.md), [Befehle auf anderen Rechnern](/skills/leapmux/references/remote-execution.md), [Browserbefehle](/skills/leapmux/references/browser.md), [Gemeinsames Gedächtnis](/skills/leapmux/references/memory.md), [Einzelheiten zu Befehlen](/skills/leapmux/references/command-details.md) |
| [`leapmux-artifacts`](/skills/leapmux-artifacts/SKILL.md) | [Formate und Limits](/skills/leapmux-artifacts/references/artifact-authoring.md) |
| [`leapmux-automations`](/skills/leapmux-automations/SKILL.md) | [Prüfbefehle und vollständige Dateien](/skills/leapmux-automations/references/checks.md) |
| [`leapmux-delegate`](/skills/leapmux-delegate/SKILL.md) | |
| [`leapmux-review`](/skills/leapmux-review/SKILL.md) | [Schemas für eine Prüfung](/skills/leapmux-review/references/review-schemas.md) |
| [`leapmux-council`](/skills/leapmux-council/SKILL.md) | [Gegenseitige Prüfung](/skills/leapmux-council/references/cross-examination.md) |
| [`leapmux-handoff`](/skills/leapmux-handoff/SKILL.md) | |
| [`leapmux-help`](/skills/leapmux-help/SKILL.md) | |

## Einem Agent diese Dokumentation geben {#give-an-agent-these-docs}

Ein Agent ohne die Skills kann die Dokumentation als Markdown lesen. [llms.txt](/llms.txt) führt jede Seite und jeden Skill auf.

## Verwandte Seiten {#related}

- [Die Befehlszeile verwenden](/docs/cli/cli-guide/): der Befehl, den die Skills verwenden.
- [Befehle in einem Tab](/docs/cli/inside-a-tab/): was ein Agent in einem Tab tun kann und was nicht.
- [Befehle für Skills](/docs/reference/commands/devtools/): alle Optionen von `leapmux skill`.
