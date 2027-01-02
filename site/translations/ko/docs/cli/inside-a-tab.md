---
title: "탭 안에서 쓰는 명령"
description: "LeapMux의 탭이 에이전트나 스크립트에 제공하는 것(leapmux 명령, 로그인, 임시 파일용 폴더)과 탭에서 할 수 없는 일을 설명합니다."
type: docs
weight: 5
source_blob: 7bea4ba49a2ef9b5cec2aeef4dbc30c0a80d141b
---

LeapMux의 탭에서 실행되는 에이전트나 스크립트는 아무런 설정 없이 `leapmux` 명령을 쓸 수 있습니다. 이 페이지에서는 탭이 명령에 무엇을 제공하고 무엇을 거부하는지, 그리고 스크립트가 작업 상황을 사용자에게 알리는 방법을 설명합니다.

## 탭이 명령에 제공하는 것 {#what-a-tab-gives-to-a-command}

- **명령:** 그 컴퓨터에 맞는 버전의 `leapmux`와 `lmx`가 `PATH`에 있습니다. LeapMux Desktop의 `.AppImage`에만 이 명령이 없습니다.
- **로그인:** Worker는 사용자 계정의 자격 증명 하나를 보유하며, 그 Worker의 모든 탭이 이를 함께 씁니다. 이 자격 증명으로 이 탭뿐 아니라 사용자의 모든 워크스페이스와 컴퓨터에 접근할 수 있습니다. Worker의 마지막 에이전트나 터미널이 닫히면 자격 증명도 무효화됩니다.
- **기본값:** `self`는 탭 자체를 뜻합니다. 새 에이전트나 터미널은 그 탭 옆에, 같은 컴퓨터의 같은 폴더에서 열립니다.
- **임시 파일용 폴더:** [`LEAPMUX_DIR`](#keep-scratch-files-in-leapmux_dir)에 이 폴더의 경로가 들어 있습니다.

명령이 어떤 탭의 자격으로 동작하는지 보려면 다음을 실행하세요.

```sh
leapmux whoami
```

LeapMux는 이 정보를 `LEAPMUX_CONTROL_TAB_ID` 같은 환경 변수로 전달합니다. 전체 목록은 [CLI 참조](/docs/reference/cli-reference/#variables-in-a-tab)에 있습니다. 이 변수를 직접 설정하지 마세요.

[Quake 터미널](/docs/workspace/terminals/#quake-terminal)은 탭이 아니라 폴더에 속합니다. 여기에서 `self`는 그 터미널이나 컴퓨터를 뜻합니다. 탭이나 에이전트에 대한 명령에는 대상을 지정해야 합니다.

## 탭이 할 수 없는 일 {#what-a-tab-cannot-do}

탭의 자격 증명으로 할 수 있는 일은 사용자 본인이 로그인했을 때보다 적습니다.

- **관리:** `leapmux admin`은 탭 안에서 실행되지 않습니다.
- **워크스페이스:** 탭은 일반 워크스페이스를 만들거나, 이름을 바꾸거나, 보관하거나, 삭제할 수 없습니다. [자동화](/docs/automations/)를 만들거나 수정하거나 삭제하면 Worker를 통해 그 자동화의 자체 워크스페이스가 만들어지거나, 이름이 바뀌거나, 삭제됩니다.
- **사용자 계정:** `leapmux settings`, `leapmux auth`, `leapmux worker rename`, `leapmux worker deregister`, `leapmux worker key`, `leapmux worker email-instructions`는 탭의 자격 증명을 사용하지 않습니다. LeapMux가 Solo 모드로 실행되는 컴퓨터에서는 작동합니다. 다른 컴퓨터에서 쓰려면 그 컴퓨터에서 `leapmux auth login`을 먼저 실행해야 합니다. 그 뒤에는 그 컴퓨터의 에이전트도 이 로그인을 사용할 수 있습니다.
- **다른 Hub:** `leapmux browser`와 아티팩트를 게시하는 각 명령은 이 탭을 대신해 동작하므로 `--hub`를 거부합니다. `leapmux artifact publish`, `leapmux artifact revise`, `leapmux artifact group publish`, 파일이나 매니페스트를 지정한 `leapmux artifact group revise`, `leapmux artifact group create`가 이에 해당합니다. 다른 명령에 `--hub`를 쓰면 사용자 본인의 로그인을 사용합니다.
- **SSH 컴퓨터:** `leapmux ssh list`와 `leapmux ssh get`만 작동합니다. `--ssh`를 쓰는 명령은 이미 연결된 컴퓨터만 사용할 수 있습니다.
- **자신의 권한:** 에이전트는 자신이 한 질문과 승인 요청에 스스로 답할 수 없습니다. 자신의 모델과 추론 강도는 바꿀 수 있지만, 권한은 바꿀 수 없습니다. `/clear`와 `/compact`를 제외하면 자신에게 슬래시 명령을 보낼 수도 없습니다. 그 에이전트가 연 터미널이나 다른 에이전트, 또는 그 에이전트가 만들거나 변경한 자동화도 이 중 어느 것도 대신 해 줄 수 없습니다. 하지만 에이전트는 자신을 연 에이전트만 아니면 다른 에이전트에게는 이 모든 일을 할 수 있습니다.
- **공유 메모리의 규칙:** 에이전트는 [공유 메모리](/docs/workspace/shared-memory/)를 읽고 항목, 역할, 지침, 공유 메모리 설정, 시작 기본값을 변경할 수 있습니다. 영향이 큰 항목 변경과 역할, 지침, 공유 메모리 설정, 시작 기본값의 모든 변경은 공유 메모리가 꺼져 있는 동안에도 바로 적용되며, [확인이 필요한 탭](/docs/workspace/attention/)에 검토 카드가 표시됩니다. 에이전트는 검토 카드를 닫거나 다시 알림으로 미룰 수 없고, 원격 저장소 변경이나 파일 일치 질문에 답하거나, 저장소를 연결하거나, 메모를 가져올 수도 없습니다.
- **자기 자신:** 탭은 `--allow-self`를 쓸 때만 자신을 닫거나 다시 시작할 수 있습니다.

이 자격 증명으로 접근할 수 있는 범위는 [신뢰 모델](/docs/security/trust-model/)에서 설명합니다.

## 임시 파일을 LEAPMUX_DIR에 두기 {#keep-scratch-files-in-leapmux_dir}

모든 에이전트와 터미널에는 `LEAPMUX_DIR` 변수가 있습니다. 이 변수에는 저장소 최상위에 있는 `.leapmux` 폴더의 경로가 들어 있습니다. 저장소 밖에서는 이 폴더가 작업 폴더에 있습니다. 워크트리마다 폴더가 따로 있습니다.

이 폴더 안의 `tmp`에 파일을 쓰고, 그 경로를 명령에 전달하세요.

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/brief.md" <<'TEXT'
Read the code in src/auth, and list each risk that you find.
TEXT
leapmux agent open --provider claude --file "$LEAPMUX_DIR/tmp/brief.md"
```

- **`:?`를 붙여 `${LEAPMUX_DIR:?}`로 쓰세요:** 그러면 변수가 비어 있을 때 명령이 실행되지 않고 오류로 끝납니다. 이 확인이 없으면 `"$LEAPMUX_DIR/tmp"`가 `/tmp`가 되는데, 이 폴더는 컴퓨터의 모든 프로그램이 함께 씁니다.
- **다른 에이전트에는 변수가 아니라 전체 경로를 전달하세요:** 다른 워크트리에 있는 에이전트는 `LEAPMUX_DIR` 값이 다릅니다. `--file`의 인수에는 변수를 써도 안전합니다. 파일을 읽는 것은 내 셸이기 때문입니다.
- **LeapMux 밖:** 저장소의 폴더에서 변수를 직접 설정하세요.

  ```sh
  export LEAPMUX_DIR="$(git rev-parse --show-toplevel)/.leapmux"
  ```

LeapMux도 다음 폴더를 직접 사용합니다.

| 폴더 | 내용 | Git에서 무시되는지 여부 |
| --- | --- | --- |
| `plans` | 에이전트가 세운 각 계획의 사본 | 예 |
| `uploads` | LeapMux가 에이전트를 위해 저장한 첨부 파일 | 예 |
| `ledgers` | 에이전트가 긴 작업을 하는 동안 쓰는 메모 | 예 |
| `tmp` | 임시 파일 | 예 |
| `conf` | [저장소 역할](/docs/workspace/shared-memory/#share-roles-in-a-repository)을 위한 `roles.yaml`처럼 Git에 커밋하는 팀 설정 | 아니요 |

LeapMux는 앞의 네 폴더를 `.git/info/exclude`에 추가합니다. 이 파일은 내 저장소 사본에만 있는 무시 목록입니다. `.gitignore`는 바뀌지 않습니다.

## 하위 탭 열기 {#open-child-tabs}

하위 탭은 사이드바에서 상위 탭 아래에 표시되고, 상위 탭과 함께 닫힙니다. 도우미 에이전트를 시작하는 에이전트는 이 기능을 사용해 어떤 탭이 서로 관련되어 있는지 보여 줍니다.

```sh
leapmux agent open --provider codex --child --no-focus --message "Review the last commit"
```

- `--child`가 없으면 새 탭에는 상위 탭이 없습니다. 에이전트가 여는 탭도 마찬가지입니다.
- `--parent <tab>`은 다른 상위 탭을 선택합니다. LeapMux 밖의 셸에서도 작동합니다. 에이전트나 터미널만 상위 탭이 될 수 있습니다.
- `--child`나 `--parent`로 연 탭은 `--attention delegated`로 시작하므로, 상위 탭이 관리하는 동안 그 탭의 알림이 사용자에게 전달되지 않습니다. 사용자에게 직접 알리려면 `--attention normal`을, 그 탭의 모든 알림을 끄려면 `--attention muted`를 지정하세요.
- `leapmux tab set-parent <tab> <parent>`는 열려 있는 탭을 다른 탭 아래로 옮기고, `leapmux tab set-parent <tab> --top-level`은 다시 밖으로 꺼내며 위임된 탭을 `normal`로 되돌립니다. 두 탭은 같은 워크스페이스에 있어야 합니다.
- `leapmux tab set-attention <tab> <normal|delegated|muted>`는 열려 있는 탭의 알림 모드를 바꿉니다.

하위 탭은 다른 폴더, 다른 워크트리, 다른 컴퓨터를 사용할 수 있습니다.

## 진행 상황을 사용자에게 알리기 {#tell-the-user-what-happens}

스크립트마다 서로 다른 `--key` 값을 지정하세요. 탭에는 가장 최근에 설정한 상태 항목이 표시됩니다. 같은 키로 상태를 다시 설정하면 해당 항목 전체가 바뀝니다. 그 키의 항목을 지운 뒤 다른 항목이 남아 있으면 그중 가장 최근에 설정한 항목이 표시됩니다.

다음 예에서 스크립트는 진행률을 보고하고, 실패를 표시한 다음, 자신의 항목을 지웁니다.

```sh
leapmux tab status set self "Running tests" --key tests --progress 40
leapmux tab status set self "Tests failed" --key tests --tone error
leapmux tab status clear self --key tests
```

상태의 톤은 `neutral`, `success`, `warning`, `error`입니다. `--progress`를 생략하면 항목에서 진행률이 사라집니다. 항목은 직접 바꾸거나 지우거나, 탭이 닫히거나, 해당 탭의 Worker가 중지될 때까지 남아 있습니다.

[직접 만든 스킬에서 주요 단계를 표시](/docs/cli/agent-skills/#show-milestones-in-your-own-skills)하려면 `leapmux guide tab-status`로 에이전트에 기본 제공 가이드를 전달하세요.

열려 있는 모든 LeapMux 창에 알림을 보낼 수 있습니다. **Desktop notifications**를 켜 두었다면, 창이 보이지 않을 때 데스크톱 알림도 표시됩니다.

```sh
npm test; leapmux notify "Tests are done" --body "Exit code $?"
```

LeapMux가 알림을 보낸 에이전트 탭이나 터미널 탭을 식별할 수 있으면 알림의 버튼을 클릭해 해당 탭을 열 수 있습니다. 다른 탭이나 워크스페이스를 열려면 `--tab <tab>` 또는 `--workspace <workspace>`를 사용하세요.

`leapmux tab reveal <tab>`은 열려 있는 모든 창에서 탭을 맨 앞으로 가져옵니다.

사용자에게 보고서나 파일을 전달하려면 [아티팩트](/docs/workspace/artifacts/)를 게시하세요.

## 문제가 생기면 {#if-something-goes-wrong}

- **셸이 `leapmux`를 찾지 못함:** 그 컴퓨터에서 `.AppImage`를 실행하고 있거나, 셸 프로필이 `PATH`를 바꾼 경우입니다. 셸 프로필이 원인이면 `"$LEAPMUX_CONTROL_CLI"`를 실행하세요. 이 변수에는 명령의 전체 경로가 들어 있습니다.
- **다른 `leapmux`가 먼저 실행됨:** 문제가 되지 않습니다. 프로필이 다른 버전을 `PATH`의 앞쪽에 두더라도, 그 프로그램이 명령을 탭의 버전으로 넘깁니다. 이 동작을 막으려면 `LEAPMUX_NO_CONTROL_HANDOFF=1`을 설정하세요.
- **"no Hub selected":** 이 명령에는 [사용자 본인의 로그인](#what-a-tab-cannot-do)이 필요합니다.
- **"not allowed for delegation tokens":** 탭의 자격 증명으로는 이 명령을 쓸 수 없습니다. LeapMux 밖의 셸이나 앱에서 실행하세요.

## 관련 문서 {#related}

- [에이전트, 터미널, 이벤트 기다리기](/docs/cli/waits-and-events/): 스크립트나 에이전트가 다른 에이전트를 기다리게 합니다.
- [에이전트가 브라우저를 사용하게 하기](/docs/cli/agent-browser/): 탭에서 페이지를 열고 확인합니다.
- [탭 열기](/docs/workspace/open-a-tab/#open-a-child-tab): 앱에서 상위 탭과 하위 탭을 다루는 방법을 알아봅니다.
