---
title: "암호 기술"
description: "검토자를 위한 명세입니다. 앱과 Worker 사이의 양자 내성 Noise_NK 핸드셰이크와 그 알고리즘, 한도, 그리고 전송 중인 변경 사항을 암호화하는 방식을 설명합니다."
type: docs
weight: 5
llms_full: false
source_blob: 6b1abdf4c0a0e7c087d3628473d34a0cde602129
---

이 페이지는 클라이언트와 Worker 사이의 암호화된 채널, 그리고 [한 Worker가 다른 Worker에 보내는 변경 사항](#a-change-on-its-way)의 암호화에 대한 명세입니다. 프로토콜을 검토하는 사람을 위한 문서입니다. 이 채널이 실제로 무엇을 보호하는지 알고 싶다면 먼저 [신뢰 모델](/docs/security/trust-model/)을 읽으세요.

클라이언트는 브라우저, LeapMux Desktop, `leapmux` 명령, 또는 다른 Worker입니다. 클라이언트가 개시자(initiator)이고, Worker가 응답자(responder)입니다.

## 핸드셰이크 {#the-handshake}

LeapMux는 하이브리드 양자 내성 `Noise_NK` 핸드셰이크를 사용합니다. `NK`는 개시자가 익명이며 응답자의 정적 키를 알고 있다는 뜻입니다. 트래픽을 기록하기만 한 사람이 내용을 읽으려면 P-521과 ML-KEM-1024를 모두 깨야 합니다.

```mermaid
sequenceDiagram
    participant C as 클라이언트
    participant H as Hub (중계)
    participant W as Worker

    C->>H: 1. Worker의 공개 키와 모드 요청
    H-->>C: 키(P-521, ML-KEM-1024, SLH-DSA)와 모드
    Note over C: 저장된 키와 비교
    C->>H: 2. OpenChannel (모드, 메시지 1)
    Note over H: 호출자 인증
    H->>W: 호출자의 사용자 ID, 메시지 1
    W-->>H: 모드, 서명된 메시지 2
    H-->>C: 사용자 ID, 메시지 2
    Note over C,W: 양쪽이 세션 키를 보유
    C->>W: 3. 암호화된 Ping을 WebSocket으로 전송
    W-->>C: 암호화된 Pong
    Note over C: 첫 연결이면 Worker의 키를 저장
```

1단계와 2단계는 HTTPS를 통한 Hub 호출입니다. 그 뒤에는 채널이 WebSocket `/ws/channel`을 통해 작동합니다. 클라이언트는 Ping이 성공한 뒤에만 채널을 사용합니다. Ping은 Worker가 일치하는 키를 보유하고 있음을 증명합니다.

### 알고리즘 {#algorithms}

| 용도 | 고전 암호 | 양자 내성 암호 |
| --- | --- | --- |
| 순방향 비밀성(forward secrecy)이 있는 키 합의 | P-521 ECDH, 임시 키 | ML-KEM-1024(FIPS 203), 임시 키 |
| Worker 인증 | Worker의 정적 키를 사용하는 P-521 교환(`es`) | Worker의 정적 ML-KEM-1024 키에 대한 캡슐화, 그리고 핸드셰이크 해시에 대한 SLH-DSA-SHAKE-256f(FIPS 205) 서명 |
| 메시지 암호화 | ChaCha20-Poly1305 | |
| 해시와 키 유도 | BLAKE2b | |

암호 스위트의 레이블은 `Noise_NKhfs+skem+sig_P521+MLKEM1024+SLHDSASHAKE256f_ChaChaPoly_BLAKE2b`입니다. 핸드셰이크는 P-521 공유 시크릿 두 개와 ML-KEM 공유 시크릿 두 개를 세션 키에 섞습니다. P-521에서 오는 입력은 공유된 x좌표의 원시 값(66바이트)입니다.

### 트랜스크립트에 포함되는 값 {#what-the-transcript-covers}

핸드셰이크 해시는 다음 값을 포함하므로, 이 중 하나라도 바뀌면 핸드셰이크가 실패합니다.

- 암호 스위트의 레이블
- 모드 ID와 정확한 Worker ID가 담긴 프롤로그
- Worker의 정적 공개 키 세 개
- 모든 핸드셰이크 메시지

Worker는 별도의 서명 도메인에서 이 해시에 서명합니다. 클라이언트는 세션을 사용하기 전에 서명을 검증합니다. 이후의 모든 프레임은 채널 ID와 플래그를 인증합니다.

### 프레임에서 드러나는 정보 {#what-a-frame-shows}

Hub는 각 프레임에서 두 부분을 읽습니다. 채널 ID와, 분할된 메시지의 일부임을 나타내는 플래그입니다. Hub가 프레임을 전달하고 메시지의 크기를 제한하려면 이 두 부분이 필요합니다.

요청과 응답을 연결하는 상관 ID(correlation ID)는 암호화된 부분에 들어 있습니다. 따라서 Hub는 어떤 응답이 어떤 요청에 대한 것인지 알 수 없습니다. 하지만 각 프레임의 크기와 시각은 여전히 볼 수 있습니다.

### 모드 {#mode}

`post-quantum`은 유일한 모드이자 기본값입니다. 클라이언트는 메시지 1의 첫 4바이트에 모드 ID를 빅 엔디언으로 담아 보내고, Worker는 같은 ID를 돌려주어야 합니다. ID가 없거나, 알 수 없는 값이거나, 다르면 핸드셰이크가 종료됩니다. 더 약한 모드로 낮추어 연결하는 일은 없습니다.

설정 이름은 `encryption_mode`이고, 명령줄에서는 `--encryption-mode`입니다. `pq`와 `post_quantum`도 같은 값으로 받아들입니다. 그 밖의 값을 지정하면 LeapMux가 시작되지 않습니다.

### 호출자의 신원 {#the-identity-of-the-caller}

핸드셰이크는 클라이언트를 인증하지 않습니다. Hub가 호출자를 인증하고, 호출자의 사용자 ID와 권한을 Worker에 알려 줍니다. Worker는 채널로 들어오는 모든 요청을 이 신원으로 실행합니다. 그래서 암호화는 [공격자가 장악한 Hub로부터 사용자를 보호하지 못합니다](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from).

## 채널의 한도 {#limits-of-a-channel}

| 속성 | 값 | 결과 |
| --- | --- | --- |
| 프레임 하나에 담을 수 있는 메시지 크기 | 65,511바이트 | LeapMux가 더 큰 메시지를 여러 프레임으로 나눕니다. |
| 키 하나로 처리하는 메시지 수, 소프트 한도 | 2³¹ − 1 | 클라이언트가 키를 교체합니다. |
| 키 하나로 처리하는 메시지 수, 하드 한도 | 2³² − 1 | 암호화와 복호화가 실패합니다. |
| 키 생성 후 경과 시간 | 1시간 | 클라이언트가 키를 교체합니다. |
| 키 생성 후 경과 시간, 하드 한도 | 70분 | 클라이언트가 채널을 닫고 새 핸드셰이크를 시작합니다. |
| 키 교체 사이의 최소 간격 | 50분 | Worker가 이보다 이른 요청을 거부합니다. 메시지 수가 소프트 한도에 도달한 경우는 예외입니다. |
| 복호화되지 않는 프레임 | | 이를 감지한 쪽이 채널을 닫습니다. |
| 메시지 하나 | 기본값 16 MiB, 최대 64 MiB(`max_message_size_bytes`), 봉투(envelope)용으로 64 KiB 추가 | Hub는 복호화하지 않고도 이 크기 제한을 적용합니다. |

Hub는 채널과 방향마다 한 번에 하나의 분할된 메시지만 허용합니다. Worker는 이미 사용 중인 채널 ID를, 비용이 큰 양자 내성 연산을 하기 전에 거부합니다.

## 사용 중인 채널의 키 교체 {#replacing-the-key-of-a-live-channel}

클라이언트는 채널을 닫지 않고 키를 교체하므로 채팅, 터미널, 터널이 끊기지 않습니다.

- 키를 교체할 때마다 새 공유 시크릿 세 개를 현재 키에 섞습니다. 두 임시 키 사이의 P-521 합의, Worker의 정적 ML-KEM-1024 키에 대한 캡슐화, 임시 ML-KEM-1024 교환에서 나온 값입니다.
- 방향마다 HKDF 두 단계로 다음 키를 유도합니다.
- 수신자는 아직 전송 중인 프레임을 위해 이전 키를 10초 동안 유지합니다.
- 키 교체는 현재 키로 인증합니다. 현재 키를 알아내고 도청만 하는 사람은 다음 키를 계산할 수 없습니다. 현재 키를 알아내고 트래픽까지 변조할 수 있는 사람은 키 교체를 위조할 수 있습니다.

클라이언트는 채널을 사용하는 동안, 채널이 유휴 상태인 동안, 그리고 컴퓨터가 절전 모드에서 깨어난 뒤에 키 생성 후 경과 시간을 확인합니다. 자격 증명이 효력을 잃으면 이와 관계없이 [채널이 닫힙니다](/docs/security/end-access/).

## 전송 중인 변경 사항 {#a-change-on-its-way}

사용자의 모든 Worker는 워크스페이스의 제목과 [공유 메모리](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)를 저장합니다. Worker가 이 중 하나를 변경하면, 받는 Worker만 열 수 있도록 변경 사항을 암호화(seal)합니다. Hub는 다른 모든 Worker가 읽을 때까지 암호화된 변경 사항을 저장하며, 저장 기간은 보통 최대 {{< duration account-store-retention >}}입니다. 이 Worker들 사이에는 채널이 없으므로, 이 암호화에는 별도의 형식을 사용합니다. 형식은 두 부분으로 이루어집니다.

- **`LMXC`**\ 에는 변경 사항이 들어 있습니다. 전체 사본을 기다리는 Worker에 보낼 때는 사본의 한 페이지가 들어 있습니다.
- **`LMXS`**\ 에는 Worker 하나가 `LMXC`를 여는 데 쓰는 키가 들어 있습니다. 변경 사항을 작성한 Worker가 사용자의 Worker마다 하나씩 만듭니다.

| | `LMXC` | `LMXS` |
| --- | --- | --- |
| 헤더 | `LMXC`와 버전 1 | `LMXS`, 버전 1, 임시 P-521 키, ML-KEM-1024 암호문 |
| 암호화 | 32바이트 무작위 키를 사용하는 ChaCha20-Poly1305. 키 하나로 변경 사항 하나 또는 사본 하나를 암호화합니다. | P-521 시크릿과 ML-KEM 시크릿에서 HKDF(BLAKE2b)로 유도한 키를 사용하는 ChaCha20-Poly1305 |
| 논스 | 0으로 채운 8바이트와 페이지 번호. 변경 사항의 페이지 번호는 0입니다. | 0으로 채운 12바이트. 키마다 텍스트를 하나만 암호화하기 때문입니다. |
| 연관 데이터 | 헤더, 사용자 ID, 용도, 변경 사항 또는 사본의 ID, 페이지 번호 | 헤더, 수신자 공개 키의 SHA-256 다이제스트, 수신자의 Worker ID, 용도, 변경 사항 또는 사본의 ID |
| 크기 | 1 KiB부터 2 MiB까지의 2의 거듭제곱 중 내용이 들어가는 가장 작은 값입니다. 남는 부분은 0으로 채웁니다. | 항상 1,754바이트 |

용도는 `account-change` 또는 `account-copy`이므로, 사본의 페이지가 변경 사항으로 열리는 경우는 없습니다. Hub가 `LMXC`의 크기로 알 수 있는 것은 크기 등급뿐입니다.

이 암호화의 보호 수준은 다음 세 가지 점에서 채널보다 낮습니다.

- **처음 받는 키는 검증되지 않습니다.** Worker는 다른 Worker의 키를 처음 받을 때 Hub가 알려 준 키를 그대로 받아들입니다. 반면 채널을 여는 클라이언트는 적어도 키 소유자의 서명과, 자신이 보낸 Ping에 대한 응답은 받습니다.
- **순방향 비밀성이 없습니다.** 트래픽이나 Hub의 백업을 보관해 둔 사람이 나중에 한 Worker의 `credentials.json` 파일을 손에 넣으면, 이 Worker를 위해 암호화된 모든 변경 사항과 모든 사본을 읽을 수 있습니다.
- **어느 Worker가 변경 사항을 작성했는지 증명할 수 없습니다.** Worker의 개인 키 없이 Hub 자격 증명만 있는 사람도 암호화된 변경 사항과 그 ID를 받을 수 있습니다. 단, 내용은 읽을 수 없습니다. 또한 어떤 Worker도 열 수 없는 변경 사항을 작성하거나, 어떤 Worker도 사용할 수 없는 사본을 보내거나, Worker가 변경 사항의 순서를 다시 만들게 할 수 있습니다.

## Worker의 키 {#the-keys-of-a-worker}

`leapmux daemon worker register`는 Worker 컴퓨터에서 정적 키 쌍 세 개를 만듭니다. LeapMux는 개인 키를 다른 컴퓨터로 보내지 않습니다. 개인 키는 암호화되지 않은 상태로 [`credentials.json`](/docs/security/encryption-and-data/#on-a-worker)에 있습니다.

Hub는 공개 키를 Worker ID에 영구적으로 연결하며, 다른 키를 사용하는 연결을 거부합니다. 따라서 Worker는 키를 바꿀 수 없습니다. 새 키를 쓰려면 새로 등록해야 하고, 그러면 새 Worker ID가 만들어집니다.

Worker의 Hub 자격 증명만 도난당하고 개인 키는 도난당하지 않았다면, 그 자격 증명으로 핸드셰이크에 응답할 수 없습니다. 하지만 다음 작업은 할 수 있으므로 파일을 보호하세요.

- Worker 소유자의 권한으로 작업하는 위임 토큰을 받거나 무효화하기
- Worker의 현재 연결을 대체하기. 그러면 Worker가 오프라인이 됩니다.
- Worker 등록 해제하기
- Worker에 있는 탭의 ID를 읽고 그 탭을 제거하기
- 사용자의 [전송 중인 변경 사항](#a-change-on-its-way)이 제대로 전달되지 않게 방해하기

등록이 도중에 끊기면 Worker가 나중에 완료할 수 있습니다. 이를 위해 Worker는 개인 키로 챌린지에 서명해야 하며, 그러면 새 Hub 자격 증명을 받습니다.

### 공개 키의 형식 {#format-of-the-public-key}

전체 공개 키는 다음 부분을 이 순서대로 이은 값을 소문자 16진수로 나타낸 텍스트입니다.

| 부분 | 크기 |
| --- | --- |
| P-521 점, 비압축(SEC 1) | 133바이트 |
| ML-KEM-1024 캡슐화 키 | 1,568바이트 |
| SLH-DSA-SHAKE-256f 공개 키 | 64바이트 |

짧은 형식은 이 바이트의 SHA-256 다이제스트이며, 16진수 64자리입니다. `leapmux daemon worker status`는 `Key SHA-256` 줄에 다이제스트를 표시합니다. Worker의 로그에서는 `worker initialized` 레코드에 두 형식이 모두 `public_key_hex`와 `key_sha256`으로 표시됩니다.

### 클라이언트가 키를 기억하는 위치 {#where-clients-remember-the-keys}

클라이언트는 처음 연결할 때 서명 검증과 Ping이 성공하면 Worker의 키를 신뢰하고 저장합니다. 이를 최초 사용 시 신뢰(TOFU, trust on first use)라고 합니다. 이 시점에 그 키가 Worker의 것이라고 알려 주는 쪽은 Hub뿐이며, 클라이언트는 이를 확인할 수 없습니다. 그 뒤에는 키가 다르면 클라이언트가 연결하지 않습니다.

| 클라이언트 | 위치 | 키가 다를 때 일어나는 일 |
| --- | --- | --- |
| 브라우저와 LeapMux Desktop | 브라우저 데이터베이스 `leapmux-trust`. 계정마다 따로 저장합니다. 1년 동안 사용하지 않은 항목은 만료됩니다. | 앱이 두 키를 모두 보여 주고 사용자에게 묻습니다. |
| `leapmux` 명령 | 명령의 상태 디렉터리에 있는 `pins.json`. Hub마다 하나씩 있습니다. | 명령이 중단되고 새 다이제스트를 출력합니다. |
| 다른 Worker에 연결하거나 변경 사항을 보내는 Worker | Worker의 상태 디렉터리에 있는 `cross-worker-pins.json` | 연결이 실패하고 새 다이제스트가 표시됩니다. 상대 Worker는 변경 사항을 받지 못합니다. |

데스크톱 터널은 앱의 키를 사용합니다. 터널은 시작할 때의 키를 계속 사용하며, Hub가 다른 키를 알리면 중단됩니다.

변경된 키를 비교하고 저장된 키를 제거하는 방법은 [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/)에 나와 있습니다.

## 적합성 {#conformance}

Go 구현(Worker와 `leapmux` 명령)과 TypeScript 구현(브라우저와 LeapMux Desktop)은 트랜스크립트, 키 유도, 키 교체에 대해 같은 테스트 벡터를 실행합니다.

## 관련 문서 {#related}

- [신뢰 모델](/docs/security/trust-model/): 채널이 보호하는 것과 보호하지 않는 것을 설명합니다.
- [암호화와 데이터](/docs/security/encryption-and-data/): Hub 데이터베이스의 암호화를 설명합니다.
