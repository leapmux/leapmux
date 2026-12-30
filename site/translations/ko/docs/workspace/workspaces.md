---
title: "워크스페이스 관리하기"
description: "워크스페이스를 만들고, 사이드바에서 탭을 찾고, 워크스페이스를 저장소별로 묶고, 폴더를 고정하고, 한 워크스페이스를 여러 기기에서 사용하는 방법을 설명합니다."
type: docs
weight: 1
source_blob: 7eee982d8486bbd0aed7d49de821ff8d8370e968
---

**워크스페이스**에는 기능 개발이나 버그 수정처럼 한 가지 작업에 쓰는 탭이 들어 있습니다. 탭에서는 사용자의 어느 컴퓨터에 있는 폴더든 사용할 수 있습니다. 이 페이지에서는 워크스페이스를 만드는 방법, 그 안에서 탭을 찾는 방법, 사이드바를 정돈하는 방법을 설명합니다.

한 번에 워크스페이스 하나만 볼 수 있습니다. 다른 워크스페이스의 에이전트와 터미널은 계속 실행됩니다. 워크스페이스는 본인 계정에 속하며, 다른 사람과 공유할 수 없습니다. 워크스페이스의 제목은 [사용자의 컴퓨터에 저장](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)되며, Hub는 제목을 읽을 수 없습니다.

## 워크스페이스 만들기 {#create-a-workspace}

워크스페이스는 첫 탭을 여는 것으로 시작합니다. 그 탭이 열릴 때 LeapMux가 워크스페이스를 만듭니다.

1. 왼쪽 사이드바에서 **Workspaces** 옆의 **New Workspace**(**+**)를 클릭하거나 `⌥⌘N` / `Ctrl+Alt+N`을 누르세요. 런처가 열리면 양식 위에 인사말이 표시됩니다. LeapMux는 새 초안마다 인사말을 무작위로 선택합니다.
2. 컴퓨터와 폴더를 선택하고 [첫 탭을 여세요](/docs/workspace/open-a-tab/).

{{< screenshot src="workspace-launcher" alt="컴퓨터와 폴더를 선택하는 버튼과 Scratch 버튼이 있는 런처. 에이전트에 보낼 메시지와 첫 탭이 새 워크스페이스에서 열린다는 안내가 있습니다." caption="첫 탭은 새 워크스페이스에서 열립니다." >}}

새 워크스페이스가 열리고 사이드바에 제목이 표시됩니다. LeapMux는 다음 순서로 살펴보고, 가장 먼저 찾은 것을 제목으로 사용합니다.

1. 에이전트에 보낸 메시지의 앞부분
2. 터미널의 첫 명령
3. 새 워크트리의 브랜치
4. 폴더의 이름

제목을 바꾸려면 제목을 두 번 클릭하세요. 이때 사용자의 컴퓨터가 한 대 이상 온라인이어야 합니다. 탭을 열기 전에 다른 워크스페이스로 이동하면 LeapMux는 워크스페이스를 만들지 않습니다. 런처에 입력한 텍스트는 그대로 남습니다.

**Workspaces** 옆의 **`⋯`** 메뉴에는 다른 시작 방법도 있습니다.

- **저장소에서:** **New Workspace In** 아래에서 저장소를 선택하세요. 그러면 런처가 그 폴더와, 그 폴더에서 마지막으로 사용한 [Git 모드](/docs/workspace/worktrees-and-branches/#the-five-git-modes)를 선택한 상태로 시작합니다. 메뉴에는 열려 있는 탭에서 사용하는 저장소가 최대 8개까지 표시됩니다.
- **프로젝트 없이:** **New Scratch Agent** 또는 **New Scratch Terminal**을 선택하세요. 그러면 런처가 [스크래치 폴더](/docs/agents/start-an-agent/#work-without-a-project)를 사용합니다. **Workspaces** 옆에 있는 상자 아이콘 버튼은 **New Scratch Agent**와 같은 역할을 합니다. 사이드바가 넓으면 이 버튼에 **Scratch**가 표시됩니다.
- **일정이나 검사에 따라:** 자체 워크스페이스를 가진 [자동화](/docs/automations/)를 만들려면 **New Automation…**\ 를 선택하세요.

{{< screenshot src="workspace-section-menu" alt="Workspaces 섹션의 메뉴. New Workspace, New Scratch Agent, New Scratch Terminal, New Automation…, New Workspace In 아래의 저장소들, Filter Workspaces, Compact Indentation, 워크스페이스·체크아웃과 폴더·탭의 정렬 옵션, Collapse All, Expand All, Locate Active Tab, Memory…가 있습니다." caption="Workspaces 옆의 메뉴." >}}

## 사이드바에서 원하는 항목 찾기 {#find-your-way-in-the-sidebar}

사이드바에는 고정된 워크스페이스가 **Pinned** 아래에 먼저 나오고, 구분선 아래에 나머지 워크스페이스가 표시됩니다. 각 워크스페이스 아래에는 탭을 위치별로 묶어 표시합니다.

- **체크아웃**은 저장소의 작업 사본 하나입니다. 행에는 `payments-api · main`처럼 저장소와 브랜치가 표시됩니다.
- Git을 사용하지 않는 **폴더**에는 경로가 표시됩니다.
- **스크래치 폴더**에는 `Scratch`와 컴퓨터의 이름이 표시됩니다.
- **Viewers**에는 이미지처럼 어떤 폴더에도 속하지 않는 탭이 있습니다.

위치가 하나뿐인 워크스페이스도 많습니다. 이런 워크스페이스의 행에는 `Fix the login · fix-login`처럼 위치도 함께 표시되고, 바로 아래에 탭이 이어집니다. 위치가 제목과 같으면 한 번만 표시됩니다.

{{< screenshot src="sidebar-workspaces" alt="워크스페이스 세 개가 있는 왼쪽 사이드바. 그중 하나가 열려 있어 체크아웃 세 개와 각 체크아웃의 탭이 표시되고, 그 아래에 Archived 섹션, Worker 두 개, Usage 섹션이 있습니다." caption="각 워크스페이스의 탭은 사용하는 저장소와 브랜치 아래에 표시됩니다." >}}

체크 표시는 지금 보고 있는 탭을 나타냅니다. 워크스페이스 행 오른쪽의 배지에는 열려 있는 탭 수가 표시됩니다. **No tabs**는 워크스페이스에 고정된 체크아웃이나 폴더가 남아 있다는 뜻입니다. **Empty**는 열린 탭도 고정된 항목도 없다는 뜻입니다.

| 작업 | 방법 |
| --- | --- |
| 워크스페이스로 이동하기 | 제목을 클릭하세요 |
| 어느 워크스페이스의 탭으로든 이동하기 | 탭을 클릭하세요 |
| 워크스페이스나 탭을 이름으로 찾기 | `⇧⌘P` / `Ctrl+Shift+P`로 [명령 팔레트](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)를 여세요 |
| 현재 탭을 사이드바에 표시하기 | **Workspaces** 옆의 십자선 아이콘을 클릭하세요 |
| 탭 표시줄의 다른 탭을 사이드바에 표시하기 | 탭을 마우스 오른쪽 버튼으로 클릭하고 **Locate in Sidebar**를 선택하세요 |
| 워크스페이스 이름 바꾸기 | 제목을 두 번 클릭하세요 |
| 워크스페이스를 맨 위에 두기 | 워크스페이스의 메뉴에서 **Pin Workspace**를 선택하세요 |
| 행의 메뉴 열기 | **`⋯`**\ 를 클릭하거나 행을 마우스 오른쪽 버튼으로 클릭하세요 |
| 지금 필요 없는 워크스페이스 숨기기 | **Workspaces** 메뉴에서 **Filter Workspaces**를 선택하고 제목(**Group by Repository**가 켜져 있으면 저장소 이름)의 일부를 입력하세요 |
| 순서 바꾸기 | **Workspaces** 옆의 메뉴를 열고 **Sort By** 아래에서 단계를 선택하세요 |
| 제목이 표시되는 공간 넓히기 | **Workspaces** 메뉴에서 **Compact Indentation**을 선택하세요. 이 설정은 **Files**에도 적용됩니다. |
| 작업이 끝난 워크스페이스 정리하기 | [보관하거나 삭제하세요](/docs/workspace/archive-and-delete/) |

**Workspaces** 제목 아래의 목록에는 어느 워크스페이스에 있든 [확인이 필요한 탭](/docs/workspace/attention/)이 표시됩니다.

### 행 순서 정하기 {#arrange-the-rows}

**Workspaces**나 **Archived** 옆의 **`⋯`** 메뉴를 여세요. **Sort By** 아래에서 단계를 선택하세요. 각 단계는 처음에 **Manual**로 설정되어 있습니다.

| 단계 | 순서를 정할 수 있는 항목 | 다른 선택지 |
| --- | --- | --- |
| **Workspaces** | 같은 섹션과 그룹에 있는 워크스페이스. 고정된 워크스페이스가 먼저 표시됩니다. | **Name**, **Recently active**, **Created** |
| **Checkouts and Folders** | 같은 워크스페이스의 위치. 비어 있는 고정 위치도 포함됩니다. | **Checkouts first**, **Name**, **Worker** |
| **Tabs** | 같은 위치나 같은 상위 탭 아래의 탭. 고정한 탭이 먼저 표시됩니다. | **Title**, **Type**, **Created** |

예를 들어 **Tabs**에서는 **Title**을 선택하고 **Checkouts and Folders**는 **Manual**로 두세요. 그런 다음 폴더를 체크아웃 위로 드래그하세요. 그 폴더의 탭이 함께 옮겨지며 알파벳 순서가 유지됩니다. 탭이 놓인 타일과 폴더도 그대로 유지됩니다.

터치스크린에서는 행 오른쪽의 이동 손잡이를 드래그하세요. 스크롤하려면 레이블을 미세요. 키보드에서는 행에 포커스를 두고 `⌥↑` 또는 `⌥↓` / `Alt+↑` 또는 `Alt+↓`를 누르세요. 워크스페이스를 옮기려면 먼저 필터를 지우세요. 필터가 켜져 있어도 표시된 워크스페이스 안에서는 [탭의 순서를 바꿀](/docs/workspace/tabs/#move-a-tab) 수 있습니다.

위치의 순서를 직접 바꾸기 전까지는 LeapMux가 체크아웃을 폴더보다 먼저 표시합니다. 순서를 한 번 바꾼 뒤에는 새 위치가 맨 끝에 추가됩니다. 브랜치를 전환해도 체크아웃은 제자리에 남습니다. 고정하지 않은 위치는 그 안의 마지막 최상위 탭이 없어지면 사라집니다.

보관된 워크스페이스를 열어 둔 상태에서도 위치와 탭의 순서는 바꿀 수 있습니다. 하지만 탭의 상위 탭, 고정 상태, 타일, 워크스페이스는 바꿀 수 없습니다. 행의 순서를 바꾸어도 에이전트, 터미널, 자동화는 중지된 상태로 남습니다.

## 워크스페이스를 저장소별로 묶기 {#group-the-workspaces-by-repository}

같은 저장소의 워크스페이스를 모아서 보려면 **Workspaces** 옆의 **`⋯`** 메뉴를 열고, **Sort By** 아래에서 **Workspaces → Group by Repository**를 선택하세요.

{{< screenshot src="workspaces-by-repository" alt="저장소마다 그룹이 하나씩 있는 사이드바. 그 아래에 Several repositories 그룹과 No repository 그룹이 있습니다." caption="각 워크스페이스는 해당하는 저장소의 그룹에 표시됩니다." >}}

워크스페이스가 속하는 그룹은 탭에서 사용하는 폴더와 [고정된 폴더](#pin-a-repository-or-a-folder)에 따라 정해지므로, 워크스페이스를 다른 그룹으로 드래그할 수 없습니다. 저장소 그룹 뒤에는 세 가지 그룹이 더 있습니다.

- **Several repositories**에는 둘 이상의 저장소에 탭이나 고정된 폴더가 있는 워크스페이스가 표시됩니다.
- **No repository**에는 Git을 사용하지 않는 폴더의 워크스페이스가 표시됩니다.
- **Repository not known**은 컴퓨터가 오프라인이고, 이 브라우저가 그 컴퓨터의 폴더를 한 번도 본 적이 없을 때만 나타납니다.

그룹을 접으려면 그룹의 헤더를 클릭하세요. 고정된 워크스페이스는 그대로 **Pinned** 아래에 표시되며, 보관된 워크스페이스는 그룹으로 묶이지 않습니다. `leapmux workspace list --by-repository`를 실행하면 같은 그룹이 출력됩니다.

## 저장소나 폴더 고정하기 {#pin-a-repository-or-a-folder}

사이드바에는 탭에서 사용하는 체크아웃만 표시됩니다. 마지막 탭을 닫은 뒤에도 행을 유지하려면 체크아웃을 고정하세요.

1. 사이드바에서 체크아웃이나 폴더의 **`⋯`** 메뉴를 여세요.
2. **Pin Checkout** 또는 **Pin Folder**를 선택하세요. 행에 핀이 표시됩니다.

{{< screenshot src="checkout-pins" alt="사이드바에 고정된 체크아웃의 메뉴. New Tab Here, Inspect Changes, Unpin, 그리고 브랜치와 워크트리 명령이 있습니다." caption="고정된 체크아웃의 메뉴." >}}

고정된 체크아웃의 메뉴에는 다음 명령이 있습니다.

- **New Tab Here**는 이 위치에서 런처를 엽니다. 이 명령은 모든 행에 있습니다.
- **Inspect Changes**는 체크아웃에서 변경된 파일을 **Files** 섹션에 표시합니다. 열린 탭이 없어도 사용할 수 있습니다.
- **Unpin**은 고정을 해제합니다. 파일을 변경하거나 탭을 닫지는 않습니다.

고정된 체크아웃은 브랜치를 전환해도 고정된 상태로 남습니다. 고정한다고 해서 에이전트가 그 폴더에 접근할 수 있게 되지는 않습니다.

## 여러 기기에서 워크스페이스 사용하기 {#use-a-workspace-on-several-devices}

같은 계정으로 같은 Hub에 로그인한 모든 브라우저와 LeapMux Desktop에서 같은 워크스페이스가 표시됩니다. Hub는 수동 정렬 순서를 공유합니다. 각 기기에서는 그 기기의 세 가지 정렬 설정이 **Workspaces**와 **Archived**에 함께 적용됩니다. 다른 기기에서 바꾼 순서를 보려면 **Manual**을 다시 선택하세요.

| 모든 기기에서 같은 항목 | 기기마다 다른 항목 |
| --- | --- |
| 워크스페이스와 그 제목, 고정 항목 | 지금 보고 있는 워크스페이스, 타일, 탭 |
| 탭과 탭의 제목, 세 단계 모두의 수동 정렬 순서 | 입력했지만 보내지 않은 텍스트 |
| 타일과 그 크기, 플로팅 창 | [초안](/docs/workspace/open-a-tab/#drafts) |
| 에이전트, 터미널, 그리고 그 출력 | 사이드바의 세 가지 정렬 설정, 필터, 그룹 |
| [공유 메모리](/docs/workspace/shared-memory/) | 닫은 탭의 목록 |

사용자의 컴퓨터에 있는 워크스페이스를 휴대폰이나 다른 컴퓨터에서 열려면 [휴대폰이나 다른 컴퓨터에서 사용하기](/docs/machines/phone-and-other-devices/)를 참고하세요.

[턴 종료 알림음](/docs/workspace/attention/#hear-when-a-turn-ends)은 마지막으로 사용한 창에서만 납니다.

## 문제가 생기면 {#if-something-goes-wrong}

### 새 워크스페이스가 만들어졌는지 확인되지 않은 경우 {#leapmux-did-not-confirm-the-new-workspace}

LeapMux가 워크스페이스를 만드는 동안 Hub와의 연결이 끊어질 수 있습니다. 그러면 런처에 오류가 표시되고, 입력한 텍스트는 그대로 남습니다. 탭 열기를 다시 시도하세요. 워크스페이스가 이미 만들어져 있으면 LeapMux가 그 워크스페이스를 사용하므로, 하나 더 생기지 않습니다.

워크스페이스가 레이아웃 없이 열리면 **Retry Load**를 클릭하세요.

### 워크스페이스에 제목이 없는 경우 {#a-workspace-has-no-title}

제목은 사용자의 컴퓨터에 저장됩니다. 이미 제목을 불러온 브라우저는 오프라인에서도 그 제목을 계속 표시합니다. 그렇지 않고 온라인 상태인 컴퓨터가 없으면, 행에는 제목 대신 "2 agents, 1 terminal"처럼 워크스페이스에 있는 탭의 종류와 개수가 표시되며, 워크스페이스는 그대로 열 수 있습니다. 제목을 다시 보려면 컴퓨터를 한 대 켜세요.

### 고정한 위치에 경고가 표시되는 경우 {#a-pinned-location-shows-a-warning}

행에 마우스 포인터를 올려 저장된 경로와 이유를 확인하세요. 그런 다음 행의 메뉴를 사용하세요.

| 표시 | 의미 | 조치 |
| --- | --- | --- |
| **Missing** | 저장된 경로에 폴더가 없습니다. | 폴더를 원래 위치로 되돌리고 **Retry**를 선택하세요. |
| **Inaccessible** | LeapMux가 폴더를 읽을 수 없습니다. | 권한을 바로잡고 **Retry**를 선택하세요. |
| **Replaced** | 경로에 다른 폴더나 저장소가 있습니다. | 그 경로에서 탭을 열고, 새 행을 고정한 다음, 이전 행의 고정을 해제하세요. |

Worker가 오프라인이면 고정된 폴더나 체크아웃의 행 오른쪽에 **Offline**이 표시됩니다. 이때도 고정을 해제할 수 있습니다. 이 기기가 이미 그 위치를 식별한 상태라면, 알고 있는 다른 위치들 사이로 옮길 수 있습니다. **Pinned location**만 표시되는 고정 항목에는 이동 손잡이가 없습니다. 그 위치를 식별하거나 그곳에서 탭을 열려면 Worker를 시작하세요.

워크스페이스에 **Retry Pin Change** 버튼이 표시되면, 마지막 고정 또는 고정 해제가 Hub에 반영되었는지 확인되지 않은 것입니다. 버튼을 클릭해 다시 보내세요.

### 다른 기기에 변경 사항이 나타나지 않는 경우 {#a-second-device-does-not-show-a-change}

1. 두 기기가 같은 Hub와 같은 계정을 사용하는지 확인하세요.
2. 두 기기가 같은 워크스페이스를 표시하는지 확인하세요.
3. 이전 상태가 표시되는 기기에서 페이지를 새로고침하거나 LeapMux Desktop을 다시 시작하세요.

## 관련 문서 {#related}

- [탭](/docs/workspace/tabs/): 탭을 닫고, 다시 열고, 옮깁니다. 체크아웃을 별도의 워크스페이스로 옮길 수도 있습니다.
- [워크스페이스 보관 또는 삭제하기](/docs/workspace/archive-and-delete/): 지난 작업을 정리합니다.
- [워크트리와 브랜치](/docs/workspace/worktrees-and-branches/): 에이전트마다 저장소 사본을 따로 줍니다.
- [워크스페이스와 탭 명령](/docs/reference/commands/workspaces-and-tabs/): 스크립트에서 워크스페이스를 만들고, 목록을 보고, 보관합니다.
