---
title: "LeapMux와 Paseo"
description: "코딩 에이전트를 위한 오픈 소스 환경인 Paseo와 LeapMux를 비교합니다. 계정, 릴레이, SSH, 에이전트, 각 도구가 더 적합한 경우를 설명합니다."
weight: 6
source_blob: df5df93fee28bc5b0f27f92b588f75dc503f86c7
---

Paseo는 코딩 에이전트를 위한 오픈 소스 개발 환경입니다. 코드가 있는 컴퓨터에서 데몬이 실행되고, 데스크톱 앱, 웹 앱, 휴대폰 앱, 명령줄이 이 데몬에 연결합니다. Paseo는 여기에서 비교하는 도구 중 LeapMux와 가장 비슷합니다. 두 도구 모두 사용자가 선택한 컴퓨터에서 에이전트를 실행하고, 종단간 암호화된 트래픽을 전달하는 릴레이를 갖추고 있습니다.

이 페이지의 Paseo에 관한 설명은 {{< compare-checked >}} 기준으로 Paseo의 사이트, 문서, 저장소에 실린 내용을 바탕으로 합니다.

## 가장 큰 차이 {#the-main-difference}

Paseo는 사용자의 기기를 하나 이상의 데몬에 연결합니다. 데몬 하나에 여러 계정을 둘 수 있으며, 팀원을 제한된 권한으로 초대할 수 있습니다. 한 데몬의 모든 계정은 그 데몬의 workspace를 공유합니다. 별도 프로그램인 Paseo Hub는 GitHub, Linear, Slack, Discord, 웹훅을 통해, 또는 정해진 일정에 따라 에이전트를 시작합니다. Paseo에는 편집기, diff 코멘트, 풀 리퀘스트, 음성, 플러그인 기능도 있습니다.

LeapMux는 컴퓨터 한 대에서 쓰거나 SSH로 연결할 수 있는 컴퓨터를 쓸 때 별도의 서버가 필요하지 않습니다. NAT 뒤에 있는 컴퓨터를 쓰거나 여러 사람이 쓰려면 서버 하나를 직접 호스팅합니다. 사용자의 기기와 에이전트를 실행하는 컴퓨터가 이 서버에 연결하고, 각자 로그인해서 자신만의 비공개 workspace를 사용합니다. LeapMux에는 파일 뷰어가 있지만 편집기는 없으며, 플러그인도 없습니다. 웹 브라우저에서도 작동하는 브라우저 탭, 저장되는 보고서, 플로팅 창이 있습니다.

두 도구 모두 사용 통계를 전송하지 않습니다.

## 개념 대응 관계 {#how-the-concepts-map}

{{< compare-table tool="paseo" >}}

## Paseo가 적합한 경우 {#choose-paseo-when}

- 더 많은 에이전트가 필요한 경우. Paseo에는 기본 제공 에이전트 11종, ACP 에이전트 37종 이상이 담긴 카탈로그, 사용자 지정 제공자가 있습니다. LeapMux는 에이전트 {{< agent-provider-count >}}종을 지원합니다.
- 음성 입력과 푸시 알림을 갖춘 iOS와 Android용 네이티브 앱이 필요한 경우. LeapMux에는 휴대폰 앱이 없으며, 휴대폰 브라우저에서 사용할 수 있습니다.
- 아무것도 호스팅하지 않고 원격으로 접속하려는 경우. Paseo는 계정이 필요 없는 릴레이를 운영합니다.
- 팀원이 같은 workspace를 보고 사용하게 하려는 경우. LeapMux의 workspace는 항상 비공개입니다.
- 편집기, diff 코멘트, 풀 리퀘스트를 에이전트와 같은 창에서 쓰고 싶은 경우.
- GitHub, Linear, Slack, Discord를 통해, 또는 정해진 일정에 따라 시작되는 에이전트가 필요하거나, 플러그인 또는 TypeScript SDK가 필요한 경우.
- 새 worktree를 만들 때 설정 스크립트를 실행하거나, `.env`처럼 Git이 무시하는 파일을 새 worktree에 넣어야 하는 경우. LeapMux는 Git에 있는 내용만으로 worktree를 만듭니다.
- 오픈 소스 라이선스가 필요한 경우. Paseo는 Apache 2.0 라이선스를 사용하고, LeapMux는 [소스 공개(source-available)](/docs/reference/legal/) 소프트웨어입니다.

## LeapMux가 적합한 경우 {#choose-leapmux-when}

- NAT 뒤에 있는 컴퓨터에 연결할 때, 직접 호스팅하는 릴레이를 기본으로 쓰려는 경우. Paseo에서도 직접 호스팅하는 릴레이를 쓸 수 있지만, 기본값은 Paseo가 운영하는 릴레이입니다. Paseo를 새로 설치하면 릴레이는 꺼져 있습니다.
- 여러 사람이 서버 하나를 함께 쓰면서, 자신만의 비공개 workspace를 쓰고 패스키나 회사의 로그인 시스템 같은 방식으로 각자 따로 로그인하려는 경우.
- 추가할 컴퓨터에 도구를 먼저 설치하지 않고도 SSH로 컴퓨터를 추가하려는 경우. Paseo에서 SSH를 쓰려면 해당 컴퓨터에 데몬을 직접 설치하고 시작해 두어야 합니다.
- 웹 브라우저나 휴대폰에서 사용자와 에이전트가 함께 제어하는 브라우저 탭이 필요한 경우. Paseo의 브라우저 탭은 데스크톱 앱에서만 작동합니다.
- 미래의 양자 컴퓨터에도 대비하는 키 교환이 필요한 경우. LeapMux는 하이브리드 양자 내성 핸드셰이크를 사용하고, Paseo의 릴레이는 X25519를 사용합니다. 자세한 내용은 [암호 기술](/docs/security/cryptography/)에 나와 있습니다.
- 에이전트마다 어떤 기능이 작동하는지 시작하기 전에 알고 싶은 경우. [에이전트 기능 매트릭스](/docs/reference/agent-feature-matrix/)의 각 칸은 E2E 테스트를 통과해 검증된 내용입니다.

## Paseo에서 옮겨 오기 {#move-from-paseo}

Paseo의 worktree는 일반적인 Git worktree이므로, LeapMux에서 그대로 열 수 있습니다. 옮기는 방법은 [tmux나 다른 도구에서 옮겨 오기](/docs/getting-started/migrating/)에 나와 있습니다.
