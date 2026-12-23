---
title: "LeapMux의 작동 방식"
description: "LeapMux의 세 구성 요소와 문서에서 쓰는 용어(Hub, Worker, Frontend, workspace, tile, 탭, checkout), 그리고 데이터가 저장되는 위치를 설명합니다."
type: docs
weight: 4
source_blob: 95ee956386374fda2d056e13440ad9fc9f770744
---

이 페이지에서는 LeapMux의 구성 요소와 나머지 문서에서 쓰는 용어를 설명합니다. 컴퓨터 한 대에서는 LeapMux가 모든 구성 요소를 알아서 실행하므로, 이 내용을 몰라도 바로 시작할 수 있습니다.

## 세 구성 요소 {#the-three-parts}

LeapMux는 어떻게 구성하든 다음 세 구성 요소로 이루어집니다.

- **Frontend:** 화면에 보이는 앱입니다. LeapMux Desktop이거나 웹 브라우저에 열린 페이지입니다.
- **Worker:** 에이전트와 터미널을 실행하는 프로그램입니다. 코드가 있는 컴퓨터에서 실행됩니다. 컴퓨터마다 하나씩, 여러 Worker를 함께 쓸 수 있습니다.
- **Hub:** 둘 사이에 있는 서버입니다. 로그인을 처리하고, workspace와 레이아웃을 기억하며, Frontend와 Worker 사이에서 메시지를 전달합니다.

```mermaid
flowchart LR
  FE["Frontend (데스크톱 앱 또는 브라우저)"]
  Hub["Hub (로그인, 레이아웃, 중계)"]
  W1["노트북의 Worker (에이전트, 터미널, 파일)"]
  W2["서버의 Worker (에이전트, 터미널, 파일)"]

  FE <--> Hub
  Hub <--> W1
  Hub <--> W2
```

각 구성 요소가 실행되는 위치는 구성에 따라 다릅니다.

- **Solo 모드:** Hub와 Worker 하나가 컴퓨터 한 대에서 함께 실행됩니다. LeapMux Desktop에서 **Solo**를 선택하거나 `leapmux up`을 실행하면 이 모드로 작동합니다. 계정은 하나이며, 한 사람이 사용합니다.
- **Distributed 모드:** Hub는 서버에서 실행되고, 코드가 있는 컴퓨터마다 Worker가 따로 실행됩니다. 여러 사람이 Hub 하나를 함께 쓸 수 있습니다.

Solo 모드에도 컴퓨터를 더 추가할 수 있습니다. 어떤 구성이 맞는지는 [구성 선택하기](/docs/getting-started/choose-a-setup/)를 참고하세요.

## 창의 구성 {#what-you-see-in-the-window}

창은 세 열로 나뉩니다.

- **왼쪽 사이드바:** **Workspaces**, **Archived**, **Workers**, **Usage** 섹션이 있습니다.
- **가운데:** 한 workspace의 탭이 tile에 배치되어 있습니다.
- **오른쪽 사이드바:** 지금 사용하는 탭의 **Files**, **Artifacts**, **Goals & To-dos**, **Background tasks** 섹션이 있습니다.

작업이 어떻게 정리되는지는 다음 네 가지 용어로 설명할 수 있습니다.

| 용어 | 의미 | 끝나는 시점 |
| --- | --- | --- |
| Workspace | 한 가지 작업을 담는 공간입니다. 자체 탭과 레이아웃이 있습니다. | 보관하거나 삭제할 때 |
| Tile | 가운데 영역의 한 구역으로, 자체 탭 표시줄이 있습니다. tile을 나누면 여러 탭을 함께 볼 수 있습니다. | 닫을 때. 안에 있던 탭은 다른 tile로 옮길 수 있습니다. |
| 탭 | 에이전트, 터미널, 브라우저 페이지, 파일, 이미지, artifact 중 하나입니다. 사용량 대시보드와 artifact 목록도 탭입니다. | 닫을 때 |
| Checkout | 저장소의 작업 사본이 있는 폴더입니다. 직접 만든 폴더이거나 git worktree입니다. 각 에이전트는 checkout 하나에서 작업합니다. | 폴더를 삭제할 때. 탭을 닫아도 남아 있으며, worktree를 삭제하도록 선택한 경우에만 삭제됩니다. |

창의 일부를 가리키는 용어가 두 가지 더 있습니다. **launcher**는 탭을 여는 양식입니다. **composer**는 채팅 아래에 있는 메시지 입력란입니다.

에이전트, 터미널, 파일은 탭을 열 때 선택한 Worker 하나에 속합니다. 그 Worker가 실행 중이고 연결되어 있을 때만 사용할 수 있습니다.

workspace는 계정 하나에 속합니다. 같은 Hub를 쓰는 다른 사람은 그 workspace를 열 수 없으며, 공유하는 설정도 없습니다.

## 데이터가 저장되는 위치 {#where-your-data-lives}

- **Worker:** 저장소, 에이전트와 나눈 대화, 터미널 출력, artifact
- **Hub:** 계정, workspace 제목, 레이아웃, 환경설정
- **브라우저 또는 데스크톱 앱:** 빠르게 열 수 있도록 저장한, 이미 본 메시지의 사본

컴퓨터 한 대에서 LeapMux를 쓰면 이 모든 데이터가 그 컴퓨터에만 남습니다. [암호화와 데이터](/docs/security/encryption-and-data/)에서 모든 파일의 목록과 LeapMux가 각 파일을 보호하는 방법을 확인할 수 있습니다.

## 암호화로 보호되는 것 {#what-encryption-protects}

Frontend와 Worker는 서로 주고받는 모든 내용을 암호화합니다. Hub는 암호화된 메시지를 그대로 전달하므로, 메시지를 지켜보기만 해서는 채팅, 터미널, 파일을 읽을 수 없습니다. 하지만 workspace 제목 같은 이름이나 시각 정보는 볼 수 있습니다. Hub는 사용자가 누구인지 확인하는 역할도 하므로, 공격자가 Hub를 장악한 경우에는 암호화가 사용자를 보호하지 못합니다. 정확한 한계는 [신뢰 모델](/docs/security/trust-model/)에 나와 있습니다.

## 다시 시작한 뒤에도 남는 것 {#what-survives-a-restart}

LeapMux를 다시 시작하면 workspace, 탭, 대화가 그대로 복원되고, 새 메시지를 보내 이어서 작업할 수 있습니다. 다시 시작할 때 중단된 턴은 LeapMux가 다시 실행하지 않습니다. 터미널에는 마지막 화면이 보이지만, 그 안에서 실행되던 프로그램은 종료된 상태입니다. 터미널에서 Enter를 누르면 새 셸이 시작됩니다. 절전 모드나 로그아웃 같은 다른 경우는 [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)에서 다룹니다.

## 다음 단계 {#next-steps}

- [구성 선택하기](/docs/getting-started/choose-a-setup/): Hub와 Worker를 어디에서 실행할지 정합니다.
- [에이전트 시작하기](/docs/agents/start-an-agent/): 새 에이전트 양식의 각 옵션을 알아봅니다.
- [Worktree와 브랜치](/docs/workspace/worktrees-and-branches/): 에이전트마다 checkout을 따로 쓰고, 작업 결과를 푸시합니다.
- [용어집](/docs/reference/glossary/): 그 밖의 용어를 찾아봅니다.
