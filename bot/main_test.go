package main

import (
	"bytes"
	"log"
	"math/rand"
	"strings"
	"testing"

	openrouter "github.com/revrost/go-openrouter"
)

func TestBestCitySitePrefersAdjacentGreeneriesAndRejectsAdjacentCities(t *testing.T) {
	state := cityTestState(map[string]*BoardSpace{
		"empty": {
			ID:            "empty",
			X:             0,
			Y:             0,
			SpaceType:     "land",
			AdjacentEmpty: 5,
		},
		"good": {
			ID:                         "good",
			X:                          1,
			Y:                          1,
			SpaceType:                  "land",
			AdjacentMyGreeneries:       1,
			AdjacentOpponentGreeneries: 1,
			AdjacentEmpty:              2,
		},
		"illegal": {
			ID:                   "illegal",
			X:                    2,
			Y:                    2,
			SpaceType:            "land",
			AdjacentMyGreeneries: 4,
			AdjacentMyCities:     1,
		},
	})

	site, ok := bestCitySite(state)
	if !ok {
		t.Fatal("expected a best city site")
	}
	if site.Space.ID != "good" {
		t.Fatalf("best city site = %q, want good", site.Space.ID)
	}
	if site.CurrentVP != 2 {
		t.Fatalf("current city VP = %d, want 2", site.CurrentVP)
	}
}

func TestStandardProjectCityScoreRewardsGoodCitySites(t *testing.T) {
	weak := cityTestState(map[string]*BoardSpace{
		"empty": {
			ID:            "empty",
			SpaceType:     "land",
			AdjacentEmpty: 2,
		},
	})
	strong := cityTestState(map[string]*BoardSpace{
		"good": {
			ID:                         "good",
			SpaceType:                  "land",
			AdjacentMyGreeneries:       1,
			AdjacentOpponentGreeneries: 2,
			AdjacentEmpty:              2,
		},
	})

	weakScore := standardProjectScore("City", weak)
	strongScore := standardProjectScore("City", strong)
	if strongScore <= weakScore+200 {
		t.Fatalf("strong city score = %d, weak city score = %d; expected strong site to be much better", strongScore, weakScore)
	}
}

func TestActionSummaryShowsBestCitySite(t *testing.T) {
	state := cityTestState(map[string]*BoardSpace{
		"good": {
			ID:                   "good",
			X:                    3,
			Y:                    4,
			SpaceType:            "land",
			AdjacentMyGreeneries: 2,
			AdjacentEmpty:        3,
			Bonus:                []string{"plant"},
		},
	})
	action := BotAction{
		Response: map[string]any{
			"type": "projectCard",
			"card": "City",
			"payment": map[string]any{
				"megacredits": 25,
			},
		},
		Titles: []string{"Take your next action", "Standard projects", "card City:SP"},
	}

	summary := actionSummary(action, state)
	for _, want := range []string{"bestCitySite=good@3,4", "cityVPNow=2", "futureGreen=3", "bonus=plant"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary %q does not contain %q", summary, want)
		}
	}
}

func TestActionSummaryShowsMilestoneEconomics(t *testing.T) {
	state := &StateSnapshot{
		Milestones: []MilestoneState{{
			Name:      "Builder",
			Mine:      8,
			BestOther: 7,
			Claimable: true,
		}},
	}
	action := BotAction{
		Response: map[string]any{"type": "claimMilestone", "milestone": "Builder"},
		Titles:   []string{"Claim milestone Builder"},
	}

	summary := actionSummary(action, state)
	for _, want := range []string{"milestoneVP=5", "milestoneCost=8MC", "milestoneRace=me8/bestOther7", "CLAIMABLE"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary %q does not contain %q", summary, want)
		}
	}
}

func TestActionSummaryShowsAwardEconomics(t *testing.T) {
	state := &StateSnapshot{
		Awards: []AwardState{
			{Name: "Miner", FundedBy: "blue"},
			{Name: "Banker", Mine: 9, BestOther: 6, Rank: 1},
		},
	}
	action := BotAction{
		Response: map[string]any{"type": "fundAward", "award": "Banker"},
		Titles:   []string{"Fund award Banker"},
	}

	summary := actionSummary(action, state)
	for _, want := range []string{"awardCost=14MC", "awardScoresAtEnd=5VP/2VP", "fundingDoesNotGuaranteeVP", "awardRace=rank1/me9/bestOther6"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary %q does not contain %q", summary, want)
		}
	}
}

func TestTargetRemainingStepsScalesWithPlayerCount(t *testing.T) {
	cases := []struct {
		players    int
		generation int
		want       int
	}{
		{players: 2, generation: 12, want: 0},
		{players: 3, generation: 10, want: 0},
		{players: 4, generation: 9, want: 0},
		{players: 5, generation: 8, want: 0},
		{players: 5, generation: 5, want: 18},
	}
	for _, tc := range cases {
		if got := targetRemainingStepsForPlayers(tc.generation, tc.players); got != tc.want {
			t.Fatalf("targetRemainingStepsForPlayers(gen=%d, players=%d) = %d, want %d", tc.generation, tc.players, got, tc.want)
		}
	}
}

func TestTerraformingPressureScalesWithPlayerCount(t *testing.T) {
	twoPlayer := pressureTestState(2, 7, 18)
	fivePlayer := pressureTestState(5, 7, 18)

	if terraformingPressure(fivePlayer) <= terraformingPressure(twoPlayer) {
		t.Fatalf("5-player pressure = %d, 2-player pressure = %d; want higher pressure with more players", terraformingPressure(fivePlayer), terraformingPressure(twoPlayer))
	}
}

func TestChoosePriorityUsesStrategicScoreAcrossPriorityBuckets(t *testing.T) {
	state := &StateSnapshot{
		Generation:          9,
		Temperature:         -30,
		Oxygen:              2,
		Oceans:              2,
		RemainingGlobalStep: 30,
		My:                  PlayerSnapshot{Color: "red", MC: 30},
		Players: []PlayerSnapshot{{
			Color:  "blue",
			Plants: 8,
		}},
	}
	award := BotAction{
		Response: map[string]any{"type": "fundAward", "award": "Banker"},
		Titles:   []string{"Fund award Banker"},
	}
	asteroid := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "Asteroid:SP", "payment": map[string]any{"megacredits": 14}},
		Titles:   []string{"Take your next action", "Standard projects", "card Asteroid:SP"},
	}

	chosen := choosePriority([]BotAction{award, asteroid}, testRand(), state)
	if findString(chosen.Response, "card") != "Asteroid:SP" {
		t.Fatalf("choosePriority picked %q, want Asteroid:SP", actionSummary(chosen, state))
	}
}

func TestChoosePriorityStillClaimsContestedMilestone(t *testing.T) {
	state := &StateSnapshot{
		Generation:          6,
		RemainingGlobalStep: 24,
		My:                  PlayerSnapshot{Color: "red", MC: 20},
		Milestones: []MilestoneState{{
			Name:      "Builder",
			Mine:      8,
			BestOther: 7,
			Claimable: true,
		}},
	}
	milestone := BotAction{
		Response: map[string]any{"type": "claimMilestone", "milestone": "Builder"},
		Titles:   []string{"Claim milestone Builder"},
	}
	card := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "Sponsors", "payment": map[string]any{"megacredits": 6}},
		Titles:   []string{"Take your next action", "card Sponsors: type=automated cost=6 desc=Increase your MC production 2 steps."},
	}

	chosen := choosePriority([]BotAction{card, milestone}, testRand(), state)
	if !strings.Contains(strings.ToLower(strings.Join(chosen.Titles, " ")), "milestone") {
		t.Fatalf("choosePriority picked %q, want milestone", actionSummary(chosen, state))
	}
}

func TestChooseCardIndexesPriorityRanksCardQuality(t *testing.T) {
	group := InitialCardGroup{
		Title: "Select project cards",
		Min:   0,
		Max:   3,
		Cards: []InitialCard{
			{Name: "Distant VP", Cost: 30, Detail: "Distant VP: type=automated cost=30 vp=3 desc=Requires 12% oxygen."},
			{Name: "Sponsors", Cost: 6, Detail: "Sponsors: type=automated cost=6 desc=Increase your MC production 2 steps."},
			{Name: "Development Center", Cost: 11, Detail: "Development Center: type=active cost=11 tags=science,building action=yes desc=Action: spend 1 energy to draw 1 card."},
		},
	}
	state := &StateSnapshot{Generation: 1, RemainingGlobalStep: 40}

	selected := chooseCardIndexesPriority(group, state)
	if len(selected) != 2 || selected[0] != 1 || selected[1] != 2 {
		t.Fatalf("selected indexes = %v, want [1 2]", selected)
	}
}

func TestInitialProjectSelectionStartsLean(t *testing.T) {
	group := InitialCardGroup{
		Title: "Select project cards",
		Min:   0,
		Max:   10,
		Cards: []InitialCard{
			{Name: "Sponsors", Cost: 6, Detail: "Sponsors: type=automated cost=6 desc=Increase your MC production 2 steps."},
			{Name: "Development Center", Cost: 11, Detail: "Development Center: type=active cost=11 tags=science,building action=yes desc=Action: spend 1 energy to draw 1 card."},
			{Name: "Acquired Company", Cost: 10, Detail: "Acquired Company: type=automated cost=10 tags=earth desc=Increase your MC production 3 steps."},
			{Name: "Power Plant", Cost: 4, Detail: "Power Plant: type=automated cost=4 tags=power,building desc=Increase your energy production 1 step."},
			{Name: "Asteroid", Cost: 14, Detail: "Asteroid: type=event cost=14 tags=space,event desc=Raise temperature 1 step. Remove up to 3 plants from any player."},
			{Name: "Okay Steel", Cost: 8, Detail: "Okay Steel: type=automated cost=8 tags=building desc=Gain 3 steel."},
			{Name: "Minor Draw", Cost: 8, Detail: "Minor Draw: type=automated cost=8 tags=science desc=Draw 1 card."},
			{Name: "Small Animals", Cost: 6, Detail: "Small Animals: type=active cost=6 tags=animal action=yes desc=Action: add 1 animal to this card."},
			{Name: "Distant VP", Cost: 30, Detail: "Distant VP: type=automated cost=30 vp=3 desc=Requires 12% oxygen."},
			{Name: "Speculative Jovian", Cost: 24, Detail: "Speculative Jovian: type=automated cost=24 tags=jovian vp=special desc=1 VP per Jovian tag you have."},
		},
	}
	state := &StateSnapshot{Generation: 1, RemainingGlobalStep: 40}

	selected := chooseCardIndexesPriority(group, state)
	if len(selected) > 6 {
		t.Fatalf("selected %d opening projects %v, want at most 6", len(selected), selected)
	}
}

func TestOpeningProjectSelectionScalesWithPlayerCount(t *testing.T) {
	group := InitialCardGroup{
		Title: "Select initial cards to buy",
		Min:   0,
		Max:   10,
		Cards: []InitialCard{
			{Name: "Sponsors", Cost: 6, Detail: "Sponsors: type=automated cost=6 desc=Increase your MC production 2 steps."},
			{Name: "Acquired Company", Cost: 10, Detail: "Acquired Company: type=automated cost=10 tags=earth desc=Increase your MC production 3 steps."},
			{Name: "Power Plant", Cost: 4, Detail: "Power Plant: type=automated cost=4 tags=power,building desc=Increase your energy production 1 step."},
			{Name: "Asteroid", Cost: 14, Detail: "Asteroid: type=event cost=14 tags=space,event desc=Raise temperature 1 step."},
			{Name: "Minor Draw", Cost: 8, Detail: "Minor Draw: type=automated cost=8 tags=science desc=Draw 1 card."},
			{Name: "Okay Steel", Cost: 8, Detail: "Okay Steel: type=automated cost=8 tags=building desc=Gain 3 steel."},
			{Name: "Small Animals", Cost: 6, Detail: "Small Animals: type=active cost=6 tags=animal action=yes desc=Action: add 1 animal to this card."},
			{Name: "Speculative Jovian", Cost: 24, Detail: "Speculative Jovian: type=automated cost=24 tags=jovian vp=special desc=1 VP per Jovian tag you have."},
			{Name: "Distant VP", Cost: 30, Detail: "Distant VP: type=automated cost=30 vp=3 desc=Requires 12% oxygen."},
			{Name: "Research Lab", Cost: 11, Detail: "Research Lab: type=active cost=11 tags=science action=yes desc=Action: draw 1 card."},
		},
	}
	twoPlayer := pressureTestState(2, 1, 40)
	fivePlayer := pressureTestState(5, 1, 40)

	twoSelected := chooseCardIndexesPriority(group, twoPlayer)
	fiveSelected := chooseCardIndexesPriority(group, fivePlayer)
	if len(fiveSelected) >= len(twoSelected) {
		t.Fatalf("2p selected %v, 5p selected %v; want faster games to buy fewer opening cards", twoSelected, fiveSelected)
	}
	if len(fiveSelected) > 5 {
		t.Fatalf("5p selected %d cards %v, want strict opening cap pressure", len(fiveSelected), fiveSelected)
	}
}

func TestAwardScoreDefersToClaimableMilestone(t *testing.T) {
	state := &StateSnapshot{
		Generation:          6,
		RemainingGlobalStep: 20,
		My:                  PlayerSnapshot{Color: "red", MC: 25},
		Milestones: []MilestoneState{{
			Name:      "Builder",
			Mine:      8,
			BestOther: 7,
			Claimable: true,
		}},
		Awards: []AwardState{{
			Name:      "Banker",
			Mine:      8,
			BestOther: 4,
			Rank:      1,
		}},
	}

	score := awardActionScore("fund award banker", state)
	if score >= 200 {
		t.Fatalf("award score = %d, want defer while milestone is claimable", score)
	}
}

func TestAwardScoreRejectsAwardWhenNotLeading(t *testing.T) {
	state := pressureTestState(5, 7, 4)
	state.My.MC = 40
	state.Awards = []AwardState{{
		Name:      "Miner",
		Mine:      6,
		Best:      9,
		BestOther: 9,
		Rank:      2,
	}}
	award := BotAction{
		Response: map[string]any{"type": "fundAward", "award": "Miner"},
		Titles:   []string{"Fund award Miner"},
	}
	pass := BotAction{Response: map[string]any{"type": "pass"}, Titles: []string{"Pass"}}

	if score := awardActionScore("fund award miner", state); score > -5000 {
		t.Fatalf("award score = %d, want hard block when not leading", score)
	}
	chosen := choosePriority([]BotAction{award, pass}, testRand(), state)
	if !strings.Contains(strings.ToLower(strings.Join(chosen.Titles, " ")), "pass") {
		t.Fatalf("choosePriority picked %q, want not to fund award while not leading", actionSummary(chosen, state))
	}
}

func TestAwardScoreFundsSecureLateLead(t *testing.T) {
	state := pressureTestState(5, 7, 4)
	state.My.MC = 40
	state.Awards = []AwardState{{
		Name:      "Miner",
		Mine:      10,
		Best:      10,
		BestOther: 6,
		Rank:      1,
	}}
	award := BotAction{
		Response: map[string]any{"type": "fundAward", "award": "Miner"},
		Titles:   []string{"Fund award Miner"},
	}
	pass := BotAction{Response: map[string]any{"type": "pass"}, Titles: []string{"Pass"}}

	chosen := choosePriority([]BotAction{award, pass}, testRand(), state)
	if !strings.Contains(strings.ToLower(strings.Join(chosen.Titles, " ")), "award") {
		t.Fatalf("choosePriority picked %q, want secure late award funded", actionSummary(chosen, state))
	}
}

func TestFinalGenerationAwardBeatsProductionCard(t *testing.T) {
	state := pressureTestState(5, 8, 0)
	state.My.MC = 40
	state.Awards = []AwardState{{
		Name:      "Banker",
		Mine:      10,
		Best:      10,
		BestOther: 7,
		Rank:      1,
	}}
	award := BotAction{
		Response: map[string]any{"type": "fundAward", "award": "Banker"},
		Titles:   []string{"Fund award Banker"},
	}
	production := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "Sponsors", "payment": map[string]any{"megacredits": 6}},
		Titles:   []string{"Take your next action", "card Sponsors: type=automated cost=6 desc=Increase your MC production 2 steps."},
	}

	chosen := choosePriority([]BotAction{production, award}, testRand(), state)
	if !strings.Contains(strings.ToLower(strings.Join(chosen.Titles, " ")), "award") {
		t.Fatalf("choosePriority picked %q, want final rank-1 award over production", actionSummary(chosen, state))
	}
}

func TestFinalGenerationPowerPlantIsNotUseful(t *testing.T) {
	state := pressureTestState(5, 8, 0)
	state.My.MC = 40
	power := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "Power Plant:SP", "payment": map[string]any{"megacredits": 11}},
		Titles:   []string{"Take your next action", "Standard projects", "card Power Plant:SP"},
	}
	pass := BotAction{Response: map[string]any{"type": "pass"}, Titles: []string{"Pass"}}

	chosen := choosePriority([]BotAction{power, pass}, testRand(), state)
	if !strings.Contains(strings.ToLower(strings.Join(chosen.Titles, " ")), "pass") {
		t.Fatalf("choosePriority picked %q, want pass over final production standard project", actionSummary(chosen, state))
	}
}

func TestStrategyPromptDistinguishesCardZones(t *testing.T) {
	prompt := strategyPrompt("HAND_ALREADY_OWNED_AND_PLAYABLE=[A] PLAYED_TABLEAU_ALREADY_IN_PLAY=[B]", "", "0: pass")
	for _, want := range []string{
		"HAND_ALREADY_OWNED_AND_PLAYABLE are cards you already bought",
		"PLAYED_TABLEAU_ALREADY_IN_PLAY are already played",
		"only the numbered Cards/options in the current prompt are buyable",
		"State/card-zone lists are context, not extra options",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestStandardProjectsFavorLaggingGlobalTrack(t *testing.T) {
	state := &StateSnapshot{
		Generation:          10,
		Temperature:         6,
		Oxygen:              2,
		Oceans:              8,
		RemainingGlobalStep: 14,
		My:                  PlayerSnapshot{Color: "red", MC: 30},
	}

	greenery := standardProjectScore("Greenery", state)
	asteroid := standardProjectScore("Asteroid:SP", state)
	if greenery <= asteroid {
		t.Fatalf("greenery score = %d, asteroid score = %d; want lagging oxygen prioritized", greenery, asteroid)
	}
}

func TestUrgentPacePrefersStandardTerraformingOverEngineCard(t *testing.T) {
	state := &StateSnapshot{
		Generation:          12,
		Temperature:         -24,
		Oxygen:              4,
		Oceans:              3,
		RemainingGlobalStep: 31,
		My:                  PlayerSnapshot{Color: "red", MC: 40},
	}
	engine := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "Sponsors", "payment": map[string]any{"megacredits": 6}},
		Titles:   []string{"Take your next action", "card Sponsors: type=automated cost=6 desc=Increase your MC production 2 steps."},
	}
	asteroid := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "Asteroid:SP", "payment": map[string]any{"megacredits": 14}},
		Titles:   []string{"Take your next action", "Standard projects", "card Asteroid:SP"},
	}

	chosen := choosePriority([]BotAction{engine, asteroid}, testRand(), state)
	if findString(chosen.Response, "card") != "Asteroid:SP" {
		t.Fatalf("choosePriority picked %q, want Asteroid:SP under urgent pace", actionSummary(chosen, state))
	}
}

func TestUrgentPacePenalizesNonTerraformingDrawAction(t *testing.T) {
	state := &StateSnapshot{
		Generation:          11,
		Temperature:         -20,
		Oxygen:              5,
		Oceans:              4,
		RemainingGlobalStep: 25,
		My:                  PlayerSnapshot{Color: "red", MC: 30},
	}
	draw := BotAction{
		Response: map[string]any{"type": "option", "action": "Development Center"},
		Titles:   []string{"Take action", "card Development Center: type=active cost=11 tags=science,building action=yes desc=Action: spend 1 energy to draw 1 card."},
	}
	greenery := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "Greenery", "payment": map[string]any{"megacredits": 23}},
		Titles:   []string{"Take your next action", "Standard projects", "card Greenery:SP"},
	}

	chosen := choosePriority([]BotAction{draw, greenery}, testRand(), state)
	if findString(chosen.Response, "card") != "Greenery" {
		t.Fatalf("choosePriority picked %q, want Greenery under urgent pace", actionSummary(chosen, state))
	}
}

func TestStandardProjectChasesNearMayorMilestone(t *testing.T) {
	state := cityTestState(map[string]*BoardSpace{
		"good": {
			ID:            "good",
			SpaceType:     "land",
			AdjacentEmpty: 4,
		},
	})
	state.Generation = 5
	state.RemainingGlobalStep = 18
	state.My.MC = 30
	state.My.Cities = 2
	state.Milestones = []MilestoneState{{
		Name:      "Mayor",
		Mine:      2,
		BestOther: 2,
	}}
	city := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "City", "payment": map[string]any{"megacredits": 25}},
		Titles:   []string{"Take your next action", "Standard projects", "card City:SP"},
	}
	asteroid := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "Asteroid:SP", "payment": map[string]any{"megacredits": 14}},
		Titles:   []string{"Take your next action", "Standard projects", "card Asteroid:SP"},
	}

	chosen := choosePriority([]BotAction{city, asteroid}, testRand(), state)
	if findString(chosen.Response, "card") != "City" {
		t.Fatalf("choosePriority picked %q, want City to enable Mayor claim", actionSummary(chosen, state))
	}
}

func TestCardPlayValueChasesBuilderMilestone(t *testing.T) {
	state := pressureTestState(5, 4, 22)
	state.My.MC = 20
	state.My.Tags = map[string]int{"building": 7}
	state.Milestones = []MilestoneState{{
		Name:      "Builder",
		Mine:      7,
		BestOther: 7,
	}}
	building := CardEval{Name: "House Printing", Type: "automated", Cost: 10, Tags: []string{"building"}, Desc: "Increase your steel production 1 step."}
	plain := CardEval{Name: "Plain Production", Type: "automated", Cost: 10, Desc: "Increase your steel production 1 step."}

	if cardPlayValue(building, state) <= cardPlayValue(plain, state)+120 {
		t.Fatalf("building play value = %d, plain = %d; want near Builder milestone strongly rewarded", cardPlayValue(building, state), cardPlayValue(plain, state))
	}
}

func TestPaymentQualityPreservesMilestoneReserve(t *testing.T) {
	state := &StateSnapshot{
		Generation:          5,
		RemainingGlobalStep: 24,
		My:                  PlayerSnapshot{Color: "red", MC: 12, CardsInHand: 6},
		Milestones: []MilestoneState{{
			Name:      "Builder",
			Mine:      8,
			Claimable: true,
		}},
	}
	card := CardEval{Name: "Building Card", Tags: []string{"building"}}
	cheap := BotAction{Response: map[string]any{"payment": map[string]any{"megacredits": 2}}}
	expensive := BotAction{Response: map[string]any{"payment": map[string]any{"megacredits": 10}}}

	if paymentQualityScore(expensive, state, card) >= paymentQualityScore(cheap, state, card) {
		t.Fatalf("expected expensive payment to be worse when it spends milestone reserve")
	}
}

func TestGreeneryPlacementAvoidsFeedingOpponentCities(t *testing.T) {
	state := cityTestState(map[string]*BoardSpace{
		"mine": {
			ID:               "mine",
			SpaceType:        "land",
			AdjacentMyCities: 1,
		},
		"theirs": {
			ID:                     "theirs",
			SpaceType:              "land",
			AdjacentOpponentCities: 1,
			Bonus:                  []string{"plant"},
		},
	})
	state.My.Plants = 8
	mine := BotAction{Response: map[string]any{"type": "space", "spaceId": "mine"}, Titles: []string{"Select space for greenery"}}
	theirs := BotAction{Response: map[string]any{"type": "space", "spaceId": "theirs"}, Titles: []string{"Select space for greenery"}}

	if placementScore(theirs, state) >= placementScore(mine, state) {
		t.Fatalf("opponent-adjacent greenery score = %d, own-city score = %d; want own city", placementScore(theirs, state), placementScore(mine, state))
	}
}

func TestCardKeepValueRewardsTagSynergyAndMilestoneRace(t *testing.T) {
	state := &StateSnapshot{
		Generation:          3,
		RemainingGlobalStep: 32,
		My: PlayerSnapshot{
			Color: "red",
			Tags:  map[string]int{"building": 7},
		},
		Milestones: []MilestoneState{{
			Name:      "Builder",
			Mine:      7,
			BestOther: 7,
		}},
	}
	building := CardEval{Name: "Useful Building", Type: "automated", Cost: 8, Tags: []string{"building"}, Desc: "Gain 2 steel."}
	plain := CardEval{Name: "Plain Event", Type: "event", Cost: 8, Desc: "Gain 2 steel."}

	if cardKeepValue(building, state) <= cardKeepValue(plain, state)+30 {
		t.Fatalf("building value = %d, plain value = %d; want tag/milestone race rewarded", cardKeepValue(building, state), cardKeepValue(plain, state))
	}
}

func TestCardSelectionThresholdRisesWithHandSize(t *testing.T) {
	group := InitialCardGroup{
		Title: "Select project cards",
		Min:   0,
		Max:   4,
		Cards: []InitialCard{
			{Name: "Sponsors", Cost: 6, Detail: "Sponsors: type=automated cost=6 desc=Increase your MC production 2 steps."},
			{Name: "Development Center", Cost: 11, Detail: "Development Center: type=active cost=11 tags=science,building action=yes desc=Action: spend 1 energy to draw 1 card."},
			{Name: "Okay Steel", Cost: 8, Detail: "Okay Steel: type=automated cost=8 tags=building desc=Gain 3 steel."},
			{Name: "Speculation", Cost: 12, Detail: "Speculation: type=automated cost=12 tags=science desc=Draw 1 card."},
		},
	}
	lean := &StateSnapshot{Generation: 4, RemainingGlobalStep: 28, My: PlayerSnapshot{CardsInHand: 4}}
	bloated := &StateSnapshot{Generation: 4, RemainingGlobalStep: 28, My: PlayerSnapshot{CardsInHand: 24}}

	leanSelected := chooseCardIndexesPriority(group, lean)
	bloatedSelected := chooseCardIndexesPriority(group, bloated)
	if len(bloatedSelected) >= len(leanSelected) {
		t.Fatalf("lean selected %v, bloated selected %v; want bloated hand to keep fewer cards", leanSelected, bloatedSelected)
	}
}

func TestLateResearchBuysFewerEngineCardsInFasterGames(t *testing.T) {
	group := InitialCardGroup{
		Title: "Select card(s) to buy",
		Min:   0,
		Max:   4,
		Cards: []InitialCard{
			{Name: "Development Center", Cost: 11, Detail: "Development Center: type=active cost=11 tags=science,building action=yes desc=Action: spend 1 energy to draw 1 card."},
			{Name: "Business Network", Cost: 4, Detail: "Business Network: type=active cost=4 action=yes desc=Decrease your MC production 1 step. Action: look at the top card and buy it or discard it."},
			{Name: "Asteroid", Cost: 14, Detail: "Asteroid: type=event cost=14 tags=space,event desc=Raise temperature 1 step."},
			{Name: "Permafrost Extraction", Cost: 8, Detail: "Permafrost Extraction: type=event cost=8 desc=Requires -8 C or warmer. Place 1 ocean tile."},
		},
	}
	twoPlayer := pressureTestState(2, 5, 26)
	twoPlayer.My.MC = 35
	fivePlayer := pressureTestState(5, 5, 26)
	fivePlayer.My.MC = 35

	twoSelected := chooseCardIndexesPriority(group, twoPlayer)
	fiveSelected := chooseCardIndexesPriority(group, fivePlayer)
	if len(fiveSelected) >= len(twoSelected) {
		t.Fatalf("2p selected %v, 5p selected %v; want faster game research to be more selective", twoSelected, fiveSelected)
	}
	if containsInt(fiveSelected, 0) || containsInt(fiveSelected, 1) {
		t.Fatalf("5p selected %v, want late draw/network engine cards skipped", fiveSelected)
	}
}

func TestVeryLateCashRichResearchStillBuysUsefulCards(t *testing.T) {
	group := InitialCardGroup{
		Title: "Select card(s) to buy",
		Min:   0,
		Max:   4,
		Cards: []InitialCard{
			{Name: "Io Mining Industries", Cost: 41, Detail: "Io Mining Industries: type=automated cost=41 tags=jovian,space vp=2 desc=Increase your titanium production 2 steps."},
			{Name: "Soletta", Cost: 35, Detail: "Soletta: type=automated cost=35 tags=space desc=Increase your heat production 7 steps."},
			{Name: "Adaptation Technology", Cost: 12, Detail: "Adaptation Technology: type=active cost=12 tags=science vp=1 desc=Your global requirements are plus or minus 2 steps, your choice in each case."},
			{Name: "Carbonate Processing", Cost: 6, Detail: "Carbonate Processing: type=automated cost=6 tags=building,power desc=Decrease your energy production 1 step. Increase your heat production 3 steps."},
		},
	}
	state := pressureTestState(5, 16, 14)
	state.My.MC = 220
	state.My.CardsInHand = 1
	state.My.EnergyProd = 0

	selected := chooseCardIndexesPriority(group, state)
	if len(selected) == 0 {
		t.Fatalf("selected no cards, want cash-rich late bot to buy useful VP cards")
	}
	if !containsInt(selected, 0) && !containsInt(selected, 2) {
		t.Fatalf("selected %v, want Io Mining or Adaptation Technology bought", selected)
	}
	if containsInt(selected, 1) {
		t.Fatalf("selected %v, want pure late heat production skipped", selected)
	}
}

func TestFastPacePenalizesExpensiveDelayedCards(t *testing.T) {
	state := pressureTestState(5, 6, 22)
	state.My.MC = 8
	engine := CardEval{Name: "AI Central", Type: "active", Cost: 21, Tags: []string{"science", "building"}, Action: true, Desc: "Requires 3 science tags. Action: draw 2 cards."}
	terraform := CardEval{Name: "Asteroid", Type: "event", Cost: 14, Tags: []string{"space", "event"}, Desc: "Raise temperature 1 step."}

	if cardKeepValue(engine, state) >= cardKeepValue(terraform, state) {
		t.Fatalf("engine value = %d, terraforming value = %d; want fast pace to prefer immediate terraforming", cardKeepValue(engine, state), cardKeepValue(terraform, state))
	}
}

func TestRequirementPenaltyRejectsImpossibleMaxRequirement(t *testing.T) {
	state := &StateSnapshot{Generation: 12, Oxygen: 12, Oceans: 8, Temperature: 4, RemainingGlobalStep: 3}
	card := CardEval{Name: "Arctic Algae", Type: "automated", Cost: 12, Desc: "Requires max 6% oxygen. Increase your plant production 1 step."}

	if requirementPenalty(normalizeText(card.Desc), state) < 200 {
		t.Fatalf("requirement penalty = %d, want impossible max requirement heavily penalized", requirementPenalty(normalizeText(card.Desc), state))
	}
	if cardKeepValue(card, state) >= 0 {
		t.Fatalf("card keep value = %d, want impossible requirement card below zero", cardKeepValue(card, state))
	}
}

func TestProductionRestrictionPenaltyBlocksEnergyCostCard(t *testing.T) {
	state := &StateSnapshot{Generation: 4, RemainingGlobalStep: 28, My: PlayerSnapshot{EnergyProd: 0}}
	card := CardEval{Name: "Strip Mine", Type: "automated", Cost: 25, Tags: []string{"building"}, Desc: "Decrease your energy production 2 steps. Increase your steel production 2 steps and titanium production 1 step."}

	if productionRestrictionPenalty(normalizeText(card.Desc), state) < 150 {
		t.Fatalf("production restriction penalty = %d, want strong blocked-card penalty", productionRestrictionPenalty(normalizeText(card.Desc), state))
	}
	if cardKeepValue(card, state) >= 0 {
		t.Fatalf("card keep value = %d, want blocked production-cost card below zero", cardKeepValue(card, state))
	}
}

func TestProductionEnablerBonusPicksEnergyProductionForBlockedCard(t *testing.T) {
	group := InitialCardGroup{
		Title: "Select project cards",
		Min:   0,
		Max:   3,
		Cards: []InitialCard{
			{Name: "Strip Mine", Cost: 25, Detail: "Strip Mine: type=automated cost=25 tags=building desc=Decrease your energy production 2 steps. Increase your steel production 2 steps and titanium production 1 step."},
			{Name: "Power Plant", Cost: 4, Detail: "Power Plant: type=automated cost=4 tags=power,building desc=Increase your energy production 1 step."},
			{Name: "Power Infrastructure", Cost: 8, Detail: "Power Infrastructure: type=automated cost=8 tags=power,building desc=Increase your energy production 2 steps."},
		},
	}
	state := &StateSnapshot{Generation: 1, RemainingGlobalStep: 40, My: PlayerSnapshot{EnergyProd: 0}}

	selected := chooseCardIndexesPriority(group, state)
	if containsInt(selected, 0) {
		t.Fatalf("selected %v, want blocked Strip Mine skipped at zero energy production", selected)
	}
	if !containsInt(selected, 2) {
		t.Fatalf("selected %v, want 2-energy production enabler selected", selected)
	}
}

func TestProductionEnablerBonusUsesHandDetails(t *testing.T) {
	state := &StateSnapshot{
		Generation:          4,
		RemainingGlobalStep: 28,
		My:                  PlayerSnapshot{EnergyProd: 0},
		Hand: []CardEval{{
			Name: "Strip Mine",
			Type: "automated",
			Cost: 25,
			Desc: "Decrease your energy production 2 steps. Increase your steel production 2 steps and titanium production 1 step.",
		}},
	}
	enabler := CardEval{Name: "Power Infrastructure", Type: "automated", Cost: 8, Desc: "Increase your energy production 2 steps."}
	filler := CardEval{Name: "Filler", Type: "automated", Cost: 8, Desc: "Gain 3 MC."}

	if productionEnablerBonus(enabler, state, nil) <= productionEnablerBonus(filler, state, nil)+80 {
		t.Fatalf("enabler bonus = %d, filler bonus = %d; want hand blocked-card enabler boosted", productionEnablerBonus(enabler, state, nil), productionEnablerBonus(filler, state, nil))
	}
}

func TestDiscardPromptChoosesWeakestCard(t *testing.T) {
	group := InitialCardGroup{
		Title: "Select a card to discard",
		Min:   1,
		Max:   1,
		Cards: []InitialCard{
			{Name: "Lightning Harvest", Cost: 8, Detail: "Lightning Harvest: type=automated cost=8 tags=power vp=1 desc=Requires 3 science tags. Increase your energy production and your MC production one step each."},
			{Name: "Rad-Suits", Cost: 6, Detail: "Rad-Suits: type=automated cost=6 vp=1 desc=Requires two cities in play. Increase your MC production 1 step."},
			{Name: "Acquired Company", Cost: 10, Detail: "Acquired Company: type=automated cost=10 tags=earth desc=Increase your MC production 3 steps."},
		},
	}
	state := pressureTestState(5, 1, 40)
	state.My.MC = 30
	state.My.Tags = map[string]int{"science": 1}
	state.Players[0].Cities = 0
	state.Players[1].Cities = 0

	selected := chooseCardIndexesPriority(group, state)
	if len(selected) != 1 {
		t.Fatalf("selected %v, want one discard", selected)
	}
	if selected[0] == 2 {
		t.Fatalf("selected %v, want to keep early Acquired Company", selected)
	}
}

func TestRequirementPenaltyHandlesWordedCityRequirements(t *testing.T) {
	state := pressureTestState(5, 1, 40)
	state.My.Cities = 0
	for i := range state.Players {
		state.Players[i].Cities = 0
	}
	text := normalizeText("Requires two cities in play. Increase your MC production 1 step.")

	req, ok := cityRequirement(text)
	if !ok || req != 2 {
		t.Fatalf("city requirement = %d/%v, want 2/true", req, ok)
	}
	if requirementPenalty(text, state) < 70 {
		t.Fatalf("requirement penalty = %d, want city requirement penalized", requirementPenalty(text, state))
	}
}

func TestPowerPlantStandardProjectUsesHandDetails(t *testing.T) {
	state := &StateSnapshot{
		Generation:          4,
		RemainingGlobalStep: 28,
		My:                  PlayerSnapshot{EnergyProd: 0},
		Hand: []CardEval{{
			Name: "Energy Tapping",
			Type: "automated",
			Cost: 3,
			Desc: "Decrease your energy production 1 step. Increase your MC production 1 step.",
		}},
	}

	withBlockedHand := standardProjectScore("Power Plant:SP", state)
	state.Hand = nil
	withoutBlockedHand := standardProjectScore("Power Plant:SP", state)
	if withBlockedHand <= withoutBlockedHand {
		t.Fatalf("power plant score with blocked hand = %d, without = %d; want hand details to boost enabler", withBlockedHand, withoutBlockedHand)
	}
}

func TestSellPatentsScoresProductionBlockedCards(t *testing.T) {
	state := &StateSnapshot{Generation: 8, RemainingGlobalStep: 18, My: PlayerSnapshot{CardsInHand: 18, EnergyProd: 0}}
	sell := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "Sell Patents:SP", "cards": []any{"Strip Mine"}},
		Titles: []string{
			"Standard projects",
			"card Strip Mine: type=automated cost=25 tags=building desc=Decrease your energy production 2 steps. Increase your steel production 2 steps and titanium production 1 step.",
			"card Sell Patents:SP",
		},
	}

	if sellPatentsScore(sell, state, cardDetailsByName(sell.Titles)) <= 0 {
		t.Fatalf("sell patents score = %d, want positive score for blocked card in large hand", sellPatentsScore(sell, state, cardDetailsByName(sell.Titles)))
	}
}

func TestSellPatentsScoresDeadCardsInBloatedHand(t *testing.T) {
	state := &StateSnapshot{
		Generation:          12,
		Oxygen:              12,
		Oceans:              8,
		Temperature:         4,
		RemainingGlobalStep: 3,
		My:                  PlayerSnapshot{CardsInHand: 26},
	}
	sell := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "Sell Patents:SP", "cards": []any{"Arctic Algae"}},
		Titles: []string{
			"Standard projects",
			"card Arctic Algae: type=automated cost=12 desc=Requires max 6% oxygen. Increase your plant production 1 step.",
			"card Sell Patents:SP",
		},
	}
	pass := BotAction{Response: map[string]any{"type": "pass"}, Titles: []string{"Pass"}}

	chosen := choosePriority([]BotAction{pass, sell}, testRand(), state)
	if !strings.Contains(strings.ToLower(strings.Join(chosen.Titles, " ")), "sell patents") {
		t.Fatalf("choosePriority picked %q, want Sell Patents", actionSummary(chosen, state))
	}
}

func TestSellPatentsCardPromptSelectsWeakCards(t *testing.T) {
	group := InitialCardGroup{
		Title: "Sell patents",
		Min:   0,
		Max:   4,
		Cards: []InitialCard{
			{Name: "Arctic Algae", Cost: 12, Detail: "Arctic Algae: type=automated cost=12 desc=Requires max 6% oxygen. Increase your plant production 1 step."},
			{Name: "Development Center", Cost: 11, Detail: "Development Center: type=active cost=11 tags=science,building action=yes desc=Action: spend 1 energy to draw 1 card."},
			{Name: "Asteroid", Cost: 14, Detail: "Asteroid: type=event cost=14 tags=space,event desc=Raise temperature 1 step."},
			{Name: "Power Plant", Cost: 4, Detail: "Power Plant: type=automated cost=4 tags=power,building desc=Increase your energy production 1 step."},
		},
	}
	state := pressureTestState(5, 7, 10)
	state.Oxygen = 12
	state.My.CardsInHand = 24
	state.Hand = []CardEval{{
		Name: "Energy Tapping",
		Type: "automated",
		Cost: 3,
		Desc: "Decrease your energy production 1 step. Increase your MC production 1 step.",
	}}

	selected := chooseCardIndexesPriority(group, state)
	if !containsInt(selected, 0) || !containsInt(selected, 1) {
		t.Fatalf("selected %v, want dead requirement and late engine cards sold", selected)
	}
	if containsInt(selected, 2) || containsInt(selected, 3) {
		t.Fatalf("selected %v, want useful terraforming/enabler cards kept", selected)
	}
}

func TestPlayerTargetAvoidsSelfForProductionAttack(t *testing.T) {
	state := pressureTestState(5, 5, 16)
	state.My.Color = "blue"
	state.Players[0] = PlayerSnapshot{Color: "blue", PlantProd: 1, Plants: 2}
	state.Players[1] = PlayerSnapshot{Color: "red", PlantProd: 3, Plants: 5}
	self := BotAction{
		Response: map[string]any{"type": "player", "player": "blue"},
		Titles:   []string{"Select player to decrease plant production by 1 step(s)"},
	}
	red := BotAction{
		Response: map[string]any{"type": "player", "player": "red"},
		Titles:   []string{"Select player to decrease plant production by 1 step(s)"},
	}

	chosen := choosePriority([]BotAction{self, red}, testRand(), state)
	if findString(chosen.Response, "player") != "red" {
		t.Fatalf("choosePriority picked %q, want opponent target", actionSummary(chosen, state))
	}
}

func TestActionSummaryWarnsWhenOceanTrackMaxed(t *testing.T) {
	state := pressureTestState(5, 9, 4)
	state.Oceans = maxOceans
	action := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "Subterranean Reservoir"},
		Titles: []string{
			"Take your next action",
			"card Subterranean Reservoir: type=automated cost=11 desc=Place 1 ocean tile.",
		},
	}

	summary := actionSummary(action, state)
	if !strings.Contains(summary, "oceanTrackMaxed=9/9") {
		t.Fatalf("actionSummary = %q, want maxed ocean warning", summary)
	}
}

func TestPassDoesNotBeatSpendableLateActionWhenCashRich(t *testing.T) {
	state := pressureTestState(5, 7, 2)
	state.My.MC = 80
	action := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "Asteroid:SP", "payment": map[string]any{"megacredits": 14}},
		Titles:   []string{"Take your next action", "Standard projects", "card Asteroid:SP"},
	}
	pass := BotAction{Response: map[string]any{"type": "pass"}, Titles: []string{"Pass"}}

	chosen := choosePriority([]BotAction{action, pass}, testRand(), state)
	if strings.Contains(strings.ToLower(strings.Join(chosen.Titles, " ")), "pass") {
		t.Fatalf("choosePriority picked %q, want spendable late action over pass", actionSummary(chosen, state))
	}
}

func TestPassDoesNotBeatAvailableStandardProjectLate(t *testing.T) {
	state := pressureTestState(5, 16, 14)
	state.My.MC = 220
	state.My.CardsInHand = 0
	city := BotAction{
		Response: map[string]any{"type": "projectCard", "card": "City", "payment": map[string]any{"megacredits": 25}},
		Titles:   []string{"Take your next action", "Standard projects", "card City:SP"},
	}
	pass := BotAction{Response: map[string]any{"type": "pass"}, Titles: []string{"Pass"}}

	chosen := choosePriority([]BotAction{pass, city}, testRand(), state)
	if strings.Contains(strings.ToLower(strings.Join(chosen.Titles, " ")), "pass") {
		t.Fatalf("choosePriority picked %q, want available standard project over pass", actionSummary(chosen, state))
	}
}

func TestConvertHeatBeatsPass(t *testing.T) {
	state := pressureTestState(5, 9, 12)
	state.My.Heat = 19
	convert := BotAction{
		Response: map[string]any{"type": "option"},
		Titles:   []string{"Take your next action", "Convert 8 heat into temperature"},
	}
	pass := BotAction{Response: map[string]any{"type": "pass"}, Titles: []string{"Pass"}}

	chosen := choosePriority([]BotAction{pass, convert}, testRand(), state)
	if strings.Contains(strings.ToLower(strings.Join(chosen.Titles, " ")), "pass") {
		t.Fatalf("choosePriority picked %q, want convert heat over pass", actionSummary(chosen, state))
	}
}

func TestConvertHeatDoesNotBlockPassAtMaxTemperature(t *testing.T) {
	state := pressureTestState(5, 8, 12)
	state.Temperature = maxTemperature
	state.My.Heat = 19
	convert := BotAction{
		Response: map[string]any{"type": "option"},
		Titles:   []string{"Take your next action", "Convert 8 heat into temperature"},
	}
	pass := BotAction{Response: map[string]any{"type": "pass"}, Titles: []string{"Pass"}}

	chosen := choosePriority([]BotAction{pass, convert}, testRand(), state)
	if !strings.Contains(strings.ToLower(strings.Join(chosen.Titles, " ")), "pass") {
		t.Fatalf("choosePriority picked %q, want pass over heat conversion at max temperature", actionSummary(chosen, state))
	}
	if usefulConversionAvailable([]BotAction{convert}, state) {
		t.Fatalf("heat conversion at max temperature must not count as useful")
	}
}

func TestConvertPlantsSpaceBeatsPass(t *testing.T) {
	state := cityTestState(map[string]*BoardSpace{
		"greenery": {
			ID:               "greenery",
			SpaceType:        "land",
			AdjacentMyCities: 1,
			AdjacentOceans:   1,
		},
	})
	state.Generation = 9
	state.RemainingGlobalStep = 12
	state.My.Color = "red"
	state.My.Plants = 10
	state.My.Cities = 1
	convert := BotAction{
		Response: map[string]any{"type": "space", "spaceId": "greenery"},
		Titles:   []string{"Convert 8 plants into greenery"},
	}
	pass := BotAction{Response: map[string]any{"type": "pass"}, Titles: []string{"Pass"}}

	chosen := choosePriority([]BotAction{pass, convert}, testRand(), state)
	if strings.Contains(strings.ToLower(strings.Join(chosen.Titles, " ")), "pass") {
		t.Fatalf("choosePriority picked %q, want convert plants over pass", actionSummary(chosen, state))
	}
}

func TestEarlyAwardWaitsBeforeMilestones(t *testing.T) {
	state := pressureTestState(5, 2, 34)
	state.My.MC = 40
	state.Milestones = []MilestoneState{{Name: "Gardener"}, {Name: "Builder"}}
	state.Awards = []AwardState{{
		Name:      "Scientist",
		Mine:      4,
		BestOther: 1,
		Rank:      1,
	}}
	award := BotAction{
		Response: map[string]any{"type": "fundAward", "award": "Scientist"},
		Titles:   []string{"Fund award Scientist"},
	}
	pass := BotAction{Response: map[string]any{"type": "pass"}, Titles: []string{"Pass"}}

	chosen := choosePriority([]BotAction{award, pass}, testRand(), state)
	if !strings.Contains(strings.ToLower(strings.Join(chosen.Titles, " ")), "pass") {
		t.Fatalf("choosePriority picked %q, want early award deferred", actionSummary(chosen, state))
	}
}

func TestCurrentStructuredOutputModeKeepsAutoStrictUntilSuccess(t *testing.T) {
	ai := &AIChooser{structured: StructuredOutputAuto}
	if got := ai.currentStructuredOutputMode(); got != StructuredOutputStrict {
		t.Fatalf("current structured output mode = %q, want strict", got)
	}

	ai.rememberStructuredOutputMode(StructuredOutputRelaxed)
	if got := ai.currentStructuredOutputMode(); got != StructuredOutputRelaxed {
		t.Fatalf("current structured output mode = %q, want relaxed after successful downgrade", got)
	}
}

func TestCurrentStructuredOutputModeHonorsForcedMode(t *testing.T) {
	ai := &AIChooser{structured: StructuredOutputJSON, activeMode: StructuredOutputStrict}
	if got := ai.currentStructuredOutputMode(); got != StructuredOutputJSON {
		t.Fatalf("current structured output mode = %q, want forced json", got)
	}
}

func TestDebugReasoningLogsCompatibleResponseFields(t *testing.T) {
	var buf bytes.Buffer
	ai := &AIChooser{debug: true, debugLog: log.New(&buf, "", 0)}
	choiceReasoning := "choice trace"
	messageReasoning := "message trace"
	reasoningContent := "reasoning content trace"

	ai.debugReasoning(openrouter.ChatCompletionResponse{
		Usage: &openrouter.Usage{
			CompletionTokenDetails: openrouter.CompletionTokenDetails{ReasoningTokens: 42},
		},
		Choices: []openrouter.ChatCompletionChoice{{
			Reasoning: &choiceReasoning,
			ReasoningDetails: []openrouter.ChatCompletionReasoningDetails{{
				Type: openrouter.ReasoningDetailsTypeText,
				Text: "detail trace",
			}},
			Message: openrouter.ChatCompletionMessage{
				Reasoning:        &messageReasoning,
				ReasoningContent: &reasoningContent,
				ReasoningDetails: []openrouter.ChatCompletionReasoningDetails{{
					Type:    openrouter.ReasoningDetailsTypeSummary,
					Summary: "summary trace",
				}},
			},
		}},
	})

	got := buf.String()
	for _, want := range []string{"AI reasoning tokens: 42", "choice trace", "message trace", "reasoning content trace", "detail trace", "summary trace"} {
		if !strings.Contains(got, want) {
			t.Fatalf("debug reasoning log %q does not contain %q", got, want)
		}
	}
}

func cityTestState(spaces map[string]*BoardSpace) *StateSnapshot {
	state := &StateSnapshot{
		Generation:          10,
		RemainingGlobalStep: 10,
		My: PlayerSnapshot{
			Cities: 1,
		},
		Board: BoardAnalysis{Spaces: spaces},
	}
	return state
}

func pressureTestState(players int, generation int, remainingSteps int) *StateSnapshot {
	state := &StateSnapshot{
		Generation:          generation,
		RemainingGlobalStep: remainingSteps,
		My:                  PlayerSnapshot{Color: "red"},
	}
	for i := 0; i < players; i++ {
		color := "red"
		if i > 0 {
			color = string(rune('a' + i))
		}
		state.Players = append(state.Players, PlayerSnapshot{Color: color})
	}
	return state
}

func testRand() *rand.Rand {
	return rand.New(rand.NewSource(1))
}
