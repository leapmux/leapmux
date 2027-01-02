---
title: "설정"
description: "LeapMux Hub와 Worker의 옵션을 설정하는 방법과 우선 적용되는 값을 설명하고, 수신 주소, 신뢰하는 프록시, 데이터베이스, 한도를 고르는 방법을 안내합니다."
type: docs
weight: 5
source_blob: 8ca55e31618f440387447d85ec989b11df88478f
---

이 가이드에서는 Hub나 Worker의 옵션을 어디에서 설정하는지, 그리고 같은 옵션을 두 번 설정했을 때 어떤 값이 적용되는지 설명합니다. 이어서 Hub의 주소, 데이터베이스, 한도를 고르는 방법을 안내합니다. 모든 옵션의 목록은 [설정 참조](/docs/self-hosting/configuration-reference/)에 있습니다.

LeapMux를 컴퓨터 한 대에서만 쓴다면 아무것도 설정하지 않아도 됩니다.

## 옵션을 설정하는 두 곳 {#two-places-for-options}

| | 시작 옵션 | Hub 설정 |
| --- | --- | --- |
| 예 | 수신 주소, 데이터 디렉터리, 데이터베이스, Worker의 모든 옵션 | 공개 주소, 가입, 이메일, 신뢰하는 프록시, 한도 |
| 위치 | 설정 파일, 환경 변수, 플래그 | Hub의 데이터베이스 |
| 변경 방법 | 파일을 편집하고 다시 시작 | **Preferences → Administration** 또는 `leapmux admin settings` |
| 적용 시점 | 다시 시작한 뒤 | 즉시. [두 가지 예외](/docs/self-hosting/configuration-reference/#hub-settings)가 있습니다. |

## 시작 옵션 설정하기 {#set-a-startup-option}

1. 사용하는 모드의 설정 파일을 만들거나 여세요. 모드는 `hub`, `worker`, `solo`, `dev` 중 하나입니다.

   ```text
   ~/.config/leapmux/<mode>/<mode>.yaml
   ```

2. 옵션을 추가하세요. 다음은 `~/.config/leapmux/hub/hub.yaml`의 예입니다.

   ```yaml
   log_level: debug
   ```

3. LeapMux를 다시 시작하세요. `worker`, `solo`, `dev`를 다시 시작하면 실행 중인 에이전트와 셸이 종료되므로, 중요한 작업이 실행 중이 아닌지 확인하세요.

   ```bash
   leapmux daemon hub restart
   ```

4. 결과를 확인하세요. `Readiness` 줄에 `ready`가 표시됩니다.

   ```bash
   leapmux daemon hub status
   ```

LeapMux는 모르는 키가 있어도 메시지를 표시하지 않습니다. 옵션이 적용되지 않으면 철자부터 확인하세요.

Windows에서는 이 파일이 `%APPDATA%\leapmux\<mode>\<mode>.yaml`입니다. 모든 파일의 위치는 [CLI 참조](/docs/reference/cli-reference/)에 있습니다.

### 다른 파일이나 다른 데이터 디렉터리 사용하기 {#use-another-file-or-another-data-directory}

다른 위치에 있는 파일을 쓰려면 `--config <path>`를 지정하세요. 파일을 바꿔도 데이터 디렉터리는 함께 바뀌지 않습니다. 데이터 디렉터리는 파일의 `data_dir`이나 `--data-dir`로 설정하세요.

인스턴스는 데이터 디렉터리로 구분됩니다. 이후에 실행하는 `status`, `logs`, `restart` 같은 모든 명령에도 같은 `--config`나 `--data-dir`을 지정하세요. 이 명령들은 같은 운영체제 계정으로 실행해야 합니다. `sudo`를 쓰면 `root`의 디렉터리가 기본 디렉터리가 되므로, 명령이 다른 인스턴스를 찾거나 아무것도 찾지 못합니다.

`leapmux recover`는 `--config`로 지정한 경우에만 설정 파일을 사용합니다. 설정 파일에서 데이터 디렉터리, 데이터베이스 또는 키 파일의 위치를 바꿨다면, 기본 위치의 파일이라도 `--config`를 지정하세요. 이유는 [Hub 선택하기](/docs/self-hosting/recover/#select-the-hub)에서 설명합니다.

## 우선 적용되는 값 {#which-value-wins}

한 옵션을 여러 곳에서 설정하면 LeapMux는 다음 중 가장 먼저 나오는 값을 사용합니다.

1. `--log-level debug` 같은 플래그
2. `LEAPMUX_HUB_LOG_LEVEL=debug` 같은 환경 변수
3. 설정 파일
4. 기본값

다음 두 가지 규칙은 많은 관리자가 예상하지 못합니다.

- **백그라운드 서비스는 플래그를 기억합니다.** `leapmux daemon hub start`나 `restart`에 플래그를 지정하면 LeapMux가 그 플래그를 저장합니다. 그 뒤로는 시작할 때마다 그 플래그가 설정 파일보다 우선합니다. 서비스에는 설정 파일을 쓰는 편이 좋습니다. 저장된 플래그를 바꾸는 방법은 [서비스로 실행하기](/docs/self-hosting/services/)에 나와 있습니다.
- **백그라운드 서비스는 셸의 변수를 볼 수 없습니다.** `--environment-file`로 파일을 지정하세요. [서비스로 실행하기](/docs/self-hosting/services/)를 참고하세요.

## 예: PostgreSQL을 쓰는 Hub {#example-a-hub-with-postgresql}

이 Hub는 HTTPS를 제공하는 [리버스 프록시](/docs/self-hosting/reverse-proxy/) 뒤에 있으므로, 같은 컴퓨터에서 오는 연결만 받습니다. Hub를 실행하는 계정으로 명령을 실행하세요.

1. 설정 파일을 만들고, 이 계정만 읽을 수 있게 하세요. 파일에 비밀번호가 들어가기 때문입니다.

   ```bash
   mkdir -p ~/.config/leapmux/hub
   touch ~/.config/leapmux/hub/hub.yaml
   chmod 600 ~/.config/leapmux/hub/hub.yaml
   ```

2. 편집기에서 파일을 열고 다음 줄을 추가하세요. 비밀번호와 데이터베이스 호스트는 실제 값으로 바꾸세요. 비밀번호에 특수 문자가 있으면 URL에서처럼 쓰세요. 예를 들어 `@`는 `%40`으로 씁니다.

   ```yaml
   listen:
     - "127.0.0.1:4327"
   storage:
     type: postgres
     postgres:
       dsn: "postgres://leapmux:<password>@db.internal:5432/leapmux?sslmode=require"
   ```

3. 관리자를 만드세요. `--config`가 없으면 이 명령은 PostgreSQL이 아니라 새 SQLite 데이터베이스에 계정을 만듭니다.

   ```bash
   leapmux recover create-admin alice --config ~/.config/leapmux/hub/hub.yaml
   ```

4. Hub를 시작하세요. 기본 위치의 파일은 플래그가 없어도 읽습니다.

   ```bash
   leapmux daemon hub start --startup=boot
   ```

이 구성에서도 Hub는 키 파일인 `encryption.key`를 이 컴퓨터의 데이터 디렉터리에 보관합니다. 데이터베이스와 함께 [백업](/docs/self-hosting/upgrade-backup-remove/)하세요.

팀을 위해 필요한 나머지 작업은 [운영 환경 점검 목록](/docs/self-hosting/production-checklist/)에 나와 있습니다. Docker를 쓴다면 [컨테이너에서 실행하기](/docs/self-hosting/containers/)를 참고하세요.

## 예: 사양이 낮은 컴퓨터의 Worker {#example-a-worker-on-a-small-machine}

```yaml
# ~/.config/leapmux/worker/worker.yaml
agent_startup_concurrency: 1
browser_enabled: false
```

다시 시작하면 이 Worker는 에이전트를 하나씩 차례로 시작하므로, 여러 에이전트가 동시에 시스템 메모리를 채우지 않습니다. 브라우저 탭은 열지 않습니다. Hub의 주소는 [등록](/docs/machines/outbound-worker/)할 때 저장되므로 이 파일에 없습니다.

## 수신 주소 {#listen-addresses}

`listen`은 Hub가 연결을 받는 주소의 목록입니다. 각 항목은 TCP 주소이거나, 같은 컴퓨터의 프로그램이 쓰는 로컬 소켓입니다.

```yaml
listen:
  - "127.0.0.1:4327"
  - "unix:/home/leapmux/hub.sock"
```

| 모드 | 기본 주소 | 로그인해야 하는 사람 |
| --- | --- | --- |
| `hub`, `dev` | `:4327`. 컴퓨터의 모든 네트워크에서 연결을 받습니다. | 모든 사용자 |
| `solo` | `127.0.0.1:4327`. 이 컴퓨터에서 오는 연결만 받습니다. | 비밀번호를 설정한 뒤에는 웹 브라우저를 쓰는 모든 사용자 |

- **직접 쓴 목록은 기본값을 대체합니다.** `listen: ["127.0.0.1:8080"]`으로 설정하면 Hub는 4327 포트에서 연결을 받지 않습니다.
- **Hub에는 항상 로컬 소켓이 있습니다.** 목록에 소켓이 없으면 LeapMux가 기본 소켓을 추가합니다. 목록에 소켓만 있으면 TCP는 꺼집니다.
- **`solo`의 로컬 소켓에는 로그인이 필요하지 않지만,** LeapMux를 실행하는 운영체제 계정만 사용할 수 있습니다. `hub`와 `dev`에서는 프로그램이 로컬 소켓에서도 로그인해야 합니다.
- **다른 소켓을 지정하면,** `leapmux` 명령이 그 소켓을 스스로 찾지 못합니다. `--hub unix:/home/leapmux/hub.sock`을 지정하세요. 소켓의 디렉터리는 이미 있어야 합니다. Windows에서는 소켓이 `npipe:<name>` 형식의 명명된 파이프입니다.
- **LeapMux가 "the default local socket of the Hub … is … bytes"라고 알리면,** 소켓의 경로가 시스템에서 허용하는 길이보다 긴 것입니다. `LEAPMUX_RUNTIME_DIR` 변수를 경로가 더 짧은 디렉터리로 설정하세요.

사용 중인 주소를 보려면 `leapmux admin network status`를 실행하세요.

`solo`에서는 다시 시작하지 않고 앱에서 주소를 추가할 수 있습니다. [휴대폰이나 다른 컴퓨터에서 사용하기](/docs/machines/phone-and-other-devices/)를 참고하세요.

## 신뢰하는 리버스 프록시 {#trusted-reverse-proxies}

리버스 프록시 뒤에서는 모든 연결이 프록시에서 옵니다. 프록시는 사용자의 실제 주소를 헤더로 Hub에 알려 줍니다. 이런 헤더는 어떤 클라이언트나 보낼 수 있으므로, 어떤 프록시를 신뢰할지 지정하기 전에는 Hub가 헤더를 무시합니다.

프록시가 `X-Forwarded-For`가 아니라 `Forwarded` 헤더를 보낸다면, 프록시를 추가하기 전에 [그 헤더를 선택하세요](#how-the-hub-reads-the-headers). 그렇지 않으면 Hub는 클라이언트가 직접 써서 보낸 `X-Forwarded-For`를 읽게 되고, 클라이언트는 자신의 주소를 마음대로 정할 수 있습니다.

**Preferences → Administration → Network Access → Trusted reverse proxies**에서 프록시의 주소를 추가하거나, 다음 명령을 사용하세요.

```bash
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

그러면 Hub는 요청 횟수 제한과 세션 목록에 실제 주소를 사용합니다. 또한 사용자가 HTTPS로 접속했다는 것을 알게 되어 보안 쿠키를 설정합니다. 이때 아직 보안 쿠키 없이 로그인되어 있는 사용자는 모두 다시 로그인해야 합니다. 그러므로 [리버스 프록시 페이지의 순서](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies)대로 공개 URL을 먼저 설정하세요.

항목은 다음 형식으로 쓸 수 있습니다.

| 형식 | 예 |
| --- | --- |
| 주소 하나 | `192.0.2.10`, `2001:db8::10` |
| 네트워크 | `192.168.0.0/24`, `2001:db8::/64` |
| 범위 | `192.168.0.1-192.168.0.100` 또는 더 짧게 `192.168.0.1-100` |
| 제공업체 | `cloudflare`, `cloudfront` |

목록에는 항목을 최대 32개까지 넣을 수 있으며, 두 항목이 서로 겹치면 안 됩니다.

{{< callout type="warning" >}}
`cloudflare`와 `cloudfront`를 쓰면 내 계정뿐 아니라 그 제공업체의 모든 고객을 신뢰하게 됩니다. 자신의 배포(distribution)에서 오는 연결만 서버에 허용하거나, 제공업체에서 인증된 오리진 요청(authenticated origin requests)을 켜세요.
{{< /callout >}}

두 제공업체의 주소 범위는 LeapMux에 포함되어 있습니다. LeapMux는 새 범위를 다운로드하지 않으므로, 빠진 주소는 직접 추가하세요.

### Hub가 헤더를 읽는 방법 {#how-the-hub-reads-the-headers}

- Hub는 `trusted_proxy_header`로 선택한 헤더만 읽습니다. 기본값은 `X-Forwarded-For`와 `X-Forwarded-Proto`이며, 대부분의 프록시가 이 두 헤더를 보냅니다.
- 프록시가 이 두 헤더 대신 `Forwarded`를 보낸다면, **Preferences → Administration → Network Access → Header of the trusted proxies**에서 이 헤더를 선택하거나 `leapmux admin settings set trusted_proxy_header forwarded`를 실행하세요. 프록시의 주소를 추가하기 전에 먼저 이 설정을 바꾸세요. 프록시는 클라이언트가 보낸 이 헤더를 반드시 자신의 값으로 교체해야 합니다. 그렇지 않으면 클라이언트가 자신의 주소를 마음대로 정할 수 있습니다.
- 주소 목록을 오른쪽에서 왼쪽으로 읽으면서, 신뢰하지 않는 첫 번째 주소를 사용합니다.
- 헤더의 형식이 잘못되었거나 헤더에 있는 모든 주소를 신뢰하는 경우, Hub는 사용자의 주소를 알 수 없습니다. 이때도 다른 헤더를 읽는 경우는 없습니다.

## 데이터베이스 선택하기 {#choose-a-database}

`storage.type`은 Hub의 데이터베이스를 지정합니다. LeapMux는 Hub가 시작될 때 테이블을 만들고 업데이트합니다. 데이터를 한 유형에서 다른 유형으로 옮기는 명령은 없으므로, 사람들을 초대하기 전에 선택하세요.

| `storage.type` | 선택하는 경우 |
| --- | --- |
| `sqlite`(기본값) | 서버 한 대에서 Hub를 실행하는 경우. 다른 프로그램이 필요 없습니다. |
| `postgres` | 관리형 백업 등을 위해 외부 데이터베이스가 필요한 경우. 팀에 가장 적합합니다. |
| `mysql` | 팀에서 이미 MySQL을 운영하는 경우 |
| `cockroachdb`, `yugabytedb`, `tidb` | 팀에서 이미 이 데이터베이스를 운영하는 경우. TiDB에는 [추가 준비](/docs/self-hosting/configuration-reference/#mysql-and-tidb)가 필요합니다. |

각 데이터베이스 주소의 형식은 [설정 참조](/docs/self-hosting/configuration-reference/#storage-backends)에 나와 있습니다.

{{< callout type="warning" >}}
**데이터베이스 하나당 Hub는 하나만 실행하세요.** PostgreSQL을 쓰더라도 두 번째 Hub는 시작을 거부합니다. 외부 데이터베이스를 쓰면 더 나은 방법으로 백업할 수 있지만, 부하를 나눌 두 번째 Hub를 둘 수는 없습니다.
{{< /callout >}}

[비정상 종료 후](/docs/self-hosting/services/#after-a-crash)에는 30초를 기다린 다음 Hub를 다시 시작하세요. `solo`와 `dev` 모드는 알아서 기다립니다.

## 사용자별 한도 {#limits-for-each-user}

`limits` 설정은 한 사용자가 너무 많은 것을 열지 못하게 하여 Hub를 보호합니다. 대부분의 팀은 기본 한도에 도달하지 않습니다.

- **`max_connections_per_user`**\ 는 `32`입니다. 웹 앱의 열린 창 하나는 Worker 수에 관계없이 연결 두 개를 사용합니다. 따라서 기본값으로 창 16개까지 쓸 수 있습니다. 실행 중인 `leapmux` 명령과 터널도 포함됩니다. 브라우저 탭이나 컴퓨터 탭을 표시하는 창은 비디오용 연결을 하나 더 엽니다. Hub는 이 연결을 따로 세고 같은 한도를 적용합니다. 사용자가 어느 한 한도에 도달하면 Hub는 그 종류의 다음 연결을 거부하고, 열려 있는 연결은 유지합니다.
- **`max_workers_per_user`**\ 는 `64`입니다. LeapMux가 SSH로 연결하는 컴퓨터도 포함됩니다. 한도에 도달한 사용자는 컴퓨터를 더 추가할 수 없습니다.

다음 명령은 연결을 64개까지 허용합니다. `0`으로 설정하면 한도가 해제됩니다.

```bash
leapmux admin settings set limits '{"max_connections_per_user": 64}'
```

Hub는 느린 연결이 쓸 수 있는 시스템 메모리도 제한합니다. 그 크기는 Hub가 알아서 정하며, 변경해야 하는 경우는 [느린 연결을 위한 시스템 메모리](/docs/self-hosting/configuration-reference/#memory-for-slow-connections)에서 설명합니다.

## 관련 문서 {#related}

- [설정 참조](/docs/self-hosting/configuration-reference/): 모든 키, 플래그, 설정
- [리버스 프록시](/docs/self-hosting/reverse-proxy/): 테스트를 마친 설정 파일로 Hub 앞에 HTTPS 적용하기
- [서비스로 실행하기](/docs/self-hosting/services/): 백그라운드 서비스의 시작, 중지, 변경
- [신뢰 모델](/docs/security/trust-model/): Hub가 볼 수 있는 것
