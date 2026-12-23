---
title: "常見問題"
description: "LeapMux 常見問題的簡短解答：費用、訂閱方案、遙測資料、支援的電腦與代理程式、worktree、手機、其他機器，以及資料。"
type: docs
weight: 5
source_blob: 2a92f1816cbad3f3908517138c62c29758efb96b
---

本頁提供常見問題的簡短解答。每則解答都附有詳細說明頁面的連結。

## 費用、授權條款與隱私權 {#cost-license-and-privacy}

### LeapMux 會使用我的 Claude 或 ChatGPT 訂閱方案嗎？ {#does-leapmux-use-my-claude-or-chatgpt-subscription}

會。LeapMux 執行的是您已安裝並登入的代理程式，因此訂閱方案或 API 金鑰都能照常使用。LeapMux 本身沒有訂閱方案，也不販售 token。若要了解需要準備哪些項目，請參閱[啟動代理程式](/docs/agents/start-an-agent/)。

### LeapMux 是免費的嗎？採用哪種授權條款？ {#is-leapmux-free-and-what-is-its-license}

LeapMux 可以免費使用，包括供公司內部工作使用。其授權條款 FSL-1.1-ALv2 屬於原始碼可用（source-available），而非開放原始碼。您不得在與 LeapMux 競爭的商業產品中向他人提供 LeapMux。每個版本會在 2 年後改用 Apache 2.0 授權條款。如需授權條款的說明，請參閱[法律聲明](/docs/reference/legal/)。

### LeapMux 會傳送遙測資料嗎？ {#does-leapmux-send-telemetry}

不會。本軟體不會向 LeapMux 專案傳送任何使用情況報告、分析資料或當機報告。部分功能會向其他公司發出少數請求，如需這些請求的清單，請參閱[隱私權](/privacy/)。

### Hub 能讀取我的程式碼或聊天內容嗎？ {#can-the-hub-read-my-code-or-my-chats}

Hub 是在您的應用程式與代理程式所在機器之間傳遞訊息的伺服器。僅觀察這些訊息的 Hub 無法讀取其內容，因為訊息經過端對端加密。遭他人控制的 Hub 則能以您的身分執行操作。如需原因的說明，請參閱[信任模型](/docs/security/trust-model/)。

## 安裝與設定 {#install-and-set-up}

### 需要伺服器嗎？ {#do-i-need-a-server}

不需要。LeapMux Desktop 會在單一電腦上執行所有元件。如果有多人使用 LeapMux，或您必須在自己的電腦關機時使用無法透過 SSH 存取的機器，伺服器就能派上用場。請參閱[選擇部署方式](/docs/getting-started/choose-a-setup/)。

### 哪些電腦可以執行 LeapMux？ {#which-computers-can-run-leapmux}

LeapMux 可以在搭載 Apple 晶片的 Mac、Windows 與 Linux 上執行。搭載 Intel 處理器的 Mac 則沒有可用的下載版本。如需支援的系統與處理器清單，請參閱[安裝 LeapMux](/docs/getting-started/installation/)。

### 應該使用桌面應用程式還是瀏覽器？ {#should-i-use-the-desktop-app-or-a-browser}

兩者顯示相同的介面。在您自己的電腦上，桌面應用程式不需要登入，而瀏覽器可以在任何裝置上使用。如果您的 Hub 由他人營運，桌面應用程式較為安全，因為[桌面應用程式不會執行來自該 Hub 的程式碼](/docs/security/trust-model/#what-the-encryption-does-not-protect-you-from)。

### LeapMux 與 tmux 及其他工具有何不同？ {#how-does-leapmux-compare-with-tmux-and-other-tools}

`tmux` 顯示每個代理程式的終端機。LeapMux 則以聊天形式呈現，並顯示每次編輯的差異，還可以為每個代理程式提供專屬的 Git worktree。[比較](/compare/)頁面涵蓋 6 種工具，並說明各工具在哪些情況下是較好的選擇。

### 哪些程式開發代理程式可以搭配 LeapMux 使用？ {#which-coding-agents-work-with-leapmux}

LeapMux 為 {{< agent-provider-count >}} 種代理程式提供聊天檢視。其他任何代理程式都可以在終端機分頁中執行。若要了解各代理程式可以使用哪些功能，請參閱[代理程式功能矩陣](/docs/reference/agent-feature-matrix/)。

{{< agent-logos >}}

### 如何安裝代理程式並登入？ {#how-do-i-install-an-agent-and-sign-in}

在要執行代理程式的機器上，安裝該代理程式。在終端機中啟動一次，並在其中登入，LeapMux 就會使用該登入資訊。[支援的代理程式](/agents/)提供每種代理程式的專屬頁面。

### 為什麼我的代理程式沒有出現在 launcher 中？ {#why-does-my-agent-not-appear-in-the-launcher}

LeapMux 在您選取的機器上找不到該代理程式。請確認其命令（例如 `claude`）可以在該機器的新終端機中執行（在 Windows 上，請使用 PowerShell，而非 WSL），然後按一下代理程式清單搜尋欄位旁的重新整理按鈕。如需其他原因的說明，請參閱[解決代理程式與終端機問題](/docs/troubleshooting/agents-and-terminals/#my-agent-does-not-appear-in-the-launcher)。

### API 金鑰或其他環境變數應該放在哪裡？ {#where-do-i-put-an-api-key-or-another-environment-variable}

請在執行代理程式的機器上，將金鑰或變數寫入 shell 設定檔，例如 `~/.zshrc`。LeapMux 透過您的 shell 啟動每個代理程式，因此新的代理程式會取得該變數，而執行中的代理程式會在您選取 **Restart Agent…** 之後取得。如果沒有取得，請參閱[解決代理程式與終端機問題](/docs/troubleshooting/agents-and-terminals/#a-command-or-an-api-key-works-in-my-terminal-but-not-in-an-agent)。

### 可以讓同一種代理程式使用兩個帳號或其他 API 端點嗎？ {#can-i-use-two-accounts-or-another-api-endpoint-for-one-agent}

LeapMux 沒有這項設定，因為每個代理程式都使用其自身程式的帳號與端點。若要使用其他端點，請在該程式的設定中指定，或在 shell 設定檔中以變數設定。若要同時使用第二個帳號，請在[第二台機器](/docs/machines/ssh-hosts/)上執行該代理程式。

### 如何更新或移除 LeapMux？ {#how-do-i-update-or-remove-leapmux}

LeapMux Desktop 不會自行更新。請直接安裝新版本以覆蓋舊版本；如果是透過 Homebrew 安裝，請執行 `brew upgrade`。如需各系統的步驟（包括移除步驟），請參閱[安裝 LeapMux](/docs/getting-started/installation/)。

## 使用代理程式 {#work-with-agents}

### 代理程式不必詢問我就可以做哪些事？ {#what-can-an-agent-do-without-asking-me}

取決於代理程式及其模式。啟動之前，launcher 會顯示該模式。LeapMux 絕不會自行停用核准機制，但有些代理程式（例如 Pi）沒有核准機制。如需各種模式的說明，請參閱[權限與核准](/docs/agents/permissions/)。

### 我的代理程式會覆寫彼此的檔案嗎？ {#do-my-agents-overwrite-each-others-files}

代理程式在同一個資料夾中工作時，可能會覆寫彼此的檔案。在 launcher 中選取 **Create New Worktree**，即可為代理程式提供專屬的檔案與分支。如需操作方式，請參閱 [Worktree 與分支](/docs/workspace/worktrees-and-branches/)。

### 為什麼新的 worktree 中沒有 `.env` 與 `node_modules`？ {#why-does-my-new-worktree-have-no-env-and-no-node_modules}

新的 worktree 只包含您已提交的檔案，而 LeapMux 不會複製被 Git 忽略的檔案。請先要求代理程式複製 `.env` 並安裝相依套件。[準備新的 worktree](/docs/workspace/worktrees-and-branches/#prepare-a-new-worktree) 提供可以直接貼上的訊息。

### 如何將變更的評論傳送給代理程式？ {#how-do-i-send-comments-on-a-change-to-the-agent}

開啟差異、選取程式碼行，然後將這些內容引用至訊息中，並附上備註。如需各步驟的說明，請參閱[審查變更並傳送評論](/docs/guides/review-a-change/)。

### 如何讓代理程式看到無法運作的按鈕？ {#how-do-i-show-the-agent-a-broken-button}

在 LeapMux 的瀏覽器分頁中開啟頁面，點選該按鈕，然後附上備註並傳送給代理程式。如需各步驟的說明，請參閱[點選頁面元素並修正](/docs/guides/fix-a-page-element/)。

### 如何建立 pull request？ {#how-do-i-open-a-pull-request}

LeapMux 沒有 pull request 功能。請要求代理程式建立，或在終端機分頁中執行 `gh pr create` 這類工具。如需從差異到 pull request 的流程，請參閱[審查變更並傳送評論](/docs/guides/review-a-change/)。

### 如何知道代理程式需要我處理？ {#how-do-i-know-that-an-agent-needs-me}

左側邊欄會列出每個等待您處理的分頁，按 `⇧⌘A` / `Ctrl+Shift+A` 即可前往下一個。代理程式完成工作或向您提問時，LeapMux 也會播放音效，但不會傳送推播通知至手機。請參閱[管理 workspace](/docs/workspace/workspaces/#see-which-tabs-need-you)。

### 如何移除占滿磁碟的舊 worktree？ {#how-do-i-remove-old-worktrees-that-fill-my-disk}

在 LeapMux 終端機中，`leapmux worktree list` 會列出儲存庫的 worktree，而 `leapmux worktree remove <path>` 會刪除其中一個 worktree 及其分支。如果有未提交的變更，或有其他地方不存在的提交，該命令會拒絕刪除。如需在應用程式中的操作方式，請參閱[清理舊的 worktree](/docs/workspace/close-and-delete-worktrees/#clean-up-old-worktrees)。

## 其他裝置、機器與使用者 {#other-devices-machines-and-people}

### 關閉 LeapMux 或筆記型電腦進入睡眠時，代理程式會繼續執行嗎？ {#do-my-agents-keep-running-when-i-close-leapmux-or-when-my-laptop-sleeps}

關閉 LeapMux Desktop 的視窗時，其代理程式會停止，除非您啟用 **Tray icon**（在 Mac 上為 **Menu bar icon**）。執行代理程式的電腦進入睡眠時，代理程式會等到電腦喚醒為止。如需所有情況的說明，請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

### 重新啟動電腦後，哪些內容會恢復？ {#what-comes-back-after-i-restart-the-computer}

您的 workspace、分頁與聊天內容都會恢復，每個代理程式也會繼續其對話。shell 及其中的程式會因重新啟動而結束，但分頁會保留最後的畫面。如需詳細資訊，請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

### 可以從手機使用 LeapMux 嗎？ {#can-i-use-leapmux-from-my-phone}

可以，請使用手機的網頁瀏覽器。手機必須能連線至執行 LeapMux 的電腦，而且您必須先設定密碼。如需步驟，請參閱[使用手機或其他電腦](/docs/machines/phone-and-other-devices/)。

### 可以使用位於 NAT 或防火牆後方的機器嗎？ {#can-i-use-a-machine-behind-nat-or-a-firewall}

可以。該機器會主動向外連線至您架設的 Hub，因此不需要在該機器上開放任何連接埠。如需步驟，請參閱[新增無法透過 SSH 存取的機器](/docs/machines/outbound-worker/)。

### 其他人可以使用我的 LeapMux 嗎？ {#can-other-people-use-my-leapmux}

LeapMux Desktop 與 `leapmux up` 只有一個帳號，供一個人使用。若要供多人使用，請執行 Hub，並為每個人建立帳號。使用者無法看到彼此的 workspace。請參閱[在自己的伺服器上架設 Hub](/docs/guides/host-a-hub/)。

## 資料與問題 {#data-and-problems}

### LeapMux 將我的資料存放在哪裡？ {#where-does-leapmux-keep-my-data}

存放在您自己的機器上：在 macOS 與 Linux 上位於 `~/.local/share/leapmux`，在 Windows 上則位於 `%LOCALAPPDATA%\leapmux\data`。執行代理程式的機器會存放聊天內容與終端機輸出。如需各項資料的存放位置，請參閱[加密與資料](/docs/security/encryption-and-data/)。

### LeapMux 適合用於日常工作嗎？ {#is-leapmux-ready-for-daily-work}

LeapMux 目前仍為預先發行版，新版本可能會變更命令與設定。更新之前，請先備份資料。如需操作方式，請參閱[升級、備份與移除](/docs/self-hosting/upgrade-backup-remove/)。

### 功能無法正常運作時該怎麼辦？ {#what-do-i-do-when-something-does-not-work}

請在[疑難排解](/docs/troubleshooting/)中尋找相符的症狀，該頁也會說明記錄檔的位置。如果該頁沒有幫助，請在 [GitHub Issues](https://github.com/leapmux/leapmux/issues) 回報錯誤，或在 [GitHub Discussions](https://github.com/leapmux/leapmux/discussions) 提出問題。
