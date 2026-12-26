---
title: "疑難排解"
description: "找到您在畫面上看到的情況，執行不會變更任何內容的檢查，再前往提供解決方法的頁面。本頁也說明記錄檔的位置，以及如何回報問題。"
type: docs
weight: 10
sidebar:
  open: false
source_blob: 4a317fad0aa19db18c8896a0ec578f22e352d60f
---

請在下列其中一個表格中找到您看到的情況，並執行旁邊列出的檢查。接著按一下該情況，即可開啟對應的解決方法。這些檢查都不會變更您的環境。

## 最常見的問題 {#the-most-frequent-problems}

這些檢查不需要使用 `leapmux` 命令。

| 看到的情況 | 優先檢查 |
| --- | --- |
| [啟動器顯示「No agents available」，或未列出您的代理程式](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | 在 LeapMux 中開啟終端機分頁，並在其中啟動您的代理程式，例如執行 `claude`。 |
| [關閉視窗後，代理程式停止執行](/docs/troubleshooting/desktop-app/#my-agents-stopped-when-i-closed-the-window) | **Preferences → Desktop** 中的 **Menu bar icon**（macOS）或 **Tray icon** 是否已啟用？ |
| [傳送訊息後，代理程式沒有任何動作](/docs/troubleshooting/agents-and-terminals/#my-message-waits-and-the-agent-does-nothing) | 查看 composer（聊天的訊息輸入框）上方。代理程式是否正在向您提問，或佇列是否已暫停？ |
| [**Workers** 區段中的機器顯示紅點](/docs/troubleshooting/workers-and-network/#a-machine-shows-offline) | 機器是否已開機、處於喚醒狀態，並已連線至網路？ |
| [LeapMux Desktop 無法連線](/docs/troubleshooting/desktop-app/) | 查看 **Connect** 按鈕下方的訊息。 |

## 尋找對應的頁面 {#find-the-right-page}

```mermaid
flowchart TD
  Open{"LeapMux 是否能開啟？"}
  Open -- "否，桌面應用程式無法開啟" --> Desktop["LeapMux Desktop"]
  Open -- "否，網頁無法開啟" --> Services["服務與容器"]
  Open -- "無法登入" --> Auth["登入與資料"]
  Open -- "是" --> Machine{"機器是否已連線？"}
  Machine -- "否" --> Network["機器與網路"]
  Machine -- "是" --> What{"哪個部分無法正常運作？"}
  What -- "代理程式或終端機" --> Agents["代理程式與終端機"]
  What -- "artifact 或其預覽" --> Artifacts["Artifact"]

  click Desktop "/docs/troubleshooting/desktop-app/"
  click Services "/docs/troubleshooting/services-and-containers/"
  click Auth "/docs/troubleshooting/auth-and-data/"
  click Network "/docs/troubleshooting/workers-and-network/"
  click Agents "/docs/troubleshooting/agents-and-terminals/"
  click Artifacts "/docs/troubleshooting/artifacts/"
```

左側邊欄的 **Workers** 區段中，綠點表示該機器已連線。

## 確認要檢查哪一台機器 {#know-which-machine-to-check}

LeapMux 有 3 個元件，可以分別在 3 台不同的電腦上執行。只有在正確的電腦上檢查才有效。

| 元件 | 作用 | 執行位置 |
| --- | --- | --- |
| 應用程式 | 顯示您的分頁 | 您面前的電腦或手機 |
| Worker | 執行您的代理程式與終端機 | 存放程式碼的機器 |
| Hub | 連接應用程式與 Worker，並保存您的帳號 | 伺服器 |

以 Solo 模式使用 LeapMux Desktop，或使用 `leapmux up` 時，這 3 個元件都在同一台電腦上執行。

如果您已有 [`leapmux` 命令](/docs/cli/cli-guide/)，請先在您面前的電腦上執行 `leapmux doctor`。此命令會檢查 Hub、您的登入狀態、各台機器的金鑰，以及每台已連線的機器。LeapMux 的終端機分頁已經提供此命令，但 LeapMux Desktop 的 `.AppImage` 版本除外。

`leapmux doctor` 可能會輸出「no local daemon running」。如果您使用 LeapMux Desktop，或您的 Hub 在另一台電腦上執行，這是正常現象。

## LeapMux Desktop {#leapmux-desktop}

請在執行此應用程式的電腦上進行下列檢查。如需所有解決方法，請參閱[解決 LeapMux Desktop 問題](/docs/troubleshooting/desktop-app/)。

| 看到的情況 | 優先檢查 |
| --- | --- |
| [應用程式無法開啟](/docs/troubleshooting/desktop-app/#leapmux-desktop-does-not-open) | 在 macOS 與 Linux 上，從終端機啟動應用程式，並查看其輸出。 |
| [**Connect** 無法使用，且應用程式要求「完全取用磁碟」（Full Disk Access）權限](/docs/troubleshooting/desktop-app/#the-start-screen-asks-for-full-disk-access-macos) | 開啟「系統設定」→「隱私權與安全性」→「完全取用磁碟」（System Settings → Privacy & Security → Full Disk Access）。LeapMux Desktop 是否已啟用？ |
| [「the data directory is in use by another instance」](/docs/troubleshooting/desktop-app/#the-start-screen-says-the-data-directory-is-in-use-by-another-instance) | `leapmux daemon solo status` |
| [「cannot reach Hub」](/docs/troubleshooting/desktop-app/#the-start-screen-says-cannot-reach-hub) | 在網頁瀏覽器中開啟相同的位址。 |
| [應用程式開啟時連線至錯誤的 Hub](/docs/troubleshooting/desktop-app/#the-app-opens-in-the-wrong-mode-or-with-the-wrong-hub) | 在登入頁面上，查看「Hub:」後面的位址。 |
| [Linux 上沒有系統匣圖示](/docs/troubleshooting/desktop-app/#the-tray-icon-does-not-appear-on-linux) | 查看 **Preferences → Desktop** 中 **Tray icon** 下方的訊息。 |
| [您自己的終端機找不到 `leapmux`](/docs/troubleshooting/desktop-app/#a-terminal-says-that-leapmux-is-not-found) | 在 macOS 上，查看 **Preferences → Developer Tools** 中的 **Terminal** 欄。這台電腦的開關是否已啟用？ |

## 代理程式與終端機 {#agents-and-terminals}

如需所有解決方法，請參閱[解決代理程式與終端機問題](/docs/troubleshooting/agents-and-terminals/)。

| 看到的情況 | 優先檢查 | 檢查位置 |
| --- | --- | --- |
| [啟動器中缺少某個代理程式](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher) | `leapmux agent providers --worker name:<worker>` | 任何已登入的電腦 |
| [代理程式無法啟動](/docs/troubleshooting/agents-and-terminals/#the-agent-fails-to-start) | 在終端機分頁中啟動相同的代理程式，並查看其錯誤訊息。 | 執行該代理程式的機器 |
| [傳送給 ZCode 的第一則訊息失敗](/docs/troubleshooting/agents-and-terminals/#the-first-message-to-zcode-fails) | 開啟 ZCode 桌面應用程式。您是否已在其中登入？ | 執行該代理程式的機器 |
| [命令或 API 金鑰在您的終端機中可以使用，但在代理程式中無法使用](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent) | 在 LeapMux 的新終端機分頁中執行該命令。 | 執行該代理程式的機器 |
| [分頁消失](/docs/workspace/tabs/#a-tab-is-gone) | 開啟分頁列的箭頭選單。是否可以按一下 **Reopen Closed Tab**？ | 應用程式 |
| [終端機不接受輸入，並顯示「Press Enter to restart」](/docs/troubleshooting/agents-and-terminals/#a-terminal-takes-no-input-and-shows-press-enter-to-restart) | shell 已結束。查看該訊息上方的內容。 | 應用程式 |
| [啟動器中缺少您的 shell](/docs/troubleshooting/agents-and-terminals/#my-shell-does-not-appear-in-the-launcher) | `leapmux terminal shells --worker name:<worker>` | 任何已登入的電腦 |
| [`leapmux` 顯示「no Hub selected」](/docs/troubleshooting/agents-and-terminals/#leapmux-says-no-hub-selected) | `leapmux whoami` | 出現錯誤的分頁或終端機 |
| [「This Worker cannot run a browser」](/docs/self-hosting/worker-browser/) | 查看分頁中此訊息下方的原因。 | 應用程式 |

## 機器與網路 {#machines-and-network}

如需所有解決方法，請參閱[解決機器與網路問題](/docs/troubleshooting/workers-and-network/)。

機器離線時，請依下列順序進行檢查。請將 `https://hub.example.com` 取代為您的 Hub 位址。

1. 在任何已登入的電腦上，`leapmux worker list` 會顯示 Hub 看得到哪些機器。
2. 在該機器上，`leapmux daemon worker status` 會顯示 Worker 是否正在執行，以及是否已註冊。
3. 在該機器上，`leapmux daemon worker logs -n 100` 會顯示 Worker 無法連線的原因。
4. 在該機器上，`curl -sI https://hub.example.com/` 會顯示 Hub 是否有任何回應。

如果機器是透過 SSH 新增的，請在已登入的電腦上執行 `leapmux ssh list`，以取代第 2 項與第 3 項檢查。接著請參閱[機器無法透過 SSH 連線](/docs/troubleshooting/workers-and-network/#a-machine-does-not-connect-over-ssh)。

| 看到的情況 | 優先檢查 | 檢查位置 |
| --- | --- | --- |
| [Hub 拒絕註冊金鑰](/docs/machines/outbound-worker/#when-registration-fails) | `leapmux admin worker reg-key list` | 管理員的電腦 |
| [「Worker public key changed」](/docs/troubleshooting/workers-and-network/#leapmux-says-worker-public-key-changed) | `leapmux worker pins list` | 顯示該訊息的電腦 |
| [「SSH host key changed」](/docs/machines/ssh-hosts/#ssh-host-key-changed) | `ssh-keygen -l -F <host>` 會輸出舊的金鑰。 | 建立 SSH 連線的電腦 |
| [機器顯示「Connection interrupted」](/docs/troubleshooting/workers-and-network/#a-machine-is-online-but-says-connection-interrupted) | 這台電腦是否曾進入睡眠狀態，或變更過網路？ | 應用程式 |
| [機器的記錄檔中出現 HTTP 401 或 403](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) | `leapmux daemon worker status` | 該機器 |
| [頁面可以載入，但終端機一直空白](/docs/troubleshooting/workers-and-network/#the-page-loads-but-terminals-do-not-connect) | `leapmux daemon hub logs -n 100` | 伺服器 |
| [在代理伺服器後方必須反覆登入](/docs/troubleshooting/workers-and-network/#i-must-sign-in-again-and-again-behind-a-proxy) | `leapmux admin settings get public_url` | 管理員的電腦 |
| [所有工作階段都顯示代理伺服器的位址](/docs/troubleshooting/workers-and-network/#all-sessions-show-the-address-of-the-proxy) | 在 **Preferences → Administration → Network Access** 中查看受信任的代理伺服器。 | 應用程式（以管理員身分） |

## 登入與資料 {#sign-in-and-data}

如需所有解決方法，請參閱[解決登入與資料問題](/docs/troubleshooting/auth-and-data/)。

| 看到的情況 | 優先檢查 | 檢查位置 |
| --- | --- | --- |
| [Hub 拒絕您的密碼](/docs/troubleshooting/auth-and-data/#the-hub-refuses-my-password) | `leapmux admin user get <user>` | 管理員的電腦 |
| [LeapMux 要求您建立第一位管理員](/docs/troubleshooting/auth-and-data/#leapmux-asks-me-to-create-the-first-administrator) | Hub 是新的嗎？如果不是，表示 Hub 是以空的資料目錄啟動的。 | 伺服器 |
| [登入頁面沒有 **Sign Up** 連結](/docs/troubleshooting/auth-and-data/#i-cannot-create-an-account) | `leapmux admin settings get signup_enabled` | 管理員的電腦 |
| [無法使用密碼金鑰](/docs/troubleshooting/auth-and-data/#the-passkey-option-is-missing-or-disabled) | Hub 的位址是否使用 HTTPS，且使用主機名稱而非 IP 位址？ | 應用程式 |
| [瀏覽器沒有顯示您的密碼金鑰](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey) | 密碼金鑰是在這部裝置上，還是在另一部裝置上？ | 瀏覽器 |
| [登入提供者無法運作，或缺少其按鈕](/docs/troubleshooting/auth-and-data/#a-sign-in-with-github-google-or-another-provider-fails) | `leapmux admin idp list` | 管理員的電腦 |
| [命令或應用程式回報 `permission_denied`](/docs/troubleshooting/auth-and-data/#an-app-or-a-command-has-no-permission) | `leapmux auth status` | 執行該命令的電腦 |
| [應用程式回報 `invalid_grant`](/docs/troubleshooting/auth-and-data/#an-app-lost-its-access-invalid_grant) | `leapmux auth credentials` | 任何已登入的電腦 |
| [重新啟動後，工作空間消失](/docs/troubleshooting/auth-and-data/#my-workspaces-and-accounts-are-gone-after-a-restart) | `leapmux daemon hub status`，或使用 `docker inspect <container>` 查看磁碟區（volume） | 伺服器 |
| [還原備份後，Hub 無法啟動](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) | `leapmux daemon hub logs -n 100` | 伺服器 |
| [瀏覽器或應用程式的本機儲存空間已損毀](/docs/troubleshooting/auth-and-data/#local-browser-or-app-storage-is-corrupted) | 開啟 **Menu → Troubleshooting…** 並重設本機儲存空間。 | 應用程式 |

## 服務與容器 {#services-and-containers}

請在執行服務或容器的電腦上進行下列檢查。`<mode>` 是 `solo`、`hub`、`worker` 或 `dev`。如需所有解決方法，請參閱[解決服務與容器問題](/docs/troubleshooting/services-and-containers/)。

| 看到的情況 | 優先檢查 |
| --- | --- |
| [「Startup wait expired」](/docs/troubleshooting/services-and-containers/#startup-wait-expired) | `leapmux daemon <mode> status` |
| [「Shutdown could not be confirmed.」](/docs/troubleshooting/services-and-containers/#shutdown-could-not-be-confirmed) | `leapmux daemon <mode> status` |
| [重新開機或當機後，LeapMux 未執行](/docs/troubleshooting/services-and-containers/#leapmux-does-not-run-after-a-reboot-or-a-crash) | `leapmux daemon <mode> status` |
| [變更 Windows 密碼後，服務無法啟動](/docs/troubleshooting/services-and-containers/#windows-refuses-the-password) | `leapmux daemon <mode> status` |
| [「the data directory … belongs to …」](/docs/troubleshooting/services-and-containers/#the-data-directory--belongs-to-) | `leapmux daemon <mode> status --data-dir <path>` |
| [連接埠 4327 已被使用](/docs/troubleshooting/services-and-containers/#address-already-in-use) | 在 macOS 與 Linux 上使用 `sudo lsof -nP -iTCP:4327`，或在 Windows 上使用 `netstat -ano` |
| [其他電腦或手機無法開啟 LeapMux](/docs/troubleshooting/services-and-containers/#another-computer-cannot-open-leapmux) | `leapmux daemon <mode> status` 會顯示位址。包含 `127.0.0.1` 的位址只能在同一台電腦上使用。 |
| [容器立即停止，或無法寫入資料](/docs/troubleshooting/services-and-containers/#a-container-stops-immediately) | `docker logs <container>` |

## Artifact {#artifacts}

如需所有解決方法，請參閱[解決 artifact 問題](/docs/troubleshooting/artifacts/)。

| 看到的情況 | 優先檢查 | 檢查位置 |
| --- | --- | --- |
| [代理程式無法發布 artifact](/docs/troubleshooting/artifacts/#an-agent-or-a-terminal-cannot-publish-an-artifact) | `leapmux whoami` | 同一台機器上的終端機分頁 |
| [CSV 或 TSV 表格顯示錯誤](/docs/troubleshooting/artifacts/#a-table-shows-an-error-instead-of-rows) | 查看訊息中的記錄編號。 | 應用程式 |
| [「Cannot open the artifact link」](/docs/troubleshooting/artifacts/#a-revision-link-does-not-open) | 您是否以建立該連結的帳號登入？ | 應用程式 |
| [HTML 預覽維持靜態](/docs/troubleshooting/artifacts/#an-html-preview-stays-static-or-does-not-run) | 查看預覽上方的訊息。 | 應用程式 |

## 請代理程式找出原因 {#ask-an-agent-to-find-the-cause}

LeapMux 中的代理程式可以為您執行這些檢查。請在發生問題的機器上開啟代理程式，並傳送下列提示詞。請在最後一行描述問題。

{{< copy-prompt label="請您的程式開發代理程式診斷 LeapMux" >}}
請閱讀 https://leapmux.dev/docs/troubleshooting/index.md 並找出 LeapMux 未如預期運作的原因。只執行讀取資訊的命令，不要變更任何內容。請告訴我原因、證據與解決方法。問題是：
{{< /copy-prompt >}}

## 尋找記錄檔 {#find-the-logs}

| 執行的項目 | 查看記錄檔的方式 |
| --- | --- |
| LeapMux Desktop | 按一下 **Menu** 按鈕（☰），選擇 **About LeapMux Desktop…**，然後按一下 **Open Log Folder**。[應用程式無法開啟時](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is)，請自行開啟該資料夾。 |
| `leapmux up` | `leapmux daemon solo logs` |
| Worker | `leapmux daemon worker logs` |
| Hub | `leapmux daemon hub logs` |
| 容器 | `docker logs <container>` |

請在執行該元件的電腦上執行命令。加上 `-n 500` 可顯示更多行，加上 `-f` 則可即時查看新增的行。`leapmux up`、Worker 與 Hub 的記錄檔位於 `~/.local/state/leapmux/<mode>/logs/`，在 Windows 上則位於 `%LOCALAPPDATA%\leapmux\state\<mode>\logs`。

如果背景服務的記錄檔無法說明問題，請讓 LeapMux 寫入更多詳細資料。此時 Worker 的記錄檔也會包含您的聊天文字與檔案內容，因此請勿公開該記錄檔。在下列步驟中，`<mode>` 是 `solo`、`hub` 或 `worker`：

1. 等待該電腦上的代理程式與終端機完成工作，因為步驟 3 的重新啟動會停止這些代理程式與終端機。重新啟動 Hub 不會停止任何代理程式。
2. 在[設定檔](/docs/self-hosting/configuration/#set-a-startup-option) `~/.config/leapmux/<mode>/<mode>.yaml` 中加入 `log_level: debug` 這一行。如果檔案不存在，請建立該檔案。
3. 執行 `leapmux daemon <mode> restart`。
4. 重複您先前的操作，然後再次查看記錄檔。
5. 移除該行，並再次重新啟動。否則，LeapMux 會繼續寫入偵錯記錄。

## 回報問題 {#report-a-problem}

請[在 GitHub 上建立 issue](https://github.com/leapmux/leapmux/issues)，並提供下列資訊：

1. 您執行的操作、您預期的結果，以及實際發生的情況。請複製完整的訊息原文。
2. 版本。執行 `leapmux version`，或按一下 **Menu** 按鈕（☰），然後選擇 **About LeapMux Desktop…**；在網頁瀏覽器中則選擇 **About…**。
3. 您的作業系統，以及執行 LeapMux 的方式：LeapMux Desktop、`leapmux up`、容器，或您自己的 Hub。
4. 記錄檔中問題發生前後的內容。

任何人都可以閱讀 issue，因此請先移除密碼、權杖（token）與私人路徑。
