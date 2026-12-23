---
title: "셀프 호스팅"
description: "팀이나 내 여러 컴퓨터가 연결할 LeapMux Hub를 운영하는 방법입니다. 구축, HTTPS 접속, 계정과 Worker 관리, 백업, 업그레이드를 다룹니다."
type: docs
weight: 8
sidebar:
  open: false
source_blob: 3fcbb30ac09e3cadf91c7a047167f437c51d579a
---

이 섹션은 Hub를 운영하는 사람을 위한 내용입니다. Hub는 팀이나 내 컴퓨터가 연결하는 서버입니다. LeapMux Desktop이나 `leapmux up`으로 컴퓨터 한 대에서 LeapMux를 쓴다면 이 섹션은 필요 없습니다.

먼저 [내 서버에서 Hub 운영하기](/docs/guides/host-a-hub/)를 따라 하세요. 빈 서버에서 시작해 HTTPS를 갖춘 Hub와 Worker 두 개를 만드는 과정을 안내합니다. 그다음 다른 사람이 로그인하기 전에 [운영 환경 점검 목록](/docs/self-hosting/production-checklist/)을 확인하세요.

## Hub 구축과 운영 {#set-up-and-run-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/production-checklist/" title="운영 환경 점검 목록" icon="check-circle" subtitle="팀이 Hub를 쓰기 전에 갖춰야 할 조건입니다." >}}
  {{< card link="/docs/self-hosting/run-modes/" title="실행 모드" icon="server" subtitle="hub, worker, solo, dev가 각각 무엇을 실행하고 누가 로그인해야 하는지 설명합니다." >}}
  {{< card link="/docs/self-hosting/services/" title="서비스로 실행하기" icon="play" subtitle="로그인 또는 부팅 시 시작, 상태, 로그, 저장된 설정을 다룹니다." >}}
  {{< card link="/docs/self-hosting/containers/" title="컨테이너에서 실행하기" icon="cube" subtitle="Docker와 Compose, 에이전트를 넣은 자체 이미지, 컨테이너 사용자를 다룹니다." >}}
  {{< card link="/docs/self-hosting/upgrade-backup-remove/" title="업그레이드, 백업, 제거" icon="refresh" subtitle="데이터를 백업하고, 새 버전을 설치하고, 이전 버전으로 되돌립니다." >}}
{{< /cards >}}

## Hub 설정하기 {#configure-the-hub}

{{< cards >}}
  {{< card link="/docs/self-hosting/configuration/" title="설정" icon="cog" subtitle="옵션을 설정하는 위치, 우선 적용되는 값, 데이터베이스 선택을 다룹니다." >}}
  {{< card link="/docs/self-hosting/configuration-reference/" title="설정 참조" icon="document-text" subtitle="모든 옵션, 설정, 상태 확인 엔드포인트, 메트릭의 목록입니다." >}}
  {{< card link="/docs/self-hosting/reverse-proxy/" title="리버스 프록시" icon="globe-alt" subtitle="Caddy, nginx, Traefik, HAProxy, Apache로 HTTPS를 제공합니다." >}}
{{< /cards >}}

## 사용자와 컴퓨터 관리하기 {#manage-people-and-machines}

{{< cards >}}
  {{< card link="/docs/self-hosting/managing-workers/" title="Worker 관리하기" icon="chip" subtitle="스크립트로 컴퓨터를 등록하고, 옮기거나 제거합니다." >}}
  {{< card link="/docs/self-hosting/worker-browser/" title="Worker의 브라우저 지원" icon="desktop-computer" subtitle="브라우저 탭을 쓸 수 있도록 컴퓨터를 준비합니다." >}}
  {{< card link="/docs/self-hosting/sign-in-providers/" title="로그인 제공자" icon="key" subtitle="GitHub, Google, Apple 또는 회사 계정으로 로그인합니다." >}}
  {{< card link="/docs/self-hosting/app-authorization/" title="앱 권한 부여" icon="shield-check" subtitle="사용자에게 접근 권한을 요청할 수 있는 앱을 정합니다." >}}
  {{< card link="/docs/self-hosting/admin-cli/" title="실행 중인 Hub 관리하기" icon="terminal" subtitle="계정을 만들고, 세션을 종료하고, 토큰을 발급합니다." >}}
  {{< card link="/docs/self-hosting/recover/" title="접근 권한 복구하기" icon="support" subtitle="첫 관리자를 만들거나, 아무도 로그인할 수 없는 문제를 해결합니다." >}}
{{< /cards >}}

다른 사람에게 Hub를 공개하기 전에 [신뢰 모델](/docs/security/trust-model/)도 읽으세요. Hub가 무엇을 볼 수 있는지 설명합니다.

## 작업별 관리 방법 {#where-to-change-what}

LeapMux를 관리할 수 있는 곳은 세 군데입니다. 앱과 `leapmux admin`을 쓰려면 Hub가 실행 중이어야 하고, 로그인할 수 있는 관리자가 있어야 합니다. `leapmux recover`에는 둘 다 필요 없습니다. 이 명령은 서버에서 Hub의 파일을 직접 다룹니다.

| 작업 | 앱에서 | `leapmux admin` | `leapmux recover` |
| --- | --- | --- | --- |
| 가입, 이메일, 한도 등 Hub 설정 변경 | **Preferences → Administration** | `settings`, `captcha`, `rate-limit` | 불가 |
| 수신 주소 확인 | `solo` 모드에서만 가능: **Network Access** | `network status` | 불가 |
| 로그인 제공자 설정 | 불가 | `idp` | 불가 |
| 모든 사용자를 위한 앱 관리 | **Hub-Wide Apps** | `app` | 불가 |
| 계정 생성, 변경, 삭제 | 불가 | `user` | 첫 관리자는 `create-admin`, 비밀번호 재설정은 `reset-password` |
| 다른 사람의 세션 종료와 토큰 무효화 | 불가 | `session`, `api-token`, `delegation-token` | 불가 |
| Worker와 등록 키 관리 | 자신의 것만 **Workers** 섹션에서 가능 | 모든 사용자의 것을 `worker`로 관리 | 불가 |
| 암호화 키 변경 | 불가 | 불가 | `encryption-key` |
| 데이터베이스 스키마 확인 또는 업데이트 | 불가 | 불가 | `db` |

`hub`와 `dev` 모드에서는 [설정 파일](/docs/self-hosting/configuration/)에서 수신 주소를 변경합니다.
