---
title: "개발자 도구 설정하기"
description: "앱이나 leapmux setup으로 각 컴퓨터에 leapmux 명령, 셸 자동 완성, Agent Skills를 설치하고, 복구하고, 제거하는 방법을 설명합니다."
type: docs
weight: 2
source_blob: 71c3f7a05cdbe486f0cac1f7ef42de999b75a724
---

개발자 도구는 일반 터미널에서 쓰는 `leapmux` 명령과 에이전트가 쓰는 Agent Skills를 말합니다. 이 페이지에서는 개발자 도구를 설치하고, 복구하고, 제거하는 방법을 설명합니다. LeapMux는 컴퓨터의 사용자 계정에 다음과 같이 설치합니다.

| 스위치 | 설치되는 것 | 위치 |
| --- | --- | --- |
| **Terminal** | `leapmux`, `lmx`, 그리고 Bash, Zsh, Fish, PowerShell, Nushell, Elvish용 자동 완성 | `~/.local/bin`. Windows에서는 `%LOCALAPPDATA%\leapmux\data\bin` |
| **Coding agents** | [Agent Skills](/docs/cli/agent-skills/) | `~/.agents/skills`, 그리고 `~/.claude/skills`처럼 LeapMux가 찾은 에이전트의 폴더 |

macOS와 Linux에서 LeapMux는 두 명령을 모두 심볼릭 링크로 설치합니다. `lmx`는 같은 폴더의 `leapmux`를 가리킵니다. LeapMux Desktop과 Worker를 같은 운영체제 계정으로 실행하면 두 링크를 공유합니다. 둘 다 같은 빌드를 사용하면 어느 쪽을 시작해도 셸에서 실행하는 `leapmux` 파일은 바뀌지 않습니다.

## 앱에서 설치하기 {#install-them-in-the-app}

LeapMux는 컴퓨터가 연결될 때마다 해당 컴퓨터의 개발자 도구를 확인합니다. 기본적으로 두 스위치 중 하나라도 꺼져 있거나 도구를 복구해야 하면 배너가 나타납니다. 파일이 없거나 버전이 오래된 경우도 여기에 해당합니다. 오프라인 상태이거나 통신할 수 없는 컴퓨터는 건너뜁니다.

**Review…** 버튼을 클릭하면 **Preferences → Developer Tools**에서 해당 컴퓨터를 확인할 수 있습니다. LeapMux Desktop에 **Set Up** 버튼이 보이면 클릭 한 번으로 이 컴퓨터에 필요한 도구의 설정을 마칠 수 있습니다. 도구는 그대로 두고 [설정 알림만 끌 수도 있습니다](/docs/preferences/settings/#developer-tools).

1. **Preferences → Developer Tools**를 여세요. 목록에는 에이전트를 실행하는 컴퓨터, 즉 Worker가 표시됩니다. LeapMux Desktop에서는 지금 사용하는 컴퓨터도 표시됩니다.
2. 원하는 컴퓨터에서 **Terminal**과 **Coding agents** 중 하나를 켜거나 둘 다 켜세요. 컴퓨터가 여러 대이면 **Turn On Terminal for All**과 **Turn On Coding Agents for All**로 모든 컴퓨터에서 한꺼번에 켤 수 있습니다.
3. 그 컴퓨터에서 터미널 창을 새로 열고 `leapmux --version`을 실행하세요.

{{< screenshot src="preferences-devtools" alt="Developer Tools 페이지. Linux 컴퓨터와 Windows 컴퓨터가 한 행씩 있습니다. 각 행에는 Terminal 스위치와 Coding agents 스위치가 있고, Windows 행에는 1 issue라는 표시와 Fix (1) 버튼이 있습니다." caption="컴퓨터마다 한 행이 있습니다. 스위치가 켜져 있고 복구할 항목이 있으면 Fix 버튼이 나타납니다." >}}

- **복구:** **Fix**는 스위치 하나를 복구하고, **Fix All**은 모두 복구합니다. 버튼의 숫자는 LeapMux가 교체할 파일의 수입니다. LeapMux는 교체하기 전에 각 파일의 사본을 저장하며, **Changes**에서 사본의 목록을 볼 수 있습니다.
- **업데이트:** LeapMux Desktop과 각 Worker는 시작할 때마다 각자 사용하는 도구를 업데이트합니다. **Coding agents**가 켜져 있으면 LeapMux가 관리하는 스킬을 업데이트하고, 사용자가 수정한 사본은 그대로 둡니다. 나중에 다른 에이전트를 설치하면 **Fix**를 클릭해 그 에이전트의 폴더에 스킬을 추가하세요.
- **제거:** 스위치를 끄세요. LeapMux는 자신이 설치한 파일을 제거하고, 사용자가 수정한 파일은 남겨 둡니다.
- **셸 시작 파일:** LeapMux는 셸의 시작 파일에 한 줄을 추가합니다. 이 줄을 보려면 컴퓨터의 행을 펼치고 **Show Startup Line**을 선택하세요. 이 줄을 삭제하면 **Add It Back**을 선택할 때만 LeapMux가 다시 추가합니다. Fish에서는 줄 대신 파일을 추가합니다.

## 셸에서 설치하기 {#install-them-from-a-shell}

`leapmux setup`은 명령을 실행한 컴퓨터에서 같은 일을 합니다. 무언가를 변경하기 전에 계획을 보여 주고 사용자에게 묻습니다.

```sh
leapmux setup
```

- `terminal`이나 `agents`를 추가하면 하나만 설정합니다. `--off`를 추가하면 제거합니다.
- `--dry-run`은 계획만 보여 주고, `--yes`는 질문을 건너뜁니다.
- `--force`는 사용자가 수정한 파일까지 교체합니다. 그 전에 사본을 저장합니다.
- `leapmux setup status`는 무엇이 켜져 있고 무엇을 복구해야 하는지 보여 줍니다.

다른 Worker를 설정하려면 앱의 스위치를 사용하세요. 셸에서는 `leapmux setup --worker name:build-box`로 설정할 수 있지만, `--scope "worker:setup"`으로 따로 로그인해야 합니다. 이 로그인은 평소에 쓰던 로그인을 대체하므로, 설정이 끝나면 `--scope` 없이 다시 로그인하세요.

모든 플래그는 [명령 참조](/docs/reference/commands/devtools/)에 나와 있습니다. 자동 완성을 직접 불러오려면 `leapmux completion <shell>`이 출력하는 스크립트를 사용하세요.

## 문제가 생기면 {#if-something-goes-wrong}

- **Windows에서 Terminal 스위치가 다른 `leapmux` 프로그램이 있다고 알림:** LeapMux는 자신이 설치하지 않은 프로그램을 교체하지 않습니다. 그 프로그램을 다른 곳으로 옮긴 다음 스위치를 다시 켜세요.
- **셸이 `leapmux`를 찾지 못함:** 터미널 창을 새로 여세요. 그래도 찾지 못하면 LeapMux의 터미널 탭에서 `leapmux setup status`를 실행하세요.

## 관련 문서 {#related}

- [명령줄 사용하기](/docs/cli/cli-guide/): 로그인하고 첫 명령을 실행합니다.
- [Agent Skills](/docs/cli/agent-skills/): 에이전트가 스킬로 할 수 있는 일을 알아봅니다.
