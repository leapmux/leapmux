---
title: "에이전트 시작하기"
description: "LeapMux에서 코딩 에이전트를 시작하는 방법을 설명합니다. 폴더, Git 워크트리, 모델, 권한을 선택하고 첫 메시지를 보냅니다. 여러 에이전트를 한꺼번에 시작할 수도 있습니다."
type: docs
weight: 1
source_blob: 4900dfb9417f3dabd0bda37dcb403cc3a4c7aba6
---

원하는 폴더에서 코딩 에이전트를 시작하세요. 첫 메시지는 함께 보내도 되고, 보내지 않아도 됩니다.

## 시작하기 전에 {#before-you-begin}

다음이 필요합니다.

- 에이전트를 실행할 컴퓨터에 설치된 에이전트의 명령줄 프로그램. 터미널에서 프로그램을 한 번 실행해 로그인하세요. LeapMux는 그 로그인 정보를 사용합니다. 각 에이전트를 설정하는 방법은 [에이전트 페이지](/agents/)에 있습니다.
- 에이전트가 작업할 폴더(예: Git 저장소). 프로젝트가 없는 작업에는 [스크래치 폴더](#work-without-a-project)를 사용하세요.

## 에이전트 하나 시작하기 {#start-one-agent}

{{< screenshot src="new-agent-dialog" alt="런처. 위쪽에 Agent, Terminal, Browser 모드와 컴퓨터, 폴더, Git 모드, 옵션 버튼이 있고, 가운데에 첫 작업이 적힌 메시지 입력란이 있으며, 아래쪽에 에이전트, 추론 강도, 권한 모드, Keep Draft, Send가 있습니다." caption="런처에서는 에이전트를 실행할 위치를 메시지 입력란 위에서, 실행 방식을 아래에서 정합니다." >}}

1. 탭 표시줄에서 **New Agent**를 클릭하세요. 좁은 타일과 휴대폰에는 대신 **+** 버튼 하나가 표시됩니다. LeapMux Desktop에서는 `⌘N` / `Ctrl+N`을 눌러도 됩니다. 그러면 런처가 열립니다. 포커스가 있는 빈 타일에는 런처가 이미 표시되어 있습니다.
2. 메시지 입력란 위에 있는 버튼들을 보세요. 첫 번째 버튼에는 에이전트를 실행하는 컴퓨터의 이름이 표시됩니다. 지금 쓰는 컴퓨터라면 호스트 이름입니다. 다른 컴퓨터를 선택하려면 버튼을 클릭하세요.
3. 두 번째 버튼에는 [현재 탭의 폴더](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)가 표시됩니다. 폴더를 바꾸려면 버튼을 클릭하고 다른 폴더를 선택하세요. **Pinned**나 **Recent** 아래의 폴더를 클릭하거나, 트리에서 폴더를 찾아 **Use Folder**를 클릭하면 됩니다.
4. Git 저장소이면 다음 버튼에 `main · Use Current State`처럼 브랜치와 Git 모드가 표시됩니다. 버튼을 클릭하고 에이전트가 작업할 위치를 선택하세요.
   - **Use Current State**는 선택한 폴더에서 작업합니다.
   - **Create New Worktree**는 새 브랜치에 저장소의 별도 사본을 만듭니다. 두 에이전트가 한 저장소에서 작업할 때 사용하세요. 모든 Git 모드는 [워크트리와 브랜치](/docs/workspace/worktrees-and-branches/)에서 설명합니다.
5. 메시지 입력란 아래에서 `Claude Code · Sonnet`처럼 에이전트와 모델이 표시된 컨트롤을 클릭하세요. 에이전트와 그 모델을 선택하세요.
6. 작업 내용을 입력하고 **Send**를 클릭하세요. 파일을 추가하려면 클립 버튼을 클릭하거나 입력란에 붙여 넣으세요. 작업 없이 에이전트를 시작하려면 입력란을 비워 두고 **Open Without Sending**을 클릭하세요.

런처가 채팅으로 바뀝니다. 보낸 메시지가 표시되고, 에이전트가 작업을 시작합니다.

5단계의 목록에 원하는 에이전트가 없으면, 그 컴퓨터에 에이전트의 프로그램을 설치하고 목록의 검색란 옆에 있는 새로고침 버튼을 클릭하세요. 에이전트가 표시되지 않는 다른 원인은 [에이전트와 터미널 문제 해결하기](/docs/troubleshooting/agents-and-terminals/)에서 설명합니다.

{{< screenshot src="launcher-model-picker" alt="런처의 메시지 입력란 아래에서 연 목록. Search agent or model 검색란과 그 옆의 새로고침 버튼, 에이전트마다 하나씩 있는 행이 보입니다. Claude Code 행이 펼쳐져 모델 다섯 개가 표시되고, 선택된 Sonnet에 체크 표시가 있습니다." caption="검색란 옆의 버튼을 클릭하면 컴퓨터에서 에이전트를 다시 찾고, 각 에이전트에서 현재 사용할 수 있는 모델 목록도 새로 불러옵니다." >}}

3단계에서 폴더 트리 위의 눈 아이콘은 숨김 파일을 표시하고, 집 아이콘은 홈 폴더를 엽니다. Windows에서는 경로 옆의 메뉴에서 드라이브를 선택합니다.

기본 설정으로 에이전트를 바로 시작하려면 **New Agent** 옆의 화살표 메뉴(**More Options**)를 열고 에이전트의 아이콘을 클릭하세요. 이때도 에이전트는 현재 탭의 폴더에서 시작됩니다.

## 모델, 추론 강도, 권한 선택하기 {#choose-the-model-the-effort-and-the-permissions}

메시지 입력란 아래의 컨트롤은 에이전트의 실행 방식을 정합니다. 어떤 컨트롤이 있는지는 에이전트와 모델에 따라 다릅니다.

- **에이전트와 모델:** 목록에서 검색하거나, 맨 위에 있는 최근 모델을 선택하세요. [시작 기본값](/docs/agents/permissions/#launch-defaults)에 기본 에이전트와 모델을 설정해 두었고 대상 Worker에 설치되어 있으면, 새 런처가 이를 자동으로 선택합니다.
- **추론 강도:** 모델이 답하기 전에 생각하는 정도입니다. 새 에이전트는 시작 기본값에 추론 강도가 설정되어 있으면 그 값을 사용하고, 그렇지 않으면 자체 설정을 사용합니다. [추론 강도](/docs/agents/chat/#effort)를 참고하세요.
- **모드:** Plan 모드처럼 에이전트가 작업하는 방식입니다. 대부분의 에이전트에서는 묻지 않고 할 수 있는 일도 모드가 결정합니다. 새 에이전트는 [시작 기본값](/docs/agents/permissions/#launch-defaults)의 권한으로 시작합니다.
- **More Agent Options**(**…** 버튼): **Smart permissions**, **Bypass permissions**, 에이전트의 다른 설정이 있습니다. 좁은 타일에서, 그리고 일부 에이전트에서는 모드도 여기에 있습니다.

메시지 입력란 위의 **No Role** 버튼을 클릭하면 계정이나 저장소의 `.leapmux/conf/roles.yaml`에 정의된 "Reviewer" 같은 [역할](/docs/workspace/shared-memory/#give-an-agent-a-role)을 에이전트에 맡길 수 있습니다. 이 버튼은 역할이 하나 이상 있거나 공유 메모리가 켜져 있을 때 나타납니다. 역할에는 에이전트를 위한 지침이 들어 있으며, 목록에 있는 에이전트 중 해당 컴퓨터에서 작동하는 첫 번째 에이전트를 선택합니다. 역할의 다른 에이전트를 선택하려면 역할 메뉴의 **Agents of** `<role>` 아래에 있는 항목을 클릭하세요.

에이전트 자체를 제외한 모든 항목은 나중에 바꿀 수 있습니다. 역할은 탭의 메뉴에서, 나머지 설정은 채팅에서 바꾸세요.

## 초안 하나로 여러 에이전트 시작하기 {#start-several-agents-from-one-draft}

**Keep Draft**를 사용하려면 워크스페이스가 필요합니다. 워크스페이스를 만드는 런처(제목이 **Start Working**인 런처)에는 이 항목이 표시되지 않습니다. [분기](/docs/agents/restart-and-fork/#fork-a-conversation)할 때의 런처에도 표시되지 않습니다.

1. 보내기 전에 **Keep Draft**를 선택하세요.
2. 첫 번째 작업을 입력하고 **Send**를 클릭하세요. 에이전트가 백그라운드의 탭에서 시작됩니다. 런처는 메시지 입력란이 빈 채로 열려 있으며, 폴더, 에이전트, 설정을 유지합니다.
3. 다음 작업을 입력하고 보내세요.

**Create New Worktree**를 선택하면 런처가 에이전트마다 새 브랜치 이름을 제안하므로, 각 에이전트가 별도의 워크트리에서 작업합니다. 이번 한 번만 초안을 유지하려면 `⌥⌘Enter` / `Ctrl+Alt+Enter`를 누르세요.

## 에이전트에 폴더 추가하기 {#give-the-agent-more-folders}

에이전트는 둘 이상의 폴더에서 작업할 수 있습니다. 예를 들어 API와 그 클라이언트에서 함께 작업할 수 있습니다.

1. 폴더 옆의 **+**(**Add Folder**)를 클릭하고, 두 번째 폴더를 선택한 다음 **Use Folder**를 클릭하세요.
2. 새 행에서 전체 경로를 확인하세요. 추가한 폴더를 빼려면 **Remove**를 클릭하세요.

{{< screenshot src="agent-directories" alt="런처. payments-api 폴더가 있고, 그 아래 행에 두 번째 폴더 telemetry-store가 Make Primary, Remove 버튼과 함께 표시됩니다." caption="첫 번째 행의 폴더가 주 폴더입니다. 아래 행에는 나머지 폴더가 표시됩니다." >}}

첫 번째 행의 폴더가 주 폴더입니다. 에이전트는 이 폴더에서 시작하고, Git 모드도 이 폴더에 적용됩니다. **Make Primary**는 두 폴더를 맞바꿉니다. 폴더는 최대 32개까지 추가할 수 있습니다.

추가한 폴더에도 에이전트의 권한이 적용되므로, 에이전트는 그 폴더의 파일을 읽거나 변경하기 전에 물을 수 있습니다.

Hermes, Pi, Grok Build는 한 폴더에서만 작업합니다. 폴더를 추가한 뒤 Hermes나 Pi를 선택하면 **Use Primary Only**를 클릭하세요. Grok Build는 폴더가 둘 이상이면 시작되지 않습니다.

## 프로젝트 없이 작업하기 {#work-without-a-project}

스크래치 폴더는 LeapMux가 에이전트 하나 또는 터미널 하나를 위해 만드는 새 폴더입니다. 런처에서 폴더 옆의 **Scratch**를 클릭하세요. 그러면 앞서 선택한 폴더의 선택이 해제됩니다. 폴더를 추가했거나 Git 모드를 바꾼 상태였다면 메시지에 **Undo**가 표시됩니다. 직접 선택한 폴더를 다시 사용하려면 **Scratch**를 한 번 더 클릭하세요.

탭을 닫아도 파일은 해당 컴퓨터에 남습니다. 파일을 다시 찾으려면 탭을 닫을 때 나타나는 메시지에서 **View Folders**를 클릭하거나, 폴더 목록에서 **Previous Scratch Folders**를 선택하세요. 목록에는 각 폴더가 얼마나 오래되었는지도 표시됩니다.

사용자가 직접 연 탭의 스크래치 폴더는 사용자가 요청할 때만 LeapMux가 삭제합니다. **Previous Scratch Folders**에서 폴더 옆의 **Delete**를 클릭하거나, [워크스페이스를 삭제할 때](/docs/workspace/archive-and-delete/#decide-what-a-deletion-takes-with-it) 확인란을 선택하세요. 두 방법 모두 폴더의 모든 파일을 삭제하며, 되돌릴 수 없습니다. [자동화 실행](/docs/automations/runs/#cleanup-of-old-runs)이 만든 스크래치 폴더는 사용자가 실행을 이어받거나 탭을 고정하지 않은 한 자동 정리 과정에서 실행과 함께 삭제됩니다.

새 폴더 안에는 `.leapmux` 폴더가 있습니다. 스크래치 폴더를 다시 열 때 LeapMux는 이 하위 폴더로 스크래치 폴더를 식별합니다. 도구에 빈 폴더가 필요하면 그 도구가 사용할 하위 폴더를 따로 만드세요.

**스크래치 폴더를 다시 열려면 `.leapmux`를 그대로 두세요.** 이 폴더를 삭제하면 그 안에 저장된 계획과 업로드한 파일도 함께 삭제됩니다. 임시 파일을 지우려면 `.leapmux/tmp`만 삭제하세요.

스크래치 폴더에는 Git 모드가 없으며, 스크래치 폴더로는 대화를 재개하거나 분기할 수 없습니다.

## 제목을 정하거나 다른 탭 아래에 에이전트 열기 {#set-the-title-or-open-the-agent-under-another-tab}

대부분의 경우 필요하지 않은 설정은 메시지 입력란 위의 행에서 **Options**를 클릭하면 나타납니다.

- **Placement:** **Top-level**을 선택하거나, 다른 탭 아래에 에이전트를 열려면 **Child tab**을 선택하세요.
- **Title:** 탭의 이름입니다. LeapMux가 이름을 제안합니다.
- **Resume an existing session:** 이전 대화를 이어 갑니다. [이전 세션 재개하기](/docs/agents/restart-and-fork/#resume-an-old-session)를 참고하세요.
- **Start without the memory of the workspace:** 이 워크스페이스의 지침과 항목을 받지 않고 시작합니다. 독립적인 의견이 필요할 때 사용하세요. 저장소, 역할, **You** 적용 범위의 지침과 항목은 그대로 받으며, 나머지도 명령으로 읽을 수 있습니다. 이 확인란은 [공유 메모리](/docs/workspace/shared-memory/)가 켜져 있을 때 나타나지만, 새 워크스페이스의 런처에는 나타나지 않습니다.

Muse Code에서는 여기에 **Folder trust**가 추가됩니다. 이 설정은 Muse Code가 프로젝트의 설정을 불러올지 결정합니다.

## 명령줄에서 에이전트 시작하기 {#start-an-agent-from-the-command-line}

컴퓨터에서 사용할 수 있는 에이전트와 각 에이전트의 모델, 제공사, 옵션 기본값을 확인하려면 다음 명령을 실행하세요.

```sh
leapmux agent providers --options
```

에이전트 하나만 확인하려면 `leapmux agent providers claude --options`처럼 제공자 이름을 전달하고, 에이전트를 실시간으로 조회하려면 `--refresh`를 추가하세요.

다음 명령은 `~/src/shop` 저장소의 `fix-login` 브랜치용 워크트리를 만들고, 그 워크트리에서 Claude Code를 시작한 다음, 첫 메시지를 보냅니다.

```sh
leapmux agent open --provider claude --dir ~/src/shop --worktree fix-login --message "Fix the failing login test"
```

에이전트에 역할을 맡기려면 `--role <role>`을 추가하고, 역할의 에이전트 목록에서 특정 에이전트를 선택하려면 `--role-agent <number>`를 추가하세요. `leapmux agent open --role <role>`은 시작된 프로그램, 모델, 추론 강도, 권한, 옵션, 컴퓨터를 표준 오류에 안내 메시지로 출력합니다. 결과에는 에이전트의 ID가 표시됩니다. `leapmux agent send` 같은 다른 명령에 이 ID를 사용합니다. 모든 플래그는 [`leapmux agent open`](/docs/reference/commands/agents/#leapmux-agent-open)을 참고하세요.

## 관련 문서 {#related}

- [에이전트와 채팅하기](/docs/agents/chat/): 에이전트가 실행 중일 때 할 수 있는 일을 알아봅니다.
- [권한과 승인](/docs/agents/permissions/): 에이전트가 묻지 않고 하는 일을 알아봅니다.
- [에이전트를 병렬로 실행하기](/docs/guides/parallel-agents/): 작업 하나를 여러 에이전트에 나누어 맡깁니다.
- [탭 열기](/docs/workspace/open-a-tab/): 초안, 하위 탭, 시작이 완료되지 않은 경우를 알아봅니다.
