---
title: "다른 컴퓨터의 서비스에 연결하기"
description: "LeapMux Desktop이나 leapmux tunnel 명령으로 다른 컴퓨터의 데이터베이스, 개발 서버, SSH를 내 컴퓨터의 포트로 여는 방법을 설명합니다."
type: docs
weight: 7
source_blob: 124823e34a27269d61b9b7dddd6af498589a83ed
---

터널은 다른 컴퓨터의 포트를 내 컴퓨터에서 쓸 수 있게 합니다. 그 컴퓨터만 접속할 수 있는 서비스에 데이터베이스 클라이언트, 스크립트, `ssh`를 연결할 때 사용하세요. 트래픽은 종단간 암호화되어 LeapMux를 통과하므로, 다른 컴퓨터에 포트를 열 필요가 없습니다.

다른 컴퓨터의 웹 페이지를 볼 때는 터널이 필요하지 않습니다. 그 컴퓨터에서 [브라우저 탭](/docs/workspace/browser/)을 열고 주소 입력란에 `5173` 같은 포트를 입력하세요.

## 방법 선택하기 {#choose-a-way}

| 하려는 일 | 사용할 방법 |
| --- | --- |
| 명령을 입력하지 않고 클릭으로 열기 | [LeapMux Desktop의 **Add Tunnel…**](#in-leapmux-desktop) |
| 내 컴퓨터의 셸이나 스크립트에서 포트 열기 | [`leapmux tunnel forward`](#from-a-shell) |
| 방화벽 뒤에 있는 컴퓨터에 `ssh` 사용하기 | [`leapmux tunnel connect`](#use-ssh-through-leapmux) |
| 에이전트에 다른 컴퓨터의 포트 제공하기 | [탭에서 같은 명령 사용](#from-a-tab-in-leapmux) |

웹 페이지는 내 컴퓨터에 포트를 열 수 없으므로, 웹 브라우저에서는 메뉴에 **Add Tunnel…**\ 이 없습니다. 웹 브라우저를 쓴다면 명령을 사용하세요.

## LeapMux Desktop에서 {#in-leapmux-desktop}

1. 왼쪽 사이드바의 **Workers** 섹션에서 컴퓨터를 마우스 오른쪽 버튼으로 클릭하고 **Add Tunnel…**\ 을 선택하세요.
2. **Port forwarding**을 선택한 상태로 두세요.
3. **Target port**에 서비스의 포트(예: `5432`)를 입력하세요.
4. 서비스가 그 컴퓨터에서 실행되면 **Target address**에 `127.0.0.1`을 그대로 두세요. 같은 네트워크의 다른 컴퓨터에서 실행되는 서비스라면 서비스가 있는 컴퓨터의 주소를 입력하세요.
5. **Create**를 클릭하세요. 컴퓨터 아래에 `127.0.0.1:5432 → 127.0.0.1:5432` 같은 터널이 나타납니다.
6. 내 컴퓨터에서 프로그램을 `127.0.0.1:5432`에 연결하세요.

내 컴퓨터에서 이 포트를 이미 쓰고 있으면 **Bind port**에 비어 있는 포트를 입력하세요. 터널에는 비밀번호가 없으므로 **Bind address**에는 내 컴퓨터의 주소만 지정할 수 있습니다. 네트워크에 포트를 열려면 [명령](#from-a-shell)을 사용하세요.

터널을 종료하려면 터널을 마우스 오른쪽 버튼으로 클릭하고 **Delete…**\ 를 선택하세요. 컴퓨터의 메뉴에 있는 **Delete All Desktop Tunnels…**\ 는 터널을 모두 종료합니다. 로그아웃하거나 LeapMux Desktop을 종료해도 터널이 종료됩니다.

목록에 직접 추가하지 않은 터널이 있을 수 있습니다. [브라우저 탭](/docs/workspace/browser/)의 **Open in System Browser**는 다른 컴퓨터의 `localhost` 페이지를 표시하기 위해 터널을 추가합니다. 이 터널은 직접 삭제할 때까지 남아 있습니다.

### SOCKS5로 네트워크 전체에 접속하기 {#reach-a-whole-network-with-socks5}

터널 하나로 그 컴퓨터의 네트워크에 있는 여러 주소에 접속하려면 **SOCKS5**를 선택하세요. LeapMux가 `127.0.0.1:1080`에 SOCKS5 프록시를 엽니다. 프로그램에 이 프록시를 설정하세요. 예를 들면 다음과 같습니다.

```bash
curl --proxy socks5h://127.0.0.1:1080 http://intranet.example.com/
```

## 셸에서 {#from-a-shell}

내 컴퓨터에 `leapmux` 명령이 있어야 하고, 로그인되어 있어야 합니다. [명령줄 사용하기](/docs/cli/cli-guide/)를 참고하세요. `db-box`는 사용하는 컴퓨터의 이름으로 바꾸세요.

```bash
leapmux tunnel forward 5432:127.0.0.1:5432 --worker name:db-box
```

세 부분은 차례로 내 컴퓨터의 포트, 다른 컴퓨터가 연결할 주소, 그 주소의 포트입니다. 터널은 `Ctrl+C`를 누를 때까지 열려 있습니다. 첫 번째 포트를 `0`으로 지정하면 LeapMux가 비어 있는 포트를 골라 출력합니다.

SSH 설정에 있는 컴퓨터를 쓰려면 `--worker` 대신 `--ssh <host>`를 사용하세요.

포트는 내 컴퓨터의 프로그램에만 열려 있습니다. 네트워크 전체에 열려면 `0.0.0.0:8080:127.0.0.1:3000`처럼 앞에 주소를 붙이세요. 터널에는 비밀번호가 없으므로, 이렇게 하면 네트워크에 있는 누구나 서비스를 사용할 수 있습니다.

### LeapMux를 통해 SSH 사용하기 {#use-ssh-through-leapmux}

`leapmux tunnel connect`는 내 컴퓨터에 포트를 열지 않고 프로그램을 다른 컴퓨터의 포트에 직접 연결합니다. 내 컴퓨터에서 `build-box`에 직접 접속할 수 없더라도, 다음 명령으로 그 컴퓨터의 SSH 서버에 로그인할 수 있습니다.

```bash
ssh -o ProxyCommand="leapmux tunnel connect %h:%p --worker name:build-box" alice@127.0.0.1
```

연결을 여는 쪽이 `build-box`이므로, 여기에서 `127.0.0.1`은 그 컴퓨터 자신입니다.

## LeapMux의 탭에서 {#from-a-tab-in-leapmux}

탭 안의 에이전트나 스크립트도 같은 명령을 실행할 수 있습니다. 이때 포트는 내 컴퓨터가 아니라 탭을 실행하는 컴퓨터에 열립니다. 내 컴퓨터에 포트를 열려면 LeapMux 밖의 셸에서 명령을 실행하세요.

- 그 컴퓨터의 프로그램만 포트를 사용할 수 있습니다. LeapMux는 `0.0.0.0` 같은 주소를 거부합니다.
- `--worker`가 없으면 터널은 탭의 컴퓨터로 연결됩니다.
- 명령이 끝나거나 탭이 닫히면 터널도 종료됩니다.

**Workers** 섹션에서는 터널이 연결되는 컴퓨터 아래에 터널이 표시됩니다. 그곳에서 터널을 종료하려면 터널을 마우스 오른쪽 버튼으로 클릭하고 **Stop…**\ 을 선택하세요.

## 문제가 생기면 {#if-something-goes-wrong}

- **LeapMux가 포트를 열 수 없음:** 내 컴퓨터의 다른 프로그램이 이 포트를 쓰고 있습니다. **Bind port**에 다른 포트를 지정하거나, 명령의 첫 번째 숫자를 바꾸세요.
- **터널은 열렸지만 프로그램이 응답을 받지 못함:** 서비스가 실행되고 있지 않거나 다른 주소를 사용합니다. 그 컴퓨터의 터미널에서 확인하세요.
- **"Stopped. Worker key changed.":** **Verify Worker Key**를 클릭하고, 수락하기 전에 [컴퓨터의 키를 확인하세요](/docs/machines/workers/#when-the-key-of-a-machine-changed).

## 관련 문서 {#related}

- [SSH로 컴퓨터 추가하기](/docs/machines/ssh-hosts/): 먼저 다른 컴퓨터를 연결합니다.
- [터널 명령](/docs/reference/commands/workers-and-events/#leapmux-tunnel): 모든 플래그를 확인합니다.
- [암호 기술](/docs/security/cryptography/): 터널이 다른 컴퓨터의 키를 확인하는 방법을 알아봅니다.
