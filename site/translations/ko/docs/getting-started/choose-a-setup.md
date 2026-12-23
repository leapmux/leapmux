---
title: "구성 선택하기"
description: "LeapMux를 실행할 방법을 정합니다. 컴퓨터 한 대에서 데스크톱 앱이나 leapmux up 사용하기, SSH로 컴퓨터 추가하기, 방화벽 뒤의 컴퓨터나 팀을 위한 Hub 운영하기를 비교합니다."
type: docs
weight: 5
source_blob: 8de471dc3effadef51c87d437353706c2540bfec
---

이 페이지를 참고해 LeapMux를 어떻게 실행할지 정하세요. 잘 모르겠다면 컴퓨터 한 대에서 LeapMux Desktop으로 시작하세요. 컴퓨터는 나중에 더 추가할 수 있습니다.

| 상황 | 구성 | 설치할 것 | 로그인 |
| --- | --- | --- | --- |
| 컴퓨터 한 대에서 작업합니다. | [LeapMux Desktop](#one-computer)에서 **Solo** 선택 | 데스크톱 앱 | 없음 |
| 앱을 열어 두지 않아도 에이전트가 실행되어야 하거나, 웹 브라우저를 선호합니다. | [`leapmux up`](#one-computer) | `leapmux` 명령 | 비밀번호 하나 |
| 코드가 SSH로 접속하는 컴퓨터에 있습니다. | 위의 두 가지 중 하나에 [SSH](#more-machines) 추가 | 다른 컴퓨터에는 코딩 에이전트만 | 없음, 또는 비밀번호 하나 |
| 코드가 다른 컴퓨터에 있고, 그 컴퓨터에 열린 SSH 포트가 없거나 Windows가 설치되어 있습니다. | [Hub 하나와 컴퓨터마다 Worker 하나](#more-machines) | 서버와 각 컴퓨터에 `leapmux` 명령 | 계정 |
| 여러 사람이 LeapMux를 사용합니다. | [팀을 위한 Hub](#a-team) | 서버와 각 컴퓨터에 `leapmux` 명령 | 사람마다 계정 하나 |

Hub는 로그인을 처리하고 메시지를 전달하는 서버입니다. Worker는 컴퓨터 한 대에서 에이전트를 실행하는 프로그램입니다. 두 가지 모두 [LeapMux의 작동 방식](/docs/getting-started/how-it-works/)에서 설명합니다. Solo 모드에서는 Hub와 Worker가 함께 실행되므로 따로 설정하지 않아도 됩니다.

## 컴퓨터 한 대 {#one-computer}

LeapMux Desktop과 `leapmux up`은 모두 Solo 모드를 사용합니다. 인터페이스는 같고, 실행되는 방식이 다릅니다.

| | LeapMux Desktop | `leapmux up` |
| --- | --- | --- |
| 표시되는 곳 | 자체 창 | 웹 브라우저 |
| 창을 닫으면 | 트레이 아이콘(macOS에서는 메뉴 막대 아이콘)을 켜지 않았다면 LeapMux가 종료됩니다. | LeapMux가 계속 실행됩니다. |
| 컴퓨터에서 로그아웃하면 | LeapMux가 중지됩니다. | LeapMux가 중지됩니다. `--startup=boot`를 사용하면 계속 실행됩니다. |
| 네트워크 | 네트워크 포트를 열지 않습니다. | `127.0.0.1:4327`에서 연결을 받으며, 이 컴퓨터에서만 접속할 수 있습니다. |
| 비밀번호 | 없음 | 처음 접속할 때 설정합니다. |

평소 작업하는 컴퓨터에는 LeapMux Desktop을 선택하세요. 홈 서버처럼 아무도 로그인하지 않은 상태에서도 에이전트가 실행되어야 하는 컴퓨터에는 `leapmux up`을 선택하세요. 자세한 비교는 [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)에 나와 있습니다.

두 방식은 같은 폴더에 데이터를 저장하므로 workspace가 같으며, 한 번에 하나만 실행할 수 있습니다. `leapmux up`을 실행하기 전에 LeapMux Desktop을 종료하세요. `leapmux up`을 데스크톱 창에서 사용하려면 시작 화면에서 **Distributed**를 선택하고 `http://127.0.0.1:4327`을 입력하세요.

`leapmux up`은 서비스를 설치합니다. 이 서비스는 로그인할 때마다, 또는 컴퓨터가 시작될 때마다 다시 시작됩니다. 다시 LeapMux Desktop만 사용하려면 먼저 [이 서비스를 제거하세요](/docs/machines/keep-agents-running/#keep-agents-running-with-leapmux-up).

설치 방법은 [LeapMux 설치하기](/docs/getting-started/installation/)를 참고하세요.

## 여러 대의 컴퓨터 {#more-machines}

에이전트는 코드가 있는 컴퓨터에서 실행됩니다. 그 컴퓨터에 코딩 에이전트를 설치하고, 그곳에서 에이전트에 로그인하세요. LeapMux는 내 컴퓨터의 에이전트를 복사하지 않습니다.

컴퓨터를 추가하는 방법은 두 가지입니다.

| | [SSH 사용](/docs/machines/ssh-hosts/) | [아웃바운드 연결 사용](/docs/machines/outbound-worker/) |
| --- | --- | --- |
| 필요한 것 | 내 컴퓨터에서, 추가할 컴퓨터에 SSH로 접속할 수 있어야 합니다. | 추가할 컴퓨터에서 Hub에 접속할 수 있어야 합니다. [네트워크 주소를 추가](/docs/machines/phone-and-other-devices/)하면 Solo 구성에서도 사용할 수 있습니다. |
| LeapMux 설치 | LeapMux가 자동으로 설치합니다. | `leapmux` 명령을 직접 설치합니다. |
| 서버의 Hub | 필요하지 않습니다. | 내 컴퓨터가 꺼져 있는 동안에도 추가한 컴퓨터를 사용하려는 경우에만 필요합니다. |
| 시스템 | Linux(x64, ARM64), Apple Silicon 기반 macOS | Linux, Apple Silicon 기반 macOS, Windows |
| 추가할 컴퓨터의 열린 포트 | SSH | 없음 |
| 내 컴퓨터가 절전 모드로 전환되면 | 에이전트는 계속 실행되며, 컴퓨터가 깨어나면 다시 연결됩니다. | 에이전트는 계속 실행됩니다. Hub가 서버에 있으면 다른 어떤 기기에서도 에이전트에 연결할 수 있습니다. |

이미 `ssh`로 접속하는 컴퓨터라면 SSH를 선택하세요. LeapMux Desktop과 `leapmux up`에서 모두 사용할 수 있습니다.

추가할 컴퓨터가 방화벽이나 가정용 공유기 뒤에 있거나, Windows 컴퓨터이거나, 내 컴퓨터가 꺼져 있는 동안에도 연결해야 한다면 아웃바운드 연결을 선택하세요. 이때 추가한 컴퓨터는 다음 Hub 중 하나에 연결됩니다.

- **서버의 Hub:** 언제든지 모든 기기에서 그 컴퓨터를 사용할 수 있습니다. [내 서버에서 Hub 운영하기](/docs/guides/host-a-hub/)에서 처음부터 끝까지 설정하는 방법을 안내합니다.
- **내 컴퓨터에서 Solo 모드로 실행하는 LeapMux:** 같은 홈 네트워크나 VPN에 있는 경우처럼, 추가할 컴퓨터가 내 컴퓨터의 네트워크 주소에 접속할 수 있을 때 작동합니다. 먼저 [그 주소를 추가하세요](/docs/machines/phone-and-other-devices/). 추가한 컴퓨터는 내 컴퓨터에서 LeapMux가 실행되는 동안에만 사용할 수 있습니다.

LeapMux Desktop은 Hub에 연결된 상태에서도 내 컴퓨터에서 에이전트를 실행할 수 있습니다. **Preferences → Desktop**에서 **Run local Worker on this device**를 켜세요.

## 휴대폰이나 두 번째 컴퓨터 {#a-phone-or-a-second-computer}

같은 Hub에 접속하는 모든 기기에는 같은 workspace가 표시됩니다.

- **Solo 구성:** 비밀번호를 설정하고, LeapMux가 네트워크 주소에서 연결을 받도록 설정하세요. 설정 방법과 보안 규칙은 [휴대폰이나 다른 컴퓨터에서 사용하기](/docs/machines/phone-and-other-devices/)에 나와 있습니다.
- **서버의 Hub:** 기기의 브라우저에서 Hub의 주소를 열고 로그인하세요.

## 팀 {#a-team}

서버에서 Hub 하나를 실행하세요. 사람마다 계정을 하나씩 받고, 각자 사용할 컴퓨터를 추가합니다. LeapMux는 계정을 서로 분리합니다. 누구도 다른 사람의 workspace, 에이전트, 터미널을 볼 수 없으며, 이를 공유하는 방법도 없습니다.

1. [내 서버에서 Hub 운영하기](/docs/guides/host-a-hub/)부터 시작하세요.
2. 다른 사람이 사용하기 전에 [운영 환경 점검 목록](/docs/self-hosting/production-checklist/)을 확인하세요.

새 Hub는 비어 있습니다. Solo 구성의 workspace는 새 Hub로 옮겨지지 않습니다.

테스트를 하거나 모든 것을 컨테이너 하나에 담아야 할 때는 `dev` 모드를 사용할 수 있습니다. 이 모드에서는 Hub와 Worker가 함께 실행되며, 계정과 로그인도 사용합니다. [실행 모드](/docs/self-hosting/run-modes/)를 참고하세요.

## 다음 단계 {#next-steps}

- [LeapMux 설치하기](/docs/getting-started/installation/): 데스크톱 앱이나 `leapmux` 명령을 설치합니다.
- [SSH로 컴퓨터 추가하기](/docs/machines/ssh-hosts/): `ssh`로 접속하는 컴퓨터에서 에이전트를 실행합니다.
- [내 서버에서 Hub 운영하기](/docs/guides/host-a-hub/): 혼자 또는 팀에서 사용할 Hub를 실행합니다.
