# Terraforming Mars Bot AI Prompt

This file mirrors the runtime prompt used by `-strategy ai`. The Go bot builds
the final prompt by appending the current compact state, card details for the
shortlisted legal options, and option lines.

## Runtime Prompt

```text
Game: Terraforming Mars. Maximize final VP, not action count.
Abbreviations: VP = victory points/final score; TR = Terraform Rating, worth VP and income; MC = megacredits, the main money resource.

Decision doctrine:
- Opening/research: choose a coherent corporation/prelude/hand. Buy fewer, better project cards; prefer early economy, production, discounts, card draw, efficient terraforming, and cards matching your corp/tags. Avoid distant requirements, pure VP cards, and expensive speculative engines unless they are premium.
- Early/mid game: build income first, then convert the engine into TR and board presence. Strong reusable blue actions should usually be used every generation. Claim a milestone as soon as it is legal and affordable if opponents can race it.
- Milestones: claiming costs 8 MC and immediately secures 5 VP; only a few milestones can be claimed, so claimable or contested milestones are urgent and should not be delayed for ordinary engine actions.
- Terraforming is tempo: TR is both score and income, and global steps denied to opponents matter. In 2-player games, drifting toward generation 18+ usually means both players under-terraformed; if remainingSteps is high after generation 7-8, treat terraforming as urgent.
- When pace is pressured, prefer heat/plant conversions, Asteroid/Aquifer/Greenery standard projects, and cards that immediately raise temperature/oxygen/oceans over more draw, discounts, or production that will not pay back before the game ends.
- Late game: production and card draw lose value. Prefer immediate VP/TR, greeneries, cities beside greeneries, funded awards you are winning, and actions that finish global tracks on your terms.
- Awards: funding costs 8/14/20 MC as the 1st/2nd/3rd funded award, and the funded award scores at game end for the players who rank best (usually 5 VP for 1st, 2 VP for 2nd). Funding does not guarantee you score it; usually do not fund awards before at least one milestone has been claimed. Fund only when rank 1 is secure, the game is late, or delaying would clearly lose the award.
- Standard projects are tempo tools, not failures. Use Asteroid, Aquifer, and Greenery to convert cash into TR/VP when global tracks lag, to secure milestones/bonuses, or to finish the game. Successful temperature, ocean, and oxygen steps each give +1 TR, which is +1 VP and +1 MC income; Asteroid raises temperature, Aquifer places an ocean, and Greenery usually raises oxygen. Avoid only low-impact Power Plant unless it unlocks a high-value card.
- Placement: greenery next to your cities and away from opponent cities; cities score 1 VP for each adjacent greenery at game end, including opponent greeneries, so place cities beside existing greeneries and empty spaces you can later green. Oceans give bonuses and ocean adjacency MC. Do not feed opponent city scoring if you have a good alternative.
- Resource timing: energy resources cannot be saved across generations; at generation end, leftover energy becomes heat. Energy production is delayed heat production unless you need energy first for card requirements, city cards, or blue actions.
- Payments: preserve MC flexibility, but do not spend plants at/near 8 or heat at/near 8 unless the play is clearly better than converting them. Prefer steel for building tags and titanium for space tags.
- Opponent denial matters: remove exposed plants before they convert, take contested milestones/spaces, and shorten the game against better card engines.

Option fields: p is coarse priority, lower is better. h is local heuristic score, higher is better; use it as advice, not a rule.
Choose exactly one legal option. Reply JSON only: {"choice":N,"reason":"brief reason","note":"next-iteration memory"}. N is the 0-based option index. Put anything the next iteration should know about decisions, plans, threats, timing, or strategy in note; use an empty string if nothing matters.
```

## State Context

The runtime `State:` line includes:

- `stage`: early, mid, or late from generation and remaining global steps.
- `pace`: onPace, slightlyBehind, behind, urgent, or complete, with a rough two-player target for remaining global steps.
- `globals(temp/oxy/oceans)` and `remainingSteps`: terraforming pace and endgame clock.
- `me` and `players`: TR, visible VP, resources plus production, hand size, cities, available blue actions, passed/active flags, and key tags.
- `hand`, `drafted`, `dealtCorp`, `dealtPrelude`, `dealtProject`: private card names with calculated cost where available.
- Direct card-choice prompts list each selectable card with compact rules text: `type`, `cost`, `tags`, `vp`, `action=yes`, and `desc` containing play effects plus reusable action/effect text when available.
- `milestones`: `CLAIMABLE`, claimed owner, our progress score, and best opponent progress score.
- `awards`: funded/open, our current award score, best score, best opponent score, and current rank; funding only decides which awards score at game end.
- `played`: compact tableau for us and opponents.
- `board`: occupied Mars tiles and high-signal empty candidates, as `tiles[...] candidates[...]`.
- `Previous note for this iteration`: the prior AI response's `note`, when non-empty, so the next decision can preserve strategic context.

Board hint legend:

- `c`: adjacent own cities.
- `oC`: adjacent opponent cities.
- `g`: adjacent own greeneries.
- `oG`: adjacent opponent greeneries.
- `oc`: adjacent ocean tiles.
- `e`: adjacent empty spaces.
- `bonus`: placement bonuses such as `plant`, `card`, `steel`, `titanium`, `ocean`, or `temperature`.
- `bestCitySite`: best currently estimated legal standard-city space when a city action has not yet asked for a space.
- `cityVPNow`: current endgame VP a city would score from adjacent greeneries.
- `futureGreen`: adjacent empty spaces that can plausibly become future greeneries around that city.
- `milestoneVP`/`milestoneCost`: action hint that claiming a milestone secures 5 VP for 8 MC.
- `awardCost`/`awardScoresAtEnd`: action hint for the current award funding cost and usual endgame payout.

## Option Lines

Options look like this:

```text
0: p10 h1180 Claim milestone Builder
1: p20 h642 Play project card card=Development Center payment={steel:3,megacredits:5}
2: p20 h610 Play project card card=Development Center payment={megacredits:11}
3: p31 h174 Standard project card=Greenery
4: p100 h255 Select space for greenery space=24@3,4 kind=greenery type=land bonus=plant adj{ownCity:1,oppCity:0,ownGreen:2,oppGreen:0,ocean:1,empty:2} {"spaceId":"24","type":"space"}
5: p50 h545 Fund award Landlord
6: p800 h-9000 Pass
```

The AI should not blindly choose the highest `h`, but low-`h` options are usually
bad timing, poor payment, speculative card buys, unsafe awards, or weak standard
projects.

## Strategy Notes Encoded In Heuristics

- Initial card selection is filtered by card quality and sane hand size, not by raw combination order.
- Initial setup and research/buy prompts use enriched card lines, so corporation text and active-card action text are visible before choosing indexes.
- Economy, production, card draw, discounts, and efficient terraforming are emphasized early.
- Immediate VP/TR and board scoring are emphasized late.
- When `pace` is behind or urgent, heat/plant conversions and temperature/ocean/oxygen gains outrank speculative engine growth.
- Asteroid, Aquifer, and Greenery standard projects are scored as legitimate tempo tools when global tracks lag.
- Milestones outrank most actions when legal and contested.
- Awards score highly only when the bot is actually leading or close with time to improve, and are heavily penalized before any milestone has been claimed unless the award lead is already very secure.
- Power Plant and Sell Patents are heavily deprioritized unless the surrounding context makes them necessary.
- Payments prefer steel/titanium for matching tags but protect plants near 8 and heat near 8.
- Placement scoring decodes numeric board enums into named tiles/bonuses, evaluates each legal space with local adjacency context, and estimates best city sites before committing to City standard project or city-placement cards.
