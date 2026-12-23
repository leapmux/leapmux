---
title: "SSH 옵션과 호스트 키"
description: "LeapMux에서 SSH 컴퓨터의 사용자, 포트, 키, 폴더, 전송 방식, 프로그램을 가져오는 방법을 설정하고, LeapMux가 어떤 SSH 호스트 키를 수락하는지 알아봅니다."
type: docs
weight: 4
source_blob: 85f4100e75dce53a9e6543657f7b7f45bc963970
---

이 페이지에서는 LeapMux가 [SSH로 연결하는](/docs/machines/ssh-hosts/) 컴퓨터의 옵션과 호스트 키 규칙을 설명합니다. LeapMux가 `~/.ssh/config`를 읽으므로 대부분의 컴퓨터에는 옵션이 필요하지 않습니다.

`ssh`는 Worker 하나가 대신 실행합니다. 이 페이지에서는 이 Worker를 게이트웨이라고 부릅니다. Solo 모드에서는 내 컴퓨터가 게이트웨이입니다. 다른 구성이라면 [ssh를 실행할 컴퓨터 선택하기](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)를 참고하세요.

## 고급 옵션 {#advanced-options}

**Connect SSH Host** 양식에서 **Advanced Options**를 클릭하세요. 저장된 컴퓨터의 양식을 열려면 **Workers** 섹션에 있는 그 컴퓨터의 메뉴에서 **Edit SSH Host…**\ 를 선택하세요. 비워 둔 필드에는 `~/.ssh/config`의 값이 사용됩니다.

| 옵션 | 하는 일 | 기본값 |
| --- | --- | --- |
| **User**, **Port**, **ProxyJump** | SSH 설정의 값을 대체합니다. | |
| **Identity file** | 사용할 개인 키입니다. `~/.ssh`에 있어야 합니다. | |
| **Remote dir** | LeapMux가 컴퓨터에서 자신의 프로그램과 데이터를 보관하는 위치입니다. | `~/.local/share/leapmux/ssh-worker` |
| **Binary source** | [LeapMux가 프로그램을 컴퓨터로 가져오는 방법](#binary-source)입니다. | **Auto** |
| **Transport** | [컴퓨터가 Hub에 접속하는 방식](#transport)입니다. | **Auto** |
| **Auto-connect when LeapMux starts** | LeapMux가 시작될 때마다 컴퓨터를 연결합니다. | 꺼짐 |
| **Forward local SSH agent** | 그 컴퓨터의 프로그램이 내 SSH 키를 사용할 수 있게 합니다. 신뢰하는 컴퓨터에만 사용하세요. | 꺼짐 |
| **Require non-interactive SSH only** | 비밀번호나 암호 문구(passphrase)를 전혀 묻지 않습니다. | 꺼짐 |

## 전송 방식(Transport) {#transport}

전송 방식은 컴퓨터와 Hub 사이의 경로입니다. Hub는 LeapMux에서 메시지를 전달하는 구성 요소입니다. **Auto**는 항상 **SSH bridge**를 사용합니다.

| | **SSH bridge** | **Direct** |
| --- | --- | --- |
| 트래픽의 경로 | SSH 연결을 통과합니다. | 컴퓨터에서 Hub로 바로 갑니다. |
| 컴퓨터가 접속할 수 있어야 하는 곳 | 없습니다. | Hub의 HTTP 또는 HTTPS 주소 |
| 게이트웨이가 꺼져 있을 때 | 컴퓨터에 접속할 수 없습니다. | 컴퓨터에 계속 접속할 수 있습니다. |
| **Disconnect SSH** 이후 | 컴퓨터가 오프라인이 됩니다. | 컴퓨터가 온라인으로 유지됩니다. |

서버의 Hub를 쓰고, 그 컴퓨터가 Hub 주소에 접속할 수 있고, 게이트웨이가 꺼져 있을 때도 컴퓨터에 접속하고 싶다면 **Direct**를 선택하세요.

### Solo 모드에서 Direct 사용하기 {#direct-in-solo-mode}

Solo 모드에서는 **Auto**를 그대로 두세요. 이 모드에서는 Hub가 내 컴퓨터에서 실행되므로, 내 컴퓨터가 꺼져 있는 동안에는 연결한 컴퓨터에 접속할 수 없습니다. **Direct**를 써도 마찬가지입니다.

그래도 **Direct**를 쓰려면 먼저 연결할 컴퓨터가 접속할 수 있는 주소를 내 컴퓨터에 추가하세요.

1. 그 컴퓨터가 접속할 수 있는 [네트워크 주소를 추가하세요](/docs/machines/phone-and-other-devices/). **All interfaces**가 아니라 주소 하나를 선택하세요.
2. `leapmux up`을 쓰거나 주소를 여러 개 추가했다면 **Preferences → Administration → General**을 여세요. **Public base URL**을 그 컴퓨터가 쓸 주소로 설정하세요. 예를 들면 `http://192.168.1.20:4327`입니다.

이 단계를 거치지 않으면 컴퓨터가 주소를 받지 못하거나, `127.0.0.1` 또는 `localhost`가 포함된 주소를 받습니다. 그런 주소는 내 컴퓨터에서만 작동하므로, 그 컴퓨터는 온라인 상태가 되지 않습니다.

## 프로그램을 가져오는 방법(Binary source) {#binary-source}

LeapMux는 연결할 컴퓨터에 자신의 프로그램이 있어야 합니다. **Auto**는 다음 중 가장 먼저 작동하는 것을 사용합니다.

1. LeapMux가 이전에 그 컴퓨터에 둔 같은 버전의 사본
2. 그 컴퓨터에 설치된 같은 버전의 `leapmux` 명령
3. 두 컴퓨터의 시스템이 같으면 게이트웨이의 프로그램
4. 그 컴퓨터가 직접, 또는 게이트웨이가 다운로드한 릴리스

다른 선택지는 프로그램을 가져오는 곳을 제한합니다.

| 선택지 | LeapMux가 사용하는 것 |
| --- | --- |
| **Upload** | 이전에 둔 사본입니다. 사본이 없으면 게이트웨이가 프로그램을 보내므로, 그 컴퓨터는 인터넷에 접속하지 않아도 됩니다. |
| **Download** | 이전에 둔 사본입니다. 사본이 없으면 그 컴퓨터가 직접 릴리스를 다운로드합니다. |
| **Existing** | 그 컴퓨터에 설치된 `leapmux` 명령만 사용합니다. 게이트웨이의 LeapMux와 버전이 같아야 합니다. |

[업데이트](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine)한 뒤에는 **Binary source**를 바꾸더라도 LeapMux가 이 컴퓨터에 업데이트된 프로그램을 계속 사용합니다. 프로그램을 교체하려면 LeapMux 밖의 터미널에서 `leapmux ssh update <host>`를 실행하세요.

## 호스트 키 {#host-keys}

호스트 키는 서버가 바로 내가 접속하려는 그 컴퓨터임을 증명합니다. 새 키와 바뀐 키를 LeapMux가 어떻게 처리할지는 게이트웨이의 SSH 설정에 있는 `StrictHostKeyChecking`이 결정합니다.

| 설정 | 새 키 | 바뀐 키 |
| --- | --- | --- |
| `ask` 또는 `yes`, 아무것도 설정하지 않은 경우 포함 | LeapMux가 사용자에게 묻습니다. | 거부합니다. |
| `accept-new` | 수락합니다. | 거부합니다. |
| `no` 또는 `off` | 수락합니다. | 수락하지만, 그 연결에서 SSH가 비밀번호와 SSH 에이전트 포워딩을 거부합니다. |

LeapMux가 새 키에 대해 물으면, 수락하기 전에 [지문을 비교하세요](/docs/machines/ssh-hosts/#check-the-key-of-the-machine). LeapMux가 바뀐 키를 거부하면 [SSH host key changed(SSH 호스트 키가 바뀜)](/docs/machines/ssh-hosts/#ssh-host-key-changed)에 나온 절차를 따르세요.

## 관련 문서 {#related}

- [SSH로 컴퓨터 추가하기](/docs/machines/ssh-hosts/): 컴퓨터를 연결하고, 연결을 끊고, 업데이트합니다.
- [컴퓨터와 네트워크 문제 해결하기](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh): SSH 연결의 오류 메시지를 확인합니다.
- [신뢰 모델](/docs/security/trust-model/#machines-over-ssh): 장악된 Hub가 게이트웨이를 통해 무엇을 할 수 있는지 알아봅니다.
- [SSH 명령](/docs/reference/commands/workers-and-events/#leapmux-ssh): 이 옵션에 해당하는 플래그를 확인합니다.
