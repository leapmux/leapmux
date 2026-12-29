---
title: "Gerenciar Workers"
description: "Registre um Worker do LeapMux com um script, proteja os arquivos dele, mova-o ou remova-o, controle as conexões SSH e liste todos os Workers como administrador."
type: docs
weight: 7
source_blob: 2e755c7e88789a4cb168115acccdf6bc81e8a9d9
---

Esta página se destina a quem opera um Hub ou prepara máquinas com um script. Ela explica como registrar uma máquina a partir de um script, quais arquivos um Worker mantém, como mover ou remover um Worker e o que um administrador pode ver.

Um Worker é o programa do LeapMux em uma máquina. Ele roda os agentes e os terminais nela. Outras duas páginas ajudam o usuário de uma máquina: [Adicionar uma máquina sem acesso SSH](/docs/machines/outbound-worker/) mostra como registrá-la no aplicativo, e [Suas máquinas (Workers)](/docs/machines/workers/) explica a lista **Workers**.

Três pontos ajudam no planejamento:

- **O Worker se conecta ao Hub.** Nada se conecta ao Worker, portanto a máquina não precisa de nenhuma porta aberta. Ele funciona atrás de um firewall e em uma rede privada.
- **Um Worker pertence a uma única conta.** É a conta que aprovou o código exibido no registro do Worker ou que criou a chave de registro dele. Nenhum outro usuário pode usar o Worker, nem mesmo um administrador. Em uma equipe, cada pessoa registra os próprios Workers.
- **Os agentes rodam com a conta do sistema operacional do Worker.** Eles podem ler e alterar tudo o que essa conta pode. Use uma conta separada que não seja `root` e que não possa usar `sudo` sem uma senha. A página [Modelo de confiança](/docs/security/trust-model/#what-an-agent-can-reach) mostra como verificar isso.

O LeapMux Desktop e o `leapmux up` trazem um Worker próprio, que não precisa de registro.

## Registrar a partir de um script {#register-from-a-script}

Uma pessoa aprova uma nova máquina no navegador. Já um script usa uma chave de registro. O comando `leapmux` precisa estar [instalado](/docs/getting-started/installation/) na máquina, neste exemplo `build-box`. Rode estes comandos no seu próprio computador. Primeiro, faça login no LeapMux nesse computador, com a conta que usará o Worker:

```bash
leapmux worker key create --json | jq -r .data.key \
  | ssh build-box leapmux daemon worker register --hub https://hub.example.com \
      --name build-box --registration-key-stdin
ssh -t build-box leapmux daemon worker start --startup=boot --yes
```

- **O primeiro comando** pede que você comprove a sua identidade no navegador, se você não tiver feito isso recentemente. Antes de deixar um script rodar sem você, rode `leapmux worker key create` uma vez e comprove a sua identidade. A comprovação é válida por {{< duration elevation-window >}}; por isso, um script que roda depois desse prazo precisa de uma nova comprovação. Consulte [elevação](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).
- **A chave** funciona uma única vez e é válida por {{< duration registration-key-ttl >}}. `--registration-key-stdin` a lê da entrada padrão; assim, ela não aparece nem na lista de processos nem no histórico do shell. Nenhuma opção recebe a chave diretamente.
- **O último comando** instala o serviço e o inicia. `--yes` confirma a instalação do serviço. No macOS e no Linux, o `sudo` ainda pode solicitar uma senha, e `ssh -t` permite que você a digite.
- **Se o `ssh` não encontrar o `leapmux`** na máquina, escreva o caminho completo do programa.

Em seguida, verifique a conexão com `leapmux worker ping name:build-box`. Se o primeiro comando exibir um erro, consulte [Quando o registro falha](/docs/machines/outbound-worker/#when-registration-fails).

## Endereços para `--hub` {#addresses-for---hub}

| Formato | Exemplo | Uso |
| --- | --- | --- |
| `https://` ou `http://` | `https://hub.example.com` | Um Hub em outra máquina |
| `unix:<path>` | `unix:/run/leapmux/hub.sock` | Um Hub na mesma máquina Mac ou Linux |
| `npipe:<name>` | `npipe:leapmux-hub` | Um Hub na mesma máquina Windows |

Somente `register` aceita essa opção. Para usar outro endereço mais tarde, [registre o Worker novamente](#move-a-worker-to-another-hub).

## Arquivos de um Worker {#files-of-a-worker}

O Worker mantém estes arquivos no próprio diretório de dados, por padrão `~/.local/share/leapmux/worker`:

| Arquivo | Conteúdo | Proteger | Fazer backup |
| --- | --- | --- | --- |
| `credentials.json` | O endereço do Hub, o token do Worker e as chaves privadas dele | Sim. Uma cópia pode agir como este Worker. | Sim |
| `worker.db` | As conversas, a saída dos terminais, os títulos de todos os workspaces e a memória compartilhada, sem criptografia | Sim. Esses dados podem conter código-fonte e senhas. | Para manter o histórico. Quando você tem apenas uma máquina, esse arquivo também é a única cópia dos títulos e da memória. |
| `scratch/` | As pastas Scratch mantidas pelo Worker e os marcadores delas | Sim. As pastas podem conter arquivos pessoais. | Junto com `worker.db` e os dois marcadores |
| `lifecycle/` | Arquivos de bloqueio | Não o altere | Não |

Tanto no backup quanto na restauração, inclua o diretório `scratch/` inteiro junto com `worker.db`. Mantenha o nome que o Worker gera para cada pasta Scratch. O Worker usa esse nome para localizar a pasta no banco de dados. Ele verifica o arquivo compartilhado `scratch-base-id` e o token específico de cada pasta, armazenado no arquivo `.leapmux/scratch-token` dessa pasta.

Por exemplo, um Worker independente com `--data-dir /srv/leapmux/worker` armazena estes arquivos para uma pasta Scratch. No último caminho, o nome que o Worker gera para a pasta começa com `Ab12`.

```text
/srv/leapmux/worker/worker.db
/srv/leapmux/worker/scratch/scratch-base-id
/srv/leapmux/worker/scratch/Ab12Cd34Ef56Gh78Ij90Kl12Mn34Op56Qr78St90Uv12Wx34/.leapmux/scratch-token
```

Se você inicializar o Git mais tarde, o token permanecerá na pasta Scratch. O Git pode mostrar `.leapmux/scratch-token` como um arquivo não rastreado. Antes de fazer commit, confira os arquivos preparados (staged).

O diretório de estado, por padrão `~/.local/state/leapmux/worker`, contém os logs, as opções salvas do serviço e as chaves de outros Workers em que este Worker confia. Durante um registro não concluído, ele também contém `pending-registration.json`, que inclui chaves privadas.

Se você usa outro diretório de dados, o diretório de estado é `~/.local/state/leapmux/instances/<hash>`. O `leapmux daemon worker status` exibe o caminho do log, para que você possa encontrá-lo.

A página [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/) mostra como fazer um backup.

## Mover um Worker para outro Hub {#move-a-worker-to-another-hub}

Use as mesmas etapas para alterar o endereço do Hub ou para dar novas chaves a um Worker. O Worker passa a ser um novo Worker, e as abas antigas dele não são transferidas. Os agentes e os shells dele são encerrados.

Rode estes comandos na máquina. O terceiro exibe um endereço. Abra esse endereço e siga a etapa [Aprovar o código](/docs/machines/outbound-worker/#approve-the-code) antes de iniciar o Worker:

```bash
leapmux daemon worker stop
leapmux daemon worker deregister
leapmux daemon worker register --hub https://new-hub.example.com
leapmux daemon worker start
```

Para levar a sua memória compartilhada para outro Hub, primeiro [salve-a em um arquivo](/docs/workspace/shared-memory/#keep-a-backup) e, depois, importe-a no novo Hub.

O `deregister` precisa conseguir acessar o Hub antigo. Se o Hub antigo não existir mais ou não conhecer o Worker, exclua `credentials.json` no diretório de dados em vez de rodar o segundo comando. Se o Hub antigo ainda mostrar o Worker, remova-o lá também.

## Remover um Worker {#remove-a-worker}

Quando você cancela o registro de um Worker, o Hub encerra tudo o que está em execução nele e revoga o acesso dele imediatamente. Não é possível desfazer essa ação. O arquivo `worker.db` permanece na máquina, com a cópia dos títulos dos workspaces e da [memória compartilhada](/docs/workspace/shared-memory/). A máquina não recebe nenhuma alteração posterior desses dados.

- **No aplicativo:** Abra o menu do Worker na seção **Workers** e selecione **Deregister…**.
- **Na linha de comando,** para um dos seus Workers: Rode `leapmux worker deregister <worker>`.
- **Na máquina:** Rode `leapmux daemon worker stop` e, em seguida, `leapmux daemon worker deregister`.
- **Como administrador,** para o Worker de qualquer usuário: Rode `leapmux admin worker deregister <worker>`.

Um Worker que está online exclui o próprio registro e é encerrado. Um Worker que está offline faz o mesmo na próxima conexão, se ele se conectar em até sete dias. Depois disso, o Hub não o conhece mais, e o Worker [continua tentando se conectar](/docs/troubleshooting/workers-and-network/#http-401-or-http-403) até que você o pare.

Para remover também o serviço em segundo plano, rode `leapmux daemon worker disable` na máquina.

{{< callout type="warning" >}}
Quando você remove a única máquina de uma conta, a conta perde os títulos dos workspaces e a memória compartilhada. Por isso, o LeapMux pede que você aceite essa perda. Na linha de comando, acrescente `--remove-only-copy`.
{{< /callout >}}

Você pode trazer esses dados de volta enquanto o `worker.db` existir: registre novamente a mesma máquina com a mesma conta, e ela traz a própria cópia. O aplicativo e os comandos também informam quando a máquina tem alterações que ainda não enviou.

Dois tipos de Worker são exceções:

- **Uma máquina à qual o LeapMux se conecta por SSH** tem [**Remove SSH Host…**](/docs/machines/ssh-hosts/#disconnect-stop-or-remove) em vez de **Deregister…**.
- **O Worker do LeapMux Desktop ou do `leapmux up`** não tem **Deregister…** enquanto está online. O próprio LeapMux o registra.

## Controlar as conexões SSH {#control-ssh-connections}

Um Worker pode se conectar a outras máquinas [por SSH](/docs/machines/ssh-hosts/). Para isso, ele usa as chaves SSH e a configuração de SSH da própria conta do sistema operacional. O Hub nunca roda o `ssh` e não armazena chaves SSH nem uma lista dessas máquinas.

Para proibir isso em um Worker, inicie-o com `--ssh-enabled=false` ou inclua `ssh_enabled: false` no arquivo de configuração dele.

| Worker | Conecta-se a outras máquinas | Você pode alterar isso? |
| --- | --- | --- |
| Um Worker que você registrou | Sim | Sim, com `ssh_enabled` |
| O Worker dos modos `solo` e `dev` e o do LeapMux Desktop | Sim | Não |
| Um Worker que o LeapMux iniciou por SSH | Não | Não |

Defina as variáveis `LEAPMUX_SSH_CONFIG` e `LEAPMUX_SSH_KNOWN_HOSTS` para usar outros arquivos de SSH. Em uma rede sem internet, `LEAPMUX_SSH_WORKER_BINARY` indica o programa que o LeapMux copia para a outra máquina. A página [Referência da CLI](/docs/reference/cli-reference/) lista essas variáveis. Para um serviço em segundo plano, inclua-as no [arquivo de ambiente](/docs/self-hosting/services/) dele.

## Recusar comandos dos seus outros Workers {#refuse-your-other-workers}

Os agentes e os terminais em um dos seus Workers podem usar todos os outros Workers da sua conta. Eles podem ler arquivos nesses Workers, abrir terminais e iniciar agentes. Se uma máquina precisa ficar fora do alcance deles, desative esse acesso nela:

```bash
leapmux daemon worker start --accept-worker-calls=false
```

Você também pode incluir `accept_worker_calls: false` no arquivo de configuração do Worker ou, para [o Worker de `solo`](/docs/self-hosting/configuration-reference/#the-worker-of-solo-and-dev), em `solo.yaml`.

No caso do Worker que o LeapMux Desktop [roda no seu computador para um Hub remoto](/docs/preferences/settings/#run-agents-on-this-computer-while-you-use-a-remote-hub), desative **Preferences → Desktop → Let agents on your other machines use this computer**. O LeapMux aplica essa alteração sem uma reinicialização; portanto, os agentes no seu computador continuam em execução. Quando você desativa a opção, o LeapMux encerra imediatamente os túneis e as conexões que os seus outros Workers mantêm abertos.

Com a opção desativada, esse Worker recusa todos os comandos e todos os túneis de um agente ou de um terminal em outro Worker. Ele também não permite [o uso da própria rede](/docs/workspace/browser/#use-the-network-of-another-machine) por uma aba de navegador em outro Worker, mesmo quando foi você quem abriu a aba. A opção não impede o seguinte:

- **O seu próprio uso:** Você ainda pode usar esse Worker no aplicativo e com o comando `leapmux` fora do LeapMux.
- **Um programa que usa o seu próprio login:** Esse Worker não consegue distinguir esse programa de você. Portanto, não rode `leapmux auth login` em uma máquina cujos agentes não devem ter acesso a esse Worker.
- **O fechamento de uma aba:** É o Hub que fecha as abas; por isso, um agente ou um terminal em outro Worker ainda pode fechar uma aba desse Worker. Nesse caso, o agente ou o shell dessa aba é encerrado.
- **Os títulos e a memória compartilhada:** A máquina ainda os recebe, porque todas as máquinas da conta os contêm. Portanto, um agente em outra máquina pode salvar uma entrada que os agentes nesta máquina leem e seguem.
- **O sentido inverso:** Os agentes nesse Worker ainda podem usar os seus outros Workers. Para impedir isso também, desative a opção nesses outros Workers.

Um Worker que o LeapMux iniciou por SSH não tem essa opção.

## Como um Worker mantém a conexão {#how-a-worker-keeps-its-connection}

O Hub envia um ping a cada Worker a cada 10 segundos. Ele fecha a conexão após dois pings sem resposta. O Worker a fecha quando nenhum ping chega durante 30 segundos.

Depois disso, o Worker volta a se conectar automaticamente, enquanto estiver em execução. Ele aguarda 1 segundo antes da primeira tentativa e dobra esse tempo após cada falha, até o máximo de 3 minutos. Cada espera pode ser até 20% mais curta ou mais longa, para que muitos Workers não se conectem no mesmo momento. Durante esse tempo, os agentes dele continuam trabalhando.

## Ver os Workers de todos os usuários {#see-the-workers-of-all-users}

Um administrador pode ver e remover todos os Workers. Rode estes comandos em um shell fora do LeapMux, depois de [fazer login com permissões de administrador](/docs/self-hosting/admin-cli/):

| Comando | O que faz |
| --- | --- |
| `leapmux admin worker list` | Lista os Workers. Adicione `--user alice` para um único usuário ou `--status all` para incluir os removidos. |
| `leapmux admin worker get <worker>` | Mostra um Worker, inclusive um que foi removido. |
| `leapmux admin worker deregister <worker>` | Remove um Worker. |
| `leapmux admin worker reg-key list` | Lista as chaves de registro válidas. Adicione `--include-expired` para ver as outras. |
| `leapmux admin worker reg-key revoke <reg-key>` | Invalida uma chave. |
| `leapmux admin worker reg-key purge-expired` | Exclui as chaves expiradas e revogadas. |

Na lista, o status `active` significa que o Worker está registrado. A coluna `ONLINE` mostra se ele está conectado agora, e `LAST SEEN` mostra o horário da última conexão dele.

Um administrador não pode criar uma chave para outro usuário. Cada usuário cria as próprias chaves.

## Páginas relacionadas {#related}

- [Suas máquinas (Workers)](/docs/machines/workers/): os estados de uma máquina, a parada, a reinicialização e uma chave alterada.
- [Resolver problemas de máquinas e rede](/docs/troubleshooting/workers-and-network/): por que uma máquina está offline.
- [Navegador em um Worker](/docs/self-hosting/worker-browser/): prepare uma máquina para abas de navegador.
- [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/): salve os arquivos de um Worker e instale uma nova versão.
