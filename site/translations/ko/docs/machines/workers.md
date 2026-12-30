---
title: "내 컴퓨터(Worker) 관리하기"
description: "Workers 목록에서 어떤 컴퓨터가 온라인인지 보고, 다시 연결하고, 중지하고, 다시 시작하고, 업데이트하고, 키가 바뀐 컴퓨터를 확인하는 방법을 설명합니다."
type: docs
weight: 2
source_blob: 9c41bac13184e5849a3b9d7adb97f0f737246c50
---

이 페이지에서는 왼쪽 사이드바의 **Workers** 섹션을 설명합니다. 이 섹션에는 에이전트를 실행하는 컴퓨터가 표시되며, 여기에서 각 컴퓨터를 제어합니다.

Worker는 컴퓨터에서 실행되면서 그곳의 에이전트, 터미널, 브라우저 탭을 시작하는 LeapMux의 구성 요소입니다. Solo 모드에서는 LeapMux가 내 컴퓨터에서 Worker 하나를 자동으로 시작합니다. 컴퓨터를 추가하면 각각 별도의 행으로 표시됩니다.

## 목록 보는 법 {#read-the-list}

{{< screenshot src="workers-sidebar-ssh" alt="컴퓨터 네 대가 있는 Workers 섹션. ml-train에는 파란색 CPU 아이콘과 SSH 배지가 있고, gpu-devbox에는 주황색 Linux 아이콘, Local에는 청록색 macOS 아이콘이 있으며 세 컴퓨터 모두 초록색 점이 있습니다. staging-box에는 주황색 점, Unknown host key라는 텍스트, Verify Key 버튼이 있습니다." caption="행 하나가 컴퓨터 한 대입니다. 색상이 적용된 아이콘으로 앱 전체에서 컴퓨터를 구분하고, 점으로 상태를 확인합니다." >}}

- **초록색 점:** 컴퓨터가 온라인입니다.
- **빨간색 점:** 컴퓨터가 오프라인입니다. 이 컴퓨터의 탭에는 마지막 내용이 표시되며, 탭을 사용할 수는 없습니다.
- **주황색 점:** 컴퓨터를 확인해야 합니다. 이름 아래의 줄에 이유가 나옵니다.
- **SSH 배지:** LeapMux가 이 컴퓨터에 [SSH로](/docs/machines/ssh-hosts/) 연결합니다.

각 컴퓨터에는 처음 등록되거나 시작될 때 운영체제(Linux, macOS, Windows)에 맞는 아이콘과 현재 테마 팔레트의 색상이 지정됩니다. 컴퓨터가 두 대 이상이면 LeapMux가 체크아웃, 폴더, 탭에 색상이 적용된 해당 컴퓨터 아이콘을 표시하여 각 항목이 어느 컴퓨터에 속하는지 바로 구분할 수 있습니다. 위치가 하나뿐인 워크스페이스의 행에서는 이 아이콘이 제목 앞에 표시됩니다. 체크아웃이나 폴더 안의 탭에는 컴퓨터 아이콘이 중복 표시되지 않으며, 하위 탭이 다른 컴퓨터에서 실행되는 경우에만 표시됩니다.

행을 클릭하면 그 컴퓨터로 연결된 [터널](/docs/machines/tunnels/)이 표시됩니다. 버전, 운영체제, 모든 동작을 보려면 `⋯` 메뉴를 열거나 행을 마우스 오른쪽 버튼으로 클릭하세요. 이 메뉴에는 **Check Agents…**(그 컴퓨터가 펼쳐진 상태로 **Preferences → Agents**를 염)와 **Automation Runs…**(그 컴퓨터에 남겨 둘 완료된 [자동화 실행](/docs/automations/runs/#cleanup-of-old-runs) 개수를 설정함)도 있습니다. 이름을 바꾸려면 이름을 두 번 클릭하세요.

### 컴퓨터의 아이콘과 색상 변경하기 {#change-a-machines-icon-and-color}

{{< screenshot src="worker-appearance-dialog" alt="gpu-devbox의 Customize Worker 대화 상자. 예시 체크아웃 행이 포함된 실시간 미리 보기, 주황색이 선택된 테마 색상 견본 13개, Random 버튼, 아이콘 카테고리 탭, 검색 상자, 아이콘 격자가 표시되어 있습니다." caption="컴퓨터에 사용할 테마 색상과 아이콘을 선택하세요." >}}

1. **Workers**에서 컴퓨터 아이콘을 클릭하거나, `⋯` 메뉴를 열고 **Change Icon & Color…**\ 를 선택하세요.
2. 테마 팔레트에서 색상을 고르거나 **Random**을 클릭해 다른 색상으로 바꾸세요.
3. 아이콘을 선택한 다음 **Save**를 클릭하세요. **OS & Devices**에는 Ubuntu, Debian, Fedora 같은 Linux 배포판의 아이콘이 있습니다. **Server & Cloud**에는 Docker, Kubernetes 같은 플랫폼의 아이콘이 있습니다. 검색 상자에서는 Lucide 아이콘 전체를 포함해 모든 카테고리를 검색할 수 있습니다.

선택한 아이콘과 색상은 해당 컴퓨터에 저장되며 테마를 바꿀 때 자동으로 맞춰집니다. `leapmux daemon worker register` 명령에 `--icon`과 `--icon-color` 플래그를 전달해 지정할 수도 있습니다. 예를 들어 `--icon os:ubuntu`, `--icon platform:docker`, `--icon lucide:rocket` 중 하나를 사용하세요.

에이전트, 터미널, 브라우저 탭을 시작할 때는 런처의 **Worker** 메뉴에서 컴퓨터를 선택합니다.

## 컴퓨터 추가하기 {#add-a-machine}

| 상황 | 조치 |
| --- | --- |
| `ssh`로 접속할 수 있는 컴퓨터 | 섹션 헤더에서 `>_`를 클릭하세요. [SSH로 컴퓨터 추가하기](/docs/machines/ssh-hosts/)를 참고하세요. |
| `ssh`로 접속할 수 없거나, Windows를 사용하거나, 내 컴퓨터가 꺼져 있을 때도 접속할 수 있어야 하는 컴퓨터 | 섹션 헤더에서 **+**\ 를 클릭하세요. [SSH로 접속할 수 없는 컴퓨터 추가하기](/docs/machines/outbound-worker/)를 참고하세요. |
| 지금 쓰는 컴퓨터이고, LeapMux Desktop이 다른 컴퓨터의 Hub에 연결되어 있음 | **Preferences → Desktop → Run local Worker on this device**를 켜세요. |

마지막 행의 로컬 Worker는 LeapMux Desktop이 열려 있고 로그인되어 있는 동안 실행됩니다. 로그아웃하거나, **Switch Mode…**\ 를 선택하거나, 앱을 종료하면 이 Worker의 에이전트가 중지됩니다.

## 컴퓨터가 오프라인일 때 {#when-a-machine-is-offline}

Worker는 자동으로 다시 연결됩니다. 실패할 때마다 더 오래 기다리지만, 약 4분을 넘기지는 않습니다. 더 빨리 연결하려고 Worker를 다시 시작하지는 마세요. 다시 시작하면 그 Worker의 에이전트와 셸이 종료됩니다.

이름 아래의 줄에 무엇이 문제인지 나옵니다.

| 텍스트 | 의미 | 버튼 |
| --- | --- | --- |
| **Worker offline** | 컴퓨터가 Hub에 연결되어 있지 않습니다. | **Refresh Status**는 상태를 다시 읽습니다. |
| **Connection interrupted** | 컴퓨터는 온라인이지만, 이 창과 컴퓨터의 연결이 끊겼습니다. | **Retry Connection**은 바로 연결합니다. |
| **Reconnecting…** | 이 컴퓨터의 로컬 Worker가 다음 연결 시도를 기다리고 있습니다. | **Reconnect**는 바로 연결합니다. |
| **Local Worker failed** | 이 컴퓨터의 로컬 Worker가 시작되지 않았습니다. | **Retry Local Worker**는 다시 시작합니다. |
| **SSH disconnected** 또는 **Sign-in required** | LeapMux의 SSH 연결이 끊겼습니다. | [다시 연결하기](/docs/machines/ssh-hosts/#reconnect)를 참고하세요. |
| **Unknown host key** | `ssh`를 실행하는 컴퓨터가 이 SSH 컴퓨터의 키를 모릅니다. | **Verify Key**는 키를 표시하므로 [비교할 수 있습니다](/docs/machines/ssh-hosts/#check-the-key-of-the-machine). |
| **Host key changed** | SSH 컴퓨터가 이전과 다른 키를 제시합니다. | **Verify Key**는 새 키와 [해결 방법](/docs/machines/ssh-hosts/#ssh-host-key-changed)을 표시합니다. |

게이트웨이가 오프라인이라고 나오면 그 줄에 표시된 컴퓨터를 켜세요. 그 컴퓨터가 이 컴퓨터로 [SSH 연결](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)을 만듭니다.

컴퓨터가 계속 오프라인이면, 켜져 있고, 깨어 있고, 네트워크에 연결되어 있는지 확인하세요. 그런 다음 그 컴퓨터에서 `leapmux daemon worker status`를 실행하세요. 다른 원인은 [컴퓨터와 네트워크 문제 해결하기](/docs/troubleshooting/workers-and-network/)를 참고하세요.

## 컴퓨터의 Worker를 중지하거나 다시 시작하기 {#stop-or-restart-a-machine}

중지하든 다시 시작하든, 모든 워크스페이스에서 그 컴퓨터의 에이전트, 셸, 브라우저 탭, 터널이 전부 종료됩니다. 컴퓨터의 등록은 유지되고, LeapMux는 대화와 각 터미널의 마지막 화면을 보관합니다. 이 컴퓨터가 다른 컴퓨터를 SSH로 연결하고 있다면 그 연결도 끊기지만, 그 컴퓨터들의 에이전트는 계속 실행됩니다.

1. 컴퓨터의 메뉴를 열고 **Restart Worker…** 또는 **Stop Worker…**\ 를 선택하세요.
2. **View Affected Tabs**를 열고 중요한 작업이 실행되고 있지 않은지 확인하세요.
3. **Restart Worker** 또는 **Stop Worker**를 클릭하세요. 작업이 실행 중이면 다시 시작 버튼에 **Stop Work and Restart**라고 표시됩니다. 60초가 넘게 지났으면 목록이 최신 상태가 아닐 수 있으므로 먼저 **Check Again**을 클릭하세요.

다시 시작하면 에이전트가 자동으로 다시 시작되고 대화를 유지합니다. 재시작으로 끊긴 턴은 이어지지 않습니다. [중지된 뒤 복원되는 것](/docs/machines/keep-agents-running/#what-comes-back-after-a-stop)을 참고하세요.

중지한 뒤에 다시 시작하는 방법은 Worker가 실행되는 방식에 따라 다릅니다.

| Worker의 실행 방식 | 다시 시작하는 방법 |
| --- | --- |
| 백그라운드 서비스 | 그 컴퓨터에서 `leapmux daemon worker start`를 실행하세요. 다음에 로그인하거나 부팅할 때도 시작됩니다. |
| SSH | 컴퓨터의 메뉴에서 **Connect SSH** 또는 **Reconnect SSH**를 선택하세요. |
| LeapMux Desktop의 로컬 Worker | **Run local Worker on this device**를 다시 켜세요. |
| 터미널에서 `leapmux daemon worker run`으로 실행 | 명령을 다시 실행하세요. |

LeapMux는 해당 컴퓨터에 사용할 수 없는 동작을 비활성화합니다.

- **Solo 모드로 쓰는 내 컴퓨터:** Worker가 LeapMux 자체의 일부입니다. LeapMux Desktop을 종료했다가 다시 열거나 `leapmux daemon solo restart`를 실행하세요.
- **LeapMux Desktop의 로컬 Worker:** 그 컴퓨터에서만 중지할 수 있습니다. Worker를 다시 시작하려면 앱을 다시 시작하세요.
- **컨테이너:** Worker를 다시 시작할 수는 있지만, 중지는 컨테이너 도구로만 할 수 있습니다.
- **오프라인 컴퓨터 또는 관리자 권한으로 실행되는 Worker:** 그 컴퓨터에서 직접 명령을 사용하세요.

대화 상자에 **Restart unconfirmed** 또는 **Stop unconfirmed**가 표시되면, LeapMux가 결과를 확인하기 전에 연결이 끊긴 것입니다. 다시 시도하기 전에 컴퓨터를 확인하세요.

같은 메뉴의 **Restart Hermes Gateway…**\ 는 다른 서비스를 제어합니다. [Hermes 게이트웨이 다시 시작하기](/docs/agents/hermes-gateway/)를 참고하세요.

## 컴퓨터의 버전이 다를 때 {#when-a-machine-has-another-version}

컴퓨터에서는 Hub와 같은 버전의 LeapMux를 실행하는 것이 좋습니다. 버전이 다르면 일부 탭을 다시 열 수 없습니다. 이름 아래의 줄에 다음 텍스트 중 하나가 표시됩니다.

- **Update available:** LeapMux가 이 SSH 컴퓨터를 대신 업데이트할 수 있습니다. **Update**를 클릭하세요. [컴퓨터의 LeapMux 업데이트하기](/docs/machines/ssh-hosts/#update-leapmux-on-the-machine)를 참고하세요.
- **Newer than Hub** 또는 **Build mismatch:** **Details**를 클릭하면 버전을 비교하고 명령을 복사할 수 있습니다.

백그라운드 서비스이면 그 컴퓨터에 Hub와 같은 버전을 설치하고 그곳에서 Worker를 다시 시작하세요. 이렇게 하면 그 컴퓨터의 에이전트와 셸이 종료됩니다. 컨테이너를 포함한 자세한 방법은 [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/)에 나와 있습니다.

## 컴퓨터의 키가 바뀌었을 때 {#when-the-key-of-a-machine-changed}

각 Worker에는 자신의 신원을 증명하는 키가 있습니다. LeapMux는 처음 연결할 때 키를 기억합니다. 나중에 키가 달라지면 LeapMux는 그 컴퓨터에 아무것도 보내지 않고 **Worker public key changed**를 엽니다.

이런 일은 드뭅니다. Worker는 자신의 키를 유지하며, 다시 등록한 컴퓨터는 이 경고 없이 새 컴퓨터로 취급됩니다. 키가 다르면 다른 프로그램이 내 컴퓨터를 사칭하고 있을 수 있습니다. 키를 수락하기 전에 확인하세요.

{{< screenshot src="worker-key-mismatch" alt="Worker public key changed 대화 상자. 예상한 키와 제시된 키의 SHA-256 값과 전체 공개 키, Reject 버튼과 Accept 버튼이 있습니다." caption="Announced 값을 그 컴퓨터에서 직접 확인한 값과 비교하세요." >}}

1. **Announced** 아래의 **SHA-256** 값을 복사하고 **Reject**를 클릭하세요.
2. `ssh` 등을 사용해 LeapMux를 거치지 않고 그 컴퓨터에서 셸을 여세요.
3. Worker의 상태를 확인하세요.

   ```bash
   leapmux daemon worker status
   ```

4. `Key SHA-256` 줄을 복사한 값과 비교하세요.
5. 값이 같으면 **Workers**에서 컴퓨터의 메뉴를 열고 **Verify Worker Key…**\ 를 선택하세요. 대화 상자에서 **Accept**를 클릭하고, 한 번 더 클릭해 확정하세요.
6. 값이 다르면 키를 수락하지 마세요. Hub를 운영하는 사람에게 알리세요.

다음 컴퓨터에서는 3단계의 명령이 다릅니다.

- **Solo 모드의 LeapMux Desktop이나 `leapmux up`을 쓰는 컴퓨터:** `leapmux daemon solo status`
- **컨테이너의 Worker:** `docker exec <container> leapmux daemon worker status`
- **LeapMux가 SSH로 연결하는 컴퓨터:** 다음 명령의 출력에서 마지막 줄에 있는 `key_sha256`이 그 값입니다.

  ```bash
  grep 'worker initialized' ~/.local/state/leapmux/ssh-worker/hubs/*/worker.log
  ```

### 명령이 키를 거부할 때 {#when-a-command-refuses-the-key}

`leapmux` 명령은 앱과 별도로 키를 기억합니다. 키를 거부하면 `presented` 뒤에 새 값을 출력합니다. 같은 방법으로 그 값을 비교하세요. 값이 맞으면 명령이 실패한 컴퓨터에서 이전 키를 제거하세요.

```bash
leapmux worker pins list
leapmux worker pins remove <worker>
```

실패한 명령에 `--hub`를 썼다면 여기에도 같은 `--hub`를 지정하세요. 다음에 연결할 때 새 키가 저장됩니다.

Worker도 사용자의 다른 Worker의 키를 기억합니다. 이 키는 워크스페이스 제목과 공유 메모리의 변경 사항을 보낼 때, 그리고 탭에서 시작하는 터널에 필요합니다. 어떤 컴퓨터의 키가 저장된 키와 다르면 그동안 그 컴퓨터는 변경 사항을 받지 못하며, **Preferences → Memory**에 이 사실이 표시됩니다. 새 키를 확인했으면, 키를 거부하는 컴퓨터에서 저장된 키를 제거하세요.

```bash
leapmux daemon worker cross-worker-pins list
leapmux daemon worker cross-worker-pins remove <worker-id>
```

이 앱이나 브라우저가 신뢰하는 각 키의 SHA-256 값을 보려면 **Preferences → Advanced → Trusted Worker keys**를 여세요.

## 컴퓨터 제거하기 {#remove-a-machine}

메뉴의 **Deregister…**\ 는 그 컴퓨터에서 실행되는 모든 것을 종료하고 LeapMux에서 컴퓨터를 제거합니다. SSH 컴퓨터의 메뉴에는 대신 [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove)가 있습니다. 컴퓨터를 다시 사용하려면 다시 추가하세요. 그 컴퓨터의 디스크에 무엇이 남는지는 [Worker 관리하기](/docs/self-hosting/managing-workers/#remove-a-worker)에서 설명합니다.

이 컴퓨터가 사용자의 유일한 컴퓨터라면 [워크스페이스 제목과 공유 메모리](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles)도 잃게 됩니다. 이때는 대화 상자에서 이에 동의해야 합니다.

## 관련 문서 {#related}

- [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/): 각 동작이 에이전트에 어떤 영향을 주는지 알아봅니다.
- [다른 컴퓨터의 서비스에 연결하기](/docs/machines/tunnels/): 이 목록에 있는 터널을 설명합니다.
- [신뢰 모델](/docs/security/trust-model/): LeapMux가 키를 기억하는 이유와 Hub가 볼 수 있는 것을 알아봅니다.
