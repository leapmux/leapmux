---
title: "取得第二意見"
description: "在合併變更之前，讓另一家公司的代理程式進行審查：可以在應用程式中操作、使用 /leapmux-review 技能，或使用會檢查回覆的指令碼。"
type: docs
weight: 4
source_blob: 5a52a44534999d542fad4486db3787be3dd329cf
---

讓代理程式審查自己的變更，經常會再次漏掉同一個錯誤。本指南說明如何讓第二個代理程式使用其他公司的模型查看變更，並回報問題所在。

在範例中，由 Claude Code 撰寫變更，再由 Codex 審查。

## 開始之前 {#before-you-begin}

- 分支上的變更，無論是否已提交。
- 可以在 LeapMux 中使用的第二個代理程式。請參閱[支援的代理程式](/agents/)。

## 在應用程式中 {#in-the-app}

1. 選取撰寫變更的代理程式的分頁。這樣新的代理程式就會在同一個資料夾中啟動。
2. 按一下分頁列上的 **New Agent**。保留 **Use Current State**，讓負責審查的代理程式看到相同的檔案。
3. 在訊息輸入框下方選取 Codex。
4. 按一下 **More Agent Options**（**…**）。在 **Settings** 清單中，開啟 **Permissions**，然後選取 **Read Only**。這樣 Codex 在變更檔案之前，就會先徵求您的同意。如果使用其他代理程式，請保留會徵求您同意的模式。
5. 輸入工作內容，然後按一下 **Send**：

   ```text
   Review the change on this branch against main, including the changes without a commit. Look for wrong conditions, missing error handling, and race conditions. Do not change any file. Report each problem with its file, its line, and an example that shows it.
   ```

6. 閱讀報告，並在程式碼中確認每個問題。負責審查的代理程式也可能出錯。
7. 在聊天中選取正確的問題報告，然後按一下 **Copy**。將內容貼到第一個代理程式的 composer 中，並要求修正。
8. 關閉負責審查的代理程式的分頁。資料夾與變更會保留。

## 使用技能 {#with-the-skill}

撰寫變更的代理程式可以自行啟動負責審查的代理程式。[安裝 Agent Skills](/docs/cli/agent-skills/)，然後在該代理程式的分頁中傳送下列訊息：

```text
/leapmux-review --provider codex Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

負責審查的代理程式會以子分頁的形式開啟。您的代理程式會等待審查完成，將每個回報的問題與程式碼比對，並告訴您哪些問題確實存在。

若要平行執行兩個來自不同模型廠商的審查代理程式，並彙整兩者發現的問題，請傳入 `--reviewers 2`（或重複指定 `--provider`）：

```text
/leapmux-review --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

若要透過[角色](/docs/workspace/shared-memory/#give-an-agent-a-role)使用您偏好的審查代理程式與指示，請傳入 `--role <role>`（可加上 `--reviewers <n>` 限制該角色最多開啟幾個就緒的代理程式）：

```text
/leapmux-review --role Reviewer --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

## 透過指令碼執行 {#from-a-script}

指令碼需要可以讀取的回覆。使用 `--output-schema` 時，LeapMux 會依據 JSON Schema 檢查回覆。如果回覆不符合，LeapMux 會再次要求代理程式回覆，最多兩次。

請在變更所在的資料夾中，於 LeapMux 的終端機分頁執行下列命令。LeapMux 會在該處設定 `LEAPMUX_DIR`，並讓 Git 忽略其下的 `tmp` 資料夾。首先，撰寫結構描述（schema）：

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/review-schema.json" <<'EOF'
{
  "type": "object",
  "required": ["verdict", "findings"],
  "properties": {
    "verdict": { "type": "string", "enum": ["approve", "changes_requested"] },
    "findings": {
      "type": "array",
      "items": {
        "type": "object",
        "required": ["severity", "file", "line", "problem"],
        "properties": {
          "severity": { "type": "string", "enum": ["high", "medium", "low"] },
          "file": { "type": "string" },
          "line": { "type": "integer" },
          "problem": { "type": "string" }
        }
      }
    }
  }
}
EOF
```

然後啟動負責審查的代理程式，並等待其回覆：

```sh
leapmux agent open --provider codex --title change-review --no-focus \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json" \
  --message "Review the change on this branch against main, including the changes without a commit. Do not change any file."
```

命令會顯示 JSON 格式的回覆，結束代碼為 `0`。未指定 `--provider`、`--model`、`--effort` 或 `--permissions` 時，`leapmux agent open` 會使用您的[啟動預設值](/docs/agents/permissions/#launch-defaults)。如果執行逾時、負責審查的代理程式正在等待您的核准，或沒有任何回覆符合結構描述，結束代碼則為 `6`。在這種情況下，請查看該代理程式需要什麼：

```sh
leapmux agent requests title:change-review
leapmux agent messages title:change-review --limit 5
```

回應該代理程式，或給予更多時間。然後再次要求回覆，因為 LeapMux 只有在命令等待回覆時才會檢查回覆：

```sh
leapmux agent send title:change-review "Report the result now." \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

最後，關閉負責審查的代理程式。`--worktree keep` 可以確保資料夾與分支會保留：

```sh
leapmux agent close title:change-review --worktree keep
```

`leapmux skill show leapmux-review --reference review-schemas` 會顯示更多結構描述，例如用於審查計畫的結構描述。

## 後續步驟 {#next-steps}

- [審查變更並傳送評論](/docs/guides/review-a-change/)：對個別程式碼行傳送您自己的評論。
- [從 CI 執行代理程式](/docs/guides/run-in-ci/)：從 CI 作業執行代理程式。
- [Agent Skills](/docs/cli/agent-skills/)：使用 `/leapmux-council`，請多個代理程式協助做出一項困難的決定。
