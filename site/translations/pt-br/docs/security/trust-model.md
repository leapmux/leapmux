---
title: "Modelo de confiança"
description: "O que um Hub do LeapMux pode e não pode ver, por que a criptografia não protege de um Hub comprometido e o que um agente, uma aba e uma máquina SSH acessam."
type: docs
weight: 1
source_blob: 5a22748c9a5169cf9f0c3c0b39730ad1fd3c4ab9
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

Nesta tabela, “o Hub” se refere a qualquer pessoa que possa ler a memória dele, os logs dele ou o banco de dados dele junto com o arquivo de chaves.

| O Hub **pode** ver | O Hub **não pode** ver |
| --- | --- |
| Seu nome de usuário, seu nome de exibição e seu endereço de e-mail, além do hash da sua senha | Seus chats com agentes: prompts, respostas, chamadas de ferramentas e os resultados delas |
| Seus logins: o horário, o endereço IP e o navegador ou o aplicativo | O que você digita em um terminal e a saída dele |
| Suas chaves de acesso (parte pública), os provedores de login vinculados, os aplicativos conectados e as permissões deles | O conteúdo de arquivos e diffs |
| Qual de três tamanhos possíveis o título criptografado de cada workspace tem | Os títulos dos workspaces e das abas e os nomes, caminhos e branches dos seus repositórios |
| Seu layout: o tipo, o lugar e o Worker de cada aba, e o tamanho dos tiles e das janelas | As páginas nas suas abas de navegador |
| Qual visualização uma aba de arquivo ou de artefato mostra, como um diff | Seus artefatos e os títulos deles |
| Seus Workers: ID, chaves públicas, endereço IP, estado online e horário da última conexão | O nome, o nome de host e o sistema operacional de um Worker |
| Que um workspace tem uma pasta fixada e em qual Worker | O caminho dessa pasta |
| As preferências da sua conta e qual dos seus clientes está ativo | Seu uso de tokens e seus custos |
| O horário e o tamanho de cada mensagem criptografada | O conteúdo de qualquer mensagem criptografada |

### Como o LeapMux protege os títulos dos workspaces {#how-leapmux-protects-workspace-titles}

O Hub armazena os títulos dos seus workspaces, porque cada um dos seus dispositivos precisa deles. Os seus dispositivos criptografam cada título antes de enviá-lo. A chave dos títulos fica nos seus dispositivos e nos seus Workers, e o Hub recebe somente o título criptografado. Um título criptografado sempre tem 256, 512 ou 1.024 bytes; por isso, o Hub descobre somente de qual desses três tamanhos um título precisa.

Essa chave protege os títulos contra um Hub que lê a própria memória, o próprio banco de dados e o próprio tráfego. A proteção tem dois limites:

- **Um Hub que age contra você pode obter os títulos.** Ele pode fornecer ao seu aplicativo uma chave falsa como se fosse a de um Worker que o aplicativo nunca viu antes. Nesse caso, o aplicativo envia a chave dos títulos ao Hub, e não ao Worker. O Hub também pode fornecer a um Worker uma chave dos títulos que o próprio Hub criou. Um novo dispositivo que recebe do Worker essa chave dos títulos passa a criptografar os títulos em um formato que o Hub consegue ler.
- **Um Worker que você removeu mantém a chave antiga dos títulos.** Se você tiver outro Worker, um dos seus dispositivos cria uma [nova chave dos títulos](/docs/self-hosting/managing-workers/#remove-a-worker) depois da remoção; por isso, o Worker removido não consegue ler os títulos que você escrever a partir desse momento. Sem outro Worker, a chave antiga dos títulos continua em uso até você adicionar um. O Worker removido ainda consegue ler os títulos mais antigos que salvou.

A seção [Salvar a sua Recovery Key](/docs/preferences/account/#save-your-recovery-key) mostra como guardar uma cópia da chave dos títulos.

## Do que a criptografia não protege você {#what-the-encryption-does-not-protect-you-from}

O Worker não tem como verificar quem abre um canal. O Hub cuida do seu login e informa ao Worker quem você é. Portanto, a criptografia não oferece proteção contra o seguinte:

- **Um Hub comprometido ou malicioso.** Ele pode abrir o próprio canal com o seu Worker em seu nome e, em seguida, ler arquivos e rodar comandos. Esse Hub também pode enviar código alterado ao seu navegador.
- **Um administrador do Hub.** Um administrador pode redefinir a sua senha e fazer login como você, ou emitir um token para a sua conta.
- **Seu provedor de login.** Quem controla a sua conta no GitHub, no Google ou em outro provedor vinculado pode fazer login como você.
- **Uma sessão ou credencial roubada.** Alguém que copia o cookie de sessão do seu navegador ou o arquivo de credenciais do comando `leapmux` pode agir como você até que você [encerre esse acesso](/docs/security/end-access/).
- **Alguém com acesso à máquina do Worker.** O Worker guarda as suas conversas e a saída dos terminais em um [arquivo sem criptografia](/docs/security/encryption-and-data/#on-a-worker).

O LeapMux Desktop e o comando `leapmux` eliminam um desses riscos. Eles rodam o código que você instalou, portanto um Hub não pode enviar código alterado a eles. Os outros riscos permanecem.

### O que a chave de um Worker comprova {#what-the-key-of-a-worker-proves}

Cada Worker tem uma chave própria. O seu aplicativo memoriza a chave na primeira conexão. Se a chave for diferente mais tarde, o LeapMux não se conectará e pedirá que você a verifique. A página [Suas máquinas (Workers)](/docs/machines/workers/) mostra o passo a passo.

A chave tem limites:

- **Na primeira conexão,** o LeapMux não tem uma chave anterior para comparar. Ele aceita a chave que o Hub anuncia, portanto um Hub comprometido pode fornecer uma chave errada. Para verificar, compare o valor SHA-256 em **Preferences → Advanced → Trusted Worker keys** com a linha `Key SHA-256` de `leapmux daemon worker status` na máquina. A página [Suas máquinas (Workers)](/docs/machines/workers/#when-the-key-of-a-machine-changed) apresenta o comando para cada tipo de máquina.
- **Em um navegador,** o código que compara as chaves vem do Hub.
- **Um Hub comprometido** ainda pode agir como você no Worker verdadeiro, sem outra chave.

## O que um agente pode acessar {#what-an-agent-can-reach}

Um agente é um programa na máquina do Worker. Ele roda com a conta do sistema operacional do Worker:

- Ele pode ler e alterar todos os arquivos dessa conta, inclusive fora das pastas que você selecionou. A página [Permissões](/docs/agents/permissions/) explica como controlar em quais casos ele pergunta a você antes de agir.
- Ele pode ler as credenciais dessa conta: chaves SSH, tokens do Git, o arquivo de chaves do Worker, a chave dos títulos dos seus workspaces e o login salvo do comando `leapmux`.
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

- **Ele acessa** todos os workspaces do proprietário e os agentes, terminais, arquivos e abas de navegador em **todos** os Workers do proprietário.
- **Ele não pode** administrar o Hub, alterar a senha ou o perfil da conta, registrar um Worker ou cancelar o registro de um Worker, configurar ferramentas de desenvolvedor, nem criar, renomear, arquivar ou excluir um workspace. O token também não pode ler a chave dos títulos dos seus workspaces.
- **Ele não permite que um agente decida sobre as próprias permissões.** Um agente não pode responder às próprias solicitações, alterar as próprias permissões nem enviar a si mesmo um comando de barra (slash command) que o provedor dele executa. Um terminal ou um agente que ele abriu também não pode fazer isso por ele, em nenhum Worker. No entanto, um agente pode decidir por qualquer outro agente, exceto por aqueles que o abriram, diretamente ou por meio de outro agente: ele pode responder às solicitações e alterar as permissões de um agente que ele abriu e também de um agente que você mesmo abriu.
- **Ele permite que um agente abra outro agente com permissões mais amplas do que as próprias,** como **Bypass permissions**. A solicitação de aprovação do comando `leapmux` é a sua única chance de recusar isso; portanto, não escolha uma permissão que deixe todos os comandos `leapmux` rodarem sem uma solicitação.
- **Ele é encerrado** quando o último agente ou terminal no Worker é fechado, ou {{< duration access-token >}} depois que o Worker o renovou pela última vez. Depois que você cancela o registro desse Worker, o token não acessa nenhum outro Worker, e ninguém pode renová-lo.

Esses limites evitam acidentes. Eles não detêm um programa hostil, porque um programa assim pode usar um login que você salvou na máquina ou digitar em um terminal que você abriu. Portanto, não rode `leapmux auth login` com permissões `admin:` em uma conta do sistema operacional que também roda agentes.

Para manter os agentes dos seus outros Workers longe de uma máquina, [desative o acesso deles](/docs/self-hosting/managing-workers/#refuse-your-other-workers) nessa máquina.

Se dois projetos não devem ter acesso um ao outro, dê a cada um uma conta própria do LeapMux e um Worker próprio que rode com uma conta própria do sistema operacional.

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
- **Páginas da web.** Uma aba de navegador roda na máquina do Worker e acessa a rede dessa máquina. Quando você faz login em uma página nessa aba, um agente pode ler o que você envia, inclusive [a senha](/docs/workspace/browser/#sign-in-for-an-agent).

## Páginas relacionadas {#related}

- A página [Login e elevação](/docs/security/authentication/) apresenta a duração de cada credencial e a lista de verificação para administradores.
- A página [Criptografia e dados](/docs/security/encryption-and-data/) lista onde cada segredo é armazenado.
- A página [Criptografia](/docs/security/cryptography/) especifica o handshake e os limites dele.
