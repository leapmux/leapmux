---
title: "에이전트와 채팅하기"
description: "코딩 에이전트에 메시지와 파일을 보내고, 턴을 중단하고, 도구 호출과 diff를 읽고, 목표와 하위 에이전트를 확인하고, 모델이나 추론 강도를 바꾸는 방법을 설명합니다."
type: docs
weight: 2
source_blob: aa46b3370789f25e6ecf7c1436cdf7640c56d102
---

이 페이지에서는 에이전트에 메시지와 파일을 보내는 방법, 에이전트를 중단하는 방법, 작업 내용을 읽는 방법, 설정을 바꾸는 방법을 설명합니다.

{{< screenshot src="coding-agent-chat" alt="에이전트 탭. Go 파일의 diff와 그 아래의 테스트 명령, 컴포저 위에 Deny와 Allow 버튼이 있는 승인 요청, 그리고 브랜치, 모델, 추론 강도, 모드가 표시된 상태 표시줄이 보입니다." caption="에이전트가 파일을 변경한 뒤, 테스트를 실행하기 전에 승인을 요청합니다." >}}

## 메시지 보내기 {#send-a-message}

컴포저는 채팅 아래에 있는 메시지 입력란입니다. 메시지를 입력하고 `⌘Enter` / `Ctrl+Enter`를 누르거나 **Send**를 클릭하세요. 그러면 에이전트가 턴을 시작합니다. 턴은 메시지를 받은 때부터 마지막 답변을 보낼 때까지 에이전트가 하는 작업입니다.

- 입력하는 동안 컴포저가 `**bold**`, 목록, 코드 블록 같은 Markdown 서식을 적용합니다. `Enter`를 누르면 줄이 바뀝니다. `cp ~/a ~/b`나 `*.ts` 같은 명령과 코드는 입력한 그대로 유지되고, 에이전트에도 글자 하나 바뀌지 않고 전달됩니다.
- `Enter`만 눌러 보내려면 컴포저의 **+** 메뉴를 열고 **Send with ⌘⏎**(Windows와 Linux에서는 **Send with Ctrl+⏎**)를 끄세요. 컴포저에서 쓰는 모든 키는 [키보드 단축키](/docs/preferences/keyboard-shortcuts/)에 있습니다.
- `/`로 시작하는 메시지는 에이전트의 명령을 실행합니다. 다음 두 명령은 모든 에이전트에서 작동합니다. `/clear`는 같은 탭에서 빈 컨텍스트로 새 세션을 시작하고, `/compact`는 컨텍스트 공간을 확보하기 위해 대화를 요약하도록 에이전트에 요청합니다. 이전 메시지는 채팅에 그대로 남습니다.

에이전트가 작업하는 동안에도 메시지를 보낼 수 있습니다. 에이전트가 그 메시지를 언제 읽는지는 [메시지 대기열, 예약, 작업 중 지시](/docs/agents/input-queue/)에서 설명합니다.

## 채팅과 별도로 질문하기 {#ask-a-side-question}

컴포저에 `/btw <question>`을 입력해 보내거나 컴포저 아래의 **/btw**를 클릭하세요. 에이전트가 턴을 계속 진행하는 동안 답변은 컴포저 위의 패널에 실시간으로 표시됩니다. 답변을 복사하려면 **Copy**, 현재 초안에 추가하려면 **Insert into Draft**, 패널을 닫으려면 **Dismiss**를 클릭하세요.

Worker는 별도의 읽기 전용 보조 세션을 시작합니다. Worker는 질문과 답변을 대화 기록이나 입력 대기열에 남기지 않습니다. 지원하는 각 에이전트는 사용 가능한 가장 엄격한 읽기 전용, Plan, Ask 또는 비영구 설정으로 실행되며, Worker는 보조 세션에서 발생한 승인 요청을 모두 거부합니다. 채팅과 별도로 질문하기는 OAuth 또는 API 키를 사용하는 Claude Code를 포함해 지원하는 모든 에이전트에서 동작하지만 Hermes는 제외됩니다. Hermes는 격리된 보조 세션이 아니라 공유 데몬 게이트웨이에 연결되기 때문입니다.

{{< screenshot src="side-question" alt="컴포저 위의 질문 패널. 실시간 답변과 Copy, Insert into Draft, Dismiss 버튼이 표시됩니다." >}}

Worker 소유자는 `leapmux agent btw <agent> "<question>"`을 실행할 수도 있습니다.

## 파일 첨부하기 {#attach-files}

다음 방법 중 하나를 사용하세요.

- **+** 메뉴를 열고 **Attach File…**\ 을 선택하세요.
- 이미지나 파일을 컴포저에 붙여 넣으세요.
- 파일을 채팅으로 끌어다 놓으세요.

메시지 하나에 담는 텍스트와 파일은 합쳐서 최대 10 MiB이고, 파일은 최대 100개입니다. 에이전트에 따라 한도가 더 작을 수 있습니다. 에이전트가 읽을 수 없는 종류의 파일이면 LeapMux가 알려 줍니다. 어떤 에이전트가 텍스트 파일, 이미지, PDF, 기타 파일을 읽는지는 [기능 매트릭스](/docs/reference/agent-feature-matrix/)에서 확인할 수 있습니다.

[질문에 답하거나](/docs/agents/permissions/#answer-a-question) 작업이나 계획을 거부할 때는 모든 종류의 파일을 첨부할 수 있습니다.

### 에이전트가 PDF를 읽는 방법 {#how-an-agent-reads-a-pdf}

Codex 같은 일부 에이전트는 PDF를 받을 수 없습니다. 이런 에이전트의 경우 LeapMux는 에이전트가 실행되는 컴퓨터에 PDF를 저장하고 그 경로를 에이전트에 알려 줍니다. 그러면 에이전트가 자체 도구로 파일을 열며, 이때 권한을 요청할 수 있습니다.

LeapMux는 에이전트 종류와 관계없이 답변하거나 거부할 때 첨부한 각 파일도 저장하고 그 경로를 에이전트에 알려 줍니다.

LeapMux는 파일을 Git 워크트리 루트의 `.leapmux/uploads/`에 저장합니다. Git 저장소가 아니면 에이전트의 작업 디렉터리를 사용합니다.

- 같은 운영체제 계정으로 실행되는 다른 프로그램도 이 파일을 읽을 수 있습니다.
- LeapMux는 이 폴더를 Git에서 제외하려고 시도합니다. 커밋하기 전에 스테이징한 내용을 확인하세요.
- 탭을 닫아도 파일은 남습니다. 이 파일이 필요한 세션이 없으면 삭제하세요. 삭제한 파일을 가리키는 이전 메시지는 더 이상 작동하지 않습니다.

## 에이전트 중단하기 {#stop-the-agent}

컴포저에서 **Interrupt**를 클릭하세요. 에이전트가 턴을 중단하며, 채팅과 변경된 파일은 그대로 남습니다. 에이전트가 승인을 기다리는 동안에는 승인 요청의 모서리에 있는 정사각형 버튼이 같은 역할을 합니다.

턴을 중단하면 에이전트의 대기열도 일시 정지되므로, 대기 중인 메시지가 새 턴을 시작하지 않습니다. 이때 **Send** 버튼은 **Queue**로 바뀌고, 새 메시지도 대기합니다. 대기 중인 메시지를 보내려면 컴포저 위의 **Resume**을 클릭하세요.

에이전트가 계속 작업하면 **Interrupt**를 다시 클릭하세요. 그래도 멈추지 않으면 [에이전트를 다시 시작하세요](/docs/agents/restart-and-fork/). 턴 중단과 에이전트를 멈추는 다른 방법의 차이는 [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)에서 비교합니다.

## 에이전트의 작업 내용 읽기 {#read-what-the-agent-does}

채팅에는 에이전트의 모든 메시지와, 결과를 포함한 모든 도구 호출이 표시됩니다. 도구 호출에는 명령, 변경된 파일, 검색, 웹 페이지가 있습니다. 변경된 파일은 diff로 표시되며, 통합 보기와 분할 보기 중에서 선택할 수 있습니다.

메시지나 도구 호출에 포인터를 올리면 다음 버튼이 나타나고, 마우스 오른쪽 버튼으로 클릭하면 메뉴가 열립니다.

- **Expand**는 처음에 접혀 있는 긴 출력을 모두 보여 줍니다.
- **Quote**는 텍스트를 컴포저에 넣어, 그에 대해 답할 수 있게 합니다.
- **Copy Markdown**은 메시지의 텍스트를 복사합니다.
- **Copy Raw JSON**은 에이전트의 원본 데이터를 복사합니다.

프롬프트나 오류로 이동하는 방법은 [긴 채팅에서 원하는 위치 찾기](/docs/agents/transcript-navigation/)를 참고하세요.

### 이미지와 다이어그램 {#images-and-diagrams}

채팅에서 이미지를 클릭하면 뷰어에서 크게 볼 수 있습니다. 확대·축소 버튼을 사용하거나 두 손가락을 벌리거나 오므려 배율을 조절하세요. 이미지를 이동하려면 드래그하세요. 채팅으로 돌아가려면 `Esc`를 누르세요. 링크가 걸린 이미지를 클릭하면 뷰어 대신 링크가 열립니다.

**Copy Image**를 클릭하면 이미지를 PNG 형식으로 복사합니다. 움직이는 이미지는 한 프레임만 복사합니다. **Download Image**를 클릭하면 이미지가 저장됩니다. 도구 결과가 움직이는 이미지이면 모든 프레임이 저장됩니다. 두 버튼은 뷰어의 헤더와 파일 탭, 이미지 탭에 있습니다.

이미지를 채팅 옆에 열어 두려면 뷰어에서 **Open in Tab**을 클릭하세요. 도구 결과에 포함된 이미지와 에이전트가 실행되는 컴퓨터에 있는 이미지 파일을 이렇게 열 수 있습니다. 도구가 파일의 전체 경로를 알려 주면 디스크에 있는 파일이 탭에 표시됩니다.

도구 결과에 있는 이미지가 5.25 MiB를 넘으면 LeapMux는 이미지 대신 자리 표시자를 보여 줍니다. LeapMux는 웹 주소에 있는 이미지를 불러오지 않고 링크로 표시합니다.

Mermaid 다이어그램에서 **Expand Diagram**을 클릭하세요. 다이어그램의 텍스트를 복사하려면 헤더에서 **Copy Source**를 클릭하세요. 그림을 다운로드하려면 **Download SVG**를 클릭하세요. **Open in Tab**을 클릭하면 대화에 나온 다이어그램이 탭에서 열립니다. 버전을 저장하려면 채팅에서 **Turn into Artifact**를 클릭하세요. 저장한 버전을 관리하는 방법은 [아티팩트](/docs/workspace/artifacts/)를 참고하세요.

## 목표, 할 일, 하위 에이전트 확인하기 {#follow-goals-to-dos-and-subagents}

오른쪽 사이드바의 두 섹션이 활성 에이전트의 작업을 보여 줍니다. 각 섹션은 표시할 내용이 있을 때 나타납니다. 에이전트가 작업하는 동안에는 채팅 끝에도 `2 background tasks` 같은 개수 표시가 나타납니다. 이를 클릭하면 같은 목록을 볼 수 있습니다.

{{< screenshot src="agent-goals-subagents" alt="Goals & To-dos 섹션. Set a Goal 버튼과 진행 중인 할 일, 남은 할 일, 완료된 할 일이 하나씩 있습니다." caption="에이전트가 작업하는 동안 Goals & To-dos에 에이전트의 계획이 표시됩니다." >}}

**Goals & To-dos**에는 두 가지가 표시됩니다.

- **할 일 목록:** 에이전트가 스스로 정리한 작업 단계입니다.
- **세션 목표:** 에이전트가 턴이 끝날 때마다 확인하면서 달성할 때까지 작업하는 목표입니다. **Set a Goal**을 클릭하세요. 에이전트가 지원하는 경우 목표 메뉴에 **Pause**, **Resume**, **Replace Goal…**, **Clear Goal**이 있습니다. 모든 에이전트에 목표 기능이 있는 것은 아닙니다.

**Background tasks**에는 에이전트의 하위 에이전트, 백그라운드 명령, 워크플로가 표시됩니다. 이 탭의 하위 탭인 다른 에이전트도 표시됩니다. 하위 에이전트를 클릭하면 별도의 탭에서 그 채팅을 읽을 수 있습니다. 하위 에이전트의 탭은 닫았다가 목록에서 다시 열 수 있습니다.

일부 에이전트는 하위 에이전트의 탭에서 메시지를 받습니다. 나머지 에이전트에서는 이 탭이 읽기 전용입니다. 어떤 에이전트가 메시지를 받는지는 [기능 매트릭스](/docs/reference/agent-feature-matrix/)에서 확인할 수 있습니다.

## 세션 중에 설정 바꾸기 {#change-the-settings-during-a-session}

{{< screenshot src="composer-plus-menu" alt="컴포저의 + 메뉴를 연 화면. Attach File, Model, Effort, Extended Thinking, Fast Mode, Output Style, Permission Mode, 브랜치, Agent Info, Restart Agent, Smart permissions, Bypass permissions 항목과 Send with, Send and Steer, Show Status Bar 스위치가 있습니다." caption="+ 메뉴에는 에이전트의 모든 설정이 있습니다." >}}

컴포저 아래의 상태 표시줄에는 에이전트의 브랜치, 모델, 추론 강도, 모드가 표시됩니다. 항목을 클릭하면 바꿀 수 있습니다. **+** 메뉴에는 같은 설정과 나머지 모든 설정이 있으며, **Show Status Bar**가 꺼져 있어도 사용할 수 있습니다.

대부분의 변경은 바로 적용됩니다. 몇 가지 설정을 바꾸면 LeapMux가 에이전트의 프로그램을 다시 시작하지만, 대화는 그대로 이어집니다.

**+** 메뉴의 **Agent Info**에서는 세션 정보와 함께 컨텍스트가 얼마나 찼는지 확인할 수 있습니다. Claude Code에서 100%는 컨텍스트 윈도우 전체가 아니라 컨텍스트 압축이 시작되는 크기입니다. 에이전트가 사용량 제한과 세션 비용을 보고하면 **Agent Info**에 함께 표시됩니다.

모드, **Smart permissions**, **Bypass permissions**는 [권한과 승인](/docs/agents/permissions/)에서 설명합니다.

### 추론 강도 {#effort}

추론 강도(effort)는 모델이 답하기 전에 얼마나 많이 생각할지 정합니다. 새 에이전트는 에이전트 자체 설정에 있는 수준을 사용합니다. 이때 상태 표시줄에는 예를 들어 **Low (configured)**\ 가 표시되고, 에이전트가 수준을 보고하지 않으면 **Configured**가 표시됩니다. 이 자체 설정을 바꾸면 에이전트의 추론 강도도 그에 따라 바뀝니다.

수준을 선택하면 그 수준이 유지됩니다. **Auto**도 선택할 수 있는 값입니다. 이 값은 자체 설정의 수준이 아니라 모델의 기본 추론 강도를 사용합니다. Pi와 Oh My Pi에서는 **Auto**의 의미가 다르며, 각 [에이전트 페이지](/agents/)에서 설명합니다. 선택한 수준을 지원하지 않는 모델로 바꾸면 다시 에이전트의 자체 설정을 따릅니다.

## 명령줄 사용하기 {#use-the-command-line}

```sh
leapmux agent send <agent> "Run the tests" --wait
leapmux agent interrupt <agent>
leapmux agent set <agent> --model <model> --effort high
```

`leapmux agent list`는 에이전트와 그 ID를 표시합니다. [`leapmux agent send`](/docs/reference/commands/agents/#leapmux-agent-send)와 [`leapmux agent set`](/docs/reference/commands/agents/#leapmux-agent-set)을 참고하세요.

## 관련 문서 {#related}

- [메시지 대기열, 예약, 작업 중 지시](/docs/agents/input-queue/): 에이전트가 작업하는 동안 메시지를 보냅니다.
- [권한과 승인](/docs/agents/permissions/): 에이전트의 승인 요청에 응답합니다.
- [변경 사항을 검토하고 의견 보내기](/docs/guides/review-a-change/): diff를 읽고 에이전트에 의견을 보냅니다.
