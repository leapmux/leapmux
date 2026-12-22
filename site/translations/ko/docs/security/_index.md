---
title: "보안"
description: "LeapMux 서버가 볼 수 있는 것과 볼 수 없는 것, 로그인과 토큰의 작동 방식, 시크릿별 저장 위치, 기기를 도난당했을 때 할 일을 설명합니다."
type: docs
weight: 9
sidebar:
  open: false
source_blob: ed67fe9459ae6bd96d5fc2e94e1d8c5e4dab44f4
---

이 섹션은 Hub를 운영하는 사람과 Hub의 보안을 검토하는 사람을 위한 것입니다. 컴퓨터 한 대에서만 LeapMux를 사용한다면 [Solo 모드](/docs/security/trust-model/#solo-mode)만 읽으면 됩니다.

{{< cards >}}
  {{< card link="/docs/security/trust-model/" title="신뢰 모델" icon="shield-check" subtitle="Hub가 볼 수 있는 것과 볼 수 없는 것, 그리고 암호화가 막아 주지 못하는 것을 설명합니다." >}}
  {{< card link="/docs/security/authentication/" title="로그인과 권한 상승" icon="key" subtitle="로그인할 수 있는 사람, LeapMux가 본인 확인을 다시 요청하는 이유, 접근 권한의 유효 기간을 설명합니다." >}}
  {{< card link="/docs/security/end-access/" title="접근 권한 회수하기" icon="shield-exclamation" subtitle="도난당했을 때 할 일과 접근 권한을 종류별로 회수하는 방법을 설명합니다." >}}
  {{< card link="/docs/security/encryption-and-data/" title="암호화와 데이터" icon="database" subtitle="데이터가 있는 모든 파일과 테이블, 각각의 보호 방법, 키를 교체하는 방법을 설명합니다." >}}
  {{< card link="/docs/security/cryptography/" title="암호 기술" icon="lock-closed" subtitle="암호화된 채널의 핸드셰이크, 알고리즘, 한도, 키 형식을 설명합니다." >}}
{{< /cards >}}

취약점을 신고하려면 [보안 정책](https://github.com/leapmux/leapmux/blob/main/SECURITY.md)을 따르세요. 공개 이슈로 등록하지 마세요.
