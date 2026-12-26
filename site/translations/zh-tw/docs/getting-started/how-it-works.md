---
title: "LeapMux 的運作方式"
description: "介紹 LeapMux 的 3 個元件、文件使用的術語（Hub、Worker、Frontend、工作空間、tile、分頁與 checkout），以及資料的儲存位置。"
type: docs
weight: 4
source_blob: b312247284aacc4755245e3857f878c6bb6e7236
---

本頁介紹 LeapMux 的元件，以及其他文件頁面使用的術語。不需要先閱讀本頁也能開始使用：在單一電腦上，LeapMux 會自動執行所有元件。

## 3 個元件 {#the-three-parts}

無論採用哪種部署方式，LeapMux 都由相同的 3 個元件組成：

- **Frontend：**\ 您看到的應用程式，也就是 LeapMux Desktop，或網頁瀏覽器中的頁面。
- **Worker：**\ 執行代理程式與終端機的程式，在存放程式碼的電腦上運作。一套部署可以有多個 Worker，每台電腦各一個。
- **Hub：**\ 位於兩者之間的伺服器，負責處理登入、記住您的工作空間與版面配置，並在 Frontend 與 Worker 之間傳遞訊息。

```mermaid
flowchart LR
  FE["Frontend（桌面應用程式或瀏覽器）"]
  Hub["Hub（登入、版面配置、中繼）"]
  W1["筆記型電腦上的 Worker（代理程式、終端機、檔案）"]
  W2["伺服器上的 Worker（代理程式、終端機、檔案）"]

  FE <--> Hub
  Hub <--> W1
  Hub <--> W2
```

各元件的執行位置取決於部署方式：

- **Solo 模式：**\ Hub 與一個 Worker 在同一台電腦上一起執行。在 LeapMux Desktop 中選取 **Solo**，或執行 `leapmux up`，都會以此模式運作。此模式只有一個帳號，供一個人使用。
- **Distributed 模式：**\ Hub 在伺服器上執行，存放程式碼的每台電腦則各自執行一個 Worker。多人可以共用一個 Hub。

Solo 模式也可以加入更多電腦。若要決定採用哪一種部署方式，請參閱[選擇部署方式](/docs/getting-started/choose-a-setup/)。

## 視窗的組成 {#what-you-see-in-the-window}

視窗分為 3 欄：

- **左側邊欄：**\ **Workspaces**、**Archived**、**Workers** 與 **Usage** 區段。
- **中央：**\ 單一工作空間的分頁，排列在各個 tile 中。
- **右側邊欄：**\ 目前分頁的 **Files**、**Artifacts**、**Goals & To-dos** 與 **Background tasks** 區段。

下列 4 個術語說明工作的組織方式：

| 術語 | 說明 | 結束時機 |
| --- | --- | --- |
| 工作空間（workspace） | 一項工作專用的空間，有自己的分頁與版面配置。其中的分頁可以使用任何機器上的任何資料夾。 | 封存或刪除工作空間時 |
| Tile | 中央區域的一個區塊，有自己的分頁列。分割 tile 即可同時查看多個分頁。 | 關閉 tile 時。其中的分頁可以移至其他 tile。 |
| 分頁 | 一個代理程式、終端機、瀏覽器頁面、檔案、圖片或 artifact。用量儀表板與 artifact 清單也是分頁。 | 關閉分頁時 |
| Checkout | 包含儲存庫工作副本的資料夾，可以是您自己的資料夾，也可以是 git worktree。每個代理程式都在一個 checkout 中工作。 | 刪除資料夾時。關閉分頁不會刪除 checkout，除非您選擇刪除 worktree。 |

另外還有兩個術語，指的是視窗的特定部分。**啟動器**（launcher）是用來開啟分頁的表單。**composer** 是聊天下方的訊息輸入框。

每個代理程式、終端機與檔案都屬於一個 Worker，也就是您在開啟分頁時選取的 Worker。只有在該 Worker 執行中且已連線時，才能使用這些項目。

每個工作空間都屬於一個帳號。同一個 Hub 上的其他人無法開啟該工作空間，LeapMux 也沒有共用工作空間的設定。

## 資料的儲存位置 {#where-your-data-lives}

- **Worker：**\ 儲存庫、與代理程式的對話、終端機的輸出，以及 artifact。每個 Worker 也會保存您所有工作空間的標題，以及代理程式的[共享記憶](/docs/workspace/shared-memory/)。
- **Hub：**\ 帳號、版面配置與偏好設定。
- **瀏覽器或桌面應用程式：**\ 您檢視過的訊息副本，以及工作空間最後已知的標題，讓這些內容能快速顯示。

在單一電腦上使用 LeapMux 時，以上所有資料都會留在該電腦上。若要查看所有檔案的清單，並了解 LeapMux 如何保護各個檔案，請參閱[加密與資料](/docs/security/encryption-and-data/)。

## 加密的保護範圍 {#what-encryption-protects}

Frontend 與 Worker 會加密彼此傳送的所有內容。Hub 轉送的是加密後的訊息，因此只從旁觀察的 Hub 無法讀取您的聊天、終端機或檔案內容，也無法讀取經由 Hub 在 Worker 之間傳遞的工作空間標題與共享記憶。不過，Hub 仍看得到名稱與時間，例如您的使用者名稱與每則訊息的時間。Hub 也負責確認您的身分，因此如果攻擊者控制了 Hub，加密就無法保護您。若要了解確切的限制，請參閱[信任模型](/docs/security/trust-model/)。

## 重新啟動後保留的內容 {#what-survives-a-restart}

LeapMux 重新啟動後，工作空間、分頁與對話都會恢復，您可以傳送新訊息來繼續工作。對於因重新啟動而中斷的回合，LeapMux 不會再次執行。終端機會顯示最後的畫面，但其中的程式已經結束。在終端機中按 Enter 鍵，即可啟動新的 shell。如需其他所有情況（例如睡眠與登出）的說明，請參閱[哪些會停止，哪些會繼續執行](/docs/machines/keep-agents-running/)。

## 後續步驟 {#next-steps}

- [選擇部署方式](/docs/getting-started/choose-a-setup/)：決定 Hub 與 Worker 的執行位置。
- [啟動代理程式](/docs/agents/start-an-agent/)：了解新代理程式表單中的每個選項。
- [Worktree 與分支](/docs/workspace/worktrees-and-branches/)：為每個代理程式提供專屬的 checkout，並推送其工作成果。
- [詞彙表](/docs/reference/glossary/)：查詢其他術語。
