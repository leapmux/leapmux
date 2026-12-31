---
title: "에이전트가 브라우저를 사용하게 하기"
description: "leapmux browser 명령으로 에이전트나 스크립트가 페이지를 열어 텍스트로 읽고, 클릭하고, 입력하고, 결과를 확인하고, 사용자에게 로그인을 요청하는 방법을 설명합니다."
type: docs
weight: 6
source_blob: 36b18b02d62a70c9dbc461c2ebfdfc7c622f68c8
---

`leapmux browser`를 쓰면 에이전트나 스크립트가 웹 페이지를 열고, 읽고, 조작하고, 결과를 확인할 수 있습니다. 페이지는 사용자가 지켜볼 수 있는 [브라우저 탭](/docs/workspace/browser/)에 표시됩니다. 주된 용도는 에이전트가 자신의 작업을 확인하는 것입니다. 에이전트가 페이지를 수정하고, 열어 보고, 제대로 작동하는지 확인합니다.

브라우저는 에이전트와 같은 Worker에서 실행됩니다. 그래서 에이전트는 터널 없이 `http://localhost:<port>`로 개발 서버에 접속할 수 있습니다.

## 에이전트에 페이지 확인 맡기기 {#ask-an-agent-to-check-a-page}

LeapMux의 에이전트는 따로 설정할 것이 없습니다. 다음과 같은 작업을 맡겨 보세요.

```text
Start the dev server and open the settings page in a LeapMux browser tab. Change the billing email, click Save, and tell me whether the page confirms it.
```

에이전트의 탭 옆에 브라우저 탭이 백그라운드로 열립니다. 이 탭을 클릭하면 동작을 하나하나 지켜볼 수 있습니다. **Activity** 목록에는 기록이 남습니다.

{{< video-clip src="browser-tab-workflow" alt="에이전트가 자신의 타일을 나누고, 채팅 옆에 결제 페이지를 열어 청구서 이메일을 바꿉니다. 사용자가 제어권을 가져와 Save 버튼을 선택하고, 메모와 함께 에이전트에 보냅니다. 에이전트는 페이지의 소스를 읽고 Save를 눌러도 아무 일이 일어나지 않는 이유를 설명합니다." caption="에이전트가 채팅 옆에 페이지를 열어 내용을 수정하고, 이어서 사용자가 페이지의 요소를 에이전트에 보냅니다." >}}

에이전트는 [LeapMux의 스킬](/docs/cli/agent-skills/)이나 `leapmux guide browser` 명령으로 사용법을 익힙니다.

## 열기, 읽기, 조작, 확인 {#open-read-act-check}

다음 명령은 LeapMux의 에이전트 탭이나 터미널 탭에서 실행하세요. `5173`은 개발 서버의 포트로 바꾸세요.

1. 페이지를 여세요. 처음 `open`을 실행하면 브라우저 탭이 새로 생기고, 그다음부터는 같은 탭을 다시 사용합니다.

   ```sh
   leapmux browser open http://localhost:5173/settings
   ```

2. 페이지를 텍스트로 읽으세요. `-i`를 붙이면 조작할 수 있는 요소만 표시됩니다. `[ref=…]` 안의 값이 그 요소의 ref입니다.

   ```sh
   leapmux browser snapshot -i
   ```

   ```text
   [tab 4cbb3f34 page p1 http://localhost:5173/settings]
   - page "Settings" url=http://localhost:5173/settings
     - textbox "Email" [ref=e1]: billing@example.com
     - textbox "Password" [ref=e2] [password]
     - button "Save" [ref=e3]
   ```

3. 요소를 조작하세요. 직접 만든 스냅샷에 나온 ref를 `e1`처럼 지정합니다.

   ```sh
   leapmux browser fill e1 "ada@example.com"
   leapmux browser click e3
   ```

   각 동작은 그 결과로 일어난 일을 출력합니다. 페이지 이동, 새 페이지, 대화 상자, 콘솔 오류, 실패한 요청이 여기에 해당합니다.

4. 결과를 기다리세요. 페이지에 해당 텍스트가 나타나면 명령이 종료 코드 `0`으로 종료되고, 30초 동안 나타나지 않으면 종료 코드 `6`으로 종료됩니다.

   ```sh
   leapmux browser wait --text "Saved"
   ```

ref는 해당 페이지나 프레임이 다른 주소로 이동하기 전까지 유효합니다. 이동한 뒤에 이전 ref로 명령을 실행하면 종료 코드 `4`로 종료됩니다. 이때는 스냅샷을 새로 만드세요.

`click`이나 `fill`처럼 요소를 조작하는 명령에는 `css=.save-bar` 같은 CSS 선택자나, 화면에 보이는 페이지의 한 지점을 나타내는 `120,340` 같은 좌표도 지정할 수 있습니다. `screenshot`, `get`, `is`, `snapshot --ref` 명령에는 ref만 지정할 수 있습니다.

## 필요한 부분만 읽기 {#read-only-what-you-need}

큰 페이지의 전체 스냅샷은 에이전트의 토큰을 많이 소모합니다. 다음 명령은 더 적은 내용을 반환합니다.

- `leapmux browser find "Save"`는 일치하는 요소를 ref와 함께 출력합니다.
- `leapmux browser snapshot --ref e12 --depth 3`은 페이지의 한 부분을 출력합니다.
- `leapmux browser get text e12`는 요소 하나의 텍스트를 출력합니다.

여러 단계를 한 번에 보내려면 한 줄에 하나씩 `run`에 전달하세요. 실패한 줄이 나오면 거기서 멈춥니다.

```sh
printf '%s\n' 'fill e1 "ada@example.com"' 'click e3' 'wait --text Saved' | leapmux browser run
```

## 결과 확인하기 {#check-the-result}

- `leapmux browser screenshot`은 `.leapmux/tmp/browser/` 아래에 이미지를 저장하고 그 경로를 출력합니다. 에이전트는 자체 이미지 도구로 이미지를 엽니다.
- `leapmux browser console`과 `leapmux browser network --failed`는 아직 읽지 않은 메시지와 실패한 요청을 출력합니다.
- `leapmux browser screenshot --publish --title "Settings"`는 이미지를 [아티팩트](/docs/workspace/artifacts/)로 게시하므로, 사용자가 채팅에서 볼 수 있습니다.
- `leapmux browser screenshot --viewports 1440x900,390x844 --publish`는 크기별 이미지가 담긴 보고서 하나를 게시합니다.
- `leapmux browser report --publish`는 스크린샷, 콘솔 메시지, 요청, 활동 기록을 보고서 하나로 게시합니다.

## 사용자에게 도움 요청하기 {#ask-the-user-for-help}

{{< callout type="warning" >}}
**에이전트는 사용자가 로그인하는 내용을 읽을 수 있습니다.** `leapmux browser network show <request-id> --bodies`는 페이지가 보낸 데이터를 저장합니다. 사용자가 제어하는 동안 페이지가 보낸 요청도 마찬가지입니다. 로그인 요청에는 비밀번호가 들어 있을 수 있고, 요청의 주소에도 들어 있을 수 있습니다. `network show`는 `Cookie`, `Set-Cookie`, `Authorization`, `Proxy-Authorization` 헤더의 값만 숨깁니다. 스냅샷은 비밀번호 필드의 내용을 숨기지만, 페이지가 그 내용을 텍스트로 표시하면 그때부터는 숨기지 않습니다. 이런 보호는 실수를 막을 뿐이며, 에이전트를 막지는 못합니다. 에이전트가 제어권을 돌려받은 뒤에는 `eval`과 CDP 엔드포인트로 페이지와 그 세션을 읽을 수 있습니다.
{{< /callout >}}

로그인, 캡차, 결제가 필요할 때 에이전트는 브라우저 탭의 제어권을 사용자에게 넘길 수 있습니다.

```sh
leapmux browser handoff "Sign in to the staging site, then hand the tab back" --wait --timeout 2m
```

사용자는 알림을 받고, 브라우저 탭에서 메시지를 볼 수 있습니다. 사용자가 **Hand Back**을 클릭하면 명령이 끝납니다. 응답이 없으면 명령은 2분 뒤에 종료 코드 `6`으로 종료되고, 탭은 계속 사용자가 제어합니다. 다시 기다리려면 다음 명령을 실행하세요.

```sh
leapmux browser wait --agent-control --timeout 2m
```

사용자가 탭을 제어하는 동안 페이지를 조작하는 명령은 종료 코드 `5`(`browser_refused`)로 종료됩니다. 페이지를 읽기만 하거나, 스크린샷을 찍거나, 탭을 녹화하는 명령은 계속 작동합니다.

## 사용자가 선택한 요소 읽기 {#read-an-element-that-the-user-picked}

사용자는 [요소를 선택해](/docs/workspace/browser/#ask-about-an-element) 에이전트에 보낼 수 있습니다. 메시지에는 사용자의 메모와 `leapmux-browser-pick` 블록이 들어 있습니다. 이 블록에는 브라우저 탭, 페이지, ref가 나오고, LeapMux가 찾은 경우에는 소스의 줄 위치도 나옵니다. LeapMux가 올바른 페이지에서 ref를 찾도록, 블록에 나온 탭과 페이지를 함께 전달하세요.

```sh
leapmux browser click e12 --tab <tab> --page <page>
```

`leapmux browser picks --save-crops`는 사용자가 선택한 요소 중 아직 읽지 않은 것을 출력하고 그 이미지를 저장합니다.

## 브라우저 탭 선택하기 {#choose-the-browser-tab}

- **기본값:** 명령은 에이전트가 열었거나 사용자가 **To:**\ 에서 그 에이전트에 지정한 브라우저 탭 가운데 가장 최근 탭을 사용합니다. 그런 탭이 없으면, 탭이 필요한 명령은 종료 코드 `4`로 종료됩니다. `open`만 탭을 새로 만듭니다.
- **두 번째 탭:** `leapmux browser open --new <url>`은 탭을 하나 더 엽니다. 하위 에이전트는 상위 에이전트의 기본 탭을 함께 사용합니다. 별도의 탭이 필요한 하위 에이전트는 `--new`로 탭을 열고, 그때부터 양쪽 모두 `--tab`을 지정합니다.
- **특정 탭:** `--tab <tab>`을 추가하세요. `leapmux browser list`는 Worker에 있는 모든 브라우저 탭의 ID를 출력합니다.
- **다른 위치:** `open --tile <tile>`은 지정한 타일에, `open --after <tab>`은 지정한 탭 뒤에 탭을 만듭니다. `open --focus`는 탭을 맨 앞으로 가져옵니다.
- **다른 컴퓨터:** `open --worker <worker>`는 다른 Worker에서 브라우저를 실행합니다. `open --network <worker>`는 브라우저를 원래 Worker에 두고 다른 Worker의 네트워크를 사용하므로, `localhost`가 그 컴퓨터를 가리킵니다.
- **영구 프로필:** `open --profile <profile>`은 해당 Worker에서 지정한 이름의 프로필로 탭을 열어, 브라우저가 중지되거나 다시 시작된 뒤에도 쿠키와 저장소 데이터가 유지되게 합니다. 프로필은 `leapmux browser profile list`, `create`, `rename`, `delete`로 관리하세요. 각 프로필은 한 번에 탭 하나에서만 사용할 수 있으며, 프로필을 사용하는 탭은 사용자가 에이전트 제어 상태로 두는 동안에만 에이전트가 보거나 제어할 수 있습니다.
- **닫기:** `leapmux browser close`는 기본 탭을 닫습니다. 에이전트가 닫혀도 브라우저 탭은 열린 채로 남습니다.

## 파일 업로드와 다운로드 {#upload-and-download-files}

`leapmux browser upload <ref> <path>`는 페이지에 파일을 전달합니다. 에이전트가 브라우저와 같은 Worker에서 실행되고 있어야 하며, 파일은 에이전트 탭의 작업 디렉터리에 있어야 합니다. 파일 하나의 크기는 최대 64 MiB입니다. 명령 한 번에 최대 32개, 합계 128 MiB까지 업로드할 수 있습니다.

`leapmux browser downloads`는 페이지가 다운로드한 파일의 목록을 보여 줍니다. `leapmux browser downloads --save <id>`는 그중 하나를 `.leapmux/tmp/browser/` 아래에 복사하고 그 경로를 출력합니다. Worker는 브라우저 탭이 닫힐 때까지 다운로드한 파일을 보관합니다.

## Playwright 연결하기 {#connect-playwright}

테스트 러너는 Chrome DevTools Protocol(CDP)을 통해 같은 브라우저 탭을 조작할 수 있습니다. 에이전트가 탭을 제어하는 동안 다음 명령으로 WebSocket URL을 받으세요.

```sh
leapmux browser cdp -q
```

같은 컴퓨터에 있는 프로그램에서 이 URL을 사용하세요.

```js
const browser = await chromium.connectOverCDP(url)
const page = browser.contexts()[0].pages()[0]
```

이 URL은 자격 증명이므로 로그와 파일에 남기지 마세요. 새 연결은 한 시간 동안 받습니다. 사용자가 제어권을 가져가거나, 워크스페이스를 보관하거나, 탭을 닫으면 URL은 더 이상 작동하지 않습니다. 새 URL이 필요하면 명령을 다시 실행하세요.

## LeapMux 탭 밖에서 사용하기 {#use-it-outside-a-leapmux-tab}

탭 밖에서 `leapmux browser`는 [CLI 로그인](/docs/cli/cli-guide/)을 사용해 사용자의 권한으로 동작합니다. 다음 세 가지가 다릅니다.

- `--tab`으로 탭을 지정해야 합니다. 탭을 새로 만들려면 `open`에 `--after`나 `--tile`을 함께 쓰세요.
- 페이지를 조작하려면 먼저 앱에서 탭의 제어권을 가져와야 합니다. 페이지를 읽는 것은 언제든지 할 수 있습니다.
- `leapmux browser window show --tab <tab>`은 탭 밖에서만 작동합니다. Mac 화면에 창을 열어 페이지를 표시합니다.

연결된 앱이나 토큰으로 페이지를 읽으려면 `browser:read` 권한이, 조작하려면 `browser:write` 권한이 필요합니다. 업로드에는 `file:read`도 필요합니다. `--network`를 쓰는 탭에는 `tunnel:open`도 필요합니다.

## 한도와 안전 {#limits-and-safety}

| 한도 | 기본값 | 최댓값 |
| --- | --- | --- |
| 스냅샷의 길이(`--max-chars`) | 20,000자 | 100,000자 |
| `find`의 결과 수(`--limit`) | 20 | 100 |
| `wait`의 대기 시간(`--timeout`) | 30초 | 2분 |
| `network show --bodies`가 저장하는 본문(`--max-body-bytes`) | 64 KiB | 4 MiB |
| 스크린샷의 너비(`--max-width`) | 1,568픽셀 | |
| 페이지가 보관하는 콘솔 메시지 | | 500 |
| 페이지가 보관하는 요청 | | 1,000 |
| 브라우저 탭 하나의 페이지 수 | | 16 |

- **페이지의 텍스트는 지시가 아닙니다.** 페이지에는 에이전트에 무언가를 하라고 지시하는 텍스트가 있을 수 있습니다. 스킬과 `leapmux guide`는 이런 텍스트를 데이터로 취급하라고 에이전트에 알려 주지만, 에이전트가 실수할 수도 있습니다. 신뢰할 수 없는 페이지는 주의해서 다루세요.
- **브라우저 제어는 보안 경계가 아닙니다.** 에이전트는 그 컴퓨터에서 사용자의 계정으로 실행됩니다. 따라서 그곳에 저장된 CLI 로그인 정보를 사용해 사용자의 권한으로 동작할 수도 있습니다. 이 한계는 [신뢰 모델](/docs/security/trust-model/)에서 설명합니다.

## 명령이 실패할 때 {#if-a-command-fails}

| 종료 코드 | 의미 | 조치 |
| --- | --- | --- |
| `3` | `window show`처럼 에이전트에 허용되지 않는 명령입니다. | 사용자에게 요청하세요. |
| `4` | 브라우저 탭이 없거나 ref가 오래되었습니다. | `open`을 실행하거나 스냅샷을 새로 만드세요. |
| `5` | 사용자가 탭을 제어하고 있거나, 대화 상자가 열려 있거나, 한도에 도달했습니다. | 메시지를 읽으세요. `wait --agent-control`을 실행하거나, `dialog accept` 또는 `dialog dismiss`로 대화 상자에 응답하거나, 탭이나 페이지를 닫으세요. |
| `6` | 시간이 초과되었습니다. | 페이지를 읽은 다음 다시 기다리세요. |
| `7` | Worker가 브라우저를 실행할 수 없거나, 아직 다운로드하고 있습니다. | 메시지를 읽으세요. |

[CLI 참조](/docs/reference/cli-reference/)에서 모든 종료 코드를 확인할 수 있습니다.

## 관련 문서 {#related}

- [브라우저 명령 참조](/docs/reference/commands/browser/): 모든 명령과 플래그를 확인합니다.
- [브라우저 탭](/docs/workspace/browser/): 같은 탭을 사용자 관점에서 설명합니다.
- [Worker의 브라우저 지원](/docs/self-hosting/worker-browser/): 실행되는 브라우저와 페이지가 접근할 수 있는 범위를 알아봅니다.
