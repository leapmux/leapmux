---
title: "LeapMux와 cmux"
description: "터미널, 에이전트 채팅, 브라우저 탭을 담은 네이티브 Mac 앱인 cmux와 LeapMux를 비교합니다. 지원 플랫폼, 원격 컴퓨터, 각 도구가 더 적합한 경우를 설명합니다."
weight: 4
source_blob: 11ed6bd1b454d5497b9892908938709ee372de9a
---

cmux는 터미널, 에이전트 채팅, Chromium 브라우저 탭을 담는 네이티브 Mac 앱입니다. LeapMux도 비슷한 일을 하지만 방식이 다릅니다. LeapMux는 웹 인터페이스를 갖춘 서버이며, macOS, Linux, Windows에서 실행됩니다.

이 페이지에서는 cmux.com이 기본 다운로드로 제공하는 버전인 cmux NEXT를 설명합니다. 이 버전은 프리뷰 단계이며 매일 바뀝니다. 이전 버전은 cmux classic이며, 몇 가지 점이 다릅니다. cmux에 관한 설명은 {{< compare-checked >}} 기준으로 cmux의 사이트, 문서, 저장소에 실린 내용을 바탕으로 합니다.

## 가장 큰 차이 {#the-main-difference}

cmux는 모든 기능을 Mac의 앱 하나에 담습니다. 어떤 에이전트든 별도의 터미널에서 실행됩니다. Agent Client Protocol(ACP)을 지원하는 에이전트는 도구 호출과 diff를 보여 주는 채팅으로도 실행할 수 있습니다. cmux는 확인이 필요한 pane마다 테두리를 표시합니다. Chief라는 어시스턴트가 에이전트를 시작하고 지켜볼 수도 있습니다.

LeapMux는 인터페이스를 컴퓨터와 분리합니다. 데스크톱 앱과 모든 브라우저에서 같은 인터페이스를 사용합니다. 에이전트는 사용자의 컴퓨터, SSH 호스트, 또는 NAT 뒤에 있는 컴퓨터에서 실행됩니다. NAT 뒤에 있는 컴퓨터는 사용자가 직접 호스팅하는 릴레이 서버로 아웃바운드 연결을 맺습니다. LeapMux는 지원하는 모든 에이전트를 하나의 채팅 인터페이스로 보여 줍니다.

두 도구 모두 Git worktree를 만들고, SSH로 원격 컴퓨터를 설정하며, 에이전트가 제어할 수 있는 브라우저 탭을 보여 줍니다. 또한 두 도구 모두 창을 닫은 뒤에도 에이전트가 계속 실행될 수 있습니다.

## 개념 대응 관계 {#how-the-concepts-map}

{{< compare-table tool="cmux" >}}

## cmux가 적합한 경우 {#choose-cmux-when}

- Mac에서 작업하고 네이티브 앱을 원하는 경우. cmux는 Rust 코어 위에 Swift로 작성되었으며, 기존 Ghostty 설정을 읽습니다.
- Mac에서 Chrome 확장 프로그램과 평소 쓰는 Chrome의 쿠키를 그대로 쓰는 브라우저 탭이 필요한 경우. LeapMux는 에이전트가 있는 컴퓨터에서 브라우저를 실행하며, 쿠키를 가져오지 않습니다.
- 어느 pane을 확인해야 하는지 한눈에 알고 싶은 경우. cmux는 해당 pane에 테두리를 표시합니다. LeapMux는 탭에 점을 표시하고, 사용자의 응답을 기다리는 탭을 왼쪽 사이드바에 목록으로 보여 줍니다.
- 에이전트를 실행할 컴퓨터를 공급업체가 호스팅해 주기를 원하는 경우. cmux는 클라우드 컴퓨터를 판매하지만, LeapMux는 호스팅 서비스를 전혀 제공하지 않습니다.
- iPhone 앱이 필요한 경우. cmux의 앱은 베타 버전입니다. LeapMux에는 휴대폰 앱이 없으며, 휴대폰 브라우저에서 사용할 수 있습니다.
- 오픈 소스 라이선스가 필요한 경우. cmux 앱은 GPL 3.0 이상을 사용합니다. LeapMux는 [소스 공개(source-available)](/docs/reference/legal/) 소프트웨어입니다.

## LeapMux가 적합한 경우 {#choose-leapmux-when}

- Linux나 Windows에서 작업하거나, 브라우저에서 전체 인터페이스를 쓰려는 경우. cmux 앱에는 Mac이 필요합니다. 터미널 프로그램인 `cmux-tui`는 macOS와 Linux에서 실행되며 웹 인터페이스가 있습니다. cmux의 사이트에는 Windows도 나와 있지만, Windows용 빌드는 찾을 수 없었습니다.
- 에이전트가 NAT 뒤에 있는 컴퓨터에서 실행되고, 직접 호스팅하는 릴레이를 통해 어떤 브라우저에서든 그 컴퓨터에 연결하려는 경우. cmux 앱은 SSH나 Tailscale로 컴퓨터에 연결합니다. 별도 프로그램인 `cmux-tui`는 Iroh를 쓰거나, 직접 빌드해서 호스팅하는 암호화된 릴레이를 쓸 수도 있습니다.
- 상용 라이선스 없이 모든 서버 구성 요소를 직접 호스팅하려는 경우. cmux의 서버 소프트웨어는 대부분 BUSL 1.1을 사용합니다. 이 라이선스에서는 직접 호스팅하더라도 운영 환경에서 쓰려면 상용 라이선스가 필요합니다. LeapMux는 회사 내부에서 쓰는 것을 허용합니다.
- 여러 사람이 서버 하나를 함께 쓰면서, 각자 따로 로그인하고 자신만의 비공개 workspace를 쓰려는 경우.
- 새 에이전트가 처음부터 승인을 받도록 하려는 경우. cmux의 새 채팅은 모든 권한이 허용된 상태로 시작하며, 설정 하나로 이를 바꿀 수 있습니다. LeapMux가 승인 기능을 스스로 끄는 경우는 없지만, Pi 같은 [일부 에이전트](/docs/agents/permissions/#what-a-new-agent-can-do)는 승인을 전혀 요청하지 않습니다.
- 지원하는 에이전트 {{< agent-provider-count >}}종에서 각각 어떤 기능이 작동하는지 시작하기 전에 알고 싶은 경우. [에이전트 기능 매트릭스](/docs/reference/agent-feature-matrix/)의 각 칸은 E2E 테스트를 통과해 검증된 내용입니다.

## 함께 사용하기 {#use-both}

cmux를 터미널로 계속 쓰면서, cmux의 pane에서 `leapmux` 명령으로 LeapMux에 연결된 컴퓨터의 에이전트를 시작하고 제어하세요. 이 명령은 어느 터미널에서나 작동합니다. 설치하고 로그인하는 방법은 [명령줄 사용하기](/docs/cli/cli-guide/)를 참고하세요.

## cmux에서 옮겨 오기 {#move-from-cmux}

cmux의 worktree는 일반적인 Git worktree이므로, LeapMux에서 그대로 열 수 있습니다. 옮기는 방법은 [tmux나 다른 도구에서 옮겨 오기](/docs/getting-started/migrating/)에 나와 있습니다.
