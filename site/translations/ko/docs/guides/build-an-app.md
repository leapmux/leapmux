---
title: "LeapMux를 활용한 앱 만들기"
description: "앱을 등록하고, 사용자의 허가를 받아 토큰을 얻고, curl로 LeapMux Hub에 첫 호출을 보냅니다. 그런 다음 HTTPS로 할 수 있는 것과 할 수 없는 것을 알아봅니다."
type: docs
weight: 8
source_blob: a616653965c2113bfdae0564d8ca0728180a3639
---

이 가이드에서는 아무것도 없는 상태에서 시작해 실제로 작동하는 호출 하나를 완성합니다. 사용자의 워크스페이스를 나열하는 앱을 만듭니다. `curl`과 `openssl`만 사용하므로 모든 요청을 직접 볼 수 있습니다.

혼자 쓰는 스크립트에는 앱이 필요하지 않습니다. 그런 경우에는 [`leapmux` 명령](/docs/cli/cli-guide/)을 사용하세요. 앱은 내 프로그램이 다른 사람의 허락을 받아 그 사람의 LeapMux 계정을 사용할 때 필요합니다.

LeapMux에는 아직 안정 릴리스가 없습니다. 새 버전에서 이 페이지의 호출이 바뀔 수 있습니다.

## 시작하기 전에 {#before-you-start}

- 브라우저에서 열 수 있는 Hub. 내 컴퓨터여도 됩니다. `leapmux up`을 실행하고 `http://localhost:4327`을 주소로 사용하세요. Solo 모드의 LeapMux Desktop에는 기본적으로 이런 주소가 없습니다.
- 그 Hub의 계정.
- `curl`과 `openssl`이 있는 셸.

## 1. 앱 등록하기 {#1-register-the-app}

1. LeapMux에서 **Preferences → Apps**를 열고 **Register an App**을 클릭하세요.
2. `My first app` 같은 이름을 입력하세요.
3. 리디렉션 주소 입력란에 `http://127.0.0.1/callback`을 입력하세요. 포트는 빼고 입력하세요. `127.0.0.1`과 `localhost`에는 LeapMux가 모든 포트를 허용하므로, 앱이 시작할 때마다 비어 있는 포트를 사용할 수 있습니다. 그 밖의 모든 호스트에서는 포트를 포함한 주소 전체가 정확히 일치해야 합니다.
4. 유형은 **Public**으로 두고, `workspace:read` 권한과 `worker:read` 권한을 선택하세요.
5. **Register**를 클릭하고, LeapMux가 요청하면 본인 확인을 하세요.

앱이 목록에 나타납니다. 앱 이름 아래에 문자와 숫자로 된 긴 문자열인 클라이언트 ID가 표시됩니다. 이 ID를 복사하세요.

## 2. 권한 요청하기 {#2-ask-for-permission}

처음 두 값을 바꾸고 셸에서 다음을 실행하세요.

```bash
HUB=https://hub.example.com
CLIENT_ID=<your-client-id>

REDIRECT=http://127.0.0.1:8976/callback
VERIFIER=$(openssl rand -hex 32)
CHALLENGE=$(printf '%s' "$VERIFIER" | openssl dgst -sha256 -binary | openssl base64 -A | tr '+/' '-_' | tr -d '=')
STATE=$(openssl rand -hex 16)

echo "$HUB/oauth/authorize?response_type=code&client_id=$CLIENT_ID&redirect_uri=$REDIRECT&state=$STATE&code_challenge=$CHALLENGE&code_challenge_method=S256"
```

1. 출력된 주소를 브라우저에서 여세요. LeapMux가 먼저 로그인이나 본인 확인을 요청할 수 있습니다. 그런 다음 앱의 이름과, 체크 표시가 있는 두 가지 권한을 보여 줍니다.
2. **Allow**를 클릭하세요.
3. 이제 브라우저에 오류가 표시됩니다. 8976번 포트에서 연결을 받는 프로그램이 없기 때문이며, 이것이 정상입니다. 실제 앱은 이 포트에서 연결을 받습니다. 주소 표시줄을 확인하세요.

   ```text
   http://127.0.0.1:8976/callback?code=2gNL67mf...&state=9f1c...
   ```

4. `code=`과 `&state` 사이의 텍스트를 복사하세요. 다음 단계는 {{< duration authorization-code-ttl >}} 안에 진행해야 합니다.

실제 앱은 `state`가 자신이 보낸 값과 같은지도 확인합니다.

## 3. 토큰 받기 {#3-get-a-token}

```bash
CODE=<the-code-that-you-copied>

curl -sS "$HUB/oauth/token" \
  -d grant_type=authorization_code \
  -d client_id="$CLIENT_ID" \
  -d code="$CODE" \
  -d code_verifier="$VERIFIER" \
  -d redirect_uri="$REDIRECT"
```

응답은 JSON입니다. `access_token`의 값을 복사하세요. 이 값은 `lmx_a`로 시작하고 {{< duration access-token >}} 동안 유효합니다. [토큰 갱신하기](/docs/reference/oauth-api/#refresh-a-token)에서 설명하는 것처럼 `refresh_token`으로 새 토큰을 받을 수 있습니다.

## 4. 호출 보내기 {#4-make-a-call}

```bash
TOKEN=<your-access-token>

curl -sS "$HUB/leapmux.v1.WorkspaceService/ListWorkspaces" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{}'
```

보관하지 않은 워크스페이스 목록이 표시됩니다.

```json
{"workspaces":[{"id":"6Je27Zdn...","createdBy":"UB6oYRKf...","archiveState":"WORKSPACE_ARCHIVE_STATE_ACTIVE","createdAt":"2026-12-22T09:03:14.744Z"}]}
```

응답에는 제목이 없습니다. [제목은 Worker에만 저장](/docs/security/trust-model/#how-leapmux-protects-workspace-titles)되기 때문입니다. Worker는 암호화된 채널을 통해 `ListWorkspaceInfo` 메서드로 제목을 반환합니다. 자신의 Worker가 하나라도 온라인이면 `leapmux workspace list` 명령이 이 과정을 대신 처리해 줍니다.

모든 호출은 다음 형식을 따릅니다([Connect 프로토콜](https://connectrpc.com/docs/protocol/)).

- **메서드:** 항상 `POST`입니다.
- **경로:** `/leapmux.v1.<Service>/<Method>`입니다. 모든 서비스, 메서드, 필드는 [`proto/leapmux/v1`](https://github.com/leapmux/leapmux/tree/main/proto/leapmux/v1)의 파일에 나와 있습니다.
- **본문:** 요청의 필드를 담은 JSON 객체입니다. 필드가 필요하지 않으면 `{}`를 보내세요. 본문이 비어 있으면 오류입니다.
- **응답:** `createdAt` 같은 이름을 사용하는 JSON 객체입니다. 비어 있는 필드는 생략되므로, 워크스페이스가 없는 계정은 `{}`를 반환합니다. 64비트 숫자는 문자열입니다.

사용하는 언어의 Connect 라이브러리를 이용하면 이 파일에서 타입이 지정된 클라이언트를 생성할 수도 있습니다.

## HTTPS로 할 수 있는 것 {#what-works-over-https}

Hub는 스스로 처리할 수 있는 호출에만 응답합니다. 에이전트, 터미널, 파일은 Worker에 있으며, 프로그램은 종단간 암호화된 채널을 통해서만 여기에 접근할 수 있습니다.

| 권한 | HTTPS로 가능한 것 | 암호화된 채널로 가능한 것 |
| --- | --- | --- |
| `account:read`, `account:write` | 계정의 프로필과 환경설정 | 없음 |
| `workspace:read`, `workspace:write` | 워크스페이스, 레이아웃, 어떤 탭이 있는지 | 워크스페이스 제목, 알림, 탭의 상태 텍스트 |
| `worker:read` | Worker 목록과 온라인 여부 | Worker의 이름과 시스템, 채널 자체 |
| `worker:admin` | 등록 키, Worker 제거 | 이름 바꾸기, 다시 시작, SSH로 추가한 컴퓨터 |
| `memory:read`, `memory:write` | 없음 | [공유 메모리](/docs/workspace/shared-memory/)와 역할 |
| `automation:read`, `automation:write` | 없음 | [자동화](/docs/automations/), 이벤트, 실행 |
| `agent:*`, `artifact:*`, `browser:*`, `file:*`, `terminal:*` | 해당 유형의 탭 닫기(`workspace:write`와 `worker:read`도 필요) | 나머지 모두 |
| `computer:*` | 없음 | 모두 |
| `git:*`, `tunnel:open`, `worker:exec`, `worker:setup` | 없음 | 모두 |
| `admin:*` | 계정 만들기 같은 [여섯 가지 작업](/docs/security/authentication/#elevation-on-the-command-line)을 제외한 모든 작업. 사용자가 관리자여야 하며, 대부분의 호출에 [step-up](/docs/reference/oauth-api/#step-up)(추가 본인 확인)이 필요합니다. | |

LeapMux에는 암호화된 채널용 클라이언트 라이브러리가 없습니다. 이런 호출이 필요하면 앱이 사용자의 토큰으로 [`leapmux` 명령](/docs/cli/cli-guide/)을 실행하게 하세요. 다음 예시는 LeapMux 밖의 셸에서 실행하세요. 첫 번째 줄은 앱 전용 설정과 로그인 정보를 저장할 폴더를 지정합니다.

```bash
export LEAPMUX_CONTROL_CONFIG_DIR="$PWD/leapmux-app"
printf '%s' "$TOKEN" | leapmux auth login --hub "$HUB" --with-token
leapmux worker list
```

사용자의 Worker가 표시됩니다. Worker의 이름은 암호화된 채널을 통해 전달되며, `worker:read` 권한이 이를 허용합니다. `leapmux agent list` 같은 명령에는 `agent:read` 권한도 필요합니다. 로그인은 액세스 토큰과 함께 만료되므로, 토큰을 갱신할 때마다 다시 로그인하세요.

[`leapmux rpc`](/docs/reference/commands/auth-and-session/)는 Worker의 메서드 하나를 직접 호출합니다.

## 문제가 생기면 {#if-something-goes-wrong}

| 응답 | 이유 |
| --- | --- |
| `401`과 `unauthenticated` | 토큰이 잘못되었거나 만료되었습니다. 토큰을 갱신하세요. |
| `403`과 `this app was not granted the ... permission` | 사용자가 이 권한을 허용하지 않았거나, 앱 등록에 이 권한이 없습니다. 올바른 권한으로 2단계부터 다시 시작하세요. |
| `403`과 `this app's authorization does not cover ...` | [어떤 앱도 할 수 없는 작업입니다.](/docs/security/authentication/#what-an-app-can-never-do) |
| `200`과 HTML 페이지 | Hub에 이 메서드가 없습니다. 철자를 확인하세요. Worker의 메서드라면 암호화된 채널을 사용하세요. |
| 3단계의 `invalid_grant` | 코드가 발급된 지 {{< duration authorization-code-ttl >}}이 지났거나, 이미 사용되었거나, 다른 `VERIFIER`의 것입니다. 2단계부터 다시 시작하세요. |

## 다음 단계 {#next-steps}

- [OAuth API](/docs/reference/oauth-api/): 모든 요청과, 브라우저가 없는 컴퓨터를 위한 절차를 설명합니다.
- [앱 권한 부여](/docs/self-hosting/app-authorization/): 각 권한과, 관리자가 앱을 모든 사용자에게 제공하는 방법을 설명합니다.
- [에이전트, 터미널, 이벤트 기다리기](/docs/cli/waits-and-events/): `leapmux` 명령으로 에이전트를 기다리는 방법을 설명합니다.
