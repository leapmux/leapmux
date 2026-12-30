# Check Commands and Complete Automation Files

Tested check patterns and three valid Automation YAML files ready to adapt.

## Tested shells

The check commands below were tested in `sh`, `bash`, `dash`, `zsh -f`, and `fish` on macOS, and in PowerShell 7.4 on Linux, using a fake `gh` binary with canned replies. **Not tested:** real `gh` against a failed CI workflow, Windows, and Windows PowerShell 5 (which lacks `-SkipHttpErrorCheck`).

| Case | Exit code and output |
|---|---|
| HTTP endpoint answers `200`, answers `503`, or gives no answer | `0`, `1` with status line, `126` |
| Disk usage below or above the threshold | `0`, `1` with mount and usage line |
| CI is green, currently running, or never ran | `0` |
| CI failed, without or with an open pull request from this Automation | `1` with run URL, `0` |
| `gh` has no sign-in or no network | `126` |

## Check commands

### A web endpoint that must answer 200

Distinguishes a transport error (`exit 126`) from a non-200 HTTP response (`exit 1`):

```sh
# sh, bash, zsh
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

### Disk usage on the Worker

```sh
# sh, bash, zsh, fish
df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
```

```powershell
$full = Get-PSDrive -PSProvider FileSystem | Where-Object { $_.Used + $_.Free -gt 0 } |
  Where-Object { $_.Used / ($_.Used + $_.Free) -gt 0.9 }
if (-not $full) { exit 0 }
$full | ForEach-Object { '{0} is {1:P0} full' -f $_.Root, ($_.Used / ($_.Used + $_.Free)) }
exit 1
```

### CI on `main`

Runs in the repository directory using the machine's `gh` sign-in. Exits `0` while CI is still running or when an open pull request from this Automation (`automation/ci-*`) already waits for review. Exits `126` if `gh` has no sign-in or network.

```sh
# sh, bash, zsh
run=$(gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"') || exit 126
open=$(gh pr list --state open --limit 100 --json headRefName,url \
  --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""') || exit 126
case $run in
  failure*|timed_out*|startup_failure*) ;;
  *) exit 0 ;;
esac
[ -z "$open" ] || exit 0 # A pull request of this Automation waits for you.
echo "CI failed on main: ${run#* }"
exit 1
```

```fish
set run (gh run list --branch main --workflow CI --event push --limit 1 \
  --json conclusion,url --jq '.[0] | "\(.conclusion) \(.url)"'); or exit 126
set open (gh pr list --state open --limit 100 --json headRefName,url \
  --jq '[.[] | select(.headRefName | startswith("automation/ci-"))][0].url // ""'); or exit 126
string match -qr '^(failure|timed_out|startup_failure) ' -- "$run"; or exit 0
test -z "$open"; or exit 0 # A pull request of this Automation waits for you.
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
if ($open) { exit 0 } # A pull request of this Automation waits for you.
"CI failed on main: $($run.url)"
exit 1
```

## Complete Automation files

### 1. Weekday schedule with an `only_if` condition

Runs weekdays at `09:00` with up to 15 minutes of random delay, only when Dependabot has at least one open pull request (`only_if` exits `0` when one exists, `1` when none exists, and `2` if `gh` fails so errors are never hidden):

```yaml
name: Review Dependabot PRs
agent:
  working_dir: ~/src/payments-api
  worktree: automation/dependabot
  base_branch: origin/main
events:
  - time: weekdays 09:00
    zone: UTC
    random_delay: 15m
    missed: run-once
only_if: |
  prs=$(gh pr list --author "app/dependabot" --state open --json number --jq 'length') || exit 2
  [ "${prs:-0}" -gt 0 ]
instruction: |
  Review open Dependabot pull requests in this repository.
  1. List open Dependabot pull requests and inspect each diff and CI status.
  2. If there are no open pull requests to review, end immediately.
  3. Do not merge or push anything. Post no comments unless the user explicitly authorized them; instead run `leapmux notify` with a short summary of which pull requests look safe and which have breaking changes or failing checks.
  4. If `gh` is unavailable or tests fail for an unrelated reason, notify the user with the exact error and stop.
stop_after: 1h
notify_when_done: false
```

### 2. Local disk space check

Runs in a scratch folder on the Worker whenever `/` exceeds 90 % usage, with strict limits on what the agent may delete:

```yaml
name: Watch disk space
agent:
  scratch: true
events:
  - check: |
      df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
    every: 30m
    title: Disk usage above 90 %
instruction: |
  Check why the root filesystem is above 90 % full and free safe cache space.
  1. Inspect large directories under system and build caches (such as package manager caches, container build caches, and old logs).
  2. Delete only rebuildable caches and logs older than 7 days. Never delete source repositories, databases, user documents, credentials, or files outside cache directories.
  3. If usage is already below 85 %, end immediately.
  4. If safe cache cleanup cannot bring usage below 85 %, run `leapmux notify` listing the largest directories and stop without deleting user data.
stop_after: 30m
notify_when_done: false
```

### 3. Fix CI on `main`

Watches CI on `main` using the tested `gh` check above and stops once an open `automation/ci-*` pull request exists:

```yaml
name: Watch CI on main
agent:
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
      [ -z "$open" ] || exit 0 # A pull request of this Automation waits for you.
      echo "CI failed on main: ${run#* }"
      exit 1
    every: 10m
    title: CI failed on main
instruction: |
  Investigate the failed CI run on main and prepare a minimal fix.
  1. Check first whether an earlier run already pushed a branch or opened a pull request starting with `automation/ci-`. If one already fixes this failure, end immediately.
  2. Inspect the failing workflow logs from the check output and reproduce the failure locally.
  3. Commit the fix and a regression test on this worktree branch (uncommitted files and ignored artifacts are deleted when old runs clean up).
  4. Push the branch and open a draft pull request referencing the failed run URL. Do not merge the pull request, and do not modify any running service.
  5. If you cannot reproduce or fix the failure safely, commit nothing external, run `leapmux notify` with the root cause or blocker, and stop.
stop_after: 2h
notify_when_done: false
```
