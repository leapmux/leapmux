# The languages of the site

Each section gives the tone, the punctuation, and the mistakes to avoid. The rules of `SKILL.md` come first.

Every language uses the formal, professional tone of technical documentation. Do not switch to a casual form of address, also in the landing page. The user decides on each exception, and the section of the language states it.

The headlines of the landing page are the titles in `site/data/home.yaml`. In Spanish, Portuguese, and French, a headline that says what the visitor can do is an imperative: "Reoriente al agente sin esperar a que termine", "Responda aos seus agentes pelo celular", "Répondez à vos agents depuis votre téléphone". The headings of the manual keep the infinitive. The other languages use the form of their headings in both places.

## Korean, Japanese, and Chinese

- **Close bold text.** `task test-site` reports this one. Markdown does not close `**` when the last character inside is a punctuation mark and a letter follows. `**New Agent…**를` shows its asterisks. Write `\ ` between them: `**New Agent…**\ 를`. The separator is invisible. The same holds after `)` and `"`.
- **Write each paragraph on one line**, as English does.
- **Give a headline a place to break.** A browser breaks a Chinese line between any two characters, also inside a word: "大约 5 分钟即可运 / 行…". When a headline of the landing page does this at 360 or 390 px, add a comma or change its length, and look at it again in both engines: "只需约 5 分钟，即可运行您的前两个智能体".
- **Keep Latin words as they are**, without a plural "s": "Workers" becomes "Worker". A product term that stays in English keeps its small letter at the start of a sentence, "worktreeは…", and has a capital letter only at the start of a title, a heading, or a table cell.

## Korean (`ko`)

- Use the polite form 합니다/하세요: "탭을 클릭하세요." State facts with 합니다. Do not use 해요 or the plain form 한다.
- Titles and headings end in a noun or in 하기: "탭 이름 바꾸기". They have no period.
- Put a space around a Latin word, and no space before a particle: "Worker가 실행합니다", "git 워크트리에서".
- Choose the particle by the sound of the Latin word: "Hub는", "Worker가", "diff를".
- Write the parts of the app in Hangul: 워크스페이스, 타일, 런처, 컴포저, 워크트리, 체크아웃, and 아티팩트. The user finds the English words unnatural in a sentence. Only Hub, Worker, and Frontend stay in English.
- Leave out 당신. Leave out 여러분 also.
- A shared heading ends in the form of `phrases`: "문제가 생기면", and not "문제가 생겼을 때".
- A full sentence in a table cell ends in a period: "중단됩니다."
- Watch a modifier that can belong to two nouns: "저장된 에이전트의 대화" reads as a stored agent. Write "에이전트와 나눈 대화를 저장한 것".
- "Click twice" to confirm is "클릭한 다음, 한 번 더 클릭해 확인하세요", because "두 번 클릭" is a double-click. "Do not start it a second time" is "하나 더 시작하지 마세요", because "다시 시작" is a restart.
- "Not A or B" is "A하지도 B하지도 않았다면".
- Avoid the double passive (보여지다, 되어지다) and 가지고 있다 for "have".
- Count kinds of agents with 종 ("에이전트 15종"), and running agents with 개 ("에이전트 두 개").
- Take back access with 회수하다 ("접근 권한을 회수합니다"), and make a token, a key, or a credential useless with 무효화하다. 종료하다 is only for a program, a session, or a turn.
- "Never" is 전혀 or 〜하는 경우는 없습니다 for a fact, and 절대 only in an order.
- Interactive is 인터랙티브, and 대화형 only for a shell or a prompt in a terminal.
- 중단 is only for a turn that somebody interrupts. An agent, a terminal, or a Worker that stops is 중지되다 or 종료되다. A tab, a conversation, or a layout that comes back is 복원되다, and not 돌아오다.
- Avoid the literal verb: one looks at a status or an amount (확인하다) and does not read it (읽다), and one clicks a button (클릭하다) and does not open it (열다). 로그인 is an action, so what an agent stores is 로그인 정보.
- Give 계속하다 an object ("작업을 계속하다"), and put the reason for an event directly before its verb: "에이전트가 작업하는 동안 업데이트로 다시 시작되었습니다".
- The parts of LeapMux are 구성 요소, the bar at the top of a tab or a section is 헤더, and to verify an email address is 인증하다.
- "Exits with 6" is "종료 코드 6으로 종료됩니다". A lead-in before a colon ends in "~는 경우:", and not in 습니다.
- Repeat the owner for an English "its": "Codex의 샌드박스에서 네트워크가 꺼져 있는 동안", and not "네트워크가 꺼져 있는 동안", which is the network of the computer. The same holds for "in its settings".
- Write 시스템 메모리 or RAM for the memory of a computer, because 메모리 alone reads as the shared memory. 메모리 매핑 I/O stays.
- A confirmed entry of the shared memory is "확인된 항목", and to look at something is "보다" there, because 확인하다 has both meanings.

## Japanese (`ja`)

- Use です/ます in every sentence. Headings and table cells can end in a noun or in the plain form, without 。: "タブの名前を変更する". A heading never ends in a particle.
- Write a numbered step with 〜します ("**Register**をクリックします。"), a request outside the steps with 〜してください, and a prohibition with 〜しないでください.
- Use 、 and 。 with full-width parentheses （） in a Japanese sentence. Put no space between Japanese and Latin letters.
- After a bold lead-in, or after a link that starts a list item, write an ASCII colon and one space: `**Worker:** エージェントと…`, `[用語集](…): …`. End the sentence in front of a list with 。, and not with a colon.
- A table cell or a caption that is a full sentence ends in です/ます with 。. A cell that only answers its column header can be a phrase without 。 ("閉じたとき"). An alt text ends in a noun ("〜を示すダイアログ").
- Put the title of a page or of a section in 「」 when its link stands in a sentence: 「[信頼モデル](…)」を参照してください。 Use 「」 also for a quotation and in place of italics.
- Leave out "you" and "your", and never write あなた. Write 自分の when the owner matters, and ユーザー when the text contrasts persons. "You can" is 〜できます, not 〜することができます.
- Keep the strength: "only" is 〜だけ or 〜場合に限り, "at most" is 最大, "within" is 以内, and "must" is 必ず〜してください or 〜する必要があります. "Never" is 〜することはありません for a fact, and 絶対に〜しないでください for an order.
- Write numbers in half-width digits with a counter and no space (3つ, 1台, 30日間).
- Write コンピューター, サーバー, ブラウザー, フォルダー, コンテナー, プロバイダー, ヘッダー, and パラメーター, but ディレクトリ, リポジトリ, メモリ, and プロキシ.
- A product term has a capital letter only at the start of a title, a heading, or a table cell ("Worktree"), and none at the start of a sentence ("worktreeは…").
- Write the parts of the app in katakana: ワークスペース, タイル, ランチャー, コンポーザー, チェックアウト, and アーティファクト. A worktree stays "worktree", as Japanese developers write it.
- Write 取り消す for revoke, 実行する for run with an object, 動作する without one, セットアップする for "set up", 設定する for configure, 環境設定 for the preferences, 鍵 for a cryptographic key, and キー for any other key. Write サインイン and サインアウト for LeapMux, and ログイン and ログアウト for the operating system.
- "The next model request" is モデルへの次のリクエスト, because 次のモデル is another model.
- 自分の belongs to the subject of its sentence. Write ユーザーの when the subject is an agent, an app, or another person: "エージェントは、ユーザーのOSアカウントで動作します".
- One gives an instruction to an agent, 実行中のターンに指示する, and sends a message, 実行中のターンに送る.
- A tab opens (開く), and a shell or an agent starts (起動する). 開始する is only for a turn or a session.
- Do not copy an English verb that makes a person of a program. "The Hub refuses to start" is Hubは起動しません, and "the service does not see the variable" is サービスには変数が引き継がれません. 拒否する is correct when the Hub rejects a request of somebody else. To reach a machine is 接続する, and never 到達する.
- Explain a product term in parentheses behind it, ランチャー（タブを開くためのフォーム）, and not in front of it, タブを開くためのフォームであるランチャー.
- For actions that are independent, write 〜たり、〜たりできます or nouns. A chain of 〜し reads as steps in a fixed order.
- "All 15 agents" is 全15種類のエージェント, and not 15種類すべてのエージェント.
- The title of a page and the text of a button can share the form 〜を〜: "LeapMuxをダウンロード".

## Simplified Chinese (`zh-cn`)

- Leave the pronoun out when the sentence allows it, and address the reader as 您 otherwise.
- Use full-width punctuation （，。：；？！） in a Chinese sentence, and “ ” for quotation marks. Put no space beside it, and replace an English dash with ： or ，.
- Put a space between Chinese and Latin letters or numbers: "在 Worker 上运行 3 个智能体".
- End a bold lead-in with a full-width colon inside the bold text, and add the separator: `**Worker：**\ 运行智能体的程序。`
- Use the words of the mainland: 文件, 文件夹, 默认, 服务器, 网络, 登录, 设置. Also use 电脑 for a computer (not 计算机), 部署方式 for a setup, 账户 (not 帐户 or 账号), 对话 for a conversation, 分区 for a section of the sidebar, 标签栏, 分叉 for the fork of a conversation (not 分支), 技能, 凭据, 令牌, and 沙盒.
- A Computer tab is 电脑标签页, beside 浏览器标签页. Chinese products say 电脑 when an agent uses a computer: Alibaba Cloud explains the term as [Computer Use（电脑操控）](https://help.aliyun.com/zh/qwenwork/qw-computer-use), and the skill of Doubao is [操作电脑](https://m.bjnews.com.cn/detail/1787031438129399.html). 计算机使用 is the form of translated pages, such as the Claude documentation, and the [style guide of Microsoft](https://download.microsoft.com/download/1/5/9/159cb91c-b61b-4385-97ca-80ccc7ff1fa0/zho-chn-StyleGuide.pdf) writes 计算机 for "computer" and 电脑 for "PC". Do not follow them here. 桌面标签页 is wrong too, because 桌面 is the desktop that the tab shows, and 桌面应用 is LeapMux Desktop. 计算机 is correct only in a fixed technical phrase, such as 量子计算机. Computer Use stays in English, and its explanation in parentheses is 电脑操控.
- 工作区 is the working tree of Git to many readers, so a workspace of LeapMux is 工作空间. A launcher is 启动器. Tile, composer, worktree, checkout, and artifact stay in English. 前端 is no name of the component Frontend; for an ordinary web frontend, write "Web 界面".
- Start a step with the verb and without 请, and use 点击 (not 单击), 选择, 按, and 输入: "点击 **New Agent**，然后选择文件夹。" Write "See X" as "请参阅[X](…)。"
- Write 可以 for "you can" without 您, 必须 for "must", 无法 or 不能 for "cannot", and 可能 for "might".
- End a list item, a table cell, or a caption with 。 only when it is a sentence, and not when it is a noun phrase or a phrase with 时: "关闭标签页时".
- State the consequence of a warning first and the instruction second, and never soften it with 可能 when English is certain: "此操作会删除未提交的更改，且无法撤销。请先提交更改。"
- Write 退出登录 for "sign out", 取消注册 for "deregister", and 注销 only for "log out of the computer".
- Say 引导智能体 for "steer the agent", and never 引导消息, which means "a guiding message": "将消息插入正在运行的轮次。"
- 停用 is the glossary form of "retire". A control that cannot be used is 禁用. The mode of a file is 权限, and 权限模式 is only the permission mode of an agent.
- Do not start a clause with 设置 as a noun, because it reads as a verb: "`queue_budget` 设置会…", and not "设置 `queue_budget` 为…".
- Use digits before a unit ("5 分钟", "30 天") and 一个, 两个, 三个 for small counts.
- Count kinds of agents with 种. A note of the reader is 说明, and not 批注 or 备注.
- Use a plain verb: 比较了…, and not 对…进行了比较. "A test backs the cell" is 由…测试验证. "Without a password" is 免密码, and not 在没有密码的情况下.
- To remove LeapMux or another program is 卸载, and 移除 is for a machine, a Worker, or a setting. One answers a question (回答) and responds to a request (回应审批请求). To prove who you are is 验证身份.
- 引用 takes no recipient with 向: "引用这些行并发送给智能体". "Exits with 6" is "以退出码 6 退出".
- "Relay" as a noun is 中继服务器, and not 中继 alone.

## Traditional Chinese (`zh-tw`)

- Write for readers in Taiwan. Do not convert the Simplified text: the words differ, and not only the characters: 檔案, 資料夾, 預設, 伺服器, 網路, 登入, 設定, 程式, 螢幕, 滑鼠, 支援, 執行.
- Leave the pronoun out when the sentence allows it, and address the reader as 您 otherwise. Do not write 它 or 它們: repeat the noun or leave it out.
- Use full-width punctuation, and 「」 for quotation marks. Put no space beside it. Separate the items of a list with 、 and write 與 before the last one: "分頁、對話與檔案".
- Put a space between Chinese and Latin letters or numbers, also at the edge of a link: "請參閱[信任模型](…)", but "請參閱 [Worktree 與分支](…)". Write numbers as digits: "最多 30 天".
- End a bold lead-in with a full-width colon inside the bold text, and add the separator: `**Worker：**\ 執行代理程式與終端機的程式`
- Start a step with the verb and without 請: "按一下 **Send**。" Use 按一下 for "click", 選取 for "select", 按 for "press", and 輸入 for "type". Write "To do X, …" as 若要: "若要引導代理程式，請按 `⌘Enter`。"
- Turn "[Page] explains X" around: "如需 X 的說明，請參閱[Page](…)。"
- A cell that is a phrase has no 。, and a cell or a caption with a full sentence has one. A cell under "What ends it" is a time phrase: "關閉分頁時".
- Write 可以 for "you can", 無法 for "cannot", 請勿 or 不得 for a prohibition, 必須 for "must", 絕不 or 一律不 for "never", 只有在…時才 for "only … when", and 最多 for "at most". A warning gives the consequence with 會 first, and then the step: "此命令會刪除未提交的變更，且無法復原。請先提交變更。"
- Write 啟用 for "turn on", 停用 for "turn off" and "disabled", and 淘汰 for "retire". A temporary folder is 臨時資料夾.
- "On" and "Off" as the value of a table are 開啟 and 關閉. The section of a page is 區段, and not 節.
- The mode of a file is 檔案權限, and not 模式. A saved "sign-in" is 登入資訊, and not 登入.
- Never shorten 代理程式 to 代理, which means "proxy" on this site. Say 一個代理程式, 一個 Worker, 一個分頁, 一台機器, and 一則訊息.
- Use one form for each of these words: 使用者, 管理員, 帳號, 認證資訊 (credential), 憑證 (certificate), 權杖 for an access token ("權杖（token）" at the first use on a page) and "token" for a token of a model, 命令 (not 指令), 對話 (conversation), 訊息, 用量 (usage), 部署方式 (setup), 處理程序 (process), 評論 (comment on a change), 註解 (comment in a file), 版面配置 (layout), 側邊欄, 分頁列, 區段 (section), 選單, 對話方塊, 電腦, 目錄, 副本, 加密連線 (encrypted channel, because 通道 is only a tunnel), 分叉 (fork), and "shell" in English.
- A workspace is 工作空間, and a launcher is 啟動器. Tile, composer, worktree, checkout, and artifact stay in English.
- 文件 is documentation and never a file. 程序 is not a program. A project is 專案 and never 項目.
- Count kinds of agents with 種. 開啟 and 關閉 as verbs are only for a window, a tab, or a file.
- "In about five minutes" is 約 5 分鐘即可…, and not 在大約 5 分鐘內…. Do not use 之 as a possessive.
- One reads documentation (閱讀) and looks at a log, a status, or a reason (查看). 長篇 is only for prose, so tool output is 較長的輸出.
- 如需 takes a noun. Before a question clause, write 若要了解: "若要了解哪些機器…，請參閱…".
- "From a script" is 使用指令碼, and not 從指令碼. The measure word of 裝置 is 部. The lifetime of a token is 有效期間. A note that a user adds to a line or an element is 備註. The requirements of an installation are 系統需求.
- **Undo** is 復原. 取消 means "cancel".

## Spanish (`es`)

- Address the reader as usted: "Haga clic en…", "Abra…", "su equipo". Write "you can" as "puede", and add "usted" only where the subject is unclear. The check cannot tell the casual imperative "Selecciona…" from the third person, so watch for it.
- Choose words that Spain and Latin America share. A computer is always "equipo", a machine is always "máquina", and a laptop is "equipo portátil". A team is "equipo de trabajo" or "varias personas".
- Headings use sentence case. A task is an infinitive in a heading of the manual, "Abrir una pestaña", and never an imperative: "Cuándo elegir tmux".
- English product terms take a gender and a plural "s": el Hub, el Worker, el Frontend, el tile, el composer, el worktree, el checkout, el prompt, el diff, el commit, el shell, el token, but la terminal, la skill, la CLI, la API. A workspace is "espacio de trabajo", a launcher "lanzador", and an artifact "artefacto".
- In a step, use "Haga clic en" for a button, "Seleccione" for an option, "Escriba" for text, and "Presione" for a key: "Presione `Enter`." Never use "pulse" or "dé clic".
- Write "must" as "debe", "cannot" as "no puede", and a recommendation as "se recomienda". "You cannot undo this" is "Esta acción no se puede deshacer."
- A cell or a caption that says what something does uses the third person: "Interrumpe el turno." A cell that says when something ends uses "Al" and the infinitive: "Al cerrarla."
- After a bold lead-in, a full sentence starts with a capital letter, and a phrase does not: "**Hub:** el servidor situado entre ambos."
- Many titles are infinitives, so introduce the link: "Consulte [Instalar LeapMux](…)." or "La página [Modelo de confianza](…) indica…".
- One reorients an agent and not a message: "reorientar al agente", but "enviar el mensaje al turno en curso".
- Write "instalación" or "tipo de instalación" for a setup, "ajuste" for a setting, "opción" for an option, "disposición" for the layout, "barra lateral", "barra de pestañas", "carpeta" for a folder, "directorio" for a directory, "añadir", "eliminar", and "cifrado", never "encriptación". "Elevación" is enough after the first "elevación de privilegios" of a page, and so is "clave de registro" after "clave de registro del Worker".
- The verb commit is "confirmar los cambios", push is "enviar al repositorio remoto", and merge is "fusionar".
- Never start a sentence with "Solo" for the mode, because it reads as "only": "El modo Solo…". The gender of a pull request is masculine, and a log is "el log", because "registro" is the registration of a Worker.
- Write a decimal comma ("5,25 MiB"). Use “ ” for quotation marks. Write 4096 without a separator, and 20 000 with a no-break space.
- "Su" and "sus" can belong to the reader, to LeapMux, or to a tab. Write "de esa pestaña" or "que instaló" when two readings are possible, and "de usted" only when "su" would point at the agent, the tab, or the Worker.
- "Qué detiene un agente" also means "what an agent stops". Write "qué hace que se detenga un agente".
- Write "plugin", "desactivado" for a disabled control, and "pregunta pendiente" for an open question.
- Put "solo" directly before the word that it limits: "muestra un agente solo cuando…", and not "solo muestra un agente cuando…".
- "Then" is no "entonces" behind the verb. Write "En ese caso," or "A continuación,", or leave it out.
- "Report" is indicar, informar de, or notificar, and not comunicar. "Everybody" and "people" are los usuarios, and not las personas. "Let an agent do X" is "dejar que un agente…" or "pida al agente que…", and not "permitir que". "By itself" is automáticamente for a reconnect or a restart.
- A transcript is the "historial", without "de la conversación". Write "historial del agente" when the owner is not clear.
- The message box of a chat is "campo de mensaje", because "cuadro de mensaje" is a dialog. "Even when" is "incluso cuando", and not "también cuando".
- "Hasta que" with an event in the future takes the subjunctive: "hasta que usted presione…". To leave a value in a form as it is is "mantener" or "dejar", and not "conservar".
- "Exits with 6" is "termina con el código 6". "Here" before the value of an example is "en este ejemplo", and not "aquí".
- A role of the shared memory is a "trabajo" that an agent has, and no "función", which is a feature here and a function in code.

## Brazilian Portuguese (`pt-br`)

- Address the reader as você, and give an instruction in the imperative: "Clique em…", "Abra…".
- Use the words of Brazil: arquivo, tela, usuário, senha, baixar. European forms (ficheiro, ecrã, utilizador) are wrong. Write salvar for saving a file.
- Headings use sentence case, with an infinitive for a task: "Abrir uma aba".
- Write "instalação" or "tipo de instalação" for a setup, and "configuração" only for a setting: "uma instalação no modo Solo", "nenhuma configuração permite compartilhá-lo".
- Give English product terms a gender, and keep their plural "s": o Hub, o Worker, o Frontend, o workspace, o tile, o launcher, o composer, o checkout, o branch, o commit, o merge, o push, o diff, o prompt, a worktree, a tag, a skill, a CLI, a CI. An artifact is "artefato". Form Git verbs with fazer: "faça push do branch". Only the verb "merge" is mesclar: "mescle o branch", but "o merge".
- Put "A página" in front of a title that is the subject of a sentence, and translate "See X" with Consulte: "A página [Iniciar um agente](…) explica…", "Consulte [Iniciar um agente](…)".
- Name a type of LeapMux tab without an article: aba de agente, aba de terminal, aba de navegador. "Aba do navegador" is a tab of the reader's own browser.
- Write "turno em andamento" for the running turn. Use orientar only with the agent as its object: "Oriente o agente", but "Envie a mensagem para o turno em andamento".
- "Run" is rodar, with an object and without one: "rode o comando", "o agente roda no Worker". The user chose this word of the developers as an exception to the formal tone. Keep em execução for a state, and executar for an action, a step, a request, or a change: "o agente executa a tarefa".
- Use one verb for each action: excluir for delete (never deletar or apagar), remover for remove, ativar and desativar for turn on and off, fazer login and fazer logout.
- Use seu and sua only for the reader, and dele or dela for an agent, a Worker, or a tab. Write "você pode" for "you can", and "não é possível" for "cannot" when the subject does not matter.
- In a step, put the purpose or the condition first, and give a label no article: "Para fechar a aba, clique em **Close Anyway**." A table cell about a button uses the third person: "Fecha a aba."
- A caption is a full sentence in the present tense. An alt text starts with a noun without an article: "Caixa de diálogo…".
- Use “ ” for quotation marks, a decimal comma, and a dot for thousands: "1.000", "1,5 GB".
- After a bold lead-in, a full sentence starts with a capital letter, and a phrase with a small one: "**Copiar:** Selecione o texto."
- Write "o sandbox", "e-mail", and "nome de host". Put "só" or "apenas" directly before the word that it limits.
- "Then" is no "então" behind the subject. Write "Nesse caso,", "Com isso,", or "Em seguida,".
- Do not start two sentences in a row with Ele. Repeat the noun, or join the sentences.
- "Interromper" is only for a turn. An agent, a terminal, or a service that stops is "parar" or "encerrar".
- A token or a code "é válido por" a time, and not "funciona por". A live page is "página da web real" or "interativa", because "ao vivo" is a broadcast. A request for a secret is "solicitação de segredo".
- Do not end a phrase with a bare "uma" or "um" for "one", and do not write "dele", "eles", or "-lo" when two nouns fit. Repeat the noun.

## French (`fr`)

- Address the reader as vous. A heading of a task uses the infinitive: "Ouvrir un onglet". Headings use sentence case, and none ends in a conjunction: "Quand choisir tmux".
- A step starts with an imperative, without "veuillez" and "vous devez": "Cliquez sur **Send**." Never use "on" for the reader.
- Put a no-break space (U+00A0) before `:`, `;`, `?`, `!`, `%`, the symbol of a unit, and `»`, after `«`, and between thousands. Write the apostrophe `’` and a decimal comma: "10 000 lignes", "200 Mo". Use none of them inside code or a label.
- A bold lead-in keeps its colon inside the bold, and a lowercase letter follows: "**Worker :** le programme qui exécute vos agents".
- Introduce a link whose text is the title of a page with "La page" or "Consultez la page": "La page [Démarrer un agent](…) décrit…".
- A definition in a table and a caption are noun phrases without "Il s’agit de", and end in a period only where English has one. An action in a table is an imperative.
- English product terms take a gender, no elision, and a plural "s": le Hub ("du Hub"), le Worker, le Frontend, le composer, le worktree, le checkout, le skill, le prompt, le fork, la CLI, la CI. A workspace is "un espace de travail" ("l’espace de travail", "cet espace de travail", "d’espaces de travail"), a tile "une tuile", a launcher "un lanceur", and an artifact "un artefact".
- Write "installation" for a setup, "disposition" for the layout, "paramètre" for a setting, and "configuration" only for config.
- Say "se connecter à votre compte" for "sign in", with the noun "authentification", "se déconnecter" for "sign out", "un Worker connecté au Hub" for the network, and "fermer la session" for "log out of the computer". "Problèmes de connexion" are network problems.
- One reorients an agent and not a message: "réorienter l’agent". "Réorienter un message" means to forward it.
- Use "valider" only for a Git commit. Elsewhere write "approuver", "confirmer", or "vérifier". The other words of Git are "un commit", "pousser", "fusionner", "extraire une branche", and "une pull request".
- "Élévation" is enough after the first "élévation de privilèges" of a page.
- Avoid "digital", "supporter" for "support", and "librairie" for a code library. Write numérique, prendre en charge, and bibliothèque.
- "Sandbox" is feminine: "la sandbox". Repeat the subject after "et" when the verb could belong to another noun.
- An agent that "asks" is one that "demande votre accord". Keep "approbation" for an approval that LeapMux records.
- To revoke is révoquer. When a token, a key, or another credential stops to work for another reason, it is invalidated: invalider or expirer, and not mettre fin à. To keep an agent running is garder actif.
- "Signaler" is for an event or a problem. An agent that reports a value, such as its tokens, "l’indique". To reach a host or a resource is "joindre" or "accéder à", and not "atteindre".
- "Touche" is one physical key, and a combination such as `⌘Enter` is a "raccourci".
- A general statement takes the plural: "enregistre les longues sorties", and not "enregistre une longue sortie".
- A role of the shared memory is "un type de mission", and no "fonction", which is a function in code. An agent that changes "its entries" is "en modifier les entrées", because "ses" has two readings.

## German (`de`)

- Address the reader as Sie: "Klicken Sie auf…", "Öffnen Sie…". "You can" is "Sie können", and never "man kann".
- Headings use sentence case with the German capital letters of nouns. A task is an infinitive at the end: "Einen Tab umbenennen".
- Write English product terms as German nouns with a capital letter and a gender: der Hub, der Worker, das Frontend, der Workspace, der Composer, der Launcher, der Worktree, der Checkout, der Agent, der Tab, das Terminal, der Branch, das Repository.
- A tile is "die Kachel", and an artifact is "das Artefakt, des Artefakts, die Artefakte, mit den Artefakten".
- Agent never takes "-en": "den Agent, des Agents, die Agents". The plural of Worker, Launcher, and Composer has no "s": "die Worker, mit den Workern". Write "Repositorys".
- "Computer" translates "computer", and "Rechner" translates "machine": "Einen Rechner hinzufügen". Write Unterhaltung for a conversation, Seitenleiste for the sidebar, and Tab-Leiste for the tab bar.
- One steers an agent and not a message: "beim Agent nachsteuern", or only "nachsteuern" when the agent is clear, but "die Nachricht in den laufenden Durchgang senden".
- In a step, use the imperative with Sie, and no comma between two short imperatives: "Klicken Sie auf **New Agent** und wählen Sie einen Ordner aus." A key keeps its English name: "Drücken Sie Enter".
- A title cannot be the subject of a sentence: "Die Seite [Ein Setup wählen](…) hilft Ihnen…". For "See X", write "Siehe [X](…)."
- After a colon, a full sentence starts with a capital letter, and a phrase with a small one: "**Hub:** der Server dazwischen." In a list of links, an English imperative stays an imperative with Sie.
- A table cell for a control starts with a verb in the third person and keeps its period: "Sendet die Nachricht in den laufenden Durchgang." A caption is a full sentence. Repeat the noun where "sie" could be read as "Sie": "Wenn Sie die Kachel schließen".
- "Must not" is "dürfen nicht", because "müssen nicht" means "need not". "At most" is "höchstens". State a loss directly: "Dieser Befehl löscht nicht committete Änderungen."
- Join a compound with a hyphen when one part is a product term, a word of Git, or Tab: "Worker-Verbindung", "Git-Branch", "Tab-Leiste". Use none with Server, Browser, or Computer before a German word: "Browserfenster".
- Use „ “ for quotation marks. Write "1,5 GB", "10.000", and "2. Januar 2006", but keep the periods of versions. Write "zum Beispiel", not "z. B.".
- Write "Benutzer" and "Administrator" without a gender star or colon, and "Personen" for "people".
- A guide or a page is no actor: "Mit dieser Anleitung erstellen Sie…", and not "Diese Anleitung erstellt…".
- An agent läuft on a machine: "der Rechner, auf dem der Agent läuft", and not "der Rechner, der den Agent ausführt".
- A secret is das Secret, die Secrets. One does not "beenden" a token or another credential: write widerrufen for "revoke", and otherwise ungültig machen.
- A prompt that the reader sends to an agent uses "du", in a `copy-prompt` or as a quotation: "Lies … und hilf mir …", „Mach dort weiter“. The label and the text around it keep Sie.
- One pins a key ("pinnen", "gepinnter Schlüssel"), and "anheften" is for a folder or a checkout.
- A Taste is one physical key, and a combination is a Tastenkombination or a Tastenkürzel. The text behind a rendered view is the Quelltext. A remote machine is a Remote-Rechner, because "entfernt" also means "removed".
- No article stands before the product name: "die LeapMux-Instanz auf Ihrem Computer", and not "das LeapMux". "Exits with 6" is "endet mit Exit-Code 6". The plural of the token of a model is Tokens.
- "Old work" is "abgeschlossene Arbeit" or "alte Workspaces", and not "alte Arbeit". Put no plural object before "können" with a plural subject ("Die Rollen können Agents nie ändern"), because the reader can swap the two.
