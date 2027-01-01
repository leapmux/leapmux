---
title: "Artifact 群組"
description: "將代理程式產生的相關螢幕擷取畫面、報告與表格保留在同一個群組中。您可以依序瀏覽圖庫、下載為 ZIP 檔案，以及發布資料夾。"
type: docs
weight: 12
source_blob: 99d975eff6b2a136fa9cd80ab0607f4a832ca4f3
---

**artifact 群組**是存放相關 [artifact](/docs/workspace/artifacts/) 的資料夾，例如一次測試執行的螢幕擷取畫面與報告。群組中可以包含子群組，其中的每個 artifact 都會保留各自的版本。

## 從代理程式取得群組 {#get-a-group-from-an-agent}

1. 要求代理程式提供多個相關的結果，例如：

   ```text
   Take screenshots of each checkout step on a desktop and on a phone, and publish them as one artifact group.
   ```

2. 聊天中會出現一張代表整個群組的卡片，並顯示前幾張圖片的縮圖。按一下縮圖，即可在聊天畫面上預覽圖片。若要預覽其他檔案，請按一下 **View Contents**，再按一下檔案名稱。若要檢視圖庫，請按一下卡片上的 **Open in Tab**。

在預覽中，按一下 **Previous Item** 或 **Next Item**，即可依序瀏覽整個群組，包括子群組中的項目。也可以按 `[` 或 `]` 切換項目。按 `Esc` 返回聊天。

代理程式變更檔案並再次發布該資料夾時，該檔案會產生新版本，而群組維持不變。已開啟的分頁不需要重新載入，就會顯示這項變更。

## 瀏覽群組 {#look-through-a-group}

群組的分頁開啟時會顯示圖庫。左側清單會列出其中的子群組與 artifact。當 tile 較窄時，清單會移到圖庫上方。在手機上，頂端的選單會取代左側清單。

- **選擇要顯示的內容：**\ **This Folder** 會顯示單一資料夾中的子群組與 artifact。**All Items** 會將所有子群組中的 artifact 一起顯示。標題下方的按鈕只會顯示單一類型，例如圖片。**List** 會改以資料列顯示，而非圖片。
- **開啟 artifact：**\ 按一下該 artifact 的卡片。分頁隨即會顯示該 artifact 及其各個版本，就像在[獨立分頁](/docs/workspace/artifacts/#read-and-compare)中一樣。**Open in Tab** 會開啟獨立分頁。
- **前往下一個項目：**\ 按一下 **Previous Item** 或 **Next Item**，或按 `[` 或 `]`。您會依序瀏覽圖庫當時顯示的 artifact，因此先篩選圖片類型，就能只查看圖片。按 `Esc` 可返回圖庫。
- **開啟子群組：**\ 在圖庫或清單中按一下該子群組。**Open Group in Tab** 會在獨立分頁中開啟該子群組。

artifact 或子群組上方的路徑以 **Gallery** 開頭。按一下這個按鈕即可返回群組的最上層。如果路徑沒有足夠的空間顯示資料夾名稱，請從 **Parent Folders**（⋯）選單中選取資料夾。

## 保留、連結與隱藏群組 {#keep-link-and-hide-a-group}

- **保留副本：**\ 按一下圖庫中的 **Download Archive**。ZIP 檔案會包含每個 artifact 的最新版本，並保留群組中的資料夾結構。
- **連結至群組：**\ 按一下 **Copy Group Link**。該連結只有您自己的帳號才能開啟。
- **再次找到群組：**\ **Artifacts** 區段與 **Artifacts Library** 都會將群組顯示為單一列。在 Artifacts Library 中，按一下該列的箭頭即可查看其中的內容。搜尋也會找到群組內的檔案。
- **隱藏群組：**\ 在 Artifacts Library 中選取該列，然後按一下 **Hide**。這會隱藏群組中的所有項目。聊天中的連結仍然有效。

## 使用命令發布資料夾 {#publish-a-folder-from-a-command}

代理程式會在回合中使用這些命令，您也可以在終端機分頁中使用。

1. 發布資料夾。將 `<folder>` 替換為該資料夾的路徑。其中的每個資料夾都會成為子群組。

   ```sh
   leapmux artifact group publish <folder> --title "Test run" --json
   ```

   命令的回應會包含 `groupId`。

2. 變更部分檔案後，再次發布同一個資料夾。將 `<group>` 替換為 `groupId`。

   ```sh
   leapmux artifact group revise <group> <folder> --json
   ```

   每個變更過的檔案都會產生新版本。新增的檔案會成為群組中的新 artifact。

3. 檢查結果：

   ```sh
   leapmux artifact group get <group> --json
   ```

下列選項在指令碼中很有用：

- **排除檔案：**\ 傳入 `--exclude "*.log"`。LeapMux 一律會排除 `.git`。
- **將逐一發布的 artifact 歸入群組：**\ 為每個 artifact 傳入 `--artifact <artifact>`，可以同時指定資料夾，也可以不指定。每個 artifact 都會連同其所有版本一起移入群組。artifact 會保留其檔案名稱；如果沒有檔案名稱，則使用其標題。如果群組中已有該名稱，LeapMux 會加上編號，例如 `screenshot-2.png`。
- **已移除的檔案：**\ 即使檔案已不在資料夾中，對應的 artifact 仍會留在群組中。傳入 `--prune` 即可將該 artifact 從群組中移除。
- **單一檔案：**\ `leapmux artifact publish <file> --group <group>` 會將單一 artifact 新增至群組。
- **不在聊天中顯示卡片：**\ 傳入 `--no-card`。
- **ZIP 檔案：**\ `leapmux artifact group get <group> --output <file>` 會下載該群組。

可以[讀取其他 Worker 上的群組](/docs/workspace/artifacts/#read-from-another-worker)，並使用 `leapmux artifact group revise <group> --worker <worker> --title "Final results"` 變更群組的標題或摘要。若要發布檔案，請使用存放該群組的 Worker 上的分頁。

[artifact 命令參考資料](/docs/reference/commands/artifacts/)列出所有旗標，以及用來為每個檔案分別指定標題的資訊清單（manifest）格式。

## 相關頁面 {#related}

- [Artifact](/docs/workspace/artifacts/#limits)：版本、引用、匯出與所有限制。
- [解決 artifact 問題](/docs/troubleshooting/artifacts/)：群組過大，以及 LeapMux 拒絕新版本的情況。
