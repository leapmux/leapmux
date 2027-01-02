---
title: "Automate Recurring Work with Roles"
description: "Combine repository roles, launch defaults, shared memory, and Automations to fix failed CI, send morning digests, and triage Dependabot pull requests."
type: docs
weight: 9
---

This guide combines [repository roles](/docs/workspace/shared-memory/#share-roles-in-a-repository), [launch defaults](/docs/agents/permissions/#launch-defaults), [shared memory](/docs/workspace/shared-memory/), and [Automations](/docs/automations/) into one recurring setup for a Git repository. By the end, your machine watches CI on `main`, sends a weekday morning digest, and triages Dependabot pull requests on its own.

## Before you begin

You need:

- An online machine (Worker) with at least one coding agent installed and signed in.
- A Git checkout on that machine, such as `~/src/payments-api`, with the GitHub CLI (`gh`) signed in.
- [Shared memory](/docs/workspace/shared-memory/#turn-the-shared-memory-on) turned on in **Preferences → Memory**, so runs share repository facts and instructions.
- [Launch defaults](/docs/agents/permissions/#launch-defaults) configured in **Preferences → Agents** for **New automations** (default: **Smart** permissions). Roles override only the fields that they set, so launch defaults supply the rest.

## 1. Define reusable roles in `.leapmux/conf/roles.yaml`

Create `.leapmux/conf/roles.yaml` at the top of your repository so every Automation and teammate shares the same roles. Each role lists `when` (so agents and skills know when to pick it), `instructions`, and an ordered `agents` fallback list. LeapMux starts the first agent in the list that is installed and allowed on that machine.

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

Verify that LeapMux reads the file without errors:

```sh
leapmux role list --dir ~/src/payments-api
```

You see `CI Fixer`, `Reviewer`, and `Morning Digest` with origin `repository`.

## 2. Write three Automation files

Save each Automation as a YAML file. Replace `~/src/payments-api` with the path to your checkout on the Worker, and change `zone` to your IANA time zone.

In an Automation file, `agent.worktree` sets the **Branch prefix** for **Create New Worktree**. LeapMux appends the date and time to each run's branch name, so `worktree: automation/ci` creates branches starting with `automation/ci-`.

### Fix broken CI on `main`

This Automation polls CI on `main` every 10 minutes. The check exits `126` if `gh` fails (so a network drop never wakes an agent), exits `0` when CI passes or when an `automation/ci-*` pull request already waits for review, and exits `1` when CI fails. With `notify_when_done: false`, quiet runs stay out of the sidebar unless the agent calls `leapmux notify`.

Save as `ci-fixer.yaml`:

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

### Weekday morning repository digest

This Automation runs on weekdays at `09:00` with up to 15 minutes of random delay (`random_delay: 15m`). With `notify_when_done: true`, the finished run appears in [Tabs That Need You](/docs/workspace/attention/) when the digest is ready.

Save as `morning-digest.yaml`:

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

### Triage Dependabot pull requests with `only_if`

This Automation runs daily at `09:00` only when at least one Dependabot pull request is open. In `only_if`, exit code `0` starts the run, `1` skips the run, and `2` reports an error if `gh` fails.

Save as `dependabot-triage.yaml`:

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

## 3. Test, create, and run the Automations

Test each file before creating it. `leapmux automation test --file <path>` validates the YAML, checks that the role resolves, and runs every `check` and `only_if` command without starting an agent:

```sh
leapmux automation test --file ci-fixer.yaml
leapmux automation test --file morning-digest.yaml
leapmux automation test --file dependabot-triage.yaml
```

Confirm each command prints the expected exit code and output. Then create the Automations on your Worker:

```sh
leapmux automation create ci-fixer.yaml
leapmux automation create morning-digest.yaml
leapmux automation create dependabot-triage.yaml
```

Start one manual run to verify the end-to-end flow without waiting for the schedule:

```sh
leapmux automation run "Morning repository digest"
```

Each Automation appears as its own workspace in the left sidebar, and the manual run opens a tab inside **Morning repository digest**.

## 4. Inspect runs and review agent changes

- **Inspect runs:** Open the **`⋯`** menu of an Automation workspace in the left sidebar and choose **Show Runs…** (or run `leapmux automation runs "Fix CI on main"`) to see every run's status, duration, and kept worktrees, or to **Pause** or trigger **Run Now**.
- **Review agent changes to Automations:** If an agent creates, edits, or deletes an Automation, [Tabs That Need You](/docs/workspace/attention/) shows **New Automation**, **Changed Automation**, or **Deleted Automation**. Click **Review…** to inspect every changed field or **Restore** to bring back an earlier version.
- **Review agent changes to roles and launch defaults:** When an agent creates, edits, or deletes an account role, edits instructions, toggles shared memory, or changes launch defaults, the change applies right away and posts a card in **Tabs That Need You**. Click **Review…** to inspect cumulative changes and earlier versions, click **Restore** to revert (including restoring entries deleted with a role), or click **Acknowledge** to keep the current state.
- **Let an agent write new Automations:** Install [Agent Skills](/docs/cli/agent-skills/) in **Preferences → Developer Tools**, then invoke `/leapmux-automations` in any agent tab and describe the schedule or check you want. The agent writes the YAML, tests every check with `leapmux automation test --file <path>`, and creates the Automation for you.

## Next steps

- [Create an Automation](/docs/automations/create-an-automation/) — every option in the **New Automation** form.
- [Checks and Conditions](/docs/automations/checks/) — exit codes, shell rules, and more tested examples.
- [Runs, Cleanup, and Changes by Agents](/docs/automations/runs/) — retention, worktree cleanup, and folder trust.
- [Shared Memory and Roles](/docs/workspace/shared-memory/) — account roles, memory levels, and **Tidy Up Regularly…**.
