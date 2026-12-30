---
title: "Uso e limites"
description: "Veja quanto resta das assinaturas dos seus agentes, quantos tokens eles usaram e o custo a preços de API em todas as suas máquinas, tudo em uma só visualização."
type: docs
weight: 7
source_blob: 6575dc92f3fd604f66ed8dc3b2ea122a49005fbc
---

A visualização **Usage** responde a duas perguntas: quanto resta dos limites das suas assinaturas e quantos tokens os seus agentes usaram. Ela abrange todos os agentes em todas as máquinas conectadas ao LeapMux.

Pressione `⌘U` / `Ctrl+U` para abri-la como uma aba. A aba tem três modos: **Overview**, **Limits** e **Sessions**.

{{< video-clip src="usage-dashboard" alt="Aba Usage: o usuário oculta Cache read no gráfico diário, muda para Limits para ver as janelas de cota e os saldos de crédito, expande uma sessão em Sessions para ver os turnos dela e abre o resumo Usage Limits pela barra lateral" caption="Overview mostra o que você usou, Limits mostra o que resta e Sessions mostra cada conversa." >}}

## Ver quanto resta {#see-how-much-is-left}

A seção **Usage** da barra lateral esquerda sempre mostra os limites que você atingirá primeiro. Clique nela para abrir o resumo **Usage Limits**. Clique em **Refresh Limits** ao lado do título da seção para atualizar os limites sem abrir o resumo. Quando a barra lateral está recolhida, o botão com o gráfico mostra a porcentagem mais alta.

{{< screenshot src="usage-quick-popover" alt="Resumo Usage Limits acima da seção Usage da barra lateral: três contas com as porcentagens e os horários de redefinição, um saldo de crédito e três agentes que usam tokens agora" caption="O resumo lista cada conta, o horário da redefinição dela e os agentes que usam tokens agora." >}}

Para ver mais detalhes, clique em **Open Usage Tab** ou escolha **Limits** na aba. Ela mostra estas partes:

- **Rolling quota windows:** um cartão para cada conta, com cada limite do plano, como uma janela de 5 horas e uma de 7 dias. O LeapMux considera cada conta uma única vez, mesmo quando várias máquinas a usam. Quando você usa duas ou mais contas com um agente, mais um cartão mostra o uso combinado delas. A marca **Overage** significa que você usa mais do que o plano inclui, o que pode gerar custos adicionais.
- **Credit, budget & prepaid balances:** créditos e valores pré-pagos, na unidade do provedor.
- **Pay-as-you-go agents:** o que você gastou com um agente que não tem limite de plano.
- **Burning now & waiting for reset:** os agentes que usam tokens agora e os agentes que esperam até que um limite seja redefinido. **Focus Tab** abre a aba, **Interrupt** interrompe o turno e **Cancel Retry** remove uma nova tentativa planejada.

{{< screenshot src="usage-limits" alt="Aba Usage no modo Limits: cartões de uma conta do Claude Code, uma do Codex e uma do OpenCode com as janelas de 5 horas e de 7 dias, e um saldo de crédito do Codex" caption="A marca fina em cada barra mostra o ritmo uniforme. Uma barra que passa da marca usa o limite rápido demais." >}}

Use os filtros de agentes e Workers para escolher quais limites mostrar. Você pode selecionar várias opções em cada menu. Por exemplo, selecione Claude Code e Codex e depois três Workers para ver esses dois agentes nessas máquinas. Selecione a primeira opção de um menu para limpar o filtro correspondente.

Clique em **Refresh Usage** ao lado do título da aba para atualizar os dados dos agentes e Workers selecionados.

A marca fina em uma barra mostra quanto você teria usado até agora em um ritmo uniforme. A linha abaixo da barra informa o resultado: **Lasts to reset** (dura até a redefinição) ou o tempo até você atingir o limite. O botão **Pace** define se o LeapMux conta cinco dias úteis ou todos os sete dias da semana.

O LeapMux mostra um limite somente quando o agente ou o provedor dele o informa. Um agente que você usa com uma chave de API não tem limite de plano.

O launcher também mostra a porcentagem na lista de agentes, para que você possa escolher outro agente antes de atingir um limite. Quando o agente selecionado está perto de um limite ou vai atingi-lo antes da redefinição, o launcher também mostra esse limite acima da caixa de mensagem. Por exemplo, `Claude Code 74% 5h · ~1h 9m` significa que 74% da janela de 5 horas foi usada e que, nesse ritmo, você atinge o limite em cerca de 1 hora e 9 minutos.

## Ver o que você usou {#see-what-you-used}

Escolha **Overview**. Inicialmente, esse modo mostra os últimos 30 dias. Mude o período com **Today**, **7d**, **30d** ou **Custom…** e alterne entre **Tokens** e **Est. cost**.

{{< screenshot src="usage-overview" alt="Aba Usage no modo Overview: os limites mais próximos, o total de tokens com uma lista de agentes e um gráfico com uma barra empilhada para cada dia" caption="Clique em um agente para ver apenas esse agente. Clique novamente no mesmo agente para ver todos os agentes." >}}

Em **Overview** e **Sessions**, você também pode selecionar várias contas, modelos ou pastas do projeto. **Refresh Usage** mantém os filtros. Se você incluir a atividade fora do LeapMux, os Workers selecionados leem primeiro os históricos locais aos quais você deu acesso. Em seguida, atualizam os totais.

O gráfico divide os tokens em cinco partes:

| Parte | O que conta |
| --- | --- |
| **Uncached input** | A entrada que o modelo leu pela primeira vez |
| **Cache read** | A entrada que o provedor tinha armazenado de uma solicitação anterior, a um preço menor |
| **Cache write** | A entrada que o provedor armazenou para uma solicitação posterior |
| **Output** | O texto das respostas |
| **Reasoning** | O raciocínio do modelo |

**Cache read** costuma ser a maior parte. Clique nesse nome abaixo do gráfico para ocultá-la e ver melhor as outras partes.

Abaixo do gráfico vêm **Cache hit rate** e mais quatro totais. A tabela **Breakdown** lista os mesmos tokens por modelo, máquina ou pasta de trabalho, e um calendário mostra as últimas oito semanas.

## Examinar uma conversa {#look-into-one-conversation}

Escolha **Sessions** e clique em uma sessão para ver os turnos dela. Cada turno informa o modelo, os tokens e o custo. Um subagente tem linhas próprias abaixo do turno que o iniciou, e o LeapMux não conta os tokens dele duas vezes.

No Antigravity CLI, **Breakdown** e o filtro de modelos agrupam todos os níveis de esforço de um mesmo modelo. Por exemplo, o uso de `gemini-4-neon-high` e de `gemini-4-neon-low` entra no total de `gemini-4-neon`. **Sessions** mostra o nível de esforço separadamente quando o agente o informa.

O Hermes armazena somente os totais de cada modelo de uma sessão. Por isso, uma sessão do Hermes mostra esses totais em vez dos turnos, e o LeapMux os contabiliza no dia da primeira solicitação.

Clique em **Jump** para ir até um turno no chat ou em **Open Child** para abrir a aba de um subagente.

{{< screenshot src="usage-sessions" alt="Aba Usage no modo Sessions com uma sessão expandida que lista quatro turnos com o modelo, os tokens, o custo e um botão Jump" caption="Live tab marca uma sessão com uma aba aberta. External marca uma sessão de fora do LeapMux ou de uma aba que você fechou." >}}

## Incluir sessões de fora do LeapMux {#include-sessions-from-outside-leapmux}

O LeapMux contabiliza o uso dos agentes que rodam nele. Ele também pode ler os arquivos de sessão dos mesmos agentes no seu próprio terminal, mas somente quando você permite.

Na primeira vez em que você abre a aba, ela pergunta **Include local CLI history?** (Incluir o histórico local da CLI?). Escolha uma resposta:

- **Enable All:** ler os arquivos de todos os agentes que o LeapMux encontrou.
- **Choose Agents…:** selecionar os agentes.
- **LeapMux Only:** não ler nenhum arquivo.

O LeapMux apenas lê esses arquivos. Para mudar a sua resposta, abra **Preferences → Usage**. Para ocultar as sessões externas por um momento, clique em **Scope: All Activity**.

## Entender o custo {#understand-the-cost}

O custo é uma estimativa a preços de API. **Ele não é a fatura da sua assinatura.** Para cada turno, o LeapMux usa o primeiro destes preços que existir:

1. O custo que o agente informa.
2. O seu próprio preço para o modelo.
3. A lista de preços do LeapMux. Ela informa o preço em vigor no dia do turno.

Um modelo sem preço mostra **Plan quota**. Para adicionar um preço, clique em **Set Price** ao lado do modelo na tabela **Breakdown**.

No Antigravity CLI, o preço que você define para `gemini-4-neon` vale para todos os níveis de esforço desse modelo. Se você definir um preço para `gemini-4-neon-high`, esse preço terá prioridade para essa variante.

Cada máquina baixa uma vez por dia a lista de preços mais recente de leapmux.dev. Para baixá-la agora, clique em **Set Price** e depois em **Check for New Prices**. Você pode [desativar o download](/docs/self-hosting/configuration-reference/#model-catalog-options). Nesse caso, a máquina usa os preços incluídos na versão do LeapMux instalada nela.

## Ocultar nomes e exportar os dados {#hide-names-and-export-the-data}

- **Redact PII** oculta os e-mails das contas, os nomes das organizações e os nomes das pastas. Ative essa opção antes de compartilhar a sua tela.
- **Export** salva a visualização como CSV ou JSON. O arquivo respeita os filtros e **Redact PII**.

Cada máquina mantém o próprio histórico de uso por 92 dias, e o Hub não o recebe. Você pode mudar o número de dias de cada máquina em **Preferences → Usage**. A página [Preferências](/docs/preferences/settings/) lista as outras opções.

## Usar a linha de comando {#use-the-command-line}

[`leapmux usage`](/docs/reference/commands/usage/) mostra os mesmos números. O período padrão são os últimos sete dias.

```sh
leapmux usage                     # totals, cache hit rate, and estimated cost
leapmux usage limits              # quota windows, balances, and active agents
leapmux usage prices opus         # the price and the context window of one model
leapmux usage sessions --json     # one entry for each session
```

## Se algo der errado {#if-something-goes-wrong}

- **Um cartão mostra “Stale” (desatualizado):** O número tem mais de 15 minutos. Clique em **Refresh Usage**. Cada Worker aguarda pelo menos um minuto entre solicitações manuais ao mesmo provedor. O provedor pode exigir uma espera mais longa.
- **Uma máquina está offline:** Verifique o estado da conexão no filtro de Workers. **Overview** inclui os totais salvos apenas quando o período e os filtros coincidem. Selecione os Workers online para excluir os totais salvos do cálculo.
- **A aba não abre:** Pelo menos uma máquina precisa estar online para abrir uma nova aba **Usage**.
