---
title: "啟動代理程式"
description: "在 LeapMux 中啟動程式開發代理程式：選擇資料夾、Git worktree、模型與權限，然後傳送第一則訊息，或一次啟動多個代理程式。"
type: docs
weight: 1
source_blob: 4900dfb9417f3dabd0bda37dcb403cc3a4c7aba6
---

在您選擇的資料夾中啟動程式開發代理程式，可以附上第一則訊息，也可以不附。

## 開始之前 {#before-you-begin}

您需要：

- 代理程式的命令列程式，安裝在執行該代理程式的機器上。請先在終端機中啟動該程式一次並登入。LeapMux 會使用該登入資訊。[代理程式頁面](/agents/)說明各個代理程式的設定方式。
- 供代理程式使用的資料夾，例如 Git 儲存庫。如果工作不屬於任何專案，請使用 [Scratch 資料夾](#work-without-a-project)。

## 啟動一個代理程式 {#start-one-agent}

{{< screenshot src="new-agent-dialog" alt="啟動器，其中有 Agent、Terminal 與 Browser 模式，一列用於機器、資料夾、Git 模式與選項的按鈕，含有第一項工作的訊息輸入框，以及包含代理程式、推理強度、權限模式、Keep Draft 與 Send 的底部列" caption="啟動器：訊息輸入框上方決定代理程式在何處執行，下方決定如何執行。" >}}

1. 按一下分頁列中的 **New Agent**。在較窄的 tile 與手機上，則會改為顯示單一的 **+** 按鈕。在 LeapMux Desktop 中，您也可以按 `⌘N` / `Ctrl+N`。啟動器隨即開啟。取得焦點的空白 tile 會直接顯示啟動器。
2. 查看訊息輸入框上方的一列按鈕。第一個按鈕顯示執行代理程式的機器名稱。如果是您自己的電腦，則會顯示其主機名稱。按一下該按鈕即可選擇其他機器。
3. 第二個按鈕顯示[目前分頁的資料夾](/docs/workspace/open-a-tab/#the-folder-of-a-new-tab)。若要變更，請按一下該按鈕並選取資料夾。您可以按一下 **Pinned** 或 **Recent** 下方的資料夾，或在樹狀目錄中找到資料夾，然後按一下 **Use Folder**。
4. 如果是 Git 儲存庫，下一個按鈕會顯示分支與 Git 模式，例如 `main · Use Current State`。按一下該按鈕，然後選擇代理程式的工作位置：
   - **Use Current State** 會在您選取的資料夾中工作。
   - **Create New Worktree** 會在新的分支上建立儲存庫的獨立副本。當兩個代理程式在同一個儲存庫中工作時，請使用此選項。如需所有 Git 模式的說明，請參閱 [Worktree 與分支](/docs/workspace/worktrees-and-branches/)。
5. 在訊息輸入框下方，按一下顯示代理程式與模型的控制項，例如 `Claude Code · Sonnet`。選取代理程式及其模型。
6. 輸入工作內容，然後按一下 **Send**。若要新增檔案，請按一下迴紋針按鈕，或將檔案貼到輸入框中。若要啟動代理程式而不指派工作，請將輸入框留空，然後按一下 **Open Without Sending**。

啟動器會變成聊天畫面。您會看到自己的訊息，代理程式也隨即開始工作。

如果步驟 5 的清單中沒有您的代理程式，請在該機器上安裝其程式，然後按一下清單搜尋欄位旁的重新整理按鈕。若要了解其他可能使代理程式未列出的原因，請參閱[解決代理程式與終端機問題](/docs/troubleshooting/agents-and-terminals/)。

{{< screenshot src="launcher-model-picker" alt="啟動器訊息輸入框下方已開啟的清單。其中有 Search agent or model 欄位，旁邊是重新整理按鈕，每個代理程式各占一列。Claude Code 的列已展開並顯示 5 個模型，勾號表示已選取 Sonnet。" caption="搜尋欄位旁的按鈕會重新尋找機器上的代理程式，並向每個代理程式查詢目前可用的模型。" >}}

在步驟 3 中，樹狀目錄上方的眼睛圖示會顯示隱藏檔案，房子圖示則會開啟您的家目錄。在 Windows 上，可以使用路徑旁的選單選取磁碟機。

若要以預設設定立即啟動代理程式，請開啟 **New Agent** 旁的箭頭選單（**More Options**），然後按一下代理程式的圖示。代理程式同樣會在目前分頁的資料夾中啟動。

## 選擇模型、推理強度與權限 {#choose-the-model-the-effort-and-the-permissions}

訊息輸入框下方的控制項決定代理程式的執行方式。可用的控制項取決於代理程式與模型：

- **代理程式與模型：**\ 在清單中搜尋，或在清單頂端選取最近使用的模型。如果您在[啟動預設值](/docs/agents/permissions/#launch-defaults)中設定了預設代理程式與模型，只要目標 Worker 已安裝該代理程式與模型，新開啟的啟動器就會自動選取。
- **推理強度：**\ 模型在回答之前思考的深入程度。如果已設定啟動預設值的推理強度，新的代理程式會使用該設定；否則使用其自身設定中的推理強度。請參閱[推理強度](/docs/agents/chat/#effort)。
- **模式：**\ 代理程式的工作方式，例如 Plan 模式。對於大多數代理程式，模式也決定代理程式不經詢問就會做哪些事。新的代理程式會使用您在[啟動預設值](/docs/agents/permissions/#launch-defaults)中設定的權限啟動。
- **More Agent Options**（**…** 按鈕）：**Smart permissions**、**Bypass permissions** 與代理程式的其他設定。在較窄的 tile 中，以及對於部分代理程式，模式也位於此處。

訊息輸入框上方的 **No Role** 按鈕可從您的帳號或儲存庫中的 `.leapmux/conf/roles.yaml`，為代理程式指定[角色](/docs/workspace/shared-memory/#give-an-agent-a-role)，例如「Reviewer」（審查者）。只要至少有一個角色，或共享記憶已啟用，就會顯示此按鈕。角色包含給代理程式的指示，並會選取清單中第一個能在該機器上運作的代理程式；在角色選單中按一下 **Agents of** `<role>` 下方的項目，即可選擇該角色的其他代理程式。

除了代理程式本身，其他項目之後都可以變更。角色位於分頁的選單中，其他設定則位於聊天中。

## 從同一份草稿啟動多個代理程式 {#start-several-agents-from-one-draft}

**Keep Draft** 需要有工作空間。用來建立工作空間的啟動器（標題為 **Start Working**）不會顯示此選項。[分叉](/docs/agents/restart-and-fork/#fork-a-conversation)的啟動器也不會顯示。

1. 傳送之前，選取 **Keep Draft**。
2. 輸入第一項工作，然後按一下 **Send**。代理程式會在背景的分頁中啟動。啟動器會保持開啟，訊息輸入框會清空，資料夾、代理程式與設定則會保留。
3. 輸入下一項工作並傳送。

使用 **Create New Worktree** 時，啟動器會為每個代理程式建議新的分支名稱，因此每個代理程式都有自己的 worktree。若只要在單次啟動時保留草稿，請按 `⌥⌘Enter` / `Ctrl+Alt+Enter`。

## 為代理程式新增更多資料夾 {#give-the-agent-more-folders}

代理程式可以在多個資料夾中工作，例如 API 及其用戶端。

1. 按一下資料夾旁的 **+**（**Add Folder**），選取第二個資料夾，然後按一下 **Use Folder**。
2. 檢查新增列中的完整路徑。**Remove** 會移除該資料夾。

{{< screenshot src="agent-directories" alt="啟動器，其中有 payments-api 資料夾，下方一列是第二個資料夾 telemetry-store，並有 Make Primary 與 Remove 按鈕" caption="第一列的資料夾是主要資料夾。下方各列顯示其他資料夾。" >}}

第一列的資料夾是主要資料夾。代理程式會在該資料夾中啟動，Git 模式也套用於該資料夾。**Make Primary** 會對調這兩個資料夾。您最多可以新增 32 個資料夾。

代理程式的權限仍然適用，因此在讀取或變更所新增資料夾中的檔案之前，代理程式可能會先詢問。

Hermes、Pi 與 Grok Build 只能在一個資料夾中工作。如果您在新增資料夾之後選取 Hermes 或 Pi，請按一下 **Use Primary Only**。如果有多個資料夾，Grok Build 會無法啟動。

## 在沒有專案的情況下工作 {#work-without-a-project}

Scratch 資料夾是 LeapMux 為單一代理程式或單一終端機建立的全新資料夾。在啟動器中，按一下資料夾旁的 **Scratch**。這會取消選取您先前選擇的資料夾。如果您先前新增了資料夾或變更了 Git 模式，則會出現提供 **Undo** 的訊息。若要改回使用自己的資料夾，請再按一下 **Scratch**。

關閉分頁後，檔案仍會留在該機器上。若要再次找到這些檔案，請在關閉分頁時出現的訊息中按一下 **View Folders**，或在資料夾清單中選取 **Previous Scratch Folders**。清單會顯示每個資料夾是多久以前建立的。

對於您自己開啟的分頁，只有在您要求時，LeapMux 才會刪除 Scratch 資料夾。請在 **Previous Scratch Folders** 中按一下資料夾旁的 **Delete**，或在[刪除工作空間](/docs/workspace/archive-and-delete/#decide-what-a-deletion-takes-with-it)時選取核取方塊。這兩種方式都會刪除資料夾中的所有檔案，且無法復原。對於由[自動化執行](/docs/automations/runs/#cleanup-of-old-runs)建立的 Scratch 資料夾，除非您接管了該次執行或釘選了該分頁，否則自動清理會隨該次執行一併刪除該資料夾。

新資料夾中有一個 `.leapmux` 子資料夾。當您重新開啟 Scratch 資料夾時，LeapMux 會透過這個子資料夾來識別 Scratch 資料夾。如果工具需要空白資料夾，請為該工具另建一個子資料夾。

**若要重新開啟 Scratch 資料夾，請保留 `.leapmux`。** 刪除這個子資料夾也會一併刪除其中的計畫與上傳的檔案。若要清除暫存檔案，請只刪除 `.leapmux/tmp`。

Scratch 資料夾沒有 Git 模式，您也無法在 Scratch 資料夾中繼續對話，或將對話分叉到 Scratch 資料夾。

## 設定標題，或在其他分頁之下開啟代理程式 {#set-the-title-or-open-the-agent-under-another-tab}

大多數啟動作業不需要的設定，可以在訊息輸入框上方的按鈕列中按一下 **Options** 來變更：

- **Placement：**\ 選擇 **Top-level**，或選擇 **Child tab** 以在其他分頁之下開啟代理程式。
- **Title：**\ 分頁的名稱。LeapMux 會建議一個名稱。
- **Resume an existing session：**\ 繼續先前的對話。請參閱[繼續先前的工作階段](/docs/agents/restart-and-fork/#resume-an-old-session)。
- **Start without the memory of the workspace：**\ 代理程式不會取得此工作空間的指示與條目。如果需要獨立的意見，請使用此選項。代理程式仍會取得儲存庫、其角色與 **You** 層級的指示與條目，也可以使用命令讀取其他指示與條目。只有在[共享記憶](/docs/workspace/shared-memory/)啟用時，才會顯示此核取方塊，但新工作空間的啟動器不會顯示。

Muse Code 會在此處增加 **Folder trust**，用來決定是否載入專案的設定。

## 從命令列啟動代理程式 {#start-an-agent-from-the-command-line}

若要查看機器提供哪些代理程式，以及各代理程式的模型、廠商與選項預設值，請執行：

```sh
leapmux agent providers --options
```

傳入提供者名稱（例如 `leapmux agent providers claude --options`）即可查看單一代理程式，或加上 `--refresh` 以即時探測代理程式。

下列命令會為儲存庫 `~/src/shop` 建立 `fix-login` 分支的 worktree，在該 worktree 中啟動 Claude Code，並傳送第一則訊息：

```sh
leapmux agent open --provider claude --dir ~/src/shop --worktree fix-login --message "Fix the failing login test"
```

若要為代理程式指定角色，請加上 `--role <role>`；若要從角色的清單中選取特定的代理程式，請加上 `--role-agent <number>`。`leapmux agent open --role <role>` 會在標準錯誤輸出印出一則說明，列出實際啟動的程式、模型、推理強度、權限、選項與機器。結果會顯示代理程式的 ID。其他命令（例如 `leapmux agent send`）會使用此 ID。如需所有旗標的說明，請參閱 [`leapmux agent open`](/docs/reference/commands/agents/#leapmux-agent-open)。

## 相關頁面 {#related}

- [與代理程式聊天](/docs/agents/chat/)：代理程式執行時，您可以進行的操作。
- [權限與核准](/docs/agents/permissions/)：代理程式不經詢問就會做哪些事。
- [平行執行代理程式](/docs/guides/parallel-agents/)：將一項工作分配給多個代理程式。
- [開啟分頁](/docs/workspace/open-a-tab/)：草稿、子分頁，以及未完成的啟動作業。
