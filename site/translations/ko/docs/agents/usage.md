---
title: "사용량과 한도"
description: "에이전트 구독 한도가 얼마나 남았는지, 에이전트가 토큰을 얼마나 사용했는지, API 가격으로 비용이 얼마인지 모든 컴퓨터에 걸쳐 한 화면에서 확인하는 방법을 설명합니다."
type: docs
weight: 7
source_blob: 8171f6c98a1a698fa588d81eae0e2d5b88e52291
---

**Usage** 화면에서는 두 가지를 확인할 수 있습니다. 구독 한도가 얼마나 남았는지, 그리고 에이전트가 토큰을 얼마나 사용했는지 보여 줍니다. LeapMux에 연결된 모든 컴퓨터의 모든 에이전트가 포함됩니다.

`⌘U` / `Ctrl+U`를 누르면 이 화면이 탭으로 열립니다. 탭에는 **Overview**, **Limits**, **Sessions**의 세 가지 모드가 있습니다.

{{< video-clip src="usage-dashboard" alt="Usage 탭. 사용자가 일별 차트에서 Cache read를 숨기고, Limits로 전환해 할당량 기간과 크레딧 잔액을 확인하고, Sessions에서 세션을 펼쳐 턴을 확인한 다음, 사이드바에서 Usage Limits 요약을 엽니다." caption="Overview는 사용한 양을, Limits는 남은 양을, Sessions는 각 대화를 보여 줍니다." >}}

## 남은 한도 확인하기 {#see-how-much-is-left}

왼쪽 사이드바의 **Usage** 섹션에는 가장 먼저 도달할 한도가 항상 표시됩니다. 섹션을 클릭하면 **Usage Limits** 요약이 열립니다. 요약을 열지 않고 한도를 새로 확인하려면 섹션 제목 옆의 **Refresh Limits**를 클릭하세요. 사이드바를 접으면 차트 모양의 버튼에 가장 높은 비율이 표시됩니다.

{{< screenshot src="usage-quick-popover" alt="사이드바의 Usage 섹션 위에 열린 Usage Limits 요약. 비율과 초기화 시각이 있는 계정 세 개, 크레딧 잔액 하나, 지금 토큰을 사용하는 에이전트 세 개가 표시됩니다." caption="요약에는 각 계정과 초기화 시각, 지금 토큰을 사용하는 에이전트가 표시됩니다." >}}

더 자세히 보려면 **Open Usage Tab**을 클릭하거나 탭에서 **Limits**를 선택하세요. 다음 내용이 표시됩니다.

- **Rolling quota windows:** 계정마다 카드가 하나씩 있으며, 5시간 한도나 7일 한도처럼 요금제에 있는 각 한도가 표시됩니다. 여러 컴퓨터가 같은 계정을 사용해도 LeapMux는 그 계정을 한 번만 계산합니다. 한 에이전트에 계정을 둘 이상 사용하면, 합산한 사용량을 보여 주는 카드가 하나 더 표시됩니다. **Overage** 표시는 요금제에 포함된 양보다 많이 사용한다는 뜻이며, 추가 비용이 발생할 수 있습니다.
- **Credit, budget & prepaid balances:** 크레딧과 선불 금액을 제공자가 쓰는 단위로 표시합니다.
- **Pay-as-you-go agents:** 요금제 한도가 없는 에이전트에 지출한 금액입니다.
- **Burning now & waiting for reset:** 지금 토큰을 사용하는 에이전트와, 한도가 초기화될 때까지 기다리는 에이전트입니다. **Focus Tab**은 탭을 열고, **Interrupt**는 턴을 중단하고, **Cancel Retry**는 예정된 재시도를 취소합니다.

{{< screenshot src="usage-limits" alt="Limits 모드의 Usage 탭. 5시간 한도와 7일 한도가 있는 Claude Code, Codex, OpenCode 계정의 카드와 Codex 크레딧 잔액이 표시됩니다." caption="각 막대의 가는 눈금은 일정한 속도를 나타냅니다. 막대가 눈금을 넘으면 한도를 너무 빨리 쓰고 있다는 뜻입니다." >}}

에이전트 필터와 Worker 필터로 표시할 한도를 선택하세요. 각 메뉴에서 여러 항목을 선택할 수 있습니다. 예를 들어 Claude Code와 Codex를 선택한 다음 Worker 세 개를 선택하면 해당 컴퓨터에서 두 에이전트의 한도를 확인할 수 있습니다. 필터를 해제하려면 해당 메뉴의 첫 번째 항목을 선택하세요.

선택한 에이전트와 Worker의 수치를 업데이트하려면 탭 제목 옆의 **Refresh Usage**를 클릭하세요.

막대의 가는 눈금은 일정한 속도로 사용했다면 지금까지 얼마나 썼을지 보여 줍니다. 막대 아래의 줄에는 그 결과로 **Lasts to reset** 또는 한도에 도달할 때까지 남은 시간이 표시됩니다. **Pace** 버튼은 LeapMux가 일주일을 근무일 5일로 계산할지, 7일 전체로 계산할지 정합니다.

LeapMux는 에이전트나 그 제공자가 한도를 보고할 때만 한도를 표시합니다. API 키로 사용하는 에이전트에는 요금제 한도가 없습니다.

런처의 에이전트 목록에도 이 비율이 표시되므로, 한도에 도달하기 전에 다른 에이전트를 선택할 수 있습니다. 선택한 에이전트가 한도에 가깝거나 초기화 전에 한도에 도달할 것으로 예상되면, 런처는 메시지 입력란 위에도 그 한도를 표시합니다. 예를 들어 `Claude Code 74% 5h · ~1h 9m`은 5시간 한도의 74%를 사용했고, 이 속도라면 약 1시간 9분 뒤에 한도에 도달한다는 뜻입니다.

## 사용한 양 확인하기 {#see-what-you-used}

**Overview**를 선택하세요. 처음에는 최근 30일이 표시됩니다. **Today**, **7d**, **30d**, **Custom…**\ 으로 기간을 바꾸고, **Tokens**와 **Est. cost** 사이를 전환할 수 있습니다.

{{< screenshot src="usage-overview" alt="Overview 모드의 Usage 탭. 가장 먼저 도달할 한도, 에이전트 목록이 있는 토큰 합계, 하루에 누적 막대 하나씩을 보여 주는 차트가 있습니다." caption="에이전트를 클릭하면 해당 에이전트만 표시됩니다. 같은 에이전트를 다시 클릭하면 모든 에이전트가 표시됩니다." >}}

**Overview**와 **Sessions**에서는 계정, 모델, 프로젝트 폴더도 여러 개씩 선택할 수 있습니다. **Refresh Usage**를 클릭해도 필터는 유지됩니다. LeapMux 외부 활동을 포함하면 선택한 Worker는 먼저 사용자가 읽기를 허용한 로컬 기록을 읽습니다. 그런 다음 합계를 업데이트합니다.

차트는 토큰을 다섯 부분으로 나눕니다.

| 부분 | 계산 대상 |
| --- | --- |
| **Uncached input** | 모델이 처음 읽은 입력 |
| **Cache read** | 제공자가 이전 요청에서 저장해 둔 입력. 가격이 더 낮습니다. |
| **Cache write** | 제공자가 이후 요청을 위해 저장한 입력 |
| **Output** | 답변의 텍스트 |
| **Reasoning** | 모델의 추론 과정 |

**Cache read**가 보통 가장 큰 부분입니다. 차트 아래에서 이 이름을 클릭하면 숨길 수 있어 나머지 부분이 더 잘 보입니다.

차트 아래에는 **Cache hit rate**와 네 가지 합계가 더 나옵니다. **Breakdown** 표에는 같은 토큰이 모델, 컴퓨터 또는 프로젝트 폴더별로 표시되고, 달력에는 최근 8주가 표시됩니다.

## 대화 하나 자세히 보기 {#look-into-one-conversation}

**Sessions**를 선택하고 세션을 클릭하면 그 세션의 턴이 표시됩니다. 각 턴에는 모델, 토큰, 비용이 표시됩니다. 하위 에이전트는 자신을 시작한 턴 아래에 별도의 행으로 표시되며, LeapMux는 하위 에이전트의 토큰을 두 번 계산하지 않습니다.

Antigravity CLI의 경우 **Breakdown**과 모델 필터에서는 추론 강도와 관계없이 같은 모델을 하나로 묶습니다. 예를 들어 `gemini-4-neon-high`와 `gemini-4-neon-low`의 사용량은 모두 `gemini-4-neon`의 합계에 포함됩니다. 에이전트가 추론 강도를 알려 주면 **Sessions**에 추론 강도가 별도로 표시됩니다.

Hermes는 세션의 모델별 합계만 저장합니다. 따라서 Hermes 세션에는 턴 대신 이 합계가 표시되며, LeapMux는 이를 첫 요청이 있었던 날의 사용량으로 집계합니다.

채팅에서 턴의 위치로 이동하려면 **Jump**를, 하위 에이전트의 탭을 열려면 **Open Child**를 클릭하세요.

{{< screenshot src="usage-sessions" alt="Sessions 모드의 Usage 탭. 펼친 세션 하나에 턴 네 개가 모델, 토큰, 비용, Jump 버튼과 함께 표시됩니다." caption="Live tab은 열린 탭이 있는 세션을 나타냅니다. External은 LeapMux 밖의 세션이나 이미 닫은 탭의 세션을 나타냅니다." >}}

## LeapMux 밖의 세션 포함하기 {#include-sessions-from-outside-leapmux}

LeapMux는 LeapMux에서 실행되는 에이전트의 사용량을 계산합니다. LeapMux 밖의 터미널에서 실행한 같은 에이전트의 세션 파일도 읽을 수 있지만, 허용한 경우에만 읽습니다.

탭을 처음 열면 **Include local CLI history?**\ 라고 묻습니다. 다음 중 하나를 선택하세요.

- **Enable All:** LeapMux가 찾은 모든 에이전트의 파일을 읽습니다.
- **Choose Agents…:** 에이전트를 직접 선택합니다.
- **LeapMux Only:** 파일을 읽지 않습니다.

LeapMux는 이 파일을 읽기만 합니다. 답을 바꾸려면 **Preferences → Usage**를 여세요. LeapMux 밖의 세션을 잠시 숨기려면 **Scope: All Activity**를 클릭하세요.

## 비용 이해하기 {#understand-the-cost}

비용은 API 가격을 기준으로 한 추정치입니다. **구독 요금으로 청구되는 금액이 아닙니다.** LeapMux는 턴마다 다음 순서로 가격을 찾아, 가장 먼저 찾은 가격을 사용합니다.

1. 에이전트가 보고하는 비용입니다.
2. 모델에 대해 직접 정한 가격입니다.
3. LeapMux의 가격표입니다. 턴을 실행한 날에 적용되던 가격을 사용합니다.

가격이 없는 모델에는 **Plan quota**가 표시됩니다. 가격을 추가하려면 **Breakdown** 표에서 모델 옆의 **Set Price**를 클릭하세요.

Antigravity CLI에서 `gemini-4-neon`에 설정한 가격은 이 모델의 모든 추론 강도에 적용됩니다. `gemini-4-neon-high`에 가격을 따로 설정하면 이 모델의 해당 추론 강도에는 그 가격이 우선 적용됩니다.

각 컴퓨터는 하루에 한 번 leapmux.dev에서 최신 가격표를 다운로드합니다. 지금 바로 다운로드하려면 **Set Price**를 클릭한 다음 **Check for New Prices**를 클릭하세요. [다운로드 기능을 끌 수도 있습니다](/docs/self-hosting/configuration-reference/#model-catalog-options). 그러면 컴퓨터에 설치된 LeapMux 버전에 포함된 가격을 사용합니다.

## 이름 숨기기와 데이터 내보내기 {#hide-names-and-export-the-data}

- **Redact PII**는 계정 이메일, 조직 이름, 폴더 이름을 숨깁니다. 화면을 공유하기 전에 켜세요.
- **Export**는 화면의 내용을 CSV나 JSON으로 저장합니다. 파일에는 필터와 **Redact PII**가 그대로 적용됩니다.

각 컴퓨터는 자체 사용 기록을 92일 동안 보관하며, Hub는 이 기록을 받지 않습니다. 보관 일수는 **Preferences → Usage**에서 컴퓨터마다 바꿀 수 있습니다. 다른 옵션은 [환경설정](/docs/preferences/settings/)에 나와 있습니다.

## 명령줄 사용하기 {#use-the-command-line}

[`leapmux usage`](/docs/reference/commands/usage/)는 같은 숫자를 출력합니다. 기본 기간은 최근 7일입니다.

```sh
leapmux usage                     # totals, cache hit rate, and estimated cost
leapmux usage limits              # quota windows, balances, and active agents
leapmux usage prices opus         # the price and the context window of one model
leapmux usage sessions --json     # one entry for each session
```

## 문제가 생기면 {#if-something-goes-wrong}

- **카드에 "Stale"이 표시되는 경우:** 숫자를 가져온 지 15분이 넘었습니다. **Refresh Usage**를 클릭하세요. 각 Worker는 같은 제공자에게 수동으로 다시 요청하기 전에 최소 1분을 기다립니다. 제공자에 따라 더 오래 기다려야 할 수도 있습니다.
- **컴퓨터가 오프라인인 경우:** Worker 필터에서 연결 상태를 확인하세요. **Overview**에는 기간과 필터가 일치할 때만 저장된 합계가 포함됩니다. 저장된 합계를 제외하려면 온라인 상태인 Worker만 선택하세요.
- **탭이 열리지 않는 경우:** 새 **Usage** 탭을 열려면 온라인 상태인 컴퓨터가 하나 이상 있어야 합니다.
