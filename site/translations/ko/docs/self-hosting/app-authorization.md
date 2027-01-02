---
title: "앱 권한 부여"
description: "LeapMux Hub에 접근 권한을 요청하는 앱을 등록하고, 요청할 수 있는 권한을 정하고, 앱을 보증하고, 더는 신뢰하지 않는 앱을 폐기하는 방법을 설명합니다."
type: docs
weight: 10
source_blob: d44b1225168391e90b76bedfef26a345caee0c56
---

이 페이지에서는 관리자가 Hub의 모든 사용자를 위한 앱을 등록하고, 제한하고, 폐기하는 방법을 설명합니다. 앱은 사용자가 허용한 뒤에 그 사용자의 계정을 사용하는 프로그램입니다. `leapmux` 명령과 LeapMux Desktop도 이 방식으로 작동합니다.

- 자신의 계정에 앱을 허용하거나 연결을 끊으려면 [계정과 연결된 앱](/docs/preferences/account/#connected-apps)을 참고하세요.
- 앱을 만들려면 [LeapMux를 활용한 앱 만들기](/docs/guides/build-an-app/)를 참고하세요.
- 사용자가 GitHub나 회사 계정으로 로그인하게 하려면 [로그인 제공자](/docs/self-hosting/sign-in-providers/)를 참고하세요.

## 앱을 등록할 수 있는 사람 {#who-can-register-an-app}

| 등록 유형 | 만들 수 있는 사람 | 앱을 보고 허용할 수 있는 사람 |
| --- | --- | --- |
| 개인용 | 모든 사용자, **Preferences → Apps**에서 | 등록한 사람만 |
| Hub 전체 | 관리자, **Preferences → Administration → Hub-Wide Apps**에서 | Hub의 모든 사용자 |

다른 사람에게 개인용 앱은 존재하지 않는 것과 같습니다. Hub는 그 앱을 목록에 표시하지 않으며, 앱으로 가는 링크를 열면 알 수 없는 앱일 때와 같은 메시지가 나옵니다.

## 모든 사용자를 위한 앱 등록하기 {#register-an-app-for-everybody}

1. **Preferences → Administration → Hub-Wide Apps**를 열고 **Register a Hub-Wide App**을 클릭하세요.
2. 앱이 접근 권한을 요청할 때 사용자에게 보일 이름을 입력하세요.
3. 리디렉션 주소를 한 줄에 하나씩 입력하세요. Hub는 이 주소로만 사용자를 돌려보냅니다. 규칙은 [OAuth API](/docs/reference/oauth-api/#redirect-addresses)에 있습니다.
4. 유형을 선택하세요. **Public**은 사용자가 설치하는 프로그램에 씁니다. **Confidential**은 시크릿을 안전하게 보관할 수 있는 서버에 씁니다.
5. 앱이 요청할 수 있는 권한을 선택하세요. 다른 권한을 포함하는 권한을 선택하면, 포함된 권한도 양식에서 함께 선택되고 잠깁니다. 포함된 권한을 빼려면 그 권한을 포함하는 권한을 먼저 선택 해제하세요.
6. **Register**를 클릭하세요. Confidential 앱이라면 지금 시크릿을 복사한 다음 **Done**을 클릭하세요. Hub는 시크릿을 다시 보여 줄 수 없습니다.

앱이 클라이언트 ID와 함께 목록에 나타납니다. 이 ID를 개발자에게 전달하세요. 나중에 앱을 변경하려면 앱 옆에 있는 **Edit**를 클릭하세요.

명령으로도 똑같이 등록할 수 있습니다.

```bash
leapmux admin app register "Release board" \
  --redirect-uri https://board.example.com/callback \
  --scope "workspace:read worker:read" \
  --type confidential
```

{{< screenshot src="preferences-apps" alt="Preferences의 Apps 카테고리. 연결된 앱의 목록은 비어 있고, App registrations 아래에 기본 제공 앱 세 개가 있습니다. 앱마다 배지, 클라이언트 ID, 권한, 버튼이 표시됩니다." caption="등록된 앱마다 권한과 관리자의 보증 여부가 표시됩니다." >}}

## 권한 {#permissions}

권한은 앱 등록과 사용자별 동의에 각각 지정됩니다. 앱 등록에서 허용한 권한이 상한입니다. 사용자는 앱이 요청하는 권한을 보고 전부 허용하거나 전부 거부합니다.

- **앱에 권한을 주어도 사용자에게 없는 권한은 생기지 않습니다.** 앱은 허용한 사용자가 할 수 있는 일만 할 수 있습니다.
- **권한을 줄이면 즉시 적용됩니다.** 앱 등록에서 권한을 빼면 기존의 모든 자격 증명은 다음 요청부터 그 권한을 잃습니다. 권한을 다시 추가하면, 그 권한이 있던 자격 증명은 권한을 되찾습니다.
- **`admin:`으로 시작하는 권한에는 양쪽 모두 관리자가 필요합니다.** 앱을 등록하는 사람과 앱을 허용하는 사람이 모두 관리자여야 합니다.
- **어떤 권한으로도 앱이 할 수 없는 작업이 있습니다.** 목록은 [앱이 어떤 경우에도 할 수 없는 일](/docs/security/authentication/#what-an-app-can-never-do)에 있습니다.

다음 표는 앱이 접근 권한을 요청할 때 사용자가 읽는 문구를 보여 줍니다. 이 권한은 대부분 암호화된 채널을 통해 Worker에 적용됩니다. 앱이 일반 HTTPS 요청으로 쓸 수 있는 권한은 [LeapMux를 활용한 앱 만들기](/docs/guides/build-an-app/#what-works-over-https)에 나와 있습니다.

| 권한 | 동의 페이지의 문구 | 포함하는 권한 |
| --- | --- | --- |
| `account:read` | Read your profile: your username, your email address and whether you are an administrator. (프로필을 읽습니다: 사용자 이름, 이메일 주소, 관리자 여부.) | |
| `account:write` | Change your profile and your account settings, including your password. (프로필과 계정 설정을 변경합니다. 비밀번호도 포함됩니다.) | `account:read` |
| `workspace:read` | Read your workspaces, your tabs and your layout. (워크스페이스, 탭, 레이아웃을 읽습니다.) | `worker:read` |
| `workspace:write` | Create, rename, move and close your workspaces and tabs. Closing a tab stops its agent or terminal. (워크스페이스와 탭을 만들고, 이름을 바꾸고, 옮기고, 닫습니다. 탭을 닫으면 그 탭의 에이전트나 터미널이 중지됩니다.) | `workspace:read` |
| `worker:read` | List your workers with their system information and their SSH machines, and connect to one. (Worker의 목록과 시스템 정보, SSH 컴퓨터를 보고 Worker에 연결합니다.) | |
| `worker:admin` | Rename and deregister your workers, and manage the keys that let a machine join. (Worker의 이름을 바꾸고 등록을 해제하며, 컴퓨터를 추가할 수 있게 하는 키를 관리합니다.) | `worker:read` |
| `worker:setup` | Inspect and update command-line tools, shell startup files and agent skills on your workers. (Worker의 명령줄 도구, 셸 시작 파일, 에이전트 스킬을 검사하고 업데이트합니다.) | `worker:read` |
| `worker:exec` | Run arbitrary commands on your machines without opening a terminal. (터미널을 열지 않고 컴퓨터에서 임의의 명령을 실행합니다.) | `worker:read` |
| `agent:read` | Read your coding-agent sessions, including every message in them. (코딩 에이전트 세션을 읽습니다. 세션의 모든 메시지가 포함됩니다.) | `worker:read` |
| `agent:write` | Send prompts to your coding agents and answer their permission requests. (코딩 에이전트에 프롬프트를 보내고, 에이전트의 승인 요청에 응답합니다.) | `agent:read` |
| `memory:read` | Read the shared memory of your agents, including its instructions and roles. (에이전트의 공유 메모리를 읽습니다. 지침과 역할도 포함됩니다.) | `worker:read` |
| `memory:write` | Change the shared memory of your agents, including the instructions that every agent follows on all your machines. (에이전트의 공유 메모리를 변경합니다. 사용자의 모든 컴퓨터에서 모든 에이전트가 따르는 지침도 포함됩니다.) | `memory:read` |
| `automation:read` | Read your Automations, their events and their runs. (자동화, 이벤트, 실행을 읽습니다.) | `worker:read` |
| `automation:write` | Create and change Automations. They start agents and run commands on your machines later, also when this app is not connected. (자동화를 만들고 변경합니다. 자동화는 이 앱이 연결되어 있지 않을 때도 나중에 컴퓨터에서 에이전트를 시작하고 명령을 실행합니다.) | `automation:read`, `worker:exec` |
| `automation:fire` | Start your automations through their Doorbell endpoints. (Doorbell 엔드포인트를 통해 자동화를 시작합니다.) | |
| `automation:deposit` | Send sealed events to your automations. (암호화된 이벤트를 자동화로 보냅니다.) | |
| `artifact:read` | Read your saved artifacts and their revision history. (저장된 아티팩트와 그 버전 기록을 읽습니다.) | `worker:read` |
| `artifact:write` | Publish, revise, link, hide, or restore your saved artifacts, and open or close artifact viewer tabs. (저장된 아티팩트를 게시, 수정, 연결하거나, 숨기거나 복원하고, 아티팩트를 보는 탭을 열거나 닫습니다.) | `artifact:read` |
| `terminal:read` | Read the output of your terminal sessions. (터미널 세션의 출력을 읽습니다.) | `worker:read` |
| `terminal:write` | Open and control your terminal sessions, including running arbitrary commands. (터미널 세션을 열고 제어합니다. 임의의 명령 실행도 포함됩니다.) | `terminal:read`, `worker:exec` |
| `file:read` | Browse and read files on your machines. (컴퓨터의 파일을 탐색하고 읽습니다.) | `worker:read` |
| `file:write` | Create and replace files on your machines. (컴퓨터에 파일을 만들고 기존 파일을 바꿉니다.) | `file:read` |
| `git:read` | Read the git state of your repositories: status, branches, diffs and history. (저장소의 Git 상태, 브랜치, diff, 기록을 읽습니다.) | `worker:read` |
| `git:write` | Commit, push, and create or delete branches in your repositories. (저장소에서 커밋하고, 푸시하고, 브랜치를 만들거나 삭제합니다.) | `git:read` |
| `tunnel:open` | Open network connections from inside your private network to any address it can reach. (사설 네트워크 안에서, 그 네트워크가 접근할 수 있는 모든 주소로 네트워크 연결을 엽니다.) | `worker:read` |
| `browser:read` | See the pages in your browser tabs, including their text, screenshots, console messages and network requests. (브라우저 탭의 페이지를 봅니다. 텍스트, 스크린샷, 콘솔 메시지, 네트워크 요청이 포함됩니다.) | `worker:read` |
| `browser:write` | Take control of your browser tabs, open pages, click, type, upload files and run scripts in them. (브라우저 탭을 제어하고, 페이지를 열고, 클릭하고, 입력하고, 파일을 업로드하고, 스크립트를 실행합니다.) | `browser:read` |
| `computer:read` | See your desktop screens, window and accessibility metadata, recordings, and Computer Use audit logs on opted-in Workers. (사용을 허용한 Worker에서 데스크톱 화면, 창 및 접근성 메타데이터, 녹화 영상, Computer Use 감사 로그를 봅니다.) | `worker:read` |
| `computer:write` | Click and type, start programs, and control applications on opted-in Workers. (사용을 허용한 Worker에서 클릭하고, 입력하고, 프로그램을 시작하고, 애플리케이션을 제어합니다.) | `computer:read` |
| `computer:admin` | Change Computer Use policy settings, such as mode restrictions and the stop shortcut, within your local opt-in limit. (로컬 허용 범위 안에서 모드 제한과 중지 단축키 같은 Computer Use 정책 설정을 변경합니다.) | `computer:write` |
| `admin:read` | Read this hub's administration: every account, setting, worker and credential. (이 Hub의 관리 정보를 읽습니다: 모든 계정, 설정, Worker, 자격 증명.) | |
| `admin:users` | Administer every account on this hub, including resetting passwords. (이 Hub의 모든 계정을 관리합니다. 비밀번호 재설정도 포함됩니다.) | `admin:read` |
| `admin:settings` | Change this hub's settings, including its security policy and its sign-in providers. (이 Hub의 설정을 변경합니다. 보안 정책과 로그인 제공자도 포함됩니다.) | `admin:read` |
| `admin:workers` | Administer every worker on this hub. (이 Hub의 모든 Worker를 관리합니다.) | `admin:read` |
| `admin:apps` | Register, edit, vouch, retire and delete the hub's app registrations. (이 Hub의 앱 등록을 만들고, 편집하고, 보증하고, 폐기하고, 삭제합니다.) | `admin:read` |

`worker:exec`, `terminal:write`, `agent:write`, `automation:write`, `file:write`, `browser:write`, `computer:write`, `computer:admin`, `worker:setup` 권한이 있으면 앱이 Worker 계정의 권한으로 컴퓨터에서 작업할 수 있습니다. `file:write`가 여기에 속하는 이유는 셸이 실행하는 파일을 앱이 쓸 수 있기 때문입니다. `automation:write`는 앱의 연결이 끊긴 뒤에도 에이전트를 시작하고 명령을 실행할 수 있습니다. `computer:read`, `computer:write`, `computer:admin` 권한은 기본 권한 집합에 포함되는 경우는 없으며, Worker 컴퓨터에서 로컬로 명시적으로 허용해야 합니다. 명령만 실행하는 앱에는 `worker:exec`를 선택하세요. 이 권한은 터미널에 대한 접근 권한을 주지 않습니다. `memory:write`는 그 자체로는 아무것도 실행하지 않지만, 이 권한이 있는 앱이 작성한 지침을 에이전트가 따릅니다.

[브라우저 탭](/docs/cli/agent-browser/)에서 하는 두 가지 작업에는 권한이 하나 더 필요합니다. Worker의 파일을 업로드하려면 `file:read`가, 다른 Worker의 네트워크를 사용하려면 `tunnel:open`이 필요합니다.

## 앱 보증하기 {#vouch-for-an-app}

{{< screenshot src="oauth-consent" alt="이름이 Deploy Bot인 앱의 Authorize an unverified app? 페이지. 빨간색 경고, 계정, 앱이 돌아갈 주소, 그리고 체크 표시가 있는 권한 목록이 보입니다. 버튼은 Deny와 Allow입니다." caption="아무도 앱을 보증하지 않았을 때 사용자에게 보이는 화면입니다." >}}

새로 등록한 앱은 모두 미확인(unverified) 상태입니다. 이때 동의 페이지에는 경고가 표시되고 앱의 아이콘은 표시되지 않습니다. 누가 앱을 운영하고 앱이 무엇을 하는지 알고 있다면, 앱 옆에 있는 **Vouch**를 클릭하거나 다음 명령을 실행하세요.

```bash
leapmux admin app verify <client-id>
```

경고가 사라지고, 앱 목록에 보증한 사람이 표시됩니다. 보증을 철회하려면 **Withdraw Vouch**를 클릭하거나 `leapmux admin app unverify <client-id>`를 실행하세요.

## 앱에 권한 상승 요청 허용하기 {#let-an-app-ask-for-elevation}

민감한 작업에는 [권한 상승](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)이 필요합니다. 즉, 사용자가 브라우저에서 본인임을 다시 확인해야 합니다. 기본적으로 새 앱은 이를 요청할 수 없습니다. 신뢰하는 앱에 필요하다면 **Allow Step-Up**을 클릭하거나 다음 명령을 실행하세요.

```bash
leapmux admin app allow-elevation <client-id>
```

{{< callout type="warning" >}}
사용자가 본인임을 확인하면, 앱은 {{< duration elevation-window >}} 동안 자신의 모든 권한을 민감한 작업에 쓸 수 있습니다. 쓸 때마다 시간이 연장되며, 모두 합해 최대 {{< duration elevation-cap >}}입니다. `account:write` 권한이 함께 있으면 비밀번호 변경도 여기에 포함됩니다.
{{< /callout >}}

허용을 철회하려면 **Refuse Step-Up**을 클릭하거나 `leapmux admin app deny-elevation <client-id>`를 실행하세요. 그러면 진행 중인 권한 상승도 앱의 다음 요청부터 해제됩니다.

## 앱 폐기하기 {#end-an-app}

- **Retire**는 앱 등록을 폐기하고, 그 앱의 모든 자격 증명을 Hub의 모든 사용자에 대해 무효화합니다. 앱을 더는 신뢰하지 않을 때 사용하세요. 권한 상승이 필요 없으므로 즉시 실행할 수 있습니다.

  ```bash
  leapmux admin app revoke <client-id>
  ```

- **Delete**는 앱 등록을 완전히 제거합니다. 명령으로만 할 수 있고, 자격 증명을 한 번도 받지 않은 앱에만 쓸 수 있습니다.

  ```bash
  leapmux admin app delete <client-id>
  ```

기본 제공 앱 세 개는 폐기하거나 삭제하거나 편집할 수 없습니다. `leapmux` 명령, LeapMux Desktop, 그리고 `leapmux admin api-token issue`로 발급한 토큰을 보관하는 앱입니다. 이 앱들에 대해서는 권한 상승 요청을 허용할지만 변경할 수 있습니다.

## 앱이 스스로 등록하도록 허용하기 {#let-apps-register-themselves}

일부 프로그램은 Hub에 스스로 등록합니다(RFC 7591). 이 기능은 꺼져 있습니다. 켜져 있으면 Hub에 접속할 수 있는 누구나 믿을 만해 보이는 이름으로 앱을 만들 수 있기 때문입니다. 필요하다면 다음과 같이 켜세요.

```bash
leapmux admin settings set open_app_registration true
```

스스로 등록한 앱은 모든 사용자에게 보입니다. 이 앱은 미확인 상태로 시작하고, `admin:` 권한을 요청할 수 없으며, 관리자가 허용하기 전에는 권한 상승도 요청할 수 없습니다.

## Solo 모드 {#solo-mode}

Solo 모드에서도 앱은 사용자가 허용한 권한만 받습니다. 하지만 같은 컴퓨터에서 같은 운영체제 계정으로 실행되는 프로그램에는 권한이 필요하지 않습니다. 그런 프로그램에는 [전체 접근 권한](/docs/security/trust-model/#solo-mode)이 있습니다.

## 관련 문서 {#related}

- [OAuth API](/docs/reference/oauth-api/)에서 요청과 응답의 형식을 규정합니다.
- [로그인과 권한 상승](/docs/security/authentication/)에서 유효 기간을 설명하고, [접근 권한 회수하기](/docs/security/end-access/)에서 접근 권한을 회수하는 방법을 설명합니다.
- [`leapmux admin app`](/docs/reference/commands/admin/#leapmux-admin-app-register)에서 모든 플래그를 확인할 수 있습니다.
