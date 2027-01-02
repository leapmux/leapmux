---
title: "Wiederkehrende Aufgaben mit Rollen automatisieren"
description: "Repository-Rollen, Startstandards, gemeinsames Gedächtnis und Automatisierungen: fehlgeschlagene CI beheben, Morgenberichte senden, Dependabot-PRs sichten."
type: docs
weight: 9
source_blob: b6b9094710fb14638c937a7d7437e589fe67df66
---

Mit dieser Anleitung kombinieren Sie [Repository-Rollen](/docs/workspace/shared-memory/#share-roles-in-a-repository), [Startstandards](/docs/agents/permissions/#launch-defaults), das [gemeinsame Gedächtnis](/docs/workspace/shared-memory/) und [Automatisierungen](/docs/automations/) zu einem wiederkehrenden Setup für ein Git-Repository. Am Ende überwacht Ihr Rechner die CI auf `main`, sendet werktags einen Morgenbericht und sichtet Pull Requests von Dependabot selbstständig.

## Bevor Sie beginnen {#before-you-begin}

Sie benötigen:

- Einen Rechner (Worker), der online ist und auf dem mindestens ein Coding-Agent installiert und angemeldet ist.
- Einen Git-Checkout auf diesem Rechner, zum Beispiel `~/src/payments-api`, mit angemeldeter GitHub-CLI (`gh`).
- Aktiviertes [gemeinsames Gedächtnis](/docs/workspace/shared-memory/#turn-the-shared-memory-on) unter **Preferences → Memory**, damit Ausführungen Fakten und Anweisungen des Repositorys teilen.
- Konfigurierte [Startstandards](/docs/agents/permissions/#launch-defaults) unter **Preferences → Agents** für **New automations** (Standardwert: **Smart**-Berechtigungen). Rollen überschreiben nur die Felder, die sie festlegen; den Rest liefern die Startstandards.

## 1. Wiederverwendbare Rollen in `.leapmux/conf/roles.yaml` definieren {#1-define-reusable-roles-in-leapmuxconfrolesyaml}

Erstellen Sie `.leapmux/conf/roles.yaml` auf der obersten Ebene Ihres Repositorys, damit jede Automatisierung und jedes Teammitglied dieselben Rollen verwendet. Jede Rolle gibt `when` an (damit Agents und Skills wissen, wann sie diese Rolle wählen sollen), `instructions` und eine geordnete Ausweichliste unter `agents`. LeapMux startet den ersten Agent aus der Liste, der auf diesem Rechner installiert und erlaubt ist.

```yaml
roles:
  - name: CI Fixer
    when: Diagnose a failed CI workflow on main and prepare a minimal fix.
    instructions: |
      Reproduce the failure locally before editing code.
      Commit the fix and a regression test on the run branch, push, and open a draft pull request.
      Never merge a pull request or push directly to main.
    agents:
      - provider: claude
        model: opus
        effort: high
        permissions: smart
      - provider: codex
        model: gpt-5.5
        effort: high
        permissions: smart

  - name: Reviewer
    when: Review pull requests for correctness, breaking changes, and missing tests.
    instructions: |
      Inspect the full diff and CI status.
      Report only defects that you can prove in the code.
      Never merge, approve, or push without explicit permission.
    agents:
      - provider: codex
        model: gpt-5.5
        effort: xhigh
        permissions: smart
      - provider: claude
        model: opus
        effort: high
        permissions: smart

  - name: Morning Digest
    when: Summarize recent repository activity and open risks each weekday morning.
    instructions: |
      Read only; change no files and open no pull requests.
      Keep the summary under 10 bullet points with links to open pull requests and failed runs.
    agents:
      - provider: claude
        model: sonnet
        effort: medium
        permissions: smart
```

Prüfen Sie, ob LeapMux die Datei ohne Fehler liest:

```sh
leapmux role list --dir ~/src/payments-api
```

Sie sehen `CI Fixer`, `Reviewer` und `Morning Digest` mit der Herkunft `repository`.

## 2. Drei Automatisierungsdateien schreiben {#2-write-three-automation-files}

Speichern Sie jede Automatisierung als YAML-Datei. Ersetzen Sie `~/src/payments-api` durch den Pfad zu Ihrem Checkout auf dem Worker und ändern Sie `zone` in Ihre IANA-Zeitzone.

In einer Automatisierungsdatei legt `agent.worktree` das **Branch prefix** für **Create New Worktree** fest. LeapMux hängt Datum und Uhrzeit an den Branch-Namen jeder Ausführung an, sodass `worktree: automation/ci` Branches erstellt, die mit `automation/ci-` beginnen.

### Fehlgeschlagene CI auf `main` beheben {#fix-broken-ci-on-main}

Diese Automatisierung fragt die CI auf `main` alle 10 Minuten ab. Die Prüfung endet mit Exit-Code `126`, wenn `gh` fehlschlägt (damit ein Verbindungsabbruch nie einen Agent startet), mit Exit-Code `0`, wenn die CI besteht oder bereits ein `automation/ci-*`-Pull-Request auf ein Review wartet, und mit Exit-Code `1`, wenn die CI fehlschlägt. Mit `notify_when_done: false` erscheinen stille Ausführungen nicht in der Seitenleiste, es sei denn, der Agent ruft `leapmux notify` auf.

Speichern Sie die Datei als `ci-fixer.yaml`:

```yaml
name: Fix CI on main
agent:
  role: CI Fixer
  working_dir: ~/src/payments-api
  worktree: automation/ci
  base_branch: origin/main
events:
  - check: |
      run=$(gh run list --branch main --workflow CI --event push --limit 1 \
        --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"') || exit 126
      open=$(gh pr list --state open --limit 100 --json headRefName,url \
        --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""') || exit 126
      case $run in
        failure*|timed_out*|startup_failure*) ;;
        *) exit 0 ;;
      esac
      [ -z "$open" ] || exit 0
      echo "CI failed on main: ${run#* }"
      exit 1
    every: 10m
    title: CI failed on main
instruction: |
  Investigate the failed CI run reported by the check output.
  1. Check whether an open pull request on an `automation/ci-*` branch already addresses this failure. If so, end immediately.
  2. Read the failing workflow logs, reproduce the failure locally, and commit a minimal fix with a regression test.
  3. Push the branch, open a draft pull request linking the failed run, and run `leapmux notify` with the pull request URL.
  4. If you cannot reproduce or fix the failure safely, run `leapmux notify` with the root cause and stop.
stop_after: 2h
notify_when_done: false
```

### Morgenbericht des Repositorys an Werktagen {#weekday-morning-repository-digest}

Diese Automatisierung läuft werktags um `09:00` mit bis zu 15 Minuten zufälliger Verzögerung (`random_delay: 15m`). Mit `notify_when_done: true` erscheint die abgeschlossene Ausführung unter [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/), sobald der Bericht fertig ist.

Speichern Sie die Datei als `morning-digest.yaml`:

```yaml
name: Morning repository digest
agent:
  role: Morning Digest
  working_dir: ~/src/payments-api
events:
  - time: weekdays 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
instruction: |
  Summarize the last 24 hours of activity on main, open pull requests waiting for review, and any failing workflows.
  Highlight blockers first and keep the report concise.
stop_after: 30m
notify_when_done: true
```

### Pull Requests von Dependabot mit `only_if` sichten {#triage-dependabot-pull-requests-with-only_if}

Diese Automatisierung läuft täglich um `09:00` nur dann, wenn mindestens ein Pull Request von Dependabot offen ist. In `only_if` startet Exit-Code `0` die Ausführung, `1` überspringt die Ausführung und `2` meldet einen Fehler, wenn `gh` fehlschlägt.

Speichern Sie die Datei als `dependabot-triage.yaml`:

```yaml
name: Triage Dependabot PRs
agent:
  role: Reviewer
  working_dir: ~/src/payments-api
  worktree: automation/dependabot
  base_branch: origin/main
events:
  - time: daily 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
only_if: |
  prs=$(gh pr list --author "app/dependabot" --state open --json number --jq 'length') || exit 2
  [ "${prs:-0}" -gt 0 ]
instruction: |
  Review all open Dependabot pull requests in this repository.
  1. Check each diff, changelog, and CI status.
  2. If no open Dependabot pull requests remain, end immediately.
  3. Run `leapmux notify` with a short table of which pull requests look safe to merge and which need manual attention.
stop_after: 1h
notify_when_done: false
```

## 3. Die Automatisierungen testen, erstellen und ausführen {#3-test-create-and-run-the-automations}

Testen Sie jede Datei, bevor Sie die Automatisierung erstellen. `leapmux automation test --file <path>` prüft das YAML, kontrolliert, ob sich die Rolle auflösen lässt, und führt jeden `check`- und `only_if`-Befehl aus, ohne einen Agent zu starten:

```sh
leapmux automation test --file ci-fixer.yaml
leapmux automation test --file morning-digest.yaml
leapmux automation test --file dependabot-triage.yaml
```

Prüfen Sie, ob jeder Befehl den erwarteten Exit-Code und die erwartete Ausgabe liefert. Erstellen Sie dann die Automatisierungen auf Ihrem Worker:

```sh
leapmux automation create ci-fixer.yaml
leapmux automation create morning-digest.yaml
leapmux automation create dependabot-triage.yaml
```

Starten Sie eine manuelle Ausführung, um den gesamten Ablauf zu prüfen, ohne auf den Zeitplan zu warten:

```sh
leapmux automation run "Morning repository digest"
```

Jede Automatisierung erscheint als eigener Workspace in der linken Seitenleiste, und die manuelle Ausführung öffnet einen Tab in **Morning repository digest**.

## 4. Ausführungen und Änderungen von Agents prüfen {#4-inspect-runs-and-review-agent-changes}

- **Ausführungen prüfen:** Öffnen Sie das Menü **`⋯`** des Workspaces einer Automatisierung in der linken Seitenleiste und wählen Sie **Show Runs…** (oder führen Sie `leapmux automation runs "Fix CI on main"` aus), um Status, Laufzeit und behaltene Worktrees jeder Ausführung zu sehen oder um **Pause** oder **Run Now** auszulösen.
- **Änderungen von Agents an Automatisierungen prüfen:** Wenn ein Agent eine Automatisierung erstellt, bearbeitet oder löscht, zeigt die Liste [Tabs, die Ihre Aufmerksamkeit erfordern](/docs/workspace/attention/) die Einträge **New Automation**, **Changed Automation** oder **Deleted Automation** an. Klicken Sie auf **Review…**, um jedes geänderte Feld zu prüfen, oder auf **Restore**, um eine frühere Version wiederherzustellen.
- **Änderungen von Agents an Rollen und Startstandards prüfen:** Wenn ein Agent eine Kontorolle erstellt, bearbeitet oder löscht, Anweisungen bearbeitet, das gemeinsame Gedächtnis ein- oder ausschaltet oder Startstandards ändert, gilt die Änderung sofort und erstellt eine Karte unter **Tabs That Need You**. Klicken Sie auf **Review…**, um kumulative Änderungen und frühere Versionen zu prüfen, auf **Restore**, um die Änderung rückgängig zu machen (einschließlich der Wiederherstellung von Einträgen, die mit einer Rolle gelöscht wurden), oder auf **Acknowledge**, um den aktuellen Zustand beizubehalten.
- **Einen Agent neue Automatisierungen schreiben lassen:** Installieren Sie die [Agent Skills](/docs/cli/agent-skills/) unter **Preferences → Developer Tools**, rufen Sie `/leapmux-automations` in einem beliebigen Agent-Tab auf und beschreiben Sie den gewünschten Zeitplan oder Prüfbefehl. Der Agent schreibt das YAML, testet jede Prüfung mit `leapmux automation test --file <path>` und erstellt die Automatisierung für Sie.

## Nächste Schritte {#next-steps}

- [Eine Automatisierung erstellen](/docs/automations/create-an-automation/): alle Optionen im Formular **New Automation**.
- [Prüfungen und Bedingungen](/docs/automations/checks/): Exit-Codes, Shell-Regeln und weitere getestete Beispiele.
- [Ausführungen, Bereinigung und Änderungen durch Agents](/docs/automations/runs/): Aufbewahrung, Bereinigung von Worktrees und Ordnervertrauen.
- [Gemeinsames Gedächtnis und Rollen](/docs/workspace/shared-memory/): Kontorollen, Ebenen des Gedächtnisses und **Tidy Up Regularly…**.
