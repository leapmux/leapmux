---
title: "확인이 필요한 탭"
description: "어느 워크스페이스에서든 응답을 기다리는 에이전트를 찾고, 사이드바에서 바로 응답하고, 공유 메모리에 관한 결정을 내리고, 턴이 끝나면 소리로 알림을 받는 방법을 설명합니다."
type: docs
weight: 4
source_blob: 41b4c8deae10f8690a37ffd834ee7034423d9d23
---

LeapMux는 확인이 필요한 탭을 왼쪽 사이드바의 **Workspaces** 제목 바로 아래에 모아서 보여 줍니다. 이 페이지에서는 목록을 보는 방법, 목록에서 바로 에이전트에 응답하는 방법, 항목을 잠시 숨기는 방법을 설명합니다.

## 목록 보는 법 {#read-the-list}

이 목록에는 보관하지 않은 모든 워크스페이스의 항목이 가장 급한 것부터 나옵니다.

1. 권한, 답변, 계획 승인을 기다리는 에이전트
2. [공유 메모리](#answer-a-question-about-the-memory)에 관한 질문. 답변을 기다리는 동안에도 에이전트는 작업을 계속합니다.
3. 오류와 종료된 터미널
4. 완료된 턴과 터미널의 새 활동. 턴은 사용자의 메시지부터 마지막 답변까지 에이전트가 하는 작업입니다.

항목을 클릭하면 해당 탭으로 이동하고, `⇧⌘A` / `Ctrl+Shift+A`를 누르면 다음 항목의 탭으로 이동합니다. 목록에는 항목이 네 개까지 표시됩니다. 나머지를 보려면 **Show N More**를 클릭하세요.

화면에 보이는 탭의 오류나 업데이트는 목록에 나오지 않습니다. [하위 탭](/docs/workspace/open-a-tab/#open-a-child-tab)의 완료된 턴도 나오지 않습니다.

**Workspaces** 옆의 종 모양 아이콘을 클릭하면 목록을 숨기거나 표시합니다. 목록이 비어 있으면 아이콘이 사라집니다.

## 에이전트에 응답하기 {#answer-an-agent}

권한을 요청하는 항목에는 명령이나 파일이 표시됩니다. 응답하려면 **Allow** 또는 **Deny**를 클릭하세요. **Allow** 옆의 화살표 메뉴를 사용하면 작업을 허용한 다음 세션의 권한 모드까지 바꿀 수 있습니다. 각 버튼은 [사이드바에서 응답하기](/docs/agents/permissions/#answer-from-the-sidebar)에서 설명합니다.

질문이나 계획에 응답하려면 항목을 클릭하고 채팅에서 답하세요.

## 메모리에 관한 질문에 답하기 {#answer-a-question-about-the-memory}

메모리의 **Smart** 모드에서 에이전트는 모든 에이전트나 특정 역할의 에이전트에 적용될 메모리 항목을 추가하기 전에, 그리고 확인된 메모리 항목을 변경하기 전에 사용자에게 묻습니다. 질문에는 새 텍스트가 표시되며, 변경에 관한 질문이면 현재 텍스트도 함께 표시됩니다.

- **Allow**는 변경 내용을 저장하고, **Deny**는 거부합니다.
- **Allow** 옆의 화살표 메뉴에는 선택지가 두 개 더 있습니다. **Edit Before Allowing…**\ 을 선택하면 텍스트를 먼저 고칠 수 있습니다. **Allow for This Workspace Only**를 선택하면 이 워크스페이스의 에이전트에만 적용되도록 텍스트가 저장되며, 다른 모든 에이전트의 메모리는 바뀌지 않습니다.
- 에이전트가 묻는 이유를 확인하거나, 이유를 알려 주면서 거부하려면 질문을 클릭하세요.

LeapMux가 직접 묻는 질문도 두 가지 있습니다. 확인된 메모리 항목의 내용이 이제 `AGENTS.md`에도 있을 때 그 항목을 유지할지, 그리고 원격 저장소가 바뀐 저장소의 메모리를 유지할지 묻습니다. 이런 질문을 줄이는 방법은 [에이전트가 변경할 수 있는 것 정하기](/docs/workspace/shared-memory/#decide-what-agents-may-change)에서 설명합니다.

## 항목을 숨기거나 제거하기 {#hide-or-remove-an-item}

- 알람 시계 아이콘인 **Snooze for 30 Minutes**(30분 후 다시 알림)는 요청을 30분 동안 숨깁니다. 옆의 화살표를 클릭하면 **2 Hours**와 **Until Tomorrow at 9:00**도 선택할 수 있습니다. 그 전에라도 탭에 새로운 일이 생기면 항목이 다시 나타납니다. 에이전트는 요청이 숨겨진 것을 알지 못하며, 여전히 답변을 기다립니다.
- **×**\ 는 사용자에게 묻는 것이 없는 항목을 제거합니다. 요청이나 질문은 누군가 답하거나 에이전트가 취소할 때까지 목록에 남습니다.
- **Clear Done**은 완료된 턴과 새 활동을 목록에서 제거합니다. **Snooze**로 숨긴 항목은 그래도 다시 나타납니다. 이 버튼은 목록에 항목이 다섯 개 이상 있을 때 나타납니다.

## 검토하지 않은 변경 사항 확인하기 {#see-what-you-did-not-review}

[확인한 것으로 표시](/docs/guides/review-a-change/)하지 않은 변경 사항이 있는 워크스페이스가 세 개 이상이면, 아직 검토하지 않은 줄 수를 알리는 문구가 **In Progress** 아래에 나타납니다. 이 문구를 클릭하고 워크스페이스를 선택하면 그 워크스페이스에서 변경된 파일의 목록이 열립니다. [고정된 워크스페이스](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)는 세지 않습니다.

## 턴이 끝나면 소리로 알림 받기 {#hear-when-a-turn-ends}

에이전트가 턴을 마치거나, 답변을 기다리거나, 종료되면 LeapMux가 알림음을 냅니다. 알림음은 **Preferences → Notifications → Turn-end sound**에서 바꿀 수 있습니다. **Workspaces** 옆의 종 모양 아이콘에 줄이 그어져 있으면 알림음이 꺼져 있다는 뜻입니다.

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

메모리에 관한 질문에는 별도의 명령을 사용합니다. `leapmux memory requests`는 질문의 목록을 출력하고, `leapmux memory approve <change>`, `deny`, `snooze`는 질문에 답하거나 질문을 숨깁니다.

`leapmux tab list --attention`은 하위 탭의 완료된 턴도 출력합니다. 이 턴은 사이드바에 나오지 않습니다.

## 관련 문서 {#related}

- [권한과 승인](/docs/agents/permissions/): 에이전트가 얼마나 자주 물을지 정합니다.
- [워크스페이스 관리하기](/docs/workspace/workspaces/): 사이드바에서 탭을 찾고, 워크스페이스를 저장소별로 묶습니다.
- [키보드 단축키](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): 명령 팔레트로 승인 요청, 탭, 파일을 찾습니다.
