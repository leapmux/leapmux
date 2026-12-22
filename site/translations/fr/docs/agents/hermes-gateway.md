---
title: "Redémarrer la passerelle Hermes"
description: "Redémarrez le service en arrière-plan qui exécute vos onglets Hermes dans LeapMux : ce qu’un redémarrage arrête, les étapes et le sens de chaque résultat."
type: docs
weight: 8
source_blob: 8e9442eddfccd8b07054671cafc1754e910d9081
---

Cette page explique comment redémarrer la passerelle Hermes depuis LeapMux, par exemple pour charger une configuration modifiée ou une nouvelle version de Hermes. LeapMux ne redémarre jamais la passerelle de lui-même.

Hermes exécute ses sessions dans un seul service en arrière-plan, la passerelle Hermes. La passerelle dessert vos onglets Hermes, mais aussi vos discussions, vos bots et vos tâches Hermes en dehors de LeapMux. Vous redémarrez donc toute la passerelle, et non un seul onglet. Lorsque vous fermez un onglet Hermes, LeapMux arrête le travail de cette session, et la passerelle continue de fonctionner.

{{< callout type="warning" >}}
Un redémarrage affecte tous les profils Hermes que la passerelle dessert, y compris en dehors de LeapMux. Il peut arrêter des discussions, des bots et des tâches, et leurs programmes peuvent avoir besoin de se reconnecter. Sous Linux, il peut aussi arrêter des commandes encore en cours d’exécution qui proviennent de passerelles Hermes déjà arrêtées.
{{< /callout >}}

## Avant de commencer {#before-you-begin}

LeapMux peut redémarrer la passerelle lorsque toutes les conditions suivantes sont remplies :

- Vous êtes propriétaire de la machine dans LeapMux, et la machine est en ligne.
- Aucun travail n’est en cours dans la passerelle.
- La passerelle s’exécute en tant que service de votre compte utilisateur : `hermes-gateway.service` dans systemd sous Linux, ou `ai.hermes.gateway` dans launchd sous macOS.

LeapMux ne redémarre pas de passerelle sous Windows.

## Redémarrer la passerelle {#restart-the-gateway}

1. Faites un clic droit sur un onglet Hermes, ou ouvrez le menu de la machine dans la section **Workers** de la barre latérale. Choisissez **Restart Hermes Gateway…**.
2. Choisissez les machines. Un Worker est le programme qui exécute vos agents sur une machine. **This Worker**, déjà sélectionné, redémarre uniquement la passerelle de cette machine. **All Workers** inclut aussi vos autres machines qui ont un onglet Hermes connecté.
3. Lisez le nombre de profils et les avertissements. Ouvrez **View Affected Gateways** pour voir chaque profil et pour exclure une passerelle d’une autre machine.
4. Cliquez sur **Restart Gateway** dans les 60 secondes. Passé ce délai, cliquez d’abord sur **Check Again**.

**Ready** signifie qu’une nouvelle passerelle dessert les mêmes profils. Vérifiez vos autres programmes Hermes, et reconnectez-les si nécessaire. LeapMux ne modifie pas la configuration du service.

## En cas de problème {#if-something-goes-wrong}

La boîte de dialogue peut refuser le redémarrage avant qu’il ne commence :

- **« Gateway is busy. »** Un travail est en cours dans la passerelle. Attendez qu’il se termine, puis cliquez sur **Check Again**.
- **« A verified Hermes user service is required. »** La passerelle ne s’exécute pas en tant que service de votre compte utilisateur, ou Hermes n’utilise pas le dossier `~/.hermes`. Redémarrez plutôt la passerelle avec la commande `hermes gateway` dans un terminal.
- **« Could not match this tab to the verified service. »** L’onglet n’a aucune connexion avec cette passerelle. Recommencez depuis le menu de la machine, dans la section **Workers**.
- **« Could not verify activity. »** LeapMux n’a obtenu aucune réponse exploitable au sujet de la passerelle. Vérifiez que la machine est en ligne et que la passerelle fonctionne. Cliquez ensuite sur **Check Again**.

Après le redémarrage, chaque passerelle affiche l’un des résultats suivants :

| Résultat | Que faire |
| --- | --- |
| **Ready** | Le redémarrage a réussi. |
| **Busy** | Un travail a commencé dans la passerelle après la vérification : LeapMux ne l’a donc pas redémarrée. Réessayez plus tard. |
| **Skipped** | La passerelle a changé après la vérification, ou la vérification était trop ancienne. Lancez de nouveau le redémarrage. |
| **Refused** | LeapMux n’a pas redémarré cette passerelle. Le texte sous le résultat en donne la raison. |
| **Unconfirmed** | LeapMux ne connaît pas le résultat, car la connexion a pris fin ou aucune nouvelle passerelle n’a répondu à temps. Vérifiez d’abord la machine, car le redémarrage peut encore avoir lieu. |
| **Not attempted** | LeapMux a interrompu l’opération après un résultat non confirmé, ou la vérification était trop ancienne. Lancez de nouveau le redémarrage pour cette passerelle. |

## Pages associées {#related}

- [Hermes dans LeapMux](/agents/hermes/) : l’installation, les autorisations et les limites de cet agent.
- [Redémarrage, reprise et fork](/docs/agents/restart-and-fork/) : redémarrez un agent qui possède son propre programme.
- [Vos machines (Workers)](/docs/machines/workers/) : redémarrez LeapMux lui-même sur une machine.
