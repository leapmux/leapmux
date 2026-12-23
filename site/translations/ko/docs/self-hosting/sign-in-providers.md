---
title: "로그인 제공자"
description: "사용자가 GitHub, Google, Apple 또는 회사 계정(OpenID Connect)으로 LeapMux Hub에 로그인하게 하고, 클라이언트 시크릿을 최신 상태로 유지하는 방법입니다."
type: docs
weight: 9
source_blob: cb67998902dc594c17e8db3ac290a8987c4c4df2
---

이 페이지에서는 사용자가 LeapMux 비밀번호 없이 Hub에 로그인할 수 있도록 GitHub나 회사 계정 같은 제공자를 추가하는 방법을 설명합니다. Solo 모드에는 계정이 하나뿐이고 제공자가 없습니다.

## 시작하기 전에 {#before-you-start}

- Hub에 HTTPS 주소가 있고, `public_url` 설정에 그 주소가 들어 있어야 합니다. 제공자는 사용자를 이 주소로 돌려보냅니다. [리버스 프록시](/docs/self-hosting/reverse-proxy/)를 참고하세요.
- 자신이 관리자이고, `leapmux` 명령이 [관리자 권한으로 로그인](/docs/self-hosting/admin-cli/#sign-in)되어 있어야 합니다. `admin:settings` 권한이 필요합니다. 환경설정에는 제공자를 관리하는 페이지가 없습니다.
- 제공자에 애플리케이션을 등록할 수 있어야 합니다.

**계정을 만들 수 있는 사람을 정하세요.** 기본적으로 사용자에게는 이미 계정이 있어야 합니다. 제공자의 모든 사용자가 새 계정을 만들어도 된다면 가입을 허용하세요.

```bash
leapmux admin settings set signup_enabled true
```

가입이 닫혀 있으면, 인증된 이메일 주소가 같은 계정이 이미 있는 사용자만 제공자로 로그인할 수 있습니다. [계정과 이메일 주소](#accounts-and-email-addresses)를 참고하세요.

## 제공자 추가하기 {#add-a-provider}

제공자에는 LeapMux의 콜백 주소가 필요한데, 그 주소에는 LeapMux가 만드는 ID가 들어갑니다. 그래서 먼저 임시 콜백 주소로 애플리케이션을 만들고, 마지막에 주소를 고칩니다.

1. 제공자에 애플리케이션을 등록하세요. 웹 애플리케이션을 선택하세요. 양식에서 콜백 주소를 요구하면 우선 `https://hub.example.com/`을 입력하세요.
2. 제공자에서 클라이언트 ID와 클라이언트 시크릿(client secret)을 복사하세요.
3. 유형에 맞는 명령으로 Hub에 제공자를 추가하세요. 값은 실제 값으로 바꾸세요.

{{< tabs >}}
{{< tab name="GitHub" >}}
```bash
leapmux admin idp add --type github \
  --client-id <client-id> --client-secret <client-secret>
```
{{< /tab >}}
{{< tab name="Google" >}}
```bash
leapmux admin idp add --type google \
  --client-id <client-id> --client-secret <client-secret>
```
{{< /tab >}}
{{< tab name="Apple" >}}
```bash
leapmux admin idp add --type apple \
  --client-id <services-id> --client-secret <signed-jwt>
```
{{< /tab >}}
{{< tab name="회사 계정(OIDC)" >}}
```bash
leapmux admin idp add --type oidc --name "Example SSO" \
  --issuer-url https://login.example.com \
  --client-id <client-id> --client-secret <client-secret> \
  --trust-email=true
```
{{< /tab >}}
{{< /tabs >}}

4. 명령이 출력하는 ID를 복사하세요.
5. 제공자에서 콜백 주소를 다음 값으로 설정하세요. 자신의 호스트 이름과 ID를 넣으세요.

   ```text
   https://hub.example.com/auth/idp/<provider-id>/callback
   ```

6. 브라우저의 시크릿 창(개인정보 보호 창)에서 Hub의 로그인 페이지를 여세요. 제공자의 버튼이 표시됩니다. 버튼을 클릭하고 Hub에 계정이 있는 사용자로 로그인하세요. 가입이 열려 있다면 새 사용자로 로그인해도 됩니다.

제공자는 Hub를 다시 시작하지 않아도 즉시 작동합니다.

Google, Apple, OIDC의 경우 Hub가 먼저 `<issuer-url>/.well-known/openid-configuration`을 읽습니다. 따라서 Hub는 그 주소에 접근할 수 있어야 하며, 나중에도 마찬가지입니다.

### 네 가지 유형 {#the-four-types}

| `--type` | 대상 | 기본 이름 | 기본 범위(scope) | 이메일 주소 신뢰 |
| --- | --- | --- | --- | --- |
| `github` | GitHub | `GitHub` | `read:user user:email` | 예 |
| `google` | Google | `Google` | `openid profile email` | 예 |
| `apple` | Sign in with Apple | `Apple` | `openid name email` | 예 |
| `oidc` | Okta, Keycloak, Auth0 등 그 밖의 모든 OpenID Connect 제공자 | `--name`을 지정해야 합니다. | `openid profile email` | `--trust-email`을 지정해야 합니다. |

한 유형의 제공자를 여러 개 추가할 수 있습니다. 제공자마다 ID, 버튼, 콜백 주소가 따로 있습니다. `--scopes`를 지정한다면 이메일 주소용 범위를 빼지 마세요.

Hub는 인증된 이메일 주소가 없는 로그인을 거부합니다. 따라서 OpenID Connect 제공자는 값이 `true`인 `email_verified` 클레임을 보내야 하며, `--trust-email=false`인 경우에도 마찬가지입니다. 회사에서 운영하는 제공자가 모두 이 클레임을 보내는 것은 아니므로 먼저 확인하세요.

모든 플래그의 목록은 [`leapmux admin idp add`](/docs/reference/commands/admin/#leapmux-admin-idp-add)에 있습니다.

### Sign in with Apple {#sign-in-with-apple}

- **`oidc`가 아니라 `--type apple`을 사용하세요.** Apple은 응답을 폼(`response_mode=form_post`)으로 보내며, 기본적으로 이 방식을 요청하는 것은 이 유형뿐입니다. 폼이 필요한 다른 제공자에는 `--response-mode form_post`를 추가하세요.
- **HTTPS가 필요합니다.** 브라우저는 이런 응답에 필요한 쿠키를 HTTPS에서만 보냅니다.
- **클라이언트 시크릿은 만료됩니다.** Apple에서는 ES256으로 직접 서명해 만든 토큰(JWT)을 클라이언트 시크릿으로 사용하며, 이 토큰은 최대 6개월 동안 유효합니다. 만료되기 전에 [시크릿을 교체](#replace-a-client-secret)하세요.

## 계정과 이메일 주소 {#accounts-and-email-addresses}

`--trust-email`은 제공자가 보낸 이메일 주소를 LeapMux가 믿을지 결정합니다.

| | `--trust-email=true` | `--trust-email=false` |
| --- | --- | --- |
| 사용자에게 인증된 주소가 같은 계정이 있는 경우 | Hub가 제공자를 그 계정에 연결하고 사용자를 로그인시킵니다. | Hub가 계정을 연결하지 않습니다. |
| 새 사용자이고 가입이 열려 있는 경우 | 사용자가 사용자 이름을 정합니다. 새 계정의 주소는 인증된 것으로 간주합니다. | 사용자가 사용자 이름을 정합니다. Hub가 이메일을 보낼 수 있다면 사용자가 주소를 인증해야 합니다. |
| 새 사용자이고 가입이 닫혀 있는 경우 | Hub가 로그인을 거부합니다. | Hub가 로그인을 거부합니다. |

{{< callout type="warning" >}}
`--trust-email=true`는 자신의 회사에서 운영하는 제공자처럼 이메일 주소를 실제로 확인하는 제공자에만 사용하세요. 주소를 확인하지 않는 제공자나 누구나 조직을 만들 수 있는 제공자를 쓰면, 모르는 사람이 다른 사람의 주소를 입력해 그 계정에 들어갈 수 있습니다.
{{< /callout >}}

로그인한 사용자가 환경설정에서 제공자를 추가할 수는 없습니다. **Preferences → Account → Linked accounts**에서는 연결을 보고 제거하는 것만 할 수 있습니다.

## 제공자 관리하기 {#manage-providers}

```bash
leapmux admin idp list
leapmux admin idp disable <provider-id>
leapmux admin idp enable <provider-id>
```

비활성화된 제공자에는 버튼이 없으며, 아무도 그 제공자로 로그인할 수 없습니다. 연결은 그대로 남아 있으므로 `enable`을 실행하면 모두 원래대로 돌아옵니다.

### 클라이언트 시크릿 교체하기 {#replace-a-client-secret}

```bash
leapmux admin idp rotate-secret <provider-id> --client-secret <new-secret>
```

새 시크릿은 즉시 적용됩니다. ID, 콜백 주소, 모든 연결은 그대로 유지됩니다.

### 다른 값 변경하기 {#change-another-value}

시크릿을 변경하는 것과 제공자를 활성화하거나 비활성화하는 것만 할 수 있습니다. 이름, 범위, `--trust-email` 같은 다른 값을 바꾸려면 제공자를 제거하고 다시 추가하세요. 그러면 ID가 새로 생기므로 제공자 쪽의 콜백 주소도 변경하세요.

### 제공자 제거하기 {#remove-a-provider}

{{< callout type="warning" >}}
이 작업은 계정과 이 제공자 사이의 모든 연결을 삭제합니다. 같은 설정으로 제공자를 새로 추가해도 연결은 복원되지 않습니다.
{{< /callout >}}

```bash
leapmux admin idp remove <provider-id>
```

로그인할 다른 방법이 없는 사용자가 있으면 Hub가 제공자 제거를 거부합니다. 먼저 [`leapmux admin user reset-password`](/docs/self-hosting/admin-cli/#reset-a-password)로 그런 사용자 모두에게 비밀번호를 설정해 주세요. `--force`를 지정하면 그래도 제공자를 제거합니다. 이때 그런 사용자는 스스로 계정을 복구하거나 관리자가 비밀번호를 재설정할 때까지 로그인할 수 없습니다.

## 문제가 생기면 {#if-something-goes-wrong}

### 제공자가 리디렉션 주소에 대한 오류를 표시하는 경우 {#the-provider-shows-an-error-about-the-redirect-address}

제공자에 등록된 콜백 주소가 Hub가 보내는 주소와 다릅니다. 스킴, 호스트, 포트, ID를 비교하세요. ID는 `leapmux admin idp list`로 볼 수 있습니다.

주소가 `http://localhost`로 시작하면 Hub가 자신의 공개 주소를 모르는 것입니다. `public_url`을 설정한 다음 다시 시도하세요.

```bash
leapmux admin settings set public_url https://hub.example.com
```

### `add`가 "issuer validation failed"를 표시하는 경우 {#add-says-issuer-validation-failed}

Hub가 제공자의 구성 정보를 읽을 수 없습니다. `--issuer-url`을 확인하고, Hub에서 다음 주소에 접근할 수 있는지 확인하세요.

```bash
curl https://login.example.com/.well-known/openid-configuration
```

Google과 Apple에는 `--issuer-url`을 지정하지 마세요.

### 페이지에 "sign-up is disabled; no existing account linked to this identity"가 표시되는 경우 {#the-page-says-sign-up-is-disabled-no-existing-account-linked-to-this-identity}

이 사용자의 인증된 이메일 주소를 쓰는 계정이 없고, 가입이 허용되어 있지 않습니다. 다음 방법 중 하나를 쓰세요. 마지막 두 방법을 쓰려면 제공자에 `--trust-email=true`가 설정되어 있어야 하며, 그러면 다음에 로그인할 때 Hub가 계정을 연결합니다.

- **모든 새 사용자:** `leapmux admin settings set signup_enabled true`로 가입을 허용하세요.
- **새 사용자 한 명:** `leapmux admin user create <username> --email <address> --email-verified`로 계정을 만드세요.
- **이메일 주소가 없는 계정:** `leapmux recover create-admin`으로 만든 첫 관리자 등이 여기에 해당합니다. `leapmux admin user update <user> --email <address> --email-verified true`로 주소를 추가하세요.

### 페이지에 제공자가 이메일 주소를 반환하지 않았다고 표시되는 경우 {#the-page-says-that-the-provider-did-not-return-an-email-address}

이메일 주소를 요청하는 범위(scope)가 빠져 있거나, 제공자가 이 사용자의 인증된 주소를 알려 주지 않습니다. GitHub에는 `user:email`을, 다른 유형에는 `openid email`을 유지하세요. OpenID Connect 제공자는 값이 `true`인 `email_verified` 클레임도 보내야 합니다.

### 몇 달 뒤부터 Sign in with Apple이 작동하지 않는 경우 {#sign-in-with-apple-stopped-after-some-months}

클라이언트 시크릿이 만료되었습니다. 새 토큰에 서명하고 [시크릿을 교체](#replace-a-client-secret)하세요.

### 암호화 키를 변경한 뒤 제공자를 통한 모든 로그인이 실패하는 경우 {#every-sign-in-with-a-provider-fails-after-a-change-of-the-encryption-key}

실행 중인 Hub가 새 키를 모릅니다. Hub를 다시 시작하세요. 올바른 순서는 [암호화 키 교체하기](/docs/security/encryption-and-data/#rotate-the-encryption-key)에 있습니다.

## 관련 문서 {#related}

- [계정과 연결된 앱](/docs/preferences/account/)에서 사용자 관점의 로그인을 설명합니다.
- [실행 중인 Hub 관리하기](/docs/self-hosting/admin-cli/)에 계정과 설정을 관리하는 명령이 있습니다.
- [앱 권한 부여](/docs/self-hosting/app-authorization/)에서는 반대 방향, 즉 Hub의 계정을 사용하는 프로그램을 다룹니다.
