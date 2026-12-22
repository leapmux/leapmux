---
title: "LeapMux와 Herdr"
description: "LeapMux를 코딩 에이전트를 위한 오픈 소스 앱이자 멀티플렉서인 Herdr와 비교합니다. 채팅과 터미널, 릴레이와 SSH의 차이, 각 도구가 더 적합한 경우를 설명합니다."
weight: 3
source_blob: 136d56d0c3b2e8554c47a2eb33e291105f50d33e
---

Herdr는 터미널에서 실행되는 코딩 에이전트를 위한 오픈 소스 프로그램 모음입니다. Herdr 앱은 네이티브 데스크톱 앱입니다. Herdr TUI는 더 먼저 나온 별도 프로그램이며, 터미널 안에서 실행됩니다. LeapMux도 비슷한 일을 하지만 방식이 다릅니다. LeapMux는 각 에이전트의 프로토콜로 통신하고, 직접 호스팅하는 릴레이를 통해 NAT 뒤에 있는 컴퓨터에 연결합니다.

이 페이지의 Herdr에 관한 설명은 {{< compare-checked >}} 기준으로 Herdr의 사이트, 문서, 저장소에 실린 내용을 바탕으로 합니다.

## 가장 큰 차이 {#the-main-difference}

Herdr는 각 에이전트를 실제 터미널에서 실행하고, 에이전트의 인터페이스를 그대로 유지합니다. 다른 컴퓨터에는 SSH로 연결하며, 계정도 릴레이도 필요하지 않습니다. 에이전트가 Herdr 앱의 레이아웃, 패널, 메뉴를 다시 작성할 수도 있습니다.

LeapMux는 모든 에이전트를 하나의 채팅 인터페이스로 보여 줍니다. 각 수정의 diff를 표시하고, 승인 기능이 있는 에이전트의 승인 요청도 표시합니다. LeapMux도 계정 없이 SSH로 다른 컴퓨터에 연결합니다. NAT 뒤에 있는 컴퓨터는 사용자가 직접 호스팅하는 릴레이 서버로 아웃바운드 연결을 맺습니다. 릴레이를 거치는 트래픽은 종단간 암호화되며, 그래도 릴레이가 볼 수 있는 정보는 [신뢰 모델](/docs/security/trust-model/)에 나와 있습니다.

두 도구 모두 SSH 호스트를 대신 설정해 주며, 사용자의 컴퓨터가 절전 모드로 전환되어도 에이전트를 SSH 호스트에서 계속 실행합니다.

## 개념 대응 관계 {#how-the-concepts-map}

{{< compare-table tool="herdr" >}}

## Herdr가 적합한 경우 {#choose-herdr-when}

- 각 에이전트를 원래의 터미널 인터페이스 그대로 쓰고 싶은 경우.
- 확인이 필요한 에이전트의 목록과 받아쓰기 기능을 갖춘 iPhone, iPad, Android용 앱이 필요한 경우. LeapMux에는 휴대폰 앱이 없으며, 휴대폰의 브라우저에서 사용합니다.
- 중간에 서버 없이 휴대폰에서 각 컴퓨터로 SSH를 통해 직접 연결하려는 경우. 휴대폰에서 LeapMux를 쓰려면 LeapMux 서버의 웹 주소로 접속합니다.
- 에이전트가 작성하는 레이아웃과 mod, 또는 Herdr TUI의 플러그인으로 클라이언트 자체를 바꾸고 싶은 경우.
- 오픈 소스 라이선스가 필요한 경우. Herdr는 Apache 2.0 라이선스를 사용하고, LeapMux는 [소스 공개(source-available)](/docs/reference/legal/) 소프트웨어입니다.

## LeapMux가 적합한 경우 {#choose-leapmux-when}

- 에이전트 {{< agent-provider-count >}}종을 하나의 채팅 인터페이스로 쓰면서, diff를 인용해 에이전트에 보내고 싶은 경우.
- 에이전트가 NAT 뒤에 있는 컴퓨터에서 실행되고, 그 컴퓨터에 SSH 포트를 열고 싶지 않은 경우.
- 지금 쓰는 컴퓨터에 아무것도 설치하지 않고 브라우저에서 전체 인터페이스를 쓰려는 경우.
- 여러 사람이 서버 하나를 함께 쓰면서, 각자 따로 로그인하고 자신만의 비공개 workspace를 쓰려는 경우.
- 사용자와 에이전트가 함께 제어하는 브라우저 탭과, [artifact](/docs/workspace/artifacts/)로 남는 보고서가 필요한 경우.
- 에이전트의 답변에 JSON 스키마를 요구하는 스크립트가 필요한 경우. 에이전트를 기다리고 JSON을 출력하는 명령은 두 도구에 모두 있습니다.
- 사용 통계가 전송되지 않기를 원하는 경우. Herdr 앱은 끄지 않으면 하루에 한 번 익명 보고를 전송하지만, LeapMux는 사용 통계를 전혀 전송하지 않습니다.

## Herdr에서 옮겨 오기 {#move-from-herdr}

Herdr의 worktree는 일반적인 Git worktree이므로, LeapMux에서 그대로 열 수 있습니다. 옮기는 단계는 [tmux나 다른 도구에서 옮겨 오기](/docs/getting-started/migrating/)에 나와 있습니다.
