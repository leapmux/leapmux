---
title: "로그인과 데이터 문제 해결하기"
description: "비밀번호가 거부되거나, 패스키가 작동하지 않거나, 제공자로 로그인할 수 없거나, 앱이 접근 권한을 잃었거나, 워크스페이스가 사라졌거나, Hub가 시작되지 않을 때의 해결 방법을 설명합니다."
type: docs
weight: 4
source_blob: 5d1cef14b6621d53266047d14f934d143535ac6a
---

로그인할 수 없거나, 앱이 접근 권한을 잃었거나, 데이터가 보이지 않을 때 이 페이지를 참고하세요. 일부 해결 방법은 Hub의 관리자가 실행해야 합니다. 관리자는 어느 컴퓨터에서나 `leapmux admin` 명령을 실행할 수 있으며, 방법은 [실행 중인 Hub 관리하기](/docs/self-hosting/admin-cli/)에 나와 있습니다.

## Hub가 비밀번호를 거부할 때 {#the-hub-refuses-my-password}

`invalid credentials` 메시지가 표시됩니다. Hub는 사용자 이름과 비밀번호 중 어느 것이 틀렸는지 알려 주지 않습니다.

1. 사용자 이름을 확인하세요. 사용자 이름에는 소문자, 숫자, 하이픈만 들어갑니다. 항상 패스키나 로그인 제공자로 로그인했다면 계정에 비밀번호가 없을 수 있습니다. 이전과 같은 방법으로 로그인하세요.
2. 페이지에 **Can't sign in?**\ 이 표시되면 클릭해 이메일로 [계정을 복구](/docs/preferences/account/#recover-your-account)하세요.
3. 표시되지 않으면 관리자에게 새 비밀번호를 요청하세요. 관리자가 `leapmux admin user reset-password <user>`를 실행합니다. 이 명령을 실행하면 모든 기기에서 로그아웃되고 패스키가 삭제됩니다.

메시지가 `too many attempts`이면 메시지에 나온 시간만큼 기다리세요.

로그인할 수 있는 관리자가 없으면 Hub가 실행되는 컴퓨터에서 [`leapmux recover reset-password`](/docs/self-hosting/recover/#reset-a-password)를 사용하세요. Hub를 중지할 필요는 없습니다.

## 로그인한 뒤 로그인 페이지가 다시 나타날 때 {#after-i-sign-in-the-sign-in-page-appears-again}

`secure_cookies` 설정이 켜져 있는데 Hub를 `http://`로 연 경우입니다. 이때 브라우저는 쿠키를 거부합니다. Hub를 `https://`로 여세요. Hub에 HTTPS가 없으면 [리버스 프록시](/docs/self-hosting/reverse-proxy/)를 설정하세요.

## LeapMux가 첫 관리자를 만들라고 요청할 때 {#leapmux-asks-me-to-create-the-first-administrator}

"Welcome to LeapMux" 페이지는 Hub에 계정이 하나도 없다는 뜻입니다.

- **새로 설치한 Hub:** 양식을 작성하세요. 이 계정이 관리자가 되므로, 다른 사람이 Hub에 접속할 수 있게 되기 전에 만드세요.
- **전에 계정이 있던 Hub:** 빈 데이터 디렉터리로 시작된 것입니다. 계정을 만들지 마세요. [다시 시작한 뒤 워크스페이스와 계정이 사라졌을 때](#my-workspaces-and-accounts-are-gone-after-a-restart)를 참고하세요.

## 계정을 만들 수 없을 때 {#i-cannot-create-an-account}

로그인 페이지에 **Sign Up** 링크가 없거나, 페이지에 "Sign-up disabled"가 표시됩니다. 가입은 기본적으로 꺼져 있습니다. 관리자가 다음 중 하나를 해야 합니다.

- `leapmux admin user create <username>`으로 계정을 만들어 줍니다.
- `leapmux admin settings set signup_enabled true`로 누구나 가입할 수 있게 합니다.

## LeapMux에 "Verify Your Email"만 표시될 때 {#leapmux-shows-only-verify-your-email}

이메일을 보내도록 설정된 Hub이므로, 이메일 주소를 인증해야 LeapMux를 사용할 수 있습니다.

1. 이메일을 찾으세요. 스팸 폴더도 확인하세요. 코드는 30분 동안 유효하며, 5번까지 입력할 수 있습니다.
2. 코드를 입력하거나, 이메일에 있는 링크를 클릭하세요.
3. 이메일이 오지 않으면 1분 뒤에 **Resend Code**를 클릭하세요. 그래도 오지 않으면 관리자에게 알리세요. Hub의 이메일 설정이 잘못되었을 수 있습니다.

관리자가 `leapmux admin user update <user> --email-verified true`를 실행해 주소를 인증된 상태로 바꿀 수도 있습니다.

## 패스키 옵션이 없거나 비활성화되어 있을 때 {#the-passkey-option-is-missing-or-disabled}

| 증상 | 원인 | 해결 방법 |
| --- | --- | --- |
| **Passkey**가 비활성화되어 있고, 보안 페이지가 필요하다는 안내가 표시됨 | 주소가 `http://`로 시작합니다. | Hub를 `https://`로 열거나 `http://localhost`에서 여세요. |
| **Passkey**가 없거나, `origin is not allowed for passkey ceremonies` 메시지가 표시됨 | `public_url`에 있는 주소와 다른 주소로 Hub를 열었습니다. | 설정된 주소로 Hub를 여세요. 설정이 잘못되었다면 관리자가 `leapmux admin settings set public_url https://hub.example.com`으로 수정합니다. |
| **Passkey**가 없고, 주소가 IP 주소임 | 패스키에는 호스트 이름이 필요합니다. `127.0.0.1`도 IP 주소에 해당합니다. | Hub에 호스트 이름을 지정하세요. 자신의 컴퓨터에서는 `http://localhost:<port>`를 사용하세요. |
| LeapMux Desktop에 **Passkey**가 없음 | 데스크톱 앱은 패스키를 사용할 수 없습니다. | **Sign In with Your Browser**를 클릭하세요. |
| Solo 모드에 **Passkey**가 없음 | Solo 모드에서는 비밀번호만 사용할 수 있습니다. | 비밀번호를 사용하세요. |

## 브라우저에 패스키가 나타나지 않을 때 {#my-browser-does-not-offer-my-passkey}

**Sign In with Passkey**를 클릭해도 브라우저에 Hub의 패스키가 하나도 나타나지 않거나, 나타난 목록에 내 계정의 패스키가 없는 경우입니다.

- **패스키가 다른 기기에 있습니다.** 브라우저 창에서 휴대폰이나 보안 키 같은 다른 기기를 선택하세요.
- **패스키를 이 기기나 보안 키에서 만들었습니다.** 이런 패스키 중에는 사용자 이름을 입력해야만 브라우저가 찾을 수 있는 것도 있는데, LeapMux는 사용자 이름을 묻지 않습니다. [패스키를 다시 만드세요](#create-a-passkey-again).

로그인할 다른 방법이 없으면 로그인 페이지에서 **Can't sign in?**\ 을 사용하거나, 관리자에게 비밀번호 재설정을 요청하세요. 어느 쪽이든 내 패스키는 모두 삭제됩니다.

### 패스키 다시 만들기 {#create-a-passkey-again}

1. 비밀번호 같은 다른 방법으로 로그인하세요.
2. **Preferences → Account**를 여세요. **Passkeys** 아래에서 이전 패스키 옆의 **Remove**를 클릭하세요. 패스키가 이것뿐이고 비밀번호가 없으면, 이때 LeapMux가 새 비밀번호를 설정하도록 요청합니다.
3. **Add Passkey**를 클릭하고 브라우저의 안내를 따르세요.

2단계를 건너뛰면 LeapMux에 "This device or security key already has a passkey for your account"가 표시됩니다.

LeapMux에 "This device or security key cannot create the passkey"가 표시되면, 그 기기가 패스키를 저장할 수 없거나 PIN, 지문, 얼굴 인식 중 어느 것도 요구하지 않는 것입니다. 보안 키에 PIN을 설정하거나 다른 기기를 사용하세요.

## 패스키가 더는 작동하지 않을 때 {#my-passkey-does-not-work-any-more}

메시지가 `the Hub did not accept this passkey`이면 먼저 한 번 더 시도하세요. 패스키는 5분 안에 선택해야 합니다. 같은 메시지가 다시 나오면 계정에 이 패스키가 더는 없는 것입니다. 이 패스키가 브라우저에 다시 나타나지 않도록, 브라우저나 기기의 패스키 관리 화면에서 삭제하세요.

계정을 복구하거나 관리자가 비밀번호를 재설정하면 모든 패스키가 삭제됩니다. 새 비밀번호로 로그인하고 [패스키를 다시 추가](/docs/preferences/account/#add-a-passkey)하세요.

유일한 패스키가 있던 기기를 잃어버렸다면 로그인 페이지에서 **Can't sign in?**\ 을 사용하거나, 관리자에게 비밀번호 재설정을 요청하세요.

## GitHub, Google 같은 제공자로 로그인할 수 없을 때 {#a-sign-in-with-github-google-or-another-provider-fails}

| 증상 | 해결 방법 |
| --- | --- |
| 제공자의 버튼이 없음 | 관리자가 `leapmux admin idp list`로 확인합니다. 제공자가 비활성화되어 있거나 추가된 적이 없을 수 있습니다. |
| `sign-up is disabled; no existing account linked to this identity` | 로그인에 사용한 제공자 계정과 연결된 LeapMux 계정이 없습니다. 관리자가 [계정을 만들거나 연결합니다](/docs/self-hosting/sign-in-providers/#if-something-goes-wrong). |
| **Complete Sign Up**에 `invalid or expired signup token`이 표시됨 | 사용자 이름은 5분 안에 정해야 합니다. 로그인 페이지에서 다시 시작하세요. |
| `a different browser started this sign-in` | 로그인을 시작한 브라우저에서 로그인을 완료하세요. |
| 리디렉션 주소에 관한 제공자의 오류 페이지 | 관리자가 [콜백 주소](/docs/self-hosting/sign-in-providers/#the-provider-shows-an-error-about-the-redirect-address)를 수정합니다. |

Hub를 다시 시작하면 완료되지 않은 로그인이 모두 취소됩니다. 로그인 페이지에서 다시 시작하세요.

## LeapMux가 본인 확인을 계속 요청할 때 {#leapmux-asks-again-and-again-to-verify-my-identity}

LeapMux는 민감한 작업을 하기 전에 본인 확인을 요청하며, 한 번 확인하면 {{< duration elevation-window >}} 동안 유효합니다. 어떤 방법으로도 확인되지 않는다면 계정에 본인 확인에 쓸 수단이 없는 것입니다.

- **"This account has nothing to verify with yet":** 로그아웃한 뒤 다시 로그인하세요. {{< duration fresh-authentication-window >}} 안에 **Preferences → Account**를 열고 비밀번호를 설정하세요. 이메일 주소가 인증된 상태이거나, 계정에 연결된 로그인 제공자가 있어야 합니다.
- **"Your passkey is the only thing this account can verify with":** 지금 연 페이지에서는 패스키를 사용할 수 없습니다. [패스키 옵션이 없거나 비활성화되어 있을 때](#the-passkey-option-is-missing-or-disabled)의 표를 따르세요. 패스키가 있는 동안에는 연결된 로그인 제공자가 도움이 되지 않습니다.

## `leapmux auth login`으로 연 페이지가 로드되지 않을 때 {#leapmux-auth-login-opens-a-page-that-does-not-load}

이 컴퓨터의 브라우저가 `--hub`로 지정한 주소에 접속할 수 있어야 합니다. 브라우저에서 그 주소를 여세요. 브라우저에서도 열리지 않으면 주소와 VPN을 확인하세요.

컴퓨터에 브라우저가 없으면 코드로 로그인하세요. 코드는 다른 기기의 브라우저에서 입력합니다.

```bash
leapmux auth login --hub https://hub.example.com --device-code
```

출력된 코드 페이지의 주소가 `http://localhost:4327/oauth/device`처럼 잘못되어 있으면 Hub가 자신의 공개 주소를 모르는 것입니다. 관리자가 주소를 수정하면 되고, 그러면 Hub를 찾지 못하는 다른 앱의 문제도 해결됩니다.

```bash
leapmux admin settings set public_url https://hub.example.com
```

## 앱이나 명령에 권한이 없을 때 {#an-app-or-a-command-has-no-permission}

`this app was not granted the ... permission` 또는 `permission_denied` 메시지가 표시됩니다.

**`leapmux` 명령이라면** 다시 로그인하면서 필요한 권한을 모두 지정하세요. 새 로그인이 이전 로그인을 대체하므로, 이미 있던 권한도 함께 지정해야 합니다. 이미 있는 권한은 `leapmux auth status`로 확인할 수 있습니다.

```bash
leapmux auth login --hub <url> --scope "<permissions>"
```

**다른 앱이라면** 앱의 권한을 **Preferences → Apps → Connected apps**에서 확인하세요. 그다음 앱에서 로그인을 다시 시작하고, 빠진 권한을 허용하세요.

- `admin:`으로 시작하는 권한은 관리자가 아닌 계정에서는 아무 효과가 없습니다.
- `the application owner disabled identity verification for this credential`은 이 앱이 민감한 작업을 할 수 없다는 뜻입니다. 앱의 소유자가 [허용할 수 있습니다](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation). Hub 전체 앱의 소유자는 관리자입니다.
- `this credential cannot verify your identity`는 앱, 스크립트용 토큰, 탭이 이 작업을 할 수 없다는 뜻입니다. 브라우저에서 하거나, LeapMux 밖의 터미널에서 `leapmux auth login`을 실행한 뒤에 하세요.
- LeapMux의 탭에서 실행하는 명령은 LeapMux 밖의 터미널에서 실행하는 같은 명령보다 [권한이 적습니다](/docs/cli/inside-a-tab/).

## 앱이 접근 권한을 잃었을 때(`invalid_grant`) {#an-app-lost-its-access-invalid_grant}

앱을 다시 허용하세요. `invalid_grant` 뒤의 텍스트에서 이유를 알 수 있습니다.

| 텍스트 | 이유 |
| --- | --- |
| `token revoked` | 누군가 앱의 연결을 끊었거나, 관리자가 앱을 폐기했거나, 계정의 비밀번호가 바뀌었거나, 앱이 {{< duration refresh-token >}} 동안 접근 권한을 갱신하지 않았습니다. |
| `refresh reuse detected; token revoked` | 두 프로그램이 같은 자격 증명을 사용했습니다. 예를 들어 자격 증명 파일이 복사된 경우입니다. 직접 복사하지 않았다면 다른 사람이 복사한 것입니다. 컴퓨터마다 따로 로그인하세요. |
| `this credential reached its maximum lifetime` | 접근 권한을 받은 지 {{< duration absolute-cap >}}이 되었습니다. |
| `code expired or already consumed` | 로그인하는 데 {{< duration authorization-code-ttl >}}이 넘게 걸렸거나, 프로그램이 코드를 두 번 사용했습니다. |

## 앱이 스스로 등록하지 못할 때(`403`) {#an-app-cannot-register-itself-403}

프로그램이 스스로 등록하는 것을 Hub가 허용하지 않으므로 `/oauth/register`가 `403`으로 응답합니다. [앱을 직접 등록](/docs/preferences/account/#register-your-own-app)하거나, 관리자에게 [허용](/docs/self-hosting/app-authorization/#let-apps-register-themselves)을 요청하세요.

## 다시 시작한 뒤 워크스페이스와 계정이 사라졌을 때 {#my-workspaces-and-accounts-are-gone-after-a-restart}

Hub가 다른 데이터 디렉터리로 시작되었거나, 컨테이너의 데이터가 사라진 경우입니다. 이전 데이터는 아직 남아 있는 경우가 많습니다.

1. Hub를 중지하고, 비어 있는 Hub에 계정을 만들지 마세요.
2. Hub가 지금 사용하는 데이터 디렉터리를 찾으세요. `leapmux daemon hub status`가 출력하는 명령에서 `--data-dir` 뒤에 있습니다. 컨테이너라면 `docker inspect <container>`로 볼륨을 확인할 수 있습니다.
3. Hub를 이전 디렉터리로 다시 시작하세요. 이전과 같은 `--data-dir`, 같은 설정 파일, 또는 같은 볼륨을 사용하세요.

컨테이너의 데이터는 볼륨에 있을 때만 유지됩니다. 볼륨이 필요한 경로는 [컨테이너에서 실행하기](/docs/self-hosting/containers/)에 나와 있습니다. 대화와 터미널은 Worker에 있으므로, 컨테이너에서 실행하는 Worker에도 볼륨이 필요합니다.

## 백업을 복원한 뒤 Hub가 시작되지 않을 때 {#the-hub-does-not-start-after-a-restore}

Hub의 로그에 이유가 나옵니다.

- `encryption key file ... is missing, but the database already contains encrypted data`: `encryption.key` 파일이 제자리에 없습니다.
- `verify keyring: ...`: `encryption.key` 파일이 이 데이터베이스의 것이 아닙니다.
- `another Hub is already running`: 백업을 만든 지 30초가 지나지 않았습니다. 기다린 다음 Hub를 다시 시작하세요.

처음 두 메시지가 나오면 올바른 키 파일을 복원하세요. Hub는 암호화된 데이터를 변경하지 않았습니다.

1. 데이터베이스와 같은 백업에서 `encryption.key`를 가져오세요.
2. Hub의 데이터 디렉터리나 `encryption_key_path`에 지정된 경로에 넣으세요. Solo 모드에서는 데이터 디렉터리 안의 `hub/` 디렉터리입니다.
3. Hub를 시작하세요.

**키의 사본이 어디에도 없으면** 이 데이터베이스의 암호화된 데이터는 아무도 읽을 수 없으며, Hub도 이 데이터베이스로는 시작되지 않습니다. 이전 데이터베이스를 다른 곳으로 옮기고, 빈 데이터베이스로 Hub를 시작하세요. 계정을 다시 만드세요. 각 Worker를 중지하고, 그 Worker의 데이터 디렉터리에 있는 `credentials.json`을 삭제한 다음, [다시 등록하세요](/docs/machines/outbound-worker/). 이전 워크스페이스와 탭은 복원되지 않으며, 이전 계정의 공유 메모리도 마찬가지입니다. [메모리를 내보낸 파일](/docs/workspace/shared-memory/#keep-a-backup)이 있는 사용자는 그 파일을 가져올 수 있습니다.

## 브라우저 또는 앱의 로컬 저장소가 손상됨 {#local-browser-or-app-storage-is-corrupted}

로컬 IndexedDB 저장소가 손상되면 이 기기의 환경설정, 초안, 캐시된 콘텐츠를 불러오지 못할 수 있습니다. Hub의 워크스페이스, 실행 중인 에이전트, 터미널은 그대로 유지됩니다.

이 작업은 이 브라우저나 LeapMux Desktop에 있는 모든 계정의 로컬 전용 데이터를 삭제합니다. 보내지 않은 메시지 초안, 탭 초안, 닫은 탭 기록, 이 기기에서 따로 지정한 환경설정, 사이드바 레이아웃, 여러 Worker 간 사용량 연결이 포함됩니다. 아직 어떤 Worker에도 저장되지 않은 새 워크스페이스의 제목도 함께 사라집니다. 나머지 제목은 LeapMux가 Worker에서 다시 읽어 옵니다.

1. **Menu** 버튼(☰)을 클릭하고 **Troubleshooting…**\ 을 선택하세요(macOS의 LeapMux Desktop에서는 **LeapMux Desktop → Troubleshooting…**\ 을 열 수도 있습니다).
2. 신뢰하는 Worker 키 저장소 자체가 손상된 경우가 아니라면 **Also delete trusted Worker keys**는 선택하지 않은 채로 두세요. 이 항목을 선택하면 신뢰하는 Worker 키가 삭제되어 LeapMux가 처음 연결할 때 각 Worker를 다시 신뢰하게 됩니다.
3. **Reset Local Storage**를 클릭한 다음, 한 번 더 클릭해 확인하세요.

LeapMux가 로컬 IndexedDB 데이터베이스를 삭제하고 창을 다시 불러옵니다. 다른 탭이나 창이 삭제를 막고 있으면 다른 LeapMux 탭을 모두 닫고 다시 시도하세요.

## 관련 문서 {#related}

- [계정과 연결된 앱](/docs/preferences/account/)에서는 이런 작업을 평소에 하는 방법을 설명합니다.
- [접근 권한 복구하기](/docs/self-hosting/recover/)의 방법은 로그인하지 않아도 쓸 수 있습니다.
- [암호화와 데이터](/docs/security/encryption-and-data/)에서는 `encryption.key`를 설명합니다.
- [문제 해결](/docs/troubleshooting/)에는 그 밖의 증상과 문제를 신고하는 방법이 있습니다.
