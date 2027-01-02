---
title: "서비스로 실행하기"
description: "macOS, Linux, Windows에서 LeapMux를 백그라운드로 실행하는 방법입니다. 로그인 또는 부팅 시 시작, 상태와 로그 확인, 설정 변경, 데이터 이동을 다룹니다."
type: docs
weight: 3
source_blob: 2b4cc366d328ac6bdc740b5f65fffc40d9007e1c
---

`leapmux daemon <mode> start`는 LeapMux를 운영체제의 백그라운드 서비스로 설치하고 시작합니다. 그런 다음에는 터미널을 닫아도 LeapMux가 계속 실행됩니다. 이 페이지에서는 이런 서비스를 시작하고, 확인하고, 변경하고, 옮기는 방법을 설명합니다.

명령은 `solo`, `hub`, `worker`, `dev` [모드](/docs/self-hosting/run-modes/)에서 모두 같습니다. 예제에서는 `hub`를 사용합니다. `solo`에서는 `leapmux up`과 `leapmux down`이 `start`와 `stop`의 단축 명령입니다. 컨테이너에서는 이 명령들을 쓰지 마세요. [컨테이너에서 실행하기](/docs/self-hosting/containers/)를 참고하세요.

## LeapMux 시작하기 {#start-leapmux}

{{< callout type="warning" >}}
`leapmux` 앞에 `sudo`를 붙이지 말고, `root`로 작업하지 마세요. 서비스는 서비스를 시작한 계정으로 실행됩니다. `root`로 시작하면 모든 에이전트와 모든 터미널이 컴퓨터의 모든 권한을 갖습니다. `sudo`는 필요한 단계에서 LeapMux가 직접 호출합니다.
{{< /callout >}}

{{< callout type="warning" >}}
부팅 시 시작을 승인하면 Windows는 사용자가 선택한 계정에 ‘서비스로 로그온’(**Log on as a service**) 권한을 부여합니다. 서비스를 제거해도 해당 계정에 이 권한이 남습니다.

다른 사람의 부팅 시 시작 요청을 승인하면 Windows는 설정 과정에서 그 사람의 LeapMux 사본에 모든 관리자 권한을 부여해 실행합니다. 그 사람과 해당 LeapMux 사본을 모두 신뢰할 때만 요청을 승인하세요.
{{< /callout >}}

1. 코드나 Hub를 소유한 계정으로 운영체제에 로그인하세요.
2. Worker라면 먼저 [등록](/docs/machines/outbound-worker/)하세요.
3. 모드를 시작하세요.

   ```bash
   leapmux daemon hub start
   ```

4. LeapMux를 언제 시작할지 선택하세요. 두 가지 방식은 다음 섹션에서 비교합니다. 첫 번째를 선택하려면 `Enter`를 누르고, 두 번째를 선택하려면 `2`를 입력하세요.

   ```text
   When should LeapMux start automatically?

     1. When you log in
        Runs as your account.
        Stops after your last applicable login session ends.

     2. When the computer starts
        Runs as your account even while you are logged out.

   Choose [1]:
   ```

   데스크톱 환경이 없는 Linux 서버에서는 `Enter`를 누르면 `2`가 선택됩니다. 그곳에서는 첫 번째 방식이 작동하지 않기 때문입니다.

5. LeapMux가 설치할 서비스를 계정, 프로그램, 설정 파일, 데이터 디렉터리와 함께 보여 줍니다. 설치하려면 `y`를 입력하세요. `Enter`만 누르면 아무것도 변경되지 않습니다.

이 명령은 LeapMux가 준비될 때까지 기다립니다. 그런 다음 `Hub started.`와 접속할 주소, 그리고 이 인스턴스에 쓰는 명령을 출력합니다.

Worker는 Hub에 연결되기 전에도 준비된 상태가 됩니다. 연결 상태는 `leapmux daemon worker status`가 별도의 줄에 표시합니다.

## 로그인 시 시작과 부팅 시 시작 중에서 선택하기 {#choose-login-or-boot-startup}

| | 로그인 시 시작 | 부팅 시 시작 |
| --- | --- | --- |
| 적합한 경우 | 자신의 컴퓨터 | 서버, 또는 아무도 로그인하지 않은 동안에도 작업하는 컴퓨터 |
| 시작 | 로그인할 때 | 컴퓨터가 시작될 때 |
| 중지 | 마지막 로그인 세션이 끝날 때 | 컴퓨터가 꺼질 때 |
| macOS와 Linux의 `sudo` | 필요 없음 | `start`, `restart`, `enable`, `disable`에 필요 |
| Linux | 그래픽 데스크톱이 필요합니다. SSH 로그인은 해당하지 않습니다. | systemd가 있는 모든 컴퓨터에서 작동합니다. |

질문을 건너뛰려면 명령에 답을 지정하세요.

```bash
leapmux daemon hub start --startup=boot
```

로그인 시 시작을 사용하면, 화면을 잠그거나 원격 데스크톱 연결을 끊어도 LeapMux가 계속 실행됩니다.

Windows에서 로그인 시 시작을 선택하면 LeapMux가 사용자의 로그인 세션에서 실행되고, 해당 세션에서 로그아웃하면 중지됩니다. 비밀번호도 관리자 승인도 필요하지 않습니다. 부팅 시 시작에는 Windows 계정 비밀번호와 관리자 승인이 필요합니다. LeapMux는 비밀번호를 Windows에 전달할 뿐 저장하지 않습니다.

### 서비스에 필요한 권한 {#permissions-for-a-service}

Mac에서는 로그인할 때 Solo 모드를 시작할 프로그램을 하나만 선택하세요. macOS가 LeapMux Desktop을 다시 열고 서비스도 시작하면 두 프로그램이 같은 데이터 디렉터리를 동시에 사용할 수는 없습니다.

macOS에서 `worker`, `solo`, `dev`의 `enable`과 `start` 명령을 실행하면 [전체 디스크 접근 권한(Full Disk Access)을 부여하고 필요에 따라 Computer Use를 켤 수 있습니다](/docs/getting-started/operating-system-permissions/#macos). 로그인 전에는 macOS가 권한 요청 창을 표시할 수 없습니다. 에이전트가 보호된 파일을 사용해야 한다면 부팅 시 시작을 사용하기 전에 **LeapMux Service**에 전체 디스크 접근 권한을 부여하세요. LeapMux가 SSH로 복사한 Worker처럼 앱 번들에 속하지 않은 실행 파일은 업데이트로 경로가 바뀌면 접근 권한을 잃을 수 있습니다.

현재 요청한 권한만 건너뛰려면 명령이 입력을 기다리는 동안 `Enter`를 누르세요. 서비스는 이미 부여된 권한으로 작동합니다. `--yes`를 지정하거나 SSH로 실행하거나 터미널 없이 실행하면 권한 설정 창이 열리지 않습니다. 빠진 권한을 확인하려면 `leapmux daemon worker status`를 실행하세요. 명령에서 `worker` 대신 현재 모드를 지정하세요.

Computer Use를 켜지 않겠다고 답하면 LeapMux가 다시 묻지 않습니다. 켜려면 [로컬에서 명령을 실행하세요](/docs/workspace/computer-setup/#turn-computer-use-on). Windows에서 Computer Use를 쓰려면 로그인 시 시작을 선택하세요. 부팅 시 시작하면 데스크톱을 제어할 수 없습니다. [Windows 권한](/docs/getting-started/operating-system-permissions/#windows)을 참고하세요.

## 자주 쓰는 명령 {#everyday-commands}

| 명령 | 하는 일 |
| --- | --- |
| `leapmux daemon hub status` | LeapMux의 실행 여부, 주소, 마지막으로 실패한 이유를 표시합니다. |
| `leapmux daemon hub logs -f` | 로그를 표시하고, 새 로그를 계속 이어서 표시합니다. |
| `leapmux daemon hub restart` | LeapMux를 중지하고 다시 시작합니다. |
| `leapmux daemon hub stop` | 다음 로그인이나 부팅 때까지 LeapMux를 중지합니다. |
| `leapmux daemon hub start` | 같은 설정으로 지금 다시 시작합니다. |
| `leapmux daemon hub enable` | 서비스를 시작하지 않고 설치하거나 복구합니다. |
| `leapmux daemon hub disable` | 서비스를 제거하고, 저장된 플래그를 지웁니다. 먼저 LeapMux를 중지하세요. |

`solo`, `worker`, `dev`를 중지하거나 다시 시작하면 그 컴퓨터의 모든 에이전트, 셸, 명령이 종료됩니다. 에이전트는 LeapMux가 다음에 시작될 때 다시 시작되지만, 도중에 끊긴 턴은 이어지지 않습니다. `hub`를 중지해도 에이전트는 종료되지 않습니다. 에이전트는 Worker에서 실행되기 때문입니다. 자세한 내용은 [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)에 있습니다.

`systemctl`, `launchctl` 또는 Windows 서비스 도구 대신 이 명령들을 사용하세요. 이 명령들은 LeapMux가 준비되거나 데이터를 저장할 때까지 기다립니다. 모든 플래그의 목록은 [`leapmux daemon` 참조](/docs/reference/commands/daemon/)에 있습니다.

부팅 시 시작을 사용하면, `sudo`를 쓸 수 없는 계정도 `status`, `logs`, `stop`은 실행할 수 있습니다. `start`와 `restart` 대신, 다른 계정으로 컴퓨터를 다시 시작하세요. 예를 들면 `sudo reboot`를 실행합니다.

## 상태와 로그 확인하기 {#check-status-and-logs}

```bash
leapmux daemon hub status
```

첫 줄은 `Hub: Running`이나 `Hub: Failed`처럼 상태를 보여 줍니다. `Full log:`는 이번 실행의 로그 파일을 보여 줍니다. 스크립트에서는 `status --json`과 [종료 코드](/docs/reference/cli-reference/)를 쓸 수 있습니다. LeapMux가 실행 중이면 `0`, 중지되었으면 `8`, 실패했으면 `1`입니다.

```bash
leapmux daemon hub logs -n 200
```

`logs`는 이번 실행의 로그 끝부분을 출력하며, 기본값은 100줄입니다. LeapMux가 실행 중이 아니면 마지막 실행의 로그를 출력합니다. 이전 로그는 `~/.local/state/leapmux/<mode>/logs/`에 실행별로 하나씩 저장됩니다. LeapMux는 이번 실행과 그 이전 10회 실행의 로그를 보관합니다. 실행 한 번마다 최대 12 MiB까지만 보관하므로, 몇 달 동안 실행되는 Hub에서는 가장 오래된 줄이 사라집니다.

## 비정상 종료 후 {#after-a-crash}

LeapMux는 비정상 종료되거나 시작에 실패해도 서비스를 다시 시작하지 않습니다. 서비스는 다음 로그인이나 부팅 때까지, 또는 직접 시작할 때까지 중지된 상태로 남습니다. 예를 들어 컴퓨터가 부팅되는 동안 PostgreSQL 서버가 준비되지 않았다면 Hub는 중지된 상태로 남습니다.

- 다른 사람이 함께 쓰는 Hub라면 모니터링 도구로 [`/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints)를 확인하고, 확인에 실패하면 Hub를 직접 시작하세요.
- 정전이나 비정상 종료 뒤에는 데이터베이스가 최대 30초 동안 이전 Hub를 실행 중으로 간주할 수 있습니다. 그동안 시작하면 `another Hub is already running` 오류로 실패합니다. 컴퓨터가 30초 안에 다시 부팅될 때도 마찬가지입니다. 잠시 기다린 다음 `leapmux daemon hub start`를 실행하세요.

자동으로 다시 시작해야 한다면, 재시작 정책을 설정한 [컨테이너](/docs/self-hosting/containers/)나 별도의 프로세스 관리 도구(supervisor)를 사용하세요. 이런 용도를 위해 `leapmux daemon hub run`은 서비스 없이 LeapMux를 포그라운드에서 실행합니다.

## 서비스의 설정 변경하기 {#change-the-settings-of-a-service}

옵션을 [설정 파일](/docs/self-hosting/configuration/)에 넣고 다시 시작하세요.

```bash
leapmux daemon hub restart
```

서비스에는 자체 설정도 있습니다. LeapMux는 처음 시작할 때 이 설정을 저장합니다.

| 저장된 설정 | 변경 방법 |
| --- | --- |
| `--listen`처럼 `start`나 `restart`에 지정한 플래그 | `leapmux daemon hub restart --listen 127.0.0.1:4400`처럼 플래그를 다시 지정하세요. 다른 플래그는 그대로 유지됩니다. |
| 로그인 시 시작 또는 부팅 시 시작 | `leapmux daemon hub restart --startup=boot` |
| `leapmux` 프로그램의 경로 | 새 경로에 있는 프로그램으로 `stop`, `enable`, `start`를 실행하세요. 업그레이드한 뒤에는 [보통 다시 시작하기만 하면 됩니다](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path). |
| 셸의 `PATH` | `stop`, `disable`, `start`를 실행하세요. 이때 플래그도 지워집니다. |

- 저장된 플래그는 설정 파일보다 우선하며, 다음 부팅 때도 마찬가지입니다. 모든 옵션을 한곳에서 볼 수 있도록 설정 파일을 쓰는 편이 좋습니다.
- `--listen`에 새 값을 지정할 때마다 저장된 목록 전체가 그 값으로 대체됩니다.
- LeapMux는 서비스의 모든 변경 사항을 보여 주고, 적용하기 전에 확인을 요청합니다.

## 서비스에 환경 변수 전달하기 {#give-the-service-environment-variables}

서비스에는 `PATH`를 제외한 셸의 변수가 전달되지 않습니다. 단, `XDG_STATE_HOME`과 `XDG_DATA_HOME`은 설정되어 있으면 함께 전달됩니다. 다음 두 경우에는 다른 변수가 필요하지 않습니다.

- **에이전트의 API 키:** Worker는 로그인 셸을 통해 에이전트를 시작합니다. 따라서 에이전트는 `~/.zshrc`나 `~/.bashrc` 같은 셸 프로필의 변수를 볼 수 있습니다.
- **LeapMux의 옵션:** `LEAPMUX_` 변수 대신 설정 파일을 사용하세요.

네트워크 프록시 같은 다른 변수가 필요하면, 변수 이름마다 문자열 값을 하나씩 지정한 YAML 파일을 만드세요.

```yaml
# /home/alice/.config/leapmux/worker/environment.yaml
HTTPS_PROXY: "http://proxy.example.com:3128"
```

파일의 절대 경로를 한 번 지정하세요. LeapMux가 경로를 저장합니다.

```bash
leapmux daemon worker restart --environment-file /home/alice/.config/leapmux/worker/environment.yaml
```

LeapMux는 시작할 때마다 이 파일을 읽으므로, 나중에 내용을 변경하면 다시 시작하기만 하면 됩니다. 파일에 시크릿이 있다면 자신의 계정만 읽을 수 있게 하세요.

- 경로 없이 `--environment-file=`을 지정하면 서비스에서 파일이 제거됩니다.
- 나중에 파일에 `PATH`를 추가하면 플래그를 다시 지정하세요. 그러지 않으면 저장된 `PATH`가 계속 적용됩니다.
- 이 파일로 계정을 변경할 수는 없습니다. 파일에 `HOME`, `USER`, `LOGNAME`, `UID`, `EUID`, `SUDO_USER`나 이에 해당하는 Windows 변수인 `USERNAME`, `USERPROFILE`, `HOMEDRIVE`, `HOMEPATH`를 넣으면 안 됩니다.

## 스크립트에서 명령 사용하기 {#use-the-commands-in-a-script}

스크립트는 `start`의 질문에 답할 수 없으므로 플래그로 답을 지정하세요.

```bash
leapmux daemon worker start --startup=boot --yes
```

- `--yes`는 서비스 설치에 동의한다는 뜻입니다. `sudo`나 Windows의 부팅 시 시작에 필요한 비밀번호를 제공할 수는 없습니다. 비밀번호는 사람이 입력해야 하며, `ssh -t`를 통해 입력할 수도 있습니다.
- `--timeout`은 명령이 기다리는 시간을 변경합니다. 기본값은 `start`가 1분, `stop`이 3분, `restart`가 4분, `status`가 3초입니다. 이 시간이 지난 뒤에도 LeapMux가 계속 시작하거나 중지하는 중일 수 있습니다. 다시 시도하기 전에 `status`를 실행하세요.
- 종료하는 데 3분이 넘게 걸리면 운영체제가 LeapMux를 강제로 종료합니다.

## 데이터 디렉터리 옮기기 {#move-the-data-directory}

인스턴스는 같은 컴퓨터의 다른 경로로 옮길 수 있습니다. 예를 들어 더 큰 디스크로 옮길 수 있습니다. 다른 컴퓨터로 옮기려면 대신 [백업을 복원](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub)하세요.

1. 서비스를 중지하고 제거하세요.

   ```bash
   leapmux daemon hub stop
   leapmux daemon hub disable
   ```

2. 디렉터리를 옮기세요. 새 상위 디렉터리의 소유자는 자신의 계정이어야 합니다. 데이터를 복사하지 마세요. Worker의 사본이 두 개 있으면 둘이 같은 신원을 사용하게 됩니다. `solo`와 `dev`에서는 `hub/`와 `worker/`가 들어 있는 디렉터리 전체를 옮기세요.

   ```bash
   sudo install -d -m 0700 -o "$USER" /srv/leapmux
   mv ~/.local/share/leapmux/hub /srv/leapmux/hub
   ```

3. 설정 파일에 새 경로를 쓰세요. 여기서는 `~/.config/leapmux/hub/hub.yaml`입니다.

   ```yaml
   data_dir: /srv/leapmux/hub
   ```

4. 서비스를 시작하세요. 저장된 설정은 이전 경로에 속하므로 질문이 다시 나옵니다.

   ```bash
   leapmux daemon hub start
   ```

로그는 함께 옮겨지지 않습니다. Worker라면 저장해 둔 다른 Worker의 키도 옮겨지지 않으므로, 다른 Worker가 각각 다음에 제시하는 키를 신뢰하게 됩니다. 이전 키를 유지하려면, 옮기기 전과 후에 `Full log:` 줄에서 `logs/`의 상위 디렉터리를 적어 두세요. Worker를 중지하고, 이전 디렉터리의 `cross-worker-pins.json` 파일을 새 디렉터리로 복사한 다음 Worker를 다시 시작하세요.

## 여러 인스턴스 실행하기 {#run-several-instances}

인스턴스는 데이터 디렉터리로 구분됩니다. 컴퓨터 한 대에서 Hub 두 개를 실행하려면, Hub마다 `data_dir`과 `listen`을 따로 지정한 설정 파일을 만드세요. 그리고 모든 명령에 같은 `--config`를 지정하세요.

```bash
leapmux daemon hub start --config ~/.config/leapmux/hub/test.yaml
leapmux daemon hub status --config ~/.config/leapmux/hub/test.yaml
```

## 서비스의 이름 {#names-of-the-services}

이 이름은 운영체제의 도구에서 서비스를 찾을 때만 필요합니다. `<id>`는 16자이며, `start`가 `Definition:` 뒤에 전체 이름을 출력합니다.

| 시스템 | 로그인 시 시작 | 부팅 시 시작 |
| --- | --- | --- |
| macOS(launchd) | `~/Library/LaunchAgents/`의 `com.leapmux.<mode>.<id>` | `/Library/LaunchDaemons/`의 같은 이름 |
| Linux(systemd) | `~/.config/systemd/user/`의 `leapmux-<mode>-<id>.service` | `/etc/systemd/system/`의 같은 이름 |
| Windows | 예약된 작업 `leapmux-<mode>-<id>` | Windows 서비스 `leapmux-<mode>-<id>` |

## 문제가 생기면 {#if-something-goes-wrong}

먼저 `leapmux daemon <mode> status`를 실행하세요. 마지막으로 실패한 이유가 표시됩니다. 메시지의 의미는 [서비스와 컨테이너 문제 해결하기](/docs/troubleshooting/services-and-containers/)에서 설명합니다.

## 관련 문서 {#related}

- [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/): 새 버전 설치하기, 데이터 백업하기, LeapMux 제거하기
- [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/): 앱에서 Worker를 중지하거나 다시 시작하기
