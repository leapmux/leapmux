---
title: "에이전트 기능 매트릭스"
description: "LeapMux의 코딩 에이전트를 한 표에서 비교합니다. 에이전트마다 작동하는 기능과 작동하지 않는 기능, 그리고 LeapMux가 에이전트를 찾을 때 확인하는 명령을 보여 줍니다."
type: docs
weight: 3
llms_full: false
source_blob: 105dbbc500b5620ce576660348150ee8dfc22b0e
---

이 페이지에서는 LeapMux의 기능 중 어떤 것이 각 코딩 에이전트에서 작동하는지 보여 줍니다. LeapMux는 코딩 에이전트 {{< agent-provider-count >}}종을 지원합니다. 모든 에이전트에 채팅이 있으며, 작업하는 동안 도구 호출이 채팅에 표시됩니다.

{{< agent-logos >}}

에이전트 하나만 보려면 [Claude Code](/agents/claude-code/)나 [Codex](/agents/codex/)처럼 해당 에이전트의 페이지를 여세요. 각 페이지에는 설정 단계, 새 에이전트의 권한 모드, 그 에이전트의 제한 사항이 있습니다. 전체 목록은 [지원하는 에이전트](/agents/)에 있습니다.

## 매트릭스를 읽는 방법 {#how-to-read-the-matrix}

- 각 칸의 기호는 기능이 작동하는지를 나타냅니다. 기호의 의미는 첫 번째 표 위의 범례에서 설명합니다.
- 기능의 이름을 클릭하면 표 아래에서 그 기능의 정의를 읽을 수 있습니다.
- `†`를 클릭하면 그 에이전트에 대한 참고 사항이나, 그 에이전트의 해당 기능에 대한 참고 사항을 읽을 수 있습니다.

각 칸의 지원 여부는 LeapMux의 메인테이너가 표시하며, 자동화된 E2E 테스트가 이를 뒷받침합니다. 제한 사항이 에이전트의 특정 버전에만 해당하면 참고 사항에 그 버전이 나와 있습니다.

## 기능 매트릭스 {#feature-matrix}

{{< matrix >}}

## LeapMux가 찾는 명령 {#commands-that-leapmux-looks-for}

에이전트를 실행하는 컴퓨터에 다음 명령 중 하나가 있으면 LeapMux가 launcher에 해당 에이전트를 표시합니다. 각 에이전트의 이름을 클릭하면 그 에이전트의 페이지로 이동합니다.

{{< agent-commands >}}

LeapMux는 로그인 셸을 통해 명령을 찾으므로, 셸 프로필에서 설정한 명령도 찾을 수 있습니다. 에이전트가 표시되지 않으면 [에이전트와 터미널 문제 해결하기](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher)를 참고하세요.
