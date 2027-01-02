---
title: "확인이 필요한 탭"
description: "여러 워크스페이스에서 응답을 기다리는 에이전트를 찾고, 사이드바에서 승인 요청에 응답하고, 변경 사항을 검토하고, 한 기기에서만 턴 종료 알림음을 끄는 방법을 설명합니다."
type: docs
weight: 4
source_blob: 771e5d95040ec7f7fbebaa9d82958d20bb0f943b
---

왼쪽 사이드바의 **Workspaces** 아래에서 어떤 에이전트가 응답을 기다리는지 확인하세요. 지금 보고 있는 채팅을 그대로 둔 채 사이드바에서 명령 실행을 승인할 수 있습니다.

{{< screenshot src="attention-list" alt="Workspaces 아래에서 Refunds의 Check retries가 go test ./... 실행 권한을 요청하고 있습니다. Telemetry의 Trace retention은 답변을 기다리고 있습니다." caption="명령 실행을 허용하거나 거부하려면 Allow 또는 Deny를 클릭하세요. 질문에 답하려면 Trace retention을 클릭하고 채팅에서 답하세요." >}}

## 목록 보는 법 {#read-the-list}

목록에서 탭을 클릭하면 해당 탭이 열립니다. 목록의 다음 탭으로 이동하려면 `⌘J` / `Ctrl+J`를 누르세요. Windows나 Linux에서 터미널에 포커스가 있으면 `Ctrl+Shift+J`를 누르세요. 이 단축키는 공유 메모리에 관한 질문처럼 탭이 없는 항목은 건너뜁니다.

**Workspaces** 옆의 종 모양 아이콘에 항목 수가 표시됩니다. 아이콘을 클릭하면 목록을 숨기거나 표시할 수 있습니다. 목록이 비면 아이콘이 사라집니다.

목록에는 보관하지 않은 모든 워크스페이스의 항목이 나옵니다. 처음에는 네 개까지 표시됩니다. 나머지를 보려면 **Show N More**를 클릭하세요.

| 순서 | 표시되는 항목 |
| --- | --- |
| 1 | 권한, 답변, 계획 승인을 기다리는 에이전트 |
| 2 | [공유 메모리에 관한 질문](#review-changes-to-memory-roles-and-launch-defaults), [자동화 알림](/docs/automations/runs/#notifications-and-attention), 에이전트가 변경한 내용을 검토하는 카드 |
| 3 | 오류와 종료된 터미널 |
| 4 | 완료된 턴, **Tell Me**로 설정한 자동화의 실행 완료 알림, 터미널의 새 출력 |

한 턴은 사용자가 메시지를 보낼 때부터 에이전트가 마지막 답변을 보낼 때까지입니다. 화면에 보이는 탭의 오류나 업데이트는 목록에 나오지 않습니다. 사용자의 응답이 필요한 요청은 그대로 표시됩니다.

보통은 [음소거된 탭과 위임된 탭](/docs/workspace/tabs/#tab-notifications)이 목록에 나오지 않습니다. 다음 두 경우에는 사용자가 응답해야 할 수 있습니다.

- 위임된 하위 탭이 권한이나 답변을 기다리는 동안 상위 탭이 중지되거나 유휴 상태로 남아 있는 경우
- [자동화 실행](/docs/automations/runs/#notifications-and-attention)이 사용자의 답변을 기다리는 경우. 해당 탭을 음소거했어도 마찬가지입니다.

## Overview 열기 {#open-overview}

`⇧⌘O` / `Ctrl+Shift+O`를 누르거나 명령 팔레트에서 **Toggle Overview**를 선택하세요. 워크스페이스 섹션 메뉴에서 **Overview**를 선택해도 됩니다. 표시 범위를 바꾸려면 **Current Workspace** 또는 **All Workspaces**를 선택하세요.

작업 화면 옆에 Overview를 열어 두려면 **Open in Tab**을 클릭하세요. 탭에는 선택한 표시 범위와 기간이 그대로 유지됩니다.

Overview에는 확인이 필요한 항목, 작업 중인 에이전트, 최근 작업 요약이 한곳에 표시됩니다. **Since you were away (digest)**\ 에서 **Last Visit**, **1h**, **24h**, **7d** 중 하나를 선택하세요. 요약에는 온라인 Worker에서 완료된 턴 수, 할 일 수, 자동화 실행 횟수, 기록된 사용량이 표시됩니다.

{{< screenshot src="workspace-overview" alt="Needs attention, Active & working, Since you were away (digest) 섹션을 보여 주는 Overview." >}}

명령줄에서 현재 상태를 확인하려면 `leapmux tree`를, 최근 작업을 확인하려면 `leapmux digest --since 24h`를 실행하세요.

## 에이전트에 응답하기 {#answer-an-agent}

결정하기 전에 탭 제목 아래의 명령이나 파일 이름을 확인하세요.

- **Allow**는 작업을 허용합니다. **Deny**는 작업을 거부합니다. **Deny & Stop**은 작업을 거부하고 턴도 끝냅니다.
- **Allow** 옆의 화살표를 클릭하면 작업을 허용하면서 남은 세션에 적용할 권한 모드도 바꿀 수 있습니다.
- 파일을 변경하는 요청이거나 사이드바에 요청 전체를 표시할 수 없는 경우에는 **Allow** 대신 **Review…**\ 가 표시됩니다. 대화 상자에서 요청을 확인한 뒤 결정하세요. LeapMux가 요청의 인수 중 일부를 알지 못하면 **Open Chat**을 클릭하세요.

질문이나 계획에 응답하려면 탭 제목을 클릭하고 채팅에서 답하세요. 각 승인의 적용 범위는 [사이드바에서 응답하기](/docs/agents/permissions/#answer-from-the-sidebar)를 참고하세요.

## 메모리, 역할, 시작 기본값 변경 사항 검토하기 {#review-changes-to-memory-roles-and-launch-defaults}

검토 카드에 표시된 변경 사항은 이미 적용된 상태입니다. 사용자가 검토하는 동안에도 에이전트는 작업을 계속할 수 있습니다.

공유 메모리가 꺼져 있어도 에이전트가 역할, 지침, 메모리 설정, [시작 기본값](/docs/agents/permissions/#launch-defaults) 중 하나를 변경하면 카드가 표시됩니다. [메모리 항목의 변경이 미치는 영향이 클 때](/docs/workspace/shared-memory/#review-what-agents-change)나 [자동화를 변경할 때](/docs/automations/runs/#when-an-agent-changes-an-automation)도 카드가 표시됩니다.

**Review…**\ 를 클릭하면 현재 상태를 버전 1과 비교하고 이전 버전을 살펴볼 수 있습니다. 변경된 설정에서 **Bypass**나 사용자에게 묻지 않고 실행되는 에이전트를 선택한 경우에는 카드와 대화 상자에 주황색 경고가 표시됩니다.

{{< screenshot src="launch-defaults-approval-dialog" alt="Changed Launch Defaults 대화 상자에 주황색 Bypass 경고와 현재 기본값이 표시되고 이전 버전마다 Restore 버튼이 있습니다." caption="이전 버전으로 되돌릴지 결정하기 전에 현재 권한을 확인하세요." >}}

검토 카드를 닫거나 다시 알림으로 미루는 작업은 사용자만 할 수 있습니다. **Deleted Automation** 카드는 다시 알림으로 미룰 수 없습니다. 자동화 검토 카드를 닫으면 해당 변경 사항에 대해 저장된 이전 버전도 삭제됩니다.

- 변경 사항을 유지하려면 카드의 **×**\ 를 클릭하거나 대화 상자의 **Dismiss**를 클릭하세요.
- 변경을 되돌리려면 **Restore**를 클릭하세요. 이전 버전이 여러 개라면 **Restore…**\ 를 클릭하고 버전을 하나 선택하세요. 삭제된 역할을 복원하면 함께 삭제된 항목도 복원됩니다.
- 새 항목이나 역할을 삭제하려면 **Delete**를 클릭하세요. 새 역할에 이미 항목이 있거나 역할을 만든 뒤 추가로 수정했다면 검토 대화 상자가 먼저 열립니다.

공유 메모리가 켜져 있으면 다음 두 경우에는 사용자가 질문에 답해야 LeapMux가 변경 사항을 적용합니다.

- 에이전트가 확인된 항목을 `AGENTS.md`나 `CLAUDE.md`에 추가하는 작업을 시작한 경우, 해당 내용이 기본 브랜치에 반영되면 LeapMux가 메모리 항목을 어떻게 처리할지 묻습니다. 항목을 유지하려면 **Keep**을, 삭제하려면 **Delete**를 선택하세요. 파일은 그대로 유지됩니다.
- Git 체크아웃이 다른 원격 저장소를 가리키게 되면 **Start Empty**를 선택해 새로 시작할 수 있습니다. 공유 메모리를 유지하려면 먼저 **Review…**\ 를 클릭해 두 저장소를 비교하세요.

## 항목을 숨기거나 제거하기 {#hide-or-remove-an-item}

알람 시계 아이콘을 클릭하면 요청을 30분 동안 숨길 수 있습니다. 다른 시간을 지정하려면 시계 옆의 화살표를 클릭하고 **2 Hours** 또는 **Until Tomorrow at 9:00** 중 하나를 선택하세요.

{{< screenshot src="attention-snooze" alt="Trace retention의 알람 시계 메뉴에서 30 Minutes, 2 Hours, Until Tomorrow at 9:00 중 하나를 선택할 수 있습니다." caption="다시 알림을 설정하면 요청이 숨겨집니다. 에이전트는 계속 답변을 기다립니다." >}}

탭에 새로운 일이 생기거나 에이전트가 같은 항목을 다시 수정하면 숨겨 둔 항목이 예정 시각보다 일찍 나타날 수 있습니다.

- 업데이트를 목록에서 지우려면 **×**\ 를 클릭하세요. 요청은 누군가 답하거나 에이전트가 취소할 때까지 목록에 남습니다.
- 완료된 턴과 터미널의 새 출력을 목록에서 지우려면 **Clear Done**을 클릭하세요. 다시 알림으로 미룬 항목은 나중에 다시 나타납니다.

목록에 항목이 다섯 개 이상 있고 그중 완료된 턴이나 터미널의 새 출력이 하나 이상이면 **Clear Done**이 표시됩니다. 접힌 목록에 다른 종류의 항목이 하나라도 숨겨져 있으면 먼저 **Show N More**를 클릭하세요.

## 검토하지 않은 변경 사항 확인하기 {#see-what-you-did-not-review}

[확인한 것으로 표시](/docs/guides/review-a-change/)하지 않은 변경 사항이 있는 워크스페이스가 세 개 이상이면, 아직 검토하지 않은 줄 수를 알리는 문구가 **Workspaces** 섹션에 나타납니다. 이 문구를 클릭하고 워크스페이스를 선택하면 그 워크스페이스에서 변경된 파일의 목록이 열립니다. [고정된 워크스페이스](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)는 세지 않습니다.

## 턴이 끝나면 소리로 알림 받기 {#hear-when-a-turn-ends}

에이전트가 턴을 마치거나, 답변을 기다리거나, 종료되면 LeapMux가 알림음을 낼 수 있습니다. 알림음은 마지막으로 사용한 브라우저 탭이나 데스크톱 창에서만 1분에 최대 한 번 납니다.

음소거된 탭에서는 알림음이 나지 않습니다. 위임된 탭에서는 승인 요청이나 질문에 사용자의 응답이 필요할 때만 알림음이 납니다. 그 밖에 알림음이 나지 않는 경우는 [알림(Notifications)](/docs/preferences/settings/#notifications)을 참고하세요.

**Workspaces** 옆의 종 모양 아이콘에 줄이 그어져 있으면 알림음이 꺼져 있다는 뜻입니다. 한 기기에서만 알림음을 끄려면 해당 기기에서 설정을 바꾸세요.

1. **Preferences → Notifications**를 여세요.
2. **Turn-end sound** 옆의 **Account default**를 클릭하고 **Override on This Device**를 선택하세요. 이 단계를 건너뛰면 계정 전체의 알림음이 바뀝니다.
3. **None**을 선택하세요.

{{< screenshot src="attention-sound" alt="Turn-end sound 옆의 Account default 메뉴에 Use Account Default와 Override on This Device가 표시되어 있습니다." caption="None을 선택하기 전에 Override on This Device를 선택하세요." >}}

## 명령줄 사용하기 {#use-the-command-line}

다음 명령으로 확인이 필요한 탭의 목록을 보세요. 음소거된 탭과 위임된 탭도 표시되지만 다시 알림으로 미룬 탭은 표시되지 않습니다. 각 탭의 알림 모드를 보려면 `--json`을 추가하세요.

```sh
leapmux tab list --attention
```

`<tab>`을 탭 ID로 바꾸세요. 첫 번째 명령은 해당 탭의 다시 알림을 두 시간 뒤로 설정합니다. 두 번째 명령은 업데이트를 목록에서 지웁니다. 아직 응답이 필요한 요청은 지울 수 없습니다.

```sh
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

공유 메모리, 역할, 시작 기본값에 관한 질문과 검토 카드에는 다음 [명령](/docs/reference/commands/memory/)을 사용하세요. 자동화 카드에는 [별도의 명령](/docs/reference/commands/automations/)을 사용하세요.

| 작업 | 명령 |
| --- | --- |
| 검토 카드 목록 보기 | `leapmux memory notices` |
| 카드 닫기 또는 변경 되돌리기 | `leapmux memory dismiss <notice>` 또는 `leapmux memory revert <notice>` |
| 삭제된 역할과 그 항목 복원하기 | `leapmux role restore <role>` |
| 질문 목록 보기 | `leapmux memory requests` |
| 질문에 답하기 | `leapmux memory approve <change>` 또는 `leapmux memory deny <change>` |
| 카드나 질문에 다시 알림 설정하기 | `leapmux memory snooze <id>` |

## 관련 문서 {#related}

- [권한과 승인](/docs/agents/permissions/): 에이전트가 얼마나 자주 물을지 정합니다.
- [워크스페이스 관리하기](/docs/workspace/workspaces/): 사이드바에서 탭을 찾고, 워크스페이스를 저장소별로 묶습니다.
- [키보드 단축키](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): 명령 팔레트로 승인 요청, 탭, 파일을 찾습니다.
