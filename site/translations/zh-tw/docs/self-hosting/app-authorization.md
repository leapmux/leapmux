---
title: "應用程式授權"
description: "註冊會向使用者要求 LeapMux Hub 存取權的程式、選擇該程式可以要求的權限、為其擔保，並在不再信任時將其淘汰。"
type: docs
weight: 10
source_blob: d44b1225168391e90b76bedfef26a345caee0c56
---

本頁說明管理員如何為 Hub 上的所有人註冊應用程式、如何限制應用程式，以及如何終止應用程式的存取權。應用程式是在使用者允許後，使用該使用者帳號的程式。`leapmux` 命令與 LeapMux Desktop 也以這種方式運作。

- 若要為您自己的帳號允許應用程式或中斷其連結，請參閱[帳號與已連結的應用程式](/docs/preferences/account/#connected-apps)。
- 若要撰寫應用程式，請參閱[以 LeapMux 為基礎開發應用程式](/docs/guides/build-an-app/)。
- 若要讓使用者以 GitHub 或公司帳號登入，請參閱[登入提供者](/docs/self-hosting/sign-in-providers/)。

## 誰可以註冊應用程式 {#who-can-register-an-app}

| 註冊類型 | 誰可以建立 | 誰可以查看並允許該應用程式 |
| --- | --- | --- |
| 私人 | 所有人，在 **Preferences → Apps** 中 | 僅限註冊該應用程式的人 |
| 適用於整個 Hub | 管理員，在 **Preferences → Administration → Hub-Wide Apps** 中 | Hub 上的所有人 |

對其他人而言，私人應用程式並不存在。Hub 不會列出該應用程式，而前往該應用程式的連結會顯示與未知應用程式相同的訊息。

## 為所有人註冊應用程式 {#register-an-app-for-everybody}

1. 開啟 **Preferences → Administration → Hub-Wide Apps**，然後按一下 **Register a Hub-Wide App**。
2. 輸入應用程式要求存取權時向使用者顯示的名稱。
3. 輸入重新導向位址，每行一個。Hub 只會將使用者導回這些位址。如需相關規則，請參閱 [OAuth API](/docs/reference/oauth-api/#redirect-addresses)。
4. 選擇類型。**Public** 適用於使用者自行安裝的程式。**Confidential** 適用於能夠保管機密資訊的伺服器。
5. 選擇應用程式可以要求的權限。當某個權限包含另一個權限時，表單也會選取並鎖定另一個權限。若要移除另一個權限，請先取消選取包含該權限的權限。
6. 按一下 **Register**。對於 Confidential 應用程式，請立即複製密鑰，然後按一下 **Done**。Hub 無法再次顯示該密鑰。

應用程式會出現在清單中，並顯示其用戶端 ID。請將此 ID 提供給開發人員。若要在日後變更應用程式，請按一下旁邊的 **Edit**。

使用命令也可以執行相同的操作：

```bash
leapmux admin app register "Release board" \
  --redirect-uri https://board.example.com/callback \
  --scope "workspace:read worker:read" \
  --type confidential
```

{{< screenshot src="preferences-apps" alt="Preferences 的 Apps 類別：已連結的應用程式清單是空的，App registrations 下方有 3 個內建應用程式。每個應用程式都會顯示徽章、用戶端 ID、權限與按鈕。" caption="每項註冊都會顯示其權限，以及是否有管理員為其擔保。" >}}

## 權限 {#permissions}

應用程式的註冊與每位使用者的同意，都各自包含一組權限。註冊中的權限是上限。使用者會看到應用程式要求的權限，且只能全部允許或全部拒絕。

- **權限絕不會賦予額外的權利。**\ 應用程式能執行的操作，不會超出允許該應用程式的使用者本身能執行的範圍。
- **縮小上限會立即生效。**\ 當您從註冊中移除某個權限時，所有現有的認證資訊都會在下一次請求時失去該權限。當您重新加入該權限時，原本擁有該權限的認證資訊會重新取得該權限。
- **以 `admin:` 開頭的權限**在註冊與允許時都需要管理員：註冊應用程式的人與允許應用程式的人都必須是管理員。
- **有些操作，應用程式無論擁有哪些權限都無法執行。**\ 如需清單，請參閱[應用程式絕對無法執行的操作](/docs/security/authentication/#what-an-app-can-never-do)。

下表列出應用程式要求存取權時使用者看到的文字。這些權限大多透過加密連線作用於 Worker。若要了解應用程式可以透過一般 HTTPS 請求使用哪些權限，請參閱[以 LeapMux 為基礎開發應用程式](/docs/guides/build-an-app/#what-works-over-https)。

| 權限 | 同意頁面上的文字 | 包含的權限 |
| --- | --- | --- |
| `account:read` | Read your profile: your username, your email address and whether you are an administrator.（讀取您的個人資料：使用者名稱、電子郵件地址，以及您是否為管理員。） | |
| `account:write` | Change your profile and your account settings, including your password.（變更您的個人資料與帳號設定，包括密碼。） | `account:read` |
| `workspace:read` | Read your workspaces, your tabs and your layout.（讀取您的工作空間、分頁與版面配置。） | `worker:read` |
| `workspace:write` | Create, rename, move and close your workspaces and tabs. Closing a tab stops its agent or terminal.（建立、重新命名、移動與關閉您的工作空間與分頁。關閉分頁會停止其代理程式或終端機。） | `workspace:read` |
| `worker:read` | List your workers with their system information and their SSH machines, and connect to one.（列出您的 Worker 及其系統資訊與 SSH 機器，並連線至其中一個 Worker。） | |
| `worker:admin` | Rename and deregister your workers, and manage the keys that let a machine join.（重新命名與取消註冊您的 Worker，並管理讓機器加入的金鑰。） | `worker:read` |
| `worker:setup` | Inspect and update command-line tools, shell startup files and agent skills on your workers.（檢查並更新您 Worker 上的命令列工具、shell 設定檔與代理程式技能。） | `worker:read` |
| `worker:exec` | Run arbitrary commands on your machines without opening a terminal.（不開啟終端機，直接在您的機器上執行任意命令。） | `worker:read` |
| `agent:read` | Read your coding-agent sessions, including every message in them.（讀取您的程式開發代理程式工作階段，包括其中的每則訊息。） | `worker:read` |
| `agent:write` | Send prompts to your coding agents and answer their permission requests.（傳送提示詞給您的程式開發代理程式，並回應其權限要求。） | `agent:read` |
| `memory:read` | Read the shared memory of your agents, including its instructions and roles.（讀取您代理程式的共享記憶，包括其中的指示與角色。） | `worker:read` |
| `memory:write` | Change the shared memory of your agents, including the instructions that every agent follows on all your machines.（變更您代理程式的共享記憶，包括您所有機器上每個代理程式都會遵循的指示。） | `memory:read` |
| `automation:read` | Read your Automations, their events and their runs.（讀取您的自動化、其事件與其執行。） | `worker:read` |
| `automation:write` | Create and change Automations. They start agents and run commands on your machines later, also when this app is not connected.（建立與變更自動化。這些自動化之後會在您的機器上啟動代理程式並執行命令，即使此應用程式未連線也是如此。） | `automation:read`、`worker:exec` |
| `automation:fire` | Start your automations through their Doorbell endpoints.（透過其 Doorbell 端點啟動您的自動化。） | |
| `automation:deposit` | Send sealed events to your automations.（向您的自動化傳送密封事件。） | |
| `artifact:read` | Read your saved artifacts and their revision history.（讀取您儲存的 artifact 及其修訂歷程記錄。） | `worker:read` |
| `artifact:write` | Publish, revise, link, hide, or restore your saved artifacts, and open or close artifact viewer tabs.（發布、修訂、連結、隱藏或還原您儲存的 artifact，以及開啟或關閉 artifact 檢視器分頁。） | `artifact:read` |
| `terminal:read` | Read the output of your terminal sessions.（讀取您的終端機工作階段輸出。） | `worker:read` |
| `terminal:write` | Open and control your terminal sessions, including running arbitrary commands.（開啟並控制您的終端機工作階段，包括執行任意命令。） | `terminal:read`、`worker:exec` |
| `file:read` | Browse and read files on your machines.（瀏覽並讀取您機器上的檔案。） | `worker:read` |
| `file:write` | Create and replace files on your machines.（在您的機器上建立與取代檔案。） | `file:read` |
| `git:read` | Read the git state of your repositories: status, branches, diffs and history.（讀取您儲存庫的 git 資訊：狀態、分支、差異與歷程記錄。） | `worker:read` |
| `git:write` | Commit, push, and create or delete branches in your repositories.（在您的儲存庫中提交、推送，以及建立或刪除分支。） | `git:read` |
| `tunnel:open` | Open network connections from inside your private network to any address it can reach.（從您的私人網路內部建立網路連線，連往該網路可存取的任何位址。） | `worker:read` |
| `browser:read` | See the pages in your browser tabs, including their text, screenshots, console messages and network requests.（查看您瀏覽器分頁中的頁面，包括文字、螢幕擷取畫面、主控台訊息與網路請求。） | `worker:read` |
| `browser:write` | Take control of your browser tabs, open pages, click, type, upload files and run scripts in them.（取得您瀏覽器分頁的控制權，並在其中開啟頁面、點擊、輸入文字、上傳檔案與執行指令碼。） | `browser:read` |
| `computer:read` | See your desktop screens, window and accessibility metadata, recordings, and Computer Use audit logs on opted-in Workers.（查看已選擇啟用的 Worker 上的桌面畫面、視窗與輔助使用中繼資料、錄影，以及 Computer Use 稽核記錄。） | `worker:read` |
| `computer:write` | Click and type, start programs, and control applications on opted-in Workers.（在已選擇啟用的 Worker 上點擊、輸入文字、啟動程式，並控制應用程式。） | `computer:read` |
| `computer:admin` | Change Computer Use policy settings, such as mode restrictions and the stop shortcut, within your local opt-in limit.（在您本機選擇啟用的限制內，變更 Computer Use 原則設定，例如模式限制與停止快速鍵。） | `computer:write` |
| `admin:read` | Read this hub's administration: every account, setting, worker and credential.（讀取此 Hub 的管理資料：所有帳號、設定、Worker 與認證資訊。） | |
| `admin:users` | Administer every account on this hub, including resetting passwords.（管理此 Hub 上的所有帳號，包括重設密碼。） | `admin:read` |
| `admin:settings` | Change this hub's settings, including its security policy and its sign-in providers.（變更此 Hub 的設定，包括安全性原則與登入提供者。） | `admin:read` |
| `admin:workers` | Administer every worker on this hub.（管理此 Hub 上的所有 Worker。） | `admin:read` |
| `admin:apps` | Register, edit, vouch, retire and delete the hub's app registrations.（註冊、編輯、擔保、淘汰與刪除此 Hub 的應用程式註冊。） | `admin:read` |

`worker:exec`、`terminal:write`、`agent:write`、`automation:write`、`file:write`、`browser:write`、`computer:write`、`computer:admin` 與 `worker:setup` 可讓應用程式以 Worker 帳號所擁有的權限在機器上執行操作。`file:write` 也是其中之一，因為應用程式可以寫入您的 shell 會執行的檔案。`automation:write` 在應用程式中斷連線後仍可啟動代理程式並執行命令。`computer:read`、`computer:write` 與 `computer:admin` 絕不包含在預設權限集中，且必須在 Worker 機器上於本機明確選擇啟用。如果應用程式只需要執行命令，請選擇 `worker:exec`，因為此權限不會提供終端機的存取權。`memory:write` 本身不會執行任何內容，但您的代理程式會遵循這類應用程式所撰寫的指示。

[瀏覽器分頁](/docs/cli/agent-browser/)中的兩種操作需要第二個權限：上傳 Worker 的檔案需要 `file:read`，使用其他 Worker 的網路則需要 `tunnel:open`。

## 為應用程式擔保 {#vouch-for-an-app}

{{< screenshot src="oauth-consent" alt="名為 Deploy Bot 的應用程式的 Authorize an unverified app? 頁面。頁面顯示紅色警告、帳號、應用程式要返回的位址，以及附有核取記號的權限清單。按鈕為 Deny 與 Allow。" caption="沒有人為應用程式擔保時，使用者看到的畫面。" >}}

每項新註冊都是未驗證狀態。此時，同意頁面會顯示警告，且不會顯示應用程式的圖示。當您知道應用程式由誰營運，以及應用程式的用途時，請按一下旁邊的 **Vouch**，或執行：

```bash
leapmux admin app verify <client-id>
```

警告會消失，應用程式清單則會顯示由誰擔保。若要撤回擔保，請按一下 **Withdraw Vouch**，或執行 `leapmux admin app unverify <client-id>`。

## 允許應用程式要求權限提升 {#let-an-app-ask-for-elevation}

敏感操作需要[權限提升](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)，也就是使用者在瀏覽器中再次證明身分。新的應用程式預設無法要求權限提升。如果受信任的應用程式需要，請按一下 **Allow Step-Up**，或執行：

```bash
leapmux admin app allow-elevation <client-id>
```

{{< callout type="warning" >}}
使用者確認後，應用程式可以在 {{< duration elevation-window >}}內將其所有權限用於敏感操作。每次使用都會延長時間，總計最多 {{< duration elevation-cap >}}。如果同時擁有 `account:write`，則包括變更密碼。
{{< /callout >}}

若要撤回，請使用 **Refuse Step-Up** 或 `leapmux admin app deny-elevation <client-id>`。這也會在應用程式的下一次請求時，結束進行中的權限提升。

## 終止應用程式的存取權 {#end-an-app}

- **Retire**（淘汰）會終止註冊，並使 Hub 上所有使用者在該註冊下的所有認證資訊失效。當您不再信任應用程式時，請使用此操作。此操作不需要權限提升，因此可以立即執行。

  ```bash
  leapmux admin app revoke <client-id>
  ```

- **Delete**（刪除）會完全移除註冊。此操作只能透過命令執行，且僅適用於從未取得認證資訊的應用程式：

  ```bash
  leapmux admin app delete <client-id>
  ```

您無法淘汰、刪除或編輯 3 個內建應用程式：`leapmux` 命令、LeapMux Desktop，以及持有 `leapmux admin api-token issue` 所核發權杖（token）的應用程式。您只能變更這些應用程式是否可以要求權限提升。

## 允許應用程式自行註冊 {#let-apps-register-themselves}

有些程式會自行向 Hub 註冊（RFC 7591）。此功能預設停用，因為啟用後，任何能存取 Hub 的人都可以建立名稱看似值得信任的應用程式。如果您需要此功能，請將其啟用：

```bash
leapmux admin settings set open_app_registration true
```

自行註冊的應用程式對所有人都可見。應用程式一開始是未驗證狀態，無法要求 `admin:` 權限，而且在管理員允許之前，也無法要求權限提升。

## Solo 模式 {#solo-mode}

在 Solo 模式下，應用程式同樣只會取得您允許的權限。但是，在同一台電腦上以您的作業系統帳號執行的程式不需要權限，並擁有[完整存取權](/docs/security/trust-model/#solo-mode)。

## 相關頁面 {#related}

- [OAuth API](/docs/reference/oauth-api/)：請求與回應的規格。
- [登入與權限提升](/docs/security/authentication/)說明各種認證資訊的有效期間，[終止存取權](/docs/security/end-access/)則說明如何終止存取權。
- [`leapmux admin app`](/docs/reference/commands/admin/#leapmux-admin-app-register)：所有旗標的清單。
