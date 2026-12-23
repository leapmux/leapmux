---
title: "병합하기 전에 병렬 작업 검증하기"
description: "여러 브랜치의 변경 사항을 합친 결과를 이 컴퓨터나 다른 컴퓨터의 임시 사본에서 테스트합니다. 브랜치와 worktree는 그대로 유지됩니다."
type: docs
weight: 5
source_blob: b58a69184afe2197801383e747b6496c17a9bf29
---

두 브랜치가 각각 테스트를 통과하더라도, 합치면 실패할 수 있습니다. 예를 들어 한 에이전트가 함수의 이름을 바꾸고, 다른 에이전트가 이전 이름으로 새 호출을 추가할 수 있습니다. Git은 두 변경 사항을 충돌 없이 병합하지만, `main`에서 테스트가 실패합니다.

이 가이드에서는 합친 결과를 먼저 테스트하는 방법을 설명합니다. LeapMux는 별도의 사본에서 브랜치를 병합하고 그곳에서 테스트를 실행합니다. 브랜치, worktree, `main`은 변경하지 않습니다.

예시에서는 [에이전트를 병렬로 실행하기](/docs/guides/parallel-agents/)의 `rate-limit` 브랜치와 `rate-limit-docs` 브랜치를 사용합니다.

## 시작하기 전에 {#before-you-begin}

- 같은 저장소의 worktree 두 개 이상. 각 브랜치의 작업이 커밋되어 있어야 합니다.
- 새 사본에서 프로젝트를 테스트하는 명령. 예시에서는 `npm ci && npm test`를 사용합니다.
- 서브모듈이 없는 저장소. 이 검사는 서브모듈을 지원하지 않습니다.

## 에이전트에 요청하기 {#ask-an-agent}

앱에는 이 검사를 실행하는 버튼이 없습니다. 가장 빠른 방법은 저장소에서 작업하는 에이전트에 요청하는 것입니다. 이름과 명령을 바꾸세요.

```text
Check whether the branches rate-limit and rate-limit-docs work together on top of main. Use leapmux worktree overlap, preview, and verify, and run "npm ci && npm test" on the combined result. Do not merge anything. Tell me what fails and which branch causes it.
```

[`/leapmux-delegate`](/docs/cli/agent-skills/)를 사용하면 병합하기 전에 에이전트가 스스로 이 검사를 합니다.

## 직접 검사하기 {#check-it-yourself}

메인 checkout에서 LeapMux의 터미널 탭을 여세요. 그러면 명령이 이 컴퓨터와 이 저장소를 사용합니다.

1. 두 브랜치가 모두 변경한 파일과 병합 충돌을 찾으세요.

   ```sh
   leapmux worktree overlap --base main --check-merge branch:rate-limit branch:rate-limit-docs
   ```

   이 명령은 두 브랜치가 모두 변경한 파일을 나열합니다. 두 worktree가 함께 표시된 줄은 `clean` 또는 `conflict`로 시작합니다. 충돌이 있으면 두 에이전트 중 하나에 다른 브랜치를 자신의 브랜치로 병합해 달라고 요청한 다음, 처음부터 다시 시작하세요.

2. 브랜치를 합치고 결과를 스냅샷으로 저장하세요. 스냅샷에는 병합된 파일만 있으며, 브랜치와 기록은 없습니다. 병합은 명령에 적은 브랜치 순서대로 진행됩니다.

   ```sh
   SNAP=$(leapmux worktree preview --base main branch:rate-limit branch:rate-limit-docs -q)
   ```

   worktree에 커밋하지 않은 변경 사항이 있으면 명령이 중단됩니다. 에이전트에 커밋해 달라고 요청하세요. `--committed`를 추가해 이런 변경 사항을 제외하거나, `--working`을 추가해 포함할 수도 있습니다. `--working`은 `--include-untracked <path>`를 추가한 경우에만 새 파일을 포함합니다.

3. 스냅샷에서 테스트를 실행하세요.

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --require-current -- sh -c 'npm ci && npm test'
   ```

   LeapMux는 임시 폴더에 파일을 쓰고, 그곳에서 명령을 실행한 다음, 폴더를 삭제합니다. 테스트가 통과하면 명령은 `passed`를 출력하고 종료 코드 0으로 종료됩니다. 실패하면 `failed`와 테스트 출력의 마지막 부분을 출력하고 종료 코드 1로 종료됩니다. `--require-current`를 사용하면 2단계 이후에 브랜치가 변경된 경우 종료 코드 5로 종료됩니다.

임시 폴더에는 Git이 추적하는 파일만 있습니다. `node_modules`와 `.env`가 없으므로, 필요한 것은 명령이 직접 만들어야 합니다. 임시 폴더는 샌드박스가 아닙니다. 명령은 사용자의 권한으로 실행됩니다.

테스트가 통과하면 평소처럼 브랜치를 병합하고, `main`에서 테스트를 다시 실행하세요. 그사이에 `main`에 새 커밋이 추가되었거나 테스트가 Git 기록을 읽는 경우에는 이 과정이 중요합니다.

## 다른 컴퓨터에서 검사하기 {#check-it-on-another-machine}

Mac에서 작업하면서 Linux에서 테스트하려는 경우나, 내 컴퓨터가 너무 느린 경우에 사용하세요. 다른 컴퓨터는 내 [Worker](/docs/machines/workers/) 중 하나여야 합니다. 그 컴퓨터에 저장소의 사본이 있을 필요는 없습니다.

1. LeapMux가 무엇을 전송할지 살펴보고, 컴퓨터가 준비되었는지 확인하세요. 이 단계에서는 아직 아무것도 전송하지 않습니다.

   ```sh
   leapmux worktree status "$SNAP" --files
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --dry-run -- sh -c 'npm ci && npm test'
   ```

   첫 번째 명령은 모든 파일을 나열합니다. 누군가 실수로 커밋한 시크릿이 있는지 확인하세요.

2. 스냅샷을 전송하고 그곳에서 테스트를 실행하세요.

   ```sh
   leapmux worktree verify --snapshot "$SNAP" --on name:build-box --allow-transfer -- sh -c 'npm ci && npm test'
   ```

여러 컴퓨터를 동시에 사용하려면 `--on`을 반복해서 지정하세요. 모든 컴퓨터가 준비되면 테스트가 시작됩니다.

`Ctrl+C`를 누르면 출력만 끝나고 테스트는 계속됩니다. 명령은 시작할 때 실행 ID를 출력합니다. 나중에 결과를 보거나 테스트를 중지할 때 이 ID를 사용하세요.

```sh
leapmux worktree status <run> --follow
leapmux worktree cancel <run>
```

## 문제가 생기면 {#if-something-goes-wrong}

- **결과에 `cleanup unconfirmed`가 있는 경우:** 프로그램이 종료되었는지, 임시 폴더가 삭제되었는지 LeapMux가 확인하지 못했습니다. 명령을 다시 실행하기 전에 그 컴퓨터를 살펴보세요.
- **실행을 시작하는 동안 연결이 끊긴 경우:** `leapmux worktree status <run>`을 사용하세요. `unknown`이 표시되면 LeapMux는 테스트가 시작되었는지 알 수 없습니다. 실행을 취소하고 새로 시작하세요.
- **시작하는 데 너무 오래 걸리는 경우:** 각 컴퓨터는 전송 시간을 포함해 15분 안에 준비되어야 합니다. 지연 시간이 30ms인 연결에서는 1 GiB만 전송해도 이 시간을 넘깁니다. 최대 크기는 2 GiB입니다.
- **스냅샷이 없어진 경우:** LeapMux는 24시간이 지나면 스냅샷을 삭제합니다. 새로 만드세요.
- **Git LFS 파일이 없는 경우:** 임시 폴더에는 작은 포인터 파일만 있습니다.

## 다음 단계 {#next-steps}

- [변경 사항을 검토하고 의견 보내기](/docs/guides/review-a-change/): 병합하기 전에 각 에이전트의 변경 사항을 읽습니다.
- [CI에서 에이전트 실행하기](/docs/guides/run-in-ci/): 명령을 직접 실행하지 않고도 푸시할 때마다 테스트합니다.
- [`leapmux worktree verify`](/docs/reference/commands/git-and-files/#leapmux-worktree-verify): 모든 플래그와 스크립트용 출력을 확인합니다.
