---
title: "컨테이너에서 실행하기"
description: "Docker나 Compose로 LeapMux Hub 또는 Worker를 실행하는 방법입니다. 관리자를 먼저 만들고, 이미지에 코딩 에이전트를 추가하고, 데이터를 보존하고, 사용자를 설정합니다."
type: docs
weight: 4
source_blob: 595d65fc3909a202a95414c720f42279ea031bb9
---

이 페이지에서는 [Hub나 Worker, 또는 둘 다](/docs/self-hosting/run-modes/)를 컨테이너에서 실행하는 방법을 설명합니다. 이미지(`{{< container-image >}}`)는 공개되어 있으며 x64와 ARM64를 지원합니다.

먼저 다음 내용을 확인하세요.

- **이미지에는 코딩 에이전트가 없습니다.** Worker가 있는 컨테이너에는 에이전트를 추가한 [자체 이미지](#add-a-coding-agent)가 필요합니다.
- **새 Hub를 처음 여는 사람이 관리자가 됩니다.** 그래서 아래 단계에서는 Hub를 시작하기 전에 관리자를 만듭니다.
- **보존해야 하는 모든 것은 볼륨에 있습니다.** 데이터베이스, 키, 에이전트의 로그인 정보입니다. 볼륨이 없으면 새 컨테이너는 빈 상태로 시작합니다.

## Hub 실행하기 {#run-a-hub}

{{< tabs >}}
{{< tab name="Docker" selected=true >}}
1. 관리자를 만드세요. `alice`는 원하는 이름으로 바꾸세요. 명령이 비밀번호를 묻고 `Created administrator "alice"`를 출력합니다.

   ```bash
   docker run --rm -it -v leapmux-hub:/home/leapmux \
     {{< container-image >}} \
     leapmux recover create-admin alice
   ```

2. 같은 볼륨으로 Hub를 시작하세요.

   ```bash
   docker run -d --name leapmux-hub --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=hub \
     -v leapmux-hub:/home/leapmux \
     {{< container-image >}}
   ```
{{< /tab >}}

{{< tab name="Compose" >}}
1. `compose.yaml` 파일을 만드세요.

   ```yaml
   services:
     hub:
       image: {{< container-image >}}
       restart: unless-stopped
       stop_grace_period: 3m
       environment:
         LEAPMUX_MODE: hub
       ports:
         - "127.0.0.1:4327:4327"
       volumes:
         - leapmux-hub:/home/leapmux

   volumes:
     leapmux-hub:
   ```

2. 관리자를 만드세요. `alice`는 원하는 이름으로 바꾸세요. 명령이 비밀번호를 묻습니다.

   ```bash
   docker compose run --rm hub leapmux recover create-admin alice
   ```

3. Hub를 시작하세요.

   ```bash
   docker compose up -d
   ```
{{< /tab >}}
{{< /tabs >}}

그런 다음 같은 컴퓨터에서 `http://localhost:4327`을 열고 로그인하세요. 옵션에 있는 `127.0.0.1` 주소는 다른 컴퓨터에서 이 포트에 접속하지 못하게 합니다. 다른 컴퓨터에서 Hub에 접속하려면, `127.0.0.1`은 그대로 두고 HTTPS를 제공하는 [리버스 프록시](/docs/self-hosting/reverse-proxy/)를 Hub 앞에 두세요. 그러면 Hub에는 프록시가 [Docker 네트워크의 주소](/docs/self-hosting/reverse-proxy/#other-setups)로 보이므로, 그 주소를 신뢰하도록 설정해야 합니다.

`--stop-timeout 180` 옵션은 LeapMux가 데이터를 저장할 시간을 3분 줍니다. 기본적으로 Docker는 10초가 지나면 컨테이너를 강제로 종료합니다.

## 코딩 에이전트 추가하기 {#add-a-coding-agent}

Worker는 자신의 컨테이너에서 찾은 에이전트를 시작합니다. 따라서 공식 이미지에서는 launcher에 "No agents available"이 표시됩니다. 사용할 에이전트를 추가한 이미지를 빌드하세요. 다음 `Dockerfile`은 Codex를 추가합니다.

```dockerfile
FROM {{< container-image >}}
USER root
RUN apk add --no-cache nodejs npm && npm install -g @openai/codex
USER 1000:1000
```

```bash
docker build -t my-leapmux .
```

- 프로젝트에 필요한 컴파일러와 도구도 같은 방법으로 추가하세요.
- 위의 `npm install -g`처럼 프로그램은 시스템 디렉터리에 설치하세요. 홈 디렉터리는 볼륨으로 덮이므로, 그곳에 있는 프로그램은 새 이미지로 업데이트할 수 없습니다.
- 마지막 줄은 그대로 두세요. 그래야 LeapMux와 에이전트가 `root`로 실행되지 않습니다.
- Alpine Linux를 지원하지 않는 에이전트에는 `{{< container-image ubuntu >}}`와 `apt-get`이 필요합니다.

## Hub와 Worker를 함께 실행하기 {#run-a-hub-and-a-worker-together}

`dev` 모드는 컨테이너 하나에서 둘 다 실행하며, 계정과 로그인을 사용합니다. 앞 섹션에서 만든 `my-leapmux` 이미지를 사용하세요.

1. 관리자를 만드세요. 이 모드에서 Hub는 데이터를 `dev/hub`에 보관합니다.

   ```bash
   docker run --rm -it -v leapmux-dev:/home/leapmux my-leapmux \
     leapmux recover create-admin alice \
     --data-dir /home/leapmux/.local/share/leapmux/dev/hub
   ```

2. 컨테이너를 시작하세요.

   ```bash
   docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
     -p 127.0.0.1:4327:4327 \
     -e LEAPMUX_MODE=dev \
     -v leapmux-dev:/home/leapmux \
     my-leapmux
   ```

3. `http://localhost:4327`을 열고 로그인하세요. 터미널 탭을 열고 그곳에서 에이전트에 로그인하세요. 예를 들면 `codex login --device-auth`를 실행합니다. 이 로그인은 볼륨에 보존됩니다.

`dev`에서는 이 주소를 열 수 있는 사람은 누구나 계정을 만들 수 있습니다. 이를 막으려면 **Preferences → Administration → Sign-Up & Access**에서 **Open sign-up**을 끄세요.

컨테이너에서는 `solo` 모드를 쓰지 마세요. 이 모드는 컨테이너 안의 `127.0.0.1`에서 연결을 받으므로, 게시한 포트가 응답하지 않습니다.

## Worker 실행하기 {#run-a-worker}

Worker가 Hub에 연결하므로, Worker의 컨테이너는 포트를 게시하지 않습니다.

1. LeapMux의 **Workers** 섹션에서 **+**\ 를 클릭하세요. 대화 상자에 등록 키가 있으므로 열어 두세요.
2. 임시 컨테이너에서 Worker를 등록하세요. 주소와 키는 대화 상자에서 복사하세요.

   ```bash
   docker run --rm -v leapmux-worker:/home/leapmux my-leapmux \
     leapmux daemon worker register --hub https://hub.example.com \
     --registration-key <key> --name docker-1
   ```

3. 같은 볼륨으로 Worker를 시작하세요.

   ```bash
   docker run -d --name leapmux-worker --restart unless-stopped --stop-timeout 180 \
     -e LEAPMUX_MODE=worker \
     -v leapmux-worker:/home/leapmux \
     my-leapmux
   ```

Worker가 **Workers** 섹션에 초록색 점과 함께 나타납니다.

## 이미지 선택하기 {#choose-an-image}

| 이미지 | 내용 |
| --- | --- |
| `{{< container-image >}}` | Alpine Linux와 Git, Bash, Zsh |
| `{{< container-image ubuntu >}}` | 위와 같은 도구가 들어 있는 Ubuntu |
| `{{< container-image browser >}}` | Alpine Linux와 브라우저. 약 1 GB 더 큽니다. |
| `{{< container-image ubuntu-browser >}}` | Ubuntu와 브라우저. 약 1 GB 더 큽니다. |

- **브라우저 탭을 쓰려면,** Worker에 브라우저가 있는 이미지를 사용하세요. 일반 컨테이너에서는 브라우저의 샌드박스를 쓸 수 없으므로, 이 이미지는 샌드박스 없이 브라우저를 실행합니다. 그래서 악성 페이지가 컨테이너 안에서 `leapmux` 계정의 권한으로 동작할 수 있습니다. [Worker의 브라우저 지원](/docs/self-hosting/worker-browser/)을 참고하세요.
- **`dev`**\ 는 개발 브랜치의 최신 빌드입니다. 자주 바뀝니다.
- **안정 릴리스**에는 `latest`, `<version>`, `<major>` 태그도 붙습니다. 표에 있는 다른 이미지를 쓰려면 `latest-ubuntu`처럼 태그 뒤에 그 이미지의 접미사를 붙이세요. 운영 환경에서는 원할 때만 업그레이드되도록 `<version>` 태그를 사용하세요. 첫 안정 릴리스 전에는 `dev`만 있습니다.

## 컨테이너 설정하기 {#configure-the-container}

`LEAPMUX_MODE` 변수는 반드시 지정해야 합니다. 값은 `hub`, `worker`, `dev` 중 하나입니다. 그 밖의 모든 옵션과 파일은 호스트에서 실행할 때와 같습니다. 옵션은 다음 방법 중 하나로 설정하세요.

- **변수로 설정:** 예를 들면 `-e LEAPMUX_HUB_LOG_LEVEL=debug`입니다. 접두사는 `hub`와 `dev`에서는 `LEAPMUX_HUB_`, `worker`에서는 `LEAPMUX_WORKER_`입니다. `storage` 옵션은 변수로 설정할 수 없습니다.
- **설정 파일에서 설정:** 예를 들면 볼륨의 `/home/leapmux/.config/leapmux/hub/hub.yaml`입니다. 외부 데이터베이스의 주소는 이 파일에 쓰세요.

호스트의 설정 파일을 쓰려면 `docker run`에 다음 옵션을 추가하세요.

```bash
-v "$PWD/hub.yaml:/home/leapmux/.config/leapmux/hub/hub.yaml:ro"
```

{{< callout type="warning" >}}
외부 데이터베이스를 쓴다면 `create-admin`에 `--config /home/leapmux/.config/leapmux/hub/hub.yaml`을 추가하고, 그 컨테이너에도 같은 설정 파일을 제공하세요. 파일이 없으면 이 명령은 SQLite 파일에 계정을 만듭니다. 그러면 Hub에는 관리자가 없고, Hub를 처음 여는 사람이 관리자가 됩니다.
{{< /callout >}}

볼륨에는 `encryption.key` 파일이 있으므로, 외부 데이터베이스를 쓰더라도 볼륨을 유지하세요. 볼륨을 여러 개로 나누려면 다음 경로마다 하나씩 마운트하세요.

| 경로 | 내용 |
| --- | --- |
| `/home/leapmux/.local/share/leapmux` | 데이터베이스, 암호화 키, Worker의 신원 정보 |
| `/home/leapmux/.local/state/leapmux` | 로그, 완료되지 않은 등록, 다른 Worker의 키 |
| `/home/leapmux/.config/leapmux` | 설정 파일 |
| `/home/leapmux/.cache/leapmux` | LeapMux가 다시 다운로드할 수 있는 파일 |

에이전트의 로그인 정보는 `/home/leapmux/.codex`처럼 이 경로 밖에 있습니다. Worker라면 `/home/leapmux`에 볼륨 하나를 마운트하는 편이 더 간단합니다.

## 실행 중인 컨테이너 다루기 {#work-with-a-running-container}

```bash
docker logs -f leapmux-hub
docker exec leapmux-hub leapmux daemon hub status
docker stop leapmux-hub
docker start leapmux-hub
```

LeapMux의 중지, 시작, 다시 시작은 Docker로 하세요. `leapmux daemon <mode> start`, `restart`, `enable` 명령은 운영체제의 서비스를 설치하는데, 컨테이너에는 그런 서비스가 없습니다.

Worker는 앱에서 **Restart Worker…**\ 로 다시 시작할 수 있습니다. 이때 새 이미지가 설치되지는 않습니다. 컨테이너를 업그레이드하고 백업하는 방법은 [업그레이드, 백업, 제거](/docs/self-hosting/upgrade-backup-remove/)에 나와 있습니다.

Kubernetes 같은 프로그램은 4327 포트의 `/livez`와 `/readyz`를 확인할 수 있습니다. [상태 확인 엔드포인트](/docs/self-hosting/configuration-reference/#health-endpoints)를 참고하세요. 마찬가지로 3분을 주려면 `terminationGracePeriodSeconds: 180`을 설정하세요.

## 컨테이너의 사용자 정하기 {#choose-the-user-of-the-container}

LeapMux는 UID 1000, GID 1000인 `leapmux` 계정으로 실행됩니다. 이름이 있는 볼륨을 쓴다면 아무것도 하지 않아도 됩니다.

소스 코드처럼 호스트에 있는 디렉터리를 마운트할 때는 컨테이너를 어떤 사용자로 실행하는지가 중요합니다. 에이전트가 호스트에 있는 내 계정 소유의 파일을 써야 하기 때문입니다. 방법은 두 가지입니다.

- **디렉터리의 소유자가 UID 1000인 경우:** 그대로 마운트하세요. 대부분의 Linux 컴퓨터에서 첫 번째 계정이 이 UID를 씁니다. `id -u`를 실행하면 자신의 UID가 출력됩니다.
- **디렉터리의 소유자가 다른 UID인 경우:** 컨테이너를 `root`로 시작하고 LeapMux에 자신의 ID를 전달하세요. LeapMux는 시작하기 전에 이 ID로 전환합니다.

  ```bash
  docker run -d --name leapmux-dev --restart unless-stopped --stop-timeout 180 \
    --user root -e LEAPMUX_UID="$(id -u)" -e LEAPMUX_GID="$(id -g)" \
    -p 127.0.0.1:4327:4327 \
    -e LEAPMUX_MODE=dev \
    -v leapmux-dev:/home/leapmux \
    -v "$HOME/src:/home/leapmux/src" \
    my-leapmux
  ```

두 번째 방법을 쓸 때는 다음 규칙을 지키세요.

- **이 볼륨을 쓰는 모든 컨테이너에 같은 옵션을 사용하세요.** `create-admin`과 `register`를 실행할 때도 마찬가지입니다.
- **새 볼륨으로 시작하세요.** LeapMux의 데이터는 그 데이터를 만든 UID에 묶이며, 다른 UID로 실행하면 LeapMux가 그 데이터를 거부합니다.
- **`docker exec`에 `--user leapmux`를 추가하세요.** 이 컨테이너에서는 `docker exec`가 `root`로 실행되기 때문입니다.
- **읽기 전용 루트 파일 시스템을 쓰지 마세요.** LeapMux가 새 ID를 `/etc/passwd`와 `/etc/group`에 씁니다.
- **이미지에서 쓰지 않는 UID를 선택하세요.** 예를 들어 65534는 `nobody`의 UID입니다.

`--user 1001:1001`처럼 다른 UID만 지정하지 마세요. 이미지에 그 UID의 계정이 없으므로 LeapMux가 홈 디렉터리를 찾지 못하고 컨테이너가 중지됩니다.

{{< callout type="warning" >}}
`LEAPMUX_UID`와 `LEAPMUX_GID` 없이 `--user root`를 쓰면 LeapMux와 모든 에이전트가 컨테이너에서 `root`로 실행됩니다. 그러면 마운트한 디렉터리의 모든 파일을 변경할 수 있습니다. 에이전트에 이런 권한이 꼭 필요하다면 볼륨을 `/root`에 마운트하세요. 이 경우 LeapMux가 파일을 그곳에 보관합니다.
{{< /callout >}}

## 컨테이너의 권한 제한하기 {#restrict-the-container}

일부 플랫폼은 컨테이너의 권한을 제거합니다. 그러면 LeapMux에 옵션이 더 필요합니다. 여러 행에 해당하면 옵션을 함께 지정하세요.

| 사용하는 옵션 | 추가로 설정할 옵션 |
| --- | --- |
| `--cap-drop ALL` | `--security-opt no-new-privileges`. Kubernetes에서는 `allowPrivilegeEscalation: false`입니다. |
| `--read-only` | `--tmpfs /run:exec,uid=1000,gid=1000`과 `--tmpfs /tmp` |
| `--cap-drop ALL`과 함께 `LEAPMUX_UID` 또는 `LEAPMUX_GID` | `CHOWN`, `SETUID`, `SETGID`에 대한 `--cap-add`. Ubuntu 이미지에는 `DAC_READ_SEARCH`도 필요합니다. |
| `--cap-drop ALL`이고 LeapMux가 `root`로 실행됨 | `--cap-add CHOWN` |

이미지의 사용자는 숫자로 지정되어 있으므로, Kubernetes는 `runAsUser`가 없어도 `runAsNonRoot: true`를 허용합니다.

자체 이미지에서 스크립트로 LeapMux를 시작한다면, 그 스크립트에 `#!/command/with-contenv`를 쓰지 마세요. 이 줄은 `HOME`을 `/root`로 되돌리므로 LeapMux가 파일을 쓸 수 없게 됩니다.

## 문제가 생기면 {#if-something-goes-wrong}

먼저 `docker logs <container>`를 실행하세요. 메시지의 의미는 [서비스와 컨테이너 문제 해결하기](/docs/troubleshooting/services-and-containers/)에서 설명합니다.

## 관련 문서 {#related}

- [운영 환경 점검 목록](/docs/self-hosting/production-checklist/): 팀이 쓰는 Hub에 필요한 것
- [Worker 관리하기](/docs/self-hosting/managing-workers/): 스크립트로 등록하기, Worker의 파일
- [설정](/docs/self-hosting/configuration/): 옵션, 주소, 데이터베이스
