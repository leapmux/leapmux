---
title: "Permissões e aprovações"
description: "Saiba o que um novo agente faz sem perguntar, ajuste a frequência das perguntas e responda às solicitações de aprovação, às perguntas e aos planos."
type: docs
weight: 4
source_blob: 746d53e5fa7095ee148db21da6410820d50881a9
---

Um agente pergunta a você antes de fazer algo que o modo de permissão dele não permite. Esta página explica o que um novo agente faz sem perguntar, como mudar isso e como responder ao agente.

{{< callout type="warning" >}}
Uma worktree separa arquivos. Ela não é um sandbox. Um agente roda com a sua conta do sistema operacional. Quando ele não pergunta e não tem um sandbox próprio, pode ler, alterar e enviar tudo o que você pode.
{{< /callout >}}

## O que um novo agente pode fazer {#what-a-new-agent-can-do}

Um novo agente começa em um destes modos, a menos que você escolha outro. O LeapMux nunca seleciona **Bypass permissions** por conta própria. Mesmo assim, dois agentes trabalham sem perguntar: o Pi sempre, e o OpenCode até você definir **Permissions** como **Ask Before Changes** ou escrever regras que o façam perguntar.

{{< agent-start-modes >}}

Se a sua instalação do Claude Code ou do GitHub Copilot recusar o modo desta tabela, o agente começa com **Default** ou **Manual**, que perguntam a você com mais frequência. Uma [sessão retomada](/docs/agents/restart-and-fork/#resume-an-old-session) também pode começar em outro modo.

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
- O modo Plan não está disponível para o Muse Code e o Oh My Pi. No Antigravity CLI, ele não bloqueia alterações em arquivos.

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
- Para recusar a ação, clique em **Deny**. O agente continua sem ela.
- Para recusá-la e dizer o motivo, digite o motivo no composer e clique em **Send Feedback**.
- Se preferir encerrar o turno, clique no botão quadrado **Interrupt** no canto da solicitação.

Enquanto a [memória compartilhada](/docs/workspace/shared-memory/) está ativada, o próprio LeapMux permite os comandos com os quais um agente lê a memória e altera as entradas dela, como `leapmux memory create`. Nenhuma solicitação aparece para um desses comandos, desde que ele esteja sozinho, sem um pipe, uma variável, a opção `--file` nem um segundo comando. Já para um agente em uma máquina Windows, todas as solicitações continuam aparecendo. As regras da memória continuam determinando quais alterações precisam da sua aprovação.

Ao lado desses botões, muitas solicitações mostram um sinal de menos, **Smart** e **Bypass**. **Smart** e **Bypass** mudam o modo da sessão junto com a sua aprovação. O sinal de menos (**Unchanged**) mantém o modo.

Se um agente não oferece uma forma de recusar uma ação, o LeapMux mostra **Cancel**. Esse botão recusa a ação e encerra o turno.

### Responder pela barra lateral {#answer-from-the-sidebar}

A [lista abaixo de **Workspaces**](/docs/workspace/attention/) mostra as solicitações de todos os seus agentes, cada uma com o respectivo comando ou arquivo. Você não precisa abrir a aba.

- **Allow** permite somente esta ação. O botão nunca concede uma aprovação mais longa.
- A seta ao lado de **Allow** abre um menu com **Allow and Use Smart Permissions** e **Allow and Use Bypass Permissions**. As duas opções permitem a ação e, em seguida, mudam o modo da sessão. O menu mostra somente os modos que o agente tem e ainda não usa.
- **Deny** recusa a ação. Quando a recusa também encerra o turno, o botão é **Cancel**.

Um botão fica desativado quando a solicitação não oferece a resposta correspondente ou quando você precisa ler a solicitação completa para escolher. Nesse caso, clique no item e responda no chat.

## Responder a uma pergunta {#answer-a-question}

{{< screenshot src="question-prompt-banner" alt="Pergunta de um agente com três opções, um campo com o texto Type a custom answer e os botões Stop, Use Recommended e Submit" caption="Selecione uma opção ou digite a sua própria resposta." >}}

Selecione uma opção ou digite uma resposta no composer e clique em **Submit**. Se uma pergunta aceita apenas uma opção, o seu texto substitui a opção. Se ela aceita várias opções, o agente recebe o seu texto junto com elas.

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
     - O Codex e o GitHub Copilot mantêm as permissões que têm no momento, mesmo quando elas são **Bypass permissions**.
     - O Qoder CLI usa **Accept Edits**, que altera arquivos sem perguntar.
   - O Grok Build, o DeepSeek Harness e o Pi não mostram essa opção. Eles continuam com as permissões que têm no momento.
3. Para começar o trabalho com um contexto vazio que contém somente o plano, ative **Clear Context**. O número ao lado mostra quanto do contexto está ocupado no momento.
4. Clique em **Approve**. Para mudar o plano, digite no composer o que está errado e clique em **Send Feedback**. **Reject** recusa o plano sem informar um motivo. Nos dois casos, o agente permanece no modo Plan.

O OpenCode, o Command Code e o Hermes escrevem um plano e não pedem aprovação. No OpenCode e no Command Code, mude o modo você mesmo para começar o trabalho.

## Fornecer uma senha ou uma chave a um agente {#give-an-agent-a-password-or-a-key}

Alguns agentes podem pedir um segredo, como a senha do `sudo` de que o Hermes precisa para um comando. O campo oculta o valor até você clicar em **Show Value**.

- O seu navegador mantém o valor somente até você enviá-lo ou recarregar a página.
- O LeapMux envia o valor ao agente uma única vez e não o armazena. O chat mostra **Secret sent**.
- O LeapMux não controla o que o agente faz com o valor.

Nunca envie uma senha como uma mensagem normal. O chat guarda todas as mensagens.

O OpenCode armazena os segredos que você fornece a ele. Para vê-los e removê-los, abra o menu **+** e escolha **Stored Secrets…**.

## Usar a linha de comando {#use-the-command-line}

Inicie um agente com uma predefinição ou mude a predefinição de um agente em execução:

```sh
leapmux agent open --provider claude --permissions smart
leapmux agent set <agent> --permissions bypass
```

`--permissions` falha quando o agente não tem a predefinição. Nesse caso, `--prefer-permissions smart` de `leapmux agent open` inicia o agente no modo normal. `leapmux agent providers` lista as predefinições de cada agente.

Responda a um agente a partir de um terminal ou de um script:

```sh
leapmux agent requests
leapmux agent approve <agent>
leapmux agent deny <agent> --message "Run the unit tests only"
```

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
