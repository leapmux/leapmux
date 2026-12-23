---
title: "Artifact"
description: "エージェントが作成した計画、図、レポート、表、画像を保管します。バージョンを比較したり、一部を引用してエージェントに送ったり、エクスポートしたりできます。自分のファイルも公開できます。"
type: docs
weight: 10
source_blob: 2199c775fa55c42b677277b086b71ce579f2f03e
---

**artifact**は、計画、図、表、レポート、スクリーンショットなどの成果を保管したものです。専用のタブで開き、すべてのバージョンを保持します。チャットが長くなったり、ディスク上のファイルが変更されたりしても、後から見つけられます。

## エージェントからartifactを受け取る {#get-an-artifact-from-an-agent}

1. 残しておきたい内容の作成を依頼します。たとえば、次のように入力します。

   ```text
   Write a plan for the retry change and publish it as an artifact.
   ```

2. タイトルの付いたカードがチャットに表示されます。**Open in Tab**をクリックします。HTMLページの場合は、**Preview**をクリックします。
3. 内容を読み、エージェントに変更を依頼します。
4. エージェントが新しいバージョンを公開します。**View Version 2**のようなボタンが、タブのヘッダーに表示されます。クリックすると、新しいバージョンが表示されます。

{{< screenshot src="interactive-artifacts" alt="Mermaidの図を表示したartifactのタブ。ヘッダーに、タイトル、バージョンのメニュー、PreviewとSource、メッセージに戻るリンク、保存・リンク・エクスポート・ダウンロードのアイコンがある画面" caption="artifactのタブです。タイトルの横にあるバージョンのメニューに、すべてのバージョンが表示されます。" >}}

エージェントは、[LeapMuxのスキル](/docs/cli/agent-skills/)から公開の方法を学びます。

### チャットの内容を保管する {#keep-something-from-the-chat}

エージェントは、返信の中に直接描画することもできます。LeapMuxは、Mermaidの図、表、CSVとTSVのデータ、複数のスライドをまとめたカルーセルを表示します。この機能にスキルは必要ありません。たとえば、次のように依頼します。

```text
Draw a Mermaid flowchart of a CI job, from the queue to the runner to its report.
```

描画された内容を保管するには、そこに表示される**Turn into Artifact**をクリックしてください。後の返信に、さらに良いバージョンが含まれている場合は、そのバージョンの**Add as Version…**\ をクリックし、追加先のartifactを選択してください。

### ファイルやWebページを保管する {#keep-a-file-or-a-web-page}

- **ファイル:** **Files**セクションからファイルを開き、**Save as Artifact**をクリックしてください。**Save as New Artifact**を選択するか、既存のartifactに追加する場合は**Add as Version…**\ を選択してください。同じファイルを以前に保存した場合は、次のバージョンとして直接保存する項目もメニューに表示されます。差分を開いている場合は、先に**Working**または**HEAD**をクリックしてください。
- **Webページ:** [ブラウザータブ](/docs/workspace/browser/)で、**More**（`⋯`）メニューから保存の操作を選択してください。ダウンロードしたファイル、録画のフレーム、選択した要素にも、保存ボタンがあります。

## 読む・比較する {#read-and-compare}

| 種類 | タブでできること |
| --- | --- |
| Markdown、図、表、カルーセル、グラフ | 閲覧、または**Source**の表示 |
| CSVとTSV | 表としての閲覧。`0042`のような値の先頭のゼロも残ります。 |
| 画像とSVG | 拡大・縮小、移動、**Compare**による2つのバージョンの比較 |
| PDF | ページの切り替え、拡大・縮小 |
| HTML | ページの表示、スクリプトの実行。「[HTMLのartifact](#html-artifacts)」を参照してください。 |
| そのほかのファイル | 名前とサイズの確認、ダウンロード |

- **バージョンを切り替える:** タイトルの横にある**Version 1**のようなメニューを開いてください。別のバージョンを選択するまで、タブには選択中のバージョンが表示され続けます。
- **2つの画像を比較する:** **Compare**をクリックし、もう一方のバージョンを選択してから、**Swipe**、**Overlay**、**Split**のいずれかを選択してください。このボタンは、画像またはSVGに2つのバージョンがある場合に表示されます。
- **画像を拡大・縮小する:** `⌘`または`Ctrl`を押しながらスクロールホイールを回すか、ピンチ操作をしてください。ドラッグすると移動できます。
- **チャットに戻る:** **Message**をクリックすると、artifactを公開したメッセージが表示されます。

アニメーション画像は、最初は静止画として表示されます。**Play**をクリックすると再生が始まります。システムで動きを減らす設定が有効な場合、このボタンは無効になります。

## 一部について質問する {#ask-about-a-part-of-it}

1. テキストの一部を選択します。
2. 小さなツールバーの**Quote**をクリックします。
3. チャットの下にあるcomposer（メッセージ入力欄）に、引用が入ります。その下に質問を書き、メッセージを送信します。

引用には、引用元が示されます。

```markdown
At CI queue v2, row 12:

> A free runner claims the queued job.
```

Webページからの引用では、そのテキストがページのデータであり、ユーザーからの指示ではないこともエージェントに伝わります。

## エクスポートとリンク {#export-and-link}

- **ほかの人に送る:** **Export as HTML**をクリックしてください。どのWebブラウザーでも、ネットワークに接続せずに開ける1つのファイルになります。PDFファイル、HTMLファイル、そのほかのファイルには、ダウンロードボタンだけがあります。
- **元のファイルを取得する:** **Download Original**をクリックしてください。HTMLページの場合は**Download HTML Source**をクリックしてください。
- **ドキュメントに使う表を取得する:** CSVまたはTSVの表で、**Copy as Markdown**をクリックしてください。
- **1つのバージョンにリンクする:** **Copy Version Link**をクリックしてください。リンクは自分のアカウントでのみ開けるため、共有の手段にはなりません。SoloモードのLeapMux Desktopでは、**Preferences → Administration → Network Access**でアドレスを追加した後にのみ、このボタンが表示されます。

スマートフォンでは、これらの操作は**More**（`⋯`）メニューにあります。

## Artifactを後から探す {#find-an-artifact-again}

右サイドバーの**Artifacts**セクションに、このworkspaceで保管したものが一覧表示されます。すべてのworkspaceのartifactを表示するには、**All**を選択してください。検索したり、種類やマシンで絞り込んだりできます。

**Expand to Tab**をクリックすると、並べ替えができる表を備えた**Artifacts Library**が開きます。そこで行を選択すると、複数のartifactを一度に非表示にできます。

### 非表示と削除 {#hide-and-delete}

artifactのタブを閉じても、artifactは一覧に残ります。**Hide**をクリックすると一覧から消え、その直後に表示されるメッセージの**Undo**をクリックすると元に戻ります。後で戻すには、ライブラリで**Show hidden**をオンにし、**Restore**をクリックしてください。チャット内のリンクは引き続き機能します。

LeapMuxは、空き容量を確保するために古いartifactを削除します。ただし、メッセージまたは開いているタブがまだ使っているartifactを削除することはありません。そのため、チャット内のartifactは、メッセージがある限り残ります。それ以外のartifactには、次の2つのルールが適用されます。

- **エージェントが公開したartifact:** 最後のバージョンから7日が経過すると、LeapMuxが削除する可能性があります。
- **自分で保存したartifactと、ターミナルが公開したartifact:** 非表示にするまで残ります。非表示にしてから7日が経過すると、LeapMuxが削除する可能性があります。

## HTMLのartifact {#html-artifacts}

HTMLのartifactを開いても、スクリプトは実行されず、ページだけが表示されます。スクリプトを実行するには**Run Preview**を、停止するには**Stop Preview**をクリックしてください。スクリプトは隔離された環境で動作し、ネットワーク、ファイル、LeapMuxにはアクセスできません。

プレビューは、HTML、CSS、JavaScriptの一部に対応しています。canvas、WebGL、外部ファイルなど、プレビューが対応していない機能をページが必要とする場合は、表示が異なる理由、またはスクリプトを実行できない理由を示すメッセージが表示されます。

どちらの場合も、メッセージの**Open in Offline Browser Tab**をクリックしてください。ページが実際のブラウザーで動作し、タブがネットワークに接続していないことを示す**Offline preview**バッジが表示されます。そこで[要素を指定](/docs/workspace/browser/#ask-about-an-element)して、エージェントに送ることもできます。

対応しているHTML、CSS、スクリプトのすべての機能は、スキルのリファレンス「[Artifactを公開する](/skills/leapmux-artifacts/references/artifact-authoring.md)」に記載されています。

## コマンドで公開する {#publish-from-a-command}

次のコマンドは、エージェントがターンの中で使うものです。ターミナルタブで自分で使うこともできます。Quakeターミナルでは動作しません。

1. ファイルを公開します。LeapMuxは、ファイル名から種類を判断します。Markdownファイルでは、最初の見出しがタイトルになります。

   ```sh
   leapmux artifact publish plan.md --json
   ```

   応答には`artifactId`が含まれます。エージェントのartifactは、チャットにカードとして表示されます。ターミナルから公開したartifactは、**Artifacts**セクションに表示されます。

2. ファイルを変更した後に、バージョンを追加します。`<artifact>`は`artifactId`に置き換えます。

   ```sh
   leapmux artifact revise <artifact> plan.md --json
   ```

3. 結果を確認します。一覧には、各artifactの最新バージョンが表示されます。

   ```sh
   leapmux artifact list --json
   ```

スクリプトでは、次の3つのルールが役に立ちます。

- **タイトル:** 画像やバイナリファイルにはタイトルが含まれていません。`--title`で指定してください。新しいバージョンを追加するたびに指定する必要があります。
- **作成元:** artifactにバージョンを追加できるのは、そのartifactを公開したエージェントまたはターミナルだけです。ほかのエージェントやターミナルが`revise`を実行すると、LeapMuxはバージョン1の新しいartifactを作成します。
- **複数の書き込み元:** 直前の応答の`revisionId`を、`--base-revision`で渡してください。自分のバージョンの後にほかの誰かがバージョンを公開していた場合、コマンドは失敗します。

標準入力から読み取るには、`--input -`を使い、`--kind`で種類を指定してください。artifactのバイト列を取得するには、`leapmux artifact get <artifact> --output <file>`を実行してください。すべてのフラグは、[artifactコマンドのリファレンス](/docs/reference/commands/artifacts/)に記載されています。

## 上限 {#limits}

| 対象 | 上限 |
| --- | --- |
| 1つのartifactのサイズ | 10 MiB |
| CSVまたはTSVの表 | 2,000行、128列、20,000セル |
| PNG、JPEG、GIF、WebPの画像 | 各辺8,192ピクセル、合計16,777,216ピクセル |

## 関連ページ {#related}

- [Artifactの問題を解決する](/docs/troubleshooting/artifacts/): 公開、表、リンク、HTMLプレビューで起きる問題を解決します。
- [ファイルと差分](/docs/workspace/files-and-diffs/): ファイルを開いて保存します。
- [信頼モデル](/docs/security/trust-model/): 内容の保存場所と、内容を読める人を確認します。
