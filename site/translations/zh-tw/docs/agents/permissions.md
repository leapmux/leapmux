---
title: "權限與核准"
description: "了解新的代理程式會在不詢問您的情況下做哪些事、如何增加或減少詢問，以及如何回應代理程式的核准要求、提問與計畫。"
type: docs
weight: 5
source_blob: 46a7b8cda294288a9148436b1d2af629da1eec94
---

如果權限模式不允許某個動作，代理程式在執行之前會先詢問您。本頁說明新的代理程式不經詢問就會做哪些事、如何變更這項行為，以及如何回應代理程式。

{{< callout type="warning" >}}
worktree 可以將檔案分開，但不是沙盒。代理程式以您的作業系統帳號執行。如果代理程式不會詢問，本身也沒有沙盒，就能讀取、變更與傳送您能存取的所有內容。
{{< /callout >}}

## 啟動預設值 {#launch-defaults}

開啟 **Preferences → Agents**，即可在 **Launch defaults** 下方為您所有機器上的新代理程式選取預設的代理程式、模型、推理強度與權限：

| 項目 | 預設值 | 適用對象 |
| --- | --- | --- |
| **New agent tabs** | **Smart** 權限 | 您在啟動器中或使用 `leapmux agent open` 開啟的代理程式 |
| **Agents that an agent opens** | **Smart** 權限 | 由其他代理程式開啟的子分頁中的代理程式與審查代理程式 |
| **New automations** | **Smart** 權限 | **New Automation** 表單中的初始選項。現有的自動化會保留各自的設定。 |

當有兩個以上的 Worker 在線上時，透過 **Models from** 即可在不離開 Preferences 的情況下，查看其他 Worker 已安裝的代理程式與模型。每一列都可以指定選用的代理程式與模型（維持 **Not set** 則保留您最近使用的代理程式）、選定代理程式後可再指定選用的推理強度，以及選取權限（**Agent’s Default**、**Smart** 或 **Bypass**）。

LeapMux 開啟新代理程式時，會依下列順序決定每項設定：

1. 您在啟動器中、自動化表單中或透過命令列（`--provider`、`--model`、`--effort` 或 `--permissions`）明確指定的選擇。
2. [角色](/docs/workspace/shared-memory/#give-an-agent-a-role)中所選取代理程式的設定（如果該代理程式有設定）。
3. **Launch defaults** 中對應的列。如果目標 Worker 未安裝預設代理程式，LeapMux 會改用另一個可用的代理程式並保留該列的權限。如果該 Worker 上沒有已儲存的模型或推理強度，LeapMux 會直接略過。
4. 代理程式本身的預設模型、推理強度與模式，包括為沒有 **Smart** 模式的代理程式選取 **Smart** 的情況。

LeapMux 絕不會自行選取 **Bypass permissions**。只有在您在 **Launch defaults**、角色（包括 `.leapmux/conf/roles.yaml` 中的角色；請參閱[信任模型](/docs/security/trust-model/#content-that-you-did-not-write)）、啟動器或命令中選取 **Bypass** 時，LeapMux 才會以 **Bypass permissions** 啟動代理程式。代理程式可以使用 `leapmux agent defaults` 變更 **Launch defaults**。變更會立即生效，並在[需要您處理的分頁](/docs/workspace/attention/)中顯示一張 **Changed Launch Defaults** 卡片，供您查看差異、在 {{< duration account-store-retention >}}內還原任何較早的版本，或清除該卡片。如果卡片選取了 **Bypass** 或不經詢問就會執行工作的代理程式，側邊欄與 **Review…** 中都會顯示琥珀色警告。

## 新的代理程式可以做什麼 {#what-a-new-agent-can-do}

選取 **Smart**（預設值）時，提供 **Smart** 模式的代理程式都會以該模式啟動。選取 **Agent’s Default**，或代理程式沒有 **Smart** 模式時，則會以代理程式本身的預設模式啟動。不過，有 2 種代理程式仍會不經詢問就執行工作：Pi 一律如此；OpenCode 則要等到您將 **Permissions** 設為 **Ask Before Changes**，或撰寫會要求詢問的規則後，才會詢問。

{{< agent-start-modes >}}

如果您安裝的 Claude Code、Antigravity CLI 或 GitHub Copilot 拒絕 **Smart** 模式，代理程式會改回使用本身的預設模式，該模式會更常詢問您。[繼續先前的工作階段](/docs/agents/restart-and-fork/#resume-an-old-session)時，也可能以其他模式啟動。

## 選擇代理程式的詢問頻率 {#choose-how-much-the-agent-asks}

各種代理程式的模式名稱並不相同。只要代理程式具有這類模式，LeapMux 就會加上名稱統一的兩個捷徑：**Smart permissions** 與 **Bypass permissions**。

| 選擇 | 不經詢問就會執行的動作 | 適用情況 |
| --- | --- | --- |
| 會詢問的模式，例如 **Default** 或 **Manual** | 代理程式的規則允許的動作 | 您想查看每個有風險的動作。 |
| **Smart permissions** | 代理程式的安全檢查判定為安全的動作 | 您想減少核准要求。 |
| **Bypass permissions** | 所有動作 | 代理程式在容器中工作，或在失去也無妨的機器上工作。 |
| Plan 模式 | 讀取檔案，以及撰寫計畫 | 您想在代理程式變更檔案之前先看到計畫。 |

- 並非每個代理程式都有 **Smart permissions**。[功能矩陣](/docs/reference/agent-feature-matrix/#feature-smart-permissions-shortcut)列出哪些代理程式有此功能。這項檢查是代理程式的一部分，經常會使用模型，而模型可能會判斷錯誤，也可能會消耗 token。
- 除了 Pi 以外，每個代理程式都可以使用 **Bypass permissions**。部分代理程式仍會套用自己的拒絕規則。
- Muse Code 無法使用 Plan 模式。在 Antigravity CLI 中，Plan 模式不會阻止檔案變更。

{{< callout type="warning" >}}
**Bypass permissions** 會一直保持啟用，直到您離開此模式為止。在此期間，代理程式可以不經詢問就刪除檔案並執行任何命令。
{{< /callout >}}

### 變更模式 {#change-the-mode}

- **啟動之前：**\ 在啟動器的訊息輸入框下方選取模式。如果該處沒有顯示模式，請開啟 **More Agent Options**（**…**）。此選單也包含 **Smart permissions** 與 **Bypass permissions**。
- **工作階段進行中：**\ 在 composer 下方的狀態列中選取模式，或開啟 **+** 選單。
- **Plan 模式：**\ 與其他模式的選取方式相同，也可以在 composer 中按 `Shift+Tab`。此按鍵不適用於 Qoder CLI、Hermes 與 Pi。若使用 Hermes，請輸入 `/plan` 與工作內容。Pi 需要安裝[擴充功能](/agents/pi/)才能使用其 `/plan` 命令。

對於部分代理程式，模式只說明代理程式的工作方式，何時詢問則由第二項設定決定。[啟動模式表格](#what-a-new-agent-can-do)會在模式之後列出這項設定，例如 Grok Build 的 **Approvals**。您可以在啟動器的 **…** 中找到這項設定，在工作階段進行中則可在 **+** 選單中找到。狀態列只會顯示模式，因此對於這類代理程式，狀態列不會告訴您 **Bypass permissions** 是否已啟用。

若要離開 **Bypass permissions**，請變更決定代理程式何時詢問的設定。對於大多數代理程式，這項設定就是模式。對於具有第二項設定的代理程式，只變更模式並不足夠，必須變更第二項設定。在 Codex 中，請變更 **Approval Policy**，並一併變更 **Permissions**。

## 回應核准要求 {#answer-an-approval-prompt}

核准要求 **Permission required** 會出現在 composer 上方，並顯示代理程式想執行的命令或想進行的變更。代理程式會等待您的回應。

- 若要允許該動作，請按一下 **Allow**。如果核准要求提供 **Once**、**Session** 或更長的時間，請先選取核准的有效期間。代理程式可以將效期較長的核准儲存為自身設定中的規則。
- 若要拒絕該動作，請按一下 **Deny**。大多數代理程式會略過該動作並繼續工作。GitHub Copilot、Grok Build 與 OpenCode 則會結束回合。
- 若要拒絕並說明原因，請在 composer 中輸入原因或附加檔案，然後按一下 **Send Feedback**。代理程式會讀取原因並繼續工作。
- 若要改為停止回合，請按一下核准要求角落的方形 **Interrupt** 按鈕。

啟用[共享記憶](/docs/workspace/shared-memory/)時，對於代理程式用來讀取共享記憶與變更條目的命令（例如 `leapmux memory create`），LeapMux 本身會直接允許。對於[整理共享記憶的自動化](/docs/workspace/shared-memory/#tidy-up-regularly)，或由您親自執行時，LeapMux 也會直接允許 `leapmux memory check` 與 `leapmux memory tidy-next`。只要命令單獨執行，不含管線、變數、`--file` 旗標或第二個命令，您就不會看到核准要求。用來變更角色、指示、共享記憶設定或啟動預設值的命令不會自動核准，因此在 **Smart** 模式中的代理程式仍會先詢問 shell 權限。不過，如果代理程式在 Windows 機器上執行，您仍會看到每一個核准要求。

在這些按鈕旁，許多核准要求還會顯示減號、**Smart** 與 **Bypass**。**Smart** 與 **Bypass** 會在您核准的同時變更工作階段的模式。減號（**Unchanged**）則會維持原有模式。

如果代理程式沒有提供拒絕動作的方式，LeapMux 會顯示 **Cancel**。此按鈕會拒絕該動作並結束回合。

LeapMux 會將拒絕或回答時附加的每個檔案[儲存](/docs/agents/chat/#how-an-agent-reads-a-pdf)在代理程式所在的機器上，並將路徑提供給代理程式。

### 從側邊欄回應 {#answer-from-the-sidebar}

[**Workspaces** 下方的清單](/docs/workspace/attention/)會顯示所有代理程式的核准要求，每項要求都附有命令或檔案。命令或檔案下方還會顯示該要求的其他引數，例如逾時時間；如果該要求的資料夾不是代理程式的資料夾，也會顯示該資料夾。Hermes 會一併傳送其要求的原因。當該原因說明了命令的相關內容時，清單會在命令下方以句子顯示該原因；否則只會顯示在 **Review…** 的對話方塊中。您不需要開啟分頁。

- **Allow** 只會允許這一次動作，絕不會給予聊天中提供的任何持續有效的權限。不過，有些核准的效期會超過要求本身。例如，代理程式會記住您信任的資料夾，Codex 會將額外的權限保留到回合結束。對於這類核准，按鈕上方的文字會說明這一點，例如「Allow holds for this turn.」（此核准在目前的回合內有效）。
- **Allow** 旁的箭頭會開啟選單，其中包含 **Allow and Use Smart Permissions** 與 **Allow and Use Bypass Permissions**。這兩個選項都會允許該動作，接著變更工作階段的模式。選單只會顯示代理程式提供且目前尚未使用的模式。
- 如果您需要先查看更多內容才能決定，**Allow** 的位置會顯示 **Review…**。按一下該按鈕會開啟對話方塊，其中顯示全部內容，下方有 **Deny** 與 **Allow**。以下三種情況會顯示該按鈕：
  - 清單無法顯示完整的文字。有了該按鈕，您絕不會只看到命令的一部分就允許該命令。側邊欄越寬，能夠完整顯示的命令就越長。
  - 代理程式要變更檔案。清單只會顯示路徑與變更的行數，對話方塊則會顯示變更的實際內容。
  - LeapMux 不知道該項要求的部分引數。這時，對話方塊會說明這一點，按一下 **Open Chat** 即可開啟聊天。
- **Deny** 會拒絕該動作。如果拒絕也會結束回合，按鈕則會顯示為 **Deny & Stop**。如果需要代理程式繼續工作，請按一下該項目，然後在聊天中輸入原因並拒絕。

清單與對話方塊會以符號顯示每個不可見的字元，例如 `\u{200b}`。在命令、路徑、引數以及程式碼檔案的文字中，shell 不視為空格的空白字元也會如此顯示，例如不換行空格（`\u{a0}`）。

對話方塊會原樣顯示代理程式傳送的變更。磁碟上的檔案此時可能已有變動。有些工具只會傳送檔案的路徑。這時，對話方塊會說明 LeapMux 無法顯示變更的內容。您可以在聊天中查看代理程式先前執行的動作。

如果核准要求沒有提供對應的回應方式，或您必須查看完整的核准要求才能選擇，按鈕會停用。此時請按一下項目，然後在聊天中回應。
## 回答問題 {#answer-a-question}

{{< screenshot src="question-prompt-banner" alt="代理程式的提問，其中有 3 個選項、帶有 Type a custom answer 文字的欄位，以及 Stop、Use Recommended 與 Submit 按鈕" caption="選取選項，或輸入您自己的答案。" >}}

選取選項、在 composer 中輸入答案，或附加檔案，然後按一下 **Submit**。如果問題只接受一個選項，您的文字或檔案會取代該選項。如果問題接受多個選項，代理程式會同時收到您的文字、檔案與所選的選項。

- **Use Recommended** 會以「Go with the recommended option.」（採用建議的選項）回答每個尚未回答的問題。如果問題不接受文字，此按鈕會選取代理程式標示為建議的選項。如果代理程式沒有標示任何選項，此按鈕會停用。
- **Stop** 會拒絕回答。

有些問題不會讓代理程式停下來。此時 composer 上方會出現一行文字，說明代理程式提出了問題。準備好回答時，按一下 **Answer**。**Skip** 會關閉問題而不回答。

## 核准計畫 {#approve-a-plan}

在 Plan 模式中，代理程式會撰寫計畫，並以 **Plan ready for review** 要求您核准。

1. 在聊天中閱讀計畫。
2. 選取按鈕旁的權限。這些權限適用於您核准之後的工作：
   - 如果代理程式提供 **Smart**，則會預先選取此項。工作階段接著會以 **Smart permissions** 繼續。
   - **Bypass** 會不經詢問就執行所有動作。
   - 減號（**Unchanged**）會選取代理程式在計畫之後使用的模式：
     - Claude Code 會恢復為計畫之前的模式，即使該模式是 **Bypass permissions** 也一樣。如果 Claude Code 啟動時就處於 Plan 模式，則會恢復為 **Default**，此模式會詢問您。
     - Codex、GitHub Copilot 與 Oh My Pi 會保留目前的權限，即使目前的權限是 **Bypass permissions** 也一樣。
     - Antigravity CLI 使用 **Default**，會在變更檔案與執行命令之前先詢問。
     - Devin 使用 **Code**，會變更資料夾中的檔案，並在執行命令或變更資料夾外的檔案之前先詢問。
     - ZCode 使用 **Build**，會變更檔案與執行命令，並在執行有風險的動作之前先詢問。
     - Qoder CLI 使用 **Accept Edits**，會不經詢問就變更檔案。
   - Grok Build、DeepSeek Harness 與 Pi 不會顯示這類選擇，而是以目前的權限繼續。
3. 若要以只包含計畫的空白脈絡開始工作，請啟用 **Clear Context**。旁邊的數字顯示目前脈絡的使用比例。
4. 按一下 **Approve**。若要變更計畫，請在 composer 中輸入需要修正的內容或附加檔案，然後按一下 **Send Feedback**。**Reject** 會直接拒絕計畫而不說明原因。在這兩種情況下，代理程式都會留在 Plan 模式。

OpenCode、Command Code 與 Hermes 會撰寫計畫，但不會要求核准。在 OpenCode 與 Command Code 中，請自行變更模式以開始工作。

## 將密碼或金鑰提供給代理程式 {#give-an-agent-a-password-or-a-key}

部分代理程式可以要求您提供機密資訊，例如 Hermes 執行命令時所需的 `sudo` 密碼。在您按一下 **Show Value** 之前，欄位會隱藏該值。

- 瀏覽器只會將該值保留到您送出該值或重新載入頁面為止。
- LeapMux 只會將該值傳送給代理程式一次，且不會儲存。聊天會顯示 **Secret sent**。
- LeapMux 無法控制代理程式如何使用該值。

請勿以一般訊息傳送密碼。聊天會保留每則訊息。

## 使用命令列 {#use-the-command-line}

以預設組合啟動代理程式，或變更執行中代理程式的預設組合：

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

如果代理程式沒有該預設組合，`--permissions` 會失敗，而 `--permissions default` 會使用代理程式本身的預設模式。未指定 `--provider`、`--model`、`--effort` 或 `--permissions` 時，`leapmux agent open` 會使用您的啟動預設值（`leapmux agent defaults`）。`leapmux agent providers` 會列出每個代理程式的預設組合。

從終端機或指令碼回應代理程式：

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
leapmux agent deny <agent> --message "The build fails" --attach build.log
```

`leapmux agent requests` 會完整輸出每個要求，包括較長的命令與對檔案的變更。

若要允許動作，並在之後變更工作階段的模式，請加上預設組合：

```sh
leapmux agent approve <agent> --permissions smart
```

代理程式無法核准自己的要求，也無法變更自己的權限。由該代理程式開啟的終端機與代理程式，也無法代為核准或變更。不過，除了開啟自己的那個代理程式以外，代理程式可以核准其他代理程式的要求，也可以變更其他代理程式的權限。代理程式還可以開啟權限比自己更寬鬆的代理程式。若要了解您可以如何拒絕這項操作，請參閱[信任模型](/docs/security/trust-model/#what-an-agent-can-reach)。若要回答問題或提供機密資訊，請使用 [`leapmux agent answer`](/docs/reference/commands/agents/#leapmux-agent-answer)。此命令會透過隱藏輸入內容的提示來要求機密資訊，並拒絕直接寫在命令中的機密資訊。

## 如果發生問題 {#if-something-goes-wrong}

- **啟用 Clear Context 後，LeapMux 沒有傳送您的核准：**\ LeapMux 無法讀取代理程式的計畫。如果以新的脈絡開始工作，其中不會包含該計畫。請停用 **Clear Context**，然後再次核准計畫。
- **沒有 Smart permissions：**\ 您的代理程式未提供此功能，或是您的帳號或其管理員不允許使用。
- **代理程式沒有繼續，也沒有顯示核准要求：**\ 可能有其他代理程式或子代理程式正在等待您。側邊欄會列出需要您處理的分頁。請參閱[需要您處理的分頁](/docs/workspace/attention/)。
- **macOS 要求存取資料夾：**\ 這項詢問來自 macOS，而不是代理程式。如需一次處理完畢的方法，請參閱[安裝 LeapMux](/docs/getting-started/installation/)。

## 相關頁面 {#related}

- [與代理程式聊天](/docs/agents/chat/)：停止代理程式，以及變更其他設定。
- [Worktree 與分支](/docs/workspace/worktrees-and-branches/)：為每個代理程式提供專屬的檔案副本。
- [功能矩陣](/docs/reference/agent-feature-matrix/)：各個代理程式的核准、提問與 Plan 模式支援情況。
