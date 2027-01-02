---
title: "역할로 반복 작업 자동화하기"
description: "저장소 역할, 시작 기본값, 공유 메모리, 자동화를 조합해 실패한 CI를 고치고 아침 요약을 보내며 Dependabot 풀 리퀘스트를 분류하는 방법을 설명합니다."
type: docs
weight: 9
source_blob: b6b9094710fb14638c937a7d7437e589fe67df66
---

이 가이드에서는 [저장소 역할](/docs/workspace/shared-memory/#share-roles-in-a-repository), [시작 기본값](/docs/agents/permissions/#launch-defaults), [공유 메모리](/docs/workspace/shared-memory/), [자동화](/docs/automations/)를 조합해 Git 저장소용 반복 구성을 만듭니다. 끝까지 따라 하면 컴퓨터가 `main`의 CI를 감시하고, 평일 아침 요약을 보내며, Dependabot 풀 리퀘스트를 스스로 분류합니다.

## 시작하기 전에 {#before-you-begin}

다음이 필요합니다.

- 코딩 에이전트가 하나 이상 설치되어 있고 로그인된 온라인 컴퓨터(Worker)
- 해당 컴퓨터에 있고 GitHub CLI(`gh`)가 로그인된 Git 체크아웃(예: `~/src/payments-api`)
- 각 실행이 저장소의 정보와 지침을 함께 쓸 수 있도록 **Preferences → Memory**에서 켜 둔 [공유 메모리](/docs/workspace/shared-memory/#turn-the-shared-memory-on)
- **Preferences → Agents**에서 **New automations**용으로 설정해 둔 [시작 기본값](/docs/agents/permissions/#launch-defaults)(기본값: **Smart** 권한). 역할은 직접 지정한 필드만 덮어쓰므로, 나머지 값은 시작 기본값이 채웁니다.

## 1. `.leapmux/conf/roles.yaml`에 재사용할 역할 정의하기 {#1-define-reusable-roles-in-leapmuxconfrolesyaml}

모든 자동화와 팀원이 같은 역할을 함께 쓰도록 저장소 최상위에 `.leapmux/conf/roles.yaml`을 만드세요. 각 역할에는 `when`(에이전트와 스킬이 언제 이 역할을 선택할지 알 수 있게 하는 설명), `instructions`, 그리고 순서가 정해진 대체 `agents` 목록을 적습니다. LeapMux는 목록에서 해당 컴퓨터에 설치되어 있고 실행이 허용된 첫 번째 에이전트를 시작합니다.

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

LeapMux가 파일을 오류 없이 읽는지 확인하세요.

```sh
leapmux role list --dir ~/src/payments-api
```

출처가 `repository`인 `CI Fixer`, `Reviewer`, `Morning Digest`가 표시됩니다.

## 2. 자동화 파일 세 개 작성하기 {#2-write-three-automation-files}

각 자동화를 YAML 파일로 저장하세요. `~/src/payments-api`는 Worker에 있는 체크아웃의 경로로 바꾸고, `zone`은 사용 중인 IANA 시간대로 바꾸세요.

자동화 파일에서 `agent.worktree`는 **Create New Worktree**의 **Branch prefix**를 설정합니다. LeapMux는 각 실행의 브랜치 이름 뒤에 날짜와 시각을 붙이므로, `worktree: automation/ci`는 `automation/ci-`로 시작하는 브랜치를 만듭니다.

### `main`의 실패한 CI 고치기 {#fix-broken-ci-on-main}

이 자동화는 10분마다 `main`의 CI를 확인합니다. 검사는 `gh`가 실패하면 종료 코드 `126`으로 종료하고(네트워크가 끊겨도 에이전트가 깨어나는 경우는 없습니다), CI가 통과했거나 검토를 기다리는 `automation/ci-*` 풀 리퀘스트가 이미 있으면 `0`으로, CI가 실패하면 `1`로 종료합니다. `notify_when_done: false`가 설정되어 있으므로, 에이전트가 `leapmux notify`를 호출하지 않는 한 조용한 실행은 사이드바에 표시되지 않습니다.

`ci-fixer.yaml`로 저장하세요.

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

### 평일 아침 저장소 요약 {#weekday-morning-repository-digest}

이 자동화는 평일 `09:00`에 최대 15분의 무작위 지연(`random_delay: 15m`)을 두고 실행됩니다. `notify_when_done: true`가 설정되어 있으므로, 요약이 준비되면 완료된 실행이 [확인이 필요한 탭](/docs/workspace/attention/)에 표시됩니다.

`morning-digest.yaml`로 저장하세요.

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

### `only_if`로 Dependabot 풀 리퀘스트 분류하기 {#triage-dependabot-pull-requests-with-only_if}

이 자동화는 매일 `09:00`에 열려 있는 Dependabot 풀 리퀘스트가 하나 이상 있을 때만 실행됩니다. `only_if`에서는 종료 코드 `0`이 실행을 시작하고, `1`이 실행을 건너뛰며, `gh`가 실패할 때 `2`가 오류를 알립니다.

`dependabot-triage.yaml`로 저장하세요.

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

## 3. 자동화 테스트, 생성, 실행하기 {#3-test-create-and-run-the-automations}

자동화를 만들기 전에 각 파일을 테스트하세요. `leapmux automation test --file <path>`는 에이전트를 시작하지 않고 YAML을 검증하고, 역할이 올바르게 찾아지는지 확인하며, 모든 `check`와 `only_if` 명령을 실행합니다.

```sh
leapmux automation test --file ci-fixer.yaml
leapmux automation test --file morning-digest.yaml
leapmux automation test --file dependabot-triage.yaml
```

각 명령이 예상한 종료 코드와 출력을 표시하는지 확인하세요. 그런 다음 Worker에 자동화를 만드세요.

```sh
leapmux automation create ci-fixer.yaml
leapmux automation create morning-digest.yaml
leapmux automation create dependabot-triage.yaml
```

일정을 기다리지 않고 전체 흐름을 확인하려면 수동으로 한 번 실행해 보세요.

```sh
leapmux automation run "Morning repository digest"
```

각 자동화는 왼쪽 사이드바에 자체 워크스페이스로 표시되며, 수동 실행은 **Morning repository digest** 안에 탭을 엽니다.

## 4. 실행 확인하고 에이전트의 변경 사항 검토하기 {#4-inspect-runs-and-review-agent-changes}

- **실행 확인하기:** 왼쪽 사이드바에서 자동화 워크스페이스의 **`⋯`** 메뉴를 열고 **Show Runs…**\ 를 선택하거나 `leapmux automation runs "Fix CI on main"`을 실행하면 각 실행의 상태, 소요 시간, 보관된 워크트리를 확인하고 **Pause**로 일시 정지하거나 **Run Now**로 바로 실행할 수 있습니다.
- **에이전트가 변경한 자동화 검토하기:** 에이전트가 자동화를 만들거나 수정하거나 삭제하면 [확인이 필요한 탭](/docs/workspace/attention/)에 **New Automation**, **Changed Automation**, 또는 **Deleted Automation**이 표시됩니다. **Review…**\ 를 클릭해 변경된 모든 필드를 확인하거나, **Restore**를 클릭해 이전 버전으로 복원하세요.
- **에이전트가 변경한 역할과 시작 기본값 검토하기:** 에이전트가 계정 역할을 만들거나 수정·삭제하거나, 지침을 수정하거나, 공유 메모리를 켜고 끄거나, 시작 기본값을 변경하면 그 변경이 바로 적용되고 **Tabs That Need You**에 카드가 표시됩니다. **Review…**\ 를 클릭하면 누적 변경 사항과 이전 버전을 볼 수 있고, **Restore**를 클릭하면 이전 상태로 되돌릴 수 있으며(역할과 함께 삭제된 항목도 복원됩니다), **Acknowledge**를 클릭하면 현재 상태를 유지합니다.
- **에이전트에 새 자동화 작성 맡기기:** **Preferences → Developer Tools**에서 [Agent Skills](/docs/cli/agent-skills/)를 설치한 다음, 어느 에이전트 탭에서든 `/leapmux-automations`를 호출하고 원하는 일정이나 검사를 설명하세요. 에이전트가 YAML을 작성하고 `leapmux automation test --file <path>`로 모든 검사를 테스트한 뒤 자동화를 만들어 줍니다.

## 다음 단계 {#next-steps}

- [자동화 만들기](/docs/automations/create-an-automation/): **New Automation** 양식의 모든 옵션을 확인합니다.
- [검사와 조건](/docs/automations/checks/): 종료 코드, 셸 규칙, 더 많은 검증된 예제를 살펴봅니다.
- [실행, 정리, 에이전트의 변경 사항](/docs/automations/runs/): 보관 설정, 워크트리 정리, 폴더 신뢰를 설명합니다.
- [공유 메모리와 역할](/docs/workspace/shared-memory/): 계정 역할, 메모리 적용 범위, **Tidy Up Regularly…**\ 를 다룹니다.
