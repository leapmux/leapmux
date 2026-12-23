---
title: "비교"
description: "LeapMux를 tmux, Orca, Herdr, cmux, T3 Code, Paseo와 비교합니다. 각 도구의 특징과 실행할 수 있는 에이전트 수, 각 도구가 더 적합한 경우를 설명합니다."
breadcrumbs: false
cascade:
  type: docs
source_blob: 324ea5122a03ff9993096acada021f8e87c87197
---

코딩 에이전트를 병렬로 실행하는 도구는 LeapMux 외에도 여럿 있습니다. 이 섹션에서는 LeapMux를 그중 여섯 가지와 비교합니다. 각 페이지에는 다른 도구가 더 적합한 경우도 나와 있습니다.

{{< cards >}}
  {{< card link="/compare/tmux/" title="LeapMux와 tmux" icon="terminal" subtitle="많은 사람이 에이전트를 실행할 때 쓰는 터미널 멀티플렉서입니다." >}}
  {{< card link="/compare/orca/" title="LeapMux와 Orca" icon="view-grid" subtitle="Git worktree에서 에이전트를 병렬로 실행하는 오픈 소스 데스크톱 앱입니다." >}}
  {{< card link="/compare/herdr/" title="LeapMux와 Herdr" icon="collection" subtitle="터미널에서 에이전트를 실행하는 오픈 소스 앱이자 터미널 멀티플렉서입니다." >}}
  {{< card link="/compare/cmux/" title="LeapMux와 cmux" icon="desktop-computer" subtitle="터미널, 에이전트 채팅, 브라우저 탭을 담은 네이티브 Mac 앱입니다." >}}
  {{< card link="/compare/t3-code/" title="LeapMux와 T3 Code" icon="chat-alt-2" subtitle="데스크톱, 웹, 휴대폰에서 에이전트를 쓰는 오픈 소스 인터페이스입니다." >}}
  {{< card link="/compare/paseo/" title="LeapMux와 Paseo" icon="device-mobile" subtitle="데스크톱, 웹, 휴대폰에서 에이전트를 쓰는 오픈 소스 환경입니다." >}}
{{< /cards >}}

## 간단한 결론 {#the-short-answer}

직접 소유한 여러 컴퓨터에서 에이전트를 실행하고, 그중 일부가 NAT 뒤에 있으며, 릴레이를 직접 호스팅하려면 **LeapMux**를 선택하세요. 여러 사람이 서버 하나를 함께 쓰면서 각자 따로 로그인하고 자신만의 비공개 workspace를 쓰는 경우에도 LeapMux가 적합합니다.

다음과 같은 경우에는 다른 도구가 더 적합합니다.

- **오픈 소스 라이선스가 필요한 경우.** 여섯 도구의 앱은 모두 오픈 소스 라이선스를 사용합니다. LeapMux는 소스 공개(source-available) 소프트웨어입니다.
- **네이티브 휴대폰 앱이 필요한 경우.** Orca, Herdr, cmux, T3 Code, Paseo에는 휴대폰 앱이 있으며, 그중 Orca와 cmux의 앱은 베타 버전입니다. LeapMux는 휴대폰의 브라우저에서 사용할 수 있습니다.
- **풀 리퀘스트와 편집기를 에이전트와 함께 쓰려는 경우.** Orca, T3 Code, Paseo에는 둘 다 있습니다. LeapMux에는 둘 다 없으며, 풀 리퀘스트는 에이전트나 `gh`로 엽니다.
- **새 worktree를 만들 때마다 설정 스크립트를 실행하려는 경우.** Orca, T3 Code, Paseo는 설정 스크립트를 실행합니다. Orca와 Paseo는 `.env`처럼 Git이 무시하는 파일도 복사합니다. LeapMux는 Git에 있는 내용만으로 worktree를 만듭니다.
- **사용자 커뮤니티가 크고 완성된 제품이 필요한 경우.** LeapMux는 정식 출시 전 소프트웨어이며 자주 바뀝니다.

## 에이전트 수 {#the-number-of-agents}

LeapMux는 에이전트 {{< agent-provider-count >}}종을 채팅 화면으로 지원하며, [에이전트 기능 매트릭스](/docs/reference/agent-feature-matrix/)의 각 칸은 자동화된 E2E 테스트로 검증된 내용입니다. 그 밖의 명령줄 에이전트는 모두 터미널 탭에서 실행할 수 있습니다. 더 많은 에이전트를 지원하는 도구도 있습니다.

- Orca는 에이전트 42종을 설정해 주며, 그중 20종에는 구조화된 채팅을 제공합니다.
- Paseo에는 기본 제공 에이전트 11종과, Agent Client Protocol(ACP)을 지원하는 에이전트 37종 이상이 담긴 카탈로그가 있습니다.
- T3 Code에는 기본 제공 에이전트가 9종 있으며, ACP 레지스트리에 있는 에이전트라면 무엇이든 실행합니다.
- Herdr, cmux, `tmux`는 터미널에서 어떤 에이전트든 실행합니다. Herdr의 터미널 앱은 에이전트 27종의 상태를 표시하고, cmux는 ACP를 지원하는 에이전트를 채팅으로 표시합니다.

## 각 도구의 특징 {#what-each-tool-is}

{{< compare-table >}}

다른 도구에 관한 설명은 {{< compare-checked >}} 기준으로 각 도구의 사이트, 문서, 저장소에 실린 내용을 옮긴 것입니다. 이 제품들은 계속 바뀌므로, 결정하기 전에 해당 사이트를 확인하세요.

## 다음 단계 {#next-steps}

- [빠른 시작](/docs/getting-started/quick-start/): 약 5분 만에 에이전트 두 개를 나란히 실행합니다.
- [tmux나 다른 도구에서 옮겨 오기](/docs/getting-started/migrating/): 하던 작업을 그대로 가져옵니다.
- [신뢰 모델](/docs/security/trust-model/): 릴레이가 볼 수 있는 것과 볼 수 없는 것을 확인합니다.
