---
title: "Permissões e aprovações"
description: "Saiba o que um novo agente faz sem perguntar, ajuste a frequência das perguntas e responda às solicitações de aprovação, às perguntas e aos planos."
type: docs
weight: 5
source_blob: 46a7b8cda294288a9148436b1d2af629da1eec94
---

Um agente pergunta a você antes de fazer algo que o modo de permissão dele não permite. Esta página explica o que um novo agente faz sem perguntar, como mudar isso e como responder ao agente.

{{< callout type="warning" >}}
Uma worktree separa arquivos. Ela não é um sandbox. Um agente roda com a sua conta do sistema operacional. Quando ele não pergunta e não tem um sandbox próprio, pode ler, alterar e enviar tudo o que você pode.
{{< /callout >}}

## Padrões de inicialização {#launch-defaults}

Abra **Preferences → Agents** para escolher o agente, o modelo, o nível de esforço e as permissões padrão para novos agentes nas suas máquinas em **Launch defaults**:

| Linha | Padrão | Aplica-se a |
| --- | --- | --- |
| **New agent tabs** | Permissões **Smart** | Agentes que você abre no launcher ou com `leapmux agent open` |
| **Agents that an agent opens** | Permissões **Smart** | Agentes filhos e revisores que outro agente abre |
| **New automations** | Permissões **Smart** | A seleção inicial no formulário **New Automation**. As automações existentes mantêm as próprias configurações. |

Quando dois ou mais Workers estão online, **Models from** permite inspecionar os agentes e modelos instalados em outro Worker sem sair de Preferences. Cada linha permite escolher um agente e um modelo opcionais (deixe em **Not set** para manter o agente usado mais recentemente), um nível de esforço opcional depois que um agente é escolhido e as permissões (**Agent’s Default**, **Smart** ou **Bypass**).

Quando o LeapMux abre um novo agente, ele resolve cada configuração nesta ordem:

1. Uma escolha explícita que você faz no launcher, no formulário de automação ou na linha de comando (`--provider`, `--model`, `--effort` ou `--permissions`).
2. As configurações do agente selecionado na [função](/docs/workspace/shared-memory/#give-an-agent-a-role), se esse agente as definir.
3. A linha correspondente de **Launch defaults**. Se o agente padrão não estiver instalado no Worker de destino, o LeapMux usa outro agente disponível e mantém as permissões da linha. Se um modelo ou nível de esforço salvo estiver ausente nesse Worker, o LeapMux ignora esse valor sem erro.
4. O modelo, o nível de esforço e o modo padrão do próprio agente, inclusive quando **Smart** é escolhido para um agente que não tem um modo **Smart**.

O LeapMux nunca seleciona **Bypass permissions** por conta própria. Ele inicia um agente com **Bypass permissions** somente quando você seleciona **Bypass** em **Launch defaults**, em uma função (inclusive uma função em `.leapmux/conf/roles.yaml`; consulte [Modelo de confiança](/docs/security/trust-model/#content-that-you-did-not-write)), no launcher ou em um comando. Um agente pode alterar **Launch defaults** com `leapmux agent defaults`. A alteração é aplicada imediatamente e gera um cartão **Changed Launch Defaults** em [Abas que precisam de você](/docs/workspace/attention/), onde você pode inspecionar o diff, restaurar qualquer versão anterior por {{< duration account-store-retention >}} ou descartar o cartão. Cartões que selecionam **Bypass** ou um agente que trabalha sem perguntar mostram um aviso em âmbar na barra lateral e em **Review…**.

## O que um novo agente pode fazer {#what-a-new-agent-can-do}

Com **Smart** selecionado (o padrão), cada agente que oferece um modo **Smart** começa nesse modo. Com **Agent’s Default**, ou quando um agente não tem um modo **Smart**, ele começa no próprio modo padrão. Mesmo assim, dois agentes trabalham sem perguntar: o Pi sempre, e o OpenCode até você definir **Permissions** como **Ask Before Changes** ou escrever regras que o façam perguntar.

{{< agent-start-modes >}}

Se a sua instalação do Claude Code, do Antigravity CLI ou do GitHub Copilot recusar o modo **Smart**, o agente volta para o próprio modo padrão, que pergunta a você com mais frequência. Uma [sessão retomada](/docs/agents/restart-and-fork/#resume-an-old-session) também pode começar em outro modo.

## Escolher o quanto o agente pergunta {#choose-how-much-the-agent-asks}

Cada agente tem os próprios nomes para os modos. O LeapMux acrescenta dois atalhos que mantêm o mesmo nome em todos os agentes que têm um modo desse tipo: **Smart permissions** e **Bypass permissions**.

| Opção | O que é executado sem perguntar | Quando usar |
| --- | --- | --- |
| Um modo que pergunta, como **Default** ou **Manual** | O que as regras do agente permitem | Você quer ver cada ação arriscada. |
| **Smart permissions** | O que uma verificação de segurança do agente considera seguro | Você quer menos solicitações. |
| **Bypass permissions** | Tudo | O agente trabalha em um contêiner ou em uma máquina descartável. |
| Modo Plan | A leitura de arquivos e a escrita de um plano | Você quer ver o plano antes que o agente altere arquivos. |

- Nem todo agente tem **Smart permissions**. A [matriz de recursos](/docs/reference/agent-feature-matrix/#feature-smart-permissions-shortcut) mostra quais agentes têm esse modo. A verificação faz parte do agente. Em muitos casos, ela usa um modelo, que pode cometer erros e consumir tokens.
- **Bypass permissions** está disponível para todos os agentes, exceto o Pi. Alguns agentes continuam a aplicar as próprias regras de negação.
- O modo Plan não está disponível para o Muse Code. No Antigravity CLI, ele não bloqueia alterações em arquivos.

{{< callout type="warning" >}}
**Bypass permissions** permanece ativado até você sair dele. Nesse modo, o agente pode excluir arquivos e rodar qualquer comando sem perguntar.
{{< /callout >}}

### Mudar o modo {#change-the-mode}

- **Antes do início:** Selecione o modo abaixo da caixa de mensagem do launcher. Se nenhum modo aparecer ali, abra **More Agent Options** (**…**). Esse menu também contém **Smart permissions** e **Bypass permissions**.
- **Durante uma sessão:** Selecione o modo na barra de status abaixo do composer ou abra o menu **+**.
- **Modo Plan:** Selecione-o como os outros modos ou pressione `Shift+Tab` no composer. Essa combinação não funciona com o Qoder CLI, o Hermes e o Pi. No Hermes, digite `/plan` e a tarefa. O Pi precisa de uma [extensão](/agents/pi/) para o comando `/plan`.

Em alguns agentes, o modo indica somente como o agente trabalha, e uma segunda configuração decide quando ele pergunta. A [tabela dos modos iniciais](#what-a-new-agent-can-do) mostra essa configuração depois do modo, como **Approvals** para o Grok Build. Ela fica em **…** no launcher e, durante uma sessão, no menu **+**. A barra de status mostra somente o modo; por isso, ela não informa quando **Bypass permissions** está ativado em um agente desse tipo.

Para sair de **Bypass permissions**, mude a configuração que decide quando o agente pergunta. Na maioria dos agentes, ela é o modo. Em um agente com uma segunda configuração, mudar somente o modo não é suficiente: mude a segunda configuração. No Codex, mude **Approval Policy** e também **Permissions**.

## Responder a uma solicitação de aprovação {#answer-an-approval-prompt}

A solicitação **Permission required** aparece acima do composer, com o comando ou a alteração que o agente quer fazer. O agente espera por você.

- Para permitir a ação, clique em **Allow**. Se a solicitação oferecer **Once**, **Session** ou um período mais longo, selecione antes por quanto tempo a sua aprovação vale. O agente pode salvar uma aprovação mais longa como uma regra na própria configuração.
- Para recusar a ação, clique em **Deny**. A maioria dos agentes continua sem ela. Já o GitHub Copilot, o Grok Build e o OpenCode encerram o turno.
- Para recusá-la e dizer o motivo, digite o motivo no composer ou anexe um arquivo e clique em **Send Feedback**. O agente lê o motivo e continua.
- Se preferir encerrar o turno, clique no botão quadrado **Interrupt** no canto da solicitação.

Enquanto a [memória compartilhada](/docs/workspace/shared-memory/) está ativada, o próprio LeapMux permite os comandos com os quais um agente lê a memória e altera as entradas dela, como `leapmux memory create`. Para uma [automação de organização da memória](/docs/workspace/shared-memory/#tidy-up-regularly), ou quando você mesmo os roda, o LeapMux também permite `leapmux memory check` e `leapmux memory tidy-next`. Nenhuma solicitação aparece para um desses comandos, desde que ele esteja sozinho, sem um pipe, uma variável, a opção `--file` nem um segundo comando. Comandos que alteram funções, instruções, configurações da memória ou padrões de inicialização não são aprovados automaticamente; por isso, um agente no modo **Smart** continua pedindo permissão de shell antes. Já para um agente em uma máquina Windows, todas as solicitações continuam aparecendo.

Ao lado desses botões, muitas solicitações mostram um sinal de menos, **Smart** e **Bypass**. **Smart** e **Bypass** mudam o modo da sessão junto com a sua aprovação. O sinal de menos (**Unchanged**) mantém o modo.

Se um agente não oferece uma forma de recusar uma ação, o LeapMux mostra **Cancel**. Esse botão recusa a ação e encerra o turno.

O LeapMux [salva cada arquivo](/docs/agents/chat/#how-an-agent-reads-a-pdf) de uma recusa ou de uma resposta na máquina do agente e informa o caminho ao agente.

### Responder pela barra lateral {#answer-from-the-sidebar}

A [lista abaixo de **Workspaces**](/docs/workspace/attention/) mostra as solicitações de todos os seus agentes, cada uma com o respectivo comando ou arquivo. Abaixo de um comando ou de um arquivo, a lista também mostra os outros argumentos da solicitação, como um tempo limite, e a pasta da solicitação quando não é a do agente. O Hermes também envia o motivo da solicitação. Quando o motivo diz algo sobre o comando, a lista o mostra como uma frase abaixo do comando. Caso contrário, somente a caixa de diálogo de **Review…** o mostra. Você não precisa abrir a aba.

- **Allow** permite somente esta ação e nunca concede nenhuma das permissões duradouras que o chat oferece. Mesmo assim, algumas aprovações duram mais do que a solicitação. Por exemplo, um agente se lembra de uma pasta em que você confia, e o Codex mantém uma permissão extra até o fim do turno. Nesse caso, o texto acima do botão informa isso, por exemplo, com “Allow holds for this turn.” (a aprovação vale para este turno).
- A seta ao lado de **Allow** abre um menu com **Allow and Use Smart Permissions** e **Allow and Use Bypass Permissions**. As duas opções permitem a ação e, em seguida, mudam o modo da sessão. O menu mostra somente os modos que o agente tem e ainda não usa.
- **Review…** aparece no lugar de **Allow** quando você precisa ver mais antes de decidir. O botão abre uma caixa de diálogo com todo o conteúdo e, logo abaixo, **Deny** e **Allow**. Isso acontece em três casos:
  - A lista não consegue mostrar o texto completo. Com este botão, você nunca permite um comando do qual viu apenas uma parte. Em uma barra lateral mais larga, cabem comandos mais longos.
  - O agente quer alterar um arquivo. A lista mostra somente o caminho e o número de linhas alteradas, e a caixa de diálogo mostra a alteração em si.
  - O LeapMux não conhece todos os argumentos da solicitação. Nesse caso, a caixa de diálogo avisa, e **Open Chat** abre o chat.
- **Deny** recusa a ação. Quando a recusa também encerra o turno, o botão é **Deny & Stop**. Se quiser que o agente continue, clique no item, recuse a ação no chat e informe o motivo.

A lista e a caixa de diálogo mostram cada caractere invisível como um símbolo, por exemplo `\u{200b}`. Em um comando, em um caminho, em um argumento e no texto de um arquivo de código, isso também vale para espaços que um shell não trata como espaço, como um espaço não separável (`\u{a0}`).

A caixa de diálogo mostra a alteração como o agente a enviou. O arquivo no disco já pode estar diferente. Algumas ferramentas enviam somente o caminho do arquivo. Nesse caso, a caixa de diálogo informa que o LeapMux não consegue mostrar a alteração. No chat, você vê o que o agente fez antes.

Um botão fica desativado quando a solicitação não oferece a resposta correspondente ou quando você precisa ler a solicitação completa para escolher. Nesse caso, clique no item e responda no chat.
## Responder a uma pergunta {#answer-a-question}

{{< screenshot src="question-prompt-banner" alt="Pergunta de um agente com três opções, um campo com o texto Type a custom answer e os botões Stop, Use Recommended e Submit" caption="Selecione uma opção ou digite a sua própria resposta." >}}

Selecione uma opção, digite uma resposta no composer ou anexe um arquivo e clique em **Submit**. Se uma pergunta aceita apenas uma opção, o seu texto ou o seu arquivo substitui a opção. Se ela aceita várias opções, o agente recebe o seu texto e os seus arquivos junto com elas.

- **Use Recommended** responde a cada pergunta em aberto com “Go with the recommended option.” (Use a opção recomendada.) Se uma pergunta não aceita texto, o botão seleciona as opções que o agente marcou como recomendadas. Se ele não marcou nenhuma, o botão fica desativado.
- **Stop** recusa a pergunta sem dar uma resposta.

Algumas perguntas não interrompem o trabalho do agente. Nesse caso, uma linha acima do composer informa que o agente fez uma pergunta. Clique em **Answer** quando quiser responder. **Skip** fecha a pergunta sem uma resposta.

## Aprovar um plano {#approve-a-plan}

No modo Plan, o agente escreve um plano e pede a sua aprovação com **Plan ready for review**.

1. Leia o plano no chat.
2. Selecione as permissões ao lado dos botões. Elas se aplicam ao trabalho depois da sua aprovação:
   - **Smart** já vem selecionado quando o agente o oferece. Nesse caso, a sessão continua com **Smart permissions**.
   - **Bypass** roda tudo sem perguntar.
   - O sinal de menos (**Unchanged**) seleciona o modo que o agente usa depois de um plano:
     - O Claude Code volta ao modo anterior ao plano, mesmo quando esse modo é **Bypass permissions**. Se foi iniciado no modo Plan, ele volta para **Default**, que pergunta a você.
     - O Codex, o GitHub Copilot e o Oh My Pi mantêm as permissões que têm no momento, mesmo quando elas são **Bypass permissions**.
     - O Antigravity CLI usa **Default**, que pergunta antes de alterar arquivos e rodar comandos.
     - O Devin usa **Code**, que altera arquivos na pasta e pergunta antes de rodar comandos ou fazer alterações fora dela.
     - O ZCode usa **Build**, que altera arquivos, roda comandos e pergunta antes de executar ações arriscadas.
     - O Qoder CLI usa **Accept Edits**, que altera arquivos sem perguntar.
   - O Grok Build, o DeepSeek Harness e o Pi não mostram essa opção. Eles continuam com as permissões que têm no momento.
3. Para começar o trabalho com um contexto vazio que contém somente o plano, ative **Clear Context**. O número ao lado mostra quanto do contexto está ocupado no momento.
4. Clique em **Approve**. Para mudar o plano, digite no composer o que está errado ou anexe um arquivo e clique em **Send Feedback**. **Reject** recusa o plano sem informar um motivo. Nos dois casos, o agente permanece no modo Plan.

O OpenCode, o Command Code e o Hermes escrevem um plano e não pedem aprovação. No OpenCode e no Command Code, mude o modo você mesmo para começar o trabalho.

## Fornecer uma senha ou uma chave a um agente {#give-an-agent-a-password-or-a-key}

Alguns agentes podem pedir um segredo, como a senha do `sudo` de que o Hermes precisa para um comando. O campo oculta o valor até você clicar em **Show Value**.

- O seu navegador mantém o valor somente até você enviá-lo ou recarregar a página.
- O LeapMux envia o valor ao agente uma única vez e não o armazena. O chat mostra **Secret sent**.
- O LeapMux não controla o que o agente faz com o valor.

Nunca envie uma senha como uma mensagem normal. O chat guarda todas as mensagens.

## Usar a linha de comando {#use-the-command-line}

Inicie um agente com uma predefinição ou mude a predefinição de um agente em execução:

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

`--permissions` falha quando o agente não tem a predefinição, e `--permissions default` usa o modo padrão do próprio agente. Sem `--provider`, `--model`, `--effort` ou `--permissions`, `leapmux agent open` usa os seus padrões de inicialização (`leapmux agent defaults`). `leapmux agent providers` lista as predefinições de cada agente.

Responda a um agente a partir de um terminal ou de um script:

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
leapmux agent deny <agent> --message "The build fails" --attach build.log
```

`leapmux agent requests` mostra cada solicitação por completo, inclusive um comando longo e a alteração de um arquivo.

Para permitir uma ação e, em seguida, mudar o modo da sessão, acrescente a predefinição:

```sh
leapmux agent approve <agent> --permissions smart
```

Um agente não pode aprovar as próprias solicitações nem alterar as próprias permissões. Um terminal ou um agente que ele abriu também não pode fazer isso por ele. No entanto, um agente pode fazer as duas coisas por outro agente que não o tenha aberto. Ele também pode abrir um agente com permissões mais amplas do que as próprias, e a página [Modelo de confiança](/docs/security/trust-model/#what-an-agent-can-reach) explica como recusar isso. Para perguntas e segredos, use [`leapmux agent answer`](/docs/reference/commands/agents/#leapmux-agent-answer). O comando solicita um segredo sem mostrar o que você digita e recusa um segredo incluído na própria linha de comando.

## Se algo der errado {#if-something-goes-wrong}

- **O LeapMux não envia a sua aprovação com Clear Context:** O LeapMux não conseguiu ler o plano do agente, e um novo contexto não conteria o plano. Desative **Clear Context** e aprove o plano novamente.
- **Smart permissions não aparece:** O seu agente não oferece esse modo, ou a sua conta ou o administrador dela não o permite.
- **O agente não continua, e nenhuma solicitação aparece:** Outro agente ou um subagente pode estar à sua espera. A barra lateral lista as abas que precisam de você. Consulte [Abas que precisam de você](/docs/workspace/attention/).
- **O macOS pede acesso a uma pasta:** Essa pergunta vem do macOS, e não do agente. A página [Instalar o LeapMux](/docs/getting-started/installation/) explica como responder a ela uma única vez.

## Páginas relacionadas {#related}

- [Conversar com um agente](/docs/agents/chat/): interrompa um agente e mude as outras configurações dele.
- [Worktrees e branches](/docs/workspace/worktrees-and-branches/): dê a cada agente uma cópia própria dos arquivos.
- [Matriz de recursos](/docs/reference/agent-feature-matrix/): aprovações, perguntas e modo Plan de cada agente.
