---
title: "Criptografia e dados"
description: "Quais dados o LeapMux armazena no Hub, em um Worker e no navegador, o que ele criptografa, como proteger o arquivo de chaves e como rotacionar as chaves."
type: docs
weight: 4
source_blob: 7fc4881b03a9e63333c25204230eb345c296287b
---

Esta página lista os dados que o LeapMux armazena em disco, informa como cada parte é protegida e mostra como trocar as chaves de um Hub. Para os dados em trânsito pelo Hub, consulte [Modelo de confiança](/docs/security/trust-model/).

## Onde os dados são armazenados {#where-data-is-stored}

### No Hub {#on-the-hub}

O Hub armazena os próprios dados em um único banco de dados. Por padrão, é o arquivo `hub.db` no diretório de dados do Hub. O Hub criptografa uma parte dos dados. A chave fica em um arquivo separado, `encryption.key`. Portanto, a criptografia ajuda quando alguém copia apenas o banco de dados. Ela não ajuda quando alguém copia o diretório de dados completo.

**Criptografados com `encryption.key`:**

- Hashes de senhas, chaves públicas das chaves de acesso e preferências das contas
- O endereço IP e o navegador de cada sessão
- O histórico de alterações do layout
- Provedores de login, com os respectivos segredos do cliente, e aplicativos registrados
- Os nomes e as permissões das credenciais de aplicativos
- Todas as configurações do Hub

O Hub aplica o Argon2id a uma senha e, em seguida, criptografa o hash resultante.

**Criptografados pelas suas máquinas,** portanto o Hub não consegue abri-los, nem mesmo com `encryption.key`. O Hub os exclui após {{< duration account-store-retention >}}, [com uma exceção](/docs/security/trust-model/#how-leapmux-protects-workspace-titles):

- Cada alteração do título de um workspace ou da [memória compartilhada](/docs/workspace/shared-memory/), até que todas as suas máquinas a tenham
- Uma cópia completa para uma máquina que a aguarda, com todos os títulos, todas as entradas e as versões anteriores delas

A seção [Como o LeapMux protege os títulos dos workspaces](/docs/security/trust-model/#how-leapmux-protects-workspace-titles) apresenta os limites dessa criptografia.

**Armazenados somente como digest,** portanto ninguém consegue recuperar o segredo. O digest é um HMAC-SHA256 com o pepper de `encryption.key`:

- Segredos de sessão, credenciais de aplicativos, tokens de delegação e códigos de autorização
- Credenciais de Workers e chaves de registro
- Segredos de aplicativos Confidential

**Não criptografados,** porque o Hub pesquisa, ordena ou verifica estes valores:

- Nomes de usuário, nomes de exibição, endereços de e-mail e identidades em provedores vinculados
- IDs, horários, contadores e chaves públicas de Workers
- O layout atual: o tipo, o Worker e o lugar de cada aba, a visualização das abas de arquivo e de artefato, e o tamanho dos tiles e das janelas
- O ID e o número da versão de cada título e de cada objeto da memória compartilhada. Eles permanecem sem limite de tempo, inclusive depois de uma exclusão.

Os códigos de dispositivo, os códigos de novos Workers e os logins não concluídos existem somente na memória, e uma reinicialização do Hub os encerra.

Dois segredos que funcionam uma única vez têm um digest sem o pepper (SHA-256): o link de recuperação de conta e uma chave de registro que um Worker já usou. Os dois são valores aleatórios longos.

### Em um Worker {#on-a-worker}

| Dados | Arquivo | Proteção |
| --- | --- | --- |
| Conversas, chats paralelos com o texto que você selecionou e as etapas que levaram a cada resposta, saída dos terminais, artefatos, registros de worktrees, uso, a lista de máquinas SSH, os títulos de **todos** os seus workspaces e a memória compartilhada completa | `worker.db` no diretório de dados | Não criptografado. Somente a conta do Worker pode ler o arquivo (modo `0600`). |
| A chave do Worker e a credencial dele no Hub | `credentials.json` no diretório de dados | Não criptografado, modo `0600`. Trate-o como uma senha. |
| Os mesmos segredos, enquanto um registro não está concluído | `pending-registration.json` no diretório de estado | Não criptografado, modo `0600`. O LeapMux exclui o arquivo quando o registro é concluído ou quando o Hub recusa o registro. |

O Worker exclui um [chat paralelo](/docs/agents/side-chats/#find-a-side-chat-again) 30 dias após a última pergunta.

As conversas, os chats paralelos e a saída dos terminais podem conter código-fonte e senhas. Ative a criptografia de disco do sistema operacional em todos os Workers. Cada Worker também contém os títulos e a memória compartilhada de toda a sua conta, como descreve a seção [Onde ficam a memória e os títulos](/docs/workspace/shared-memory/#where-leapmux-keeps-the-memory-and-the-titles).

Uma máquina em que o LeapMux iniciou um Worker por SSH armazena os mesmos arquivos em `~/.local/share/leapmux/ssh-worker/`. A lista de máquinas SSH contém endereços, opções e os caminhos dos arquivos de chave SSH. Ela nunca contém uma chave privada, uma frase secreta ou uma senha.

### No seu computador {#on-your-computer}

| Dados | Local | Proteção |
| --- | --- | --- |
| O login do comando `leapmux` | Um arquivo para cada Hub no [diretório de estado do comando](/docs/reference/cli-reference/) | Não criptografado, modo `0600`. Trate-o como uma senha. |
| As senhas e frases secretas de SSH que você optou por salvar no LeapMux Desktop | O repositório de senhas do sistema operacional: Chaves do macOS (Keychain), Gerenciador de Credenciais do Windows (Credential Manager) ou Secret Service no Linux | Protegidas pelo sistema operacional. Sem um repositório desse tipo, o LeapMux não salva nada. |
| As máquinas SSH que o comando `leapmux` usa sem um Hub | `ssh-hosts.json` no [diretório de configuração do comando](/docs/reference/cli-reference/) | Não criptografado, modo `0600`. Ele não contém chaves nem senhas. |
| As configurações do LeapMux Desktop e um índice das senhas SSH salvas | Dois arquivos JSON com modo `0600` | Não criptografados. Eles não contêm nenhuma senha nem o texto de nenhuma pergunta do SSH. |
| Os [arquivos de log do LeapMux Desktop](/docs/troubleshooting/desktop-app/#where-the-log-of-leapmux-desktop-is) | A pasta `desktop/logs` na [pasta de estado](/docs/reference/cli-reference/#files-and-directories) | Não criptografados, modo `0600`. O LeapMux não grava neles nenhuma senha, nenhum token e nenhum texto de chat. |

### No navegador {#in-the-browser}

O seu navegador e o LeapMux Desktop mantêm dados para que o aplicativo abra rapidamente. Esses dados não são criptografados. Cada conta tem os próprios dados.

| Dados | Por quanto tempo são mantidos sem uso |
| --- | --- |
| Mensagens e código que você visualizou | 7 dias, ou até que a sua sessão termine ou outra conta faça login |
| Mensagens que você escreveu, mas não enviou | 7 dias |
| Títulos das abas e dos workspaces, os repositórios dos seus workspaces, abas fechadas, rascunhos de novas abas, nomes dos Workers, pastas que você abriu e números de uso | 30 dias |
| As chaves dos seus Workers e as configurações deste navegador | 1 ano |

Quando a sua sessão termina ou outra conta faz login, o LeapMux exclui as mensagens e o código que você visualizou. As outras entradas permanecem até o fim do prazo delas. O LeapMux pode excluir dados somente enquanto está aberto. Portanto, em um navegador em que você nunca mais abre o LeapMux, tudo permanece por mais tempo.

### Excluir os dados ao fazer logout {#delete-the-data-when-you-log-out}

Quando você escolhe **Log Out…**, o LeapMux pergunta o que deve acontecer com os dados que permanecem. Antes de deixar um computador compartilhado, marque **Also delete this data from this browser**. No LeapMux Desktop, a caixa de seleção é **Also delete this data from this app**.

- **O que o LeapMux exclui:** todas as entradas da sua conta na tabela, exceto as da última linha. Não é possível recuperar uma mensagem não enviada.
- **O que permanece:** as chaves dos seus Workers, porque elas protegem a sua próxima conexão, e as configurações deste navegador. Se você fixou ou desafixou um checkout e o Hub ainda não confirmou essa alteração, ela também permanece. Os dados de outras contas e de outros Hubs não mudam.
- **As suas outras abas do navegador:** Todas as outras abas deste navegador com a mesma conta também fazem logout e excluem os dados delas.
- **Se a exclusão falhar:** O LeapMux faz logout da sua conta mesmo assim, e uma mensagem informa que os dados continuam armazenados.

Com **Don't ask again**, o LeapMux aplica a sua escolha a todos os logouts posteriores neste dispositivo. Para mudá-la, abra **Preferences → Advanced → When you log out**.

O LeapMux pergunta somente quando você opta por fazer logout. Quando uma sessão expira ou quando você a encerra a partir de outro dispositivo, o LeapMux exclui somente as mensagens e o código que você visualizou.

Para excluir também as chaves dos seus Workers e as configurações, limpe os dados do site do Hub no navegador. No caso do LeapMux Desktop, exclua as pastas da janela dele, que a seção [Remover](/docs/getting-started/installation/#remove) lista.

## O arquivo de chaves do Hub {#the-key-file-of-the-hub}

`encryption.key` é um arquivo de texto com dois tipos de segredo:

- **Chaves de criptografia,** cada uma com um número de versão. O Hub criptografa os dados novos com a versão mais alta. Ele mantém as versões mais antigas para ler os dados mais antigos.
- **O pepper,** um único segredo para todos os digests de credenciais.

```text
1:<key 1, in Base64>
2:<key 2, in Base64>
# HMAC pepper for Hub credential digests (regenerate via: leapmux recover encryption-key rotate-pepper)
pepper:<pepper, in Base64>
```

O Hub cria o arquivo na primeira inicialização, no próprio diretório de dados, com modo `0600`. Nos modos Solo e dev, esse é o diretório `hub/` dentro do diretório de dados. Para armazenar o arquivo em outro local, defina `encryption_key_path` no arquivo de configuração. A variável de ambiente `LEAPMUX_HUB_ENCRYPTION_KEY_PATH` e, no caso de `leapmux daemon hub`, a opção `--encryption-key-path` têm o mesmo efeito. Prefira o arquivo de configuração: os [comandos de recuperação](/docs/self-hosting/recover/) o leem e não têm essa opção.

{{< callout type="warning" >}}
Quem tem `encryption.key` e o banco de dados pode ler tudo o que o Hub criptografa. Quem perde `encryption.key` perde esses dados permanentemente. Armazene uma cópia dos dois, juntos, em um local seguro. A página [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/) apresenta os comandos.
{{< /callout >}}

O LeapMux criptografa com XChaCha20-Poly1305. Cada valor criptografado é vinculado à tabela, à coluna e à linha dele, portanto ninguém pode movê-lo para outro lugar do banco de dados sem que isso seja detectado.

## Rotacionar a chave de criptografia {#rotate-the-encryption-key}

Rotacione a chave quando as suas regras de segurança exigirem ou quando uma pessoa que podia ler o arquivo deixar a organização. Os usuários percebem apenas as duas reinicializações curtas: as sessões, os Workers e as credenciais continuam funcionando. A chave antiga ainda pode ler todas as cópias do banco de dados anteriores à rotação.

Rode os comandos no host do Hub com a conta que roda o Hub. A seção [Selecionar o Hub](/docs/self-hosting/recover/#select-the-hub) mostra se você precisa adicionar `--config` ou `--data-dir` a cada comando `leapmux recover`. No modo Solo, você sempre adiciona `--data-dir` e reinicia com `leapmux daemon solo restart`, ou encerra o LeapMux Desktop e o abre novamente.

{{% steps %}}

### Gerar uma nova versão ativa da chave {#generate-a-new-active-key-version}

```bash
leapmux recover encryption-key rotate
```

O comando exibe o número da nova versão, por exemplo, `Added encryption key version 2.`

### Reiniciar o Hub {#restart-the-hub}

```bash
leapmux daemon hub restart
```

O Hub lê o arquivo de chaves somente na inicialização. Não pule esta etapa. Se você executar a próxima etapa antes desta, o Hub em execução não conseguirá ler os dados que a próxima etapa grava, e as solicitações falharão até que você o reinicie.

### Criptografar novamente as linhas persistentes existentes {#re-encrypt-existing-persistent-rows}

```bash
leapmux recover encryption-key reencrypt
```

O comando transfere todos os dados das versões mais antigas para a nova. Se ele for interrompido no meio, rode-o novamente. Ele continua com o restante.

### Remover a versão descontinuada da chave (opcional) {#remove-the-retired-key-version-optional}

```bash
leapmux recover encryption-key remove 1
leapmux daemon hub restart
```

O comando se recusa a remover uma versão que ainda protege dados. Um backup mais antigo ainda precisa da chave antiga, portanto mantenha o `encryption.key` desse backup junto ao banco de dados dele.

{{% /steps %}}

## Encerrar todas as credenciais de uma vez {#end-every-credential-at-once}

Rotacione o pepper quando houver a possibilidade de alguém ter copiado `encryption.key` ou o banco de dados. Todos os digests se tornam inválidos, portanto todas as credenciais são encerradas.

{{< callout type="warning" >}}
Não é possível desfazer esta ação. Após a reinicialização, o login de todos os navegadores é encerrado, todos os Workers são recusados e todas as credenciais de aplicativos, todos os tokens de delegação, todos os segredos de aplicativos e todas as chaves de registro perdem a validade.
{{< /callout >}}

```bash
leapmux recover encryption-key rotate-pepper --yes
leapmux daemon hub restart
```

Depois, restabeleça tudo:

1. Faça login novamente, no navegador e com `leapmux auth login`, e peça aos seus usuários que façam o mesmo. As senhas e as chaves de acesso continuam funcionando.
2. Registre cada Worker novamente. Remova a entrada antiga dele com `leapmux admin worker deregister <worker>` e pare o Worker. Quando uma conta tem apenas essa máquina, acrescente `--remove-only-copy`. Os títulos dos workspaces e a memória compartilhada dessa conta voltam com a máquina; por isso, mantenha o `worker.db` dela. Exclua `credentials.json` na máquina do Worker e [registre-o novamente](/docs/machines/outbound-worker/). Ele recebe um novo ID. O Worker do modo Solo e do LeapMux Desktop faz isso por conta própria.
3. Emita novos tokens para os seus scripts com [`leapmux admin api-token issue`](/docs/self-hosting/admin-cli/#issue-a-token-for-a-script).
4. Registre cada aplicativo Confidential novamente, porque o segredo dele é inválido.

Se houver a possibilidade de alguém ter copiado o arquivo de chaves, também [rotacione a chave de criptografia](#rotate-the-encryption-key). Um novo pepper não altera o que a chave de criptografia antiga pode ler.

## Se você perdeu o arquivo de chaves {#if-you-lost-the-key-file}

O Hub nunca inicia com uma chave ausente ou incorreta quando o banco de dados dele já contém dados criptografados. Ele também nunca cria um novo arquivo de chaves para um banco de dados assim. A página [Resolver problemas de login e dados](/docs/troubleshooting/auth-and-data/#the-hub-does-not-start-after-a-restore) mostra as mensagens e o que fazer.

- **Você tem um backup:** Restaure `encryption.key` e o banco de dados do mesmo backup.
- **Você não tem nenhuma cópia da chave:** Os dados criptografados estão perdidos. Mova o banco de dados antigo para outro lugar, inicie o Hub com um banco de dados vazio, crie as contas novamente e registre cada Worker novamente.

## Páginas relacionadas {#related}

- A página [Atualizar, fazer backup e remover](/docs/self-hosting/upgrade-backup-remove/) apresenta os comandos para um backup e uma restauração.
- A página [Recuperar o acesso](/docs/self-hosting/recover/) lista todos os comandos offline e explica como eles encontram o Hub.
- A página [Encerrar o acesso](/docs/security/end-access/) mostra como encerrar uma única credencial em vez de todas.
