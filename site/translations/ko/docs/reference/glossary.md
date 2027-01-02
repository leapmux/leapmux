---
title: "용어집"
description: "LeapMux와 문서에서 쓰는 용어의 의미를 에이전트(agent)부터 워크트리(worktree)까지 설명합니다. 항목마다 짧은 정의와, 그 용어를 설명하는 페이지의 링크가 있습니다."
type: docs
weight: 6
source_blob: ce82ced4e3a4071415c7ea21701a39c1e627d92c
---

이 페이지에서는 LeapMux와 문서에서 쓰는 용어를 정의합니다. 항목마다 자세한 내용을 다루는 페이지의 링크가 있습니다.

## A {#a}

### Active client(활성 클라이언트) {#active-client}

모든 기기를 통틀어 마지막으로 사용한 창 또는 브라우저 탭 하나입니다. 에이전트가 턴을 마치면 활성 클라이언트에서만 소리가 납니다. [턴이 끝나면 소리로 알림 받기](/docs/workspace/attention/#hear-when-a-turn-ends)를 참고하세요.

### Agent(에이전트) {#agent}

Claude Code나 Codex처럼 사용자를 대신해 코드를 작성하고 명령을 실행하는 프로그램입니다. LeapMux는 서로 다른 에이전트 {{< agent-provider-count >}}종을 지원합니다. 에이전트마다 별도의 에이전트 탭에서 실행하며, 사용자가 컴퓨터에 설치한 명령을 사용합니다. [에이전트와 채팅하기](/docs/agents/chat/)를 참고하세요.

### Agent Skill {#agent-skill}

여러 에이전트에 작업을 나누는 방법처럼, 에이전트에 한 가지 작업을 가르치는 지침 파일입니다. LeapMux에는 Agent Skill 모음이 포함되어 있습니다. [Agent Skills](/docs/cli/agent-skills/)를 참고하세요.

### App(앱) {#app}

`leapmux` 명령이나 직접 만든 도구처럼 LeapMux 계정에 대한 접근 권한을 요청하는 프로그램입니다. 앱이 요청하는 권한은 [동의 페이지](#consent-page)에서 허용하거나 거부합니다. [계정과 연결된 앱](/docs/preferences/account/)을 참고하세요.

### App registration(앱 등록) {#app-registration}

Hub에서 [앱](#app)을 설명하는 항목입니다. 앱의 이름, 앱에 허용된 리디렉션 주소, 앱이 요청할 수 있는 권한이 들어 있습니다. 직접 등록한 앱은 자신에게만 보이고, 관리자가 등록한 Hub 전체 앱은 모든 사용자에게 보입니다. [앱 권한 부여](/docs/self-hosting/app-authorization/)를 참고하세요.

### Approval prompt(승인 요청) {#approval-prompt}

명령 실행 같은 작업을 해도 되는지 에이전트가 묻는 메시지로, 컴포저 위에 나타납니다. 에이전트는 답을 받을 때까지 기다립니다. [권한과 승인](/docs/agents/permissions/#answer-an-approval-prompt)을 참고하세요.

### Artifact(아티팩트) {#artifact}

보고서, 다이어그램, 표, 이미지, 웹 페이지처럼 에이전트나 스크립트가 LeapMux에 저장하는 문서입니다. 변경할 때마다 새 버전이 생깁니다. [아티팩트](/docs/workspace/artifacts/)를 참고하세요.

### Artifact group(아티팩트 그룹) {#artifact-group}

한 번의 테스트 실행에서 나온 스크린샷과 보고서처럼 서로 관련된 [아티팩트](#artifact)를 모아 둔 폴더입니다. 안에 하위 그룹을 둘 수 있으며, 그룹 안의 각 아티팩트는 자체 버전을 유지합니다. [아티팩트 그룹](/docs/workspace/artifact-groups/)을 참고하세요.

### Automation(자동화) {#automation}

사용자의 Worker 중 하나에서 에이전트를 시작하거나 터미널 명령을 실행하는 반복 작업입니다. 각 자동화는 자체 워크스페이스를 가지며 실행 목록을 유지합니다. [자동화](/docs/automations/)를 참고하세요.

## B {#b}

### Branch prefix(브랜치 접두사) {#branch-prefix}

**Create New Worktree**나 **Create New Branch**를 사용할 때 [자동화](#automation)가 실행마다 생성하는 브랜치 이름의 고정된 시작 부분입니다(예: `automation/ci`). [자동화 만들기](/docs/automations/create-an-automation/)를 참고하세요.

### Browser tab(브라우저 탭) {#browser-tab}

웹 페이지를 보여 주는 탭입니다. 브라우저가 사용자의 컴퓨터 중 하나에서 실행되므로, 그 컴퓨터의 `localhost`에 있는 페이지도 열 수 있습니다. 사용자와 에이전트가 모두 이 페이지를 사용할 수 있습니다. [브라우저 탭](/docs/workspace/browser/)을 참고하세요.

## C {#c}

### Channel(채널) {#channel}

앱과 Worker 하나를 잇는 암호화된 연결입니다. Hub는 채널의 데이터를 전달하지만 읽을 수는 없습니다. [암호 기술](/docs/security/cryptography/)을 참고하세요.

### Checkout(체크아웃) {#checkout}

Git 저장소의 작업 사본이 있는 디렉터리입니다. `git clone`으로 만든 메인 체크아웃이거나, 여기에 연결된 [워크트리](#worktree)입니다. [워크트리와 브랜치](/docs/workspace/worktrees-and-branches/)를 참고하세요.

### Child tab(하위 탭) {#child-tab}

다른 탭에 속한 탭입니다. 예를 들어 첫 번째 에이전트가 연 두 번째 에이전트가 여기에 해당합니다. 사이드바에서 상위 탭 아래에 표시되며, 상위 탭을 닫으면 하위 탭도 닫힙니다. [탭 열기](/docs/workspace/open-a-tab/#open-a-child-tab)를 참고하세요.

### Composer(컴포저) {#composer}

채팅 아래에 있는 메시지 입력란입니다. **+** 메뉴, **Send** 버튼, 상태 표시줄이 있습니다. [에이전트와 채팅하기](/docs/agents/chat/)를 참고하세요.

### Condition(조건) {#condition}

일정이나 검사로 시작되는 각 실행 직전에 실행되는 [자동화](#automation)의 선택적 **Only if** 셸 명령입니다. 종료 코드 `0`은 실행을 허용하고, `1`은 건너뛰며, `2` 이상은 오류입니다. [검사와 조건](/docs/automations/checks/)을 참고하세요.

### Connected app(연결된 앱) {#connected-app}

자신의 계정을 사용하도록 허용한 [앱](#app)입니다. 앱은 실행되는 컴퓨터마다 별도의 자격 증명을 보유하므로, 컴퓨터 한 대의 접근 권한만 회수할 수 있습니다. [계정과 연결된 앱](/docs/preferences/account/#connected-apps)을 참고하세요.

### Consent page(동의 페이지) {#consent-page}

[앱](#app)이 무엇을 요청하는지 Hub가 보여 주는 페이지입니다. **Deny** 버튼과 **Allow** 버튼이 있습니다. [계정과 연결된 앱](/docs/preferences/account/#decide-whether-to-allow-an-app)을 참고하세요.

## D {#d}

### Delegation token(위임 토큰) {#delegation-token}

Worker의 탭에서 `leapmux` 명령이 로그인 없이 작동하게 하는 자격 증명입니다. Worker는 자신의 모든 에이전트와 터미널이 함께 쓰는 위임 토큰을 하나 보유합니다. 이 토큰은 사용자의 모든 Worker와 워크스페이스에서 사용자의 권한으로 작업하지만, 계정을 변경하거나 Hub 또는 Worker를 관리할 수는 없습니다. Worker의 마지막 에이전트나 터미널이 닫히면 토큰도 무효화됩니다. [로그인과 권한 상승](/docs/security/authentication/)을 참고하세요.

### Distributed mode(Distributed 모드) {#distributed-mode}

한 컴퓨터에서 Hub를 실행하고 다른 컴퓨터에서 Worker를 실행하는 LeapMux 실행 방식입니다. 반대되는 방식은 [Solo 모드](#solo-mode)입니다. [구성 선택하기](/docs/getting-started/choose-a-setup/)를 참고하세요.

### Draft(초안) {#draft}

아직 시작하지 않은 새 탭입니다. LeapMux는 초안에 입력한 텍스트와 선택 사항을 이 브라우저에 최대 30일 동안 보관합니다. [탭 열기](/docs/workspace/open-a-tab/#drafts)를 참고하세요.

## E {#e}

### Effort(추론 강도) {#effort}

에이전트가 작업하기 전에 얼마나 많이 생각할지 정하는 설정입니다. 선택할 수 있는 단계는 모델에 따라 다릅니다. [에이전트와 채팅하기](/docs/agents/chat/#effort)를 참고하세요.

### Elevation(권한 상승) {#elevation}

본인임을 확인한 뒤 이어지는 {{< duration elevation-window >}}입니다. 이 시간 동안 LeapMux는 비밀번호 변경처럼 민감한 작업을 허용합니다. 비밀번호나 패스키로 확인합니다. 둘 다 없는 계정은 연결된 로그인 제공자에서 다시 로그인합니다. 이 확인을 step-up이라고도 합니다. [로그인과 권한 상승](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)을 참고하세요.

### End-to-end encryption(종단간 암호화) {#end-to-end-encryption}

앱에서 Worker까지 적용되는 암호화입니다. 그래서 둘 사이에 있는 Hub는 채팅, 터미널, 파일을 읽을 수 없습니다. 양자 컴퓨터의 공격에도 견디는 알고리즘을 사용합니다. [신뢰 모델](/docs/security/trust-model/)을 참고하세요.

### Event(이벤트) {#event}

[자동화](#automation)의 [실행](#run)을 시작하는 **Starts on** 아래의 일정, 검사 명령 또는 웹훅입니다. 자동화 하나에 있는 여러 이벤트는 OR로 동작합니다. [자동화 만들기](/docs/automations/create-an-automation/)를 참고하세요.

## F {#f}

### Floating window(플로팅 창) {#floating-window}

LeapMux 안에서 타일 위에 떠 있는 창입니다. 옮기거나 크기를 조절할 수 있습니다. 탭을 담으며, 그 안에 자체 타일을 둘 수 있습니다. [타일과 플로팅 창](/docs/workspace/layout/#float-a-tab-above-the-tiles)을 참고하세요.

### Frontend {#frontend}

LeapMux에서 눈에 보이는 부분입니다. 브라우저에 열린 웹 페이지이거나 LeapMux Desktop의 창입니다. [LeapMux의 작동 방식](/docs/getting-started/how-it-works/)을 참고하세요.

## G {#g}

### Gateway Worker(게이트웨이 Worker) {#gateway-worker}

다른 컴퓨터로 SSH 연결을 여는 Worker입니다. 자신이 있는 컴퓨터의 SSH 키와 SSH 설정을 사용합니다. [SSH로 컴퓨터 추가하기](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)를 참고하세요.

### Git mode(Git 모드) {#git-mode}

새 탭이 작업할 위치를 정하는 런처의 선택 항목입니다. 선택한 폴더, 다른 브랜치, [워크트리](#worktree) 중에서 고릅니다. 기본값은 **Use Current State**입니다. [워크트리와 브랜치](/docs/workspace/worktrees-and-branches/#the-five-git-modes)를 참고하세요.

### Grid(그리드) {#grid}

행과 열로 나눈 타일입니다. 최대 20행 20열까지 나눌 수 있습니다. [타일과 플로팅 창](/docs/workspace/layout/#make-a-grid)을 참고하세요.

## H {#h}

### Hub {#hub}

브라우저와 Worker를 연결하는 서버입니다. 계정, 워크스페이스, 레이아웃을 보관합니다. 채팅, 파일, 워크스페이스의 제목, 공유 메모리는 Hub에 암호화된 형태로만 보입니다. [LeapMux의 작동 방식](/docs/getting-started/how-it-works/)을 참고하세요.

## I {#i}

### Input queue(입력 대기열) {#input-queue}

에이전트를 기다리는 메시지의 목록입니다. 메시지의 순서를 바꾸고, 메시지를 편집하거나 예약하고, 대기열을 일시 정지할 수 있습니다. [메시지 대기열, 예약, 작업 중 지시](/docs/agents/input-queue/)를 참고하세요.

## L {#l}

### Landmark(주요 지점) {#landmark}

자신이 보낸 메시지, 오류, 턴의 끝처럼 채팅에서 바로 이동할 수 있는 위치입니다. [긴 채팅에서 원하는 위치 찾기](/docs/agents/transcript-navigation/)를 참고하세요.

### Launch defaults(시작 기본값) {#launch-defaults}

새 에이전트 탭, 다른 에이전트가 연 에이전트, 새 자동화에 대해 **Preferences → Agents**에서 정하는 계정 전체의 시작 에이전트, 모델, 추론 강도, 권한 설정입니다. [시작 기본값](/docs/agents/permissions/#launch-defaults)을 참고하세요.

### Launcher(런처) {#launcher}

에이전트, 터미널, 브라우저 탭을 여는 양식입니다. 여기에서 컴퓨터, 폴더, 옵션을 선택합니다. [에이전트 시작하기](/docs/agents/start-an-agent/)를 참고하세요.

### `leapmux` 명령 {#leapmux-command}

LeapMux의 명령줄 도구입니다. 앱에서 하는 일을 셸에서 할 수 있으며, 짧은 이름은 `lmx`입니다. LeapMux 안의 탭에는 이미 준비되어 있습니다. 단, LeapMux Desktop의 `.AppImage` 파일을 쓰는 경우는 예외입니다. [명령줄 사용하기](/docs/cli/cli-guide/)를 참고하세요.

### LeapMux Desktop {#leapmux-desktop}

macOS, Windows, Linux용 앱입니다. 사용자의 컴퓨터에서 모든 구성 요소를 실행하거나, 다른 컴퓨터의 Hub에 연결할 수 있습니다. [LeapMux 설치하기](/docs/getting-started/installation/)를 참고하세요.

### Local Worker(로컬 Worker) {#local-worker}

원격 Hub를 사용하는 동안 LeapMux Desktop이 사용자의 컴퓨터에서 실행할 수 있는 Worker입니다. **Run local Worker on this device**로 켭니다. [환경설정](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub)을 참고하세요.

## N {#n}

### Network Worker(네트워크 Worker) {#network-worker}

브라우저 탭이 네트워크를 빌려 쓰는 두 번째 Worker입니다. 브라우저 자체는 다른 Worker에서 실행됩니다. [브라우저 탭](/docs/workspace/browser/#use-the-network-of-another-machine)을 참고하세요.

## P {#p}

### Permission(권한) {#permission}

`file:read`나 `terminal:write`처럼 [앱](#app)이 계정으로 할 수 있는 일 한 가지입니다. 기술 용어로는 scope라고 합니다. 어떤 권한도 앱이 사용자보다 더 많은 일을 할 수 있게 하지는 않습니다. [앱 권한 부여](/docs/self-hosting/app-authorization/#permissions)를 참고하세요.

### Permission mode(권한 모드) {#permission-mode}

에이전트가 어떤 경우에 사용자에게 먼저 묻고 작업할지 정하는 에이전트 설정입니다. 에이전트마다 모드가 다릅니다. [권한과 승인](/docs/agents/permissions/)을 참고하세요.

### Permission preset(권한 프리셋) {#permission-preset}

에이전트의 모든 권한 설정을 한 번에 지정하는 선택 항목입니다. 에이전트가 그 설정을 어떤 이름으로 부르든 똑같이 쓸 수 있습니다. **Smart permissions**와 **Bypass permissions**가 그 예입니다. [권한과 승인](/docs/agents/permissions/)을 참고하세요.

### Pin(고정) {#pin}

무언가를 제자리에 유지하는 표시입니다. 고정한 탭은 목록 맨 앞에 유지되며, 고정을 해제하기 전에는 닫을 수 없습니다. [탭](/docs/workspace/tabs/#pin-a-tab)을 참고하세요. 고정한 워크스페이스는 다른 워크스페이스보다 위에 표시됩니다. [워크스페이스 관리하기](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)를 참고하세요. 고정한 체크아웃은 마지막 탭을 닫은 뒤에도 사이드바에 남습니다. [워크스페이스 관리하기](/docs/workspace/workspaces/#pin-a-repository-or-a-folder)를 참고하세요. 고정된 키는 기기가 신뢰하는 Worker의 키입니다. [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/)를 참고하세요.

### Primary folder(주 폴더) {#primary-folder}

에이전트에 폴더를 둘 이상 지정했을 때 에이전트가 시작하는 폴더입니다. Git 모드는 이 폴더에만 적용됩니다. [에이전트 시작하기](/docs/agents/start-an-agent/#give-the-agent-more-folders)를 참고하세요.

### Provider(제공자) {#provider}

Claude Code나 Codex 같은 에이전트의 종류입니다. 로그인 제공자는 다른 뜻입니다. 로그인 제공자는 Hub에 로그인할 때 사용하는 계정을 제공하는 서비스로, GitHub가 그 예입니다. [에이전트 기능 매트릭스](/docs/reference/agent-feature-matrix/)와 [로그인 제공자](/docs/self-hosting/sign-in-providers/)를 참고하세요.

### PTY {#pty}

의사 터미널(pseudo-terminal)입니다. LeapMux 같은 프로그램이 실제 셸을 실행할 수 있게 하는 운영체제의 기능입니다. 터미널 탭마다 하나씩 사용합니다. [터미널](/docs/workspace/terminals/)을 참고하세요.

## Q {#q}

### Quake terminal(Quake 터미널) {#quake-terminal}

어느 탭에서나 ``⌃` `` / ``Ctrl+` ``로 탭 위에 열고 닫는 셸입니다. 한 컴퓨터의 같은 폴더에서 작업하는 모든 탭이 Quake 터미널 하나를 함께 씁니다. [터미널](/docs/workspace/terminals/#quake-terminal)을 참고하세요.

## R {#r}

### Random delay(무작위 지연) {#random-delay}

[자동화](#automation) 이벤트의 예정 시각 이후에 LeapMux가 실행마다 무작위 시작 시점을 고르는 선택적 구간입니다. [Start(무작위 지연)로 실행 시점 분산하기](/docs/automations/create-an-automation/#spread-runs-with-start-random-delay)를 참고하세요.

### Registration key(등록 키) {#registration-key}

브라우저에서 승인하지 않고도 컴퓨터 한 대를 Hub에 등록할 수 있게 하는 키입니다. 스크립트에서 사용합니다. 한 번만 쓸 수 있으며, {{< duration registration-key-ttl >}} 동안 유효합니다. [스크립트로 등록하기](/docs/self-hosting/managing-workers/#register-from-a-script)를 참고하세요.

### Role(역할) {#role}

"Reviewer"처럼 에이전트를 위해 계정이나 저장소 안의 `.leapmux/conf/roles.yaml`에 정의하는 업무입니다. 지침, 선택적인 **When to use it** 설명, 순서가 정해진 에이전트 목록(프로그램, 모델, 추론 강도, 권한, 옵션, 컴퓨터, 운영체제)이 들어 있습니다. 계정 역할에는 역할 적용 범위의 공유 메모리도 있지만, 저장소 역할에는 없습니다. [에이전트에 역할 맡기기](/docs/workspace/shared-memory/#give-an-agent-a-role)를 참고하세요.

### Run(실행) {#run}

[자동화](#automation)의 한 번의 실행입니다. 주 탭(에이전트 또는 터미널), 같은 Worker에서 연 모든 하위 탭, 그리고 생성한 임시 워크트리나 스크래치 폴더를 포함합니다. [실행, 정리, 에이전트의 변경 사항](/docs/automations/runs/)을 참고하세요.

## S {#s}

### Scratch folder(스크래치 폴더) {#scratch-folder}

저장소 밖에서 실험할 수 있도록 LeapMux가 만드는 새 폴더입니다. 탭을 닫아도 폴더의 파일은 컴퓨터에 남으며, 사용자가 폴더를 삭제하도록 선택한 경우에만 삭제됩니다. [에이전트 시작하기](/docs/agents/start-an-agent/#work-without-a-project)를 참고하세요.

### Scroll rail(스크롤 레일) {#scroll-rail}

긴 채팅의 오른쪽 가장자리입니다. [주요 지점](#landmark)이 작은 표시로 나타납니다. [긴 채팅에서 원하는 위치 찾기](/docs/agents/transcript-navigation/#jump-with-the-scroll-rail)를 참고하세요.

### Service(서비스) {#service}

사용자가 로그인하거나 컴퓨터가 시작될 때 운영체제가 자동으로 시작하는 프로그램입니다. LeapMux는 서비스로 실행할 수 있습니다. [서비스로 실행하기](/docs/self-hosting/services/)를 참고하세요.

### Session(세션) {#session}

에이전트와 나눈 대화를 저장한 것입니다. 에이전트가 있는 컴퓨터에 남아 있으며, 다시 시작한 뒤에도 이어 갈 수 있습니다. [다시 시작, 재개, 분기](/docs/agents/restart-and-fork/)를 참고하세요.

계정에서 세션은 브라우저 하나의 로그인, 또는 컴퓨터 한 대에 있는 LeapMux Desktop의 로그인을 뜻합니다. [다른 기기 로그아웃하기](/docs/preferences/account/#sign-out-another-device)를 참고하세요.

### Shared memory(공유 메모리) {#shared-memory}

개발사에 관계없이 사용자의 모든 에이전트가 읽는 정보와 지침입니다. 정보 하나를 항목이라고 합니다. 메모리 전체가 사용자의 컴퓨터마다 저장됩니다. [공유 메모리와 역할](/docs/workspace/shared-memory/)을 참고하세요.

### Side chat(사이드 채팅) {#side-chat}

에이전트와의 대화에 남기지 않고 에이전트에 하는 질문과, 그 답변 및 후속 질문입니다. [사이드 채팅에서 질문하기](/docs/agents/side-chats/)를 참고하세요.

### Snapshot(스냅샷) {#snapshot}

한 시점의 상태를 저장한 것입니다. 워크트리에서는 테스트하려는 여러 브랜치를 합친 결과를 뜻합니다. [병합하기 전에 병렬 작업 검증하기](/docs/guides/verify-parallel-work/)를 참고하세요. 브라우저 탭에서는 에이전트가 읽을 수 있도록 페이지를 텍스트로 나타낸 내용을 뜻합니다. [에이전트가 브라우저를 사용하게 하기](/docs/cli/agent-browser/)를 참고하세요.

### Solo mode(Solo 모드) {#solo-mode}

한 사람이 쓰는 LeapMux 실행 방식입니다. 컴퓨터 한 대에서 프로그램 하나가 Hub와 Worker를 함께 실행합니다. LeapMux Desktop과 `leapmux up`에서 모두 이 방식을 쓸 수 있습니다. [구성 선택하기](/docs/getting-started/choose-a-setup/)를 참고하세요.

### SSH bridge(SSH 브리지) {#ssh-bridge}

SSH로 추가한 컴퓨터가 Hub에 접속할 때 거치는 연결입니다. SSH 연결 안에서 작동하므로, 그 컴퓨터가 Hub에 직접 연결할 필요가 없습니다. [SSH 옵션과 호스트 키](/docs/machines/ssh-options/#transport)를 참고하세요.

### SSH host(SSH 호스트) {#ssh-host}

LeapMux가 SSH로 접속하는 컴퓨터입니다. LeapMux가 그 컴퓨터에 Worker를 직접 설치합니다. [SSH로 컴퓨터 추가하기](/docs/machines/ssh-hosts/)를 참고하세요.

### Start screen(시작 화면) {#start-screen}

LeapMux Desktop의 첫 화면입니다. 여기에서 **Solo** 또는 **Distributed**를 선택합니다. [LeapMux 설치하기](/docs/getting-started/installation/)를 참고하세요.

### Steer(진행 중인 턴에 지시하기) {#steer}

에이전트의 진행 중인 턴에 메시지를 보내, 턴이 끝나기 전에 에이전트가 읽게 하는 것입니다. [메시지 대기열, 예약, 작업 중 지시](/docs/agents/input-queue/)를 참고하세요.

### Subagent(하위 에이전트) {#subagent}

에이전트가 작업의 일부를 맡기려고 스스로 시작하는 도우미입니다. 에이전트 안에서 실행됩니다. 하위 에이전트의 채팅을 읽을 수 있고, 일부 에이전트에서는 메시지도 보낼 수 있습니다. [에이전트와 채팅하기](/docs/agents/chat/#follow-goals-to-dos-and-subagents)를 참고하세요.

## T {#t}

### Tab(탭) {#tab}

타일에 있는 항목 하나입니다. Agent, Terminal, Browser, File, Image, Artifact, Artifact Group, Artifacts Library, Usage, Side Chats의 열 가지 유형이 있습니다. [탭](/docs/workspace/tabs/)을 참고하세요.

### Tile(타일) {#tile}

창의 한 구역으로, 자체 탭 표시줄이 있습니다. 한 번에 탭 하나를 보여 줍니다. 타일 하나를 타일 두 개나 [그리드](#grid)로 나눌 수 있습니다. [타일과 플로팅 창](/docs/workspace/layout/)을 참고하세요.

### Trust on first use(최초 사용 시 신뢰) {#trust-on-first-use}

기기가 처음 연결할 때 컴퓨터의 키를 신뢰하고, 나중에 다른 키가 오면 거부하는 규칙입니다. 흔히 TOFU라고 줄여 씁니다. LeapMux는 Worker에 이 규칙을 사용하고, SSH는 SSH 호스트에 사용합니다. [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/#when-the-key-of-a-machine-changed)를 참고하세요.

### Tunnel(터널) {#tunnel}

자신의 컴퓨터에 있는 프로그램이 데이터베이스나 개발 서버처럼 다른 컴퓨터에 있는 네트워크 서비스에 접속할 수 있게 하는 연결입니다. [다른 컴퓨터의 서비스에 연결하기](/docs/machines/tunnels/)를 참고하세요.

### Turn(턴) {#turn}

사용자가 보낸 메시지부터 마지막 응답까지 에이전트가 하는 작업입니다. [에이전트와 채팅하기](/docs/agents/chat/)를 참고하세요.

## W {#w}

### Worker {#worker}

컴퓨터에서 에이전트와 터미널을 실행하는 프로그램입니다. 채팅을 보관하고, 그 컴퓨터의 파일을 읽습니다. [내 컴퓨터(Worker) 관리하기](/docs/machines/workers/)를 참고하세요.

### Working folder(작업 폴더) {#working-folder}

에이전트나 터미널이 작업하는 폴더입니다. 탭마다 따로 정해지므로, 워크스페이스 하나에서 여러 폴더를 사용할 수 있습니다. [탭 열기](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)를 참고하세요.

### Workspace(워크스페이스) {#workspace}

한 가지 작업에 쓰는 탭의 모음으로, 자체 제목과 레이아웃이 있습니다. 탭에서는 사용자의 어느 컴퓨터에 있는 폴더든 사용할 수 있습니다. 제목은 사용자의 Worker에 저장되며, Hub는 제목을 읽을 수 없습니다. 워크스페이스는 로그인한 모든 기기에서 똑같이 보입니다. [워크스페이스 관리하기](/docs/workspace/workspaces/)를 참고하세요.

### Worktree(워크트리) {#worktree}

같은 Git 저장소의 두 번째 작업 디렉터리로, 자체 브랜치가 있습니다. 에이전트마다 워크트리를 하나씩 쓰면, 여러 에이전트가 서로의 파일을 변경하지 않으면서 같은 프로젝트를 변경할 수 있습니다. [워크트리와 브랜치](/docs/workspace/worktrees-and-branches/)를 참고하세요.
