---
title: "Comandos dentro de uma aba"
description: "O que uma aba no LeapMux dá a um agente ou script: o comando leapmux, um login e uma pasta para arquivos temporários. Veja o que ela não pode fazer."
type: docs
weight: 5
source_blob: 7bea4ba49a2ef9b5cec2aeef4dbc30c0a80d141b
---

Um agente ou um script que roda em uma aba no LeapMux pode usar o comando `leapmux` sem nenhuma preparação. Esta página explica o que uma aba fornece a um comando, o que ela recusa e como um script informa você sobre o próprio trabalho.

## O que uma aba fornece a um comando {#what-a-tab-gives-to-a-command}

- **O comando:** `leapmux` e `lmx` estão no `PATH`, na versão que corresponde à máquina. Somente o `.AppImage` do LeapMux Desktop não os contém.
- **Um login:** O Worker tem uma única credencial da sua conta para todas as abas dele. Ela dá acesso a todos os seus workspaces e máquinas, e não apenas a esta aba. A credencial deixa de valer quando o último agente ou terminal no Worker é fechado.
- **Padrões:** `self` é a própria aba. Um novo agente ou terminal é aberto ao lado dela, na mesma máquina e na mesma pasta.
- **Uma pasta para arquivos temporários:** [`LEAPMUX_DIR`](#keep-scratch-files-in-leapmux_dir) contém o caminho dela.

Para ver em nome de qual aba um comando age, rode:

```sh
leapmux whoami
```

O LeapMux passa essas informações em variáveis de ambiente, como `LEAPMUX_CONTROL_TAB_ID`. A página [Referência da CLI](/docs/reference/cli-reference/#variables-in-a-tab) lista essas variáveis. Não as defina por conta própria.

Um [terminal Quake](/docs/workspace/terminals/#quake-terminal) pertence a uma pasta, e não a uma aba. Nele, `self` significa o terminal ou a máquina. Um comando para uma aba ou um agente precisa de um destino.

## O que uma aba não pode fazer {#what-a-tab-cannot-do}

A credencial das abas permite menos do que o seu próprio login:

- **Administração:** `leapmux admin` não roda em uma aba.
- **Workspaces:** Uma aba não pode criar, renomear, arquivar nem excluir um workspace comum. Criar, editar ou excluir uma [automação](/docs/automations/) cria, renomeia ou exclui o workspace próprio dela por meio do Worker.
- **A sua conta:** `leapmux settings`, `leapmux auth`, `leapmux worker rename`, `leapmux worker deregister`, `leapmux worker key` e `leapmux worker email-instructions` não usam a credencial das abas. Eles funcionam onde o LeapMux roda no modo Solo. Em outra máquina, precisam de um `leapmux auth login` nela. Depois disso, os agentes dessa máquina também podem usar esse login.
- **Outro Hub:** `leapmux browser` e cada comando que publica um artefato recusam `--hub`, porque agem em nome desta aba. São eles: `leapmux artifact publish`, `leapmux artifact revise`, `leapmux artifact group publish`, `leapmux artifact group revise` com arquivos ou um manifesto e `leapmux artifact group create`. Outros comandos com `--hub` usam o seu próprio login.
- **Máquinas SSH:** Somente `leapmux ssh list` e `leapmux ssh get` funcionam. Um comando com `--ssh` pode usar as máquinas que já estão conectadas.
- **As próprias permissões:** Um agente não pode responder às próprias perguntas nem às próprias solicitações de aprovação. Ele pode alterar o próprio modelo e o próprio nível de esforço, mas não as próprias permissões. Também não pode enviar a si mesmo um comando de barra (slash command), exceto `/clear` e `/compact`. Um terminal, um agente ou uma automação que ele abriu ou alterou também não pode fazer nada disso por ele. Mas um agente pode fazer tudo isso por outro agente que não o tenha aberto.
- **As regras da memória compartilhada:** Um agente pode ler a [memória compartilhada](/docs/workspace/shared-memory/) e alterar entradas, funções, instruções, configurações da memória e padrões de inicialização. Alterações de alto impacto em entradas e toda alteração em funções, instruções, configurações da memória ou padrões de inicialização são aplicadas imediatamente e geram um cartão de revisão em [Abas que precisam de você](/docs/workspace/attention/), mesmo enquanto a memória compartilhada está desativada. Um agente não pode descartar nem adiar um cartão de revisão, responder a perguntas sobre alteração de repositório remoto ou correspondência em arquivo, vincular repositórios nem importar anotações.
- **A própria aba:** Uma aba fecha ou reinicia a si mesma somente com `--allow-self`.

A página [Modelo de confiança](/docs/security/trust-model/) explica o que essa credencial pode acessar.

## Manter os arquivos temporários em LEAPMUX_DIR {#keep-scratch-files-in-leapmux_dir}

Em cada agente e terminal, a variável `LEAPMUX_DIR` contém o caminho da pasta `.leapmux` na raiz do repositório. Fora de um repositório, a pasta fica na pasta de trabalho. Cada worktree tem uma pasta própria.

Grave um arquivo na subpasta `tmp` e passe o caminho a um comando:

```sh
mkdir -p "${LEAPMUX_DIR:?}/tmp"
cat > "$LEAPMUX_DIR/tmp/brief.md" <<'TEXT'
Read the code in src/auth, and list each risk that you find.
TEXT
leapmux agent open --provider claude --file "$LEAPMUX_DIR/tmp/brief.md"
```

- **Escreva `${LEAPMUX_DIR:?}` com `:?`:** Assim, o comando para quando a variável está vazia. Sem essa verificação, `"$LEAPMUX_DIR/tmp"` se torna `/tmp`, que todos os programas da máquina compartilham.
- **Informe a outro agente o caminho completo, e não a variável:** Um agente em outra worktree tem outro `LEAPMUX_DIR`. O argumento de `--file` é seguro, porque o seu próprio shell lê o arquivo.
- **Fora do LeapMux:** Defina você mesmo a variável na pasta do repositório:

  ```sh
  export LEAPMUX_DIR="$(git rev-parse --show-toplevel)/.leapmux"
  ```

O próprio LeapMux usa estas pastas:

| Pasta | O que contém | Ignorada pelo Git |
| --- | --- | --- |
| `plans` | Uma cópia de cada plano de um agente | Sim |
| `uploads` | Anexos que o LeapMux salva para um agente | Sim |
| `ledgers` | Anotações que os agentes mantêm durante uma tarefa longa | Sim |
| `tmp` | Arquivos temporários | Sim |
| `conf` | Configurações de equipe com commit no Git, como `roles.yaml` para [funções de repositório](/docs/workspace/shared-memory/#share-roles-in-a-repository) | Não |

O LeapMux adiciona as quatro primeiras a `.git/info/exclude`, uma lista de arquivos ignorados que existe apenas na sua cópia do repositório. O seu `.gitignore` não é alterado.

## Abrir abas filhas {#open-child-tabs}

Uma aba filha aparece abaixo da aba pai na barra lateral e é fechada com ela. Um agente que inicia agentes auxiliares usa esse recurso para que você veja quais abas pertencem ao mesmo grupo:

```sh
leapmux agent open --provider codex --child --no-focus --message "Review the last commit"
```

- Sem `--child`, uma nova aba não tem aba pai. Isso também vale para uma aba que um agente abre.
- `--parent <tab>` seleciona outra aba pai. Essa opção também funciona em um shell fora do LeapMux. Somente um agente ou um terminal pode ser uma aba pai.
- Uma aba que você abre com `--child` ou `--parent` começa com `--attention delegated`, o que mantém os alertas dela fora das notificações do usuário enquanto a aba pai a supervisiona. Passe `--attention normal` para notificar o usuário diretamente ou `--attention muted` para silenciar todas as notificações da aba.
- `leapmux tab set-parent <tab> <parent>` move uma aba aberta para baixo de outra, e `leapmux tab set-parent <tab> --top-level` a retira de lá e faz uma aba delegada voltar para `normal`. As duas abas devem estar no mesmo workspace.
- `leapmux tab set-attention <tab> <normal|delegated|muted>` muda o modo de notificação de uma aba aberta.

Uma aba filha pode usar outra pasta, outra worktree ou outra máquina.

## Informar o usuário sobre o que acontece {#tell-the-user-what-happens}

Use um valor diferente de `--key` para cada script. A aba mostra a entrada mais recente. Ao definir um novo status com a mesma chave, você substitui a entrada inteira. Se você remover essa entrada e ainda houver outras, a aba mostrará a mais recente delas.

Neste exemplo, o script informa o progresso, mostra uma falha e remove a própria entrada.

```sh
leapmux tab status set self "Running tests" --key tests --progress 40
leapmux tab status set self "Tests failed" --key tests --tone error
leapmux tab status clear self --key tests
```

Os tons são `neutral`, `success`, `warning` e `error`. Omitir `--progress` remove a porcentagem da entrada. A entrada permanece até que você a substitua ou remova, a aba seja fechada ou o Worker da aba pare.

Para [mostrar marcos nas suas próprias skills](/docs/cli/agent-skills/#show-milestones-in-your-own-skills), forneça ao agente o guia incluído na CLI com `leapmux guide tab-status`.

Envie uma notificação para cada janela aberta do LeapMux. Quando a janela está oculta, você também recebe uma notificação na área de trabalho, se tiver ativado **Desktop notifications**:

```sh
npm test; leapmux notify "Tests are done" --body "Exit code $?"
```

Quando o LeapMux identifica a aba de agente ou de terminal que enviou a notificação, clique no botão da notificação para abrir essa aba. Para abrir outro destino, use `--tab <tab>` ou `--workspace <workspace>`.

Traga uma aba para a frente em cada janela aberta com `leapmux tab reveal <tab>`.

Para entregar ao usuário um relatório ou um arquivo, publique um [artefato](/docs/workspace/artifacts/).

## Se algo der errado {#if-something-goes-wrong}

- **O shell não encontra o `leapmux`:** A máquina roda o `.AppImage`, ou o perfil do seu shell substituiu o `PATH`. No segundo caso, rode `"$LEAPMUX_CONTROL_CLI"`, que contém o caminho completo do comando.
- **Outro `leapmux` roda primeiro:** Isso não é um problema. Quando o seu perfil coloca outra versão antes no `PATH`, esse programa repassa o comando para a versão da aba. Defina `LEAPMUX_NO_CONTROL_HANDOFF=1` para impedir isso.
- **“no Hub selected”:** O comando precisa do [seu próprio login](#what-a-tab-cannot-do).
- **“not allowed for delegation tokens”:** A credencial das abas não permite esse comando. Rode-o em um shell fora do LeapMux ou no aplicativo.

## Páginas relacionadas {#related}

- [Aguardar agentes, terminais e eventos](/docs/cli/waits-and-events/): faça com que um script ou um agente aguarde outros agentes.
- [Permitir que um agente use o navegador](/docs/cli/agent-browser/): abra e verifique uma página a partir de uma aba.
- [Abrir uma aba](/docs/workspace/open-a-tab/#open-a-child-tab): abas pai e abas filhas no aplicativo.
