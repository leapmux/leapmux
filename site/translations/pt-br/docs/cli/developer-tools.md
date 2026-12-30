---
title: "Configurar as ferramentas de desenvolvedor"
description: "Instale o comando leapmux, o preenchimento automático e as Agent Skills em cada máquina, no aplicativo ou com leapmux setup, e repare ou remova tudo isso."
type: docs
weight: 2
source_blob: 71c3f7a05cdbe486f0cac1f7ef42de999b75a724
---

As ferramentas de desenvolvedor são o comando `leapmux`, para o seu próprio terminal, e as Agent Skills, para os seus agentes. Esta página mostra como instalar, reparar e remover essas ferramentas. O LeapMux as instala para a sua conta em uma máquina:

| Opção | O que instala | Onde |
| --- | --- | --- |
| **Terminal** | `leapmux`, `lmx` e o preenchimento automático para Bash, Zsh, Fish, PowerShell, Nushell e Elvish | `~/.local/bin`. No Windows: `%LOCALAPPDATA%\leapmux\data\bin` |
| **Coding agents** | As [Agent Skills](/docs/cli/agent-skills/) | `~/.agents/skills` e as pastas dos agentes que o LeapMux encontra, como `~/.claude/skills` |

No macOS e no Linux, o LeapMux instala os dois comandos como links simbólicos. O link `lmx` aponta para `leapmux` na mesma pasta. Quando o LeapMux Desktop e um Worker rodam com a mesma conta do sistema operacional, eles compartilham os dois links. Se ambos usam o mesmo build, iniciar qualquer um deles não muda a cópia de `leapmux` que o seu shell roda.

## Instalar no aplicativo {#install-them-in-the-app}

O LeapMux verifica cada máquina assim que ela se conecta. Por padrão, um banner aparece se pelo menos uma das duas opções estiver desativada ou se as ferramentas precisarem de reparo. Isso inclui casos em que faltam arquivos ou há arquivos desatualizados. O LeapMux ignora as máquinas offline e as que não consegue acessar.

Para ver a máquina afetada em **Preferences → Developer Tools**, escolha **Review…**. Quando o LeapMux Desktop oferece a opção **Set Up**, você pode ativar as ferramentas que faltam neste computador em uma única etapa. Você pode [desativar os lembretes de instalação](/docs/preferences/settings/#developer-tools) sem alterar as ferramentas.

1. Abra **Preferences → Developer Tools**. A lista mostra os seus Workers, que são as máquinas que rodam agentes para você. O LeapMux Desktop também mostra o computador que você usa.
2. Ative **Terminal**, **Coding agents** ou ambos para uma máquina. Se houver várias máquinas, **Turn On Terminal for All** e **Turn On Coding Agents for All** fazem isso em todas elas.
3. Abra uma nova janela de terminal nessa máquina e rode `leapmux --version`.

{{< screenshot src="preferences-devtools" alt="Página Developer Tools com uma linha para uma máquina Linux e uma linha para uma máquina Windows. Cada linha tem as opções Terminal e Coding agents, e a linha do Windows mostra 1 issue e o botão Fix (1)." caption="Cada máquina tem uma linha. O botão Fix aparece quando uma opção está ativada e algo precisa de reparo." >}}

- **Reparar:** **Fix** repara uma opção, e **Fix All** repara tudo. Um número no botão informa quantos arquivos o LeapMux substitui. Antes disso, ele salva uma cópia de cada um, e **Changes** lista as cópias.
- **Atualizar:** Ao iniciar, o LeapMux Desktop e cada Worker atualizam as próprias ferramentas. Quando **Coding agents** está ativada, eles atualizam as skills que o LeapMux gerencia e preservam as cópias que você editou. Se você instalar outro agente mais tarde, clique em **Fix** para adicionar as skills à pasta desse agente.
- **Remover:** Desative uma opção. O LeapMux remove os próprios arquivos e mantém os que você alterou.
- **Inicialização do shell:** O LeapMux adiciona uma linha ao arquivo de inicialização do seu shell. Para vê-la, abra a linha de uma máquina e escolha **Show Startup Line**. Se você excluir a linha de inicialização, o LeapMux a adicionará novamente somente quando você escolher **Add It Back**. No caso do Fish, o LeapMux adiciona arquivos em vez de uma linha.

## Instalar a partir de um shell {#install-them-from-a-shell}

`leapmux setup` faz o mesmo no computador em que você roda o comando. Ele mostra o plano e pede a sua confirmação antes de alterar algo:

```sh
leapmux setup
```

- Adicione `terminal` ou `agents` para configurar apenas um deles e `--off` para removê-los.
- `--dry-run` apenas mostra o plano, e `--yes` dispensa a pergunta.
- `--force` também substitui os arquivos que você alterou. Antes disso, ele salva cópias.
- `leapmux setup status` mostra o que está ativado e o que precisa de reparo.

Para configurar outros Workers, use as opções no aplicativo. `leapmux setup --worker name:build-box` faz isso em um shell, mas precisa de um login separado com `--scope "worker:setup"`. Esse login substitui o seu login normal; por isso, faça login novamente sem `--scope` depois.

A [referência de comandos](/docs/reference/commands/devtools/) lista todas as opções. Para carregar você mesmo o preenchimento automático, use o script que `leapmux completion <shell>` exibe.

## Se algo der errado {#if-something-goes-wrong}

- **No Windows, a opção Terminal informa que há outro programa `leapmux`:** O LeapMux não substitui um programa que ele não instalou. Mova esse programa para outro lugar e ative a opção novamente.
- **O seu shell não encontra o `leapmux`:** Abra uma nova janela de terminal. Se ele ainda não encontrar o comando, rode `leapmux setup status` em uma aba de terminal no LeapMux.

## Páginas relacionadas {#related}

- [Usar a linha de comando](/docs/cli/cli-guide/): faça login e rode os primeiros comandos.
- [Agent Skills](/docs/cli/agent-skills/): o que os seus agentes podem fazer com as skills.
