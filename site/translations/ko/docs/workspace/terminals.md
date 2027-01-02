---
title: "터미널"
description: "탭에서 셸을 열고, 키 하나로 탭 위에 Quake 터미널을 표시하고, 종료된 셸을 다시 시작하고, LeapMux가 제공할 셸을 선택하는 방법을 설명합니다."
type: docs
weight: 9
source_blob: 0cfa45752272b95fe2f2c92b44c3fc95f853e81e
---

터미널 탭은 에이전트와 같은 컴퓨터에서 셸을 실행합니다. 이 페이지에서는 터미널을 여는 방법, 키 하나로 탭 위에 셸을 표시하는 방법, 셸이 종료되면 일어나는 일을 설명합니다.

셸은 프로필 파일을 읽으므로, 평소 쓰던 프롬프트, 별칭, `PATH`를 그대로 쓸 수 있습니다. `vim`, `htop`, `tmux`처럼 전체 화면을 사용하는 프로그램도 작동합니다.

## 터미널 열기 {#open-a-terminal}

1. [탭 표시줄](/docs/workspace/open-a-tab/)에서 **New Terminal**을 클릭하거나 `⌘T` / `Ctrl+T`를 누르세요. 런처가 열립니다.
2. 폴더를 확인하고, 필요하면 바꾸세요. 처음에는 [현재 탭의 폴더](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)가 선택되어 있습니다.
3. 첫 명령을 입력하거나 입력란을 비워 두세요.
4. `Enter`를 누르거나, **Open Terminal** 또는 **Run in Terminal**을 클릭하세요.

런처가 있던 자리에 터미널이 열립니다. 명령을 입력했으면, 셸이 프로필 파일을 읽은 뒤에 그 명령을 실행합니다. 명령이 끝나도 셸은 열려 있습니다.

{{< screenshot src="new-terminal-dialog" alt="터미널용 런처. Worker, 셸, 폴더, Scratch, Git 모드, Options 버튼과 git status -sb 명령, Keep Draft 확인란, Run in Terminal 버튼이 있습니다." caption="첫 명령 입력란 위에서 셸과 폴더를 확인하세요." >}}

입력란 위의 버튼은 다음과 같이 사용합니다.

| 버튼 | 용도 |
| --- | --- |
| Worker | 셸을 실행할 컴퓨터 |
| 셸 | `bash` 같은 다른 셸 |
| 폴더 | 셸이 시작되는 폴더 |
| **Scratch** | 셸을 위한 [비어 있는 새 폴더](/docs/agents/start-an-agent/#work-without-a-project) |
| Git 모드 | 다른 브랜치 또는 [워크트리](/docs/workspace/worktrees-and-branches/) |
| **Options** | 제목, 또는 [하위 탭](/docs/workspace/open-a-tab/#open-a-child-tab)의 상위 탭 |

여러 줄로 된 명령을 쓰려면 `Shift+Enter`를 누르세요. 터미널을 백그라운드에서 열고 다음 터미널을 위해 양식을 열어 두려면 **Keep Draft**를 선택하세요.

양식 없이 셸을 열려면, 탭 표시줄의 화살표 메뉴를 열고 **Terminals** 아래에서 셸을 선택하세요. 이때도 셸은 현재 탭의 폴더에서 시작됩니다.

## Quake 터미널 {#quake-terminal}

Quake 터미널은 탭 위로 미끄러져 나오는 패널에 표시되는 셸입니다. `git status` 같은 짧은 명령을 새 탭 없이 실행할 때 사용하세요. 이름은 게임 Quake의 콘솔에서 따왔습니다.

1. 탭을 선택하세요. 셸은 이 탭의 폴더에서 시작됩니다.
2. ``⌃` `` / ``Ctrl+` ``를 누르세요. `Esc` 아래에 있는 키를 사용하고, Mac에서는 Command 키가 아니라 Control 키를 사용하세요. 패널이 열립니다.
3. 패널을 숨기려면 같은 키를 다시 누르세요.

{{< screenshot src="quake-terminal" alt="타일 세 개의 위쪽을 덮고 git diff --stat의 출력을 보여 주는 투명한 터미널 패널" caption="Quake 터미널은 사용하는 동안 타일의 일부를 덮습니다." >}}

폴더마다 Quake 터미널이 하나씩 있습니다. 한 폴더에서 작업하는 모든 탭은 모든 기기에서 같은 셸을 보여 줍니다. 키를 누르면 지금 사용하는 기기에서만 패널이 표시되거나 숨겨집니다. `leapmux terminal quake open`, `close`, `toggle` 명령은 열려 있는 LeapMux 창 중 그 폴더의 탭이 있는 모든 창에 적용됩니다.

패널이 숨겨져 있는 동안에도 셸은 계속 실행됩니다. `exit`를 입력하거나, 그 폴더를 사용하는 마지막 탭을 닫거나 보관하면 셸이 종료됩니다. 그 뒤에 다시 키를 누르면 새 셸이 시작됩니다.

패널의 위치, 크기, 속도는 **Preferences → Terminal**에서 설정할 수 있습니다.

## 복사, 붙여넣기, 스크롤 {#copy-paste-and-scroll}

- **복사:** 텍스트를 선택하세요. LeapMux가 바로 복사합니다.
- **붙여넣기:** `⌘V` / `Ctrl+Shift+V`를 누르세요.
- **스크롤:** 마우스 휠을 사용하거나, `⌥PageUp`과 `⌥PageDown` / `Alt+PageUp`과 `Alt+PageDown`을 누르세요. 터미널은 마지막 1,000줄을 보관합니다.
- **탭 이름 바꾸기:** 이름을 두 번 클릭하세요. 프로그램이 창 제목을 설정하면, 그 제목은 탭의 툴팁에만 표시됩니다.
- **글꼴과 색:** 텍스트 크기와 배경은 **Preferences → Terminal**에서, 색상 테마는 **Preferences → Appearance**에서 설정하세요.

마우스로 텍스트를 선택하면 선택한 부분 옆에 작은 도구 모음이 열립니다.

- **Quote**와 **Paste into Chat**은 에이전트에 보낼 메시지 초안에 텍스트를 코드 블록으로 추가합니다.
- **Comment**는 텍스트에 대한 [의견 초안](/docs/guides/review-a-change/)을 씁니다. 다른 의견과 함께 보내세요.
- **Ask in Side Chat…**\ 은 [사이드 채팅](/docs/agents/side-chats/)에서 텍스트에 관해 질문합니다.

{{< screenshot src="terminal-selection" alt="실패한 테스트의 출력이 표시된 터미널 탭. 한 줄이 선택되어 있고, 그 옆의 작은 도구 모음에 버튼 다섯 개가 있습니다. 마지막 버튼은 Ask in Side Chat입니다." >}}

터미널에서는 손가락으로 텍스트를 선택할 수 없으므로, 이 도구 모음을 사용하려면 마우스가 필요합니다. `vim` 같은 일부 프로그램은 마우스 입력을 직접 처리할 수 있습니다. Windows와 Linux에서 이런 프로그램의 텍스트를 선택하려면 `Shift`를 누른 채 선택하세요. macOS에서는 프로그램이 마우스 입력을 처리하는 동안 텍스트를 선택할 수 없습니다.

{{< screenshot src="terminal-pane" alt="git status와 go test의 출력이 색으로 표시된 터미널 탭" caption="파일의 diff 옆에 있는 터미널 탭." >}}

터미널 탭의 점은 다른 탭을 보는 동안 다음 중 하나가 일어났음을 나타냅니다.

- 프로그램이 벨을 울리거나 알림을 보냈습니다.
- 셸이 종료되었습니다.
- 셸이 시작되지 않았습니다.

## 셸이 종료되었을 때 {#when-the-shell-ends}

브라우저를 닫거나, 다른 워크스페이스로 전환하거나, 연결이 끊어져도 셸은 계속 실행됩니다. 돌아오면 LeapMux가 현재 화면을 보여 줍니다. Worker 재시작처럼 셸이 종료되는 경우는 [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)을 참고하세요.

셸이 종료된 뒤에도 탭은 열려 있으며, 마지막 출력과 종료 코드를 보여 줍니다. 탭 이름에는 취소선이 표시됩니다.

- 같은 폴더에서 새 셸을 시작하려면 `Enter`를 누르세요. LeapMux는 이전 출력을 그 위에 남겨 두며, 첫 명령을 다시 실행하지 않습니다.
- 탭을 닫으려면 `Ctrl+D`를 누르세요.

터미널 탭을 닫으면 LeapMux가 셸과, 그 셸이 시작한 모든 프로그램을 중지합니다. 프로그램이 아직 실행 중이면 LeapMux가 [먼저 확인을 요청합니다](/docs/workspace/tabs/#close-a-tab).

## 터미널에서 leapmux 명령 사용하기 {#use-the-leapmux-command-in-a-terminal}

`leapmux` 명령을 사용하면 셸에서 워크스페이스를 제어할 수 있습니다. 이 명령은 모든 터미널에 이미 있고, 터미널마다 따로 로그인되어 있습니다. LeapMux Desktop의 `.AppImage` 버전만 예외입니다. 이 버전에서는 먼저 [명령을 설치하세요](/docs/getting-started/installation/#install-the-leapmux-command). 예를 들어 다음 명령은 탭의 상태를 보여 줍니다.

```sh
leapmux tab get
```

Quake 터미널은 탭이 아니라 폴더에 속합니다. 따라서 Quake 터미널에서 `leapmux tab get` 같은 명령을 쓰려면 대상을 지정해야 합니다. [탭 안에서 쓰는 명령](/docs/cli/inside-a-tab/)을 참고하세요.

스크립트에서 터미널을 열고, 명령을 실행하고, 출력을 읽는 방법은 [에이전트, 터미널, 이벤트 기다리기](/docs/cli/waits-and-events/)와 [터미널 명령](/docs/reference/commands/terminals/)을 참고하세요.

## LeapMux가 제공할 셸 선택하기 {#choose-the-shells-that-leapmux-offers}

[Worker](/docs/machines/workers/)는 터미널을 실행하는 프로그램이며, 시작할 때 셸을 찾습니다. 먼저 기본 셸을 제공하고, 이어서 `sh`, `bash`, `zsh`, `fish`, `nu`, `elvish`, `pwsh`, `powershell` 중에서 Worker의 `PATH`에 있는 셸을 모두 제공합니다.

기본 셸은 다음 중 존재하는 첫 번째 셸입니다.

1. `LEAPMUX_DEFAULT_SHELL`의 값
2. `SHELL`의 값
3. 사용자 계정의 로그인 셸. Windows에서는 PowerShell

다른 목록을 제공하려면 Worker의 환경에서 `LEAPMUX_SHELLS`를 설정하세요. 셸은 `:`으로 구분하고, Windows에서는 `;`으로 구분합니다. 각 셸은 이름이나 전체 경로로 지정합니다. 예를 들어 `LEAPMUX_SHELLS=/bin/bash:fish`로 설정하면 Worker가 기본 셸, `/bin/bash`, `fish`를 제공합니다.

Worker는 시작할 때만 이 변수를 읽습니다. 서비스로 실행되는 Worker는 사용자의 셸에 설정된 변수를 볼 수 없습니다. Worker에 변수를 전달하는 방법은 [서비스로 실행하기](/docs/self-hosting/services/)에 나와 있습니다.

## 문제가 생기면 {#if-something-goes-wrong}

### 목록에 셸이 없는 경우 {#a-shell-is-missing-from-the-list}

Worker는 시작할 때만, 그리고 자체 `PATH`에서만 셸을 찾습니다. Worker가 다음에 시작될 때까지는, 터미널을 열고 새 셸의 이름을 입력하세요. Worker가 지금 다시 찾게 하려면 [Worker를 다시 시작하세요](/docs/machines/workers/). 다시 시작하면 그 컴퓨터의 모든 셸과 진행 중인 모든 턴이 종료되므로, 작업이 끝날 때까지 기다리세요.

### Quake 터미널의 키가 작동하지 않는 경우 {#the-key-for-the-quake-terminal-does-nothing}

일본어 키보드에서는 이 키가 입력 방식을 바꿀 수 있습니다. **Preferences → Keyboard Shortcuts**에서 **Toggle Quake Terminal**에 다른 키를 지정하세요.

### 탭 이름이 흐리게 표시되는 경우 {#the-name-of-the-tab-is-faded}

컴퓨터가 오프라인이거나, 사용 중인 기기의 연결이 끊어졌습니다. 셸은 아직 실행 중일 수 있습니다. 연결이 복구되면 LeapMux가 출력을 다시 표시합니다.

## 관련 문서 {#related}

- [에이전트 시작하기](/docs/agents/start-an-agent/): 폴더와 런처의 다른 항목을 선택하는 방법을 설명합니다.
- [키보드 단축키](/docs/preferences/keyboard-shortcuts/): 터미널에서 쓸 수 있는 모든 키를 확인합니다.
- [환경설정](/docs/preferences/settings/): 글꼴, 색, Quake 터미널을 설정합니다.
