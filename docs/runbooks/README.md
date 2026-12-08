# Orion — runbooks

> Préparés localement le 2026-12-08 (docs-rework, non mergés). Faits vérifiés
> le 2026-12-08. Version documentée : 2.0.3.

## Incident #399 — redémarrage toutes les ~6 min en production

**Symptôme :** `shutdown signal` → `orion stopped` → `orion starting` →
`lsdp wire enabled` → `scene-intent wired` → `listening`, toutes les
~6 minutes.

**Cause établie :** le timer systemd `orion-workload-identity-rotation.timer`
vérifie toutes les 2 min et rote dès qu'il reste moins de 240 s de validité
au certificat mTLS workload (durée de vie totale ~10 min) ; chaque rotation
appelle `docker restart orion` en dur. Ce n'est pas un crash, pas un OOM,
pas un healthcheck en échec : le mécanisme fait ce qu'il dit faire.

**Ce qu'il faut mesurer avant de fermer l'incident :**

1. L'impact spectateur réel pendant au moins deux cycles (les
   consommateurs se reconnectent-ils sans perte d'état ? une scène
   retombe-t-elle ? une coupure est-elle visible ?).
2. Le comportement du handler d'arrêt Go : drain des WebSockets ou coupure
   sèche (fenêtre observée ~0,3 ms entre `shutdown signal` et
   `orion stopped`).

**Interdits :** aucune modification de la durée de vie du certificat ou du
script de rotation sans **clearance Bastion** et sans rollback documenté.
Un simple allongement du seuil de 240 s ne résout rien : il déplace la
cadence, pas le mécanisme. Le choix (certificat plus long vs rotation sans
redémarrage) doit être documenté.

## Incident #398 — prepare-preview projette sur l'antenne

**Symptôme :** un `prepare-preview` passé par `scene-intent` projette ses
deltas sur le fil de l'antenne, jamais sur `previewWire`.

**Cause établie :** `MirrorFor` est câblé en dur sur `antenneWire` et
`startBridge` ignore le slot ; la signature `MirrorFor(sceneID string)` ne
peut pas exprimer le flux. En aval, Solar ne filtre pas sur `target`.

**Avant de conclure sur la gravité :** établir le mode de boot réel de la
production (`dual`/`lsdp` vs `bespoke`) et le citer. Si la production tourne
en `bespoke`, le chemin n'atteint pas Solar — violation latente, pas vivante.

**Correctif attendu :** la résolution du miroir prend le flux en paramètre
(`prepare-preview` → `previewWire`, `take` → `antenneWire`) ; la signature
doit rendre l'erreur inexprimable. Test qui échoue sur le code actuel : un
`prepare-preview` ne produit aucun delta sur le fil de l'antenne. Décider
et documenter le comportement de Solar face à un `target` inattendu
(filtrer ou refuser). Mesure live avant le prochain direct si jugée
nécessaire, résultat consigné.

## Reprise native

Voir `docs/runbooks/native-recovery.md` dans le repo. Principes : identité
de transaction conservée pendant une reprise transport ; refus d'un résultat
ambigu après perte de reçu ; un arrêt total reconstruit depuis les sources
immuables et la sélection désirée, il ne restaure pas les derniers résultats
dynamiques Blue.

## Diagnostic de base

- `GET /api/v1/ready` : dépendance native et contrôleur local vérifiés. Un
  port ouvert ne prouve pas la readiness.
- `GET /api/v1/host/status` : identités chargées et dernière projection.
- Ne pas se fier aux ADR/runbooks anciens pour les routes :
  `internal/api/public.go` fait foi.
