---
title: "tmux나 다른 도구에서 옮겨 오기"
description: "에이전트, 셸, 스크립트를 여섯 단계로 tmux에서 LeapMux로 옮기고, 매일 하는 tmux 작업에 해당하는 방법을 찾고, Orca, Herdr, Paseo의 worktree를 가져옵니다."
type: docs
weight: 6
source_blob: 1f21ec0f932f782387b50eb82197ef4a33590000
---

이 페이지에서는 `tmux`에서 하던 작업을 세션 하나씩 LeapMux로 옮깁니다. 옮기는 동안 `tmux`를 열어 두어도 됩니다. Orca, Herdr, cmux, T3 Code, Paseo를 사용한다면 [다른 도구에서 옮겨 오기](#move-from-another-tool)로 이동하세요.

## 시작하기 전에 {#before-you-start}

- LeapMux를 설치하고 여세요. [빠른 시작](/docs/getting-started/quick-start/)에서 방법을 안내하고, 창의 각 부분도 설명합니다.
- 어떤 `tmux` 세션이 있는지 확인하세요. `tmux ls`가 세션 목록을 출력합니다.

달라지는 용어는 다음과 같습니다.

| tmux | LeapMux |
| --- | --- |
| 세션(session) | Workspace |
| 윈도우(window) | 탭 |
| Pane | Tile. 탭을 하나 이상 담습니다. |
| 서버(server) | LeapMux 앱 또는 서비스. 에이전트와 셸을 계속 실행합니다. |

가장 크게 달라지는 것은 에이전트를 보는 방식입니다. `tmux`에서는 에이전트의 터미널이 보입니다. LeapMux에서는 채팅이 보이고, 편집할 때마다 diff가 함께 표시됩니다. LeapMux는 [지원하는 에이전트](/agents/) {{< agent-provider-count >}}종에 이 채팅을 제공하며, 그 밖의 에이전트는 이전처럼 터미널 탭에서 실행됩니다.

## 작업 옮기기 {#move-your-work}

{{% steps %}}

### Workspace 만들기 {#create-a-workspace}

`⌥⌘N` / `Ctrl+Alt+N`을 누르거나, 왼쪽 사이드바의 **Workspaces** 옆에 있는 **`⋯`** 메뉴를 열고 **New Workspace…**\ 를 선택하세요. `tmux` 세션의 이름을 입력하고 **Create**를 클릭하세요. 빈 tile 하나가 있는 workspace가 열립니다. tile에는 탭을 여는 양식인 launcher가 표시됩니다.

### tmux에서 에이전트 종료하기 {#end-the-agent-in-tmux}

에이전트가 턴을 마칠 때까지 기다린 다음 `tmux`에서 종료하세요. 에이전트는 대화를 디스크에 보관합니다. 대화 하나를 동시에 두 프로그램에서 실행하지 마세요. 대화가 손상될 수 있습니다.

### LeapMux에서 대화 이어 가기 {#continue-the-conversation-in-leapmux}

1. launcher에서 **Agent**를 선택한 상태로 두세요. 메시지 입력란 아래에서 `tmux`에서 사용하던 에이전트를 선택하세요.
2. 메시지 입력란 위의 폴더 버튼을 클릭하고, 에이전트를 실행하던 폴더를 선택한 다음 **Use Folder**를 클릭하세요.
3. **Options**를 클릭하세요.
4. **Resume an existing session** 아래에서 대화를 선택하세요.
5. `What did we do last?` 같은 메시지를 입력하고 **Send**를 클릭하세요.

에이전트는 이전 대화를 바탕으로 답변합니다. 채팅에 이전 메시지가 보이지 않을 수 있지만, 에이전트는 그 내용을 기억합니다.

### 셸 열기 {#open-your-shells}

탭 표시줄에서 **New Terminal**을 클릭하고, 폴더를 선택한 다음 **Open Terminal**을 클릭하세요. 새 탭에서 셸이 열립니다. 그곳에서 서버나 로그 뷰어를 시작하세요.

### Tile 배치하기 {#arrange-the-tiles}

탭 표시줄 오른쪽에서 **Split Vertically**를 클릭하면 tile 두 개가 좌우로 놓이고, **Split Horizontally**를 클릭하면 위아래로 놓입니다. 새 tile은 비어 있습니다. 새 tile의 탭 표시줄로 탭을 드래그하거나, tile을 클릭하고 그 안에서 새 탭을 여세요.

### 이전 세션 닫기 {#close-the-old-session}

모든 것이 LeapMux에서 실행되면 `tmux` 세션을 닫으세요. 다음 명령은 세션에서 아직 실행 중인 모든 프로그램을 종료합니다.

```bash
tmux kill-session -t <session>
```

{{% /steps %}}

`tmux` 서버는 분리(detach)한 뒤에도 프로그램을 계속 실행합니다. LeapMux에서도 똑같이 하려면 창을 처음 닫기 전에 [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)을 읽으세요.

## 매일 하는 tmux 작업 {#your-daily-tmux-tasks}

`prefix`는 `tmux`의 접두 키이며, 기본값은 `Ctrl+B`입니다. 단축키는 macOS용을 먼저, Windows와 Linux용을 그다음에 표시합니다. 명령은 LeapMux의 터미널 탭에서 실행하며, `leapmux tree`가 각 workspace, tile, 탭의 ID를 출력합니다. LeapMux 밖에 있는 일반 터미널 프로그램에서 쓰는 명령도 하나 있습니다. `leapmux terminal attach`는 LeapMux의 터미널을 그 프로그램에 표시합니다.

| 작업 | tmux | LeapMux 앱 | 명령 |
| --- | --- | --- | --- |
| 세션 시작하기 | `tmux new -s api` | `⌥⌘N` / `Ctrl+Alt+N` | `leapmux workspace create api` |
| 실행 중인 것 나열하기 | `tmux ls` | 왼쪽 사이드바 | `leapmux tree` |
| 실행해 둔 채로 나가기 | `prefix d` | [계속 실행되는 것](/docs/machines/keep-agents-running/)을 읽은 다음 창 닫기 | `Ctrl+]`로 `leapmux terminal attach`에서 나가기 |
| 돌아오기 | `tmux attach -t api` | LeapMux를 열고 workspace 클릭 | `leapmux terminal attach <terminal>` |
| 셸이 있는 윈도우 열기 | `prefix c` | `⌘T` / `Ctrl+T` | `leapmux terminal open` |
| 다음 윈도우로 이동하기 | `prefix n` | `⌘]` / `Ctrl+]` | `leapmux tab reveal <tab>` |
| 좌우로 나누기 | `prefix %` | `⇧⌘\` / `Ctrl+Shift+\` | `leapmux tile split <tile>` |
| 위아래로 나누기 | `prefix "` | `⌘\` / `Ctrl+\` | `leapmux tile split <tile> --direction horizontal` |
| 윈도우 이름 바꾸기 | `prefix ,` | 탭 더블 클릭 | `leapmux tab rename <tab> <title>` |
| 이전 출력으로 스크롤하기 | `prefix [` | 스크롤, 또는 `⌥PageUp` / `Alt+PageUp` | `leapmux terminal read <terminal> --scrollback` |
| Pane 닫기 | `prefix x` | `⌘W` / `Ctrl+W` | `leapmux tab close <tab>` |
| 잠깐 쓸 셸 열기 | `tmux display-popup` | ``⌃` `` / ``Ctrl+` `` | `leapmux terminal quake open` |
| 응답이 필요한 pane 찾기 | 윈도우의 벨 표시 | `⇧⌘A` / `Ctrl+Shift+A` | `leapmux tree --attention` |

웹 브라우저는 새 탭을 여는 단축키 등 일부 단축키를 자체 기능에 사용합니다. [키보드 단축키](/docs/preferences/keyboard-shortcuts/)에서 전체 목록과 단축키를 바꾸는 방법을 확인할 수 있습니다.

Windows와 Linux의 터미널 탭에서는 `Ctrl+]`가 다음 탭으로 이동하는 단축키이므로, 이 키로 `leapmux terminal attach`에서 나갈 수 없습니다. 터미널 탭에서 이 명령을 실행한다면 `--detach ctrl-b`를 추가하세요. 그러면 `Ctrl+B`로 나갈 수 있습니다.

`tmux`의 기능 중 일부는 LeapMux에 없습니다.

- LeapMux에는 접두 키가 없으며, `.tmux.conf`도 읽지 않습니다.
- tile에는 확대(zoom) 기능이 없습니다. `⇧⌘O` / `Ctrl+Shift+O`를 누르면 탭이 tile 위에 놓인 플로팅 창에 표시됩니다.
- 여러 터미널에 동시에 입력할 수 없습니다.

## 스크립트 바꾸기 {#replace-your-scripts}

`tmux`용 스크립트는 pane에 입력하고, 일정 시간 기다린 다음, 화면을 읽습니다. `leapmux` 명령은 결과가 나올 때까지 스스로 기다립니다. 다음 예시는 명령을 바로 사용할 수 있는 LeapMux의 터미널 탭에서 실행하세요. 다른 터미널에서 명령을 사용하는 방법은 [명령줄 사용하기](/docs/cli/cli-guide/)에서 설명합니다. Linux용 `.AppImage` 패키지에는 `leapmux` 명령이 없으므로 [명령도 설치하세요](/docs/getting-started/installation/#install-the-leapmux-command).

다음 `tmux` 스크립트는 pane에서 테스트를 실행하고 항상 60초를 기다립니다.

```bash
tmux send-keys -t api 'make test; echo DONE' Enter
sleep 60
tmux capture-pane -p -t api
```

LeapMux에서는 같은 작업을 다음과 같이 합니다. 두 번째 명령은 터미널에 `DONE`이 나타나면 종료되고, 10분이 지나면 실패합니다.

```bash
T=$(leapmux terminal open -q)
leapmux terminal run "$T" 'make test; echo DONE' --wait --regex '^DONE$' --timeout 10m
leapmux terminal read "$T" --scrollback
```

에이전트에는 터미널이 필요하지 않습니다. `<agent>`를 에이전트 탭의 제목이나 ID로 바꾸세요. 이 명령은 에이전트가 작업을 마치면 응답을 출력합니다.

```bash
leapmux agent send <agent> 'Run the tests and fix the first failure' --wait
```

## 다른 도구에서 옮겨 오기 {#move-from-another-tool}

Orca, Herdr, cmux, T3 Code, Paseo의 worktree는 일반적인 Git worktree입니다. LeapMux에서는 이 worktree를 지금 있는 위치에서 그대로 열 수 있습니다.

{{< callout type="warning" >}}
옮기기를 마치기 전에는 이전 도구에서 작업을 삭제하거나 보관하지 마세요. 그렇게 하면 Orca와 Paseo는 작업의 worktree를 삭제하고, Orca는 브랜치까지 삭제합니다.
{{< /callout >}}

1. 저장소에서 `git worktree list`를 실행하세요. 각 worktree의 폴더가 출력됩니다.
2. 이전 도구에서 에이전트를 종료하세요.
3. LeapMux의 탭 표시줄에서 **New Agent**를 클릭하고 worktree의 폴더를 선택하세요.
4. **Options**를 클릭하고 **Resume an existing session** 아래에서 대화를 찾으세요. 에이전트가 평소 위치에 대화를 저장했다면 그곳에 있습니다. 없다면 새 대화를 시작하세요.

도구마다 다음과 같은 차이가 있습니다.

- **Orca:** Orca의 workspace는 worktree 하나입니다. LeapMux의 workspace에는 여러 worktree와 저장소의 탭을 담을 수 있습니다. LeapMux는 `orca.yaml`의 설정 스크립트를 실행하지 않으므로, 에이전트에 의존성을 설치해 달라고 요청하세요.
- **Herdr:** Herdr의 space나 workspace는 LeapMux의 workspace가 되고, pane은 tile이 됩니다. 에이전트는 채팅이 됩니다. 에이전트의 터미널 인터페이스를 계속 쓰려면 터미널 탭에서 시작하세요.
- **cmux:** 먼저 cmux 설정에서 "Clean Up Agent Worktrees"를 끄세요. 이 설정은 작업을 마친 에이전트의 worktree를 제거하며, 기본으로 켜져 있습니다. 스크립트에서는 `cmux chat send` 대신 `leapmux agent send --wait`를 사용하세요.
- **T3 Code:** T3 Code의 스레드는 에이전트 탭이 됩니다. LeapMux는 `t3.json`의 설정 스크립트를 실행하지 않습니다.
- **Paseo:** Paseo의 세션은 에이전트 탭이 됩니다. LeapMux는 `paseo.json`의 설정 훅을 실행하지 않으며, `.worktreeinclude`에 지정된 파일도 복사하지 않습니다.

[비교](/compare/) 페이지에서는 각 도구를 자세히 설명하고, 언제 그 도구가 더 나은 선택인지 알려 줍니다.

## 에이전트에 맡기기 {#let-your-agent-do-it}

지금 사용하는 코딩 에이전트에 다음 프롬프트를 붙여 넣으세요.

{{< copy-prompt label="코딩 에이전트에 전환 계획 요청하기" >}}
https://leapmux.dev/agent-guide.md 문서를 읽으세요. 그런 다음 내 Git 저장소, 설치된 코딩 에이전트 CLI, tmux 또는 worktree 스크립트를 살펴보세요. 알맞은 LeapMux 구성을 추천하고, 설치를 도와주고, 각 스크립트를 leapmux 명령으로 바꾸면 어떤 모습이 되는지 알려 주세요. 내가 동의하기 전에는 아무것도 변경하지 마세요.
{{< /copy-prompt >}}

## 다음 단계 {#next-steps}

- [에이전트를 병렬로 실행하기](/docs/guides/parallel-agents/): 작업 하나를 여러 에이전트와 worktree로 나누어 진행합니다.
- [SSH로 컴퓨터 추가하기](/docs/machines/ssh-hosts/): `ssh`와 원격 `tmux` 세션을 대체합니다.
- [키보드 단축키](/docs/preferences/keyboard-shortcuts/): 먼저 익힐 단축키를 배우고, 나머지는 원하는 대로 바꿉니다.
