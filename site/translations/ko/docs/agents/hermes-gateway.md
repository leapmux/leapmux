---
title: "Hermes 게이트웨이 다시 시작하기"
description: "LeapMux에서 Hermes 탭을 실행하는 백그라운드 서비스를 다시 시작하는 방법을 설명합니다. 다시 시작하면 중지되는 것, 앱에서의 절차, 각 결과의 의미를 다룹니다."
type: docs
weight: 8
source_blob: 8e9442eddfccd8b07054671cafc1754e910d9081
---

이 페이지에서는 바뀐 설정이나 Hermes의 새 버전을 불러올 때 등 LeapMux에서 Hermes 게이트웨이를 다시 시작하는 방법을 설명합니다. LeapMux가 게이트웨이를 스스로 다시 시작하는 일은 없습니다.

Hermes는 모든 세션을 백그라운드 서비스 하나에서 실행합니다. 이 서비스가 Hermes 게이트웨이입니다. 게이트웨이는 Hermes 탭뿐 아니라 LeapMux 밖의 Hermes 채팅, 봇, 작업도 처리합니다. 따라서 탭 하나가 아니라 게이트웨이 전체를 다시 시작하게 됩니다. Hermes 탭을 닫으면 LeapMux는 그 세션의 작업을 중지하지만, 게이트웨이는 계속 실행됩니다.

{{< callout type="warning" >}}
다시 시작하면 게이트웨이가 처리하는 모든 Hermes 프로필이 영향을 받으며, LeapMux 밖의 프로필도 마찬가지입니다. 채팅, 봇, 작업이 중지될 수 있고, 이를 사용하는 프로그램을 다시 연결해야 할 수도 있습니다. Linux에서는 이미 종료된 Hermes 게이트웨이에서 시작되어 아직 실행 중인 명령도 중지될 수 있습니다.
{{< /callout >}}

## 시작하기 전에 {#before-you-begin}

LeapMux는 다음 조건이 모두 충족될 때 게이트웨이를 다시 시작할 수 있습니다.

- LeapMux에서 본인이 소유한 컴퓨터이고, 온라인 상태입니다.
- 게이트웨이에서 실행 중인 작업이 없습니다.
- 게이트웨이가 사용자 계정의 서비스로 실행됩니다. Linux에서는 systemd의 `hermes-gateway.service`, macOS에서는 launchd의 `ai.hermes.gateway`입니다.

Windows에서는 LeapMux가 게이트웨이를 다시 시작하지 않습니다.

## 게이트웨이 다시 시작하기 {#restart-the-gateway}

1. Hermes 탭을 마우스 오른쪽 버튼으로 클릭하거나, 사이드바의 **Workers** 섹션에서 컴퓨터의 메뉴를 여세요. **Restart Hermes Gateway…**\ 를 선택하세요.
2. 컴퓨터를 선택하세요. Worker는 컴퓨터에서 에이전트를 실행하는 프로그램입니다. 이미 선택되어 있는 **This Worker**는 이 컴퓨터의 게이트웨이만 다시 시작합니다. **All Workers**는 연결된 Hermes 탭이 있는 다른 컴퓨터도 포함합니다.
3. 프로필 수와 경고 내용을 확인하세요. 각 프로필을 살펴보거나 다른 컴퓨터의 게이트웨이를 제외하려면 **View Affected Gateways**를 여세요.
4. 60초 안에 **Restart Gateway**를 클릭하세요. 60초가 지났으면 먼저 **Check Again**을 클릭하세요.

**Ready**는 새 게이트웨이가 같은 프로필을 처리한다는 뜻입니다. 다른 Hermes 프로그램을 확인하고, 필요하면 다시 연결하세요. LeapMux는 서비스의 설정을 바꾸지 않습니다.

## 문제가 생기면 {#if-something-goes-wrong}

게이트웨이를 다시 시작하기 전에 대화 상자에서 요청이 거부될 수 있습니다.

- **"Gateway is busy."** 게이트웨이에서 작업이 실행 중입니다. 작업이 끝날 때까지 기다린 다음 **Check Again**을 클릭하세요.
- **"A verified Hermes user service is required."** 게이트웨이가 사용자 계정의 서비스로 실행되지 않거나, Hermes가 `~/.hermes` 폴더를 사용하지 않습니다. 대신 터미널에서 `hermes gateway` 명령으로 게이트웨이를 다시 시작하세요.
- **"Could not match this tab to the verified service."** 탭이 이 게이트웨이에 연결되어 있지 않습니다. **Workers** 섹션에 있는 컴퓨터의 메뉴에서 절차를 처음부터 진행하세요.
- **"Could not verify activity."** LeapMux가 게이트웨이에 관한 유효한 응답을 받지 못했습니다. 컴퓨터가 온라인 상태이고 게이트웨이가 실행 중인지 확인하세요. 그런 다음 **Check Again**을 클릭하세요.

다시 시작한 뒤에는 게이트웨이마다 다음 결과 중 하나가 표시됩니다.

| 결과 | 조치 |
| --- | --- |
| **Ready** | 정상적으로 다시 시작되었습니다. |
| **Busy** | 확인한 뒤 게이트웨이에서 작업이 시작되어 LeapMux가 게이트웨이를 다시 시작하지 않았습니다. 나중에 다시 시도하세요. |
| **Skipped** | 확인한 뒤 게이트웨이가 바뀌었거나, 확인한 지 너무 오래되었습니다. 다시 시작 절차를 처음부터 진행하세요. |
| **Refused** | LeapMux가 이 게이트웨이를 다시 시작하지 않았습니다. 이유는 결과 아래의 텍스트에 나와 있습니다. |
| **Unconfirmed** | 연결이 끊겼거나 새 게이트웨이가 제시간에 응답하지 않아 LeapMux가 결과를 알 수 없습니다. 뒤늦게 다시 시작될 수도 있으므로 먼저 컴퓨터를 확인하세요. |
| **Not attempted** | 확인되지 않은 결과가 나온 뒤 LeapMux가 진행을 멈췄거나, 확인한 지 너무 오래되었습니다. 이 게이트웨이의 다시 시작 절차를 처음부터 진행하세요. |

## 관련 문서 {#related}

- [LeapMux에서 Hermes 사용하기](/agents/hermes/): 이 에이전트의 설정, 권한, 제한 사항을 알아봅니다.
- [다시 시작, 재개, 분기](/docs/agents/restart-and-fork/): 자체 프로그램이 있는 에이전트를 다시 시작합니다.
- [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/): 컴퓨터에서 LeapMux 자체를 다시 시작합니다.
