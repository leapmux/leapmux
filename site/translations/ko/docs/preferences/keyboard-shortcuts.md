---
title: "키보드 단축키"
description: "macOS, Windows, Linux의 LeapMux 단축키, 웹 브라우저가 가로채는 키, 메시지를 보내는 키, 단축키를 바꾸는 방법을 설명합니다."
type: docs
weight: 2
llms_full: false
source_blob: 6af37bc80679d85141ba7e480330f8ec51f7787f
---

이 페이지에서는 LeapMux의 키보드 단축키와 이를 바꾸는 방법을 설명합니다. LeapMux의 버튼과 메뉴 항목에도 현재 단축키가 표시됩니다.

## 먼저 익힐 단축키 {#learn-these-first}

| 하려는 일 | macOS | Windows / Linux |
| --- | --- | --- |
| 새 에이전트 열기 | `⌘N` | `Ctrl+N` |
| 새 터미널 열기 | `⌘T` | `Ctrl+T` |
| 어느 탭에서든 바로 쓸 수 있는 셸 열기 또는 닫기 | ``⌃` `` | ``Ctrl+` `` |
| 응답이 필요한 다음 탭으로 이동하기 | `⌘J` | `Ctrl+J` |
| 탭, 파일, 명령 검색하기 | `⌘K` | `Ctrl+K` |
| 메시지 보내기(에이전트가 작업하는 동안에도 가능) | `⌘Enter` | `Ctrl+Enter` |
| 타일을 두 열로 나누기 | `⇧⌘\` | `Ctrl+Shift+\` |

macOS에서 `⌘`는 Command, `⇧`는 Shift, `⌥`은 Option, `⌃`은 Control입니다.

## 웹 브라우저가 가로채는 키 {#keys-that-a-web-browser-keeps-for-itself}

웹 브라우저에서 LeapMux를 사용하면, 일부 키는 브라우저가 직접 처리하고 LeapMux에 전달하지 않습니다. 정확히 어떤 키인지는 브라우저에 따라 다릅니다. Chrome과 Edge는 다음 키를 모두 가로챕니다.

| 키 | 브라우저의 동작 | LeapMux에서 대신 사용할 것 |
| --- | --- | --- |
| `⌘N` / `Ctrl+N` | 브라우저 창을 엽니다. | 탭 표시줄의 **New Agent** 버튼 |
| `⌘T` / `Ctrl+T` | 브라우저 탭을 엽니다. | 탭 표시줄의 **New Terminal** 버튼 |
| `⌘W` / `Ctrl+W` | LeapMux가 열린 브라우저 탭을 닫습니다. | LeapMux 탭의 **×** |
| `⇧⌘T` / `Ctrl+Shift+T` | 닫은 브라우저 탭을 다시 엽니다. | 탭을 마우스 오른쪽 버튼으로 클릭하면 나오는 메뉴의 **Reopen Closed Tab** |
| `⇧⌘N` / `Ctrl+Shift+N` | 시크릿 창을 엽니다. | 탭을 마우스 오른쪽 버튼으로 클릭하면 나오는 메뉴의 **Reopen Closed Tab** |
| `Ctrl+PageUp`, `Ctrl+PageDown`(Windows와 Linux) | 브라우저 탭을 전환합니다. | `Ctrl+Shift+[`, `Ctrl+Shift+]` |

모든 단축키를 사용하려면 다음 방법 중 하나를 선택하세요.

- LeapMux Desktop을 사용하세요.
- Chrome이나 Edge에서는 브라우저의 메뉴에서 LeapMux를 앱으로 설치하세요. 설치한 앱의 창에서는 브라우저가 이 키를 LeapMux에 전달합니다.
- [명령에 다른 키를 지정하세요](#change-a-shortcut).

## 명령 팔레트로 무엇이든 찾기 {#find-anything-with-the-command-palette}

명령 팔레트는 열 수 있는 모든 것을 한곳에서 찾는 검색란입니다. `⌘K` / `Ctrl+K`를 누르거나, `Shift`를 빠르게 두 번 누르세요. 터미널이나 브라우저 탭에 포커스가 있어도 명령 팔레트 단축키가 우선합니다. 터미널에서도 Shift 키를 두 번 눌러 명령 팔레트를 열 수 있습니다.

몇 글자를 입력하고, `↑`와 `↓`로 항목을 선택한 다음, `Enter`를 누르세요. 명령 팔레트는 다음 항목을 검색합니다.

- 모든 워크스페이스에서 응답을 기다리는 승인 요청과 질문. 항목을 선택하면 탭이 열리고 요청이 표시됩니다. 항목을 선택하는 것만으로 응답이 전송되는 경우는 없습니다.
- 최근 탐색 기록. 응답을 기다리는 요청 바로 아래에 표시됩니다.
- 워크스페이스와 열려 있는 탭. 열 번째 이후의 탭도 찾을 수 있습니다.
- 활성 브랜치에서 변경된 파일
- [공유 메모리](/docs/workspace/shared-memory/)의 항목. 단어를 하나 이상 입력해야 검색됩니다.
- 대상 에이전트의 스킬과 명령
- 대상 에이전트나 초안의 [설정](/docs/agents/chat/#change-the-settings-during-a-session). 글자를 하나 이상 입력해야 검색됩니다. `opus`나 `xhigh`를 입력하면 옵션 자체를 찾습니다. `model`을 입력하면 모델 목록을 여는 **Switch Model…** 항목을 찾습니다. 이 목록에서 검색으로 돌아가려면 `Esc`를 누르세요.
- LeapMux의 명령. 항목에는 명령의 단축키도 표시됩니다.

목록을 좁히려면 접두사로 검색을 시작하세요.

- `/`는 대상 에이전트의 스킬, 명령, 설정만 검색합니다. 다른 대상 에이전트나 초안을 선택하려면 **Change…**\ 를 클릭하세요. `Enter`를 눌러 컴포저에 스킬을 준비하거나, `⌘Enter` / `Ctrl+Enter`를 누르거나 **Run**을 클릭해 바로 실행하거나 대기열에 넣으세요. 활성 에이전트가 유휴 상태이고 컴포저가 비어 있으면 `/compact`나 `/clear` 같은 기본 제공 명령은 `Enter`를 누를 때 바로 실행됩니다.
- `>`는 LeapMux의 명령과 대상 에이전트의 설정만 검색합니다.
- `@`는 워크스페이스, 탭, 공유 메모리, 브랜치에서 변경된 파일만 검색합니다.

다른 도구가 `Shift`를 두 번 누르는 동작을 사용한다면, **Preferences → Keyboard Shortcuts**를 열고 **Open the command palette with Shift Shift**를 끄세요. 이 설정은 지금 사용하는 기기에만 적용됩니다.

## 메시지 보내기 {#send-a-message}

컴포저는 채팅 아래에 있는 메시지 입력란입니다. 기본 설정에서는 다음 키를 사용합니다.

| 키 | 하는 일 |
| --- | --- |
| `⌘Enter` / `Ctrl+Enter` | 메시지를 보냅니다. 에이전트가 작업하는 동안에는 메시지가 진행 중인 턴에 들어갑니다. |
| `⌥⌘Enter` / `Ctrl+Alt+Enter` | 메시지를 대기열에 넣습니다. 에이전트는 진행 중인 턴이 끝난 뒤 메시지를 읽습니다. |
| `Enter` | 줄을 바꿉니다. |

컴포저의 **+** 메뉴에 있는 스위치 두 개로 이 키를 바꿀 수 있습니다. 첫 번째 스위치는 macOS에서는 **Send with ⌘⏎**, Windows와 Linux에서는 **Send with Ctrl+⏎**\ 입니다. 두 번째 스위치는 **Send and Steer**이며, 주 전송 키가 메시지를 진행 중인 턴에 보낼지 결정합니다.

| Send with ⌘⏎ | Send and Steer | 진행 중인 턴으로 | 대기열로 | 줄 바꿈 |
| --- | --- | --- | --- | --- |
| 켜짐 | 켜짐 | `⌘Enter` / `Ctrl+Enter` | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `Enter` |
| 켜짐 | 꺼짐 | `⌥⌘Enter` / `Ctrl+Alt+Enter` | `⌘Enter` / `Ctrl+Enter` | `Enter` |
| 꺼짐 | 켜짐 | `Enter` | `⌥Enter` / `Alt+Enter` | `Shift+Enter` |
| 꺼짐 | 꺼짐 | `⌥Enter` / `Alt+Enter` | `Enter` | `Shift+Enter` |

**Send** 버튼은 주 전송 키와 같은 역할을 합니다.

에이전트가 턴 중에 메시지를 읽을 수 없는 경우도 있습니다. **Send and Steer**가 켜져 있으면 이때 메시지가 대기열에서 기다립니다. 꺼져 있으면 `⌥` / `Alt`를 함께 누르는 키가 [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer)와 같은 역할을 하며, 에이전트는 바로 다음에 그 메시지를 읽습니다.

### 대기 중인 메시지 바로 보내기 {#send-a-waiting-message-now}

컴포저가 비어 있는 동안 `⌘Enter` / `Ctrl+Enter`는 대기열에 적용됩니다. 이 키는 일시 정지된 대기열을 재개합니다. 또한 에이전트가 지금 받을 수 있는 첫 번째 메시지를 진행 중인 턴에 넣습니다. 그 메시지에 **Steer**가 아니라 [**Preempt**](/docs/agents/input-queue/#the-message-shows-preempt-and-not-steer)가 표시되면, 이 키는 그 버튼과 같은 역할을 합니다.

에이전트에 다시 로그인할 때까지 대기열이 기다리고 있으면, 같은 키가 **Recover Login** 대화 상자를 엽니다. 이 키는 대화 상자를 열기만 하며, 그 안의 내용을 승인하지는 않습니다.

## 모든 기본 단축키 {#all-default-shortcuts}

**Preferences → Keyboard Shortcuts**에 나오는 동작은 아래에서도 그곳에 표시되는 이름으로 적었습니다. "Unbound"는 키를 지정하기 전까지 그 동작에 키가 없다는 뜻입니다.

{{< table-filter placeholder="동작, 키 또는 섹션으로 단축키 필터링..." class="lm-table-filter--shortcuts" >}}

### 앱과 워크스페이스 {#app-and-workspaces}

| 동작 | macOS | Windows / Linux | 참고 |
| --- | --- | --- | --- |
| Open Preferences | `⌘,` | `Ctrl+,` | |
| Open Usage | `⌘U` | `Ctrl+U` | Windows와 Linux에서 터미널에 포커스가 있으면 터미널이 이 키를 대신 받습니다. |
| Command Palette | `⌘K` | `Ctrl+K` | [탭, 파일, 명령을 검색합니다](#find-anything-with-the-command-palette). `Shift`를 두 번 눌러도 됩니다. |
| Search Everywhere… | `⇧⌘F` | `Ctrl+Shift+F` | [전체 검색](/docs/workspace/search/)을 엽니다. Windows와 Linux에서 터미널에 포커스가 있으면 터미널이 `Ctrl+Shift+F`를 터미널 찾기에 대신 사용합니다. 더 큰 보기를 열 수 있는 런처에서는 이 키로 전체 보기를 전환합니다. |
| Find in Active Pane | `⌘F` | `Ctrl+F` | 활성 채팅, 파일, 아티팩트, 또는 터미널에서 [찾기 표시줄](/docs/workspace/search/#find-inside-one-tab)을 엽니다. Windows와 Linux에서 터미널에 포커스가 있으면 터미널이 `Ctrl+F`를 대신 받습니다. |
| Next Search Result | `F4` | `F4` | 전체 검색의 다음 결과로 이동합니다. |
| Previous Search Result | `⇧F4` | `Shift+F4` | 전체 검색의 이전 결과로 이동합니다. |
| New Workspace | `⌥⌘N` | `Ctrl+Alt+N` | 런처를 엽니다. 첫 탭을 열면 워크스페이스가 만들어집니다. |
| New Scratch Agent | Unbound | Unbound | [스크래치 폴더](/docs/agents/start-an-agent/#work-without-a-project)가 선택된 상태로 런처를 엽니다. |
| New Scratch Terminal | Unbound | Unbound | 같은 방식으로 터미널용 런처를 엽니다. |
| New Automation… | Unbound | Unbound | 새 [자동화](/docs/automations/)를 만드는 양식을 엽니다. |
| Open Side Chats | Unbound | Unbound | 내 [사이드 채팅](/docs/agents/side-chats/#find-a-side-chat-again) 목록을 엽니다. |
| Open Memory | Unbound | Unbound | [공유 메모리](/docs/workspace/shared-memory/)를 엽니다. |
| 메뉴, 검색, 대화 상자 닫기 | `Esc` | `Esc` | 한 번에 하나씩 닫습니다. 이 키는 바꿀 수 없습니다. |

### 탭 {#tabs}

| 동작 | macOS | Windows / Linux | 참고 |
| --- | --- | --- | --- |
| New Agent | `⌘N` | `Ctrl+N` | [현재 탭의 폴더](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)가 선택된 상태로 런처를 엽니다. |
| New Terminal | `⌘T` | `Ctrl+T` | 같은 방식으로 터미널용 런처를 엽니다. |
| Configure Browser Tab | `⇧⌘B` | `Ctrl+Shift+B` | 새 브라우저 탭을 여는 양식을 엽니다. |
| Configure Computer Tab | `⇧⌘U` | `Ctrl+Shift+U` | 새 [컴퓨터 탭](/docs/workspace/computer/)을 여는 양식을 엽니다. |
| Close Active Tab | `⌘W` | `Ctrl+W` | |
| Reopen Closed Tab | `⇧⌘T` 또는 `⇧⌘N` | `Ctrl+Shift+T` 또는 `Ctrl+Shift+N` | |
| Switch to Tab 1 to 9 | `⌘1`부터 `⌘9`까지 | `Ctrl+1`부터 `Ctrl+9`까지 또는 `Alt+1`부터 `Alt+9`까지 | 포커스가 있는 타일에 표시된 순서대로 탭을 세며, 초안도 포함됩니다. 숫자 키패드의 숫자는 작동하지 않습니다. |
| Previous Tab | `⇧⌘[` 또는 `⌘PageUp` | `Ctrl+Shift+[` 또는 `Ctrl+PageUp` | LeapMux Desktop에서는 `Ctrl+Shift+Tab`으로도 이전 탭으로 이동할 수 있습니다. |
| Next Tab | `⇧⌘]` 또는 `⌘PageDown` | `Ctrl+Shift+]` 또는 `Ctrl+PageDown` | LeapMux Desktop에서는 `Ctrl+Tab`으로도 다음 탭으로 이동할 수 있습니다. |
| Jump to Next Tab Needing Attention | `⌘J` | `Ctrl+J` | 모든 워크스페이스를 검색합니다. 질문과 승인 요청이 먼저 나옵니다. Windows나 Linux에서 터미널에 포커스가 있으면 `Ctrl+Shift+J`를 누르세요. |
| Toggle Floating Tab | Unbound | Unbound | 탭을 플로팅 창으로 옮기거나 메인 창으로 되돌립니다. |
| Locate Active Tab | Unbound | Unbound | 현재 탭을 사이드바에서 보여 줍니다. |
| Toggle Pin Tab | Unbound | Unbound | 현재 탭을 고정하거나 고정을 해제합니다. |

### 탐색 {#navigation}

| 동작 | macOS | Windows / Linux | 참고 |
| --- | --- | --- | --- |
| Go Back | `⌘[`, `⌘←`, `⌃-` 또는 `BrowserBack` | `Alt+←` 또는 `BrowserBack` | 방문했던 탭, 워크스페이스, 탭 안의 위치로 한 단계씩 뒤로 이동합니다. macOS에서 `⌘←`는 텍스트 필드, 편집기, 터미널 바깥에서 작동합니다. |
| Go Forward | `⌘]`, `⌘→`, `⌃⇧-` 또는 `BrowserForward` | `Alt+→` 또는 `BrowserForward` | 탐색 기록을 따라 한 단계씩 앞으로 이동합니다. macOS에서 `⌘→`는 텍스트 필드, 편집기, 터미널 바깥에서 작동합니다. |
| Show Navigation History… | Unbound | Unbound | 탐색 기록 목록을 엽니다. 마우스로 열려면 제목 표시줄의 **Go Back**이나 **Go Forward**를 오른쪽 버튼으로 클릭하거나 길게 누르세요. |

`BrowserBack`과 `BrowserForward`는 Firefox에서 LeapMux를 실행할 때를 제외한 모든 환경에서 작동합니다. 마우스의 뒤로 가기와 앞으로 가기 버튼은 모든 플랫폼에서 작동합니다. Windows와 Linux에서는 터미널에 포커스가 있을 때 `Ctrl+[`와 `Ctrl+]`가 터미널로 그대로 전달됩니다. 탐색 기록이 복원하는 내용은 [뒤로 가기와 앞으로 가기](/docs/workspace/tabs/#navigate-back-and-forward)를 참고하세요.

### 런처 {#launcher}

다음 키는 에이전트, 터미널, 브라우저 탭, 컴퓨터 탭을 여는 양식인 런처에서 작동합니다.

| 동작 | macOS | Windows / Linux | 참고 |
| --- | --- | --- | --- |
| 탭 열기 | `⌘Enter` | `Ctrl+Enter` | |
| 런처를 열어 둔 채 탭 열기 | `⌥⌘Enter` | `Ctrl+Alt+Enter` | 에이전트와 터미널에서 사용할 수 있습니다. 탭은 백그라운드에서 열립니다. |
| 터미널의 첫 명령에서 줄 바꾸기 | `⇧Enter` | `Shift+Enter` | |
| Refresh New Tab | `⌘R` 또는 `F5` | `Ctrl+R` 또는 `F5` | 컴퓨터, 에이전트, 모델, 브랜치, 파일을 새로고침합니다. |
| Toggle Launcher Full View | `⇧⌘F` | `Ctrl+Shift+F` | 작은 타일의 런처를 크게 만듭니다. |
| 런처 닫기 | `Esc` | `Esc` | 입력한 내용이 있으면 LeapMux가 몇 초 동안 **Undo**를 표시합니다. |

### 레이아웃과 보기 {#layout-and-view}

| 동작 | macOS | Windows / Linux | 참고 |
| --- | --- | --- | --- |
| Split Tile Horizontally | `⌘\` | `Ctrl+\` | 두 행으로 나눕니다. |
| Split Tile Vertically | `⇧⌘\` | `Ctrl+Shift+\` | 두 열로 나눕니다. |
| Toggle Left Sidebar | `⌥⌘[` | `Ctrl+Alt+[` | |
| Toggle Right Sidebar | `⌥⌘]` | `Ctrl+Alt+]` | |
| Toggle Overview | `⇧⌘O` | `Ctrl+Shift+O` | 작업 중인 에이전트, 확인이 필요한 항목, 최근 작업 요약을 표시합니다. |
| Scroll Active Tab Up One Page | `⌥PageUp` | `Alt+PageUp` | 에이전트 탭과 터미널 탭에서 사용할 수 있습니다. |
| Scroll Active Tab Down One Page | `⌥PageDown` | `Alt+PageDown` | 에이전트 탭과 터미널 탭에서 사용할 수 있습니다. |

### 탭 표시줄과 워크스페이스 목록 {#tab-bar-and-workspace-list}

다음 키는 탭 표시줄이나 왼쪽 사이드바의 행에 포커스가 있을 때 작동합니다. 이 키는 바꿀 수 없습니다.

| 포커스 위치 | 키 | 하는 일 |
| --- | --- | --- |
| 탭 | `←`, `→`, `Home`, `End` | 포커스를 다른 탭으로 옮깁니다. `Enter`를 누르면 그 탭이 열립니다. |
| 탭 | `Delete` | 탭을 닫습니다. |
| 워크스페이스 | `Space`, `→`, `←` | 탭 목록을 펼치거나 접습니다. |
| 사이드바의 워크스페이스, 체크아웃, 폴더 또는 탭 | `⌥↑` / `Alt+↑`, `⌥↓` / `Alt+↓` | [수동 정렬 순서](/docs/workspace/workspaces/#arrange-the-rows)에서 행을 한 칸 위나 아래로 옮깁니다. |
| 워크스페이스 | `F2` | 워크스페이스의 이름을 바꿉니다. |
| 워크스페이스 | `Shift+F10` | 워크스페이스의 메뉴를 엽니다. |

### 파일 {#files}

| 동작 | macOS | Windows / Linux | 참고 |
| --- | --- | --- | --- |
| Refresh Directory Tree | `⌘R` 또는 `F5` | `Ctrl+R` 또는 `F5` | 브라우저 탭에 포커스가 있으면 브라우저 탭이 이 키를 대신 받습니다. 터미널에 포커스가 있으면 터미널이 `F5`를 받고, Windows와 Linux에서는 `Ctrl+R`도 받습니다. |
| Toggle Hidden Files | `⇧⌘H` | `Ctrl+Shift+H` | 이름이 점으로 시작하는 파일을 표시하거나 숨깁니다. |

### 채팅 {#chat}

| 동작 | macOS | Windows / Linux | 참고 |
| --- | --- | --- | --- |
| Insert Emoji | `⇧⌘.` | `Ctrl+Shift+.` | 채팅이나 에이전트 초안에서 [선택기](/docs/agents/chat/#send-a-message)를 엽니다. 명령 팔레트에서 **Insert Emoji**를 선택하거나 슬래시 명령 자동 완성 목록에서 `/emoji`를 선택할 수도 있습니다. |
| Insert Unicode Character | `⌥⌘.` | `Ctrl+Alt+.` | **Unicode**가 선택된 상태로 같은 선택기를 엽니다. 명령 팔레트에서 **Insert Unicode Character**를 선택하거나 슬래시 명령 자동 완성 목록에서 `/unicode`를 선택할 수도 있습니다. |
| Resume Queue and Steer or Preempt | `⌘Enter` | `Ctrl+Enter` | 컴포저가 비어 있을 때만 작동합니다. |
| Go to Previous Prompt | `⌥⌘↑` | `Ctrl+Alt+↑` | |
| Go to Next Prompt | `⌥⌘↓` | `Ctrl+Alt+↓` | |
| Go to Previous Landmark That Needs You | `⌥⇧⌘↑` | `Ctrl+Alt+Shift+↑` | 응답을 기다리거나, 중단되었거나, 실패한 턴입니다. |
| Go to Next Landmark That Needs You | `⌥⇧⌘↓` | `Ctrl+Alt+Shift+↓` | |
| Go to Next Error | `⌥⌘E` | `Ctrl+Alt+E` | |
| Toggle Chat Outline | `⌘O` | `Ctrl+O` | |
| Go Back in Chat | `⌥⌘B` | `Ctrl+Alt+B` | 채팅 안에서 이동을 시작하기 전의 위치로 돌아갑니다. |
| Send Message | Unbound | Unbound | 메시지를 보내는 키를 하나 더 추가합니다. |

### 터미널 {#terminal}

| 동작 | macOS | Windows / Linux | 참고 |
| --- | --- | --- | --- |
| Toggle Quake Terminal | ``⌃` `` | ``Ctrl+` `` | macOS가 ``⌘` ``을 창 전환에 사용하므로, macOS에서도 Control을 사용합니다. |
| Find in Terminal | `⌘F` | `Ctrl+Shift+F` | 터미널의 찾기 표시줄을 엽니다. Windows와 Linux에서 `Ctrl+F`는 셸에 그대로 전달됩니다. |
| Open Quake Terminal | Unbound | Unbound | |
| Close Quake Terminal | Unbound | Unbound | |
| Send Ctrl+K to Terminal | | `Ctrl+Shift+K` | 터미널에서 실행 중인 프로그램에 `Ctrl+K`를 보냅니다. macOS에서는 `Ctrl+K`를 바로 누르세요. |
| Go to Line Start | `⌘←` | | |
| Go to Line End | `⌘→` | | |
| Go to Previous Word | `⌥←` | | |
| Go to Next Word | `⌥→` | | |

### 브라우저 탭 {#browser-tabs}

| 동작 | macOS | Windows / Linux | 참고 |
| --- | --- | --- | --- |
| Select Element | `⇧⌘E` | `Ctrl+Shift+E` | 포커스가 있는 브라우저 탭에서 요소 선택 도구를 시작하거나 멈춥니다. |

### 컴퓨터 탭 {#computer-tabs}

| 동작 | macOS | Windows / Linux | 참고 |
| --- | --- | --- | --- |
| Point & Ask | `⇧⌘E` | `Ctrl+Shift+E` | 포커스가 있는 [컴퓨터 탭](/docs/workspace/computer/)에서 Point & Ask를 시작하거나 멈춥니다. |

### LeapMux Desktop {#leapmux-desktop}

| 동작 | macOS | Windows / Linux | 참고 |
| --- | --- | --- | --- |
| Open in External App | `⇧⌘E` | `Ctrl+Shift+E` | [탭의 폴더를 편집기에서 엽니다](/docs/preferences/settings/#open-a-folder-in-your-editor). |
| Zoom In | `⌘=` 또는 `⌘Num+` | `Ctrl+=` 또는 `Ctrl+Num+` | |
| Zoom Out | `⌘-` 또는 `⌘Num-` | `Ctrl+-` 또는 `Ctrl+Num-` | |
| Actual Size | `⌘0` 또는 `⌘Num0` | `Ctrl+0` 또는 `Ctrl+Num0` | |
| Open Web Inspector | `⌥⌘I` 또는 `F12` | `Ctrl+Alt+I` 또는 `F12` | |
| Quit Application | `⌘Q` | `Ctrl+Q` | |

### 컴포저에서 텍스트 편집하기 {#text-editing-in-the-composer}

이 키는 바꿀 수 없습니다.

| 커서 위치 | 키 | 하는 일 |
| --- | --- | --- |
| 모든 텍스트 | `⌘E` / `Ctrl+E` | 인라인 코드 서식을 적용하거나 해제합니다. |
| 텍스트를 선택했거나 링크 안에 커서가 있을 때 | `⇧⌘K` / `Ctrl+Shift+K` | 선택한 텍스트에 링크를 추가하거나 현재 링크를 수정합니다. |
| 인라인 코드의 경계 | `←`, `→` | 커서를 코드 안이나 밖으로 옮깁니다. 커서의 위치를 보면 코드 안에 입력하는지 밖에 입력하는지 알 수 있습니다. |
| 모든 텍스트 | `Shift+Tab` | 에이전트가 지원하면 Plan 모드를 켜거나 끕니다. |
| 굵은 텍스트나 링크처럼 방금 입력한 서식의 끝 | `Backspace` 또는 `⌘Z` / `Ctrl+Z` | 서식을 취소하고, 입력했던 문자로 되돌립니다. |
| 열려 있는 자동 완성 팝업(`/`, `$`, `@`, `:`, `&`) | `↑`, `↓`, `Tab`, `Enter`, `Esc` | 일치 항목 사이를 이동하거나, 강조 표시된 항목을 선택하거나, 팝업을 닫습니다. `/model opus` 같은 에이전트 설정은 선택하면 바로 적용됩니다. |
| 카테고리 탭이 있는 멘션 팝업 또는 이모지 팝업 | `⌥←`, `⌥→` / `Alt+←`, `Alt+→` | 멘션 카테고리나 이모지 피부색을 바꿉니다. |
| 컴포저에서 선택한 멘션 | `Shift+F10` | 해당 멘션에 사용할 수 있는 작업을 표시합니다. |
| 자동으로 바뀐 이모지(`:laugh:`)나 HTML 엔티티(`&middot;`) 바로 뒤 | `Backspace` | 원래의 쇼트코드나 엔티티 텍스트를 한 번에 복원합니다. |
| 목록 항목, 인용문 또는 코드 블록 | `Tab` | 들여쓰기를 한 단계 늘립니다. |
| 목록 항목이나 인용문의 시작 | `Backspace` | 들여쓰기를 한 단계 줄입니다. |
| 제목 | `Tab` | 제목을 한 단계 작게 만듭니다. |
| 제목의 시작 | `Backspace` | 제목을 한 단계 크게 만듭니다. 1단계 제목은 일반 단락으로 바뀝니다. |
| 표 | `Tab` | 다음 셀로 이동합니다. 마지막 셀에서는 행을 추가합니다. |
| 빈 목록 항목 | `Enter` | 항목을 목록에서 한 단계 바깥으로 꺼냅니다. 목록 중간에 있는 항목이면 목록이 둘로 나뉩니다. |
| 코드 블록의 첫 줄이나 마지막 줄, 또는 표의 첫 행이나 마지막 행 | `↑`, `↓` | 커서를 위나 아래에 있는 텍스트로 옮깁니다. 그곳에 텍스트를 입력할 줄이 없으면 한 줄을 추가하며, 이 줄은 비워 두면 사라집니다. |
| 빈 코드 블록 | `Backspace` | 코드 블록을 일반 단락으로 바꿉니다. |

이모지나 문자 자동 완성(`:` 및 `&`)에서 제안을 선택하려면 `↑` 또는 `↓`를 누른 다음 `Enter`를 누르세요. 그렇지 않으면 `Enter`는 평소와 같이 작동합니다.

## 단축키 바꾸기 {#change-a-shortcut}

1. **Preferences → Keyboard Shortcuts**를 여세요.
2. 명령의 행을 찾아 **Binding** 열에 있는 키를 클릭하세요. 버튼에 **Press Keys…**\ 가 표시됩니다.
3. 새 키 조합을 누르세요. 취소하려면 `Esc`를 누르세요.

LeapMux는 새 단축키를 바로 저장하며, 계정의 모든 기기에 적용합니다. **Source** 열은 "Default"에서 "Custom"으로 바뀝니다.

{{< screenshot src="preferences-keyboard-shortcuts" alt="Preferences의 Keyboard Shortcuts 카테고리. Command, Binding, Source 열이 있는 표가 보입니다." caption="Binding 열의 키를 클릭하면 바꿀 수 있고, 옆의 ×를 클릭하면 제거되며, +를 클릭하면 다른 키를 추가할 수 있습니다." >}}

- **키를 하나 더 추가하려면:** 마지막 키 뒤의 **+**\ 를 클릭하고 새 조합을 누르세요. 명령의 다른 키는 그대로 남습니다.
- **명령에 키가 두 개 있는 경우:** 키마다 버튼이 따로 있습니다. 새 키는 클릭한 키만 대신합니다.
- **키를 제거하려면:** 옆의 **×**\ 를 클릭하세요. 명령의 다른 키는 남습니다. 키가 없는 명령에는 "Unbound"가 표시됩니다. 다시 키를 지정하려면 그 버튼을 클릭하세요.
- **원래대로 되돌리려면:** 행의 **Reset**을 클릭하세요. 명령의 기본 키가 모두 복원됩니다.
- **다른 명령이 같은 조합을 쓰는 경우:** 두 명령의 [조건](#limit-a-shortcut-to-one-situation)이 같을 때만 LeapMux가 조합을 거부하고 그 명령을 표시합니다. 조건이 다르면 LeapMux가 조합을 받아들이며, 키를 눌렀을 때 여전히 다른 명령이 실행될 수 있습니다. 이 경우에는 다른 조합을 선택하세요.
- **조합에 `⌘`, `Ctrl`, `⌥` / `Alt`, `⇧`가 모두 없는 경우:** 커서가 텍스트 필드에 있는 동안에는 작동하지 않습니다. `F1`부터 `F12`까지의 키는 텍스트 필드에서도 항상 작동합니다.

## 연속 키나 조건 설정하기 {#use-two-keys-in-sequence-or-set-a-condition}

Preferences의 표에는 키마다 조합 하나만 기록됩니다. 두 키를 차례로 누르는 연속 키를 명령에 지정하거나 [단축키를 한 가지 상황으로 제한하려면](#limit-a-shortcut-to-one-situation), [`leapmux` 명령](/docs/cli/cli-guide/)으로 `keybindings` 설정을 지정하세요.

{{< callout type="warning" >}}
`settings set`은 사용자 지정 단축키의 전체 목록을 교체합니다. 먼저 `leapmux settings get keybindings --json`을 실행하고, 유지하려는 항목을 모두 복사하세요.
{{< /callout >}}

다음 예는 한 명령에 연속 키를 지정하고, 다른 명령에 두 번째 키를 추가하고, 세 번째 명령의 키를 제거합니다.

```bash
leapmux settings set keybindings '[
  { "command": "app.toggleHiddenFiles", "key": "F8 $mod+h" },
  { "command": "app.openPreferences", "key": "$mod+Comma" },
  { "command": "app.openPreferences", "key": "F9" },
  { "command": "app.closeActiveTab", "key": "" }
]'
```

- `command`는 [아래 표](#command-ids)에 있는 ID입니다.
- `key`에는 조합을 적습니다. `$mod`는 macOS에서는 Command, Windows와 Linux에서는 Ctrl입니다. 연속 키의 두 단계는 공백으로 구분합니다. 두 번째 단계는 1초 안에 누르세요.
- 한 명령의 항목들은 그 명령의 기본 키를 모두 대신합니다. 명령에 필요한 키마다 항목을 하나씩 쓰고, 유지하려는 기본 키의 항목도 쓰세요. `key`가 비어 있는 항목 하나를 쓰면 명령에 키가 없는 상태가 됩니다.

글자는 소문자로 쓰고, `Comma`, `Backslash`, `BracketLeft`, `BracketRight`, `ArrowUp`, `PageUp` 같은 키는 이렇게 이름으로 쓰세요. 숫자 키패드의 숫자는 `Numpad0`처럼 쓰고, `Esc` 아래의 키는 `grave`로 씁니다. 목록에는 항목을 200개까지 넣을 수 있습니다. LeapMux는 `Escape` 항목을 무시합니다.

### 단축키를 한 가지 상황으로 제한하기 {#limit-a-shortcut-to-one-situation}

항목의 `when`에는 `"when": "activeTabType == \"terminal\" && !dialogOpen"` 같은 조건을 쓸 수 있습니다. `when`이 없는 항목은 명령의 기본 조건을 사용합니다. `&&`, `||`, `!`, `==`, `!=`와 괄호를 사용할 수 있습니다.

| 이름 | 값 |
| --- | --- |
| `activeTabType` | `"agent"`, `"terminal"`, `"browser"`, `"computer"`, `"file"`, `"image"`, `"artifact"`, `"artifact-group"`, `"artifacts"` 또는 `"usage"` |
| `platform` | `"mac"`, `"windows"` 또는 `"linux"` |
| `isDesktop` | LeapMux Desktop이면 참 |
| `dialogOpen` | 대화 상자가 열려 있는 동안 참 |
| `sidebarVisible` | 왼쪽 사이드바가 열려 있는 동안 참 |
| `draftTabActive` | 현재 탭이 런처인 동안 참 |
| `launcherExpandable` | 런처가 더 큰 보기를 열 수 있는 동안 참 |
| `inputFocused` | 커서가 텍스트 필드에 있는 동안 참 |
| `editorFocused` | 커서가 Markdown 편집기에 있는 동안 참 |
| `chatInputFocused` | 커서가 컴포저에 있는 동안 참 |
| `chatInputEmpty` | 컴포저가 비어 있는 동안 참 |
| `terminalFocused` | 터미널에 포커스가 있는 동안 참 |
| `browserFocused` | 브라우저 탭의 페이지에 포커스가 있는 동안 참 |
| `browserPaneFocused` | 도구 모음 등 브라우저 탭의 어느 부분에든 포커스가 있는 동안 참 |
| `computerPaneFocused` | 도구 모음 등 컴퓨터 탭의 어느 부분에든 포커스가 있는 동안 참 |

### 명령 ID {#command-ids}

| 그룹 | ID |
| --- | --- |
| 앱과 워크스페이스 | `app.openPreferences`, `app.openUsage`, `app.commandPalette`, `app.openGlobalSearch`, `app.findInPane`, `app.searchNextResult`, `app.searchPreviousResult`, `app.newWorkspace`, `app.newScratchAgent`, `app.newScratchTerminal`, `app.newAutomation` |
| 탭 | `app.newAgent`, `app.newTerminal`, `app.configureBrowserTab`, `app.configureComputerTab`, `app.closeActiveTab`, `app.reopenClosedTab`, `app.switchToTab1`부터 `app.switchToTab9`까지, `app.previousTab`, `app.nextTab`, `app.nextAttentionTab`, `app.toggleFloatingTab`, `app.locateActiveTab`, `app.togglePinTab` |
| 탐색 | `app.goBack`, `app.goForward`, `app.showNavigationHistory` |
| 런처 | `app.refreshNewTab`, `app.toggleLauncherFullView` |
| 레이아웃과 보기 | `app.splitTileHorizontal`, `app.splitTileVertical`, `app.toggleLeftSidebar`, `app.toggleRightSidebar`, `app.scrollActiveTabPageUp`, `app.scrollActiveTabPageDown` |
| 파일 | `app.refreshDirectoryTree`, `app.toggleHiddenFiles` |
| 채팅 | `chat.insertEmoji`, `chat.insertUnicode`, `chat.sendMessage`, `chat.advanceInputQueue`, `chat.previousPrompt`, `chat.nextPrompt`, `chat.previousAttention`, `chat.nextAttention`, `chat.nextError`, `chat.toggleOutline`, `chat.navigateBack` |
| 터미널 | `terminal.toggleQuake`, `terminal.openQuake`, `terminal.closeQuake`, `terminal.find`, `terminal.sendCtrlK`, `terminal.lineStart`, `terminal.lineEnd`, `terminal.wordLeft`, `terminal.wordRight` |
| 브라우저 탭 | `browser.selectElement` |
| 컴퓨터 탭 | `computer.selectElement` |
| LeapMux Desktop | `app.openInExternalApp`, `app.zoomInWebview`, `app.zoomOutWebview`, `app.resetWebviewZoom`, `app.openWebInspector`, `app.quit` |

## 단축키가 작동하지 않거나 의도치 않게 실행되는 경우 {#if-a-shortcut-does-nothing-or-runs-by-accident}

- **웹 브라우저가 키를 가로챘습니다.** [웹 브라우저가 가로채는 키](#keys-that-a-web-browser-keeps-for-itself)를 참고하세요.
- **`AltGr`을 눌렀습니다.** `AltGr`은 `€` 같은 문자를 입력하므로, LeapMux는 이 키로 단축키를 실행하지 않습니다. `Ctrl+Alt`가 있는 단축키는 `Ctrl`과 왼쪽 `Alt` 키를 누르세요.
- **입력기가 작동 중입니다.** 중국어, 일본어, 한국어 등의 텍스트를 조합하는 동안 LeapMux는 단축키를 실행하지 않습니다. 텍스트를 확정하는 `Enter`는 메시지를 보내지 않습니다.

글자나 숫자가 있는 단축키는 키의 위치를 사용하므로, 어떤 키보드 배열에서든 같은 자리에 있습니다. LeapMux는 미국 키보드에서 그 위치에 있는 글자를 표시합니다. 예를 들어 프랑스어 키보드에서는 `A` 키가 `Q`로 표시됩니다.

## 관련 문서 {#related}

- [환경설정](/docs/preferences/settings/)에는 다른 모든 설정이 나와 있습니다.
- [메시지 대기열, 예약, 작업 중 지시](/docs/agents/input-queue/)에서는 에이전트가 작업하는 동안 메시지가 어떻게 처리되는지 설명합니다.
- [터미널](/docs/workspace/terminals/)에서는 Quake 터미널을 설명합니다.
