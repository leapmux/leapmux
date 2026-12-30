---
title: "Resolver problemas de login e dados"
description: "Resolva problemas de senha recusada, chave de acesso que falha, erro no login com um provedor, aplicativo sem acesso, workspaces perdidos e Hub que não inicia."
type: docs
weight: 4
source_blob: 5d1cef14b6621d53266047d14f934d143535ac6a
---

Esta página ajuda quando você não consegue fazer login, quando um aplicativo perde o acesso ou quando há dados ausentes. Para algumas soluções, você precisa do administrador do Hub. O administrador roda os comandos `leapmux admin` em qualquer computador, como mostra a página [Administrar um Hub em execução](/docs/self-hosting/admin-cli/).

## O Hub recusa a minha senha {#the-hub-refuses-my-password}

A mensagem é `invalid credentials`. O Hub não informa se o erro está no nome de usuário ou na senha.

1. Verifique o nome de usuário. Ele tem apenas letras minúsculas, dígitos e hifens. Se você sempre fez login com uma chave de acesso ou com um provedor, a sua conta pode não ter senha. Faça login da mesma forma que antes.
2. Se a página mostrar **Can't sign in?**, clique nessa opção para [recuperar a sua conta](/docs/preferences/account/#recover-your-account) por e-mail.
3. Caso contrário, peça uma nova senha ao administrador. O administrador roda `leapmux admin user reset-password <user>`. Isso faz logout da sua conta em todos os lugares e exclui as suas chaves de acesso.

Se a mensagem for `too many attempts`, aguarde o tempo que ela indica.

Se nenhum administrador conseguir fazer login, use [`leapmux recover reset-password`](/docs/self-hosting/recover/#reset-a-password) no host do Hub. Não é necessário parar o Hub.

## Depois que faço login, a página de login aparece novamente {#after-i-sign-in-the-sign-in-page-appears-again}

A configuração `secure_cookies` está ativada, mas você abriu o Hub com `http://`. O navegador recusa o cookie. Abra o Hub com `https://`. Se ele não tiver HTTPS, configure um [proxy reverso](/docs/self-hosting/reverse-proxy/).

## O LeapMux pede que eu crie o primeiro administrador {#leapmux-asks-me-to-create-the-first-administrator}

A página “Welcome to LeapMux” significa que o Hub não tem nenhuma conta.

- **O Hub é novo:** Preencha o formulário. Essa conta é a do administrador, portanto faça isso antes que outras pessoas possam acessar o Hub.
- **O Hub já tinha contas:** Ele foi iniciado com um diretório de dados vazio. Não crie uma conta. Consulte [Meus workspaces e contas desapareceram após uma reinicialização](#my-workspaces-and-accounts-are-gone-after-a-restart).

## Não consigo criar uma conta {#i-cannot-create-an-account}

A página de login não tem o link **Sign Up**, ou a página informa “Sign-up disabled”. O cadastro fica desativado por padrão. O administrador executa uma destas ações:

- Cria uma conta para você: `leapmux admin user create <username>`.
- Abre o cadastro para todos: `leapmux admin settings set signup_enabled true`.

## O LeapMux mostra apenas “Verify Your Email” {#leapmux-shows-only-verify-your-email}

O Hub envia e-mails, portanto você deve confirmar o seu endereço antes de poder usar o LeapMux.

1. Procure o e-mail, inclusive na pasta de spam. O código vale por 30 minutos e por 5 tentativas.
2. Digite o código ou clique no link do e-mail.
3. Se o e-mail não chegar, clique em **Resend Code** após um minuto. Se mesmo assim ele não chegar, avise o administrador. As configurações de e-mail do Hub podem estar incorretas.

O administrador também pode confirmar o endereço: `leapmux admin user update <user> --email-verified true`.

## A opção de chave de acesso está ausente ou desativada {#the-passkey-option-is-missing-or-disabled}

| O que você vê | Motivo | Solução |
| --- | --- | --- |
| A opção **Passkey** está desativada e menciona uma página segura | O endereço começa com `http://`. | Abra o Hub com `https://` ou em `http://localhost`. |
| A opção **Passkey** não aparece, ou a mensagem é `origin is not allowed for passkey ceremonies` | Você abriu o Hub em um endereço diferente do que está em `public_url`. | Abra o Hub no endereço configurado. Se a configuração estiver incorreta, o administrador a corrige: `leapmux admin settings set public_url https://hub.example.com`. |
| A opção **Passkey** não aparece, e o endereço é um endereço IP | As chaves de acesso exigem um nome de host, e `127.0.0.1` também é um endereço IP. | Dê um nome de host ao Hub. No seu próprio computador, use `http://localhost:<port>`. |
| A opção **Passkey** não aparece no LeapMux Desktop | O aplicativo para desktop não pode usar chaves de acesso. | Clique em **Sign In with Your Browser**. |
| A opção **Passkey** não aparece no modo Solo | No modo Solo, o login é feito somente com a senha. | Use a senha. |

## Meu navegador não oferece a minha chave de acesso {#my-browser-does-not-offer-my-passkey}

Você clica em **Sign In with Passkey**, mas o seu navegador não mostra nenhuma chave de acesso para o Hub ou não mostra a da sua conta.

- **A chave de acesso está em outro dispositivo.** Na janela do seu navegador, escolha outro dispositivo, como o seu celular ou a sua chave de segurança.
- **A chave de acesso foi criada neste dispositivo ou nesta chave de segurança.** Ela pode ser uma chave de acesso que o navegador encontra somente depois que você digita um nome de usuário, e o LeapMux não solicita um. [Crie-a novamente](#create-a-passkey-again).

Se você não tem outra forma de fazer login, use **Can't sign in?** na página de login ou peça ao administrador que redefina a sua senha. As duas opções excluem as suas chaves de acesso.

### Criar uma chave de acesso novamente {#create-a-passkey-again}

1. Faça login de outra forma, por exemplo, com a sua senha.
2. Abra **Preferences → Account**. Em **Passkeys**, clique em **Remove** ao lado da chave de acesso antiga. Se ela for a sua única chave de acesso e você não tiver uma senha, o LeapMux pedirá uma nova senha nesta etapa.
3. Clique em **Add Passkey** e siga as etapas do seu navegador.

Se você pular a etapa 2, o LeapMux mostrará “This device or security key already has a passkey for your account” (este dispositivo ou esta chave de segurança já tem uma chave de acesso para a sua conta).

Quando o LeapMux mostra “This device or security key cannot create the passkey” (este dispositivo ou esta chave de segurança não pode criar a chave de acesso), o dispositivo não consegue armazenar uma chave de acesso ou não pede PIN, impressão digital nem reconhecimento facial. Defina um PIN para a chave de segurança ou use outro dispositivo.

## Minha chave de acesso não funciona mais {#my-passkey-does-not-work-any-more}

Se a mensagem for `the Hub did not accept this passkey`, primeiro tente novamente. O Hub dá a você cinco minutos para escolher a chave de acesso. Se a mensagem aparecer de novo, a sua conta não tem mais essa chave de acesso. Exclua-a no gerenciador de chaves de acesso do seu navegador ou do seu dispositivo, para que o navegador não a ofereça novamente.

A recuperação da conta e a redefinição da senha por um administrador excluem todas as chaves de acesso. Faça login com a nova senha e [adicione a chave de acesso novamente](/docs/preferences/account/#add-a-passkey).

Se você perdeu o dispositivo com a sua única chave de acesso, use **Can't sign in?** na página de login ou peça ao administrador que redefina a sua senha.

## O login com o GitHub, o Google ou outro provedor falha {#a-sign-in-with-github-google-or-another-provider-fails}

| O que você vê | Solução |
| --- | --- |
| O botão do provedor não aparece | O administrador verifica `leapmux admin idp list`. O provedor pode estar desativado, ou ninguém o adicionou. |
| `sign-up is disabled; no existing account linked to this identity` | Você não tem uma conta associada a essa identidade. O administrador [cria ou vincula uma](/docs/self-hosting/sign-in-providers/#if-something-goes-wrong). |
| `invalid or expired signup token` em **Complete Sign Up** | Você tem cinco minutos para escolher um nome de usuário. Comece novamente pela página de login. |
| `a different browser started this sign-in` | Conclua o login no navegador em que você o iniciou. |
| Uma página de erro do provedor sobre o endereço de redirecionamento | O administrador corrige [o endereço de callback](/docs/self-hosting/sign-in-providers/#the-provider-shows-an-error-about-the-redirect-address). |

Uma reinicialização do Hub encerra todos os logins que não foram concluídos. Comece novamente pela página de login.

## O LeapMux pede repetidamente que eu confirme a minha identidade {#leapmux-asks-again-and-again-to-verify-my-identity}

O LeapMux pede a confirmação antes de uma ação sensível, e uma resposta vale por {{< duration elevation-window >}}. Se ele não aceitar nenhuma resposta, a sua conta não tem nenhum meio de confirmar a identidade.

- **“This account has nothing to verify with yet” (esta conta ainda não tem um meio de confirmação):** Faça logout e, depois, login novamente. Em até {{< duration fresh-authentication-window >}}, abra **Preferences → Account** e defina uma senha. O seu endereço de e-mail deve estar verificado, ou a sua conta deve ter um provedor vinculado.
- **“Your passkey is the only thing this account can verify with” (a sua chave de acesso é o único meio de confirmação desta conta):** A página do LeapMux que você abriu não pode usar chaves de acesso. Siga a tabela em [A opção de chave de acesso está ausente ou desativada](#the-passkey-option-is-missing-or-disabled). Um provedor vinculado não ajuda enquanto você tiver uma chave de acesso.

## O `leapmux auth login` abre uma página que não carrega {#leapmux-auth-login-opens-a-page-that-does-not-load}

O navegador deste computador deve conseguir acessar o endereço que você informou com `--hub`. Abra esse endereço no navegador. Se ele também não carregar ali, verifique o endereço e a sua VPN.

Se o computador não tiver um navegador, faça login com um código. Você digita o código em um navegador de outro dispositivo:

```bash
leapmux auth login --hub https://hub.example.com --device-code
```

Se o endereço mostrado para a página do código estiver errado, por exemplo, `http://localhost:4327/oauth/device`, o Hub não conhece o próprio endereço público. O administrador corrige esse endereço, o que também ajuda outros aplicativos que não conseguem encontrar o Hub:

```bash
leapmux admin settings set public_url https://hub.example.com
```

## Um aplicativo ou um comando não tem permissão {#an-app-or-a-command-has-no-permission}

A mensagem é `this app was not granted the ... permission` ou `permission_denied`.

**Para o comando `leapmux`,** faça login novamente e liste todas as permissões de que você precisa. O novo login substitui o anterior, portanto liste também as permissões que você já tinha. O comando `leapmux auth status` mostra quais são.

```bash
leapmux auth login --hub <url> --scope "<permissions>"
```

**Para outro aplicativo,** consulte as permissões dele em **Preferences → Apps → Connected apps**. Em seguida, inicie novamente o login do aplicativo e conceda a permissão ausente.

- Uma permissão que começa com `admin:` não tem efeito em uma conta que não é de administrador.
- `the application owner disabled identity verification for this credential` significa que esse aplicativo não pode executar ações sensíveis. O proprietário do aplicativo pode [permitir isso](/docs/self-hosting/app-authorization/#let-an-app-ask-for-elevation). No caso de um aplicativo para todo o Hub, o proprietário é um administrador.
- `this credential cannot verify your identity` significa que um aplicativo, um token para um script ou uma aba não pode executar essa ação. Execute-a no navegador ou em um terminal fora do LeapMux, depois de `leapmux auth login`.
- Um comando em uma aba do LeapMux [tem menos permissões](/docs/cli/inside-a-tab/) do que o mesmo comando no seu próprio terminal.

## Um aplicativo perdeu o acesso (`invalid_grant`) {#an-app-lost-its-access-invalid_grant}

Permita o acesso do aplicativo novamente. O texto depois de `invalid_grant` informa o motivo:

| Texto | Motivo |
| --- | --- |
| `token revoked` | Alguém desconectou o aplicativo, um administrador o descontinuou, a senha da conta foi alterada ou o aplicativo não renovou o acesso por {{< duration refresh-token >}}. |
| `refresh reuse detected; token revoked` | Dois programas usaram a mesma credencial, por exemplo, um arquivo de credenciais copiado. Se você não o copiou, outra pessoa o copiou. Faça um login próprio em cada computador. |
| `this credential reached its maximum lifetime` | O acesso foi concedido há {{< duration absolute-cap >}}. |
| `code expired or already consumed` | O login demorou mais de {{< duration authorization-code-ttl >}}, ou um programa usou o código duas vezes. |

## Um aplicativo não consegue se registrar por conta própria (`403`) {#an-app-cannot-register-itself-403}

`/oauth/register` responde `403` porque o Hub não permite que programas se registrem por conta própria. [Registre o aplicativo manualmente](/docs/preferences/account/#register-your-own-app) ou peça ao administrador que [permita isso](/docs/self-hosting/app-authorization/#let-apps-register-themselves).

## Meus workspaces e contas desapareceram após uma reinicialização {#my-workspaces-and-accounts-are-gone-after-a-restart}

O Hub foi iniciado com outro diretório de dados, ou um contêiner perdeu os dados. Muitas vezes, os dados antigos ainda existem.

1. Pare o Hub e não crie contas no Hub vazio.
2. Encontre o diretório de dados que o Hub usa agora. O `leapmux daemon hub status` mostra comandos que contêm esse diretório depois de `--data-dir`. No caso de um contêiner, `docker inspect <container>` mostra os volumes.
3. Inicie o Hub novamente com o diretório antigo: o mesmo `--data-dir`, o mesmo arquivo de configuração ou o mesmo volume.

Um contêiner mantém os dados somente em um volume. A página [Rodar em um contêiner](/docs/self-hosting/containers/) mostra quais caminhos precisam de um. As conversas e os terminais ficam no Worker, portanto um Worker em um contêiner também precisa de um volume.

## O Hub não inicia após uma restauração {#the-hub-does-not-start-after-a-restore}

O log do Hub mostra o motivo:

- `encryption key file ... is missing, but the database already contains encrypted data`: O arquivo `encryption.key` não está no local esperado.
- `verify keyring: ...`: O arquivo `encryption.key` não pertence a este banco de dados.
- `another Hub is already running`: O backup tem menos de 30 segundos. Aguarde e inicie o Hub novamente.

No caso das duas primeiras mensagens, restaure o arquivo de chaves correto. O Hub não alterou os dados criptografados.

1. Obtenha o `encryption.key` do mesmo backup que contém o banco de dados.
2. Coloque-o no diretório de dados do Hub ou no caminho definido em `encryption_key_path`. No modo Solo, esse diretório é `hub/`, dentro do diretório de dados.
3. Inicie o Hub.

**Se não existir nenhuma cópia da chave,** ninguém pode ler os dados criptografados deste banco de dados, e o Hub não inicia com ele. Mova o banco de dados antigo para outro local e inicie o Hub com um banco de dados vazio. Crie as contas novamente. Pare cada Worker, exclua `credentials.json` do diretório de dados dele e [registre-o novamente](/docs/machines/outbound-worker/). Os workspaces e as abas antigos não voltam, e a memória compartilhada das contas antigas também não. Um usuário que tenha [um arquivo exportado da memória](/docs/workspace/shared-memory/#keep-a-backup) pode importá-lo.

## O armazenamento local do navegador ou do aplicativo está corrompido {#local-browser-or-app-storage-is-corrupted}

Quando o armazenamento local do IndexedDB está corrompido, preferências deste dispositivo, rascunhos ou conteúdo em cache podem parar de carregar. Seus workspaces no Hub, agentes em execução e terminais permanecem intactos.

Isso exclui os dados somente locais de todas as contas neste navegador ou no LeapMux Desktop, incluindo rascunhos de mensagens não enviadas, rascunhos de abas, histórico de abas fechadas, preferências definidas só para este dispositivo, layout da barra lateral e vínculos de uso entre Workers. O título de um novo workspace também se perde se nenhum Worker ainda o tiver. O LeapMux lê os outros títulos dos seus Workers novamente.

1. Clique no botão **Menu** (☰) e escolha **Troubleshooting…** (no macOS com o LeapMux Desktop, você também pode abrir **LeapMux Desktop → Troubleshooting…**).
2. Deixe a opção **Also delete trusted Worker keys** desmarcada, a menos que o próprio armazenamento de chaves de Workers confiáveis esteja danificado. Marcar essa opção exclui as chaves de Workers confiáveis, fazendo com que o LeapMux confie em cada Worker novamente no primeiro contato.
3. Clique em **Reset Local Storage** e clique novamente para confirmar.

O LeapMux exclui os próprios bancos de dados IndexedDB locais e recarrega a janela. Se outra aba ou janela bloquear a exclusão, feche as outras abas do LeapMux e tente novamente.

## Páginas relacionadas {#related}

- A página [Conta e aplicativos conectados](/docs/preferences/account/) mostra o procedimento normal para cada uma dessas tarefas.
- Os comandos da página [Recuperar o acesso](/docs/self-hosting/recover/) funcionam sem login.
- A página [Criptografia e dados](/docs/security/encryption-and-data/) explica o `encryption.key`.
- A página [Solução de problemas](/docs/troubleshooting/) contém os outros sintomas e mostra como relatar um problema.
