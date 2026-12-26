---
title: "컴퓨터와 네트워크 문제 해결하기"
description: "컴퓨터가 오프라인으로 표시되거나, Worker를 등록할 수 없거나, SSH 연결이 실패하거나, Hub가 리버스 프록시 뒤에서 작동하지 않을 때의 해결 방법을 설명합니다."
type: docs
weight: 3
source_blob: 1d51752091f28ba7c8454146abee1de3d23904e3
---

LeapMux가 컴퓨터에 연결하지 못하거나 Hub가 리버스 프록시 뒤에서 작동하지 않을 때 이 페이지를 참고하세요. 각 섹션은 겪고 있는 증상으로 시작합니다.

특정 컴퓨터에서만 할 수 있는 확인이 많으므로, 확인마다 어디에서 해야 하는지 적혀 있습니다. Worker는 에이전트를 실행하는 컴퓨터에 있는 LeapMux 프로그램입니다. Hub는 사용자와 Worker를 연결하는 서버입니다.

## 컴퓨터가 오프라인으로 표시될 때 {#a-machine-shows-offline}

**Workers** 섹션에서 컴퓨터에 빨간색 점이 표시되거나, 런처에서 그 컴퓨터를 선택할 수 없습니다. 그 컴퓨터의 Worker가 Hub에 연결되어 있지 않은 것입니다.

Worker는 적어도 4분에 한 번씩 스스로 다시 연결을 시도합니다. 지금 Worker를 다시 시작하지 마세요. 에이전트가 아직 작업 중일 수 있고, 다시 시작하면 에이전트가 종료됩니다. 다음을 순서대로 확인하세요.

1. **지금 사용 중인 컴퓨터에서:** 문제가 있는 컴퓨터의 이름 아래에 있는 **Refresh Status**를 클릭하세요. 명령줄 도구가 있으면 `leapmux worker list`를 실행하세요. 점이 초록색으로 바뀌거나 `ONLINE` 열이 `true`이면 그 컴퓨터에는 문제가 없습니다.
2. **문제가 있는 컴퓨터 앞에서:** 컴퓨터가 켜져 있고, 절전 모드가 아니며, 네트워크에 연결되어 있는지 확인하세요.
3. **문제가 있는 컴퓨터에서:** `leapmux daemon worker status`를 실행하고 다음 줄을 읽으세요.
   - `Registration: Unregistered`: [Worker가 등록되어 있지 않을 때](#the-worker-is-unregistered)를 참고하세요.
   - `Worker: Stopped` 또는 `Worker: Failed`: `leapmux daemon worker start`를 실행하세요.
   - `Hub:`에 잘못된 주소가 표시됨: 올바른 주소로 [Worker를 다시 등록](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub)하세요.
   - `Connection: Disconnected`: `Last error`를 읽고 다음 단계로 넘어가세요.
4. **문제가 있는 컴퓨터에서:** Hub의 주소에 접속해 보세요. 예를 들어 `curl -sI https://hub.example.com/`을 실행합니다. 응답이 없으면 방화벽, 프록시, 컴퓨터의 DNS가 연결을 막고 있거나 Hub가 실행 중이 아닌 것입니다. 이 컴퓨터에는 Hub의 포트로 나가는 연결만 필요하며, 들어오는 연결은 필요하지 않습니다.
5. **문제가 있는 컴퓨터에서:** `leapmux daemon worker logs -n 100`을 실행하고, 마지막 메시지를 다음 표에서 찾으세요.

| 로그의 메시지 | 원인 | 조치 |
| --- | --- | --- |
| `connection refused`, `no such host` 또는 시간 초과 | 컴퓨터가 Hub에 접속하지 못합니다. | 위의 4단계를 실행하세요. Hub가 `127.0.0.1`에서만 연결을 받는다면 다른 컴퓨터는 Hub의 [프록시 주소](/docs/self-hosting/reverse-proxy/)를 사용해야 합니다. |
| `no such host` 또는 시간 초과(Linux에서 Hub의 주소가 `.local`로 끝나는 경우) | Linux에서 `leapmux` 명령은 `/etc/hosts`와 DNS에서만 이름을 찾습니다. `.local` 이름은 보통 로컬 네트워크의 이름 조회 방식인 mDNS로 제공되는데, 이 명령은 mDNS를 사용하지 않습니다. | 해당 컴퓨터의 `/etc/hosts`에 Hub의 IP 주소와 이름을 추가하세요. 예: `192.168.1.20 nas.local` |
| `x509: certificate …` | 컴퓨터가 Hub의 인증서를 신뢰하지 않습니다. | 공인 인증서를 사용하거나, 자체 인증 기관을 컴퓨터의 시스템에 추가하세요. |
| `HTTP 401` 또는 `HTTP 403` | Hub가 이 Worker를 알지 못하거나 프록시가 Worker를 거부합니다. | [HTTP 401 또는 HTTP 403](#http-401-or-http-403)을 참고하세요. |
| `HTTP 426 Upgrade Required` | 프록시가 WebSocket 연결을 전달하지 않습니다. | `/ws/` 아래의 WebSocket 연결을 전달하게 하세요. [리버스 프록시](/docs/self-hosting/reverse-proxy/#what-the-proxy-must-do)를 참고하세요. |
| `disconnected from hub, reconnecting...`이 매번 같은 시간이 지난 뒤에 반복됨 | 데이터가 오가지 않는 연결을 프록시가 너무 일찍 닫습니다. | 프록시의 제한 시간을 1분 이상으로 설정하세요. |
| `the hub refused this worker's public keys` | Hub에 저장된 이 Worker의 키가 다릅니다. | [Hub가 Worker의 키를 거부할 때](#the-hub-refused-the-keys-of-a-worker)를 참고하세요. |
| `the hub reports that this worker was deleted` | 누군가 이 Worker를 제거했습니다. | [다시 등록하세요](/docs/machines/outbound-worker/). |

4분이 넘도록 로그에 새로운 시도가 나타나지 않으면 `leapmux daemon worker restart`로 Worker를 다시 시작하세요. 이렇게 하면 그 Worker의 에이전트와 셸이 종료되고, 에이전트는 그 뒤에 자동으로 다시 시작됩니다.

다음 두 종류의 컴퓨터는 그 컴퓨터에서 확인하는 방법이 다릅니다.

- **LeapMux가 SSH로 연결하는 컴퓨터:** [컴퓨터가 SSH로 연결되지 않을 때](#a-machine-does-not-connect-over-ssh)로 이동하세요.
- **컨테이너에 있는 Worker:** `leapmux daemon worker logs` 대신 `docker logs <container>`를 실행하세요.

### HTTP 401 또는 HTTP 403 {#http-401-or-http-403}

Worker는 등록 정보를 유지하며 다시 시도합니다. 먼저 무엇이 Worker를 거부하는지 알아내세요.

- **프록시가 거부하는 경우:** 403의 원인은 대개 이것입니다. 프록시가 `/ws/worker`에서 로그인을 요구합니다. Worker는 Hub에 자체 토큰을 보내므로, `/ws/`에서는 프록시의 로그인 요구를 끄세요.
- **Hub가 토큰을 알지 못하는 경우:** 401로 다섯 번 거부되면 로그에 이 내용이 기록됩니다. 원인은 다음 중 하나입니다.
  - Worker가 다른 Hub에 속합니다.
  - 누군가 Worker를 제거한 지 7일이 넘었습니다.
  - Hub의 데이터베이스가 더 오래된 백업에서 복원되었습니다.
  - 관리자가 토큰 페퍼(pepper)를 바꾸거나 `encryption.key`를 교체했습니다. 이 경우 Hub의 모든 Worker가 영향을 받습니다.

Hub가 토큰을 더는 알지 못하면 Worker를 다시 등록하세요.

1. **앱에서:** **Workers** 목록에 컴퓨터가 아직 있으면 컴퓨터의 메뉴에서 **Deregister…**\ 를 선택하세요.
2. **문제가 있는 컴퓨터에서:** `leapmux daemon worker stop`을 실행하세요.
3. **문제가 있는 컴퓨터에서:** 데이터 디렉터리에 있는 `credentials.json`을 삭제하세요. 데이터 디렉터리의 기본 위치는 `~/.local/share/leapmux/worker`입니다.
4. 컴퓨터를 [다시 등록하세요](/docs/machines/outbound-worker/).

`worker.db`는 삭제하지 마세요. 이 파일에는 워크스페이스 제목과 공유 메모리가 들어 있습니다. 1단계에서 LeapMux가 유일한 사본을 제거하는 데 동의하는지 물으면 동의하세요. 컴퓨터를 다시 등록하면 그 컴퓨터에 있는 사본이 복원됩니다.

### Worker가 등록되어 있지 않을 때 {#the-worker-is-unregistered}

`start`나 `run`이 "the Worker is unregistered"를 출력합니다. 명령이 사용하는 데이터 디렉터리에 이 컴퓨터의 등록 정보가 없습니다.

- 컴퓨터를 등록한 적이 없으면 [등록하세요](/docs/machines/outbound-worker/).
- `register`에 `--data-dir`이나 `--config`를 사용했다면 지금도 같은 플래그를 지정하세요.
- 예를 들어 `sudo`를 써서 다른 계정으로 `register`를 실행했다면, 그 계정을 사용하거나 올바른 계정으로 다시 등록하세요.

### Hub가 Worker의 키를 거부할 때 {#the-hub-refused-the-keys-of-a-worker}

Hub는 등록할 때 Worker의 키를 저장합니다. 나중에 Worker의 `credentials.json` 파일에 있는 키가 바뀌면 Hub가 Worker를 거부하고, Worker는 중지됩니다.

- **직접 등록한 Worker:** 같은 Hub에 [다시 등록하세요](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub).
- **LeapMux Desktop, `solo`, `dev`의 Worker:** LeapMux를 다시 시작하세요. LeapMux가 스스로 새 Worker를 등록합니다.

## 컴퓨터가 온라인인데 "Connection interrupted"가 표시될 때 {#a-machine-is-online-but-says-connection-interrupted}

Hub에는 컴퓨터가 보이지만, 지금 사용하는 창과 컴퓨터 사이의 연결이 끊어졌습니다. 절전 모드에서 깨어났거나 네트워크가 바뀐 뒤에 나타납니다. 컴퓨터의 이름 아래에 있는 **Retry Connection**을 클릭하세요. 그래도 해결되지 않으면 페이지를 새로 고치세요. 그동안에도 에이전트는 계속 작업합니다.

## LeapMux에 "Worker public key changed"가 표시될 때 {#leapmux-says-worker-public-key-changed}

컴퓨터가 이전과 다른 키를 제시했습니다. 어떻게 할지 결정할 때까지 LeapMux는 그 컴퓨터에 아무것도 보내지 않습니다. 먼저 **Reject**를 선택하세요. 그다음 그 컴퓨터에서 `leapmux daemon worker status`를 실행하고 [키를 비교하세요](/docs/machines/workers/#when-the-key-of-a-machine-changed).

## Worker를 등록할 수 없을 때 {#i-cannot-register-a-worker}

`leapmux daemon worker register`가 출력한 메시지를 읽으세요. 메시지의 의미는 [등록에 실패할 때](/docs/machines/outbound-worker/#when-registration-fails)에서 설명합니다.

## 컴퓨터가 SSH로 연결되지 않을 때 {#a-machine-does-not-connect-over-ssh}

LeapMux는 여러 컴퓨터 중 한 대에서 `ssh` 명령을 실행합니다. 지금 사용 중인 컴퓨터이거나, 목록에서 `via` 뒤에 표시된 Worker입니다. 그 컴퓨터에서 다음과 같이 확인하세요.

```bash
ssh -o BatchMode=yes <machine> true
```

명령이 오류를 출력하면 LeapMux가 아니라 SSH 설정에 문제가 있는 것입니다. LeapMux Desktop은 비밀번호를 물어볼 수 있으므로, LeapMux Desktop을 쓴다면 비밀번호에 관한 오류는 문제가 되지 않습니다. 명령이 아무것도 출력하지 않으면, LeapMux에서 컴퓨터의 이름 아래에 표시된 텍스트를 다음에서 찾으세요.

- **"Sign-in required":** LeapMux에 비밀번호나 암호 문구(passphrase)가 필요한데, 자동으로 연결을 시도하는 동안에는 전혀 묻지 않습니다. **Sign In**을 클릭하세요.
- **"Permission denied":** 컴퓨터가 키를 거부했거나, LeapMux가 비밀번호를 물어볼 수 없었습니다. 비밀번호는 LeapMux Desktop만 물어봅니다. `leapmux up`이나 다른 Worker를 사용한다면 암호 문구가 없는 키를 사용하거나, 키를 `ssh-agent`에 추가하세요.
- **"SSH host key changed":** [SSH 호스트 키가 바뀐 경우](/docs/machines/ssh-hosts/#ssh-host-key-changed)를 참고하세요.
- **"OpenSSH client ('ssh') was not found on PATH":** `ssh`를 실행하는 컴퓨터에 OpenSSH를 설치하고, 그 컴퓨터에서 LeapMux를 다시 시작하세요.
- **"unsupported remote platform" 또는 "unsupported remote OS":** SSH를 통해서는 Linux(`amd64`, `arm64`)와 Apple Silicon 기반 macOS만 지원합니다. Windows라면 [그 컴퓨터에 LeapMux를 설치하세요](/docs/machines/outbound-worker/).
- **"is mounted noexec" 또는 "is not writable":** [고급 옵션](/docs/machines/ssh-options/#advanced-options)의 **Remote dir**에서 다른 폴더를 선택하세요.
- **"direct transport mode requires a valid http(s) Hub URL":** 컴퓨터가 접속할 수 있는 주소가 LeapMux에 없습니다. **Transport**를 **Auto**로 설정하거나 [주소를 추가하세요](/docs/machines/ssh-options/#direct-in-solo-mode).
- **"identity_file … must reside inside …":** 개인 키를 `~/.ssh`로 옮기거나 SSH 설정에서 `IdentityFile`을 설정하세요.

### LeapMux Desktop이 비밀번호를 묻지 않을 때 {#leapmux-desktop-does-not-ask-for-a-password}

**Preferences → Desktop → Interactive SSH authentication**을 여세요. **Diagnostics** 부분에 LeapMux가 찾은 내용이 표시됩니다.

- **비밀번호를 묻는 기능이 꺼져 있음:** **Enable interactive SSH prompts**를 켜세요. 컴퓨터의 옵션에서 **Require non-interactive SSH only**가 꺼져 있는지도 확인하세요.
- **OpenSSH 버전이 8.5보다 낮음:** OpenSSH를 업데이트하고 **Refresh**를 클릭하세요.
- **"SSH agent: Not detected":** 데스크톱에서 시작한 앱에는 `SSH_AUTH_SOCK`이 보이지 않을 수 있습니다. `~/.ssh/config`에서 `IdentityAgent`를 설정하거나, 로그인 셸의 프로필에서 `SSH_AUTH_SOCK`을 export하세요. 그다음 **Refresh**를 클릭하세요. 1Password, Secretive, Bitwarden의 SSH 에이전트도 마찬가지입니다.
- **Linux에서 비밀번호를 저장하는 선택 항목이 없음:** LeapMux에는 `secret-tool` 프로그램과, 실행 중인 비밀번호 저장소(예: GNOME Keyring)가 필요합니다.

### 저장한 비밀번호를 LeapMux가 다시 물을 때 {#leapmux-asks-again-for-a-saved-password}

LeapMux는 서버 키와 질문이 모두 같을 때만 저장된 비밀번호를 사용합니다. 서버가 비밀번호를 한 번 거부하면 LeapMux는 그 비밀번호를 다시 보내지 않습니다. **Sign In**을 클릭하고 비밀번호를 다시 입력하세요. 이전 비밀번호를 삭제하려면 컴퓨터의 메뉴에서 **Forget Saved Password**를 선택하세요.

### 웹 앱에 SSH를 실행할 수 없다는 메시지가 표시될 때 {#the-web-app-says-that-it-cannot-run-ssh}

브라우저는 `ssh`를 실행할 수 없습니다. [ssh를 실행할 컴퓨터 선택하기](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)에 그런 컴퓨터를 추가하는 세 가지 방법이 나와 있습니다.

### 컴퓨터를 제거한 뒤 원격 에이전트가 종료되었을 때 {#my-remote-agents-stopped-after-i-removed-a-machine}

**Deregister linked LeapMux Worker**를 선택 해제하지 않으면 **Remove SSH Host…**\ 는 에이전트도 종료합니다. 연결만 닫으려면 **Disconnect SSH**를 선택하세요.

## 페이지는 열리지만 터미널이 연결되지 않을 때 {#the-page-loads-but-terminals-do-not-connect}

프록시의 주소에서 앱은 열리지만 터미널이 비어 있고, 다른 창에서 변경한 내용이 나타나지 않습니다. 프록시가 WebSocket 연결을 올바르게 전달하지 않는 것입니다.

서버에서 `leapmux daemon hub logs`로 Hub의 로그를 확인하세요.

- **`websocket upgrade failed`와 `is not authorized for Host`:** 프록시가 `Host` 헤더를 바꾸거나 포트를 제거합니다. 헤더를 바꾸지 않고 전달하세요. nginx가 443이 아닌 포트를 사용한다면 `$host` 대신 `$http_host`를 사용하세요.
- **메시지가 없음:** 프록시가 연결을 전달하지 않습니다. 사용 중인 설정 파일을 [테스트를 거친 파일](/docs/self-hosting/reverse-proxy/)과 비교하세요.

## 프록시를 거치면 계속 다시 로그인해야 할 때 {#i-must-sign-in-again-and-again-behind-a-proxy}

1. 브라우저에 표시된 주소를 확인하세요. **Secure cookies**가 켜져 있거나 **Public base URL**이 같은 호스트의 `https://` 주소이면, `https://` 주소에서만 로그인할 수 있습니다. `http://`에서는 브라우저가 쿠키를 거부합니다.
2. [Hub 설정 세 가지를 지정하는 단계](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies)를 실행하세요. 그 단계의 순서를 지키세요. 그 뒤에는 모든 사용자가 한 번 더 로그인해야 합니다.
3. 며칠 동안 사용하지 않은 뒤에만 로그인이 만료된다면 [세션 유효 기간](/docs/self-hosting/configuration-reference/#hub-settings)을 늘리세요.

## 모든 세션에 프록시의 주소가 표시될 때 {#all-sessions-show-the-address-of-the-proxy}

세션 목록에 모든 사용자의 주소가 하나로 표시되거나, 한 사용자가 비밀번호를 틀리면 다른 사용자까지 차단됩니다. Hub가 아직 프록시를 신뢰하지 않는 것입니다.

1. **Preferences → Administration → Network Access → Trusted reverse proxies**에서 프록시의 주소를 추가하세요. 컨테이너에 있는 Hub라면 [Docker 네트워크의 게이트웨이](/docs/self-hosting/reverse-proxy/#other-setups)입니다. **Secure cookies**가 꺼져 있고 **Public base URL**이 `https://` 주소가 아니면, 이렇게 변경한 뒤 이 프록시를 통해 LeapMux를 쓰는 모든 사용자가 다시 로그인해야 합니다.
2. 아무것도 달라지지 않으면 프록시가 어떤 헤더를 보내는지 확인하세요. Hub는 같은 페이지의 **Header of the trusted proxies**에서 `Forwarded`를 선택하지 않는 한 `X-Forwarded-For`를 읽습니다. 프록시가 다른 쪽 헤더만 보내면 Hub는 어떤 사용자의 주소도 알 수 없습니다.

## 관련 문서 {#related}

- [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/): 각 상태와 버튼의 의미
- [서비스와 컨테이너 문제 해결하기](/docs/troubleshooting/services-and-containers/): 시작되지 않는 Hub나 Worker
- [로그인과 데이터 문제 해결하기](/docs/troubleshooting/auth-and-data/): 계정, 패스키, 데이터베이스
