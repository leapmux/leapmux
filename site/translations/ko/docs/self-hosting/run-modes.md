---
title: "실행 모드"
description: "leapmux 명령의 네 가지 모드인 hub, worker, solo, dev를 비교합니다. 각 모드가 무엇을 실행하는지, 누가 로그인해야 하는지, 어떤 기능이 있는지 설명합니다."
type: docs
weight: 2
source_blob: 39f1809fd9f09db756f4a5e34b53972d253604bf
---

`leapmux` 명령에는 네 가지 모드가 있습니다. 모드에 따라 컴퓨터에서 LeapMux의 어떤 구성 요소가 실행되는지, 누가 로그인해야 하는지가 정해집니다. 이 페이지에서는 서버를 운영하는 사람을 위해 모드를 비교합니다.

혼자 쓸 LeapMux를 실행하는 방법만 알고 싶다면 대신 [구성 선택하기](/docs/getting-started/choose-a-setup/)를 읽으세요.

## 네 가지 모드 {#the-four-modes}

| 모드 | 실행되는 것 | 용도 |
| --- | --- | --- |
| `hub` | 사용자가 로그인하는 서버. 에이전트는 실행하지 않습니다. | 팀, 또는 방화벽 뒤에 있는 자신의 여러 컴퓨터 |
| `worker` | 에이전트와 터미널을 실행하고 Hub에 연결하는 프로그램 | 코드가 있는 각 컴퓨터 |
| `solo` | 한 사람을 위해 Hub와 Worker를 한 프로그램으로 실행 | 자신의 컴퓨터 |
| `dev` | 계정이 있는 Hub와 Worker를 한 프로그램으로 실행 | 테스트, 또는 모든 것을 담은 컨테이너 하나 |

모드는 `leapmux daemon <mode> start`로 시작합니다. 예를 들면 다음과 같습니다.

```bash
leapmux daemon hub start
```

`leapmux up`과 `leapmux down`은 `leapmux daemon solo start`와 `leapmux daemon solo stop`의 단축 명령입니다. 이렇게 시작하면 LeapMux가 [백그라운드 서비스](/docs/self-hosting/services/)로 실행됩니다. [컨테이너에서는](/docs/self-hosting/containers/) `LEAPMUX_MODE` 변수로 모드를 선택합니다.

{{< callout type="warning" >}}
`hub`나 `dev` 모드의 새 Hub는 처음 여는 사람의 것이 됩니다. 또한 두 모드는 기본적으로 컴퓨터의 모든 네트워크에서 연결을 받습니다. Hub를 시작하기 전에 [관리자를 만드세요](/docs/self-hosting/recover/#create-the-first-administrator).
{{< /callout >}}

## 네트워크와 로그인 {#network-and-sign-in}

| | `hub` | `worker` | `solo` | `dev` |
| --- | --- | --- | --- | --- |
| 수신 주소 | `:4327`, 모든 네트워크 | 없음 | `127.0.0.1:4327`, 이 컴퓨터만 | `:4327`, 모든 네트워크 |
| 웹 브라우저에서 로그인 | 계정 | | `solo` 계정의 비밀번호. 처음 방문할 때 설정합니다. | 계정 |
| 같은 컴퓨터에서 로컬 소켓으로 로그인 | 계정 | | 필요 없음 | 계정 |
| 다시 시작하지 않고 주소 추가 | 불가 | | **Network Access**에서 가능 | 불가 |

`solo`의 로컬 소켓은 LeapMux를 실행하는 운영체제 계정만 사용할 수 있습니다. Solo 모드의 LeapMux Desktop은 이 소켓을 사용하며, 기본적으로 네트워크 포트를 열지 않습니다. 다른 기기에서 `solo` 인스턴스에 접속하려면 [휴대폰이나 다른 컴퓨터에서 사용하기](/docs/machines/phone-and-other-devices/)를 참고하세요.

## 모드별 기능 {#features-of-each-mode}

| | `hub` | `solo` | `dev` |
| --- | --- | --- | --- |
| 등록이 필요 없는 자체 Worker | 없음 | 있음 | 있음 |
| [다른 Worker](/docs/machines/outbound-worker/) 추가 연결 | 가능 | 가능 | 가능 |
| 여러 계정 | 가능 | 불가 | 가능 |
| 새 사용자의 직접 가입 | 기본적으로 꺼짐 | 불가 | 기본적으로 켜짐 |
| [패스키](/docs/security/authentication/)와 [로그인 제공자](/docs/self-hosting/sign-in-providers/) | 가능 | 불가 | 가능 |
| 이메일, 계정 복구, 봇 방지 | 가능 | 불가 | 가능 |
| [앱의 접근 권한](/docs/self-hosting/app-authorization/) | 가능 | 가능 | 가능 |
| [PostgreSQL, MySQL 등 다른 데이터베이스](/docs/self-hosting/configuration/) | 가능 | 가능 | 가능 |

여러 사람이 쓴다면 `hub`를 사용하고, Worker는 다른 컴퓨터에서 실행하세요. `dev` 모드에서는 에이전트가 Hub와 같은 운영체제 계정으로 실행되므로, Hub의 데이터베이스와 키를 읽을 수 있습니다.

## 모드별 파일 {#files-of-each-mode}

모드마다 설정 파일과 데이터 디렉터리가 따로 있습니다.

```text
~/.config/leapmux/<mode>/<mode>.yaml
~/.local/share/leapmux/<mode>/
```

- 설정 파일은 없어도 됩니다. 자세한 내용은 [설정](/docs/self-hosting/configuration/)에서 설명합니다.
- `solo`와 `dev`에서는 데이터 디렉터리에 `hub/`와 `worker/` 디렉터리가 있습니다. 데이터를 복사하거나 옮길 때 두 디렉터리를 따로 떼어 놓지 마세요.
- 데이터 디렉터리는 한 모드에 속합니다. `solo`의 데이터로 `hub`를 시작할 수 없으며, 데이터를 변환하는 명령은 없습니다.

Windows를 포함한 모든 경로의 목록은 [CLI 참조](/docs/reference/cli-reference/)에 있습니다.

## 관련 문서 {#related}

- [내 서버에서 Hub 운영하기](/docs/guides/host-a-hub/): `hub`와 Worker 두 개를 처음부터 끝까지 구축하기
- [서비스로 실행하기](/docs/self-hosting/services/): 모드의 시작, 상태, 로그, 설정
- [설정 참조](/docs/self-hosting/configuration-reference/): 각 모드의 모든 옵션
- [`leapmux daemon`](/docs/reference/commands/daemon/): 각 모드의 모든 명령과 플래그
