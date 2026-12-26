---
title: "Utiliser un téléphone ou un autre ordinateur"
description: "Ouvrez l’instance LeapMux de votre ordinateur depuis un téléphone, une tablette ou un second ordinateur, sur votre réseau domestique ou via un VPN privé."
type: docs
weight: 6
source_blob: 9352ad9186fb7ea578a2d6d05a33d5ada2138726
---

Ouvrez l’instance LeapMux qui s’exécute sur votre ordinateur depuis un téléphone, une tablette ou un second ordinateur. Vous y voyez les mêmes espaces de travail et vous pouvez répondre à un agent.

Ces étapes concernent LeapMux sur votre propre ordinateur : LeapMux Desktop en mode Solo, ou `leapmux up`. Si vous utilisez déjà un Hub sur un serveur, ouvrez l’adresse de ce Hub dans le navigateur de l’autre appareil et connectez-vous.

Si `leapmux up` s’exécute sur un serveur, vous pouvez l’ouvrir depuis votre propre ordinateur sans adresse supplémentaire. Exécutez `ssh -L 4327:127.0.0.1:4327 <user>@<server>` sur votre propre ordinateur, puis ouvrez-y `http://127.0.0.1:4327`.

{{< video-clip src="phone-agent" alt="Démonstration animée de LeapMux dans le navigateur d’un téléphone : un agent demande quelle stratégie de jitter utiliser, l’utilisateur répond en deux appuis, puis l’agent modifie le code, compile le module et termine sa réponse par un diagramme du backoff" caption="Répondez à la question d’un agent sur un téléphone et suivez son travail." >}}

## Avant de commencer {#before-you-start}

- LeapMux reste en cours d’exécution sur votre ordinateur, et l’ordinateur n’est pas en veille. Consultez la page [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/).
- Les deux appareils se trouvent sur le même réseau. Il s’agit de votre réseau domestique, ou d’un VPN privé comme Tailscale ou WireGuard. Avec un VPN, l’autre appareil peut se trouver n’importe où.

{{< callout type="warning" >}}
Toute personne qui s’authentifie à cette adresse peut exécuter des commandes sur votre ordinateur. L’adresse utilise le protocole HTTP non sécurisé, qui ne chiffre pas votre mot de passe lorsque vous vous connectez. Ne procédez ainsi que sur un réseau auquel vous faites confiance. Sur tout autre réseau, utilisez un VPN privé ou [HTTPS](#use-https).
{{< /callout >}}

## Rendre LeapMux accessible {#make-leapmux-reachable}

Effectuez ces étapes sur l’ordinateur qui exécute LeapMux.

1. Ouvrez **Preferences → Administration → Network Access**. Dans un navigateur web, cliquez d’abord sur **Unlock Administration…** si ce bouton s’affiche, puis saisissez votre mot de passe.
2. Sous **Additional addresses**, cliquez sur **+ Add Address**.
3. Dans la nouvelle ligne, ouvrez le menu **All interfaces** et choisissez une seule adresse de votre ordinateur :
   - Pour votre réseau domestique, choisissez l’adresse de votre connexion Wi-Fi ou Ethernet, par exemple `192.168.1.20`.
   - Pour un VPN, choisissez l’adresse du VPN, par exemple `100.101.102.103` pour Tailscale. Seuls les appareils du VPN peuvent alors accéder à LeapMux.
4. Conservez le port `4327`.
5. Si le panneau affiche **Sign-in password for the “solo” account**, saisissez deux fois un nouveau mot de passe.
6. Cliquez sur **Apply**. L’adresse apparaît alors sous **TCP listeners**.

**All interfaces** rend LeapMux accessible depuis chaque réseau auquel l’ordinateur se connecte. Ne choisissez pas cette option sur un ordinateur portable que vous emportez ailleurs.

Tous les navigateurs web demandent ce mot de passe, y compris un navigateur de l’ordinateur lui-même. Seule la fenêtre de LeapMux Desktop ne le demande pas.

## Ouvrir LeapMux sur l’autre appareil {#open-leapmux-on-the-other-device}

1. Ouvrez le navigateur du téléphone et saisissez l’adresse complète, par exemple `http://192.168.1.20:4327`. Saisissez aussi `http://`, car de nombreux navigateurs essaient d’abord HTTPS.
2. Connectez-vous avec le nom d’utilisateur `solo` et votre mot de passe.

Vous voyez vos espaces de travail. Un nouvel onglet, un message ou une modification de la disposition apparaît immédiatement sur les deux appareils.

Sur un second ordinateur, utilisez la même adresse dans un navigateur web. Vous pouvez aussi utiliser LeapMux Desktop : sur l’écran de démarrage, choisissez **Distributed**, saisissez l’adresse dans **Hub URL**, puis cliquez sur **Connect**. Connectez-vous ensuite avec votre navigateur.

## Ce qui diffère sur un téléphone {#what-is-different-on-a-phone}

LeapMux utilise la disposition pour téléphone lorsque la fenêtre mesure moins de 768 pixels de large. La plupart des tablettes affichent la disposition normale.

- **Une tuile à la fois :** les divisions, les grilles et les fenêtres flottantes restent sur l’ordinateur. Appuyez sur le nom de l’onglet actuel, en haut, pour choisir un autre onglet de la même tuile.
- **Barres latérales :** balayez l’écran vers la droite pour ouvrir les espaces de travail, où vous trouvez les onglets des autres tuiles. Balayez-le vers la gauche pour ouvrir les fichiers. Les boutons situés en haut ont le même effet.
- **Menus :** maintenez le doigt appuyé sur un onglet ou une ligne pour ouvrir son menu.
- **Touches du terminal :** lorsque le clavier à l’écran est ouvert dans un terminal, une barre située au-dessus du clavier propose `Esc`, `Tab`, `^C`, les touches fléchées et les symboles courants du shell (`|`, `/`, `-`, `~`), ainsi que `Ctrl` et `Alt`, qui ne s’appliquent qu’à la touche suivante. Le clavier reste ouvert lorsque vous appuyez sur le terminal. Pour fermer le clavier, appuyez sur **Hide Keyboard**, à l’extrémité droite de la barre.
- **Notifications :** LeapMux n’envoie aucune notification push. Ouvrez la page pour voir quels agents vous attendent.

## Utiliser HTTPS {#use-https}

Un VPN privé chiffre déjà la connexion : HTTPS n’y est donc pas nécessaire.

Pour obtenir une adresse HTTPS, placez un serveur web devant LeapMux. Consultez la page [Proxy inverse](/docs/self-hosting/reverse-proxy/). Si vous voulez accéder à LeapMux de partout, ou le partager avec d’autres personnes, [hébergez un Hub](/docs/guides/host-a-hub/) sur un serveur.

## Mettre fin à cet accès {#stop-the-access}

Ouvrez de nouveau **Preferences → Administration → Network Access**. Cliquez sur **×** à côté de l’adresse, puis sur **Apply**.

## En cas de problème {#if-something-goes-wrong}

- **Le téléphone ne parvient pas à ouvrir la page :** vérifiez que l’ordinateur n’est pas en veille, que les deux appareils se trouvent sur le même réseau et que l’adresse commence par `http://`. Le pare-feu de l’ordinateur doit autoriser les connexions entrantes vers le port `4327`.
- **L’adresse affiche « bind failed » :** l’ordinateur ne possède plus cette adresse. Votre routeur peut lui en attribuer une nouvelle à tout moment. Supprimez la ligne et ajoutez l’adresse actuelle. Une adresse fixe dans les paramètres de votre routeur évite ce problème.
- **La page affiche « Set a Password to Continue » :** le compte `solo` n’a pas encore de mot de passe. Définissez-le immédiatement, car la première personne qui ouvre la page peut le définir.
- **La copie ne fonctionne pas :** certains navigateurs n’autorisent pas l’accès au presse-papiers sur une page sans HTTPS.

## Pages associées {#related}

- [Ce qui s’arrête et ce qui continue](/docs/machines/keep-agents-running/) : gardez les agents actifs pendant votre absence.
- [Autorisations et approbations](/docs/agents/permissions/) : répondez aux questions d’un agent.
- [Modèle de confiance](/docs/security/trust-model/) : qui peut contrôler LeapMux sans saisir de mot de passe.
