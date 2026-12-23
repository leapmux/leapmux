---
title: "Worktree 닫기와 삭제"
description: "Git worktree의 마지막 탭을 닫을 때 작업을 어떻게 할지 정하고, 커밋을 잃지 않고 worktree를 삭제하고, 오래된 worktree를 정리하는 방법을 설명합니다."
type: docs
weight: 6
source_blob: 2b5a21d631d853c6ce8afb4b04faea896d926230
---

이 페이지에서는 [worktree](/docs/workspace/worktrees-and-branches/)를 닫거나 삭제할 때 잃을 수 있는 것과, 더 이상 필요하지 않은 worktree를 찾아 삭제하는 방법을 설명합니다.

## Checkout의 마지막 탭 닫기 {#close-the-last-tab-of-a-checkout}

worktree의 마지막 탭을 닫으면 LeapMux가 작업을 어떻게 할지 묻습니다. 이때 **Close Last Tab** 대화 상자가 열립니다.

{{< screenshot src="close-last-tab-dialog" alt="커밋하지 않은 변경 사항이 있는 worktree의 Close Last Tab 대화 상자. 강제 삭제 확인란, Pin checkout in this workspace 확인란, 그리고 Cancel, Commit and Push, Force Delete Worktree, Close Anyway 버튼이 있습니다." caption="탭을 닫기 전에 잃을 수 있는 내용이 대화 상자에 표시됩니다." >}}

메인 checkout에서는 다음 중 하나에 해당하는 상태에서 브랜치의 마지막 탭을 닫을 때만 대화 상자가 열립니다.

- checkout에 커밋하지 않은 변경 사항이 있습니다.
- 브랜치에 푸시하지 않은 커밋이 있습니다.
- 업스트림 브랜치가 더 이상 존재하지 않습니다.
- sparse checkout 등에서 LeapMux가 확인하지 못한 파일이 있습니다.

| 버튼 | 하는 일 |
| --- | --- |
| **Cancel** | 탭을 열어 둡니다. |
| **Commit and Push** 또는 **Push** | 작업을 `origin`에 저장합니다. 대화 상자는 그대로 열려 있습니다. |
| **Close Anyway** | 탭을 닫습니다. 파일과 브랜치는 디스크에 남습니다. |
| **Delete Worktree** 또는 **Force Delete Worktree** | 탭을 닫고, 폴더와 브랜치를 삭제합니다. 잃게 되는 내용은 [다음 섹션](#delete-a-worktree)에서 설명합니다. |

**Close Anyway**와 삭제 버튼은 한 번 더 클릭해야 실행됩니다. 탭을 닫은 뒤에도 사이드바에 행을 남겨 두려면 **Pin checkout in this workspace**를 선택하세요.

하위 탭이 있는 탭을 닫으면, 마지막 탭이 닫히는 worktree가 모두 **Close Tabs** 대화 상자에 표시됩니다. **Delete Worktree**나 **Force Delete**를 선택하지 않은 worktree는 모두 유지됩니다.

다음과 같은 경우에는 **Close Last Tab** 대화 상자 없이 탭이 닫힙니다. 파일과 브랜치는 디스크에 남습니다.

- 컴퓨터가 오프라인입니다.
- 탭이 checkout의 최상위 폴더가 아니라 하위 폴더에서 시작되었습니다.
- 메인 checkout에 커밋하지 않은 변경 사항이 없고, 저장소에 `origin`에서 가져온(fetch) 브랜치가 없어 LeapMux가 푸시하지 않은 커밋의 수를 셀 수 없습니다.

## Worktree 삭제하기 {#delete-a-worktree}

{{< callout type="warning" >}}
삭제하면 `.env`처럼 Git이 무시하는 파일도 함께 삭제되며, LeapMux는 이런 파일에 관해 경고하지 않습니다.
{{< /callout >}}

1. 왼쪽 사이드바에서 worktree의 **`⋯`** 메뉴를 열고 **Delete Worktree…**\ 를 선택하세요.
2. 대화 상자에 표시된 커밋하지 않은 변경 사항, 잃을 수 있는 커밋, 닫히는 탭을 확인하세요.
3. **Delete Worktree**를 클릭하고, 한 번 더 클릭해 확인하세요.

LeapMux가 worktree의 탭을 닫은 다음, 폴더와 브랜치를 삭제합니다.

### 작업을 잃을 수 있는 경우 {#when-you-can-lose-work}

삭제하면 작업을 잃을 수 있는 경우 대화 상자에 그 이유가 표시되며, 확인란을 선택해야 worktree를 삭제할 수 있습니다. 다음과 같은 경우가 이에 해당합니다.

- worktree에 커밋하지 않은 변경 사항이 있습니다.
- 다른 로컬 브랜치, 태그, 원격 추적 브랜치 어디에도 없는 커밋이 브랜치에 있습니다. 스쿼시 병합은 새 커밋을 만들기 때문에 브랜치의 커밋을 보존하지 않습니다.
- worktree에 서브모듈이나 다른 Git 저장소가 있습니다.
- LeapMux가 확인하지 못한 파일이 있거나, 커밋을 확인하지 못했습니다.

{{< screenshot src="delete-branch-dialog" alt="커밋하지 않은 변경 사항, 강제 삭제가 필요하다는 경고, 이를 확인하는 확인란, 그리고 Cancel, “Commit and Push”, “Close Tabs, Keep Worktree”, “Force Delete Worktree” 버튼이 있는 Delete Worktree 대화 상자" caption="LeapMux는 확인란을 선택한 뒤에만 작업을 삭제합니다." >}}

다음 중 하나를 선택하세요.

- **Commit and Push** 또는 **Push**는 작업을 `origin`에 저장합니다. 그러면 강제 삭제 없이도 worktree를 삭제할 수 있습니다.
- **Close Tabs, Keep Worktree**는 탭을 닫고 폴더는 유지합니다.
- **Force Delete Worktree**는 폴더와 그 안의 모든 내용, 그리고 브랜치를 삭제합니다. 클릭하기 전에, 잃게 되는 내용이 적힌 확인란을 선택하세요. 커밋하지 않은 변경 사항은 되찾을 수 없습니다.

### 삭제한 브랜치 되찾기 {#get-a-deleted-branch-back}

삭제한 뒤에는 브랜치의 마지막 커밋 ID가 메시지에 표시됩니다. 이 ID로 브랜치와 그 커밋을 복원할 수 있습니다.

1. 메시지가 닫히기 전에 **Copy Commit ID**를 클릭하세요.
2. 저장소에서 `git branch <branch> <commit-id>`를 실행하세요.

이 방법은 Git이 커밋을 제거하기 전까지만 쓸 수 있습니다. Git은 삭제 후 얼마간 시간이 지나면 커밋을 제거합니다.

## 오래된 worktree 정리하기 {#clean-up-old-worktrees}

LeapMux는 오래된 worktree를 스스로 삭제하지 않습니다. **Close Anyway**로 탭을 닫은 뒤에도, workspace를 삭제한 뒤에도 worktree는 디스크에 남습니다. 사이드바에는 탭이 있거나 고정된 worktree만 표시됩니다.

앱에서 오래된 worktree 하나를 삭제하려면 다음과 같이 하세요.

1. **New Terminal**을 클릭하고 저장소의 폴더를 선택하세요.
2. 브랜치와 Git 모드가 표시된 버튼을 클릭하고 **Use Existing Worktree**를 선택하세요.
3. 목록에서 worktree를 선택하고 **Open Terminal**을 클릭하세요.
4. 탭을 닫고, 대화 상자에서 **Delete Worktree**를 클릭한 다음, 한 번 더 클릭해 확인하세요. 버튼에 **Force Delete Worktree**라고 표시되면 [작업을 잃을 수 있습니다](#when-you-can-lose-work).

여러 worktree를 확인하고 삭제하려면 명령을 사용하세요. 저장소에서 터미널 탭을 열고 worktree의 목록을 확인하세요.

```sh
leapmux worktree list
```

그런 다음 worktree를 확인하고 제거하세요. 예시 경로는 목록에 있는 경로로 바꾸세요.

```sh
leapmux worktree inspect ~/code/shop-worktrees/fix-login
leapmux worktree remove ~/code/shop-worktrees/fix-login
```

`inspect`는 커밋하지 않은 변경 사항, 푸시하지 않은 커밋, 삭제하면 잃게 되는 커밋을 보여 줍니다. `remove`는 폴더와 브랜치를 삭제합니다. 다음과 같은 경우에는 삭제를 거부하고 아무것도 바꾸지 않습니다.

- 탭에서 worktree를 사용하고 있습니다. 보관된 workspace의 탭도 포함됩니다.
- worktree에 커밋하지 않은 변경 사항이 있습니다.
- 다른 로컬 브랜치, 태그, 원격 추적 브랜치 어디에도 없는 커밋이 브랜치에 있습니다. 스쿼시 병합은 새 커밋을 만들기 때문에 브랜치의 커밋을 보존하지 않습니다.

폴더만 삭제하려면 `--keep-branch`를 추가하세요. worktree와 브랜치를 그 안의 모든 작업과 함께 삭제하려면 `--force`를 추가하세요. `remove`는 브랜치가 가리키던 커밋 ID와 브랜치를 복원하는 명령을 출력합니다. 이 명령은 Git이 커밋을 제거하기 전까지만 쓸 수 있습니다. Git은 삭제 후 얼마간 시간이 지나면 커밋을 제거합니다. [`leapmux worktree remove`](/docs/reference/commands/git-and-files/#leapmux-worktree-remove)를 참고하세요.

## 문제가 생기면 {#if-something-goes-wrong}

### LeapMux가 worktree를 삭제할 수 없는 경우 {#leapmux-cannot-delete-the-worktree}

대화 상자에 이유가 표시됩니다. 다음과 같은 경우에는 강제로 삭제해도 해결되지 않습니다.

| 이유 | 조치 |
| --- | --- |
| Worktree가 잠겨 있습니다. | `git worktree unlock <path>`를 실행하세요. |
| 안에 다른 worktree가 있습니다. | 안쪽 worktree를 먼저 삭제하세요. |
| 에이전트가 추가 폴더로 사용하고 있습니다. | 그 에이전트를 닫으세요. |
| 브랜치가 없습니다(detached HEAD). | 먼저 **Switch to Branch…**\ 를 선택하세요. |
| LeapMux가 추적하지 않습니다. | 그 worktree의 최상위 폴더에서 터미널을 열고 다시 시도하세요. |

### 삭제한 뒤에도 worktree가 남아 있는 경우 {#the-worktree-is-still-there-after-the-deletion}

LeapMux는 탭이 닫힌 뒤에 worktree를 다시 확인합니다. 그사이에 에이전트가 커밋을 만들었거나 파일을 변경했으면, LeapMux는 worktree를 유지하고 이유를 표시합니다. [오래된 worktree 정리하기](#clean-up-old-worktrees)의 단계를 따르세요.

### 푸시나 삭제 중에 연결이 끊어진 경우 {#the-connection-failed-during-a-push-or-a-deletion}

LeapMux는 Git이 작업을 완료했는지 알 수 없습니다. 다시 시도하기 전에 원격 브랜치나 폴더를 확인하세요.

## 관련 문서 {#related}

- [Worktree와 브랜치](/docs/workspace/worktrees-and-branches/): worktree를 만들고, 작업을 커밋하고 푸시합니다.
- [Workspace 보관 또는 삭제하기](/docs/workspace/workspaces/#archive-or-delete-a-workspace): workspace를 보관하거나 삭제한 뒤 디스크에 남는 것을 확인합니다.
- [Git과 파일 명령](/docs/reference/commands/git-and-files/): 스크립트에서 worktree를 확인하고 제거합니다.
