---
title: "Agent Skills"
description: "Ensine seus agentes a dividir uma tarefa, pedir uma segunda opinião, passar o trabalho adiante e publicar artefatos no LeapMux. Instale e atualize as skills."
type: docs
weight: 7
source_blob: 195991add38c860587b5760e23da58549c382308
---

Com as Agent Skills, um agente pode fazer no LeapMux o que você faz manualmente: iniciar outros agentes, aguardar por eles, responder às perguntas deles e combinar o trabalho de todos. Uma skill é um arquivo de texto com instruções que um agente de programação lê quando precisa delas. O LeapMux inclui oito skills.

## O que você pode pedir {#what-you-can-ask-for}

Primeiro, siga as etapas de [Instalar as skills](#install-the-skills). Depois, envie mensagens como estas a um agente no LeapMux:

| Quero | Diga isto | O que acontece |
| --- | --- | --- |
| Concluir uma tarefa grande mais rápido | `/leapmux-delegate Add a rate limit to the login: one agent for src/, one for docs/` | Cada agente recebe uma worktree própria e é aberto como uma aba filha. Seu agente revisa e testa o resultado combinado. |
| Obter uma segunda opinião | `/leapmux-review --role Reviewer Review the change on this branch against main` | Um ou mais agentes de uma [função](/docs/workspace/shared-memory/#give-an-agent-a-role) ou de diferentes fornecedores de modelos leem a alteração (passe `--role <role>`, `--reviewers 2` ou `--provider`). Seu agente reúne os problemas relatados e verifica cada um deles. |
| Decidir uma questão difícil | `/leapmux-council --role Architect Why does this test fail only on Linux?` | Dois ou mais agentes (os provedores que você indicar, todos os agentes prontos de uma função até o limite de `--members <n>` ou candidatos distintos) analisam a questão ao mesmo tempo. Seu agente compara as respostas deles com o código. |
| Continuar com outro agente | `/leapmux-handoff --provider codex Finish the tests` | Um novo agente é aberto com um resumo do trabalho, e o seu agente para de trabalhar. |
| Guardar um plano, um relatório ou um protótipo de tela | `/leapmux-artifacts Write a migration plan` | O resultado é aberto como um [artefato](/docs/workspace/artifacts/) com versões. |
| Rodar tarefas em horários programados ou quando uma verificação falhar | `/leapmux-automations Fix CI when main breaks` | Seu agente escreve uma automação em YAML, testa o comando de verificação dela e a salva no Worker. |
| Aprender ou corrigir algo no LeapMux | `/leapmux-help Why is my machine offline?` | Seu agente lê esta documentação e faz verificações que não alteram nada. |

Quando vários agentes trabalham juntos, cada um pode mostrar um [status ao lado do título da própria aba](/docs/cli/inside-a-tab/#tell-the-user-what-happens) para indicar o que está fazendo. As skills incluídas no LeapMux removem essas atualizações temporárias no fim de cada turno. O contador na aba do agente que coordena o trabalho se refere apenas à etapa atual. Por exemplo, `2/3 reviews` significa que dois dos três revisores já enviaram os relatórios. O agente que coordena o trabalho ainda precisa verificar os problemas relatados.

A oitava skill, `leapmux`, explica o comando `leapmux`. As outras a usam, e um agente também a lê quando você pede outra coisa, como “Abra um terminal e inicie o servidor de desenvolvimento”.

- Se o seu agente não reconhecer uma mensagem que começa com `/`, use palavras comuns: “Use a skill leapmux-delegate para dividir esta tarefa.”
- Os agentes que uma skill inicia seguem os seus [padrões de inicialização](/docs/agents/permissions/#launch-defaults) para **Agents that an agent opens** (permissões **Smart** por padrão), a menos que uma função escolhida ou uma opção explícita os defina.
- Quando você não informa `--provider` nem `--role`, `/leapmux-review` e `/leapmux-council` verificam o texto **When to use it** das suas funções antes de recorrer a candidatos distintos.
- As skills usam o comando `leapmux`. Elas não funcionam no `.AppImage` do LeapMux Desktop, que não contém esse comando.

As páginas [Rodar agentes em paralelo](/docs/guides/parallel-agents/) e [Obter uma segunda opinião](/docs/guides/second-opinion-review/) mostram exemplos completos.

## Mostrar marcos nas suas próprias skills {#show-milestones-in-your-own-skills}

Informe ao agente os marcos da tarefa. O [guia de status da aba](/skills/leapmux/references/tab-status.md) explica como indicar cada marco, inclusive quando uma skill chama outra ou aguarda aprovação. A CLI inclui o guia mesmo que você nunca tenha instalado as skills.

Você pode incluir esta regra nas instruções para o agente, por exemplo, no arquivo `AGENTS.md`.

> Quando um roteiro ou uma tarefa especificar os marcos a mostrar na aba e a variável `LEAPMUX_CONTROL_SOCK` estiver definida e não estiver vazia, rode `leapmux guide tab-status` e siga as regras para os marcos. Apenas o agente que executa a tarefa na própria aba informa o progresso.

Em seguida, indique os marcos ao agente em uma skill ou na descrição de uma tarefa. Neste exemplo, a tarefa é publicar uma versão.

> Ao informar o progresso, identifique-se como `release`. Mostre `Preparing` com 0%. Mostre `Verifying` e calcule a porcentagem entre 20% e 80% com base no número de verificações concluídas. Ao iniciar a publicação, mostre `Publishing` com 80%. Mostre `Released` com 100% apenas depois que a publicação for concluída com sucesso.

O agente roda os comandos de status. O resultado final fica visível na aba até que alguém substitua ou remova a entrada, a aba seja fechada ou o Worker da aba pare.

## Instalar as skills {#install-the-skills}

Ative a opção **Coding agents** em **Preferences → Developer Tools** para cada máquina que roda agentes. A página [Configurar as ferramentas de desenvolvedor](/docs/cli/developer-tools/) mostra o passo a passo e explica como reparar ou remover as skills. Depois, inicie um novo agente, porque um agente que já está em execução nem sempre lê as novas skills.

{{< screenshot src="preferences-agent-skills" alt="Página Developer Tools em Preferences, com as opções Terminal e Coding agents para uma máquina" caption="A opção Coding agents instala todas as skills nesta máquina." >}}

### Instalar apenas algumas delas {#install-only-some-of-them}

`leapmux skill install` oferece mais controle:

```sh
# Duas skills, para todos os seus projetos
leapmux skill install leapmux-review leapmux

# Todas as skills, somente para o repositório da pasta atual
leapmux skill install --all --scope project

# Todas as skills em outra máquina, com atualizações
leapmux skill install --all --worker name:build-box --auto-sync
```

Ao iniciar, o LeapMux atualiza as cópias da sua pasta pessoal quando a opção **Coding agents** está ativada para a máquina ou quando você as instalou com `--worker` e `--auto-sync`. Em todos os outros casos, e sempre no caso de um repositório, rode o comando novamente depois de atualizar o LeapMux. `leapmux skill status` mostra quais cópias estão desatualizadas.

### Onde ficam as skills {#where-the-skills-go}

| `--target` | Pasta | Usada sem `--target` |
| --- | --- | --- |
| `agents` | `~/.agents/skills` | Sempre |
| `claude` | `~/.claude/skills` ou `skills` em `CLAUDE_CONFIG_DIR` | Se `~/.claude` existir |
| `codex` | `~/.codex/skills` | Se a pasta existir |
| `antigravity` | `~/.gemini/config/skills` | Se a pasta existir |
| `hermes` | `~/.hermes/skills` ou `skills` em `HERMES_HOME` | Se a pasta existir |
| `dir:<path>` | Uma pasta à sua escolha, no seu próprio computador | Nunca |

Com `--scope project`, as pastas ficam no repositório, como `.agents/skills` e `.claude/skills`. Faça commit delas para compartilhar as skills com a sua equipe.

### Instalar sem o LeapMux {#install-without-leapmux}

`npx skills add leapmux/leapmux` instala as skills do repositório no GitHub. Elas são a versão mais recente disponível nele e podem descrever recursos que o seu LeapMux não tem.

## Alterar uma skill {#change-a-skill}

Você pode editar os arquivos instalados. O LeapMux não substitui um arquivo que você alterou, portanto também não o atualiza.

- Para comparar a sua cópia com o original, rode `leapmux skill diff leapmux-review`. No aplicativo, abra a linha da máquina em **Developer Tools** e escolha **View Diff**.
- Para voltar ao original, escolha **Reset to Bundled** no aplicativo ou rode `leapmux skill install leapmux-review --force`. O aplicativo salva antes um backup da sua cópia.
- Para remover uma skill, rode `leapmux skill uninstall leapmux-review`. Adicione `--dry-run` para ver antes o que o comando remove.

## Ler uma skill {#read-a-skill}

`leapmux skill show leapmux-review` exibe uma skill em um shell. `leapmux guide` exibe a skill `leapmux` ou uma seção dela. Você também pode ler todas as skills aqui:

| Skill | Outras páginas da skill |
| --- | --- |
| [`leapmux`](/skills/leapmux/SKILL.md) | [Escolha de agentes](/skills/leapmux/references/choose-agents.md), [status da aba](/skills/leapmux/references/tab-status.md), [supervisão de agentes](/skills/leapmux/references/supervise-agents.md), [Worktrees](/skills/leapmux/references/worktree-coordination.md), [verificações do trabalho combinado](/skills/leapmux/references/integration-verification.md), [comandos remotos](/skills/leapmux/references/remote-execution.md), [comandos de navegador](/skills/leapmux/references/browser.md), [memória compartilhada](/skills/leapmux/references/memory.md), [detalhes dos comandos](/skills/leapmux/references/command-details.md) |
| [`leapmux-artifacts`](/skills/leapmux-artifacts/SKILL.md) | [Formatos e limites](/skills/leapmux-artifacts/references/artifact-authoring.md) |
| [`leapmux-automations`](/skills/leapmux-automations/SKILL.md) | [Comandos de verificação e arquivos completos](/skills/leapmux-automations/references/checks.md) |
| [`leapmux-delegate`](/skills/leapmux-delegate/SKILL.md) | |
| [`leapmux-review`](/skills/leapmux-review/SKILL.md) | [Esquemas para uma revisão](/skills/leapmux-review/references/review-schemas.md) |
| [`leapmux-council`](/skills/leapmux-council/SKILL.md) | [Questionamento cruzado](/skills/leapmux-council/references/cross-examination.md) |
| [`leapmux-handoff`](/skills/leapmux-handoff/SKILL.md) | |
| [`leapmux-help`](/skills/leapmux-help/SKILL.md) | |

## Fornecer esta documentação a um agente {#give-an-agent-these-docs}

Um agente sem as skills pode ler a documentação em Markdown. O arquivo [llms.txt](/llms.txt) lista todas as páginas e todas as skills.

## Páginas relacionadas {#related}

- [Usar a linha de comando](/docs/cli/cli-guide/): o comando que as skills usam.
- [Comandos dentro de uma aba](/docs/cli/inside-a-tab/): o que um agente em uma aba pode e não pode fazer.
- [Comandos para skills](/docs/reference/commands/devtools/): todas as opções de `leapmux skill`.
