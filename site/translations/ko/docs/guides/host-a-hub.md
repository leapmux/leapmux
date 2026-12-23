---
title: "내 서버에서 Hub 운영하기"
description: "빈 Linux 서버를 HTTPS를 사용하는 LeapMux Hub로 만들고, 관리자 계정을 안전하게 만든 다음, 코딩 에이전트를 실행할 컴퓨터 두 대를 연결합니다."
type: docs
weight: 7
source_blob: 6673ab5f099024ae760bd70dfcb5f6ddec04c59e
---

이 가이드에서는 빈 Linux 서버를 HTTPS를 사용하는 Hub로 만들고, 컴퓨터 두 대를 연결합니다. Hub는 로그인을 처리하고 메시지를 전달하는 서버입니다. Worker는 각 컴퓨터에서 에이전트를 실행하는 프로그램입니다.

Hub는 여러 사람이 LeapMux를 사용하거나, 어느 기기에서나 내 컴퓨터에 접속하려는 경우에 필요합니다. 컴퓨터를 한 대만 쓰거나 SSH로 접속하는 컴퓨터를 쓴다면 [Hub가 필요하지 않습니다](/docs/getting-started/choose-a-setup/).

## 시작하기 전에 {#before-you-begin}

- **서버:** Debian 12, Ubuntu 24.04 또는 그 이후 버전이 필요합니다. 더 오래된 버전에는 이 가이드에서 쓰는 웹 서버의 패키지가 없습니다. 서버에는 공인 IP 주소와 `sudo`를 사용할 수 있는 계정이 있어야 합니다.
- **Hub에 쓸 도메인 이름:** `hub.example.com` 같은 이름입니다. 이 이름의 DNS 항목이 서버를 가리켜야 합니다. 모든 단계에서 직접 준비한 이름을 사용하세요.
- **80번 포트와 443번 포트:** 방화벽에서 열려 있어야 합니다. 4327번 포트는 닫아 두세요.
- **에이전트를 실행할 컴퓨터 한두 대:** Linux나 macOS를 사용해야 합니다. 코딩 에이전트가 그곳에 설치되어 있고 로그인되어 있어야 합니다.

## 서버 설정하기 {#set-up-the-server}

{{% steps %}}

### Hub용 계정 만들기 {#create-an-account-for-the-hub}

Hub는 `root`가 아닌 별도의 계정으로 실행됩니다.

```bash
sudo adduser leapmux
sudo usermod -aG sudo leapmux
sudo -iu leapmux
```

첫 번째 명령은 새 비밀번호를 묻습니다. 나중에 `sudo`가 이 비밀번호를 물으므로 기억해 두세요. 다른 질문에는 `Enter`를 누르세요. 마지막 명령을 실행하면 `leapmux` 계정으로 바뀝니다. 이후 단계에서 나가라고 안내할 때까지 이 셸을 계속 사용하세요.

### LeapMux와 Caddy 설치하기 {#install-leapmux-and-caddy}

Caddy는 웹 서버입니다. 이후 단계에서 HTTPS를 추가하는 데 사용합니다.

```bash
sudo apt update && sudo apt install -y curl caddy
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
leapmux --version
```

`LEAPMUX_INSTALL_DIR`은 모든 계정이 바로 찾을 수 있는 `/usr/local/bin`에 프로그램을 설치하게 합니다. 이 변수가 없으면 스크립트는 `~/.local/bin`을 사용하며, 새 계정은 다음에 로그인한 뒤에야 그곳의 프로그램을 찾습니다.

스크립트가 안내하더라도 `leapmux up`은 실행하지 마세요. 이 명령은 컴퓨터 한 대에서만 쓰는 LeapMux를 시작하고, Hub가 사용할 포트를 차지합니다.

### 당분간 Hub를 비공개로 유지하기 {#keep-the-hub-private-for-now}

다음 파일이 있으면 서버의 프로그램만 Hub에 접속할 수 있습니다. 파일이 없으면 Hub는 모든 네트워크에서 연결을 받습니다.

```bash
mkdir -p ~/.config/leapmux/hub
cat > ~/.config/leapmux/hub/hub.yaml <<'EOF'
listen:
  - "127.0.0.1:4327"
EOF
```

### 관리자 만들기 {#create-the-administrator}

{{< callout type="warning" >}}
새 Hub를 처음 여는 사람이 그 Hub의 관리자가 됩니다. Hub를 외부에서 접속할 수 있게 하기 전에 계정을 만드세요.
{{< /callout >}}

```bash
leapmux recover create-admin alice
```

`alice` 대신 직접 정한 이름을 사용하고, 8자 이상의 비밀번호를 입력하세요. 이 명령은 `Created administrator "alice"`와 데이터베이스의 경로를 출력합니다. 설정 파일은 수신 주소만 바꾸고 이 명령은 그 주소를 사용하지 않으므로, `--config`는 필요하지 않습니다.

### Hub 시작하기 {#start-the-hub}

```bash
leapmux daemon hub start --startup=boot
```

LeapMux가 설치할 서비스를 보여 줍니다. `y`를 입력하세요. 그런 다음 `sudo`가 비밀번호를 물으면 `leapmux` 계정의 비밀번호를 입력하세요. 명령이 `Hub started.`를 출력합니다. 이제부터 Hub는 서버가 시작될 때 함께 시작됩니다.

### HTTPS 추가하기 {#add-https}

파일의 첫 줄에 Hub의 이름을 쓰세요.

```bash
sudo tee /etc/caddy/Caddyfile <<'EOF'
hub.example.com {
	respond /metrics 404
	reverse_proxy 127.0.0.1:4327 {
		header_up -Forwarded
	}
}
EOF
sudo systemctl reload caddy
```

Caddy는 인증서를 자동으로 발급받습니다. 잠시 기다린 다음 `https://hub.example.com`을 여세요. 로그인 페이지가 표시됩니다.

### Hub 계정의 `sudo` 권한 제거하기 {#remove-the-sudo-right-of-the-hub-account}

이제 인터넷에서 Hub에 접속할 수 있으며, Hub의 계정에는 더 이상 `sudo`가 필요하지 않습니다. `exit`로 `leapmux`의 셸에서 나가세요. 그런 다음 처음에 사용한 계정으로 다음 명령을 실행하세요.

```bash
sudo usermod -rG sudo leapmux
sudo reboot
```

서버를 다시 시작하면 이전 권한이 아직 남아 있는 모든 프로그램이 종료됩니다. 1분 정도 기다린 다음 `https://hub.example.com`을 다시 여세요. 페이지가 표시되면 Hub가 자동으로 시작된다는 뜻입니다.

Hub 계정은 더 이상 서비스를 다시 시작할 수 없습니다. 다른 페이지에서 `leapmux daemon hub restart`를 실행하라고 안내하면, 대신 처음에 사용한 계정으로 `sudo reboot`를 실행하세요.

### Hub에 주소 알려 주기 {#tell-the-hub-its-address}

관리자로 로그인하세요. 왼쪽 위의 **Menu** 버튼을 클릭하고 **Preferences…**\ 를 선택하세요. 그런 다음 **Administration** 아래에서 다음 순서대로 세 가지 설정을 변경하세요.

1. **General**에서 **Public base URL**을 `https://hub.example.com`으로 설정하세요.
2. **General**에서 **Secure cookies**를 켜세요. LeapMux에서 로그아웃됩니다. 다시 로그인하고 **Preferences…**\ 를 다시 여세요.
3. **Network Access**에서 **Trusted reverse proxies**를 찾으세요. **Add → IP Address or Range**를 클릭하고 `127.0.0.1`을 입력하세요. 같은 방법으로 `::1`을 추가하고 **Apply**를 클릭하세요.

이 페이지가 보이지 않으면 **Unlock Administration…**\ 을 클릭하고 비밀번호를 입력하세요.

{{% /steps %}}

## 컴퓨터 연결하기 {#connect-your-machines}

컴퓨터마다 다음 단계를 진행하세요.

{{% steps %}}

### 계정 확인하기 {#check-the-account}

코드가 있고 에이전트에 로그인되어 있는 계정으로 로그인하세요. 에이전트는 이 계정이 할 수 있는 모든 일을 할 수 있으므로 `root`는 절대 사용하지 마세요. 설치하고 시작하려면 `sudo`가 필요하지만, `sudo`가 비밀번호를 반드시 물어야 합니다. 다음과 같이 확인하세요.

```bash
sudo -k
sudo -n true
```

첫 번째 명령은 이전에 입력한 비밀번호를 `sudo`가 잊게 합니다. 두 번째 명령은 비밀번호 없이 `sudo`를 사용해 봅니다. 오류 메시지가 나와야 정상입니다.

아무 메시지도 나오지 않으면 `sudo`에 비밀번호가 필요하지 않다는 뜻이며, 이 컴퓨터의 모든 에이전트가 `root`가 될 수 있습니다. 클라우드 서버의 첫 번째 계정(예: `ubuntu`)이 보통 이렇습니다. 이 계정을 사용하지 마세요. Debian과 Ubuntu에서는 `sudo adduser <name>`과 `sudo usermod -aG sudo <name>`으로 다른 계정을 만들고, `sudo -iu <name>`으로 그 계정으로 바꾸세요. 그 계정에 에이전트가 없으면 설치하고, 에이전트에 로그인한 다음, 저장소를 클론하세요.

### 컴퓨터에 LeapMux 설치하기 {#install-leapmux-on-the-machine}

```bash
curl -fsSL https://leapmux.dev/install.sh \
  | sudo LEAPMUX_INSTALL_DIR=/usr/local/bin sh
```

서버에서 실행한 것과 같은 명령입니다. 계정에서 이미 `~/.local/bin`을 사용하고 있다면 짧은 형식인 `curl -fsSL https://leapmux.dev/install.sh | sh`도 작동합니다.

여기에서도 `leapmux up`은 실행하지 마세요.

### 컴퓨터 등록하기 {#register-the-machine}

LeapMux에서 왼쪽 사이드바의 **Workers** 섹션에 있는 **+**\ 를 클릭하세요. `build-1` 같은 **Worker name**을 입력하세요. 대화 상자의 첫 번째 명령을 복사해 그 컴퓨터에서 실행하세요. 명령은 다음과 같은 형태입니다.

```bash
leapmux daemon worker register --hub 'https://hub.example.com' \
  --registration-key '<key>' --name 'build-1'
```

명령이 `Worker registered.`를 출력합니다. 오류가 발생하면 [등록에 실패할 때](/docs/machines/outbound-worker/#when-registration-fails)를 참고하세요.

### Worker 시작하기 {#start-the-worker}

그 컴퓨터에서 대화 상자의 두 번째 명령을 실행하세요.

```bash
leapmux daemon worker start
```

이 명령은 LeapMux를 언제 시작할지 묻습니다. 아무도 로그인하지 않은 동안에도 Worker가 실행되도록 `2`를 입력하세요. 그런 다음 `y`를 입력하고, `sudo`가 물으면 비밀번호를 입력하세요. 이제 대화 상자에 컴퓨터가 온라인이라고 표시됩니다. 키는 한 번만 사용할 수 있으므로, 대화 상자를 닫고, 다음 컴퓨터를 등록할 때 다시 여세요.

{{% /steps %}}

## 결과 확인하기 {#check-the-result}

내 컴퓨터에서 [`leapmux` 명령을 설치](/docs/getting-started/installation/)하고 다음을 실행하세요.

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:build-1
```

첫 번째 명령은 로그인을 확인할 수 있도록 브라우저를 엽니다. 두 번째 명령은 암호화된 메시지를 Hub를 거쳐 컴퓨터까지 보냈다가 돌려받고, `latency_ms`를 출력합니다. 이제 그 컴퓨터에서 [에이전트를 시작](/docs/agents/start-an-agent/)할 수 있습니다.

## 문제가 생기면 {#if-something-goes-wrong}

- **브라우저에 페이지가 표시되지 않거나 인증서 오류가 나오는 경우:** DNS 항목이 서버를 가리키는지, 80번 포트와 443번 포트가 열려 있는지 확인하세요. Caddy가 인증서를 받지 못한 이유는 `sudo journalctl -u caddy -n 50`으로 확인할 수 있습니다.
- **페이지에 "Create the first administrator account"가 표시되는 경우:** Hub에 관리자가 없습니다. 다른 사람이 먼저 만들기 전에 즉시 계정을 만드세요.
- **Hub가 시작되지 않는 경우:** 서버에서 `sudo -iu leapmux`로 Hub의 계정으로 바꾸세요. `leapmux daemon hub status`를 실행하고, 표시된 메시지를 [서비스와 컨테이너 문제 해결하기](/docs/troubleshooting/services-and-containers/)에서 찾아보세요.
- **Worker가 시작되지 않거나 컴퓨터가 계속 오프라인인 경우:** 그 컴퓨터에서 `leapmux daemon worker status`를 실행하고, [컴퓨터와 네트워크 문제 해결하기](/docs/troubleshooting/workers-and-network/)를 참고하세요.

## 다음 단계 {#next-steps}

- [운영 환경 점검 목록](/docs/self-hosting/production-checklist/): 다른 사람이 Hub를 사용하기 전에 추가할 것을 확인합니다.
- [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/): 첫 백업을 만듭니다.
- [실행 중인 Hub 관리하기](/docs/self-hosting/admin-cli/): 팀원의 계정을 만듭니다.
