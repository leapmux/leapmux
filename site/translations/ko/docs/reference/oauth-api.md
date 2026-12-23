---
title: "OAuth API"
description: "LeapMux Hub가 받는 모든 OAuth 2.1 요청을 설명합니다. PKCE를 사용하는 인가 코드, 기기 인가, 토큰 갱신, 무효화, step-up, 모든 오류 코드를 다룹니다."
type: docs
weight: 4
llms_full: false
source_blob: 1d660e99497ecfb46e9727913a21f2fab4630803
---

이 페이지에서는 프로그램이 LeapMux Hub의 계정에 대한 접근 권한을 받고, 갱신하고, 해지하는 방법을 규정합니다. 첫 앱을 만들려면 [LeapMux를 활용한 앱 만들기](/docs/guides/build-an-app/)부터 읽으세요. 관리자를 위한 앱 규칙은 [앱 권한 부여](/docs/self-hosting/app-authorization/)에 있습니다.

Hub는 OAuth 2.1 인가 서버(authorization server)입니다. PKCE(RFC 7636), 네이티브 앱(RFC 8252), 기기 인가(RFC 8628), 토큰 무효화(RFC 7009), 동적 등록(RFC 7591), 그리고 RFC 8414와 RFC 9728의 메타데이터 문서를 구현합니다.

예제에서는 Hub `https://hub.example.com`을 사용합니다.

## 흐름 선택하기 {#choose-a-flow}

| 하려는 일 | 흐름 |
| --- | --- |
| 프로그램이 같은 컴퓨터에서 브라우저를 열 수 있거나 웹 서버에서 실행될 때 접근 권한 받기 | [PKCE를 사용하는 인가 코드(authorization code)](#authorization-code-with-pkce) |
| 서버나 컨테이너처럼 브라우저가 없는 컴퓨터에서 접근 권한 받기 | [기기 인가(device authorization)](#device-authorization) |
| 이미 있는 자격 증명으로 민감한 작업 수행하기 | [Step-up](#step-up) |

```mermaid
sequenceDiagram
  autonumber
  participant App as 내 앱
  participant Browser as 사용자의 브라우저
  participant Hub as LeapMux Hub

  rect rgba(59, 130, 246, 0.08)
    note over App,Hub: PKCE를 사용하는 인가 코드
    App->>Browser: code challenge와 함께 /oauth/authorize 열기
    Browser->>Hub: 사용자가 로그인하고 앱을 허용
    Hub-->>Browser: 코드와 함께 앱으로 리디렉션
    Browser-->>App: code, state
    App->>Hub: 코드와 verifier로 POST /oauth/token
    Hub-->>App: access_token, refresh_token
  end

  rect rgba(16, 185, 129, 0.08)
    note over App,Hub: 기기 인가
    App->>Hub: POST /oauth/device-authorization
    Hub-->>App: device_code, user_code, verification_uri
    Browser->>Hub: 사용자가 코드를 입력하고 앱을 허용
    loop 5초마다
      App->>Hub: 기기 코드로 POST /oauth/token
      Hub-->>App: authorization_pending, 그다음 토큰
    end
  end
```

## 엔드포인트 {#endpoints}

| 엔드포인트 | 본문 | 호출하는 쪽 |
| --- | --- | --- |
| `GET /.well-known/oauth-authorization-server` | | 누구나 |
| `GET /.well-known/oauth-protected-resource` | | 누구나 |
| `POST /oauth/register` | JSON, 최대 16 KiB | Hub가 허용하면 누구나 |
| `GET /oauth/authorize` | | 사용자의 브라우저 |
| `POST /oauth/consent` | 폼 | Hub의 동의 페이지 |
| `POST /oauth/device-authorization` | 폼 | 앱 |
| `GET` 및 `POST /oauth/device` | 폼 | 사용자의 브라우저 |
| `POST /oauth/token` | 폼 | 앱 |
| `POST /oauth/step-up` | 폼(선택 사항) | 앱, 액세스 토큰 사용 |
| `GET /oauth/credential` | | 앱, 액세스 토큰 사용 |
| `POST /oauth/revoke` | 폼 | 앱 |
| `GET /oauth/apps/<client-id>/icon` | | 동의 페이지, 확인된(verified) 앱의 경우 |

"폼"은 `application/x-www-form-urlencoded`를 뜻합니다.

**Hub는 CORS 헤더를 보내지 않습니다.** 출처(origin)가 다른 페이지의 JavaScript는 이 엔드포인트와 API를 호출할 수 없습니다. 웹 앱이라면 Confidential 앱을 등록하고, 자체 서버에서 Hub를 호출하세요.

Hub 앞에 있는 프록시는 `/oauth/`와 `/.well-known/`을 통과시켜야 합니다.

## 서버 정보 조회(discovery) {#discovery}

먼저 `/.well-known/oauth-authorization-server`를 읽고, 각 엔드포인트의 주소를 여기에서 가져오세요.

- `code_challenge_methods_supported`는 항상 `["S256"]`입니다.
- `response_types_supported`는 항상 `["code"]`입니다.
- `authorization_response_iss_parameter_supported`는 `false`입니다. 리디렉션으로 돌아오는 응답에는 `iss` 매개변수(RFC 9207)가 없습니다.
- `registration_endpoint`는 Hub가 [동적 등록](#dynamic-registration)을 허용할 때만 있습니다.

Hub가 자신의 주소를 모르면 `503`으로 응답합니다. 이때는 관리자가 `public_url`을 설정해야 합니다.

## 앱 등록 {#app-registration}

모든 요청에는 `client_id`가 필요합니다. 이 값은 [앱을 등록할 때](/docs/preferences/account/#register-your-own-app) 받습니다.

| 유형 | 시크릿 | 용도 |
| --- | --- | --- |
| Public(`none`) | 없습니다. PKCE가 앱을 보호합니다. | 명령이나 데스크톱 앱처럼 사람들이 설치하는 프로그램 |
| Confidential(`client_secret_basic` 또는 `client_secret_post`) | 등록할 때 Hub가 한 번만 보여 줍니다. | 직접 운영하는 서버 |

Confidential 앱은 `/oauth/token`, `/oauth/device-authorization`, `/oauth/revoke`를 호출할 때마다 자신을 인증합니다. 시크릿은 HTTP Basic으로 보내거나, 폼에 `client_secret`으로 넣어 보냅니다. Public 앱은 시크릿을 보내면 안 됩니다. 보내면 Hub가 거부합니다.

### 리디렉션 주소 {#redirect-addresses}

Hub는 등록할 때 다음 규칙을 검사합니다.

- 주소는 최대 16개이며, 중복될 수 없습니다.
- 각 주소는 절대 주소이며, `#`, `*`, 줄 바꿈을 포함할 수 없습니다.
- 모든 호스트에 `https://`를 사용해야 합니다. 단, 사용자의 컴퓨터는 예외이며, 여기에는 `http://127.0.0.1`과 `http://localhost`도 쓸 수 있습니다. `http://[::1]` 같은 IPv6 주소는 쓸 수 없습니다.
- 앱은 `com.example.app:/callback`처럼 자체 스킴도 사용할 수 있습니다. 이 스킴에는 점이 있어야 하고, 주소에는 호스트가 없어야 합니다.

인가할 때 주소는 등록된 주소와 같아야 합니다. 예외가 하나 있습니다(RFC 8252). `127.0.0.1`과 `localhost`에서는 포트가 무엇이든 일치하는 것으로 봅니다. 따라서 `http://127.0.0.1/callback`을 등록하고, 비어 있는 포트를 사용하세요.

### 동적 등록 {#dynamic-registration}

`POST /oauth/register`는 관리자 없이 앱을 만듭니다. 기본적으로 꺼져 있으며, 이때 Hub는 `403` `access_denied`로 응답합니다. 이 엔드포인트로 만든 앱은 모든 사용자에게 보이고, 미확인(unverified) 상태입니다. 이 앱은 `admin:` 권한을 요청할 수 없으며, 관리자가 허용하기 전에는 step-up(추가 본인 확인)을 사용할 수 없습니다.

| 요청의 필드 | 필수 여부 | 값 |
| --- | --- | --- |
| `client_name` | 예 | 동의 페이지에 표시되는 이름으로, 최대 128바이트입니다. |
| `scope` | 예 | 앱이 요청할 수 있는 권한입니다. 공백으로 구분합니다. |
| `redirect_uris` | `authorization_code`를 사용하는 경우 | [리디렉션 주소](#redirect-addresses)를 참고하세요. |
| `grant_types` | 아니요 | 기본값은 `["authorization_code", "refresh_token"]`입니다. 세 번째로 쓸 수 있는 값은 `urn:ietf:params:oauth:grant-type:device_code`입니다. |
| `token_endpoint_auth_method` | 아니요 | `none`(기본값), `client_secret_basic`, `client_secret_post` 중 하나입니다. |
| `client_uri` | 아니요 | 앱의 홈페이지 주소로, 최대 512바이트입니다. |

응답은 `201`입니다. 응답에는 받아들인 값이 다시 나오고, `client_id`와 `client_id_issued_at`(초 단위 Unix 시간)이 추가됩니다. Confidential 앱이면 `client_secret`도 추가됩니다. 응답의 `scope`에는 다른 권한에 포함된 권한도 나옵니다.

## PKCE를 사용하는 인가 코드(authorization code) {#authorization-code-with-pkce}

1. `A-Z a-z 0-9 - . _ ~`에 있는 문자로 43~128자의 임의의 `code_verifier`를 만들고, 임의의 `state`를 만드세요.
2. 사용자의 브라우저에서 다음 주소를 여세요.

   ```text
   https://hub.example.com/oauth/authorize
     ?client_id=<client-id>
     &response_type=code
     &redirect_uri=<registered address>
     &state=<state>
     &code_challenge=<BASE64URL(SHA256(code_verifier))>
     &code_challenge_method=S256
     &scope=<permissions, separated by spaces>
     &installation_name=<name of this computer>
   ```

3. 사용자가 로그인하고, Hub가 요청하면 본인임을 증명하고, 앱을 허용하거나 거부합니다. 그러면 브라우저가 앱의 리디렉션 주소를 엽니다.

   ```text
   <redirect_uri>?code=<code>&state=<state>
   <redirect_uri>?error=access_denied&error_description=...&state=<state>
   ```

4. `state`가 자신이 만든 값과 같은지 확인하세요.
5. {{< duration authorization-code-ttl >}} 안에 코드를 토큰으로 교환하세요.

   ```text
   POST /oauth/token

   grant_type=authorization_code
   client_id=<client-id>
   code=<code>
   code_verifier=<code_verifier>
   redirect_uri=<the same address as in step 2>
   ```

   응답은 [토큰 응답](#the-token-response)입니다.

매개변수에는 다음 규칙이 적용됩니다.

- `state`, `code_challenge`, `code_challenge_method=S256`은 필수입니다.
- `scope`는 선택 사항입니다. 생략하면 앱은 `admin:` 권한과 `worker:setup`을 제외하고 앱 등록에 있는 모든 권한을 요청합니다. 제외된 권한은 이름을 직접 지정해 요청하세요.
- `installation_name`은 선택 사항이며, 최대 128바이트입니다. 사용자는 이 이름을 **Preferences → Apps**에서 볼 수 있습니다.

`client_id`나 `redirect_uri`가 유효하지 않으면 Hub는 리디렉션하지 않고 오류 페이지를 보여 줍니다.

**코드는 한 번만 사용할 수 있습니다.** 누군가 이미 사용한 코드를 올바른 verifier와 함께 다시 보내면, Hub는 `invalid_grant`로 응답하고 첫 번째 교환에서 발급한 자격 증명도 무효화합니다. 따라서 이 요청을 반복하지 마세요. 응답을 받지 못했다면 1단계부터 다시 시작하세요.

## 기기 인가(device authorization) {#device-authorization}

이 흐름은 Hub 전체 앱에서만 작동합니다. 개인용 앱에는 Hub가 `400` `invalid_client`로 응답합니다. 앱에는 `urn:ietf:params:oauth:grant-type:device_code` 권한 부여 유형(grant type)이 있어야 합니다.

1. 흐름을 시작하세요.

   ```text
   POST /oauth/device-authorization

   client_id=<client-id>
   scope=<permissions, optional>
   installation_name=<name of this computer, optional>
   ```

   | 응답의 필드 | 값 |
   | --- | --- |
   | `device_code` | 다음 요청에 사용할 시크릿입니다. 화면에 표시하지 마세요. |
   | `user_code` | `ABC-DEF`처럼 사용자가 입력할 코드입니다. |
   | `verification_uri` | 사용자가 코드를 입력하는 페이지입니다. |
   | `verification_uri_complete` | 코드가 이미 입력된 같은 페이지입니다. |
   | `expires_in` | `600`초입니다. |
   | `interval` | `5`초입니다. |

2. 사용자에게 `verification_uri`와 `user_code`를 보여 주세요.
3. `interval`초마다 토큰을 요청하세요.

   ```text
   POST /oauth/token

   grant_type=urn:ietf:params:oauth:grant-type:device_code
   client_id=<client-id>
   device_code=<device_code>
   ```

앱이 토큰을 받을 때까지 Hub는 `400`과 다음 코드 중 하나로 응답합니다.

| `error` | 조치 |
| --- | --- |
| `authorization_pending` | 계속하세요. |
| `slow_down` | 요청 간격을 5초 늘리고 계속하세요. |
| `access_denied` | 중단하세요. 사용자가 거부했습니다. |
| `expired_token` | 중단하세요. {{< duration device-code-ttl >}} 안에 아무도 응답하지 않았습니다. |
| `invalid_grant` | 중단하고 처음부터 다시 시작하세요. 코드가 이미 사용되었거나, Hub가 모르는 코드입니다. Hub를 다시 시작해도 진행 중인 요청이 모두 취소됩니다. |

## 토큰 응답 {#the-token-response}

```json
{
  "access_token": "lmx_a...",
  "token_type": "Bearer",
  "refresh_token": "lmx_a...",
  "expires_in": 3600,
  "refresh_expires_in": 7776000,
  "scope": "workspace:read worker:read",
  "token_id": "...",
  "user_id": "...",
  "username": "alice"
}
```

- `expires_in`과 `refresh_expires_in`은 초 단위입니다.
- `scope`는 자격 증명으로 지금 할 수 있는 일을 나타냅니다. 사용자가 허용한 권한 중 앱 등록의 범위 안에 있는 권한입니다. 관리자는 언제든지 앱 등록의 범위를 줄일 수 있습니다.

액세스 토큰은 `Authorization: Bearer <access_token>` 헤더로 보내세요. Hub는 주소나 폼에 넣은 액세스 토큰을 받지 않습니다.

## 토큰 갱신하기 {#refresh-a-token}

```text
POST /oauth/token

grant_type=refresh_token
client_id=<client-id>
refresh_token=<refresh_token>
scope=<optional, to give up permissions>
```

응답의 필드는 토큰 응답과 같지만, `user_id`와 `username`은 없습니다. 이 두 값은 첫 응답에서 받은 것을 보관하세요.

- **갱신할 때마다 새 리프레시 토큰을 받습니다.** 새 액세스 토큰을 사용하기 전에 새 리프레시 토큰을 저장하세요. 이전 리프레시 토큰은 무효가 됩니다.
- **응답을 받지 못한 요청은 반복할 수 있습니다.** 60초 안에는 이전 리프레시 토큰을 다시 보내도 같은 새 토큰을 받습니다.
- **60초가 지나면 이전 리프레시 토큰의 사용은 도난으로 간주됩니다.** 이때 Hub는 자격 증명을 무효화합니다. 따라서 리프레시 토큰 하나를 컴퓨터 두 대에서 절대 사용하지 마세요.
- **`scope`로는 권한을 줄일 수만 있습니다.** 권한이 더 필요하면 인가를 새로 시작하세요.
- **자격 증명에는 만료 기한이 있습니다.** {{< duration refresh-token >}} 동안 갱신하지 않으면 만료되며, 갱신하더라도 사용자가 허용한 지 {{< duration absolute-cap >}}이 지나면 만료됩니다. 그 뒤에는 Hub가 `invalid_grant`로 응답합니다.

## 자격 증명 정보 확인하기 {#describe-a-credential}

앱은 액세스 토큰으로 `GET /oauth/credential`을 호출해 자신의 자격 증명이 무엇인지 확인합니다. 이 호출에는 권한이 필요하지 않습니다.

| 필드 | 값 |
| --- | --- |
| `token_id`, `client_id` | 자격 증명과, 그 자격 증명을 보유한 앱입니다. |
| `user_id` | 계정입니다. |
| `username` | `account:read` 권한이 있을 때만 포함됩니다. |
| `scope` | 권한입니다. |
| `expires_in` | 액세스 토큰이 만료될 때까지 남은 시간(초)입니다. |

## 자격 증명 무효화하기 {#revoke-a-credential}

```text
POST /oauth/revoke

token=<access or refresh token>
client_id=<client-id>
```

Hub가 자격 증명을 무효화하므로, 액세스 토큰과 리프레시 토큰이 모두 작동하지 않게 됩니다. 응답은 본문이 없는 `200`입니다. Hub가 모르는 토큰에도 `200`으로 응답하므로, 아무도 이 응답으로 토큰이 유효한지 시험해 볼 수 없습니다.

다음 경우에는 요청을 거부합니다.

- `400` `invalid_request`: `token`이 없거나, Public 앱인데 `client_id`가 없습니다.
- `400` `invalid_grant`: 토큰이 다른 Public 앱의 것입니다.
- `401` `invalid_client`: 시크릿이 틀렸거나 없습니다. 또는 토큰이 다른 Confidential 앱의 것입니다.

## Step-up {#step-up}

민감한 작업에는 [권한 상승](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)이 필요합니다. 즉, 사용자가 브라우저에서 본인임을 다시 증명해야 합니다. 권한 상승이 없으면 API는 상태 `400`, 코드 `failed_precondition`, 헤더 `Leapmux-Elevation-Required: 1`로 응답합니다. [앱 등록에서 step-up이 허용되어 있으면](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation) 앱이 권한 상승을 요청할 수 있습니다. 앱은 새 토큰을 받지 않습니다. 기존 자격 증명이 {{< duration elevation-window >}} 동안 민감한 작업을 할 수 있게 됩니다. 민감한 작업을 할 때마다 이 시간이 연장되며, 모두 합해 최대 {{< duration elevation-cap >}}입니다.

계정 만들기 같은 [여섯 가지 관리자 작업](/docs/security/authentication/#elevation-on-the-command-line)은 step-up을 해도 앱에서 할 수 없습니다. 이때 응답에는 위의 헤더가 없습니다.

방법은 앱이 자격 증명을 받은 방식에 따라 다릅니다.

**기기 코드로 받았거나 관리자에게 받은 경우:**

1. `Authorization` 헤더에 액세스 토큰을 넣어 `POST /oauth/step-up`을 보내세요. 응답의 필드는 [기기 인가](#device-authorization)와 같습니다.
2. 사용자에게 페이지와 코드를 보여 주세요.
3. 응답이 `{"elevated": true}`가 될 때까지 기기 코드로 `/oauth/token`에 요청하세요.
4. 작업을 다시 시도하세요.

**인가 코드로 받은 경우:**

1. [PKCE를 사용하는 인가 코드(authorization code)](#authorization-code-with-pkce)에서처럼 `/oauth/authorize`를 여세요. 단, `scope`는 빼고 `step_up=token:<token_id>`를 넣으세요.
2. `/oauth/token`에서 코드를 교환하세요. 이때 자격 증명의 액세스 토큰도 `Authorization` 헤더에 넣어 보내세요. Confidential 앱은 여기에서 시크릿을 폼에 넣어 보냅니다.
3. 응답은 `{"elevated": true}`입니다. 작업을 다시 시도하세요.

`/oauth/token`에 step-up 코드를 보내면 다음과 같은 응답이 올 수 있습니다.

| 응답 | 의미 |
| --- | --- |
| `401` `invalid_token` | 액세스 토큰이 없거나 유효하지 않습니다. 코드는 계속 유효하므로 다시 시도할 수 있습니다. |
| `400` `invalid_grant` | 액세스 토큰이 다른 자격 증명의 것이거나, 자격 증명이 더 이상 유효하지 않습니다. |

`/oauth/step-up`의 응답은 다음과 같습니다.

| 응답 | 의미 |
| --- | --- |
| `401` `invalid_token` | 액세스 토큰이 없거나, 틀렸거나, 더 이상 유효하지 않습니다. |
| `403` `unauthorized_client` | 이 앱은 step-up을 사용할 수 없습니다. |
| `400` `browser_step_up_required` | 인가 코드로 받은 자격 증명입니다. 두 번째 방법을 사용하세요. |
| `400` `unsupported_credential` | Worker가 탭을 위해 보관하는 자격 증명은 권한 상승을 받을 수 없습니다. |

LeapMux Desktop은 `step_up=session:<session_id>`를 넣어 자신의 세션에 같은 방법을 사용합니다. LeapMux Desktop의 로그인 코드를 교환하면 토큰 대신 세션 쿠키와 `{"signed_in": true}`를 받습니다.

## 오류 {#errors}

대부분의 오류는 RFC 6749에서처럼 JSON입니다.

```json
{ "error": "invalid_grant", "error_description": "code expired or already consumed" }
```

| 상태 | 본문 | 발생하는 경우 |
| --- | --- | --- |
| `400` | JSON. `invalid_request`, `invalid_grant`, `invalid_scope`, `unauthorized_client`, `unsupported_grant_type`, 또는 위 표에 있는 코드 | 요청을 이대로는 처리할 수 없습니다. |
| `400` | JSON. `invalid_client_metadata` 또는 `invalid_redirect_uri` | `/oauth/register`가 필드를 거부했습니다. |
| `400` | 텍스트 | 폼이 손상되었거나, `/oauth/device`에 입력한 코드를 Hub가 모릅니다. |
| `401` | JSON. `invalid_client` 또는 `invalid_token`. `WWW-Authenticate` 헤더가 함께 옵니다. | Hub가 앱이나 액세스 토큰을 받아들이지 않습니다. |
| `401` | 텍스트. `not authenticated` | 로그인하지 않고 `/oauth/consent`나 `/oauth/device`에 `POST`를 보냈습니다. |
| `403` | JSON. `access_denied` 또는 `unauthorized_client` | 등록이 꺼져 있거나, 앱이 step-up을 사용할 수 없습니다. |
| `403` | 페이지 또는 텍스트 | 사용자가 먼저 본인 확인을 해야 하거나, `admin:` 권한을 줄 수 없습니다. |
| `405` | 텍스트. `method not allowed` | HTTP 메서드가 잘못되었습니다. |
| `413` | JSON. `invalid_client_metadata` | 등록 요청이 16 KiB보다 큽니다. |
| `429` | JSON. `slow_down` | 한 IP 주소에서 요청이 너무 많이 왔습니다. Hub는 브라우저 로그인이 필요 없는 모든 `/oauth/` 엔드포인트를 합해 10분에 600회까지 허용합니다. |
| `500` | 텍스트. `internal server error` | Hub 내부에서 오류가 발생했습니다. 다시 시도하세요. |
| `503` | JSON. `server_error` | Hub가 자신의 주소를 모릅니다. |

`/oauth/authorize`의 오류는 `error`와 `error_description`으로 리디렉션 주소에 전달됩니다. 단, `client_id`나 `redirect_uri`가 잘못된 경우는 예외입니다. `error`는 위의 코드 외에 `access_denied`나 `unsupported_response_type`일 수도 있습니다.

## 관련 문서 {#related}

- [LeapMux를 활용한 앱 만들기](/docs/guides/build-an-app/): 이 요청들을 처음부터 끝까지 사용해 봅니다.
- [앱 권한 부여](/docs/self-hosting/app-authorization/): 모든 권한의 목록이 있습니다.
- [접근 권한 회수하기](/docs/security/end-access/): 사용자가 앱의 접근 권한을 회수하는 방법을 설명합니다.
