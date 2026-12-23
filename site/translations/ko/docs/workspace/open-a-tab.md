---
title: "탭 열기"
description: "새 탭에서 에이전트, 터미널, 웹 페이지를 여는 방법을 설명합니다. launcher를 사용하고, 폴더를 선택하고, 탭을 상위 탭 아래로 묶고, 초안을 다시 찾습니다."
type: docs
weight: 2
source_blob: 940720a4d07d07cd7f8d2344e27a0c4c5205d058
---

새 에이전트, 터미널, 웹 페이지는 각각 별도의 탭에서 시작됩니다. 이 페이지에서는 탭을 여는 방법, 탭이 시작되는 폴더, 보조 탭을 상위 탭 아래에 두는 방법을 설명합니다.

열려 있는 탭을 닫거나, 다시 열거나, 옮기려면 [탭](/docs/workspace/tabs/)을 참고하세요.

## Launcher 사용하기 {#use-the-launcher}

1. tile의 탭 표시줄에서 **New Agent**, **New Terminal**, **New Browser** 중 하나를 클릭하세요. tile에 **launcher**가 열립니다. launcher는 탭을 시작하는 양식입니다.
2. 양식을 작성하세요.
3. 양식의 버튼(예: **Open Terminal**)을 클릭하세요. 양식이 있던 자리에 새 탭이 열립니다.

좁은 tile과 휴대폰에는 버튼 세 개 대신 **+** 버튼 하나가 있습니다. 이 버튼을 클릭하고 launcher에서 **Agent**, **Terminal**, **Browser** 중 하나를 선택하세요.

{{< screenshot src="tab-bar-more-menu" alt="+ 버튼 하나가 있는 좁은 tile. 열려 있는 메뉴에 에이전트 목록, 셸 세 개가 있는 터미널 목록, Browser, Reopen Closed Tab, Advanced 옵션 두 개가 있습니다." caption="+ 버튼이 있는 좁은 tile과, 열려 있는 화살표 메뉴." >}}

버튼 옆의 화살표를 클릭하면 메뉴가 열립니다. 여기에서 에이전트나 셸을 선택하면 현재 탭의 폴더에서 바로 시작됩니다.

에이전트의 단축키는 `⌘N` / `Ctrl+N`이고, 터미널의 단축키는 `⌘T` / `Ctrl+T`입니다. 대부분의 웹 브라우저는 [이 키를 브라우저 자체 기능에 사용하므로](/docs/preferences/keyboard-shortcuts/#keys-that-a-web-browser-keeps-for-itself), 웹 브라우저에서는 버튼을 사용하세요.

기존 탭과 설정이 같은 새 탭을 열려면, 그 탭을 마우스 오른쪽 버튼으로 클릭하고 **New Tab with Same Settings**를 선택하세요.

- 에이전트 탭의 경우 LeapMux가 같은 에이전트, 폴더, 모델, 추론 강도, 권한으로 새 대화를 시작합니다. 대화까지 유지하려면 [**Fork Agent…**](/docs/agents/restart-and-fork/)를 사용하세요.
- 터미널 탭의 경우 LeapMux가 같은 폴더에서 같은 셸을 시작합니다. 첫 명령을 다시 실행하지는 않습니다.

### 새 탭의 폴더 {#the-folder-of-a-new-tab}

탭을 여는 위치에 따라 탭의 컴퓨터와 폴더가 정해집니다.

| 탭을 여는 위치 | 시작되는 위치 |
| --- | --- |
| 탭 표시줄, 또는 `⌘N` / `Ctrl+N` 같은 단축키 | 그 tile에서 현재 탭의 폴더 |
| 탭의 메뉴 | 그 탭의 폴더 |
| 왼쪽 사이드바에 있는 checkout의 메뉴 | Checkout의 최상위 폴더 |
| 폴더의 메뉴 | 그 폴더 |
| 빈 tile, 또는 **Usage**처럼 폴더가 없는 탭 | 그 컴퓨터의 launcher에서 마지막으로 선택한 폴더 |

폴더의 메뉴에서 연 터미널은 그 폴더에서 셸을 시작하지만, 탭 자체의 폴더는 터미널을 연 원래 탭의 폴더로 유지됩니다. 따라서 이 터미널에서 **New Agent**를 사용하면 셸의 폴더가 아니라 탭의 폴더에서 시작됩니다.

launcher에 폴더가 표시되므로, 시작하기 전에 다른 폴더를 선택할 수 있습니다. 현재 탭이 worktree에 있으면, 새 탭은 **Use Current State** 모드로 같은 worktree에서 시작됩니다.

현재 탭의 폴더가 없어졌으면, launcher에는 그 컴퓨터에서 마지막으로 선택한 폴더가 표시됩니다. 컴퓨터가 오프라인이면, launcher는 온라인인 컴퓨터를 선택하고 그 컴퓨터에서 마지막으로 선택한 폴더를 표시합니다. 아직 폴더를 선택한 적이 없으면 홈 폴더가 표시됩니다.

LeapMux는 launcher에서 직접 선택한 폴더만 기억합니다. 다른 탭의 폴더에서 시작하는 탭은 이 기록을 바꾸지 않습니다.

## 하위 탭 열기 {#open-a-child-tab}

하위 탭은 사이드바에서 상위 탭 아래에 표시되는 탭입니다. 검토를 맡은 에이전트나 테스트 실행처럼, 긴 작업을 돕는 탭에 사용하세요. 하위 탭은 상위 탭과 다른 컴퓨터, 저장소, 브랜치를 사용할 수 있습니다.

1. 에이전트나 터미널의 탭을 마우스 오른쪽 버튼으로 클릭하세요. 터치스크린에서는 탭을 길게 누르세요.
2. **New Child Tab…**\ 을 선택하세요.
3. launcher에서 **Agent**, **Terminal**, **File** 중 하나를 선택하고 탭을 여세요.

열려 있는 탭의 그룹을 바꾸려면 같은 메뉴를 사용하세요.

- **Make Child Tab…**\ 은 탭을 상위 탭 아래에 넣습니다. 사이드바에서 탭을 에이전트나 터미널 위로 드래그해도 됩니다.
- **Change Tab Parent…**\ 는 다른 상위 탭을 선택합니다.
- **Move to Top Level**은 탭을 상위 탭에서 분리합니다.

에이전트와 터미널만 상위 탭이 될 수 있습니다. 하위 탭의 에이전트는 턴이 끝나도 알림음을 내지 않습니다. 하지만 요청과 오류는 [업데이트 목록](/docs/workspace/workspaces/#see-which-tabs-need-you)에 표시됩니다. 하위 탭만 다른 workspace로 옮기면 최상위 탭이 됩니다.

상위 탭을 닫으면 LeapMux가 모든 하위 탭도 닫습니다. 그 전에 **Close Tabs** 대화 상자에 하위 탭과 중지되는 작업이 표시됩니다. 하위 탭을 열어 두려면, 상위 탭을 닫기 전에 하위 탭을 최상위로 옮기세요.

## 초안 {#drafts}

초안은 아직 시작하지 않은 탭입니다. launcher에 내용을 입력한 뒤 다른 탭으로 이동하면, LeapMux가 탭 표시줄에 초안을 남겨 둡니다. 변경 사항이 있는 초안에는 점이 표시됩니다.

- 초안은 이 브라우저에 최대 30일 동안 남으며, 페이지를 새로 고쳐도 유지됩니다. 다른 기기에는 표시되지 않습니다.
- 초안에 첨부한 파일은 페이지를 새로 고치면 남지 않습니다.
- 에이전트에 보낼 내용을 입력한 뒤 터미널을 열면, LeapMux가 사용하지 않은 텍스트를 닫힌 초안으로 보관합니다. 메시지에서 **Restore**를 클릭하거나 [**Reopen Closed Tab**](/docs/workspace/tabs/#reopen-a-closed-tab)을 사용하세요.
- `Esc`를 누르면 초안이 닫힙니다. **Undo**와 **Reopen Closed Tab**으로 변경 사항이 있는 초안을 되찾을 수 있습니다.

편집한 초안이 있는 tile을 닫으면, LeapMux가 초안을 어떻게 할지 묻습니다. 초안을 유지하려면 **Move Drafts to Surviving Tile**을 선택하세요.

## 탭이 열렸는지 확인되지 않은 경우 {#if-leapmux-did-not-confirm-that-a-tab-opened}

탭이 열리는 동안 연결이 끊어질 수 있습니다. 그러면 탭이 보이지 않아도 에이전트나 셸이 실행 중일 수 있으므로, 하나 더 시작하지 마세요. launcher를 열고 **Pending launches**를 찾아 **Retry Same Launch**를 클릭하세요. LeapMux는 첫 실행의 결과만 확인하며, 메시지나 명령을 다시 보내지 않습니다.

## 관련 문서 {#related}

- [에이전트 시작하기](/docs/agents/start-an-agent/): 에이전트를 시작하는 launcher의 항목을 설명합니다.
- [탭](/docs/workspace/tabs/): 탭을 전환하고, 닫고, 다시 열고, 옮깁니다.
- [Workspace와 탭 명령](/docs/reference/commands/workspaces-and-tabs/): 스크립트에서 탭을 엽니다.
