---
title: "계정과 연결된 앱"
description: "LeapMux에 로그인하고, 패스키를 추가하고, 비밀번호나 이메일을 바꾸고, 잃어버린 계정을 복구하고, 계정을 사용할 수 있는 앱을 관리하는 방법을 설명합니다."
type: docs
weight: 3
source_blob: 168a53db1ab5161761d7547e29bb7e4a33cd7c94
---

이 페이지에서는 로그인하는 방법, 계정을 보호하고 복구하는 방법, 계정을 사용할 수 있는 앱을 관리하는 방법을 설명합니다.

계정은 본인만 사용합니다. 다른 사람은 내 워크스페이스, 에이전트, 터미널을 열 수 없으며, 이를 다른 계정과 공유할 수도 없습니다.

## 사용하는 계정 {#which-account-you-use}

| LeapMux 실행 방식 | 계정 | 로그인 |
| --- | --- | --- |
| Solo 모드의 LeapMux Desktop | 처음부터 있는 `solo` | 로그인하지 않습니다. |
| `leapmux up`과 브라우저 | 처음부터 있는 `solo` | 처음 방문할 때 비밀번호를 정합니다. |
| 누군가가 팀을 위해 운영하는 Hub | 본인 계정 | 비밀번호, 패스키 또는 GitHub 같은 제공자를 사용합니다. |

Hub는 브라우저와 컴퓨터를 연결하는 서버입니다.

Solo 모드에서는 **Preferences → Account**에 **Password**, **Recovery Key**, **Sessions**만 표시됩니다. 이 페이지에서 이메일, 패스키, 계정 복구를 다루는 부분은 팀용 Hub에 해당합니다. `solo` 계정의 비밀번호를 잊었으면 [접근 권한 복구하기](/docs/self-hosting/recover/)를 참고하세요.

## 로그인하기 {#sign-in}

{{< screenshot src="login-page" alt="로그인 페이지. Password와 Passkey 중 하나를 고르는 선택 항목, Username 필드, Password 필드, 로그인 버튼이 있습니다." caption="Hub의 로그인 페이지입니다." >}}

1. Hub의 주소를 여세요.
2. **Password** 또는 **Passkey**를 선택하세요. Hub가 GitHub나 Google 같은 제공자를 지원하면, 대신 위쪽에 있는 제공자의 버튼을 사용할 수 있습니다.
3. 비밀번호로 로그인하려면 사용자 이름과 비밀번호를 입력하고 **Sign In**을 클릭하세요. 패스키로 로그인하려면 **Sign In with Passkey**를 클릭하고 브라우저에서 패스키를 선택하세요. 패스키마다 계정이 하나씩 정해져 있으므로, 이때는 사용자 이름이 필요 없습니다.

LeapMux Desktop에서는 **Sign In with Your Browser**를 클릭하세요. 로그인할 수 있도록 웹 브라우저가 열리고, 로그인한 뒤에는 앱으로 돌아갑니다.

7일에 한 번 이상 LeapMux를 사용하면 로그인 상태가 계속 유지됩니다. 이 기간은 Hub의 관리자가 바꿀 수 있습니다. [다른 기기를 로그아웃할](#sign-out-another-device) 수도 있습니다.

로그아웃하려면 **Menu** 버튼(☰)을 클릭하고 **Log Out…**\ 을 선택하세요. 그러면 LeapMux가 [이 브라우저에 있는 내 데이터도 삭제할지](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out) 묻습니다. 공용 컴퓨터를 쓸 때 유용한 기능입니다. 보내지 않은 메시지는 이 브라우저에만 있으므로, 데이터를 삭제하면 함께 사라집니다.

### 계정 만들기 {#create-an-account}

로그인 페이지의 **Sign Up** 링크는 관리자가 허용한 경우에만 나타납니다. 링크가 없으면 관리자에게 계정을 요청하세요.

- **Username:** 1자에서 32자까지입니다. `a`부터 `z`까지의 글자와 `0`부터 `9`까지의 숫자, 그리고 그 사이에 하나씩 넣는 하이픈을 사용하세요. `solo`와 `admin`은 예약된 이름입니다.
- **Password:** 8자에서 128자까지입니다. 공백을 사용할 수 있으므로 문장을 비밀번호로 써도 좋습니다. `é`처럼 ASCII에 없는 글자는 사용할 수 없습니다.

Hub가 이메일을 보낼 수 있으면 6자로 된 코드를 보냅니다. 코드를 입력하거나 이메일의 링크를 클릭하세요. 그 전에는 LeapMux를 사용할 수 없습니다. 코드는 30분 동안 유효하며, 5번까지 틀릴 수 있습니다. 새 코드를 받으려면 1분이 지난 뒤 **Resend Code**를 클릭하세요.

## 패스키 추가하기 {#add-a-passkey}

패스키를 사용하면 비밀번호 대신 지문, 얼굴 또는 보안 키로 로그인할 수 있습니다.

1. 웹 브라우저에서 **Preferences → Account**를 여세요.
2. **Passkeys** 아래에서 **Add Passkey**를 클릭하세요.
3. 패스키에 `Work laptop` 같은 이름을 붙이고 **Continue**를 클릭하세요.
4. 브라우저의 안내를 따르세요. 그러면 새 패스키가 목록에 나타납니다.

로그인할 때 브라우저는 각 패스키 옆에 사용자 이름을 표시합니다. 사용하려는 패스키가 보이지 않으면 [브라우저에 패스키가 나타나지 않을 때](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey)를 참고하세요.

패스키는 웹 브라우저에서만, 그리고 Hub의 주소가 호스트 이름으로 되어 있고 HTTPS를 사용할 때만 작동합니다. `https://192.168.1.20` 같은 주소에서는 패스키를 사용할 수 없습니다. `http://localhost`에서는 사용할 수 있습니다. LeapMux Desktop에서는 **Open in Browser**를 클릭해 브라우저에서 계속하세요.

**Disable Passkey Sign-In**은 모든 패스키를 삭제합니다. 비밀번호가 없는 상태에서 마지막 패스키를 삭제하려고 하면, LeapMux가 먼저 비밀번호를 설정하도록 요청합니다.

## 비밀번호, 이메일, 이름 바꾸기 {#change-your-password-email-or-name}

{{< screenshot src="preferences-account" alt="Preferences의 Account 카테고리. 위쪽에 세션이 확인되었다는 알림과 End Now 버튼이 있고, 그 아래에 Profile과 Email 섹션이 있습니다." caption="로그인이 필요한 Hub의 Preferences → Account입니다." >}}

**Preferences → Account**를 여세요.

- **Profile:** 사용자 이름이나 표시 이름을 바꾸고 **Save Profile**을 클릭하세요.
- **Email:** 새 주소를 입력하고 **Change Email**을 클릭하세요. Hub가 이메일을 보낼 수 있으면, 새 주소를 인증할 때까지 이전 주소가 유지됩니다. 관리자의 주소는 바로 바뀌므로, 바꾼 뒤에 [주소를 인증하세요](#confirm-your-email-address).
- **Password:** 새 비밀번호를 입력하고 **Change Password**를 클릭하세요. 계정에 아직 비밀번호가 없으면 이 버튼은 **Set Password**입니다. 이 브라우저는 로그인된 상태로 남습니다. 다른 모든 브라우저와 데스크톱 앱은 로그아웃되고, 연결된 모든 앱은 접근 권한을 다시 요청해야 합니다.
- **Linked accounts:** 로그인에 사용하는 제공자를 확인하고, 제공자를 제거하려면 **Unlink**를 클릭하세요. 유일한 로그인 방법은 제거할 수 없으므로 먼저 비밀번호를 설정하세요. 여기에서 제공자를 추가할 수는 없습니다.

사용자가 민감한 작업을 하려고 하면 LeapMux가 먼저 본인 확인을 요청합니다. 확인한 뒤 {{< duration elevation-window >}} 동안은 다시 묻지 않습니다. 공용 컴퓨터를 쓰는 경우처럼 이 시간을 일찍 끝내려면 페이지 위쪽의 **End Now**를 클릭하세요. 정확한 규칙은 [로그인과 권한 상승](/docs/security/authentication/)에 있습니다.

### 이메일 주소 인증하기 {#confirm-your-email-address}

인증된 주소가 있어야만 계정을 복구할 수 있습니다. **Preferences → Account**에는 주소 옆에 `verified` 또는 `unverified`가 표시됩니다. `unverified`가 표시되고 Hub가 이메일을 보낼 수 있으면 다음과 같이 주소를 인증하세요.

1. LeapMux Desktop에서는 주소 아래의 **Open in Browser**를 클릭하세요. 웹 브라우저에서는 2단계부터 진행하세요.
2. **Resend Code**를 클릭하세요. Hub가 그 주소로 코드를 보냅니다.
3. **Enter the Code**가 보이면 클릭하세요. 그런 다음 코드를 입력하고 **Verify**를 클릭하세요.

## Recovery Key 저장하기 {#save-your-recovery-key}

워크스페이스의 제목은 사용자의 기기가 암호화하며, Hub에는 암호화된 제목만 저장됩니다. 새 기기에서 로그인하면 그 기기는 제목을 읽는 데 필요한 키인 제목 암호화 키를 사용자의 Worker 중 하나에서 받습니다. Recovery Key(복구 키)는 사용할 수 있는 Worker가 없을 때를 대비해 보관하는 제목 암호화 키의 사본입니다.

1. **Preferences → Account**를 여세요.
2. **Recovery Key** 아래에서 **Download Recovery Key**를 클릭하세요. 브라우저가 `leapmux-recovery-key.txt` 파일을 저장합니다.
3. 파일을 비밀번호 관리자 같은 안전한 곳에 보관하세요. LeapMux는 잃어버린 파일을 되살릴 수 없습니다.

Recovery Key로 볼 수 있는 것은 제목뿐입니다. 비밀번호가 아니므로 아무도 이 키로 로그인할 수 없으며, [계정을 복구](#recover-your-account)할 수도 없습니다. 하지만 이 파일과 Hub의 데이터를 모두 가진 사람은 제목을 읽을 수 있습니다.

**Download Recovery Key**는 계정에 워크스페이스가 생길 때까지 비활성화되어 있습니다. 제목 암호화 키가 없거나 이전 키만 있는 기기에서도 비활성화됩니다.

Worker를 제거한 뒤 다른 Worker가 남아 있으면, 제거한 Worker가 새 제목을 읽지 못하도록 사용자의 기기 중 하나가 [제목 암호화 키](/docs/self-hosting/managing-workers/#remove-a-worker)를 새로 만듭니다. 그러면 Recovery Key를 다운로드했던 브라우저에서 버튼 위에 알림이 표시됩니다. Recovery Key를 다시 다운로드하고 이전 파일을 삭제하세요.

### 기기가 제목을 읽지 못하는 경우 {#a-device-cannot-read-the-titles}

기기에 제목 암호화 키가 없으면 사이드바에 제목 대신 **Locked workspace**(잠긴 워크스페이스)가 표시되고, 목록 위에 알림이 나타납니다. 이때도 워크스페이스를 열고 그 안의 탭을 사용할 수 있습니다. 하지만 이 기기에서 워크스페이스를 만들거나 이름을 바꿀 수는 없습니다.

- **사용자의 Worker 중 하나를 시작하세요.** 기기가 그 Worker에서 제목 암호화 키를 받으면 제목이 나타납니다.
- **시작할 수 있는 Worker가 없는 경우:** 알림에서 **Import Recovery Key…**\ 를 클릭하세요. 파일에 있는 줄 전체를 복사해 입력란에 붙여 넣고 **Import**를 클릭하세요.
- **Recovery Key도 잃어버린 경우:** **Start Over…**\ 를 클릭하세요. LeapMux가 제목 암호화 키를 새로 만들면 다시 워크스페이스를 만들고 이름을 바꿀 수 있습니다.

{{< callout type="warning" >}}
**Start Over**를 실행한 뒤에는 기존 워크스페이스의 제목을 읽을 수 없습니다. 이전에 쓰던 제목 암호화 키가 남아 있는 Worker가 다시 연결되는 경우에만 읽을 수 있습니다. 워크스페이스와 그 탭은 그대로 남으며, 워크스페이스의 이름을 바꿀 수 있습니다.
{{< /callout >}}

기기에 이전 키가 있다는 알림이 표시될 수도 있습니다. 다른 기기가 제목 암호화 키를 새로 만들었거나(예: Worker를 제거한 뒤), 이전 Recovery Key를 가져온 경우입니다. Worker를 시작하거나 최신 Recovery Key를 가져오세요.

명령줄에서는 `leapmux workspace recovery-key export --output <file>`이 Recovery Key를 파일에 저장하고, `leapmux workspace recovery-key import <file>`이 파일에서 Recovery Key를 읽습니다. `leapmux workspace recovery-key start-over --yes`는 **Start Over…**\ 와 같은 역할을 합니다.

## 다른 기기 로그아웃하기 {#sign-out-another-device}

**Preferences → Account**를 여세요. **Sessions**에는 계정에 로그인된 각 브라우저와 각 LeapMux Desktop이 표시됩니다. 항목마다 마지막으로 사용한 시각, 로그인한 시각, 더 사용하지 않으면 만료되는 시각, 로그인 당시의 IP 주소를 볼 수 있습니다. **This session** 표시는 지금 사용하는 세션을 나타냅니다.

- **Sign Out**은 세션 하나를 종료합니다.
- **Sign Out All Others**는 지금 사용하는 세션을 제외한 모든 세션을 종료합니다. 연결된 앱의 접근 권한은 유지됩니다.

확인하면 세션이 즉시 종료됩니다. 이때 LeapMux는 비밀번호를 묻지 않습니다. 다른 컴퓨터의 에이전트는 계속 실행됩니다. 명령줄에서는 `leapmux auth sessions`가 목록을 표시하고, `leapmux auth revoke-session <session>`이 세션 하나를 종료합니다.

비밀번호를 아는 사람이나 그 기기의 패스키를 사용할 수 있는 사람은 다시 로그인할 수 있습니다. 기기를 도난당했으면 [접근 권한 회수하기](/docs/security/end-access/)의 절차를 따르세요.

Solo 모드에서는 네트워크를 통해 로그인한 브라우저와 휴대폰이 목록에 표시됩니다. 같은 컴퓨터의 LeapMux Desktop은 로그인이 필요하지 않으므로 목록에 없습니다.

## 계정 복구하기 {#recover-your-account}

비밀번호나 패스키를 잃어버리거나 제공자를 더 이상 사용할 수 없게 된 뒤에도 계정을 복구할 수 있습니다. 이렇게 하려면 Hub가 이메일을 보낼 수 있어야 하고, 계정에 **Preferences → Account**에서 `verified`로 표시된 주소가 있어야 합니다. 표시가 `unverified`이면 지금 [주소를 인증하세요](#confirm-your-email-address).

{{< callout type="warning" >}}
계정을 복구하면 모든 패스키가 삭제되고, 모든 브라우저가 로그아웃되고, 연결된 모든 앱의 접근 권한이 회수됩니다. 새 비밀번호 대신 새 패스키를 선택하면 이전 비밀번호도 삭제됩니다. 연결된 제공자는 유지됩니다.
{{< /callout >}}

1. 로그인 페이지에서 **Can't sign in?**\ 을 클릭하세요.
2. 이메일 주소나 사용자 이름을 입력하고 **Send Recovery Link**를 클릭하세요.
3. 1시간 안에 이메일의 링크를 여세요. 링크는 한 번만 작동합니다.
4. 새 비밀번호를 설정하거나 새 패스키를 추가하세요.

일치하는 계정이 없어도 페이지에는 같은 메시지가 표시되므로, 이메일이 오지 않으면 철자를 확인하세요. **Can't sign in?** 링크가 없거나 주소가 인증되지 않은 상태이면, 관리자에게 비밀번호 재설정을 요청하세요.

## 연결된 앱 {#connected-apps}

연결된 앱은 비밀번호 없이 계정을 사용할 수 있는 프로그램입니다. 예를 들어 `leapmux auth login`을 실행한 뒤의 `leapmux` 명령이 연결된 앱입니다. Solo 모드에서도 앱은 허용한 권한만 받습니다. LeapMux Desktop은 브라우저처럼 로그인하므로 연결된 앱이 아닙니다.

### 앱을 허용할지 결정하기 {#decide-whether-to-allow-an-app}

{{< screenshot src="oauth-consent" alt="이름이 Deploy Bot인 앱의 Authorize an unverified app? 페이지. 빨간색 경고, 계정, 앱이 돌아갈 주소, 체크 표시가 있는 권한 목록이 표시됩니다. 버튼은 Deny와 Allow입니다." caption="체크 표시가 있는 권한은 앱이 요청하는 권한입니다." >}}

프로그램이 접근 권한을 요청하면 Hub가 브라우저에 이 페이지를 표시합니다. **Allow**를 클릭하기 전에 세 가지를 확인하세요. 사용자가 입력할 코드를 프로그램이 알려 주는 경우에는 페이지의 제목이 "Authorize an app"이고, 버튼은 **Authorize**입니다.

1. **직접 시작한 요청입니까?** 아니라면 **Deny**를 클릭하세요. "Authorize an unverified app?"이라는 제목은 이 앱을 확인한 관리자가 없다는 뜻입니다.
2. **본인의 계정입니까?** 앱이 돌아갈 주소가 아는 주소인지도 확인하세요.
3. **앱에 이 권한이 필요합니까?** 다음 표의 권한은 앱이 컴퓨터를 제어할 수 있게 합니다.

| 권한 | 앱이 할 수 있는 일 |
| --- | --- |
| `terminal:write` | 터미널을 열고 어떤 명령이든 실행합니다. `terminal:read`와 `worker:exec`를 포함합니다. |
| `worker:exec` | 터미널 없이 어떤 프로그램이든 실행합니다. |
| `agent:write` | 에이전트에 프롬프트를 보내고 승인 요청에 응답합니다. 그러면 에이전트가 앱을 위해 명령을 실행할 수 있습니다. |
| `file:write` | 파일을 만들고 기존 파일을 바꿉니다. `file:read`를 포함합니다. |
| `browser:write` | 브라우저 탭을 조작하고, 탭의 제어권을 가져옵니다. |
| `tunnel:open` | 컴퓨터가 있는 네트워크의 모든 서비스에 연결합니다. |

`account:write`가 있는 앱은 프로필과 계정 설정을 바꿀 수 있습니다. 비밀번호도 바꿀 수 있지만, 사용자가 브라우저에서 이를 확인한 경우에만 가능합니다. [앱이 어떤 경우에도 할 수 없는 일](/docs/security/authentication/#what-an-app-can-never-do)을 참고하세요.

`admin:`으로 시작하는 권한은 Hub 전체를 제어합니다. 이 권한은 관리자만 허용할 수 있습니다.

이메일 주소가 인증된 상태이면, 앱이 접근 권한을 얻을 때마다 Hub가 이메일을 보냅니다.

### 앱의 접근 권한 회수하기 {#end-the-access-of-an-app}

**Preferences → Apps**를 여세요. **Connected apps**에는 각 앱이 표시되고, 그 아래에 앱이 실행되는 컴퓨터가 표시됩니다. 컴퓨터마다 이름, 권한, 마지막으로 사용한 시각, 추가한 날짜를 볼 수 있습니다. `leapmux auth login`을 실행할 때 `--device-name`을 지정하지 않았다면, `leapmux` 명령은 운영체제의 이름을 컴퓨터의 이름으로 사용합니다. 이름이 같은 컴퓨터가 두 대 있으면 날짜로 구분할 수 있습니다.

- **Revoke**는 컴퓨터 한 대에서 앱의 접근 권한을 회수합니다. 앱은 다른 컴퓨터에서 계속 작동합니다.
- **Disconnect**는 모든 컴퓨터에서 앱의 접근 권한을 회수합니다.

대화 상자가 정말 회수할지 묻고, 확인하면 접근 권한이 즉시 회수됩니다. 이때 LeapMux는 비밀번호를 묻지 않습니다. 터미널에서는 `leapmux auth credentials`가 같은 목록을 표시합니다.

기기를 잃어버렸으면 이것만으로는 충분하지 않습니다. 그 기기의 브라우저가 [로그인된 상태로 남기](#sign-out-another-device) 때문입니다. 도난당한 기기에 대한 절차는 [접근 권한 회수하기](/docs/security/end-access/)에 있습니다.

### 직접 만든 앱 등록하기 {#register-your-own-app}

사람들에게 LeapMux 계정에 대한 접근 권한을 요청하는 프로그램을 작성할 때 앱을 등록합니다. 본인이 쓰는 스크립트는 등록할 필요가 없습니다. `leapmux` 명령을 사용하세요.

{{< screenshot src="preferences-apps" alt="Preferences의 Apps 카테고리. 연결된 앱의 목록은 비어 있고, App registrations 아래에 기본 제공 앱 세 개가 권한과 함께 표시됩니다." caption="관리자에게 보이는 Preferences → Apps입니다." >}}

1. **Preferences → Apps**를 여세요.
2. **App registrations** 아래에서 **Register an App**을 클릭하세요.
3. 이름, 앱이 돌아갈 수 있는 정확한 주소, 앱이 요청할 수 있는 권한을 입력하세요. 한 권한이 다른 권한을 포함하면 양식에서 둘 다 선택됩니다.
4. 앱의 유형을 선택하세요. **Public**은 사람들이 설치하는 프로그램을 위한 유형입니다. **Confidential**은 시크릿을 안전하게 보관할 수 있는 서버를 위한 유형입니다.
5. **Register**를 클릭하세요. Confidential 앱이면 지금 시크릿을 복사하세요. Hub는 이 값을 다시 표시할 수 없습니다.

등록한 앱은 본인만 보고 사용할 수 있습니다. 관리자는 Hub의 모든 사용자를 위한 앱을 등록할 수 있습니다.

권한은 나중에 편집할 수 있습니다. LeapMux는 제거한 권한을 즉시 회수하고, 새 권한은 각 사용자에게 다시 물은 뒤에 부여합니다. **Retire**는 앱을 폐기하고 앱의 모든 접근 권한을 회수합니다.

Hub를 처음 호출하는 단계는 [LeapMux를 활용한 앱 만들기](/docs/guides/build-an-app/)에서 이어집니다.

## 관련 문서 {#related}

- [명령줄 사용하기](/docs/cli/cli-guide/)는 터미널에서 로그인하는 방법을 설명합니다.
- [로그인과 권한 상승](/docs/security/authentication/)은 로그인이 얼마나 오래 유지되는지 설명합니다.
- [앱 권한 부여](/docs/self-hosting/app-authorization/)는 앱에 적용되는 규칙을 관리자에게 설명합니다.
