---
title: "설정 참조"
description: "LeapMux Hub와 Worker의 모든 키, 플래그, 환경 변수, 모든 Hub 설정과 허용 범위, 상태 확인 엔드포인트, 모든 메트릭을 찾아볼 수 있습니다."
type: docs
weight: 14
llms_full: false
source_blob: 4e336c32b5f5b659c239b4d653d3dfdcd0e3b7eb
---

이 페이지에는 LeapMux Hub와 Worker의 모든 옵션이 기본값, 허용 범위와 함께 나와 있습니다. 옵션을 설정하는 위치와 우선 적용되는 값은 [설정](/docs/self-hosting/configuration/)에서 설명합니다.

스크립트에서는 같은 표를 [`/config-reference.json`](/config-reference.json)에서 JSON으로 읽을 수 있습니다.

{{< table-filter placeholder="키, 플래그, 메트릭으로 필터링..." >}}

## 표를 읽는 방법 {#how-to-read-the-tables}

- **설정 파일 키:** YAML 설정 파일에 쓰는 키입니다. 점이 있는 키는 중첩된 키입니다. 예를 들어 `storage.type`은 `storage` 아래의 `type`입니다.
- **CLI 플래그:** [`leapmux daemon <mode> start`](/docs/reference/commands/daemon/)의 플래그입니다.
- **환경 변수:** 키를 대문자로 바꾸고 앞에 접두사를 붙인 이름입니다. `hub`, `solo`, `dev`의 접두사는 `LEAPMUX_HUB_`이므로, `log_level`의 환경 변수는 `LEAPMUX_HUB_LOG_LEVEL`입니다. Worker의 접두사는 `LEAPMUX_WORKER_`입니다. 점이 있는 키에는 환경 변수가 없습니다. `LEAPMUX_HUB_LISTEN`에는 여러 주소를 쉼표로 구분해 지정합니다.

### 시간 값 {#durations}

`agent_startup_timeout` 같은 키에는 `30s`, `1h30m`, `2d12h`처럼 단위를 붙인 숫자를 지정합니다. 단위는 `ns`, `us`, `ms`, `s`, `m`, `h`, `d`, `w`입니다. 단위가 없는 숫자는 초를 뜻합니다.

`timeouts`처럼 Hub 데이터베이스에 있는 설정에는 단위 없이 초 단위의 숫자만 지정합니다.

## Hub 구성 {#hub-configuration}

`hub`, `solo`, `dev` 모드는 다음 옵션을 읽습니다.

### 서버 옵션 {#server-options}

| 설정 파일 키 | CLI 플래그 | 기본값 | 의미 |
| --- | --- | --- | --- |
| `listen` | `--listen`(여러 번 지정 가능) | `:4327`, `solo`에서는 `127.0.0.1:4327` | Hub가 연결을 받는 주소입니다. [수신 주소](/docs/self-hosting/configuration/#listen-addresses)를 참고하세요. |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/<mode>` | 데이터베이스, 키, 잠금 파일이 있는 디렉터리입니다. |
| `encryption_key_path` | `--encryption-key-path`(`hub`에서만) | `{data_dir}/encryption.key` | 암호화 키와 토큰 페퍼(pepper)가 들어 있는 파일입니다. 절대 경로를 사용하세요. |
| `log_level` | `--log-level` | `info` | `debug`, `info`, `warn`, `error` 중 하나입니다. |
| `dev_frontend` | `--dev-frontend` | *(비어 있음)* | Frontend 개발 서버의 URL입니다. LeapMux 자체를 개발할 때만 사용합니다. |

- **상대 경로:** `data_dir`에 지정한 상대 경로는 설정 파일이 있는 디렉터리를 기준으로 합니다. LeapMux는 `encryption_key_path`와 `storage.sqlite.path`를 입력한 그대로 사용합니다. 이 두 옵션에서는 `~`를 홈 폴더로 바꾸지 않으므로, 항상 절대 경로를 쓰세요.
- **`solo`와 `dev`:** Hub는 `<data_dir>/hub/`를, 그 Hub의 Worker는 `<data_dir>/worker/`를 사용합니다. 따라서 데이터베이스는 `<data_dir>/hub/hub.db`이고, 키 파일은 `<data_dir>/hub/encryption.key`입니다.
- **`solo`와 `dev`의 `encryption_key_path`:** 설정 파일이나 `LEAPMUX_HUB_ENCRYPTION_KEY_PATH`로 지정하세요.

### `solo`와 `dev`의 Worker {#the-worker-of-solo-and-dev}

`solo`와 `dev`에서는 Hub가 같은 프로세스 안에서 Worker를 실행합니다. 이 Worker에는 자체 설정 파일이 없습니다. 이 Worker의 옵션은 `solo.yaml`이나 `dev.yaml`에 쓰거나, `leapmux daemon solo start`의 플래그로 지정하거나, 접두사가 `LEAPMUX_HUB_`인 환경 변수로 지정합니다.

이 Worker가 받는 옵션은 [Worker 표](#worker-configuration)의 "solo와 dev에서" 열에 나와 있습니다. `hub` 모드는 Worker를 실행하지 않습니다. 이 모드에서는 해당 플래그를 거부하고, `hub.yaml`에 있는 해당 키를 무시합니다.

### Hub 설정 {#hub-settings}

이 설정은 Hub의 데이터베이스에 있습니다. **Preferences → Administration**이나 [`leapmux admin settings`](/docs/self-hosting/admin-cli/)로 변경하세요.

```bash
leapmux admin settings set session_duration_seconds 86400
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

필드가 있는 설정에는 JSON 문서를 지정합니다. 생략한 필드는 기존 값을 유지합니다.

`max_message_size_bytes`와 `queue_budget`을 제외한 모든 변경은 즉시 적용됩니다. 이 두 설정의 변경은 Hub를 다시 시작한 뒤에 적용됩니다. `leapmux` 명령에서는 즉시 적용되는 그룹을 `hot`으로, 다시 시작한 뒤에 적용되는 그룹을 `restart`로 표시합니다.

| 설정 키 | 값 | 기본값 | 규칙 |
| --- | --- | --- | --- |
| `public_url` | 문자열 | *(비어 있음)* | `https://hub.example.com`처럼 사람들이 여는 주소입니다. 스킴, 호스트, 포트만 쓰고, 경로나 마지막 슬래시는 쓰지 않습니다. |
| `secure_cookies` | 불리언 | `false` | `__Host-` 쿠키를 사용합니다. 브라우저는 이 쿠키를 HTTPS에서만 받아들입니다. |
| `trusted_proxy_ranges` | 문자열 목록 | `[]` | 항목은 최대 32개입니다. [신뢰하는 리버스 프록시](/docs/self-hosting/configuration/#trusted-reverse-proxies)를 참고하세요. |
| `extra_listen_addresses` | `{"addresses": [...]}` | *(비어 있음)* | `solo`에서만 사용합니다. `192.168.1.20:4327`처럼 포트가 있는 주소, 또는 모든 인터페이스를 뜻하는 `*:4327`을 최대 8개까지 지정합니다. 호스트 이름은 쓸 수 없습니다. |
| `signup_enabled` | 불리언 | `false`, `dev`에서는 `true` | Hub에 접속할 수 있는 모든 사람이 계정을 만들도록 허용합니다. |
| `session_duration_seconds` | 정수 | `604800`(7일) | 이 시간 동안 사용하지 않으면 로그인 상태가 만료됩니다. `300`부터 `315360000`(10년)까지입니다. |
| `open_app_registration` | 불리언 | `false` | 호출하는 모든 프로그램이 OAuth 앱을 등록하도록 허용합니다. [앱 권한 부여](/docs/self-hosting/app-authorization/)를 참고하세요. |

- **`secure_cookies`를 켤 때:** 그 전에 로그인한 사람은 모두 다시 로그인해야 합니다. 단, 신뢰하는 프록시가 해당 사용자의 요청을 이미 `https`라고 알려 온 경우는 예외입니다. 끌 때는 모든 사람의 로그인이 유지됩니다.
- **`trusted_proxy_ranges`에 항목을 추가할 때:** `secure_cookies`가 `false`인 동안 그 프록시가 `https`라고 알려 오면, 그 프록시를 거쳐 LeapMux를 사용하는 사람은 모두 다시 로그인해야 합니다. 항목을 제거할 때는 모든 사람의 로그인이 유지됩니다.
- **`public_url`이 없을 때:** Hub는 `listen`에 있는 첫 번째 TCP 주소로 링크를 만듭니다. 이 주소가 `:4327`, `0.0.0.0:4327`, `[::]:4327` 중 하나이면 호스트는 `localhost`입니다. `secure_cookies`가 `true`이거나, 신뢰하는 프록시가 해당 요청을 `https`라고 알려 오면 스킴은 `https`입니다.
- **`solo`에서:** 계정이 하나뿐이고 이메일을 쓰지 않으므로 `signup_enabled`, `smtp`, `mail_limits`, `captcha.*`, `rate_limit.elevation`, `rate_limit.email_change` 설정이 없습니다.

### 이메일 설정 {#email-settings}

| 설정 키 | 필드 | 기본값 | 규칙 |
| --- | --- | --- | --- |
| `smtp` | `host` | *(비어 있음)* | 메일 서버의 이름입니다. |
| `smtp` | `port` | `587` | `1`부터 `65535`까지입니다. |
| `smtp` | `from_address` | *(비어 있음)* | 모든 이메일의 보낸 사람 주소입니다. |
| `smtp` | `username` | *(비어 있음)* | |
| `smtp` | `password` | *(비어 있음)* | 시크릿입니다. |
| `smtp` | `tls_mode` | `starttls` | `starttls`, `implicit`(포트 465), `none` 중 하나입니다. |
| `mail_limits` | `failure_cooldown_seconds` | `10` | `0`부터 `60`까지입니다. 이메일 전송에 실패하면 그 계정은 다음 이메일까지 이 시간만큼 기다려야 합니다. |
| `mail_limits` | `recipient_max` | `10` | 집계 시간 동안 한 주소로 보낼 수 있는 이메일 수이며, `0`부터 `1000`까지입니다. `0`은 제한이 없다는 뜻입니다. |
| `mail_limits` | `recipient_window_seconds` | `3600` | 집계 시간이며, `60`부터 `86400`까지입니다. |

- **`host`와 `from_address`에 모두 값이 있으면 이메일 기능이 켜집니다.** 그때부터 관리자가 아닌 사용자는 모두 이메일 주소를 인증해야 합니다. 그 전에 가입한 사용자도 마찬가지입니다.
- **비밀번호는 `set-secret`으로 설정하세요:** `leapmux admin settings set-secret smtp '{"password": "<password>"}'`. Hub는 시크릿을 암호화하며, 어떤 명령도 그 값을 다시 보여 주지 않습니다.
- **사용자 이름과 함께 쓰는 `tls_mode: none`**\ 은 `localhost`에 있는 메일 서버에서만 작동합니다. 다른 서버에서는 비밀번호가 암호화되지 않은 채 네트워크로 전송되므로 Hub가 이 설정을 거부합니다.
- **`recipient_max`**\ 는 `alice+a@example.com`과 `alice+b@example.com`을 같은 주소로 셉니다.

### 한도와 제한 시간 {#limits-and-timeouts}

| 설정 키 | 필드 | 기본값 | 규칙 |
| --- | --- | --- | --- |
| `timeouts` | `api_seconds` | `10` | `1`부터 `86400`까지입니다. API 요청 하나에 허용되는 최대 시간입니다. |
| `timeouts` | `agent_startup_seconds` | `300` | `1`부터 `86400`까지입니다. 에이전트를 시작하는 데 허용되는 최대 시간입니다. |
| `limits` | `max_connections_per_user` | `32` | 제한을 두지 않으려면 `0`, 제한하려면 `4` 이상을 지정합니다. |
| `limits` | `max_workers_per_user` | `64` | `0`은 제한이 없다는 뜻입니다. |
| `max_message_size_bytes` | | `16777216`(16 MiB) | `65519`부터 `67108864`(64 MiB)까지입니다. 다시 시작한 뒤에 적용됩니다. |
| `queue_budget` | `relay_bytes` | `0` | 자동이면 `0`, 직접 지정하면 4 MiB부터 8 GiB까지입니다. 다시 시작한 뒤에 적용됩니다. |
| `queue_budget` | `worker_bytes` | `0` | 자동이면 `0`, 직접 지정하면 4 MiB부터 8 GiB까지입니다. 다시 시작한 뒤에 적용됩니다. |
| `queue_budget` | `userevents_bytes` | `0` | 자동이면 `0`, 직접 지정하면 약 32 MiB부터 8 GiB까지입니다. 다시 시작한 뒤에 적용됩니다. |

`agent_startup_seconds`는 `solo`와 `dev`의 Worker에만 적용되며, 그 Worker를 다음에 시작할 때부터 적용됩니다. 독립 실행형 Worker는 자체 옵션인 `agent_startup_timeout`을 사용합니다.

연결이 무엇인지는 [사용자별 한도](/docs/self-hosting/configuration/#limits-for-each-user)에서 설명합니다.

### 느린 연결을 위한 메모리 {#memory-for-slow-connections}

클라이언트가 데이터를 느리게 읽는 동안 Hub는 그 데이터를 메모리에 보관합니다. `queue_budget` 설정은 연결 종류마다 메모리를 따로 할당하므로, 한 종류의 연결이 다른 종류의 연결을 막을 수 없습니다. 값이 `0`이면 Hub가 사용할 수 있는 메모리의 일정 비율을 할당합니다.

| 필드 | 연결 | `0`일 때의 비율 | 메모리가 가득 찼을 때 |
| --- | --- | --- | --- |
| `relay_bytes` | 웹 앱과 데스크톱 앱 | 12.5% | Hub는 대기 중인 데이터가 가장 많은 채널을 닫습니다. 클라이언트가 그 채널을 다시 엽니다. |
| `worker_bytes` | Worker | 6.25% | Hub는 대기 중인 데이터가 가장 많은 채널을 닫습니다. 클라이언트가 그 채널을 다시 엽니다. |
| `userevents_bytes` | Workspace와 탭의 실시간 업데이트 | 6.25% | Hub는 업데이트를 받을 수 없는 연결을 닫습니다. 클라이언트가 다시 연결해 전체 상태를 받습니다. |

각 비율로 할당되는 메모리는 최대 8 GiB입니다. Hub는 `GOMEMLIMIT` 변수의 값을 자신이 사용할 수 있는 메모리로 봅니다. 이 변수가 없으면 컨테이너의 한도를, 컨테이너의 한도도 없으면 컴퓨터의 메모리를 기준으로 합니다. Hub는 시작할 때마다 할당한 양을 로그에 기록합니다.

[메트릭](#outbound-queue-pool-metrics)에서 바꿔야 할 이유가 확인될 때만 값을 변경하세요.

- **`leapmux_sendq_pool_overcommits_total`이 꾸준히 증가할 때:** 메모리에 비해 연결이 너무 많습니다. 해당 풀의 값을 늘리세요.
- **`leapmux_sendq_lane_sheds_total`이 꾸준히 증가할 때:** 클라이언트가 읽을 수 있는 속도보다 프로그램이 출력을 더 빨리 생성하고 있습니다. 터미널에서 큰 파일을 출력하는 경우가 그 예입니다. 메모리를 늘려도 효과가 오래가지 않습니다.

```bash
leapmux admin settings set queue_budget '{"relay_bytes": 1073741824}'
leapmux daemon hub restart
```

계정에 workspace와 탭이 아주 많으면 계정의 상태 데이터가 너무 커서 전송하지 못할 수 있습니다. 한도는 16 MiB이며, 이 한도를 바꾸는 설정은 없습니다. 한도를 넘으면 Hub가 연결을 거부합니다. 이 계정의 탭을 닫고 workspace를 삭제하세요.

### 요청 횟수 제한 {#rate-limits}

요청 횟수 제한은 `leapmux admin rate-limit set <operation>`으로 변경합니다. 예를 들면 `leapmux admin rate-limit set elevation --max-attempts 5 --window 900`입니다.

| 설정 키 | 횟수를 세는 대상 | 적용 단위 | 기본값 |
| --- | --- | --- | --- |
| `rate_limit.login_anonymous` | 잘못된 비밀번호로 시도한 로그인 | 클라이언트 주소 | 15분에 10회 |
| `rate_limit.elevation` | 민감한 작업 전의 본인 확인에 실패한 시도 | 사용자 | 15분에 5회 |
| `rate_limit.email_change` | 새 주소로 이메일을 보내는 요청 | 사용자 | 15분에 6회 |
| `rate_limit.oauth_anonymous` | 로그인하지 않고 OAuth 엔드포인트로 보낸 요청 | 클라이언트 주소 | 10분에 600회 |
| `rate_limit.solo_password_setup` | 첫 비밀번호를 설정하려는 시도(`solo`에서만) | 클라이언트 주소 | 15분에 10회 |

각 설정에는 `enabled`(`true` 또는 `false`), `max_attempts`(`1`부터 `1000`까지), `window_seconds`(`60`부터 `86400`까지) 필드가 있습니다. 올바른 비밀번호를 입력하면 `rate_limit.login_anonymous`의 횟수가 0으로 돌아갑니다.

프록시 뒤에서는 `trusted_proxy_ranges`를 설정하기 전까지 모든 사용자의 주소가 프록시의 주소로 나타납니다. 그러면 모든 사용자가 제한 하나를 함께 쓰게 됩니다.

### 캡차 설정 {#captcha-settings}

캡차는 스크립트로부터 로그인, 가입, 계정 복구를 보호합니다. [`leapmux admin captcha`](/docs/self-hosting/admin-cli/)나 **Preferences → Administration**에서 변경하세요.

| 설정 키 | 필드 | 기본값 | 규칙 |
| --- | --- | --- | --- |
| `captcha.enabled` | | `true` | |
| `captcha.selected` | | `altcha` | `altcha`, `recaptcha_v3`, `turnstile` 중 하나입니다. |
| `captcha.altcha` | `algorithm` | `PBKDF2/SHA-256` | `PBKDF2/SHA-256`, `PBKDF2/SHA-384`, `PBKDF2/SHA-512`, `SHA-256`, `SHA-384`, `SHA-512`, `SCRYPT`, `ARGON2ID` 중 하나입니다. |
| `captcha.altcha` | `cost` | `10000` | 최대 `1000000`입니다. 허용 범위는 알고리즘에 따라 다릅니다. |
| `captcha.altcha` | `memory_cost` | `0` | `SCRYPT`와 `ARGON2ID`에서만 사용합니다. |
| `captcha.altcha` | `parallelism` | `0` | 최대 `8`입니다. `SCRYPT`와 `ARGON2ID`에서만 사용합니다. |
| `captcha.altcha` | `challenge_expiry_seconds` | `1200` | `60`부터 `86400`까지입니다. |
| `captcha.altcha` | `hmac_key` | *(비어 있음)* | 시크릿입니다. Hub가 이 키를 직접 만들어 각 캡차에 서명하므로, 따로 설정하지 마세요. |
| `captcha.recaptcha_v3` | `site_key` | *(비어 있음)* | |
| `captcha.recaptcha_v3` | `secret_key` | *(비어 있음)* | 시크릿입니다. |
| `captcha.recaptcha_v3` | `min_score` | `0.5` | `0`보다 크고 `1` 이하입니다. |
| `captcha.turnstile` | `site_key` | *(비어 있음)* | |
| `captcha.turnstile` | `secret_key` | *(비어 있음)* | 시크릿입니다. |

- **ALTCHA**는 LeapMux에 포함되어 있으며, 다른 서버에 접속하지 않습니다. 페이지가 HTTPS여야 작동합니다. 따라서 Hub는 `public_url`이 다른 컴퓨터에서 접속할 수 있는 HTTPS 주소이거나, `public_url`이 비어 있고 `secure_cookies`가 `true`일 때만 ALTCHA를 사용합니다. 그 밖의 경우에는 항상 캡차 없이 로그인을 허용하고 로그에 경고를 남깁니다.
- **reCAPTCHA v3와 Turnstile**은 사이트 키와 시크릿이 있어야 선택할 수 있습니다. Hub는 시도가 있을 때마다 요청 횟수 제한을 적용하기 전에 Google이나 Cloudflare에 확인을 요청합니다. 따라서 스크립트가 시도를 많이 하면 해당 서비스의 할당량이 모두 소진될 수 있습니다.

## Worker 설정 {#worker-configuration}

처음 세 열은 독립 실행형 Worker(`leapmux daemon worker`)에 적용됩니다. "solo와 dev에서" 열은 [`solo`와 `dev`의 Worker](#the-worker-of-solo-and-dev)가 같은 옵션을 받는지, 받지 않으면 대신 무엇을 써야 하는지 보여 줍니다.

Hub의 주소는 옵션이 아닙니다. `leapmux daemon worker register`가 이 주소를 저장합니다. [`--hub`에 쓰는 주소](/docs/self-hosting/managing-workers/#addresses-for---hub)를 참고하세요.

### Worker 옵션 {#worker-options}

| 설정 파일 키 | CLI 플래그 | 기본값 | solo와 dev에서 | 의미 |
| --- | --- | --- | --- | --- |
| `name` | `--name` | 호스트 이름 | 아니요 | **Workers** 목록에 표시되는 이름입니다. Worker에 저장된 이름이 생기기 전까지 사용합니다. |
| `data_dir` | `--data-dir` | `~/.local/share/leapmux/worker` | 서버 옵션 | 자격 증명, 데이터베이스, 잠금 파일이 있는 디렉터리입니다. |
| `log_level` | `--log-level` | `info` | 서버 옵션 | `debug`, `info`, `warn`, `error` 중 하나입니다. |
| `use_login_shell` | `--use-login-shell` | `true` | 예 | 각 에이전트를 사용자의 로그인 셸에서 시작하여, 에이전트가 그 셸의 환경을 물려받게 합니다. |
| `ssh_enabled` | `--ssh-enabled` | `true` | 항상 켜짐 | 사용자가 [이 Worker를 거쳐 SSH로](/docs/self-hosting/managing-workers/#control-ssh-connections) 다른 컴퓨터에 연결하도록 허용합니다. |
| `encryption_mode` | `--encryption-mode` | `post-quantum` | 예 | [종단간 암호화](/docs/security/cryptography/)의 모드입니다. 모드는 하나뿐입니다. |

`register --name`을 실행하거나 앱에서 이름을 바꾸면 이름이 저장됩니다. 그 뒤로 Worker는 `name`, `--name`, `LEAPMUX_WORKER_NAME`을 무시합니다.

### 브라우저 옵션 {#browser-options}

이 옵션은 브라우저 탭에서 쓰는 브라우저를 제어합니다. 자세한 내용은 [Worker의 브라우저 지원](/docs/self-hosting/worker-browser/)에서 설명합니다.

| 설정 파일 키 | CLI 플래그 | 기본값 | solo와 dev에서 | 의미 |
| --- | --- | --- | --- | --- |
| `browser_enabled` | `--browser-enabled` | `true` | 예 | 이 Worker에서 브라우저 탭을 허용합니다. |
| `browser_executable` | `--browser-executable` | *(비어 있음)* | 예 | 실행할 브라우저입니다. 값이 없으면 Worker가 자체 Chrome for Testing을 실행합니다. |
| `browser_download` | `--browser-download` | `true` | 예 | Worker에 Chrome for Testing이 아직 없으면 다운로드합니다. |
| `browser_idle_timeout` | `--browser-idle-timeout` | `15m` | 예. 단, `0`은 쓸 수 없음 | 이 시간 동안 아무도 브라우저 탭을 사용하지 않으면 브라우저를 중지합니다. `0`은 기본값을 뜻합니다. |
| `browser_max_sessions` | `--browser-max-sessions` | `16` | 예 | 브라우저 탭의 최대 개수입니다. 탭은 Worker가 시작된 뒤 처음 사용한 때부터 닫을 때까지 이 개수에 포함되며, 그 탭의 브라우저가 중지되어도 포함됩니다. `0`은 16을 뜻합니다. |
| `browser_no_sandbox` | `--browser-no-sandbox` | `false` | 예 | 브라우저를 샌드박스 없이 실행합니다. 이 경우 악성 페이지가 Worker의 계정으로 명령을 실행할 수 있습니다. |
| `browser_window` | `--browser-window` | `auto` | 예 | Mac의 화면에서 각 페이지를 창으로 볼 수 있게 합니다. 값은 `auto`, `on`, `off` 중 하나입니다. `auto`는 `solo`와 `dev`에서는 `on`을, 독립 실행형 Worker에서는 `off`를 뜻합니다. |

### 제한 시간과 한도 옵션 {#timeout-and-limit-options}

| 설정 파일 키 | CLI 플래그 | 기본값 | solo와 dev에서 | 의미 |
| --- | --- | --- | --- | --- |
| `agent_startup_timeout` | `--agent-startup-timeout` | `5m` | Hub 설정 `timeouts` | 에이전트를 시작하는 데 허용되는 최대 시간입니다. `0`은 기본값을 뜻합니다. |
| `api_timeout` | `--api-timeout` | `10s` | Hub 설정 `timeouts` | 요청 하나에 대한 에이전트의 응답을 기다리는 최대 시간입니다. `0`은 기본값을 뜻합니다. |
| `agent_startup_concurrency` | `--agent-startup-concurrency` | `0` | 예 | Worker를 다시 시작한 뒤 동시에 시작하는 에이전트의 수입니다. `0`은 4를 뜻하며, CPU 수가 4보다 적으면 CPU 수를 뜻합니다. |
| `max_message_size` | `--max-message-size` | `0` | Hub 설정 `max_message_size_bytes` | 메시지의 최대 크기(바이트)이며, `65519`부터 `67108864`까지입니다. `0`은 16 MiB를 뜻합니다. Hub와 Worker의 값 중 더 작은 값이 적용됩니다. |
| `max_incomplete_chunked` | `--max-incomplete-chunked` | `0` | 예 | 채널 하나가 동시에 여러 부분으로 나누어 받을 수 있는 큰 메시지의 수입니다. `0`은 4를 뜻합니다. Hub는 한 번에 하나만 보내므로 이 값을 바꿀 필요가 없습니다. |

### Worker SQLite 옵션 {#worker-sqlite-options}

Worker는 대화와 터미널 출력을 `<data_dir>/worker.db`에 보관합니다. `solo`와 `dev`에서는 Hub와 그 Hub의 Worker가 모두 `storage.sqlite.*` 옵션을 사용합니다.

| 설정 파일 키 | CLI 플래그 | 기본값 | solo와 dev에서 | 의미 |
| --- | --- | --- | --- | --- |
| `db_max_conns` | `--db-max-conns` | `4` | `storage.sqlite.max_conns` | 열려 있는 데이터베이스 연결의 최대 개수입니다. |
| `db_cache_size` | `--db-cache-size` | `0` | `storage.sqlite.cache_size` | SQLite의 페이지 캐시입니다. 양수는 페이지 수입니다. 음수는 KiB 단위이므로 `-65536`은 64 MiB입니다. `0`은 SQLite의 기본값을 뜻합니다. |
| `db_mmap_size` | `--db-mmap-size` | `0` | `storage.sqlite.mmap_size` | SQLite의 메모리 매핑 I/O 크기(바이트)입니다. `0`이면 꺼집니다. |

## 스토리지 백엔드 {#storage-backends}

이 옵션으로 Hub의 데이터베이스를 선택하고 조정합니다. 백엔드는 [데이터베이스 선택하기](/docs/self-hosting/configuration/#choose-a-database)에서 비교합니다.

- **`hub`에서:** 모든 키에 플래그가 있습니다. 점과 밑줄을 모두 하이픈으로 바꾸면 됩니다. 예를 들어 `storage.postgres.max_conns`의 플래그는 `--storage-postgres-max-conns`입니다.
- **`solo`와 `dev`에서:** 플래그는 `--storage-sqlite-max-conns`, `--storage-sqlite-cache-size`, `--storage-sqlite-mmap-size`만 있습니다. 다른 키는 모두 설정 파일에서 지정하세요.
- **환경 변수:** 없습니다. LeapMux는 `LEAPMUX_HUB_STORAGE_TYPE` 같은 변수를 무시합니다.

### 백엔드 {#backend}

| 설정 파일 키 | CLI 플래그 | 기본값 | 의미 |
| --- | --- | --- | --- |
| `storage.type` | `--storage-type` | `sqlite` | `sqlite`, `postgres`, `mysql`, `cockroachdb`, `yugabytedb`, `tidb` 중 하나입니다. |

### SQLite(기본값) {#sqlite-default}

| 설정 파일 키 | CLI 플래그 | 기본값 | 의미 |
| --- | --- | --- | --- |
| `storage.sqlite.path` | `--storage-sqlite-path` | `{data_dir}/hub.db` | 데이터베이스 파일입니다. 절대 경로를 사용하세요. |
| `storage.sqlite.max_conns` | `--storage-sqlite-max-conns` | `4` | 열려 있는 연결의 최대 개수입니다. |
| `storage.sqlite.cache_size` | `--storage-sqlite-cache-size` | `0` | 페이지 캐시입니다. 양수는 페이지 수이고, 음수는 KiB 단위입니다. `0`은 SQLite의 기본값인 약 2 MiB를 뜻합니다. |
| `storage.sqlite.mmap_size` | `--storage-sqlite-mmap-size` | `0` | 메모리 매핑 I/O 크기(바이트)입니다. `0`이면 꺼집니다. |

Hub가 실행되는 동안에는 데이터베이스 옆에 있는 `hub.db-wal`과 `hub.db-shm` 파일도 데이터베이스의 일부입니다. 데이터베이스를 복사하기 전에 [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/)를 참고하세요.

### PostgreSQL, CockroachDB, YugabyteDB {#postgresql-cockroachdb-and-yugabytedb}

키와 플래그의 `<name>`은 `postgres`, `cockroachdb`, `yugabytedb` 중 하나입니다.

| 설정 파일 키(`storage.<name>.*`) | 기본값 | 의미 |
| --- | --- | --- |
| `dsn` | *(필수)* | `postgres://user:pass@host:5432/db?sslmode=require` 같은 데이터베이스 주소입니다. |
| `max_conns` | `25` | 열려 있는 연결의 최대 개수입니다. |
| `min_conns` | `5` | 사용하지 않아도 열어 두는 연결의 개수입니다. |
| `conn_max_lifetime` | `1h` | 연결 하나의 최대 수명입니다. |
| `max_conn_idle_time` | `5m` | 사용하지 않는 연결을 열어 두는 최대 시간입니다. |
| `health_check_period` | `30s` | 연결 상태를 확인하는 간격입니다. |

세 가지 시간 값에서 `0`은 데이터베이스 드라이버의 기본값을 뜻합니다.

### MySQL과 TiDB {#mysql-and-tidb}

키와 플래그의 `<name>`은 `mysql` 또는 `tidb`입니다.

| 설정 파일 키(`storage.<name>.*`) | 기본값 | 의미 |
| --- | --- | --- |
| `dsn` | *(필수)* | `leapmux:secret@tcp(db.internal:3306)/leapmux?tls=true` 같은 데이터베이스 주소입니다. |
| `max_conns` | `25` | 열려 있는 연결의 최대 개수입니다. |
| `max_idle_conns` | `5` | 사용하지 않아도 열어 두는 연결의 최대 개수입니다. |
| `conn_max_lifetime` | `1h` | 연결 하나의 최대 수명입니다. |
| `conn_max_idle_time` | `5m` | 사용하지 않는 연결을 열어 두는 최대 시간입니다. |

두 가지 시간 값에서 `0`은 데이터베이스 드라이버의 기본값을 뜻합니다. `parseTime`과 UTC 시간대는 LeapMux가 직접 설정하므로 주소에 쓰지 마세요.

**TiDB**는 전역 변수 `tidb_enable_check_constraint`와 `tidb_enable_foreign_key`가 `ON`이 되기 전까지 `CHECK` 제약 조건과 외래 키를 무시합니다. Hub는 연결할 때 두 변수를 모두 켜며, 이때 `SYSTEM_VARIABLES_ADMIN` 권한이 필요합니다. 이 권한이 없어도 Hub는 시작되지만, 로그에 `TiDB does not enforce part of the schema` 오류를 남깁니다. 이 경우에는 서버에서 두 변수를 직접 설정하세요.

## 상태 확인 엔드포인트 {#health-endpoints}

Hub는 다음 경로로 온 `GET`과 `HEAD` 요청에 로그인 없이 응답합니다.

| 경로 | 응답 | 용도 |
| --- | --- | --- |
| `/livez` | 프로세스가 실행되는 동안 `200`을 반환합니다. 시작 중이거나 종료 중일 때도 마찬가지입니다. | 활성 프로브(liveness probe) |
| `/readyz` | Hub가 사용자의 요청을 처리할 수 있으면 `200`을 반환합니다. 시작 중이거나 종료 중일 때, 그리고 데이터베이스가 2초 안에 응답하지 않을 때는 `503`을 반환합니다. | 준비성 프로브(readiness probe), 로드 밸런서, 가동 여부 확인 |
| `/version` | Hub의 버전과 빌드 정보를 JSON으로 반환합니다. | 업그레이드한 뒤의 확인 |

[프록시 예제](/docs/self-hosting/reverse-proxy/)에서는 이 경로도 인터넷에 공개됩니다. 이 경로로는 Hub의 상태와 버전만 볼 수 있습니다.

## Prometheus 메트릭 {#prometheus-metrics}

Hub는 `/metrics`에서 메트릭을 제공합니다. 이 경로는 로그인 없이 접근할 수 있으며, 비활성화할 수 없습니다. Hub가 있는 컴퓨터에서 `http://127.0.0.1:4327/metrics`로 읽고, [리버스 프록시](/docs/self-hosting/reverse-proxy/)에서는 이 경로를 차단하세요. 독립 실행형 Worker는 메트릭을 제공하지 않습니다.

### HTTP와 RPC 메트릭 {#http-and-rpc-metrics}

| 메트릭 | 유형 | 레이블 | 의미 |
| --- | --- | --- | --- |
| `leapmux_http_requests_total` | 카운터 | `method`, `path`, `status` | 처리한 HTTP 요청의 총수입니다. |
| `leapmux_http_request_duration_seconds` | 히스토그램 | `method`, `path` | HTTP 요청의 처리 시간입니다. |
| `leapmux_rpc_requests_total` | 카운터 | `service`, `method`, `code` | 처리한 API 호출의 총수입니다. |
| `leapmux_rpc_request_duration_seconds` | 히스토그램 | `service`, `method` | API 호출의 처리 시간입니다. |

`path` 레이블에는 API 호출(`/leapmux.v1.…`), `/metrics`, `/livez`, `/readyz`일 때만 실제 경로가 들어갑니다. `/ws/channel`이나 웹 앱의 파일 같은 다른 경로는 모두 `/static`으로 표시됩니다.

### 런타임과 WebSocket 활동 메트릭 {#runtime-and-websocket-activity-metrics}

| 메트릭 | 유형 | 레이블 | 의미 |
| --- | --- | --- | --- |
| `leapmux_active_workers` | 게이지 | — | 지금 연결되어 있는 Worker의 수입니다. |
| `leapmux_captcha_verifications_total` | 카운터 | `provider`, `result` | 확인한 캡차의 수입니다. Hub가 설정을 읽지 못하면 `provider`는 `unknown`입니다. |
| `leapmux_active_agents` | 게이지 | — | 이 버전에서는 항상 0입니다. |
| `leapmux_active_terminals` | 게이지 | — | 이 버전에서는 항상 0입니다. |
| `leapmux_ws_connections_active` | 게이지 | — | 이 버전에서는 항상 0입니다. 대신 `leapmux_sendq_pool_members`를 사용하세요. |
| `leapmux_ws_messages_total` | 카운터 | — | 이 버전에서는 항상 0입니다. |

### 사용자 이벤트 동기화 메트릭 {#user-event-sync-metrics}

열려 있는 웹 앱 창마다 사용자 이벤트를 받는 연결이 하나씩 있습니다. Hub는 이 연결로 먼저 계정의 스냅샷을 보내고, 그 뒤로는 모든 변경 사항을 보냅니다.

| 메트릭 | 유형 | 레이블 | 의미 |
| --- | --- | --- | --- |
| `leapmux_userevents_subscribe_total` | 카운터 | `mode`, `reason` | 이 연결을 열려고 시도한 횟수입니다. |
| `leapmux_userevents_subscribe_duration_seconds` | 히스토그램 | `mode` | 스냅샷을 만드는 데 걸린 시간입니다. |
| `leapmux_userevents_frames_dropped_total` | 카운터 | `phase`, `bound` | 연결이 받을 수 없었던 메시지의 수입니다. 이때 Hub는 그 연결을 닫고, 클라이언트는 다시 연결합니다. |

레이블의 값은 다음과 같습니다.

- **`mode`와 `reason`:**
  - `initial`과 `ok`: Hub가 스냅샷을 보냈습니다.
  - `initial`과 `error`: 스냅샷 처리에 실패했습니다.
  - `lightweight`와 `no_state`: 클라이언트가 스냅샷을 요청하지 않았습니다.
  - `invalid`와 `invalid`: Hub가 스냅샷을 만들기 전에 시도를 거부했습니다.
- **`phase`:** 스냅샷이면 `bootstrap`, 그 뒤의 변경 사항이면 `live`입니다.
- **`bound`:** 메시지를 막은 한도입니다.
  - `frames`: 클라이언트가 너무 느립니다.
  - `bytes`: 그 순간에 공유 메모리가 가득 차 있었습니다.
  - `capacity`: 메시지가 전체 메모리보다 큽니다. `userevents_bytes`의 값이 유효하면 이런 일은 생기지 않습니다.

### 송신 대기열 풀 메트릭 {#outbound-queue-pool-metrics}

Hub는 느린 연결에 보낼 데이터를 풀 세 개에 보관합니다. `pool` 레이블은 `relay`, `worker`, `userevents` 중 하나입니다. [느린 연결을 위한 메모리](#memory-for-slow-connections)를 참고하세요.

| 메트릭 | 유형 | 레이블 | 의미 |
| --- | --- | --- | --- |
| `leapmux_sendq_pool_capacity_bytes` | 게이지 | `pool` | 풀의 크기입니다. |
| `leapmux_sendq_pool_used_bytes` | 게이지 | `pool` | 사용 중인 메모리입니다. |
| `leapmux_sendq_pool_members` | 게이지 | `pool` | 풀을 사용하는 연결의 수입니다. |
| `leapmux_sendq_pool_evictions_total` | 카운터 | `pool` | Hub가 메모리를 확보하려고 닫은 연결의 수입니다. |
| `leapmux_sendq_pool_overcommits_total` | 카운터 | `pool` | 풀이 가득 찼는데도 연결에 최소량을 할당한 횟수입니다. 꾸준히 증가하면 풀이 너무 작다는 뜻입니다. |
| `leapmux_sendq_lane_sheds_total` | 카운터 | `pool` | Hub가 메모리를 확보하려고 닫은 채널의 수입니다. 채널이 속한 연결은 열린 상태로 유지됩니다. 클라이언트가 그 채널을 다시 엽니다. |
| `leapmux_sendq_giveups_total` | 카운터 | `pool`, `reason` | 대기열에 문제가 생겨 Hub가 닫은 연결의 수입니다. |

`leapmux_sendq_giveups_total`에는 다음 두 가지 레이블 값이 더 있습니다.

- **`reason`:** 연결이 느리거나 끊어졌으면 `stall`, `write_timeout`, `write_error` 중 하나이고, 연결에 대기 중인 데이터가 너무 많으면 `over_budget`, 풀이 가득 찼으면 `pool_pressure`입니다.
- **`pool="worker_client"`:** `solo`와 `dev`에서 Hub의 프로세스 안에서 실행되는 Worker의 대기열입니다.

### 연결과 Worker 거부 메트릭 {#connection-and-admission-refusal-metrics}

| 메트릭 | 유형 | 레이블 | 의미 |
| --- | --- | --- | --- |
| `leapmux_connections_refused_total` | 카운터 | `reason` | 거부한 연결의 수입니다. 사용자의 한도에 도달했으면 `too_many_connections`, 로그인이 만료되었거나 무효화되었으면 `credential`입니다. |
| `leapmux_worker_admissions_refused_total` | 카운터 | `stage` | `max_workers_per_user`를 넘은 Worker의 수입니다. 등록할 때 거부했으면 `register`, 연결할 때 거부했으면 `connect`입니다. |

## 관련 문서 {#related}

- [설정](/docs/self-hosting/configuration/): 어떤 값이 우선 적용되는지, 그리고 주소, 데이터베이스, 한도를 어떻게 선택하는지 설명합니다.
- [실행 중인 Hub 관리하기](/docs/self-hosting/admin-cli/): Hub 설정을 변경하는 명령을 설명합니다.
- [CLI 참조](/docs/reference/cli-reference/): `leapmux` 명령의 변수와 모든 파일의 위치를 정리합니다.
