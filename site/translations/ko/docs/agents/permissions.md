---
title: "권한과 승인"
description: "새 에이전트가 묻지 않고 하는 일을 알아보고, 더 자주 또는 덜 자주 묻게 하고, 승인 요청과 질문, 계획에 응답하는 방법을 설명합니다."
type: docs
weight: 4
source_blob: 746d53e5fa7095ee148db21da6410820d50881a9
---

에이전트는 권한 모드가 허용하지 않는 작업을 하기 전에 사용자에게 묻습니다. 이 페이지에서는 새 에이전트가 묻지 않고 하는 일, 이를 바꾸는 방법, 에이전트에 응답하는 방법을 설명합니다.

{{< callout type="warning" >}}
워크트리는 파일을 분리할 뿐 샌드박스가 아닙니다. 에이전트는 사용자의 운영체제 계정으로 실행됩니다. 에이전트가 묻지 않고 자체 샌드박스도 없으면, 사용자가 읽고 변경하고 전송할 수 있는 모든 것을 에이전트도 읽고 변경하고 전송할 수 있습니다.
{{< /callout >}}

## 새 에이전트가 할 수 있는 일 {#what-a-new-agent-can-do}

새 에이전트는 다른 모드를 선택하지 않는 한 다음 모드 중 하나로 시작합니다. LeapMux가 **Bypass permissions**를 스스로 선택하는 일은 없습니다. 그래도 두 에이전트는 묻지 않고 작업합니다. Pi는 항상 그렇고, OpenCode는 **Permissions**를 **Ask Before Changes**로 설정하거나 승인을 묻도록 규칙을 작성하기 전까지는 그렇습니다.

{{< agent-start-modes >}}

설치된 Claude Code나 GitHub Copilot이 이 표의 모드를 거부하면, 에이전트는 더 자주 묻는 **Default** 또는 **Manual**로 시작합니다. [재개한 세션](/docs/agents/restart-and-fork/#resume-an-old-session)도 다른 모드로 시작할 수 있습니다.

## 에이전트가 얼마나 자주 물을지 선택하기 {#choose-how-much-the-agent-asks}

모드의 이름은 에이전트마다 다릅니다. LeapMux는 해당하는 모드가 있는 모든 에이전트에 공통 이름의 바로 가기 두 개를 추가합니다. **Smart permissions**와 **Bypass permissions**입니다.

| 선택 | 묻지 않고 실행되는 것 | 사용하기 좋은 경우 |
| --- | --- | --- |
| **Default**나 **Manual**처럼 묻는 모드 | 에이전트의 규칙이 허용하는 것 | 위험한 작업을 하나하나 확인하려는 경우 |
| **Smart permissions** | 에이전트의 안전 검사가 안전하다고 판단한 것 | 승인 요청을 줄이려는 경우 |
| **Bypass permissions** | 모든 것 | 에이전트가 컨테이너나 손상되어도 상관없는 컴퓨터에서 작업하는 경우 |
| Plan 모드 | 파일 읽기와 계획 작성 | 에이전트가 파일을 변경하기 전에 계획을 확인하려는 경우 |

- 모든 에이전트에 **Smart permissions**가 있는 것은 아닙니다. 어떤 에이전트에 있는지는 [기능 매트릭스](/docs/reference/agent-feature-matrix/#feature-smart-permissions-shortcut)에서 확인할 수 있습니다. 안전 검사는 에이전트의 일부입니다. 이 검사는 모델을 사용하는 경우가 많으며, 모델은 실수할 수도 있고 토큰을 소비할 수도 있습니다.
- **Bypass permissions**는 Pi를 제외한 모든 에이전트에서 사용할 수 있습니다. 일부 에이전트는 이때도 자체 거부 규칙을 적용합니다.
- Muse Code와 Oh My Pi에서는 Plan 모드를 사용할 수 없습니다. Antigravity CLI에서는 Plan 모드가 파일 변경을 막지 않습니다.

{{< callout type="warning" >}}
**Bypass permissions**는 직접 해제할 때까지 켜져 있습니다. 그동안 에이전트는 묻지 않고 파일을 삭제하고 어떤 명령이든 실행할 수 있습니다.
{{< /callout >}}

### 모드 바꾸기 {#change-the-mode}

- **시작하기 전:** 런처의 메시지 입력란 아래에서 모드를 선택하세요. 여기에 모드가 없으면 **More Agent Options**(**…**)를 여세요. 이 메뉴에는 **Smart permissions**와 **Bypass permissions**도 있습니다.
- **세션 중:** 컴포저 아래의 상태 표시줄에서 모드를 선택하거나 **+** 메뉴를 여세요.
- **Plan 모드:** 다른 모드처럼 선택하거나 컴포저에서 `Shift+Tab`을 누르세요. 이 키는 Qoder CLI, Hermes, Pi에서는 작동하지 않습니다. Hermes에서는 `/plan`과 작업 내용을 입력하세요. Pi에서 `/plan` 명령을 사용하려면 [확장 프로그램](/agents/pi/)이 필요합니다.

일부 에이전트에서는 모드가 작업 방식만 나타내고, 언제 물을지는 두 번째 설정이 결정합니다. [시작 모드 표](#what-a-new-agent-can-do)에는 이 설정이 모드 뒤에 나와 있으며, 예를 들어 Grok Build에서는 **Approvals**입니다. 이 설정은 런처에서는 **…** 메뉴에, 세션 중에는 **+** 메뉴에 있습니다. 상태 표시줄에는 모드만 표시되므로, 이런 에이전트에서 **Bypass permissions**가 켜져 있어도 상태 표시줄로는 알 수 없습니다.

**Bypass permissions**를 해제하려면 에이전트가 언제 물을지 결정하는 설정을 바꾸세요. 대부분의 에이전트에서는 모드가 이 설정입니다. 두 번째 설정이 있는 에이전트에서는 모드만 바꾸는 것으로 충분하지 않으므로 두 번째 설정을 바꾸세요. Codex에서는 **Approval Policy**를 바꾸고 **Permissions**도 바꾸세요.

## 승인 요청에 응답하기 {#answer-an-approval-prompt}

컴포저 위에 **Permission required** 요청이 나타나고, 에이전트가 실행하려는 명령이나 변경 내용이 표시됩니다. 에이전트는 응답을 기다립니다.

- 작업을 허용하려면 **Allow**를 클릭하세요. 요청에 **Once**, **Session** 또는 더 긴 기간이 있으면, 승인이 유효한 기간을 먼저 선택하세요. 에이전트는 더 긴 승인을 자체 설정에 규칙으로 저장할 수 있습니다.
- 작업을 거부하려면 **Deny**를 클릭하세요. 에이전트는 그 작업을 건너뛰고 턴을 계속합니다.
- 거부하면서 이유를 알려 주려면 컴포저에 이유를 입력하고 **Send Feedback**을 클릭하세요.
- 대신 턴을 중단하려면 요청의 모서리에 있는 정사각형 **Interrupt** 버튼을 클릭하세요.

[공유 메모리](/docs/workspace/shared-memory/)가 켜져 있는 동안에는, `leapmux memory create`처럼 에이전트가 메모리를 읽거나 항목을 변경하는 데 쓰는 명령을 LeapMux가 직접 허용합니다. 파이프, 변수, `--file` 플래그, 두 번째 명령 없이 이런 명령 하나만 실행하면 승인 요청이 표시되지 않습니다. 단, Windows 컴퓨터에서 실행되는 에이전트의 승인 요청은 그대로 모두 표시됩니다. 어떤 변경에 사용자의 결정이 필요한지는 여전히 메모리의 규칙이 정합니다.

많은 요청에는 이 버튼들 옆에 빼기 기호, **Smart**, **Bypass**가 표시됩니다. **Smart**와 **Bypass**는 승인과 함께 세션의 모드를 바꿉니다. 빼기 기호(**Unchanged**)는 모드를 그대로 유지합니다.

에이전트가 작업을 거부하는 방법을 제공하지 않으면 LeapMux가 **Cancel**을 표시합니다. 이 버튼은 작업을 거부하고 턴을 끝냅니다.

### 사이드바에서 응답하기 {#answer-from-the-sidebar}

[**Workspaces** 아래의 목록](/docs/workspace/attention/)에는 모든 에이전트의 승인 요청이 각각의 명령이나 파일과 함께 표시됩니다. 탭을 열지 않아도 응답할 수 있습니다.

- **Allow**는 이 작업 하나만 허용합니다. 이후의 작업까지 함께 승인되는 경우는 없습니다.
- **Allow** 옆의 화살표를 클릭하면 **Allow and Use Smart Permissions**와 **Allow and Use Bypass Permissions**가 있는 메뉴가 열립니다. 둘 다 작업을 허용한 다음 세션의 모드를 바꿉니다. 메뉴에는 에이전트가 제공하는 모드 중 지금 사용하지 않는 것만 표시됩니다.
- **Deny**는 작업을 거부합니다. 거부하면 턴도 끝나는 경우에는 이 버튼이 **Cancel**로 표시됩니다.

요청에 해당 선택지가 없거나, 요청 전체를 읽어야만 선택할 수 있으면 버튼이 비활성화됩니다. 이때는 항목을 클릭하고 채팅에서 응답하세요.

## 질문에 답하기 {#answer-a-question}

{{< screenshot src="question-prompt-banner" alt="에이전트의 질문. 선택지 세 개와 Type a custom answer라고 표시된 입력란, Stop, Use Recommended, Submit 버튼이 있습니다." caption="선택지를 고르거나 직접 답을 입력하세요." >}}

선택지를 고르거나 컴포저에 답을 입력하고 **Submit**을 클릭하세요. 선택지를 하나만 고를 수 있는 질문에서는 입력한 텍스트가 선택지를 대신합니다. 여러 개를 고를 수 있는 질문에서는 에이전트가 선택지와 함께 텍스트를 받습니다.

- **Use Recommended**는 아직 답하지 않은 각 질문에 "Go with the recommended option."(추천하는 선택지로 진행하세요)이라고 답합니다. 텍스트를 받지 않는 질문의 경우, 이 버튼은 에이전트가 추천으로 표시한 선택지를 고릅니다. 추천으로 표시한 선택지가 없으면 버튼이 비활성화됩니다.
- **Stop**은 답변을 거부합니다.

일부 질문은 에이전트를 멈추지 않습니다. 이때는 에이전트가 질문했다는 문구가 컴포저 위에 표시됩니다. 답할 준비가 되면 **Answer**를 클릭하세요. **Skip**은 답하지 않고 질문을 닫습니다.

## 계획 승인하기 {#approve-a-plan}

Plan 모드에서 에이전트는 계획을 작성하고 **Plan ready for review**라는 요청으로 승인을 구합니다.

1. 채팅에서 계획을 읽으세요.
2. 버튼 옆에서 권한을 선택하세요. 이 권한은 승인한 뒤의 작업에 적용됩니다.
   - **Smart**는 에이전트가 제공하는 경우 이미 선택되어 있습니다. 그러면 세션이 **Smart permissions**로 계속됩니다.
   - **Bypass**는 모든 것을 묻지 않고 실행합니다.
   - 빼기 기호(**Unchanged**)는 에이전트가 계획 단계 다음에 사용하는 모드를 선택합니다.
     - Claude Code는 계획 전의 모드로 돌아가며, 그 모드가 **Bypass permissions**인 경우에도 마찬가지입니다. Plan 모드로 시작했다면 **Default**로 돌아가며, 이 모드는 사용자에게 묻습니다.
     - Codex와 GitHub Copilot은 지금의 권한을 유지하며, 그 권한이 **Bypass permissions**인 경우에도 마찬가지입니다.
     - Qoder CLI는 묻지 않고 파일을 변경하는 **Accept Edits**를 사용합니다.
   - Grok Build, DeepSeek Harness, Pi에는 이런 선택 항목이 없습니다. 이 에이전트들은 지금의 권한으로 계속합니다.
3. 계획만 담긴 빈 컨텍스트로 작업을 시작하려면 **Clear Context**를 켜세요. 옆의 숫자는 지금 컨텍스트가 얼마나 찼는지 보여 줍니다.
4. **Approve**를 클릭하세요. 계획을 바꾸려면 잘못된 점을 컴포저에 입력하고 **Send Feedback**을 클릭하세요. **Reject**는 이유를 알리지 않고 계획을 거부합니다. 두 경우 모두 에이전트는 Plan 모드에 머무릅니다.

OpenCode, Command Code, Hermes는 계획을 작성하지만 승인을 요청하지 않습니다. OpenCode와 Command Code에서 작업을 시작하려면 모드를 직접 바꾸세요.

## 에이전트에 비밀번호나 키 전달하기 {#give-an-agent-a-password-or-a-key}

일부 에이전트는 시크릿을 요청할 수 있습니다. 예를 들어 Hermes는 명령에 필요한 `sudo` 비밀번호를 요청합니다. 입력란은 **Show Value**를 클릭할 때까지 값을 숨깁니다.

- 브라우저는 사용자가 값을 보내거나 페이지를 새로 고칠 때까지만 값을 보관합니다.
- LeapMux는 값을 에이전트에 한 번 보내며, 저장하지 않습니다. 채팅에는 **Secret sent**가 표시됩니다.
- 에이전트가 그 값으로 무엇을 하는지는 LeapMux가 통제하지 않습니다.

비밀번호를 절대 일반 메시지로 보내지 마세요. 채팅에는 모든 메시지가 보관됩니다.

OpenCode는 전달받은 시크릿을 저장합니다. 저장된 시크릿을 확인하고 삭제하려면 **+** 메뉴를 열고 **Stored Secrets…**\ 를 선택하세요.

## 명령줄 사용하기 {#use-the-command-line}

프리셋을 지정해 에이전트를 시작하거나, 실행 중인 에이전트의 프리셋을 바꿀 수 있습니다.

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

에이전트에 해당 프리셋이 없으면 `--permissions`는 실패합니다. 이런 경우에 `leapmux agent open`의 `--prefer-permissions smart`는 에이전트를 일반 모드로 시작합니다. `leapmux agent providers`는 각 에이전트의 프리셋을 나열합니다.

터미널이나 스크립트에서 에이전트에 응답할 수도 있습니다.

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
```

작업을 허용한 다음 세션의 모드도 바꾸려면 프리셋을 추가하세요.

```sh
leapmux agent approve <agent> --permissions smart
```

에이전트는 자신의 요청을 승인하거나 자신의 권한을 바꿀 수 없습니다. 그 에이전트가 연 터미널이나 다른 에이전트도 대신 해 줄 수 없습니다. 하지만 에이전트는 자신을 연 에이전트만 아니면 다른 에이전트의 요청을 승인하고 권한을 바꿀 수 있습니다. 자신보다 넓은 권한을 가진 에이전트를 열 수도 있는데, 이를 거부하는 방법은 [신뢰 모델](/docs/security/trust-model/#what-an-agent-can-reach)에서 설명합니다. 질문과 시크릿에는 [`leapmux agent answer`](/docs/reference/commands/agents/#leapmux-agent-answer)를 사용하세요. 이 명령은 입력을 숨기는 프롬프트에서 시크릿을 요청하며, 명령에 적은 시크릿은 거부합니다.

## 문제가 생기면 {#if-something-goes-wrong}

- **Clear Context를 켰을 때 LeapMux가 승인을 보내지 않는 경우:** LeapMux가 에이전트의 계획을 읽지 못했습니다. 이대로 새 컨텍스트를 시작하면 계획이 담기지 않습니다. **Clear Context**를 끄고 계획을 다시 승인하세요.
- **Smart permissions가 없는 경우:** 에이전트가 이 기능을 제공하지 않거나, 계정 또는 계정의 관리자가 허용하지 않습니다.
- **에이전트가 작업을 계속하지 않는데 요청이 보이지 않는 경우:** 다른 에이전트나 하위 에이전트가 응답을 기다리고 있을 수 있습니다. 사이드바의 목록에서 응답이 필요한 탭을 찾을 수 있습니다. [확인이 필요한 탭](/docs/workspace/attention/)을 참고하세요.
- **macOS가 폴더에 대한 접근 권한을 묻는 경우:** 이 질문은 에이전트가 아니라 macOS가 하는 것입니다. 한 번만 답하면 되도록 하는 방법은 [LeapMux 설치하기](/docs/getting-started/installation/)에서 설명합니다.

## 관련 문서 {#related}

- [에이전트와 채팅하기](/docs/agents/chat/): 에이전트를 중단하고 다른 설정을 바꿉니다.
- [워크트리와 브랜치](/docs/workspace/worktrees-and-branches/): 에이전트마다 파일의 사본을 따로 줍니다.
- [기능 매트릭스](/docs/reference/agent-feature-matrix/): 에이전트별 승인, 질문, Plan 모드 지원을 확인합니다.
