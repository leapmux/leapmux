---
title: "탭"
description: "workspace의 탭을 전환하고, 이름을 바꾸고, 닫고, 다시 열고, 옮기는 방법과 사라진 탭을 찾는 방법을 설명합니다."
type: docs
weight: 3
source_blob: 2a65d5e6044ef1cc66edac578fe6a5b3e0d686c4
---

탭에는 에이전트, 터미널, 웹 페이지, 파일 중 하나가 들어 있습니다. 이 페이지에서는 workspace의 탭을 전환하는 방법과, 탭을 닫고, 다시 열고, 옮기는 방법을 설명합니다. 새 탭을 시작하려면 [탭 열기](/docs/workspace/open-a-tab/)를 참고하세요.

탭은 tile 안에 있습니다. tile은 창의 직사각형 구역으로, 자체 탭 표시줄이 있으며 한 번에 탭 하나를 보여 줍니다. 여러 탭을 함께 보려면 [tile을 나누세요](/docs/workspace/layout/).

## 탭의 유형 {#types-of-tabs}

| 유형 | 표시하는 내용 |
| --- | --- |
| 에이전트 | [코딩 에이전트와의 대화](/docs/agents/chat/) |
| 터미널 | [셸](/docs/workspace/terminals/) |
| 브라우저 | [사용자와 에이전트가 함께 쓰는, 실제로 작동하는 웹 페이지](/docs/workspace/browser/) |
| 파일 | [파일 또는 그 파일의 Git diff(읽기 전용)](/docs/workspace/files-and-diffs/) |
| 이미지 | 에이전트의 답변에 있는 이미지 |
| Artifact | [보고서, 다이어그램, 파일의 한 버전](/docs/workspace/artifacts/) |
| Artifacts Library | [모든 artifact](/docs/workspace/artifacts/) |
| Usage | [토큰, 비용, 한도](/docs/agents/usage/). workspace마다 하나만 있을 수 있습니다. |

## 탭 전환하기 {#switch-between-tabs}

- **같은 tile에서:** 탭을 클릭하세요. `⌘[`와 `⌘]` / `Ctrl+[`와 `Ctrl+]` 키로 이전 탭과 다음 탭으로 이동합니다.
- **다른 tile이나 workspace로:** 왼쪽 사이드바에서 탭을 클릭하세요.
- **휴대폰에서:** 위쪽에 있는 현재 탭의 이름을 누르면 이 tile의 탭이 표시됩니다. 다른 tile의 탭으로 이동하려면 왼쪽 사이드바를 여세요.

탭이 많아 탭 표시줄에 다 들어가지 않으면 마우스 휠로 스크롤하세요.

탭의 점은 아직 보지 않은 내용이 있음을 나타냅니다. 탭을 열면 점이 사라집니다. 스크립트나 에이전트가 짧은 상태 문구와 진행률을 탭에 표시할 수도 있습니다([탭 안에서 쓰는 명령](/docs/cli/inside-a-tab/) 참고).

## 탭 이름 바꾸기 {#rename-a-tab}

에이전트나 터미널 탭을 두 번 클릭하고, 이름을 입력한 다음 `Enter`를 누르세요. 다른 탭의 이름은 표시하는 내용에 따라 정해지므로 바꿀 수 없습니다.

새 에이전트 탭에는 `Agent Gabe`처럼 자동으로 만든 이름이 붙습니다. 에이전트가 계획을 저장하면 탭 이름이 그 계획의 제목으로 바뀝니다. 사용자가 직접 입력한 이름은 LeapMux가 절대 바꾸지 않습니다.

## 탭 닫기 {#close-a-tab}

탭의 **×**\ 를 클릭하거나, 마우스 가운데 버튼으로 탭을 클릭하세요. `⌘W` / `Ctrl+W`를 눌러도 되지만, 웹 브라우저에서는 이 키가 브라우저의 페이지를 닫을 수 있습니다.

탭을 닫으면 그 탭의 에이전트나 셸이 중지됩니다. 파일은 디스크에 남습니다.

다음과 같은 경우에는 LeapMux가 먼저 확인을 요청합니다.

| 대화 상자 | 열리는 경우 |
| --- | --- |
| **Close Tab** | 에이전트가 아직 작업 중이거나, 터미널에서 아직 프로그램이 실행 중입니다. |
| **Close Last Tab** | Worktree의 마지막 탭이거나, 잃을 수 있는 작업이 있는 브랜치의 마지막 탭입니다. [Checkout의 마지막 탭 닫기](/docs/workspace/close-and-delete-worktrees/#close-the-last-tab-of-a-checkout)를 참고하세요. |
| **Close Tabs** | 탭에 [하위 탭](/docs/workspace/open-a-tab/#open-a-child-tab)이 있거나, 탭이 있는 tile을 닫을 때입니다. |

{{< screenshot src="busy-tab-close-dialog" alt="This agent is still working. Closing the tab stops it.라는 문구와 Cancel, Close Anyway 버튼이 있는 Close Tab 대화 상자" caption="LeapMux는 작업 중인 에이전트를 중지하기 전에 확인을 요청합니다." >}}

처음 두 대화 상자에서는 실수로 탭을 닫지 않도록 **Close Anyway**를 한 번 더 클릭해야 합니다.

보관된 workspace의 탭은 닫을 수 없습니다. 먼저 workspace의 보관을 해제하세요.

## 닫은 탭 다시 열기 {#reopen-a-closed-tab}

마지막으로 닫은 탭을 다시 열려면 다음 방법 중 하나를 사용하세요.

- 탭 표시줄의 화살표 메뉴를 열고 **Reopen Closed Tab**을 선택하세요.
- 탭을 마우스 오른쪽 버튼으로 클릭하고 **Reopen Closed Tab**을 선택하세요.
- `⇧⌘T` / `Ctrl+Shift+T`를 누르세요. 웹 브라우저는 이 키를 자체 기능에 사용하므로, 웹 브라우저에서는 메뉴를 사용하세요.
- 탭을 닫은 뒤 5초 동안 표시되는 메시지에서 **Undo**를 클릭하세요. 이 메시지는 LeapMux가 대화 상자 없이 탭을 닫은 경우에만 표시됩니다.

같은 방법을 다시 사용하면 그 전에 닫은 탭이 열립니다. 목록은 브라우저마다 따로 있으며, workspace마다 최근에 닫은 탭 20개를 최대 30일 동안 보관합니다.

| 닫은 탭 | 다시 열리는 내용 |
| --- | --- |
| 에이전트 | 같은 폴더의 대화 |
| 대화가 없는 에이전트 | 같은 설정의 초안 |
| 터미널 | 같은 폴더의 새 셸. 이전 출력은 없습니다 |
| 브라우저 | 같은 주소 |
| 파일, 이미지, artifact | 같은 보기 |
| 하위 탭이 있는 상위 탭 | 같은 그룹으로 묶인 모든 탭 |

컴퓨터가 오프라인인 동안에는 그 컴퓨터의 탭을 다시 열 수 없습니다. 탭과 함께 worktree를 삭제한 경우, 그 탭은 목록에 없습니다.

## 탭 옮기기 {#move-a-tab}

다음 위치 중 하나로 탭을 드래그하세요.

- **같은 tile의 다른 탭:** 순서가 바뀝니다.
- **다른 tile의 탭 표시줄:** 그 tile로 옮겨집니다.
- **왼쪽 사이드바의 workspace:** 그 workspace로 옮겨집니다.

tile의 가운데나 가장자리에는 탭을 놓을 수 없습니다. 탭을 다른 탭 옆에 두려면 먼저 tile을 나누세요.

## 문제가 생기면 {#if-something-goes-wrong}

### 탭이 사라진 경우 {#a-tab-is-gone}

다음 원인을 순서대로 확인하세요.

1. **탭이 다른 workspace에 있습니다.** 왼쪽 사이드바에서 다른 workspace 아래를 찾아보세요.
2. **탭이 다른 tile이나 플로팅 창에 있습니다.** 사이드바에서 탭의 행을 클릭하면 그 탭으로 이동합니다.
3. **탭을 닫았습니다.** 탭을 닫은 기기에서 **Reopen Closed Tab**을 선택하세요. 에이전트나 스크립트가 닫은 탭은 목록에 없습니다. 같은 폴더에서 새 에이전트를 시작하고 [세션을 재개](/docs/agents/restart-and-fork/)하세요.
4. **workspace가 보관되었습니다.** **Archived** 섹션에서 workspace를 찾아 보관을 해제하세요.

### 탭의 컴퓨터가 오프라인인 경우 {#the-machine-of-a-tab-is-offline}

탭을 닫을 수 있습니다. 이때 LeapMux는 에이전트나 파일을 확인할 수 없으므로 아무것도 묻지 않습니다. 에이전트나 셸은 컴퓨터가 다시 연결될 때 중지됩니다.

## 관련 문서 {#related}

- [Tile과 플로팅 창](/docs/workspace/layout/): 여러 탭을 동시에 표시합니다.
- [탭 열기](/docs/workspace/open-a-tab/): launcher, 새 탭의 폴더, 하위 탭, 초안을 설명합니다.
- [Workspace와 탭 명령](/docs/reference/commands/workspaces-and-tabs/): 스크립트에서 탭을 옮기고 닫습니다.
