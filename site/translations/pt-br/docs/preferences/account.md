---
title: "Conta e aplicativos conectados"
description: "Faça login no LeapMux, adicione uma chave de acesso, mude a senha ou o e-mail, recupere a sua conta e controle quais aplicativos podem usá-la."
type: docs
weight: 3
source_blob: 168a53db1ab5161761d7547e29bb7e4a33cd7c94
---

Esta página mostra como fazer login, como proteger e recuperar a sua conta e como controlar os aplicativos que podem usá-la.

Uma conta é privada. Ninguém mais pode abrir os seus workspaces, agentes ou terminais, e você não pode compartilhá-los com outra conta.

## Qual conta você usa {#which-account-you-use}

| Como você roda o LeapMux | A sua conta | Login |
| --- | --- | --- |
| LeapMux Desktop no modo Solo | `solo`, que existe desde o início | Você não faz login. |
| Um navegador com o `leapmux up` | `solo`, que existe desde o início | Você escolhe a senha no primeiro acesso. |
| Um Hub que alguém mantém para uma equipe | A sua própria conta | Você usa uma senha, uma chave de acesso ou um provedor, como o GitHub. |

Um Hub é o servidor que conecta os seus navegadores às suas máquinas.

No modo Solo, **Preferences → Account** mostra somente **Password**, **Recovery Key** e **Sessions**. As seções desta página sobre e-mail, chaves de acesso e recuperação de uma conta se aplicam a um Hub para uma equipe. Se você esquecer a senha da conta `solo`, consulte [Recuperar o acesso](/docs/self-hosting/recover/).

## Fazer login {#sign-in}

{{< screenshot src="login-page" alt="Página de login com a escolha entre Password e Passkey, o campo Username, o campo Password e o botão de login" caption="A página de login de um Hub." >}}

1. Abra o endereço do seu Hub.
2. Escolha **Password** ou **Passkey**. Quando o seu Hub oferece um provedor, como o GitHub ou o Google, você pode usar o botão dele na parte superior em vez disso.
3. Com uma senha, digite o seu nome de usuário e a sua senha e clique em **Sign In**. Com uma chave de acesso, clique em **Sign In with Passkey** e escolha a chave de acesso no seu navegador. Nesse caso, você não precisa de um nome de usuário, porque uma chave de acesso pertence a uma única conta.

No LeapMux Desktop, clique em **Sign In with Your Browser**. O seu navegador da web é aberto para o login, e depois você volta ao aplicativo.

O seu login permanece ativo enquanto você usar o LeapMux pelo menos uma vez a cada 7 dias. O administrador do Hub pode mudar esse período. Você também pode [encerrar a sessão de outro dispositivo](#sign-out-another-device).

Para fazer logout, clique no botão **Menu** (☰) e escolha **Log Out…**. O LeapMux pergunta se deve também [excluir os seus dados deste navegador](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out), o que é útil em um computador compartilhado. Uma mensagem não enviada existe somente neste navegador; portanto, ela se perde com a exclusão.

### Criar uma conta {#create-an-account}

O link **Sign Up** aparece na página de login somente quando o administrador permite. Caso contrário, peça uma conta ao administrador.

- **Username:** de 1 a 32 caracteres. Use as letras de `a` a `z`, os números de `0` a `9` e hífens isolados entre eles. Os nomes `solo` e `admin` são reservados.
- **Password:** de 8 a 128 caracteres. Espaços são permitidos, por isso uma frase funciona bem. Letras fora do ASCII, como `é`, não são permitidas.

Quando o Hub pode enviar e-mails, ele envia a você um código de 6 caracteres. Digite o código ou clique no link do e-mail. Até lá, você não pode usar o LeapMux. O código é válido por 30 minutos e permite 5 tentativas incorretas. Para receber um novo, clique em **Resend Code** depois de um minuto.

## Adicionar uma chave de acesso {#add-a-passkey}

Uma chave de acesso permite que você faça login com a sua impressão digital, o seu rosto ou uma chave de segurança em vez de uma senha.

1. Abra **Preferences → Account** no seu navegador da web.
2. Em **Passkeys**, clique em **Add Passkey**.
3. Dê um nome à chave de acesso, como `Work laptop`, e clique em **Continue**.
4. Siga as etapas do seu navegador. Depois disso, a nova chave de acesso aparece na lista.

Quando você faz login, o seu navegador mostra o nome de usuário ao lado de cada chave de acesso. Se ele não oferecer a sua chave de acesso, consulte [Meu navegador não oferece a minha chave de acesso](/docs/troubleshooting/auth-and-data/#my-browser-does-not-offer-my-passkey).

As chaves de acesso funcionam somente em um navegador da web, e somente quando o endereço do Hub tem um nome e usa HTTPS. Um endereço como `https://192.168.1.20` não pode usar chaves de acesso. `http://localhost` pode. No LeapMux Desktop, clique em **Open in Browser** para continuar no seu navegador.

**Disable Passkey Sign-In** remove todas as suas chaves de acesso. Quando você remove a sua última chave de acesso e não tem uma senha, o LeapMux pede que você defina uma senha primeiro.

## Mudar a sua senha, o seu e-mail ou o seu nome {#change-your-password-email-or-name}

{{< screenshot src="preferences-account" alt="Categoria Account de Preferences. Um aviso na parte superior informa que a sessão está verificada e tem um botão End Now. Abaixo dele estão a seção Profile e a seção do endereço de e-mail." caption="Preferences → Account em um Hub com login." >}}

Abra **Preferences → Account**.

- **Profile:** Mude o seu nome de usuário ou o seu nome de exibição e clique em **Save Profile**.
- **Email:** Digite o novo endereço e clique em **Change Email**. Quando o Hub pode enviar e-mails, o seu endereço antigo permanece até você confirmar o novo. O endereço de um administrador muda imediatamente; por isso, [confirme-o](#confirm-your-email-address) em seguida.
- **Password:** Digite a nova senha e clique em **Change Password**. Se a sua conta ainda não tem uma senha, o botão é **Set Password**. Este navegador permanece com o login ativo. As sessões de todos os seus outros navegadores e aplicativos para desktop são encerradas, e todos os aplicativos conectados precisam pedir acesso novamente.
- **Linked accounts:** Veja os provedores com os quais você faz login e clique em **Unlink** para remover um deles. Você não pode remover a sua única forma de fazer login; por isso, defina uma senha primeiro. Não é possível adicionar um provedor aqui.

O LeapMux pede que você confirme a sua identidade antes de uma alteração sensível. Ele não pede novamente durante {{< duration elevation-window >}}. Para encerrar esse período antes do fim, por exemplo, em um computador compartilhado, clique em **End Now** na parte superior da página. A página [Login e elevação](/docs/security/authentication/) contém as regras exatas.

### Confirmar o seu endereço de e-mail {#confirm-your-email-address}

Você pode recuperar a sua conta somente por meio de um endereço confirmado. **Preferences → Account** mostra `verified` ou `unverified` ao lado do seu endereço. Quando mostrar `unverified` e o Hub puder enviar e-mails, confirme o endereço:

1. No LeapMux Desktop, clique em **Open in Browser** abaixo do endereço. Em um navegador da web, continue na etapa 2.
2. Clique em **Resend Code**. O Hub envia um código para o endereço.
3. Se **Enter the Code** aparecer, clique nele. Depois, digite o código e clique em **Verify**.

## Salvar a sua Recovery Key {#save-your-recovery-key}

Os seus dispositivos criptografam os títulos dos seus workspaces, e o Hub armazena somente os títulos criptografados. Quando você faz login em um novo dispositivo, ele recebe de um dos seus Workers a chave dos títulos, que permite abri-los. A Recovery Key (chave de recuperação) é uma cópia da chave dos títulos para o caso de nenhum Worker estar disponível.

1. Abra **Preferences → Account**.
2. Em **Recovery Key**, clique em **Download Recovery Key**. O seu navegador salva o arquivo `leapmux-recovery-key.txt`.
3. Guarde o arquivo em um lugar seguro, por exemplo, em um gerenciador de senhas. O LeapMux não pode restaurá-lo.

A Recovery Key abre somente os títulos. Ela não é uma senha, portanto ninguém pode fazer login com ela, e ela também não [recupera a sua conta](#recover-your-account). No entanto, quem tem o arquivo e os dados do Hub pode ler os seus títulos.

**Download Recovery Key** fica desativado até que a sua conta tenha um workspace. O botão também fica desativado em um dispositivo que não tem a chave atual dos títulos.

Quando você remove um Worker e ainda resta outro, um dos seus dispositivos cria uma [nova chave dos títulos](/docs/self-hosting/managing-workers/#remove-a-worker), para que o Worker removido não consiga ler novos títulos. O navegador com o qual você baixou a Recovery Key passa a mostrar um aviso acima dos botões. Baixe a Recovery Key novamente e exclua o arquivo antigo.

### Um dispositivo não consegue ler os títulos {#a-device-cannot-read-the-titles}

Quando um dispositivo não tem a chave dos títulos, a barra lateral mostra **Locked workspace** (workspace bloqueado) no lugar de um título, além de um aviso acima da lista. Você ainda pode abrir esses workspaces e usar as abas deles. Não é possível criar nem renomear um workspace nesse dispositivo.

- **Inicie um dos seus Workers.** Esse Worker envia a chave dos títulos ao dispositivo, e os títulos aparecem.
- **Nenhum Worker pode ser iniciado:** Clique em **Import Recovery Key…** no aviso. Copie a linha inteira do seu arquivo para a caixa e clique em **Import**.
- **Você também perdeu a Recovery Key:** Clique em **Start Over…**. O LeapMux cria uma nova chave dos títulos, e você pode criar e renomear workspaces novamente.

{{< callout type="warning" >}}
Depois de **Start Over**, você não consegue ler os títulos dos seus workspaces existentes, a menos que um Worker que ainda tenha a chave antiga dos títulos se conecte novamente. Os workspaces e as abas deles são mantidos, e você pode renomear os workspaces.
{{< /callout >}}

O aviso também pode informar que o seu dispositivo tem uma chave mais antiga. Isso acontece quando outro dispositivo criou uma nova chave dos títulos (por exemplo, depois que você removeu um Worker) ou quando você importou uma Recovery Key antiga. Inicie um Worker ou importe a sua Recovery Key atual.

Na linha de comando, `leapmux workspace recovery-key export --output <file>` grava a Recovery Key em um arquivo, e `leapmux workspace recovery-key import <file>` a lê. `leapmux workspace recovery-key start-over --yes` faz o mesmo que **Start Over…**.

## Encerrar a sessão de outro dispositivo {#sign-out-another-device}

Abra **Preferences → Account**. **Sessions** mostra cada navegador e cada LeapMux Desktop com login ativo na sua conta. Para cada um, você vê quando ele foi usado pela última vez, quando o login foi feito, quando a sessão termina se não for mais usada e o endereço de onde o login foi feito. O rótulo **This session** mostra a sessão que você usa agora.

- **Sign Out** encerra uma sessão.
- **Sign Out All Others** encerra todas as sessões, exceto a sua. Os seus aplicativos conectados mantêm o acesso.

Depois que você confirma, a sessão termina imediatamente. O LeapMux não pede a sua senha aqui. Os agentes nas suas outras máquinas continuam em execução. Na linha de comando, `leapmux auth sessions` mostra a lista, e `leapmux auth revoke-session <session>` encerra uma sessão.

Alguém que tenha a sua senha, ou uma chave de acesso nesse dispositivo, pode fazer login novamente. Se um dispositivo foi roubado, siga as etapas em [Encerrar o acesso](/docs/security/end-access/).

No modo Solo, a lista mostra os navegadores e celulares que fizeram login pela rede. O LeapMux Desktop no mesmo computador não está na lista, porque não precisa de login.

## Recuperar a sua conta {#recover-your-account}

Você pode recuperar a sua conta depois de perder a senha, a chave de acesso ou o provedor. O Hub precisa ser capaz de enviar e-mails, e a sua conta precisa de um endereço com o rótulo `verified` em **Preferences → Account**. Se o rótulo for `unverified`, [confirme o endereço](#confirm-your-email-address) agora.

{{< callout type="warning" >}}
Uma recuperação remove todas as suas chaves de acesso, encerra as sessões de todos os seus navegadores e encerra o acesso de todos os aplicativos conectados. Se você escolher uma nova chave de acesso em vez de uma nova senha, a recuperação também remove a sua senha antiga. Os provedores vinculados permanecem.
{{< /callout >}}

1. Na página de login, clique em **Can't sign in?**.
2. Digite o seu endereço de e-mail ou o seu nome de usuário e clique em **Send Recovery Link**.
3. Abra o link do e-mail em até uma hora. O link funciona uma única vez.
4. Defina uma nova senha ou adicione uma nova chave de acesso.

A página mostra a mesma mensagem quando nenhuma conta corresponde ao que você digitou; portanto, confira a digitação se nenhum e-mail chegar. Quando o link **Can't sign in?** não existir, ou o seu endereço não estiver confirmado, peça ao administrador que redefina a sua senha.

## Aplicativos conectados {#connected-apps}

Um aplicativo conectado é um programa que pode usar a sua conta sem a sua senha, como o comando `leapmux` depois de `leapmux auth login`. Um aplicativo recebe somente as permissões que você concede, inclusive no modo Solo. O LeapMux Desktop não é um aplicativo conectado, porque faz login como um navegador.

### Decidir se um aplicativo deve ter acesso {#decide-whether-to-allow-an-app}

{{< screenshot src="oauth-consent" alt="Página Authorize an unverified app? para um aplicativo com o nome Deploy Bot. Ela mostra um aviso vermelho, a conta, o endereço para o qual o aplicativo retorna e uma lista de permissões com marcas de seleção. Os botões são Deny e Allow." caption="As permissões marcadas são as que o aplicativo pede." >}}

Quando um programa pede acesso, o seu Hub mostra esta página no navegador. Verifique três pontos antes de clicar em **Allow**. Quando o programa fornece um código para você digitar, a página tem o título “Authorize an app” (Autorizar um aplicativo), e o botão é **Authorize**.

1. **Foi você quem iniciou isto?** Se não foi, clique em **Deny**. O título “Authorize an unverified app?” (Autorizar um aplicativo não verificado?) significa que nenhum administrador verificou o aplicativo.
2. **A conta é sua?** Verifique também se você conhece o endereço para o qual o aplicativo retorna.
3. **O aplicativo precisa dessas permissões?** As desta tabela dão a um aplicativo controle sobre as suas máquinas.

| Permissão | O que o aplicativo pode fazer |
| --- | --- |
| `terminal:write` | Abrir terminais e rodar qualquer comando. Inclui `terminal:read` e `worker:exec`. |
| `worker:exec` | Rodar qualquer programa sem um terminal. |
| `agent:write` | Enviar prompts aos seus agentes e responder às solicitações de aprovação deles. Com isso, um agente pode rodar comandos para o aplicativo. |
| `file:write` | Criar e substituir arquivos. Inclui `file:read`. |
| `browser:write` | Agir nas suas abas de navegador e assumir o controle delas. |
| `tunnel:open` | Acessar qualquer serviço na rede da sua máquina. |

Um aplicativo com `account:write` pode mudar o seu perfil e as configurações da sua conta. Ele também pode mudar a sua senha, mas somente quando você confirma isso no navegador. Consulte [O que um aplicativo nunca pode fazer](/docs/security/authentication/#what-an-app-can-never-do).

As permissões que começam com `admin:` controlam o Hub inteiro. Somente um administrador pode concedê-las.

Quando o seu endereço de e-mail está confirmado, o Hub envia um e-mail a você sempre que um aplicativo obtém acesso.

### Encerrar o acesso de um aplicativo {#end-the-access-of-an-app}

Abra **Preferences → Apps**. **Connected apps** mostra cada aplicativo e, abaixo dele, as máquinas em que ele roda. Para cada máquina, você vê um nome, as permissões, o último uso e a data em que você a adicionou. O comando `leapmux` usa o sistema operacional como nome, a menos que você tenha rodado `leapmux auth login` com `--device-name`. Quando duas máquinas têm o mesmo nome, as datas permitem distingui-las.

- **Revoke** encerra o acesso a partir de uma máquina. O aplicativo continua funcionando nas suas outras máquinas.
- **Disconnect** encerra o acesso do aplicativo a partir de todas as máquinas.

Uma caixa de diálogo pede confirmação e, depois disso, o acesso termina imediatamente. O LeapMux não pede a sua senha aqui. `leapmux auth credentials` mostra a mesma lista em um terminal.

Se você perdeu um dispositivo, isso não é suficiente, porque o [login do navegador dele permanece ativo](#sign-out-another-device). A página [Encerrar o acesso](/docs/security/end-access/) contém as etapas para um dispositivo roubado.

### Registrar o seu próprio aplicativo {#register-your-own-app}

Você registra um aplicativo quando escreve um programa que pede às pessoas acesso à conta delas no LeapMux. Um script seu não precisa de registro: use o comando `leapmux`.

{{< screenshot src="preferences-apps" alt="Categoria Apps de Preferences com uma lista vazia de aplicativos conectados e três aplicativos integrados com as permissões deles em App registrations" caption="Preferences → Apps, como aparece para um administrador." >}}

1. Abra **Preferences → Apps**.
2. Em **App registrations**, clique em **Register an App**.
3. Digite um nome, os endereços exatos para os quais o aplicativo pode retornar e as permissões que ele pode pedir. Quando uma permissão inclui outra, o formulário seleciona as duas.
4. Escolha o tipo do aplicativo. **Public** se destina a um programa que as pessoas instalam. **Confidential** se destina a um servidor que consegue guardar um segredo.
5. Clique em **Register**. No caso de um aplicativo Confidential, copie o segredo agora. O Hub não pode mostrá-lo novamente.

Somente você pode ver e usar o aplicativo. Um administrador pode registrar um aplicativo para todas as pessoas do Hub.

Você pode editar as permissões mais tarde. O LeapMux retira imediatamente uma permissão removida e pergunta novamente a cada usuário antes de conceder uma nova. **Retire** encerra o aplicativo e todo o acesso que ele tem.

A página [Criar um aplicativo integrado ao LeapMux](/docs/guides/build-an-app/) continua com a primeira chamada ao Hub.

## Páginas relacionadas {#related}

- A página [Usar a linha de comando](/docs/cli/cli-guide/) mostra como fazer login a partir de um terminal.
- A página [Login e elevação](/docs/security/authentication/) explica por quanto tempo um login permanece ativo.
- A página [Autorização de aplicativos](/docs/self-hosting/app-authorization/) explica aos administradores as regras para aplicativos.
