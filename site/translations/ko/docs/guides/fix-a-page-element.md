---
title: "페이지 요소를 선택해 고치기"
description: "에이전트 옆에 개발 서버를 열고, 잘못된 버튼이나 텍스트를 클릭한 다음, 메모, 소스 줄, 이미지와 함께 에이전트에 보내는 방법을 설명합니다."
type: docs
weight: 3
source_blob: 223f1f250e527916a09b8860d0e471bd6730ff15
---

페이지의 버튼이 작동하지 않는데, 어느 파일에서 그 버튼을 렌더링하는지 모를 때가 있습니다. 이 가이드에서는 버튼을 클릭해 에이전트에 보내는 방법을 설명합니다. 에이전트는 요소와 그 이미지를 받고, 대부분의 경우 소스 파일과 줄도 함께 받습니다.

## 시작하기 전에 {#before-you-begin}

- `npm run dev` 등으로 개발 서버를 시작하는 웹 프로젝트.
- 그 프로젝트의 폴더에서 작업하는 에이전트. [에이전트 시작하기](/docs/agents/start-an-agent/)를 참고하세요.

## 요소를 에이전트에 보내기 {#send-the-element-to-the-agent}

1. 탭 표시줄에서 **New Terminal**을 클릭하고, 프로젝트의 폴더에서 터미널을 연 다음, 개발 서버를 시작하세요. `5173` 같은 포트 번호를 기억해 두세요.
2. 탭 표시줄에서 **New Browser**를 클릭하거나 `⇧⌘B` / `Ctrl+Shift+B`를 누르세요. **URL**에 포트 번호를 입력하고 **Open**을 클릭하세요. 페이지가 나타납니다. 브라우저는 에이전트가 있는 컴퓨터에서 실행되므로, 원격 컴퓨터에서도 똑같이 작동합니다.
3. 도구 모음에서 **Select Element** 아이콘을 클릭하거나 `⇧⌘E` / `Ctrl+Shift+E`를 누르세요.
4. 잘못된 요소를 클릭하세요. **Element** 상자가 열리고 요소의 이름, 소스 줄, 이미지가 표시됩니다.
5. 무엇이 잘못되었는지 적으세요. 예를 들면 다음과 같습니다.

   ```text
   Save does nothing after I change the billing email. Find the reason and correct it.
   ```

6. **To:** 메뉴에서 에이전트를 선택하고 **Send**를 클릭하세요. 에이전트의 탭이 열리고 에이전트가 작업을 시작합니다. 에이전트가 이미 작업 중일 때, 턴이 끝난 뒤에 요소를 보내려면 **Queue**를 선택하고 진행 중인 턴에 추가하려면 **Steer**를 선택하세요.

{{< screenshot src="browser-pick-popover" alt="Save 버튼 위에 열린 Element 상자. 버튼의 이름, 소스 줄 src/SaveBar.tsx:8, 버튼의 이미지, 메모, To 메뉴, Send 버튼이 표시됩니다." caption="에이전트는 요소, 소스 줄, 이미지, 메모를 받습니다." >}}

## 수정 결과 확인하기 {#check-the-correction}

1. 브라우저 탭으로 돌아가세요. 대부분의 개발 서버는 파일이 변경되면 페이지를 다시 로드합니다. 그렇지 않으면 **Reload**를 클릭하세요.
2. 요소를 다시 사용해 보세요. 여전히 잘못되었다면 한 번 더 선택하고, 지금 무엇이 보이는지 에이전트에 알려 주세요.
3. 에이전트가 페이지를 직접 테스트하게 하려면 **Hand Back**을 클릭하세요. 그러면 페이지 위의 줄에 **Agents control this browser**가 표시됩니다. 에이전트에 요소를 클릭하고 결과를 알려 달라고 요청하세요.

## 모든 과정을 에이전트에 맡기기 {#let-the-agent-do-all-of-it}

[Agent Skills](/docs/cli/agent-skills/)가 설치된 에이전트는 페이지를 열고, 문제를 찾고, 자신이 수정한 결과를 확인할 수 있습니다. 다음 메시지를 보내세요.

```text
/leapmux Start the dev server, and open it in a browser tab of LeapMux. Change the billing email and click Save. Find out why nothing happens, correct it, and check the page again.
```

## 명령줄에서 {#from-the-command-line}

다음 명령은 LeapMux의 터미널 탭에서 실행하세요. `5173`은 실제로 사용하는 포트 번호로 바꾸세요. 첫 번째 명령은 새 브라우저 탭에서 페이지를 엽니다.

```sh
leapmux browser open http://localhost:5173 --focus
```

이 탭에서 3단계와 4단계처럼 요소를 선택하세요. 페이지 위의 줄에 에이전트가 브라우저를 제어한다고 표시되어 있으면, 요소를 선택할 수 있도록 LeapMux가 제어권을 가져옵니다. 그런 다음 터미널 탭으로 돌아가세요. 다음 명령은 선택한 요소를 출력하고 이미지를 파일로 저장합니다.

```sh
leapmux browser picks --all --save-crops
```

페이지에서 클릭하고, 입력하고, 확인하는 명령은 [에이전트가 브라우저를 사용하게 하기](/docs/cli/agent-browser/)에 나와 있습니다.

## 소스 줄이 표시되는 경우 {#when-the-source-line-appears}

LeapMux는 페이지의 개발 빌드에서 소스 파일과 줄을 읽습니다.

- **React와 Svelte:** 따로 설정할 필요가 없습니다.
- **Vue:** LeapMux가 파일을 표시합니다. 줄도 표시하려면 `vite-plugin-vue-inspector`를 추가하세요.
- **Solid:** `solid-devtools`를 추가하세요.
- **그 밖의 페이지:** 요소나 그 요소를 감싼 요소에 `data-source-loc="src/SaveBar.tsx:8"` 같은 속성을 넣으세요.

파일은 브라우저 탭의 폴더 안에 있어야 하며, `node_modules` 안에 있으면 안 됩니다. 파일 앞의 `≈` 기호는 줄 번호가 최신이 아닐 수 있다는 뜻입니다.

## 문제가 생기면 {#if-something-goes-wrong}

- **상자에 소스 줄이 표시되지 않는 경우:** 페이지가 개발 빌드가 아니거나, 프레임워크에 [플러그인이 필요합니다](#when-the-source-line-appears). 그래도 에이전트는 이름과 HTML로 요소를 찾을 수 있습니다.
- **페이지가 열리지 않는 경우:** 개발 서버가 브라우저와 같은 컴퓨터에서 실행되는지 확인하세요. **URL**을 비워 두고 **Open**을 클릭하면 그 컴퓨터의 서버가 표시됩니다.
- **페이지가 클릭에 반응하지 않는 경우:** 에이전트가 페이지를 제어하고 있습니다. **Take Control**을 클릭하세요.

## 다음 단계 {#next-steps}

- [변경 사항을 검토하고 의견 보내기](/docs/guides/review-a-change/): 커밋하기 전에 수정된 내용을 읽습니다.
- [브라우저 탭](/docs/workspace/browser/): 로그인하고, 휴대폰 레이아웃을 테스트하고, 탭을 녹화합니다.
