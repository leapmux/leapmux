---
title: "Referência da CLI"
description: "Consulte o que vale para todos os comandos do leapmux: nomes curtos, opções globais, códigos de saída, seleção do Hub, variáveis de ambiente e arquivos."
type: docs
weight: 1
source_blob: eb06dcf7f41f56d0bc77cb9f7e49a2f67bee67e5
---

Esta página reúne as informações que valem para todos os comandos do `leapmux`. Para conhecer os argumentos e as opções de um comando, use a [Referência de comandos](/docs/reference/commands/). Para aprender a usar o comando, comece pela página [Usar a linha de comando](/docs/cli/cli-guide/).

## Grupos de comandos de nível superior e opções globais {#top-level-command-groups-and-global-flags}

`leapmux --help` mostra os mesmos grupos:

| Grupo | Comandos | Referência |
|---|---|---|
| Daily Work | `tree`, `digest`, `search`, `show`, `workspace`, `section`, `tab`, `agent`, `artifact`, `terminal`, `browser`, `computer`, `events`, `notify`, `notification`, `usage`, `memory`, `role`, `automation` | [Workspaces e abas](/docs/reference/commands/workspaces-and-tabs/), [pesquisa](/docs/reference/commands/search/), [agentes](/docs/reference/commands/agents/), [artefatos](/docs/reference/commands/artifacts/), [terminais](/docs/reference/commands/terminals/), [navegador](/docs/reference/commands/browser/), [Computer](/docs/reference/commands/computer/), [eventos](/docs/reference/commands/workers-and-events/), [uso](/docs/reference/commands/usage/), [memória compartilhada e funções](/docs/reference/commands/memory/), [Automações](/docs/reference/commands/automations/) |
| Files & Git | `file`, `git`, `worktree` | [Git e arquivos](/docs/reference/commands/git-and-files/) |
| Layout & Windows | `tile`, `window`, `layout` | [Layout e janelas](/docs/reference/commands/layout-and-windows/) |
| Fleet & Auth | `whoami`, `doctor`, `auth`, `context`, `settings`, `worker`, `ssh`, `tunnel`, `setup` | [Autenticação e sessão](/docs/reference/commands/auth-and-session/), [Workers](/docs/reference/commands/workers-and-events/), [ferramentas de desenvolvedor](/docs/reference/commands/devtools/) |
| Admin & Recovery | `admin`, `rpc`, `recover` | [Administração](/docs/reference/commands/admin/), [rpc](/docs/reference/commands/auth-and-session/), [recover](/docs/reference/commands/recover/) |
| Meta | `guide`, `skill`, `version`, `commands`, `completion`, `help` | [Ferramentas de desenvolvedor](/docs/reference/commands/devtools/) |
| Local Daemon | `daemon`, `up`, `down` | [Daemon](/docs/reference/commands/daemon/) |

`up` é a forma curta de `daemon solo start`, e `down` é a forma curta de `daemon solo stop`. `rpc` chama um procedimento, do Hub ou de um Worker, que não tem um comando próprio. Ele não faz nenhuma das [verificações de segurança](/docs/cli/cli-guide/#what-a-command-refuses) dos outros comandos.

Um programa pode ler as mesmas informações: `leapmux commands [prefix] --json` exibe cada comando com os respectivos argumentos, opções e exemplos. `--compact` omite as descrições, os exemplos e as opções que não são obrigatórias. `leapmux guide` exibe um guia para agentes de programação.

### Opções globais {#global-flags}

| Opção | Padrão | O que faz |
|---|---|---|
| `--hub <url>` | Consulte [Ordem de resolução do Hub](#hub-resolution-order) | Usa este Hub |
| `--ssh <target>` | Nenhum | Usa esta máquina [por SSH](/docs/cli/remote-commands/): um host salvo, um host de `~/.ssh/config`, `user@host[:port]` ou `ssh://…` |
| `--via-worker <worker>` | Escolhido pelo comando | Seleciona o Worker que roda o `ssh` |
| `--json` | Desativada | Exibe uma linha de JSON para cada resultado |
| `--format <format>` | `text` | `text`, `json`, `ndjson` ou `tsv` |
| `-q`, `--quiet` | Desativada | Exibe somente os IDs, um por linha |
| `--fields <names>` | Todos | Exibe somente estas colunas ou estes campos, separados por vírgulas |
| `--no-header` | Desativada | Omite a linha de cabeçalho de uma tabela |
| `-w`, `--wide` | Desativada | Exibe os IDs completos e os valores longos |
| `--color <when>` | `auto` | `auto`, `always` ou `never` |
| `-v`, `--version` | | Exibe a versão do programa. Somente o próprio `leapmux` aceita esta opção. |

Não combine `--quiet` com `--json` ou `--format`. Alguns poucos comandos recusam parte dessas opções. A [Referência de comandos](/docs/reference/commands/) indica quais são.

`leapmux version` também exibe a versão do Hub e a do Worker.

### Nomes curtos {#short-names}

Estes nomes não mudam; portanto, um script pode usá-los. Um nome que você mesmo abrevia, como `works` para `workspace`, pode corresponder a dois comandos em uma versão posterior.

| Nome curto | Comando |
|---|---|
| `lmx` | `leapmux` |
| `ag`, `term`, `br`, `cu` | `agent`, `terminal`, `browser`, `computer` |
| `ws`, `wt`, `wk`, `win` | `workspace`, `worktree`, `worker`, `window` |
| `ev`, `notif`, `tun`, `ctx` | `events`, `notification`, `tunnel`, `context` |
| `pref`, `prefs`, `skills` | `settings`, `settings`, `skill` |
| `overview`, `ps` | `tree` |
| `ls`, `mv`, `cat` | `list`, `move`, `read` |
| `rm` | `close`, `delete` ou `remove`, conforme o que o grupo tiver |
| `new` | `create` |
| `agent req`, `agent msg`, `agent q` | `agent requests`, `agent messages`, `agent queue` |
| `file grep`, `file find` | `file search`, `file glob` |
| `tunnel fwd`, `tunnel nc` | `tunnel forward`, `tunnel connect` |

### Durações {#durations}

Uma opção como `--timeout` aceita `ms`, `s`, `m` e `h`, por exemplo, `90s` ou `1h30m`. Os comandos `daemon` e os arquivos de configuração também aceitam `d` e `w`, e neles um número sem unidade significa segundos.

## Códigos de saída {#exit-codes}

Todos os comandos usam estes códigos de saída. Com `--json`, um comando que falha exibe `{"error": …}` na saída padrão, com os campos `code`, `message`, `hints` e `retryable`.

| Código de saída | `code` no erro | Significado | O que fazer |
|---|---|---|---|
| 0 | | Sucesso | Continue. |
| 1 | `invalid_argument`, `conflict`, `internal`, `version_mismatch` | O Hub, o Worker ou uma verificação recusou a solicitação, ou algo falhou em um deles. | Leia a mensagem. No caso de `conflict`, verifique o estado atual. Um `--request-id` com uma mensagem diferente também gera `conflict`. |
| 2 | `usage` | A linha de comando está incorreta, ou falta uma escolha obrigatória. O LeapMux não enviou nada. | Corrija o comando. |
| 3 | `not_logged_in`, `permission_denied` | Não há um login válido, ou falta uma permissão | Faça login novamente ou use um token com mais permissões. |
| 4 | `not_found`, `ambiguous_target` | Nenhum objeto corresponde, ou mais de um corresponde. | Use o ID. |
| 5 | `self_target_refused`, `tab_busy_refused` | O comando fecharia a própria aba ou interromperia um trabalho em andamento. | Aguarde ou passe a opção que a mensagem mostra. |
| 5 | `agent_waiting` | O agente aguarda uma resposta; por isso, sua mensagem não foi enviada. | Rode `leapmux agent requests`. |
| 5 | `browser_refused` | O Worker recusou um comando `browser`. | Leia o motivo na mensagem. |
| 5 | `computer_refused` | O Worker recusou um comando `computer`. | Leia o motivo na mensagem. |
| 5 | `conflict` | `git branch delete` ou `worktree remove`: a exclusão causaria a perda de commits ou de alterações sem commit. | Mantenha o trabalho ou verifique-o e passe `--force`. |
| 5 | `conflict` | `file put` ou `file get`: o destino já existe. `worker exec`: o arquivo de status já existe. `worktree preview` ou `verify`: um checkout mudou, ou falta `--allow-transfer`. `worktree overlap --fail-on conflict`: não foi possível testar todos os merges. `worktree forget`: a execução ainda pode estar ativa. | Escolha outro arquivo ou tome a decisão que a mensagem pede. |
| 6 | `timeout`, `not_found`, `conflict` ou nenhum erro | Uma espera terminou antes que a condição fosse atendida. Com `not_found`, a aba foi fechada, ou alguém removeu a mensagem. Com `conflict`, nenhuma resposta correspondeu ao esquema. | Verifique o agente ou o terminal. |
| 7 | `worker_offline`, `unavailable` | O Hub ou o Worker não está disponível no momento. `retryable` é `true`. | Tente novamente mais tarde. |
| 7 | | `worktree overlap`, `verify` ou `cancel`: o resultado não abrange todos os checkouts ou todas as máquinas. | Verifique a cobertura no resultado. |
| 8 | | Somente `daemon <mode> status`: o serviço está parado. | |
| 130 | | Você pressionou `Ctrl+C`. Nesse caso, `leapmux events` termina com 0. | |

Dois comandos retornam outros códigos:

- `worker exec` termina com o código do programa que rodou. Com `--json`, ele termina com 1 quando o programa falha.
- `daemon <mode> status` termina com 0 quando o serviço está em execução, mesmo quando um Worker não tem conexão com o Hub no momento. Ele termina com 1 quando o serviço falhou ou não responde.

Um comando `browser` também termina com 7 enquanto o Worker baixa o navegador e quando o Worker não tem nenhum navegador que funcione.

## Ordem de resolução do Hub {#hub-resolution-order}

Um comando usa a primeira destas origens que existir:

| Ordem | Origem | Observações |
|---|---|---|
| 1 | `--hub <url>` | Também em uma aba. `browser`, `computer`, `artifact publish`, `artifact revise`, `artifact group publish`, `artifact group revise` com arquivos ou um manifesto e `artifact group create` recusam essa opção em uma aba, e `admin` não roda em uma aba. |
| 2 | A aba | `LEAPMUX_CONTROL_SOCK` conecta um comando em uma aba ao Worker dela. |
| 3 | `LEAPMUX_HUB` | |
| 4 | O Hub salvo | Você o salva com `leapmux context use --hub <url>` ou `leapmux auth use <url>`. |
| 5 | O único login | Usado quando este computador tem exatamente um login salvo. |
| 6 | O LeapMux neste computador | Usado somente quando nenhum login está salvo. O comando procura um `solo` em execução, depois um `dev` e, por fim, um `hub`. |

A última origem fica desativada quando `LEAPMUX_CONTROL_CONFIG_DIR` ou `LEAPMUX_CONTROL_STATE_DIR` está definida.

Se nenhuma origem existir, o comando falha com “no Hub selected” (nenhum Hub selecionado). Nesse caso, com `--ssh`, muitos comandos [funcionam sem um Hub](/docs/cli/remote-commands/#without-a-hub).

## Ordem de resolução do Worker {#worker-resolution-order}

Um comando que roda em um único Worker usa a primeira destas origens:

1. O argumento `<worker>`, `--worker` ou `--ssh`
2. `LEAPMUX_SSH`
3. O Worker da aba
4. A máquina que você salvou com `leapmux context use --ssh <host>` ou `leapmux context use --worker <worker>`
5. O seu único Worker online

`file put` e `file get` sempre precisam de `--worker` ou `--ssh`. Em `leapmux agent open --role <role>`, se for uma função da conta em que todos os agentes permitirem apenas um Worker exato e nem `--worker` nem `--ssh` forem informados, o comando usa esse Worker (funções de repositório não alteram o Worker selecionado). Sem `--worker` nem `--ssh`, `agent search`, `usage` e os [comandos de busca de artefatos ou grupos](/docs/workspace/artifacts/#read-from-another-worker) pesquisam em todos os seus Workers online.

## Serviços locais {#local-services}

`leapmux daemon <mode>` controla o LeapMux neste computador. O modo é `solo`, `hub`, `worker` ou `dev`. A página [Modos de execução](/docs/self-hosting/run-modes/) os compara, e a página [Rodar como serviço](/docs/self-hosting/services/) explica as etapas. Os [comandos daemon](/docs/reference/commands/daemon/) e os [comandos recover](/docs/reference/commands/recover/) têm páginas com todas as opções.

| Comando | O que faz |
|---|---|
| `daemon <mode> start` | Instala o serviço se ele não existir, inicia-o e aguarda até que ele esteja pronto |
| `daemon <mode> stop` | Encerra o serviço e aguarda até que ele pare |
| `daemon <mode> restart` | Encerra-o e o inicia novamente como um serviço |
| `daemon <mode> status` | Exibe o estado, o endereço e a última falha |
| `daemon <mode> logs` | Exibe o log da última inicialização. `-f` o acompanha. |
| `daemon <mode> enable` | Instala o serviço para a inicialização no login ou com o sistema e não o inicia |
| `daemon <mode> disable` | Remove o serviço. Pare-o antes. |
| `daemon <mode> run` | Roda o modo em primeiro plano, sem um serviço, para um contêiner |
| `daemon worker register` | Registra este computador como um Worker e não o inicia |
| `daemon worker deregister` | Remove o registro do Worker parado neste computador |
| `daemon worker cross-worker-pins` | Lista e remove as chaves de outros Workers que este Worker salvou |
| `daemon worker browser` | Instala e verifica o navegador para as abas de navegador |
| `daemon worker computer` | Instala e verifica o programa para as [abas de Computer](/docs/workspace/computer-setup/) e ativa ou desativa o Computer Use |

### `status --json` {#status---json}

`leapmux daemon <mode> status --json` exibe uma linha `{"data": <report>}`. Um valor que não está disponível é `null`.

| Campo | Valor |
|---|---|
| `instance_id`, `mode` | Texto |
| `execution` | `service` ou `foreground` |
| `startup` | `login` ou `boot` |
| `configured` | `true` quando o serviço corresponde às configurações salvas dele |
| `process` | `state`, `pid` e `started_at`. O estado é `starting`, `running`, `stopping`, `stopped`, `failed` ou `unresponsive`. |
| `readiness` | `starting`, `ready`, `ready_for_setup` ou `failed` |
| `url` | O endereço que deve ser aberto em um navegador. `null` para um Worker, para um serviço parado e quando não há um endereço TCP |
| `registration` | `state`, `worker_id` e `hub_url`. O estado é `not_applicable`, `unregistered`, `pending`, `registered` ou `invalid`. |
| `worker_key_sha256` | O [digest da chave](/docs/machines/workers/#when-the-key-of-a-machine-changed) do Worker, inclusive para o Worker dos modos `solo` e `dev` |
| `connection` | `state` e `last_error`. O estado é `not_applicable`, `pending_setup`, `connecting`, `connected` ou `disconnected`. |
| `attempt` | A última inicialização: `id`, `started_at`, `ended_at`, `exit_code`, `error` e `log_path` |
| `diagnostics` | Uma lista de trechos do log, cada um com `kind`, `title`, `body` e `source` |

### Três comandos que cancelam o registro de um Worker {#three-commands-that-deregister-a-worker}

| Comando | Qual Worker | Onde rodar |
|---|---|---|
| `leapmux daemon worker deregister` | O Worker deste computador | Nesse computador, depois de parar o Worker. O comando também exclui as credenciais salvas e mantém as conversas. |
| `leapmux worker deregister <worker>` | Um dos seus Workers | Em qualquer lugar, com o seu próprio login |
| `leapmux admin worker deregister <worker>` | O Worker de qualquer usuário | Fora de uma aba, como administrador |

## Variáveis de ambiente {#environment-variables}

### Variáveis que você define para um comando {#variables-that-you-set-for-a-command}

| Variável | O que faz |
|---|---|
| `LEAPMUX_HUB` | O Hub, quando `--hub` não é informado e o comando não roda em uma aba |
| `LEAPMUX_SSH` | A máquina SSH, quando nem `--ssh` nem `--worker` são informados |
| `LEAPMUX_CONTROL_CONFIG_DIR` | A pasta de [todos os arquivos do comando](#files-of-the-leapmux-command): os padrões salvos, os logins e as chaves |
| `LEAPMUX_CONTROL_STATE_DIR` | A pasta somente dos logins e das chaves |
| `LEAPMUX_CONTROL_NO_PROMPT` | Com qualquer valor, o comando nunca faz uma pergunta e não mostra nenhuma animação de progresso. Ele falha quando precisa de uma resposta. Uma aba de agente e `CI=true` têm o mesmo efeito. |
| `LEAPMUX_FOCUS_NEW` | `1` mostra cada nova aba imediatamente, e `0` a abre em segundo plano. `--focus` e `--no-focus` têm precedência. |
| `LEAPMUX_NO_CONTROL_HANDOFF` | Com qualquer valor, o `leapmux` em uma aba roda cada comando por conta própria. Sem essa variável, outra versão repassa o comando para a versão da aba. |
| `NO_COLOR`, `CLICOLOR_FORCE` | Desativam ou ativam as cores quando `--color` é `auto` |
| `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR` | Mudam o local das [pastas do LeapMux](#files-and-directories). Cada valor precisa ser um caminho completo. |
| `LEAPMUX_RUNTIME_DIR` | A pasta dos sockets. Defina um caminho curto quando o LeapMux informar que o caminho de um socket é longo demais. |

**Para separar um script do seu próprio login, defina somente `LEAPMUX_CONTROL_CONFIG_DIR`, apontando para uma nova pasta.** `LEAPMUX_CONTROL_STATE_DIR` não é suficiente: nesse caso, o comando ainda lê o seu próprio `context.json`. Se você salvou um Hub nesse arquivo, o comando usa esse Hub, e não o do novo login.

### Variáveis em uma aba {#variables-in-a-tab}

O LeapMux define estas variáveis em cada agente e em cada terminal. Leia-as, mas não as defina.

| Variável | Definida em | Valor |
|---|---|---|
| `LEAPMUX_DIR` | Todos | [A pasta para arquivos temporários](/docs/cli/inside-a-tab/#keep-scratch-files-in-leapmux_dir) |
| `LEAPMUX_CONTROL_SOCK` | Todos | O socket ao qual o `leapmux` se conecta |
| `LEAPMUX_CONTROL_TOKEN` | Todos | A credencial desta aba |
| `LEAPMUX_CONTROL_USER_ID` | Todos | O seu ID de usuário |
| `LEAPMUX_CONTROL_WORKER_ID` | Todos | O Worker da aba |
| `LEAPMUX_CONTROL_CLI` | Todos, exceto com o `.AppImage` | O caminho completo do `leapmux` que corresponde ao Worker |
| `LEAPMUX_CONTROL_WORKING_DIR` | Todos | A pasta em que a aba foi iniciada |
| `LEAPMUX_CONTROL_TAB_ID`, `LEAPMUX_CONTROL_TAB_TYPE` | Todos, exceto terminais Quake | O ID da aba e `agent` ou `terminal` |
| `LEAPMUX_CONTROL_TERMINAL_ID` | Terminais | O ID do terminal |
| `LEAPMUX_CONTROL_AGENT_PROVIDER` | Agentes | O agente, que também é o padrão de `--provider` |

Uma aba nunca recebe os valores da aba que a abriu.

### Variáveis de um Worker {#variables-of-a-worker}

Um Worker lê estas variáveis quando é iniciado. A página [Rodar como serviço](/docs/self-hosting/services/) mostra como definir variáveis para um serviço.

| Variável | O que faz |
|---|---|
| `LEAPMUX_DEFAULT_SHELL`, `LEAPMUX_SHELLS` | Selecionam os [shells das abas de terminal](/docs/workspace/terminals/) |
| `LEAPMUX_<AGENT>_DEFAULT_MODEL` | O modelo de um novo agente quando você não escolhe nenhum. `<AGENT>` é `CLAUDE`, `CODEX`, `COPILOT`, `ANTIGRAVITY`, `GROK`, `MUSE`, `DEVIN`, `OPENCODE`, `COMMANDCODE`, `PI`, `OHMYPI`, `HERMES`, `ZCODE`, `QODER` ou `DEEPSEEK_HARNESS`. |
| `LEAPMUX_<AGENT>_DEFAULT_EFFORT` | O nível de esforço de um novo agente quando você não escolhe nenhum, para os mesmos agentes. No Claude Code, essa variável funciona somente quando você também define ou escolhe um modelo. |
| `LEAPMUX_ZCODE_SCRIPT`, `LEAPMUX_ZCODE_NODE` | O caminho de `zcode.cjs` e o Node.js que roda esse arquivo, quando o LeapMux não encontra o ZCode |
| `LEAPMUX_WORKTREE_GH_CONFIG_DIR` | O caminho completo de uma pasta com um login da CLI do GitHub. `leapmux worktree inspect --verbose` usa esse login para ler os pull requests e as verificações deles. O Worker não usa nenhum outro login do GitHub para isso. |

O programa que roda o `ssh`, que é um Worker ou o comando `leapmux`, também lê estas variáveis:

| Variável | O que faz |
|---|---|
| `LEAPMUX_SSH_CONFIG` | Outro arquivo no lugar de `~/.ssh/config` |
| `LEAPMUX_SSH_KNOWN_HOSTS` | Outro arquivo para as chaves de host conhecidas |
| `LEAPMUX_SSH_WORKER_BINARY` | Um programa `leapmux` neste computador que deve ser copiado para a máquina SSH |
| `LEAPMUX_RELEASES_URL` | O endereço HTTPS dos arquivos das versões publicadas. O padrão é `https://leapmux.dev/releases`. |
| `LEAPMUX_CHANNEL` | `default`, `stable` ou `prerelease`. Um build de desenvolvimento usa `prerelease`, e uma versão publicada usa `default`. |

A maioria das opções de um Hub ou de um Worker também tem uma variável que começa com `LEAPMUX_HUB_` ou `LEAPMUX_WORKER_`. Uma opção com um ponto no nome, como `storage.type`, não tem essa variável. A página [Referência de configuração](/docs/self-hosting/configuration-reference/) lista todas as opções. Um contêiner também lê [`LEAPMUX_MODE`](/docs/self-hosting/containers/).

## Arquivos e diretórios {#files-and-directories}

O LeapMux mantém os próprios arquivos para a sua conta do sistema operacional em cinco pastas:

| Pasta | macOS e Linux | Windows | Variável `XDG_*` |
|---|---|---|---|
| Configuração | `~/.config/leapmux` | `%APPDATA%\leapmux` | `$XDG_CONFIG_HOME/leapmux` |
| Dados | `~/.local/share/leapmux` | `%LOCALAPPDATA%\leapmux\data` | `$XDG_DATA_HOME/leapmux` |
| Estado | `~/.local/state/leapmux` | `%LOCALAPPDATA%\leapmux\state` | `$XDG_STATE_HOME/leapmux` |
| Cache | `~/.cache/leapmux` | `%LOCALAPPDATA%\leapmux\cache` | `$XDG_CACHE_HOME/leapmux` |
| Runtime | `/tmp/leapmux-<uid>` | Uma pasta dentro da pasta temporária do sistema | `$XDG_RUNTIME_DIR/leapmux` |

### Arquivos de um Hub e de um Worker {#files-of-a-hub-and-a-worker}

`<mode>` é `solo`, `hub`, `worker` ou `dev`. `<data>` é a pasta de dados do modo. Em `solo` e `dev`, a pasta de dados e a pasta de estado contêm, cada uma, uma pasta `hub` e uma pasta `worker` com os arquivos dessas duas partes.

| Arquivo | O que contém |
|---|---|
| `<config>/<mode>/<mode>.yaml` | As suas opções. O LeapMux também funciona sem esse arquivo. |
| `<data>/` | Por padrão, a pasta `<mode>` dentro da pasta de dados da sua conta. `--data-dir` seleciona outra. |
| `<data>/hub.db` | O banco de dados de um Hub com SQLite |
| `<data>/encryption.key` | O arquivo de chaves de um Hub. Mantenha-o em segredo. |
| `<data>/worker.db` | As conversas, as filas e os terminais de um Worker, os títulos de todos os seus workspaces e a memória compartilhada |
| `<data>/credentials.json` | O registro de um Worker, com as chaves privadas dele. Mantenha-o em segredo. |
| `<data>/lifecycle/` | Bloqueios e o estado do serviço em execução. Não edite esse conteúdo. |
| `<state>/<mode>/service.yaml` | As configurações salvas do serviço |
| `<state>/<mode>/logs/` | Os logs da inicialização atual e das dez anteriores |
| `<state>/<mode>/pending-registration.json` | Um registro que não foi concluído, com chaves privadas. O LeapMux o exclui quando o registro é bem-sucedido ou quando o Hub recusa o registro. |
| `<state>/<mode>/cross-worker-pins.json` | As chaves de outros Workers em que este Worker confia |
| `<state>/worker-directories/` | Registros do local do diretório de dados de cada Worker neste computador. Com eles, `leapmux daemon worker computer` encontra os Workers. |
| `<data>/hub.db.setup.lock`, `<data>/worker.db.setup.lock` | Arquivos vazios. Com eles, apenas um programa por vez cria ou atualiza o banco de dados. |
| `<runtime>/…/hub.sock`, `endpoints.json` | O socket local de um serviço em execução e os endereços dele |

Quando você seleciona uma pasta de dados fora da pasta de dados da sua conta, o estado fica em `<state>/instances/<id>/`. Um script deve ler o estado com `status --json`, e não a partir desses arquivos.

No modo Solo, o LeapMux Desktop usa os arquivos do modo `solo`, mas grava [os próprios logs](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) em `<state>/desktop/logs/`.

### Arquivos do comando `leapmux` {#files-of-the-leapmux-command}

| Arquivo | O que contém |
|---|---|
| `<config>/control/context.json` | Os valores que `leapmux context use` salva |
| `<config>/control/ssh-hosts.json` | As máquinas SSH às quais o próprio comando se conecta |
| `<state>/control/credentials/<hub>.json` | O seu login em um Hub. Mantenha-o em segredo. |
| `<state>/control/<hub>/pins.json` | As chaves dos Workers em que o comando confia |

`LEAPMUX_CONTROL_CONFIG_DIR` substitui as duas pastas, `<config>/control` e `<state>/control`. `LEAPMUX_CONTROL_STATE_DIR` substitui somente `<state>/control`, mesmo quando você define as duas variáveis.

### Downloads {#downloads}

`<cache>/browser/chrome/` contém o navegador das abas de navegador, e `<cache>/ssh-binaries/` contém programas para máquinas SSH. Você pode excluir os dois. O LeapMux os baixa novamente.

`<cache>/computer/` contém o programa das abas de Computer. Se você o excluir, instale-o novamente com `leapmux daemon worker computer install`.

Para fazer um backup, leia [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/).

## Páginas relacionadas {#related}

- [Referência de comandos](/docs/reference/commands/): os argumentos e as opções de cada comando.
- [Referência de configuração](/docs/self-hosting/configuration-reference/): as opções de um Hub e de um Worker.
- [Aguardar agentes, terminais e eventos](/docs/cli/waits-and-events/): use os códigos de saída em um script.
