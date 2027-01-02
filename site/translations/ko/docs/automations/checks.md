---
title: "검사와 조건"
description: "자동화용 검사 명령과 Only if 조건을 작성하는 방법을 설명합니다. 종료 코드, 셸, YAML 형식, 출력 제한, 검증된 예제를 다룹니다."
type: docs
weight: 2
source_blob: f202c11261e7d630c5836cd69a98e6ee756fa0bd
---

**검사**는 주기적으로 시스템을 확인하고 문제를 발견하면 실행을 시작합니다. **Only if** 조건은 일정이나 검사로 시작되는 각 실행 직전에 실행되어, 그 실행을 시작해도 되는지 결정합니다. 이 페이지에서는 검사와 조건의 종료 코드, 셸, 제한 사항, 검증된 명령 예제를 설명합니다.

## 종료 코드 비교 {#exit-codes-side-by-side}

검사와 **Only if** 조건에서 종료 코드 `0`의 의미는 서로 반대입니다.

| 종료 코드 | 검사(`check`)에서 | 조건(`only_if`)에서 |
| --- | --- | --- |
| `0` | 할 일이 없습니다. 실행이 시작되지 않습니다. | 조건이 맞습니다. 실행이 시작됩니다. |
| `1` | 문제를 발견했습니다. 실행이 시작됩니다. | 조건이 맞지 않습니다. 실행이 시작되지 않습니다. |
| `2`~`125` | 문제를 발견했습니다. 실행이 시작됩니다. | 오류입니다. 실행이 시작되지 않으며, LeapMux가 자동화를 일시 정지하지 않고 알립니다. |
| `126` 이상 | 오류입니다. 세 번 연속 오류가 나면 알리지만, 검사는 주기를 유지합니다. | 오류입니다. 실행이 시작되지 않으며, LeapMux가 자동화를 일시 정지하지 않고 알립니다. |

검사에서는 전송 실패나 로그인 누락 시 `1` 대신 `126`으로 종료하세요. 그러면 LeapMux가 주기마다 에이전트를 시작하는 대신 실행을 건너뛰고, 세 번 연속 오류가 나면 **Tabs That Need You**에 알림을 표시합니다. **Only if** 조건에서는 LeapMux가 오류를 "할 일이 없음"으로 오해하지 않고 자동화를 일시 정지하지 않은 채 즉시 알림을 표시하도록 오류가 나면 `2`로 종료하세요.

검사로 시작된 실행이 작업 중인 동안에는 LeapMux가 그 검사를 주기대로 실행하지 않고 보류한 뒤, 실행이 끝나면 30분을 기다렸다가 다시 검사합니다. 검사가 다른 이벤트 및 공유 폴더와 어떻게 맞물려 작동하는지는 [겹치는 실행](/docs/automations/runs/#overlapping-runs)을 참고하세요.

## LeapMux가 명령을 실행하는 방식 {#how-leapmux-runs-commands}

LeapMux는 각 검사와 조건을 사용자의 운영체제 계정으로 Worker에서 직접 실행하며, 승인 요청을 표시하지 않습니다.

- **셸 환경:** LeapMux는 로그인 셸의 환경(`PATH`와 내보낸 환경 변수 포함)을 불러온 뒤, 대화형 프로필을 불러오지 않는 깨끗한 셸에서 명령을 실행합니다. `~/.bashrc`나 `~/.zshrc`의 별칭과 함수는 검사에서 사용할 수 없으므로, `PATH`에 있는 프로그램 이름이나 전체 경로를 사용하세요.
- **없는 프로그램:** `sh`, `bash`, `zsh`, `fish`, PowerShell은 프로그램이 없을 때 종료 코드 `127`로 종료하며, LeapMux는 이를 오류로 처리합니다. `tcsh`, `csh`, `nu`, `xonsh`, `elvish`는 없는 프로그램을 종료 코드 `1`이나 `2`로 숨겨 검사에서 문제처럼 보이게 만듭니다. **Only if**에서는 `tcsh`, `csh`, `nu`, `xonsh`가 없는 프로그램이나 오류도 종료 코드 `1`로 숨겨 "실행 안 함"처럼 보이게 만듭니다. 먼저 **Test Check**, **Test Condition**, 또는 `leapmux automation test`로 명령을 테스트하세요.
- **파이프:** 파이프(`a | b`)에서는 마지막 프로그램의 종료 코드만 반환됩니다. 프로그램의 출력을 다른 명령으로 바로 파이프하지 말고, `|| exit 126`(**Only if**에서는 `|| exit 2`)을 붙여 변수에 저장하세요.
- **셸 문법:** `&&`와 `||`는 `nu`, `elvish`, Windows PowerShell 5에서는 작동하지 않습니다. PowerShell에서는 실행을 시작하지 않을 때 `exit 1`로 끝내세요.
- **조건 실행 빈도:** **Only if** 조건은 매 실행 직전에 실행되므로, 검사 이벤트에서는 검사 주기마다 실행될 수 있습니다. **Run Now**는 조건을 확인하지 않습니다.

### YAML에서 `|`로 명령 작성하기 {#write-commands-in-yaml-with-}

자동화 YAML 파일에서는 검사나 조건을 리터럴 블록 스칼라(`check: |` 또는 `only_if: |`) 뒤에 작성하세요.

```yaml
events:
  - check: |
      df -Pk / | awk 'NR == 2 && $5 + 0 > 90 { print $6 " is " $5 " full"; exit 1 }'
    every: 30m
```

리터럴 블록은 따옴표, 콜론, `#` 문자, 줄바꿈을 그대로 유지합니다. `|`가 없으면 YAML이 콜론을 매핑으로, `#`을 주석으로 해석해 셸 명령이 조용히 망가지거나 파일이 거부됩니다.

### 검사에서 에이전트가 받는 내용 {#what-the-agent-receives-from-a-check}

검사 결과에 따라 에이전트를 실행할 때 LeapMux는 검사의 표준 출력과 표준 오류를 합쳐 데이터라고 표시한 뒤 에이전트에 전달합니다. 터미널에서 명령을 실행할 때는 검사 출력을 전달하지 않습니다.

- 시끄러운 명령이 컨텍스트를 채우지 않도록 LeapMux는 출력을 4,096바이트(4 KB)에서 자릅니다.
- 상태 코드, 마운트 지점, 실행 URL처럼 에이전트에 꼭 필요한 사실만 출력하세요.
- 검사 명령에서 **외부인이 작성한 텍스트**(이슈 본문, 풀 리퀘스트 댓글, 신뢰할 수 없는 HTTP 응답 본문 등)는 절대 출력하지 마세요. 검사 출력에 데이터 표시가 붙어도 숨겨진 지시가 에이전트에 영향을 주는 것을 막지는 못합니다. [신뢰 모델](/docs/security/trust-model/#content-that-you-did-not-write)을 참고하세요.

## 검증된 예제 {#tested-examples}

아래의 POSIX 명령은 `sh`, `bash`, `zsh -f`에서, Fish 명령은 `fish`에서 테스트했습니다. PowerShell 예제는 PowerShell 7을 기준으로 합니다(`-SkipHttpErrorCheck`는 Windows PowerShell 5에 없습니다).

### Only if: 열려 있는 Dependabot 풀 리퀘스트 {#only-if-open-dependabot-pull-requests}

열려 있는 Dependabot 풀 리퀘스트가 하나 이상이면 종료 코드 `0`으로, 없으면 `1`로, `gh`가 실패하면 오류가 숨겨지지 않도록 `2`로 종료합니다.

```sh
# sh, bash, zsh. 첫 번째 줄이 2로 종료되므로 gh 오류도 여기서 오류로 처리됩니다.
prs=$(gh pr list --author app/dependabot --json number --jq '.[].number') || exit 2
[ -n "$prs" ]
```

```fish
set prs (gh pr list --author app/dependabot --json number --jq '.[].number'); or exit 2
test -n "$prs"
```

### 검사: 200을 응답해야 하는 웹 엔드포인트 {#check-a-web-endpoint-that-must-answer-200}

전송 오류(`exit 126`)와 200이 아닌 HTTP 응답(`exit 1`)을 구분합니다.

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

### 검사: Worker의 디스크 사용량 {#check-disk-usage-on-the-worker}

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

### 검사: `main`에서 실패한 CI {#check-failed-ci-on-main}

Worker의 일반 `gh` 로그인 정보를 사용합니다. CI가 아직 실행 중이거나 이 자동화가 만든 열려 있는 풀 리퀘스트(`automation/ci-*`)가 이미 검토를 기다리고 있으면 종료 코드 `0`으로 종료하고, `gh`가 실패하면 `126`으로 종료합니다.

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

## 관련 문서 {#related}

- [자동화 만들기](/docs/automations/create-an-automation/): 이벤트, 무작위 지연, 조건을 조합합니다.
- [실행, 정리, 에이전트의 변경 사항](/docs/automations/runs/): 겹치는 실행의 작동 방식과, 연속으로 실패하거나 해결되지 않은 실행이 자동화나 검사 이벤트를 일시 정지하는 시점을 확인합니다.
- [신뢰 모델](/docs/security/trust-model/): 검사 명령과 검사 출력의 보안 한계를 설명합니다.
