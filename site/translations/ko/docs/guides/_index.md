---
title: "가이드"
description: "작업 하나를 처음부터 끝까지 진행합니다. 에이전트 병렬 실행, 변경 사항 검토, 페이지 수정, 합친 작업 검증, CI에서 에이전트 실행, Hub 운영, 앱 만들기를 다룹니다."
type: docs
weight: 2
sidebar:
  open: false
source_blob: f51327a481879741b39d5972c5bdad6b04e2d2fe
---

각 가이드에서는 작업 하나를 처음부터 끝까지 진행합니다. 아직 LeapMux에서 에이전트를 시작해 보지 않았다면 [빠른 시작](/docs/getting-started/quick-start/)부터 진행하세요.

## 에이전트와 작업하기 {#work-with-your-agents}

{{< cards >}}
  {{< card link="/docs/guides/parallel-agents/" title="에이전트를 병렬로 실행하기" icon="view-grid" subtitle="작업 하나를 두 에이전트에 나누어 맡기고, 각자의 워크트리에서 나온 결과를 병합합니다." >}}
  {{< card link="/docs/guides/review-a-change/" title="변경 사항을 검토하고 의견 보내기" icon="document-text" subtitle="diff를 읽고, 특정 줄에 의견을 달아 에이전트에 보낸 다음, 커밋합니다." >}}
  {{< card link="/docs/guides/fix-a-page-element/" title="페이지 요소를 선택해 고치기" icon="globe-alt" subtitle="개발 서버에서 잘못된 부분을 클릭하고 에이전트에 보냅니다." >}}
  {{< card link="/docs/guides/second-opinion-review/" title="다른 에이전트의 의견 듣기" icon="users" subtitle="다른 회사의 에이전트가 변경 사항을 검토하게 합니다." >}}
  {{< card link="/docs/guides/verify-parallel-work/" title="병합하기 전에 병렬 작업 검증하기" icon="check-circle" subtitle="여러 브랜치의 변경 사항을 합쳐서 테스트합니다. 브랜치는 그대로 유지됩니다." >}}
{{< /cards >}}

## 자동화와 운영 {#automate-and-host}

{{< cards >}}
  {{< card link="/docs/automations/create-an-automation/" title="자동화 만들기" icon="clock" subtitle="내 컴퓨터에서 일정에 따라 또는 검사가 실패할 때 에이전트를 실행합니다." >}}
  {{< card link="/docs/guides/automations-and-roles/" title="역할로 반복 작업 자동화하기" icon="sparkles" subtitle="저장소 역할, 시작 기본값, 공유 메모리, 자동화를 조합해 CI, 요약, 풀 리퀘스트 분류를 처리합니다." >}}
  {{< card link="/docs/guides/run-in-ci/" title="CI에서 에이전트 실행하기" icon="refresh" subtitle="CI 작업에서 내 컴퓨터로 빌드하고 에이전트의 검토를 받습니다." >}}
  {{< card link="/docs/guides/host-a-hub/" title="내 서버에서 Hub 운영하기" icon="server" subtitle="빈 Linux 서버에서 시작해 HTTPS, 관리자 계정, Worker 두 개까지 설정합니다." >}}
  {{< card link="/docs/guides/build-an-app/" title="LeapMux를 활용한 앱 만들기" icon="code" subtitle="앱을 등록하고, 토큰을 받고, 첫 호출을 보냅니다." >}}
{{< /cards >}}
