---
title: "휴대폰이나 다른 컴퓨터에서 사용하기"
description: "내 컴퓨터에서 실행 중인 LeapMux를 홈 네트워크나 사설 VPN을 통해 휴대폰, 태블릿, 다른 컴퓨터에서 여는 방법을 설명합니다."
type: docs
weight: 6
source_blob: 0d21d61f60fc3b9e2ab30ae8497a808540e3d4a7
---

내 컴퓨터에서 실행 중인 LeapMux를 휴대폰, 태블릿, 다른 컴퓨터에서 열 수 있습니다. 같은 workspace가 표시되고, 그 기기에서 에이전트에 답할 수 있습니다.

이 방법은 내 컴퓨터에서 LeapMux를 실행하는 경우, 즉 Solo 모드의 LeapMux Desktop이나 `leapmux up`을 쓰는 경우에 해당합니다. 이미 서버의 Hub를 쓰고 있다면 다른 기기의 브라우저에서 그 Hub의 주소를 열고 로그인하세요.

`leapmux up`이 서버에서 실행 중이면 주소를 추가하지 않고도 내 컴퓨터에서 열 수 있습니다. 내 컴퓨터에서 `ssh -L 4327:127.0.0.1:4327 <user>@<server>`를 실행하고, 같은 컴퓨터에서 `http://127.0.0.1:4327`을 여세요.

{{< video-clip src="phone-agent" alt="휴대폰 브라우저의 LeapMux를 보여 주는 애니메이션. 에이전트가 어떤 지터 방식을 쓸지 묻고, 사용자가 화면을 두 번 눌러 답합니다. 에이전트는 코드를 편집하고 모듈을 빌드한 다음, 백오프 다이어그램으로 답변을 마무리합니다." caption="휴대폰에서 에이전트의 질문에 답하고 작업을 지켜봅니다." >}}

## 시작하기 전에 {#before-you-start}

- LeapMux가 내 컴퓨터에서 계속 실행되고, 컴퓨터가 깨어 있어야 합니다. [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)을 참고하세요.
- 두 기기가 같은 네트워크에 있어야 합니다. 홈 네트워크이거나, Tailscale이나 WireGuard 같은 사설 VPN입니다. VPN을 쓰면 다른 기기가 어디에 있든 상관없습니다.

{{< callout type="warning" >}}
이 주소에서 로그인하는 사람은 누구나 내 컴퓨터에서 명령을 실행할 수 있습니다. 이 주소는 일반 HTTP를 사용하므로 로그인할 때 비밀번호가 암호화되지 않습니다. 신뢰하는 네트워크에서만 이렇게 하세요. 그 밖의 모든 네트워크에서는 사설 VPN이나 [HTTPS](#use-https)를 사용하세요.
{{< /callout >}}

## LeapMux에 접속할 수 있게 하기 {#make-leapmux-reachable}

LeapMux를 실행하는 컴퓨터에서 다음 단계를 따르세요.

1. **Preferences → Administration → Network Access**를 여세요. 웹 브라우저에서 **Unlock Administration…**\ 이 보이면 먼저 클릭하고 비밀번호를 입력하세요.
2. **Additional addresses** 아래에서 **+ Add Address**를 클릭하세요.
3. 새 행에서 **All interfaces** 메뉴를 열고 내 컴퓨터의 주소 하나를 선택하세요.
   - 홈 네트워크에서 쓰려면 `192.168.1.20` 같은 Wi-Fi나 이더넷 주소를 선택하세요.
   - VPN에서 쓰려면 VPN의 주소를 선택하세요. Tailscale이면 `100.101.102.103` 같은 주소입니다. 그러면 VPN에 있는 기기만 LeapMux에 접속할 수 있습니다.
4. 포트는 `4327` 그대로 두세요.
5. 패널에 **Sign-in password for the “solo” account**가 표시되면 새 비밀번호를 두 번 입력하세요.
6. **Apply**를 클릭하세요. 그러면 주소가 **TCP listeners** 아래에 나타납니다.

**All interfaces**를 선택하면 컴퓨터가 연결되는 모든 네트워크에서 LeapMux에 접속할 수 있게 됩니다. 밖에 들고 다니는 노트북에서는 선택하지 마세요.

모든 웹 브라우저가 이 비밀번호를 요구하며, LeapMux를 실행하는 컴퓨터의 브라우저도 마찬가지입니다. LeapMux Desktop의 창만 비밀번호를 묻지 않습니다.

## 다른 기기에서 LeapMux 열기 {#open-leapmux-on-the-other-device}

1. 휴대폰의 브라우저를 열고 `http://192.168.1.20:4327` 같은 전체 주소를 입력하세요. 많은 브라우저가 HTTPS를 먼저 시도하므로 `http://`도 입력하세요.
2. 사용자 이름 `solo`와 비밀번호로 로그인하세요.

workspace가 표시됩니다. 새 탭, 메시지, 바뀐 레이아웃은 두 기기에 바로 나타납니다.

다른 컴퓨터에서는 웹 브라우저에서 같은 주소를 여세요. LeapMux Desktop을 쓸 수도 있습니다. 시작 화면에서 **Distributed**를 선택하고, **Hub URL**에 주소를 입력한 다음 **Connect**를 클릭하세요. 그런 다음 브라우저로 로그인하세요.

## 휴대폰에서 다른 점 {#what-is-different-on-a-phone}

창의 너비가 768픽셀보다 좁으면 LeapMux는 휴대폰용 레이아웃을 사용합니다. 대부분의 태블릿에서는 일반 레이아웃이 표시됩니다.

- **한 번에 tile 하나:** 분할, 그리드, 플로팅 창은 컴퓨터에서만 보입니다. 같은 tile의 다른 탭을 선택하려면 화면 위쪽에 있는 현재 탭의 이름을 누르세요.
- **사이드바:** 오른쪽으로 스와이프하면 workspace가 열리고, 여기에서 다른 tile의 탭을 찾을 수 있습니다. 왼쪽으로 스와이프하면 파일이 열립니다. 화면 위쪽의 버튼으로도 열 수 있습니다.
- **메뉴:** 탭이나 행을 길게 누르면 메뉴가 열립니다.
- **알림:** LeapMux는 푸시 알림을 보내지 않습니다. 어떤 에이전트가 기다리고 있는지 보려면 페이지를 여세요.

## HTTPS 사용하기 {#use-https}

사설 VPN은 이미 연결을 암호화하므로, VPN 안에서는 HTTPS가 필요하지 않습니다.

HTTPS 주소를 쓰려면 LeapMux 앞에 웹 서버를 두세요. [리버스 프록시](/docs/self-hosting/reverse-proxy/)를 참고하세요. 어디에서나 LeapMux에 접속하거나 다른 사람과 함께 쓰려면 서버에서 [Hub를 운영하세요](/docs/guides/host-a-hub/).

## 접속 차단하기 {#stop-the-access}

**Preferences → Administration → Network Access**를 다시 여세요. 주소 옆의 **×**\ 를 클릭하고 **Apply**를 클릭하세요.

## 문제가 생기면 {#if-something-goes-wrong}

- **휴대폰에서 페이지가 열리지 않음:** 컴퓨터가 깨어 있는지, 두 기기가 같은 네트워크에 있는지, 주소가 `http://`로 시작하는지 확인하세요. 컴퓨터의 방화벽이 `4327` 포트로 들어오는 연결을 허용해야 합니다.
- **주소에 "bind failed"가 표시됨:** 컴퓨터가 더 이상 이 주소를 쓰지 않습니다. 공유기는 언제든지 컴퓨터에 새 주소를 줄 수 있습니다. 이 행을 제거하고 현재 주소를 추가하세요. 공유기 설정에서 고정 주소를 지정하면 이 문제를 막을 수 있습니다.
- **페이지에 "Set a Password to Continue"가 표시됨:** `solo` 계정에 아직 비밀번호가 없습니다. 페이지를 가장 먼저 여는 사람이 비밀번호를 설정할 수 있으므로 즉시 설정하세요.
- **복사가 되지 않음:** 일부 브라우저는 HTTPS를 쓰지 않는 페이지에서 클립보드 접근을 허용하지 않습니다.

## 관련 문서 {#related}

- [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/): 자리를 비운 동안 에이전트를 계속 실행합니다.
- [권한과 승인](/docs/agents/permissions/): 에이전트의 질문에 답합니다.
- [신뢰 모델](/docs/security/trust-model/): 누가 비밀번호를 입력하지 않고 LeapMux를 제어할 수 있는지 알아봅니다.
