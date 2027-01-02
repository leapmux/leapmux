---
title: "업그레이드, 백업, 제거"
description: "LeapMux Hub와 Worker를 백업하고 복원하는 방법, 올바른 순서로 새 버전을 설치하고 이전 버전으로 되돌리는 방법, 인스턴스를 완전히 제거하는 방법을 설명합니다."
type: docs
weight: 12
source_blob: 26b3275ae658f611a57df798ec4ff713f0c7e036
---

이 페이지에서는 Hub의 데이터를 백업하는 방법, 새 버전을 설치하는 방법, 서버에서 LeapMux를 제거하는 방법을 설명합니다. 자신의 컴퓨터에서 쓰는 LeapMux에 대해서는 설치 페이지의 [업데이트](/docs/getting-started/installation/#update)와 [제거](/docs/getting-started/installation/#remove)를 참고하세요.

예제에서는 기본 디렉터리와 SQLite를 쓰면서 [서비스](/docs/self-hosting/services/)로 실행되는 Hub를 사용합니다. `root`가 아니라 Hub를 실행하는 계정으로 서버에 로그인하세요. Docker를 쓴다면 [컨테이너 섹션](#containers)을 참고하세요.

[내 서버에서 Hub 운영하기](/docs/guides/host-a-hub/)를 따라 한 경우처럼 이 계정이 `sudo`를 쓸 수 없다면, 이 페이지의 `sudo` 명령은 모두 다른 계정으로 실행하세요. `leapmux daemon hub start`나 `leapmux daemon hub restart`가 나오면, 대신 그 다른 계정으로 `sudo reboot`를 실행하세요. 그러면 [서버가 시작될 때 Hub도 시작됩니다](/docs/self-hosting/services/#everyday-commands).

## Hub 백업하기 {#back-up-a-hub}

Hub의 백업은 두 부분으로 이루어지며, 하나만으로는 쓸모가 없습니다.

- **데이터베이스**에는 계정, 워크스페이스, 설정이 들어 있습니다.
- **`encryption.key`**\ 는 데이터베이스를 복호화하는 키입니다. 이 파일이 없으면 Hub가 시작되지 않습니다.

Hub가 실행 중일 때도 백업할 수 있습니다. SQLite의 명령줄 프로그램은 사용 중인 데이터베이스의 완전한 사본을 만듭니다. 먼저 이 프로그램을 설치하세요. 예를 들면 `sudo apt install sqlite3`을 실행합니다.

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/hub/hub.db ".backup $HOME/leapmux-backup/hub.db"
cp ~/.local/share/leapmux/hub/encryption.key ~/leapmux-backup/
```

디렉터리를 암호화해서 다른 컴퓨터에 보관하세요. 두 파일을 모두 가진 사람은 Hub가 암호화하는 모든 것을 읽을 수 있습니다.

{{< callout type="warning" >}}
Hub가 실행 중일 때 `cp`로 `hub.db`를 복사하지 마세요. [SQLite의 변경 사항이 아직 다른 파일에 있을 수 있어서](https://www.sqlite.org/howtocorrupt.html), 사본이 손상될 수 있습니다. 위의 명령을 사용하거나 먼저 Hub를 중지하세요.
{{< /callout >}}

- **PostgreSQL 또는 MySQL:** `pg_dump`나 `mysqldump` 같은 데이터베이스 도구를 사용하고, 동시에 `encryption.key`도 복사하세요.
- **다른 데이터 디렉터리 또는 `encryption_key_path`:** 설정 파일에 있는 경로를 사용하세요. `leapmux recover db path --config <file>`은 SQLite 데이터베이스의 경로를 출력합니다.
- **설정 파일:** `~/.config/leapmux/hub/hub.yaml`이 있다면 함께 복사하세요.
- **`leapmux up`과 `dev` 모드:** 파일은 `~/.local/share/leapmux/solo/hub/`와 `~/.local/share/leapmux/dev/hub/`에 있습니다.

## Worker 백업하기 {#back-up-a-worker}

에이전트와 나눈 대화는 Hub에 없습니다. 대화는 각 Worker의 `~/.local/share/leapmux/worker/`에 있습니다.

| 파일 | 백업이 없는 경우 |
| --- | --- |
| `credentials.json` | [컴퓨터를 다시 등록](/docs/machines/outbound-worker/)해야 하며, 그 컴퓨터는 새 Worker가 됩니다. |
| `worker.db` | 대화, 터미널 출력, 저장된 SSH 호스트가 사라집니다. 계정에 다른 컴퓨터가 없으면 워크스페이스 제목과 공유 메모리도 사라집니다. |

```bash
umask 077
mkdir -p ~/leapmux-backup
sqlite3 ~/.local/share/leapmux/worker/worker.db ".backup $HOME/leapmux-backup/worker.db"
cp ~/.local/share/leapmux/worker/credentials.json ~/leapmux-backup/
```

두 파일을 모두 보호하세요. `credentials.json`이 있으면 이 Worker로 행세할 수 있고, `worker.db`는 암호화되어 있지 않습니다. 저장소와 에이전트의 로그인 정보는 이 백업에 들어 있지 않습니다.

macOS에서는 Worker를 백업할 때 `LeapMux Computer Use.app`을 제외해도 됩니다. Worker는 보조 앱을 시작할 때 LeapMux Desktop에서 보조 앱을 복사합니다. 데이터 디렉터리를 삭제하면 사본도 삭제되지만 [macOS 권한](/docs/workspace/computer-setup/#permissions-for-macos)은 그대로 유지됩니다.

일부 Worker는 이 파일을 다른 디렉터리에 보관합니다.

- **`leapmux up`과 `dev` 모드:** `~/.local/share/leapmux/solo/worker/`와 `~/.local/share/leapmux/dev/worker/`
- **LeapMux가 SSH로 연결하는 컴퓨터:** 그 컴퓨터의 `~/.local/share/leapmux/ssh-worker/hubs/<id>/`

## Hub 복원하기 {#restore-a-hub}

같은 서버나 새 서버에 복원할 수 있습니다. 새 서버라면 먼저 [LeapMux를 설치하고 설정 파일을 작성하세요](/docs/guides/host-a-hub/). 관리자를 만들지 말고, Hub를 시작하지도 마세요.

1. 같은 서버라면 Hub를 중지하고 이전 파일을 다른 곳으로 옮기세요. 이전 데이터베이스에 속한 `hub.db-wal`과 `hub.db-shm`도 함께 옮겨집니다.

   ```bash
   leapmux daemon hub stop
   mkdir -p ~/hub-before-restore
   mv ~/.local/share/leapmux/hub/hub.db* ~/.local/share/leapmux/hub/encryption.key ~/hub-before-restore/
   ```

2. 같은 백업에 있는 두 파일을 데이터 디렉터리에 복사하세요.

   ```bash
   install -d -m 0700 ~/.local/share/leapmux/hub
   install -m 0600 ~/leapmux-backup/hub.db ~/leapmux-backup/encryption.key \
     ~/.local/share/leapmux/hub/
   ```

3. Hub를 시작하세요.

   ```bash
   leapmux daemon hub start --startup=boot
   ```

4. 로그인하세요. Hub의 주소가 이전과 같으면 Worker가 몇 분 안에 자동으로 다시 연결됩니다.

Hub의 백업에는 워크스페이스 제목과 [공유 메모리](/docs/workspace/shared-memory/)가 들어 있지 않습니다. 이 데이터는 Worker에 있습니다. Hub를 복원하면 Worker들이 Hub를 통해 서로의 데이터를 최신 상태로 맞추므로, 사용자가 따로 할 일은 없습니다. 최신 상태로 맞추기 전에 컴퓨터 두 대에서 같은 항목을 변경했다면, 나중에 변경한 내용이 적용됩니다. 백업한 뒤에 만든 워크스페이스는 사라집니다. 그 워크스페이스의 항목은 공유 메모리에 남아 있으며, 그곳에서 옮기거나 삭제할 수 있습니다.

다른 계정의 데이터 디렉터리 전체가 아니라 이 파일들만 복사하세요. `lifecycle/` 디렉터리는 만든 계정의 소유이며, 다른 계정은 사용할 수 없습니다.

- **PostgreSQL 또는 MySQL:** 데이터베이스 도구로 덤프를 불러오고 `encryption.key`를 복원하세요.
- **백업한 뒤에 등록한 Worker:** 복원한 Hub는 이 Worker를 모르므로 `HTTP 401`로 거부합니다. [이전 등록을 제거하고 다시 등록하세요](/docs/troubleshooting/workers-and-network/#http-401-or-http-403).
- **`another Hub is already running`:** 백업한 지 30초가 지나지 않았습니다. 잠시 기다린 다음 Hub를 다시 시작하세요.

Worker를 복원하려면 Worker를 중지하고, 이전 `worker.db*` 파일을 다른 곳으로 옮기고, `credentials.json`과 `worker.db`를 데이터 디렉터리에 복사한 다음 시작하세요. 같은 `credentials.json`을 컴퓨터 두 대에서 사용하면 절대 안 됩니다. 제목과 공유 메모리는 같은 계정의 다른 컴퓨터를 통해 최신 상태로 갱신되므로, 다른 컴퓨터를 한 대 온라인 상태로 두세요. 다른 컴퓨터가 없으면 백업 시점의 상태가 적용됩니다.

## 업그레이드하기 {#upgrade}

{{< callout type="warning" >}}
먼저 Hub와 Worker를 백업하고, 이전 프로그램을 보관하세요. LeapMux가 사전 릴리스 단계인 동안에는, 새 버전이 데이터베이스의 구조를 바꾸면서 기존 데이터를 변환하지 않을 수 있습니다. 그런 경우 이전 프로그램과 백업이 되돌아갈 수 있는 유일한 방법입니다.
{{< /callout >}}

LeapMux는 서로 다른 버전이 함께 작동한다고 보장하지 않습니다. Hub를 먼저 업그레이드하고, 오래 지체하지 말고 모든 Worker를 업그레이드하세요. Hub를 다시 시작해도 에이전트는 중지되지 않습니다. Worker를 다시 시작하면 그 컴퓨터의 에이전트와 셸이 중지됩니다. 에이전트는 그 뒤에 다시 시작되지만, Worker를 다시 시작하면서 끊긴 턴은 이어지지 않습니다.

다음 단계를 Hub의 서버에서 실행하고, 이어서 각 Worker에서 `hub` 대신 `worker`를 넣어 실행하세요.

1. 위에서 설명한 대로 백업하세요.
2. 이전 프로그램의 사본을 보관하세요.

   ```bash
   cp "$(command -v leapmux)" ~/leapmux-old
   ```

3. 이전과 같은 방법으로 새 버전을 설치하세요. 설치 스크립트와 `/usr/local/bin` 디렉터리를 쓴다면 다음과 같습니다.

   ```bash
   curl -fsSL https://leapmux.dev/install.sh \
     | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
   ```

4. 서비스를 다시 시작하세요. LeapMux는 시작하면서 데이터베이스를 업데이트합니다.

   ```bash
   leapmux daemon hub restart
   ```

   계정이 `sudo`를 쓸 수 없다면 대신 다른 계정으로 `sudo reboot`를 실행하세요.

5. Hub라면 버전을 확인하세요. `cli`는 이 컴퓨터의 프로그램이고, `hub`는 실행 중인 Hub입니다.

   ```bash
   leapmux version --hub https://hub.example.com
   ```

그런 다음 열려 있는 브라우저 창을 새로고침하세요. **Workers** 섹션에서 버전이 Hub와 다른 컴퓨터에는 표시가 붙습니다.

### 프로그램의 경로가 바뀐 경우 {#when-the-program-has-a-new-path}

서비스는 프로그램의 전체 경로를 기억합니다. 설치 스크립트나 Homebrew를 쓰면 이 경로가 그대로이므로 다시 시작하기만 하면 됩니다. 새 버전의 압축을 다른 디렉터리에 풀면 경로가 바뀝니다.

`start`, `restart`, `leapmux up`은 저장된 프로그램을 지금 실행한 프로그램과 비교합니다.

- **저장된 프로그램이 더는 없는 경우:** LeapMux가 이 사실을 알리고, 변경된 서비스를 보여 준 다음 확인을 요청합니다. `y`를 입력하세요. 그러면 서비스는 이 명령을 실행할 때 사용한 프로그램을 실행합니다. 로그인이나 부팅 때 자동으로 시작되는 경우에는 이렇게 변경할 수 없으므로, 업그레이드한 직후에 `restart`를 실행하세요.
- **저장된 프로그램이 아직 있는 경우:** 서비스는 그 프로그램을 계속 사용합니다. 그래서 서비스가 시험용 버전으로 바뀌는 일은 없습니다. LeapMux는 두 경로와, 프로그램을 전환하는 명령을 출력합니다.

전환하려면 서비스를 중지하고 새 프로그램으로 `enable`과 `start`를 실행하세요. 예를 들어 새 버전이 `/opt/leapmux-new`에 있다면 다음과 같습니다.

```bash
leapmux daemon hub stop
/opt/leapmux-new/leapmux daemon hub enable
/opt/leapmux-new/leapmux daemon hub start
```

### 다른 컴퓨터 {#other-machines}

- **SSH로 연결한 컴퓨터:** **Workers** 섹션에서 컴퓨터의 메뉴를 여세요. [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/)를 참고하세요.
- **LeapMux Desktop:** 앱의 새 버전을 설치하세요. [LeapMux 설치하기](/docs/getting-started/installation/)를 참고하세요.

## 이전 버전으로 되돌리기 {#go-back-to-the-old-version}

새 버전이 작동하지 않으면 이전 프로그램을 되돌려 놓고 백업을 복원하세요.

1. `leapmux daemon hub stop`으로 서비스를 중지하세요.
2. 이전 프로그램을 되돌려 놓으세요.

   ```bash
   sudo install -m 0755 ~/leapmux-old /usr/local/bin/leapmux
   ```

   Hub의 계정이 아닌 다른 계정으로 실행한다면 사본의 전체 경로를 쓰세요. 예를 들면 `/home/leapmux/leapmux-old`입니다.

3. [백업을 복원](#restore-a-hub)하세요. 새 버전이 이미 변경한 데이터베이스에서는 이전 프로그램이 정상 작동하지 않을 수 있기 때문입니다. 백업한 뒤의 변경 사항은 모두 사라집니다.

이전 버전은 다시 다운로드하지 못할 수 있습니다. 사전 릴리스는 최신 세 개만 제공됩니다.

## 컨테이너 {#containers}

새 버전에는 새 컨테이너가 필요합니다. 컨테이너를 다시 시작해도 이전 이미지가 그대로 사용되며, 앱에서 다시 시작할 때도 마찬가지입니다. 이름은 [컨테이너에서 실행하기](/docs/self-hosting/containers/)에서 쓴 것과 같습니다.

Hub를 백업하세요. Docker는 중지된 컨테이너에서 파일을 복사할 수 있습니다. Worker라면 경로와 이름에 `hub` 대신 `worker`를 쓰세요.

```bash
docker stop leapmux-hub
docker cp leapmux-hub:/home/leapmux/.local/share/leapmux/hub ./hub-backup
docker start leapmux-hub
```

같은 볼륨을 그대로 사용해 업그레이드하세요.

```bash
docker tag {{< container-image >}} leapmux-old
docker pull {{< container-image >}}
docker stop leapmux-hub
docker rm leapmux-hub
```

첫 번째 명령은 이전 이미지를 `leapmux-old`라는 이름으로 보관하므로, 나중에 그 이미지로 되돌아갈 수 있습니다.

그런 다음 같은 옵션으로 Hub의 `docker run` 명령을 다시 실행하세요. Compose를 쓴다면 대신 `docker compose pull`과 `docker compose up -d`를 실행하세요. [자체 이미지](/docs/self-hosting/containers/#add-a-coding-agent)를 쓴다면 `docker pull` 대신 `docker build --pull -t my-leapmux .`를 실행하세요.

복원하려면 두 파일을 새 볼륨에 복사하세요. 여기서는 `leapmux-restored`입니다. 그런 다음 이 볼륨으로 Hub를 시작하세요.

```bash
docker run --rm --user root \
  -v leapmux-restored:/home/leapmux -v "$PWD/hub-backup:/backup:ro" \
  {{< container-image >}} sh -c '
    install -d -o 1000 -g 1000 -m 0700 /home/leapmux/.local/share/leapmux/hub
    install -o 1000 -g 1000 -m 0600 /backup/hub.db /backup/encryption.key \
      /home/leapmux/.local/share/leapmux/hub/'
```

## 서버에서 LeapMux 제거하기 {#remove-leapmux-from-a-server}

{{< callout type="warning" >}}
4단계는 이 인스턴스의 계정, 워크스페이스, 키, 대화를 삭제합니다. 백업이 없으면 되돌릴 수 없습니다.
{{< /callout >}}

1. `Full log:` 뒤에 있는 경로를 적어 두세요. 4단계에서 필요합니다.

   ```bash
   leapmux daemon hub status
   ```

2. LeapMux를 중지하세요.

   ```bash
   leapmux daemon hub stop
   ```

   Worker라면 모든 명령에서 `hub` 대신 `worker`를 쓰세요. 중지한 다음에는 `leapmux daemon worker deregister`로 Hub에서도 제거하세요.

3. 서비스를 제거하세요.

   ```bash
   leapmux daemon hub disable
   ```

   컴퓨터와 함께 시작되는 서비스라면 이 단계에 `sudo`가 필요합니다. 계정에 이 권한이 없다면 먼저 다른 계정으로 `sudo usermod -aG sudo leapmux`를 실행하세요. 이미 로그인한 세션에는 이전 권한이 그대로 남으므로, Hub의 계정으로 다시 로그인하세요.

4. 데이터 디렉터리와 상태 디렉터리를 삭제하세요. 기본 위치는 `~/.local/share/leapmux/<mode>`와 `~/.local/state/leapmux/<mode>`입니다. 다른 데이터 디렉터리를 지정했다면, 1단계에서 적은 경로에서 `logs/`의 상위 디렉터리가 상태 디렉터리입니다.
5. 다른 인스턴스에서 쓰지 않는다면 `~/.config/leapmux`의 설정 파일, `~/.cache/leapmux`의 다운로드 파일, 그리고 프로그램을 삭제하세요: `sudo rm -f /usr/local/bin/leapmux /usr/local/bin/lmx /usr/local/bin/leapmux-computer-use`.

컨테이너라면 `docker rm -f leapmux-hub`를 실행한 다음, `docker volume rm leapmux-hub`로 데이터를 삭제하세요.

## 관련 문서 {#related}

- [암호화와 데이터](/docs/security/encryption-and-data/): 각 파일의 내용과 키를 변경하는 방법
- [서비스와 컨테이너 문제 해결하기](/docs/troubleshooting/services-and-containers/): 업그레이드한 뒤 LeapMux가 시작되지 않는 경우
- [접근 권한 복구하기](/docs/self-hosting/recover/): 아무도 로그인할 수 없는 경우
