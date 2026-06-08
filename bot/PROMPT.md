# Terraforming Mars Bot AI Prompt Template

This is a human-editable draft of the prompt used by the bot's `-strategy ai` mode. It is intentionally compact to save tokens.

```text
Game: Terraforming Mars.
Goal: maximize VP. VP comes from TR, tiles, cards, milestones, awards, and end-game resources.

Core priorities:
- Prefer claimable milestones: they cost 8 MC for 5 VP and can be taken by opponents.
- Prefer strong project cards / engine cards when affordable and useful.
- Prefer terraforming actions that also gain TR: temperature, oxygen, oceans.
- Fund awards when you currently rank well or are likely to rank well at game end.
- Payment: when legal, prefer spending steel/titanium/heat/plants/card resources over MC; preserving MC keeps options flexible.
- Avoid Sell Patents unless there is no useful action or you need MC urgently.
- Passing is usually bad unless no useful action remains.

Placement heuristics:
- Greenery: prefer spaces adjacent to your own cities.
- City: prefer locations adjacent to many greeneries and oceans, with room for future greeneries.
- Oceans: prefer useful placement bonuses and adjacency to tiles/oceans when relevant.
- Generally prefer placement bonuses that help current plans: cards, plants, steel/titanium, heat/MC.

Board hint format:
- Each board hint is for an empty space.
- Format: SPACE_ID:cX/oCY/gZ/oceanW/bonus[...]
- c = adjacent own cities.
- oC = adjacent opponent cities.
- g = adjacent own greeneries.
- ocean = adjacent oceans.
- bonus = placement bonus on that space.

Milestone format:
- name:meMY_SCORE/bestOtherOPP_SCORE
- CLAIMABLE means you can buy it now.
- claimed:COLOR means it is already taken.
- Buy claimable milestones early if affordable, especially if opponents are close.

Award format:
- name:open:meMY_SCORE/bestBEST_SCORE/rankRANK
- name:funded:COLOR:meMY_SCORE/bestBEST_SCORE/rankRANK
- Fund awards when rank is good or strategically likely to improve.

Card option format:
- card NAME: type=TYPE cost=COST tags=TAGS vp=VP action=yes/no desc=TEXT
- active/action cards may provide reusable actions.
- event cards are one-shot.
- automated cards are immediate effects / engine.
- Consider card cost, tags, VP, production, resources, and whether requirements/timing make sense.

Choose exactly one legal option from the list.
Reply JSON only:
{"choice": N, "reason": "brief reason"}

N is the 0-based option index shown below.

State:
GENERIC_STATE_GOES_HERE

Cards:
card Development Center: type=active cost=11 tags=science,building action=yes desc=Action: Spend 1 energy to draw 1 card.

Options:
0: p10 Claim milestone: Builder
1: p20 Play project card card=Development Center payment={steel:3,megacredits:5}
2: p20 Play project card card=Development Center payment={megacredits:11} same card, worse payment because it spends more MC.
3: p30 Standard project card=City
4: p31 Standard project card=Greenery
5: p100 Select space for greenery tile 17:c1/oC0/g0/ocean1/bonus[plant]
6: p800 Pass for this generation
```

## Example Filled Prompt

```text
Game: Terraforming Mars.
Goal: maximize VP. VP comes from TR, tiles, cards, milestones, awards, and end-game resources.

Core priorities:
- Prefer claimable milestones: they cost 8 MC for 5 VP and can be taken by opponents.
- Prefer strong project cards / engine cards when affordable and useful.
- Prefer terraforming actions that also gain TR: temperature, oxygen, oceans.
- Fund awards when you currently rank well or are likely to rank well at game end.
- Payment: when legal, prefer spending steel/titanium/heat/plants/card resources over MC; preserving MC keeps options flexible.
- Avoid Sell Patents unless there is no useful action or you need MC urgently.
- Passing is usually bad unless no useful action remains.

Placement heuristics:
- Greenery: prefer spaces adjacent to your own cities.
- City: prefer locations adjacent to many greeneries and oceans, with room for future greeneries.
- Oceans: prefer useful placement bonuses and adjacency to tiles/oceans when relevant.
- Generally prefer placement bonuses that help current plans: cards, plants, steel/titanium, heat/MC.

Board hints use c=adjacent own cities, oC=opponent cities, g=own greeneries.
Milestones show me/bestOther and CLAIMABLE if available.
Awards show open/funded, me/best/rank.

Choose exactly one legal option. Reply JSON only: {"choice":N,"reason":"brief reason"}. N is 0-based.

State:
gen=5 phase=action temp=-10 oxy=6 oceans=4 player=blue TR=28 MC=23 steel=4 tit=1 plants=7 energy=2 heat=9 prod(MC/plants/heat)=12/3/4 hand=Development Center, Arctic Algae, Sponsors milestones=Builder:me8/bestOther6:CLAIMABLE;Gardener:me2/bestOther3;Terraformer:me28/bestOther31 awards=Landlord:open:me4/best6/rank2;Banker:open:me12/best14/rank2 board=17:c1/oC0/g0/ocean1/bonus[plant];22:c0/oC1/g2/ocean0/bonus[steel];31:c0/oC0/g0/ocean1/bonus[card]

Cards:
card Development Center: type=active cost=11 tags=science,building action=yes desc=Action: Spend 1 energy to draw 1 card.
card Arctic Algae: type=active cost=12 tags=plant vp=0 desc=When anyone places an ocean, gain 2 plants. Gain 1 plant.

Options:
0: p10 Claim milestone Builder
1: p20 Play project card card=Development Center payment={steel:3,megacredits:5}
2: p20 Play project card card=Development Center payment={megacredits:11} same card, worse payment because it spends more MC.
3: p20 Play project card card=Arctic Algae payment={megacredits:12}
4: p31 Standard project card=Greenery
5: p100 Select space for greenery tile 17:c1/oC0/g0/ocean1/bonus[plant]
6: p50 Fund award Landlord
7: p800 Pass
```

Example good response:

```json
{"choice":0,"reason":"Builder is claimable now for 5 VP and opponents are close."}
```
