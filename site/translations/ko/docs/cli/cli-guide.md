---
title: "명령줄 사용하기"
description: "leapmux 명령을 준비하고 로그인해 셸에서 에이전트, 터미널, 파일을 제어합니다. 대상을 선택하고, 출력을 읽고, 명령이 거부하는 작업을 알아봅니다."
type: docs
weight: 1
source_blob: 0096dd35f17d705d463101d0f29fc4d5becf8c2f
---

`leapmux` 명령을 쓰면 앱에서 하는 일을 셸에서도 할 수 있습니다. 에이전트를 시작하고, 메시지를 보내고, 터미널을 열고, 각각이 무엇을 하고 있는지 확인합니다. `lmx`는 이 명령의 짧은 이름입니다.

## 명령 준비하기 {#get-the-command}

| 사용할 위치 | 할 일 |
| --- | --- |
| LeapMux의 탭 | 없습니다. 명령이 이미 있고, 로그인도 되어 있습니다. |
| 일반 터미널(macOS에서 LeapMux Desktop을 쓰는 경우) | **Preferences → Developer Tools**를 열고 **Terminal**을 켜세요. [개발자 도구 설정하기](/docs/cli/developer-tools/)를 참고하세요. |
| 일반 터미널(Windows에서 LeapMux Desktop을 쓰거나 `.deb` 패키지로 설치한 경우) | 없습니다. 설치 프로그램이 명령을 추가했습니다. |
| 그 밖의 컴퓨터 | [`leapmux` 명령을 설치하세요](/docs/getting-started/installation/). |

셸이 명령을 찾는지 확인하려면 `leapmux --version`을 실행하세요.

LeapMux Desktop의 `.AppImage`에는 이 명령이 없으므로, 그 앱의 탭에서도 쓸 수 없습니다. 해결 방법은 [LeapMux 설치하기](/docs/getting-started/installation/)에 나와 있습니다.

## 로그인하기 {#sign-in}

LeapMux의 탭에서 명령을 쓸 때는 로그인하지 않아도 됩니다. 같은 컴퓨터에서 Solo 모드의 LeapMux Desktop이 실행 중이거나 `leapmux up`으로 LeapMux를 실행 중일 때도 마찬가지입니다.

다른 컴퓨터에 있는 Hub를 쓰려면 한 번 로그인하세요. 주소는 사용할 Hub의 주소로 바꾸세요.

```sh
leapmux auth login --hub https://hub.example.com
```

브라우저가 열리고 명령을 승인할지 묻습니다. 브라우저가 없는 컴퓨터에서는 `--device-code`를 추가하세요. 그러면 명령이 다른 기기에서 열 수 있는 주소와 코드를 출력합니다.

- **유효 기간:** 로그인은 사용할 때마다 갱신됩니다. {{< duration refresh-token >}} 동안 사용하지 않으면 만료되고, 계속 사용하더라도 늦어도 {{< duration absolute-cap >}} 뒤에는 만료됩니다.
- **허용되는 작업:** Hub 관리와 개발자 도구 설정을 제외하고, 사용자가 할 수 있는 모든 일을 할 수 있습니다. 범위를 줄이려면 `--scope "file:read git:read"`처럼 권한을 나열하세요. 모든 권한은 [앱 권한 부여](/docs/self-hosting/app-authorization/)에서 설명합니다.
- **Hub마다 로그인 하나:** 같은 Hub에 새로 로그인하면 이전 로그인은 무효화됩니다. 둘 다 유지하려면 두 번째 로그인용 폴더를 새로 정하고, 이 로그인을 쓰는 모든 명령에서 `LEAPMUX_CONTROL_CONFIG_DIR` 변수를 그 폴더로 설정하세요.
- **여러 Hub:** `leapmux auth list`는 로그인 목록을 보여 주고, `leapmux auth use <url>`은 기본 Hub를 선택하고, `leapmux auth logout`은 로그아웃합니다.

사람 없이 실행되는 작업에는 토큰을 사용하세요. 방법은 [CI에서 에이전트 실행하기](/docs/guides/run-in-ci/)에 나와 있습니다.

## 첫 명령 실행하기 {#run-your-first-commands}

다음 명령으로 에이전트를 시작하고, 작업을 맡기고, 다시 닫습니다. LeapMux의 탭이나, LeapMux가 실행 중인 컴퓨터의 일반 터미널에서 실행하세요. 프로젝트 폴더에서 시작하세요.

1. 워크스페이스와 그 안의 탭을 표시하세요.

   ```sh
   leapmux tree
   ```

   ```text
   Workspaces
   └─ workspace 9f3kQ2aB  "Shop"
      └─ tile 5c2e0b91
         ├─ 87a19d5f  agent  claude-code  idle  [main]  "Fix the login"
         └─ 4cbb3f34  terminal  ready  [main]  "Dev server"
   ```

   탭 앞에 있는 여덟 글자는 탭 ID의 앞부분입니다.

2. 제목을 지정해 에이전트를 시작하세요.

   ```sh
   leapmux agent open --provider claude --title tests
   ```

   에이전트는 앱에 탭으로 열립니다. 일반 터미널에서 실행하고 [워크스페이스가 두 개 이상](#where-a-new-tab-opens)이면 `--workspace <title>`을 추가하세요.

3. 메시지를 보내고 응답을 기다리세요.

   ```sh
   leapmux agent send tests "Which test command does this project use?" --wait
   ```

   명령은 에이전트의 마지막 응답을 출력합니다. 에이전트가 먼저 승인을 받아야 하면 명령은 종료 코드 6으로 종료됩니다. 앱에서 답하거나 [`leapmux agent approve`](/docs/reference/commands/agents/#leapmux-agent-approve)로 답하세요.

4. 에이전트를 닫으세요. `--worktree keep`은 파일과 브랜치를 그대로 둡니다.

   ```sh
   leapmux agent close tests --worktree keep
   ```

`leapmux <command> --help`는 각 명령을 예시와 함께 설명합니다. [명령 참조](/docs/reference/commands/)에도 같은 내용이 있습니다.

## 대상 선택하기 {#choose-a-target}

`<agent>`, `<terminal>`, `<workspace>`, `<worker>` 같은 인수는 다음 형식 중 하나로 씁니다.

| 형식 | 예 | 선택되는 대상 |
| --- | --- | --- |
| ID 또는 ID의 앞부분 | `87a1` | 이 ID를 가진 대상입니다. 4자 이상 입력하세요. |
| 제목 또는 이름 | `tests` | 이 제목이나 이름의 탭, 워크스페이스, Worker입니다. 대소문자는 구분하지 않습니다. |
| `id:`, `title:`, `name:` | `name:build-box` | 각각 ID, 탭이나 워크스페이스의 정확한 제목, Worker의 정확한 이름만 찾습니다. 스크립트에서는 이 형식을 쓰세요. |
| `ssh:<host>` | `ssh:gpu-box` | [SSH로 접속하는](/docs/cli/remote-commands/#use-a-machine-over-ssh) 컴퓨터입니다. |
| `self` | `self` | 탭 안에서 그 탭 자체, 또는 그 탭의 타일, 워크스페이스, Worker입니다. |
| `parent`, `children` | `children` | 에이전트의 탭 안에서 그 에이전트를 시작한 에이전트, 또는 그 에이전트가 시작한 에이전트들입니다. |

제목이 여러 탭과 일치하면 명령은 아무것도 변경하지 않고 그 탭의 목록을 보여 줍니다. 이때는 ID를 쓰거나 `--workspace <workspace>`를 추가하세요.

### 새 탭이 열리는 위치 {#where-a-new-tab-opens}

탭 안에서 실행하면 새 에이전트나 터미널은 그 탭 옆에, 같은 컴퓨터의 같은 폴더에서 열립니다. 일반 터미널에서는 어디에서 열지 명령에 지정하세요.

```sh
leapmux agent open --provider claude --workspace Shop --worker name:build-box --dir '~/src/shop'
```

- 온라인 상태인 Worker가 하나뿐이면 `--worker`를, 워크스페이스가 하나뿐이면 `--workspace`를 생략할 수 있습니다.
- 이 컴퓨터의 LeapMux를 쓰면서 `--worker`를 지정하지 않으면 `--dir`을 생략할 수 있습니다. 이 경우 탭은 셸의 현재 폴더에서 열립니다.
- `~`로 시작하는 경로는 따옴표로 묶으세요. 따옴표가 없으면 셸이 `~`를 로컬 홈 폴더로 바꾸는데, 다른 컴퓨터에서는 맞지 않는 경로입니다.
- 명령을 직접 입력하면 앱이 새 탭으로 전환됩니다. 스크립트나 에이전트가 실행한 명령은 탭을 백그라운드로 엽니다. 이 동작은 `--focus`와 `--no-focus`로 바꿀 수 있습니다.

명령마다 같은 플래그를 반복하지 않으려면 `leapmux context use --worker build-box --workspace Shop`으로 저장하세요. `leapmux context show`는 저장된 값을 출력하고, `leapmux context clear`는 삭제합니다. 탭 안에서 실행한 명령은 이 값 대신 그 탭의 워크스페이스와 컴퓨터를 사용합니다.

## 출력 읽기 {#read-the-output}

| 플래그 | 출력 |
| --- | --- |
| 없음 | 사람이 읽기 위한 표와 텍스트 |
| `-q` | ID만 한 줄에 하나씩 |
| `--json` | 한 줄로 된 `{"data": …}`, 실패하면 `{"error": …}` |
| `--format ndjson` | 바깥쪽 `data`가 없는 JSON, 한 줄에 객체 하나씩 |
| `--format tsv` | 탭 문자로 구분한 열 |

`--json`을 쓰면 결과와 오류가 모두 표준 출력으로 나갑니다. 다음 예시는 지금 작업 중인 모든 에이전트의 제목을 출력합니다.

```sh
leapmux agent list --json | jq -r '.data.agents[] | select(.state == "working") | .title'
```

스크립트에서는 종료 코드도 활용할 수 있습니다. 각 코드와 해결 방법은 [CLI 참조](/docs/reference/cli-reference/#exit-codes)에 나와 있습니다.

## 명령이 거부하는 작업 {#what-a-command-refuses}

잘못된 명령으로부터 작업을 보호하는 확인 절차가 다섯 가지 있습니다. 어떤 플래그를 추가해야 하는지, 또는 어떤 명령을 먼저 실행해야 하는지는 오류 메시지에 나옵니다.

| 거부되는 작업 | 종료 코드 | 그래도 실행하려면 |
| --- | --- | --- |
| 명령을 실행하고 있는 탭, 타일, 창, 워크스페이스 닫기 | 5 | `--allow-self` |
| 작업 중인 탭을 닫거나 다시 시작하기 | 5 | `--allow-busy` |
| 고정한 탭을 단독으로 닫거나 상위 탭, 타일, 창과 함께 닫기 | 1 | 먼저 `leapmux tab unpin <tab>` 실행 |
| 워크트리의 마지막 탭, 또는 다른 곳에 없는 변경 사항이 있는 브랜치의 마지막 탭 닫기 | 2 | `--worktree keep`, `push` 또는 `discard` |
| 다른 곳에 없는 커밋이나, 커밋하지 않은 변경 사항이 있는 워크트리 삭제하기 | 5, `--worktree discard`이면 2 | `--force` |

- `keep`은 파일과 브랜치를 그대로 둡니다. `push`는 먼저 브랜치의 마지막 커밋을 푸시합니다. 변경 사항은 커밋되지 않으며, 파일에 그대로 남습니다. `discard`는 워크트리와 그 브랜치를 삭제합니다. 어떤 것을 선택할지는 [워크트리 닫기와 삭제](/docs/workspace/close-and-delete-worktrees/)에서 설명합니다.
- `git branch delete`, `worktree remove`, `--worktree discard`는 삭제된 브랜치가 가리키던 커밋 ID와 브랜치를 복원하는 명령을 출력합니다.
- 탭을 닫으면 하위 탭도 함께 닫힙니다. 다른 컴퓨터에 있는 하위 탭도 마찬가지입니다. 하위 탭까지 함께 닫는 명령에는 `--worktree keep`만 쓸 수 있습니다.

탭 안에서 대상을 지정하지 않으면, 읽기만 하는 명령은 그 탭 자체를 대상으로 합니다. 에이전트, 터미널, 탭, 타일, 워크스페이스를 변경하는 명령에는 항상 대상을 지정해야 합니다.

## 문제가 생기면 {#if-something-goes-wrong}

`leapmux doctor`를 실행하세요. 로컬 서비스, Hub, 로그인, Worker를 점검합니다.

- **"no Hub selected":** 명령이 어떤 Hub를 써야 할지 모릅니다. `--hub <url>`을 지정하거나 로그인하세요. 명령이 Hub를 찾는 위치는 [Hub 결정 순서](/docs/reference/cli-reference/#hub-resolution-order)에 나와 있습니다. 탭 안에서도 [일부 명령](/docs/cli/inside-a-tab/#what-a-tab-cannot-do)에는 사용자 본인의 로그인이 필요합니다.
- **명령 출력에 내 컴퓨터의 LeapMux가 나오지 않음:** Hub에 로그인하면 명령은 그 Hub를 사용합니다. 내 컴퓨터의 LeapMux를 쓰려면 그 앱의 탭에서 명령을 실행하거나, `leapmux auth logout`으로 Hub에서 로그아웃하세요.
- **명령이 Worker의 키를 거부함:** 키를 수락하기 전에 [키를 확인하세요](/docs/machines/workers/#when-the-key-of-a-machine-changed).
- **`-`로 시작하는 메시지가 알 수 없는 플래그로 인식되어 실패함:** `leapmux agent send tests -- "-v is the verbose flag"`처럼 메시지 앞에 `--`를 넣으세요.

## 관련 문서 {#related}

- [개발자 도구 설정하기](/docs/cli/developer-tools/): 각 컴퓨터에 명령, 자동 완성, 스킬을 설치합니다.
- [에이전트, 터미널, 이벤트 기다리기](/docs/cli/waits-and-events/): 스크립트를 쓸 때 다음으로 읽을 내용입니다.
- [다른 컴퓨터의 서비스에 연결하기](/docs/machines/tunnels/): `leapmux tunnel`로 다른 컴퓨터의 포트를 엽니다.
- [CLI 참조](/docs/reference/cli-reference/): 짧은 이름, 종료 코드, 변수, 파일을 확인합니다.
