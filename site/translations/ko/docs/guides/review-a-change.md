---
title: "변경 사항을 검토하고 의견 보내기"
description: "에이전트가 브랜치에서 바꾼 내용을 읽고, 특정 줄에 의견을 달고, 모든 의견을 메시지 하나로 보낸 다음, 커밋하고, 푸시하고, 풀 리퀘스트를 만듭니다."
type: docs
weight: 2
source_blob: 9512c5809034fe05c888f48aa9e6c1bc73f7eee9
---

이 가이드에서는 동료의 작업을 검토하듯이 에이전트의 작업을 검토하는 방법을 설명합니다. diff를 읽고, 줄에 의견을 달고, 수정된 내용을 확인한 다음, 결과를 푸시합니다.

{{< video-clip src="review-and-fix" alt="채팅 옆에 변경 사항의 diff가 표시됩니다. 검토자가 세 줄의 줄 번호를 아래로 드래그해 메모와 함께 에이전트의 컴포저에 인용하고, 에이전트가 비교 코드를 고치는 동안 파일의 변경 내용이 diff에 바로 반영됩니다." caption="의견이 하나뿐이면 더 간단한 방법이 있습니다. 줄을 메시지에 인용하고, 수정 내용이 diff에 반영되는 것을 지켜보세요." >}}

## 시작하기 전에 {#before-you-begin}

- 에이전트가 Git 저장소의 브랜치에서 파일을 변경하고 턴을 마친 상태여야 합니다. 에이전트가 변경 사항을 커밋했는지는 상관없습니다.

## 앱에서 변경 사항 검토하기 {#review-the-change-in-the-app}

1. 에이전트의 탭을 선택하세요. 오른쪽의 **Files** 섹션에 그 에이전트의 폴더가 표시됩니다. 오른쪽 사이드바가 숨겨져 있으면 `⌥⌘]` / `Ctrl+Alt+]`를 누르세요.
2. **Branch**를 선택하세요. `main` 같은 기준 브랜치와 달라진 파일이 모두 목록에 표시됩니다. 브랜치의 커밋, 커밋하지 않은 변경 사항, 새 파일이 모두 포함됩니다.
3. 파일을 클릭하세요. diff가 탭에서 열립니다. 채팅을 함께 보려면 탭 표시줄에서 **Split Vertically**를 클릭하세요. 파일 탭을 마우스 오른쪽 버튼으로 클릭하고 **Move to Tile**을 선택한 다음 빈 타일을 고르세요.
4. 논의할 줄의 줄 번호를 아래로 드래그하세요(삭제된 줄과 추가된 줄을 함께 선택할 수도 있습니다). 작은 도구 모음에서 **Comment**를 클릭하고, 인라인 카드에 Markdown으로 의견을 쓴 뒤 필요하면 **Attach File**을 클릭하고 **Add Comment**를 클릭하세요. 예를 들면 다음과 같습니다.

   ```text
   This comparison stops at the first different character. Use a comparison in constant time, and add a test.
   ```

   이 의견은 초안이며, 아직 에이전트에 전달되지 않습니다. 렌더링된 Markdown, HTML 미리 보기, 아티팩트, 채팅 메시지, 터미널의 텍스트를 선택해 의견 초안을 남길 수도 있습니다.

   줄의 내용이 이해되지 않으면 **Comment** 대신 **Ask in Side Chat…**\ 을 클릭하세요. 답변 아래의 **Add as Comment**를 클릭하면 답변의 텍스트로 의견을 쓰기 시작합니다. [사이드 채팅에서 질문하기](/docs/agents/chat/#ask-in-a-side-chat)를 참고하세요.
5. 파일을 끝까지 읽은 뒤에는 diff 위의 **Mark Viewed**를 켜세요. 그러면 지금까지 확인한 파일의 개수가 목록에 표시됩니다.
6. 다른 파일에도 3~5단계를 반복하세요.
7. 제목 표시줄이나 파일 아래에서 **Drafts**를 열어 어느 탭에서나 초안을 확인, 편집하거나 해당 위치로 이동하고, **Target Agent** 메뉴에서 받을 에이전트를 선택한 다음 **Send 3 Comments** 같은 전송 버튼을 클릭하세요. 에이전트는 모든 의견이 담긴 메시지 하나를 받으며, 각 의견에는 위치, 인용한 부분, 첨부 파일이 함께 들어 있습니다. 크기가 큰 묶음은 자동으로 순서대로 나누어 전송됩니다.
8. diff를 지켜보세요. 파일이 바뀌면 diff에도 반영되므로, 에이전트가 파일을 저장하면 수정된 내용이 바로 보입니다.
9. 확인한 것으로 표시한 뒤에 파일이 바뀌면, 목록에서 그 파일의 **Viewed** 배지가 사라집니다. 그 파일을 다시 열고 파일 아래의 **Since Last Review**를 클릭하세요. 그러면 표시한 뒤에 바뀐 내용만 diff에 나타납니다.
10. **New Terminal**을 클릭하고, 같은 폴더에서 터미널을 연 다음, `npm test` 같은 프로젝트의 검사 명령을 실행하세요.

변경 사항이 만족스러울 때까지 이 과정을 반복하세요. 줄을 인용해 메시지를 직접 작성하려면 **Comment** 대신 **Quote**를 클릭하세요. 이 방법은 [파일과 diff](/docs/workspace/files-and-diffs/#send-lines-to-an-agent)에서 설명합니다.

검토를 기다리는 워크스페이스가 세 개 이상이면 왼쪽 사이드바에 **127 unreviewed lines in 4 workspaces** 같은 문구가 나타납니다. 이 문구를 클릭하면 워크스페이스마다 검토하지 않은 줄 수가 표시되고, 워크스페이스를 선택하면 변경된 파일의 목록이 **Branch**에서 열립니다. [검토하지 않은 변경 사항 확인하기](/docs/workspace/attention/#see-what-you-did-not-review)를 참고하세요.

## 기준 브랜치 선택하기 {#choose-the-base-branch}

LeapMux는 기준 브랜치에서 갈라져 나온 시점의 커밋과 브랜치의 현재 상태를 비교합니다. 따라서 그 뒤에 다른 사람이 `main`에서 변경한 내용은 나타나지 않습니다.

기준 브랜치는 `origin`의 기본 브랜치입니다. 원격 저장소가 없으면 `main` 또는 `master`입니다. 다른 브랜치를 선택하려면 목록 위에 있는 **4 changed since main** 같은 텍스트를 클릭하고 브랜치를 선택하세요. LeapMux는 선택한 브랜치를 이 기기에 체크아웃별로 저장합니다.

## 커밋, 푸시, 풀 리퀘스트 만들기 {#commit-push-and-open-a-pull-request}

에이전트에 요청하세요. 에이전트는 변경 사항을 알고 있으므로 커밋 메시지를 작성할 수 있습니다.

```text
Commit this change with a short message that says why. Then push the branch.
```

LeapMux에는 풀 리퀘스트를 만드는 명령이 없습니다. 에이전트에 만들어 달라고 요청하거나, 터미널 탭에서 Git 호스팅 서비스의 도구를 실행하세요. 예를 들어 GitHub CLI를 사용하면 다음과 같습니다.

```sh
gh pr create --fill
```

워크트리의 마지막 탭을 닫으면 LeapMux가 폴더와 브랜치를 어떻게 할지 묻습니다. 각 선택지는 [워크트리 닫기와 삭제](/docs/workspace/close-and-delete-worktrees/)에서 설명합니다.

## 명령줄에서 {#from-the-command-line}

에이전트의 폴더에서 LeapMux의 터미널 탭을 여세요. 브랜치에서 바뀐 파일의 목록을 확인하고 diff를 읽으세요. `--base`는 기준 브랜치를 지정합니다.

```sh
leapmux git review status --base main
leapmux git diff --base main
```

파일의 12~14번째 줄에 의견을 쓰고, 다른 파일은 확인한 것으로 표시하세요. 의견과 표시는 앱과 명령줄에서 똑같이 보입니다.

```sh
leapmux git review comment create src/login.js:12-14 "Use a comparison in constant time, and add a test."
leapmux git review mark src/session.js
```

모든 의견을 보내세요. `rate-limit`을 에이전트의 제목으로 바꾸세요.

```sh
leapmux git review send title:rate-limit
```

표시한 뒤에 파일이 바뀌면, 다음 명령은 그 뒤에 바뀐 내용만 보여 줍니다.

```sh
leapmux git review diff
```

결과를 확인하고, 커밋하고, 브랜치를 푸시하세요.

```sh
npm test
leapmux git commit --all --message "Compare the token in constant time"
leapmux git push
```

## 다음 단계 {#next-steps}

- [다른 에이전트의 의견 듣기](/docs/guides/second-opinion-review/): 직접 검토하기 전에 다른 에이전트가 변경 사항을 검토하게 합니다.
- [파일과 diff](/docs/workspace/files-and-diffs/): 스테이징된 변경 사항, 분할 보기, 그 밖의 파일 유형을 알아봅니다.
- [Git 명령](/docs/reference/commands/git-and-files/#leapmux-git-review): `leapmux git review`의 모든 옵션을 확인합니다.
- [병합하기 전에 병렬 작업 검증하기](/docs/guides/verify-parallel-work/): 여러 에이전트의 변경 사항을 함께 검사합니다.
