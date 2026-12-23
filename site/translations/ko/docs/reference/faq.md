---
title: "자주 묻는 질문"
description: "LeapMux에 대해 자주 묻는 질문에 짧게 답합니다. 비용, 구독, 텔레메트리, 지원하는 컴퓨터와 에이전트, worktree, 휴대폰, 다른 컴퓨터, 데이터를 다룹니다."
type: docs
weight: 5
source_blob: 2a92f1816cbad3f3908517138c62c29758efb96b
---

이 페이지에서는 자주 묻는 질문에 짧게 답합니다. 각 답변에는 자세한 내용을 다루는 페이지의 링크가 있습니다.

## 비용, 라이선스, 개인정보 보호 {#cost-license-and-privacy}

### LeapMux는 기존 Claude나 ChatGPT 구독을 사용합니까? {#does-leapmux-use-my-claude-or-chatgpt-subscription}

예. LeapMux는 사용자가 설치하고 로그인한 에이전트 프로그램을 실행하므로, 구독이나 API 키가 이전과 똑같이 작동합니다. LeapMux 자체에는 구독이 없으며, LeapMux는 토큰을 판매하지 않습니다. 필요한 준비 사항은 [에이전트 시작하기](/docs/agents/start-an-agent/)에 나와 있습니다.

### LeapMux는 무료입니까? 라이선스는 무엇입니까? {#is-leapmux-free-and-what-is-its-license}

LeapMux는 무료이며, 회사 내부 업무에 사용할 때도 무료입니다. 라이선스는 FSL-1.1-ALv2이며, 소스 공개(source-available)이지만 오픈 소스는 아닙니다. LeapMux와 경쟁하는 상용 제품에 LeapMux를 넣어 다른 사람에게 제공해서는 안 됩니다. 각 버전은 2년이 지나면 Apache 2.0 라이선스로 바뀝니다. 라이선스는 [법적 고지](/docs/reference/legal/)에서 설명합니다.

### LeapMux는 텔레메트리를 전송합니까? {#does-leapmux-send-telemetry}

아니요, 전송하지 않습니다. LeapMux는 사용 보고서, 분석 데이터, 비정상 종료 보고서를 LeapMux 프로젝트에 보내지 않습니다. 일부 기능이 다른 회사에 보내는 몇 가지 요청은 [개인정보 보호](/privacy/)에 나와 있습니다.

### Hub가 코드나 채팅을 읽을 수 있습니까? {#can-the-hub-read-my-code-or-my-chats}

Hub는 앱과 에이전트가 있는 컴퓨터 사이에서 메시지를 전달하는 서버입니다. 메시지는 종단간 암호화되어 있으므로, Hub가 메시지를 지켜보기만 해서는 내용을 읽을 수 없습니다. 하지만 누군가 Hub를 장악하면 사용자의 권한으로 작업할 수 있습니다. 그 이유는 [신뢰 모델](/docs/security/trust-model/)에서 설명합니다.

## 설치와 설정 {#install-and-set-up}

### 서버가 필요합니까? {#do-i-need-a-server}

아니요, 필요하지 않습니다. LeapMux Desktop은 컴퓨터 한 대에서 모든 구성 요소를 실행합니다. 여러 사람이 LeapMux를 사용하거나, 자신의 컴퓨터가 꺼져 있는 동안 SSH로 접속할 수 없는 컴퓨터를 사용해야 할 때는 서버가 도움이 됩니다. [구성 선택하기](/docs/getting-started/choose-a-setup/)를 참고하세요.

### 어떤 컴퓨터에서 LeapMux를 실행할 수 있습니까? {#which-computers-can-run-leapmux}

LeapMux는 Apple Silicon이 탑재된 Mac, Windows, Linux에서 실행됩니다. Intel 프로세서가 탑재된 Mac용 다운로드 파일은 없습니다. 지원하는 시스템과 프로세서의 목록은 [LeapMux 설치하기](/docs/getting-started/installation/)에 있습니다.

### 데스크톱 앱과 브라우저 중 무엇을 써야 합니까? {#should-i-use-the-desktop-app-or-a-browser}

둘 다 같은 화면을 보여 줍니다. 자신의 컴퓨터에서 데스크톱 앱을 쓰면 로그인할 필요가 없고, 브라우저는 어떤 기기에서나 사용할 수 있습니다. 다른 사람이 Hub를 운영한다면 데스크톱 앱이 더 안전합니다. 데스크톱 앱은 [그 Hub에서 받은 코드를 실행하지 않기](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from) 때문입니다.

### LeapMux는 tmux나 다른 도구와 어떻게 다릅니까? {#how-does-leapmux-compare-with-tmux-and-other-tools}

`tmux`는 각 에이전트의 터미널을 보여 줍니다. LeapMux는 각 편집의 diff가 포함된 채팅을 보여 주며, 에이전트마다 Git worktree를 따로 줄 수 있습니다. [비교](/compare/)에서는 도구 여섯 가지를 다루고, 각 도구가 더 나은 선택인 경우를 알려 줍니다.

### 어떤 코딩 에이전트를 LeapMux에서 쓸 수 있습니까? {#which-coding-agents-work-with-leapmux}

LeapMux는 에이전트 {{< agent-provider-count >}}종을 채팅 화면으로 지원합니다. 그 밖의 에이전트는 모두 터미널 탭에서 실행할 수 있습니다. 에이전트마다 작동하는 기능은 [에이전트 기능 매트릭스](/docs/reference/agent-feature-matrix/)에 나와 있습니다.

{{< agent-logos >}}

### 에이전트는 어떻게 설치하고 로그인합니까? {#how-do-i-install-an-agent-and-sign-in}

에이전트를 실행할 컴퓨터에 그 에이전트의 프로그램을 설치하세요. 터미널에서 한 번 실행하고, 그곳에서 로그인하세요. LeapMux는 그 로그인 정보를 사용합니다. [지원하는 에이전트](/agents/)에 에이전트별 페이지가 있습니다.

### launcher에 에이전트가 나타나지 않는 이유는 무엇입니까? {#why-does-my-agent-not-appear-in-the-launcher}

선택한 컴퓨터에서 LeapMux가 그 에이전트의 프로그램을 찾지 못한 것입니다. 그 컴퓨터에서 새 터미널을 열고(Windows에서는 WSL이 아닌 PowerShell) `claude` 같은 에이전트의 명령이 작동하는지 확인하세요. 그런 다음 에이전트 목록의 검색 필드 옆에 있는 새로 고침 버튼을 클릭하세요. 다른 원인은 [에이전트와 터미널 문제 해결하기](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher)에서 설명합니다.

### API 키나 다른 환경 변수는 어디에 설정합니까? {#where-do-i-put-an-api-key-or-another-environment-variable}

에이전트를 실행하는 컴퓨터에서 `~/.zshrc` 같은 셸의 시작 파일에 넣으세요. LeapMux는 셸을 통해 각 에이전트를 시작하므로 새 에이전트는 그 변수를 받습니다. 실행 중인 에이전트는 **Restart Agent…**\ 를 실행한 뒤에 받습니다. 변수를 받지 못하면 [에이전트와 터미널 문제 해결하기](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent)를 참고하세요.

### 에이전트 하나에 계정 두 개나 다른 API 엔드포인트를 쓸 수 있습니까? {#can-i-use-two-accounts-or-another-api-endpoint-for-one-agent}

각 에이전트는 자체 프로그램의 계정과 엔드포인트를 사용하므로, LeapMux에는 이런 설정이 없습니다. 다른 엔드포인트는 그 프로그램의 설정이나 셸의 시작 파일에 넣은 변수로 지정하세요. 두 번째 계정을 동시에 쓰려면 [다른 컴퓨터](/docs/machines/ssh-hosts/)에서 그 에이전트를 실행하세요.

### LeapMux는 어떻게 업데이트하거나 제거합니까? {#how-do-i-update-or-remove-leapmux}

LeapMux Desktop은 스스로 업데이트하지 않습니다. 기존 버전 위에 새 버전을 설치하거나, Homebrew로 설치했다면 `brew upgrade`를 실행하세요. 시스템별 업데이트와 제거 방법은 [LeapMux 설치하기](/docs/getting-started/installation/)에 나와 있습니다.

## 에이전트와 작업하기 {#work-with-agents}

### 에이전트가 묻지 않고 할 수 있는 일은 무엇입니까? {#what-can-an-agent-do-without-asking-me}

에이전트와 그 에이전트의 모드에 따라 다릅니다. 모드는 시작하기 전에 launcher에 표시됩니다. LeapMux가 스스로 승인을 끄는 경우는 없지만, Pi처럼 승인 기능이 없는 에이전트도 있습니다. 모드는 [권한과 승인](/docs/agents/permissions/)에서 설명합니다.

### 에이전트가 서로의 파일을 덮어쓰기도 합니까? {#do-my-agents-overwrite-each-others-files}

같은 폴더에서 작업하면 그럴 수 있습니다. 에이전트마다 파일과 브랜치를 따로 쓰려면 launcher에서 **Create New Worktree**를 선택하세요. 방법은 [Worktree와 브랜치](/docs/workspace/worktrees-and-branches/)에서 설명합니다.

### 새 worktree에 `.env`와 `node_modules`가 없는 이유는 무엇입니까? {#why-does-my-new-worktree-have-no-env-and-no-node_modules}

새 worktree에는 커밋한 파일만 있으며, LeapMux는 Git이 무시하는 파일을 복사하지 않습니다. 에이전트에 먼저 `.env`를 복사하고 의존성을 설치해 달라고 요청하세요. 붙여 넣어 쓸 수 있는 메시지가 [새 worktree 준비하기](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree)에 있습니다.

### 변경 사항에 대한 의견은 에이전트에 어떻게 보냅니까? {#how-do-i-send-comments-on-a-change-to-the-agent}

diff를 열고, 줄을 선택하고, 메모와 함께 메시지에 인용하세요. 각 단계는 [변경 사항을 검토하고 의견 보내기](/docs/guides/review-a-change/)에서 설명합니다.

### 제대로 작동하지 않는 버튼은 에이전트에 어떻게 보여 줍니까? {#how-do-i-show-the-agent-a-broken-button}

LeapMux의 브라우저 탭에서 페이지를 열고, 버튼을 선택한 다음, 메모와 함께 에이전트에 보내세요. 각 단계는 [페이지 요소를 선택해 고치기](/docs/guides/fix-a-page-element/)에서 설명합니다.

### 풀 리퀘스트는 어떻게 엽니까? {#how-do-i-open-a-pull-request}

LeapMux에는 풀 리퀘스트 기능이 없습니다. 에이전트에 풀 리퀘스트를 열어 달라고 요청하거나, 터미널 탭에서 `gh pr create` 같은 도구를 실행하세요. diff에서 풀 리퀘스트까지의 과정은 [변경 사항을 검토하고 의견 보내기](/docs/guides/review-a-change/)에서 설명합니다.

### 에이전트가 응답을 기다리는지 어떻게 알 수 있습니까? {#how-do-i-know-that-an-agent-needs-me}

왼쪽 사이드바에 사용자를 기다리는 탭이 모두 표시되며, `⇧⌘A` / `Ctrl+Shift+A`를 누르면 사용자를 기다리는 다음 탭으로 이동합니다. 에이전트가 작업을 마치거나 무언가를 물으면 LeapMux가 소리도 재생합니다. 휴대폰으로 푸시 메시지를 보내지는 않습니다. [Workspace 관리하기](/docs/workspace/workspaces/#see-which-tabs-need-you)를 참고하세요.

### 디스크를 차지하는 오래된 worktree는 어떻게 제거합니까? {#how-do-i-remove-old-worktrees-that-fill-my-disk}

LeapMux 터미널에서 `leapmux worktree list`는 저장소의 worktree를 출력하고, `leapmux worktree remove <path>`는 worktree 하나를 그 브랜치와 함께 삭제합니다. 커밋하지 않은 변경 사항이나 다른 곳에 없는 커밋이 있으면 이 명령은 삭제를 거부합니다. 앱에서 하는 방법은 [오래된 worktree 정리하기](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)에서 설명합니다.

## 다른 기기, 컴퓨터, 사람 {#other-devices-machines-and-people}

### LeapMux를 닫거나 노트북이 절전 모드로 들어가도 에이전트가 계속 실행됩니까? {#do-my-agents-keep-running-when-i-close-leapmux-or-when-my-laptop-sleeps}

LeapMux Desktop의 창을 닫으면 이 앱이 실행하는 에이전트가 중지됩니다. 단, **Tray icon**(Mac에서는 **Menu bar icon**)을 켜 두면 중지되지 않습니다. 에이전트를 실행하는 컴퓨터가 절전 모드로 들어가면, 에이전트는 컴퓨터가 깨어날 때까지 기다립니다. 모든 경우는 [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)에서 다룹니다.

### 컴퓨터를 다시 시작하면 무엇이 복원됩니까? {#what-comes-back-after-i-restart-the-computer}

workspace, 탭, 채팅이 복원되고, 각 에이전트는 대화를 이어 갑니다. 셸과 그 안에서 실행되던 프로그램은 다시 시작할 때 종료되지만, 탭에는 마지막 화면이 남아 있습니다. 자세한 내용은 [중지되는 것과 계속 실행되는 것](/docs/machines/keep-agents-running/)에 있습니다.

### 휴대폰에서 LeapMux를 쓸 수 있습니까? {#can-i-use-leapmux-from-my-phone}

예. 휴대폰의 웹 브라우저에서 쓸 수 있습니다. 휴대폰이 LeapMux를 실행하는 컴퓨터에 접속할 수 있어야 하며, 먼저 비밀번호를 설정해야 합니다. 방법은 [휴대폰이나 다른 컴퓨터에서 사용하기](/docs/machines/phone-and-other-devices/)에 나와 있습니다.

### NAT나 방화벽 뒤에 있는 컴퓨터를 쓸 수 있습니까? {#can-i-use-a-machine-behind-nat-or-a-firewall}

예. 컴퓨터 쪽에서 사용자가 운영하는 Hub로 아웃바운드 연결을 맺으므로, 그 컴퓨터에서는 포트를 열 필요가 없습니다. 방법은 [SSH로 접속할 수 없는 컴퓨터 추가하기](/docs/machines/outbound-worker/)에 나와 있습니다.

### 다른 사람이 내 LeapMux를 쓸 수 있습니까? {#can-other-people-use-my-leapmux}

LeapMux Desktop과 `leapmux up`에는 계정이 하나뿐이며, 한 사람이 사용합니다. 여러 사람이 쓰려면 Hub를 운영하고 사람마다 계정을 만드세요. 서로의 workspace는 볼 수 없습니다. [내 서버에서 Hub 운영하기](/docs/guides/host-a-hub/)를 참고하세요.

## 데이터와 문제 해결 {#data-and-problems}

### LeapMux는 데이터를 어디에 보관합니까? {#where-does-leapmux-keep-my-data}

사용자의 컴퓨터에 보관합니다. macOS와 Linux에서는 `~/.local/share/leapmux`에, Windows에서는 `%LOCALAPPDATA%\leapmux\data`에 있습니다. 채팅과 터미널 출력은 에이전트를 실행하는 컴퓨터에 있습니다. 무엇이 어디에 있는지는 [암호화와 데이터](/docs/security/encryption-and-data/)에 나와 있습니다.

### LeapMux를 일상 업무에 써도 됩니까? {#is-leapmux-ready-for-daily-work}

LeapMux는 정식 출시 전 소프트웨어이며, 새 버전에서 명령과 설정이 바뀔 수 있습니다. 업데이트하기 전에 데이터를 백업하세요. 방법은 [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/)에서 설명합니다.

### 무언가 작동하지 않으면 어떻게 합니까? {#what-do-i-do-when-something-does-not-work}

[문제 해결](/docs/troubleshooting/)에서 증상을 찾아보세요. 로그의 위치도 그곳에 나와 있습니다. 그래도 해결되지 않으면 [GitHub Issues](https://github.com/leapmux/leapmux/issues)에 버그를 신고하거나, [GitHub Discussions](https://github.com/leapmux/leapmux/discussions)에 질문을 올리세요.
