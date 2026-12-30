---
title: "확인이 필요한 탭"
description: "어느 워크스페이스에서든 응답을 기다리는 에이전트를 찾고, 사이드바에서 바로 응답하고, 공유 메모리에 관한 결정을 내리고, 턴이 끝나면 소리로 알림을 받는 방법을 설명합니다."
type: docs
weight: 4
source_blob: 9a24adf6b8e5947f399cff3d330224dc9c8b234e
---

LeapMux는 확인이 필요한 탭을 왼쪽 사이드바의 **Workspaces** 제목 바로 아래에 모아서 보여 줍니다. 이 페이지에서는 목록을 보는 방법, 목록에서 바로 에이전트에 응답하는 방법, 항목을 잠시 숨기는 방법을 설명합니다.

## 목록 보는 법 {#read-the-list}

이 목록에는 보관하지 않은 모든 워크스페이스의 항목이 가장 급한 것부터 나옵니다.

1. 권한, 답변, 계획 승인을 기다리는 에이전트
2. [공유 메모리](#review-changes-to-memory-roles-and-launch-defaults)에 관한 질문(원격 저장소 변경과 이제 `AGENTS.md`에 들어 있는 확인된 항목), [자동화 알림](/docs/automations/runs/#notifications-and-attention), 그리고 자동화, 역할, 지침, 공유 메모리 설정, 시작 기본값, 영향이 큰 메모리 항목에 대한 변경 후 검토 카드. 이 항목들이 기다리는 동안에도 에이전트는 작업을 계속합니다.
3. 오류와 종료된 터미널
4. 완료된 턴, **Tell Me**로 설정되어 끝난 자동화 실행, 터미널의 새 활동. 턴은 사용자의 메시지부터 마지막 답변까지 에이전트가 하는 작업입니다.

항목을 클릭하면 해당 탭으로 이동하고, `⇧⌘A` / `Ctrl+Shift+A`를 누르면 다음 항목의 탭으로 이동합니다. 목록에는 항목이 네 개까지 표시됩니다. 나머지를 보려면 **Show N More**를 클릭하세요.

화면에 보이는 탭의 오류나 업데이트는 목록에 나오지 않습니다. [음소거된 탭과 위임된 탭](/docs/workspace/tabs/#tab-notifications)의 항목도 나오지 않지만, 위임된 하위 탭이 승인 요청이나 질문의 응답을 기다리는 상태에서 상위 탭이 중지되거나 유휴 상태로 남아 있거나, [자동화 실행](/docs/automations/runs/#notifications-and-attention)이 사용자의 응답을 기다리는 경우에는 예외적으로 표시됩니다.

**Workspaces** 옆의 종 모양 아이콘을 클릭하면 목록을 숨기거나 표시합니다. 목록이 비어 있으면 아이콘이 사라집니다.

## 에이전트에 응답하기 {#answer-an-agent}

권한을 요청하는 항목에는 명령이나 파일이 표시됩니다. 응답하려면 **Allow** 또는 **Deny**를 클릭하세요. **Allow** 옆의 화살표 메뉴를 사용하면 작업을 허용한 다음 세션의 권한 모드까지 바꿀 수 있습니다. 각 버튼은 [사이드바에서 응답하기](/docs/agents/permissions/#answer-from-the-sidebar)에서 설명합니다.

텍스트가 길어 목록에 다 표시되지 않으면 **Allow** 대신 **Review…**\ 가 표시됩니다. 에이전트가 파일을 변경하려는 경우에는 항상 이 버튼이 표시됩니다. 버튼을 클릭하면 대화 상자에 전체 텍스트나 변경 내용이 표시되며, 그곳에서 작업을 허용하거나 거부할 수 있습니다.

질문이나 계획에 응답하려면 항목을 클릭하고 채팅에서 답하세요.

## 메모리, 역할, 시작 기본값 변경 사항 검토하기 {#review-changes-to-memory-roles-and-launch-defaults}

에이전트가 역할을 만들거나 수정·삭제하거나, 지침을 수정하거나, 공유 메모리 설정이나 [시작 기본값](/docs/agents/permissions/#launch-defaults)을 변경하거나, 영향이 큰 메모리 항목(**You**, **Role**, **Confirmed** 항목, **You**나 **Role**로의 이동, 또는 삭제된 브랜치 정리 변경)을 변경하면, 공유 메모리가 꺼져 있는 동안에도 그 변경이 바로 적용되고 여기에 검토 카드가 표시됩니다. 이 카드들은 자동화와 같은 변경 후 검토 방식을 따릅니다.

- **Review…**\ 는 현재 상태, 버전 1 이후의 누적 변경 사항, 그리고 각 버전의 **Restore** 버튼이 있는 이전 버전 목록을 대화 상자로 엽니다.
- **Restore**(이전 버전이 두 개 이상이면 **Restore…**)는 이전 버전으로 되돌립니다. **Deleted Role**을 복원하면 역할뿐 아니라 함께 삭제된 모든 항목도 복원됩니다.
- **Delete**는 새로 만든 항목이나 역할을 삭제합니다(새 역할에 이미 항목이나 후속 수정이 있으면 먼저 **Review…**\ 를 엽니다).
- **×**(Dismiss)는 현재 상태를 유지한 채 카드를 닫고, **Snooze**는 지정한 시각이 되거나 에이전트가 같은 대상을 다시 수정할 때까지 카드를 숨깁니다. 카드를 닫거나 다시 알림으로 미루는 작업은 사용자만 할 수 있습니다.
- **Bypass**나 묻지 않고 실행되는 에이전트를 선택하는 카드에는 사이드바와 **Review…**\ 에 주황색 경고가 표시됩니다.

{{< screenshot src="launch-defaults-approval-dialog" alt="변경된 Launch defaults의 검토 대화 상자. Bypass 경고, New agent tabs, Agents that an agent opens, New automations의 현재 기본값 표, Restore 버튼이 있는 Earlier versions, Dismiss 버튼이 표시되어 있습니다." caption="Review…에서 Changed Launch Defaults는 Bypass 경고, 현재 기본값, 버전별 Restore를 보여 줍니다." >}}

공유 메모리가 켜져 있으면 LeapMux가 변경 전에 묻는 질문도 두 가지 있습니다. 기본 브랜치의 `AGENTS.md`에 이제 들어 있는 확인된 항목을 삭제할지(**Keep** / **Delete**)와, Git 원격 저장소가 바뀐 저장소의 메모리를 유지할지(**Start Empty** / **Review…**) 묻습니다. 자세한 내용은 [에이전트가 변경한 내용 검토하기](/docs/workspace/shared-memory/#review-what-agents-change)를 참고하세요.

## 항목을 숨기거나 제거하기 {#hide-or-remove-an-item}

- 알람 시계 아이콘인 **Snooze for 30 Minutes**(30분 후 다시 알림)는 요청을 30분 동안 숨깁니다. 옆의 화살표를 클릭하면 **2 Hours**와 **Until Tomorrow at 9:00**도 선택할 수 있습니다. 그 전에라도 탭에 새로운 일이 생기면 항목이 다시 나타납니다. 에이전트는 요청이 숨겨진 것을 알지 못하며, 여전히 답변을 기다립니다.
- **×**\ 는 사용자에게 묻는 것이 없는 항목을 제거합니다. 요청이나 질문은 누군가 답하거나 에이전트가 취소할 때까지 목록에 남습니다.
- **Clear Done**은 완료된 턴과 새 활동을 목록에서 제거합니다. **Snooze**로 숨긴 항목은 그래도 다시 나타납니다. 이 버튼은 목록에 항목이 다섯 개 이상 있고 완료된 턴이 하나 이상 포함되어 있으며, 목록이 펼쳐져 있거나 접힌 나머지 항목이 모두 완료된 턴일 때 나타납니다.

## 검토하지 않은 변경 사항 확인하기 {#see-what-you-did-not-review}

[확인한 것으로 표시](/docs/guides/review-a-change/)하지 않은 변경 사항이 있는 워크스페이스가 세 개 이상이면, 아직 검토하지 않은 줄 수를 알리는 문구가 **In Progress** 아래에 나타납니다. 이 문구를 클릭하고 워크스페이스를 선택하면 그 워크스페이스에서 변경된 파일의 목록이 열립니다. [고정된 워크스페이스](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)는 세지 않습니다.

## 턴이 끝나면 소리로 알림 받기 {#hear-when-a-turn-ends}

에이전트가 턴을 마치거나, 답변을 기다리거나, 종료되면 LeapMux가 알림음을 냅니다. [음소거된 탭](/docs/workspace/tabs/#tab-notifications)에서는 알림음이 나지 않고, 위임된 탭에서는 승인 요청이나 질문에 사용자의 응답이 필요할 때만 알림음이 납니다. 알림음은 **Preferences → Notifications → Turn-end sound**에서 바꿀 수 있습니다. **Workspaces** 옆의 종 모양 아이콘에 줄이 그어져 있으면 알림음이 꺼져 있다는 뜻입니다.

알림음은 마지막으로 사용한 창에서만 납니다. 어떤 워크스페이스를 표시하든 브라우저 탭과 데스크톱 창은 각각 창 하나로 봅니다. 한 기기에서만 소리를 끄려면 그 기기에서 다음과 같이 하세요.

1. **Preferences → Notifications**를 여세요.
2. **Turn-end sound** 옆의 **Account default**를 클릭하고 **Override on This Device**를 선택하세요. 이 단계를 건너뛰면 다음에 선택하는 값이 모든 기기에 적용됩니다.
3. **None**을 선택하세요.

## 명령줄 사용하기 {#use-the-command-line}

다음 명령은 각각 목록을 출력하고, 탭의 항목을 두 시간 동안 숨기고, 탭의 항목을 제거합니다.

```sh
leapmux tab list --attention
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

메모리의 검토 카드와 질문에는 별도의 명령을 사용합니다. `leapmux memory notices`는 활성 검토 카드의 목록을 출력하고, `leapmux memory dismiss <notice>`, `revert <notice>`, `snooze <notice>`는 카드를 처리하며, `leapmux role restore <role>`은 역할과 함께 삭제된 항목을 복원합니다. 원격 저장소 변경과 파일 일치 질문은 `leapmux memory requests`, `approve`, `deny`, `snooze`로 처리합니다.

`leapmux tab list --attention`은 사이드바의 목록에 나오지 않는 [음소거된 탭과 위임된 탭](/docs/workspace/tabs/#tab-notifications)도 출력합니다. 각 탭의 알림 모드를 확인하려면 `--json`을 추가하세요.

## 관련 문서 {#related}

- [권한과 승인](/docs/agents/permissions/): 에이전트가 얼마나 자주 물을지 정합니다.
- [워크스페이스 관리하기](/docs/workspace/workspaces/): 사이드바에서 탭을 찾고, 워크스페이스를 저장소별로 묶습니다.
- [키보드 단축키](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): 명령 팔레트로 승인 요청, 탭, 파일을 찾습니다.
