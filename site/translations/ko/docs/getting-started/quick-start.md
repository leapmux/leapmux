---
title: "빠른 시작"
description: "LeapMux를 설치하고, 약 5분 만에 코딩 에이전트 두 개를 각자의 git worktree에서 나란히 실행합니다. 그런 다음 변경 사항을 검토하고 작업을 마무리합니다."
type: docs
weight: 2
source_blob: ee060b110235651559c14daf158847e0725ef13b
---

약 5분 만에 LeapMux를 설치하고, 저장소 하나에서 코딩 에이전트 두 개를 나란히 실행합니다. 그런 다음 변경 사항을 검토하고 작업을 마무리합니다. 각 에이전트는 자신의 폴더와 브랜치에서 작업하므로, 두 에이전트가 서로의 파일을 덮어쓰지 않습니다.

## 시작하기 전에 {#before-you-begin}

다음이 필요합니다.

- **지원하는 컴퓨터:** Apple Silicon 기반 Mac, Windows PC(x64), 또는 Linux 컴퓨터(x64 또는 ARM64)
- **터미널에서 작동하는 코딩 에이전트:** 새 터미널 창을 열고 `claude --version`이나 `codex --version`처럼 에이전트의 명령을 실행해 보세요. LeapMux는 에이전트의 로그인과 구독을 그대로 사용하므로, 그곳에서 에이전트에 로그인하세요. Windows에서는 PowerShell에서 확인하세요. LeapMux는 WSL에만 설치된 에이전트를 찾지 못합니다. [지원하는 에이전트](/agents/)를 참고하세요.
- **Git 저장소:** 이 컴퓨터에 있고, 커밋이 하나 이상 있어야 합니다.

## 에이전트 두 개 실행하기 {#run-two-agents}

{{% steps %}}

### LeapMux 설치하고 열기 {#install-and-open-leapmux}

사용하는 운영체제의 탭을 따라 하세요. 데스크톱 앱 대신 웹 브라우저를 사용하려면 마지막 탭을 따라 하세요.

LeapMux Desktop을 열면 시작 화면이 나타납니다. **Solo**를 선택한 상태로 두세요. Solo는 모든 것을 이 컴퓨터에서 실행하며, 계정이 필요하지 않습니다.

{{< screenshot src="launcher-view" alt="Solo 카드와 Distributed 카드, Connect 버튼이 있는 LeapMux의 첫 화면. Solo가 선택되어 있습니다." caption="LeapMux Desktop의 시작 화면입니다." >}}

{{< tabs >}}
{{< tab name="macOS" selected=true >}}
1. [macOS용 LeapMux를 다운로드](/download/#macos)하고, `.dmg` 파일을 연 다음, **LeapMux Desktop**을 응용 프로그램(Applications) 폴더로 드래그하세요. Homebrew를 사용한다면 대신 다음 명령을 실행하세요.

   {{< install-command kind="homebrew-desktop" >}}

2. **LeapMux Desktop**을 여세요. 처음 열면 시작 화면에 **Full Disk Access required** 카드도 표시됩니다. LeapMux가 홈 폴더 안의 폴더를 읽으려면 이 권한이 필요합니다.
3. **Open System Settings**를 클릭하고, 목록에서 **LeapMux Desktop**을 켜세요. 그러면 LeapMux가 자동으로 다시 시작됩니다.
4. **Connect**를 클릭하세요.
{{< /tab >}}

{{< tab name="Windows" >}}
1. [Windows용 LeapMux를 다운로드](/download/#windows)하고 `.msi` 파일을 실행하세요. 관리자 권한은 필요하지 않습니다.
2. 설치 프로그램에는 코드 서명이 없습니다. Windows에서 알 수 없는 게시자라는 경고가 나오면 [파일을 확인](/docs/getting-started/installation/#install-leapmux-desktop)할 수 있습니다. 그런 다음 "추가 정보"(More info)와 "실행"(Run anyway)을 차례로 클릭하세요.
3. 시작 메뉴(Start menu)에서 **LeapMux Desktop**을 열고 **Connect**를 클릭하세요.
{{< /tab >}}

{{< tab name="Linux" >}}
1. Debian이나 Ubuntu에서는 [`.deb` 패키지를 다운로드](/download/#linux)하세요. 다른 배포판에서는 [AppImage](/docs/getting-started/installation/#install-leapmux-desktop)를 사용하세요.
2. 다운로드한 폴더에서 패키지를 설치하세요.

   ```sh
   sudo apt install ./leapmux-desktop_*.deb
   ```

3. 데스크톱의 메뉴에서 **LeapMux Desktop**을 열고 **Connect**를 클릭하세요.
{{< /tab >}}

{{< tab name="웹 브라우저" >}}
1. macOS나 Linux에서는 `leapmux` 명령을 설치하세요. Windows에서는 [압축 파일](/download/#install-from-an-archive)을 사용하세요.

   {{< install-command kind="install-script" >}}

2. LeapMux를 시작하세요.

   ```sh
   leapmux up
   ```

   터미널에서 `leapmux`를 찾지 못하면 `~/.local/bin/leapmux up`을 실행하세요.

3. 이 명령은 LeapMux를 언제 자동으로 시작할지 묻습니다. Enter를 누르면 기본값을 그대로 사용합니다. 기본값은 로그인할 때이며, 데스크톱이 없는 Linux 서버에서는 컴퓨터가 시작될 때입니다.
4. `Apply this configuration? [y/N]`이 나오면 `y`를 입력하세요. Enter만 누르면 LeapMux가 시작되지 않습니다. Windows에서는 Windows 계정의 비밀번호도 묻습니다.
5. 명령이 `Solo started.`를 출력하면 브라우저에서 `http://127.0.0.1:4327`을 여세요.
6. `solo` 계정의 새 비밀번호를 두 번 입력하고 **Set Password**를 클릭하세요.

서버에서는 4단계에서 `sudo`가 비밀번호를 물을 수 있습니다. 5단계를 진행하기 전에 내 컴퓨터에서 `ssh -L 4327:127.0.0.1:4327 <user>@<server>`를 실행하고, 그 터미널을 열어 두세요. 그런 다음 내 컴퓨터의 브라우저에서 주소를 여세요.
{{< /tab >}}
{{< /tabs >}}

이제 **Start a Workspace** 제목과 그 아래의 양식이 보입니다. 문서에서는 이 양식을 launcher라고 부릅니다.

### 첫 번째 에이전트 시작하기 {#start-the-first-agent}

양식에서 **Agent**를 선택한 상태로 두세요. 메시지 입력란 위의 줄은 에이전트가 작업할 위치를 나타냅니다. 아래의 줄은 사용할 에이전트를 나타냅니다.

{{< screenshot src="quick-start-launcher" alt="Start a Workspace 제목이 있는 양식. payments-api 저장소가 선택되어 있고, 브랜치 버튼에는 Create New Worktree가 표시되며, 브랜치 이름은 explore이고, 메시지 입력란에는 에이전트에 보낼 메시지가 있습니다." caption="**Send**를 클릭하기 전의 양식입니다." >}}

1. 메시지 입력란 위의 폴더 버튼을 클릭하세요. 버튼에는 홈 폴더의 이름이 표시됩니다.
2. 홈 폴더를 클릭해 열고, 저장소까지 이동하세요. 목록 위의 입력란에 경로를 직접 입력해도 됩니다. 그런 다음 **Use Folder**를 클릭하세요. `main · Use Current State` 같은 브랜치 버튼이 나타납니다.
3. 브랜치 버튼을 클릭하고 **Create New Worktree**를 선택하세요.
4. **Branch name**에서 제안된 이름을 `explore`로 바꾸세요.
5. 메시지 입력란 아래에서 에이전트를 확인하세요. 다른 에이전트나 모델을 사용하려면 그 이름을 클릭하세요.
6. 다음 메시지를 입력하고 **Send**를 클릭하세요.

   ```text
   Read this repository, and tell me in five sentences what it does. Do not change any file.
   ```

채팅이 열리고 에이전트가 파일을 읽기 시작합니다. 왼쪽 사이드바에는 탭을 담은 새 workspace가 표시됩니다. workspace와 에이전트의 이름은 `Agent Gabe`처럼 LeapMux가 정합니다.

worktree는 같은 저장소의 또 다른 폴더이며, 자체 브랜치를 사용합니다. LeapMux는 저장소 옆의 `<repository>-worktrees/explore`에 worktree를 만듭니다.

다음 두 가지가 표시되면 답해 주세요.

- **메시지 입력란 위의 승인 요청:** 에이전트는 명령을 실행하거나 파일을 변경하기 전에 물을 수 있습니다. **Allow** 또는 **Deny**를 클릭하세요. [권한과 승인](/docs/agents/permissions/)을 참고하세요.
- **LeapMux Desktop 위쪽의 표시줄:** LeapMux 밖에서 쓸 수 있는 도구를 제안합니다. **Not Now**를 클릭하세요. [나중에 설정](/docs/cli/developer-tools/)할 수 있습니다.

### 두 번째 에이전트 시작하기 {#start-the-second-agent}

1. 채팅 위의 탭 표시줄에서 **New Agent**(별 모양 아이콘)를 클릭하세요. 같은 저장소가 선택된 상태로 양식이 다시 열립니다.
2. 브랜치 버튼을 클릭하고 **Create New Worktree**를 선택하세요.
3. **Branch name**에서 제안된 이름을 `readme-fix`로 바꾸세요.
4. 다음 메시지를 입력하고 **Send**를 클릭하세요.

   ```text
   Improve one unclear sentence in the README file. Do not change any other file, and do not commit.
   ```

이제 탭 표시줄에 탭이 두 개 있습니다. 두 에이전트가 동시에 작업합니다.

### 두 에이전트를 나란히 표시하기 {#show-both-agents-side-by-side}

1. 탭 표시줄의 오른쪽 끝에서 **Split Vertically**(열이 두 개인 아이콘)를 클릭하세요. 오른쪽에 비어 있는 새 tile이 열립니다. tile은 창의 한 구역으로, 자체 탭 표시줄이 있습니다.
2. 두 번째 에이전트의 탭을 새 tile의 탭 표시줄로 드래그하세요.

{{< screenshot src="quick-start-split" alt="tile이 두 개 있는 LeapMux 창. 왼쪽에서는 첫 번째 에이전트가 저장소를 설명하고, 오른쪽에서는 두 번째 에이전트가 README 파일의 변경 사항을 보여 줍니다." caption="저장소 하나에서 작업하는 두 에이전트입니다. 각각 별도의 tile, 폴더, 브랜치를 사용합니다." >}}

창 아래쪽의 메시지 입력란은 마지막으로 클릭한 채팅의 입력란입니다. 문서에서는 이 메시지 입력란을 composer라고 부릅니다.

### 변경 사항 검토하기 {#review-the-change}

1. 두 번째 에이전트의 답변 아래에 "Turn ended" 줄이 표시될 때까지 기다린 다음, 그 채팅을 클릭하세요.
2. 오른쪽 사이드바의 **Files** 아래에서 **Changed**를 선택하세요. 이 worktree의 마지막 커밋과 다른 파일이 목록에 표시됩니다.
3. README 파일을 클릭하세요. 파일이 새 탭에서 열려 채팅을 가리며, 탭에는 이전 텍스트와 새 텍스트가 표시됩니다.

고칠 점이 있으면 에이전트의 탭을 클릭해 채팅으로 돌아간 다음 메시지를 보내세요. [diff의 줄에 메모를 붙여 보낼](/docs/guides/review-a-change/) 수도 있습니다.

### 작업 마무리하기 {#finish-the-work}

1. 두 번째 에이전트의 탭으로 돌아가 다음 메시지를 보내세요.

   ```text
   Commit your change with a clear message.
   ```

2. "Turn ended"가 다시 표시되면 README 파일의 탭을 닫은 다음 에이전트의 탭을 닫으세요. 이 worktree를 사용하는 다른 탭이 없으므로 **Close Last Tab** 대화 상자가 열립니다.
3. 대화 상자에 **Push**가 있으면 클릭해 브랜치를 `origin`으로 보내세요. 대화 상자는 열린 상태로 유지됩니다.
4. 다음 버튼 중 하나를 클릭하고, 한 번 더 클릭해 확인하세요.
   - **Close Anyway**는 폴더와 브랜치를 디스크에 남겨 둡니다.
   - **Delete Worktree**는 폴더와 브랜치를 삭제합니다. 브랜치를 푸시하지도 병합하지도 않았다면 그 브랜치의 커밋을 잃게 됩니다.
5. 첫 번째 에이전트의 탭을 닫으세요. 이 에이전트는 아무것도 변경하지 않았으므로 **Delete Worktree**를 클릭하고, 한 번 더 클릭해 확인하세요.

LeapMux에는 풀 리퀘스트를 만드는 버튼이 없습니다. 에이전트의 탭을 닫기 전에 에이전트에 풀 리퀘스트를 만들어 달라고 요청하세요.

### 에이전트를 계속 실행하기 {#keep-the-agents-running}

에이전트는 LeapMux가 실행 중이고 컴퓨터가 깨어 있는 동안에만 작업합니다.

- **LeapMux Desktop에서:** 창을 닫으면 LeapMux가 종료되고 에이전트가 중지됩니다. 에이전트를 계속 실행하려면 왼쪽 위의 **Menu** 버튼을 클릭하고 **Preferences → Desktop**을 여세요. macOS에서는 **Menu bar icon**을, Windows와 Linux에서는 **Tray icon**을 켜세요.
- **웹 브라우저에서:** 브라우저를 닫아도 에이전트는 계속 실행됩니다. 로그인할 때 LeapMux를 시작하도록 선택했다면, 컴퓨터에서 로그아웃할 때 LeapMux가 중지됩니다.

LeapMux를 다시 시작하면 탭과 대화가 복원됩니다. 모든 경우는 [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)에 나와 있습니다.

{{% /steps %}}

## 문제가 생기면 {#if-something-goes-wrong}

- **사용하는 에이전트가 목록에 없거나 "No agents available"이 표시되는 경우:** 새 터미널 창에서 에이전트의 명령이 작동하는지 확인하세요. 그런 다음 메시지 입력란 아래의 에이전트 메뉴를 열고, 목록 위쪽의 새로 고침 버튼을 클릭하세요. 더 확인할 사항은 [에이전트와 터미널 문제 해결하기](/docs/troubleshooting/agents-and-terminals/)에 있습니다.
- **브랜치 버튼이 나타나지 않는 경우:** 선택한 폴더가 Git 저장소의 최상위 폴더가 아닙니다. `.git`이 있는 폴더를 선택하세요.
- **Mac에서 Connect를 클릭할 수 없는 경우:** LeapMux에 아직 전체 디스크 접근 권한(Full Disk Access)이 없습니다. macOS 탭의 3단계를 다시 진행하세요.
- **에이전트가 프로젝트를 빌드하거나 테스트하지 못하는 경우:** 새 worktree에는 마지막 커밋의 파일만 있으므로 `node_modules` 폴더와 `.env` 파일이 없습니다. [새 worktree 준비하기](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree)에서 에이전트에 이를 추가해 달라고 요청하는 메시지를 확인할 수 있습니다.

## 다음 단계 {#next-steps}

- [에이전트를 병렬로 실행하기](/docs/guides/parallel-agents/): 더 큰 작업 하나를 여러 에이전트에 맡깁니다.
- [변경 사항을 검토하고 의견 보내기](/docs/guides/review-a-change/): diff의 줄을 인용해 에이전트에 보내고, 결과를 푸시합니다.
- [LeapMux의 작동 방식](/docs/getting-started/how-it-works/): 나머지 문서에서 쓰는 몇 가지 용어를 알아봅니다.
- [구성 선택하기](/docs/getting-started/choose-a-setup/): 다른 컴퓨터나 휴대폰을 추가하거나 팀을 위한 구성을 설정합니다.
