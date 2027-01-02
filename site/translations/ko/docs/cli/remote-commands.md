---
title: "다른 컴퓨터에서 명령 실행하기"
description: "다른 컴퓨터에서 프로그램을 실행해 출력과 종료 코드를 받고, 파일을 주고받고, SSH로만 접속할 수 있는 컴퓨터를 사용하는 방법을 설명합니다."
type: docs
weight: 4
source_blob: 9ded74e9a036227c91f47bb690b9e73f801eca9f
---

셸 하나에서 모든 컴퓨터의 프로그램을 실행할 수 있습니다. 이 페이지의 명령은 앱과 같은 암호화된 연결을 사용하므로, 다른 컴퓨터에 포트를 열거나 로그인할 필요가 없습니다. 에이전트를 실행하는 컴퓨터를 Worker라고 부릅니다.

예시에서는 이름이 `build-box`인 Worker를 사용합니다. `leapmux worker list`를 실행하면 Worker의 이름이 출력됩니다.

## 프로그램 실행하기 {#run-a-program}

```sh
leapmux worker exec name:build-box --dir /srv/app -- npm test
```

프로그램이 실행되는 동안 출력을 볼 수 있습니다. 프로그램이 끝나면 `leapmux worker exec`도 같은 종료 코드로 종료되므로, 테스트가 실패하면 스크립트도 실패합니다.

- `leapmux`의 플래그는 모두 `--` 앞에 쓰세요. 그 뒤는 모두 프로그램과 그 인수입니다. Worker 이름을 생략하면 기본 Worker를 사용합니다.
- `--dir`에는 Worker의 전체 경로를 지정하거나, Worker가 확장할 수 있도록 `~/`로 시작하는 경로를 따옴표로 감싸 지정합니다(`--dir '~/app'`). 생략하면 프로그램이 그 컴퓨터의 홈 폴더에서 시작됩니다.
- `--timeout 20m`은 20분 뒤에 프로그램을 중지하며, 명령은 종료 코드 6으로 종료됩니다. 생략하면 제한이 없습니다. 최댓값은 24시간입니다.
- `--env NAME=value`는 변수를 설정하고, `--stdin`은 표준 입력을 프로그램에 보냅니다.

LeapMux는 셸을 거치지 않고 프로그램을 직접 시작합니다. `&&`, 파이프, `*`를 쓰려면 `--shell`(또는 `--shell=<shell>`)을 지정하고 `--` 뒤에 명령 문자열 하나를 전달하세요. Worker가 `npm` 같은 프로그램을 찾지 못하면 `bash -lc` 같은 로그인 셸을 직접 시작해 계정의 프로필을 읽도록 하세요.

```sh
leapmux worker exec name:build-box --dir '~/app' --shell -- 'npm ci && npm test'
leapmux worker exec name:build-box --dir /srv/app -- bash -lc 'npm ci && npm test'
```

따옴표 밖의 `<`와 `>`는 로컬 셸이 처리합니다. 다음 명령은 로컬 파일 `data`를 Worker로 보내고, 결과를 내 컴퓨터의 `data.gz`에 씁니다.

```sh
leapmux worker exec name:build-box --stdin -- gzip -c < data > data.gz
```

프로그램에는 터미널이 없으므로 사용자에게 질문할 수 없습니다. 터미널이 필요한 프로그램은 `leapmux worker shell name:build-box`로 셸을 열거나 [터미널 탭](/docs/workspace/terminals/)을 열어 실행하세요.

### 프로그램 실패와 연결 실패 구분하기 {#tell-a-failed-program-from-a-failed-connection}

프로그램이 `leapmux`의 자체 오류와 같은 번호로 끝날 수 있습니다. 예를 들어 7은 Worker를 사용할 수 없다는 뜻이기도 합니다. 스크립트가 둘을 구분해야 하면 보고서를 저장하세요.

```sh
leapmux worker exec name:build-box --status-file ./build-status.json -- make build
```

명령을 실행하기 전에 이 파일이 있으면 안 됩니다. 실행이 끝나면 파일에는 프로그램의 종료 코드가 담긴 `data`, 또는 LeapMux가 프로그램을 실행하지 못한 이유가 담긴 `error`가 들어 있습니다.

`--json`을 쓰면 명령이 레코드를 출력합니다. 프로그램의 출력은 base64로 인코딩되고, 마지막 레코드의 `.data.exit_code`에 종료 코드가 들어 있습니다. 이때 명령 자체는 프로그램이 실패하면 항상 종료 코드 1로 종료됩니다.

## 파일 복사하기 {#copy-files}

원본을 먼저 쓰고, 그다음에 정확한 대상 경로를 쓰세요. Worker의 경로는 전체 경로여야 합니다.

```sh
leapmux file put --worker name:build-box ./fixture.bin /srv/test/fixture.bin
leapmux file get --worker name:build-box /srv/test/result.bin ./result.bin
```

| 플래그 | 하는 일 |
| --- | --- |
| `-r` | 폴더를 복사합니다. 대상 폴더가 이미 있으면 안 됩니다. |
| `--mkdir` | 대상 경로의 상위 폴더가 없으면 만듭니다. |
| `--overwrite` | 이미 있는 파일 하나를 교체합니다. 이 플래그가 없으면 명령은 종료 코드 5로 종료됩니다. |
| `--dry-run` | 양쪽 경로를 확인하기만 하고 아무것도 복사하지 않습니다. 크기를 알아내기 위해 원본 전체를 읽습니다. |

- 한 번에 최대 2 GiB, 파일과 폴더를 합쳐 최대 100,000개를 복사할 수 있습니다. 두 컴퓨터 모두 임시 사본을 저장할 여유 공간이 필요합니다.
- LeapMux는 심볼릭 링크를 복사하지 않습니다. 폴더에 심볼릭 링크가 있으면 명령이 실패합니다.
- 로컬 경로 대신 `-`를 쓰면 표준 입력에서 읽거나 표준 출력으로 씁니다.
- 복사가 몇 초 이상 걸리면 표준 오류에 진행 상황이 표시됩니다. 표시하지 않으려면 `-q`를 전달하세요.

소스 코드를 복사할 때는 `git push`와 `git fetch`가 더 간단한 경우가 많습니다.

## SSH로 컴퓨터 사용하기 {#use-a-machine-over-ssh}

`ssh`로 접속할 수 있는 컴퓨터라면, LeapMux를 한 번도 실행한 적이 없더라도 같은 명령에서 사용할 수 있습니다. `gpu-box`를 SSH 설정에 있는 호스트나 `user@host`로 바꾸세요.

```sh
leapmux worker exec --ssh gpu-box -- nvidia-smi
leapmux file list /srv/app --ssh gpu-box
```

처음 사용할 때 LeapMux가 자신의 프로그램을 그 컴퓨터에 복사합니다. 어떤 시스템에서 작동하는지는 [SSH로 컴퓨터 추가하기](/docs/machines/ssh-hosts/)에서 설명합니다.

- `--worker`를 받는 명령에는 `--worker ssh:gpu-box`도 쓸 수 있습니다.
- 모든 명령에서 그 컴퓨터를 쓰려면 `LEAPMUX_SSH=gpu-box`를 설정하거나 `leapmux context use --ssh gpu-box`를 실행하세요. 명령에 `--worker`가 있으면 그 값이 우선합니다.
- 스크립트에서는 SSH가 모르는 호스트 키를 어떻게 할지 물어볼 수 없습니다. 키를 확인하고 `leapmux ssh trust gpu-box`로 한 번 저장하세요. `--yes`를 쓰면 명령이 묻지 않습니다.
- 로그인이 필요한 Hub를 쓴다면, 컴퓨터를 처음 연결할 때 LeapMux가 [본인 확인](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)을 요청할 수 있습니다. 스크립트는 본인 확인을 할 수 없으므로, 스크립트를 실행하기 전에 그 컴퓨터를 한 번 연결해 두세요.

### SSH 연결이 시작되는 위치 {#where-the-ssh-connection-starts}

| 상황 | `ssh`를 실행하는 곳 |
| --- | --- |
| Worker 중 하나가 `ssh`를 실행할 수 있음(예: Solo 모드로 쓰는 내 컴퓨터) | 그 Worker입니다. 여러 개이면 `--via-worker`로 하나를 선택하세요. |
| Hub를 쓰지만, 그런 Worker가 온라인 상태가 아님 | 명령을 입력한 컴퓨터입니다. 명령이 끝날 때까지만 연결합니다. |
| Hub를 전혀 쓰지 않음 | 명령을 입력한 컴퓨터입니다. 명령이 끝날 때까지만 연결합니다. |
| LeapMux의 탭 안에 있음 | 명령이 연결을 시작하지 않습니다. 이미 연결된 컴퓨터만 사용할 수 있습니다. |

명령을 입력한 컴퓨터가 `ssh`를 실행하는 경우에는 명령마다 다시 연결합니다. 컴퓨터를 계속 연결해 두려면 다른 터미널 창에서 `leapmux ssh bridge gpu-box`를 실행하세요. 그 컴퓨터가 직접 Hub에 접속할 수 있다면, `leapmux ssh connect gpu-box`로 창을 열어 두지 않고도 연결할 수 있습니다.

### Hub 없이 사용하기 {#without-a-hub}

Hub에 로그인한 적이 없고 내 컴퓨터에서 LeapMux가 실행되고 있지 않아도 `--ssh`는 작동합니다. 명령은 이번 한 번의 실행에만 쓰는 임시 비공개 LeapMux를 시작합니다. 끝나면 명령이 다른 컴퓨터에 둔 모든 것을 삭제하고, LeapMux 프로그램만 남깁니다.

이 경우에는 다음 명령이 작동합니다.

- `worker exec`, `worker shell`, `worker ping`, `worker info`
- `file list`, `read`, `search`, `put`, `get`
- `git`과 `worktree`(스냅샷과 스냅샷 검증 제외)
- `tunnel`, `usage`, `terminal shells`, `skill list`
- `agent open --wait`, `terminal open --wait`, `agent providers`, `agent sessions`

`tree`, `workspace`, `tab`이나 `--wait` 없는 `agent open` 같은 다른 명령에는 계속 실행되는 LeapMux가 필요합니다. 먼저 `leapmux up`으로 시작하세요.

## 문제가 생기면 {#if-something-goes-wrong}

- **`worker exec` 도중에 연결이 끊김:** Worker가 프로그램을 즉시 중지하며, 프로그램이 끝까지 실행되었는지 알 수 없습니다. 무언가를 변경하는 명령을 다시 실행하기 전에 그 컴퓨터를 확인하세요.
- **명령이 끝나거나 `Ctrl+C`를 누른 뒤에도 프로그램이 계속 실행됨:** LeapMux는 프로그램과 그 프로그램이 시작한 프로그램을 중지합니다. macOS와 Linux에서는 백그라운드 서비스처럼 스스로 분리되는 프로그램이 남을 수 있습니다. 이 방법으로 서비스를 시작하지 마세요.
- **복사가 결과 없이 끝남:** 명령을 다시 실행하기 전에 대상 경로를 확인하세요.
- **Hub가 응답하지 않아 `--ssh`가 실패함:** 로그인한 뒤에는 명령이 항상 그 Hub를 사용합니다. 명령 하나만 [Hub 없이](#without-a-hub) 실행하려면 `LEAPMUX_CONTROL_CONFIG_DIR`을 비어 있는 새 폴더로 설정하세요.
- **SSH가 컴퓨터의 키를 모르거나 키가 바뀜:** [SSH로 컴퓨터 추가하기](/docs/machines/ssh-hosts/)를 참고하세요.

## 관련 문서 {#related}

- [병합하기 전에 병렬 작업 검증하기](/docs/guides/verify-parallel-work/): 합친 변경 사항을 다른 컴퓨터에서 테스트합니다.
- [다른 컴퓨터의 서비스에 연결하기](/docs/machines/tunnels/): 원격 컴퓨터의 포트를 사용합니다.
- [`leapmux worker exec`](/docs/reference/commands/workers-and-events/#leapmux-worker-exec)과 [`leapmux file put`](/docs/reference/commands/git-and-files/#leapmux-file-put): 모든 플래그를 확인합니다.
