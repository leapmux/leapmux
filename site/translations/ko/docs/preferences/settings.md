---
title: "환경설정"
description: "LeapMux의 Preferences에 있는 모든 설정을 다룹니다. 각 설정의 기능과 기본값, 계정 전체에 적용되는지 한 기기에만 적용되는지 설명합니다."
type: docs
weight: 1
llms_full: false
source_blob: d190881af9ae5bc51b4157605944137067cecacd
---

**Preferences**에는 LeapMux의 모든 개인 설정이 있습니다. 이 페이지에서는 먼저 설정을 바꾸는 방법을 설명하고, 이어서 각 설정과 기본값을 나열합니다.

## Preferences를 열고 설정 찾기 {#open-preferences-and-find-a-setting}

1. `⌘,` / `Ctrl+,`를 누르세요. 왼쪽 위의 **Menu** 버튼(☰)을 클릭하고 **Preferences…**\ 를 선택해도 됩니다.
2. 왼쪽에서 카테고리를 선택하세요. 모든 카테고리에서 검색하려면 `/`를 누르고 `font` 같은 단어를 입력하세요.
3. 설정을 바꾸세요. LeapMux는 변경을 바로 적용합니다. **Save Profile**처럼 자체 버튼이 있는 양식은 그 버튼을 클릭해야 적용됩니다.

{{< screenshot src="preferences-dialog" alt="Preferences 탭. 왼쪽에는 검색란과 카테고리 목록이, 오른쪽에는 Appearance 설정이 있습니다. 각 설정의 이름 옆에 Account default 메뉴가 있습니다." caption="각 설정 옆의 메뉴는 값이 어디에 적용되는지 보여 줍니다." >}}

**Preferences** 탭은 현재 창에 속합니다. 온라인 상태인 Worker가 하나도 없어도 사용할 수 있습니다. 창 전체에 환경설정을 표시하려면 **Maximize Preferences**를 클릭하세요. 그런 다음 **Show Beside Workspace**를 클릭하면 작업 화면 옆에서 설정을 바꿔 가며 적용 결과를 확인할 수 있습니다. 휴대폰에서는 환경설정이 화면 전체에 표시됩니다.

## 모든 곳에서 같은 값 또는 이 기기에서만 다른 값 사용하기 {#use-one-value-everywhere-or-another-value-on-this-device}

LeapMux는 대부분의 설정을 두 위치 중 한 곳에 저장합니다. 아래 표의 "적용 범위" 열에 그 위치가 나와 있습니다.

- **계정:** LeapMux가 값을 계정에 저장합니다. 로그인한 모든 브라우저와 모든 데스크톱 앱에 적용됩니다.
- **이 기기:** LeapMux가 값을 이 브라우저 또는 이 기기에 설치된 LeapMux Desktop에 저장합니다. 다른 기기에는 적용되지 않습니다.

[사용량(Usage)](#usage)의 마지막 두 설정은 다릅니다. Preferences에서는 이 두 설정 옆에 **This device**가 표시되지만, LeapMux는 두 설정을 에이전트를 실행하는 컴퓨터에 저장합니다.

계정 설정을 한 기기에서만 다른 값으로 바꿀 수도 있습니다.

1. 설정 옆의 **Account default**를 클릭하세요.
2. **Override on This Device**를 선택하세요.
3. 값을 바꾸세요.

그러면 설정에 **Overridden on this device**가 표시됩니다. 계정의 값을 다시 사용하려면 설정 아래의 **Reset**을 클릭하세요.

**Account**, **Apps**, **Agents**, **Memory**, **Keyboard Shortcuts** 카테고리는 항상 계정 전체에 적용됩니다. 한 기기에서만 다른 값을 사용할 수는 없습니다.

브라우저의 사이트 데이터를 삭제하면 그 기기의 값도 삭제됩니다. 계정의 값은 유지됩니다.

## 계정과 앱(Account, Apps) {#account-and-apps}

**Account**에는 프로필, 이메일 주소, 비밀번호, 패스키가 있습니다. **Apps**에는 계정을 사용할 수 있는 프로그램이 표시됩니다. 두 카테고리는 [계정과 연결된 앱](/docs/preferences/account/)에서 설명합니다.

## 모양(Appearance) {#appearance}

| 설정 | 적용 범위 | 기본값 | 하는 일 |
| --- | --- | --- | --- |
| **Theme** | 계정 | **Default**, **System** | 앱의 색상을 정하고, 앱을 밝게 또는 어둡게 표시할지, 시스템 설정을 따를지 정합니다. |
| **Terminal theme** | 계정 | **Default (Dimidium)**, **Dark** | 터미널의 색상을 정합니다. **Match UI**는 앱의 테마를 따릅니다. |
| **Syntax theme** | 계정 | **Match UI** | 채팅, diff, 파일에 있는 코드의 색상을 정합니다. |
| **Diff view** | 계정 | **Unified** | 채팅과 새로 여는 파일 탭에서 diff를 한 열(**Unified**) 또는 두 열(**Side by side**)로 표시합니다. 이미 열려 있는 파일 탭은 기존 레이아웃을 유지합니다. |
| **Compact indentation** | 계정 | 꺼짐 | 양쪽 사이드바의 트리에서 단계별 들여쓰기를 16픽셀에서 8픽셀로 줄입니다. 그만큼 긴 제목이 표시되는 공간이 넓어집니다. |
| **Custom UI fonts** | 계정 | 꺼짐 | 앱에 직접 지정한 글꼴을 사용합니다. |
| **UI font stack** | 계정 | 비어 있음 | 앱에 사용할 글꼴의 목록입니다. **Custom UI fonts**가 켜져 있을 때 나타납니다. |
| **Custom monospace fonts** | 계정 | 꺼짐 | 터미널과 코드에 직접 지정한 글꼴을 사용합니다. |
| **Monospace font stack** | 계정 | 비어 있음 | 터미널과 코드에 사용할 글꼴의 목록입니다. **Custom monospace fonts**가 켜져 있을 때 나타납니다. |

LeapMux는 목록의 글꼴 중에서 기기에 있는 첫 번째 글꼴을 사용합니다. 글꼴을 끌면 목록에서의 위치가 바뀌고, 두 번 클릭하면 이름을 편집할 수 있습니다. 목록에는 글꼴을 32개까지 넣을 수 있습니다.

LeapMux는 직접 지정한 고정폭 글꼴 다음으로 내장된 **Hack NF** 글꼴을 사용합니다. 따라서 Nerd Font의 아이콘은 별도의 설정 없이도 제대로 표시됩니다.

## 알림(Notifications) {#notifications}

| 설정 | 적용 범위 | 기본값 | 하는 일 |
| --- | --- | --- | --- |
| **Turn-end sound** | 계정 | **Ding dong** | 에이전트가 턴을 끝내거나, 응답을 기다리거나, 종료될 때 소리를 냅니다. |
| **Turn-end volume** | 계정 | 100% | 그 소리의 크기를 정합니다. |
| **Desktop notifications** | 이 기기 | 꺼짐 | 운영체제의 알림을 표시합니다. 이 설정을 켤 때 LeapMux가 권한을 요청합니다. |
| **Web Push** | 이 기기(Worker별) | 꺼짐 | LeapMux가 닫혀 있는 동안 구독한 각 Worker에서 암호화된 브라우저 푸시 알림을 직접 보냅니다. |
| **Messaging channels** | 계정 | 없음 | Slack, Discord, 또는 Telegram 봇을 연결해 알림을 받고, 시크릿을 요구하지 않는 승인 요청과 질문에 원격으로 응답합니다. |

LeapMux가 매번 소리를 내는 것은 아닙니다.

- 마지막으로 사용한 창에서만 소리가 납니다. 다른 기기에서는 소리가 나지 않습니다.
- 소리는 1분에 최대 한 번만 납니다.
- 에이전트가 도구를 사용하지 않은 턴에서는 소리가 나지 않습니다. 하위 에이전트나 음소거된 탭도 소리를 내지 않습니다. 위임된 탭은 턴이 끝나도 소리를 내지 않으며, 상위 탭이 중지되거나 유휴 상태로 남아 있어 대기 중인 질문이나 승인 요청이 사용자에게 전달될 때만 소리를 냅니다([탭 알림](/docs/workspace/tabs/#tab-notifications) 참고).

**Desktop notifications**가 켜져 있으면 다음 두 경우에 알림이 표시됩니다.

- 터미널 알림(OSC 9, 777 또는 99)은 그 터미널이 화면에 보이지 않고 알림 모드가 **Normal**일 때 운영체제 알림을 표시합니다. 터미널 벨은 표시하지 않습니다.
- `leapmux notify` 명령은 LeapMux 창이 숨겨져 있는 동안 운영체제 알림을 표시하지만, 알림을 보낸 탭이 **Muted**이면 표시하지 않습니다.

**Desktop notifications**가 꺼져 있으면 LeapMux는 이런 메시지를 자체 창에 표시합니다.

특정 Worker에 대해 **Web Push**를 켜면, 해당 기기에서 LeapMux가 닫혀 있을 때도 승인 요청, 질문, 실패한 자동화, 턴 오류, 또는 `leapmux notify`가 발생할 때마다 그 Worker가 RFC 8291로 암호화된 푸시 알림을 브라우저의 푸시 서비스로 직접 보냅니다. 푸시 알림을 클릭하면 해당 LeapMux 탭으로 이동하거나 그 탭이 열립니다. **Preferences → Notifications**에서 Worker별로 구독하거나 구독을 해제할 수 있으며, `leapmux notification push list`, `test`, `remove`로 구독을 관리할 수 있습니다.

**Messaging channels**를 사용하면 사용자의 Worker가 암호화된(sealed) 채널 설정을 계정 전체에서 공유합니다. **Add Channel…**\ 를 클릭해 Slack(`xoxb-`와 `xapp-` 토큰을 쓰는 Socket Mode), Discord(Gateway 봇 토큰), 또는 Telegram(롱폴링 봇 토큰과 채팅 ID)을 연결하고, 채널로 전달할 이벤트를 선택한 뒤, 승인 요청을 승인하거나 거부할 수 있는 플랫폼 사용자 ID 목록을 지정하세요. 채널마다 한 번에 온라인 상태인 Worker 하나만 활성 Hub 리스너 임대(lease)를 보유합니다. 선택 항목인 **Preferred listener Worker**가 온라인이면 그 Worker가 담당하고, 연결이 끊어지면 자동으로 다른 Worker로 전환됩니다. 시크릿을 요구하는 요청에는 승인이나 거부 버튼 없이 링크만 전송됩니다. 채널은 앱이나 `leapmux notification channel list`, `create`, `update`, `test`, `delete` 명령으로 관리하세요.

{{< screenshot src="preferences-notifications" alt="Preferences의 Notifications 패널. Turn-end sound, Desktop notifications, Worker별 Web Push 구독, 계정 전체 Messaging channels가 표시되어 있습니다." caption="Worker별 Web Push 구독과 계정 전체 Slack, Discord, Telegram 메시징 채널을 설정할 수 있습니다." >}}

## 채팅과 컴포저(Chat & Composer) {#chat--composer}

컴포저는 채팅 아래에 있는 메시지 입력란입니다.

| 설정 | 적용 범위 | 기본값 | 하는 일 |
| --- | --- | --- | --- |
| **Expand agent thoughts** | 계정 | 켜짐 | 에이전트의 추론 과정을 접지 않고 펼쳐서 표시합니다. |
| **Show hidden messages** | 계정 | 꺼짐 | LeapMux가 평소에 숨기는 내부 메시지를 표시합니다. |
| **Enter key behavior** | 이 기기 | `⌘Enter` / `Ctrl+Enter`로 보내기 | 메시지를 보내는 키를 선택합니다. |
| **Send and steer** | 계정 | 켜짐 | 메시지를 대기열이 아니라 진행 중인 턴에 보냅니다. |
| **Composer status bar** | 계정 | 켜짐 | 컴포저 아래에 브랜치, 모델, 추론 강도, 모드를 표시합니다. |

각 선택에 따라 키가 하는 일은 [키보드 단축키](/docs/preferences/keyboard-shortcuts/#send-a-message)에 나와 있습니다.

이 설정은 사용하는 위치에서도 바꿀 수 있습니다.

- **Expand Agent Thoughts**와 **Show Hidden Messages**는 탭 표시줄에 있습니다. 새 탭 버튼 옆의 화살표(**More Options**)를 클릭하고 **Advanced** 아래를 확인하세요.
- 나머지 세 설정은 컴포저의 **+** 메뉴에 있습니다. 이 메뉴에서 **Enter key behavior**의 이름은 macOS에서는 **Send with ⌘⏎**, Windows와 Linux에서는 **Send with Ctrl+⏎**\ 이고, **Composer status bar**의 이름은 **Show Status Bar**입니다.

## 에이전트(Agents) {#agents}

이 카테고리에서는 새 에이전트의 기본 에이전트, 모델, 추론 강도, 권한을 설정하고, 컴퓨터마다 각 코딩 에이전트가 시작할 수 있는지 점검합니다.

{{< screenshot src="preferences-agents" alt="Preferences의 Agents 패널. 위쪽에 New agent tabs, Agents that an agent opens, New automations 행이 있는 Launch defaults가 표시되고, 아래쪽에 온라인 컴퓨터와 오프라인 컴퓨터가 있는 Agents on your Workers가 표시됩니다." caption="위쪽에서 시작 기본값을 정하고, 아래쪽에서 온라인 컴퓨터를 펼쳐 설치된 에이전트를 점검하세요." >}}

### 시작 기본값 {#launch-defaults}

**Launch defaults**는 모든 컴퓨터에서 새 에이전트의 시작 에이전트, 모델, 추론 강도, 권한을 설정합니다. 이 값은 컴퓨터의 공유 계정 저장소에 저장되므로, 설정을 바꾸려면 컴퓨터가 한 대 이상 온라인이어야 합니다. [시작 기본값](/docs/agents/permissions/#launch-defaults)을 참고하세요.

| 설정 | 기본값 | 하는 일 |
| --- | --- | --- |
| **New agent tabs** | **Smart** 권한 | 런처나 `leapmux agent open`으로 직접 여는 에이전트의 기본 에이전트, 모델, 추론 강도, 권한을 설정합니다. |
| **Agents that an agent opens** | **Smart** 권한 | 다른 에이전트가 여는 하위 탭의 에이전트와 검토 에이전트의 기본값을 설정합니다. |
| **New automations** | **Smart** 권한 | **New Automation** 양식의 에이전트, 모델, 추론 강도, 권한을 미리 채웁니다. 기존 자동화는 바뀌지 않습니다. |

각 행에서는 선택 사항인 에이전트와 모델 선택기, 선택 사항인 추론 강도 칩(에이전트를 선택하면 활성화됩니다), 그리고 **Agent’s Default**, **Smart**, 또는 **Bypass** 권한을 설정할 수 있습니다. 컴퓨터가 두 대 이상 온라인이면 **Models from**으로 다른 컴퓨터의 모델을 확인할 수 있습니다. **Smart** 모드가 없는 프로그램은 **Smart**가 선택되어 있어도 자체 기본값으로 시작합니다.

### Worker의 에이전트(Agents on your Workers) {#agents-on-your-workers}

- 온라인 컴퓨터를 펼쳐 설치된 에이전트를 점검하거나, **Check All**을 클릭해 모든 온라인 컴퓨터를 점검하세요.
- 각 에이전트 행에는 준비 상태, 버전, 셸 별칭 또는 실행 파일 경로, 로그인 상태, 관련 환경 변수, 사용할 수 있는 모델이 표시되며, 실행을 막는 원인이 있으면 힌트도 함께 표시됩니다.
- 에이전트에 로그인해야 한다면 해당 명령 옆의 **Run in Terminal**을 클릭하세요. 해당 Worker에서 에이전트 프로그램이 열립니다. 터미널은 환경설정 옆의 플로팅 창으로 열리며, 명령이 끝나면 상태가 자동으로 다시 검사됩니다.
- 점검을 다시 실행하려면 컴퓨터나 개별 에이전트에서 **Check Again**을 클릭하고, 민감한 정보를 가리고 컴퓨터 이름을 뺀 보고서를 복사하려면 **Copy Report**를 클릭하세요.

점검은 모델에 메시지를 보내지 않고 각 에이전트의 프로그램을 시작했다가 다시 중지합니다. Hermes를 점검하면 게이트웨이가 시작될 수 있으며, 그 게이트웨이는 계속 실행됩니다.

## 메모리(Memory) {#memory}

에이전트의 [공유 메모리](/docs/workspace/shared-memory/)에 대한 설정입니다. 이 설정은 사용자의 컴퓨터에 저장되므로, 바꾸려면 컴퓨터가 한 대 이상 온라인이어야 합니다. 설정은 계정 전체에 적용됩니다.

| 설정 | 기본값 | 하는 일 |
| --- | --- | --- |
| **Shared memory** | 꺼짐 | LeapMux의 에이전트가 메모리 하나를 함께 쓰게 합니다. 켜면 Claude Code, Codex, Muse Code는 LeapMux에서 자체 메모리 없이 시작됩니다. |
| **Agent memories** | | 에이전트 프로그램이 사용자의 컴퓨터에 저장한 메모나 내보낸 파일을 가져옵니다. |
| **Where LeapMux keeps it** | | 컴퓨터마다 사본이 최신 상태인지 보여 줍니다. |
| **Entries** | | 메모리를 엽니다. |

## 검색(Search) {#search}

이 컨트롤은 각 Worker의 로컬 [검색 인덱스](/docs/workspace/search/)를 관리합니다. 각 Worker는 다시 만들 수 있는 자체 인덱스 파일을 저장하고 자체 할당량을 적용합니다.

| 컨트롤 | 기본값 | 하는 일 |
| --- | --- | --- |
| **Docs (MiB)** | 512 MiB | 해당 Worker에서 인덱싱된 채팅과 아티팩트의 최대 디스크 용량을 설정합니다. |
| **Code (MiB)** | 1024 MiB | 해당 Worker에서 인덱싱된 워크스페이스 코드 루트의 최대 디스크 용량을 설정합니다. |
| **Save Quotas** | | 변경한 디스크 용량 한도를 해당 Worker에 적용합니다. |
| **Pause Indexing** / **Resume Indexing** | 실행 중 | 해당 Worker의 백그라운드 인덱싱을 일시 정지하거나 재개합니다. 일시 정지 중에도 삭제 시 인덱스 데이터 제거는 계속 진행됩니다. |
| **Rebuild Index** | | 원본 데이터에서 Worker의 문서 인덱스와 코드 인덱스를 다시 만듭니다. |
| **Forget** | | 인덱싱된 코드 루트 하나를 제외하고 해당 Worker에 캐시된 코드 항목을 삭제합니다. |
| **Clear Search Data…** | | 확인을 요청한 뒤 해당 Worker에서 인덱싱된 모든 검색 데이터를 삭제합니다. |

## 개발자 도구(Developer Tools) {#developer-tools}

이 카테고리는 각 컴퓨터에 두 가지를 설치합니다.

- **Terminal:** LeapMux 밖의 터미널에서 쓸 `leapmux` 명령과 셸 자동 완성입니다. LeapMux의 터미널에서는 이 스위치를 켜지 않아도 명령을 사용할 수 있습니다.
- **Coding agents:** 에이전트에 LeapMux 사용법을 가르치는 [Agent Skills](/docs/cli/agent-skills/)입니다. LeapMux 탭과 LeapMux 밖의 터미널에서 모두 작동합니다.

**Show setup reminders**는 계정에서 기본적으로 켜져 있습니다. 연결된 컴퓨터에 개발자 도구를 설정하거나 복구해야 하면 LeapMux가 배너를 표시합니다. 배너의 ×를 클릭해 알림을 잠시 멈추거나 끌 수 있습니다.

**Review…**\ 를 선택하거나 대화 상자에서 배너 닫기를 확정하면 같은 계정으로 연결된 다른 브라우저와 데스크톱 앱에서도 현재 배너가 닫힙니다. 다른 기기에 따로 지정한 설정은 바뀌지 않습니다. 새 세션이 시작되면 LeapMux가 표시할 알림이 있는지 다시 확인합니다.

- **Remind Me Later**를 선택하면 이 기기에서 24시간 동안 배너가 표시되지 않습니다. 페이지를 새로고침하거나 앱을 다시 시작해도 마찬가지입니다. 스위치는 그대로 유지됩니다.
- **Turn Off on This Device**를 선택하면 이 기기에서만 알림이 꺼집니다.
- **Turn Off for Account**를 선택하면 계정 기본값이 바뀌고 이 기기에 따로 지정한 알림 설정이 삭제됩니다. 다른 기기에 따로 지정한 알림 설정은 그대로 유지됩니다.

알림을 끈 후 다시 받으려면 **Show setup reminders**를 켜세요.

연결된 Worker를 펼치고 `leapmux setup` 옆의 **Run in Terminal**을 클릭하세요. 해당 컴퓨터의 변경 사항을 검토할 수 있습니다. 터미널은 환경설정 옆의 플로팅 창으로 열리며, 명령이 끝나면 상태가 자동으로 다시 검사됩니다.

**Developer Tools** 옆의 점은 어떤 컴퓨터에 복구가 필요한 항목이 있다는 뜻입니다. 카테고리를 열어 확인하세요. 설정과 복구 방법은 [개발자 도구 설정하기](/docs/cli/developer-tools/)에서 설명합니다.

## 터미널(Terminal) {#terminal}

| 설정 | 적용 범위 | 기본값 | 하는 일 |
| --- | --- | --- | --- |
| **Terminal font size** | 계정 | 14 px | 모든 터미널의 글자 크기를 정합니다. 범위는 6 px에서 100 px까지입니다. |
| **Terminal background opacity** | 계정 | 0.9 | 배경이 뒤를 가리는 정도를 정합니다. 범위는 0.05에서 1까지입니다. 글자는 투명해지지 않습니다. |
| **See-through terminals** | 계정 | 켜짐 | LeapMux 뒤에 있는 창과 배경 화면이 터미널 탭 너머로 비쳐 보이게 합니다. LeapMux Desktop에만 있습니다. |
| **Quake terminal position** | 계정 | **Top** | Quake 터미널이 열리는 가장자리를 정합니다. |
| **Quake terminal size** | 계정 | 65% | Quake 터미널이 가운데 영역을 얼마나 덮을지 정합니다. 범위는 20%에서 100%까지입니다. |
| **Quake terminal animation** | 계정 | 200 ms | Quake 터미널이 열리거나 닫히는 데 걸리는 시간을 정합니다. 범위는 0 ms에서 2000 ms까지입니다. |
| **Terminal renderer** | 이 기기 | **Auto** | 앱이 터미널 글자를 그리는 방식을 선택합니다. 그래픽 프로세서를 사용하거나(**WebGL**) 페이지의 텍스트로 표시합니다(**DOM**). |

**See-through terminals**가 켜져 있으면, 터미널 탭 뒤가 얼마나 비쳐 보일지는 **Terminal background opacity**로 정합니다. 값을 낮출수록 뒤가 더 잘 보이고, 1로 설정하면 배경이 불투명해집니다. 상태 줄이나 diff의 배경색처럼 프로그램이 글자에 지정한 배경색은 투명해지지 않습니다. 웹 브라우저에서는 창 뒤가 비쳐 보이게 할 수 없으므로, 이 설정은 LeapMux Desktop에만 나타납니다. Linux에서는 Wayland를 사용하면 나타납니다. X11에서는 LeapMux Desktop을 시작할 때 컴포지터가 실행 중이어야 나타납니다. 컴포지터는 여러 창을 하나의 화면으로 합성하는 프로그램입니다.

[Quake 터미널](/docs/workspace/terminals/)은 ``⌃` `` / ``Ctrl+` ``으로 어떤 탭 위에서든 열고 닫는 셸입니다. 시스템 설정에서 동작 줄이기가 켜져 있으면 애니메이션 없이 열립니다.

**Auto**는 WebGL을 사용합니다. 단, Linux의 LeapMux Desktop에서는 DOM을 사용합니다. 변경은 터미널이 열릴 때 적용되므로, 열려 있는 터미널에 적용하려면 페이지를 새로고침하세요.

## 데스크톱(Desktop) {#desktop}

이 카테고리는 LeapMux Desktop에만 나타납니다.

| 설정 | 적용 범위 | 기본값 | 하는 일 |
| --- | --- | --- | --- |
| **Menu bar icon**(macOS), **Tray icon**(Windows와 Linux) | 계정 | 꺼짐 | 아이콘을 표시하고, 열린 창이 없을 때도 LeapMux를 사용할 수 있게 합니다. |
| **When you close the window** | 계정 | **Hide to the menu bar** 또는 **Hide to the tray** | 창을 숨기거나 LeapMux를 종료합니다. 아이콘이 켜져 있을 때 나타납니다. |
| **When you minimize the window** | 계정 | **Keep in the Dock** 또는 **Keep in the taskbar** | 최소화한 창이 들어갈 위치를 선택합니다. 아이콘이 켜져 있을 때 나타납니다. |
| **Start at login** | 계정 | 꺼짐 | 컴퓨터에 로그인할 때 LeapMux를 시작합니다. |
| **Window at login** | 계정 | **Show the window** | 로그인할 때 LeapMux가 시작되면 창을 표시하거나 숨깁니다. 아이콘이 꺼져 있으면 숨긴 창은 최소화된 상태로 시작됩니다. **Start at login**이 켜져 있을 때 나타납니다. |
| **Run local Worker on this device** | 이 기기 | 꺼짐 | 원격 Hub를 사용하는 동안 이 컴퓨터에서 에이전트와 터미널을 실행합니다. Distributed 모드에서만 나타납니다. |
| **Let agents on your other machines use this computer** | 이 기기 | 켜짐 | 내 다른 컴퓨터의 에이전트와 터미널이 이 컴퓨터의 로컬 Worker를 사용할 수 있게 합니다. Distributed 모드에서만 나타납니다. |
| **Interactive SSH authentication** | 이 기기 | 켜짐 | LeapMux가 암호 문구(passphrase), 비밀번호, 보안 키를 요청할 수 있게 합니다. |

{{< callout type="warning" >}}
아이콘이 꺼져 있을 때 창을 닫으면 LeapMux가 종료됩니다. 그러면 LeapMux Desktop이 이 컴퓨터에서 실행하는 에이전트와 터미널도 중지됩니다. [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)을 참고하세요.
{{< /callout >}}

### 원격 Hub를 사용하면서 이 컴퓨터에서 에이전트 실행하기 {#run-agents-on-this-computer-while-you-use-a-remote-hub}

Worker는 컴퓨터에서 에이전트와 터미널을 실행하는 프로그램입니다. Distributed 모드에서 LeapMux Desktop은 다른 컴퓨터의 Hub에 연결하며, 스스로 에이전트를 실행하지 않습니다. 이 컴퓨터도 사용하려면 다음과 같이 하세요.

1. **Preferences → Desktop**을 여세요.
2. **Run local Worker on this device**를 켜세요. LeapMux가 먼저 [본인 확인](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)을 요청할 수 있습니다.
3. macOS에서 로컬 Worker가 보호된 폴더에 접근해야 한다면 **Open Settings**를 클릭하고 **LeapMux Desktop**에 [전체 디스크 접근 권한(Full Disk Access)을 부여하세요](/docs/getting-started/operating-system-permissions/#full-disk-access). 그런 다음 LeapMux Desktop을 종료하고 다시 여세요.

스위치 옆의 상태에 Worker가 연결되었는지 표시됩니다. 연결되면 이 컴퓨터가 사이드바의 **Workers** 섹션에 나타납니다.

로컬 Worker는 스위치를 끄거나, LeapMux에서 로그아웃하거나, 모드를 바꾸거나, LeapMux Desktop을 종료하면 중지됩니다. 에이전트나 터미널이 아직 작업 중이거나 [사이드 채팅](/docs/agents/side-chats/)이 아직 답변 중이면 LeapMux가 먼저 묻습니다. Worker의 메뉴에 있는 **Stop Worker…**\ 를 선택해도 스위치가 꺼집니다.

로컬 Worker가 실행되는 동안에는 내 다른 컴퓨터의 에이전트와 터미널도 이 컴퓨터를 사용할 수 있습니다. 이 컴퓨터의 파일을 읽고, 터미널을 열고, 에이전트를 시작할 수 있습니다. 이런 접근을 막으려면 **Let agents on your other machines use this computer**를 끄세요. 변경은 바로 적용되며, 이 컴퓨터의 에이전트는 계속 실행됩니다. 이 설정은 로컬 Worker를 켜기 전에도 바꿀 수 있습니다. 이 설정으로 막을 수 없는 것은 [내 다른 Worker의 접근 차단하기](/docs/self-hosting/managing-workers/#refuse-your-other-workers)에 나와 있습니다.

### SSH 키를 잠금 해제 상태로 유지할 시간 선택하기 {#choose-how-long-leapmux-keeps-an-ssh-key-unlocked}

다음 설정은 **Interactive SSH authentication**에 속합니다. 이 컴퓨터에서 [SSH로 컴퓨터를 추가할](/docs/machines/ssh-hosts/) 때 적용됩니다.

| 설정 | 적용 범위 | 기본값 | 하는 일 |
| --- | --- | --- | --- |
| **Idle timeout** | 이 기기 | 4시간 | 연결된 컴퓨터가 이 시간 동안 한 번도 사용하지 않은 키를 잠급니다. 15분, 1시간, 4시간, 또는 앱을 종료할 때까지 중에서 선택할 수 있습니다. |
| **Maximum key lifetime** | 이 기기 | 12시간 | 컴퓨터가 키를 사용하고 있어도 이 시간이 지나면 키를 잠급니다. 4시간, 8시간, 12시간, 또는 앱을 종료할 때까지 중에서 선택할 수 있습니다. |
| **Lock on sleep or screen lock** | 이 기기 | 꺼짐 | 컴퓨터가 절전 모드로 들어가거나 화면이 잠길 때 모든 키를 잠급니다. |

직접 입력한 비밀번호에도 같은 규칙이 적용됩니다. 키가 잠겨도 이미 연결된 컴퓨터의 연결은 유지되며, 다음에 연결할 때 LeapMux가 다시 묻습니다.

**Lock Now**는 모든 키를 바로 잠급니다. 운영체제의 비밀번호 저장소에 저장한 비밀번호는 삭제하지 않습니다.

LeapMux가 암호 문구(passphrase)나 비밀번호를 묻는 대화 상자를 표시하려면 OpenSSH 8.5 이상이 필요합니다. **Diagnostics**에는 LeapMux가 찾은 버전이 표시됩니다.

## 파일과 애플리케이션(Files & Applications) {#files--applications}

| 설정 | 적용 범위 | 기본값 | 하는 일 |
| --- | --- | --- | --- |
| **Preferred application** | 이 기기 | 비어 있음 | 폴더를 열 편집기나 파일 관리자를 정합니다. LeapMux Desktop에만 있습니다. |
| **Reveal after download** | 이 기기 | 켜짐 | 다운로드한 파일을 파일 관리자에서 보여 줍니다. LeapMux Desktop에만 있습니다. |
| **Hidden files in directory picker** | 계정 | 켜짐 | 폴더를 선택할 때 이름이 점으로 시작하는 파일을 표시합니다. |
| **Confirm before opening untrusted links** | 계정 | 켜짐 | 표시 텍스트가 주소와 다르거나 암호화되지 않은 `http` 링크를 열기 전에 확인합니다. `http(s)` 외의 스킴은 계속 차단됩니다. |
| **Trusted link domains** | 계정 | 주요 개발자 도메인 | 목록에 있는 도메인의 `https` 링크를 확인 없이 바로 엽니다. 와일드카드(`*.example.com`)는 하위 도메인에만 일치합니다. **Reset to Defaults**로 초기 목록을 복원하거나 **Clear List**로 모든 신뢰할 수 없는 링크에서 확인하도록 설정합니다. |

### 편집기에서 폴더 열기 {#open-a-folder-in-your-editor}

1. 제목 표시줄에서 **Open In…**\ 을 클릭하세요.
2. 애플리케이션을 선택하세요. LeapMux가 현재 탭의 폴더를 그 애플리케이션에서 열고, 이 선택을 **Preferred application**으로 기억합니다.

이제부터 버튼에 그 애플리케이션의 이름이 표시됩니다. 현재 탭의 폴더를 열려면 이 버튼을 클릭하거나 `⇧⌘E` / `Ctrl+Shift+E`를 누르세요.

- 다른 애플리케이션을 사용하려면 버튼 옆의 화살표를 클릭하고 선택하세요.
- 애플리케이션을 설치한 뒤에는 같은 메뉴에서 **Refresh App List**를 클릭하세요.
- 애플리케이션을 선택하기 전에 단축키를 누르면, LeapMux는 처음 찾은 편집기를 사용합니다.
- **Preferred application** 필드에는 `vscode` 같은 ID를 입력합니다.

탭이 이 컴퓨터에서 실행되어야 합니다. LeapMux Desktop은 다른 컴퓨터의 폴더를 열 수 없습니다.

## 사용량(Usage) {#usage}

이 설정은 사이드바의 **Usage** 섹션과 Usage 탭을 제어합니다. 표시되는 숫자는 [사용량과 한도](/docs/agents/usage/)에서 설명합니다.

| 설정 | 적용 범위 | 기본값 | 하는 일 |
| --- | --- | --- | --- |
| **Usage section in the sidebar** | 이 기기 | 켜짐 | 사이드바에 **Usage** 섹션을 표시합니다. |
| **Quota pace mode** | 이 기기 | **Workday (Mon–Fri)** | 현재 한도 사용량을 평일에만, 또는 모든 요일에 고르게 사용했을 때의 사용량과 비교합니다. |
| **Redact account identifiers** | 이 기기 | 꺼짐 | Usage 화면과 내보낸 파일에서 이메일, 조직, 폴더 이름을 숨깁니다. |
| **Worker history retention & local CLI scanning** | 컴퓨터 하나 | 92일, 스캔 안 함 | 컴퓨터가 사용 기록을 보관하는 기간과, 읽어 들일 에이전트 기록을 정합니다. |
| **Model pricing overrides** | 온라인 상태인 컴퓨터 | 없음 | 모델의 가격을 토큰 100만 개당 USD로 직접 정하거나, 다른 모델의 가격을 사용합니다. |

컴퓨터의 기록 설정을 바꾸려면 다음과 같이 하세요.

1. 컴퓨터를 선택하세요.
2. 일수를 입력하세요. `0`을 입력하면 기록을 기간 제한 없이 보관합니다.
3. 에이전트가 직접 남긴 기록을 LeapMux가 읽어도 된다면 해당 에이전트를 선택하세요. 그러면 사용자가 LeapMux 밖에서 한 작업도 집계에 포함됩니다.
4. **Save Worker**를 클릭하세요. 모든 곳에서 같은 값을 사용하려면 대신 **Apply to All Online Workers**를 클릭하세요.

오프라인 상태인 컴퓨터에는 변경이 적용되지 않습니다. 건너뛴 컴퓨터는 LeapMux가 알려 줍니다.

## 키보드 단축키(Keyboard Shortcuts) {#keyboard-shortcuts}

이 카테고리에서는 LeapMux 명령의 단축키를 바꿉니다. 기본값과 절차는 [키보드 단축키](/docs/preferences/keyboard-shortcuts/)를 참고하세요.

## 고급(Advanced) {#advanced}

| 설정 | 적용 범위 | 기본값 | 하는 일 |
| --- | --- | --- | --- |
| **Debug logging** | 계정 | 꺼짐 | 브라우저 또는 LeapMux Desktop의 콘솔에 자세한 메시지를 기록합니다. |
| **When you log out** | 이 기기 | **Ask** | 보내지 않은 메시지나 닫은 탭처럼 이 기기에 저장된 내 계정의 데이터를 로그아웃할 때 그대로 둘지, 삭제할지, 매번 물을지 선택합니다. |
| **Trusted Worker keys** | 이 기기 | 비어 있음 | 이 기기가 키를 신뢰하는 컴퓨터를 각 키의 SHA-256 값과 함께 나열합니다. |
| **Reset all browser overrides** | 이 기기 | 없음 | 이 기기에서 따로 지정한 값을 삭제하고, 이 브라우저나 앱의 설정을 기본값으로 되돌립니다. |

**When you log out**은 로그인해서 사용하는 곳에만 나타납니다. 따라서 Solo 모드의 LeapMux Desktop에는 없습니다. **Log Out** 대화 상자의 **Don't ask again** 체크박스로도 이 설정이 바뀝니다. LeapMux가 삭제하는 것과 남기는 것은 [암호화와 데이터](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out)에 나와 있습니다.

**Trusted Worker keys**의 키는 키가 바뀐 이유를 알 때만 제거하세요. [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/)를 참고하세요.

**Reset Overrides**는 다음 값을 바꾸지 않습니다.

- 계정의 값
- 신뢰하는 키
- LeapMux Desktop의 **Run local Worker on this device**, **Let agents on your other machines use this computer**, **Interactive SSH authentication**
- LeapMux가 각 컴퓨터(Worker)에 저장하는 값

## 관리(Administration) {#administration}

**Administration** 카테고리는 LeapMux의 서버 구성 요소인 Hub의 설정을 바꾸며, 변경 사항은 Hub를 사용하는 모든 사람에게 적용됩니다. 관리자에게만 표시됩니다.

- **Solo 모드의 LeapMux Desktop:** 사용자가 관리자이며, 이 카테고리는 항상 잠금 해제되어 있습니다.
- **웹 브라우저 또는 다른 컴퓨터의 Hub:** **Unlock Administration…**\ 을 클릭하고 본인 확인을 하세요. 이 확인의 유효 시간이 끝나면 LeapMux가 카테고리를 다시 잠급니다. `leapmux up`에서는 사용자가 관리자입니다.

필요한 카테고리는 하려는 일에 따라 다릅니다.

- 휴대폰에서 LeapMux를 열려면 **Network Access**만 있으면 됩니다. [휴대폰이나 다른 컴퓨터에서 사용하기](/docs/machines/phone-and-other-devices/)를 참고하세요.
- 다른 모든 카테고리는 [설정](/docs/self-hosting/configuration/)을 참고하세요.

## 스크립트에서 설정 바꾸기 {#change-a-setting-from-a-script}

`leapmux settings list`는 계정 설정을 출력합니다. `leapmux settings set <key> <value>`는 설정 하나를 바꿉니다. 이 명령은 [명령 참조](/docs/reference/commands/auth-and-session/)에 나와 있습니다. 이 기기에 적용되는 설정에는 명령이 없습니다.
