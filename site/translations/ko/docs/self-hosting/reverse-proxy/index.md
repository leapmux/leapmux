---
title: "리버스 프록시"
description: "Caddy, nginx, Traefik, HAProxy, Apache로 LeapMux Hub에 HTTPS 주소를 만드는 방법입니다. 테스트를 마친 설정 파일, Hub 설정, 확인 방법을 제공합니다."
type: docs
weight: 6
source_blob: 56609361bec54441496fe0d9041f360f2ce87078
---

Hub는 HTTPS를 직접 제공하지 않습니다. Hub 앞에 리버스 프록시를 두면 사용자와 Worker가 `https://hub.example.com`에 연결합니다. 이 페이지에는 다섯 가지 프록시에서 테스트를 마친 설정 파일이 있습니다.

아직 프록시가 없다면 Caddy를 사용하세요. Caddy는 인증서를 스스로 받고 갱신합니다.

## 시작하기 전에 {#before-you-start}

- **Hub가 실행 중이고 관리자가 있어야 합니다.** 새 Hub를 처음 여는 사람이 관리자가 됩니다. Hub를 공개하기 전에 자신의 계정을 만드세요. 예를 들면 [`leapmux recover create-admin`](/docs/self-hosting/recover/)으로 만들 수 있습니다.
- **관리자가 생기기 전까지** Hub는 IP 주소, `localhost`, `listen` 옵션에 있는 호스트 이름, 그리고 Hub의 공개 주소로 접속할 때만 응답합니다. 그 밖의 모든 호스트 이름으로 접속하면 상태 `421`로 응답합니다.
- **Hub에 전용 호스트 이름이 있어야 합니다.** `hub.example.com` 같은 이름이며, 그 DNS 항목이 서버를 가리켜야 합니다. `https://example.com/leapmux` 같은 경로로는 작동하지 않습니다.
- **서버의 방화벽에서 80 포트와 443 포트가 열려 있어야 합니다.**

Solo 모드의 LeapMux에도 같은 절차가 적용됩니다. 먼저 [비밀번호를 설정](/docs/machines/phone-and-other-devices/)하세요. 비밀번호가 없으면 처음 방문하는 사람이 비밀번호를 설정할 수 있습니다.

## HTTPS 설정하기 {#set-up-https}

{{% steps %}}

### Hub를 루프백 주소에 바인딩하기 {#bind-the-hub-to-loopback}

프록시를 거치지 않고는 아무도 Hub에 접속할 수 없어야 합니다. Hub의 [설정 파일](/docs/self-hosting/configuration/)에 다음 내용을 넣고 Hub를 다시 시작하세요.

```yaml
listen:
  - "127.0.0.1:4327"
```

Solo 모드에서는 이 값이 기본값입니다.

### 프록시 설정하기 {#configure-the-proxy}

사용하는 프록시의 파일을 복사하세요. 각 블록의 제목은 Debian과 Ubuntu에서 쓰는 파일 경로입니다. `hub.example.com`은 자신의 호스트 이름으로 바꾸세요.

{{< tabs >}}
{{< tab name="Caddy" >}}
Caddy 2 이상이 필요합니다. 인증서를 따로 준비할 필요는 없습니다.

{{< config-file file="Caddyfile" lang="caddyfile" >}}

새 파일을 적용하세요.

```bash
sudo systemctl reload caddy
```
{{< /tab >}}

{{< tab name="nginx" >}}
먼저 [Certbot](https://certbot.eff.org/) 등으로 인증서를 받으세요. 이 파일은 Certbot의 경로를 사용합니다.

이 파일에는 nginx 1.25.1 이상이 필요합니다. Debian 12와 Ubuntu 24.04에는 더 오래된 버전이 있습니다. 그런 버전에서는 `http2 on;` 줄을 삭제하고, `listen 443 ssl;` 대신 `listen 443 ssl http2;`를 쓰세요.

{{< config-file file="nginx.conf" lang="nginx" >}}

새 파일을 검사하고 적용하세요.

```bash
sudo nginx -t && sudo systemctl reload nginx
```
{{< /tab >}}

{{< tab name="Traefik" >}}
Traefik 3 이상이 필요합니다. 첫 번째 파일은 포트를 엽니다.

{{< config-file file="traefik.yml" lang="yaml" >}}

두 번째 파일은 요청을 Hub로 보냅니다. 파일 끝에 있는 인증서 경로를 변경하세요.

{{< config-file file="traefik-dynamic.yml" lang="yaml" >}}

Traefik을 다시 시작하세요.

Traefik이 인증서를 직접 받게 할 수도 있습니다. `traefik.yml`에 인증서 리졸버(certificate resolver)를 정의하고, 라우터에 `tls.certResolver`를 설정하고, `tls.certificates`를 제거하세요.
{{< /tab >}}

{{< tab name="HAProxy" >}}
HAProxy 2.4 이상이 필요합니다. 먼저 인증서를 받으세요. PEM 파일에는 인증서 체인이 먼저, 개인 키가 그다음에 있어야 합니다.

{{< config-file file="haproxy.cfg" lang="haproxy" >}}

새 파일을 검사하고 적용하세요.

```bash
sudo haproxy -c -f /etc/haproxy/haproxy.cfg && sudo systemctl reload haproxy
```
{{< /tab >}}

{{< tab name="Apache" >}}
Apache httpd 2.4.47 이상이 필요합니다. 먼저 [Certbot](https://certbot.eff.org/) 등으로 인증서를 받으세요. 이 파일은 Certbot의 경로를 사용합니다.

{{< config-file file="apache.conf" lang="apache" >}}

Debian과 Ubuntu에서는 다음과 같이 모듈과 사이트를 활성화하세요.

```bash
sudo a2enmod ssl http2 proxy proxy_http headers
sudo a2ensite leapmux
sudo apache2ctl configtest && sudo systemctl restart apache2
```
{{< /tab >}}
{{< /tabs >}}

### 공개 URL, 보안 쿠키, 신뢰하는 프록시 설정하기 {#set-the-public-url-secure-cookies-and-trusted-proxies}

`https://hub.example.com`을 열고 관리자로 로그인하세요. 왼쪽 위에 있는 **Menu** 버튼을 클릭하고 **Preferences…**\ 를 선택하세요. 그런 다음 **Administration** 아래에 있는 설정 세 가지를 다음 순서로 변경하세요.

1. **General**에서 **Public base URL**을 `https://hub.example.com`으로 설정하세요. Hub는 이 주소를 이메일과 Worker 등록 명령에 사용합니다. 또한 이때부터 이 주소에서 보안 쿠키를 사용합니다. 그러면 자신을 포함한 모든 사용자가 로그아웃됩니다. 다시 로그인하고 환경설정을 다시 여세요.
2. **General**에서 **Secure cookies**를 켜세요. 그러면 Hub는 다른 모든 주소에서도 보안 쿠키를 사용합니다.
3. **Network Access**에서 **Trusted reverse proxies**를 찾으세요. **Add → IP Address or Range**를 클릭하고 `127.0.0.1`을 입력하세요. 같은 방법으로 `::1`을 추가하고 **Apply**를 클릭하세요. 이제 Hub가 각 사용자의 실제 주소를 알 수 있습니다. Hub를 컨테이너에서 실행하거나 프록시가 다른 컴퓨터에 있다면 [다른 구성](#other-setups)에 나오는 주소를 사용하세요.

신뢰하는 프록시부터 설정하지 마세요. 그 단계를 먼저 하면, 나머지 두 설정을 저장하기도 전에 자신을 포함해 프록시를 통해 LeapMux를 쓰는 모든 사용자가 로그아웃됩니다.

이 페이지들이 보이지 않으면 **Unlock Administration…**\ 을 클릭하고 본인 확인을 진행하세요.

{{< screenshot src="preferences-admin" alt="관리 환경설정의 Network Access 페이지. Trusted reverse proxies 섹션, 제공업체 주소 범위에 대한 경고, 주소 예시, 그리고 Add, Cancel, Apply 버튼이 있습니다." caption="Trusted reverse proxies 아래에 프록시의 주소를 추가하세요." >}}

`leapmux` 명령으로도 똑같이 설정할 수 있습니다. 이때는 [관리자 권한으로 로그인](/docs/self-hosting/admin-cli/)해야 합니다.

```bash
leapmux admin settings set public_url "https://hub.example.com"
leapmux admin settings set secure_cookies true
leapmux admin settings set trusted_proxy_ranges '["127.0.0.1", "::1"]'
```

이 페이지의 파일을 쓰면 프록시가 `X-Forwarded-For`를 보내며, Hub는 기본적으로 이 헤더를 읽습니다. 프록시가 `Forwarded`를 보낸다면, 신뢰하는 프록시를 추가하기 전에 그 헤더를 선택하세요. [Hub가 헤더를 읽는 방법](/docs/self-hosting/configuration/#how-the-hub-reads-the-headers)을 참고하세요.

### HTTPS와 HTTP/2 확인하기 {#verify-https-and-http2}

다른 컴퓨터에서 다음 명령을 실행하세요. `2 200`이 출력되면 웹 앱이 HTTP/2로 응답하는 것입니다.

```bash
curl -s -o /dev/null -w '%{http_version} %{http_code}\n' https://hub.example.com/
```

### 프록시를 통해 Worker 등록하고 시작하기 {#register-and-start-a-worker-through-the-proxy}

`--hub https://hub.example.com`으로 [Worker를 등록](/docs/machines/outbound-worker/)하고 시작하세요. **Workers** 섹션에 초록색 점과 함께 나타납니다. 그 Worker에서 터미널을 여세요. 셸 프롬프트가 보이면 WebSocket 연결도 작동하는 것입니다.

{{% /steps %}}

## 프록시가 해야 하는 일 {#what-the-proxy-must-do}

다른 프록시를 쓰거나 파일을 변경한다면 다음 규칙을 지키세요.

- **`/ws/` 아래의 WebSocket 연결을 전달하세요.** 실시간 업데이트, 터미널, Worker가 이 연결을 사용하며, 연결은 몇 시간 동안 열려 있습니다.
- **데이터가 오가지 않는 연결도 1분 이상 유지한 뒤에 닫으세요.** Hub는 10초마다 ping을 보내므로, 정상적인 연결에서 그렇게 오래 데이터가 오가지 않는 경우는 없습니다.
- **`Host` 헤더를 유지하세요.** WebSocket의 `Host`가 브라우저의 주소와 다르면 Hub가 거부합니다.
- **클라이언트가 보낸 `Forwarded`와 `X-Forwarded-*` 헤더를 제거하고,** 실제 연결을 기준으로 다시 설정하세요. 그렇지 않으면 클라이언트가 거짓 주소를 보낼 수 있습니다.
- **최대 16 MiB의 요청을 허용하세요.** nginx의 기본값은 1 MiB이므로, 위의 파일은 그 한도를 해제합니다. Hub에는 자체 한도가 있습니다.
- **Hub에는 HTTP/1.1로 연결하세요.** 브라우저는 프록시에 HTTP/2로 연결해도 됩니다.

## 다른 구성 {#other-setups}

- **443이 아닌 포트:** `https://hub.example.com:8443`처럼 `public_url`에 포트를 추가하세요. nginx라면 `proxy_set_header Host` 줄의 `$host`도 `$http_host`로 바꾸세요. `$host`에는 포트가 없기 때문입니다.
- **프록시가 다른 컴퓨터에 있는 경우:** Hub가 사설 주소에서 연결을 받게 하고, 프록시 파일에 그 주소를 쓰세요. 신뢰하는 프록시에 프록시의 주소를 추가하세요. 둘 사이의 연결은 암호화되지 않으므로 사설 네트워크를 사용하세요.
- **Hub를 컨테이너에서 실행하는 경우:** Hub의 `listen` 옵션은 그대로 두고, `-p 127.0.0.1:4327:4327`로 포트를 게시하세요. Hub에는 Docker 네트워크의 게이트웨이가 프록시로 보입니다. 그 주소를 신뢰하도록 설정하세요. 예를 들면 `172.17.0.1`입니다. `docker network inspect bridge` 명령이 이 주소를 `Gateway`로 출력합니다. Compose를 쓴다면 대신 `<project>_default` 네트워크를 조회하세요.
- **프록시 앞에 Cloudflare나 CloudFront가 있는 경우:** 제공업체의 주소를 신뢰하기 전에 [신뢰하는 리버스 프록시](/docs/self-hosting/configuration/#trusted-reverse-proxies)를 읽으세요.

## 문제가 생기면 {#if-something-goes-wrong}

- **페이지는 열리지만 터미널과 실시간 업데이트가 작동하지 않는 경우:** [페이지는 열리지만 터미널이 연결되지 않을 때](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect)를 참고하세요.
- **Worker의 연결과 끊김이 반복되는 경우:** [컴퓨터가 오프라인으로 표시될 때](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline)를 참고하세요.
- **계속 다시 로그인해야 하는 경우:** [프록시를 거치면 계속 다시 로그인해야 할 때](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy)를 참고하세요.

## 관련 문서 {#related}

- [내 서버에서 Hub 운영하기](/docs/guides/host-a-hub/): 빈 서버에서 시작해 Worker 두 개를 연결하기까지의 전체 과정
- [운영 환경 점검 목록](/docs/self-hosting/production-checklist/): 팀이 쓰는 Hub에 HTTPS 외에 필요한 것
- [상태 확인 엔드포인트](/docs/self-hosting/configuration-reference/#health-endpoints): 로드 밸런서나 가동 상태 확인에 쓰는 경로
