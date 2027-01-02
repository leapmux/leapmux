---
title: "자동화 만들기"
description: "LeapMux에서 자동화를 만들고 일정이나 검사를 설정하는 방법을 설명합니다. 무작위 지연, Only if 조건, Quiet·Tell Me 선택, CLI 실행도 다룹니다."
type: docs
weight: 1
source_blob: 16afe5adc70b241e1e25b7e69a05563f6314f48d
---

자동화를 만들면 일정, 검사 결과 또는 웹훅에 따라 에이전트를 시작하거나 터미널 명령을 실행할 수 있습니다. 직접 실행을 시작할 수도 있습니다.

## 시작하기 전에 {#before-you-begin}

다음이 필요합니다.

- 온라인 상태인 컴퓨터(Worker). 에이전트를 실행하려면 에이전트 프로그램을 설치하고 로그인하세요.
- 작업 폴더 또는 실행할 때마다 새 빈 폴더를 만드는 **Scratch**.

## 앱에서 만들기 {#create-one-in-the-app}

1. 왼쪽 사이드바의 **Workspaces** 옆에 있는 **`⋯`** 메뉴를 열고 **New Automation…**\ 를 선택하거나, [명령 팔레트](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)에서 **New Automation…**\ 를 실행하세요.
2. 자동화의 **Name**을 입력하세요. 저장하면 LeapMux가 이 이름으로 워크스페이스를 만듭니다.
3. **Starts on** 아래에서 이벤트를 하나 이상 추가하세요.
   - **Time:** `weekdays 09:00`이나 `0 */6 * * *` 같은 일정, 시간대, **Start** 지연, 컴퓨터가 꺼져 있었을 때의 동작(**Missed**).
   - **Check:** 검사 명령과 실행 주기. [검사와 조건](/docs/automations/checks/)을 참고하세요.
   - **Webhook:** 외부 시스템이 LeapMux에 알릴 때 실행을 시작하는 HTTPS 엔드포인트. [웹훅으로 시작하기](#start-from-a-webhook)를 참고하세요.
4. **Each run starts** 아래에서 **Agent** 또는 **Terminal**을 선택하세요. 컴퓨터, 폴더, Git 모드를 선택하세요.
   - **Create New Worktree**와 **Create New Branch**에서는 **Branch prefix**를 입력하세요. 각 실행은 이 접두사로 시작하는 고유한 브랜치를 만듭니다.
   - 에이전트 실행에는 새 자동화용 [시작 기본값](/docs/agents/permissions/#launch-defaults)(에이전트, 모델, 추론 강도, 권한)이 적용됩니다. 양식에서 변경할 수 있습니다.
   - 역할은 계정이나 저장소의 `.leapmux/conf/roles.yaml`에서 가져올 수 있습니다. 각 실행은 새로 만든 워크트리가 아니라 자동화의 작업 폴더에서 `.leapmux/conf/roles.yaml`을 읽습니다.
5. 작업을 지정하세요.
   - **Agent**를 선택했다면 역할, 에이전트, 권한을 선택하세요. 지침은 Markdown으로 작성하세요. 지침 맨 앞의 슬래시 명령은 명령으로 실행되지 않습니다.
   - **Terminal**을 선택했다면 셸을 선택하고 명령을 입력하세요. Worker가 사용자의 운영체제 계정으로 명령을 직접 실행합니다. 셸에는 저장한 명령만 전달되며, 검사 출력이나 웹훅 텍스트는 전달되지 않습니다.
6. 조건, 제한 시간, 알림을 설정하려면 **Run Options** 옆의 **Change…**\ 를 클릭하세요.
7. **Create Automation**을 클릭하세요.

{{< screenshot src="automation-form" alt="자동화 양식. 위쪽에 Name과 Starts on 이벤트가 있고, 아래쪽에 컴퓨터, 폴더, Scratch, Git 모드, Branch prefix, Base branch, 지시 내용이 포함된 Each run starts가 표시되어 있습니다." caption="자동화 양식. 위쪽에 Name과 Starts on 이벤트가, 아래쪽에 Each run starts가 있습니다." >}}

나중에 자동화를 수정하려면 사이드바에서 해당 워크스페이스의 **`⋯`** 메뉴를 열고 **Edit…**\ 를 선택하세요. 자동화 탭에서 **Configuration**이 열립니다. 이벤트를 기다리지 않고 즉시 실행을 시작하려면 같은 메뉴에서 **Run Now**를 선택하세요. 에이전트 실행에 메시지를 추가하려면 **Run Now with Text…**\ 를 선택하세요.

## 일정, 검사, 조건 조합하기 {#combine-schedules-checks-and-conditions}

자동화 하나에는 **Starts on** 아래에 이벤트를 여러 개 추가할 수 있으며, **Run Options** 아래에 **Only if** 명령도 하나 둘 수 있습니다.

| 하려는 일 | 작성 방법 |
| --- | --- |
| 여러 이벤트 중 하나라도 발생하면 시작하기(**OR**) | **Starts on** 아래에 이벤트를 여러 개 추가하세요. 각 이벤트가 별도의 실행을 시작합니다. |
| 두 검사나 조건이 모두 참일 때만 시작하기(**AND**) | 하나의 검사 명령이나 **Only if** 안에서 `&&`로 연결하세요. |

**Create New Worktree** 또는 **Scratch**를 사용하면 같은 자동화의 서로 다른 이벤트는 병렬로 실행될 수 있지만, 하나의 이벤트가 자기 자신과 겹쳐 실행되는 경우는 없습니다. 공유 폴더에서는 한 번에 하나의 실행만 작업합니다. 실행이 작업 중인 동안 검사, 일정, **Run Now**가 어떻게 동작하는지는 [겹치는 실행](/docs/automations/runs/#overlapping-runs)을 참고하세요.

### Start(무작위 지연)로 실행 시점 분산하기 {#spread-runs-with-start-random-delay}

시간 이벤트의 **Start**는 **Up to 15 Minutes Later**처럼 예정 시각 이후의 무작위 지연 구간을 설정합니다. LeapMux는 정각에 맞춘 일정들이 외부 서비스에 한꺼번에 몰리지 않도록 실행마다 그 구간 안에서 무작위 시각을 고릅니다.

### Only if로 실행 여부 결정하기 {#control-runs-with-only-if}

**Only if**는 일정이나 검사로 시작되는 각 실행 직전에 실행되는 명령입니다. 종료 코드 `0`은 실행을 허용하고, `1`은 실행을 건너뛰며, `2` 이상은 오류로 처리됩니다.

- 조건은 매 실행 직전에 실행되므로, 검사 이벤트에서는 검사 주기마다 실행될 수 있습니다.
- **Run Now**는 조건을 확인하지 않고 실행을 바로 시작합니다.
- 오류를 숨기지 않고 **Only if** 명령을 작성하는 방법은 [검사와 조건](/docs/automations/checks/)에서 다룹니다.

## 웹훅으로 시작하기 {#start-from-a-webhook}

웹훅 이벤트는 외부 스크립트, CI 작업, 또는 서비스가 Hub에 HTTPS 요청을 보낼 때 자동화를 시작합니다. 다음 두 모드 중 하나를 선택하세요.

| 모드 | 필요한 권한 | 본문 | 오프라인 Worker |
| --- | --- | --- | --- |
| **Doorbell** | `automation:fire` | 빈 본문만 허용 | `503` 반환 |
| **Sealed Mailbox** | `automation:deposit` | 종단간 암호화된 페이로드 | Hub 대기열에 최대 24시간 보관 |

{{< screenshot src="automation-webhook" alt="Doorbell과 Sealed Mailbox 모드, 엔드포인트 URL, 서명 시크릿 설정, 요청 횟수 제한이 있는 Webhook 이벤트를 보여 주는 자동화 양식" caption="Starts on 안에서 Doorbell 또는 Sealed Mailbox 웹훅 이벤트를 설정할 수 있습니다." >}}

- **Doorbell:** 빈 알림을 보내 온라인 상태인 Worker를 깨웁니다. 자동화가 `gh`나 `git fetch`를 실행하는 등 최신 상태를 직접 읽어 올 때 사용하세요.
- **Sealed Mailbox:** 요청 본문과 헤더를 Hub로 보내기 전에 Worker의 공개 키로 암호화하므로, Hub는 암호문만 저장하고 Worker가 오프라인인 동안 이벤트를 대기열에 보관합니다. 각 Worker의 메일함은 대기 중인 이벤트를 최대 256개 또는 16 MiB까지 보관합니다.
- **서명 시크릿:** 각 **Sealed Mailbox** 웹훅 이벤트는 Worker에서 HMAC-SHA256 서명을 검증할 수 있습니다(Doorbell 이벤트는 본문이 비어 있으며 서명 시크릿을 사용하지 않습니다). Worker는 시크릿을 자동화 YAML 파일 밖에 저장합니다. 양식이나 `leapmux automation webhook secret set`, `rotate`, `clear` 명령으로 관리하세요.
- **요청 횟수 제한과 중복 제거:** 이벤트에서 **Max runs per hour**를 설정하고, 재시도 시 중복 실행을 막으려면 발신 측의 전달 ID 헤더를 함께 보내세요. 최근 전달 기록은 `leapmux automation webhook deliveries <automation>`으로 확인할 수 있습니다.
- **스크립트나 릴레이에서 트리거하기:** Doorbell에는 `leapmux automation fire`를, 페이로드를 암호화해 메일함으로 보내려면 `leapmux automation fire --seal`을 실행하세요. 외부 웹훅 발신 측 옆에서 `leapmux automation relay`를 실행하면 원본 본문과 서명 헤더를 고정된 Worker 공개 키로 암호화하여 Worker에서 검증할 수 있도록 Hub 메일함으로 전달합니다. CLI가 Worker의 공개 키를 고정할 수 있도록 Worker가 온라인일 때 한 번 연결해 두세요. 그러면 그다음부터는 Worker가 오프라인일 때도 이벤트를 암호화할 수 있습니다.

## Quiet과 Tell Me 중 선택하기 {#choose-quiet-or-tell-me}

**Run Options** 아래의 **When a run ends**는 실행이 문제없이 끝났을 때의 동작을 제어합니다.

- **Quiet**(기본값): 끝난 실행이 [확인이 필요한 탭](/docs/workspace/attention/)에 나타나지 않고, 턴 종료 소리도 재생되지 않습니다. 에이전트는 여전히 `leapmux notify`로 사용자에게 알릴 수 있습니다.
- **Tell Me**: 끝난 실행이 **Tabs That Need You**에 나타나고, 턴 종료 소리가 재생됩니다.

두 모드 모두 질문, 승인 요청, 실패, 제한 시간 도달은 그대로 사용자에게 전달됩니다. [실행, 정리, 에이전트의 변경 사항](/docs/automations/runs/#notifications-and-attention)을 참고하세요.

## 명령줄에서 만들고 테스트하기 {#create-and-test-from-the-command-line}

터미널 명령을 실행하려면 `agent`와 `instruction` 대신 `terminal` 섹션을 사용하세요. 다음 예제는 평일마다 `git status`를 실행합니다. `/src/api`를 저장소 폴더로 바꾸세요.

```yaml
name: Repository status
events:
  - time: weekdays 09:00
terminal:
  working_dir: /src/api
  command: |
    git status --short
```

예제를 `ci-watch.yaml`로 저장하세요. 자동화를 만들고 실행을 시작하세요.

```sh
leapmux automation create ci-watch.yaml
leapmux automation run "Repository status"
```

파일에 검사나 **Only if** 조건이 있으면 `leapmux automation test --file ci-watch.yaml`로 실행을 시작하지 않고 검사와 조건을 테스트할 수 있습니다.

같은 파일로 기존 자동화를 업데이트하려면 `leapmux automation apply ci-watch.yaml`을, 기존 자동화를 YAML로 내보내려면 `leapmux automation export <automation>`을 사용하세요. [`leapmux-automations` 스킬](/docs/cli/agent-skills/)이 있는 에이전트가 대신 자동화를 작성하고 테스트해 저장할 수도 있습니다.

모든 명령과 플래그는 [자동화 명령](/docs/reference/commands/automations/)을 참고하세요.

## 관련 문서 {#related}

- [검사와 조건](/docs/automations/checks/): 종료 코드, 셸, 출력 제한, 검증된 예제를 설명합니다.
- [실행, 정리, 에이전트의 변경 사항](/docs/automations/runs/): 실행 수명 주기, 워크트리 정리, 에이전트 수정 내용 복원을 설명합니다.
- [공유 메모리와 역할](/docs/workspace/shared-memory/#tidy-up-regularly): 공유 메모리를 깔끔하게 유지하는 자동화를 만듭니다.
