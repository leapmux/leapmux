---
title: "SSH로 컴퓨터 추가하기"
description: "ssh로 접속할 수 있는 Linux 또는 Mac 컴퓨터에서 에이전트와 터미널을 실행합니다. LeapMux가 프로그램을 그 컴퓨터에 직접 복사하므로 미리 설치할 것이 없습니다."
type: docs
weight: 3
source_blob: 6a61665159b802cc2b7229b8beb7938cf0502cb6
---

`ssh`로 접속할 수 있는 컴퓨터를 연결하고, 그곳에서 에이전트와 터미널을 실행하는 방법입니다. LeapMux가 프로그램을 그 컴퓨터에 직접 복사하므로, 미리 LeapMux를 설치할 필요가 없습니다.

LeapMux는 내 컴퓨터의 `ssh` 명령, `~/.ssh/config` 파일, SSH 키를 사용합니다. 연결한 컴퓨터의 에이전트, 터미널, 파일, Git 워크트리는 내 컴퓨터에서와 똑같이 작동합니다. 내 컴퓨터가 절전 모드인 동안에도 에이전트는 연결한 컴퓨터에서 계속 실행됩니다.

{{< video-clip src="remote-workers-ssh" alt="Hub에 직접 연결하는 Worker가 이미 사이드바에 있는 상태에서 Connect SSH Host를 여는 과정을 보여 주는 애니메이션. SSH 설정에서 Linux 컴퓨터를 고르고, SHA-256 지문을 확인하고, LeapMux가 그 컴퓨터에 Worker를 업로드하고 시작하는 과정을 지켜본 다음, 터미널을 열어 uname과 git status를 실행합니다." caption="SSH 설정에서 컴퓨터를 고르고, 키를 확인하고, 그 컴퓨터에서 터미널을 엽니다." >}}

## 시작하기 전에 {#before-you-start}

- 내 컴퓨터에서 LeapMux가 Solo 모드의 LeapMux Desktop이나 `leapmux up`으로 실행되고 있어야 합니다. 다른 구성이라면 [ssh를 실행할 컴퓨터 선택하기](#choose-the-machine-that-runs-ssh)를 참고하세요.
- 내 컴퓨터의 터미널에서 `ssh <machine>`이 작동해야 합니다. `~/.ssh/config`에 있는 점프 호스트도 쓸 수 있습니다.
- 연결할 컴퓨터는 Linux(`amd64` 또는 `arm64`)이거나 Apple Silicon 기반 macOS여야 합니다. Windows 컴퓨터나 `ssh`로 접속할 수 없는 컴퓨터라면 [SSH로 접속할 수 없는 컴퓨터 추가하기](/docs/machines/outbound-worker/)를 참고하세요.
- `claude`나 `codex` 같은 코딩 에이전트가 그 컴퓨터에 설치되어 있고, 그곳에서 로그인되어 있어야 합니다.

## 컴퓨터 연결하기 {#connect-the-machine}

{{% steps %}}

### 양식 열기 {#open-the-form}

왼쪽 사이드바의 **Workers** 섹션에서 `>_`(**Connect SSH Host**)를 클릭하세요.

### 컴퓨터 선택하기 {#choose-the-machine}

**From ~/.ssh/config** 아래에서 이름을 클릭하세요. 목록에 없는 컴퓨터이면 **SSH host**에 `gpu-box`, `alice@10.0.0.42`, `alice@10.0.0.42:2222`처럼 직접 입력하세요.

### 연결 테스트하기 {#test-the-connection}

**Test Connection**을 클릭하세요. LeapMux가 컴퓨터의 운영체제와 그곳에서 찾은 코딩 에이전트를 표시합니다.

{{< screenshot src="ssh-host-dialog" alt="Connect SSH Host 대화 상자. SSH 설정에서 가져온 컴퓨터 두 대가 있고, 그중 ml-train이 선택되어 있습니다. 초록색 테스트 결과에는 linux amd64와 감지된 에이전트 agy, claude, codex가 표시됩니다." caption="테스트 결과에 운영체제와 LeapMux가 찾은 에이전트가 표시됩니다." >}}

### 컴퓨터의 키 확인하기 {#check-the-key-of-the-machine}

내 컴퓨터가 그 컴퓨터에 연결한 적이 없으면 **Verify SSH Host Key**가 열립니다. 지문(fingerprint)을 서버 관리자나 클라우드 콘솔에서 받은 지문과 비교하세요. 둘이 같으면 **Trust & Test**를 클릭하세요. 다르면 다른 서버가 대신 응답하는 것일 수 있으므로 **Cancel**을 클릭하세요. LeapMux는 신뢰한 키를 내 컴퓨터의 `known_hosts` 파일에 추가합니다.

### 연결하기 {#connect}

**Save & Connect**를 클릭하세요. LeapMux가 먼저 [본인 확인](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)을 요청할 수 있습니다. 그런 다음 LeapMux가 자신의 프로그램을 그 컴퓨터에 복사하고 시작합니다. **Workers**에 그 컴퓨터가 초록색 점, **SSH** 배지와 함께 나타납니다.

### 새 컴퓨터에서 에이전트 열기 {#open-an-agent-there}

새 에이전트나 터미널을 시작하세요. 런처에서 컴퓨터 이름이 표시된 버튼을 클릭하고 **Worker** 메뉴에서 새 컴퓨터를 선택하세요. 그런 다음 그 컴퓨터의 폴더를 선택하세요.

{{% /steps %}}

**Save**는 컴퓨터를 연결하지 않고 저장만 합니다. 저장한 컴퓨터는 **Workers**에 나타나며, 클릭하면 연결됩니다.

## 비밀번호, 암호 문구, 보안 키 {#passwords-passphrases-and-security-keys}

SSH에 비밀번호, 암호 문구(passphrase), 일회용 코드, 보안 키 터치가 필요하면 LeapMux Desktop이 사용자에게 묻습니다. 이 기능을 쓰려면 내 컴퓨터에 OpenSSH 8.5 이상이 있어야 합니다. 비밀번호나 암호 문구를 LeapMux가 얼마나 오래 보관할지는 직접 선택합니다.

- **Use once:** LeapMux가 즉시 지웁니다.
- 암호 문구는 **Until LeapMux quits**, 비밀번호는 **This session**: LeapMux가 시스템 메모리에 보관합니다. 기본 설정에서는 12시간이 지나거나, 4시간 동안 사용하지 않으면 지웁니다.
- **운영체제의 비밀번호 저장소**(예: macOS 키체인): 삭제할 때까지 보관합니다. 비밀번호를 삭제하려면 컴퓨터의 메뉴에서 **Forget Saved Password**를 선택하세요. 이렇게 해도 저장된 암호 문구는 삭제되지 않습니다. 암호 문구를 삭제하려면 비밀번호 저장소를 열고, `LeapMux SSH Credentials` 항목 중 계정이 `key-v1`으로 시작하는 항목을 제거하세요.

LeapMux는 일회용 코드나 PIN을 저장하는 선택지를 전혀 제공하지 않습니다. 12시간과 4시간이라는 보관 시간을 바꾸거나 LeapMux가 아예 묻지 않게 하려면 [**Preferences → Desktop → Interactive SSH authentication**](/docs/preferences/settings/#choose-how-long-leapmux-keeps-an-ssh-key-unlocked)을 여세요.

`leapmux up`과 `leapmux` 명령에서는 LeapMux가 전혀 묻지 않습니다. 따라서 `ssh-agent` 등을 통해 아무것도 입력하지 않고 쓸 수 있는 키가 필요합니다. `ssh`를 실행하는 컴퓨터에서 다음 명령이 성공해야 합니다.

```bash
ssh -o BatchMode=yes <machine> true
```

LeapMux는 시스템이나 비밀번호 관리자의 SSH 에이전트도 사용합니다. LeapMux가 이런 시크릿을 보호하는 방법은 [신뢰 모델](/docs/security/trust-model/)에서 설명합니다.

## 다시 연결하기 {#reconnect}

절전 모드에서 깨어나거나 네트워크 장애가 끝나면 LeapMux가 자동으로 다시 연결합니다. 실패할 때마다 더 오래 기다리지만, 1분을 크게 넘기지는 않습니다. 바로 시도하려면 컴퓨터 이름 아래의 **Retry Now**나 **Reconnect**를 클릭하세요.

- **Sign-in required:** 자동 연결은 비밀번호를 묻지 않습니다. **Sign In**을 클릭하세요.
- **컴퓨터가 다시 시작된 경우:** LeapMux가 다시 연결하고 그곳에서 자신의 프로그램을 시작합니다. 에이전트는 다시 시작되어 대화를 유지하지만, [재시작으로 끊긴 턴은 이어지지 않습니다](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop). 컴퓨터에 여전히 초록색 점이 있는데 응답하지 않으면 메뉴에서 **Reconnect SSH**를 선택하세요.
- **내 컴퓨터에서 LeapMux가 다시 시작된 경우:** **Reconnect**를 클릭하세요. LeapMux가 시작될 때마다 컴퓨터를 연결하려면 [고급 옵션](/docs/machines/ssh-options/#advanced-options)에서 **Auto-connect when LeapMux starts**를 켜세요.

## 연결 끊기, 중지, 제거 {#disconnect-stop-or-remove}

컴퓨터의 메뉴에서 동작을 선택하세요.

| 동작 | 그 컴퓨터의 에이전트와 터미널 | LeapMux에 표시되는 컴퓨터 |
| --- | --- | --- |
| **Disconnect SSH** | 계속 실행됩니다. | 남아 있지만 오프라인이 됩니다. [**Direct** 전송 방식](/docs/machines/ssh-options/#transport)이면 온라인으로 유지됩니다. |
| **Restart Worker…** | 중지되고, 에이전트는 다시 시작됩니다. | 남아 있습니다. |
| **Stop Worker…** | 중지됩니다. | 남아 있습니다. 사용자가 직접 연결을 선택할 때만 LeapMux가 다시 연결합니다. |
| **Remove SSH Host…** | 중지됩니다. | 사라집니다. |

{{< callout type="warning" >}}
**Remove SSH Host…**\ 는 연결된 컴퓨터의 에이전트와 터미널을 종료합니다. 에이전트와 터미널이 계속 실행되게 두려면 대화 상자에서 **Deregister linked LeapMux Worker**의 선택을 해제하세요. 컴퓨터가 연결되어 있지 않으면 에이전트가 보이지 않는 곳에서 계속 실행됩니다. 이 에이전트를 종료하려면 **Stop remote Worker daemon**을 선택하세요.

이 컴퓨터가 사용자의 유일한 컴퓨터라면, 제거할 때 [워크스페이스 제목과 공유 메모리](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)도 잃게 됩니다.
{{< /callout >}}

## 컴퓨터의 LeapMux 업데이트하기 {#update-leapmux-on-the-machine}

LeapMux가 그 컴퓨터에 더 새로운 버전을 설치할 수 있으면 **Update available**을 표시합니다. 업데이트하면 그 컴퓨터의 에이전트와 셸이 종료되고, 에이전트는 업데이트가 끝난 뒤 다시 시작됩니다.

1. 컴퓨터 이름 아래의 **Update**를 클릭하세요.
2. **Refresh remote LeapMux binary before restarting**을 선택한 상태로 두세요.
3. 버전을 비교하고 **Update & Restart**를 클릭하세요. 작업이 실행 중이면 버튼에 **Stop Work, Update and Restart**라고 표시됩니다.

버튼에 **Downgrade & Restart**라고 표시되면, 지금 컴퓨터에 있는 버전보다 오래된 버전을 설치하게 됩니다. 일부 개발 빌드에서는 LeapMux가 어느 버전이 더 오래되었는지 판단할 수 없습니다. 이때는 대화 상자에 경고가 표시됩니다.

## `ssh`를 실행할 컴퓨터 선택하기 {#choose-the-machine-that-runs-ssh}

웹 브라우저는 `ssh`를 실행할 수 없고, Hub가 실행하는 경우도 없습니다. 대신 Worker가 실행합니다. LeapMux는 이 Worker를 SSH 게이트웨이라고 부릅니다. 게이트웨이에는 SSH 키가 있어야 하며, 원격 컴퓨터를 사용하는 동안 온라인 상태여야 합니다.

| LeapMux 사용 방식 | `ssh`를 실행하는 곳 |
| --- | --- |
| Solo 모드의 LeapMux Desktop 또는 `leapmux up` | 내 컴퓨터입니다. 따로 할 일은 없습니다. |
| 다른 컴퓨터의 Hub에 연결된 LeapMux Desktop | 내 컴퓨터입니다. 먼저 **Connect SSH Host**에서 **Run Local Worker on This Device**를 클릭해야 합니다. |
| 다른 컴퓨터의 Hub에 연결된 웹 브라우저 | 내 SSH 키가 있는 [다른 Worker](/docs/machines/outbound-worker/)입니다. |

여러 Worker가 `ssh`를 실행할 수 있으면 **Connect via Worker**에서 하나를 선택하세요. 그러면 **Workers** 목록에서 각 SSH 컴퓨터 아래에 `via <gateway>`가 표시됩니다.

다른 Worker가 없으면 내 컴퓨터에서 `leapmux` 명령을 사용하세요. `Ctrl+C`를 누를 때까지 컴퓨터가 연결된 상태로 유지됩니다.

```bash
leapmux auth login --hub https://hub.example.com
leapmux ssh bridge <host>
```

## 명령줄에서 {#from-the-command-line}

다음 명령으로도 같은 작업을 할 수 있습니다. LeapMux 밖의 터미널에서 실행하세요. LeapMux의 탭에서는 `leapmux ssh list`와 `leapmux ssh get`만 작동합니다.

```bash
leapmux ssh config list
leapmux ssh test gpu-box
leapmux ssh connect gpu-box --auto-connect
leapmux ssh list
leapmux ssh disconnect gpu-box
```

그 컴퓨터에서 명령 하나를 실행하려면 명령에 `--ssh <host>`를 추가하세요. [다른 컴퓨터에서 명령 실행하기](/docs/cli/remote-commands/)를 참고하세요.

## 문제가 생기면 {#if-something-goes-wrong}

### SSH host key changed(SSH 호스트 키가 바뀜) {#ssh-host-key-changed}

컴퓨터가 이전과 다른 키를 제시합니다. 누군가 서버를 다시 구축했거나, 다른 서버가 대신 응답하는 것입니다. LeapMux는 연결을 거부하며, 이 확인을 건너뛰는 버튼은 없습니다.

1. **Presented** 아래의 지문을 서버 관리자나 클라우드 콘솔에서 받은 지문과 비교하세요.
2. 둘이 같으면, 대화 상자에 나온 `ssh-keygen -R` 명령을 `ssh`를 실행하는 컴퓨터에서 실행하세요.
3. 다시 연결하고 새 키를 확인하세요.

### 키를 신뢰하는 버튼이 비활성화되어 있음 {#the-button-to-trust-the-key-is-disabled}

이 버튼에는 **Trust & Test** 또는 **Trust & Connect**라고 표시됩니다. LeapMux가 점프 호스트의 키를 모르면 버튼이 비활성화됩니다. LeapMux는 마지막 컴퓨터의 키만 추가할 수 있기 때문입니다. `ssh`를 실행하는 컴퓨터의 터미널에서 `ssh <jump-host>`를 한 번 실행하고, 그곳에서 키를 수락하세요.

### 컴퓨터가 프로그램을 실행할 수 없음 {#the-machine-cannot-run-the-program}

일부 컴퓨터는 마운트 옵션 `noexec`으로 홈 디렉터리의 프로그램 실행을 차단합니다. [고급 옵션](/docs/machines/ssh-options/#advanced-options)의 **Remote dir**에서 다른 폴더를 선택하세요. 그 컴퓨터에 `leapmux`를 직접 설치하고, 처음 연결하기 전에 [프로그램을 가져오는 방법](/docs/machines/ssh-options/#binary-source)으로 **Existing**을 선택해도 됩니다.

### Reset SSH Worker registration?(SSH Worker 등록 초기화) {#reset-ssh-worker-registration}

LeapMux가 컴퓨터에 접속했지만, Hub가 더 이상 그 컴퓨터를 인식하지 못합니다. 예를 들어 오래된 백업에서 Hub를 복원한 뒤에 이런 일이 생깁니다.

초기화하면 그 컴퓨터의 에이전트와 셸이 종료되고, 이전 등록이 삭제되고, 컴퓨터가 다시 등록됩니다. 먼저 대화 상자에 올바른 컴퓨터가 표시되는지, 올바른 Hub를 쓰고 있는지 확인하세요. 그런 다음 **Reset Registration**을 클릭하고, 한 번 더 클릭해 확정하세요. 확실하지 않으면 **Cancel**을 클릭하세요.

다른 오류는 [컴퓨터와 네트워크 문제 해결하기](/docs/troubleshooting/workers-and-network/)를 참고하세요.

## 관련 문서 {#related}

- [SSH 옵션과 호스트 키](/docs/machines/ssh-options/): 다른 포트, 키, 폴더를 지정하고, 컴퓨터가 LeapMux에 접속하는 방식을 선택합니다.
- [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/): 컴퓨터의 점과 메뉴가 무엇을 뜻하는지 알아봅니다.
- [다른 컴퓨터의 서비스에 연결하기](/docs/machines/tunnels/): 이 컴퓨터의 데이터베이스나 개발 서버를 엽니다.
- [SSH 명령](/docs/reference/commands/workers-and-events/#leapmux-ssh): `leapmux ssh`의 모든 플래그를 확인합니다.
