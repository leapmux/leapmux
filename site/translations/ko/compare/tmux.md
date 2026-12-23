---
title: "LeapMux와 tmux"
description: "코딩 에이전트를 실행하는 도구로 LeapMux와 tmux를 비교합니다. 채팅, diff, worktree를 갖춘 workspace와 일반 터미널의 차이, 각 도구가 더 적합한 경우를 설명합니다."
weight: 1
source_blob: f1944155640dbb3441fe8fbc8124641e67c80365
---

`tmux`는 터미널 멀티플렉서입니다. 컴퓨터에서 셸이 종료되지 않도록 유지해 주며, 많은 사람이 pane마다 코딩 에이전트를 하나씩 실행합니다. LeapMux는 코딩 에이전트를 위한 workspace이며, 에이전트별 채팅, diff, Git worktree를 제공합니다.

이 페이지의 `tmux`에 관한 설명은 {{< compare-checked >}} 기준으로 공식 매뉴얼과 저장소에 실린 내용을 바탕으로 합니다.

## 가장 큰 차이 {#the-main-difference}

`tmux`는 각 프로그램의 터미널을 보여 주지만, 그 프로그램이 무엇인지는 알지 못합니다. 벨을 울린 창(window)을 표시할 수는 있습니다. 개발 버전에서는 에이전트가 OSC 7501 프로토콜로 상태를 보고하면 `blocked` 같은 상태도 표시할 수 있습니다.

LeapMux는 각 에이전트의 고유 프로토콜로 통신합니다. 그래서 채팅과 각 수정의 diff를 보여 주고, 승인 기능이 있는 에이전트의 승인 요청도 표시합니다. 에이전트가 작업 중인지 사용자를 기다리는지 알 수 있으며, 기다리는 에이전트를 목록으로 보여 줍니다.

## 개념 대응 관계 {#how-the-concepts-map}

{{< compare-table tool="tmux" >}}

매일 쓰는 키와 명령은 [매일 하는 tmux 작업](/docs/getting-started/migrating/#your-daily-tmux-tasks)을 참고하세요.

## tmux가 적합한 경우 {#choose-tmux-when}

- 앱도 웹 페이지도 없이, 거의 모든 Unix 컴퓨터에 설치할 수 있는 작은 도구가 필요한 경우.
- SSH로 연결한 터미널에서 작업하며, 그 밖에는 아무것도 필요하지 않은 경우.
- 에이전트를 한두 개만 실행하며, 에이전트 자체의 터미널 인터페이스로 충분한 경우.
- 오랫동안 안정적으로 쓰여 온 도구가 필요한 경우. LeapMux는 정식 출시 전 소프트웨어입니다.
- 허용적(permissive) 오픈 소스 라이선스가 필요한 경우. `tmux`는 ISC 라이선스를 사용하고, LeapMux는 [소스 공개(source-available)](/docs/reference/legal/) 소프트웨어입니다.

## LeapMux가 적합한 경우 {#choose-leapmux-when}

- 여러 에이전트를 실행하다 보니 어느 에이전트가 응답을 기다리는지 놓치는 경우.
- LeapMux가 에이전트마다 Git worktree를 만들고, 커밋하지 않은 작업을 삭제하기 전에 경고해 주기를 원하는 경우.
- 모든 에이전트의 diff를 하나의 인터페이스에서 읽고, diff의 줄을 인용해 에이전트에 보내고 싶은 경우.
- 에이전트가 NAT 뒤에 있는 컴퓨터에서 실행되고, SSH 포트를 열고 싶지 않은 경우.
- 컴퓨터에서든 휴대폰에서든 브라우저로 에이전트에 접속하려는 경우.
- 에이전트를 기다리고, 그 답변을 화면이 아니라 JSON으로 읽는 스크립트가 필요한 경우.

## 함께 사용하기 {#use-both}

LeapMux의 터미널 탭은 완전한 터미널이므로, 그 안에서 `tmux`를 시작할 수 있습니다. 오래 걸리는 셸 작업에는 `tmux` 세션을 계속 쓰고, 에이전트는 LeapMux 탭으로 실행하세요.

## tmux에서 옮겨 오기 {#move-from-tmux}

옮기는 방법은 [tmux나 다른 도구에서 옮겨 오기](/docs/getting-started/migrating/)에 나와 있습니다. `tmux`에서 에이전트와 나누던 대화를 이어 갈 수 있습니다.
