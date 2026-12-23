---
title: "Artifactの問題を解決する"
description: "エージェントがartifactを公開できない、表にエラーが表示される、バージョンへのリンクが開かない、HTMLプレビューが動作しない場合の対処方法を説明します。"
type: docs
weight: 6
source_blob: f0360ee7bccca88246c985489707a67dc94c05bb
---

各見出しは、発生している問題を表します。通常の使い方については、「[Artifact](/docs/workspace/artifacts/)」を参照してください。

## エージェントまたはターミナルがartifactを公開できない {#an-agent-or-a-terminal-cannot-publish-an-artifact}

`leapmux artifact publish`または`leapmux artifact revise`が失敗します。

**原因:** 次のいずれかに当てはまります。

- コマンドをLeapMuxのタブの外、またはQuakeターミナルで実行しています。
- エージェントが、ターンの終了後にコマンドを実行しています。
- エージェントのサンドボックスが、コマンドからLeapMuxへの接続を許可していません。
- ファイルが空であるか、10 MiBを超えています。
- LeapMuxが、ファイル名から種類を判断できません。

**対処方法:**

1. 失敗するタブで、コマンドをLeapMuxに接続する変数を出力します。

   ```sh
   echo "$LEAPMUX_CONTROL_SOCK"
   ```

   出力が空行の場合は、コマンドがLeapMuxのタブで実行されていません。エージェントタブまたはターミナルタブから実行してください。

2. エージェントのターンが終了している場合は、ファイルの公開を依頼するメッセージをエージェントに送信します。
3. エージェントにソケットを使う権限がない場合は、承認リクエストでコマンドを許可します。エージェントのサンドボックスの設定を変更しても解決できます。
4. メッセージで`--kind`の指定を求められた場合は、`--kind markdown`のように種類を指定します。すべての種類は、`leapmux artifact publish --help`で確認できます。

## 表に行が表示されず、エラーが表示される {#a-table-shows-an-error-instead-of-rows}

CSVまたはTSVのartifactに、レコード番号とフィールド番号を含むエラーが表示されます。

**原因:** 表が、次のいずれかの規則に違反しています。

- 最初の行はヘッダーです。
- 各行のフィールドの数は、ヘッダーと同じです。
- 区切り文字、引用符、改行のいずれかを含むフィールドは、引用符で囲みます。
- 表は、最大2,000行、128列、20,000セルです。

**対処方法:** メッセージが示す行を修正し、ファイルをもう一度公開してください。元のファイルをそのまま確認するには、**Download Original**をクリックしてください。

## バージョンへのリンクが開かない {#a-revision-link-does-not-open}

LeapMuxに**Cannot open the artifact link**と表示されます。

**原因:** 次のいずれかに当てはまります。

- リンクを作成したアカウントにサインインしていません。
- artifactを保持しているマシンがオフラインです。
- LeapMuxがartifactを削除しました。

**対処方法:**

1. リンクを作成したアカウントでサインインします。ほかのアカウントでは、リンクは機能しません。
2. 左サイドバーの**Workers**セクションで、マシンの一覧を確認します。マシンがオフラインの場合は、そのマシンでLeapMuxを起動します。
3. **Retry**をクリックします。

それでもリンクが開かない場合は、**Artifacts**セクションでタイトルを検索してください。LeapMuxは、どこからも使われていないartifactを削除することがあります。「[非表示と削除](/docs/workspace/artifacts/#hide-and-delete)」を参照してください。

## Messageボタンをクリックしてもメッセージが見つからない {#the-message-button-does-not-find-the-message}

artifactのタブで**Message**をクリックすると、**The source message is unavailable. The saved version is still here.**\ と表示されます。または、ボタン自体がありません。

**原因:** artifactを公開したメッセージが存在しなくなりました。ファイルから保存したartifactと、ターミナルが公開したartifactには、最初からメッセージがありません。

**対処方法:** データは失われていません。artifactは、引き続き閲覧、引用、ダウンロードできます。

## HTMLプレビューが静的な表示のままになる、または動作しない {#an-html-preview-stays-static-or-does-not-run}

**Run Preview**ボタンがないか、プレビューがメッセージを表示して停止します。

**原因:** ページにスクリプトがないか、隔離されたプレビューが対応していない要素や機能を含んでいます。たとえば、canvas、外部ファイル、非常に大きいドキュメントです。

**対処方法:** プレビューの上のメッセージを読んでください。次に、**Open in Offline Browser Tab**をクリックすると、ネットワークに接続していない実際のブラウザーでページを確認できます。ページを修正するには、**Source**を開いてください。

## PDFが表示されない {#a-pdf-does-not-show}

**原因:** PDFにパスワードが設定されています。LeapMuxは、このようなファイルを表示できません。

**対処方法:** **Download Original**をクリックし、デバイスでファイルを開いてください。

## ダウンロードすると、Gitのファイルが変更されたと表示される {#a-download-says-that-the-git-file-changed}

HTMLファイルの**HEAD**のバージョン、またはステージ済みのコピーをダウンロードすると、LeapMuxに**The selected Git file changed. Refresh it and try again.**\ と表示されます。

**原因:** ファイルを開いている間に、誰かが新しいバージョンをコミットまたはステージしました。

**対処方法:** **Working**をクリックしてから、もう一度**HEAD**をクリックし、ダウンロードを開始してください。ステージ済みのコピーの場合は、`leapmux file open <path> --view-mode staged`をもう一度実行してください。
