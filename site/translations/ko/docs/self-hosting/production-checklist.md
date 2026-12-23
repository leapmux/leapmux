---
title: "운영 환경 점검 목록"
description: "팀이 LeapMux Hub를 쓰기 전에 계정, 데이터베이스, 관리자, HTTPS, 로그인, Worker, 백업, 모니터링을 점검하세요."
type: docs
weight: 1
source_blob: 012b5a3d01f5e59465236c749513cd6993371bc0
---

다른 사람이 Hub를 쓰기 전에 이 목록을 점검하세요. 각 항목은 갖춰야 할 조건을 설명하고, 자세한 내용이 있는 페이지로 연결합니다.

아직 Hub가 없다면 [내 서버에서 Hub 운영하기](/docs/guides/host-a-hub/)부터 시작하세요. "가이드에 있음"이라고 표시된 항목은 그 가이드를 따라 하면 완료됩니다. 처음 세 섹션은 순서가 중요합니다. 관리자가 없는 새 Hub는 처음 여는 사람의 것이 되기 때문입니다.

```mermaid
flowchart LR
    People["브라우저, LeapMux Desktop,<br/>leapmux 명령"]
    Workers["Worker"]
    subgraph Server["Hub의 서버"]
        Proxy["리버스 프록시<br/>포트 80, 443"]
        Hub["Hub<br/>127.0.0.1:4327"]
        Data[("데이터베이스와<br/>encryption.key")]
        Proxy --> Hub
        Hub --> Data
    end
    People -->|"HTTPS"| Proxy
    Workers -->|"HTTPS"| Proxy
```

Worker를 포함해 모두가 프록시에 연결합니다. Worker에는 열린 포트가 필요 없고, 프록시를 거치지 않고는 아무도 Hub에 접속할 수 없습니다.

## 서버 준비하기 {#prepare-the-server}

- [ ] **계정:** Hub는 전용 계정으로 실행되며, `root`로 실행되는 경우는 없습니다. `sudo`는 서비스를 설치, 시작, 다시 시작할 때만 필요하며, 그 뒤에 이 권한을 제거했습니다. (가이드에 있음)
- [ ] **데이터베이스:** 서버 한 대에는 SQLite로 충분합니다. 관리형 백업을 원하면 PostgreSQL을 선택하세요. LeapMux에는 나중에 데이터를 옮기는 명령이 없습니다. [데이터베이스 선택하기](/docs/self-hosting/configuration/#choose-a-database)를 참고하세요.
- [ ] **주소:** 프록시만 Hub에 접속할 수 있도록 설정 파일의 `listen`이 `127.0.0.1:4327`로 되어 있습니다. (가이드에 있음)
- [ ] **디스크의 시크릿:** 설정 파일에 데이터베이스 비밀번호가 있다면 파일 권한이 `0600`입니다. `encryption.key`는 LeapMux가 직접 보호합니다.

## Hub를 공개하기 전 {#before-the-hub-is-reachable}

- [ ] **관리자:** 첫 관리자가 있습니다. [`leapmux recover create-admin`](/docs/self-hosting/recover/)으로 만드세요. 설정 파일에서 다른 데이터베이스나 데이터 디렉터리를 지정했다면 `--config <file>`을 추가하세요. (가이드에 있음)
- [ ] **시작:** 서비스가 `--startup=boot`를 사용합니다. 서버를 한 번 다시 시작하고, Hub가 다시 실행되었는지 `leapmux daemon hub status`로 확인하세요. [서비스로 실행하기](/docs/self-hosting/services/)를 참고하세요. (가이드에 있음)

## HTTPS {#https}

- [ ] **프록시:** Hub에는 HTTPS를 쓰는 전용 호스트 이름이 있고, 프록시는 `/metrics`를 차단합니다. [리버스 프록시](/docs/self-hosting/reverse-proxy/)를 참고하세요. (가이드에 있음)
- [ ] **Hub의 설정:** **Public base URL**, **Secure cookies**, **Trusted reverse proxies**를 [이 순서대로](/docs/self-hosting/reverse-proxy/#set-the-public-url-secure-cookies-and-trusted-proxies) 설정했습니다. 마지막 설정이 없으면 Hub에는 모든 사용자의 주소가 프록시의 주소로 보이므로, 한 사람이 비밀번호를 여러 번 틀리면 모두가 로그인하지 못할 수 있습니다. (가이드에 있음)

## 사용자 {#people}

- [ ] **계정:** 사용자가 계정을 얻는 방법을 정했습니다. 가입은 기본적으로 꺼져 있습니다. [직접 계정을 만들거나](/docs/self-hosting/admin-cli/), [로그인 제공자](/docs/self-hosting/sign-in-providers/)를 사용하거나, **Preferences → Administration → Sign-Up & Access**에서 **Open sign-up**을 켜세요.
- [ ] **두 번째 관리자:** 첫 관리자가 자리를 비울 때를 대비해, `leapmux admin user grant-admin <user>`로 다른 사람에게도 관리자 권한을 줍니다.
- [ ] **이메일:** 사용자가 잊어버린 비밀번호를 스스로 복구할 수 있어야 한다면, Hub가 이메일을 보내도록 설정했습니다. **Preferences → Administration → Email (SMTP)**\ 에서 **SMTP relay**를 설정하세요.
- [ ] **보안:** [관리자용 점검 목록](/docs/security/authentication/)과 [Hub가 볼 수 있는 것](/docs/security/trust-model/)을 읽었습니다.
- [ ] **Worker:** Worker 하나는 한 계정에서만 쓸 수 있으므로, [각자 자신의 Worker를 등록](/docs/machines/outbound-worker/)합니다. 서버에서는 각 Worker가 `--startup=boot`를 사용합니다.
- [ ] **에이전트의 권한:** `root`로 실행되는 Worker가 없습니다. 각 Worker의 계정은 비밀번호 없이 `sudo`를 쓸 수 없습니다. 비밀번호 없이 쓸 수 있으면 그 컴퓨터의 모든 에이전트가 [`root`가 될 수 있습니다](/docs/security/trust-model/#what-an-agent-can-reach). (가이드에 있음)

## 운영 {#operation}

- [ ] **백업:** 정기 작업이 데이터베이스와 `encryption.key`를 함께 복사하고, 사본을 암호화해 다른 컴퓨터에 저장합니다. 시험 삼아 사본 하나를 복원해 보았습니다. 에이전트와 나눈 대화는 Hub에 없으므로 Worker도 백업하세요. [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/)를 참고하세요.
- [ ] **가동 상태:** 모니터링 도구가 [`https://hub.example.com/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints)에 요청을 보내고, 응답이 `200`이 아니면 알려 줍니다. [LeapMux는 비정상 종료된 서비스를 다시 시작하지 않으므로](/docs/self-hosting/services/#after-a-crash) 이 모니터링이 필요합니다.
- [ ] **메트릭:** Prometheus가 서버에서 `http://127.0.0.1:4327/metrics`를 읽습니다. 다음 메트릭을 먼저 살펴보세요.
  - `leapmux_active_workers`: 연결된 Worker의 수
  - `leapmux_connections_refused_total`: Hub가 거부한 연결의 수(예: 사용자가 한도에 도달한 경우)
  - `leapmux_sendq_pool_overcommits_total`: 꾸준히 증가하면 [느린 연결을 위한 메모리](/docs/self-hosting/configuration-reference/#memory-for-slow-connections)가 너무 작다는 뜻입니다.
- [ ] **로그:** Hub는 이번 실행과 그 이전 10회 실행의 로그를 [실행 한 번마다 최대 12 MiB](/docs/self-hosting/services/#check-status-and-logs)까지 보관합니다. 더 필요하면 다른 시스템에 로그를 수집하세요.

## 결과 확인하기 {#test-the-result}

자신의 컴퓨터에서 Hub의 이름을 넣어 다음 명령을 실행하세요.

```bash
curl -s https://hub.example.com/readyz
curl -s -o /dev/null -w '%{http_code}\n' https://hub.example.com/metrics
leapmux auth login --hub https://hub.example.com
leapmux worker ping name:<worker>
```

첫 번째 명령은 `ok`를 출력합니다. 두 번째 명령은 `404` 또는 `403`을 출력합니다. 마지막 명령은 메시지가 Worker까지 갔다가 돌아오는 데 걸리는 시간을 출력합니다.

## 관련 문서 {#related}

- [서비스와 컨테이너 문제 해결하기](/docs/troubleshooting/services-and-containers/): Hub가 시작되지 않거나 Hub에 접속할 수 없는 경우
- [컨테이너에서 실행하기](/docs/self-hosting/containers/): 같은 Hub를 Docker나 Compose로 실행하기
- [설정 참조](/docs/self-hosting/configuration-reference/): 모든 키, 상태 확인 엔드포인트, 메트릭
