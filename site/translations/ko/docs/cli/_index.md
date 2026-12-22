---
title: "명령줄과 스킬"
description: "leapmux 명령으로 셸이나 스크립트에서 LeapMux를 제어하고, 다른 컴퓨터에서 명령을 실행하고, 에이전트가 LeapMux를 직접 사용하게 하는 방법을 알아봅니다."
type: docs
weight: 7
sidebar:
  open: false
source_blob: 23bc55ef60e36e166b289b63088ebaeff948b1e8
---

`leapmux` 명령을 쓰면 앱에서 하는 일을 셸에서도 할 수 있습니다. 터미널이나 스크립트에서 사용합니다. 에이전트도 이 명령을 사용합니다. 예를 들어 다른 에이전트를 시작할 때 씁니다. 처음이라면 [명령줄 사용하기](/docs/cli/cli-guide/)부터 읽어 보세요.

{{< cards >}}
  {{< card link="/docs/cli/cli-guide/" title="명령줄 사용하기" icon="terminal" subtitle="명령을 준비하고, 로그인하고, 첫 명령을 실행하고, 출력을 읽습니다." >}}
  {{< card link="/docs/cli/developer-tools/" title="개발자 도구 설정하기" icon="adjustments" subtitle="각 컴퓨터에 명령, 자동 완성, 스킬을 설치합니다." >}}
  {{< card link="/docs/cli/waits-and-events/" title="에이전트, 터미널, 이벤트 기다리기" icon="refresh" subtitle="에이전트가 준비되면 스크립트를 이어 가고, 응답을 JSON으로 받고, 이벤트에 반응합니다." >}}
  {{< card link="/docs/cli/remote-commands/" title="다른 컴퓨터에서 명령 실행하기" icon="server" subtitle="프로그램을 실행하고, 파일을 복사하고, SSH로 컴퓨터를 사용합니다." >}}
  {{< card link="/docs/cli/inside-a-tab/" title="탭 안에서 쓰는 명령" icon="template" subtitle="탭이 명령에 제공하는 것과 임시 파일을 두는 위치를 알아봅니다." >}}
  {{< card link="/docs/cli/agent-browser/" title="에이전트가 브라우저를 사용하게 하기" icon="globe-alt" subtitle="페이지를 열고, 읽고, 클릭하고, 입력하고, 결과를 확인합니다." >}}
  {{< card link="/docs/cli/agent-skills/" title="Agent Skills" icon="sparkles" subtitle="에이전트 하나가 작업을 나누고, 검토를 요청하고, 다른 에이전트에 작업을 넘기게 합니다." >}}
{{< /cards >}}

플래그, 종료 코드, 변수를 찾아보려면 [명령 참조](/docs/reference/commands/)와 [CLI 참조](/docs/reference/cli-reference/)를 이용하세요.
