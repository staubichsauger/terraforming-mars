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

func testRand() *rand.Rand {
	return rand.New(rand.NewSource(1))
}
