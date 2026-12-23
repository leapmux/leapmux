---
title: "Workspace 관리하기"
description: "workspace를 만들고, 확인이 필요한 탭을 찾고, 저장소를 고정하고, 지난 작업을 보관하거나 삭제하고, 한 workspace를 여러 기기에서 사용하는 방법을 설명합니다."
type: docs
weight: 1
source_blob: 8d789a90ea428a14855089d5b122dea2c3912cd6
---

**workspace**에는 기능 개발이나 버그 수정처럼 한 가지 작업에 쓰는 탭이 들어 있습니다. 이 페이지에서는 workspace를 만드는 방법, 그 안에서 탭을 찾는 방법, 지난 작업을 정리하는 방법을 설명합니다.

한 번에 workspace 하나만 볼 수 있습니다. 다른 workspace의 에이전트와 터미널은 계속 실행됩니다. workspace는 본인 계정에 속하며, 다른 사람과 공유할 수 없습니다.

## Workspace 만들기 {#create-a-workspace}

1. 왼쪽 사이드바에서 **Workspaces** 옆의 **`⋯`** 메뉴를 여세요.
2. **New Workspace…**\ 를 선택하거나 `⌥⌘N` / `Ctrl+Alt+N`을 누르세요.
3. 제안된 제목을 그대로 쓰거나 직접 입력하세요. [Hub](/docs/getting-started/how-it-works/)가 제목을 읽을 수 있으므로, 시크릿이나 비공개 경로를 넣지 마세요.
4. **Create**를 클릭하세요.

새 workspace가 열리고 launcher가 표시됩니다. launcher는 [첫 탭을 여는](/docs/workspace/open-a-tab/) 양식입니다.

{{< screenshot src="workspace-section-menu" alt="Workspaces 섹션의 메뉴. New Workspace, New Workspace In 아래의 저장소 네 개, Filter Workspaces, Sort By, Collapse All, Expand All, Locate Active Tab이 있습니다." caption="Workspaces 옆의 메뉴." >}}

더 간단한 방법이 두 가지 있습니다.

- **launcher에서:** 열린 workspace가 없으면 **Start a Workspace**라는 제목 아래에 launcher가 표시됩니다. 여기에서 탭을 여세요. LeapMux가 workspace를 만들고, 무작위로 고른 단어 세 개로 제목을 붙입니다.
- **저장소에서:** 같은 메뉴의 **New Workspace In** 아래에서 저장소를 선택하고 **Create**를 클릭하세요. 그러면 launcher가 그 폴더와, 그 폴더에서 마지막으로 사용한 [Git 모드](/docs/workspace/worktrees-and-branches/#the-five-git-modes)를 선택한 상태로 시작합니다. 메뉴에는 열려 있는 탭에서 사용하는 저장소가 최대 8개까지 표시됩니다.

## 사이드바에서 원하는 항목 찾기 {#find-your-way-in-the-sidebar}

사이드바는 각 workspace 아래에 탭을 위치별로 묶어 표시합니다.

- **checkout**은 저장소의 작업 사본 하나입니다. 행에는 `payments-api · main`처럼 저장소와 브랜치가 표시됩니다.
- Git을 사용하지 않는 **폴더**에는 경로가 표시됩니다.
- **Viewers**에는 이미지처럼 어떤 폴더에도 속하지 않는 탭이 있습니다.

{{< screenshot src="sidebar-workspaces" alt="workspace 세 개가 있는 왼쪽 사이드바. 그중 하나가 열려 있어 checkout 세 개와 각 checkout의 탭이 표시되고, 그 아래에 Archived 섹션, Worker 두 개, Usage 섹션이 있습니다." caption="각 workspace의 탭은 사용하는 저장소와 브랜치 아래에 표시됩니다." >}}

체크 표시는 지금 보고 있는 탭을 나타냅니다. workspace 행 끝의 숫자는 열려 있는 탭의 수입니다.

| 작업 | 방법 |
| --- | --- |
| Workspace로 이동하기 | 제목을 클릭하세요 |
| 어느 workspace의 탭으로든 이동하기 | 탭을 클릭하세요 |
| 현재 탭을 사이드바에 표시하기 | **Workspaces** 옆의 십자선 아이콘을 클릭하세요 |
| 탭 표시줄의 다른 탭을 사이드바에 표시하기 | 탭을 마우스 오른쪽 버튼으로 클릭하고 **Locate in Sidebar**를 선택하세요 |
| Workspace 이름 바꾸기 | 제목을 두 번 클릭하세요 |
| 행의 메뉴 열기 | **`⋯`**\ 를 클릭하거나 행을 마우스 오른쪽 버튼으로 클릭하세요 |
| 지금 필요 없는 workspace 숨기기 | **Workspaces** 메뉴에서 **Filter Workspaces**를 선택하고 제목의 일부를 입력하세요 |
| 순서 바꾸기 | **Workspaces** 메뉴에서 **Sort By**를 선택하세요 |

workspace를 원하는 순서로 놓으려면 **Sort By → Manual**을 유지하고 행을 드래그하세요. 필터나 다른 정렬 순서가 활성화된 동안에는 행을 다른 위치로 드래그할 수 없습니다.

## 확인이 필요한 탭 보기 {#see-which-tabs-need-you}

LeapMux는 **Workspaces** 제목 아래에 업데이트 목록을 표시합니다. 이 목록에는 보관하지 않은 모든 workspace의 업데이트가 가장 급한 항목부터 나옵니다.

1. 권한, 답변, 계획 승인을 기다리는 에이전트
2. 오류와 종료된 터미널
3. 완료된 턴과 터미널의 새 활동. 턴은 사용자의 메시지부터 마지막 답변까지 에이전트가 하는 작업입니다.

항목을 클릭하면 해당 탭으로 이동하고, `⇧⌘A` / `Ctrl+Shift+A`를 누르면 다음 항목의 탭으로 이동합니다. 목록에는 항목이 두 개 표시됩니다. 나머지를 보려면 **Show N More**를 클릭하세요.

요청은 사용자가 답하거나 에이전트가 취소할 때까지 목록에 남습니다. 다른 항목을 제거하려면 **×**\ 를 클릭하세요. 목록에 항목이 세 개 이상 있으면 **Clear Done**으로 세 번째 그룹의 항목을 모두 제거할 수 있습니다.

화면에 보이는 탭의 오류나 업데이트는 목록에 나오지 않습니다. [하위 탭](/docs/workspace/open-a-tab/#open-a-child-tab)의 완료된 턴도 나오지 않습니다.

**Workspaces** 옆의 종 모양 아이콘을 클릭하면 목록을 숨기거나 표시합니다. 목록이 비어 있으면 아이콘이 사라집니다. 아이콘에 줄이 그어져 있으면 턴 종료 알림음이 꺼져 있다는 뜻입니다.

## 저장소나 폴더 고정하기 {#pin-a-repository-or-a-folder}

사이드바에는 탭에서 사용하는 checkout만 표시됩니다. 마지막 탭을 닫은 뒤에도 행을 유지하려면 checkout을 고정하세요.

1. 사이드바에서 checkout이나 폴더의 **`⋯`** 메뉴를 여세요.
2. **Pin Checkout** 또는 **Pin Folder**를 선택하세요. 행에 핀이 표시됩니다.

{{< screenshot src="checkout-pins" alt="사이드바에 고정된 checkout의 메뉴. New Tab Here, Inspect Changes, Unpin, 그리고 브랜치와 worktree 명령이 있습니다." caption="고정된 checkout의 메뉴." >}}

고정된 checkout의 메뉴에는 다음 명령이 있습니다.

- **New Tab Here**는 이 위치에서 launcher를 엽니다. 이 명령은 모든 행에 있습니다.
- **Inspect Changes**는 checkout에서 변경된 파일을 **Files** 섹션에 표시합니다. 열린 탭이 없어도 사용할 수 있습니다.
- **Unpin**은 고정을 해제합니다. 파일을 변경하거나 탭을 닫지는 않습니다.

고정된 checkout은 브랜치를 전환해도 고정된 상태로 남습니다. 고정한다고 해서 에이전트가 그 폴더에 접근할 수 있게 되지는 않습니다.

저장소에서 쓸 workspace를 만들 때도 그 저장소를 고정할 수 있습니다. 대화 상자에서 **Pin this checkout**을 선택하세요.

{{< screenshot src="new-workspace-dialog" alt="New Workspace 대화 상자. 제목 Rate limit middleware, 저장소의 경로, Pin this checkout 확인란이 있습니다." caption="메뉴에서 저장소를 선택한 경우에만 대화 상자에 경로와 고정 옵션이 표시됩니다." >}}

## Workspace 보관 또는 삭제하기 {#archive-or-delete-a-workspace}

대화 기록을 남겨 두려면 workspace를 보관하세요. 필요하지 않으면 삭제하세요.

| | **Archive** | **Delete** |
| --- | --- | --- |
| 실행 중인 에이전트와 터미널 | 중지됨 | 중지됨 |
| 탭, 대화 기록, 레이아웃 | 읽기 전용으로 남음 | 사라짐 |
| 파일, 브랜치, worktree | 디스크에 남음 | 디스크에 남음 |
| 되돌리는 방법 | **Unarchive** | 없음 |

{{< callout type="warning" >}}
workspace 삭제는 되돌릴 수 없습니다.
{{< /callout >}}

1. workspace의 **`⋯`** 메뉴를 여세요.
2. **Archive** 또는 **Delete**를 선택하세요.
3. 대화 상자에서 확인하세요.

workspace를 **Archived** 섹션으로 드래그해도 됩니다. 그러면 같은 대화 상자가 열립니다.

그 순간 컴퓨터가 오프라인이면, 그 컴퓨터의 에이전트와 터미널은 다시 연결될 때 중지됩니다.

보관된 workspace는 **Archived** 섹션으로 옮겨집니다. 대화 기록을 읽을 수는 있지만, 메시지를 보내거나 탭을 열거나 브랜치를 바꿀 수는 없습니다.

작업을 계속하려면 workspace의 메뉴에서 **Unarchive**를 선택하세요. LeapMux가 에이전트를 다시 시작하고 대기열을 재개합니다. 보관하면서 중단된 턴은 이어지지 않으므로, 에이전트에 계속하라고 지시하세요. 터미널에서 새 셸을 시작하려면 그 터미널에서 `Enter`를 누르세요.

**Archived** 옆의 **`⋯`** 메뉴에는 명령이 두 개 더 있습니다. **Unarchive All**은 보관된 모든 workspace를 복원합니다. **Empty Archive…**\ 는 보관된 모든 workspace를 삭제합니다.

workspace를 삭제해도 worktree는 디스크에 남습니다. worktree를 제거하려면 [오래된 worktree 정리하기](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)를 참고하세요. 에이전트가 중지되는 다른 경우는 [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)을 참고하세요.

## 여러 기기에서 workspace 사용하기 {#use-a-workspace-on-several-devices}

같은 계정으로 같은 Hub에 로그인한 모든 브라우저와 LeapMux Desktop에서 같은 workspace가 표시됩니다. 한 기기에서 바꾼 내용은 다른 기기에 바로 나타납니다. 두 기기에서 같은 항목을 동시에 바꾸면 나중에 바꾼 내용이 남습니다.

| 모든 기기에서 같은 항목 | 기기마다 다른 항목 |
| --- | --- |
| Workspace와 그 제목, 순서, 고정 항목 | 지금 보고 있는 workspace, tile, 탭 |
| 탭과 탭의 제목 | 입력했지만 보내지 않은 텍스트 |
| Tile과 그 크기, 플로팅 창 | [초안](/docs/workspace/open-a-tab/#drafts), 닫은 탭의 목록 |
| 에이전트, 터미널, 그리고 그 출력 | 사이드바의 정렬 순서, 필터, 접은 그룹 |

사용자의 컴퓨터에 있는 workspace를 휴대폰이나 다른 컴퓨터에서 열려면 [휴대폰이나 다른 컴퓨터에서 사용하기](/docs/machines/phone-and-other-devices/)를 참고하세요.

LeapMux는 마지막으로 사용한 창에서만 턴 종료 알림음을 냅니다. 어떤 workspace를 표시하든 브라우저 탭과 데스크톱 창은 각각 창 하나로 봅니다. 한 기기에서만 소리를 끄려면 그 기기에서 다음과 같이 하세요.

1. **Preferences → Notifications**를 여세요.
2. **Turn-end sound** 옆의 **Account default**를 클릭하고 **Override on This Device**를 선택하세요. 이 단계를 건너뛰면 다음에 선택하는 값이 모든 기기에 적용됩니다.
3. **None**을 선택하세요.

## 문제가 생기면 {#if-something-goes-wrong}

### 새 workspace가 만들어졌는지 확인되지 않은 경우 {#leapmux-did-not-confirm-the-new-workspace}

LeapMux가 workspace를 만드는 동안 Hub와의 연결이 끊어질 수 있습니다. 대화 상자에 오류가 표시되어도 workspace는 만들어졌을 수 있습니다. **Retry Same Creation**을 클릭하세요. LeapMux가 같은 요청을 다시 보내므로 workspace가 하나 더 생기지 않습니다.

workspace가 레이아웃 없이 열리면 **Retry Load**를 클릭하세요.

### 고정한 위치에 경고가 표시되는 경우 {#a-pinned-location-shows-a-warning}

행에 마우스 포인터를 올려 저장된 경로와 이유를 확인하세요. 그런 다음 행의 메뉴를 사용하세요.

| 표시 | 의미 | 조치 |
| --- | --- | --- |
| **Missing** | 저장된 경로에 폴더가 없습니다. | 폴더를 원래 위치로 되돌리고 **Retry**를 선택하세요. |
| **Inaccessible** | LeapMux가 폴더를 읽을 수 없습니다. | 권한을 바로잡고 **Retry**를 선택하세요. |
| **Replaced** | 경로에 다른 폴더나 저장소가 있습니다. | 그 경로에서 탭을 열고, 새 행을 고정한 다음, 이전 행의 고정을 해제하세요. |

컴퓨터가 오프라인인 동안에도 행의 고정을 해제할 수 있습니다. workspace에 **Retry Pin Change** 버튼이 표시되면, 마지막 고정 또는 고정 해제가 Hub에 반영되었는지 확인되지 않은 것입니다. 버튼을 클릭해 다시 보내세요.

### 다른 기기에 변경 사항이 나타나지 않는 경우 {#a-second-device-does-not-show-a-change}

1. 두 기기가 같은 Hub와 같은 계정을 사용하는지 확인하세요.
2. 두 기기가 같은 workspace를 표시하는지 확인하세요.
3. 이전 상태가 표시되는 기기에서 페이지를 새로 고치거나 LeapMux Desktop을 다시 시작하세요.

## 관련 문서 {#related}

- [탭](/docs/workspace/tabs/): workspace의 탭을 닫고, 다시 열고, 옮깁니다.
- [Worktree와 브랜치](/docs/workspace/worktrees-and-branches/): 에이전트마다 저장소 사본을 따로 줍니다.
- [Workspace와 탭 명령](/docs/reference/commands/workspaces-and-tabs/): 스크립트에서 workspace를 만들고, 보관하고, 내보냅니다.
