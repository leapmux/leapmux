---
title: "Autorisations du système d’exploitation"
description: "Accordez à LeapMux l’accès aux fichiers et au bureau sous macOS, Linux ou Windows. Vérifiez quel programme autoriser, même pour un service en arrière-plan."
type: docs
weight: 7
source_blob: 9372b9ec0a3d03199c70912e892db6daf4577845
---

Accordez les autorisations sur l’ordinateur qui exécute vos agents. Un ordinateur qui sert uniquement à afficher un espace de travail distant n’a besoin d’aucune de ces autorisations.

| Système | Fichiers | Computer Use, si vous l’activez | Service en arrière-plan |
| --- | --- | --- | --- |
| [macOS](#macos) | Accès complet au disque (Full Disk Access) pour le programme qui exécute le Worker | Enregistrement de l’écran et contrôle de toutes les applications pour LeapMux Computer Use | Accordez à LeapMux Service l’accès aux fichiers avant de compter sur le démarrage avec le système. |
| [Linux](#linux) | Le compte doit avoir accès aux fichiers. | Seul le bureau physique sous X11 nécessite l’accès au clavier. | Le démarrage à l’ouverture de session utilise votre compte. L’installation du service pour le démarrage avec le système nécessite `sudo`. |
| [Windows](#windows) | En général, aucune autorisation supplémentaire | Utilisez le bureau d’un utilisateur connecté. En général, aucune autorisation supplémentaire n’est nécessaire. | À l’ouverture de session, le service utilise votre bureau. Au démarrage du système, il nécessite un mot de passe et ne dispose d’aucun bureau. |

Un Hub seul n’exécute aucun agent. Il n’a besoin d’accéder ni aux fichiers ni aux écrans des agents.

## macOS {#macos}

N’accordez l’accès qu’au programme qui en a besoin. L’accès complet au disque permet à ce programme, ainsi qu’aux agents et aux shells qu’il démarre, de lire et de modifier les fichiers protégés sur tout votre Mac.

- Choisissez **LeapMux Desktop** pour **Solo** ou pour un Worker local en mode Distributed.
- Choisissez **LeapMux Service** pour un Worker que vous exécutez en tant que service avec la commande `leapmux`. Si vous utilisez les deux programmes pour exécuter des agents, accordez l’autorisation à chacun.
- N’accordez les deux autorisations facultatives d’accès au bureau qu’à **LeapMux Computer Use**. Un agent qui a le contrôle peut répondre aux demandes du système et aux demandes de mot de passe.

### Deux boîtes de dialogue similaires {#two-similar-dialogs}

L’autorisation « Accès complet au disque » (Full Disk Access) conserve son nom. À partir de macOS 27.3, l’autorisation « Accessibilité » (Accessibility) s’affiche sous le nom « Ignorer les protections du système et des apps » (System & App Protection Override) pour LeapMux Computer Use. Aucune des deux autorisations n’inclut l’autre.

| Autorisation | Programme | Premier choix | Dernier bouton |
| --- | --- | --- | --- |
| Accès complet au disque (Full Disk Access) | LeapMux Desktop ou LeapMux Service | Contourner les protections système (**Bypass System Protections**) | Activer l’accès complet au disque (**Turn On Full Disk Access**) |
| Ignorer les protections du système et des apps (System & App Protection Override) | LeapMux Computer Use | Ignorer les protections système (**Override System Protections**) | Autoriser la dérogation à la protection du système et des apps (**Allow System & App Protection Override**) |

[Apple explique les avertissements](https://support.apple.com/en-us/149699). Sous macOS 27.0 à 27.2, l’autorisation de contrôle s’appelle « Contrôle de l’appareil et accès aux données » (Device Control and Data Access). Sur les versions antérieures, ouvrez « Accessibilité » (Accessibility). Si votre organisation gère votre Mac, votre administrateur peut contrôler ces paramètres.

### Accès complet au disque (Full Disk Access) {#full-disk-access}

Dans LeapMux Desktop, cliquez sur **Solo**. Si l’écran de démarrage vous demande une autorisation, cliquez sur **Open System Settings**. Pour un service, utilisez le chemin qu’affiche la commande. Dans les deux cas, la section « Confidentialité et sécurité » (Privacy & Security) s’ouvre.

1. Ouvrez « Accès complet au disque » (**Full Disk Access**) et cliquez sur **+**.
2. Dans Applications, choisissez **LeapMux Desktop**. Pour le service, appuyez plutôt sur `⇧⌘G`, saisissez le chemin affiché et appuyez sur `Return`. Cliquez sur **Add**.
3. Cliquez sur « Contourner les protections système » (**Bypass System Protections**), et non sur « Choisir des dossiers » (**Choose Folders**).

{{< screenshot src="settings-fda-choice" alt="La boîte de dialogue d’accès aux fichiers avec les boutons Bypass System Protections et Choose Folders." >}}

4. Lisez les trois avertissements. Faites défiler la page vers le bas pour les voir tous. Cliquez sur **OK** à côté de chaque avertissement, puis sur « Activer l’accès complet au disque » (**Turn On Full Disk Access**).

{{< screenshot src="settings-fda-warnings" alt="Les trois avertissements avant l’activation de l’accès complet au disque." >}}

Saisissez le mot de passe de votre Mac et appuyez sur `Return`. Si macOS vous demande quand quitter l’application, cliquez sur **Quit Later**. Vérifiez que l’interrupteur est activé.

{{< screenshot src="settings-fda-granted" alt="L’accès complet au disque activé pour LeapMux Desktop." >}}

Si vous avez cliqué sur « Choisir des dossiers » (**Choose Folders**), cliquez sur **Done** dans « Fichiers et dossiers » (Files & Folders). Cliquez une fois sur **Back** pour revenir à « Accès complet au disque » (Full Disk Access). Cliquez sur **+** et ajoutez à nouveau le programme.

Sur l’écran de démarrage, vous pouvez aussi activer **Computer Use** avant de cliquer sur **Launch**. LeapMux Desktop redémarre une fois au lancement. Si vous avez cliqué sur **Quit Now**, ouvrez à nouveau LeapMux Desktop. Avec l’accès complet au disque, **Solo** démarre directement.

Pour le Worker local en mode Distributed, quittez LeapMux Desktop après avoir accordé l’accès aux fichiers, puis ouvrez à nouveau l’application.

### Computer Use {#computer-use}

Les deux téléchargements pour macOS comprennent LeapMux Computer Use. Si vous utilisez uniquement la commande, acceptez la proposition d’activation lors de la configuration du service ou [activez Computer Use](/docs/workspace/computer-setup/#turn-computer-use-on) dans un terminal local.

Chaque Worker exécute l’application compagnon fournie avec son propre paquet. Le Worker copie cette application dans son répertoire de données. Si vous passez de LeapMux Desktop au service ou inversement dans le même répertoire, le prochain Worker met cette copie à jour pour qu’elle corresponde à son paquet. Les deux copies partagent les mêmes entrées dans Réglages Système (System Settings).

#### Enregistrer l’écran {#record-the-screen}

1. Dans la boîte de dialogue de macOS, cliquez sur **Open System Settings**. Si elle ne s’affiche pas, ouvrez « Confidentialité et sécurité → Enregistrement de l’écran et des sons du système » (**Privacy & Security → Screen & System Audio Recording**). Les versions plus anciennes appellent cette autorisation « Enregistrement de l’écran » (Screen Recording).

{{< screenshot src="settings-dialog" alt="La demande de LeapMux Computer Use pour enregistrer l’écran." >}}

2. Activez **LeapMux Computer Use**. Si macOS vous le demande, saisissez le mot de passe de votre Mac et appuyez sur `Return`.

3. Choisissez **Quit & Reopen** si macOS vous le demande.

Cliquez sur **Allow** lorsque macOS demande un accès direct à l’écran. Pour vérifier cette autorisation, LeapMux Computer Use capture une image et la supprime immédiatement. macOS peut demander cette autorisation une fois pour chaque Worker, puis à nouveau au bout d’un mois environ. Cliquez sur **Allow** ou laissez l’agent qui a le contrôle le faire.

#### Contrôler toutes les applications {#control-all-apps}

1. Dans « Confidentialité et sécurité » (Privacy & Security), ouvrez « Ignorer les protections du système et des apps » (**System & App Protection Override**).

2. Cliquez sur **+**. Sous **Recently Requested**, choisissez **LeapMux Computer Use**. Son icône représente un écran et une étincelle. LeapMux Desktop peut aussi figurer dans cette liste.

{{< screenshot src="settings-recent" alt="LeapMux Computer Use sous Recently Requested." >}}

3. Cliquez sur « Ignorer les protections système » (**Override System Protections**), et non sur « Choisir des apps » (**Choose Apps**). Si vous avez choisi des applications individuellement, sélectionnez LeapMux Computer Use et cliquez sur **−**. Reprenez à l’étape 2.

{{< screenshot src="settings-choice" alt="Le choix Override System Protections pour contrôler toutes les applications." >}}

4. Lisez les cinq avertissements. Faites défiler la page vers le bas et cliquez sur **OK** à côté de chacun d’eux.
5. Cliquez sur « Autoriser la dérogation à la protection du système et des apps » (**Allow System & App Protection Override**). Saisissez le mot de passe de votre Mac et appuyez sur `Return`.

Vérifiez que l’entrée indique **Control your entire Mac and all apps**. Exécutez `leapmux daemon worker computer check` pendant que le Worker est en cours d’exécution. Recherchez `Physical mode: available`.

Si LeapMux Computer Use ne figure pas dans l’une des deux listes, exécutez `leapmux daemon worker computer check`. Ajoutez `/LeapMux Computer Use.app` à la fin du chemin affiché pour le répertoire de données du Worker. Cliquez sur **+** et sélectionnez **Choose App…** si un menu s’affiche. Appuyez sur `⇧⌘G`, saisissez le chemin et appuyez sur `Return`. Cliquez sur **Add**. En mode Solo, le chemin par défaut est `~/.local/share/leapmux/solo/worker/LeapMux Computer Use.app`.

## Linux {#linux}

Choisissez le démarrage à l’ouverture de session si le Worker a besoin de votre bureau, de votre trousseau de clés ou du son. Sous Fedora, le Worker peut accéder aux fichiers de votre dossier personnel à l’ouverture de session et au démarrage du système sans autorisation supplémentaire. Au démarrage du système, le Worker ne dispose ni d’une session de bureau ni d’un bus utilisateur. La connexion au trousseau de clés à l’ouverture de session ne le déverrouille pas.

Un bureau virtuel utilise Sway ou Xvfb. Il n’a pas besoin d’accéder au clavier physique. Pour le bureau physique, exécutez le Worker dans la session X11 de l’utilisateur connecté. Installez Pango avec Cairo pour l’indicateur de contrôle. LeapMux ne peut pas contrôler un bureau physique sous Wayland.

LeapMux Computer Use lit les frappes au clavier pour détecter le [raccourci d’arrêt](/docs/workspace/computer/#stop-control-at-the-machine). Si un compte appartient au groupe `input`, les programmes qui s’exécutent sous ce compte peuvent lire les frappes au clavier dans les autres applications. Demandez à l’administrateur d’ajouter le compte du Worker à ce groupe uniquement si le Worker ne peut pas lire les frappes d’un clavier.

Exécutez `leapmux daemon worker computer check` localement pour afficher la commande correspondant à votre compte. Fermez toutes vos sessions, puis ouvrez à nouveau une session. Pour le démarrage avec le système, redémarrez l’ordinateur. Relancez la vérification et recherchez `Physical mode: available`. Un shell SSH peut ne disposer d’aucun affichage, même lorsque le Worker en cours d’exécution en dispose. Utilisez le résultat du Worker en cours d’exécution.

### Onglets de navigateur sous Ubuntu {#browser-tabs-on-ubuntu}

Chrome for Testing utilise un profil AppArmor pour sa sandbox. Dans le répertoire du navigateur de LeapMux, tout autre programme dont le chemin correspond au motif du profil peut lui aussi créer des espaces de noms utilisateur. Limitez l’accès en écriture à ce répertoire.

Le paquet `.deb` de LeapMux Desktop installe le profil par défaut. Pour les autres installations, exécutez `leapmux daemon worker browser setup` sous le compte du Worker. Si vous avez utilisé `browser install --dir`, indiquez le même répertoire à `browser setup --dir`. Examinez les commandes avant de les approuver. Si vous refusez ou si vous lancez la configuration sans terminal, LeapMux affiche les commandes à exécuter.

La suppression du paquet `.deb` supprime aussi le profil par défaut partagé, même si la commande l’a installé en premier. Relancez la configuration si un autre Worker présent sur la machine en a encore besoin.

La suppression du profil peut empêcher le navigateur de démarrer. Pour supprimer l’exception, exécutez ces commandes dans l’ordre. Si vous utilisez un répertoire personnalisé, remplacez le chemin dans les deux commandes par celui qu’a affiché la commande de configuration.

```sh
sudo apparmor_parser -R /etc/apparmor.d/leapmux-browser
sudo rm /etc/apparmor.d/leapmux-browser
```

Pour les autres prérequis, consultez la page [Navigateur sur un Worker](/docs/self-hosting/worker-browser/).

### SELinux au démarrage du système {#selinux-at-boot}

Sous Fedora, si vous disposez d’une session graphique, un service peut démarrer depuis un dossier personnel à l’ouverture de session. Si vous avez besoin du démarrage avec le système et que le service échoue avec le code `203/EXEC`, consultez le journal d’audit de SELinux. Si SELinux a bloqué l’exécution depuis le dossier personnel, installez une copie de confiance en dehors de ce dossier.

Les deux méthodes remplacent `/usr/local/bin/leapmux`. Vérifiez la source et la destination avant d’exécuter les commandes.

Si vous utilisez le script d’installation, exécutez les mêmes commandes pour l’installation et les mises à jour.

```sh
curl -fsSL https://leapmux.dev/install.sh -o install.sh
sudo env LEAPMUX_INSTALL_DIR=/usr/local/bin sh install.sh
```

Si vous utilisez Homebrew, répétez cette copie après chaque mise à niveau.

```sh
sudo install -o root -g root -m 0755 "$(brew --prefix)/bin/leapmux" /usr/local/bin/leapmux
```

Utilisez `/usr/local/bin/leapmux` pour `enable`, `start` et `restart` avec les mêmes options.

## Windows {#windows}

Pour Computer Use, choisissez le démarrage à l’ouverture de session afin que le Worker s’exécute dans votre session de bureau. En mode Solo, exécutez `leapmux up --startup=login`. Pour un Worker enregistré, exécutez `leapmux daemon worker start --startup=login`. Le démarrage à l’ouverture de session ne nécessite ni le mot de passe du compte ni l’approbation d’un administrateur.

Vous pouvez aussi ouvrir LeapMux Desktop ou exécuter un Worker au premier plan dans votre session ouverte. Pour l’exécuter au premier plan, laissez le terminal ouvert.

- En mode Solo, exécutez `leapmux daemon solo run`.
- Pour un Worker enregistré, exécutez `leapmux daemon worker run`.

{{< callout type="warning" >}}
Lorsque vous approuvez le démarrage avec le système, Windows accorde au compte sélectionné le droit **Log on as a service**. Le compte conserve ce droit après la suppression du service.

Si vous approuvez le démarrage avec le système pour une autre personne, Windows exécute la copie de LeapMux de cette personne avec tous les droits d’administrateur pendant la configuration. N’approuvez la demande que si vous faites confiance à cette personne et à sa copie de LeapMux.
{{< /callout >}}

Choisissez le démarrage avec le système pour les tâches sans surveillance. Il nécessite le mot de passe de votre compte et l’approbation d’un administrateur. Le service Windows s’exécute dans la session 0, qui ne dispose d’aucun bureau interactif. Aucune modification des autorisations ne peut lui en donner un.

Si Sécurité Windows bloque une écriture, ouvrez **Protection history → Protected folder access blocked**. Vérifiez **App or process blocked**. N’autorisez qu’un programme de confiance. Choisissez **Actions → Allow on device** et confirmez. Autoriser LeapMux n’autorise pas les autres programmes qu’un agent exécute.

Lorsqu’un Hub accepte les connexions d’autres ordinateurs, Sécurité Windows peut demander une autorisation d’accès au réseau. Pour un usage local, cliquez sur **Cancel**. Pour un usage à distance, vérifiez le programme et les réseaux sous « Show more ». N’autorisez que les réseaux dont vous avez besoin.
