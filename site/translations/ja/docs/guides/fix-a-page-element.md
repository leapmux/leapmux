---
title: "ページの要素を指定して修正する"
description: "エージェントの横で開発サーバーのページを開き、問題のあるボタンやテキストをクリックして、メモ、ソースの行、画像とともにエージェントに送ります。"
type: docs
weight: 3
source_blob: 223f1f250e527916a09b8860d0e471bd6730ff15
---

ページに動作しないボタンがあるものの、どのファイルがそのボタンを描画しているのか分からないことがあります。このガイドでは、ボタンをクリックしてエージェントに送る方法を説明します。エージェントは、要素とその画像を受け取ります。ほとんどの場合、ソースファイルと行も受け取ります。

## 始める前に {#before-you-begin}

- `npm run dev`などで開発サーバーを起動するWebプロジェクト。
- そのプロジェクトのフォルダーで動作するエージェント。「[エージェントを起動する](/docs/agents/start-an-agent/)」を参照してください。

## 要素をエージェントに送る {#send-the-element-to-the-agent}

1. タブバーの**New Terminal**をクリックし、プロジェクトのフォルダーでターミナルを開いて、開発サーバーを起動します。`5173`のようなポート番号を控えておきます。
2. タブバーの**New Browser**をクリックするか、`⇧⌘B` / `Ctrl+Shift+B`を押します。**URL**にポート番号を入力し、**Open**をクリックします。ページが表示されます。ブラウザーはエージェントのマシンで動作するため、リモートのマシンでもこの方法を使えます。
3. ツールバーの**Select Element**アイコンをクリックするか、`⇧⌘E` / `Ctrl+Shift+E`を押します。
4. 問題のある要素をクリックします。**Element**ボックスが開き、要素の名前、ソースの行、画像が表示されます。
5. 問題の内容を入力します。例を次に示します。

   ```text
   Save does nothing after I change the billing email. Find the reason and correct it.
   ```

6. **To:**\ メニューでエージェントを選択し、**Send**をクリックします。エージェントのタブが開き、エージェントが作業を始めます。エージェントがすでに作業中の場合は、ターンの後に要素を送る**Queue**か、実行中のターンに要素を追加する**Steer**を選択します。

{{< screenshot src="browser-pick-popover" alt="Saveボタンの上に開いたElementボックス。ボタンの名前、ソースの行src/SaveBar.tsx:8、ボタンの画像、メモ、Toメニュー、Sendボタンが並んだ画面" caption="エージェントは、要素、ソースの行、画像、メモを受け取ります。" >}}

## 修正を確認する {#check-the-correction}

1. ブラウザータブに戻ります。ほとんどの開発サーバーは、ファイルが変更されるとページを再読み込みします。再読み込みされない場合は、**Reload**をクリックします。
2. 要素をもう一度試します。まだ問題がある場合は、要素をもう一度選択し、現在どのように表示されているかをエージェントに伝えます。
3. エージェント自身にページをテストさせるには、**Hand Back**をクリックします。ページの上の行に**Agents control this browser**と表示されます。要素をクリックして結果を報告するように、エージェントに依頼します。

## すべてをエージェントに任せる {#let-the-agent-do-all-of-it}

[Agent Skills](/docs/cli/agent-skills/)を使えるエージェントは、ページを開き、問題を見つけ、自分の修正を確認できます。次のメッセージを送ってください。

```text
/leapmux Start the dev server, and open it in a browser tab of LeapMux. Change the billing email and click Save. Find out why nothing happens, correct it, and check the page again.
```

## コマンドラインでの操作 {#from-the-command-line}

LeapMuxのターミナルタブで、次のコマンドを実行してください。`5173`は、使用するポート番号に置き換えてください。最初のコマンドは、新しいブラウザータブでページを開きます。

```sh
leapmux browser open http://localhost:5173 --focus
```

手順3と4のように、このタブで要素を選択してください。ページの上の行に、エージェントが操作中であると表示されている場合は、LeapMuxが操作を引き継ぎ、要素を選択できるようにします。その後、ターミナルタブに戻ってください。次のコマンドは、選択した要素を出力し、画像をファイルに保存します。

```sh
leapmux browser picks --all --save-crops
```

クリック、入力、ページの確認を行うコマンドの一覧については、「[エージェントにブラウザーを使わせる](/docs/cli/agent-browser/)」を参照してください。

## ソースの行が表示される条件 {#when-the-source-line-appears}

LeapMuxは、ページの開発用ビルドからソースファイルと行を読み取ります。

- **ReactとSvelte:** セットアップは必要ありません。
- **Vue:** LeapMuxにファイルが表示されます。行も表示するには、`vite-plugin-vue-inspector`を追加してください。
- **Solid:** `solid-devtools`を追加してください。
- **そのほかのページ:** 要素、またはそれを囲む要素に、`data-source-loc="src/SaveBar.tsx:8"`のような属性を付けてください。

ファイルは、`node_modules`の中ではなく、ブラウザータブのフォルダーの中にある必要があります。ファイルの前の記号`≈`は、行番号が古い可能性があることを示します。

## 問題が起きた場合 {#if-something-goes-wrong}

- **ボックスにソースの行が表示されない:** ページが開発用ビルドではないか、フレームワークに[プラグインが必要](#when-the-source-line-appears)です。この場合も、エージェントは名前とHTMLから要素を見つけられます。
- **ページが開かない:** 開発サーバーがブラウザーと同じマシンで動作していることを確認してください。**URL**を空のままにして**Open**をクリックすると、そのマシンのサーバーが表示されます。
- **ページがクリックに反応しない:** エージェントがページを操作しています。**Take Control**をクリックしてください。

## 次のステップ {#next-steps}

- [変更をレビューしてコメントを送る](/docs/guides/review-a-change/): コミットする前に、修正の内容を確認します。
- [ブラウザータブ](/docs/workspace/browser/): サインイン、スマートフォン用レイアウトのテスト、タブの録画を行います。
