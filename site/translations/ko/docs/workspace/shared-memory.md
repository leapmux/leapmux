---
title: "공유 메모리와 역할"
description: "개발사가 다른 에이전트도 메모리 하나를 함께 쓸 수 있습니다. 정보를 저장하고, 에이전트가 변경한 내용을 검토하고, 에이전트에 역할을 맡기고, 기존 메모를 가져오는 방법을 설명합니다."
type: docs
weight: 5
source_blob: d60ee36ca81a3670d9b9310958c548f4ad37abb4
---

공유 메모리에는 개발사에 관계없이 LeapMux의 모든 에이전트가 읽는 정보와 지침이 들어 있습니다. 이 페이지에서는 공유 메모리를 켜는 방법, 항목을 다루는 방법, LeapMux가 항목을 저장하는 위치를 설명합니다.

**항목**은 "테스트 데이터베이스는 5433번 포트를 사용해야 함" 같은 정보 하나를 말합니다. 대부분의 항목은 에이전트가 저장하며, 사용자가 직접 추가할 수도 있습니다. **지침**은 "main에 절대 푸시하지 말 것"처럼 사용자가 승인하거나 직접 작성하는 규칙입니다.

## 공유 메모리 켜기 {#turn-the-shared-memory-on}

새 계정에서는 공유 메모리가 꺼져 있습니다.

1. **Preferences → Memory**를 여세요.
2. **Shared memory**를 켜세요.

스위치에는 무엇이 바뀌는지 설명하는 문구가 있습니다.

> Agents that LeapMux starts share one memory. While it is on, Claude Code, Codex, and Muse Code start without their own memories in LeapMux. Outside LeapMux, nothing changes. For an agent that already runs, its own memory changes at its next start. High-impact changes by agents appear in Tabs That Need You, and every change stays recoverable for 30 days. (LeapMux가 시작하는 에이전트는 메모리 하나를 함께 씁니다. 공유 메모리가 켜져 있는 동안 Claude Code, Codex, Muse Code는 LeapMux에서 자체 메모리 없이 시작됩니다. LeapMux 밖에서는 아무것도 바뀌지 않습니다. 이미 실행 중인 에이전트라면, 자체 메모리에 대한 변경은 다음에 시작할 때 적용됩니다. 에이전트가 만든 영향이 큰 변경은 확인이 필요한 탭에 표시되며, 모든 변경은 30일 동안 복구할 수 있습니다.)

그 밖의 에이전트는 모두 자체 설정을 그대로 유지합니다. 예를 들어 Grok Build나 Oh My Pi의 메모리를 켜 두었다면, LeapMux에서도 그대로 켜져 있습니다.

나중에 공유 메모리를 꺼도 LeapMux는 항목을 그대로 보관합니다.

{{< screenshot src="memory-preferences" alt="Memory 섹션. Shared memory 스위치, 가져오기, 메모리를 저장하는 컴퓨터의 목록이 있습니다." caption="Preferences → Memory." >}}

## 항목 보기와 변경하기 {#read-and-change-the-entries}

**Workspaces** 옆의 **`⋯`** 메뉴를 열고 **Memory…**\ 를 선택하세요. [명령 팔레트](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)에서 **Open Memory**를 선택해도 됩니다.

{{< screenshot src="memory" alt="왼쪽에는 메모리의 적용 범위 목록이, 오른쪽에는 한 저장소의 지침과 항목이 표시된 화면" caption="한 저장소의 항목." >}}

LeapMux는 **Memory**를 탭으로 엽니다. 지침과 작업 내용을 비교하려면 이 탭을 채팅이나 파일 옆에 놓으세요. 이 탭에서 항목의 변경 기록을 보거나 역할을 수정하거나 가져올 내용을 검토할 수 있습니다. 워크스페이스마다 같은 공유 메모리의 서로 다른 항목을 표시할 수 있습니다. LeapMux가 탭을 열 수 없으면 대화 상자를 엽니다.

왼쪽 목록에는 적용 범위가 표시됩니다. **적용 범위**는 어떤 에이전트가 항목을 받을지 결정합니다.

| 적용 범위 | 항목을 받는 에이전트 |
| --- | --- |
| **You** | 모든 컴퓨터의 모든 에이전트 |
| 저장소 | 사용자의 어느 컴퓨터에서든 이 저장소에서 작업하는 모든 에이전트 |
| 워크스페이스 | 이 워크스페이스의 모든 에이전트 |
| 역할 | 이 [역할](#give-an-agent-a-role)을 맡은 모든 에이전트 |

두 항목의 내용이 서로 어긋나면, LeapMux는 더 구체적인 항목을 따르라고 에이전트에 지시합니다. 우선순위는 워크스페이스, 역할, 저장소, **You** 순입니다. `AGENTS.md`는 **Confirmed**(확인됨) 표시가 없는 항목보다 우선합니다.

적용 범위는 항목을 분류하기 위한 것이며, 에이전트의 접근을 제한하지는 않습니다. 명령을 실행할 수 있는 에이전트는 다른 저장소의 항목도 읽고 변경할 수 있습니다. 모든 변경은 {{< duration account-store-retention >}} 동안 되돌릴 수 있습니다.

- **Add Entry**는 지금 보고 있는 적용 범위에 항목을 추가합니다.
- **Edit**는 항목을 변경합니다. 그러면 사용자가 내용을 승인했다는 뜻으로 **Confirmed** 표시가 붙습니다. 텍스트 입력란은 채팅의 컴포저처럼 작동하지만, 여기에서는 `Enter`를 누르면 항상 줄이 바뀝니다. 저장하려면 `⌘Enter` / `Ctrl+Enter`를 누르세요.
- **Move To**는 항목을 다른 적용 범위로 옮깁니다. 여러 항목을 한꺼번에 옮기려면 옮길 항목을 먼저 선택하세요.
- **Undo**는 **New** 표시가 있는 항목의 마지막 변경을 되돌립니다. 이 표시는 사용자가 메모리를 마지막으로 본 뒤에 에이전트가 항목을 변경했다는 뜻입니다.
- **History…**\ 는 이전 버전과 각 버전의 작성자를 보여 줍니다.
- 목록 맨 끝의 **Deleted**에는 복원할 수 있는 항목이 있습니다.

LeapMux는 삭제된 항목과 이전 버전을 {{< duration account-store-retention >}} 동안 보관합니다. 적용 범위마다 항목을 최대 500개까지 저장할 수 있으며, 항목 하나의 텍스트는 최대 4,096바이트입니다.

항목이 길면 다른 에이전트에는 제목과 첫 문장만 전달되는 경우가 많으므로, 꼭 알아야 할 정보는 제목과 첫 문장 양쪽에 적으세요. 항목을 마지막으로 작성하거나 내용이 맞다고 확인한 날짜도 함께 전달됩니다. 에이전트가 브랜치에서 작성한 항목이라면, 그 브랜치가 병합될 때까지 브랜치 이름도 전달됩니다. 가져온 메모에는 원래 프로그램이 메모를 작성한 날짜가 그대로 남습니다.

실행 중인 에이전트는 다음 입력과 함께 변경 사항을 받습니다. 에이전트에 현재 전달된 내용은 [**Agent Info**](/docs/agents/chat/#change-the-settings-during-a-session)의 **Memory** 행에서 확인할 수 있습니다.

## 에이전트가 변경한 내용 검토하기 {#review-what-agents-change}

에이전트가 공유 메모리, 역할, 지침, 공유 메모리 설정, 시작 기본값을 변경하면 바로 적용되며, 이전 버전은 {{< duration account-store-retention >}} 동안 복원할 수 있습니다. LeapMux는 비밀번호, 토큰, 키로 인식한 내용이 들어 있는 텍스트를 항상 거부하고, 화면에 보이지 않는 문자를 제거하므로 사용자와 에이전트는 같은 텍스트를 읽습니다.

**Repository**나 **Workspace** 적용 범위에서 확인되지 않은 일반 항목에는 **Memory…**\ 에서 **New** 표시와 클릭 한 번으로 되돌리는 **Undo** 버튼이 표시됩니다. 영향이 큰 변경은 [확인이 필요한 탭](/docs/workspace/attention/)에 검토 카드로 표시됩니다.

- **역할, 지침, 공유 메모리 설정, 시작 기본값:** 공유 메모리가 꺼져 있는 동안에도 에이전트가 생성·수정·삭제할 때마다 카드가 표시됩니다.
- **영향이 큰 항목:** **You** 항목, **Role** 항목, **Confirmed** 항목에 대한 에이전트의 모든 변경, **You**나 **Role**로의 이동, 삭제된 브랜치 정리로 인한 삭제나 이동, 이미 활성 카드가 있는 항목에 대한 모든 후속 변경에 카드가 표시됩니다.

{{< screenshot src="memory-question" alt="Review…, Snooze, Dismiss, Delete 버튼이 있는 Tabs That Need You의 New Entry: Token rotation 검토 카드" caption="영향이 큰 에이전트 변경 사항은 Tabs That Need You에 검토 카드로 표시됩니다." >}}

[확인이 필요한 탭](/docs/workspace/attention/)의 각 카드를 사용하면 에이전트를 중단하지 않고 처리할 수 있습니다.

- **Review…**\ 는 현재 상태, 버전 1 이후의 누적 변경 사항, 그리고 각 버전의 **Restore** 버튼이 있는 이전 버전 목록을 대화 상자로 엽니다. **Show Source**를 클릭하면 지침의 Markdown 원문을 볼 수 있습니다. **Acknowledge**를 클릭하면 현재 상태를 유지하고 카드를 지웁니다.
- **Restore**(이전 버전이 두 개 이상이면 **Restore…**)는 대상을 이전 버전으로 되돌립니다. **Deleted Role**을 복원하면 역할뿐 아니라 함께 삭제된 모든 항목도 복원됩니다(이미 복원했거나 다른 곳으로 옮긴 항목은 건너뜁니다).
- **Delete**는 새로 만든 항목이나 역할을 삭제합니다. 이미 항목이나 후속 수정이 있는 새 역할의 경우, 아무런 안내 없이 내용이 사라지지 않도록 **Delete**가 먼저 검토 대화 상자를 엽니다.
- **Snooze**는 카드를 30분, 2시간, 또는 내일 오전 9시까지 숨기고, **×**(Dismiss)는 현재 상태를 유지한 채 카드를 닫습니다. 카드를 닫거나 다시 알림으로 미루는 작업, 저장소를 연결하는 작업, 메모를 가져오는 작업은 사용자만 할 수 있습니다.

{{< screenshot src="role-approval-dialog" alt="변경된 Reviewer 역할의 검토 대화 상자. Bypass 경고, 현재 역할 필드, Changes since version 1, 버전별 Restore 버튼이 있는 Earlier versions, Acknowledge 버튼이 표시되어 있습니다." caption="Review…에서 변경된 역할은 Bypass 경고, 누적 diff, 버전별 Restore를 보여 줍니다." >}}

명령줄에서는 `leapmux memory notices`로 활성 검토 카드 목록을 보고, `leapmux memory notices <notice>`로 diff와 이전 버전을 보며, `leapmux memory revert <notice>`나 `leapmux role restore <role>`로 이전 버전을 복원하고, `leapmux role list --deleted`로 복원할 수 있는 삭제된 역할을 보며, `leapmux memory dismiss <notice>`나 `leapmux memory snooze <notice>`로 카드를 닫거나 다시 알림으로 미룰 수 있습니다.

## 에이전트에 역할 맡기기 {#give-an-agent-a-role}

역할은 "Reviewer"처럼 에이전트에 맡길 업무를 한 번 정의해 둔 것입니다. 지침, 선택적인 **When to use it** 설명, 그리고 **Starts with** 아래에 순서가 정해진 에이전트 목록이 들어 있습니다. 역할의 지침과 항목은 이 역할을 맡은 모든 에이전트에 전달됩니다.

1. 메모리를 열고 왼쪽 목록에서 **New Role…**\ 을 선택하세요.
2. **Name**, 선택적인 **When to use it** 설명, **Instructions**를 입력하세요.
3. **Starts with** 아래에서 프로그램, 모델, 추론 강도, 권한을 선택하거나, 런처가 [시작 기본값](/docs/agents/permissions/#launch-defaults) 또는 런처에서 마지막으로 선택한 값을 사용하도록 **Not set**으로 두세요.
4. 런처에서 메시지 입력란 위의 **No Role**을 클릭하고 역할을 선택하세요.

{{< screenshot src="role-dialog" alt="Name, When to use it, Instructions, 그리고 Starts with 아래의 에이전트 목록이 표시된 Edit Role 양식" caption="Edit Role: 이름, 사용 시점, 지침, 그리고 Starts with 아래의 순서가 정해진 에이전트 목록." >}}

그러면 역할에 정해 둔 값이 런처에 채워집니다. 실행 중인 에이전트의 역할을 바꾸려면 탭을 마우스 오른쪽 버튼으로 클릭하고 **Role**을 선택하세요. 에이전트는 다음 입력과 함께 새 지침을 받지만, 프로그램과 모델은 바뀌지 않습니다.

역할은 공유 메모리가 꺼져 있어도 작동합니다. 이때 역할을 맡은 에이전트는 지침만 받고 항목은 받지 않습니다. 공유 메모리가 꺼져 있는 동안에도 모든 에이전트는 명령으로 모든 역할과 그 역할의 지침을 읽고 역할, 지침, 공유 메모리 설정, 시작 기본값을 변경할 수 있으며, 각 변경 사항은 [확인이 필요한 탭](/docs/workspace/attention/)에 검토 카드로 표시됩니다.

독립적인 의견이 필요하면 새 에이전트를 [워크스페이스의 메모리 없이 시작](/docs/agents/start-an-agent/#set-the-title-or-open-the-agent-under-another-tab)할 수도 있습니다.

### 역할에 에이전트 여러 개 지정하기 {#give-a-role-several-agents}

역할 하나에는 **Starts with** 아래에 에이전트를 우선순위대로 최대 10개까지 넣을 수 있습니다.

- 행을 추가하려면 **Add Agent**를 클릭하고, 행의 순서를 바꾸려면 드래그 핸들을 쓰거나 **`⋯`** 메뉴에서 **Move Up**과 **Move Down**을 선택하세요.
- 행의 **`⋯`** 메뉴를 열면 **More Agent Options**를 설정하거나, 실행할 수 있는 **Machines**(정확한 이름이나 `*`, `?`가 들어간 패턴)를 제한하거나, **Systems**를 macOS, Linux, 또는 Windows로 제한할 수 있습니다.
- 역할로 에이전트 하나를 열면 LeapMux는 목록에서 해당 컴퓨터에 설치되어 있고 실행이 허용된 첫 번째 에이전트를 선택합니다. 역할의 다른 에이전트를 고르려면 런처에서 역할 메뉴를 열고 **Agents of** `<role>` 아래의 항목을 선택하세요.
- 계정 역할의 경우, 역할의 모든 에이전트가 같은 컴퓨터 하나만 정확한 이름으로 허용하면 런처가 그 컴퓨터를 자동으로 선택합니다. 저장소 역할은 선택된 컴퓨터를 바꾸지 않습니다.
- [`/leapmux-review`와 `/leapmux-council`](/docs/cli/agent-skills/) 같은 Agent Skills는 **When to use it** 설명을 읽으며, 같은 역할에서 사용할 수 있는 에이전트 여러 개를 순서대로 열 수 있습니다.

### 저장소에서 역할 공유하기 {#share-roles-in-a-repository}

팀과 역할을 공유하려면 Git 체크아웃 최상위에 `.leapmux/conf/roles.yaml`을 두세요.

```yaml
roles:
  - name: Reviewer
    when: A second opinion on a plan or a large diff.
    instructions: |
      Report only defects that you can prove in the code.
    agents:                         # The preferred one first.
      - provider: codex
        model: gpt-6.2
        effort: xhigh
        permissions: smart          # Or permission_mode.
        options:
          service_tier: fast
        workers: ["gpu-*"]          # Without it: each machine.
        systems: [linux]            # macos, linux, or windows. Without it: each system.
      - provider: claude
        model: opus
        effort: high
```

- **기준이 되는 폴더:** LeapMux는 새 워크트리나 브랜치를 만들기 전에 에이전트의 작업 폴더에서 `.leapmux/conf/roles.yaml`을 읽습니다. Git 밖의 폴더와 스크래치 폴더에는 저장소 역할이 없습니다.
- **양쪽에 같은 이름이 있는 경우:** 계정에도 같은 이름(대소문자 구분 없음)의 역할이 있으면, 이름으로 역할을 지정할 때 계정 역할이 우선합니다. 목록에는 둘 다 표시되며, 전체 ID `id:repository:<name>`을 쓰면 저장소 역할을 선택할 수 있습니다.
- **자체 메모리 없음:** 저장소 역할에는 역할 적용 범위의 공유 메모리가 없습니다. 프로젝트에 관한 정보는 대신 `--level repository`에 저장하세요.
- **새 에이전트에 변경 사항 적용:** 실행 중인 에이전트는 시작할 때 받은 지침을 그대로 유지합니다. `.leapmux/conf/roles.yaml`을 수정하면 새로 시작하는 에이전트와 역할을 다시 지정받는 에이전트에 적용됩니다.
- **파일 제한과 오류:** 파일은 최대 256 KB의 일반 파일이어야 합니다. 구문이나 스키마 오류가 있으면 해당 줄이 표시되며, 계정 역할이 숨겨지지는 않습니다.

저장소 역할은 추가 확인 없이 **Bypass permissions**를 설정할 수 있습니다. 신뢰하지 않는 저장소의 역할을 사용하기 전에 [직접 작성하지 않은 콘텐츠](/docs/security/trust-model/#content-that-you-did-not-write)를 참고하세요.

## 기존 메모 가져오기 {#import-the-notes-that-you-have}

많은 에이전트 프로그램이 작업하면서 자체 메모를 남깁니다. 이 메모는 사용자가 가져온 뒤에만 다른 에이전트도 볼 수 있습니다.

1. **Memory**나 **Preferences → Memory**에서 **Import Memories…**\ 를 클릭하세요.
2. 컴퓨터와 프로그램을 선택하세요.
3. 메모를 선택하고, 메모마다 적용 범위를 정한 다음, **Import**를 클릭하세요.

LeapMux가 프로그램의 파일을 변경하거나 삭제하는 경우는 없습니다. 나중에 가져오기를 다시 실행하면, LeapMux가 이전에 가져온 메모를 알아봅니다.

| 프로그램 | 메모가 있는 위치 |
| --- | --- |
| Claude Code | `~/.claude/projects/<project>/memory/` |
| Codex | `~/.codex/memories/MEMORY.md` |
| ZCode | `~/.zcode/cli/memories/projects/<project>/memory/` |
| Qoder CLI | `~/.qoder/memory/`와 `~/.qoder/projects/<project>/memory/` |
| Muse Code | `~/.local/share/muse/memory/`와 저장소의 `.agents/memory/` |
| Grok Build | `~/.grok/memory-v2/` |
| Oh My Pi | 자체 `memories` 폴더의 `learned.md` |
| Command Code | `~/.commandcode/taste/`와 저장소의 `.commandcode/taste/` |
| Hermes | `~/.hermes/memories/` |
| Antigravity CLI | `~/.gemini/antigravity/memory/` |

GitHub Copilot은 메모를 GitHub에 보관하므로, LeapMux로 가져올 수 없습니다.

## 정기적으로 정리하기 {#tidy-up-regularly}

공유 메모리가 커지면 항목을 검토하고, 중복을 병합하고, 오래된 사실을 저장소와 대조하고, 시대에 뒤떨어진 항목을 표시하는 자동화를 설정할 수 있습니다.

1. 메모리를 여세요(**Workspaces** 옆의 **`⋯`** → **Memory…**).
2. **Memory**의 사이드바에서 **Tidy Up Regularly…**\ 를 클릭하세요. 정리 일정, 지시 내용, 권한이 미리 채워진 상태로 **New Automation** 양식이 열립니다.
3. 컴퓨터, 에이전트, 일정을 선택하고 **Create Automation**을 클릭하세요.

명령줄에서 자동화를 만들려면 `leapmux memory tidy`(미리 보기는 `--dry-run`)를 실행하세요.

메모리 정리 자동화의 작동 방식은 다음과 같습니다.

- **충분히 변경되었을 때만 실행됩니다:** 예약된 실행 전에 LeapMux는 마지막 정리 이후 항목이 10개 이상 변경되었는지 검사합니다. 변경된 항목이 10개 미만이면 실행이 시작되지 않습니다.
- **검토 카드가 표시되는 항목:** 정리 에이전트는 확인되지 않은 항목을 직접 편집하거나 삭제하며, 확인된 항목, 사용자 적용 범위 항목, 역할 적용 범위 항목, 삭제된 브랜치 항목의 변경은 바로 적용되고 [확인이 필요한 탭](/docs/workspace/attention/)에 검토 카드로 표시되어 {{< duration account-store-retention >}} 동안 검토하거나 복원할 수 있습니다.
- **비용:** 각 실행은 사용자의 구독이나 API 키로 코딩 에이전트 세션을 시작하고, 사실을 검증하기 위해 여러 저장소를 읽습니다.
- **저장소 간 가시성:** 정리 에이전트 하나가 그 컴퓨터에 있는 모든 저장소의 메모리를 보므로, 한 저장소의 사실을 다른 저장소로 옮길 수 있습니다.
- **일시 정지 또는 필요할 때 실행하기:** 사이드바에서 자동화 워크스페이스의 **`⋯`** 메뉴를 열어 **Pause**나 **Run Now**를 선택하거나, 명령줄에서 `leapmux automation pause <automation>` 또는 `leapmux automation run <automation>`을 실행하세요.

## 항목을 AGENTS.md에 반영하기 {#write-entries-into-agentsmd}

팀과 LeapMux 밖의 에이전트에도 필요한 정보는 `AGENTS.md`로 옮기세요.

1. 메모리에서 저장소를 열고 **Incorporate into AGENTS.md…**\ 를 클릭하세요. 이 작업이 입력되고 새 워크트리가 선택된 상태로 런처가 열립니다.
2. 에이전트를 선택하고 **Send**를 클릭하세요. 에이전트가 별도의 브랜치에서, 지금도 유효한 항목을 파일에 적습니다.
3. 브랜치를 검토하고 병합하세요.

항목의 내용이 기본 브랜치에 들어가면 LeapMux가 그 항목을 삭제합니다. 사용자가 아니라 에이전트가 이 작업을 시작했다면, **Confirmed** 표시가 있는 항목마다 삭제하기 전에 LeapMux가 사용자에게 묻습니다. 삭제된 항목은 {{< duration account-store-retention >}} 동안 **Deleted**에서 찾을 수 있습니다.

## 메모리와 제목이 저장되는 위치 {#where-leapmux-keeps-the-memory-and-the-titles}

공유 메모리 전체와 모든 워크스페이스의 제목은 사용자의 컴퓨터마다 저장됩니다. 이 데이터는 그 컴퓨터에 있는 Worker의 `worker.db` 파일에 암호화되지 않은 텍스트로 들어 있습니다. Hub는 한 컴퓨터의 변경 사항을 다른 컴퓨터에 전달하기만 하며, 그 내용을 읽을 수 없습니다. 이 방식으로 무엇이 보호되는지는 [신뢰 모델](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)에서 설명합니다.

- **컴퓨터가 한 대 이상 온라인이어야 합니다.** 그렇지 않으면 앱은 마지막으로 받은 제목과 항목을 보여 주며, 이를 변경할 수는 없습니다.
- **새 컴퓨터**는 온라인 상태인 다른 컴퓨터에서 사본을 받습니다. 그때까지는 새 항목과 새 워크스페이스의 제목만 저장할 수 있습니다. 예전에 쓰던 다른 컴퓨터가 이제 없다면 LeapMux에서 [제거하세요](/docs/machines/workers/#remove-a-machine). 그러면 새 컴퓨터는 그때까지 자신에게 저장된 내용만으로 계속 작동합니다.
- **오프라인이었던 컴퓨터**는 다시 연결되면 변경 사항을 받습니다. 오프라인 상태로 {{< duration account-store-retention >}}이 넘게 지났으면 전체 사본을 받습니다.
- **제거한 컴퓨터**의 디스크에는 사본이 그대로 남으며, 그 뒤의 변경 사항은 전달되지 않습니다. 유일한 컴퓨터였다면 메모리와 제목을 잃게 됩니다. 단, [같은 컴퓨터를 다시 등록하면](/docs/self-hosting/managing-workers/#remove-a-worker) 되찾을 수 있습니다.

**Preferences → Memory → Where LeapMux keeps it**에는 컴퓨터의 목록이 표시되며, 어느 컴퓨터가 최신 상태인지도 확인할 수 있습니다.

### 백업해 두기 {#keep-a-backup}

컴퓨터가 두 대이면 두 번째 컴퓨터가 모든 내용의 백업이 됩니다. 한 대뿐이라면 가끔 다음 중 하나를 하세요.

- **메모리를 파일로 저장하세요.** 아무 적용 범위에서나 **`⋯`** 메뉴를 열고 **Export All…**\ 을 선택하세요. 파일에는 항목, 지침, 역할, 연결된 저장소가 들어 있습니다. 이전 버전, 삭제된 항목, 제목은 들어 있지 않습니다. 파일의 내용을 다시 불러오려면 **Import Memories…**\ 를 클릭하고 프로그램 목록에서 **Exported File…**\ 을 선택하세요.
- **[Worker를 백업하세요](/docs/self-hosting/upgrade-backup-remove/).** 워크스페이스의 제목까지 들어 있는 백업은 `worker.db`의 사본뿐입니다.

## 일부 에이전트의 제한 사항 {#limits-of-single-agents}

- **Command Code**는 메모리를 받지만, **Bypass permissions**를 선택한 경우에만 항목을 저장할 수 있습니다. 다른 모드에서는 권한이 필요한 명령을 모두 거부합니다.
- **Codex와 Muse Code**는 샌드박스의 네트워크가 꺼져 있는 동안 `leapmux`를 샌드박스 밖에서 실행해야 하므로 승인을 요청합니다. 에이전트가 Windows 컴퓨터에서 실행되는 경우를 제외하면, [단순한 `leapmux memory` 명령은 LeapMux가 직접 허용합니다](/docs/agents/permissions/#answer-an-approval-prompt). 그 밖의 승인 요청은 모두 사용자에게 표시됩니다.
- **프로그램의 하위 에이전트**는 메모리를 자동으로 받지 않습니다. Codex, Antigravity CLI, DeepSeek Harness는 예외입니다. 하위 에이전트는 `leapmux memory list`로 메모리를 읽을 수 있습니다.

## 명령줄 사용하기 {#use-the-command-line}

```sh
leapmux memory list --search "test database"
leapmux memory create "Port 5432 belongs to the main database." --title "The test database needs port 5433" --level repository
leapmux memory tidy --dry-run
leapmux memory export --output memory.md
leapmux agent open --role Reviewer
```

모든 명령은 [메모리와 역할 명령](/docs/reference/commands/memory/)에 나와 있습니다.

## 문제가 생기면 {#if-something-goes-wrong}

### 두 저장소가 항목을 함께 써야 하는 경우 {#two-repositories-should-share-their-entries}

LeapMux는 원격 저장소를 기준으로 저장소를 구별합니다. 체크아웃의 원격 저장소를 바꾸면 LeapMux가 항목을 유지할지 묻습니다. 포크나 미러라면 저장소의 **`⋯`** 메뉴에서 **Same Repository As…**\ 를 선택하세요. 그러면 두 저장소의 에이전트가 양쪽의 항목을 모두 읽습니다.

### 항목에 "Not sent yet"이 표시되는 경우 {#an-entry-shows-not-sent-yet}

이 컴퓨터가 Hub에 연결되어 있지 않거나, 다른 컴퓨터에서 공유 메모리의 사본을 아직 받지 못한 상태입니다. 그래서 아직 다른 컴퓨터에도, 어떤 에이전트에도 이 항목이 전달되지 않았습니다. 연결이 복구되거나 사본을 받으면 LeapMux가 항목을 보냅니다.

## 관련 문서 {#related}

- [확인이 필요한 탭](/docs/workspace/attention/): 에이전트가 변경한 내용을 검토하고 질문에 답합니다.
- [에이전트 시작하기](/docs/agents/start-an-agent/): 프로그램, 모델, 역할을 선택합니다.
- [워크스페이스 보관 또는 삭제하기](/docs/workspace/archive-and-delete/): 워크스페이스의 항목을 어떻게 할지 정합니다.
