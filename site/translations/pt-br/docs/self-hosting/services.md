---
title: "Rodar como serviço"
description: "Rode o LeapMux em segundo plano no macOS, Linux ou Windows: inicie-o no login ou com o sistema, veja status e logs, altere as configurações e mova os dados."
type: docs
weight: 3
source_blob: 2b4cc366d328ac6bdc740b5f65fffc40d9007e1c
---

`leapmux daemon <mode> start` instala o LeapMux como um serviço em segundo plano do seu sistema operacional e o inicia. Depois disso, você pode fechar o terminal, e o LeapMux continua em execução. Esta página mostra como iniciar, verificar, alterar e mover esse serviço.

Os comandos são os mesmos para todos os [modos](/docs/self-hosting/run-modes/): `solo`, `hub`, `worker` e `dev`. Os exemplos usam `hub`. Para `solo`, `leapmux up` e `leapmux down` são formas curtas de `start` e `stop`. Em um contêiner, não use estes comandos. Consulte [Rodar em um contêiner](/docs/self-hosting/containers/).

## Iniciar o LeapMux {#start-leapmux}

{{< callout type="warning" >}}
Não coloque `sudo` antes de `leapmux` nem trabalhe como `root`. O serviço roda com a conta que o inicia. Como `root`, todos os agentes e todos os terminais têm todas as permissões na máquina. O próprio LeapMux chama o `sudo` nas etapas que precisam dele.
{{< /callout >}}

{{< callout type="warning" >}}
Quando você aprova a inicialização com o sistema, o Windows concede à conta selecionada o direito “Fazer logon como um serviço” (**Log on as a service**). A conta mantém esse direito mesmo depois que você remove o serviço.

Se você aprovar a inicialização com o sistema para outra pessoa, o Windows rodará a cópia do LeapMux dessa pessoa com todos os privilégios de administrador durante a instalação. Aprove a solicitação apenas se confiar nessa pessoa e na cópia do LeapMux dela.
{{< /callout >}}

1. Faça login no computador com a conta à qual pertence o seu código ou o seu Hub.
2. No caso de um Worker, [registre-o](/docs/machines/outbound-worker/) primeiro.
3. Inicie o modo:

   ```bash
   leapmux daemon hub start
   ```

4. Escolha quando o LeapMux é iniciado. A próxima seção compara as duas opções. Pressione `Enter` para a primeira ou digite `2`:

   ```text
   When should LeapMux start automatically?

     1. When you log in
        Runs as your account.
        Stops after your last applicable login session ends.

     2. When the computer starts
        Runs as your account even while you are logged out.

   Choose [1]:
   ```

   Em um servidor Linux sem ambiente gráfico, `Enter` seleciona `2`, porque a primeira opção não funciona nele.

5. O LeapMux mostra o serviço que vai instalar, com a conta, o programa, o arquivo de configuração e o diretório de dados. Digite `y` para instalá-lo. `Enter` sozinho não altera nada.

O comando aguarda até que o LeapMux esteja pronto. Em seguida, ele exibe `Hub started.`, o endereço que você deve abrir e os comandos para esta instância.

Um Worker fica pronto antes de se conectar ao Hub. O `leapmux daemon worker status` mostra a conexão em uma linha separada.

## Escolher a inicialização no login ou com o sistema {#choose-login-or-boot-startup}

| | Inicialização no login | Inicialização com o sistema |
| --- | --- | --- |
| Quando escolher | Para o seu próprio computador | Para um servidor ou um computador que opera mesmo quando ninguém fez login nele |
| Início | Quando você faz login | Quando o computador é iniciado |
| Parada | Quando a sua última sessão de login termina | Quando o computador é desligado |
| `sudo` no macOS e no Linux | Nunca | Para `start`, `restart`, `enable` e `disable` |
| No Linux | Exige um ambiente gráfico. Um login por SSH não conta. | Funciona em qualquer máquina com systemd |

Para pular a pergunta, informe a resposta no comando:

```bash
leapmux daemon hub start --startup=boot
```

Com a inicialização no login, o LeapMux continua em execução quando você bloqueia a tela ou se desconecta de uma área de trabalho remota.

No Windows, se você escolher a inicialização no login, o LeapMux roda na sessão em que você fez login. Ao fazer logout dessa sessão, você encerra o LeapMux. Essa opção não exige senha nem aprovação de um administrador. A inicialização com o sistema exige a senha da sua conta do Windows e a aprovação de um administrador. O LeapMux entrega a senha ao Windows e não a salva.

### Permissões de um serviço {#permissions-for-a-service}

No Mac, escolha um único programa para iniciar o modo Solo no login. Se o macOS reabrir o LeapMux Desktop e também iniciar o serviço, apenas um dos dois poderá usar o mesmo diretório de dados.

No macOS, os comandos `enable` e `start` dos modos `worker`, `solo` e `dev` oferecem [Acesso Total ao Disco (Full Disk Access) e a opção de ativar o Computer Use](/docs/getting-started/operating-system-permissions/#macos). Antes do login, o macOS não pode exibir uma solicitação de permissão. Se os seus agentes precisarem de arquivos protegidos, conceda Acesso Total ao Disco ao **LeapMux Service** antes da inicialização com o sistema. Um executável avulso, como o Worker que o LeapMux copia por SSH, pode perder o acesso após uma atualização que altere o caminho dele.

Para pular uma permissão, pressione `Enter` enquanto o comando aguarda. O serviço continua funcionando com o acesso que já tem. Com `--yes`, por SSH ou sem um terminal, a configuração das permissões não abre nenhuma janela. Para ver quais permissões faltam, rode `leapmux daemon worker status`. Substitua `worker` pelo modo que você usa.

Se você recusar a ativação do Computer Use, o LeapMux não perguntará de novo. Para ativar o Computer Use, [use o comando local](/docs/workspace/computer-setup/#turn-computer-use-on). No Windows, escolha a inicialização no login para usar o Computer Use. Com a inicialização com o sistema, o LeapMux não pode controlar a sua área de trabalho. Consulte as [permissões do Windows](/docs/getting-started/operating-system-permissions/#windows).

## Comandos do dia a dia {#everyday-commands}

| Comando | O que faz |
| --- | --- |
| `leapmux daemon hub status` | Mostra se o LeapMux está em execução, o endereço e o motivo da última falha |
| `leapmux daemon hub logs -f` | Mostra o log e o acompanha |
| `leapmux daemon hub restart` | Encerra o LeapMux e o inicia novamente |
| `leapmux daemon hub stop` | Encerra o LeapMux até o próximo login ou a próxima inicialização do sistema |
| `leapmux daemon hub start` | Inicia-o novamente agora, com as mesmas configurações |
| `leapmux daemon hub enable` | Instala ou repara o serviço sem iniciá-lo |
| `leapmux daemon hub disable` | Remove o serviço e descarta as opções salvas dele. Pare o LeapMux primeiro. |

Nos modos `solo`, `worker` e `dev`, uma parada ou reinicialização encerra todos os agentes, shells e comandos nessa máquina. Os agentes são iniciados novamente na próxima inicialização do LeapMux, mas um turno que foi interrompido não continua. Parar um `hub` não encerra nenhum agente, porque os agentes rodam nos Workers. A página [O que para e o que continua em execução](/docs/machines/keep-agents-running/) contém os detalhes.

Use estes comandos em vez de `systemctl`, `launchctl` ou das ferramentas de serviços do Windows. Eles aguardam até que o LeapMux esteja pronto ou tenha salvado os dados. A [referência de `leapmux daemon`](/docs/reference/commands/daemon/) lista todas as opções.

Quando o serviço usa a inicialização com o sistema, uma conta que não pode usar `sudo` ainda pode rodar `status`, `logs` e `stop`. Em vez de `start` e `restart`, reinicie o computador com outra conta, por exemplo com `sudo reboot`.

## Verificar o status e os logs {#check-status-and-logs}

```bash
leapmux daemon hub status
```

A primeira linha mostra o estado, como `Hub: Running` ou `Hub: Failed`. `Full log:` mostra o arquivo da inicialização atual. Um script pode usar `status --json` e o [código de saída](/docs/reference/cli-reference/): `0` quando o LeapMux está em execução, `8` quando está parado e `1` quando falhou.

```bash
leapmux daemon hub logs -n 200
```

O `logs` exibe as últimas linhas da inicialização atual, 100 por padrão. Quando o LeapMux não está em execução, o comando exibe as da última inicialização. Os logs mais antigos ficam em `~/.local/state/leapmux/<mode>/logs/`, um para cada inicialização. O LeapMux mantém os logs da inicialização atual e das dez anteriores. Para cada inicialização, ele mantém no máximo 12 MiB; por isso, um Hub que fica em execução durante meses perde as linhas mais antigas.

## Após uma falha inesperada {#after-a-crash}

O LeapMux não reinicia um serviço quando ocorre uma falha inesperada nem quando a inicialização falha. O serviço permanece parado até o próximo login ou a próxima inicialização do sistema, ou até que você o inicie. Por exemplo, um Hub fica fora do ar quando o servidor PostgreSQL dele não está pronto enquanto a máquina é inicializada.

- Para um Hub que outras pessoas usam, configure um sistema de monitoramento para verificar [`/readyz`](/docs/self-hosting/configuration-reference/#health-endpoints) e inicie o Hub você mesmo quando a verificação falhar.
- Após uma queda de energia ou uma falha inesperada, o banco de dados pode, por até 30 segundos, considerar que o Hub antigo ainda está em execução. Uma inicialização nesse período falha com `another Hub is already running`. Isso também ocorre quando a máquina é reinicializada em menos de 30 segundos. Aguarde e rode `leapmux daemon hub start`.

Se você precisa de uma reinicialização automática, use [um contêiner](/docs/self-hosting/containers/) com uma política de reinicialização ou o seu próprio supervisor. Para essa finalidade, `leapmux daemon hub run` roda o LeapMux em primeiro plano, sem um serviço.

## Alterar as configurações de um serviço {#change-the-settings-of-a-service}

Inclua as suas opções no [arquivo de configuração](/docs/self-hosting/configuration/) e reinicie:

```bash
leapmux daemon hub restart
```

Um serviço também tem configurações próprias. O LeapMux as salva na primeira inicialização:

| Configuração salva | Como alterá-la |
| --- | --- |
| As opções que você passou para `start` ou `restart`, como `--listen` | Informe a opção novamente: `leapmux daemon hub restart --listen 127.0.0.1:4400`. As outras opções são mantidas. |
| Inicialização no login ou com o sistema | `leapmux daemon hub restart --startup=boot` |
| O caminho do programa `leapmux` | Rode `stop`, `enable` e `start` com o outro programa. Após uma atualização, uma reinicialização [normalmente é suficiente](/docs/self-hosting/upgrade-backup-remove/#when-the-program-has-a-new-path). |
| O `PATH` do seu shell | Rode `stop`, `disable` e `start`. Isso também descarta as opções. |

- Uma opção salva prevalece sobre o arquivo de configuração, inclusive na próxima inicialização do sistema. Prefira o arquivo de configuração, para encontrar todas as opções em um só lugar.
- Cada novo valor de `--listen` substitui toda a lista salva.
- O LeapMux mostra cada alteração do serviço e pede confirmação antes de aplicá-la.

## Fornecer variáveis de ambiente ao serviço {#give-the-service-environment-variables}

Um serviço não vê nenhuma variável do seu shell, exceto `PATH` e, se você as tiver definido, `XDG_STATE_HOME` e `XDG_DATA_HOME`. Nos dois casos a seguir, você não precisa de outra variável:

- **Chaves de API para agentes:** Um Worker inicia os agentes por meio do seu shell de login. Um agente vê, portanto, as variáveis do perfil do seu shell, como `~/.zshrc` ou `~/.bashrc`.
- **Opções do LeapMux:** Use o arquivo de configuração, e não variáveis `LEAPMUX_`.

Para outras variáveis, como um proxy de rede, escreva um arquivo YAML com uma string para cada nome:

```yaml
# /home/alice/.config/leapmux/worker/environment.yaml
HTTPS_PROXY: "http://proxy.example.com:3128"
```

Informe o caminho absoluto do arquivo uma única vez. O LeapMux salva o caminho:

```bash
leapmux daemon worker restart --environment-file /home/alice/.config/leapmux/worker/environment.yaml
```

O LeapMux lê o arquivo a cada inicialização, portanto uma alteração posterior exige somente uma reinicialização. Se o arquivo contém um segredo, permita que somente a sua conta o leia.

- `--environment-file=` sem um caminho remove o arquivo do serviço.
- Se você adicionar `PATH` ao arquivo mais tarde, informe a opção novamente. Caso contrário, o `PATH` salvo continua valendo.
- O arquivo não pode alterar a conta. Ele não pode conter `HOME`, `USER`, `LOGNAME`, `UID`, `EUID` ou `SUDO_USER`, nem as formas correspondentes do Windows: `USERNAME`, `USERPROFILE`, `HOMEDRIVE` e `HOMEPATH`.

## Usar os comandos em um script {#use-the-commands-in-a-script}

Um script não pode responder às perguntas do `start`, portanto informe as respostas como opções:

```bash
leapmux daemon worker start --startup=boot --yes
```

- `--yes` confirma a instalação do serviço. Essa opção não pode fornecer a senha para o `sudo` nem para a inicialização com o sistema no Windows. Uma pessoa precisa digitá-la, por exemplo por `ssh -t`.
- `--timeout` altera o tempo que um comando aguarda. O padrão é de 1 minuto para `start`, 3 minutos para `stop`, 4 minutos para `restart` e 3 segundos para `status`. Depois desse tempo, o LeapMux ainda pode continuar iniciando ou parando. Rode `status` antes de tentar novamente.
- O sistema operacional encerra o LeapMux à força quando o encerramento leva mais de 3 minutos.

## Mover o diretório de dados {#move-the-data-directory}

Você pode mover uma instância para outro caminho na mesma máquina, por exemplo para um disco maior. Para outra máquina, [restaure um backup](/docs/self-hosting/upgrade-backup-remove/#restore-a-hub).

1. Pare e remova o serviço:

   ```bash
   leapmux daemon hub stop
   leapmux daemon hub disable
   ```

2. Mova o diretório. O novo diretório pai precisa pertencer à sua conta. Não copie os dados: duas cópias de um Worker usariam a mesma identidade. Para `solo` e `dev`, mova o diretório inteiro, com `hub/` e `worker/`.

   ```bash
   sudo install -d -m 0700 -o "$USER" /srv/leapmux
   mv ~/.local/share/leapmux/hub /srv/leapmux/hub
   ```

3. Escreva o novo caminho no arquivo de configuração, aqui `~/.config/leapmux/hub/hub.yaml`:

   ```yaml
   data_dir: /srv/leapmux/hub
   ```

4. Inicie o serviço. O comando faz as perguntas novamente, porque as configurações salvas pertencem ao caminho antigo:

   ```bash
   leapmux daemon hub start
   ```

Os logs não são movidos. No caso de um Worker, as chaves salvas dos seus outros Workers também não são movidas; por isso, ele confia na próxima chave que cada um deles apresentar. Para manter as chaves antigas, anote o diretório acima de `logs/` na linha `Full log:` antes e depois da mudança. Pare o Worker, copie o arquivo `cross-worker-pins.json` do diretório antigo para o novo e inicie o Worker novamente.

## Rodar várias instâncias {#run-several-instances}

O diretório de dados identifica uma instância. Para rodar dois Hubs em uma única máquina, dê a cada um o próprio arquivo de configuração, com `data_dir` e `listen` próprios. Em seguida, informe o mesmo `--config` em todos os comandos:

```bash
leapmux daemon hub start --config ~/.config/leapmux/hub/test.yaml
leapmux daemon hub status --config ~/.config/leapmux/hub/test.yaml
```

## Nomes dos serviços {#names-of-the-services}

Você precisa desses nomes somente para encontrar um serviço nas ferramentas do seu sistema operacional. `<id>` tem 16 caracteres, e o `start` exibe o nome completo depois de `Definition:`.

| Sistema | Inicialização no login | Inicialização com o sistema |
| --- | --- | --- |
| macOS (launchd) | `com.leapmux.<mode>.<id>` em `~/Library/LaunchAgents/` | O mesmo nome em `/Library/LaunchDaemons/` |
| Linux (systemd) | `leapmux-<mode>-<id>.service` em `~/.config/systemd/user/` | O mesmo nome em `/etc/systemd/system/` |
| Windows | A tarefa agendada `leapmux-<mode>-<id>` | O serviço do Windows `leapmux-<mode>-<id>` |

## Se algo der errado {#if-something-goes-wrong}

Rode primeiro `leapmux daemon <mode> status`. Ele mostra o motivo da última falha. A página [Resolver problemas de serviços e contêineres](/docs/troubleshooting/services-and-containers/) explica as mensagens.

## Páginas relacionadas {#related}

- [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/): instale uma nova versão, salve os dados ou remova o LeapMux.
- [Suas máquinas (Workers)](/docs/machines/workers/): pare ou reinicie um Worker pelo aplicativo.
