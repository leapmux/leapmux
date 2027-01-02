---
title: "CLI 참조"
description: "모든 leapmux 명령에 공통으로 적용되는 내용을 찾아봅니다. 짧은 이름, 전역 플래그, 종료 코드, Hub를 찾는 방법, 환경 변수, 사용하는 파일을 정리했습니다."
type: docs
weight: 1
source_blob: eb06dcf7f41f56d0bc77cb9f7e49a2f67bee67e5
---

이 페이지에는 모든 `leapmux` 명령에 공통으로 적용되는 내용이 나와 있습니다. 명령 하나의 인수와 플래그는 [명령 참조](/docs/reference/commands/)에서 확인하세요. 명령을 처음 배운다면 [명령줄 사용하기](/docs/cli/cli-guide/)부터 읽으세요.

## 최상위 명령 그룹과 전역 플래그 {#top-level-command-groups-and-global-flags}

`leapmux --help`도 같은 그룹을 보여 줍니다.

| 그룹 | 명령 | 참조 |
|---|---|---|
| Daily Work | `tree`, `digest`, `search`, `show`, `workspace`, `section`, `tab`, `agent`, `artifact`, `terminal`, `browser`, `computer`, `events`, `notify`, `notification`, `usage`, `memory`, `role`, `automation` | [워크스페이스와 탭](/docs/reference/commands/workspaces-and-tabs/), [검색](/docs/reference/commands/search/), [에이전트](/docs/reference/commands/agents/), [아티팩트](/docs/reference/commands/artifacts/), [터미널](/docs/reference/commands/terminals/), [브라우저](/docs/reference/commands/browser/), [컴퓨터](/docs/reference/commands/computer/), [이벤트](/docs/reference/commands/workers-and-events/), [사용량](/docs/reference/commands/usage/), [공유 메모리와 역할](/docs/reference/commands/memory/), [자동화](/docs/reference/commands/automations/) |
| Files & Git | `file`, `git`, `worktree` | [Git과 파일](/docs/reference/commands/git-and-files/) |
| Layout & Windows | `tile`, `window`, `layout` | [레이아웃과 창](/docs/reference/commands/layout-and-windows/) |
| Fleet & Auth | `whoami`, `doctor`, `auth`, `context`, `settings`, `worker`, `ssh`, `tunnel`, `setup` | [인증과 세션](/docs/reference/commands/auth-and-session/), [Worker](/docs/reference/commands/workers-and-events/), [개발자 도구](/docs/reference/commands/devtools/) |
| Admin & Recovery | `admin`, `rpc`, `recover` | [관리](/docs/reference/commands/admin/), [rpc](/docs/reference/commands/auth-and-session/), [recover](/docs/reference/commands/recover/) |
| Meta | `guide`, `skill`, `version`, `commands`, `completion`, `help` | [개발자 도구](/docs/reference/commands/devtools/) |
| Local Daemon | `daemon`, `up`, `down` | [daemon](/docs/reference/commands/daemon/) |

`up`은 `daemon solo start`를, `down`은 `daemon solo stop`을 줄인 명령입니다. `rpc`는 Hub나 Worker의 프로시저 중 전용 명령이 없는 것을 호출합니다. 이 명령은 다른 명령이 하는 [안전 검사](/docs/cli/cli-guide/#what-a-command-refuses)를 하나도 하지 않습니다.

프로그램에서도 같은 정보를 읽을 수 있습니다. `leapmux commands [prefix] --json`은 각 명령을 인수, 플래그, 예제와 함께 출력합니다. `--compact`를 붙이면 설명, 예제, 선택 플래그를 생략합니다. `leapmux guide`는 코딩 에이전트를 위한 안내서를 출력합니다.

### 전역 플래그 {#global-flags}

| 플래그 | 기본값 | 하는 일 |
|---|---|---|
| `--hub <url>` | [Hub 결정 순서](#hub-resolution-order) 참고 | 이 Hub를 사용합니다. |
| `--ssh <target>` | 없음 | 지정한 컴퓨터를 [SSH로](/docs/cli/remote-commands/) 사용합니다. 저장된 호스트, `~/.ssh/config`의 호스트, `user@host[:port]`, `ssh://…` 중 하나를 지정합니다. |
| `--via-worker <worker>` | 명령이 선택 | `ssh`를 실행할 Worker를 선택합니다. |
| `--json` | 꺼짐 | 결과마다 JSON을 한 줄씩 출력합니다. |
| `--format <format>` | `text` | `text`, `json`, `ndjson`, `tsv` 중 하나입니다. |
| `-q`, `--quiet` | 꺼짐 | ID만 한 줄에 하나씩 출력합니다. |
| `--fields <names>` | 전체 | 쉼표로 구분해 지정한 열이나 필드만 출력합니다. |
| `--no-header` | 꺼짐 | 표의 헤더 줄을 생략합니다. |
| `-w`, `--wide` | 꺼짐 | 전체 ID와 긴 값을 줄이지 않고 출력합니다. |
| `--color <when>` | `auto` | `auto`, `always`, `never` 중 하나입니다. |
| `-v`, `--version` | | 프로그램의 버전을 출력합니다. 이 플래그는 `leapmux` 자체에만 쓸 수 있습니다. |

`--quiet`는 `--json`이나 `--format`과 함께 쓰지 마세요. 일부 명령은 이 플래그 중 몇 가지를 거부합니다. 그런 명령은 [명령 참조](/docs/reference/commands/)에 나와 있습니다.

`leapmux version`은 Hub와 Worker의 버전도 출력합니다.

### 짧은 이름 {#short-names}

이 이름들은 바뀌지 않으므로 스크립트에서 사용할 수 있습니다. `workspace`를 `works`로 줄이는 것처럼 직접 줄인 이름은 이후 버전에서 명령 두 개와 일치할 수 있습니다.

| 짧은 이름 | 명령 |
|---|---|
| `lmx` | `leapmux` |
| `ag`, `term`, `br`, `cu` | `agent`, `terminal`, `browser`, `computer` |
| `ws`, `wt`, `wk`, `win` | `workspace`, `worktree`, `worker`, `window` |
| `ev`, `notif`, `tun`, `ctx` | `events`, `notification`, `tunnel`, `context` |
| `pref`, `prefs`, `skills` | `settings`, `settings`, `skill` |
| `overview`, `ps` | `tree` |
| `ls`, `mv`, `cat` | `list`, `move`, `read` |
| `rm` | `close`, `delete`, `remove` 중 해당 그룹에 있는 명령 |
| `new` | `create` |
| `agent req`, `agent msg`, `agent q` | `agent requests`, `agent messages`, `agent queue` |
| `file grep`, `file find` | `file search`, `file glob` |
| `tunnel fwd`, `tunnel nc` | `tunnel forward`, `tunnel connect` |

### 시간 값 {#durations}

`--timeout` 같은 플래그에는 `ms`, `s`, `m`, `h`를 씁니다. 예를 들면 `90s`나 `1h30m`입니다. `daemon` 명령과 설정 파일에는 `d`와 `w`도 쓸 수 있으며, 여기서 단위가 없는 숫자는 초를 뜻합니다.

## 종료 코드 {#exit-codes}

모든 명령은 다음 종료 코드를 사용합니다. `--json`을 지정했을 때 명령이 실패하면 `{"error": …}`를 표준 출력으로 출력합니다. 이 오류에는 `code`, `message`, `hints`, `retryable` 필드가 있습니다.

| 종료 코드 | 오류의 `code` | 의미 | 조치 |
|---|---|---|---|
| 0 | | 성공 | 계속 진행하세요. |
| 1 | `invalid_argument`, `conflict`, `internal`, `version_mismatch` | Hub, Worker 또는 검사에서 요청을 거부했거나, Hub나 Worker에서 오류가 발생했습니다. | 메시지를 읽으세요. `conflict`이면 현재 상태를 확인하세요. 같은 `--request-id`를 다른 메시지에 써도 `conflict`가 발생합니다. |
| 2 | `usage` | 명령줄이 잘못되었거나 필수 항목을 선택하지 않았습니다. LeapMux는 아무것도 보내지 않았습니다. | 명령을 고치세요. |
| 3 | `not_logged_in`, `permission_denied` | 유효한 로그인이 없거나 권한이 부족합니다. | 다시 로그인하거나, 권한이 더 많은 토큰을 사용하세요. |
| 4 | `not_found`, `ambiguous_target` | 일치하는 대상이 없거나 둘 이상입니다. | ID를 사용하세요. |
| 5 | `self_target_refused`, `tab_busy_refused` | 그대로 실행하면 명령을 실행한 탭이 닫히거나 진행 중인 작업이 중단됩니다. | 기다리거나, 메시지에 나온 플래그를 지정하세요. |
| 5 | `agent_waiting` | 에이전트가 답을 기다리고 있어서 메시지가 전송되지 않았습니다. | `leapmux agent requests`를 실행하세요. |
| 5 | `browser_refused` | Worker가 `browser` 명령을 거부했습니다. | 메시지에서 이유를 확인하세요. |
| 5 | `computer_refused` | Worker가 `computer` 명령을 거부했습니다. | 메시지에서 이유를 확인하세요. |
| 5 | `conflict` | `git branch delete` 또는 `worktree remove`: 삭제하면 커밋이나 커밋하지 않은 변경 사항을 잃게 됩니다. | 작업 내용을 그대로 두거나, 내용을 확인한 뒤 `--force`를 지정하세요. |
| 5 | `conflict` | `file put` 또는 `file get`: 대상 경로가 이미 있습니다. `worker exec`: 상태 파일이 이미 있습니다. `worktree preview` 또는 `verify`: 체크아웃이 변경되었거나 `--allow-transfer`가 없습니다. `worktree overlap --fail-on conflict`: 일부 병합을 테스트할 수 없었습니다. `worktree forget`: 실행이 아직 진행 중일 수 있습니다. | 다른 파일을 선택하거나, 메시지가 묻는 내용을 결정하세요. |
| 6 | `timeout`, `not_found`, `conflict`, 또는 오류 없음 | 조건이 충족되기 전에 대기가 끝났습니다. `not_found`이면 탭이 닫혔거나 누군가 메시지를 삭제한 것입니다. `conflict`이면 스키마와 일치하는 응답이 없었던 것입니다. | 에이전트나 터미널을 확인하세요. |
| 7 | `worker_offline`, `unavailable` | 지금은 Hub나 Worker를 사용할 수 없습니다. `retryable`은 `true`입니다. | 나중에 다시 시도하세요. |
| 7 | | `worktree overlap`, `verify`, `cancel`: 결과에 일부 체크아웃이나 컴퓨터가 빠져 있습니다. | 결과에서 포함된 범위를 확인하세요. |
| 8 | | `daemon <mode> status`에서만 사용합니다. 서비스가 중지되어 있습니다. | |
| 130 | | `Ctrl+C`를 눌렀습니다. `leapmux events`는 이 경우에 종료 코드 0으로 종료됩니다. | |

다음 두 명령은 다른 코드도 반환합니다.

- `worker exec`는 실행한 프로그램의 종료 코드로 종료됩니다. `--json`을 지정하면 프로그램이 실패했을 때 종료 코드 1로 종료됩니다.
- `daemon <mode> status`는 서비스가 실행 중이면 종료 코드 0으로 종료됩니다. Worker가 지금 Hub에 연결되어 있지 않아도 마찬가지입니다. 서비스가 실패했거나 응답하지 않으면 종료 코드 1로 종료됩니다.

`browser` 명령은 Worker가 브라우저를 다운로드하는 동안에도, Worker에 작동하는 브라우저가 없을 때도 종료 코드 7로 종료됩니다.

## Hub 결정 순서 {#hub-resolution-order}

명령은 다음 중 가장 먼저 찾은 것을 사용합니다.

| 순서 | 출처 | 참고 |
|---|---|---|
| 1 | `--hub <url>` | 탭에서도 쓸 수 있습니다. 단, 탭에서 `browser`, `computer`, `artifact publish`, `artifact revise`, `artifact group publish`, 파일이나 매니페스트를 지정한 `artifact group revise`, `artifact group create`는 이 플래그를 거부하고, `admin`은 실행되지 않습니다. |
| 2 | 탭 | `LEAPMUX_CONTROL_SOCK`이 탭 안의 명령을 그 탭의 Worker에 연결합니다. |
| 3 | `LEAPMUX_HUB` | |
| 4 | 저장된 Hub | `leapmux context use --hub <url>`이나 `leapmux auth use <url>`로 저장합니다. |
| 5 | 유일한 로그인 | 이 컴퓨터에 저장된 로그인이 정확히 하나일 때 사용합니다. |
| 6 | 이 컴퓨터의 LeapMux | 저장된 로그인이 없을 때만 사용합니다. 명령은 실행 중인 `solo`, `dev`, `hub`를 이 순서대로 찾습니다. |

`LEAPMUX_CONTROL_CONFIG_DIR`이나 `LEAPMUX_CONTROL_STATE_DIR`이 설정되어 있으면 마지막 출처는 사용하지 않습니다.

해당하는 것이 없으면 명령은 "no Hub selected"라는 메시지와 함께 실패합니다. `--ssh`를 지정하면 이 경우에도 많은 명령이 [Hub 없이 작동합니다](/docs/cli/remote-commands/#without-a-hub).

## Worker 결정 순서 {#worker-resolution-order}

Worker 하나에서 실행되는 명령은 다음 중 가장 먼저 찾은 것을 사용합니다.

1. `<worker>` 인수, `--worker`, 또는 `--ssh`
2. `LEAPMUX_SSH`
3. 탭의 Worker
4. `leapmux context use --ssh <host>`나 `leapmux context use --worker <worker>`로 저장한 컴퓨터
5. 온라인 상태인 유일한 Worker

`file put`과 `file get`에는 항상 `--worker`나 `--ssh`가 필요합니다. `leapmux agent open --role <role>`에서는 그 역할이 계정 역할이고, 역할의 모든 에이전트가 같은 Worker 하나만 정확한 이름으로 허용하며, `--worker`도 `--ssh`도 지정하지 않았으면 그 Worker를 사용합니다(저장소 역할은 선택된 Worker를 바꾸지 않습니다). `--worker`나 `--ssh`를 지정하지 않으면 `agent search`, `usage`, [아티팩트나 그룹을 검색하는 명령](/docs/workspace/artifacts/#read-from-another-worker)은 사용자 계정의 모든 온라인 Worker를 검색합니다.

## 로컬 서비스 {#local-services}

`leapmux daemon <mode>`는 이 컴퓨터의 LeapMux를 제어합니다. 모드는 `solo`, `hub`, `worker`, `dev` 중 하나입니다. [실행 모드](/docs/self-hosting/run-modes/)에서는 모드를 비교하고, [서비스로 실행하기](/docs/self-hosting/services/)에서는 방법을 설명합니다. 모든 플래그는 [daemon 명령](/docs/reference/commands/daemon/)과 [recover 명령](/docs/reference/commands/recover/) 페이지에 나와 있습니다.

| 명령 | 하는 일 |
|---|---|
| `daemon <mode> start` | 서비스가 없으면 설치하고, 시작한 다음, 준비될 때까지 기다립니다. |
| `daemon <mode> stop` | 서비스를 중지하고, 중지될 때까지 기다립니다. |
| `daemon <mode> restart` | 중지한 다음 서비스로 다시 시작합니다. |
| `daemon <mode> status` | 상태, 주소, 마지막 실패 내용을 출력합니다. |
| `daemon <mode> logs` | 마지막으로 시작한 때의 로그를 출력합니다. `-f`를 지정하면 새 로그를 계속 출력합니다. |
| `daemon <mode> enable` | 로그인 또는 부팅 시 시작하도록 서비스를 설치하고, 지금 시작하지는 않습니다. |
| `daemon <mode> disable` | 서비스를 제거합니다. 먼저 중지하세요. |
| `daemon <mode> run` | 서비스 없이 포그라운드에서 실행합니다. 컨테이너에서 사용합니다. |
| `daemon worker register` | 이 컴퓨터를 Worker로 등록하고, 시작하지는 않습니다. |
| `daemon worker deregister` | 이 컴퓨터에 있는 중지된 Worker의 등록을 제거합니다. |
| `daemon worker cross-worker-pins` | 이 Worker가 저장한 다른 Worker의 키를 나열하고 제거합니다. |
| `daemon worker browser` | 브라우저 탭에 쓰는 브라우저를 설치하고 확인합니다. |
| `daemon worker computer` | [컴퓨터 탭](/docs/workspace/computer-setup/)에 쓰는 프로그램을 설치하고 확인하며, Computer Use를 켜거나 끕니다. |

### `status --json` {#status---json}

`leapmux daemon <mode> status --json`은 `{"data": <report>}`를 한 줄로 출력합니다. 얻을 수 없는 값은 `null`입니다.

| 필드 | 값 |
|---|---|
| `instance_id`, `mode` | 텍스트 |
| `execution` | `service` 또는 `foreground` |
| `startup` | `login` 또는 `boot` |
| `configured` | 서비스가 저장된 설정과 일치하면 `true` |
| `process` | `state`, `pid`, `started_at`. 상태는 `starting`, `running`, `stopping`, `stopped`, `failed`, `unresponsive` 중 하나입니다. |
| `readiness` | `starting`, `ready`, `ready_for_setup`, `failed` 중 하나 |
| `url` | 브라우저에서 열 주소. Worker이거나, 서비스가 중지되었거나, TCP 주소가 없으면 `null`입니다. |
| `registration` | `state`, `worker_id`, `hub_url`. 상태는 `not_applicable`, `unregistered`, `pending`, `registered`, `invalid` 중 하나입니다. |
| `worker_key_sha256` | Worker의 [키 다이제스트](/docs/machines/workers/#when-the-key-of-a-machine-changed). `solo`와 `dev` 모드의 Worker도 포함합니다. |
| `connection` | `state`와 `last_error`. 상태는 `not_applicable`, `pending_setup`, `connecting`, `connected`, `disconnected` 중 하나입니다. |
| `attempt` | 마지막 시작: `id`, `started_at`, `ended_at`, `exit_code`, `error`, `log_path` |
| `diagnostics` | 로그에서 발췌한 내용의 목록. 항목마다 `kind`, `title`, `body`, `source`가 있습니다. |

### Worker의 등록을 해제하는 세 가지 명령 {#three-commands-that-deregister-a-worker}

| 명령 | 대상 Worker | 실행하는 곳 |
|---|---|---|
| `leapmux daemon worker deregister` | 이 컴퓨터의 Worker | Worker를 중지한 뒤 그 컴퓨터에서 실행합니다. 저장된 자격 증명도 삭제하지만, 대화는 그대로 둡니다. |
| `leapmux worker deregister <worker>` | 자신의 Worker 중 하나 | 자신의 계정으로 로그인한 상태에서 어디서나 실행합니다. |
| `leapmux admin worker deregister <worker>` | 어떤 사용자의 Worker든 | 관리자 계정으로 탭 밖에서 실행합니다. |

## 환경 변수 {#environment-variables}

### 명령에 설정하는 변수 {#variables-that-you-set-for-a-command}

| 변수 | 하는 일 |
|---|---|
| `LEAPMUX_HUB` | `--hub`를 지정하지 않았고 명령이 탭에서 실행되지 않을 때 사용할 Hub입니다. |
| `LEAPMUX_SSH` | `--ssh`와 `--worker`를 모두 지정하지 않았을 때 사용할 SSH 컴퓨터입니다. |
| `LEAPMUX_CONTROL_CONFIG_DIR` | 저장된 기본값, 로그인 정보, 키를 포함한 [명령의 모든 파일](#files-of-the-leapmux-command)을 두는 폴더입니다. |
| `LEAPMUX_CONTROL_STATE_DIR` | 로그인 정보와 키만 두는 폴더입니다. |
| `LEAPMUX_CONTROL_NO_PROMPT` | 값이 무엇이든 설정하면 명령이 전혀 질문하지 않고, 진행 애니메이션도 표시하지 않습니다. 답이 필요하면 명령이 실패합니다. 에이전트 탭과 `CI=true`도 같은 효과가 있습니다. |
| `LEAPMUX_FOCUS_NEW` | `1`이면 새 탭을 모두 바로 표시하고, `0`이면 백그라운드에서 엽니다. `--focus`와 `--no-focus`가 우선 적용됩니다. |
| `LEAPMUX_NO_CONTROL_HANDOFF` | 값이 무엇이든 설정하면 탭 안의 `leapmux`가 모든 명령을 직접 실행합니다. 설정하지 않으면 탭과 버전이 다른 프로그램은 탭의 버전과 같은 프로그램에 명령을 넘깁니다. |
| `NO_COLOR`, `CLICOLOR_FORCE` | `--color`가 `auto`일 때 색을 끄거나 켭니다. |
| `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR` | [LeapMux의 폴더](#files-and-directories)를 옮깁니다. 각 값은 전체 경로여야 합니다. |
| `LEAPMUX_RUNTIME_DIR` | 소켓을 두는 폴더입니다. 소켓 경로가 너무 길다는 LeapMux의 메시지가 나오면 짧은 경로를 설정하세요. |

**스크립트를 자신의 로그인과 분리하려면 `LEAPMUX_CONTROL_CONFIG_DIR`만 새 폴더로 설정하세요.** `LEAPMUX_CONTROL_STATE_DIR`만으로는 충분하지 않습니다. 명령이 여전히 사용자의 `context.json`을 읽기 때문입니다. 그 파일에 Hub를 저장해 두었다면, 명령은 새로 로그인한 Hub가 아니라 저장된 Hub를 사용합니다.

### 탭 안의 변수 {#variables-in-a-tab}

LeapMux는 각 에이전트와 터미널에 다음 변수를 설정합니다. 이 변수는 읽기만 하고 설정하지 마세요.

| 변수 | 설정되는 곳 | 값 |
|---|---|---|
| `LEAPMUX_DIR` | 모두 | [임시 파일을 두는 폴더](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir) |
| `LEAPMUX_CONTROL_SOCK` | 모두 | `leapmux`가 연결하는 소켓 |
| `LEAPMUX_CONTROL_TOKEN` | 모두 | 이 탭의 자격 증명 |
| `LEAPMUX_CONTROL_USER_ID` | 모두 | 사용자 ID |
| `LEAPMUX_CONTROL_WORKER_ID` | 모두 | 탭의 Worker |
| `LEAPMUX_CONTROL_CLI` | `.AppImage`를 사용하는 경우를 제외한 모두 | Worker와 버전이 일치하는 `leapmux`의 전체 경로 |
| `LEAPMUX_CONTROL_WORKING_DIR` | 모두 | 탭이 시작된 폴더 |
| `LEAPMUX_CONTROL_TAB_ID`, `LEAPMUX_CONTROL_TAB_TYPE` | Quake 터미널을 제외한 모두 | 탭의 ID, 그리고 `agent` 또는 `terminal` |
| `LEAPMUX_CONTROL_TERMINAL_ID` | 터미널 | 터미널의 ID |
| `LEAPMUX_CONTROL_AGENT_PROVIDER` | 에이전트 | 에이전트의 종류이며, `--provider`의 기본값이기도 합니다. |

탭이 자신을 연 탭의 값을 물려받는 경우는 없습니다.

### Worker의 변수 {#variables-of-a-worker}

Worker는 시작할 때 다음 변수를 읽습니다. 서비스에 변수를 설정하는 방법은 [서비스로 실행하기](/docs/self-hosting/services/)에서 설명합니다.

| 변수 | 하는 일 |
|---|---|
| `LEAPMUX_DEFAULT_SHELL`, `LEAPMUX_SHELLS` | [터미널 탭의 셸](/docs/workspace/terminals/)을 선택합니다. |
| `LEAPMUX_<AGENT>_DEFAULT_MODEL` | 모델을 선택하지 않았을 때 새 에이전트가 사용하는 모델입니다. `<AGENT>`는 `CLAUDE`, `CODEX`, `COPILOT`, `ANTIGRAVITY`, `GROK`, `MUSE`, `DEVIN`, `OPENCODE`, `COMMANDCODE`, `PI`, `OHMYPI`, `HERMES`, `ZCODE`, `QODER`, `DEEPSEEK_HARNESS` 중 하나입니다. |
| `LEAPMUX_<AGENT>_DEFAULT_EFFORT` | 추론 강도를 선택하지 않았을 때 새 에이전트가 사용하는 추론 강도입니다. 위와 같은 에이전트에 쓸 수 있습니다. Claude Code에서는 모델도 설정하거나 선택해야만 작동합니다. |
| `LEAPMUX_ZCODE_SCRIPT`, `LEAPMUX_ZCODE_NODE` | LeapMux가 ZCode를 찾지 못할 때 쓰는 `zcode.cjs`의 경로와, 이 파일을 실행할 Node.js입니다. |
| `LEAPMUX_WORKTREE_GH_CONFIG_DIR` | GitHub CLI 로그인 정보가 있는 폴더의 전체 경로입니다. `leapmux worktree inspect --verbose`가 이 로그인 정보로 풀 리퀘스트와 그 검사 결과를 읽습니다. Worker는 이 용도로 다른 GitHub 로그인 정보를 사용하지 않습니다. |

`ssh`를 실행하는 프로그램, 즉 Worker나 `leapmux` 명령은 다음 변수도 읽습니다.

| 변수 | 하는 일 |
|---|---|
| `LEAPMUX_SSH_CONFIG` | `~/.ssh/config` 대신 사용할 파일입니다. |
| `LEAPMUX_SSH_KNOWN_HOSTS` | 알려진 호스트 키에 사용할 다른 파일입니다. |
| `LEAPMUX_SSH_WORKER_BINARY` | SSH 컴퓨터로 복사할, 이 컴퓨터에 있는 `leapmux` 프로그램입니다. |
| `LEAPMUX_RELEASES_URL` | 릴리스 파일의 HTTPS 주소입니다. 기본값은 `https://leapmux.dev/releases`입니다. |
| `LEAPMUX_CHANNEL` | `default`, `stable`, `prerelease` 중 하나입니다. 개발 빌드는 `prerelease`를, 릴리스는 `default`를 사용합니다. |

Hub나 Worker의 옵션 대부분에는 `LEAPMUX_HUB_`나 `LEAPMUX_WORKER_`로 시작하는 변수도 있습니다. `storage.type`처럼 이름에 점이 있는 옵션에는 변수가 없습니다. 전체 목록은 [설정 참조](/docs/self-hosting/configuration-reference/)에 있습니다. 컨테이너는 [`LEAPMUX_MODE`](/docs/self-hosting/containers/)도 읽습니다.

## 파일과 디렉터리 {#files-and-directories}

LeapMux는 자체 파일을 운영체제 계정별로 다음 다섯 폴더 아래에 보관합니다.

| 폴더 | macOS와 Linux | Windows | `XDG_*` 변수 |
|---|---|---|---|
| 설정(config) | `~/.config/leapmux` | `%APPDATA%\leapmux` | `$XDG_CONFIG_HOME/leapmux` |
| 데이터(data) | `~/.local/share/leapmux` | `%LOCALAPPDATA%\leapmux\data` | `$XDG_DATA_HOME/leapmux` |
| 상태(state) | `~/.local/state/leapmux` | `%LOCALAPPDATA%\leapmux\state` | `$XDG_STATE_HOME/leapmux` |
| 캐시(cache) | `~/.cache/leapmux` | `%LOCALAPPDATA%\leapmux\cache` | `$XDG_CACHE_HOME/leapmux` |
| 런타임(runtime) | `/tmp/leapmux-<uid>` | 임시 폴더 안의 폴더 | `$XDG_RUNTIME_DIR/leapmux` |

### Hub와 Worker의 파일 {#files-of-a-hub-and-a-worker}

`<mode>`는 `solo`, `hub`, `worker`, `dev` 중 하나입니다. `<data>`는 해당 모드의 데이터 폴더입니다. `solo`와 `dev`에서는 데이터 폴더와 상태 폴더 안에 각각 `hub` 폴더와 `worker` 폴더가 있고, 여기에 Hub와 Worker의 파일이 각각 들어 있습니다.

| 파일 | 내용 |
|---|---|
| `<config>/<mode>/<mode>.yaml` | 직접 설정한 옵션입니다. 이 파일이 없어도 LeapMux는 작동합니다. |
| `<data>/` | 기본값은 계정의 데이터 폴더 아래에 있는 `<mode>` 폴더입니다. `--data-dir`로 다른 폴더를 선택할 수 있습니다. |
| `<data>/hub.db` | SQLite를 사용하는 Hub의 데이터베이스 |
| `<data>/encryption.key` | Hub의 키 파일입니다. 다른 사람에게 노출되지 않게 하세요. |
| `<data>/worker.db` | Worker의 대화, 대기열, 터미널, 모든 워크스페이스의 제목, 공유 메모리 |
| `<data>/credentials.json` | 개인 키를 포함한 Worker의 등록 정보입니다. 다른 사람에게 노출되지 않게 하세요. |
| `<data>/lifecycle/` | 잠금 파일과 실행 중인 서비스의 상태입니다. 편집하지 마세요. |
| `<state>/<mode>/service.yaml` | 저장된 서비스 설정 |
| `<state>/<mode>/logs/` | 이번 실행과 그 이전 10회 실행의 로그 |
| `<state>/<mode>/pending-registration.json` | 완료되지 않은 등록 정보이며, 개인 키가 들어 있습니다. 등록이 완료되거나 Hub가 등록을 거부하면 LeapMux가 이 파일을 삭제합니다. |
| `<state>/<mode>/cross-worker-pins.json` | 이 Worker가 신뢰하는 다른 Worker의 키 |
| `<state>/worker-directories/` | 이 컴퓨터에 있는 각 Worker의 데이터 디렉터리 위치를 기록한 정보입니다. `leapmux daemon worker computer`가 이 정보로 Worker를 찾습니다. |
| `<data>/hub.db.setup.lock`, `<data>/worker.db.setup.lock` | 빈 파일입니다. 이 파일을 사용해 한 번에 프로그램 하나만 데이터베이스를 만들거나 업데이트합니다. |
| `<runtime>/…/hub.sock`, `endpoints.json` | 실행 중인 서비스의 로컬 소켓과 주소 |

계정의 데이터 폴더 밖에 있는 데이터 폴더를 선택하면 상태는 `<state>/instances/<id>/`에 저장됩니다. 스크립트에서는 이 파일들이 아니라 반드시 `status --json`으로 상태를 읽어야 합니다.

Solo 모드에서 LeapMux Desktop은 `solo` 모드의 파일을 사용하지만, [자체 로그](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is)는 `<state>/desktop/logs/`에 기록합니다.

### `leapmux` 명령의 파일 {#files-of-the-leapmux-command}

| 파일 | 내용 |
|---|---|
| `<config>/control/context.json` | `leapmux context use`로 저장한 값 |
| `<config>/control/ssh-hosts.json` | 명령이 직접 연결하는 SSH 컴퓨터 |
| `<state>/control/credentials/<hub>.json` | Hub 하나에 대한 로그인 정보입니다. 다른 사람에게 노출되지 않게 하세요. |
| `<state>/control/<hub>/pins.json` | 명령이 신뢰하는 Worker의 키 |

`LEAPMUX_CONTROL_CONFIG_DIR`은 `<config>/control`과 `<state>/control` 폴더를 모두 대체합니다. `LEAPMUX_CONTROL_STATE_DIR`은 `<state>/control`만 대체하며, 두 변수를 모두 설정해도 마찬가지입니다.

### 다운로드 {#downloads}

`<cache>/browser/chrome/`에는 브라우저 탭에 쓰는 브라우저가, `<cache>/ssh-binaries/`에는 SSH 컴퓨터에 설치할 프로그램이 있습니다. 둘 다 삭제해도 됩니다. LeapMux가 다시 다운로드합니다.

`<cache>/computer/`에는 컴퓨터 탭에 쓰는 프로그램이 있습니다. 삭제했다면 `leapmux daemon worker computer install`로 다시 설치하세요.

백업 방법은 [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/)에서 설명합니다.

## 관련 문서 {#related}

- [명령 참조](/docs/reference/commands/): 각 명령의 인수와 플래그를 확인합니다.
- [설정 참조](/docs/self-hosting/configuration-reference/): Hub와 Worker의 옵션을 확인합니다.
- [에이전트, 터미널, 이벤트 기다리기](/docs/cli/waits-and-events/): 스크립트에서 종료 코드를 사용하는 방법을 설명합니다.
