package main

import (
	"strings"
	"testing"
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
