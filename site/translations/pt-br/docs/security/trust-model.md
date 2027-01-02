---
title: "Modelo de confiança"
description: "O que um Hub do LeapMux pode e não pode ver, por que a criptografia não protege de um Hub comprometido e o que um agente, uma aba e uma máquina SSH acessam."
type: docs
weight: 1
source_blob: e296ddcfcc2ba4b60bb1c0dfb629d849deed47c9
---

Esta página explica o que o Hub pode ver, do que a criptografia não protege você e o que um agente pode acessar. O Hub é o servidor entre o seu aplicativo e as suas máquinas. A página inicial do LeapMux o chama de servidor de retransmissão.

Em resumo:

- **Um Hub que apenas retransmite mensagens não consegue ler o seu trabalho.** O aplicativo e o Worker, que é o programa que roda os seus agentes, criptografam chats, terminais e arquivos de ponta a ponta.
- **A criptografia não protege você de um Hub comprometido.** É o Hub que determina quem você é. Um Hub controlado por um invasor pode agir como você nas suas máquinas.
- **Um agente pode fazer tudo o que a conta do Worker dele pode fazer.** Uma worktree separa arquivos. Ela não é um sandbox.

Portanto, use um Hub que você mesmo roda ou um Hub cujo operador seja alguém a quem você confiaria as suas máquinas.

```mermaid
flowchart LR
    Frontend["Frontend (navegador ou LeapMux Desktop)"]
    Hub["Hub (contas, layouts, retransmissão)"]
    Worker["Worker (agentes, terminais, arquivos)"]

    Frontend <-->|"HTTPS"| Hub
    Hub <-->|"HTTPS e WebSocket"| Worker
    Frontend -.->|"Canal criptografado de ponta a ponta, retransmitido pelo Hub"| Worker
```

A linha pontilhada é o canal criptografado. Ele passa pelo Hub, mas o Hub não consegue lê-lo. O Hub pode ler o restante do tráfego nas linhas contínuas, como o seu login e o layout dos seus workspaces.

## O que o Hub pode e não pode ver {#what-the-hub-can-and-cannot-see}

Nesta tabela, “o Hub” se refere a qualquer pessoa que possa ler a memória RAM dele, os logs dele ou o banco de dados dele junto com o arquivo de chaves.

| O Hub **pode** ver | O Hub **não pode** ver |
| --- | --- |
| Seu nome de usuário, seu nome de exibição e seu endereço de e-mail, além do hash da sua senha | Seus chats com agentes: prompts, respostas, chamadas de ferramentas e os resultados delas |
| Seus logins: o horário, o endereço IP e o navegador ou o aplicativo | O que você digita em um terminal e a saída dele |
| Suas chaves de acesso (parte pública), os provedores de login vinculados, os aplicativos conectados e as permissões deles | O conteúdo de arquivos e diffs |
| O ID, o número da versão, o horário e uma classe de tamanho de cada alteração do título de um workspace ou da memória compartilhada, e qual máquina a fez | Os títulos dos workspaces e das abas e os nomes, caminhos e branches dos seus repositórios |
| Se essa alteração pertence a um título ou à memória compartilhada | As entradas, as instruções e as funções da [memória compartilhada](/docs/workspace/shared-memory/) |
| Seu layout: o tipo, o lugar e o Worker de cada aba, e o tamanho dos tiles e das janelas | As páginas nas suas abas de navegador |
| Qual visualização uma aba de arquivo ou de artefato mostra, como um diff | Seus artefatos e os títulos deles |
| Seus Workers: ID, chaves públicas, endereço IP, estado online e horário da última conexão | O nome, o nome de host e o sistema operacional de um Worker |
| A ordem dos locais, as alterações nessa ordem, além do Worker e do ID de cada local | O checkout ou a pasta correspondente ao ID. Para cada workspace, o Worker fornece ao aplicativo um ID de local separado pelo canal criptografado. |
| Que um workspace tem uma pasta fixada e em qual Worker | O caminho dessa pasta |
| As preferências da sua conta e qual dos seus clientes está ativo | Seu uso de tokens e seus custos |
| Quando um cliente pede ao Hub que feche um lembrete de instalação nos seus outros dispositivos | Quais arquivos de um Worker precisam de reparo |
| Metadados de entrada de webhooks (Worker de destino, ID do evento, timestamp e tamanho do texto cifrado) e qual Worker mantém a concessão (lease) de escuta de um canal de mensagens | Payloads de webhooks Sealed Mailbox, o texto das notificações Web Push e os tokens, os destinos e as listas de autorização dos canais de mensagens |
| O horário e o tamanho de cada mensagem criptografada | O conteúdo de qualquer mensagem criptografada |
| Nada sobre as suas consultas de pesquisa nem sobre os arquivos de índice locais | As suas consultas de pesquisa, os resultados de pesquisa e os índices de pesquisa locais do Worker |

### Como o LeapMux protege os títulos dos workspaces {#how-leapmux-protects-workspace-titles}

Cada uma das suas máquinas guarda os títulos de todos os seus workspaces e a [memória compartilhada](/docs/workspace/shared-memory/) completa. O Hub não guarda nenhum desses dados. Ele apenas repassa as alterações: a máquina que faz uma alteração a criptografa para as suas outras máquinas, e somente elas podem abri-la. O Hub exclui a alteração criptografada quando todas as máquinas a têm ou após {{< duration account-store-retention >}}. O Hub mantém uma alteração por mais tempo quando nenhuma das máquinas registradas no momento a tem, porque uma máquina que volta a se conectar ainda pode precisar dela.

Essa criptografia protege os títulos e a memória compartilhada contra um Hub que apenas lê a própria memória RAM, o próprio banco de dados e o próprio tráfego. Ela tem estes limites:

- **Um Hub que age contra você pode se passar por você,** portanto pode ler, alterar e excluir tudo isso. Algumas formas de ataque não deixam rastros: um horário falso, uma lista falsa de workspaces excluídos, um texto antigo que volta e uma cópia incompleta.
- **Ele pode fornecer às suas máquinas uma chave falsa** de uma máquina que elas nunca viram antes e, em seguida, ler o que elas enviam a essa máquina. Ele também pode registrar em seu nome uma máquina própria, que passa a receber tudo. O aplicativo não consegue avisar você de que uma chave é falsa. Para verificar uma nova máquina, compare a linha `Key SHA-256` que `leapmux daemon worker status` mostra nela com a saída de `leapmux daemon worker cross-worker-pins list` em outra máquina.
- **Uma máquina que você removeu** mantém a cópia que tem. Ela não recebe nenhuma alteração posterior.
- **Todas as máquinas contêm tudo.** O LeapMux armazena um chat somente na máquina do agente dele, e um [chat paralelo](/docs/agents/side-chats/#find-a-side-chat-again), com o texto que você selecionou, somente na máquina do agente que respondeu à primeira pergunta desse chat paralelo. No entanto, ele armazena os títulos e a memória em todas as suas máquinas. A opção que [recusa os seus outros Workers](/docs/self-hosting/managing-workers/#refuse-your-other-workers) não muda isso.

### Índices de pesquisa locais em um Worker {#local-search-indexes-on-a-worker}

Cada Worker mantém dois arquivos de índice SQLite locais e descartáveis no diretório de dados dele com permissão de arquivo `0600`: `search.db` (chats e artefatos) e `search-code.db` (código de workspaces). A pesquisa em memória compartilhada, rascunhos de comentários de revisão e automações acontece diretamente em cada Worker, sem gravar esse conteúdo em `search.db`. O Hub nunca recebe consultas de pesquisa, resultados nem conteúdo dos índices em texto simples; todas as chamadas RPC de pesquisa trafegam pelo canal criptografado de ponta a ponta entre o aplicativo ou a CLI e cada Worker.

- **Exclusão física:** Quando você exclui ou remove permanentemente um chat ou um artefato, ou quando executa **Clear Search Data…**, o Worker exclui as linhas indexadas, limpa as tabelas de vocabulário, otimiza o índice FTS5 e faz checkpoint do WAL para que os bytes excluídos não permaneçam em `search.db` nem em `search.db-wal`.
- **Redefinição por mudança de proprietário:** Se um Worker for registrado novamente em uma conta diferente, o Worker detecta a mudança de proprietário, remove os dois arquivos de índice locais e os reconstrói para o novo proprietário.

## Do que a criptografia não protege você {#what-the-encryption-does-not-protect-you-from}

O Worker não tem como verificar quem abre um canal. O Hub cuida do seu login e informa ao Worker quem você é. Portanto, a criptografia não oferece proteção contra o seguinte:

- **Um Hub comprometido ou malicioso.** Ele pode abrir o próprio canal com o seu Worker em seu nome e, em seguida, ler arquivos e rodar comandos. Esse Hub também pode enviar código alterado ao seu navegador.
- **Um administrador do Hub.** Um administrador pode redefinir a sua senha e fazer login como você, ou emitir um token para a sua conta.
- **Seu provedor de login.** Quem controla a sua conta no GitHub, no Google ou em outro provedor vinculado pode fazer login como você.
- **Uma sessão ou credencial roubada.** Alguém que copia o cookie de sessão do seu navegador ou o arquivo de credenciais do comando `leapmux` pode agir como você até que você [encerre esse acesso](/docs/security/end-access/).
- **Alguém com acesso à máquina do Worker.** O Worker guarda as suas conversas e a saída dos terminais em um [arquivo sem criptografia](/docs/security/encryption-and-data/#on-a-worker). Esse arquivo também contém os títulos de todos os seus workspaces e a memória compartilhada.

O LeapMux Desktop e o comando `leapmux` eliminam um desses riscos. Eles rodam o código que você instalou, portanto um Hub não pode enviar código alterado a eles. Os outros riscos permanecem.

### O que a chave de um Worker comprova {#what-the-key-of-a-worker-proves}

Cada Worker tem uma chave própria. O seu aplicativo memoriza a chave na primeira conexão. Se a chave for diferente mais tarde, o LeapMux não se conectará e pedirá que você a verifique. A página [Suas máquinas (Workers)](/docs/machines/workers/) mostra o passo a passo.

A chave tem limites:

- **Na primeira conexão,** o LeapMux não tem uma chave anterior para comparar. Ele aceita a chave que o Hub anuncia, portanto um Hub comprometido pode fornecer uma chave errada. Para verificar, compare o valor SHA-256 em **Preferences → Advanced → Trusted Worker keys** com a linha `Key SHA-256` de `leapmux daemon worker status` na máquina. A página [Suas máquinas (Workers)](/docs/machines/workers/#when-the-key-of-a-machine-changed) apresenta o comando para cada tipo de máquina.
- **Em um navegador,** o código que compara as chaves vem do Hub.
- **Um Hub comprometido** ainda pode agir como você no Worker verdadeiro, sem outra chave.

## O que um agente pode acessar {#what-an-agent-can-reach}

As [permissões do sistema operacional](/docs/getting-started/operating-system-permissions/) se aplicam aos programas que rodam seus agentes. No macOS, um shell ou agente pode herdar o Acesso Total ao Disco (Full Disk Access) do programa que o inicia.

Um agente é um programa na máquina do Worker. Ele roda com a conta do sistema operacional do Worker:

- Ele pode ler e alterar todos os arquivos dessa conta, inclusive fora das pastas que você selecionou. A página [Permissões](/docs/agents/permissions/) explica como controlar em quais casos ele pergunta a você antes de agir.
- Ele pode ler as credenciais dessa conta: chaves SSH, tokens do Git, o arquivo de chaves do Worker e o login salvo do comando `leapmux`.
- Ele pode ler o banco de dados do Worker. Esse banco de dados também contém os títulos de todos os seus workspaces e toda a memória compartilhada, inclusive as entradas que os seus agentes em outras máquinas salvaram.
- Ele pode se tornar `root` quando essa conta pode usar `sudo` sem senha ou quando essa conta está no grupo `docker`.
- No [modo Solo](#solo-mode), ele também pode se conectar ao socket local do LeapMux sem fazer login e, nesse caso, é um administrador.

Somente o sistema operacional pode impedir isso. Rode o Worker com uma conta exclusiva para ele, ou em um contêiner ou uma máquina virtual.

Muitas vezes, a primeira conta de um servidor na nuvem pode usar `sudo` sem senha. Para verificar uma conta, rode estes comandos no shell dela:

```bash
sudo -k
sudo -n true
```

O primeiro comando faz o `sudo` esquecer uma senha que você digitou antes. Se o segundo exibir um erro, essa conta não pode usar `sudo` sem senha. Se ele não exibir nada, ela pode. Nesse caso, use outra conta para o Worker.

Em uma aba de agente ou de terminal, o comando `leapmux` não precisa de login. O Worker tem uma única credencial para todas as abas dele, um token de delegação, e a usa para esses comandos. Esse token age em nome do proprietário do Worker:

- **Ele acessa** todos os workspaces do proprietário e os agentes, terminais, arquivos e abas de navegador em **todos** os Workers do proprietário. Uma aba também pode [ler artefatos em outro Worker](/docs/workspace/artifacts/#read-from-another-worker), ocultá-los, restaurá-los e alterar o título ou o resumo de um grupo.
- **Ele não pode** administrar o Hub, alterar a senha ou o perfil da conta, registrar um Worker ou cancelar o registro de um Worker, configurar ferramentas de desenvolvedor, nem criar, renomear, arquivar ou excluir os seus workspaces comuns. Por meio do Worker, um agente **pode** criar, renomear e excluir o workspace de uma [automação](/docs/automations/).
- **Ele não permite que um agente decida sobre as próprias permissões.** Um agente não pode responder às próprias solicitações, alterar as próprias permissões nem enviar a si mesmo um comando de barra (slash command) que o provedor dele executa. Um terminal, um agente ou uma automação que ele abriu ou alterou também não pode fazer isso por ele, em nenhum Worker. No entanto, um agente pode decidir por qualquer outro agente, exceto por aqueles que o abriram, diretamente ou por meio de outro agente: ele pode responder às solicitações e alterar as permissões de um agente que ele abriu e também de um agente que você mesmo abriu.
- **Ele permite que um agente altere funções, instruções, configurações da memória e padrões de inicialização imediatamente, com revisão e restauração após a alteração.** Esses comandos não são aprovados automaticamente pelo LeapMux; por isso, um agente no modo **Smart** continua pedindo permissão de shell antes, enquanto um agente com **Bypass permissions** os aplica imediatamente. Toda alteração gera um cartão de revisão em [Abas que precisam de você](/docs/workspace/attention/) (mesmo enquanto a memória compartilhada está desativada) com diffs acumulados, versões anteriores recuperáveis por {{< duration account-store-retention >}} e **Restore** com um clique (inclusive restaurando entradas excluídas junto com uma função). Um agente não pode descartar nem adiar um cartão de revisão.
- **Ele permite que um agente crie ou altere automações imediatamente.** Um agente pode criar, editar, pausar ou excluir qualquer automação nos seus Workers — inclusive automações que você criou — e pode dar a uma automação um comando de verificação ou **Bypass permissions**. Um comando de verificação roda com a sua conta do sistema operacional e sem solicitação de aprovação, mesmo quando foi criado por um agente; uma verificação que chama `gh` usa o seu login normal do `gh` nessa máquina. Uma alteração desse tipo entra em vigor antes de você revisá-la. A lista [Abas que precisam de você](/docs/workspace/attention/) mostra cada **New Automation**, **Changed Automation** e **Deleted Automation** com as versões anteriores, para que você possa ver o que um agente fez e restaurar uma versão anterior.
- **Uma automação de organização da memória** tem o direito de rodar `leapmux memory check` e `leapmux memory tidy-next` e de inspecionar entradas em todos os repositórios nesse Worker. Um agente também pode criar uma automação desse tipo. Uma mensagem de outro agente pode chegar a uma execução de organização em andamento, que possui esses direitos.
- **Ele permite que um agente abra outro agente com permissões mais amplas do que as próprias,** como **Bypass permissions**. A solicitação de aprovação do comando `leapmux` é a sua única chance de recusar isso; portanto, não escolha uma permissão que deixe todos os comandos `leapmux` rodarem sem uma solicitação. Você não precisa de uma permissão desse tipo para a memória compartilhada: enquanto ela está ativada, o próprio LeapMux permite um comando `leapmux memory` simples, como `leapmux memory list`. Uma solicitação ainda aparece para um comando com um pipe, uma variável, a opção `--file` ou um segundo comando. Para um agente em uma máquina Windows, todas as solicitações aparecem.
- **Ele é encerrado** quando o último agente ou terminal no Worker é fechado, ou {{< duration access-token >}} depois que o Worker o renovou pela última vez. Depois que você cancela o registro desse Worker, o token não acessa nenhum outro Worker, e ninguém pode renová-lo.

Esses limites evitam acidentes. Eles não detêm um programa hostil, porque um programa assim pode usar um login que você salvou na máquina ou digitar em um terminal que você abriu. Portanto, não rode `leapmux auth login` com permissões `admin:` em uma conta do sistema operacional que também roda agentes.

Para manter os agentes dos seus outros Workers longe de uma máquina, [desative o acesso deles](/docs/self-hosting/managing-workers/#refuse-your-other-workers) nessa máquina.

Se dois projetos não devem ter acesso um ao outro, dê a cada um uma conta própria do LeapMux e um Worker próprio que rode com uma conta própria do sistema operacional. Dois Workers de uma mesma conta não são suficientes, porque cada um deles contém os títulos e a memória compartilhada dos dois projetos.

## Modo Solo {#solo-mode}

No modo Solo, o Hub e um Worker rodam no seu computador, e uma única conta, com o nome `solo`, é proprietária de tudo.

- **Os programas da sua conta do sistema operacional não precisam fazer login.** Eles se conectam por um socket local, e o LeapMux verifica se o outro lado roda com a mesma conta. Cada um desses programas é um administrador do LeapMux com acesso total.
- **Ninguém pode acessar o LeapMux Desktop pela rede** até que você adicione um endereço em **Preferences → Administration → Network Access**. O `leapmux up` escuta em `127.0.0.1:4327`, que somente os programas do mesmo computador podem acessar.
- **Um navegador sempre precisa da senha.** Isso também vale para um navegador no mesmo computador.

{{< callout type="warning" >}}
Até que a conta `solo` tenha uma senha, qualquer pessoa que consiga acessar a porta pode escolher a senha e assumir o controle do seu LeapMux. Defina a senha antes de adicionar um endereço que outros computadores possam acessar.

Uma página da web que você abre não pode se aproveitar disso: até que a conta tenha uma senha, o LeapMux responde somente em `localhost`, em um endereço IP e nos endereços que você configurou.
{{< /callout >}}

Se outra pessoa tiver definido a senha primeiro, substitua-a no computador que roda o LeapMux. Isso encerra o login de todos os navegadores. No LeapMux Desktop, abra **Preferences → Account** e clique em **Change Password**. Com `leapmux up`, use [`leapmux recover reset-password solo`](/docs/self-hosting/recover/#reset-a-password).

Nos modos `hub` e `dev`, o socket local não concede esse acesso. Neles, todas as pessoas precisam fazer login.

## Máquinas por SSH {#machines-over-ssh}

Quando você [adiciona uma máquina por SSH](/docs/machines/ssh-hosts/), um dos seus Workers roda o programa `ssh` e inicia o LeapMux na outra máquina. Esse Worker é o gateway. O Hub nunca roda `ssh` e nunca recebe a sua lista de máquinas SSH, as suas chaves ou a sua configuração de SSH.

O LeapMux verifica duas identidades, e uma não substitui a outra:

- **A chave de host SSH** comprova que o gateway se comunica com a máquina correta. O OpenSSH a verifica em `known_hosts`. O LeapMux mostra a você uma chave nova antes de aceitá-la e recusa uma chave alterada. A configuração de SSH da conta do gateway pode desativar essa verificação. Consulte [Chaves de host](/docs/machines/ssh-options/#host-keys).
- **A chave do Worker** comprova que o seu aplicativo se comunica com o Worker correto por meio do Hub.

Um gateway acrescenta um risco. Um Hub comprometido pode agir como você, portanto também pode pedir ao seu gateway que se conecte a outras máquinas com as chaves SSH da conta dele. O próprio LeapMux não aceita nenhuma opção de SSH que rode um comando e não encaminha o seu agente SSH, a menos que você ative isso. No entanto, o OpenSSH ainda lê o `~/.ssh/config` da conta, e esse arquivo pode rodar comandos, por exemplo, com `ProxyCommand`.

Em um Worker que não se conecta a nenhuma outra máquina, desative o gateway com `--ssh-enabled=false`. Consulte [Controlar as conexões SSH](/docs/self-hosting/managing-workers/#control-ssh-connections).

## Conteúdo que você não escreveu {#content-that-you-did-not-write}

- **Repositórios Git.** O Git pode rodar programas que o arquivo `.git/config` de um repositório especifica. Quando o LeapMux lê um repositório, ele desativa o monitor do sistema de arquivos e os programas externos de diff. Ele não desativa os filtros, e os agentes e os terminais rodam o Git sem essa proteção. Portanto, não abra uma pasta de repositório que você recebeu como arquivo compactado de alguém em quem não confia. Um `git clone` normal não copia esse arquivo.
- **Artefatos HTML.** O LeapMux mostra um artefato HTML sem os scripts dele. Quando você clica em **Run Preview**, o script roda de forma isolada, sem acesso à rede, aos seus arquivos ou ao LeapMux. A página [Artefatos](/docs/workspace/artifacts/) descreve a pré-visualização.
- **A memória compartilhada.** Um agente que segue um texto de terceiros, como uma issue ou uma página da web, pode salvar esse texto como uma entrada, e outros agentes passam a lê-lo. Alterações de alto impacto (como entradas **You**, **Role** e **Confirmed**) geram um cartão de revisão em [Abas que precisam de você](/docs/workspace/attention/). Os níveis da memória não isolam os seus agentes uns dos outros: um agente que pode rodar comandos também pode ler e alterar as entradas de outro repositório. Cada entrada mostra qual agente a escreveu, e você pode desfazer ou restaurar cada alteração por {{< duration account-store-retention >}}. Consulte [Revisar o que os agentes alteram](/docs/workspace/shared-memory/#review-what-agents-change).
- **Funções de repositório (`.leapmux/conf/roles.yaml`).**
  - Uma função em `.leapmux/conf/roles.yaml` pode iniciar um agente com **Bypass permissions**, mesmo quando outra pessoa escreveu o arquivo. O LeapMux não pede confirmação adicional.
  - O launcher mostra as permissões antes de você iniciar o agente, e `leapmux role get` as exibe. `leapmux agent open --role <role>` exibe a nota somente depois que o agente inicia; inicializações feitas por `leapmux workspace apply`, por uma bifurcação ou por uma automação não exibem nenhuma nota.
  - Um agente pode gravar `.leapmux/conf/roles.yaml` e, em seguida, iniciar outro agente com uma função desse arquivo. A solicitação de aprovação desse comando mostra o nome da função, e não as permissões da função.
- **Automações.** A saída de um comando de verificação e o texto de **Run Now with Text…** chegam ao agente marcados como dados. Essa marcação não protege o agente contra uma instrução oculta em texto não confiável; por isso, uma verificação não deve exibir texto de terceiros. Consulte [Verificações e condições](/docs/automations/checks/).
- **Páginas da web e perfis persistentes.** Uma aba de navegador roda na máquina do Worker e acessa a rede dessa máquina. Quando você faz login em uma página nessa aba, um agente pode ler o que você envia, inclusive [a senha](/docs/workspace/browser/#sign-in-for-an-agent). Um agente não pode observar nem controlar uma aba de navegador que usa um perfil persistente até que você ceda o controle a ele; depois que você devolve a aba, o agente pode acessar as páginas e os cookies desse perfil até que você retome o controle ou feche a aba.
- **Integrações externas de notificação.** Quando você inscreve um dispositivo em **Web Push**, cada Worker inscrito envia payloads push criptografados conforme a RFC 8291 diretamente ao endpoint de push do fornecedor do seu navegador; o Hub não vê o texto da notificação. Quando você ativa um **Messaging channel** para Slack, Discord ou Telegram, cada Worker online envia diretamente por HTTPS REST à plataforma externa os próprios títulos de alerta configurados, resumos e solicitações de aprovação e perguntas que não pedem segredos, enquanto o único Worker de escuta ativo recebe as respostas recebidas dos IDs de usuário incluídos na lista de autorização dessa plataforma e as encaminha ao Worker proprietário da solicitação. Solicitações que pedem um segredo nunca incluem botões de aprovação e enviam apenas um link.

## Páginas relacionadas {#related}

- A página [Login e elevação](/docs/security/authentication/) apresenta a duração de cada credencial e a lista de verificação para administradores.
- A página [Criptografia e dados](/docs/security/encryption-and-data/) lista onde cada segredo é armazenado.
- A página [Criptografia](/docs/security/cryptography/) especifica o handshake e os limites dele.
