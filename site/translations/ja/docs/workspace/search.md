---
title: "検索"
description: "すべてのマシンのチャット、コード、アーティファクト、共有メモリ、レビューコメントの下書き、オートメーションを検索する方法と、開いているタブ内のテキストを検索する方法を説明します。"
type: docs
weight: 15
source_blob: f0273b73a899f176cd786451ada28114e2d50f3b
---

LeapMuxは、各Worker上でチャット、アーティファクト、ワークスペースのコードのインデックスを作成します。共有メモリ、レビューコメントの下書き、オートメーションは、各Worker上で直接検索します。このページでは、グローバル検索の開き方、タイルの横への検索パネルのドック表示、1つのタブ内でのテキスト検索、クエリフィルターの書き方、ローカルインデックスの管理方法を説明します。

## グローバル検索を開く {#open-global-search}

macOSでは`⇧⌘F`、WindowsとLinuxでは`Ctrl+Shift+F`を押して、**Global Search**を開いてください。WindowsとLinuxでは、ターミナルにフォーカスがある場合、`Ctrl+Shift+F`はターミナル内の検索に使われます。

ほかにも2つの方法で**Global Search**を開けます。

- [コマンドパレット](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette)（`⇧⌘P` / `Ctrl+Shift+P`）を開き、任意のテキストを入力して、**Search Everything for “…”**\ を選択します。
- スマートフォンや幅の狭い画面では、上部バーの**Search**ボタンをタップします。

**Global Search**は、**This workspace**の範囲で開きます。すべてのワークスペースとオンラインのWorkerを横断して検索するには、範囲の選択ボタンを**Everywhere**に切り替えてください。

- ドメインタブ（**All**、**Chats**、**Files**、**Artifacts**、**Memory**、**Reviews**、**Automations**）を使うと、1種類の結果だけに絞り込めます。**Chats**には、開いているタブの以前のフェイルオーバー試行（**Earlier attempt**のラベル付き）も含まれます。**Reviews**は、ファイル、差分、引用、アーティファクト、チャット、ターミナル、添付ファイル名にあるレビューコメントの下書きに一致します。
- 範囲の選択ボタンの横にあるメニューから、Workerで絞り込んだり、**Best match**と**Newest**を切り替えたりできます。
- `↑`と`↓`で結果の間を移動し、プレビューペインを確認できます。
- `Enter`を押すと、選択した一致項目が開きます。`⌘Enter` / `Ctrl+Enter`を押すか**Dock Search**をクリックすると、結果がタイルの横にドック表示されたパネルへ移ります。

### タイルの横に検索パネルをドック表示する {#dock-search-beside-your-tiles}

ドック表示した**Search**パネルは現在のウィンドウだけに保持され、ほかのデバイスのレイアウトは変わりません。

- ドック表示したパネルの横にある境界線をドラッグして、幅を変更できます。
- **Previous**と**Next**をクリックする（または`Shift+F4`と`F4`を押す）と、一覧の横にアクティブなファイル、チャット、またはアーティファクトを開いたまま結果を順にたどれます。
- **Close**をクリックすると、ドック表示したパネルを閉じられます。

## 1つのタブ内を検索する {#find-inside-one-tab}

macOSでは`⌘F`、WindowsとLinuxでは`Ctrl+F`を押して、アクティブなタブ内の**Find**バーを開いてください。WindowsとLinuxでは、ターミナルにフォーカスがある場合、`Ctrl+F`はそのままターミナルに渡されます。そのターミナルで**Find**を開くには、`Ctrl+Shift+F`を押してください。

タブの種類ごとに独自のFindバーと一致オプション（**Case**、**Whole Word**、**Regex**）が保持されます。

- **チャット:** スクロールビューにまだ読み込まれていないメッセージや、折りたたまれたツールの出力も含めて、Worker上の会話履歴全体を検索します。一致位置はスクロールレールに目印として表示され、**Search Everywhere**をクリックするとクエリが**Global Search**に引き継がれます。
- **ファイル:** Worker上のファイル全体を検索し、表示中の一致箇所を強調表示します。1 MiBより大きいファイルで離れた一致箇所へ移動する場合は、ファイル全体をダウンロードせずに、その一致箇所の前後を行番号付きで読み込みます。
- **アーティファクト:** レンダリング済みのプレビューと、テキストまたはコードのソース表示を検索します。バイナリのアーティファクトに保存された有効なUTF-8テキストも対象です。**Global Search**から過去のバージョンを開くと、最新バージョンへ移動せず、そのバージョンが固定されたまま表示されます。
- **ターミナル:** Find入力欄からフォーカスを移さずに、アクティブなターミナルのスクロールバックと表示中のバッファーを検索します。

## クエリ構文 {#query-syntax}

通常の単語は、インデックス化されたすべてのドメインで一致します。演算子を追加すると、クエリを絞り込めます。

| 演算子 | 例 | 一致する対象 |
| --- | --- | --- |
| `"..."` | `"connection refused"` | 完全一致するフレーズ |
| `-term` | `oauth -mock` | `term`を含むドキュメントを除外 |
| `type:` | `type:chat`、`type:code`、`type:artifact` | 1つのドメイン（`chat`、`code`、`artifact`、`memory`、`review`、`automation`） |
| `in:` / `part:` | `in:tool_output`、`part:prompt` | 会話履歴の特定の部分（`prompt`、`reply`、`thinking`、`plan`、`tool_call`、`tool_output`、`error`、`notification`） |
| `is:closed` | `retryDelay is:closed` | 7日間の保持期間中に残っている、閉じたエージェントの会話履歴を含める |
| `is:archived` | `migration is:archived` | アーカイブ済みのワークスペースとタブを含める |
| `versions:all` | `design versions:all` | 最新バージョンだけでなく、アーティファクトの過去のすべてのバージョンを検索 |
| `path:` | `path:backend/internal/` | 指定したパスまたはglobパターンに一致するファイル |
| `lang:` | `lang:go` | 指定した言語で書かれたファイル |

結果を1つのWorkerに絞り込むには、範囲の選択ボタンの横にある**All Workers**メニューを使います。`http://localhost:4327`や`std::vector`のようにコロンを含む語は、通常の検索語としてそのまま扱われます。

### 多言語とコードの検索 {#multilingual-and-code-search}

LeapMuxは、英語、ドイツ語、スペイン語、フランス語、ポルトガル語、韓国語、日本語、簡体字中国語、繁体字中国語の9言語でテキストをトークン化し、語幹を抽出します。また、camelCaseやsnake_caseの識別子も分割するため、`retry`で検索すると`retryDelay`や`retry_delay`に一致し、`연결 retryDelay`のような複数言語が混在したクエリも追加の構文なしで機能します。

## インデックスの管理とプライバシー {#manage-indexes-and-privacy}

各Workerは、自身のデータディレクトリにローカルの検索インデックス（`search.db`と`search-code.db`）を作成して保存します。Hubが検索クエリ、検索結果、インデックスの内容を見ることはありません。保存と消去の保証については、「[信頼モデル](/docs/security/trust-model/)」を参照してください。

**Preferences → Search**を開くと、インデックスの状態の確認、Workerごとのディスククォータの調整、バックグラウンドでのインデックス作成の一時停止・再開、インデックス化されたフォルダーの検索対象からの除外、インデックスの再構築、Worker上のすべてのローカル検索データの削除を行えます。

コマンドラインから`leapmux search`を使って、同じ検索やインデックスの操作を実行できます。[検索コマンド](/docs/reference/commands/search/)を参照してください。
