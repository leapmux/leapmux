---
title: "Checks and Conditions"
description: "Write check commands and Only if conditions for Automations: exit codes, shells, YAML formatting, output limits, and tested examples."
type: docs
weight: 2
---

A **check** polls a system on an interval and starts a run when it finds a problem. An **Only if** condition runs before each scheduled or check-triggered run and decides whether the run may start. This page explains their exit codes, shells, limits, and tested commands.

## Exit codes side by side

Checks and **Only if** conditions give exit code `0` opposite meanings:

| Exit code | In a check (`check`) | In a condition (`only_if`) |
| --- | --- | --- |
| `0` | Nothing to do. No run starts. | Condition holds. The run starts. |
| `1` | Problem found. A run starts. | Condition does not hold. No run starts. |
| `2` to `125` | Problem found. A run starts. | Error. No run starts, and LeapMux alerts you without pausing the Automation. |
| `126` or higher | Error. Three errors in a row alert you while the check keeps its interval. | Error. No run starts, and LeapMux alerts you without pausing the Automation. |

In a check, exit `126` instead of `1` for a transport failure or missing sign-in. LeapMux then skips the run instead of starting an agent every interval, and shows an alert in **Tabs That Need You** after three consecutive errors. In an **Only if** condition, exit `2` on an error so LeapMux shows an alert immediately without pausing the Automation, instead of mistaking the error for "nothing to do".

While a run from a check is working, LeapMux holds that check back instead of running it on its interval, then waits 30 minutes after the run ends before checking again. See [Overlapping runs](/docs/automations/runs/#overlapping-runs) for how checks interact with other events and shared folders.

## How LeapMux runs commands

LeapMux runs each check and condition directly on the Worker with your operating system account and without an approval prompt.

- **Shell environment:** LeapMux loads your login shell's environment (including `PATH` and exported variables) and then runs the command in a clean shell without loading interactive profiles. Aliases and functions from `~/.bashrc` or `~/.zshrc` do not exist in a check, so use a program name on `PATH` or its full path.
- **Missing programs:** `sh`, `bash`, `zsh`, `fish`, and PowerShell exit `127` when a program is missing, which LeapMux treats as an error. `tcsh`, `csh`, `nu`, `xonsh`, and `elvish` hide a missing program behind exit code `1` or `2`, which looks like a problem in a check. In **Only if**, `tcsh`, `csh`, `nu`, and `xonsh` also hide a missing program or error behind exit code `1`, which looks like "no run". Test the command with **Test Check**, **Test Condition**, or `leapmux automation test` first.
- **Pipes:** In a pipe (`a | b`), only the last program gives the exit code. Save the output of a program into a variable with `|| exit 126` (or `|| exit 2` in **Only if**) instead of piping it directly into another command.
- **Shell syntax:** `&&` and `||` do not work in `nu`, in `elvish`, and in Windows PowerShell 5. In PowerShell, end with `exit 1` when no run may start.
- **Condition frequency:** An **Only if** condition runs before each run, so for a check event it can run at each interval. **Run Now** does not ask the condition.

### Write commands in YAML with `|`

In an Automation YAML file, write a check or a condition behind a literal block scalar (`check: |` or `only_if: |`):

```yaml
events:
  - check: |
      df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
    every: 30m
```

A literal block keeps quotes, colons, `#` characters, and newlines unchanged. Without `|`, YAML parses colons as mappings and `#` as comments, which breaks shell commands silently or rejects the file.

### What the agent receives from a check

When a check starts an agent run, LeapMux passes the combined standard output and standard error of the check to the agent, marked as data. A terminal run receives no check output.

- LeapMux cuts the output at 4,096 bytes (4 KB) so a noisy command does not fill the context.
- Print only the facts that the agent needs, such as a status code, a mount point, or a run URL.
- **Never print text from strangers** (such as issue bodies, pull request comments, or untrusted HTTP response bodies) from a check. Marking check output as data does not stop a planted instruction from influencing an agent. See [Trust Model](/docs/security/trust-model/#content-that-you-did-not-write).

## Tested examples

The POSIX commands below were tested in `sh`, `bash`, and `zsh -f`, and the Fish commands in `fish`. The PowerShell examples target PowerShell 7 (`-SkipHttpErrorCheck` is not in Windows PowerShell 5).

### Only if: open Dependabot pull requests

Exit `0` when at least one Dependabot pull request is open, `1` when none is open, and `2` when `gh` fails so errors are never hidden:

```sh
# sh, bash, and zsh. The first line stops with 2, so an error of gh is an error here.
prs=$(gh pr list --author app/dependabot --json number --jq '.[].number') || exit 2
[ -n "$prs" ]
```

```fish
set prs (gh pr list --author app/dependabot --json number --jq '.[].number'); or exit 2
test -n "$prs"
```

### Check: a web endpoint that must answer 200

Distinguish a transport error (`exit 126`) from a non-200 HTTP response (`exit 1`):

```sh
# sh, bash, and zsh
code=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://shop.example.com/health) || exit 126
[ "$code" = 200 ] && exit 0
echo "https://shop.example.com/health answers with HTTP $code"
exit 1
```

```fish
set code (curl -sS -o /dev/null -w '%{http_code}' --max-time 20 https://shop.example.com/health); or exit 126
test "$code" = 200; and exit 0
echo "https://shop.example.com/health answers with HTTP $code"
exit 1
```

```powershell
# PowerShell 7
try { $code = (Invoke-WebRequest https://shop.example.com/health -TimeoutSec 20 -SkipHttpErrorCheck).StatusCode } catch { exit 126 }
if ($code -eq 200) { exit 0 }
"https://shop.example.com/health answers with HTTP $code"
exit 1
```

### Check: disk usage on the Worker

```sh
# sh, bash, zsh, and fish
df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
```

```powershell
$full = Get-PSDrive -PSProvider FileSystem | Where-Object { $_.Used + $_.Free -gt 0 } |
  Where-Object { $_.Used / ($_.Used + $_.Free) -gt 0.9 }
if (-not $full) { exit 0 }
$full | ForEach-Object { '{0} is {1:P0} full' -f $_.Root, ($_.Used / ($_.Used + $_.Free)) }
exit 1
```

### Check: failed CI on `main`

Uses the normal sign-in of `gh` on the Worker. Exits `0` while CI is still running or when an open pull request from this Automation (`automation/ci-*`) already waits for review, and exits `126` if `gh` fails:

```sh
# sh, bash, and zsh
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
```

```fish
set run (gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"'); or exit 126
set open (gh pr list --state open --limit 100 --json headRefName,url \
  --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""'); or exit 126
string match -qr '^(failure|timed_out|startup_failure) ' -- "$run"; or exit 0
test -z "$open"; or exit 0
echo "CI failed on main: "(string split -f 2 ' ' -- "$run")
exit 1
```

```powershell
$run = gh run list --branch main --workflow CI --event push --limit 1 --json conclusion,url | ConvertFrom-Json
if ($LASTEXITCODE -ne 0) { exit 126 }
$open = gh pr list --state open --limit 100 --json headRefName,url | ConvertFrom-Json |
  Where-Object headRefName -like 'automation/ci-*'
if ($LASTEXITCODE -ne 0) { exit 126 }
if ($run.conclusion -notin 'failure', 'timed_out', 'startup_failure') { exit 0 }
if ($open) { exit 0 }
"CI failed on main: $($run.url)"
exit 1
```

## Related

- [Create an Automation](/docs/automations/create-an-automation/): combine events, random delays, and conditions.
- [Runs, Cleanup, and Changes by Agents](/docs/automations/runs/): see how overlapping runs work, and when consecutive failed or unsolved runs pause an Automation or a check event.
- [Trust Model](/docs/security/trust-model/): security limits of check commands and check output.
