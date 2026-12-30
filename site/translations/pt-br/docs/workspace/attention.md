---
title: "Abas que precisam de você"
description: "Encontre o agente que espera por você em qualquer workspace, responda pela barra lateral, decida sobre a memória compartilhada e ouça um som no fim de um turno."
type: docs
weight: 4
source_blob: 9a24adf6b8e5947f399cff3d330224dc9c8b234e
---

O LeapMux lista as abas que precisam de você logo abaixo do título **Workspaces**, na barra lateral esquerda. Esta página mostra como entender a lista, como responder a um agente nela e como ocultar um item por algum tempo.

## Entender a lista {#read-the-list}

A lista abrange todos os seus workspaces que não estão arquivados. Os itens mais urgentes aparecem primeiro:

1. Agentes que esperam por uma permissão, por uma resposta ou pela aprovação de um plano.
2. Perguntas sobre a [memória compartilhada](#review-changes-to-memory-roles-and-launch-defaults) (repositórios remotos alterados e entradas confirmadas agora no `AGENTS.md`), [alertas de automação](/docs/automations/runs/#notifications-and-attention) e cartões de revisão após a alteração para automações, funções, instruções, configurações da memória, padrões de inicialização e entradas de memória de alto impacto. Os agentes continuam trabalhando enquanto esses itens estão pendentes.
3. Erros e terminais encerrados.
4. Turnos concluídos, execuções de automação finalizadas definidas como **Tell Me** e nova atividade em terminais. Um turno é o trabalho de um agente desde a sua mensagem até a última resposta dele.

Clique em um item para ir até a aba dele ou pressione `⇧⌘A` / `Ctrl+Shift+A` para ir até o próximo. A lista mostra no máximo quatro itens. Para ver o restante, clique em **Show N More**.

A lista não mostra um erro nem uma atualização de uma aba que está na sua tela. Ela também ignora [abas silenciadas e delegadas](/docs/workspace/tabs/#tab-notifications), exceto quando uma aba filha delegada aguarda uma solicitação de aprovação ou uma pergunta e a aba pai dela para ou permanece ociosa, ou quando uma [execução de automação](/docs/automations/runs/#notifications-and-attention) aguarda a sua resposta.

Para ocultar ou mostrar a lista, clique no sino ao lado de **Workspaces**. O sino desaparece quando a lista está vazia.

## Responder a um agente {#answer-an-agent}

Um item de permissão mostra o comando ou o arquivo. Para responder, clique em **Allow** ou em **Deny**. A seta ao lado de **Allow** abre um menu. As opções dele permitem a ação e, em seguida, mudam o modo de permissão da sessão. A seção [Responder pela barra lateral](/docs/agents/permissions/#answer-from-the-sidebar) explica cada botão.

**Review…** aparece no lugar de **Allow** quando o texto é longo demais para a lista e sempre que o agente quer alterar um arquivo. O botão abre uma caixa de diálogo com o texto completo ou com a alteração. É nessa caixa de diálogo que você permite ou recusa a ação.

No caso de uma pergunta ou de um plano, clique no item e responda no chat.

## Revisar alterações na memória, nas funções e nos padrões de inicialização {#review-changes-to-memory-roles-and-launch-defaults}

Quando um agente cria, edita ou exclui uma função, edita instruções, altera configurações da memória, altera [padrões de inicialização](/docs/agents/permissions/#launch-defaults) ou altera uma entrada de memória de alto impacto (**You**, **Role**, **Confirmed**, uma movimentação para **You** ou para uma **Role**, ou uma alteração feita pela organização para um branch excluído), a alteração é aplicada imediatamente e gera um cartão de revisão aqui, mesmo enquanto a memória compartilhada está desativada. Esses cartões seguem o mesmo modelo de revisão após a alteração das automações:

- **Review…** abre uma caixa de diálogo com o estado atual, as alterações acumuladas desde a versão 1 e todas as versões anteriores, cada uma com o próprio botão **Restore**.
- **Restore** (ou **Restore…** quando há mais de uma versão anterior) reverte para uma versão anterior. Restaurar uma **Deleted Role** restaura a função e todas as entradas excluídas junto com ela.
- **Delete** exclui uma entrada ou função recém-criada (abrindo **Review…** primeiro quando uma nova função já tem entradas ou edições posteriores).
- **×** (Dismiss) limpa o cartão e mantém o estado atual; **Snooze** oculta o cartão até o prazo definido ou até que um agente edite o mesmo item novamente. Somente você pode descartar ou adiar um cartão.
- Cartões que selecionam **Bypass** ou um agente que roda sem perguntar mostram um aviso em âmbar na barra lateral e em **Review…**.

{{< screenshot src="launch-defaults-approval-dialog" alt="Caixa de diálogo de revisão para Launch defaults alterados, mostrando o aviso de Bypass, a tabela de padrões atuais para New agent tabs, Agents that an agent opens e New automations, Earlier versions com Restore e Dismiss." caption="Changed Launch Defaults em Review… mostra o aviso de Bypass, os padrões atuais e Restore por versão." >}}

O LeapMux também faz aqui duas perguntas antes da alteração quando a memória compartilhada está ativada: se deve excluir uma entrada confirmada que agora está no `AGENTS.md` do branch padrão (**Keep** / **Delete**) e se deve manter a memória de um repositório cujo repositório remoto do Git mudou (**Start Empty** / **Review…**). Consulte [Revisar o que os agentes alteram](/docs/workspace/shared-memory/#review-what-agents-change).

## Ocultar ou remover um item {#hide-or-remove-an-item}

- O ícone de despertador, **Snooze for 30 Minutes** (adiar por 30 minutos), oculta uma solicitação por 30 minutos. A seta ao lado também oferece **2 Hours** e **Until Tomorrow at 9:00**. O item volta antes disso quando algo novo acontece na aba. O agente não percebe que você adiou a solicitação e continua esperando pela sua resposta.
- **×** remove um item que não pergunta nada. Uma solicitação ou uma pergunta permanece na lista até que alguém responda a ela ou o agente a cancele.
- **Clear Done** remove da lista os turnos concluídos e a nova atividade. Um item que você ocultou com **Snooze** ainda volta. O botão aparece quando a lista tem mais de quatro itens, inclui pelo menos um turno concluído e está expandida ou tem apenas turnos concluídos no restante da lista.

## Ver o que você ainda não revisou {#see-what-you-did-not-review}

Quando três ou mais workspaces têm alterações que você ainda não [marcou como visualizadas](/docs/guides/review-a-change/), um aviso abaixo de **In Progress** informa quantas linhas você ainda precisa revisar. Clique no aviso e escolha um workspace para abrir a lista de arquivos alterados dele. Um [workspace fixado](/docs/workspace/workspaces/#find-your-way-in-the-sidebar) não é considerado.

## Ouvir quando um turno termina {#hear-when-a-turn-ends}

O LeapMux reproduz um som quando um agente termina um turno, espera pela sua resposta ou é encerrado. Uma [aba silenciada](/docs/workspace/tabs/#tab-notifications) não emite som, e uma aba delegada emite som apenas quando uma solicitação de aprovação ou uma pergunta dessa aba precisa da sua resposta. **Preferences → Notifications → Turn-end sound** muda o som. Um sino riscado ao lado de **Workspaces** significa que o som está desativado.

Somente a última janela que você usou reproduz o som. Cada aba do navegador e cada janela do aplicativo para desktop conta como uma janela, qualquer que seja o workspace que ela mostre. Para manter um dispositivo em silêncio, siga estas etapas nesse dispositivo:

1. Abra **Preferences → Notifications**.
2. Clique em **Account default** ao lado de **Turn-end sound** e escolha **Override on This Device**. Sem essa etapa, a sua próxima escolha se aplica a todos os seus dispositivos.
3. Escolha **None**.

## Usar a linha de comando {#use-the-command-line}

Exiba a lista, oculte o item de uma aba por duas horas ou remova o item:

```sh
leapmux tab list --attention
leapmux tab snooze <tab> --duration 2h
leapmux tab dismiss <tab>
```

Os cartões de revisão e as perguntas sobre a memória têm comandos próprios: `leapmux memory notices` lista os cartões de revisão ativos, `leapmux memory dismiss <notice>`, `revert <notice>` e `snooze <notice>` atuam sobre eles, `leapmux role restore <role>` restaura uma função e as entradas excluídas dela, e `leapmux memory requests`, `approve`, `deny` e `snooze` tratam perguntas sobre alteração de repositório remoto e correspondência em arquivo.

`leapmux tab list --attention` também mostra as [abas silenciadas e delegadas](/docs/workspace/tabs/#tab-notifications), que a lista da barra lateral ignora. Para ver o modo de cada aba, adicione `--json`.

## Páginas relacionadas {#related}

- [Permissões e aprovações](/docs/agents/permissions/): decida com que frequência um agente pergunta algo a você.
- [Workspaces](/docs/workspace/workspaces/): encontre uma aba na barra lateral e agrupe os seus workspaces por repositório.
- [Atalhos de teclado](/docs/preferences/keyboard-shortcuts/#find-anything-with-the-command-palette): encontre uma solicitação de aprovação, uma aba ou um arquivo com a paleta de comandos.
