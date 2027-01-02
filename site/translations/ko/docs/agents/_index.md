---
title: "에이전트"
description: "LeapMux에서 코딩 에이전트를 사용하는 방법을 설명합니다. 에이전트 시작, 채팅, 메시지 대기열 등록, 승인 요청 응답, 다시 시작과 분기, 비용 확인을 다룹니다."
type: docs
weight: 3
sidebar:
  open: false
source_blob: 38c0fcf488f4e4eb8fbda05614fd6d0da57c37a8
---

에이전트 탭은 Claude Code나 Codex 같은 코딩 에이전트의 실제 명령줄 프로그램을 실행합니다. LeapMux는 에이전트의 대화, 도구 호출, 질문을 보여 줍니다. 에이전트는 컴퓨터에 이미 설치된 프로그램과 로그인 정보를 그대로 사용합니다.

LeapMux는 에이전트 {{< agent-provider-count >}}종을 지원합니다. 각 에이전트를 설정하는 방법과 사용할 수 있는 기능은 [에이전트 페이지](/agents/)에서 확인할 수 있습니다.

{{< cards >}}
  {{< card link="/docs/agents/start-an-agent/" title="에이전트 시작하기" icon="play" subtitle="폴더, 에이전트, 모델을 선택하고 첫 메시지를 보냅니다." >}}
  {{< card link="/docs/agents/chat/" title="에이전트와 채팅하기" icon="chat" subtitle="파일을 보내고, 에이전트를 중단하고, 작업 내용을 읽고, 모델을 바꿉니다." >}}
  {{< card link="/docs/agents/side-chats/" title="사이드 채팅에서 질문하기" icon="question-mark-circle" subtitle="대화는 그대로 두고 코드나 답변에 관해 질문합니다." >}}
  {{< card link="/docs/agents/input-queue/" title="메시지 대기열, 예약, 작업 중 지시" icon="clock" subtitle="에이전트가 작업하는 동안 메시지를 바로 또는 나중에 보냅니다." >}}
  {{< card link="/docs/agents/permissions/" title="권한과 승인" icon="shield-check" subtitle="에이전트가 묻는 이유를 알아보고, 더 자주 또는 덜 자주 묻게 합니다." >}}
  {{< card link="/docs/agents/restart-and-fork/" title="다시 시작, 재개, 분기" icon="refresh" subtitle="새 버전을 불러오거나, 이전 세션을 이어 가거나, 다른 방향을 시도합니다." >}}
  {{< card link="/docs/agents/transcript-navigation/" title="긴 채팅에서 원하는 위치 찾기" icon="view-list" subtitle="프롬프트, 오류 또는 첫 번째 새 메시지로 이동합니다." >}}
  {{< card link="/docs/agents/usage/" title="사용량과 한도" icon="chart-bar" subtitle="토큰과 비용, 요금제의 한도를 확인합니다." >}}
  {{< card link="/docs/agents/hermes-gateway/" title="Hermes 게이트웨이 다시 시작하기" icon="server" subtitle="Hermes 탭을 실행하는 서비스를 다시 시작합니다." >}}
{{< /cards >}}
