---
title: "서비스와 컨테이너 문제 해결하기"
description: "LeapMux 서비스나 컨테이너가 시작되지 않거나, 재부팅한 뒤 실행되지 않거나, 접속할 수 없는 문제를 해결합니다. 표시된 메시지를 찾아 단계를 따라 하세요."
type: docs
weight: 5
source_blob: bcd27c3ccf72c29341fe37c16e760c29428b1f55
---

백그라운드 서비스나 컨테이너로 실행하는 LeapMux가 시작되지 않거나, 중지되지 않거나, LeapMux에 접속할 수 없을 때 이 페이지를 참고하세요. 컴퓨터에 설치한 앱의 문제는 [LeapMux Desktop 문제 해결하기](/docs/troubleshooting/desktop-app/)를 참고하세요.

## 먼저 이유 확인하기 {#read-the-reason-first}

서비스가 있는 컴퓨터에서, LeapMux를 실행하는 계정으로 다음 명령을 실행하세요. 다른 [모드](/docs/self-hosting/run-modes/)라면 `hub`를 `solo`, `worker`, `dev` 중 하나로 바꾸세요.

```bash
leapmux daemon hub status
```

실패한 경우 첫 번째 줄은 `Hub: Failed`이고, `Reason:`에 메시지가 표시됩니다. 이 메시지를 아래에서 찾으세요. LeapMux를 `--config`나 `--data-dir`로 시작했다면 이 명령에도 같은 옵션을 추가하세요. 옵션이 없으면 명령이 다른 인스턴스를 확인합니다.

컨테이너라면 로그를 읽으세요.

```bash
docker logs <container>
```

## 서비스가 시작되지 않을 때 {#a-service-does-not-start}

### "Startup wait expired" {#startup-wait-expired}

LeapMux가 1분 안에 준비되지 않았습니다. 그래도 시작이 계속 진행 중일 수 있습니다. 예를 들어 큰 데이터베이스를 업데이트하는 중일 수 있습니다.

1. `ready` 또는 실패가 표시될 때까지 `leapmux daemon hub status`를 실행하세요.
2. 컴퓨터가 항상 이렇게 느리다면 다음에는 `leapmux daemon hub start --timeout 5m`으로 더 오래 기다리게 하세요.

### "login startup requires an active desktop session" 또는 "Failed to connect to bus" {#login-startup-requires-an-active-desktop-session-or-failed-to-connect-to-bus}

Linux 컴퓨터에서 로그인 시 시작을 선택했지만, 그 컴퓨터에 이 계정의 그래픽 데스크톱 세션이 없습니다. SSH를 통한 로그인은 해당하지 않습니다. 부팅 시 시작을 사용하세요. 이 방식은 아무도 로그인하지 않은 동안에도 실행됩니다.

```bash
leapmux daemon hub start --startup=boot
```

계정에 데스크톱 세션이 있다면, "Failed to connect to bus"는 `sudo`나 `su`로 연 셸에서 표시됩니다. `ssh` 등으로 그 계정에 직접 로그인한 뒤 명령을 다시 실행하세요.

### "noninteractive setup requires" 또는 "interactive prompts are disabled" {#noninteractive-setup-requires-or-interactive-prompts-are-disabled}

처음 시작할 때는 두 가지 질문이 나옵니다. 스크립트, CI 작업, 코딩 에이전트는 이 질문에 답할 수 없습니다. 명령에 답을 함께 지정하세요.

```bash
leapmux daemon worker start --startup=boot --yes
```

macOS와 Linux에서는 부팅 시 시작에 `sudo`도 필요합니다. 스크립트는 `sudo`가 비밀번호를 묻지 않을 때만 이 방식을 사용할 수 있습니다. Worker를 실행하는 계정에는 비밀번호 없는 `sudo`를 허용하지 마세요. 허용하면 모든 에이전트가 `root`가 될 수 있습니다. `ssh -t`로 명령을 실행하고 비밀번호를 입력하세요.

### "address already in use" {#address-already-in-use}

다른 프로그램이 4327번 포트를 사용하고 있습니다. 이미 실행 중인 LeapMux인 경우가 많습니다.

1. 프로그램을 찾으세요.
   - macOS와 Linux: `sudo lsof -nP -iTCP:4327 -sTCP:LISTEN`
   - Windows: `netstat -ano | findstr 4327`
2. 다른 모드의 LeapMux라면 필요하지 않은 쪽을 중지하세요. 예를 들어 `leapmux down`을 실행합니다. 중지한 LeapMux의 서비스는 다음에 로그인하거나 컴퓨터를 켤 때 다시 시작됩니다. 이를 막으려면 `leapmux daemon solo disable`도 실행하세요.
3. 두 프로그램이 모두 필요하면 [설정 파일](/docs/self-hosting/configuration/)에서 LeapMux에 다른 포트를 지정하세요. 포트 앞의 주소는 그대로 두세요. 주소가 없으면 LeapMux가 모든 네트워크에서 연결을 받습니다.

   ```yaml
   listen:
     - "127.0.0.1:4400"
   ```

4. LeapMux를 다시 시작하세요. 리버스 프록시가 이 Hub를 가리킨다면 프록시의 포트도 바꾸세요.

Docker에서는 `-p 127.0.0.1:4400:4327`처럼 호스트의 포트만 바꾸세요.

### "another Hub is already running" {#another-hub-is-already-running}

데이터베이스는 한 번에 Hub 하나만 허용합니다. 비정상 종료나 정전이 발생한 뒤에는 최대 30초 동안 이전 Hub를 실행 중인 것으로 간주합니다.

1. 30초를 기다린 다음 Hub를 다시 시작하세요.
2. 메시지가 다시 표시되면 다른 Hub가 같은 데이터베이스를 사용하고 있는 것입니다. 그 Hub를 찾아 중지하세요.

### "the data directory is in use by another instance" {#the-data-directory-is-in-use-by-another-instance}

이 파일을 사용하는 LeapMux가 이미 실행 중입니다. 자신의 컴퓨터에서는 Solo 모드의 LeapMux Desktop과 `leapmux up`이 같은 파일을 사용합니다. `leapmux up`을 실행하기 전에 앱을 종료하세요. 반대의 경우는 [LeapMux Desktop 문제 해결하기](/docs/troubleshooting/desktop-app/)에서 설명합니다.

### "the data directory … belongs to …" {#the-data-directory--belongs-to-}

각 데이터 디렉터리는 모드 하나와 운영체제 계정 하나에 속합니다. 이 메시지의 원인은 다음 중 하나입니다.

- **다른 계정을 사용함:** 예를 들어 `sudo`를 통해 `root`로 실행한 경우입니다. 디렉터리를 만든 계정으로 명령을 실행하세요.
- **다른 모드를 사용함:** 예를 들어 `solo`의 디렉터리로 `hub`를 실행한 경우입니다. `--data-dir`로 모드마다 별도의 디렉터리를 지정하세요.
- **디렉터리의 일부만 옮김:** `solo`와 `dev`에서는 `hub/`와 `worker/`를 같은 상위 디렉터리에 함께 두세요.

[디렉터리 전체를 다른 경로로 옮길 수 있습니다](/docs/self-hosting/services/#move-the-data-directory). 다른 계정에서 데이터를 사용하려면 [백업을 복원](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub)하세요.

### "The program of the service … does not exist any more" 또는 "The service runs …, not …" {#the-program-of-the-service--does-not-exist-any-more-or-the-service-runs--not-}

서비스는 프로그램의 전체 경로를 기억하는데, 이번에는 다른 프로그램을 실행했습니다. 대개 업그레이드한 뒤에 나타납니다.

- **저장된 프로그램이 더는 존재하지 않음:** `y`를 입력하세요. 그러면 서비스가 이 명령에 사용한 프로그램을 실행합니다.
- **저장된 프로그램이 아직 존재함:** 서비스는 저장된 프로그램을 계속 사용합니다. 바꾸려면 서비스를 중지하고, LeapMux가 출력하는 명령을 실행한 다음, 서비스를 다시 시작하세요.

[프로그램의 경로가 바뀐 경우](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path)를 참고하세요.

### "boot startup needs sudo" 또는 "is not in the sudoers file" {#boot-startup-needs-sudo-or-is-not-in-the-sudoers-file}

부팅 시 시작을 사용하면 서비스를 설치하고 시작할 때 `sudo`가 필요한데, 이 계정에는 이를 사용할 권한이 없습니다. `sudo` 자체가 "Sorry, user … may not run sudo"를 출력할 수도 있습니다.

- **권한이 없는 계정:** 관리자에게 권한을 추가해 달라고 요청하세요. Debian과 Ubuntu에서는 `sudo usermod -aG sudo alice`가 `alice` 계정에 권한을 추가합니다. 그다음 `alice`로 다시 로그인하세요.
- **일부러 이 권한을 없앤 Hub용 계정:** [내 서버에서 Hub 운영하기](/docs/guides/host-a-hub/)를 따른 경우입니다. 권한을 되돌려주지 마세요. 대신 다른 계정으로 [컴퓨터를 다시 시작](/docs/self-hosting/services/#everyday-commands)하세요.

`sudo leapmux`는 실행하지 마세요. 실행하면 서비스가 `root`로 실행됩니다.

### Windows가 비밀번호를 거부할 때 {#windows-refuses-the-password}

Windows는 서비스에 지정한 비밀번호를 보관합니다. 계정의 비밀번호를 바꾸면 Windows가 더는 LeapMux를 시작할 수 없습니다. 새 비밀번호를 지정하세요.

```powershell
leapmux daemon worker stop
leapmux daemon worker enable
leapmux daemon worker start
```

`enable`이 비밀번호를 묻습니다. Windows가 계정에 로그온 권한을 부여해도 되는지 물으면 승인하세요.

### "The native definition is missing" 또는 "differs from the saved configuration" {#the-native-definition-is-missing-or-differs-from-the-saved-configuration}

다른 프로그램이나 수동 변경 때문에 운영체제에 있는 서비스가 제거되거나 바뀌었습니다. 다음 명령으로 다시 설치하세요.

```bash
leapmux daemon hub stop
leapmux daemon hub enable
leapmux daemon hub start
```

## 재부팅하거나 비정상 종료된 뒤 LeapMux가 실행되지 않을 때 {#leapmux-does-not-run-after-a-reboot-or-a-crash}

1. `leapmux daemon hub status`를 실행하고 다음 줄을 읽으세요.
   - `Startup: Login`은 로그인할 때까지 LeapMux가 기다린다는 뜻입니다. 바꾸려면 `leapmux daemon hub restart --startup=boot`를 실행하세요.
   - `Configured: false`는 설치된 서비스가 없다는 뜻입니다. `leapmux daemon hub start`를 실행하세요.
   - `Hub: Failed`는 시작에 실패했거나 LeapMux가 비정상 종료되었다는 뜻입니다. 이유는 그 아래에 있습니다.
2. 원인을 해결하고 `leapmux daemon hub start`를 실행하세요.

비정상 종료되거나 시작에 실패한 뒤에는 LeapMux가 [스스로 다시 시작되지 않습니다](/docs/self-hosting/services/#after-a-crash).

## LeapMux가 실행 중이라서 명령이 거부될 때 {#a-command-refuses-because-leapmux-runs}

`start`는 LeapMux가 중지되어 있을 때만 작동합니다. 실행 중인 인스턴스를 다시 시작하려면 `leapmux daemon hub restart`를 사용하세요. `disable`과 `leapmux daemon worker deregister`도 인스턴스가 중지되어 있어야 하므로, 먼저 `stop`을 실행하세요.

## "Shutdown could not be confirmed." {#shutdown-could-not-be-confirmed}

LeapMux가 3분 안에 중지되지 않았습니다. 종료가 아직 진행 중일 수 있습니다.

1. `leapmux daemon hub status`를 실행하세요. `Stopped`가 표시되면 LeapMux를 다시 시작하세요.
2. 아직 실행 중이면 `leapmux daemon hub logs`로 로그의 끝부분을 읽고 `stop`을 한 번 더 실행하세요.

## 다른 컴퓨터에서 LeapMux를 열 수 없을 때 {#another-computer-cannot-open-leapmux}

다른 컴퓨터의 브라우저에 "connection refused"가 표시되거나, 응답 없이 기다리기만 합니다.

1. `leapmux daemon <mode> status`에 `Running`이 표시되는지 확인하세요.
2. 주소를 확인하세요. `solo`, 그리고 `listen: 127.0.0.1:4327`로 설정된 모든 Hub는 같은 컴퓨터에서만 응답합니다.
   - `solo`라면 [네트워크 주소를 추가](/docs/machines/phone-and-other-devices/)하세요.
   - 프록시 뒤에 있는 Hub라면 프록시의 HTTPS 주소를 여세요.
3. 컴퓨터의 방화벽이 그 포트를 허용하는지 확인하세요.

## 컨테이너가 바로 종료될 때 {#a-container-stops-immediately}

### "LEAPMUX_MODE must be one of: hub, worker, dev, solo" {#leapmux_mode-must-be-one-of-hub-worker-dev-solo}

컨테이너가 무엇을 실행해야 하는지 알 수 없습니다. `-e LEAPMUX_MODE=hub` 또는 다른 모드를 추가하세요. 전체 명령은 [컨테이너에서 실행하기](/docs/self-hosting/containers/)에 있습니다.

### "The Worker is unregistered" {#the-worker-is-unregistered}

볼륨에 이 Worker의 등록 정보가 없습니다. Worker를 등록하지 않았거나 컨테이너가 다른 볼륨을 사용하는 것입니다. 같은 볼륨으로 [Worker를 등록](/docs/self-hosting/containers/#run-a-worker)하고 컨테이너를 다시 시작하세요.

### "UID … cannot write …" {#uid--cannot-write-}

컨테이너를 실행하는 계정이 메시지에 나온 디렉터리의 소유자와 다릅니다.

- **호스트의 디렉터리:** `--user root`, `LEAPMUX_UID`, `LEAPMUX_GID`로 컨테이너를 시작하고, 소유자의 ID를 지정하세요. [컨테이너의 사용자 정하기](/docs/self-hosting/containers/#choose-the-user-of-the-container)를 참고하세요.
- **전에 다른 UID가 사용한 볼륨:** 그 UID를 다시 사용하거나 새 볼륨으로 시작하세요. LeapMux는 데이터를 만든 UID에 데이터를 묶어 두므로, `chown`으로 소유자를 바꿔도 도움이 되지 않습니다.

호스트의 빈 디렉터리라면 `sudo chown -R 1000:1000 <directory>`를 실행하는 세 번째 방법도 있습니다.

### "unable to setgid to root", "Operation not permitted" 또는 "Read-only file system" {#unable-to-setgid-to-root-operation-not-permitted-or-read-only-file-system}

컨테이너를 시작하는 데 필요한 권한을 플랫폼이 제거했습니다. 각 경우에 필요한 옵션은 [컨테이너의 권한 제한하기](/docs/self-hosting/containers/#restrict-the-container)에 나와 있습니다.

## 컨테이너는 실행되지만 제대로 작동하지 않을 때 {#a-container-runs-but-it-does-not-work}

### 포트가 응답하지 않을 때 {#the-port-does-not-answer}

`solo` 모드는 컨테이너 안에서만 연결을 받습니다. 컨테이너 하나에서 Hub와 Worker를 함께 실행하려면 `LEAPMUX_MODE=dev`를 사용하세요. 모드가 `hub`나 `dev`라면 `docker ps`로 포트가 게시되어 있는지 확인하세요. 예를 들어 `127.0.0.1:4327->4327/tcp`가 표시됩니다. 이 예의 포트는 같은 컴퓨터에서만 응답합니다.

### Launcher에 "No agents available"이 표시될 때 {#the-launcher-shows-no-agents-available}

공식 이미지에는 코딩 에이전트가 들어 있지 않습니다. [에이전트를 추가한 이미지를 빌드하세요](/docs/self-hosting/containers/#add-a-coding-agent).

### 지정한 데이터베이스 대신 Hub가 SQLite를 사용할 때 {#the-hub-uses-sqlite-instead-of-my-database}

`LEAPMUX_HUB_STORAGE_TYPE` 같은 변수는 아무 효과가 없습니다. `storage`의 옵션은 설정 파일 `/home/leapmux/.config/leapmux/hub/hub.yaml`에서 설정하세요.

```yaml
storage:
  type: postgres
  postgres:
    dsn: "postgres://leapmux:<password>@db:5432/leapmux?sslmode=require"
```

### `docker exec`로 LeapMux에 연결할 수 없을 때 {#docker-exec-cannot-reach-leapmux}

컨테이너가 `LEAPMUX_UID`로 사용자를 전환하면 `docker exec`는 `root`로 실행되고, LeapMux가 이를 거부합니다. 명령에 계정을 지정하세요.

```bash
docker exec --user leapmux <container> leapmux daemon worker status
```

### 새 컨테이너에 계정과 workspace가 없을 때 {#the-accounts-and-workspaces-are-gone-in-the-new-container}

새 컨테이너가 다른 볼륨을 사용하거나 볼륨을 사용하지 않습니다. `docker inspect <container>`를 실행하면 `Mounts` 아래에 볼륨이 표시됩니다. 이전 볼륨을 `/home/leapmux`에 마운트해 컨테이너를 다시 시작하세요.

## 관련 문서 {#related}

- [서비스로 실행하기](/docs/self-hosting/services/): 시작 방식, 설정, 로그
- [컴퓨터와 네트워크 문제 해결하기](/docs/troubleshooting/workers-and-network/): 컴퓨터가 오프라인이거나 프록시 때문에 문제가 생기는 경우
- [로그인과 데이터 문제 해결하기](/docs/troubleshooting/auth-and-data/): 백업을 복원한 뒤 Hub가 시작되지 않거나 아무도 로그인할 수 없는 경우
