---
title: "Worker 관리하기"
description: "스크립트로 LeapMux Worker를 등록하고, 파일을 보호하고, Worker를 옮기거나 제거하고, SSH 연결을 제어하고, 관리자로서 모든 Worker를 확인하는 방법입니다."
type: docs
weight: 7
source_blob: 2e755c7e88789a4cb168115acccdf6bc81e8a9d9
---

이 페이지는 Hub를 운영하거나 스크립트로 컴퓨터를 준비하는 사람을 위한 내용입니다. 스크립트로 컴퓨터를 등록하는 방법, Worker가 보관하는 파일, Worker를 옮기거나 제거하는 방법, 관리자가 볼 수 있는 것을 설명합니다.

Worker는 컴퓨터에서 실행되는 LeapMux 프로그램으로, 그곳에서 에이전트와 터미널을 실행합니다. 컴퓨터를 사용하는 사람에게는 다음 두 페이지가 도움이 됩니다. [SSH로 접속할 수 없는 컴퓨터 추가하기](/docs/machines/outbound-worker/)는 앱에서 컴퓨터를 등록하는 방법을, [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/)는 **Workers** 목록을 설명합니다.

계획을 세울 때 다음 세 가지를 알아 두세요.

- **Worker가 Hub에 연결합니다.** Worker로 들어오는 연결은 없으므로 컴퓨터에 열린 포트가 필요하지 않습니다. 방화벽 뒤나 사설 네트워크에서도 작동합니다.
- **Worker는 계정 하나에 속합니다.** Worker를 등록할 때 코드를 승인했거나 등록 키를 만든 계정입니다. 다른 사용자는 관리자라도 그 Worker를 쓸 수 없습니다. 팀에서는 각자 자신의 Worker를 등록합니다.
- **에이전트는 Worker의 운영체제 계정으로 실행됩니다.** 그 계정이 읽고 변경할 수 있는 모든 것을 에이전트도 읽고 변경할 수 있습니다. `root`가 아니고, 비밀번호 없이는 `sudo`를 쓸 수 없는 별도의 계정을 사용하세요. 확인하는 방법은 [신뢰 모델](/docs/security/trust-model/#what-an-agent-can-reach)에 나와 있습니다.

LeapMux Desktop과 `leapmux up`에는 자체 Worker가 있으며, 이 Worker는 등록할 필요가 없습니다.

## 스크립트로 등록하기 {#register-from-a-script}

새 컴퓨터는 사람이 브라우저에서 승인합니다. 스크립트에서는 그 대신 등록 키를 사용합니다. 등록할 컴퓨터에 `leapmux` 명령이 [설치](/docs/getting-started/installation/)되어 있어야 합니다. 여기서는 `build-box`가 그 컴퓨터입니다. 다음 명령은 자신의 컴퓨터에서 실행하세요. 먼저 자신의 컴퓨터에서, Worker를 사용할 계정으로 로그인하세요.

```bash
leapmux worker key create --json | jq -r .data.key \
  | ssh build-box leapmux daemon worker register --hub https://hub.example.com \
      --name build-box --registration-key-stdin
ssh -t build-box leapmux daemon worker start --startup=boot --yes
```

- **첫 번째 명령**은 최근에 본인 확인을 하지 않았으면 브라우저에서 본인 확인을 요청합니다. 스크립트를 무인으로 실행하려면, 그 전에 `leapmux worker key create`를 한 번 실행하고 본인 확인을 마치세요. 본인 확인은 {{< duration elevation-window >}} 동안 유효하므로, 그보다 나중에 실행되는 스크립트에는 새 본인 확인이 필요합니다. [권한 상승](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)을 참고하세요.
- **키**는 한 번만 쓸 수 있고 {{< duration registration-key-ttl >}} 동안 유효합니다. `--registration-key-stdin`은 키를 표준 입력에서 읽으므로, 키가 프로세스 목록이나 셸 기록에 나타나지 않습니다. 키 자체를 값으로 받는 플래그는 없습니다.
- **마지막 명령**은 서비스를 설치하고 시작합니다. `--yes`는 서비스 설치에 동의한다는 뜻입니다. macOS와 Linux에서는 그래도 `sudo`가 비밀번호를 물을 수 있으며, `ssh -t`를 쓰면 비밀번호를 입력할 수 있습니다.
- **`ssh`가 등록할 컴퓨터에서 `leapmux`를 찾지 못하면** 프로그램의 전체 경로를 쓰세요.

그런 다음 `leapmux worker ping name:build-box`로 연결을 확인하세요. 첫 번째 명령이 오류를 출력하면 [등록에 실패할 때](/docs/machines/outbound-worker/#when-registration-fails)를 참고하세요.

## `--hub`에 쓰는 주소 {#addresses-for---hub}

| 형식 | 예 | 용도 |
| --- | --- | --- |
| `https://` 또는 `http://` | `https://hub.example.com` | 다른 컴퓨터의 Hub |
| `unix:<path>` | `unix:/run/leapmux/hub.sock` | 같은 Mac 또는 Linux 컴퓨터의 Hub |
| `npipe:<name>` | `npipe:leapmux-hub` | 같은 Windows 컴퓨터의 Hub |

이 플래그는 `register`에서만 쓸 수 있습니다. 나중에 다른 주소를 쓰려면 [Worker를 다시 등록](#move-a-worker-to-another-hub)하세요.

## Worker의 파일 {#files-of-a-worker}

Worker는 다음 파일을 데이터 디렉터리에 보관합니다. 기본 위치는 `~/.local/share/leapmux/worker`입니다.

| 파일 | 내용 | 보호 | 백업 |
| --- | --- | --- | --- |
| `credentials.json` | Hub의 주소, Worker의 토큰, Worker의 개인 키 | 필요합니다. 사본이 있으면 이 Worker로 행세할 수 있습니다. | 필요합니다. |
| `worker.db` | 암호화되지 않은 대화, 터미널 출력, 모든 워크스페이스의 제목, 공유 메모리 | 필요합니다. 소스 코드와 비밀번호가 들어 있을 수 있습니다. | 기록을 보존하려면 필요합니다. 컴퓨터가 한 대뿐이면 이 파일이 제목과 공유 메모리의 유일한 사본이기도 합니다. |
| `scratch/` | 보관 중인 스크래치 폴더와 식별 파일 | 필요합니다. 폴더에 개인 파일이 들어 있을 수 있습니다. | `worker.db` 및 식별 파일 두 개와 함께 백업하세요. |
| `lifecycle/` | 잠금 파일 | 변경하지 마세요. | 필요 없습니다. |

`scratch/` 디렉터리 전체를 `worker.db`와 함께 백업하고 복원하세요. Worker가 스크래치 폴더마다 생성한 이름은 그대로 두세요. Worker는 이 이름으로 데이터베이스에서 해당 폴더를 찾습니다. 공용 파일 `scratch-base-id`와 각 폴더의 `.leapmux/scratch-token` 파일에 따로 저장된 토큰을 확인합니다.

예를 들어 `--data-dir /srv/leapmux/worker`로 실행한 독립 실행형 Worker는 스크래치 폴더 하나에 대해 다음 파일을 저장합니다. 마지막 경로에서 Worker가 생성한 폴더 이름은 `Ab12`로 시작합니다.

```text
/srv/leapmux/worker/worker.db
/srv/leapmux/worker/scratch/scratch-base-id
/srv/leapmux/worker/scratch/Ab12Cd34Ef56Gh78Ij90Kl12Mn34Op56Qr78St90Uv12Wx34/.leapmux/scratch-token
```

나중에 Git을 초기화해도 토큰은 스크래치 폴더에 남습니다. Git에서 `.leapmux/scratch-token`이 추적하지 않는 파일로 표시될 수 있습니다. 커밋하기 전에 스테이징된 파일을 확인하세요.

상태 디렉터리의 기본 위치는 `~/.local/state/leapmux/worker`입니다. 이곳에는 로그, 서비스의 저장된 플래그, 그리고 이 Worker가 신뢰하는 다른 Worker의 키가 있습니다. 등록이 완료되지 않은 동안에는 개인 키가 들어 있는 `pending-registration.json`도 있습니다.

다른 데이터 디렉터리를 쓴다면 상태 디렉터리는 `~/.local/state/leapmux/instances/<hash>`입니다. `leapmux daemon worker status`가 로그의 경로를 출력하므로 이 위치를 찾을 수 있습니다.

백업하는 방법은 [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/)에 나와 있습니다.

## Worker를 다른 Hub로 옮기기 {#move-a-worker-to-another-hub}

Hub의 주소를 바꾸거나 Worker에 새 키를 줄 때도 같은 단계를 따르세요. 이 Worker는 새 Worker가 되며, 이전 탭은 새 Worker로 옮겨지지 않습니다. 실행 중인 에이전트와 셸은 종료됩니다.

Worker가 있는 컴퓨터에서 다음 명령을 실행하세요. 세 번째 명령이 주소를 출력합니다. Worker를 시작하기 전에 그 주소에서 코드를 승인하세요. 자세한 내용은 [코드 승인하기](/docs/machines/outbound-worker/#approve-the-code)에 나와 있습니다.

```bash
leapmux daemon worker stop
leapmux daemon worker deregister
leapmux daemon worker register --hub https://new-hub.example.com
leapmux daemon worker start
```

공유 메모리를 다른 Hub로 옮기려면 먼저 [파일로 저장](/docs/workspace/shared-memory/#keep-a-backup)한 다음 새 Hub에서 가져오세요.

`deregister`를 실행하려면 이전 Hub에 접속할 수 있어야 합니다. 이전 Hub가 더는 없거나 이 Worker를 모른다면, 두 번째 명령 대신 데이터 디렉터리의 `credentials.json`을 삭제하세요. 이전 Hub에 이 Worker가 아직 표시된다면 그곳에서도 제거하세요.

## Worker 제거하기 {#remove-a-worker}

Worker의 등록을 해제하면 Hub는 그 Worker에서 실행 중인 모든 것을 종료하고 접근을 즉시 차단합니다. 이 작업은 되돌릴 수 없습니다. `worker.db` 파일은 컴퓨터에 남으며, 그 안에는 워크스페이스 제목과 [공유 메모리](/docs/workspace/shared-memory/)의 사본이 있습니다. 제목이나 메모리가 그 뒤에 바뀌어도 이 컴퓨터에는 전달되지 않습니다.

- **앱에서:** **Workers** 섹션에서 Worker의 메뉴를 열고 **Deregister…**\ 를 선택하세요.
- **명령줄에서:** 자신의 Worker를 제거하려면 `leapmux worker deregister <worker>`를 실행하세요.
- **Worker가 있는 컴퓨터에서:** `leapmux daemon worker stop`을 실행한 다음 `leapmux daemon worker deregister`를 실행하세요.
- **관리자로서:** 어느 사용자의 Worker든 `leapmux admin worker deregister <worker>`를 실행해 제거할 수 있습니다.

온라인 상태인 Worker는 자신의 등록 정보를 삭제하고 종료됩니다. 오프라인 상태인 Worker는 7일 안에 다시 연결하면, 그때 똑같이 등록 정보를 삭제하고 종료됩니다. 7일이 지나면 Hub는 그 Worker를 더는 알지 못하며, Worker는 사용자가 중지할 때까지 [계속 연결을 시도합니다](/docs/troubleshooting/workers-and-network/#http-401-or-http-403).

백그라운드 서비스도 제거하려면 그 컴퓨터에서 `leapmux daemon worker disable`을 실행하세요.

{{< callout type="warning" >}}
계정의 유일한 컴퓨터를 제거하면 그 계정은 워크스페이스 제목과 공유 메모리를 잃게 됩니다. 그래서 LeapMux가 이에 동의하는지 묻습니다. 명령줄에서는 `--remove-only-copy`를 추가하세요.
{{< /callout >}}

`worker.db`가 남아 있으면 되살릴 수 있습니다. 같은 컴퓨터를 같은 계정으로 다시 등록하면 그 컴퓨터에 있던 사본도 함께 복원됩니다. 또한 컴퓨터에 아직 보내지 않은 변경 사항이 있으면 앱과 명령이 이를 알려 줍니다.

다음 두 종류의 Worker는 제거하는 방법이 다릅니다.

- **LeapMux가 SSH로 연결하는 컴퓨터**에는 **Deregister…** 대신 [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove)가 있습니다.
- **LeapMux Desktop이나 `leapmux up`의 Worker**에는 온라인 상태인 동안 **Deregister…**\ 가 없습니다. LeapMux가 이 Worker를 직접 등록합니다.

## SSH 연결 제어하기 {#control-ssh-connections}

Worker는 다른 컴퓨터에 [SSH로](/docs/machines/ssh-hosts/) 연결할 수 있습니다. 이때 자신의 운영체제 계정에 있는 SSH 키와 SSH 설정을 사용합니다. Hub는 `ssh`를 전혀 실행하지 않으며, SSH 키나 이런 컴퓨터의 목록을 저장하지 않습니다.

Worker에서 이 기능을 금지하려면 `--ssh-enabled=false`로 시작하거나 설정 파일에 `ssh_enabled: false`를 넣으세요.

| Worker | 다른 컴퓨터 연결 | 변경 가능 여부 |
| --- | --- | --- |
| 직접 등록한 Worker | 가능 | `ssh_enabled`로 변경 가능 |
| `solo` 또는 `dev`의 Worker와 LeapMux Desktop의 Worker | 가능 | 변경 불가 |
| LeapMux가 SSH로 시작한 Worker | 불가 | 변경 불가 |

다른 SSH 파일을 쓰려면 `LEAPMUX_SSH_CONFIG`와 `LEAPMUX_SSH_KNOWN_HOSTS` 변수를 설정하세요. 인터넷이 없는 네트워크에서는 LeapMux가 다른 컴퓨터로 복사할 프로그램을 `LEAPMUX_SSH_WORKER_BINARY`로 지정합니다. 이 변수들은 [CLI 참조](/docs/reference/cli-reference/)에 나와 있습니다. 백그라운드 서비스라면 변수를 서비스의 [환경 파일](/docs/self-hosting/services/)에 넣으세요.

## 내 다른 Worker의 접근 차단하기 {#refuse-your-other-workers}

한 Worker의 에이전트와 터미널은 같은 계정의 다른 모든 Worker를 사용할 수 있습니다. 그곳에서 파일을 읽고, 터미널을 열고, 에이전트를 시작할 수 있습니다. 이런 접근을 막아야 하는 컴퓨터가 있다면 그 컴퓨터에서 이 기능을 끄세요.

```bash
leapmux daemon worker start --accept-worker-calls=false
```

Worker의 설정 파일에 `accept_worker_calls: false`를 넣어도 됩니다. [`solo`의 Worker](/docs/self-hosting/configuration-reference/#the-worker-of-solo-and-dev)라면 `solo.yaml`에 넣으세요.

LeapMux Desktop이 [원격 Hub를 사용하는 동안 내 컴퓨터에서 실행하는 Worker](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub)라면 **Preferences → Desktop → Let agents on your other machines use this computer**를 끄세요. 이 변경은 다시 시작하지 않아도 적용되므로, 내 컴퓨터의 에이전트는 계속 실행됩니다. 이 설정을 끄면 LeapMux는 내 다른 Worker가 열어 둔 터널과 연결을 즉시 끊습니다.

이 옵션이 꺼져 있으면, 이 Worker는 다른 Worker의 에이전트나 터미널에서 오는 모든 명령과 터널을 거부합니다. 다른 Worker의 브라우저 탭이 [이 Worker의 네트워크를 사용하는 것](/docs/workspace/browser/#use-the-network-of-another-machine)도 거부하며, 사용자가 직접 연 탭도 마찬가지입니다. 다음은 이 옵션으로 막을 수 없습니다.

- **사용자 본인의 접근:** 앱에서는 이 Worker를 계속 사용할 수 있으며, LeapMux 밖에서 실행하는 `leapmux` 명령으로도 사용할 수 있습니다.
- **내 로그인 정보를 사용하는 프로그램:** 이 Worker는 그런 프로그램을 사용자 본인과 구별할 수 없습니다. 따라서 이 Worker에 접근하면 안 되는 에이전트가 있는 컴퓨터에서는 `leapmux auth login`을 실행하지 마세요.
- **탭 닫기:** 탭은 Hub가 닫으므로, 다른 Worker의 에이전트나 터미널이 여전히 이 Worker의 탭을 닫을 수 있습니다. 그러면 그 탭의 에이전트나 셸이 종료됩니다.
- **제목과 공유 메모리:** 계정의 모든 컴퓨터가 제목과 공유 메모리를 저장하므로, 이 컴퓨터도 계속 받습니다. 따라서 다른 컴퓨터의 에이전트가 저장한 항목을 이 컴퓨터의 에이전트가 읽고 따를 수 있습니다.
- **반대 방향의 접근:** 이 Worker의 에이전트는 여전히 내 다른 Worker를 사용할 수 있습니다. 이 접근도 막으려면 그 Worker에서도 이 옵션을 끄세요.

LeapMux가 SSH로 시작한 Worker에는 이 옵션이 없습니다.

## Worker가 연결을 유지하는 방법 {#how-a-worker-keeps-its-connection}

Hub는 10초마다 각 Worker에 ping을 보냅니다. ping 두 번에 응답이 없으면 Hub가 연결을 닫습니다. 30초 동안 ping이 오지 않으면 Worker가 연결을 닫습니다.

그런 다음 Worker는 실행되는 동안 계속 스스로 다시 연결을 시도합니다. 첫 시도 전에 1초를 기다리고, 실패할 때마다 대기 시간을 두 배로 늘리며, 최대 3분까지 늘립니다. 많은 Worker가 같은 순간에 연결하지 않도록, 각 대기 시간은 최대 20% 짧아지거나 길어질 수 있습니다. 그동안에도 Worker의 에이전트는 계속 작업합니다.

## 모든 사용자의 Worker 보기 {#see-the-workers-of-all-users}

관리자는 모든 Worker를 보고 제거할 수 있습니다. [관리자 권한으로 로그인](/docs/self-hosting/admin-cli/)한 뒤 LeapMux 밖의 셸에서 다음 명령을 실행하세요.

| 명령 | 하는 일 |
| --- | --- |
| `leapmux admin worker list` | Worker의 목록을 표시합니다. 한 사용자만 보려면 `--user alice`를, 제거된 Worker까지 보려면 `--status all`을 추가하세요. |
| `leapmux admin worker get <worker>` | Worker 하나를 표시합니다. 제거된 Worker도 볼 수 있습니다. |
| `leapmux admin worker deregister <worker>` | Worker를 제거합니다. |
| `leapmux admin worker reg-key list` | 유효한 등록 키의 목록을 표시합니다. 그 밖의 키도 보려면 `--include-expired`를 추가하세요. |
| `leapmux admin worker reg-key revoke <reg-key>` | 키를 무효화합니다. |
| `leapmux admin worker reg-key purge-expired` | 만료된 키와 무효화된 키를 삭제합니다. |

목록에서 상태 `active`는 Worker가 등록되어 있다는 뜻입니다. `ONLINE` 열은 지금 연결되어 있는지를, `LAST SEEN` 열은 마지막으로 연결된 시각을 보여 줍니다.

관리자는 다른 사용자를 위한 키를 만들 수 없습니다. 각 사용자가 자신의 키를 만듭니다.

## 관련 문서 {#related}

- [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/): 컴퓨터의 상태, 중지와 다시 시작, 변경된 키
- [컴퓨터와 네트워크 문제 해결하기](/docs/troubleshooting/workers-and-network/): 컴퓨터가 오프라인인 이유
- [Worker의 브라우저 지원](/docs/self-hosting/worker-browser/): 브라우저 탭을 위해 컴퓨터 준비하기
- [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/): Worker의 파일 백업하기, 새 버전 설치하기
