---
title: "로그인과 권한 상승"
description: "LeapMux Hub에 로그인할 수 있는 사람, 비밀번호를 다시 묻는 이유, 사용자의 권한으로 작업할 수 있는 자격 증명과 각각의 유효 기간을 설명합니다."
type: docs
weight: 2
source_blob: 15b66a04c1edbcd1b31623d9c00368a50625f69c
---

이 페이지에서는 세 가지 질문에 답합니다. 누가 로그인할 수 있는지, LeapMux가 때때로 비밀번호를 다시 묻는 이유는 무엇인지, 그리고 무엇이 얼마나 오래 사용자의 권한으로 작업할 수 있는지입니다.

기기를 도난당했다면 [접근 권한 회수하기](/docs/security/end-access/)로 이동하세요.

## 로그인할 수 있는 사람 {#who-can-sign-in}

| LeapMux 실행 방식 | 접근할 수 있는 사람 |
| --- | --- |
| Solo 모드 | 이름이 `solo`인 계정 하나입니다. 사용자의 운영체제 계정으로 실행되는 프로그램은 로그인할 필요가 없습니다. 웹 브라우저에서는 비밀번호가 필요합니다. [Solo 모드](/docs/security/trust-model/#solo-mode)를 참고하세요. |
| 여러 사람이 쓰는 Hub | 계정이 있는 모든 사람입니다. |

새 Hub에서는 처음 방문한 사람이 첫 계정을 만들며, 이 계정이 관리자가 됩니다. 따라서 다른 사람이 Hub에 접속할 수 있게 되기 전에 [관리자 계정을 만드세요](/docs/self-hosting/recover/#create-the-first-administrator). 그 뒤에는 누구도 직접 가입할 수 없습니다. 관리자가 [계정을 하나씩 만들거나](/docs/self-hosting/admin-cli/#create-an-account), 누구나 가입할 수 있도록 허용합니다.

로그인할 때는 다음 중 하나를 사용합니다.

- **비밀번호:** 출력 가능한 ASCII 문자 8~128자입니다.
- **패스키:** 웹 브라우저에서 `public_url`의 주소로 접속할 때 작동합니다. 이 주소에는 도메인 이름과 HTTPS가 필요합니다. `public_url`이 설정되지 않은 Hub에서는 `http://localhost`에서만 패스키를 사용할 수 있습니다. LeapMux Desktop과 Solo 모드에서는 패스키가 작동하지 않습니다.
- **로그인 제공자:** GitHub나 회사 계정 등입니다. 관리자가 [제공자를 추가합니다](/docs/self-hosting/sign-in-providers/).

Hub가 이메일을 보낼 수 있으면, 새 사용자는 이메일 주소를 인증해야 계정을 사용할 수 있습니다. 관리자는 예외입니다.

7일 동안 사용하지 않으면 로그인 상태가 만료됩니다. 이 기간은 `session_duration_seconds` 설정으로 바꿉니다.

## LeapMux가 비밀번호를 다시 묻는 이유 {#why-leapmux-asks-for-your-password-again}

LeapMux는 이미 로그인한 상태라도 민감한 작업을 하기 전에 본인임을 다시 증명하도록 요청합니다. 이것을 **권한 상승**이라고 합니다. 권한 상승은 사용자가 열어 둔 브라우저나 세션 쿠키 사본으로 다른 사람이 할 수 있는 일을 제한합니다. 본인임을 증명하지 못하면 그 사람은 비밀번호를 바꾸거나 Hub를 관리할 수 없습니다. 하지만 에이전트, 터미널, 파일은 여전히 사용할 수 있습니다.

한 번 증명하면 **{{< duration elevation-window >}}** 동안 유효합니다. 민감한 작업을 할 때마다 유효 시간이 연장되지만, 증명한 시점부터 {{< duration elevation-cap >}}을 넘는 경우는 없습니다. 비밀번호나 패스키로 로그인하면 {{< duration fresh-authentication-window >}} 동안은 본인임을 증명한 것으로 인정됩니다.

{{< screenshot src="preferences-admin" alt="Preferences의 Administration 아래에 있는 Network Access 페이지. 위쪽 알림에 세션이 특정 시각까지 확인된 상태라고 표시되어 있고, End Now 버튼이 있습니다." caption="공용 컴퓨터에서 자리를 뜰 때는 End Now를 클릭하세요." >}}

### 권한 상승이 필요한 작업 {#what-needs-elevation}

- 비밀번호 변경이나 설정, 이메일 주소 변경, 로그인 제공자 연결 해제
- 패스키 추가, 이름 변경, 삭제
- 앱이 계정을 사용하도록 허용
- Worker 등록: 코드 승인, 등록 키 생성, SSH 컴퓨터의 첫 연결, **Run local Worker on this device** 켜기
- 앱 등록, 등록한 앱 수정, 앱 보증, 앱이 권한 상승을 요청할 수 있는지 여부 변경
- Hub 관리(조회만 하는 경우도 포함)

접근 권한을 없애기만 하는 작업도 있습니다. 이런 작업은 빠르게 할 수 있어야 하므로 권한 상승이 필요하지 않습니다. 앱의 **Revoke**, **Disconnect**, **Retire**, 세션의 **Sign Out**, 새 Worker 코드의 **Deny**, Worker의 **Deregister…**\ 가 여기에 해당합니다.

### 본인임을 증명하는 방법 {#how-you-prove-your-identity}

| 계정에 있는 것 | 본인임을 증명하는 방법 |
| --- | --- |
| 비밀번호 | 비밀번호 |
| 패스키 | 패스키 |
| 연결된 로그인 제공자만 | 그 제공자에서 새로 로그인 |
| 아무것도 없음 | 증명할 수 없습니다. 이메일 주소가 인증된 상태라면, 로그인한 뒤 {{< duration fresh-authentication-window >}} 안에 첫 비밀번호나 패스키를 추가할 수 있습니다. |

Distributed 모드에서는 LeapMux Desktop이 이 과정을 위해 웹 브라우저를 엽니다.

로그인 제공자를 통한 본인 확인은 신뢰도가 낮습니다. 브라우저가 그 제공자에 아직 로그인되어 있다는 사실만 보여 주기 때문입니다. 예를 들어 GitHub에는 비밀번호를 다시 묻도록 요청할 방법이 없습니다. 실질적인 두 번째 확인을 원한다면 비밀번호나 패스키를 추가하세요.

### 명령줄에서의 권한 상승 {#elevation-on-the-command-line}

명령이 터미널에서 비밀번호를 묻는 경우는 없습니다. 권한 상승이 필요하면 명령은 브라우저를 열거나, 주소와 짧은 코드를 출력합니다. 이 주소와 코드는 어느 브라우저에서나 입력할 수 있습니다. 브라우저에서 확인하면 명령이 이어서 진행됩니다.

- **자격 증명만으로는 본인 확인을 할 수 없습니다.** 로그인한 브라우저에서만 확인할 수 있습니다. 따라서 자격 증명 파일을 훔친 사람은 권한 상승을 새로 시작할 수 없습니다. 하지만 아직 유효한 권한 상승은 사용할 수 있습니다.
- **스크립트에는 확인해 줄 사람이 없습니다.** 권한 상승이 필요한 명령은 터미널 없이 실행하면 바로 실패합니다. 자동화 작업은 권한 상승이 필요하지 않도록 구성하세요.
- **LeapMux 안의 탭은 절대 권한 상승을 받을 수 없습니다.** 에이전트나 터미널의 자격 증명은 권한을 상승시킬 수 없습니다.

다음 여섯 가지 관리자 명령은 계정을 만들거나 장악할 수 있는 명령이므로, 브라우저 세션이나 `leapmux auth login`으로 로그인한 상태에서만 실행할 수 있습니다.

- `admin user create`, `reset-password`, `grant-admin`, `revoke-admin`
- `--email`이나 `--email-verified`를 지정한 `admin user update`
- `admin api-token issue`. 계정의 토큰은 그 계정 소유자의 권한으로 작업하기 때문입니다.

이런 명령에서 Hub는 서비스 토큰과 다른 앱을 거부합니다. 권한 상승을 받은 상태라도 마찬가지입니다.

## 사용자를 대신할 수 있는 자격 증명과 그 유효 기간 {#what-can-act-as-you-and-for-how-long}

| 자격 증명 | 보유하는 곳 | 접근 범위 | 유효 기간 |
| --- | --- | --- | --- |
| 세션 | 브라우저 또는 LeapMux Desktop. [**Sessions**](/docs/preferences/account/#sign-out-another-device)에 모든 세션이 표시됩니다. | 계정의 모든 것 | 7일 동안 사용하지 않으면 만료됩니다. |
| 앱 자격 증명 | 로그인한 뒤의 `leapmux` 명령 또는 [연결된 앱](/docs/preferences/account/#connected-apps) | 사용자가 허용한 [권한](/docs/self-hosting/app-authorization/) | {{< duration refresh-token digits >}} 동안 사용하지 않으면 만료되며, 최대 {{< duration absolute-cap digits >}}입니다. |
| 서비스 토큰 | 스크립트. 관리자가 [발급합니다](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script). | 관리자가 선택한 권한 | `--ttl`에 지정한 시간이며, 최대 {{< duration absolute-cap digits >}}입니다. 계정의 비밀번호를 새로 설정하면 더 일찍 무효화됩니다. |
| 위임 토큰 | Worker. 에이전트 탭과 터미널 탭에서 실행하는 `leapmux` 명령에 사용합니다. | [소유자의 모든 Worker와 워크스페이스](/docs/security/trust-model/#what-an-agent-can-reach). 관리 기능은 제외됩니다. | {{< duration access-token digits >}}. 이런 탭이 하나라도 열려 있는 동안 Worker가 갱신합니다. |
| Worker 자격 증명 | Worker. `credentials.json`에 있습니다. | 그 Worker의 연결, 그리고 소유자를 위한 새 위임 토큰 | Worker의 등록을 해제할 때까지 |

앱 자격 증명에는 시크릿이 두 개 있습니다. 액세스 토큰은 {{< duration access-token >}} 동안 유효합니다. 리프레시 토큰은 새 액세스 토큰을 받는 데 사용합니다. 교체된 지 60초가 넘은 이전 리프레시 토큰을 누군가 사용하면, Hub는 토큰이 도난당한 것으로 보고 자격 증명을 무효화합니다.

짧은 시간 동안만 유효한 시크릿도 있습니다.

- **앱의 인가 코드(authorization code):** {{< duration authorization-code-ttl >}} 동안 유효합니다.
- **기기 코드:** {{< duration device-code-ttl >}} 동안 유효합니다.
- **새 Worker의 코드:** {{< duration registration-code-ttl >}} 동안 유효합니다. 사용자가 승인하기 전에는 이 코드로 아무것에도 접근할 수 없습니다.
- **Worker의 등록 키:** {{< duration registration-key-ttl >}} 동안 유효합니다.

### 앱이 어떤 경우에도 할 수 없는 일 {#what-an-app-can-never-do}

앱은 사용자가 가진 권한의 일부를 받습니다. 사용자에게 없는 권한을 받는 경우는 없습니다. 계정에 대한 어떤 권한을 받더라도 앱은 다음 작업을 할 수 없습니다.

- 패스키 추가나 삭제
- 이메일 주소 변경
- 로그인 제공자 연결 해제
- 다른 앱의 접근 권한 회수
- 세션 조회나 종료. `leapmux` 명령은 예외입니다. `leapmux auth login`을 실행한 뒤에는 둘 다 할 수 있습니다.

`admin:` 권한이 있는 앱은 관리자의 권한으로 작업하므로 Hub에서 더 많은 일을 할 수 있습니다. 예를 들어 다른 앱을 폐기하거나, 계정을 삭제하거나, 로그인 제공자를 제거할 수 있습니다.

비밀번호는 이 목록에 없습니다. `account:write` 권한이 있는 앱은 등록 정보에서 권한 상승이 허용되어 있고 사용자가 브라우저에서 확인하면 비밀번호를 바꿀 수 있습니다. 나중에 그 앱의 접근 권한을 회수해도 바뀐 비밀번호는 그대로 남습니다. `account:write`와 권한 상승은 계정 전체를 맡길 수 있을 만큼 신뢰하는 앱에만 함께 허용하세요.

`memory:write`와 `automation:write` 권한도 똑같이 신중하게 허용하세요. `memory:write` 권한이 있는 앱은 사용자의 모든 컴퓨터에서 에이전트가 따르는 [지침](/docs/workspace/shared-memory/)을 작성할 수 있고, `automation:write` 권한이 있는 앱은 앱의 연결이 끊긴 뒤에도 명령을 실행하고 에이전트를 시작하는 [자동화](/docs/automations/)를 예약할 수 있습니다.

자동화 웹훅 수신 엔드포인트는 `automation:fire`(Doorbell 엔드포인트용) 또는 `automation:deposit`(Sealed Mailbox 엔드포인트용) 권한이 있는 OAuth 베어러 토큰만 허용하며, 브라우저 세션 쿠키는 항상 거부합니다. Worker에서 Web Push 구독과 메시징 채널을 관리하려면 `worker:admin` 권한이 있는 소유자의 직접 세션이 필요하며, 탭 안의 에이전트는 알림 채널을 만들거나 수정하거나 삭제할 수 없습니다.

Hub가 이메일을 보낼 수 있고 사용자의 이메일 주소가 인증된 상태라면, 앱이 계정의 자격 증명을 받을 때마다, 그리고 Worker가 등록될 때마다 Hub가 이메일로 알려 줍니다. 비밀번호를 바꿔도 Worker의 접근 권한은 유지되므로, 모르는 Worker는 [등록을 해제하세요](/docs/machines/workers/#remove-a-machine).

## 무차별 대입 공격 방어 {#protection-against-guessing}

- **요청 횟수 제한:** Hub는 잘못된 비밀번호, reCAPTCHA v3나 Turnstile이 거부한 캡차, 실패한 본인 확인, 이메일 주소 변경, 잘못 입력한 새 Worker 코드, 로그인하지 않은 요청의 횟수를 제한합니다. 일부 제한은 IP 주소별로 횟수를 셉니다. IPv6에서는 /64 네트워크 하나를 주소 하나로 셉니다. 리버스 프록시 뒤에서 실행한다면 `trusted_proxy_ranges`를 설정하세요. 설정하지 않으면 Hub에는 모든 사용자가 한 주소로 보이므로, 한 사람이 비밀번호를 여러 번 틀리는 것만으로 모든 사용자의 로그인이 차단될 수 있습니다.
- **사용자 이름과 이메일 주소:** 로그인이 거부될 때 걸리는 시간은 그 사용자 이름이 있든 없든 같습니다. Hub가 이메일을 보낼 수 있으면, 이미 계정이 있는 이메일 주소로 가입하려고 해도 새 주소일 때와 똑같이 응답하고, 그 주소의 소유자에게 이메일로 알립니다. 하지만 이미 사용 중인 사용자 이름으로 가입하려고 하면 사용 중이라고 알려 줍니다.
- **패스키:** 패스키로 로그인할 때는 사용자 이름을 묻지 않으므로, 외부인이 이 방법으로 어떤 계정에 패스키가 있는지 알아낼 수 없습니다. Hub는 알 수 없는 패스키, 삭제된 패스키, 삭제된 계정의 패스키를 모두 같은 메시지로 거부합니다. 거부한 이유는 Hub의 로그에 있습니다.
- **캡차:** 캡차는 로그인, 가입, 계정 복구를 보호합니다. 내장 캡차에는 HTTPS가 필요하므로 `public_url`을 HTTPS 주소로 설정하세요. 설정하지 않으면 Hub는 캡차 없이 로그인을 허용하고 로그에 경고를 남깁니다.

각 값과 정확한 규칙은 [설정 참조](/docs/self-hosting/configuration-reference/#rate-limits)에 있습니다.

## 관리자 점검 목록 {#checklist-for-administrators}

1. Hub를 HTTPS로 제공하고, `public_url`, `secure_cookies`, `trusted_proxy_ranges`를 설정하세요. [리버스 프록시](/docs/self-hosting/reverse-proxy/)를 참고하세요.
2. 다른 사람이 Hub에 접속할 수 있게 되기 전에 관리자 계정을 만드세요.
3. 데이터베이스와 `encryption.key`를 함께 백업하고, 사본은 암호화해 보관하세요. [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/)를 참고하세요.
4. 에이전트도 실행하는 운영체제 계정에는 `admin:` 권한이 있는 로그인 정보를 저장하지 마세요.
5. 등록 키와 Worker의 `credentials.json` 파일은 비밀번호처럼 다루세요.
6. 각 Worker는 `root`가 아니면서 비밀번호 없이 `sudo`를 사용할 수 없는 계정으로 실행하세요. [에이전트가 접근할 수 있는 범위](/docs/security/trust-model/#what-an-agent-can-reach)를 참고하세요.
7. 사용자에게 [변경된 Worker 키를 확인하는 방법](/docs/machines/workers/)을 알려 주세요.
8. 구성원이 떠나면 `leapmux admin user delete <user>`를 실행하세요. 이 명령은 그 사용자의 모든 자격 증명을 무효화하고, 모든 Worker의 등록을 해제하고, 워크스페이스를 삭제합니다.

## 관련 문서 {#related}

- [접근 권한 회수하기](/docs/security/end-access/): 각 접근 권한을 회수하는 방법과 도난당한 뒤에 할 일을 설명합니다.
- [계정과 연결된 앱](/docs/preferences/account/): 패스키, 복구, 앱 권한을 앱에서 다루는 방법을 설명합니다.
- [신뢰 모델](/docs/security/trust-model/): Hub가 볼 수 있는 것과 암호화가 보호하지 않는 것을 설명합니다.
- [실행 중인 Hub 관리하기](/docs/self-hosting/admin-cli/): 계정과 토큰을 관리하는 명령을 설명합니다.
