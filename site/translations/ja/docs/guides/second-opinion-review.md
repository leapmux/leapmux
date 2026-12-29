---
title: "セカンドオピニオンを得る"
description: "変更をマージする前に、別の会社のエージェントにレビューさせます。アプリ、/leapmux-reviewスキル、返信を検証するスクリプトのいずれかを使えます。"
type: docs
weight: 4
source_blob: 5a52a44534999d542fad4486db3787be3dd329cf
---

エージェントが自分の変更を自分でレビューすると、同じ間違いをまた見落とすことがよくあります。このガイドでは、別の会社のモデルを使う2つ目のエージェントに変更を確認させ、問題を報告させる方法を説明します。

この例では、Claude Codeが変更を加え、Codexがその変更をレビューします。

## 始める前に {#before-you-begin}

- ブランチ上の変更。コミット済みかどうかは問いません。
- LeapMuxで動作する2つ目のエージェント。「[対応エージェント](/agents/)」を参照してください。

## アプリでの操作 {#in-the-app}

1. 変更を加えたエージェントのタブを選択します。こうすると、新しいエージェントが同じフォルダーで起動します。
2. タブバーの**New Agent**をクリックします。レビュアーが同じファイルを読めるように、**Use Current State**を選択したままにします。
3. メッセージ入力欄の下でCodexを選択します。
4. **More Agent Options**（**…**）をクリックします。**Settings**の一覧で**Permissions**を開き、**Read Only**を選択します。こうすると、Codexはファイルを変更する前に確認を求めます。ほかのエージェントの場合は、確認を求めるモードのままにします。
5. タスクを入力し、**Send**をクリックします。

   ```text
   Review the change on this branch against main, including the changes without a commit. Look for wrong conditions, missing error handling, and race conditions. Do not change any file. Report each problem with its file, its line, and an example that shows it.
   ```

6. レポートを読み、それぞれの問題をコードで確認します。レビュアーが間違っていることもあります。
7. 正しい指摘をチャットで選択し、**Copy**をクリックします。それを最初のエージェントのコンポーザーに貼り付け、修正を依頼します。
8. レビュアーのタブを閉じます。フォルダーと変更は残ります。

## スキルを使う {#with-the-skill}

変更を加えたエージェント自身が、レビュアーを起動することもできます。[Agent Skillsをインストール](/docs/cli/agent-skills/)し、そのエージェントのタブで次のメッセージを送ってください。

```text
/leapmux-review --provider codex Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

レビュアーが子タブとして開きます。元のエージェントは、レビュアーを待ち、報告された問題をそれぞれコードと照らし合わせて、どれが実際の問題かを知らせます。

異なるモデルベンダーの2つのレビュアーを並列で実行し、それぞれの指摘を統合するには、`--reviewers 2`を指定してください（`--provider`を繰り返し指定することもできます）。

```text
/leapmux-review --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

使いたいレビュアーと指示を定義した[ロール](/docs/workspace/shared-memory/#give-an-agent-a-role)を使うには、`--role <role>`を指定してください（ロール内の利用可能なエージェントのうち起動する数の上限を指定するには、`--reviewers <n>`を併用します）。

```text
/leapmux-review --role Reviewer --reviewers 2 Review the change on this branch against main. Look for wrong conditions, missing error handling, and race conditions.
```

## スクリプトから実行する {#from-a-script}

スクリプトには、読み取れる形式の返信が必要です。`--output-schema`を使うと、LeapMuxは返信をJSON Schemaで検証します。返信が一致しない場合、LeapMuxはエージェントに再度依頼します。再依頼は最大2回です。

変更があるフォルダーで、LeapMuxのターミナルタブを開き、次のコマンドを実行してください。LeapMuxは、このタブで`LEAPMUX_DIR`を設定し、その下の`tmp`フォルダーを無視するようにGitを設定します。まず、スキーマのファイルを作成します。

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

次に、レビュアーを起動し、返信を待ちます。

```sh
leapmux agent open --provider codex --title change-review --no-focus \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json" \
  --message "Review the change on this branch against main, including the changes without a commit. Do not change any file."
```

コマンドは、JSON形式の返信を出力し、終了コード`0`で終了します。`--provider`、`--model`、`--effort`、または`--permissions`を省略すると、`leapmux agent open`は[起動時のデフォルト](/docs/agents/permissions/#launch-defaults)を使用します。制限時間が過ぎた場合、レビュアーが承認を待っている場合、またはスキーマに一致する返信がなかった場合は、終了コード`6`で終了します。その場合は、レビュアーが必要としているものを確認してください。

```sh
leapmux agent requests title:change-review
leapmux agent messages title:change-review --limit 5
```

レビュアーに回答するか、もうしばらく待ってください。その後、返信をもう一度依頼してください。LeapMuxが返信を検証するのは、コマンドが返信を待っている間だけです。

```sh
leapmux agent send title:change-review "Report the result now." \
  --wait --timeout 15m --output-schema "$LEAPMUX_DIR/tmp/review-schema.json"
```

最後に、レビュアーを閉じます。`--worktree keep`を付けると、フォルダーとブランチが確実に残ります。

```sh
leapmux agent close title:change-review --worktree keep
```

`leapmux skill show leapmux-review --reference review-schemas`は、計画のレビュー用など、そのほかのスキーマを出力します。

## 次のステップ {#next-steps}

- [変更をレビューしてコメントを送る](/docs/guides/review-a-change/): 特定の行に自分のコメントを付けて送ります。
- [CIからエージェントを実行する](/docs/guides/run-in-ci/): CIジョブからエージェントを実行します。
- [Agent Skills](/docs/cli/agent-skills/): `/leapmux-council`で、1つの難しい判断について複数のエージェントに意見を求めます。
