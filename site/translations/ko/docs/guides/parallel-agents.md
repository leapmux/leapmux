---
title: "에이전트를 병렬로 실행하기"
description: "작업 하나를 두 에이전트에 나누어 맡기고, 각각 별도의 Git 워크트리를 쓰게 하고, 질문에 답하고, 두 결과를 검토하고 병합한 다음, 정리하는 방법을 설명합니다."
type: docs
weight: 1
source_blob: 8ba5ffbf09d83589914692b9dff54338cafb7c75
---

이 가이드에서는 작업 하나를 두 에이전트에 나누어 맡기고 동시에 진행합니다. 각 에이전트는 자신의 Git 워크트리에서 작업합니다. 워크트리는 자체 브랜치가 있는 별도의 폴더이므로, 에이전트가 서로의 파일을 덮어쓰지 않습니다.

예시에서는 웹 서비스의 로그인에 요청 횟수 제한(rate limit)을 추가합니다. Claude Code가 코드를 작성하고, Codex가 문서를 작성합니다.

## 시작하기 전에 {#before-you-begin}

- 커밋이 하나 이상 있는 Git 저장소. 에이전트를 실행하는 컴퓨터에 있어야 합니다.
- LeapMux에서 작동하는 에이전트 두 개. 같은 에이전트를 두 번 시작해도 됩니다.
- 서로 다른 파일을 변경하는 작업 두 가지. 에이전트가 같은 줄을 변경하면 병합할 때 충돌이 발생합니다.

## 앱에서 {#in-the-app}

1. 탭 표시줄에서 **New Agent**를 클릭하거나 `⌘N` / `Ctrl+N`을 누르고, 저장소의 폴더를 선택하세요.
2. `main · Use Current State`처럼 브랜치가 표시된 버튼을 클릭하고 **Create New Worktree**를 선택하세요.
3. **Branch name**에 `rate-limit`을 입력하고, **Base branch**가 `main`인지 확인하세요.
4. 메시지 입력란 아래에서 Claude Code를 선택하고 **Keep Draft**를 선택하세요.
5. 첫 번째 작업을 입력하고 **Send**를 클릭하세요.

   ```text
   Add a rate limit to the login endpoint. Change only src/ and test/. Install the dependencies first. Run npm test, and do not commit.
   ```

   에이전트는 백그라운드에서 시작되고, 런처는 열린 상태로 유지됩니다.
6. **Branch name**에 `rate-limit-docs`를 입력하고, Codex를 선택한 다음, 두 번째 작업을 입력하고 **Send**를 클릭하세요.

   ```text
   Describe the rate limit of the login endpoint in docs/login.md: at most 10 attempts in 5 minutes. Change only docs/, and do not commit.
   ```

이제 왼쪽 사이드바에 브랜치마다 한 줄씩 표시되고, 그 안에 에이전트의 탭이 있습니다. 그동안 다른 일을 해도 됩니다. `⇧⌘A` / `Ctrl+Shift+A`를 누르면 응답이 필요한 다음 탭으로 이동합니다. 그곳에서 에이전트의 질문이나 승인 요청에 답하세요.

두 에이전트가 모두 끝나면 작업을 마무리하세요.

1. 각 브랜치를 검토하세요. 방법은 [변경 사항을 검토하고 의견 보내기](/docs/guides/review-a-change/)에서 설명합니다.
2. 각 에이전트에 작업을 커밋해 달라고 요청하세요.
3. 메인 체크아웃에서 터미널 탭을 열고 브랜치를 병합하세요. `npm test`는 프로젝트의 검사 명령으로 바꾸세요.

   ```sh
   git switch main
   git merge rate-limit
   git merge rate-limit-docs
   npm test
   ```

4. 각 에이전트의 탭을 닫고 대화 상자에서 **Delete Worktree**를 선택하세요. 이때 브랜치도 함께 삭제되지만, 병합한 뒤에는 필요하지 않습니다.

## 조율 에이전트에 맡기기 {#with-one-coordinator}

에이전트 하나가 이 단계를 대신 진행할 수 있습니다. [Agent Skills를 설치](/docs/cli/agent-skills/)하고 저장소에서 에이전트 하나를 시작한 다음, 아래의 메시지를 보내세요.

```text
/leapmux-delegate Split this work over two agents, each in its own worktree from main:
1. Add a rate limit to the login endpoint in src/, with tests.
2. Describe the rate limit in docs/login.md.
Check that npm test passes on the combined result. Tell me what is ready to merge.
```

새 에이전트는 조율 에이전트 아래에 하위 탭으로 열립니다. 조율 에이전트는 새 에이전트의 일상적인 질문에 답하고, 변경 사항을 검토하며, 위험한 작업을 하기 전에 사용자에게 묻습니다. 여러 에이전트가 들어 있는 [역할](/docs/workspace/shared-memory/#give-an-agent-a-role)을 정의해 두었다면, 그 역할로 여러 에이전트가 접근 방식을 비교하게 할 수도 있습니다.

```text
/leapmux-council --role Architect Compare Redis and in-memory storage for the login rate limit.
```

{{< video-clip src="agent-team" alt="에이전트 하나가 자신의 타일을 그리드로 나누고, 에이전트 세 개를 하위 탭으로 시작합니다. 각 에이전트는 자신의 Git 워크트리에서 작업합니다. 하위 탭은 사이드바에서 그 에이전트 아래에 표시됩니다. 세 에이전트가 각각 파일을 편집하고, 첫 번째 에이전트가 결과를 보고합니다." caption="에이전트 하나가 다른 에이전트 세 개를 시작하고, 기다린 다음, 결과를 보고합니다." >}}

## 명령줄에서 {#from-the-command-line}

메인 체크아웃에서 `main` 브랜치인 상태로 LeapMux의 터미널 탭을 여세요. 그러면 명령이 이 컴퓨터와 이 저장소를 사용합니다.

두 에이전트를 시작하고 ID를 저장하세요.

```sh
A=$(leapmux agent open --provider claude --worktree rate-limit --base main -q \
  --message "Add a rate limit to the login endpoint in src/, with tests. Install the dependencies first, run npm test, and commit.")
B=$(leapmux agent open --provider codex --worktree rate-limit-docs --base main -q \
  --message "Describe the rate limit of the login endpoint in docs/login.md, and commit.")
```

각 에이전트는 [시작 기본값](/docs/agents/permissions/#launch-defaults)(기본값 **Smart** 권한)으로 시작하므로 질문의 수가 줄어듭니다. 자세한 설명은 [권한과 승인](/docs/agents/permissions/)에 있습니다.

각 에이전트가 작업을 마치거나 답변이 필요할 때까지 기다리세요.

```sh
leapmux agent wait "$A" "$B" --timeout 30m
leapmux agent requests "$A" "$B"
```

두 번째 명령에 요청이 표시되면 에이전트의 탭에서 답하거나 `leapmux agent approve "$A"`로 답하세요. 그런 다음 두 명령을 다시 실행하세요.

두 변경 사항을 읽고, 병합하고, 검사를 실행하세요.

```sh
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit -q)"
leapmux git diff --base main --dir "$(leapmux worktree get branch:rate-limit-docs -q)"
git merge rate-limit
git merge rate-limit-docs
npm test
```

탭을 닫고, 워크트리를 브랜치와 함께 제거하세요. `worktree remove`는 병합하지도 푸시하지도 않은 브랜치의 커밋처럼, 다른 곳에 없는 커밋의 삭제를 거부합니다.

```sh
leapmux agent close "$A" "$B" --worktree keep
leapmux worktree remove branch:rate-limit
leapmux worktree remove branch:rate-limit-docs
```

## 다음 단계 {#next-steps}

- [병합하기 전에 병렬 작업 검증하기](/docs/guides/verify-parallel-work/): `main`을 변경하기 전에 합친 결과를 테스트합니다.
- [다른 에이전트의 의견 듣기](/docs/guides/second-opinion-review/): 다른 에이전트가 결과를 검토하게 합니다.
- [워크트리 닫기와 삭제](/docs/workspace/close-and-delete-worktrees/): 작업을 보존하거나 삭제하고, 오래된 워크트리를 찾습니다.
