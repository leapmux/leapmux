---
title: "에이전트와 터미널 문제 해결하기"
description: "에이전트가 목록에 없거나 시작되지 않거나 응답하지 않을 때, 터미널이 종료되었을 때, 셸이 없을 때, 탭에서 \"no Hub selected\" 오류가 날 때의 해결 방법을 설명합니다."
type: docs
weight: 2
source_blob: d4a80b4954a4f33a01d6009e3dffa59fd8a6275d
---

에이전트나 터미널이 시작되지 않거나, 응답하지 않거나, 평소 쓰는 셸과 다르게 작동할 때 이 페이지를 참고하세요. 각 확인은 에이전트를 실행하는 컴퓨터에서 하세요. LeapMux 밖의 터미널을 쓰라고 하는 단계가 아니라면, 그 컴퓨터에서 LeapMux의 터미널 탭을 여는 것이 가장 빠릅니다.

## 런처에 에이전트가 나타나지 않을 때 {#my-agent-does-not-appear-in-the-launcher}

에이전트와 모델을 고르는 메뉴에 **No agents available**이 표시되거나, 설치한 에이전트가 목록에 없습니다. **Agents unavailable**이 표시되면 LeapMux가 컴퓨터에 목록을 요청하지 못한 것이므로, 컴퓨터가 온라인인지 확인하세요.

LeapMux는 컴퓨터의 로그인 셸이 에이전트의 명령을 찾을 수 있을 때만 그 에이전트를 목록에 표시합니다. Windows에서는 이 셸이 기본적으로 PowerShell이므로, WSL에만 설치한 에이전트는 찾지 못합니다. 그런 에이전트는 Windows에도 설치하세요. 각 에이전트의 명령은 [에이전트 기능 매트릭스](/docs/reference/agent-feature-matrix/#commands-that-leapmux-looks-for)에 나와 있습니다.

1. **Preferences → Agents**를 열고(**Workers**에서 컴퓨터의 메뉴를 열어 **Check Agents…**\ 를 선택해도 됩니다) 해당 컴퓨터를 펼쳐 로그인 셸, `PATH`, 찾은 실행 파일, 힌트를 확인하세요. 명령줄에서는 `leapmux doctor --provider <provider>`(또는 `leapmux doctor --provider all`)를 실행하세요.
2. 런처에서 메시지 입력란 위에 있는 첫 번째 버튼을 보세요. 에이전트를 설치한 컴퓨터가 표시되어 있어야 합니다.
3. 그 컴퓨터에서 터미널 탭을 열고 에이전트의 명령을 실행하세요. 예를 들어 `claude --version`을 실행합니다.
4. 셸이 명령을 찾지 못하면 그 컴퓨터에 에이전트를 설치하세요. 이미 설치되어 있다면 `~/.zshrc`나 `~/.bashrc` 같은 셸 프로필에서 에이전트의 디렉터리를 `PATH`에 추가하세요.
5. 런처에서 에이전트와 모델을 고르는 메뉴를 열고 **Refresh Agents and Models**를 클릭하세요.

이제 메뉴에 에이전트가 표시됩니다. `leapmux agent providers`도 같은 목록을 출력합니다.

그래도 표시되지 않으면 다음 원인을 확인하세요.

- **별칭이나 래퍼:** 별칭, 함수, 스크립트가 에이전트의 명령을 대신할 수 있습니다. 이런 별칭이나 래퍼는 에이전트를 포그라운드에서 실행하고, 모든 인수를 전달하고, 표준 입력과 표준 출력을 에이전트에 맡기고, 에이전트의 종료 상태를 반환해야 합니다.
- **Windows의 명령 프롬프트:** LeapMux는 명령 프롬프트를 통해 에이전트를 시작할 수 없습니다. `LEAPMUX_DEFAULT_SHELL`을 명령 프롬프트로 설정했다면, LeapMux를 실행하는 프로세스에서 이 변수를 제거하거나 PowerShell로 설정하세요.
- **흔히 쓰지 않는 셸:** LeapMux는 Bash, Zsh, Fish, POSIX sh, Dash, BusyBox ash, posh, Ksh 93, mksh, Csh, Tcsh, Elvish, Nushell, Xonsh, Yash, Windows PowerShell 5.1, PowerShell 7의 프로필을 읽습니다. Nushell은 최신 릴리스를 사용하세요.
- **로그인 셸을 사용하지 않는 설정:** `use_login_shell` 옵션은 기본적으로 켜져 있습니다. 이 옵션이 꺼져 있으면 LeapMux가 로그인 프로필을 읽지 않습니다. 자세한 내용은 [설정 참조](/docs/self-hosting/configuration-reference/)에 있습니다.
- **ZCode:** LeapMux는 ZCode 데스크톱 앱도 찾습니다. 다른 위치를 지정하는 방법은 [LeapMux에서 ZCode 사용하기](/agents/zcode/)에서 설명합니다.

## 에이전트가 시작되지 않을 때 {#the-agent-fails-to-start}

탭에 **Claude Code failed to start** 같은 메시지가 표시되고, 그 아래에 오류가 나옵니다.

1. **Preferences → Agents**를 열거나(**Workers**에서 컴퓨터의 메뉴를 열어 **Check Agents…**\ 를 선택해도 됩니다) 명령줄에서 `leapmux doctor --provider <provider>`를 실행해 준비 상태, 로그인 상태, 오류, 힌트를 확인하세요.
2. 오류를 읽으세요. 대부분은 에이전트 자체에서 발생한 오류입니다.
3. 같은 컴퓨터의 같은 폴더에서 터미널 탭을 열고, 그곳에서 에이전트를 시작하세요. 예를 들어 `claude`를 실행합니다.
4. 에이전트가 알려 주는 문제를 해결하세요. 로그인이 만료되었거나 폴더가 더는 존재하지 않는 경우가 많습니다.
5. 에이전트의 탭으로 돌아가 오류 아래의 **Restart Agent…**\ 를 선택하세요.

탭의 채팅과 설정은 그대로 남아 있습니다. 에이전트가 대화를 이어 갈 수 없을 때 할 일은 [다시 시작, 재개, 분기](/docs/agents/restart-and-fork/)에서 설명합니다.

선택한 Git 워크트리가 변경되었다는 메시지가 Worker에서 오면 파일을 보존하세요. 체크아웃 경로와 선택한 브랜치를 확인하세요. Worker는 워크트리의 Git 관리 디렉터리에서 `leapmux/worktree-id` 파일을 확인합니다. 파일이 없거나 내용이 바뀌었으면 Worker는 탭을 다시 시작하지 않습니다. 체크아웃을 확인한 뒤 새 탭에서 여세요.

스크래치 폴더가 목록에서 사라져도 기존 폴더는 그대로 두세요. 식별 파일이 없거나 바뀌었으면 Worker가 폴더를 확인할 수 없습니다. [새 스크래치 폴더](/docs/agents/start-an-agent/#work-without-a-project)를 만드세요. 필요한 계획과 업로드한 파일을 포함해 파일을 복사하되, 새 폴더의 `.leapmux/scratch-token`은 덮어쓰지 마세요. `.leapmux/tmp`만 지우면 토큰은 그대로 남습니다.

[`scratch-base-id`](/docs/self-hosting/managing-workers/#files-of-a-worker) 파일이 없으면 등록된 스크래치 폴더가 목록에 나타나지 않을 수 있습니다. 목록이 비어 있다는 사실만으로는 폴더를 등록한 적이 있는지 알 수 없습니다.

Worker가 첫 스크래치 폴더를 만들 때 식별 파일을 쓰기 전에 멈췄고 이후에도 폴더 생성에 한 번도 성공하지 못한 것이 확실한 경우에만 기본 디렉터리를 다른 곳으로 옮기세요. Worker를 중지하세요. `scratch` 디렉터리 전체를 다른 곳으로 옮기고 내용은 그대로 보관하세요. Worker를 시작하고 스크래치 폴더를 다시 만드세요.

### 시작하는 데 5분이 넘게 걸릴 때 {#the-start-takes-longer-than-five-minutes}

LeapMux는 5분이 지나도 준비되지 않은 에이전트를 중지합니다. 느린 컴퓨터에서는 제한 시간을 늘리세요. 새 제한 시간은 다시 시작한 뒤에 적용되며, **다시 시작하면 그 컴퓨터의 모든 셸과 모든 에이전트의 턴이 종료됩니다**.

LeapMux Desktop과 `leapmux up`에서는 **Preferences → Administration → Limits & Timeouts**를 열고 **Agent startup timeout**을 `600`초로 설정하세요. 그다음 LeapMux를 다시 시작하세요.

별도의 서비스로 실행되는 Worker라면, 그 컴퓨터에서 LeapMux 밖의 터미널을 열고 다음 명령을 실행하세요.

```sh
leapmux daemon worker restart --agent-startup-timeout 10m
```

## ZCode에 보내는 첫 메시지가 실패할 때 {#the-first-message-to-zcode-fails}

모델 제공자가 설정되지 않았다거나 LeapMux에 자격 증명이 없다는 ZCode의 메시지가 표시됩니다. 이 컴퓨터에 LeapMux가 사용할 수 있는 ZCode 로그인 정보가 없다는 뜻입니다.

1. 에이전트를 실행하는 컴퓨터에서 ZCode 데스크톱 앱을 여세요.
2. 로그인하고, 그 앱에서 메시지를 하나 보내세요.
3. LeapMux에서 탭의 메뉴를 열고 **Restart Agent…**\ 를 선택하세요.

## 명령이나 API 키가 터미널에서는 작동하지만 에이전트에서는 작동하지 않을 때 {#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent}

LeapMux는 로그인 셸을 통해 각 에이전트를 시작합니다. 그래서 에이전트는 셸 프로필에 있는 변수를 받지만, 터미널 창 하나에서만 설정한 변수는 받지 못합니다.

1. 셸 프로필에 변수를 추가하세요. 예를 들어 `~/.zshrc`에 `export MY_API_KEY=...`를 추가합니다.
2. LeapMux에서 새 터미널 탭을 열고 `printenv MY_API_KEY`를 실행하세요. 셸이 값을 출력합니다.
3. 에이전트 탭의 메뉴에서 **Restart Agent…**\ 를 선택하세요. 새 프로세스가 프로필을 다시 읽습니다.

## 메시지가 대기 중이고 에이전트가 아무 일도 하지 않을 때 {#my-message-waits-and-the-agent-does-nothing}

컴포저 위를 보세요. 다음 이유 중 하나가 표시됩니다.

- **답하지 않은 승인 요청이나 질문이 있음:** 에이전트가 답변을 기다리고 있습니다. 다음 메시지는 턴이 끝난 뒤에 전송됩니다.
- **Queue paused because the agent was interrupted.** 사용자나 다른 에이전트가 이 에이전트를 중단했습니다. LeapMux는 에이전트가 중단될 때마다 대기열을 일시 정지합니다. 대기 중인 메시지를 보내려면 **Resume**을 클릭하세요.
- **Queue paused because LeapMux restarted while the agent worked.** LeapMux가 다시 시작되면서 종료된 턴은 에이전트가 다시 실행하지 않습니다. **Resume**을 클릭하고 "중단된 부분부터 계속해 주세요" 같은 메시지를 보내세요.
- **Queue paused because the agent stopped.** 채팅에 표시된 오류를 읽고, 에이전트를 다시 시작한 다음 **Resume**을 클릭하세요.
- **Queue paused because an input may not have reached the agent.** 다시 시도하면 메시지가 두 번 전송될 수 있으므로, **Retry**를 클릭하기 전에 채팅의 마지막 메시지들을 읽으세요.

대기열의 각 상태는 [메시지 대기열, 예약, 작업 중 지시](/docs/agents/input-queue/)에서 설명합니다.

## 설정을 바꾼 뒤 에이전트가 다시 시작될 때 {#the-agent-restarts-after-i-change-a-setting}

정상적인 동작입니다. 대부분의 설정은 실행 중인 에이전트에 바로 적용되지만, 에이전트마다 새 프로세스가 필요한 설정이 몇 가지 있습니다. 이때 LeapMux는 같은 탭에서 에이전트를 다시 시작하고, 대화는 이어집니다. 새 프로세스가 시작되지 않으면 [에이전트가 시작되지 않을 때](#the-agent-fails-to-start)를 참고하세요.

## 채팅에서 이미지를 복사할 수 없을 때 {#i-cannot-copy-an-image-from-the-chat}

HTTPS로 연결하거나 localhost에서 LeapMux를 여세요. 브라우저가 클립보드에 쓸 수 있도록 허용하세요. 브라우저에서 이미지를 복사할 수 없으면 **Download Image**를 클릭하세요. 다운로드에 실패하면 브라우저에서 다운로드를 허용하는지, 저장할 위치에 여유 공간이 충분한지 확인하세요.

## 터미널에 입력할 수 없고 "Press Enter to restart"가 표시될 때 {#a-terminal-takes-no-input-and-shows-press-enter-to-restart}

터미널의 마지막 줄이 다음 중 하나입니다.

```text
[Terminal process exited (0) - Press Enter to restart or Ctrl+D to close]
[Worker disconnected - Press Enter to restart or Ctrl+D to close]
```

첫 번째 줄은 `exit`를 실행한 경우처럼 셸이 종료되었다는 뜻입니다. 두 번째 줄은 그 컴퓨터에서 LeapMux가 중지되었거나 다시 시작되었다는 뜻입니다. 이전 출력은 화면에 그대로 남아 있습니다.

같은 디렉터리에서 새 셸을 시작하려면 **Enter**를 누르세요. 탭을 닫으려면 `Ctrl+D`를 누르세요.

## 런처에 셸이 나타나지 않을 때 {#my-shell-does-not-appear-in-the-launcher}

설치한 셸이 런처의 목록에 없거나 **No shells available**이 표시됩니다.

LeapMux는 `PATH`에서 `sh`, `bash`, `zsh`, `fish`, `nu`, `elvish`, `pwsh`, `powershell`을 찾고, 기본 셸을 목록에 추가합니다. 이 작업은 한 번만 하며, 다시 시작할 때까지 그 결과를 유지합니다.

- **방금 설치한 셸:** 그 컴퓨터에서 LeapMux를 다시 시작하세요. 다시 시작하면 그 컴퓨터에서 실행 중인 셸과 에이전트의 턴이 종료됩니다.
- **다른 셸:** LeapMux를 실행하는 프로세스의 환경에서 `LEAPMUX_DEFAULT_SHELL`을 셸의 이름이나 경로로 설정하세요.
- **직접 정한 목록:** 같은 환경에서 `LEAPMUX_SHELLS`를 설정하세요. 그러면 LeapMux는 이 목록의 셸과 기본 셸을 제공합니다. 항목은 `PATH`와 같은 방식으로 구분하세요.

## `leapmux`가 "no Hub selected"를 출력할 때 {#leapmux-says-no-hub-selected}

명령이 다음 오류를 출력합니다.

```text
error: not_logged_in: no Hub selected
```

**LeapMux의 탭:** 명령이 `LEAPMUX_CONTROL_SOCK`과 `LEAPMUX_CONTROL_TOKEN`이라는 두 변수에서 연결 정보를 얻습니다. 이 오류는 두 변수가 없다는 뜻입니다.

1. `env | grep LEAPMUX_CONTROL`을 실행하세요. 변수가 있으면 여러 줄이 출력됩니다.
2. 아무것도 출력되지 않으면 스크립트나 중첩된 셸이 변수를 제거한 것입니다. 새 터미널 탭을 열고 그곳에서 명령을 실행하세요.
3. 새 탭에도 변수가 없으면 LeapMux가 탭에 필요한 연결을 만들지 못한 것입니다. 그 컴퓨터의 로그가 어디에 있는지는 [문제 해결](/docs/troubleshooting/)에 나와 있으며, 로그에서 이유를 확인할 수 있습니다. macOS와 Linux에서는 데이터 디렉터리의 권한이 맞지 않거나 경로가 너무 긴 경우가 많습니다.

**LeapMux 밖의 터미널:** 한 번 로그인하세요.

```sh
leapmux auth login --hub https://hub.example.com
```

주소는 브라우저에서 여는 주소로 바꾸세요. 브라우저가 없는 컴퓨터에서는 `--device-code`를 추가하세요. 자세한 내용은 [명령줄 사용하기](/docs/cli/cli-guide/)에 있습니다.

## 관련 문서 {#related}

- [지원하는 에이전트](/agents/): 각 에이전트의 설정 단계와 제한 사항
- [권한과 승인](/docs/agents/permissions/): 에이전트가 승인을 요청하거나 요청하지 않는 이유
- [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/): 컴퓨터를 다시 시작하거나, 컴퓨터가 절전 모드로 전환되거나, 컴퓨터에서 로그아웃할 때 종료되는 것
- [문제 해결](/docs/troubleshooting/): 그 밖의 증상과 신고할 때 첨부할 정보
