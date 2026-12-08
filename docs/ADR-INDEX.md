# Orion — index ADR

> Préparé localement le 2026-12-08 (docs-rework, non mergé).

## Principe

Les ADR sont des **traces historiques** : elles conservent leurs décisions
et leurs dates. On ne les réécrit pas pour faire paraître les anciens jalons
actuels. Quand une décision change, on ajoute une ADR ou un amendement daté.
Le présent document est un index, pas une réécriture.

**Avertissement lu dans le repo :** les ADR et runbooks anciens sont des
traces historiques, pas la vérité des routes — `internal/api/public.go`
fait foi. Ne pas se fier à une ADR pour une route sans vérifier le code.

## ADR connues (17 ADR dans `docs/adr/`, à inventorier exhaustivement)

| ADR | Sujet | Statut au 2026-12-08 |
|---|---|---|
| ADR 007 | Wire LSDP/1.1 via lumencast-go | Ouvert — issue #24 |
| ADR 018 | Régime d'accès du dépôt de build / runner | Clearance Bastion en attente — issue #318 |
| (à inventorier) | Stateless (#15 / #331), admission coordonnée, transfert d'autorité Prism | L'admission coordonnée Blue/contrats/Solar et le transfert d'autorité Prism sont reconnus hors périmètre |

**Trou constaté :** l'inventaire ADR n'a pas été lu exhaustivement dans
cette passe (rate-limit GitHub). L'index ci-dessus est un squelette à
compléter par lecture de `docs/adr/`, en citant chaque fichier et sa date.

## Décisions proposées (nouvelles ADR à rédiger, voir WORK-ITEMS.md)

1. **Autorité de switch en live** — Orion décide, Pulsar exécute
   (voir `../SWITCH-AUTHORITY.md`). ADR inter-repos, portée par Orion.
2. **Correction #398** — signature `MirrorFor` avec flux en paramètre ;
   comportement Solar sur `target` inattendu.
3. **Correction #399** — durée de vie du certificat workload vs rotation
   sans redémarrage (clearance Bastion obligatoire).
4. **Dépendances vendues** — `third_party/lumencast-go` : procédure de
   resync, version épinglée, test d'attrape-drift.
5. **Transfert d'autorité Prism** — aujourd'hui hors périmètre ; cadrer ou
   fermer explicitement.
