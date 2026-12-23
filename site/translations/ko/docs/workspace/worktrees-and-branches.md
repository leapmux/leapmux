---
title: "Worktree와 브랜치"
description: "에이전트마다 Git worktree를 따로 쓰고, 작업할 수 있게 준비하고, 브랜치를 전환하거나 만들고, 결과를 커밋하고 푸시하는 방법을 설명합니다."
type: docs
weight: 5
source_blob: 2fa99fb27068a262e969e089dfeb5dce50d63c51
---

같은 폴더에서 작업하는 두 에이전트는 서로의 파일을 덮어씁니다. 이 페이지에서는 에이전트마다 Git worktree를 따로 쓰는 방법, 브랜치를 바꾸는 방법, 작업 결과를 푸시하는 방법을 설명합니다. 작업이 끝나면 [Worktree 닫기와 삭제](/docs/workspace/close-and-delete-worktrees/)를 참고하세요.

**worktree**는 저장소 파일의 사본이 따로 들어 있는 별도의 폴더이며, 자체 브랜치를 사용합니다. 한 저장소의 모든 worktree는 같은 기록을 공유하므로, 평소처럼 브랜치를 병합할 수 있습니다. 처음 클론한 폴더는 **메인 checkout**입니다.

## 에이전트마다 worktree 따로 쓰기 {#give-an-agent-its-own-worktree}

커밋이 하나 이상 있는 Git 저장소가 필요합니다.

1. [탭 표시줄](/docs/workspace/open-a-tab/)에서 **New Agent**를 클릭하세요. 새 탭을 위한 양식인 launcher가 열립니다.
2. 저장소의 최상위 폴더를 선택하세요. 처음에는 [현재 탭의 폴더](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)가 선택되어 있습니다. 하위 폴더를 선택하면 Git 버튼이 표시되지 않습니다.
3. 브랜치와 **Use Current State**가 표시된 버튼을 클릭하고 **Create New Worktree**를 선택하세요.
4. 제안된 **Branch name**을 그대로 쓰거나 직접 입력하세요. 새 브랜치는 **Base branch**의 마지막 커밋에서 시작합니다.
5. 메시지를 쓰고 에이전트를 시작하세요.

왼쪽 사이드바에 저장소와 새 브랜치가 표시된 행이 새로 나타납니다. 에이전트의 탭은 그 아래에 있습니다.

{{< screenshot src="launcher-git-options" alt="에이전트용 launcher. main과 Use Current State가 표시된 Git 버튼이 있고, 열려 있는 메뉴에 Git 모드 다섯 가지가 있습니다." caption="launcher의 Git 버튼에는 브랜치와 Git 모드가 표시됩니다." >}}

{{< callout type="warning" >}}
launcher는 **Use Current State**로 시작하며, 이 모드는 worktree를 만들지 않습니다. 이 방법으로 한 폴더에서 시작한 두 에이전트는 파일, 브랜치, 스테이징된 변경 사항을 공유합니다. worktree에 있는 에이전트의 탭에서 시작한 두 번째 에이전트도 마찬가지입니다.
{{< /callout >}}

LeapMux는 저장소 옆에 있는, 이름이 `-worktrees`로 끝나는 폴더에 worktree를 만듭니다.

```text
~/code/shop/                      the main checkout
~/code/shop-worktrees/fix-login/  the worktree of the branch fix-login
```

worktree는 파일을 분리합니다. 에이전트가 컴퓨터에서 할 수 있는 일을 제한하지는 않습니다. 이를 제한하려면 [권한](/docs/agents/permissions/)을 참고하세요.

## 새 worktree 준비하기 {#prepare-a-new-worktree}

새 worktree에는 기준 브랜치의 마지막 커밋에 있는 파일만 있습니다. 커밋하지 않은 변경 사항은 없으며, `.env`, `node_modules`, 빌드 결과물처럼 Git이 무시하는 파일도 없습니다.

LeapMux는 이러한 파일을 복사하지 않으며, 설정 명령도 실행하지 않습니다. 프로젝트를 실행하기 전에 터미널에서 파일을 복사하고 의존성을 설치하거나, 에이전트에 먼저 다음 메시지를 보내세요.

{{< copy-prompt label="새 worktree의 에이전트에 보내는 첫 메시지" >}}
이 폴더는 새 Git worktree입니다. "git worktree list"로 메인 checkout을 찾아, 그곳에서 .env 파일을 복사하세요. 그런 다음 프로젝트의 의존성을 설치하세요.
{{< /copy-prompt >}}

## 다섯 가지 Git 모드 {#the-five-git-modes}

에이전트용 launcher와 터미널용 launcher에는 같은 Git 모드가 있습니다.

| 모드 | 탭이 열리는 위치 | 커밋하지 않은 변경 사항의 처리 |
| --- | --- | --- |
| **Use Current State** | 선택한 폴더, 현재 브랜치 | 새 탭에서 보입니다. |
| **Switch to Branch** | 선택한 폴더, 다른 브랜치 | Git이 그대로 유지하거나 전환을 거부합니다. |
| **Create New Branch** | 선택한 폴더, 새 브랜치 | 새 브랜치로 옮겨집니다. |
| **Create New Worktree** | 새 폴더, 새 브랜치 | 기존 폴더에 남습니다. |
| **Use Existing Worktree** | 이미 있는 worktree | 기존 폴더에 남습니다. 새 탭에서는 그 worktree의 변경 사항이 보입니다. |

**Switch to Branch**와 **Create New Branch**는 그 폴더에 있는 모든 탭의 브랜치를 바꿉니다. 그 폴더에서 작업하는 에이전트는 새 브랜치의 파일로 작업을 계속합니다.

에이전트에 폴더를 둘 이상 지정하면, 모드는 첫 번째 폴더에만 적용됩니다.

## Checkout의 브랜치 바꾸기 {#change-the-branch-of-a-checkout}

탭이 열려 있는 동안에도 폴더의 브랜치를 바꿀 수 있습니다.

1. 왼쪽 사이드바에서 checkout의 **`⋯`** 메뉴를 여세요. 에이전트의 메시지 입력란 아래에 있는 브랜치 이름을 클릭해도 같은 메뉴가 열립니다.
2. **Switch to Branch…**, **Create New Branch…**, **Create New Worktree…** 중 하나를 선택하세요.
3. 브랜치를 선택하고 **Apply**를 클릭하세요.

{{< screenshot src="branch-context-menu" alt="사이드바에 있는 checkout의 메뉴. New Tab Here, Pin Checkout, Switch to Branch, Create New Branch, Create New Worktree, Mention in Chat, Delete Worktree와 에이전트 및 셸의 목록이 있습니다." caption="왼쪽 사이드바에 있는 checkout의 메뉴." >}}

다른 브랜치로 전환하기 전에 변경 사항을 커밋하세요. 커밋하지 않으면 Git이 전환을 거부하거나 변경 사항을 다른 브랜치로 옮깁니다.

**Create New Worktree…**\ 는 열려 있는 탭을 바꾸지 않습니다. worktree에 새 에이전트나 새 터미널을 엽니다. 어느 것을 열지는 **Open as** 아래에서 선택하세요.

## 작업을 커밋하고 푸시하기 {#commit-and-push-the-work}

에이전트에 커밋을 요청하거나 터미널 탭에서 `git`을 실행하세요. LeapMux에는 풀 리퀘스트용 명령이 없습니다. 에이전트에 풀 리퀘스트를 열어 달라고 요청하거나, 터미널 탭에서 `gh` 같은 도구를 실행하세요.

마지막 탭을 닫거나 worktree를 삭제하는 대화 상자에는 작업을 먼저 저장하는 버튼이 있습니다.

- **Commit and Push**는 모든 변경 사항을 스테이징하고, `WIP`라는 메시지로 커밋한 다음, 브랜치를 `origin`에 푸시합니다.
- **Push**는 커밋할 내용이 없을 때 표시됩니다. 브랜치를 `origin`에 푸시합니다.

다음과 같은 경우에는 대화 상자에 이 버튼들이 없습니다.

- 커밋할 내용이 없고, 브랜치의 모든 커밋이 이미 `origin`에 있습니다.
- 저장소에 이름이 `origin`인 원격 저장소가 없습니다.
- checkout에 열린 탭이 없습니다.

Git은 checkout이 있는 컴퓨터에서 실행되며, 사용자에게 비밀번호를 물을 수 없습니다. 비공개 원격 저장소를 사용하려면 그 컴퓨터에 SSH 에이전트(ssh-agent)나 Git 자격 증명 도우미를 설정하세요. LeapMux는 60초가 넘게 걸리는 푸시를 중단합니다. 푸시할 내용이 많거나 원격 저장소가 느리면 터미널 탭에서 `git push`를 실행하세요.

## 메인 checkout의 브랜치 삭제하기 {#delete-a-branch-of-the-main-checkout}

메인 checkout의 브랜치를 삭제하면 폴더는 그대로 남고 다른 브랜치로 전환됩니다. 탭은 계속 열려 있으며 그 브랜치에서 작업을 이어 갑니다.

1. 왼쪽 사이드바에서 메인 checkout의 **`⋯`** 메뉴를 열고 **Delete Branch…**\ 를 선택하세요.
2. **Switch this working directory to:** 아래에서 폴더가 다음에 사용할 브랜치를 선택하세요.
3. **Delete Branch**를 클릭하고, 한 번 더 클릭해 확인하세요.

삭제하면 다른 로컬 브랜치, 태그, 원격 추적 브랜치 어디에도 없는 커밋을 잃을 수 있습니다. 그런 경우에는 대화 상자에 커밋의 수가 표시되고, 버튼은 **Force Delete Branch**로 바뀝니다. 브랜치를 먼저 푸시하세요. 그렇지 않고 이 커밋을 삭제하려면 확인란을 선택하세요. 나중에 브랜치를 복원하려면 [삭제한 브랜치 되찾기](/docs/workspace/close-and-delete-worktrees/#get-a-deleted-branch-back)를 참고하세요.

## LeapMux가 worktree를 만들 수 없는 경우 {#if-leapmux-cannot-create-the-worktree}

- **경로가 이미 있습니다:** 같은 이름의 폴더가 이미 있습니다. 다른 브랜치 이름을 선택하거나 **Use Existing Worktree**를 선택하세요.
- **브랜치가 이미 있습니다:** 다른 이름을 선택하세요. 이미 worktree가 있는 브랜치를 사용하려면 **Use Existing Worktree**를 선택하세요.

## 관련 문서 {#related}

- [Worktree 닫기와 삭제](/docs/workspace/close-and-delete-worktrees/): 마지막 탭을 닫고, worktree를 삭제하고, 오래된 worktree를 찾습니다.
- [파일과 diff](/docs/workspace/files-and-diffs/): 커밋하기 전에 checkout의 변경 사항을 읽습니다.
- [에이전트를 병렬로 실행하기](/docs/guides/parallel-agents/): 에이전트마다 worktree를 하나씩 쓰는 전체 예시입니다.
- [Git과 파일 명령](/docs/reference/commands/git-and-files/): 스크립트에서 worktree를 만들고 확인합니다.
