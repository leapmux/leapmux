---
title: "SSH로 접속할 수 없는 컴퓨터 추가하기"
description: "방화벽 뒤의 컴퓨터, Windows 컴퓨터, 항상 켜져 있는 서버에서 에이전트를 실행하기 위해, 컴퓨터를 Hub에 등록하고 그곳에서 LeapMux를 시작하는 방법을 설명합니다."
type: docs
weight: 5
source_blob: 33109230b5b24f4e5ce2c64132cc4b5665a398ac
---

사무실의 워크스테이션이나 Windows 컴퓨터처럼 `ssh`로 접속할 수 없는 컴퓨터를 추가하는 방법입니다. 그 컴퓨터에 LeapMux를 설치하면 컴퓨터가 스스로 Hub에 연결합니다. 그 컴퓨터에 포트를 열 필요가 없습니다.

내 컴퓨터가 꺼져 있을 때도 계속 접속할 수 있어야 하는 서버에도 이 방법을 쓰세요. `ssh`로 접속할 수 있는 컴퓨터라면 [SSH로 추가하는 방법](/docs/machines/ssh-hosts/)이 더 간단합니다.

```mermaid
flowchart LR
  You["내 컴퓨터 또는 휴대폰"]
  Hub["Hub"]
  Machine["새 컴퓨터"]

  You -->|"HTTPS"| Hub
  Machine -->|"HTTPS"| Hub
```

양쪽이 모두 Hub에 연결하고, Hub는 둘 사이에서 암호화된 트래픽을 전달합니다. 컴퓨터는 그 컴퓨터를 추가한 LeapMux 계정에 속합니다. 다른 사용자는 물론 관리자도 사용할 수 없으므로, 각자 자신의 컴퓨터를 추가해야 합니다.

## 시작하기 전에 {#before-you-start}

- **새 컴퓨터에서 접속할 수 있는 Hub.** 다음 둘 중 하나입니다.
  - **서버에 있는 Hub:** 그 Hub에 계정이 있어야 합니다. 내 컴퓨터가 꺼져 있는 동안에도 새 컴퓨터를 쓸 수 있습니다. Hub를 구성하는 방법은 [내 서버에서 Hub 운영하기](/docs/guides/host-a-hub/)에 나와 있습니다.
  - **내 컴퓨터에서 Solo 모드로 실행하는 LeapMux:** 먼저 새 컴퓨터에서 접속할 수 있는 [네트워크 주소를 추가](/docs/machines/phone-and-other-devices/)하세요. 내 컴퓨터에서 LeapMux가 실행되는 동안에만 새 컴퓨터를 쓸 수 있습니다.
- **`leapmux` 명령:** 새 컴퓨터에 있어야 합니다. [LeapMux 설치하기](/docs/getting-started/installation/)를 참고하세요. 설치 스크립트는 `leapmux up`을 실행하라고 안내합니다. 그 컴퓨터에서는 실행하지 마세요. 두 번째 LeapMux가 시작되기 때문입니다.
- **코딩 에이전트:** `claude`나 `codex` 같은 에이전트가 새 컴퓨터에 있고, 그곳에서 로그인되어 있어야 합니다.
- **`root`가 아닌 운영체제 계정:** 비밀번호 없이 `sudo`를 쓸 수 없는 계정이어야 합니다. 에이전트는 이 계정이 할 수 있는 모든 일을 할 수 있습니다. 계정을 확인하는 방법은 [에이전트가 접근할 수 있는 범위](/docs/security/trust-model/#what-an-agent-can-reach)에 나와 있습니다.

새 컴퓨터에서 Hub가 응답하는지 확인하세요. 주소는 사용하는 Hub의 주소로 바꾸세요. Windows에서는 `curl` 대신 `curl.exe`를 쓰세요.

```bash
curl -sI https://hub.example.com/
```

## 컴퓨터 추가하기 {#add-the-machine}

{{% steps %}}

### 명령 받기 {#get-the-commands}

LeapMux에서 왼쪽 사이드바의 **Workers** 섹션에 있는 **+**\ 를 클릭하세요. **Register Worker** 대화 상자가 열립니다. **Worker name**에 `gpu-box` 같은 이름을 입력하세요. Windows 컴퓨터이면 **PowerShell**을 선택하세요.

{{< screenshot src="register-worker-dialog" alt="Register Worker 대화 상자. Worker 이름 입력란, POSIX와 PowerShell 중에서 고르는 선택 항목, 컴퓨터를 등록하는 명령, 이 명령이 출력한 코드를 넣는 입력란, Worker를 시작하는 명령이 있습니다." caption="대화 상자에 새 컴퓨터를 추가하는 세 단계가 표시됩니다." >}}

첫 번째 명령에는 시크릿이 들어 있지 않으므로, 어떤 방법으로 새 컴퓨터에 보내도 괜찮습니다.

### 컴퓨터에서 명령 실행하기 {#run-the-command-on-the-machine}

첫 번째 명령을 복사해 새 컴퓨터에서 실행하세요. PowerShell용 명령은 더 깁니다. 다른 셸에서는 다음과 같은 형식입니다.

```bash
leapmux daemon worker register --hub 'https://hub.example.com' --name 'gpu-box'
```

Solo 모드에서는 `--hub` 뒤의 주소를 확인하세요. 주소에 `127.0.0.1`이나 `localhost`가 있으면 `http://192.168.1.20:4327` 같은 내 컴퓨터의 네트워크 주소로 바꾸세요.

명령은 주소와 6자로 된 코드를 출력하고 승인을 기다립니다. Hub에 접속할 수 없으면 최대 5분 동안 다시 시도합니다.

### 코드 승인하기 {#approve-the-code}

대화 상자에 코드를 입력하거나, 로그인되어 있는 브라우저에서 주소를 여세요. 그러면 컴퓨터의 IP 주소와 요청 시각이 표시됩니다. 등록하려는 컴퓨터의 정보와 일치하는지 확인하고 **Approve**를 클릭하세요. 그 전에 LeapMux가 [본인 확인](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)을 요청할 수 있습니다.

{{< callout type="warning" >}}
직접 실행한 명령만 승인하세요. 다른 사람이 보낸 코드는 절대 승인하지 마세요. 승인한 컴퓨터는 내 Worker가 되며, 내 워크스페이스와 내 다른 컴퓨터에 접근할 수 있습니다.
{{< /callout >}}

승인하면 명령이 `Approved by`와 내 사용자 이름을 출력하고, 이어서 `Worker registered.`를 출력합니다. 다른 사용자 이름이 표시되면 이제 그 사람이 Worker의 소유자입니다. 새 컴퓨터에서 `leapmux daemon worker deregister`를 실행하고, Worker를 시작하지 마세요.

코드는 {{< duration registration-code-ttl >}} 동안 유효합니다. Hub가 이메일을 보낼 수 있고 사용자의 이메일 주소가 인증된 상태라면, 새 Worker가 등록될 때마다 이메일로도 알려 줍니다.

### 컴퓨터에서 LeapMux 시작하기 {#start-leapmux-on-the-machine}

새 컴퓨터에서 두 번째 명령을 실행하세요.

```bash
leapmux daemon worker start
```

명령은 두 가지를 묻습니다.

1. **LeapMux를 언제 시작할지:** 제안된 답을 그대로 쓰려면 `Enter`를 누르세요. 그러면 개인용 컴퓨터에서는 로그인할 때 LeapMux가 시작됩니다. 데스크톱이 없는 Linux 서버에서는 컴퓨터가 켜질 때 시작되고, 아무도 로그인하지 않은 동안에도 실행됩니다. 그 밖의 컴퓨터에서도 컴퓨터가 켜질 때 시작되게 하려면 `2`를 입력하세요.
2. **서비스를 설치할지:** `y`를 입력하세요. `Enter`만 누르면 아무것도 바뀌지 않습니다.

Windows에서는 이어서 계정의 비밀번호를 묻습니다. macOS와 Linux에서는 컴퓨터가 켜질 때 LeapMux가 시작되도록 선택한 경우 `sudo`가 비밀번호를 물을 수 있습니다.

{{< callout type="warning" >}}
명령 앞에 `sudo`를 붙이지 마세요. 붙이면 LeapMux와 모든 에이전트가 `root`로 실행됩니다.
{{< /callout >}}

### 온라인 상태인지 확인하기 {#check-that-it-is-online}

이제 LeapMux의 대화 상자에 "gpu-box is online"이 표시됩니다. **Close**를 클릭하세요. **Workers**에서 그 컴퓨터에 초록색 점이 표시됩니다.

### 새 컴퓨터에서 에이전트 열기 {#open-an-agent-there}

새 에이전트를 시작하세요. 런처에서 컴퓨터 이름이 표시된 버튼을 클릭하고 **Worker** 메뉴에서 새 컴퓨터를 선택하세요. 그런 다음 그 컴퓨터의 폴더를 선택하고, 메시지를 입력하고, **Send**를 클릭하세요.

{{% /steps %}}

네트워크 장애가 생기거나 다시 시작된 뒤에도 컴퓨터는 자동으로 다시 연결됩니다.

새 컴퓨터는 [워크스페이스 제목과 공유 메모리](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)를 사용자의 다른 컴퓨터에서 받습니다. **Preferences → Memory**에서 새 컴퓨터가 **Up to date**로 표시될 때까지 다른 컴퓨터를 한 대 이상 온라인 상태로 두세요.

## 명령줄에서 {#from-the-command-line}

대화 상자를 쓰지 않아도 됩니다. 새 컴퓨터에서 위 단계의 두 명령을 실행하고, 첫 번째 명령이 출력하는 주소를 여세요.

그런 다음 내 컴퓨터에서 연결을 확인하고 에이전트를 시작하세요. 폴더는 새 컴퓨터에 있는 저장소로 바꾸세요. 워크스페이스가 두 개 이상이면 `--workspace <title>`을 추가하세요. Solo 모드에서는 첫 번째 명령을 생략하세요.

```bash
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:gpu-box
leapmux agent open --worker name:gpu-box --provider claude --dir /home/dev/my-project \
  --worktree fix-login --message "Find out why the login test fails, and fix it."
```

컴퓨터마다 승인하는 과정 없이 여러 대를 준비하려면 [스크립트로 등록하기](/docs/self-hosting/managing-workers/#register-from-a-script)를 참고하세요.

## 문제가 생기면 {#if-something-goes-wrong}

### 등록에 실패할 때 {#when-registration-fails}

`Ctrl+C`를 누르거나 네트워크 장애가 생겨 첫 번째 명령이 결과를 출력하기 전에 멈췄으면 다시 실행하세요. Hub가 이미 컴퓨터를 등록했으면 LeapMux는 그 등록을 마무리합니다. 그렇지 않으면 새 코드를 표시합니다.

| 메시지 | 원인 | 조치 |
| --- | --- | --- |
| "no machine waits with this code"(대화 상자에 표시) | 코드에 오타가 있거나, 코드가 만료되었습니다. | 코드를 확인하거나 명령을 다시 실행하세요. |
| "A machine at an unknown address asked"(대화 상자에 표시) | Hub가 리버스 프록시 뒤에 있어서 컴퓨터의 주소를 확인하지 못합니다. | 요청 시각이 명령을 실행한 시각과 맞는지 확인하고, 직접 실행한 명령만 승인하세요. [프록시의 헤더 설정](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers)은 관리자가 바로잡을 수 있습니다. |
| "This LeapMux Hub has no owner yet" | Hub에 아직 관리자가 없거나, Solo 모드에서 비밀번호를 아직 설정하지 않았습니다. 관리자를 만들거나 비밀번호를 설정할 때까지 Hub는 메시지에 나온 주소에서만 응답합니다. | 메시지에 나온 방법 중 하나를 따른 다음 명령을 다시 실행하세요. |
| "nobody approved the registration before its code expired" | 코드는 {{< duration registration-code-ttl >}} 동안만 유효합니다. | 명령을 다시 실행하고 새 코드를 승인하세요. |
| "registration key invalid or already consumed" | 등록 키는 스크립트에서만 쓰는 키로, 한 번만 쓸 수 있고 {{< duration registration-key-ttl >}} 동안 유효합니다. | 새 키를 만들고 그 키로 명령을 실행하세요. |
| "a pending registration for Hub … exists" | 이전에 다른 Hub에 등록하려던 시도가 끝나지 않았습니다. | 그 등록을 취소하려면 메시지에 나온 파일을 삭제하고 명령을 다시 실행하세요. 마무리하려면 그 Hub의 주소로 명령을 실행하세요. |
| "this worker is already registered" | 컴퓨터가 이미 등록되어 있습니다. | 그 컴퓨터에서 LeapMux를 시작하거나 [다시 등록하세요](/docs/self-hosting/managing-workers/#move-a-worker-to-another-hub). |
| "this account already has … workers registered" | Hub의 한도에 도달했습니다. | [오래된 컴퓨터를 제거](/docs/machines/workers/#remove-a-machine)하거나 관리자에게 [한도](/docs/self-hosting/configuration/#limits-for-each-user)를 올려 달라고 요청하세요. |

### 컴퓨터가 시작되지 않거나 계속 오프라인일 때 {#when-the-machine-does-not-start-or-stays-offline}

- **Linux에서 시작 명령이 로그인 시 시작 설정을 거부함:** 로그인할 때 시작하려면 활성 상태의 데스크톱 세션이 필요합니다. 명령을 다시 실행하고 `2`를 선택하세요.
- **시작 명령이 "the Worker is unregistered"라고 표시함:** 다른 계정으로 등록했거나 `sudo`로 등록한 경우입니다. [Worker가 등록되어 있지 않을 때](/docs/troubleshooting/workers-and-network/#the-worker-is-unregistered)를 참고하세요.
- **컴퓨터가 계속 오프라인임:** 그 컴퓨터에서 `leapmux daemon worker status`를 실행하고 [오프라인 컴퓨터 점검 방법](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline)을 따르세요.

## 관련 문서 {#related}

- [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/): 각 컴퓨터의 상태를 확인하고, 컴퓨터를 중지하거나 다시 시작하거나 제거합니다.
- [Worker 관리하기](/docs/self-hosting/managing-workers/): 컴퓨터에 있는 파일을 알아보고, 컴퓨터를 다른 Hub로 옮깁니다.
- [서비스로 실행하기](/docs/self-hosting/services/): 컴퓨터에서의 시작 방식, 상태, 로그를 다룹니다.
- [다른 컴퓨터의 서비스에 연결하기](/docs/machines/tunnels/): 이 컴퓨터의 데이터베이스나 개발 서버를 엽니다.
