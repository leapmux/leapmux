---
title: "컴퓨터 탭"
description: "Worker가 실행되는 컴퓨터의 데스크톱을 에이전트 옆에 스트리밍하고, 에이전트와 제어권을 공유하며, 시크릿을 비공개로 입력하고, 요소를 가리켜 질문합니다."
type: docs
weight: 11
source_blob: e96e55118366ea459656a880a4afc002bd928a69
---

**Computer tab**(컴퓨터 탭)은 Worker가 실행되는 컴퓨터의 데스크톱을 에이전트 옆에 표시합니다. 사용자와 에이전트가 탭을 함께 쓰며, 한쪽이 데스크톱을 제어하는 동안 다른 쪽은 지켜봅니다.

{{< screenshot src="computer-agent-control" alt="애플리케이션에 청구서 목록이 표시된 데스크톱을 보여 주는 컴퓨터 탭. 데스크톱 위의 줄에는 이 컴퓨터를 제어하는 에이전트가 표시되고, 그 옆에 Take Control 버튼이 있습니다. 에이전트의 커서는 애플리케이션의 Export CSV 버튼 위에 있습니다." caption="에이전트가 데스크톱에서 작업하고 있습니다. 제어권을 가져올 때까지는 지켜볼 수만 있습니다." >}}

Computer Use는 모든 Worker에서 기본적으로 꺼져 있습니다. 켜려면 먼저 [Worker가 실행되는 컴퓨터를 설정하세요](/docs/workspace/computer-setup/).

## 컴퓨터 탭 열기 {#open-a-computer-tab}

1. [탭 표시줄](/docs/workspace/open-a-tab/)에서 **New Computer**를 클릭하거나 `⇧⌘U` / `Ctrl+Shift+U`를 누르세요.
2. Worker(**Host Worker**)와 세션 모드(**Session mode**)를 선택하고 **Open Computer**를 클릭하세요.

| 세션 모드 | 표시되는 내용 | 쓸 수 있는 환경 |
| --- | --- | --- |
| **Physical** | 로그인한 사용자의 데스크톱을 표시합니다. Worker 하나에서 이런 탭은 한 번에 하나만 쓸 수 있습니다. | macOS, Windows, X11을 쓰는 Linux. Wayland에서는 쓸 수 없습니다. |
| **Virtual** | 화면이 없는 격리된 데스크톱 | Linux에서만 가능(Linux의 기본값) |

물리 데스크톱을 열기 전에, 에이전트나 탭을 원격으로 보는 다른 사람에게 보여서는 안 되는 것을 닫으세요. 무엇이 보이는지는 [시크릿 보호하기](#protect-your-secrets)에서 설명합니다.

가상 데스크톱은 빈 상태로 시작합니다. 그 안의 애플리케이션은 별도의 설정을 쓰며, 사용자의 로그인 정보가 없습니다. 그곳의 프로그램은 에이전트가 시작합니다.

## 제어권 공유와 반환 {#share-control-and-hand-it-back}

데스크톱 위의 줄에 누구에게 제어권이 있는지 표시됩니다.

| 문구 | 할 수 있는 일 |
| --- | --- |
| **An agent controls this computer.** | 지켜봅니다. |
| **You control this computer. Agents wait.** | 데스크톱을 사용합니다. 에이전트는 조작할 수 없지만 화면은 계속 읽을 수 있습니다. |
| **Local user controls this computer. Remote actions are paused.** | 지켜보거나, 제어권을 가져오거나, 에이전트에게 넘깁니다. |
| **Nobody controls this virtual desktop. The agent can start at any time.** | 지켜보거나 제어권을 가져옵니다. |

새 탭에서 물리 데스크톱의 제어권은 로컬 사용자, 즉 Worker가 실행되는 컴퓨터 앞에 있는 사람에게 있습니다. 가상 데스크톱 앞에는 아무도 없으므로, 사용자가 클릭하지 않아도 에이전트가 그곳에서 작업합니다.

- **Take Control**은 에이전트가 조작하는 중에도 즉시 작동합니다.
- **Resume Agent**는 **To:**\ 에서 선택한 에이전트에게 제어권을 넘깁니다. 가상 데스크톱에서는 에이전트가 사용자에게 도움을 요청한 뒤에만 이 버튼을 클릭해야 합니다.
- **Hand Back**은 **To:**\ 의 에이전트에게 제어권을 넘깁니다. 선택한 에이전트가 없으면 물리 데스크톱의 제어권은 로컬 사용자에게 있고, 가상 데스크톱의 제어권은 아무에게도 없습니다.

{{< screenshot src="computer-user-control" alt="데스크톱 위의 줄에 “You control this computer. Agents wait.”라는 문구가 있고, 그 옆에 Private Entry와 Hand Back 버튼이 있습니다." caption="제어권을 가져오면 이 줄에 Private Entry와 Hand Back이 표시됩니다." >}}

에이전트가 5분 동안 요청을 보내지 않으면 제어권을 잃습니다. 물리 데스크톱에서 제어권을 다시 넘기려면 **Resume Agent**를 클릭하세요. 가상 데스크톱에서는 에이전트가 다음 동작을 할 때 제어권을 다시 가져갑니다. 사용자에게 제어권이 있는 동안 탭을 보던 화면을 닫으면, 사용자는 5분 뒤에 제어권을 잃습니다. 그러면 가상 데스크톱에서는 에이전트가 다시 조작할 수 있습니다.

**To:**\ 에서 다른 에이전트를 선택하면, 이전 에이전트는 즉시 제어권을 잃고 화면은 계속 표시됩니다. 물리 데스크톱에서는 **Resume Agent**를 클릭해야 새로 선택한 에이전트가 시작합니다. 가상 데스크톱에서는 사용자가 클릭하지 않아도 새로 선택한 에이전트가 시작할 수 있습니다.

사용자에게 제어권이 있거나, 사용자가 Private Entry를 사용하거나 녹화하는 동안에는 어떤 에이전트도 탭을 닫거나 탭의 에이전트를 다른 에이전트로 바꿀 수 없습니다. LeapMux의 터미널 탭에서 실행하는 `leapmux` 명령도 마찬가지입니다.

한 탭을 보여 주는 모든 화면에는 같은 디스플레이가 표시됩니다. 사용자에게 제어권이 있는 동안에는 제어권을 가져온 화면에서만 디스플레이를 선택할 수 있습니다.

### 데스크톱 사용하기 {#use-the-desktop}

먼저 **Take Control**을 클릭하세요.

- **터치스크린:** 탭하면 클릭되고, 밀면 스크롤됩니다. **1:1** 버튼으로 데스크톱을 실제 크기로 표시한 동안에는 두 손가락으로 화면을 움직이세요. 손가락으로는 드래그하거나 마우스 오른쪽 버튼으로 클릭할 수 없습니다.
- **LeapMux의 단축키:** 데스크톱이 아니라 LeapMux에서 작동합니다. 데스크톱으로 보내려면 **More Computer Options** 메뉴에서 **Send LeapMux Shortcuts to Desktop**을 선택하세요. `Ctrl+W`처럼 사용자의 시스템과 웹 브라우저가 쓰는 단축키는 항상 사용자의 컴퓨터에서만 작동합니다.
- **Mac의 Option 키:** `⌥`와 글자 키를 함께 누르면 `€`처럼 사용자 자신의 키보드에 있는 문자가 입력됩니다. 따라서 Mac에서는 `Alt`와 글자 키로만 이루어진 단축키를 보낼 수 없습니다.
- **Windows에서 관리자 권한으로 실행되는 프로그램:** Windows는 이런 프로그램에 대한 LeapMux의 입력을 거부합니다. 로컬 사용자가 컴퓨터 앞에서 그 프로그램을 직접 사용해야 합니다.

## 컴퓨터 앞에서 제어 중지하기 {#stop-control-at-the-machine}

Worker가 실행되는 컴퓨터 앞에 있는 사람은 중지 단축키로 물리 데스크톱의 제어를 끝낼 수 있습니다. macOS에서는 `⌃⌥Esc`, Windows와 Linux에서는 `Ctrl+Alt+Esc`입니다. 에이전트나 원격으로 보는 사람은 이 단축키를 누를 수 없습니다. 그 컴퓨터의 마우스를 쓰거나 다른 키를 눌러도 제어는 중지되지 않습니다.

사용자나 에이전트가 제어하는 디스플레이에는 청록색 테두리가 표시됩니다. 상단의 라벨에는 누가 제어하는지, 어떤 단축키로 제어를 중지할 수 있는지가 표시됩니다. Private Entry 중에는 테두리와 점이 호박색으로 바뀝니다.

Linux에서는 물리 데스크톱의 스크린샷과 녹화 영상에도 표시기가 나타납니다. 표시기를 클릭하면 그 아래에 있는 애플리케이션에 클릭이 전달됩니다.

{{< callout type="warning" >}}
**중지 단축키가 모든 상황에서 작동하는 것은 아닙니다.** macOS에서는 비밀번호 입력란에 포커스가 있는 동안 단축키가 작동하지 않습니다. 먼저 입력란 바깥을 클릭하세요. Windows에서는 관리자 권한으로 실행되는 프로그램에 포커스가 있는 동안 단축키가 작동하지 않을 수 있습니다. 어떤 상황에서든 제어를 중지하려면 그 컴퓨터에서 `leapmux daemon worker computer disable`을 실행하세요.
{{< /callout >}}

## LeapMux가 세션을 일시 정지하는 경우 {#when-leapmux-pauses-the-session}

LeapMux는 다음 경우에 세션을 일시 정지합니다.

- 로컬 사용자가 중지 단축키를 누른 경우
- 로그인한 사용자가 로그아웃하거나 컴퓨터가 다른 사용자의 세션으로 전환된 경우
- 탭에 표시된 디스플레이의 연결이 끊기거나 디스플레이의 크기 또는 위치가 바뀐 경우. Windows와 Linux에서는 어느 디스플레이든 바뀌면 세션이 일시 정지됩니다.
- Mac에서 누군가 메뉴 막대에서 화면 캡처를 중지한 경우
- Linux에서 LeapMux가 더 이상 어떤 키보드도 읽을 수 없어 중지 단축키를 감지할 수 없는 경우
- LeapMux Computer Use가 중지되거나 Worker와의 연결을 잃은 경우

일시 정지되면 사용자나 에이전트의 제어권이 회수되고, 눌린 상태의 키와 마우스 버튼이 모두 해제됩니다. 소리와 녹화도 중지되고, 어떤 화면에도 데스크톱이 더 이상 표시되지 않습니다.

이유는 탭에 표시됩니다. 일시 정지한 뒤에 LeapMux가 세션을 자동으로 계속하는 경우는 없습니다.

1. 다시 로그인하는 등 필요한 단계를 그 컴퓨터에서 완료하세요.
2. **Hand Back / Resume**을 클릭하세요. 일시 정지한 뒤에는 가상 데스크톱에서도 이 버튼을 클릭해야 합니다. 그러면 제어권은 **Hand Back**을 클릭했을 때와 같은 쪽으로 넘어갑니다. `observe` 모드에서는 버튼이 **Resume Viewing**입니다.

### 시스템이 한동안 화면을 제공하지 않는 경우 {#when-the-system-gives-no-picture-for-a-time}

잠금 화면이나 시스템의 확인 창이 나타나도 세션은 일시 정지되지 않습니다. 제어권이 있는 쪽은 이를 다른 창과 똑같이 사용할 수 있습니다. 하지만 다음 경우에는 시스템이 화면을 제공하지 않거나 입력을 거부할 수 있습니다.

- **Windows:** Windows가 권한 확인이나 잠금을 위한 별도의 화면을 표시하는 경우
- **macOS:** 디스플레이가 잠자기 상태이거나, macOS가 잠금 화면의 이미지를 제공하지 않거나, LeapMux Computer Use가 모든 애플리케이션을 제어하는 권한을 잃은 경우
- **Linux:** 컴퓨터의 잠금 화면이 다른 콘솔에서 실행되는 경우

그러면 탭은 마지막 화면 위에 이유를 표시하고, 시스템이 허용하면 세션이 자동으로 계속됩니다. 제어권은 이전과 같은 쪽이 그대로 유지합니다. 세션이 계속될 때까지 녹화 영상에는 마지막 화면이 표시됩니다.

누군가 사용자의 물리 데스크톱을 원격으로 지켜보거나 녹화하는 동안에는 디스플레이가 켜져 있고, 컴퓨터가 자동으로 잠기지 않습니다. 이 동작은 macOS, GNOME, KDE에 적용됩니다. 자리를 비울 때는 컴퓨터를 직접 잠그거나 원격 화면을 닫으세요.

## 시크릿 보호하기 {#protect-your-secrets}

**LeapMux는 어떤 애플리케이션도 숨기지 않습니다.** 열려 있는 비밀번호 관리자를 포함해 데스크톱의 모든 것이 에이전트와 원격으로 보는 사람에게 보이고, 녹화 영상에도 담깁니다. 제어권을 가진 에이전트는 비밀번호 관리자에서 클릭하고 입력할 수도 있습니다.

- 데스크톱을 공유하기 전에 **비밀번호 관리자를 닫거나 잠그세요**.
- **에이전트는 비밀번호 입력란의 값을 읽을 수 없습니다.** 애플리케이션이 비밀번호를 화면에 표시하면 에이전트가 볼 수 있습니다.
- **LeapMux는 복사된 비밀번호를 읽지 않습니다**. 단, 애플리케이션이 클립보드에서 비공개로 표시한 경우에만 해당합니다. 이 표시가 없으면 에이전트가 비밀번호를 읽을 수 있습니다.

### Private Entry {#private-entry}

시크릿을 직접 입력하려면 Private Entry를 사용하세요. 그동안 데스크톱은 사용자의 화면에만 표시되고, 어떤 에이전트도 화면을 읽거나 조작할 수 없습니다.

{{< callout type="warning" >}}
**Private Entry는 Worker가 실행되는 컴퓨터의 화면을 가리지 않습니다.** 그 앞에 있는 사람에게는 데스크톱이 계속 보입니다. Private Entry를 끝내면 원격으로 보는 다른 사람과 에이전트도 데스크톱을 다시 볼 수 있습니다. 끝내기 전에, 이들에게 보여서는 안 되는 것을 모두 닫으세요.
{{< /callout >}}

1. **Take Control**을 클릭한 다음 **Private Entry**를 클릭하세요. 소리와 녹화가 중지됩니다.
2. 시크릿을 입력하세요.
3. **Exit Private Entry**를 클릭하세요. **Hand Back**을 클릭할 때까지 제어권은 유지됩니다. 다시 녹화하려면 새 녹화를 시작하세요.

사용자의 화면 연결이 끊겨도 Private Entry가 끝납니다. 그러면 사용자는 제어권을 잃습니다.

## 요소에 관해 질문하기 {#ask-about-an-element}

1. 도구 모음에서 **Point & Ask**(십자선 아이콘)를 클릭하거나 `⇧⌘E` / `Ctrl+Shift+E`를 누르세요.
2. 요소를 클릭하거나 영역을 드래그하세요. 취소하려면 `Esc`를 누르세요.
3. 메모를 작성하세요. 선택한 내용을 에이전트에게 보내려면 **To:**\ 에서 에이전트를 선택한 다음 **Send**를 클릭하세요. 선택한 부분 옆에서 비공개로 질문하려면 **Ask in Side Chat…**\ 을 클릭하세요.

[사이드 채팅](/docs/agents/side-chats/)에는 메모와 선택한 부분의 텍스트가 전달됩니다. 사이드 채팅은 이미지를 받지 않으며, 데스크톱을 제어하거나 스크린샷을 찍거나 녹화할 수 없습니다. 드래그해서 영역을 선택하면 LeapMux Computer Use가 Worker에서 해당 영역의 이미지에 있는 텍스트를 읽습니다. 사이드 채팅용으로 이미지를 저장하지는 않습니다. 텍스트를 찾지 못하거나 이미지를 읽을 수 없으면 다른 영역을 선택하세요.

{{< screenshot src="computer-pick-popover" alt="선택한 Export CSV 버튼 아래에 표시된 상자. 버튼의 역할과 이름, 애플리케이션, 버튼의 이미지, 메모, To 메뉴, Send 버튼이 있습니다." caption="상자에는 요소와 그 이미지가 표시됩니다. 에이전트는 이 내용을 메모와 함께 받습니다." >}}

요소의 이미지를 [아티팩트](/docs/workspace/artifacts/)로 보관하려면 **Save Crop as Artifact**를 클릭하세요.

## 녹화하고 확인하기 {#record-and-review}

- **Save Screenshot as Artifact**는 데스크톱의 이미지 한 장을 저장합니다.
- **Start Recording**은 **Stop Recording**을 클릭하거나, 세션이 일시 정지되거나, Private Entry가 시작될 때까지 데스크톱을 소리 없이 녹화합니다. 다른 디스플레이를 선택해도 녹화 영상은 첫 화면의 크기를 유지하며, 남는 부분은 검은색으로 채워집니다.
- **Activity & Recordings**는 녹화 영상을 재생하고, 이미지나 클립을 아티팩트로 저장합니다. 재생하는 동안 에이전트가 클릭한 곳마다 고리가 표시되고, 바뀐 영역에는 상자가 표시됩니다.

{{< screenshot src="computer-recording-player" alt="녹화 영상이 표시된 플레이어. Export CSV 버튼을 클릭한 곳에 고리가, 바뀐 영역에 상자가 표시되어 있습니다. 영상 옆의 Action timeline 목록에는 클릭한 시간이 표시됩니다." caption="목록에서 동작을 클릭하면 해당 시간으로 이동합니다." >}}

**Activity & Recordings**에는 누가 제어권을 가졌는지와 에이전트의 모든 동작, 모든 일시 정지, 모든 정책 변경도 목록으로 표시되며, 이 기록은 90일 동안 보관됩니다. 누군가 입력한 텍스트가 이 목록에 포함되는 경우는 없습니다.

컴퓨터 탭과 브라우저 탭의 녹화 영상은 컴퓨터마다 500 MB의 공간을 함께 씁니다. 공간이 가득 차면 LeapMux가 오래된 녹화 영상을 삭제하며, 에이전트의 녹화 영상부터 삭제합니다. 컴퓨터 탭을 닫으면 LeapMux가 그 탭의 녹화 영상을 삭제합니다. 아티팩트는 남습니다.

## 에이전트가 데스크톱을 쓰게 하기 {#let-an-agent-use-the-desktop}

1. 에이전트에게 컴퓨터 탭을 열어 달라고 하거나, 사용자가 연 탭의 **To:**\ 에서 에이전트를 선택하세요.
2. 물리 데스크톱에서는 **Resume Agent**를 클릭하세요.
3. 에이전트가 로그인 등의 도움을 요청할 수 있습니다. 그러면 탭에 요청 내용이 표시되고, LeapMux에서, 그리고 연결해 둔 메시징 채널에서도 알림을 받습니다. **Take Control**을 클릭해 그 단계를 수행한 다음 **Hand Back**을 클릭하세요.

{{< callout type="warning" >}}
**사용자에게 제어권이 있는 동안에도 에이전트는 화면을 볼 수 있습니다.** 사용자 이름, 일회용 코드, 로그인한 뒤의 페이지가 에이전트에게 보이지만, 비밀번호 입력란의 값은 보이지 않습니다. 이런 단계를 시작하기 전에 [Private Entry](#private-entry)를 시작하세요.
{{< /callout >}}

에이전트는 [`leapmux computer`](/docs/reference/commands/computer/)의 명령을 사용합니다. Linux 데스크톱에서는 Worker가 실행되는 컴퓨터에 있는 모든 프로그램을 에이전트가 사용자의 권한으로 시작할 수 있으며, `computer:write` 권한이 이를 허용합니다.

에이전트는 버튼과 입력란의 이름을 읽습니다. 이미지를 보는 것보다 빠르고 정확한 방법입니다. Linux에서 Firefox 같은 일부 애플리케이션은 에이전트가 `leapmux computer app open`으로 시작한 경우에만 이 이름을 제공합니다. 해당 애플리케이션의 목록을 보려면 `leapmux guide computer`를 실행하세요.

다음 단계가 정해져 있다면 여러 명령을 일괄 실행하세요. 예를 들어 양식에 Parcel이라는 라벨이 붙은 입력란과 Submit 버튼이 있다면 Unix 셸에서 다음 명령을 실행하세요.

```sh
printf '%s\n' 'fill --name Parcel "Blue crate"' 'click --name Submit --role button --diff' | leapmux computer run
```

각 줄의 명령은 해당 줄에 지정한 라벨을 찾습니다. 라벨 전체가 일치하는 요소가 일부만 일치하는 요소보다 우선합니다. 일치하는 요소가 여러 개이면 일괄 실행이 멈추고 각 요소의 ref가 표시됩니다. ref로 하나를 선택하세요. diff에는 새로 나타나거나 사라지거나 바뀐 요소가 표시됩니다.

- 키 입력이 어느 창으로 전달될지 확인하려면 `leapmux computer wait --app "System Settings" --focused`를 실행하세요. `--focused`를 빼면 시스템 설정(System Settings) 창이 백그라운드에 있어도 화면에 보이기만 하면 대기가 끝납니다.
- 라벨이나 값과 함께 상위 요소와 위치를 확인하려면 `leapmux computer find Parcel --wait 5s --context`를 실행하세요. 결과에 나온 요소의 값을 읽으려면 `leapmux computer read e5 --value`를 실행하세요. `e5`는 결과에 나온 ref로 바꾸세요.
- 조작할 수 있는 일반적인 요소를 보려면 `leapmux computer snapshot -i`를 실행하세요. 한 요소와 그 하위 요소만 보려면 `--within e5`를 추가하세요. 사용자 정의 요소를 보려면 전체 스냅샷을 사용하세요.
- 화면에 보이는 영역 밖의 요소도 포함하려면 `find`에 `--offscreen`을 추가하세요. `offscreen`으로 표시된 ref를 조작하면 LeapMux가 애플리케이션에 해당 요소까지 스크롤하도록 요청합니다. 일부 애플리케이션은 요소가 화면에 보일 때만 그 요소를 만듭니다.
- 드래그할 시작점과 끝점을 ref나 좌표로 지정하세요. `leapmux computer drag --from-name Amber --to-name Sent`처럼 두 지점을 각각 라벨로 지정할 수도 있습니다.
- 직사각형 영역 하나의 텍스트를 읽으려면 `leapmux computer ocr --region 100,150,720,400 --plain`을 실행하세요. 숫자는 데스크톱 좌표계에서 차례로 왼쪽 가장자리의 x좌표, 위쪽 가장자리의 y좌표, 너비, 높이를 나타냅니다. ref와 데스크톱 좌표도 보려면 `--plain`을 빼세요.

LeapMux가 대상 입력란에서 요청한 텍스트를 읽은 경우에만 `fill`이 `confirmed`를 반환합니다. 화면이 바뀌었다는 사실만으로는 입력을 확인할 수 없습니다. LeapMux가 비밀번호 입력란의 내용을 읽는 경우는 없습니다.

`2027-01-15`, `2027-01`, `14:30`, `2027-01-15T14:30`처럼 ISO 형식의 값을 입력하기 전에 `fill`은 사용 중인 브라우저와 입력 항목의 순서가 아래 표와 일치하는지 확인합니다. 항목 순서는 접근성 API가 제공하는 순서입니다. Y는 연도, M은 월, D는 일, h는 시, m은 분, P는 오전/오후를 나타냅니다. 입력을 마치면 결과 전체를 읽습니다.

| 시스템과 브라우저 | 날짜 | 연월 | 시간 | 현지 날짜와 시간 | 텍스트 입력란의 형식 |
|---|---|---|---|---|---|
| macOS Safari | MDY, DMY, YMD | — | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| macOS Chrome | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Windows Edge | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Linux Chrome | MDY, DMY, YMD | MY, YM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |
| Linux Firefox (snap) | MDY, DMY, YMD | YYYY-MM | hmP, hm, Phm | MDYhmP, DMYhm, YMDPhm, YMDhm | DD.MM.YYYY |

애플리케이션에 이런 이름이 없으면 에이전트는 이미지에서 텍스트를 인식할 수 있습니다. 이 작업은 LeapMux Computer Use가 Worker가 실행되는 컴퓨터에서 수행하므로, 텍스트 인식 때문에 이미지가 그 컴퓨터 밖으로 나가는 경우는 없습니다.

## 관련 문서 {#related}

- [Computer Use 설정하기](/docs/workspace/computer-setup/): 컴퓨터를 준비하고, Computer Use를 켜거나 끕니다.
- [브라우저 탭](/docs/workspace/browser/): 데스크톱 대신 웹 페이지 하나를 함께 씁니다.
