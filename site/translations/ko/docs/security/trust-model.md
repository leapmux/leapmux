---
title: "신뢰 모델"
description: "LeapMux Hub가 볼 수 있는 것과 볼 수 없는 것, 암호화가 장악된 Hub로부터 사용자를 보호하지 못하는 이유, 에이전트와 탭과 SSH 컴퓨터가 접근할 수 있는 범위를 설명합니다."
type: docs
weight: 1
source_blob: 167d2a2e39c5feeacebca7fe22a28b039824f5bc
---

이 페이지에서는 Hub가 볼 수 있는 것, 암호화가 막아 주지 못하는 것, 에이전트가 접근할 수 있는 범위를 설명합니다. Hub는 앱과 컴퓨터 사이에 있는 서버입니다. LeapMux 홈페이지에서는 Hub를 릴레이 서버라고 부릅니다.

간단히 요약하면 다음과 같습니다.

- **메시지를 전달하기만 하는 Hub는 작업 내용을 읽을 수 없습니다.** 앱과 Worker(에이전트를 실행하는 프로그램)가 채팅, 터미널, 파일을 종단간 암호화합니다.
- **공격자가 Hub를 장악하면 암호화가 사용자를 보호하지 못합니다.** 사용자가 누구인지는 Hub가 결정합니다. 공격자가 제어하는 Hub는 사용자의 컴퓨터에서 사용자의 권한으로 작업할 수 있습니다.
- **에이전트는 Worker의 계정으로 할 수 있는 모든 일을 할 수 있습니다.** worktree는 파일을 분리할 뿐, 샌드박스가 아닙니다.

따라서 직접 운영하는 Hub를 사용하거나, 컴퓨터를 맡길 수 있을 만큼 운영자를 신뢰하는 Hub를 사용하세요.

```mermaid
flowchart LR
    Frontend["Frontend (브라우저 또는 LeapMux Desktop)"]
    Hub["Hub (계정, 레이아웃, 중계)"]
    Worker["Worker (에이전트, 터미널, 파일)"]

    Frontend <-->|"HTTPS"| Hub
    Hub <-->|"HTTPS와 WebSocket"| Worker
    Frontend -.->|"Hub가 중계하는 종단간 암호화 채널"| Worker
```

점선은 암호화된 채널입니다. 이 채널은 Hub를 거치지만 Hub는 내용을 읽을 수 없습니다. 실선을 지나는 나머지 트래픽은 Hub가 읽을 수 있습니다. 로그인과 workspace의 레이아웃이 그 예입니다.

## Hub가 볼 수 있는 것과 볼 수 없는 것 {#what-the-hub-can-and-cannot-see}

이 표에서 "Hub"는 Hub의 메모리나 로그를 읽을 수 있거나, 데이터베이스를 키 파일과 함께 읽을 수 있는 모든 사람을 뜻합니다.

| Hub가 볼 수 **있는** 것 | Hub가 볼 수 **없는** 것 |
| --- | --- |
| 사용자 이름, 표시 이름, 이메일 주소, 비밀번호의 해시 | 에이전트와 나눈 채팅: 프롬프트, 답변, 도구 호출과 그 결과 |
| 로그인 기록: 시각, IP 주소, 브라우저나 앱 | 터미널에 입력한 내용과 출력 |
| 패스키(공개 부분), 연결된 로그인 제공자, 연결된 앱과 그 권한 | 파일과 diff의 내용 |
| Workspace의 제목 | 탭의 제목, 저장소의 이름·경로·브랜치 |
| 레이아웃: 각 탭의 종류·위치·Worker, tile과 창의 크기 | 브라우저 탭에 열린 페이지 |
| 파일 탭이나 artifact 탭에 표시된 보기 방식(예: diff) | Artifact와 그 제목 |
| Worker: ID, 공개 키, IP 주소, 온라인 상태, 마지막 연결 시각 | Worker의 이름, 호스트 이름, 운영체제 |
| Workspace에 고정된 폴더가 있다는 사실과 그 폴더가 있는 Worker | 그 폴더의 경로 |
| 계정 환경설정, 그리고 현재 활성 상태인 클라이언트 | 토큰 사용량과 비용 |
| 암호화된 각 메시지의 시각과 크기 | 모든 암호화된 메시지의 내용 |

이 중 두 가지는 예상보다 많은 정보를 드러낼 수 있습니다.

- **workspace 제목.** 시크릿이나 기밀 프로젝트의 이름을 제목에 넣지 마세요.
- **컴퓨터 이름.** `leapmux auth login`과 LeapMux Desktop은 로그인에 `user@host` 형식의 레이블을 붙입니다. 명령에서는 `--device-name`으로 다른 레이블을 지정할 수 있습니다.

## 암호화가 막아 주지 못하는 것 {#what-the-encryption-does-not-protect-you-from}

Worker는 누가 채널을 여는지 확인할 수 없습니다. 로그인을 처리하고 사용자가 누구인지 Worker에 알려 주는 쪽은 Hub입니다. 따라서 암호화는 다음을 막아 주지 못합니다.

- **장악된 Hub나 악의적인 Hub.** 이런 Hub는 사용자의 이름으로 Worker에 자체 채널을 연 다음, 파일을 읽고 명령을 실행할 수 있습니다. 또한 변조된 코드를 웹 브라우저로 보낼 수 있습니다.
- **Hub의 관리자.** 관리자는 사용자의 비밀번호를 재설정한 뒤 그 사용자로 로그인하거나, 그 계정의 토큰을 발급할 수 있습니다.
- **로그인 제공자.** GitHub, Google 또는 연결된 다른 제공자에서 사용자의 계정을 제어하는 사람은 누구나 그 사용자로 로그인할 수 있습니다.
- **도난당한 세션이나 자격 증명.** 브라우저의 세션 쿠키나 `leapmux` 명령의 자격 증명 파일을 복사한 사람은 [그 접근 권한을 회수](/docs/security/end-access/)할 때까지 사용자의 권한으로 작업할 수 있습니다.
- **Worker 컴퓨터에 접근할 수 있는 사람.** Worker는 대화와 터미널 출력을 [암호화하지 않은 파일](/docs/security/encryption-and-data/#on-a-worker)에 보관합니다.

LeapMux Desktop과 `leapmux` 명령을 사용하면 이 중 한 가지 위험이 없어집니다. 사용자가 설치한 코드를 실행하므로, Hub가 변조된 코드를 보낼 수 없습니다. 다른 위험은 그대로 남습니다.

### Worker의 키가 증명하는 것 {#what-the-key-of-a-worker-proves}

Worker마다 자체 키가 있습니다. 앱은 처음 연결할 때 그 키를 기억합니다. 나중에 키가 다르면 LeapMux는 연결하지 않고 키를 확인하도록 요청합니다. 확인하는 방법은 [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/)에 나와 있습니다.

키에는 다음과 같은 한계가 있습니다.

- **처음 연결할 때:** LeapMux에는 비교할 이전 키가 없습니다. Hub가 알려 주는 키를 받아들이므로, 장악된 Hub가 잘못된 키를 줄 수 있습니다. 확인하려면 **Preferences → Advanced → Trusted Worker keys** 아래의 SHA-256 값을, 그 컴퓨터에서 실행한 `leapmux daemon worker status`의 `Key SHA-256` 줄과 비교하세요. 컴퓨터의 종류별 명령은 [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/#when-the-key-of-a-machine-changed)에 있습니다.
- **웹 브라우저에서:** 키를 비교하는 코드 자체가 Hub에서 옵니다.
- **Hub가 장악된 경우:** Hub는 다른 키가 없어도 실제 Worker에서 여전히 사용자의 권한으로 작업할 수 있습니다.

## 에이전트가 접근할 수 있는 범위 {#what-an-agent-can-reach}

에이전트는 Worker 컴퓨터에서 실행되는 프로그램입니다. Worker의 운영체제 계정으로 실행됩니다.

- 에이전트는 그 계정의 모든 파일을 읽고 변경할 수 있습니다. 선택한 폴더 밖의 파일도 포함됩니다. 에이전트가 언제 먼저 승인을 요청할지는 [권한](/docs/agents/permissions/) 설정에 따라 달라집니다.
- 에이전트는 그 계정의 자격 증명을 읽을 수 있습니다. SSH 키, Git 토큰, Worker의 키 파일, `leapmux` 명령이 저장한 로그인 정보가 여기에 해당합니다.
- 그 계정이 비밀번호 없이 `sudo`를 사용할 수 있거나 `docker` 그룹에 속해 있으면, 에이전트는 `root`가 될 수 있습니다.
- [Solo 모드](#solo-mode)에서는 에이전트가 로그인 없이 LeapMux의 로컬 소켓에도 연결할 수 있으며, 그러면 관리자가 됩니다.

이를 막을 수 있는 것은 운영체제뿐입니다. Worker를 전용 계정으로 실행하거나, 컨테이너 또는 가상 머신에서 실행하세요.

클라우드 서버의 첫 번째 계정은 비밀번호 없이 `sudo`를 사용할 수 있는 경우가 많습니다. 계정을 확인하려면 그 계정의 셸에서 다음 명령을 실행하세요.

```bash
sudo -k
sudo -n true
```

첫 번째 명령은 이전에 입력한 비밀번호를 `sudo`가 잊게 합니다. 두 번째 명령이 오류를 출력하면 이 계정은 비밀번호 없이 `sudo`를 사용할 수 없습니다. 아무것도 출력하지 않으면 사용할 수 있습니다. 이 경우 Worker에는 다른 계정을 사용하세요.

에이전트 탭이나 터미널 탭에서는 `leapmux` 명령에 로그인이 필요하지 않습니다. Worker는 모든 탭에 쓰는 자격 증명 하나, 즉 위임 토큰을 보유하며, 이런 명령에 그 토큰을 사용합니다. 이 토큰은 Worker 소유자의 권한으로 작업합니다.

- **접근할 수 있는 것:** 소유자의 모든 workspace, 그리고 소유자의 **모든** Worker에 있는 에이전트, 터미널, 파일, 브라우저 탭입니다.
- **할 수 없는 것:** Hub 관리, 계정의 비밀번호나 프로필 변경, Worker 등록이나 등록 해제, 개발자 도구 설정, 그리고 workspace 생성, 이름 변경, 보관, 삭제입니다.
- **무효화되는 시점:** Worker의 마지막 에이전트나 터미널이 닫힐 때, 또는 Worker가 마지막으로 토큰을 갱신한 지 {{< duration access-token >}}이 지났을 때입니다. 이 Worker의 등록을 해제한 뒤에는 토큰으로 다른 Worker에 접근할 수 없고, 아무도 토큰을 갱신할 수 없습니다.

이런 제한은 실수를 막기 위한 것입니다. 악의적인 프로그램은 막지 못합니다. 그런 프로그램은 컴퓨터에 저장된 로그인 정보를 사용할 수 있기 때문입니다. 따라서 에이전트도 실행하는 운영체제 계정에서는 `admin:` 권한으로 `leapmux auth login`을 실행하지 마세요.

두 프로젝트가 서로에게 접근해서는 안 된다면, 프로젝트마다 별도의 LeapMux 계정을 만들고, 별도의 운영체제 계정으로 실행하는 별도의 Worker를 사용하세요.

## Solo 모드 {#solo-mode}

Solo 모드에서는 Hub와 Worker 하나가 사용자의 컴퓨터에서 실행되며, 이름이 `solo`인 계정 하나가 모든 것을 소유합니다.

- **사용자의 운영체제 계정으로 실행되는 프로그램은 로그인할 필요가 없습니다.** 이런 프로그램은 로컬 소켓으로 연결하며, LeapMux는 연결한 프로그램이 같은 계정으로 실행되는지 확인합니다. 이런 프로그램은 모두 LeapMux의 전체 관리자 권한을 갖습니다.
- **주소를 추가하기 전에는 아무도 네트워크로 LeapMux Desktop에 접속할 수 없습니다.** 주소는 **Preferences → Administration → Network Access**에서 추가합니다. `leapmux up`은 `127.0.0.1:4327`에서 연결을 기다리며, 이 주소에는 같은 컴퓨터의 프로그램만 접속할 수 있습니다.
- **웹 브라우저에서는 항상 비밀번호가 필요합니다.** 같은 컴퓨터에서도 마찬가지입니다.

{{< callout type="warning" >}}
`solo` 계정에 비밀번호가 설정되기 전에는, 포트에 접속할 수 있는 사람은 누구나 비밀번호를 정하고 LeapMux를 장악할 수 있습니다. 다른 컴퓨터에서 접속할 수 있는 주소를 추가하기 전에 비밀번호를 설정하세요.
{{< /callout >}}

다른 사람이 먼저 비밀번호를 설정했다면, LeapMux를 실행하는 컴퓨터에서 비밀번호를 바꾸세요. 그러면 모든 브라우저가 로그아웃됩니다. LeapMux Desktop에서는 **Preferences → Account**를 열고 **Change Password**를 클릭하세요. `leapmux up`을 사용한다면 [`leapmux recover reset-password solo`](/docs/self-hosting/recover/#reset-a-password)를 실행하세요.

`hub` 모드와 `dev` 모드에서는 로컬 소켓으로 이런 접근 권한을 얻을 수 없습니다. 이 모드에서는 모든 사람이 로그인해야 합니다.

## SSH로 연결한 컴퓨터 {#machines-over-ssh}

[SSH로 컴퓨터를 추가](/docs/machines/ssh-hosts/)하면, 사용자가 소유한 Worker가 `ssh` 프로그램을 실행하고 다른 컴퓨터에서 LeapMux를 시작합니다. 이 Worker가 게이트웨이입니다. Hub는 `ssh`를 전혀 실행하지 않으며, SSH 컴퓨터 목록, 키, SSH 설정을 절대 받지 않습니다.

LeapMux는 두 가지 신원을 확인하며, 하나가 다른 하나를 대신하지 않습니다.

- **SSH 호스트 키:** 게이트웨이가 올바른 컴퓨터와 통신하고 있음을 증명합니다. OpenSSH가 이 키를 `known_hosts`와 대조합니다. LeapMux는 새 키는 먼저 사용자에게 보여 주고, 변경된 키는 거부합니다. 게이트웨이 계정의 SSH 설정으로 이 확인을 끌 수 있습니다. [호스트 키](/docs/machines/ssh-options/#host-keys)를 참고하세요.
- **Worker의 키:** 앱이 Hub를 통해 올바른 Worker와 통신하고 있음을 증명합니다.

게이트웨이를 사용하면 위험이 한 가지 늘어납니다. 장악된 Hub는 사용자의 권한으로 작업할 수 있으므로, 게이트웨이에 게이트웨이 계정의 SSH 키로 다른 컴퓨터에 연결하도록 요청할 수도 있습니다. LeapMux 자체는 명령을 실행하는 SSH 옵션을 받지 않으며, 사용자가 켜지 않는 한 SSH 에이전트(ssh-agent)를 포워딩하지 않습니다. 하지만 OpenSSH는 여전히 계정의 `~/.ssh/config`를 읽으며, 이 파일은 `ProxyCommand` 등으로 명령을 실행할 수 있습니다.

다른 컴퓨터에 연결하지 않는 Worker에서는 `--ssh-enabled=false`로 게이트웨이를 끄세요. [SSH 연결 제어하기](/docs/self-hosting/managing-workers/#control-ssh-connections)를 참고하세요.

## 직접 작성하지 않은 콘텐츠 {#content-that-you-did-not-write}

- **Git 저장소.** Git은 저장소의 `.git/config` 파일이 지정한 프로그램을 실행할 수 있습니다. LeapMux는 저장소를 읽을 때 파일 시스템 모니터와 외부 diff 프로그램을 끕니다. 필터는 끄지 않으며, 에이전트와 터미널은 이런 보호 없이 Git을 실행합니다. 따라서 신뢰하지 않는 사람에게서 압축 파일로 받은 저장소 폴더는 열지 마세요. 일반적인 `git clone`은 이 파일을 복사하지 않습니다.
- **HTML artifact.** LeapMux는 HTML artifact를 스크립트 없이 표시합니다. **Run Preview**를 클릭하면 스크립트가 격리된 환경에서 실행되며, 네트워크, 파일, LeapMux에 접근할 수 없습니다. 미리 보기에 대한 설명은 [Artifact](/docs/workspace/artifacts/)에 있습니다.
- **웹 페이지.** 브라우저 탭은 Worker 컴퓨터에서 실행되며 그 컴퓨터의 네트워크에 접근합니다. 브라우저 탭에서 로그인하면 사용자가 보내는 내용을 에이전트가 읽을 수 있으며, [비밀번호](/docs/workspace/browser/#sign-in-for-an-agent)도 읽을 수 있습니다.

## 관련 문서 {#related}

- [로그인과 권한 상승](/docs/security/authentication/): 각 자격 증명의 유효 기간과 관리자 점검 목록을 설명합니다.
- [암호화와 데이터](/docs/security/encryption-and-data/): 시크릿별 저장 위치를 설명합니다.
- [암호 기술](/docs/security/cryptography/): 핸드셰이크와 그 한도를 정의한 명세입니다.
