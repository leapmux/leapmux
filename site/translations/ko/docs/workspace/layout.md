---
title: "Tile과 플로팅 창"
description: "에이전트, diff, 터미널을 나란히 놓습니다. tile을 나누고, 그리드를 만들고, 탭을 다른 탭 위에 띄우고, 사이드바를 숨기는 방법을 설명합니다."
type: docs
weight: 4
source_blob: 48444649fb6dd794c9eb95fa7185fb251807c59f
---

tile은 창의 한 구역으로, 자체 탭 표시줄이 있으며 한 번에 탭 하나를 보여 줍니다. 이 페이지에서는 여러 탭을 함께 볼 수 있도록 창을 여러 tile로 나누는 방법과, 탭을 tile 위에 띄우는 방법을 설명합니다.

LeapMux는 workspace마다 레이아웃을 기억합니다. [모든 기기](/docs/workspace/workspaces/#use-a-workspace-on-several-devices)에서 같은 레이아웃이 표시되지만, 휴대폰에서는 한 번에 tile 하나만 표시됩니다.

{{< screenshot src="tabs-tiling-layout" alt="tile이 세 개인 workspace. 왼쪽에 코딩 에이전트, 오른쪽 위에 파일 diff, 오른쪽 아래에 터미널이 있습니다." caption="세 tile에 놓인 에이전트, 에이전트가 바꾼 내용의 diff, 터미널." >}}

## 탭 두 개를 나란히 놓기 {#put-two-tabs-side-by-side}

1. 탭 표시줄의 오른쪽 끝에서 **Split Vertically**를 클릭하세요. 오른쪽에 "No tabs in this tile."이라는 문구와 함께 새 tile이 열립니다.
2. 새 tile의 탭 표시줄로 탭을 드래그하세요. 그 자리에 새 탭을 열려면 드래그하는 대신 tile을 클릭하세요. 그러면 탭을 여는 양식인 launcher가 표시됩니다.

분할 버튼의 이름은 tile을 나누는 선의 방향을 나타냅니다.

| 버튼 | 결과 | 단축키 |
| --- | --- | --- |
| **Split Vertically** | Tile 두 개가 좌우로 놓입니다 | `⇧⌘\` / `Ctrl+Shift+\` |
| **Split Horizontally** | Tile 두 개가 위아래로 놓입니다 | `⌘\` / `Ctrl+\` |

기존 tile의 탭은 왼쪽 또는 위쪽 tile에 남습니다. 나눈 tile을 다시 나눌 수 있으며, 최대 세 단계까지 가능합니다. 세 단계까지 나눈 tile에는 분할 버튼이 없습니다. 플로팅 창에는 이 제한이 없습니다.

{{< video-clip src="tiling-floating-layout" alt="tile을 좌우로 나눈 다음 위아래로 나누고, 파일 탭을 새 tile로 드래그하고, 에이전트 탭을 플로팅 창으로 꺼내고, 그 창을 오른쪽 아래로 옮겨 반투명하게 만들고, 드래그해서 탭을 다시 넣고, Quake 터미널에서 테스트를 실행하는 과정을 보여 주는 영상" caption="tile을 나누고, 탭을 그 안으로 옮기고, 에이전트를 그 위에 띄웁니다." >}}

너비가 172픽셀 미만인 tile에는 다른 버튼 대신 **`…`** 버튼 하나만 있습니다. 이 버튼의 메뉴에서 새 탭을 열고, tile을 나누거나 닫을 수 있으며, **Make a 2×2 Grid**도 여기에 있습니다. 이 메뉴에는 탭을 플로팅 창으로 꺼내는 명령이 없습니다. 탭을 꺼내려면 `⇧⌘O` / `Ctrl+Shift+O`를 누르세요.

## Tile의 크기 바꾸기 {#change-the-size-of-a-tile}

두 tile 사이의 선을 드래그하세요. tile은 이웃한 tile과 나누어 쓰는 공간의 5% 이상을 항상 유지합니다.

## 그리드 만들기 {#make-a-grid}

그리드는 tile을 한 번에 행과 열로 나눕니다.

1. 탭 표시줄의 오른쪽 끝에서 **Make Grid**를 클릭하세요.
2. 원하는 크기에 해당하는 칸을 클릭하세요(예: 2 × 2). 더 큰 그리드가 필요하면 행과 열의 수를 각각 최대 20까지 입력하고 **Create**를 클릭하세요.

{{< screenshot src="tile-grid-popover" alt="6 × 9칸 중 3 × 4칸이 선택된 그리드 선택기. 행과 열 입력란 두 개와 Create 버튼이 있습니다." caption="마우스로 크기를 선택하거나 행과 열의 수를 입력하세요." >}}

기존 tile의 탭은 왼쪽 위 칸으로 옮겨집니다. 다른 칸은 비어 있습니다.

## Tile 닫기 {#close-a-tile}

1. 탭 표시줄의 오른쪽 끝에서 **Close Tile**을 클릭하세요. 그리드에는 오른쪽 위 칸에 **Close Grid** 버튼이 하나 있습니다. 이 버튼은 그리드 전체를 닫습니다.
2. tile에 탭이 있으면 **Close Tabs** 대화 상자가 열립니다. 탭을 어떻게 할지 선택하세요.
   - **Move Tabs**는 탭을 유지합니다. 탭은 옆에 있는 tile이나, 그리드를 대신하는 tile 하나로 옮겨집니다.
   - **Close N Tabs**는 탭을 닫습니다. 그 탭의 에이전트와 셸도 중지됩니다.

workspace의 마지막 tile은 닫을 수 없습니다.

## 탭을 tile 위에 띄우기 {#float-a-tab-above-the-tiles}

플로팅 창은 LeapMux 창 안에서 탭을 tile 위에 표시합니다.

{{< screenshot src="floating-window" alt="tile이 세 개인 workspace의 오른쪽 아래에 투명한 플로팅 터미널 창이 떠 있는 화면" caption="tile 위에 떠 있는 터미널. 뒤에 있는 텍스트를 읽을 수 있습니다." >}}

1. 탭을 선택하세요.
2. 탭 표시줄의 오른쪽 끝에서 **Pop Out to Floating Window**를 클릭하거나 `⇧⌘O` / `Ctrl+Shift+O`를 누르세요.

탭을 되돌리려면 **Pop In to Main Window**를 클릭하거나, 플로팅 창에 포커스가 있을 때 같은 키를 다시 누르세요.

| 작업 | 방법 |
| --- | --- |
| 창 옮기기 | 제목 표시줄을 드래그하세요. 가까운 테두리에 창이 맞춰집니다. |
| 크기 바꾸기 | 가장자리나 모서리를 드래그하세요 |
| 투명하게 만들기 | 제목 표시줄 위에서 마우스 휠을 돌리세요. 불투명도를 20%까지 낮출 수 있습니다. |
| 창 하나에 여러 탭 표시하기 | 창의 탭 표시줄로 탭을 드래그하거나 창을 나누세요 |
| 닫기 | 제목 표시줄에서 **×**\ 를 클릭하세요. 탭이 있으면 **Move Tabs**와 **Close N Tabs** 중에서 선택합니다. |

플로팅 창에서 마지막 탭을 밖으로 옮기면 창이 닫힙니다.

## 작은 tile에서 launcher 사용하기 {#use-the-launcher-in-a-small-tile}

빈 tile을 클릭하면 launcher가 표시됩니다. 작은 tile에는 양식이 들어갈 공간이 없으므로 **Agent**, **Terminal**, **Browser** 버튼만 표시됩니다. 아주 작은 tile이나 이미 양식을 작성하기 시작한 tile에는 **New Tab** 또는 **Resume Draft** 버튼 하나만 표시됩니다. 버튼을 클릭하면 LeapMux가 모든 tile 위에 양식을 엽니다. tile로 돌아가려면 `Esc`를 누르거나 **Exit Full View**를 클릭하세요.

어떤 tile에서든 큰 양식을 쓰려면 `⇧⌘F` / `Ctrl+Shift+F`를 누르세요.

## 사이드바 표시하거나 숨기기 {#show-or-hide-the-sidebars}

왼쪽 사이드바에는 workspace와 Worker가 있습니다. 오른쪽 사이드바에는 현재 탭의 파일, artifact, 백그라운드 작업이 있습니다.

- **숨기거나 표시하기:** 왼쪽 사이드바는 `⇧⌘[` / `Ctrl+Shift+[`, 오른쪽 사이드바는 `⇧⌘]` / `Ctrl+Shift+]`를 누르세요. 제목 표시줄에 있는 사이드바 버튼 두 개도 같은 기능을 합니다.
- **너비 바꾸기:** 사이드바의 테두리를 드래그하세요.

사이드바가 창의 절반보다 넓은 공간을 차지하게 되는 경우에도 LeapMux가 사이드바를 숨깁니다. 창이 충분히 넓어지면 다시 나타납니다.

## 휴대폰의 레이아웃 {#layout-on-a-phone}

너비가 768픽셀 미만인 창에는 한 번에 tile 하나만 표시됩니다. 분할, 그리드, 플로팅 창은 없습니다. workspace의 레이아웃은 바뀌지 않으므로, 더 큰 창에서는 여전히 모든 tile이 표시됩니다.

왼쪽 사이드바를 열려면 오른쪽으로 밀고, 오른쪽 사이드바를 열려면 왼쪽으로 미세요. [휴대폰이나 다른 컴퓨터에서 사용하기](/docs/machines/phone-and-other-devices/)를 참고하세요.

{{< video-clip src="phone-agent" alt="휴대폰 브라우저에서 LeapMux를 사용하는 영상. 에이전트가 어떤 jitter 전략을 쓸지 묻고, 사용자가 두 번 눌러 답하고, 에이전트가 코드를 수정하고 모듈을 빌드한 다음 백오프 다이어그램으로 답변을 마칩니다." caption="휴대폰에서 두 번만 누르면 에이전트에 답할 수 있습니다." >}}

## 관련 문서 {#related}

- [탭](/docs/workspace/tabs/): 탭을 옮기고, 닫고, 다시 엽니다.
- [터미널](/docs/workspace/terminals/#quake-terminal): 키 하나로 tile 위에 셸을 표시합니다.
- [레이아웃 명령](/docs/reference/commands/layout-and-windows/): 스크립트에서 tile을 나누고 창을 옮깁니다.
