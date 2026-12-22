---
title: "실행 중인 Hub 관리하기"
description: "leapmux admin으로 LeapMux Hub를 관리하는 방법입니다. 설정 변경, 계정 생성, 비밀번호 재설정, 접근 권한 회수, 스크립트용 토큰 발급을 다룹니다."
type: docs
weight: 11
source_blob: 3ed0e788b9a1e3a7cdcc1988ed019591c998b275
---

이 페이지에서는 관리자가 자주 하는 작업을 설명합니다. 모든 작업에 `leapmux admin`을 사용합니다. 이 명령은 어느 컴퓨터에서든 실행 중인 Hub를 대상으로 작동합니다.

앱에서는 이 작업 중 일부만 할 수 있습니다. **Preferences → Administration**에서 Hub의 설정과 [Hub 전체 앱](/docs/self-hosting/app-authorization/)을 변경합니다. 계정, 세션, 다른 사람의 Worker, 토큰, 로그인 제공자를 관리하려면 이 페이지의 명령이 필요합니다.

Hub가 시작되지 않거나 로그인할 수 있는 관리자가 없으면 [접근 권한 복구하기](/docs/self-hosting/recover/)를 참고하세요. 새 Hub의 첫 관리자를 만드는 방법은 [첫 관리자 만들기](/docs/self-hosting/recover/#create-the-first-administrator)에 나와 있습니다.

## 로그인하기 {#sign-in}

LeapMux를 Solo 모드로 실행하는 컴퓨터에서는 이 섹션을 건너뛰세요. 그 컴퓨터에서는 로그인하지 않아도 이 명령들을 쓸 수 있습니다.

{{< callout type="warning" >}}
새로 로그인하면 같은 Hub에 대해 저장된 로그인 정보가 권한까지 함께 바뀝니다. `admin:` 권한만으로 로그인하면 다른 `leapmux` 명령이 작동하지 않게 됩니다. 따라서 아래와 같이 관리자 로그인 정보를 별도 폴더에 보관하세요.
{{< /callout >}}

1. LeapMux 밖의 셸에서, 설정과 로그인 정보를 따로 쓰는 두 번째 명령을 만드세요. 계속 쓰려면 이 줄을 셸의 시작 파일에 추가하세요.

   ```bash
   alias leapmux-admin='LEAPMUX_CONTROL_CONFIG_DIR=~/.leapmux-admin leapmux'
   ```

2. 필요한 권한으로 로그인하세요. 웹 브라우저가 열리면 그곳에서 확인합니다.

   ```bash
   leapmux-admin auth login --hub https://hub.example.com \
     --scope "admin:read admin:settings admin:users admin:workers admin:apps"
   ```

3. 결과를 확인하세요.

   ```bash
   leapmux-admin admin user list
   ```

   관리 작업에는 [권한 상승](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)이 필요하므로, 처음 실행하는 관리 명령은 브라우저를 다시 엽니다. 그곳에서 **Verify**를 클릭하세요. 그러면 명령이 계정 목록을 출력합니다.

웹 브라우저가 없는 컴퓨터에서는 2단계의 명령에 `--device-code`를 추가하세요. 그러면 다른 기기의 브라우저에서 쓸 주소와 코드가 출력됩니다.

이 페이지의 나머지 부분에서는 `leapmux admin`이라고 씁니다. 두 번째 명령을 만들었다면 `leapmux-admin admin`을 사용하세요.

에이전트가 실수로 Hub를 관리하지 않도록, `leapmux admin`은 LeapMux 안의 탭에서는 실행을 거부합니다. 에이전트를 실행하는 계정에는 관리자 로그인 정보를 저장하지 마세요. 에이전트가 그 계정의 파일을 읽을 수 있기 때문입니다.

## 설정 변경하기 {#change-a-setting}

```bash
leapmux admin settings list
leapmux admin settings get smtp
leapmux admin settings set signup_enabled true
```

필드가 여러 개인 설정에는 JSON을 전달합니다. `set`은 입력한 필드만 변경합니다.

```bash
leapmux admin settings set smtp '{"host": "smtp.example.com", "from_address": "leapmux@example.com"}'
```

시크릿은 `set-secret`으로 전달하세요. Hub가 값을 암호화하며, 어떤 명령도 그 값을 다시 보여 주지 않습니다.

```bash
leapmux admin settings set-secret smtp '{"password": "<password>"}'
```

`leapmux admin settings reset <key>`는 기본값을 복원합니다. 각 명령의 응답에는 변경 사항이 즉시 적용되는지(`hot`), 다시 시작한 뒤에 적용되는지(`restart`)가 표시됩니다. 모든 키의 목록은 [설정 참조](/docs/self-hosting/configuration-reference/)에 있습니다.

## 계정 만들기 {#create-an-account}

```bash
leapmux admin user create alice --email alice@example.com
```

이 명령은 비밀번호를 묻습니다. 사용자에게 이 비밀번호를 알려 주고, **Preferences → Account**에서 변경하도록 요청하세요.

- Hub가 이메일을 보내는 경우, 주소가 정확하다는 것을 알고 있으면 `--email-verified`를 추가하세요. 그렇지 않으면 사용자가 처음 로그인할 때 주소를 확인해야 합니다.
- 관리자를 추가로 만들려면 `--admin`을 추가하세요.

사용자는 이 비밀번호 대신 GitHub 같은 [제공자](/docs/self-hosting/sign-in-providers/)로도 로그인할 수 있습니다.

## 계정 변경하기 {#change-an-account}

```bash
leapmux admin user get alice
leapmux admin user update alice --display-name "Alice Kim"
leapmux admin user grant-admin alice
leapmux admin user revoke-admin alice
```

Hub에는 항상 관리자가 한 명 이상 남습니다. 마지막 관리자를 없애려고 하면 Hub가 거부합니다. 자신의 관리자 권한을 없애려면 `--force`를 추가하세요.

## 비밀번호 재설정하기 {#reset-a-password}

{{< callout type="warning" >}}
이 작업은 해당 사용자의 모든 세션을 종료하고, 모든 앱 자격 증명을 무효화하고, 모든 패스키를 삭제합니다. 자신의 비밀번호를 재설정하면 자신도 로그아웃됩니다.
{{< /callout >}}

```bash
leapmux admin user reset-password alice
```

이 명령은 새 비밀번호를 묻습니다. 사용자의 Worker는 자체 자격 증명이 있으므로 연결된 상태로 유지됩니다.

## 접근 권한 회수하기 {#end-access}

| 작업 | 명령 |
| --- | --- |
| 세션 하나 종료 | `leapmux admin session revoke <session>` |
| 한 사용자의 모든 세션 종료와 모든 앱 자격 증명 무효화 | `leapmux admin session revoke-user alice` |
| 앱 자격 증명 또는 서비스 토큰 하나 무효화 | `leapmux admin api-token revoke <token>` |
| 한 Worker에 있는 탭들의 자격 증명인 위임 토큰 무효화 | `leapmux admin delegation-token revoke <token>` |
| Worker 제거 | `leapmux admin worker deregister <worker>` |
| 사용하지 않은 등록 키 무효화 | `leapmux admin worker reg-key revoke <key>` |
| 계정 삭제 | `leapmux admin user delete alice` |

ID는 같은 그룹의 `list` 명령으로 찾을 수 있습니다. 예를 들면 `leapmux admin session list --user alice`입니다.

`user delete`는 해당 사용자의 workspace도 삭제하고, 그 사용자의 모든 Worker를 Hub에서 제거합니다. 그 컴퓨터들에 있는 파일은 그대로 남습니다. 관리자를 삭제하려면 `--force`를 추가하세요.

도난을 당했다면 [기기를 도난당한 경우](/docs/security/end-access/#a-device-was-stolen)의 절차를 따르세요.

## 스크립트용 토큰 발급하기 {#issue-a-token-for-a-script}

CI 작업 같은 스크립트는 브라우저로 로그인할 수 없습니다. 그래서 관리자가 `leapmux admin api-token issue`로 스크립트용 토큰을 발급합니다.

명령은 "CI에서 에이전트 실행하기"의 [토큰 만들기](/docs/guides/run-in-ci/#1-create-a-token)에 있습니다. 계정, 이름, 권한을 바꾸면 모든 스크립트에 쓸 수 있습니다. 이 명령들은 별도의 로그인을 사용합니다. `leapmux-admin`에는 `admin:` 권한만 있고, 로그인에 허용된 권한을 넘는 토큰은 그 로그인으로 발급할 수 없기 때문입니다.

다음 규칙이 적용됩니다.

- **계정:** 토큰은 자기 계정의 Worker와 workspace에만 접근할 수 있습니다. `ci-bot` 같은 새 계정에는 Worker가 없으므로, 그 토큰으로는 아무것에도 접근할 수 없습니다. 먼저 그 계정으로 Worker를 등록하세요.
- **수명:** 항상 `--ttl`로 수명을 초 단위로 지정하세요. 토큰은 스스로 갱신되지 않습니다. 계정의 비밀번호를 새로 설정하면 토큰도 무효화됩니다. `--ttl`을 생략하면 토큰은 발급한 사람의 로그인이 앞으로 유지될 수 있는 기간만큼 유효하며, 그 기간은 최대 {{< duration absolute-cap >}}입니다. Solo 모드에서만 예외적으로, `--ttl` 없이 발급한 토큰이 {{< duration access-token >}} 동안 유효하며, [OAuth API](/docs/reference/oauth-api/#refresh-a-token)에 쓰는 리프레시 토큰이 함께 발급됩니다.
- **권한:** 스크립트에 필요한 권한만 허용하세요. 각 권한은 [앱 인증과 권한](/docs/self-hosting/app-authorization/)에서 설명합니다. `--scope`를 생략하면 토큰은 `admin:` 권한과 `worker:setup`을 제외한 모든 권한을 받습니다.
- **사용:** 스크립트는 `leapmux auth login --hub <url> --with-token`으로 로그인합니다. 이 명령은 표준 입력에서 토큰을 읽습니다.
- **무효화:** 스크립트에서 `leapmux auth logout`을 실행하면 안 됩니다. Hub에서 토큰이 무효화되기 때문입니다.
- **관리:** 스크립트에서 `leapmux admin` 명령을 쓰는 계획은 세우지 마세요. 이 명령들에는 권한 상승이 필요하며, 사람이 브라우저에서 이를 확인해야 합니다. 그중 [여섯 개](/docs/security/authentication/#elevation-on-the-command-line)는 어떤 서비스 토큰으로 실행해도 Hub가 거부합니다.

Hub가 이메일을 보낼 수 있으면, 새 토큰이 발급될 때마다 계정 소유자에게 메시지를 보냅니다.

## Worker와 네트워크 확인하기 {#look-at-workers-and-the-network}

```bash
leapmux admin worker list
leapmux admin network status
```

- `worker list`는 모든 사용자의 Worker를 보여 줍니다. 상태 `active`는 Worker가 등록되어 있다는 뜻입니다. `ONLINE` 열은 지금 연결되어 있는지를, `LAST SEEN` 열은 마지막으로 연결된 시각을 보여 줍니다.
- `network status`는 Hub의 각 수신 주소와 그 주소가 설정된 곳을 보여 주고, Hub가 주소를 열지 못했다면 오류도 보여 줍니다.

## 캡차와 요청 횟수 제한 변경하기 {#change-the-captcha-and-the-rate-limits}

```bash
leapmux admin captcha get
leapmux admin captcha set --provider turnstile --site-key <site-key> --secret <secret>
leapmux admin captcha disable
```

`--provider`에는 `altcha`(기본값), `recaptcha_v3`, `turnstile`을 쓸 수 있습니다. 제공자를 바꾸면 캡차도 켜집니다. `--provider`를 생략하면 `set`은 현재 제공자의 설정값만 변경하고, 캡차를 켜지는 않습니다.

```bash
leapmux admin rate-limit list
leapmux admin rate-limit set login_anonymous --max-attempts 5 --window 900
```

`set`은 꺼 둔 제한을 켜지 않습니다. 제한을 켜려면 `leapmux admin rate-limit enable <operation>`을 사용하세요. 각 제한이 무엇을 세는지는 [설정 참조](/docs/self-hosting/configuration-reference/)에 나와 있습니다.

## ID를 쓰는 방법 {#how-to-write-an-id}

- **사용자:** 사용자 이름, ID, 또는 ID의 앞부분 4자 이상. `username:<name>`이나 `id:<id>`로 쓰면 그중 하나로만 해석합니다.
- **앱, 로그인 제공자, API 토큰:** ID, ID의 앞부분 4자 이상, 또는 이름.
- **Worker, 세션, 등록 키, 위임 토큰:** ID 또는 ID의 앞부분 4자 이상. 여기에는 이름을 쓸 수 없습니다.

## 관련 문서 {#related}

- [`leapmux admin`](/docs/reference/commands/admin/)에서 모든 명령과 플래그를 확인할 수 있습니다.
- [접근 권한 복구하기](/docs/self-hosting/recover/)의 명령은 Hub가 실행 중이 아니어도 작동합니다.
- [로그인과 권한 상승](/docs/security/authentication/)에서 명령이 브라우저를 여는 이유를 설명합니다.
- [Worker 관리하기](/docs/self-hosting/managing-workers/)에서 스크립트로 Worker를 등록하는 방법과 제거하는 방법을 설명합니다.
