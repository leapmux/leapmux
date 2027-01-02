---
title: "Onglets de navigateur"
description: "Ouvrez une page web à côté de vos agents, utilisez-la ou regardez un agent le faire, posez une question sur un élément et authentifiez-vous pour un agent."
type: docs
weight: 10
source_blob: 3309393a318b16b62bbccb1747304fd614d5d952
---

Un **onglet de navigateur** affiche une page web en direct à côté de vos agents. Vous et vos agents partagez la page : l’un la contrôle, l’autre observe. Le navigateur s’exécute sur la machine de votre agent : `localhost` désigne donc cette machine. Le serveur de développement d’un agent s’ouvre sans tunnel, même sur une machine distante.

Cette page décrit ce que vous pouvez faire vous-même à l’écran. Les agents utilisent des commandes, que décrit la page [Laisser un agent utiliser le navigateur](/docs/cli/agent-browser/). Pour choisir ou restreindre le navigateur d’une machine, consultez la page [Navigateur sur un Worker](/docs/self-hosting/worker-browser/).

## Ouvrir une page {#open-a-page}

1. Sélectionnez l’onglet de l’agent dont vous souhaitez voir la page. Le nouvel onglet de navigateur utilise la même machine et le même dossier.
2. Cliquez sur **New Browser** (un globe) dans la [barre d’onglets](/docs/workspace/open-a-tab/), ou appuyez sur `⇧⌘B` / `Ctrl+Shift+B`.
3. Saisissez une adresse dans **URL**, par exemple `localhost:5173`.
4. Cliquez sur **Open**.

La page apparaît dans l’onglet. Une ligne au-dessus de la page indique **You control this browser. Agents wait.** (Vous contrôlez ce navigateur. Les agents attendent.)

Le premier onglet de navigateur sur une machine met plus de temps à s’ouvrir, car LeapMux télécharge un navigateur d’environ 200 Mo. Il n’utilise jamais votre propre Chrome : un onglet de navigateur ne dispose donc ni de vos extensions ni de vos sessions ouvertes sur les sites.

Si vous ne connaissez pas le port, laissez le champ **URL** vide. La page vide répertorie les serveurs de développement en cours d’exécution sur la machine, avec l’agent ou le terminal qui exécute chacun d’eux. Cliquez sur un serveur pour l’ouvrir.

L’adresse peut être un port, un hôte ou une URL complète. Sans `http://` ni `https://`, LeapMux utilise `http://` pour un port, `localhost`, une adresse IP privée et un nom sans point, comme `devbox`. Il utilise `https://` pour tout autre hôte. Un onglet de navigateur n’ouvre que les adresses `http://` et `https://` et la page vide `about:blank` : il ne peut donc pas ouvrir un fichier avec `file://`.

## Utiliser la page {#use-the-page}

Lorsque vous contrôlez l’onglet, la page reçoit vos clics et vos frappes, et le copier-coller utilise votre propre presse-papiers.

- **Plusieurs pages :** un onglet de navigateur contient jusqu’à 16 pages. Un lien qui ouvre une nouvelle fenêtre ajoute une page. Passez d’une page à l’autre dans le menu **Pages**, qui affiche la page actuelle, par exemple `p1`.
- **Revenir en arrière et avancer :** lorsqu’un onglet de navigateur a le focus, **Go Back** et **Go Forward** parcourent d’abord l’historique propre à la page, puis poursuivent dans votre [historique de navigation LeapMux](/docs/workspace/tabs/#navigate-back-and-forward).
- **Tester une mise en page pour téléphone :** ouvrez **Viewport Size** et choisissez **390 × 844**. **Fit to Pane** adapte de nouveau la page à la taille de la tuile.
- **Deux comptes à la fois :** chaque onglet de navigateur éphémère a ses propres cookies. Connectez-vous à un compte différent dans chaque onglet, ou utilisez un profil persistant comme indiqué ci-dessous.
- **Fichiers :** lorsque la page demande un fichier, choisissez-en un avec **From this device** ou **From Artifacts**. Vous pouvez fournir au maximum 8 fichiers à la fois et 15 Mio au total.
- **Sur un téléphone :** appuyez sur un champ de texte pour écrire. Si le clavier ne s’ouvre pas, appuyez sur **Show Keyboard**. Le zoom par pincement n’est pas disponible dans la page. **Select Element**, **Activity** et **Record** se trouvent dans le menu **More** (`⋯`).

## Prendre et rendre le contrôle {#take-control-and-hand-it-back}

La ligne au-dessus de la page indique qui contrôle l’onglet.

| La ligne indique | Actions possibles |
| --- | --- |
| **Agents control this browser** | Observez. La page ignore vos clics et vos frappes. |
| **You control this browser. Agents wait.** | Utilisez la page. Un agent ne peut ni cliquer, ni saisir de texte, ni ouvrir une adresse. |

{{< screenshot src="browser-tab-agent-control" alt="Un onglet de navigateur avec la page des paramètres d’une application de facturation. La barre d’outils est désactivée, et la ligne au-dessus de la page indique « Agents control this browser » à côté du bouton qui permet de prendre le contrôle." caption="Un agent contrôle cet onglet. Vous observez jusqu’à ce que vous preniez le contrôle." >}}

Un onglet ouvert par un agent est d’abord sous le contrôle des agents. Un onglet que vous ouvrez est d’abord sous le vôtre.

- **Take Control** prend effet immédiatement. Ce bouton annule l’action que l’agent exécute à ce moment, et l’agent reçoit une erreur.
- **Hand Back** permet aux agents de continuer.
- **To:** sélectionne un agent. Ses commandes utilisent cet onglet par défaut, et il reçoit les éléments que vous sélectionnez.

Lorsque vous contrôlez la page, un agent peut tout de même la lire, faire des captures d’écran et enregistrer l’onglet.

## Poser une question sur un élément {#ask-about-an-element}

Désignez une partie de la page au lieu de la décrire. La page [Désigner un élément de page pour le corriger](/docs/guides/fix-a-page-element/) présente un exemple complet.

1. Cliquez sur **Select Element** (un réticule) dans la barre d’outils, ou appuyez sur `⇧⌘E` / `Ctrl+Shift+E`. Si un agent contrôle l’onglet, LeapMux prend le contrôle pour vous et le rend après votre clic.
2. Cliquez sur l’élément dans la page. Sur un écran tactile, appuyez sur l’élément, puis sur **Use This Element**. Appuyez sur `Esc` pour annuler.
3. Écrivez votre question ou votre demande dans la zone **Element**, et choisissez l’agent dans **To:**.
4. Cliquez sur **Send**. L’onglet de l’agent s’ouvre. Lorsque l’agent travaille, deux autres boutons remplacent **Send** : **Queue** envoie l’élément après le tour en cours, et **Steer** l’ajoute au tour en cours.
5. Si vous contrôlez l’onglet, cliquez sur **Hand Back** lorsque l’agent a besoin de la page.

{{< screenshot src="browser-pick-popover" alt="La zone Element au-dessus d’un bouton Save sélectionné. Elle affiche le rôle et le nom du bouton, son fichier et sa ligne source, une image du bouton, une note, le menu To et le bouton Send." caption="La zone affiche l’élément, sa ligne source et une image. L’agent les reçoit avec votre note." >}}

L’agent reçoit aussi l’adresse de la page, les styles et le HTML de l’élément, ainsi que les erreurs récentes. Il ne reçoit l’image que s’il accepte les images.

Pour poser une question sur l’élément sans envoyer de message à l’agent, cliquez sur **Ask in Side Chat…** en haut de la zone. La zone se ferme, et votre note devient la question. Une [discussion parallèle](/docs/agents/side-chats/) ne reçoit pas l’image.

La ligne source nécessite une version de développement de la page, et certains frameworks nécessitent un plugin. Consultez la section [Dans quels cas la ligne source apparaît](/docs/guides/fix-a-page-element/#when-the-source-line-appears).

## S’authentifier pour un agent {#sign-in-for-an-agent}

Un agent peut vous demander d’effectuer une étape qu’il ne peut pas réaliser lui-même, comme une authentification ou un captcha.

{{< callout type="warning" >}}
**Un agent peut lire le mot de passe que vous envoyez.** LeapMux ne masque les mots de passe qu’à certains endroits, comme le texte d’un champ de mot de passe. Il ne masque pas les données envoyées par une requête, et votre requête d’authentification contient souvent votre mot de passe. Un agent peut la lire, même lorsque vous contrôlez l’onglet. Une fois que vous avez rendu le contrôle de l’onglet, l’agent utilise le site en votre nom et peut lire votre session. Connectez-vous uniquement avec un compte que vous acceptez de confier à l’agent, comme un compte de test.
{{< /callout >}}

1. LeapMux vous avertit que l’agent vous demande de prendre le contrôle d’un onglet de navigateur. Ouvrez l’onglet. La ligne au-dessus de la page affiche la demande de l’agent.
2. Connectez-vous à votre compte dans la page.
3. Cliquez sur **Hand Back**.

## Observer, enregistrer et conserver {#watch-record-and-save}

- **Activity** répertorie ce que les agents ont fait dans cet onglet. Vos propres actions n’y figurent pas.
- **Record** enregistre l’onglet jusqu’à ce que vous cliquiez de nouveau sur ce bouton. Lorsque vous redimensionnez la page pendant un enregistrement, celui-ci conserve la taille de sa première image, avec des bandes noires. Ouvrez **Activity** pour lire un enregistrement. Les enregistrements d’une machine se partagent 500 Mo. Lorsque l’espace est plein, LeapMux supprime les anciens enregistrements, en commençant par ceux des agents.
- **Downloads** apparaît lorsqu’une page a téléchargé un fichier. Choisissez un fichier pour l’enregistrer sur votre appareil.
- **More** (`⋯`) enregistre la page sous forme d’[artefact](/docs/workspace/artifacts/) : une capture d’écran, un rapport avec des captures d’écran en trois tailles ou un rapport de diagnostic. Le rapport de diagnostic contient une capture d’écran, les erreurs de la console, les requêtes et l’activité.

Lorsque vous fermez l’onglet de navigateur, LeapMux supprime les enregistrements et les téléchargements de cet onglet. Les artefacts sont conservés.

### Observer dans une fenêtre distincte {#watch-in-a-separate-window}

Lorsque le navigateur s’exécute sur votre propre Mac, cliquez sur **Open in Window** dans la barre d’outils pour voir la page dans sa propre fenêtre. Lorsqu’un agent contrôle l’onglet, la fenêtre ignore vos clics et vos frappes. Pour masquer la fenêtre, cliquez sur **Hide Window**. Ne fermez pas la fenêtre elle-même, car la page se recharge alors. Linux et Windows ne proposent pas cette fenêtre.

## Ouvrir la page dans votre propre navigateur {#open-the-page-in-your-own-browser}

Dans LeapMux Desktop, choisissez **More** (`⋯`) → **Open in System Browser**. L’application web ne propose pas cette commande.

Pour la page `localhost` d’une machine distante, LeapMux Desktop ouvre d’abord un [tunnel](/docs/machines/tunnels/). Le tunnel reste ouvert jusqu’à ce que vous le supprimiez. Lorsque le port de la page est déjà utilisé sur votre ordinateur, le tunnel utilise un autre port, et LeapMux vous indique lequel. Une authentification qui attend le port d’origine peut alors échouer.

## Utiliser le réseau d’une autre machine {#use-the-network-of-another-machine}

Une page utilise normalement le réseau de la machine qui exécute le navigateur. Vous pouvez dissocier les deux dans le lanceur :

- **Run the browser on** est la machine qui exécute le navigateur.
- **Reach the network of** est la machine dont la page utilise le réseau. `localhost` désigne cette machine.

Par exemple, exécutez le navigateur sur votre ordinateur portable et utilisez le réseau d’un serveur de build qui ne peut pas exécuter de navigateur. Pour changer de réseau par la suite, ouvrez un nouvel onglet.

## Conserver les sessions avec un profil {#keep-sign-ins-with-a-profile}

Par défaut, un onglet de navigateur démarre avec un profil vide et oublie ses sessions ouvertes sur les sites lorsque le navigateur s’arrête. Pour conserver les cookies et le stockage local après les arrêts pour inactivité et les redémarrages de la machine, choisissez un **profil persistant** :

1. Cliquez sur **New Browser** (`⇧⌘B` / `Ctrl+Shift+B`) pour ouvrir le lanceur de navigateur.
2. Sous **Browser profile**, choisissez un profil existant, ou cliquez sur **Manage Profiles…** pour créer, renommer ou supprimer des profils sur ce Worker.
3. Cliquez sur **Open**.

{{< screenshot src="browser-profiles" alt="La boîte de dialogue Manage Browser Profiles affichant des profils persistants, leur état inactif et les boutons Rename et Delete" caption="Créez, renommez ou supprimez des profils de navigateur persistants sur ce Worker." >}}

- **Un seul onglet à la fois :** chaque profil appartient à un seul onglet de navigateur à la fois sur son Worker. N’ouvrez un profil que lorsqu’aucun autre onglet ne l’utilise.
- **Stocké sur le Worker :** LeapMux conserve le répertoire du profil sur le Worker auquel ce profil appartient. Le profil est conservé lorsque le navigateur s’arrête ou que le Worker redémarre.
- **Supprimer pour effacer :** cliquez sur **Delete** dans **Manage Profiles…** (ou exécutez `leapmux browser profile delete`) pour supprimer le profil et ses données de navigateur enregistrées. Vous ne pouvez pas supprimer un profil pendant qu’un onglet l’utilise.
- **Barre d’outils du navigateur :** un onglet qui utilise un profil persistant affiche le nom du profil dans la barre d’outils du navigateur, à côté de la barre d’adresse.

## Quand le navigateur s’arrête {#when-the-browser-stops}

Une page continue de fonctionner lorsque vous utilisez un autre onglet, un autre espace de travail ou un autre appareil. Elle s’arrête dans les cas suivants :

- **Aucun onglet de navigateur de cette machine n’a été utilisé pendant 15 minutes.** Un onglet est considéré comme utilisé lorsqu’il est affiché à l’écran, lorsqu’il est en cours d’enregistrement, lorsque sa fenêtre distincte est ouverte et lorsqu’un agent y exécute une commande.
- **Vous avez archivé l’espace de travail.**
- **LeapMux a redémarré sur cette machine.**

Lorsque vous affichez de nouveau l’onglet, ou que vous y cliquez sur **Start Again**, LeapMux charge la dernière adresse de la page actuelle. Pour un onglet éphémère, les autres pages, les sessions ouvertes sur les sites et le texte non enregistré sont perdus. Pour un onglet doté d’un profil persistant, ses cookies et son stockage local reviennent lorsque le navigateur redémarre.

## En cas de problème {#if-something-goes-wrong}

- **« This Worker cannot run a browser » (ce Worker ne peut pas exécuter de navigateur) :** l’onglet affiche la raison. Lorsqu’une seule commande résout le problème, l’onglet affiche aussi cette commande. Cliquez sur **Run in Terminal** pour l’exécuter sur ce Worker, ou cliquez sur **Copy** pour l’exécuter vous-même. Le terminal s’ouvre dans une fenêtre flottante à côté de l’onglet, et l’onglet relance automatiquement la vérification lorsque la commande se termine. Sur un téléphone, le terminal s’ouvre dans la même tuile et l’onglet relance la vérification lorsque vous y revenez. Consultez la page [Navigateur sur un Worker](/docs/self-hosting/worker-browser/).
- **L’image de la page ne change plus :** choisissez **More** (`⋯`) → **Reload Session** pour reconnecter l’onglet au navigateur.
- **La page a planté :** LeapMux ouvre de nouveau la page. Si elle plante encore avant d’être chargée, ouvrez une nouvelle page avec **Pages** → **New Page**.
- **« at most 16 browser tabs run at once on this Worker » (16 onglets de navigateur au maximum à la fois sur ce Worker) :** fermez les onglets de navigateur dont vous n’avez pas besoin. Un onglet dont le navigateur s’est arrêté compte aussi jusqu’à ce que vous le fermiez.
- **Le champ d’adresse et les boutons sont désactivés :** un agent contrôle l’onglet. Cliquez sur **Take Control**. Dans un espace de travail archivé, désarchivez d’abord l’espace de travail.

## Pages associées {#related}

- [Laisser un agent utiliser le navigateur](/docs/cli/agent-browser/) : les commandes et ce qu’un agent peut lire.
- [Désigner un élément de page pour le corriger](/docs/guides/fix-a-page-element/) : un exemple du début à la fin.
- [Artefacts](/docs/workspace/artifacts/) : conservez, comparez et citez une capture d’écran.
