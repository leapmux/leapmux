---
title: "워크스페이스 보관 또는 삭제하기"
description: "대화 기록을 남기려면 워크스페이스를 보관하고, 필요 없으면 삭제하세요. 디스크에 무엇이 남는지, 공유 메모리의 항목은 어떻게 되는지, 보관한 워크스페이스는 어떻게 복원하는지 설명합니다."
type: docs
weight: 7
source_blob: 049b2ed21e8db546a38b0854c3cdff8d70a651c0
---

작업이 끝난 워크스페이스는 정리하세요. 이 페이지에서는 보관과 삭제를 비교하고, 각각 무엇이 남는지 설명합니다.

## 보관과 삭제 중에서 선택하기 {#archive-or-delete}

대화 기록을 남겨 두려면 워크스페이스를 보관하세요. 필요하지 않으면 삭제하세요.

| | **Archive** | **Delete** |
| --- | --- | --- |
| 실행 중인 에이전트와 터미널 | 중지됨 | 중지됨 |
| 탭, 대화 기록, 레이아웃 | 읽기 전용으로 남음 | 사라짐 |
| [사이드 채팅](/docs/agents/side-chats/#find-a-side-chat-again) | 남음 | 마지막 질문 후 30일 동안 남음. 직접 삭제하려면 **Side Chats** 탭의 **All**에서 삭제하세요. |
| [공유 메모리](/docs/workspace/shared-memory/)의 항목 | 남지만 어떤 에이전트에도 전달되지 않음 | 직접 선택 |
| 파일, 브랜치, 워크트리 | 디스크에 남음 | 디스크에 남음(삭제하도록 선택한 스크래치 폴더는 제외) |
| 되돌리는 방법 | **Unarchive** | 없음 |

{{< callout type="warning" >}}
워크스페이스 삭제는 되돌릴 수 없습니다.
{{< /callout >}}

1. 워크스페이스의 **`⋯`** 메뉴를 여세요.
2. **Archive** 또는 **Delete**를 선택하세요.
3. 대화 상자에서 확인하세요.

워크스페이스를 **Archived** 섹션으로 드래그해도 됩니다. 그러면 같은 대화 상자가 열립니다.

이때 컴퓨터가 오프라인이면, 그 컴퓨터의 에이전트와 터미널은 컴퓨터가 다시 연결될 때 중지됩니다.

## 보관한 워크스페이스에서 작업 계속하기 {#continue-an-archived-workspace}

보관된 워크스페이스는 **Archived** 섹션으로 옮겨집니다. 대화 기록을 읽을 수는 있지만, 메시지를 보내거나 탭을 열거나 브랜치를 바꿀 수는 없습니다.

작업을 계속하려면 워크스페이스의 메뉴에서 **Unarchive**를 선택하세요. LeapMux가 에이전트를 다시 시작하고 대기열을 재개합니다. 단, 종료된 [자동화 실행](/docs/automations/runs/)의 에이전트는 중지된 상태로 남습니다. 자동화 워크스페이스의 보관을 해제하면 보관으로 인한 일시 정지만 해제되며, 다른 이유로 인한 일시 정지는 그대로 유지됩니다. 보관하면서 중단된 턴은 이어지지 않으므로, 에이전트에 작업을 계속하라고 지시하세요. 터미널에서 새 셸을 시작하려면 그 터미널에서 `Enter`를 누르세요.

**Archived** 옆의 **`⋯`** 메뉴에는 명령이 두 개 더 있습니다. **Unarchive All**은 보관된 모든 워크스페이스를 복원합니다. **Empty Archive…**\ 는 보관된 모든 워크스페이스를 삭제하고, 보관된 워크스페이스에 속한 자동화도 모두 삭제하며, 공유 메모리에 있던 그 워크스페이스들의 항목은 **Deleted**로 옮깁니다. 자동화 워크스페이스를 개별적으로 삭제해도 해당 자동화가 함께 삭제되고 일정과 검사가 중지됩니다.

## 함께 삭제할 것 정하기 {#decide-what-a-deletion-takes-with-it}

삭제 대화 상자에서는 워크스페이스에 다음 두 가지가 있을 때 각각 어떻게 할지 묻습니다.

- **공유 메모리에 있는 워크스페이스의 항목.** 워크스페이스에서 사용한 저장소로 옮기거나 삭제하세요. 삭제된 항목은 메모리의 **Deleted**에 {{< duration account-store-retention >}} 동안 남습니다. 워크스페이스의 지침은 워크스페이스와 함께 사라집니다.
- **워크스페이스의 [스크래치 폴더](/docs/agents/start-an-agent/#work-without-a-project).** 확인란을 선택하면 폴더도 함께 삭제됩니다. 이때 폴더의 모든 파일이 삭제되며, 되돌릴 수 없습니다. 폴더를 삭제하면 그 폴더에서 아직 답변 중인 [사이드 채팅](/docs/agents/side-chats/)도 모두 중지됩니다. 컴퓨터가 오프라인인 동안에는 확인란이 표시되지 않습니다.

워크스페이스를 삭제해도 워크트리는 디스크에 남습니다. 워크트리를 제거하려면 [오래된 워크트리 정리하기](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)를 참고하세요.

## 명령줄 사용하기 {#use-the-command-line}

```sh
leapmux workspace archive <workspace>
leapmux workspace unarchive <workspace>
leapmux workspace delete <workspace>
```

`leapmux workspace delete`는 워크스페이스의 항목도 삭제합니다. 일부를 남기려면 먼저 `leapmux memory move <entry> --to repository`로 옮기세요.

## 관련 문서 {#related}

- [워크스페이스 관리하기](/docs/workspace/workspaces/): 워크스페이스를 만들고, 사이드바에서 찾습니다.
- [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/): 에이전트가 중지되는 다른 경우를 알아봅니다.
- [워크트리 닫기와 삭제](/docs/workspace/close-and-delete-worktrees/): 지난 작업의 파일을 제거합니다.
