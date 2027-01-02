---
title: "Préférences"
description: "Découvrez l’effet et la valeur par défaut de chaque paramètre de Preferences dans LeapMux. Vérifiez s’il s’applique à votre compte ou à un seul appareil."
type: docs
weight: 1
llms_full: false
source_blob: d190881af9ae5bc51b4157605944137067cecacd
---

**Preferences** regroupe tous les paramètres personnels de LeapMux. Cette page explique comment modifier un paramètre, puis répertorie chacun d’eux avec sa valeur par défaut.

## Ouvrir Preferences et trouver un paramètre {#open-preferences-and-find-a-setting}

1. Appuyez sur `⌘,` / `Ctrl+,`. Vous pouvez aussi cliquer sur le bouton **Menu** (☰) en haut à gauche et choisir **Preferences…**.
2. Choisissez une catégorie à gauche. Pour effectuer une recherche dans toutes les catégories, appuyez sur `/` et saisissez un mot, comme `font`.
3. Modifiez le paramètre. LeapMux applique la modification immédiatement. Un formulaire qui a son propre bouton, comme **Save Profile**, attend que vous cliquiez sur ce bouton.

{{< screenshot src="preferences-dialog" alt="L’onglet Preferences avec le champ de recherche et la liste des catégories à gauche, et les paramètres Appearance à droite. Chaque paramètre comporte un menu Account default à côté de son nom." caption="Le menu à côté de chaque paramètre indique où la valeur s’applique." >}}

L’onglet **Preferences** est propre à la fenêtre actuelle. Il reste accessible même si aucun Worker n’est en ligne. Cliquez sur **Maximize Preferences** pour occuper toute la fenêtre, puis sur **Show Beside Workspace** pour voir l’effet d’un paramètre à côté de votre travail. Sur un téléphone, les préférences occupent tout l’écran.

## Utiliser une valeur partout, ou une autre valeur sur cet appareil {#use-one-value-everywhere-or-another-value-on-this-device}

LeapMux stocke la plupart des paramètres à l’un des deux emplacements suivants. Les tableaux ci-dessous indiquent l’emplacement dans la colonne « Portée ».

- **Compte :** LeapMux enregistre la valeur dans votre compte. Elle s’applique dans chaque navigateur et dans chaque application de bureau où vous vous connectez.
- **Cet appareil :** LeapMux enregistre la valeur dans ce navigateur, ou dans cette installation de LeapMux Desktop. Aucun autre appareil ne la voit.

Les deux derniers paramètres de la section [Utilisation (Usage)](#usage) sont différents. LeapMux les stocke sur vos machines, même si l’onglet Preferences affiche **This device** (cet appareil) à côté de ces paramètres.

Vous pouvez aussi donner à un paramètre du compte une autre valeur sur un seul appareil :

1. Cliquez sur **Account default** à côté du paramètre.
2. Choisissez **Override on This Device**.
3. Modifiez la valeur.

Le paramètre affiche alors **Overridden on this device**. Pour utiliser de nouveau la valeur de votre compte, cliquez sur **Reset** sous le paramètre.

Les catégories **Account**, **Apps**, **Agents**, **Memory** et **Keyboard Shortcuts** s’appliquent toujours à l’ensemble du compte. Vous ne pouvez pas leur donner une autre valeur sur un seul appareil.

Lorsque vous supprimez les données de site d’un navigateur, vous supprimez aussi les valeurs de cet appareil. Les valeurs de votre compte sont conservées.

## Compte et applications (Account, Apps) {#account-and-apps}

**Account** contient votre profil, votre adresse e-mail, votre mot de passe et vos clés d’accès. **Apps** répertorie les programmes qui peuvent utiliser votre compte. La page [Compte et applications connectées](/docs/preferences/account/) décrit ces deux catégories.

## Apparence (Appearance) {#appearance}

| Paramètre | Portée | Valeur par défaut | Effet |
| --- | --- | --- | --- |
| **Theme** | Compte | **Default**, **System** | Définit les couleurs de l’application, et détermine si elle est claire, si elle est sombre ou si elle suit votre système. |
| **Terminal theme** | Compte | **Default (Dimidium)**, **Dark** | Définit les couleurs des terminaux. **Match UI** suit le thème de l’application. |
| **Syntax theme** | Compte | **Match UI** | Définit les couleurs du code dans les discussions, les diffs et les fichiers. |
| **Diff view** | Compte | **Unified** | Affiche un diff sur une colonne (**Unified**) ou sur deux colonnes (**Side by side**), dans une discussion et dans un onglet de fichier que vous ouvrez. Un onglet de fichier déjà ouvert conserve sa présentation. |
| **Compact indentation** | Compte | Désactivé | Réduit de 16 à 8 pixels le retrait de chaque niveau des arborescences dans les barres latérales, afin de laisser plus de place aux longs titres. |
| **Custom UI fonts** | Compte | Désactivé | Utilise vos propres polices pour l’application. |
| **UI font stack** | Compte | Vide | Répertorie ces polices. Ce paramètre apparaît lorsque **Custom UI fonts** est activé. |
| **Custom monospace fonts** | Compte | Désactivé | Utilise vos propres polices pour les terminaux et le code. |
| **Monospace font stack** | Compte | Vide | Répertorie ces polices. Ce paramètre apparaît lorsque **Custom monospace fonts** est activé. |

Dans une liste, LeapMux utilise la première police dont votre appareil dispose. Faites glisser une police pour changer sa place dans la liste, et double-cliquez sur une police pour modifier son nom. Une liste peut contenir 32 polices.

Après vos polices à chasse fixe, LeapMux essaie sa police intégrée **Hack NF**. Les icônes d’une Nerd Font s’affichent donc correctement sans aucun réglage.

## Notifications {#notifications}

| Paramètre | Portée | Valeur par défaut | Effet |
| --- | --- | --- | --- |
| **Turn-end sound** | Compte | **Ding dong** | Joue un son lorsqu’un agent termine un tour, attend votre réponse ou s’arrête. |
| **Turn-end volume** | Compte | 100 % | Définit le volume de ce son. |
| **Desktop notifications** | Cet appareil | Désactivé | Affiche des notifications de votre système d’exploitation. LeapMux demande l’autorisation lorsque vous activez ce paramètre. |
| **Web Push** | Cet appareil (par Worker) | Désactivé | Envoie des notifications push chiffrées vers le navigateur directement depuis chaque Worker abonné lorsque LeapMux est fermé. |
| **Messaging channels** | Compte | Aucun | Connecte des bots Slack, Discord ou Telegram pour recevoir des alertes et répondre à distance aux demandes d’approbation et aux questions ne portant pas sur un secret. |

LeapMux ne joue pas le son à chaque fois :

- Seule la dernière fenêtre que vous avez utilisée le joue. Vos autres appareils restent silencieux.
- LeapMux le joue au maximum une fois par minute.
- Un tour au cours duquel l’agent n’a utilisé aucun outil ne produit aucun son. Un sous-agent ou un onglet en sourdine ne produit aucun son. Un onglet délégué ne produit aucun son en fin de tour ; il ne produit un son que lorsqu’une question ou une demande d’approbation en attente remonte jusqu’à vous parce que son parent s’arrête ou reste inactif (consultez la section [Notifications des onglets](/docs/workspace/tabs/#tab-notifications)).

Lorsque **Desktop notifications** est activé, deux éléments affichent une notification :

- Une alerte de terminal (OSC 9, 777 ou 99) en affiche une lorsque ce terminal n’est pas à l’écran et que son mode de notification est **Normal**. Le signal sonore d’un terminal n’en affiche pas.
- La commande `leapmux notify` en affiche une lorsque la fenêtre de LeapMux est masquée, sauf si l’onglet qui envoie la notification est en mode **Muted**.

Lorsque **Desktop notifications** est désactivé, LeapMux affiche ces messages dans sa propre fenêtre.

Lorsque **Web Push** est activé pour un Worker, ce Worker envoie des notifications push chiffrées selon la norme RFC 8291 directement au service push de votre navigateur à chaque demande d’approbation, question, échec d’automatisation, erreur de tour ou appel à `leapmux notify`, même lorsque LeapMux est fermé sur cet appareil. Cliquer sur une notification push met au premier plan ou ouvre l’onglet LeapMux concerné. Abonnez-vous ou désabonnez-vous par Worker dans **Preferences → Notifications**, ou gérez les abonnements avec `leapmux notification push list`, `test` et `remove`.

Avec **Messaging channels**, vos Workers partagent la configuration scellée des canaux sur l’ensemble de votre compte. Cliquez sur **Add Channel…** pour connecter Slack (Socket Mode avec les jetons `xoxb-` et `xapp-`), Discord (jeton de bot Gateway) ou Telegram (jeton de bot en long polling et ID de discussion), choisissez les événements transmis au canal et indiquez les ID d’utilisateurs de la plateforme autorisés à approuver ou refuser les demandes d’approbation. Pour chaque canal, un seul Worker en ligne à la fois détient le bail d’écoute actif du Hub : LeapMux utilise votre **Preferred listener Worker** facultatif lorsqu’il est en ligne et bascule automatiquement vers un autre Worker lorsque ce Worker se déconnecte. Les demandes qui réclament un secret envoient uniquement un lien, sans boutons d’approbation ni de refus. Gérez les canaux dans l’application ou avec `leapmux notification channel list`, `create`, `update`, `test` et `delete`.

{{< screenshot src="preferences-notifications" alt="Le panneau Notifications dans Preferences affichant Turn-end sound, Desktop notifications, les abonnements Web Push par Worker et les Messaging channels à l’échelle du compte" caption="Configurez les abonnements Web Push par Worker et les canaux de messagerie Slack, Discord ou Telegram pour l’ensemble du compte." >}}

## Discussion et composer (Chat & Composer) {#chat--composer}

Le composer est la zone de saisie des messages, située sous une discussion.

| Paramètre | Portée | Valeur par défaut | Effet |
| --- | --- | --- | --- |
| **Expand agent thoughts** | Compte | Activé | Affiche les réflexions d’un agent dépliées plutôt que repliées. |
| **Show hidden messages** | Compte | Désactivé | Affiche les messages internes que LeapMux masque normalement. |
| **Enter key behavior** | Cet appareil | `⌘Enter` / `Ctrl+Enter` envoie | Choisit le raccourci qui envoie un message. |
| **Send and steer** | Compte | Activé | Envoie un message dans le tour en cours au lieu de le placer dans la file d’attente. |
| **Composer status bar** | Compte | Activé | Affiche la branche, le modèle, le niveau d’effort et le mode sous le composer. |

La page [Raccourcis clavier](/docs/preferences/keyboard-shortcuts/#send-a-message) indique l’effet de chaque raccourci pour chaque choix.

Vous pouvez aussi modifier ces paramètres là où vous les utilisez :

- **Expand Agent Thoughts** et **Show Hidden Messages** se trouvent dans la barre d’onglets. Cliquez sur la flèche à côté des boutons d’ouverture d’onglet (**More Options**) et regardez sous **Advanced**.
- Les trois autres se trouvent dans le menu **+** du composer. Dans ce menu, **Enter key behavior** s’appelle **Send with ⌘⏎** sous macOS et **Send with Ctrl+⏎** sous Windows et Linux, et **Composer status bar** s’appelle **Show Status Bar**.

## Agents {#agents}

Cette catégorie définit l’agent, le modèle, le niveau d’effort et les autorisations par défaut pour les nouveaux agents, et vérifie si chaque agent de programmation peut démarrer sur vos machines.

{{< screenshot src="preferences-agents" alt="Le panneau Agents dans Preferences affichant Launch defaults en haut avec les lignes New agent tabs, Agents that an agent opens et New automations, suivies de Agents on your Workers avec une machine en ligne et une machine hors ligne" caption="Définissez les paramètres par défaut au démarrage en haut, puis dépliez une machine en ligne ci-dessous pour vérifier ses agents installés." >}}

### Paramètres par défaut au démarrage {#launch-defaults}

**Launch defaults** définit l’agent, le modèle, le niveau d’effort et les autorisations de démarrage pour les nouveaux agents sur toutes vos machines. Vos machines conservent ces valeurs dans le stockage partagé du compte : l’une d’elles doit donc être en ligne pour que vous puissiez les modifier. Consultez la section [Paramètres par défaut au démarrage](/docs/agents/permissions/#launch-defaults).

| Paramètre | Valeur par défaut | Effet |
| --- | --- | --- |
| **New agent tabs** | Autorisations **Smart** | Définit l’agent, le modèle, le niveau d’effort et les autorisations par défaut pour les agents que vous ouvrez depuis le lanceur ou avec `leapmux agent open`. |
| **Agents that an agent opens** | Autorisations **Smart** | Définit les paramètres par défaut pour les agents enfants et les relecteurs qu’un autre agent ouvre. |
| **New automations** | Autorisations **Smart** | Préremplit l’agent, le modèle, le niveau d’effort et les autorisations dans le formulaire **New Automation**. Les automatisations existantes ne changent pas. |

Chaque ligne propose un sélecteur facultatif d’agent et de modèle, un bouton facultatif de niveau d’effort (activé une fois un agent choisi), ainsi que les autorisations **Agent’s Default**, **Smart** ou **Bypass**. Lorsque deux machines ou plus sont en ligne, **Models from** vous permet de consulter les modèles d’une autre machine. Les programmes qui n’ont pas de mode **Smart** démarrent dans leur propre mode par défaut lorsque **Smart** est sélectionné.

### Agents sur vos Workers {#agents-on-your-workers}

- Dépliez une machine en ligne pour vérifier ses agents installés, ou cliquez sur **Check All** pour vérifier toutes les machines en ligne.
- Chaque ligne d’agent affiche son état de disponibilité, sa version, son alias de shell ou les chemins des exécutables, son état d’authentification, les variables d’environnement pertinentes, les modèles disponibles et une indication lorsqu’un élément bloque l’agent.
- Si un agent nécessite une connexion à votre compte, cliquez sur **Run in Terminal** à côté de sa commande pour ouvrir le programme sur ce Worker. Le terminal s’ouvre dans une fenêtre flottante à côté des Préférences, et l’état est vérifié à nouveau automatiquement lorsque la commande se termine.
- Cliquez sur **Check Again** sur une machine ou sur un agent pour relancer la vérification, ou sur **Copy Report** pour copier un rapport expurgé sans le nom de la machine.

Une vérification démarre le programme de chaque agent puis l’arrête sans envoyer de message à un modèle. Une vérification de Hermes peut démarrer sa passerelle, qui reste ensuite en cours d’exécution.

## Mémoire (Memory) {#memory}

Ces paramètres contrôlent la [mémoire partagée](/docs/workspace/shared-memory/) de vos agents. Vos machines les conservent : l’une d’elles doit donc être en ligne pour que vous puissiez les modifier. Ils s’appliquent à l’ensemble du compte.

| Paramètre | Valeur par défaut | Effet |
| --- | --- | --- |
| **Shared memory** | Désactivé | Donne une même mémoire aux agents dans LeapMux. Claude Code, Codex et Muse Code démarrent alors dans LeapMux sans leur propre mémoire. |
| **Agent memories** | | Importe les notes que les programmes des agents conservent sur vos machines, ou un fichier exporté. |
| **Where LeapMux keeps it** | | Affiche chaque machine, et indique si sa copie est à jour. |
| **Entries** | | Ouvre la mémoire. |

## Recherche (Search) {#search}

Ces contrôles gèrent les [index de recherche](/docs/workspace/search/) locaux sur chacun de vos Workers. Chaque Worker stocke ses propres fichiers d’index jetables et applique ses propres quotas.

| Contrôle | Valeur par défaut | Effet |
| --- | --- | --- |
| **Docs (MiB)** | 512 Mio | Définit le budget disque maximal pour les discussions et les artefacts indexés sur ce Worker. |
| **Code (MiB)** | 1 024 Mio | Définit le budget disque maximal pour les racines de code d’espaces de travail indexées sur ce Worker. |
| **Save Quotas** | | Applique les budgets disque mis à jour sur ce Worker. |
| **Pause Indexing** / **Resume Indexing** | En cours | Met en pause ou reprend l’indexation en arrière-plan sur ce Worker. Les suppressions continuent d’être purgées pendant la pause. |
| **Rebuild Index** | | Reconstruit les index de documents et de code du Worker à partir des données source. |
| **Forget** | | Retire une racine de code indexée et supprime ses entrées de code mises en cache sur ce Worker. |
| **Clear Search Data…** | | Demande confirmation, puis supprime toutes les données de recherche indexées sur ce Worker. |

## Outils de développement (Developer Tools) {#developer-tools}

Cette catégorie installe deux éléments sur chacune de vos machines :

- **Terminal :** la commande `leapmux` et l’autocomplétion du shell, pour vos propres terminaux. Les terminaux de LeapMux disposent de la commande même si cet interrupteur est désactivé.
- **Coding agents :** les [Agent Skills](/docs/cli/agent-skills/), qui apprennent à vos agents à utiliser LeapMux. Ces skills fonctionnent dans les onglets de LeapMux et dans vos propres terminaux.

L’interrupteur **Show setup reminders** est activé par défaut pour votre compte. LeapMux affiche une bannière lorsque des outils doivent être installés ou réparés sur une machine connectée. Cliquez sur × dans la bannière pour suspendre ou désactiver les rappels.

Lorsque vous choisissez **Review…** ou confirmez la fermeture de la bannière, celle-ci se ferme aussi dans vos autres navigateurs et applications de bureau connectés au même compte. Les paramètres propres à ces appareils restent inchangés. À chaque nouvelle session, LeapMux vérifie de nouveau s’il y a des rappels à afficher.

- **Remind Me Later** masque la bannière sur cet appareil pendant 24 heures, même si vous rechargez la page ou redémarrez l’application. L’interrupteur reste dans la même position.
- **Turn Off on This Device** ne concerne que cet appareil.
- **Turn Off for Account** modifie la valeur par défaut du compte et supprime la valeur propre à cet appareil. Les autres appareils conservent leurs propres paramètres de rappel.

Si vous avez désactivé les rappels, réactivez **Show setup reminders** pour les recevoir de nouveau.

Dépliez la ligne d’un Worker connecté et cliquez sur **Run in Terminal** à côté de `leapmux setup` pour examiner les modifications sur cette machine. Le terminal s’ouvre dans une fenêtre flottante à côté des Préférences, et l’état est vérifié à nouveau automatiquement lorsque la commande se termine.

Un point à côté de **Developer Tools** signifie qu’un élément doit être réparé sur une machine. Ouvrez la catégorie pour voir lequel. La page [Configurer les outils de développement](/docs/cli/developer-tools/) décrit l’installation et les réparations.

## Terminal {#terminal}

| Paramètre | Portée | Valeur par défaut | Effet |
| --- | --- | --- | --- |
| **Terminal font size** | Compte | 14 px | Définit la taille du texte de tous les terminaux, de 6 à 100 px. |
| **Terminal background opacity** | Compte | 0,9 | Définit l’opacité de l’arrière-plan, de 0,05 à 1. Le texte reste opaque. |
| **See-through terminals** | Compte | Activé | Affiche, à travers les onglets de terminal, les fenêtres et le fond d’écran situés derrière LeapMux. LeapMux Desktop uniquement. |
| **Quake terminal position** | Compte | **Top** | Définit le bord depuis lequel le terminal Quake s’ouvre. |
| **Quake terminal size** | Compte | 65 % | Définit la part de la zone centrale que le terminal Quake recouvre, de 20 % à 100 %. |
| **Quake terminal animation** | Compte | 200 ms | Définit la durée de l’ouverture ou de la fermeture, de 0 à 2 000 ms. |
| **Terminal renderer** | Cet appareil | **Auto** | Choisit la façon dont l’application dessine le texte des terminaux : avec le processeur graphique (**WebGL**), ou comme texte de la page (**DOM**). |

Lorsque **See-through terminals** est activé, **Terminal background opacity** définit dans quelle mesure vous voyez à travers un onglet de terminal. Diminuez la valeur pour en voir davantage, ou réglez-la sur 1 pour rendre l’arrière-plan opaque. Les couleurs d’arrière-plan qu’un programme donne à son texte, par exemple dans une ligne d’état ou un diff, restent opaques. Un navigateur web ne peut pas afficher ce qui se trouve derrière sa fenêtre : le paramètre apparaît donc uniquement dans LeapMux Desktop. Sous Linux, il apparaît avec Wayland, et avec X11 si un gestionnaire de composition est en cours d’exécution au démarrage de LeapMux Desktop. Un gestionnaire de composition est le programme qui assemble les fenêtres en une seule image.

Le [terminal Quake](/docs/workspace/terminals/) est le shell que vous ouvrez et fermez par-dessus n’importe quel onglet avec ``⌃` `` / ``Ctrl+` ``. Il s’ouvre sans animation lorsque votre système demande de réduire les animations.

**Auto** utilise WebGL, sauf dans LeapMux Desktop sous Linux, où il utilise DOM. Une modification s’applique à un terminal au moment de son ouverture : rechargez donc la page pour appliquer la modification aux terminaux ouverts.

## Application de bureau (Desktop) {#desktop}

Cette catégorie apparaît uniquement dans LeapMux Desktop.

| Paramètre | Portée | Valeur par défaut | Effet |
| --- | --- | --- | --- |
| **Menu bar icon** (macOS), **Tray icon** (Windows et Linux) | Compte | Désactivé | Affiche une icône, et garde LeapMux disponible lorsqu’aucune fenêtre n’est ouverte. |
| **When you close the window** | Compte | **Hide to the menu bar** ou **Hide to the tray** | Masque la fenêtre, ou quitte LeapMux. Ce paramètre apparaît lorsque l’icône est activée. |
| **When you minimize the window** | Compte | **Keep in the Dock** ou **Keep in the taskbar** | Choisit où va la fenêtre. Ce paramètre apparaît lorsque l’icône est activée. |
| **Start at login** | Compte | Désactivé | Démarre LeapMux lorsque vous ouvrez votre session sur l’ordinateur. |
| **Window at login** | Compte | **Show the window** | Affiche ou masque la fenêtre lors de ce démarrage. Sans l’icône, une fenêtre masquée démarre réduite. Ce paramètre apparaît lorsque **Start at login** est activé. |
| **Run local Worker on this device** | Cet appareil | Désactivé | Exécute des agents et des terminaux sur cet ordinateur pendant que vous utilisez un Hub distant. Ce paramètre apparaît uniquement en mode Distributed. |
| **Let agents on your other machines use this computer** | Cet appareil | Activé | Permet aux agents et aux terminaux de vos autres machines d’utiliser le Worker local de cet ordinateur. Ce paramètre apparaît uniquement en mode Distributed. |
| **Interactive SSH authentication** | Cet appareil | Activé | Permet à LeapMux de demander des phrases secrètes, des mots de passe et des clés de sécurité. |

{{< callout type="warning" >}}
Lorsque l’icône est désactivée, LeapMux s’arrête dès que vous fermez la fenêtre. Les agents et les terminaux que LeapMux Desktop exécute sur cet ordinateur s’arrêtent alors. Consultez la page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/).
{{< /callout >}}

### Exécuter des agents sur cet ordinateur pendant que vous utilisez un Hub distant {#run-agents-on-this-computer-while-you-use-a-remote-hub}

Un Worker est le programme qui exécute vos agents et vos terminaux sur une machine. En mode Distributed, LeapMux Desktop se connecte à un Hub situé sur une autre machine et n’exécute lui-même aucun agent. Pour utiliser aussi cet ordinateur :

1. Ouvrez **Preferences → Desktop**.
2. Activez **Run local Worker on this device**. LeapMux peut d’abord vous demander de [prouver votre identité](/docs/security/authentication/#why-leapmux-asks-for-your-password-again).
3. Sous macOS, si le Worker local a besoin d’accéder à des dossiers protégés, cliquez sur **Open Settings** et [accordez l’accès complet au disque](/docs/getting-started/operating-system-permissions/#full-disk-access) (Full Disk Access) à **LeapMux Desktop**. Quittez ensuite LeapMux Desktop, puis ouvrez-le de nouveau.

L’état à côté de l’interrupteur indique si le Worker est connecté. Une fois le Worker connecté, cet ordinateur apparaît dans la section **Workers** de la barre latérale.

Le Worker local s’arrête lorsque vous désactivez l’interrupteur, que vous vous déconnectez de votre compte, que vous changez de mode ou que vous quittez LeapMux Desktop. LeapMux vous demande d’abord confirmation lorsqu’un agent ou un terminal travaille encore, ou lorsqu’une [discussion parallèle](/docs/agents/side-chats/) est encore en train de répondre. **Stop Worker…**, dans le menu du Worker, désactive aussi l’interrupteur.

Pendant que le Worker local s’exécute, les agents et les terminaux de vos autres machines peuvent aussi utiliser cet ordinateur. Ils peuvent y lire vos fichiers, y ouvrir des terminaux et y démarrer des agents. Pour leur refuser cet accès, désactivez **Let agents on your other machines use this computer**. La modification s’applique immédiatement, et les agents de cet ordinateur restent actifs. Vous pouvez aussi modifier ce paramètre avant d’activer le Worker local. La section [Refuser les commandes de vos autres Workers](/docs/self-hosting/managing-workers/#refuse-your-other-workers) répertorie ce que ce paramètre n’empêche pas.

### Choisir la durée pendant laquelle LeapMux garde une clé SSH déverrouillée {#choose-how-long-leapmux-keeps-an-ssh-key-unlocked}

Ces paramètres font partie de **Interactive SSH authentication**. Ils s’appliquent lorsque vous [ajoutez une machine via SSH](/docs/machines/ssh-hosts/) depuis cet ordinateur.

| Paramètre | Portée | Valeur par défaut | Effet |
| --- | --- | --- | --- |
| **Idle timeout** | Cet appareil | 4 heures | Verrouille une clé qu’aucune machine connectée n’a utilisée pendant cette durée. Vous pouvez choisir 15 minutes, 1 heure, 4 heures, ou jusqu’à la fermeture de LeapMux. |
| **Maximum key lifetime** | Cet appareil | 12 heures | Verrouille une clé après cette durée, même lorsqu’une machine l’utilise. Vous pouvez choisir 4, 8 ou 12 heures, ou jusqu’à la fermeture de LeapMux. |
| **Lock on sleep or screen lock** | Cet appareil | Désactivé | Verrouille toutes les clés lorsque l’ordinateur se met en veille ou que son écran se verrouille. |

Les mêmes règles s’appliquent à un mot de passe que vous avez saisi. Une machine connectée reste connectée lorsque sa clé se verrouille, et LeapMux vous sollicite de nouveau à la connexion suivante.

**Lock Now** verrouille toutes les clés immédiatement. Cette action ne supprime pas un mot de passe que vous avez enregistré dans le trousseau de mots de passe de votre système d’exploitation.

Les boîtes de dialogue dans lesquelles LeapMux demande une phrase secrète ou un mot de passe nécessitent OpenSSH 8.5 ou une version ultérieure. **Diagnostics** affiche la version que LeapMux a trouvée.

## Fichiers et applications (Files & Applications) {#files--applications}

| Paramètre | Portée | Valeur par défaut | Effet |
| --- | --- | --- | --- |
| **Preferred application** | Cet appareil | Vide | Définit l’éditeur ou le gestionnaire de fichiers qui ouvre vos dossiers. LeapMux Desktop uniquement. |
| **Reveal after download** | Cet appareil | Activé | Affiche un fichier téléchargé dans votre gestionnaire de fichiers. LeapMux Desktop uniquement. |
| **Hidden files in directory picker** | Compte | Activé | Affiche les fichiers dont le nom commence par un point lorsque vous choisissez un dossier. |
| **Confirm before opening untrusted links** | Compte | Activé | Demande confirmation avant d’ouvrir les liens dont le texte ne correspond pas à l’adresse ou qui utilisent `http` non chiffré. Les schémas autres que `http(s)` restent bloqués. |
| **Trusted link domains** | Compte | Domaines courants de développement | Ouvre directement sans demander les liens `https` vers les domaines listés. Les jokers (`*.example.com`) correspondent uniquement aux sous-domaines. Utilisez **Reset to Defaults** pour restaurer la liste initiale ou **Clear List** pour demander confirmation à chaque lien non fiable. |

### Ouvrir un dossier dans votre éditeur {#open-a-folder-in-your-editor}

1. Cliquez sur **Open In…** dans la barre de titre.
2. Choisissez une application. LeapMux y ouvre le dossier de l’onglet actuel, et mémorise votre choix dans **Preferred application**.

Désormais, le bouton affiche le nom de cette application. Cliquez dessus, ou appuyez sur `⇧⌘E` / `Ctrl+Shift+E`, pour ouvrir le dossier de l’onglet actuel.

- Pour utiliser une autre application, cliquez sur la flèche à côté du bouton et choisissez-en une.
- Après avoir installé une application, cliquez sur **Refresh App List** dans le même menu.
- Si vous utilisez le raccourci avant d’avoir choisi une application, LeapMux utilise le premier éditeur qu’il trouve.
- Le champ **Preferred application** accepte un ID, comme `vscode`.

L’onglet doit s’exécuter sur cet ordinateur. LeapMux Desktop ne peut pas ouvrir un dossier d’une autre machine.

## Utilisation (Usage) {#usage}

Ces paramètres contrôlent la section **Usage** de la barre latérale et l’onglet Usage. La page [Utilisation et limites](/docs/agents/usage/) explique les chiffres.

| Paramètre | Portée | Valeur par défaut | Effet |
| --- | --- | --- | --- |
| **Usage section in the sidebar** | Cet appareil | Activé | Affiche la section **Usage** dans la barre latérale. |
| **Quota pace mode** | Cet appareil | **Workday (Mon–Fri)** | Compare votre utilisation d’une limite à un rythme régulier sur les jours ouvrés, ou sur tous les jours. |
| **Redact account identifiers** | Cet appareil | Désactivé | Masque les adresses e-mail, les organisations et les noms des dossiers dans les vues Usage et dans les exportations. |
| **Worker history retention & local CLI scanning** | Une seule machine | 92 jours, aucune analyse | Définit combien de temps une machine conserve son historique d’utilisation, et quels historiques d’agents elle lit. |
| **Model pricing overrides** | Vos machines en ligne | Aucun | Définit votre propre prix pour un modèle, en USD par million de tokens, ou utilise le prix d’un autre modèle. |

Pour modifier les paramètres de l’historique d’une machine :

1. Choisissez la machine.
2. Saisissez le nombre de jours. `0` conserve l’historique sans limite.
3. Sélectionnez les agents dont LeapMux est autorisé à lire l’historique. LeapMux comptabilise alors aussi le travail que vous avez effectué en dehors de LeapMux.
4. Cliquez sur **Save Worker**. Pour utiliser les mêmes valeurs partout, cliquez plutôt sur **Apply to All Online Workers**.

Une machine hors ligne ne reçoit pas la modification. LeapMux vous indique quelles machines il a ignorées.

## Raccourcis clavier (Keyboard Shortcuts) {#keyboard-shortcuts}

Cette catégorie modifie les raccourcis des commandes de LeapMux. Pour connaître les valeurs par défaut et les étapes, consultez la page [Raccourcis clavier](/docs/preferences/keyboard-shortcuts/).

## Paramètres avancés (Advanced) {#advanced}

| Paramètre | Portée | Valeur par défaut | Effet |
| --- | --- | --- | --- |
| **Debug logging** | Compte | Désactivé | Écrit des messages détaillés dans la console du navigateur ou de LeapMux Desktop. |
| **When you log out** | Cet appareil | **Ask** | Lorsque vous vous déconnectez, conserve ou supprime les données de votre compte sur cet appareil, comme les messages non envoyés et les onglets fermés, ou vous pose la question à chaque fois. |
| **Trusted Worker keys** | Cet appareil | Vide | Répertorie les machines dont les clés sont considérées comme fiables par cet appareil, avec la valeur SHA-256 de chaque clé. |
| **Reset all browser overrides** | Cet appareil | Aucun | Supprime les valeurs que vous avez définies sur cet appareil, et rétablit les valeurs par défaut des paramètres de ce navigateur ou de cette application. |

**When you log out** apparaît uniquement là où vous vous connectez à votre compte, et donc pas dans LeapMux Desktop en mode Solo. La case à cocher **Don't ask again** de la boîte de dialogue **Log Out** modifie aussi ce paramètre. La page [Chiffrement et données](/docs/security/encryption-and-data/#delete-the-data-when-you-log-out) répertorie ce que LeapMux supprime et ce qui est conservé.

Supprimez une clé de **Trusted Worker keys** uniquement lorsque vous savez pourquoi elle a changé. Consultez la page [Vos machines (Workers)](/docs/machines/workers/).

**Reset Overrides** ne modifie pas les valeurs suivantes :

- Les valeurs de votre compte
- Vos clés de confiance
- **Run local Worker on this device**, **Let agents on your other machines use this computer** et **Interactive SSH authentication** dans LeapMux Desktop
- Les valeurs que LeapMux stocke sur vos machines

## Administration {#administration}

Les catégories **Administration** modifient le Hub, qui est la partie serveur de LeapMux, pour toutes les personnes qui l’utilisent. Seul un administrateur les voit.

- **LeapMux Desktop en mode Solo :** vous êtes l’administrateur, et les catégories sont toujours déverrouillées.
- **Un navigateur web, ou un Hub sur une autre machine :** cliquez sur **Unlock Administration…** et confirmez votre identité. LeapMux verrouille de nouveau les catégories lorsque cette confirmation expire. Avec `leapmux up`, vous êtes l’administrateur.

La catégorie dont vous avez besoin dépend de ce que vous voulez faire :

- Pour ouvrir LeapMux sur votre téléphone, vous avez uniquement besoin de **Network Access**. Consultez la page [Utiliser un téléphone ou un autre ordinateur](/docs/machines/phone-and-other-devices/).
- Pour toutes les autres catégories, consultez la page [Configuration](/docs/self-hosting/configuration/).

## Modifier un paramètre depuis un script {#change-a-setting-from-a-script}

`leapmux settings list` affiche les paramètres de votre compte. `leapmux settings set <key> <value>` en modifie un. La [référence des commandes](/docs/reference/commands/auth-and-session/) répertorie ces commandes. Un paramètre qui s’applique à cet appareil n’a pas de commande.
