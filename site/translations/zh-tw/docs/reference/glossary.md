---
title: "詞彙表"
description: "LeapMux 及其文件中各個術語的意義，從 agent 到 worktree。每個詞條都有簡短的定義，以及說明頁面的連結。"
type: docs
weight: 6
source_blob: ce82ced4e3a4071415c7ea21701a39c1e627d92c
---

本頁定義 LeapMux 及其文件使用的術語。每個詞條都連結至提供詳細說明的頁面。

## A {#a}

### Active client（使用中的用戶端） {#active-client}

您在所有裝置中最後使用的那一個視窗或網頁瀏覽器分頁。代理程式完成回合時，只有使用中的用戶端會播放音效。請參閱[回合結束時播放音效](/docs/workspace/attention/#hear-when-a-turn-ends)。

### Agent（代理程式） {#agent}

為您撰寫程式碼並執行命令的程式，例如 Claude Code 或 Codex。LeapMux 可以執行 {{< agent-provider-count >}} 種不同的代理程式，每個都在自己的代理程式分頁中執行，並使用您安裝在機器上的命令。請參閱[與代理程式聊天](/docs/agents/chat/)。

### Agent Skill {#agent-skill}

包含指示、用來教導代理程式執行某項任務的檔案，例如將工作分配給多個代理程式。LeapMux 內含一組 Agent Skill。請參閱 [Agent Skills](/docs/cli/agent-skills/)。

### App（應用程式） {#app}

要求存取您 LeapMux 帳號的程式，例如 `leapmux` 命令或您撰寫的工具。您可以在[同意頁面](#consent-page)上允許或拒絕其權限。請參閱[帳號與已連結的應用程式](/docs/preferences/account/)。

### App registration（應用程式註冊） {#app-registration}

Hub 上描述[應用程式](#app)的項目：應用程式的名稱、可以返回的位址，以及可以要求的權限。您自己的應用程式只有您看得到，管理員註冊、適用於整個 Hub 的應用程式，則所有人都看得到。請參閱[應用程式授權](/docs/self-hosting/app-authorization/)。

### Approval prompt（核准要求） {#approval-prompt}

顯示在 composer 上方的訊息，代理程式會在其中詢問是否可以執行某項操作，例如執行命令。代理程式會等到您回答為止。請參閱[權限與核准](/docs/agents/permissions/#answer-an-approval-prompt)。

### Artifact {#artifact}

代理程式或指令碼儲存在 LeapMux 中的文件，例如報告、示意圖、表格、圖片或網頁。每次變更都會建立新版本。請參閱 [Artifact](/docs/workspace/artifacts/)。

### Artifact group（artifact 群組） {#artifact-group}

存放相關 [artifact](#artifact) 的資料夾，例如一次測試執行的螢幕擷取畫面與報告。群組中可以包含子群組，其中的每個 artifact 都會保留各自的版本。請參閱 [Artifact 群組](/docs/workspace/artifact-groups/)。

### Automation（自動化） {#automation}

一項週期性工作，會在您的其中一個 Worker 上啟動代理程式或執行終端機命令。每個自動化都有專屬的工作空間，並會保留其執行清單。請參閱[自動化](/docs/automations/)。

## B {#b}

### Branch prefix（分支前綴） {#branch-prefix}

使用 **Create New Worktree** 或 **Create New Branch** 時，[自動化](#automation)為每次執行產生的分支名稱的固定開頭，例如 `automation/ci`。請參閱[建立自動化](/docs/automations/create-an-automation/)。

### Browser tab（瀏覽器分頁） {#browser-tab}

顯示網頁的分頁。瀏覽器在您的其中一台機器上執行，因此頁面可以來自該機器的 `localhost`，而且您與代理程式都可以使用。請參閱[瀏覽器分頁](/docs/workspace/browser/)。

## C {#c}

### Channel（加密連線） {#channel}

您的應用程式與單一 Worker 之間的加密連線。Hub 會轉送透過此連線傳送的資料，但無法讀取內容。請參閱[密碼學](/docs/security/cryptography/)。

### Checkout {#checkout}

包含 Git 儲存庫工作副本的目錄。可以是由 `git clone` 建立的主要 checkout，也可以是連結的 [worktree](#worktree)。請參閱 [Worktree 與分支](/docs/workspace/worktrees-and-branches/)。

### Child tab（子分頁） {#child-tab}

屬於另一個分頁的分頁，例如由第一個代理程式開啟的第二個代理程式。側邊欄會將子分頁顯示在父分頁下方，關閉父分頁也會關閉子分頁。請參閱[開啟分頁](/docs/workspace/open-a-tab/#open-a-child-tab)。

### Composer {#composer}

聊天下方的訊息輸入框，包含 **+** 選單、**Send** 按鈕與狀態列。請參閱[與代理程式聊天](/docs/agents/chat/)。

### Condition（條件） {#condition}

[自動化](#automation)上選用的 **Only if** shell 命令，會在每次排程執行或檢查觸發的執行之前執行。結束代碼為 `0` 時允許執行，為 `1` 時略過執行，為 `2` 以上則視為錯誤。請參閱[檢查與條件](/docs/automations/checks/)。

### Connected app（已連結的應用程式） {#connected-app}

您已允許使用您帳號的[應用程式](#app)。應用程式在其執行的每台機器上各有一份獨立的認證資訊，因此您可以只終止其中一台機器的存取權。請參閱[帳號與已連結的應用程式](/docs/preferences/account/#connected-apps)。

### Consent page（同意頁面） {#consent-page}

Hub 用來顯示[應用程式](#app)所要求權限的頁面，其中有 **Deny** 與 **Allow** 按鈕。請參閱[帳號與已連結的應用程式](/docs/preferences/account/#decide-whether-to-allow-an-app)。

## D {#d}

### Delegation token（委派權杖） {#delegation-token}

讓 `leapmux` 命令不需要登入，即可在 Worker 的分頁中運作的認證資訊。Worker 為其所有代理程式與終端機持有一個委派權杖。此權杖能以您的身分操作您的所有 Worker 與工作空間，但無法變更您的帳號，也無法管理 Hub 或 Worker。該 Worker 上最後一個代理程式或終端機關閉時，此權杖就會失效。請參閱[登入與權限提升](/docs/security/authentication/)。

### Distributed mode（Distributed 模式） {#distributed-mode}

在一台電腦上執行 Hub，並在其他電腦上執行 Worker 的 LeapMux 執行方式。與此相對的是 [Solo 模式](#solo-mode)。請參閱[選擇部署方式](/docs/getting-started/choose-a-setup/)。

### Draft（草稿） {#draft}

您尚未啟動的新分頁。LeapMux 會將草稿的文字與選項保留在此瀏覽器中，最多 30 天。請參閱[開啟分頁](/docs/workspace/open-a-tab/#drafts)。

## E {#e}

### Effort（推理強度） {#effort}

決定代理程式在採取行動前思考深度的設定。可用的等級取決於模型。請參閱[與代理程式聊天](/docs/agents/chat/#effort)。

### Elevation（權限提升） {#elevation}

您確認身分後的 {{< duration elevation-window >}}。在這段時間內，LeapMux 允許進行敏感變更，例如設定新密碼。您可以使用密碼或密碼金鑰確認身分。如果帳號兩者都沒有，則須透過其連結的提供者重新登入。這項確認也稱為 step-up（額外身分驗證）。請參閱[登入與權限提升](/docs/security/authentication/#why-leapmux-asks-for-your-password-again)。

### End-to-end encryption（端對端加密） {#end-to-end-encryption}

從您的應用程式到 Worker 的加密，因此兩者之間的 Hub 無法讀取您的聊天內容、終端機與檔案。所使用的演算法也能抵禦量子電腦。請參閱[信任模型](/docs/security/trust-model/)。

### Event（事件） {#event}

**Starts on** 下方的排程、檢查命令或 webhook，用來啟動[自動化](#automation)的一次[執行](#run)。同一個自動化上的多個事件屬於 OR 關係。請參閱[建立自動化](/docs/automations/create-an-automation/)。

## F {#f}

### Floating window（浮動視窗） {#floating-window}

位於 LeapMux 內、覆蓋在 tile 之上的視窗，可以移動並調整大小。浮動視窗可以包含分頁，也可以有自己的 tile。請參閱 [Tile 與浮動視窗](/docs/workspace/layout/#float-a-tab-above-the-tiles)。

### Frontend {#frontend}

LeapMux 中您看得到的部分，也就是瀏覽器中的網頁，或 LeapMux Desktop 的視窗。請參閱 [LeapMux 的運作方式](/docs/getting-started/how-it-works/)。

## G {#g}

### Gateway Worker（閘道 Worker） {#gateway-worker}

負責與另一台機器建立 SSH 連線的 Worker。閘道 Worker 會使用其所在電腦的 SSH 金鑰與 SSH 設定。請參閱[透過 SSH 新增機器](/docs/machines/ssh-hosts/#choose-the-machine-that-runs-ssh)。

### Git mode（Git 模式） {#git-mode}

啟動器中決定新分頁工作位置的選項：在您選取的資料夾中、在另一個分支上，或在 [worktree](#worktree) 中。**Use Current State** 是預設值。請參閱 [Worktree 與分支](/docs/workspace/worktrees-and-branches/#the-five-git-modes)。

### Grid（網格） {#grid}

劃分為列與欄的 tile，最多 20 列 20 欄。請參閱 [Tile 與浮動視窗](/docs/workspace/layout/#make-a-grid)。

## H {#h}

### Hub {#hub}

將瀏覽器與 Worker 連接起來的伺服器。Hub 儲存帳號、工作空間與版面配置。對於您的聊天內容、檔案、工作空間標題與共享記憶，Hub 只能看到加密後的形式。請參閱 [LeapMux 的運作方式](/docs/getting-started/how-it-works/)。

## I {#i}

### Input queue（輸入佇列） {#input-queue}

等待代理程式處理的訊息清單。您可以變更訊息的順序、編輯訊息、為訊息排程，以及暫停佇列。請參閱[訊息排隊、排程傳送與引導代理程式](/docs/agents/input-queue/)。

## L {#l}

### Landmark（標記點） {#landmark}

聊天中可以直接跳至的位置，例如您的某則訊息、錯誤或回合的結尾。請參閱[在較長的聊天中尋找特定位置](/docs/agents/transcript-navigation/)。

### Launch defaults（啟動預設值） {#launch-defaults}

在 **Preferences → Agents** 中適用於整個帳號的初始代理程式、模型、推理強度與權限設定，涵蓋新的代理程式分頁、由其他代理程式開啟的代理程式，以及新的自動化。請參閱[啟動預設值](/docs/agents/permissions/#launch-defaults)。

### Launcher（啟動器） {#launcher}

用來開啟代理程式、終端機或瀏覽器分頁的表單。您可以在其中選取機器、資料夾與選項。請參閱[啟動代理程式](/docs/agents/start-an-agent/)。

### `leapmux` command（命令） {#leapmux-command}

LeapMux 的命令列。您在應用程式中執行的操作，都可以透過此命令在 shell 中完成，其簡稱為 `lmx`。LeapMux 的分頁已內含此命令，但使用 LeapMux Desktop 的 `.AppImage` 檔案時除外。請參閱[使用命令列](/docs/cli/cli-guide/)。

### LeapMux Desktop {#leapmux-desktop}

適用於 macOS、Windows 與 Linux 的應用程式。可以在您的電腦上執行所有元件，也可以連線至另一台電腦上的 Hub。請參閱[安裝 LeapMux](/docs/getting-started/installation/)。

### Local Worker（本機 Worker） {#local-worker}

您使用遠端 Hub 時，LeapMux Desktop 可以在您的電腦上執行的 Worker。使用 **Run local Worker on this device** 即可啟用。請參閱[偏好設定](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub)。

## N {#n}

### Network Worker（網路 Worker） {#network-worker}

供瀏覽器分頁使用網路的第二個 Worker，而瀏覽器本身則在另一個 Worker 上執行。請參閱[瀏覽器分頁](/docs/workspace/browser/#use-the-network-of-another-machine)。

## P {#p}

### Permission（權限） {#permission}

[應用程式](#app)可以用您的帳號執行的一項操作，例如 `file:read` 或 `terminal:write`。技術術語為 scope。權限絕不會讓應用程式擁有超出您本身的權限。請參閱[應用程式授權](/docs/self-hosting/app-authorization/#permissions)。

### Permission mode（權限模式） {#permission-mode}

決定代理程式何時必須先詢問您，才能採取行動的設定。每種代理程式都有自己的模式。請參閱[權限與核准](/docs/agents/permissions/)。

### Permission preset（權限預設組合） {#permission-preset}

一次完成代理程式所有權限設定的選項，無論該代理程式如何稱呼這些設定。例如 **Smart permissions** 與 **Bypass permissions**。請參閱[權限與核准](/docs/agents/permissions/)。

### Pin（釘選） {#pin}

讓項目保持在原處的標記。釘選的分頁會保留在清單最前面，取消釘選之前無法關閉。請參閱[分頁](/docs/workspace/tabs/#pin-a-tab)。釘選的工作空間會顯示在其他工作空間的上方。請參閱[管理工作空間](/docs/workspace/workspaces/#find-your-way-in-the-sidebar)。釘選的 checkout 在其最後一個分頁關閉後，仍會保留在側邊欄中。請參閱[管理工作空間](/docs/workspace/workspaces/#pin-a-repository-or-a-folder)。釘選的金鑰是您的裝置所信任的 Worker 金鑰。請參閱[您的機器（Worker）](/docs/machines/workers/)。

### Primary folder（主要資料夾） {#primary-folder}

您為代理程式指定多個資料夾時，代理程式啟動時所在的資料夾。Git 模式只適用於此資料夾。請參閱[啟動代理程式](/docs/agents/start-an-agent/#give-the-agent-more-folders)。

### Provider（提供者） {#provider}

代理程式的種類，例如 Claude Code 或 Codex。登入提供者則是不同的概念，指的是 GitHub 這類服務，您可以使用該服務的帳號登入 Hub。請參閱[代理程式功能矩陣](/docs/reference/agent-feature-matrix/)與[登入提供者](/docs/self-hosting/sign-in-providers/)。

### PTY（虛擬終端機） {#pty}

虛擬終端機（pseudo-terminal），是作業系統的一部分，讓 LeapMux 這類程式能夠執行真正的 shell。每個終端機分頁都使用一個 PTY。請參閱[終端機](/docs/workspace/terminals/)。

## Q {#q}

### Quake terminal（Quake 終端機） {#quake-terminal}

可以使用 ``⌃` `` / ``Ctrl+` `` 在任何分頁上方開啟與關閉的 shell。在同一台機器的同一個資料夾中工作的所有分頁，會共用一個 Quake 終端機。請參閱[終端機](/docs/workspace/terminals/#quake-terminal)。

## R {#r}

### Random delay（隨機延遲） {#random-delay}

[自動化](#automation)事件的排程時間之後的選用時間範圍，LeapMux 會在該範圍內為每次執行隨機挑選啟動時刻。請參閱[透過 Start（隨機延遲）分散執行時間](/docs/automations/create-an-automation/#spread-runs-with-start-random-delay)。

### Registration key（註冊金鑰） {#registration-key}

允許一台機器不經瀏覽器核准就加入 Hub 的金鑰。此金鑰供指令碼使用，只能使用一次，有效期間為 {{< duration registration-key-ttl >}}。請參閱[透過指令碼註冊](/docs/self-hosting/managing-workers/#register-from-a-script)。

### Role（角色） {#role}

您在帳號或儲存庫內的 `.leapmux/conf/roles.yaml` 中為代理程式定義的職務，例如「Reviewer」（審查者）。角色包含指示、選用的 **When to use it** 說明，以及依序排列的代理程式清單（程式、模型、推理強度、權限、選項、機器與作業系統）。帳號角色也具有角色層級的共享記憶；儲存庫角色則沒有。請參閱[為代理程式指定角色](/docs/workspace/shared-memory/#give-an-agent-a-role)。

### Run（執行） {#run}

[自動化](#automation)的一次運作，包含主要分頁（代理程式或終端機）、在同一個 Worker 上開啟的所有子分頁，以及所建立的臨時 worktree 或 Scratch 資料夾。請參閱[執行、清理與代理程式的變更](/docs/automations/runs/)。

## S {#s}

### Scratch folder（Scratch 資料夾） {#scratch-folder}

LeapMux 建立的新資料夾，供您在儲存庫之外進行實驗。關閉分頁後，其中的檔案仍會留在機器上，直到您選擇刪除該資料夾為止。請參閱[啟動代理程式](/docs/agents/start-an-agent/#work-without-a-project)。

### Scroll rail（捲動軌道） {#scroll-rail}

較長聊天的右側邊緣，上面有代表[標記點](#landmark)的小記號。請參閱[在較長的聊天中尋找特定位置](/docs/agents/transcript-navigation/#jump-with-the-scroll-rail)。

### Service（服務） {#service}

在您登入作業系統或電腦開機時，由作業系統自動啟動的程式。LeapMux 可以作為服務執行。請參閱[以服務方式執行](/docs/self-hosting/services/)。

### Session（工作階段） {#session}

代理程式已儲存的對話。工作階段會留在代理程式所在的機器上，您可以在重新啟動後繼續該對話。請參閱[重新啟動、繼續與分叉](/docs/agents/restart-and-fork/)。

對您的帳號而言，工作階段是指一個瀏覽器的登入狀態，或 LeapMux Desktop 在一台電腦上的登入狀態。請參閱[登出其他裝置](/docs/preferences/account/#sign-out-another-device)。

### Shared memory（共享記憶） {#shared-memory}

您的所有代理程式都會讀取的事實與指示，不論代理程式來自哪家廠商。一個條目就是一項事實。您的每台機器都會保存完整的共享記憶。請參閱[共享記憶與角色](/docs/workspace/shared-memory/)。

### Side chat（側邊聊天） {#side-chat}

向代理程式提出、但不會進入其對話的問題，以及相關的回答與追問。請參閱[在側邊聊天中提問](/docs/agents/side-chats/)。

### Snapshot（快照） {#snapshot}

在某一時刻儲存下來的狀態。對 worktree 而言，快照是您要測試的多個分支的合併結果。請參閱[合併前驗證平行工作](/docs/guides/verify-parallel-work/)。對瀏覽器分頁而言，快照是供代理程式讀取的頁面文字描述。請參閱[讓代理程式使用瀏覽器](/docs/cli/agent-browser/)。

### Solo mode（Solo 模式） {#solo-mode}

供一個人使用的 LeapMux 執行方式，Hub 與一個 Worker 會在同一台電腦上的同一個程式中一起執行。LeapMux Desktop 與 `leapmux up` 都可以用此模式執行。請參閱[選擇部署方式](/docs/getting-started/choose-a-setup/)。

### SSH bridge（SSH 橋接） {#ssh-bridge}

您透過 SSH 新增的機器用來連接 Hub 的連線。SSH 橋接在 SSH 連線內部運作，因此該機器不需要自行連線至 Hub。請參閱 [SSH 選項與主機金鑰](/docs/machines/ssh-options/#transport)。

### SSH host（SSH 主機） {#ssh-host}

LeapMux 透過 SSH 連線的機器。LeapMux 會自行在該機器上安裝其 Worker。請參閱[透過 SSH 新增機器](/docs/machines/ssh-hosts/)。

### Start screen（啟動畫面） {#start-screen}

LeapMux Desktop 的第一個畫面，您可以在其中選取 **Solo** 或 **Distributed**。請參閱[安裝 LeapMux](/docs/getting-started/installation/)。

### Steer（在執行中引導） {#steer}

將訊息傳送至代理程式執行中的回合，讓代理程式在回合結束前讀取該訊息。請參閱[訊息排隊、排程傳送與引導代理程式](/docs/agents/input-queue/)。

### Subagent（子代理程式） {#subagent}

代理程式為處理部分工作而自行啟動的協助程式，在該代理程式內部執行。您可以閱讀其聊天內容；使用某些代理程式時，也可以向子代理程式傳送訊息。請參閱[與代理程式聊天](/docs/agents/chat/#follow-goals-to-dos-and-subagents)。

## T {#t}

### Tab（分頁） {#tab}

位於 tile 中的一個項目，分為 10 種類型：Agent（代理程式）、Terminal（終端機）、Browser（瀏覽器）、File（檔案）、Image（圖片）、Artifact、Artifact Group（artifact 群組）、Artifacts Library（artifact 庫）、Usage（用量）與 Side Chats（側邊聊天）。請參閱[分頁](/docs/workspace/tabs/)。

### Tile {#tile}

視窗的一個區域，有自己的分頁列。每次只顯示一個分頁。您可以將 tile 分割為兩個 tile，或分割為[網格](#grid)。請參閱 [Tile 與浮動視窗](/docs/workspace/layout/)。

### Trust on first use（首次使用時信任） {#trust-on-first-use}

您的裝置在第一次連線時信任機器的金鑰，之後則拒絕不同金鑰的規則。常寫作 TOFU。LeapMux 將此規則用於 Worker，而 SSH 將其用於 SSH 主機。請參閱[您的機器（Worker）](/docs/machines/workers/#when-the-key-of-a-machine-changed)。

### Tunnel（通道） {#tunnel}

讓您電腦上的程式能夠存取另一台機器上網路服務（例如資料庫或開發伺服器）的連線。請參閱[存取另一台機器上的服務](/docs/machines/tunnels/)。

### Turn（回合） {#turn}

代理程式從收到您的訊息到最後一則回覆之間的工作。請參閱[與代理程式聊天](/docs/agents/chat/)。

## W {#w}

### Worker {#worker}

在機器上執行代理程式與終端機的程式。Worker 會保存聊天內容，並讀取該機器上的檔案。請參閱[您的機器（Worker）](/docs/machines/workers/)。

### Working folder（工作資料夾） {#working-folder}

代理程式或終端機工作時所在的資料夾。每個分頁都有自己的工作資料夾，因此一個工作空間可以使用許多工作資料夾。請參閱[開啟分頁](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)。

### Workspace（工作空間） {#workspace}

用於一項工作的一組分頁，有自己的標題與版面配置。其中的分頁可以使用您任何一台機器上的任何資料夾。標題由您的 Worker 保存，Hub 無法讀取。在您登入的每部裝置上，您的工作空間看起來都相同。請參閱[管理工作空間](/docs/workspace/workspaces/)。

### Worktree {#worktree}

同一個 Git 儲存庫的第二個工作目錄，有自己的分支。為每個代理程式各提供一個 worktree，多個代理程式就能變更同一個專案，而不會變更彼此的檔案。請參閱 [Worktree 與分支](/docs/workspace/worktrees-and-branches/)。
