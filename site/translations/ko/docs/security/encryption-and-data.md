---
title: "암호화와 데이터"
description: "LeapMux가 Hub, Worker, 브라우저에 저장하는 데이터, 그중 암호화하는 것, 키 파일을 보호하는 방법, 키를 교체하는 방법을 설명합니다."
type: docs
weight: 4
source_blob: 7fc4881b03a9e63333c25204230eb345c296287b
---

이 페이지에서는 LeapMux가 디스크에 저장하는 데이터의 목록과 각 데이터를 보호하는 방법, 그리고 Hub의 키를 바꾸는 방법을 설명합니다. Hub를 거쳐 전송되는 데이터에 대해서는 [신뢰 모델](/docs/security/trust-model/)을 참고하세요.

## 데이터가 저장되는 위치 {#where-data-is-stored}

### Hub {#on-the-hub}

Hub는 데이터를 데이터베이스 하나에 저장합니다. 기본적으로 데이터 디렉터리에 있는 `hub.db` 파일입니다. Hub는 데이터의 일부를 암호화합니다. 키는 별도의 파일인 `encryption.key`에 있습니다. 따라서 암호화는 누군가 데이터베이스만 복사했을 때 도움이 됩니다. 데이터 디렉터리 전체를 복사했을 때는 도움이 되지 않습니다.

**`encryption.key`로 암호화하는 데이터:**

- 비밀번호 해시, 패스키의 공개 키, 계정 환경설정
- 각 세션의 IP 주소와 브라우저
- 레이아웃 변경 내역
- 로그인 제공자와 그 클라이언트 시크릿, 등록된 앱
- 앱 자격 증명의 이름과 권한
- Hub의 모든 설정

Hub는 비밀번호를 Argon2id로 해시한 다음 그 해시를 암호화합니다.

**사용자의 컴퓨터가 암호화하는 데이터:** Hub는 `encryption.key`가 있어도 이 데이터를 열 수 없습니다. Hub는 {{< duration account-store-retention >}}이 지나면 이 데이터를 삭제합니다. 단, [한 가지 예외](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)가 있습니다.

- 워크스페이스 제목이나 [공유 메모리](/docs/workspace/shared-memory/)의 각 변경 사항. 사용자의 모든 컴퓨터가 받을 때까지 저장합니다.
- 전체 사본을 기다리는 컴퓨터에 보낼 사본. 모든 제목과 모든 항목, 그리고 이전 버전이 들어 있습니다.

이 암호화의 한계는 [LeapMux가 워크스페이스 제목을 보호하는 방법](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)에서 설명합니다.

**다이제스트로만 저장하는 데이터:** 아무도 원래의 시크릿을 알아낼 수 없습니다. 다이제스트는 `encryption.key`의 페퍼(pepper)를 사용한 HMAC-SHA256입니다.

- 세션 시크릿, 앱 자격 증명, 위임 토큰, 인가 코드
- Worker 자격 증명과 등록 키
- Confidential 앱의 시크릿

**암호화하지 않는 데이터:** Hub가 검색하거나 정렬하거나 확인하는 값이기 때문입니다.

- 사용자 이름, 표시 이름, 이메일 주소, 연결된 제공자의 계정 식별 정보
- ID, 시각, 카운터, Worker의 공개 키
- 현재 레이아웃: 각 탭의 종류·Worker·위치, 파일 탭과 아티팩트 탭의 보기 방식, 타일과 창의 크기
- 각 제목의 ID와 버전 번호, 그리고 공유 메모리에 있는 각 객체의 ID와 버전 번호. 삭제한 뒤에도 기간 제한 없이 남습니다.

기기 코드, 새 Worker의 코드, 완료되지 않은 로그인은 시스템 메모리에만 있으며, Hub를 다시 시작하면 사라집니다.

한 번만 쓸 수 있는 시크릿 두 가지는 페퍼 없이 다이제스트(SHA-256)로 저장합니다. 계정 복구 링크와, Worker가 이미 사용한 등록 키입니다. 둘 다 긴 무작위 값입니다.

### Worker {#on-a-worker}

| 데이터 | 파일 | 보호 |
| --- | --- | --- |
| 대화, 사이드 채팅(선택한 텍스트와 각 답변이 나오기까지의 단계 포함), 터미널 출력, 아티팩트, 워크트리 기록, 사용량, SSH 컴퓨터 목록, **모든** 워크스페이스의 제목, 공유 메모리 전체 | 데이터 디렉터리의 `worker.db` | 암호화하지 않습니다. Worker의 계정만 파일을 읽을 수 있습니다(모드 `0600`). |
| Worker의 키와 Hub 자격 증명 | 데이터 디렉터리의 `credentials.json` | 암호화하지 않으며, 모드는 `0600`입니다. 비밀번호처럼 다루세요. |
| 위와 같은 시크릿(등록이 완료되지 않은 동안) | 상태 디렉터리의 `pending-registration.json` | 암호화하지 않으며, 모드는 `0600`입니다. 등록이 완료되거나 Hub가 등록을 거부하면 LeapMux가 파일을 삭제합니다. |

Worker는 마지막 질문 후 30일이 지나면 [사이드 채팅](/docs/agents/side-chats/#find-a-side-chat-again)을 삭제합니다.

대화, 사이드 채팅, 터미널 출력에는 소스 코드와 비밀번호가 들어 있을 수 있습니다. 모든 Worker에서 운영체제의 디스크 암호화를 켜세요. [메모리와 제목이 저장되는 위치](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)에서 설명하듯이, 모든 Worker에는 계정 전체의 제목과 공유 메모리도 저장됩니다.

LeapMux가 SSH로 연결해 Worker를 시작한 컴퓨터는 같은 파일을 `~/.local/share/leapmux/ssh-worker/` 아래에 저장합니다. SSH 컴퓨터 목록에는 주소, 옵션, 키 파일의 경로가 있습니다. 이 목록에는 개인 키, 암호 문구(passphrase), 비밀번호가 전혀 저장되지 않습니다.

### 사용자의 컴퓨터 {#on-your-computer}

| 데이터 | 위치 | 보호 |
| --- | --- | --- |
| `leapmux` 명령의 로그인 정보 | [명령의 상태 디렉터리](/docs/reference/cli-reference/)에 Hub마다 파일 하나 | 암호화하지 않으며, 모드는 `0600`입니다. 비밀번호처럼 다루세요. |
| LeapMux Desktop에 저장하도록 선택한 SSH 비밀번호와 암호 문구 | 운영체제의 비밀번호 저장소: macOS 키체인(Keychain), Windows 자격 증명 관리자(Credential Manager), Linux의 Secret Service | 운영체제가 보호합니다. 이런 저장소가 없으면 LeapMux는 아무것도 저장하지 않습니다. |
| `leapmux` 명령이 Hub 없이 사용하는 SSH 컴퓨터 | [명령의 설정 디렉터리](/docs/reference/cli-reference/)에 있는 `ssh-hosts.json` | 암호화하지 않으며, 모드는 `0600`입니다. 키와 비밀번호는 들어 있지 않습니다. |
| LeapMux Desktop의 설정과, 저장된 SSH 비밀번호의 색인 | 모드가 `0600`인 JSON 파일 두 개 | 암호화하지 않습니다. 비밀번호와 SSH 프롬프트의 텍스트는 들어 있지 않습니다. |
| [LeapMux Desktop의 로그 파일](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) | [상태 폴더](/docs/reference/cli-reference/#files-and-directories)의 `desktop/logs` 폴더 | 암호화하지 않으며, 모드는 `0600`입니다. LeapMux는 비밀번호, 토큰, 채팅의 텍스트를 여기에 기록하지 않습니다. |

### 브라우저 {#in-the-browser}

웹 브라우저와 LeapMux Desktop은 앱이 빠르게 열리도록 데이터를 보관합니다. 이 데이터는 암호화되지 않습니다. 데이터는 계정마다 따로 보관됩니다.

| 데이터 | 사용하지 않을 때 남아 있는 기간 |
| --- | --- |
| 이미 본 메시지와 코드 | 7일, 또는 세션이 끝나거나 다른 계정으로 로그인할 때까지 |
| 보내지 않은 메시지 | 7일 |
| 탭과 워크스페이스의 제목, 워크스페이스의 저장소, 닫은 탭, 새 탭의 초안, Worker 이름, 열었던 폴더, 사용량 수치 | 30일 |
| Worker의 키와 이 브라우저의 설정 | 1년 |

세션이 끝나거나 다른 계정으로 로그인하면 LeapMux는 이미 본 메시지와 코드를 삭제합니다. 그 밖의 항목은 기간이 지날 때까지 남아 있습니다. LeapMux는 열려 있는 동안에만 데이터를 삭제할 수 있습니다. 따라서 LeapMux를 다시 열지 않는 브라우저에는 모든 데이터가 더 오래 남아 있습니다.

### 로그아웃할 때 데이터 삭제하기 {#delete-the-data-when-you-log-out}

**Log Out…**\ 을 선택하면 LeapMux가 남아 있는 데이터를 어떻게 할지 묻습니다. 공용 컴퓨터에서 자리를 뜨기 전에 **Also delete this data from this browser**를 켜세요. LeapMux Desktop에서는 이 체크박스의 이름이 **Also delete this data from this app**입니다.

- **삭제되는 것:** 표에서 마지막 행을 제외한 내 계정의 모든 항목입니다. 삭제한 뒤에는 보내지 않은 메시지를 되살릴 수 없습니다.
- **남는 것:** Worker의 키는 다음 연결을 보호하므로 남고, 이 브라우저의 설정도 남습니다. 체크아웃을 고정하거나 고정을 해제한 내용 중 Hub가 아직 확인하지 않은 것도 남습니다. 다른 계정과 다른 Hub의 데이터는 바뀌지 않습니다.
- **웹 브라우저의 다른 탭:** 이 브라우저에서 같은 계정으로 열려 있는 다른 탭도 모두 로그아웃되고, 그 탭의 데이터도 삭제됩니다.
- **삭제에 실패하는 경우:** 그래도 LeapMux는 로그아웃을 진행하며, 데이터가 아직 남아 있다는 메시지를 표시합니다.

**Don't ask again**을 켜면, 이후 이 기기에서 로그아웃할 때마다 LeapMux가 지금 선택한 대로 처리합니다. 이 선택을 바꾸려면 **Preferences → Advanced → When you log out**을 여세요.

LeapMux는 사용자가 직접 로그아웃할 때만 묻습니다. 세션이 만료되거나 다른 기기에서 세션을 종료하면 이미 본 메시지와 코드만 삭제됩니다.

설정과 Worker의 키까지 삭제하려면 브라우저에서 Hub의 사이트 데이터를 지우세요. LeapMux Desktop의 경우 창 데이터가 있는 폴더를 삭제하세요. 폴더 목록은 [제거](/docs/getting-started/installation/#remove)에 있습니다.

## Hub의 키 파일 {#the-key-file-of-the-hub}

`encryption.key`는 두 종류의 시크릿이 있는 텍스트 파일입니다.

- **암호화 키:** 키마다 버전 번호가 있습니다. Hub는 가장 높은 버전으로 새 데이터를 암호화합니다. 이전 버전은 이전 데이터를 읽기 위해 보관합니다.
- **페퍼:** 모든 자격 증명 다이제스트에 쓰는 시크릿 하나입니다.

```text
1:<key 1, in Base64>
2:<key 2, in Base64>
# HMAC pepper for Hub credential digests (regenerate via: leapmux recover encryption-key rotate-pepper)
pepper:<pepper, in Base64>
```

Hub는 처음 시작할 때 데이터 디렉터리에 모드 `0600`으로 이 파일을 만듭니다. Solo 모드와 dev 모드에서는 데이터 디렉터리 안의 `hub/` 디렉터리에 만듭니다. 파일을 다른 곳에 저장하려면 설정 파일에서 `encryption_key_path`를 지정하세요. 환경 변수 `LEAPMUX_HUB_ENCRYPTION_KEY_PATH`와, `leapmux daemon hub`의 플래그 `--encryption-key-path`도 같은 역할을 합니다. 되도록 설정 파일을 사용하세요. [복구 명령](/docs/self-hosting/recover/)은 설정 파일을 읽지만, 이런 플래그는 없기 때문입니다.

{{< callout type="warning" >}}
`encryption.key`와 데이터베이스를 모두 가진 사람은 Hub가 암호화하는 모든 것을 읽을 수 있습니다. `encryption.key`를 잃어버리면 이 데이터를 영구적으로 잃게 됩니다. 두 파일의 사본을 함께 안전한 곳에 보관하세요. 명령은 [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/)에 있습니다.
{{< /callout >}}

LeapMux는 XChaCha20-Poly1305로 암호화합니다. 암호화된 각 값은 해당 테이블, 열, 행에 묶여 있으므로, 누군가 데이터베이스의 다른 위치로 옮기면 반드시 감지됩니다.

## 암호화 키 교체하기 {#rotate-the-encryption-key}

보안 규정에서 요구하거나, 키 파일을 읽을 수 있던 사람이 떠나면 키를 교체하세요. 사용자는 두 번의 짧은 재시작만 겪게 되며, 세션, Worker, 자격 증명은 계속 작동합니다. 교체하기 전에 만든 데이터베이스 사본은 이전 키로 계속 읽을 수 있습니다.

Hub를 실행하는 계정으로 Hub 호스트에서 명령을 실행하세요. 각 `leapmux recover` 명령에 `--config`나 `--data-dir`을 추가해야 하는지는 [Hub 선택하기](/docs/self-hosting/recover/#select-the-hub)에서 확인하세요. Solo 모드에서는 항상 `--data-dir`을 추가하고, `leapmux daemon solo restart`로 다시 시작하거나 LeapMux Desktop을 종료했다가 다시 여세요.

{{% steps %}}

### 새 활성 키 버전 만들기 {#generate-a-new-active-key-version}

```bash
leapmux recover encryption-key rotate
```

명령이 새 버전 번호를 출력합니다. 예: `Added encryption key version 2.`

### Hub 다시 시작하기 {#restart-the-hub}

```bash
leapmux daemon hub restart
```

Hub는 시작할 때만 키 파일을 읽습니다. 이 단계를 건너뛰지 마세요. 다음 단계를 먼저 실행하면, 그 단계에서 기록하는 데이터를 실행 중인 Hub가 읽을 수 없습니다. 그러면 Hub를 다시 시작할 때까지 요청이 실패합니다.

### 저장된 기존 행 다시 암호화하기 {#re-encrypt-existing-persistent-rows}

```bash
leapmux recover encryption-key reencrypt
```

이 명령은 이전 버전으로 암호화된 모든 데이터를 새 버전으로 옮깁니다. 중간에 멈추면 다시 실행하세요. 나머지 데이터부터 이어서 처리합니다.

### 폐기된 키 버전 제거하기(선택 사항) {#remove-the-retired-key-version-optional}

```bash
leapmux recover encryption-key remove 1
leapmux daemon hub restart
```

아직 데이터를 보호하고 있는 버전이라면 명령이 제거를 거부합니다. 이전 백업에는 여전히 이전 키가 필요하므로, 그 백업의 `encryption.key`를 백업 데이터베이스 옆에 보관하세요.

{{% /steps %}}

## 모든 자격 증명을 한 번에 무효화하기 {#end-every-credential-at-once}

누군가 `encryption.key`나 데이터베이스를 복사했을 가능성이 있으면 페퍼를 교체하세요. 그러면 모든 다이제스트가 맞지 않게 되어 모든 자격 증명이 무효화됩니다.

{{< callout type="warning" >}}
이 작업은 되돌릴 수 없습니다. 다시 시작한 뒤에는 모든 브라우저가 로그아웃되고, 모든 Worker가 거부되며, 모든 앱 자격 증명, 위임 토큰, 앱 시크릿, 등록 키가 무효가 됩니다.
{{< /callout >}}

```bash
leapmux recover encryption-key rotate-pepper --yes
leapmux daemon hub restart
```

그런 다음 모든 것을 복구하세요.

1. 브라우저와 `leapmux auth login`으로 다시 로그인하고, 다른 사용자에게도 똑같이 하도록 알리세요. 비밀번호와 패스키는 그대로 작동합니다.
2. 각 Worker를 다시 등록하세요. `leapmux admin worker deregister <worker>`로 이전 항목을 제거하고 Worker를 중지하세요. 계정에 이 컴퓨터밖에 없으면 명령에 `--remove-only-copy`를 추가하세요. 이 계정의 워크스페이스 제목과 공유 메모리는 컴퓨터를 다시 등록하면 함께 복원되므로, 그 컴퓨터의 `worker.db`를 남겨 두세요. 그 컴퓨터에서 `credentials.json`을 삭제하고 [다시 등록하세요](/docs/machines/outbound-worker/). 그러면 새 ID가 부여됩니다. Solo 모드와 LeapMux Desktop의 Worker는 이 과정을 스스로 처리합니다.
3. [`leapmux admin api-token issue`](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script)로 스크립트에 쓸 새 토큰을 발급하세요.
4. Confidential 앱은 시크릿이 무효가 되었으므로 하나씩 다시 등록하세요.

누군가 키 파일을 복사했을 가능성이 있으면 [암호화 키도 교체하세요](#rotate-the-encryption-key). 페퍼를 바꿔도 이전 암호화 키로 읽을 수 있는 데이터는 달라지지 않습니다.

## 키 파일을 잃어버린 경우 {#if-you-lost-the-key-file}

데이터베이스에 암호화된 데이터가 이미 있으면, 키가 없거나 잘못되었을 때 Hub는 절대 시작되지 않습니다. 또한 그런 데이터베이스에 쓸 새 키 파일을 만들지도 않습니다. 표시되는 메시지와 해결 방법은 [로그인과 데이터 문제 해결하기](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore)를 참고하세요.

- **백업이 있는 경우:** 같은 백업에서 `encryption.key`와 데이터베이스를 복원하세요.
- **키의 사본이 없는 경우:** 암호화된 데이터는 복구할 수 없습니다. 이전 데이터베이스를 다른 곳으로 옮기고, 빈 데이터베이스로 Hub를 시작하고, 계정을 다시 만들고, 각 Worker를 다시 등록하세요.

## 관련 문서 {#related}

- [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/): 백업과 복원 명령을 설명합니다.
- [접근 권한 복구하기](/docs/self-hosting/recover/): 모든 오프라인 명령과, 명령이 Hub를 찾는 방법을 설명합니다.
- [접근 권한 회수하기](/docs/security/end-access/): 모든 자격 증명 대신 하나만 무효화하는 방법을 설명합니다.
