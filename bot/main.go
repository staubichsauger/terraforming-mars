package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	openrouter "github.com/revrost/go-openrouter"
)

type Strategy string

const (
	StrategyPriority Strategy = "priority"
	StrategyRandom   Strategy = "random"
	StrategyAI       Strategy = "ai"
)

type StructuredOutputMode string

const (
	StructuredOutputAuto    StructuredOutputMode = "auto"
	StructuredOutputStrict  StructuredOutputMode = "strict"
	StructuredOutputRelaxed StructuredOutputMode = "relaxed"
	StructuredOutputJSON    StructuredOutputMode = "json"
	StructuredOutputOff     StructuredOutputMode = "off"
)

type Bot struct {
	baseURL, playerID string
	client            *http.Client
	rng               *rand.Rand
	strategy          Strategy
	ai                *AIChooser
	debugLogFile      *os.File
}

type BotAction struct {
	Response map[string]any `json:"response"`
	Titles   []string       `json:"titles"`
}

type InitialCardGroup struct {
	Title string
	Min   int
	Max   int
	Cards []InitialCard
}

type InitialCard struct {
	Name   string
	Cost   int
	Detail string
}

type ActionsModel struct {
	ID         string         `json:"id"`
	RunID      any            `json:"runId"`
	WaitingFor map[string]any `json:"waitingFor"`
	Actions    []BotAction    `json:"actions"`
}

type AIChooser struct {
	client        *openrouter.Client
	model         string
	maxOptions    int
	debug         bool
	debugLog      *log.Logger
	reasoning     string
	structured    StructuredOutputMode
	activeMode    StructuredOutputMode
	timeout       time.Duration
	retries       int
	lastNote      string
	lastReason    string
	lastReasoning string
	personality   string
}

type StateSnapshot struct {
	Summary             string
	Generation          int
	Phase               string
	Temperature         int
	Oxygen              int
	Oceans              int
	RemainingGlobalStep int
	My                  PlayerSnapshot
	Players             []PlayerSnapshot
	Milestones          []MilestoneState
	Awards              []AwardState
	Board               BoardAnalysis
	Hand                []CardEval
}

type BoardAnalysis struct {
	Spaces map[string]*BoardSpace
}

type BoardSpace struct {
	ID        string
	X, Y      int
	SpaceType string
	Bonus     []string
	TileType  string
	Color     string
	Highlight string
	Adjacent  []string

	AdjacentMyCities           int
	AdjacentOpponentCities     int
	AdjacentMyGreeneries       int
	AdjacentOpponentGreeneries int
	AdjacentOceans             int
	AdjacentEmpty              int
}

type CitySiteEstimate struct {
	Space          *BoardSpace
	Score          int
	CurrentVP      int
	FutureGreenery int
}

type PlayerSnapshot struct {
	Color                                     string
	TR, VP                                    int
	MC, Steel, Titanium, Plants, Energy, Heat int
	MCProd, SteelProd, TitaniumProd           int
	PlantProd, EnergyProd, HeatProd           int
	CardsInHand, Cities, BlueActions          int
	Passed, Active                            bool
	Tags                                      map[string]int
}

type MilestoneState struct {
	Name            string
	ClaimedBy       string
	Mine, BestOther int
	Claimable       bool
}

type AwardState struct {
	Name                  string
	FundedBy              string
	Mine, Best, BestOther int
	Rank                  int
}

type CardEval struct {
	Name      string
	Type      string
	Cost      int
	Tags      []string
	VP        int
	SpecialVP bool
	Action    bool
	Desc      string
}

const (
	maxTemperature = 8
	maxOxygen      = 14
	maxOceans      = 9
)

func main() {
	playerURL := flag.String("url", "", "Terraforming Mars player URL, e.g. http://localhost:8080/player?id=...")
	poll := flag.Duration("poll", 2*time.Second, "poll interval")
	seed := flag.Int64("seed", time.Now().UnixNano(), "random seed")
	strategy := flag.String("strategy", "priority", "strategy: priority, random, ai")
	model := flag.String("model", getenv("OPENROUTER_MODEL", "openai/gpt-4o-mini"), "OpenRouter model for -strategy ai")
	maxAIOptions := flag.Int("ai-options", 80, "maximum options sent to AI after priority prefiltering")
	debugAI := flag.Bool("debug-ai", false, "log OpenRouter prompts and raw responses")
	debugToLog := flag.String("debug-to-log", "", "write AI debug prompts and raw responses to this log file instead of normal logs; implies -debug-ai")
	reasoningEffort := flag.String("reasoning-effort", "", "OpenRouter reasoning effort for supported models: xhigh, high, medium, low, minimal, none")
	structuredOutput := flag.String("structured-output", "auto", "structured output mode: auto, strict, relaxed, json, off")
	aiTimeout := flag.Duration("ai-timeout", 30*time.Second, "timeout per OpenRouter request")
	aiRetries := flag.Int("ai-retries", 2, "OpenRouter retries after the first failed attempt")
	personalityPath := flag.String("personality", "", "path to a personality prompt file for -strategy ai")
	flag.Parse()
	if *playerURL == "" {
		log.Fatal("missing -url")
	}
	bot, err := NewBot(*playerURL, *seed, Strategy(*strategy), *model, *maxAIOptions, *debugAI, *debugToLog, *reasoningEffort, *structuredOutput, *aiTimeout, *aiRetries, *personalityPath)
	if err != nil {
		log.Fatal(err)
	}
	if bot.debugLogFile != nil {
		defer bot.debugLogFile.Close()
	}
	log.Printf("bot connected for player %s at %s using %s", bot.playerID, bot.baseURL, bot.strategy)
	for {
		actions, err := bot.FetchActions()
		if err != nil {
			log.Printf("fetch actions failed: %v", err)
			time.Sleep(*poll)
			continue
		}
		if len(actions.Actions) == 0 && actions.WaitingFor != nil {
			log.Printf("waiting for %s but legal action API returned no actions: %s", actions.WaitingFor["type"], pretty(actions.WaitingFor))
		}
		if len(actions.Actions) > 0 {
			action := bot.Choose(actions.Actions)
			resp := action.Response
			if actions.RunID != nil {
				resp["runId"] = actions.RunID
			}
			log.Printf("playing p%d of %d legal actions: %s titles=%v", priority(action), len(actions.Actions), pretty(resp), action.Titles)
			if err := bot.Post(resp); err != nil {
				log.Printf("post failed: %v", err)
			}
		} else if resp, ok := bot.ChooseWaitingFor(actions.WaitingFor); ok {
			if actions.RunID != nil {
				resp["runId"] = actions.RunID
			}
			log.Printf("playing direct response for %s: %s", actions.WaitingFor["type"], pretty(resp))
			if err := bot.Post(resp); err != nil {
				log.Printf("post failed: %v", err)
			}
		}
		time.Sleep(*poll)
	}
}

func NewBot(playerURL string, seed int64, strategy Strategy, model string, maxAIOptions int, debugAI bool, debugLogPath string, reasoningEffort string, structuredOutput string, aiTimeout time.Duration, aiRetries int, personalityPath string) (*Bot, error) {
	u, err := url.Parse(playerURL)
	if err != nil {
		return nil, err
	}
	id := u.Query().Get("id")
	if id == "" {
		return nil, fmt.Errorf("player url has no id query parameter")
	}
	base := *u
	base.Path = strings.TrimSuffix(base.Path, "/")
	if i := strings.Index(base.Path, "/player"); i >= 0 {
		base.Path = base.Path[:i]
	}
	base.RawQuery, base.Fragment = "", ""
	bot := &Bot{baseURL: strings.TrimRight(base.String(), "/"), playerID: id, client: &http.Client{Timeout: 20 * time.Second}, rng: rand.New(rand.NewSource(seed)), strategy: strategy}
	if strategy == StrategyAI {
		key := os.Getenv("OPENROUTER_API_KEY")
		if key == "" {
			return nil, fmt.Errorf("OPENROUTER_API_KEY is required for -strategy ai")
		}
		if err := validateReasoningEffort(reasoningEffort); err != nil {
			return nil, err
		}
		structuredMode, err := parseStructuredOutputMode(structuredOutput)
		if err != nil {
			return nil, err
		}
		personality := ""
		if personalityPath != "" {
			body, err := os.ReadFile(personalityPath)
			if err != nil {
				return nil, fmt.Errorf("read personality file %q: %w", personalityPath, err)
			}
			personality = strings.TrimSpace(string(body))
			log.Printf("AI personality loaded from %s", personalityPath)
		}
		var debugLog *log.Logger
		if debugLogPath != "" {
			f, err := os.OpenFile(debugLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
			if err != nil {
				return nil, fmt.Errorf("open debug log %q: %w", debugLogPath, err)
			}
			bot.debugLogFile = f
			debugLog = log.New(f, "", log.LstdFlags)
			debugAI = true
			log.Printf("AI debug prompts/responses logging to %s", debugLogPath)
		}
		bot.ai = &AIChooser{client: openrouter.NewClient(key, openrouter.WithXTitle("Terraforming Mars Bot")), model: model, maxOptions: maxAIOptions, debug: debugAI, debugLog: debugLog, reasoning: reasoningEffort, structured: structuredMode, timeout: aiTimeout, retries: aiRetries, personality: personality}
	}
	return bot, nil
}

func (b *Bot) FetchActions() (*ActionsModel, error) {
	u := fmt.Sprintf("%s/api/bot/actions?id=%s", b.baseURL, url.QueryEscape(b.playerID))
	res, err := b.client.Get(u)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(res.Body)
		return nil, fmt.Errorf("GET %s: %s", res.Status, string(body))
	}
	var model ActionsModel
	return &model, json.NewDecoder(res.Body).Decode(&model)
}

func (b *Bot) FetchState() *StateSnapshot {
	u := fmt.Sprintf("%s/api/bot/player?id=%s", b.baseURL, url.QueryEscape(b.playerID))
	res, err := b.client.Get(u)
	if err != nil {
		return &StateSnapshot{Summary: "state unavailable"}
	}
	defer res.Body.Close()
	var d map[string]any
	if json.NewDecoder(res.Body).Decode(&d) != nil {
		return &StateSnapshot{Summary: "state unavailable"}
	}
	p, _ := d["thisPlayer"].(map[string]any)
	g, _ := d["game"].(map[string]any)
	color := fmt.Sprint(p["color"])
	passed := stringSet(g["passedPlayers"])
	state := &StateSnapshot{
		Generation:  num(g["generation"]),
		Phase:       fmt.Sprint(g["phase"]),
		Temperature: num(g["temperature"]),
		Oxygen:      num(g["oxygenLevel"]),
		Oceans:      num(g["oceans"]),
		My:          playerSnapshot(p, passed),
	}
	state.RemainingGlobalStep = remainingGlobalSteps(state)
	state.Milestones = collectMilestones(g, color)
	state.Awards = collectAwards(g, color)
	state.Board = analyzeBoard(g, color)
	state.Hand = collectCardEvals(d["cardsInHand"])
	if players, ok := d["players"].([]any); ok {
		for _, item := range players {
			if m, ok := item.(map[string]any); ok {
				state.Players = append(state.Players, playerSnapshot(m, passed))
			}
		}
	}
	state.Summary = strings.Join([]string{
		fmt.Sprintf("stage=%s pace=%s gen=%d phase=%s", gameStage(state), terraformingPaceLabel(state), state.Generation, state.Phase),
		fmt.Sprintf("globals(temp/oxy/oceans)=%d/%d/%d remainingSteps=%d", state.Temperature, state.Oxygen, state.Oceans, state.RemainingGlobalStep),
		"me=" + playerLine(state.My),
		"players=" + strings.Join(playerLines(state.Players), " | "),
		fmt.Sprintf("HAND_ALREADY_OWNED_AND_PLAYABLE=%v", cardModelsSummary(d["cardsInHand"], 14)),
		fmt.Sprintf("DRAFTED_NOT_YET_BOUGHT=%v", cardModelsSummary(d["draftedCards"], 10)),
		fmt.Sprintf("SETUP_CORP_CHOICES_ONLY=%v", cardModelsSummary(d["dealtCorporationCards"], 4)),
		fmt.Sprintf("SETUP_PRELUDE_CHOICES_ONLY=%v", cardModelsSummary(d["dealtPreludeCards"], 6)),
		fmt.Sprintf("SETUP_PROJECT_CHOICES_ONLY=%v", cardModelsSummary(d["dealtProjectCards"], 12)),
		"milestones=" + milestonesSummary(state.Milestones),
		"awards=" + awardsSummary(state.Awards),
		"PLAYED_TABLEAU_ALREADY_IN_PLAY=" + tableauSummary(d, color),
		"board=" + state.Board.Summary(),
	}, "\n")
	return state
}

func (b *Bot) FetchStateSummary() string {
	return b.FetchState().Summary
}

func (b *Bot) Choose(actions []BotAction) BotAction {
	state := b.FetchState()
	switch b.strategy {
	case StrategyRandom:
		return actions[b.rng.Intn(len(actions))]
	case StrategyAI:
		if a, err := b.ai.Choose(context.Background(), state, actions); err == nil {
			return a
		} else {
			log.Fatalf("AI failed after retries: %v", err)
		}
	}
	return choosePriority(actions, b.rng, state)
}

func (b *Bot) ChooseWaitingFor(waitingFor map[string]any) (map[string]any, bool) {
	if waitingFor == nil {
		return nil, false
	}
	if fmt.Sprint(waitingFor["type"]) == "card" {
		return b.ChooseCardPrompt(waitingFor)
	}
	if fmt.Sprint(waitingFor["type"]) != "initialCards" {
		return nil, false
	}
	groups := initialCardGroups(waitingFor)
	if len(groups) == 0 {
		return nil, false
	}
	state := b.FetchState()
	var selections [][]int
	if b.strategy == StrategyAI {
		if picked, err := b.ai.ChooseInitialCards(context.Background(), state, groups); err == nil {
			selections = picked
		} else {
			log.Fatalf("AI initial card selection failed after retries: %v", err)
		}
	}
	if selections == nil {
		selections = chooseInitialCardsPriority(groups, state)
	}
	responses := make([]any, len(groups))
	for i, group := range groups {
		cards := []string{}
		for _, idx := range selections[i] {
			if idx >= 0 && idx < len(group.Cards) {
				cards = append(cards, group.Cards[idx].Name)
			}
		}
		responses[i] = map[string]any{"type": "card", "cards": cards}
	}
	return map[string]any{"type": "initialCards", "responses": responses}, true
}

func (b *Bot) ChooseCardPrompt(waitingFor map[string]any) (map[string]any, bool) {
	group := initialCardGroupFromInput(waitingFor)
	if len(group.Cards) == 0 {
		return nil, false
	}
	state := b.FetchState()
	var selected []int
	if b.strategy == StrategyAI {
		if picked, err := b.ai.ChooseCardIndexes(context.Background(), state, group); err == nil {
			selected = picked
		} else {
			log.Fatalf("AI card selection failed after retries: %v", err)
		}
	}
	if selected == nil {
		selected = chooseCardIndexesPriority(group, state)
	}
	cards := []string{}
	for _, idx := range selected {
		if idx >= 0 && idx < len(group.Cards) {
			cards = append(cards, group.Cards[idx].Name)
		}
	}
	return map[string]any{"type": "card", "cards": cards}, true
}

func initialCardGroups(input map[string]any) []InitialCardGroup {
	options, ok := input["options"].([]any)
	if !ok {
		return nil
	}
	groups := []InitialCardGroup{}
	for _, option := range options {
		m, ok := option.(map[string]any)
		if !ok || fmt.Sprint(m["type"]) != "card" {
			return nil
		}
		groups = append(groups, initialCardGroupFromInput(m))
	}
	return groups
}

func initialCardGroupFromInput(m map[string]any) InitialCardGroup {
	group := InitialCardGroup{
		Title: fmt.Sprint(m["title"]),
		Min:   num(m["min"]),
		Max:   num(m["max"]),
	}
	if cards, ok := m["cards"].([]any); ok {
		for _, item := range cards {
			card, ok := item.(map[string]any)
			if !ok || card["isDisabled"] == true {
				continue
			}
			group.Cards = append(group.Cards, InitialCard{
				Name:   fmt.Sprint(card["name"]),
				Cost:   num(card["calculatedCost"]),
				Detail: cleanString(card["botCardDetail"]),
			})
		}
	}
	if group.Max > len(group.Cards) {
		group.Max = len(group.Cards)
	}
	if group.Min > group.Max {
		group.Min = group.Max
	}
	return group
}

func chooseInitialCardsPriority(groups []InitialCardGroup, state *StateSnapshot) [][]int {
	selections := make([][]int, len(groups))
	for i, group := range groups {
		selections[i] = chooseCardIndexesPriority(group, state)
	}
	return selections
}

func chooseCardIndexesPriority(group InitialCardGroup, state *StateSnapshot) []int {
	if isSellPatentsSelection(group) {
		return chooseSellPatentIndexesPriority(group, state)
	}
	if isDiscardSelection(group) {
		return chooseDiscardIndexesPriority(group, state)
	}
	type rankedCard struct {
		idx   int
		score int
	}
	kind := initialGroupKind(group)
	ranked := make([]rankedCard, 0, len(group.Cards))
	for idx, card := range group.Cards {
		detail, ok := parseCardEval("card " + card.Detail)
		if !ok {
			detail = CardEval{Name: card.Name, Cost: card.Cost}
		}
		if detail.Name == "" {
			detail.Name = card.Name
		}
		if detail.Cost == 0 {
			detail.Cost = card.Cost
		}
		score := cardKeepValue(detail, state)
		score += productionEnablerBonus(detail, state, group.Cards)
		switch kind {
		case "corporation":
			if detail.Type == "" {
				detail.Type = "corporation"
			}
			score = cardKeepValue(detail, state)
		case "prelude":
			if detail.Type == "" {
				detail.Type = "prelude"
			}
			score = cardKeepValue(detail, state)
		case "project":
			score -= projectCardBuyTax(group, state)
			if score < 35 {
				score -= 30
			}
		}
		ranked = append(ranked, rankedCard{idx: idx, score: score})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].idx < ranked[j].idx
	})
	target := group.Min
	switch kind {
	case "corporation", "ceo":
		target = minInt(group.Max, maxInt(group.Min, 1))
	case "prelude":
		target = group.Max
	case "project":
		target = minInt(group.Max, maxInt(group.Min, openingProjectTarget(state)))
		if group.Max <= 4 {
			target = group.Min
		}
	}
	selectionMax := group.Max
	if kind == "project" && isInitialProjectSelection(state) && group.Max > 4 {
		selectionMax = minInt(group.Max, openingProjectTarget(state)+1)
	}
	selected := []int{}
	for _, item := range ranked {
		if len(selected) >= selectionMax {
			break
		}
		if len(selected) >= target && item.score < cardSelectionKeepThreshold(kind, state) {
			continue
		}
		selected = append(selected, item.idx)
	}
	for _, item := range ranked {
		if len(selected) >= group.Min {
			break
		}
		if !containsInt(selected, item.idx) {
			selected = append(selected, item.idx)
		}
	}
	sort.Ints(selected)
	return selected
}

func isSellPatentsSelection(group InitialCardGroup) bool {
	title := strings.ToLower(group.Title)
	return strings.Contains(title, "sell patents")
}

func isDiscardSelection(group InitialCardGroup) bool {
	title := strings.ToLower(group.Title)
	return strings.Contains(title, "discard") && !strings.Contains(title, "sell patents")
}

func isDiscardPromptText(text string) bool {
	return strings.Contains(text, "discard") && !strings.Contains(text, "sell patents")
}

func chooseDiscardIndexesPriority(group InitialCardGroup, state *StateSnapshot) []int {
	type rankedCard struct {
		idx   int
		score int
	}
	ranked := make([]rankedCard, 0, len(group.Cards))
	for idx, card := range group.Cards {
		detail, ok := parseCardEval("card " + card.Detail)
		if !ok {
			detail = CardEval{Name: card.Name, Cost: card.Cost}
		}
		if detail.Name == "" {
			detail.Name = card.Name
		}
		if detail.Cost == 0 {
			detail.Cost = card.Cost
		}
		ranked = append(ranked, rankedCard{idx: idx, score: discardCandidateScore(detail, state)})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].idx < ranked[j].idx
	})
	threshold := 95 - minInt(handSizePressure(state)*3, 30)
	selected := []int{}
	for _, item := range ranked {
		if len(selected) >= group.Max {
			break
		}
		if len(selected) >= group.Min && item.score < threshold {
			continue
		}
		selected = append(selected, item.idx)
	}
	for _, item := range ranked {
		if len(selected) >= group.Min {
			break
		}
		if !containsInt(selected, item.idx) {
			selected = append(selected, item.idx)
		}
	}
	sort.Ints(selected)
	return selected
}

func chooseSellPatentIndexesPriority(group InitialCardGroup, state *StateSnapshot) []int {
	type rankedCard struct {
		idx   int
		score int
	}
	ranked := make([]rankedCard, 0, len(group.Cards))
	for idx, card := range group.Cards {
		detail, ok := parseCardEval("card " + card.Detail)
		if !ok {
			detail = CardEval{Name: card.Name, Cost: card.Cost}
		}
		if detail.Name == "" {
			detail.Name = card.Name
		}
		if detail.Cost == 0 {
			detail.Cost = card.Cost
		}
		ranked = append(ranked, rankedCard{idx: idx, score: sellCandidateScore(detail, state)})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].idx < ranked[j].idx
	})
	threshold := 70 - minInt(handSizePressure(state)*2, 20)
	if state != nil && state.My.CardsInHand >= 20 {
		threshold -= 8
	}
	selected := []int{}
	for _, item := range ranked {
		if len(selected) >= group.Max {
			break
		}
		if len(selected) >= group.Min && item.score < threshold {
			continue
		}
		selected = append(selected, item.idx)
	}
	for _, item := range ranked {
		if len(selected) >= group.Min {
			break
		}
		if !containsInt(selected, item.idx) {
			selected = append(selected, item.idx)
		}
	}
	sort.Ints(selected)
	return selected
}

func cardSelectionKeepThreshold(kind string, state *StateSnapshot) int {
	stage := "mid"
	handPressure := handSizePressure(state)
	paceStrictness := cardSelectionPaceStrictness(state)
	if state != nil {
		stage = gameStage(state)
	}
	switch kind {
	case "project":
		extra := handPressure*9 + paceStrictness*4
		if isInitialProjectSelection(state) {
			extra += 28 + paceStrictness*6
		}
		if stage == "early" {
			return 42 + extra
		}
		if stage == "late" {
			return maxInt(45, 70+extra-lateCashUseRelief(state))
		}
		return 48 + extra
	case "prelude", "corporation", "ceo":
		return -1 << 20
	default:
		return 30 + handPressure*6 + paceStrictness*4
	}
}

func projectCardBuyTax(group InitialCardGroup, state *StateSnapshot) int {
	tax := 18
	if isInitialProjectSelection(state) && group.Max > 4 {
		tax += 10
	}
	tax += cardSelectionPaceStrictness(state) * 3
	if isInitialProjectSelection(state) {
		tax += cardSelectionPaceStrictness(state) * 3
	}
	if state != nil && gameStage(state) == "late" {
		tax -= minInt(18, lateCashUseRelief(state)/4)
		if tax < 0 {
			tax = 0
		}
	}
	return tax
}

func isInitialProjectSelection(state *StateSnapshot) bool {
	return state == nil || (state.Generation <= 1 && state.My.CardsInHand == 0)
}

func openingProjectTarget(state *StateSnapshot) int {
	target := 5
	switch pace := cardPaceStrictness(state); {
	case pace >= 6:
		target = 4
	case pace >= 3:
		target = 5
	default:
		target = 6
	}
	if !isInitialProjectSelection(state) {
		target = 5
	}
	return target
}

func cardPaceStrictness(state *StateSnapshot) int {
	if state == nil {
		return 0
	}
	players := playerCount(state)
	strictness := maxInt(0, players-2) * 2
	left := targetFinishGeneration(players) - state.Generation
	if left <= 5 {
		strictness += maxInt(0, players-2)
	}
	if left <= 3 {
		strictness += maxInt(0, players-1)
	}
	if left <= 1 {
		strictness += 2
	}
	if state.Generation <= 1 {
		strictness = maxInt(0, players-2) * 2
	}
	return strictness
}

func cardSelectionPaceStrictness(state *StateSnapshot) int {
	strictness := cardPaceStrictness(state)
	if state != nil && gameStage(state) == "late" {
		return minInt(strictness, 6)
	}
	return minInt(strictness, 8)
}

func engineTimingStrictness(state *StateSnapshot) int {
	return minInt(cardPaceStrictness(state), 6)
}

func lateCashUseRelief(state *StateSnapshot) int {
	if state == nil || gameStage(state) != "late" {
		return 0
	}
	relief := 0
	if state.My.MC >= 40 {
		relief += 15
	}
	if state.My.MC >= 80 {
		relief += 15
	}
	if state.My.MC >= 150 {
		relief += 20
	}
	if state.My.CardsInHand <= 2 {
		relief += 15
	}
	if state.My.CardsInHand == 0 {
		relief += 10
	}
	if state.RemainingGlobalStep > 0 {
		relief += 10
	}
	return minInt(relief, 70)
}

func handSizePressure(state *StateSnapshot) int {
	if state == nil {
		return 0
	}
	stage := gameStage(state)
	softCap := 10
	switch stage {
	case "early":
		softCap = 12
	case "late":
		softCap = 7
	}
	if state.My.CardsInHand <= softCap {
		return 0
	}
	return state.My.CardsInHand - softCap
}

func cardChoiceDetail(card InitialCard) string {
	if card.Detail != "" {
		return card.Detail
	}
	cost := ""
	if card.Cost > 0 {
		cost = fmt.Sprintf(" cost=%d", card.Cost)
	}
	return card.Name + cost
}

func initialGroupKind(group InitialCardGroup) string {
	title := strings.ToLower(group.Title)
	switch {
	case strings.Contains(title, "corporation"):
		return "corporation"
	case strings.Contains(title, "prelude"):
		return "prelude"
	case strings.Contains(title, "ceo"):
		return "ceo"
	case strings.Contains(title, "project"), strings.Contains(title, "cards to buy"), strings.Contains(title, "card(s) to buy"), strings.Contains(title, "initial cards"):
		return "project"
	default:
		return "card"
	}
}

func choosePriority(actions []BotAction, rng *rand.Rand, state *StateSnapshot) BotAction {
	best := -1 << 30
	bestScore := -1 << 30
	usefulCashOrConversionAvailable := usefulStandardProjectAvailable(actions, state) || usefulConversionAvailable(actions, state)
	short := make([]BotAction, 0, len(actions))
	for _, a := range actions {
		s := strategicScore(a, state)
		c := deterministicActionScore(a, state)
		if usefulCashOrConversionAvailable && isPassAction(a) {
			c -= 3000
			s -= 3000
		}
		if c > best || (c == best && s > bestScore) {
			best, short = c, []BotAction{a}
			bestScore = s
		} else if c == best && s == bestScore {
			short = append(short, a)
		}
	}
	return short[rng.Intn(len(short))]
}

func deterministicActionScore(a BotAction, state *StateSnapshot) int {
	p := priority(a)
	s := strategicScore(a, state)
	text := normalizeText(pretty(a.Response) + " " + strings.Join(a.Titles, " "))
	if strings.Contains(text, "sell patents") {
		p = 70
	}
	if isPassAction(a) {
		p = 30
	}
	if (p >= 800 && !strings.Contains(text, "sell patents")) || s <= -5000 {
		return -100000 + s - p
	}
	// Keep coarse priority as a bias, but let strategic heuristics override it.
	return s - p*8
}

func usefulStandardProjectAvailable(actions []BotAction, state *StateSnapshot) bool {
	for _, a := range actions {
		if !isUsefulStandardProjectAction(a) {
			continue
		}
		if strategicScore(a, state) > -500 {
			return true
		}
	}
	return false
}

func usefulConversionAvailable(actions []BotAction, state *StateSnapshot) bool {
	for _, a := range actions {
		text := normalizeText(pretty(a.Response) + " " + strings.Join(a.Titles, " "))
		if !isConvertHeatAction(text) && !isConvertPlantsAction(text) {
			continue
		}
		if strategicScore(a, state) > -500 {
			return true
		}
	}
	return false
}

func isPassAction(a BotAction) bool {
	text := normalizeText(pretty(a.Response) + " " + strings.Join(a.Titles, " "))
	return strings.Contains(text, "pass")
}

func isUsefulStandardProjectAction(a BotAction) bool {
	text := normalizeText(pretty(a.Response) + " " + strings.Join(a.Titles, " "))
	if !strings.Contains(text, `"type":"projectcard"`) {
		return false
	}
	card := strings.ToLower(findString(a.Response, "card"))
	switch card {
	case "city", "city:sp", "greenery", "greenery:sp", "aquifer", "aquifer:sp", "asteroid:sp":
		return true
	default:
		return false
	}
}

func isConvertHeatAction(text string) bool {
	return (strings.Contains(text, "convert") && strings.Contains(text, "heat") && containsAny(text, "temperature", "temp")) ||
		strings.Contains(text, "convert heat")
}

func isConvertPlantsAction(text string) bool {
	return (strings.Contains(text, "convert") && strings.Contains(text, "plant") && strings.Contains(text, "greenery")) ||
		strings.Contains(text, "convert plants")
}

func (ai *AIChooser) Choose(ctx context.Context, state *StateSnapshot, actions []BotAction) (BotAction, error) {
	var lastErr error
	for attempt := 0; attempt <= ai.retries; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, ai.timeout)
		action, err := ai.chooseOnce(attemptCtx, state, actions)
		cancel()
		if err == nil {
			return action, nil
		}
		lastErr = err
		log.Printf("AI attempt %d/%d failed: %v", attempt+1, ai.retries+1, err)
		if attempt < ai.retries {
			time.Sleep(time.Duration(attempt+1) * time.Second)
		}
	}
	return BotAction{}, lastErr
}

func (ai *AIChooser) debugf(format string, args ...any) {
	if !ai.debug {
		return
	}
	if ai.debugLog != nil {
		ai.debugLog.Printf(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (ai *AIChooser) debugReasoning(resp openrouter.ChatCompletionResponse) {
	reasoning := ai.collectReasoning(resp)
	ai.lastReasoning = truncate(reasoning, 900)
	if !ai.debug {
		return
	}
	if resp.Usage != nil && resp.Usage.CompletionTokenDetails.ReasoningTokens > 0 {
		ai.debugf("AI reasoning tokens: %d", resp.Usage.CompletionTokenDetails.ReasoningTokens)
	}
	for i, choice := range resp.Choices {
		if choice.Reasoning != nil && strings.TrimSpace(*choice.Reasoning) != "" {
			ai.debugf("AI reasoning choice %d: %s", i, *choice.Reasoning)
		}
		msg := choice.Message
		if msg.Reasoning != nil && strings.TrimSpace(*msg.Reasoning) != "" {
			ai.debugf("AI message reasoning choice %d: %s", i, *msg.Reasoning)
		}
		if msg.ReasoningContent != nil && strings.TrimSpace(*msg.ReasoningContent) != "" {
			ai.debugf("AI reasoning content choice %d: %s", i, *msg.ReasoningContent)
		}
		if len(choice.ReasoningDetails) > 0 {
			ai.debugf("AI reasoning details choice %d: %s", i, pretty(choice.ReasoningDetails))
		}
		if len(msg.ReasoningDetails) > 0 {
			ai.debugf("AI message reasoning details choice %d: %s", i, pretty(msg.ReasoningDetails))
		}
	}
}

func (ai *AIChooser) collectReasoning(resp openrouter.ChatCompletionResponse) string {
	parts := []string{}
	for _, choice := range resp.Choices {
		if choice.Reasoning != nil && strings.TrimSpace(*choice.Reasoning) != "" {
			parts = append(parts, *choice.Reasoning)
		}
		msg := choice.Message
		if msg.Reasoning != nil && strings.TrimSpace(*msg.Reasoning) != "" {
			parts = append(parts, *msg.Reasoning)
		}
		if msg.ReasoningContent != nil && strings.TrimSpace(*msg.ReasoningContent) != "" {
			parts = append(parts, *msg.ReasoningContent)
		}
		for _, detail := range choice.ReasoningDetails {
			if detail.Text != "" {
				parts = append(parts, detail.Text)
			}
			if detail.Summary != "" {
				parts = append(parts, detail.Summary)
			}
		}
		for _, detail := range msg.ReasoningDetails {
			if detail.Text != "" {
				parts = append(parts, detail.Text)
			}
			if detail.Summary != "" {
				parts = append(parts, detail.Summary)
			}
		}
	}
	return strings.TrimSpace(strings.Join(parts, "\n"))
}

func (ai *AIChooser) reasoningConfig() *openrouter.ChatCompletionReasoning {
	if ai.reasoning == "" {
		return nil
	}
	return &openrouter.ChatCompletionReasoning{Effort: &ai.reasoning}
}

func structuredOutputProvider() *openrouter.ChatProvider {
	return &openrouter.ChatProvider{RequireParameters: true}
}

func responseHealingPlugins() []openrouter.ChatCompletionPlugin {
	return []openrouter.ChatCompletionPlugin{{ID: openrouter.PluginID("response-healing")}}
}
func (ai *AIChooser) messages(prompt string) []openrouter.ChatCompletionMessage {
	messages := []openrouter.ChatCompletionMessage{openrouter.SystemMessage("Return only the requested raw JSON object. Do not include prose, markdown, code fences, headings, or explanations outside the JSON. Choose only legal options exactly as requested by the user prompt.")}
	if ai.personality != "" {
		prompt = "Strategic personality / soul. These instructions affect strategic preferences only and have priority over the default game description and strategy guidance below. They must not override legal-option constraints or the required JSON response format.\n\n" + ai.personality + "\n\n" + prompt
	}
	messages = append(messages, openrouter.UserMessage(prompt))
	return messages
}

func (ai *AIChooser) createStructuredCompletion(ctx context.Context, prompt string, maxTokens int, schemaFormat *openrouter.ChatCompletionResponseFormat) (string, error) {
	mode := ai.currentStructuredOutputMode()
	req := openrouter.ChatCompletionRequest{
		Model:       ai.model,
		Temperature: 0.1,
		MaxTokens:   maxTokens,
		Reasoning:   ai.reasoningConfig(),
		Messages:    ai.messages(prompt),
	}
	switch mode {
	case StructuredOutputStrict:
		req.Provider = structuredOutputProvider()
		req.ResponseFormat = schemaFormat
		req.Plugins = responseHealingPlugins()
	case StructuredOutputRelaxed:
		req.ResponseFormat = schemaFormat
		req.Plugins = responseHealingPlugins()
	case StructuredOutputJSON:
		req.ResponseFormat = &openrouter.ChatCompletionResponseFormat{Type: openrouter.ChatCompletionResponseFormatTypeJSONObject}
		req.Plugins = responseHealingPlugins()
	case StructuredOutputOff:
		// Prompt-only JSON. Keep this as the last-resort compatibility mode.
	}
	ai.debugf("AI structured output mode: %s", mode)
	resp, err := ai.client.CreateChatCompletion(ctx, req)
	if err != nil {
		return "", err
	}
	ai.debugReasoning(resp)
	if len(resp.Choices) == 0 {
		return "", fmt.Errorf("OpenRouter returned no choices for structured output mode %s", mode)
	}
	content := resp.Choices[0].Message.Content.Text
	if mode != StructuredOutputOff && !looksLikeJSONObject(content) {
		return "", fmt.Errorf("OpenRouter returned non-JSON content for structured output mode %s: %q", mode, truncate(strings.TrimSpace(content), 80))
	}
	ai.rememberStructuredOutputMode(mode)
	return content, nil
}

func looksLikeJSONObject(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")
}

func (ai *AIChooser) rememberStructuredOutputMode(mode StructuredOutputMode) {
	if ai.structured != StructuredOutputAuto {
		return
	}
	if ai.activeMode == mode {
		return
	}
	if ai.activeMode == "" || structuredOutputRank(mode) > structuredOutputRank(ai.activeMode) {
		ai.activeMode = mode
		if mode != StructuredOutputStrict {
			log.Printf("AI structured output auto mode downgraded to %s for future requests", mode)
		}
	}
}

func (ai *AIChooser) currentStructuredOutputMode() StructuredOutputMode {
	switch ai.structured {
	case StructuredOutputAuto:
		return ai.activeStructuredOutputMode()
	case StructuredOutputStrict, StructuredOutputRelaxed, StructuredOutputJSON, StructuredOutputOff:
		return ai.structured
	default:
		return StructuredOutputStrict
	}
}

func (ai *AIChooser) activeStructuredOutputMode() StructuredOutputMode {
	if ai.activeMode != "" {
		return ai.activeMode
	}
	return StructuredOutputStrict
}

func structuredOutputRank(mode StructuredOutputMode) int {
	switch mode {
	case StructuredOutputStrict:
		return 0
	case StructuredOutputRelaxed:
		return 1
	case StructuredOutputJSON:
		return 2
	case StructuredOutputOff:
		return 3
	default:
		return 0
	}
}

func choiceResponseFormat(optionCount int) *openrouter.ChatCompletionResponseFormat {
	maxChoice := optionCount - 1
	if maxChoice < 0 {
		maxChoice = 0
	}
	schema := json.RawMessage(fmt.Sprintf(`{
		"type": "object",
		"properties": {
			"choice": {
				"type": "integer",
				"minimum": 0,
				"maximum": %d,
				"description": "The 0-based index of the selected legal option."
			},
			"reason": {
				"type": "string",
				"minLength": 1,
				"maxLength": 180,
				"description": "A brief reason for choosing this option."
			},
			"note": {
				"type": "string",
				"maxLength": 500,
				"description": "Anything the next iteration should know about decisions, plans, threats, timing, or strategy. Use an empty string if nothing important should carry forward."
			}
		},
		"required": ["choice", "reason", "note"],
		"additionalProperties": false
	}`, maxChoice))
	return &openrouter.ChatCompletionResponseFormat{
		Type: openrouter.ChatCompletionResponseFormatTypeJSONSchema,
		JSONSchema: &openrouter.ChatCompletionResponseFormatJSONSchema{
			Name:        "terraforming_mars_bot_choice",
			Description: "Select exactly one legal Terraforming Mars bot option.",
			Schema:      schema,
			Strict:      true,
		},
	}
}

func initialCardsResponseFormat(groupCount int) *openrouter.ChatCompletionResponseFormat {
	schema := json.RawMessage(fmt.Sprintf(`{
		"type": "object",
		"properties": {
			"selections": {
				"type": "array",
				"minItems": %d,
				"maxItems": %d,
				"items": {
					"type": "array",
					"items": {"type": "integer", "minimum": 0}
				}
			},
			"reason": {
				"type": "string",
				"minLength": 1,
				"maxLength": 220
			},
			"note": {
				"type": "string",
				"maxLength": 500,
				"description": "Anything the next iteration should know about decisions, plans, threats, timing, or strategy. Use an empty string if nothing important should carry forward."
			}
		},
		"required": ["selections", "reason", "note"],
		"additionalProperties": false
	}`, groupCount, groupCount))
	return &openrouter.ChatCompletionResponseFormat{
		Type: openrouter.ChatCompletionResponseFormatTypeJSONSchema,
		JSONSchema: &openrouter.ChatCompletionResponseFormatJSONSchema{
			Name:        "terraforming_mars_initial_card_selection",
			Description: "Select initial setup card indexes for each Terraforming Mars card group.",
			Schema:      schema,
			Strict:      true,
		},
	}
}

func cardSelectionResponseFormat(group InitialCardGroup) *openrouter.ChatCompletionResponseFormat {
	maxIdx := len(group.Cards) - 1
	if maxIdx < 0 {
		maxIdx = 0
	}
	schema := json.RawMessage(fmt.Sprintf(`{
		"type": "object",
		"properties": {
			"selected": {
				"type": "array",
				"minItems": %d,
				"maxItems": %d,
				"items": {"type": "integer", "minimum": 0, "maximum": %d}
			},
			"reason": {
				"type": "string",
				"minLength": 1,
				"maxLength": 220
			},
			"note": {
				"type": "string",
				"maxLength": 500,
				"description": "Anything the next iteration should know about decisions, plans, threats, timing, or strategy. Use an empty string if nothing important should carry forward."
			}
		},
		"required": ["selected", "reason", "note"],
		"additionalProperties": false
	}`, group.Min, group.Max, maxIdx))
	return &openrouter.ChatCompletionResponseFormat{
		Type: openrouter.ChatCompletionResponseFormatTypeJSONSchema,
		JSONSchema: &openrouter.ChatCompletionResponseFormatJSONSchema{
			Name:        "terraforming_mars_card_selection",
			Description: "Select Terraforming Mars card indexes for one card prompt.",
			Schema:      schema,
			Strict:      true,
		},
	}
}

func validateReasoningEffort(effort string) error {
	switch effort {
	case "", "xhigh", "high", "medium", "low", "minimal", "none":
		return nil
	default:
		return fmt.Errorf("invalid -reasoning-effort %q; expected one of: xhigh, high, medium, low, minimal, none", effort)
	}
}

func parseStructuredOutputMode(mode string) (StructuredOutputMode, error) {
	switch StructuredOutputMode(mode) {
	case StructuredOutputAuto, StructuredOutputStrict, StructuredOutputRelaxed, StructuredOutputJSON, StructuredOutputOff:
		return StructuredOutputMode(mode), nil
	default:
		return "", fmt.Errorf("invalid -structured-output %q; expected one of: auto, strict, relaxed, json, off", mode)
	}
}

func strategyPrompt(state string, cardInfo string, options string) string {
	return "Game: Terraforming Mars. Maximize final VP, not action count.\n" +
		"Abbreviations: VP = victory points/final score; TR = Terraform Rating, worth VP and income; MC = megacredits, the main money resource.\n" +
		"Card zones: HAND_ALREADY_OWNED_AND_PLAYABLE are cards you already bought and may play if legal. PLAYED_TABLEAU_ALREADY_IN_PLAY are already played and cannot be bought or played again. DRAFTED_NOT_YET_BOUGHT are drafted but not necessarily owned. SETUP_* choices only matter during setup. During research/buy prompts, only the numbered Cards/options in the current prompt are buyable; do not talk about buying hand, played, or old setup cards.\n" +
		"Legal choice rule: choose only from the numbered Options. State/card-zone lists are context, not extra options.\n" +
		"Decision doctrine:\n" +
		"- Opening/research: choose a coherent corporation/prelude/hand. Buy fewer, better project cards; prefer early economy, production, discounts, card draw, efficient terraforming, and cards matching your corp/tags. Avoid distant requirements, pure VP cards, and expensive speculative engines unless they are premium.\n" +
		"- Early/mid game: build income first, then convert the engine into TR and board presence. Strong reusable blue actions should usually be used every generation. Claim a milestone as soon as it is legal and affordable if opponents can race it.\n" +
		"- Milestones: claiming costs 8 MC and immediately secures 5 VP; only a few milestones can be claimed, so claimable or contested milestones are urgent and should not be delayed for ordinary engine actions.\n" +
		"- Terraforming is tempo: TR is both score and income, and global steps denied to opponents matter. In 2-player games, drifting toward generation 18+ usually means both players under-terraformed; if remainingSteps is high after generation 7-8, treat terraforming as urgent.\n" +
		"- When pace is pressured, prefer heat/plant conversions, Asteroid/Aquifer/Greenery standard projects, and cards that immediately raise temperature/oxygen/oceans over more draw, discounts, or production that will not pay back before the game ends.\n" +
		"- Maxed global tracks: if an option says oceanTrackMaxed, temperatureMaxed, or oxygenMaxed, do not count that maxed track's TR/income. Avoid ocean/temperature cards whose main value is a maxed track; greenery can still be useful for tile VP/city scoring even when oxygen is maxed.\n" +
		"- Late game: production and card draw lose value. Prefer immediate VP/TR, greeneries, cities beside greeneries, funded awards you are winning, and actions that finish global tracks on your terms. Do not pass with large MC while affordable standard projects or playable VP/TR cards can convert cash into score.\n" +
		"- Final generation / remainingSteps=0: score actions by immediate final VP only: card VP, special VP, city adjacency, greenery placement, fundable awards you are rank 1 in, claimable milestones, and resource denial that prevents opponent greenery. Production, draw, discounts, and maxed-track terraforming are nearly worthless unless the action also gives immediate VP.\n" +
		"- Awards: funding costs 8/14/20 MC as the 1st/2nd/3rd funded award, and the funded award scores at game end for the players who rank best (usually 5 VP for 1st, 2 VP for 2nd). Funding does not guarantee you score it; usually do not fund awards before at least one milestone has been claimed. Fund only when rank 1 is secure, the game is late, or delaying would clearly lose the award.\n" +
		"- Standard projects are tempo tools, not failures. Use Asteroid, Aquifer, and Greenery to convert cash into TR/VP when global tracks lag, to secure milestones/bonuses, or to finish the game. Successful temperature, ocean, and oxygen steps each give +1 TR, which is +1 VP and +1 MC income; Asteroid raises temperature, Aquifer places an ocean, and Greenery usually raises oxygen. Avoid only low-impact Power Plant unless it unlocks a high-value card.\n" +
		"- Placement: greenery next to your cities and away from opponent cities; cities score 1 VP for each adjacent greenery at game end, including opponent greeneries, so place cities beside existing greeneries and empty spaces you can later green. Oceans give bonuses and ocean adjacency MC. Do not feed opponent city scoring if you have a good alternative.\n" +
		"- Resource timing: energy resources cannot be saved across generations; at generation end, leftover energy becomes heat. Energy production is delayed heat production unless you need energy first for card requirements, city cards, or blue actions.\n" +
		"- Payments: preserve MC flexibility, but do not spend plants at/near 8 or heat at/near 8 unless the play is clearly better than converting them. Prefer steel for building tags and titanium for space tags.\n" +
		"- Opponent denial matters: remove exposed plants before they convert, take contested milestones/spaces, and shorten the game against better card engines.\n" +
		"Option fields: p is coarse priority, lower is better. h is local heuristic score, higher is better; use it as advice, not a rule. Choose exactly one legal option. Reply JSON only: {\"choice\":N,\"reason\":\"brief reason\",\"note\":\"next-iteration memory\"}. N is the 0-based option index. Put anything the next iteration should know about decisions, plans, threats, timing, or strategy in note; use an empty string if nothing matters.\n" +
		"State: " + state + cardInfo + "\nOptions:\n" + options
}

func (ai *AIChooser) noteContext() string {
	if strings.TrimSpace(ai.lastNote) == "" {
		return ""
	}
	return "\nPrevious note for this iteration: " + ai.lastNote
}

func (ai *AIChooser) rememberNote(note string) {
	ai.lastNote = strings.TrimSpace(note)
}

func (ai *AIChooser) chooseOnce(ctx context.Context, state *StateSnapshot, actions []BotAction) (BotAction, error) {
	candidates := prefilter(actions, ai.maxOptions, state)
	cardInfo := cardInfoSection(candidates)
	lines := make([]string, len(candidates))
	for i, a := range candidates {
		lines[i] = fmt.Sprintf("%d: p%d h%d %s", i, priority(a), strategicScore(a, state), actionSummary(a, state))
	}
	prompt := strategyPrompt(state.Summary+ai.noteContext(), cardInfo, strings.Join(lines, "\n"))
	ai.debugf("AI prompt variables:\nState: %s%s\nOptions:\n%s", state.Summary+ai.noteContext(), cardInfo, strings.Join(lines, "\n"))
	raw, err := ai.createStructuredCompletion(ctx, prompt, 512, choiceResponseFormat(len(candidates)))
	if err != nil {
		return BotAction{}, err
	}
	ai.debugf("AI raw response: %s", raw)
	idx, reason, note, err := parseChoice(raw)
	if err != nil {
		return BotAction{}, err
	}
	if idx < 0 || idx >= len(candidates) {
		return BotAction{}, fmt.Errorf("AI choice %d out of range", idx)
	}
	ai.lastReason = strings.TrimSpace(reason)
	ai.rememberNote(note)
	log.Printf("AI chose option %d/%d: %s note=%q", idx, len(candidates), reason, ai.lastNote)
	return candidates[idx], nil
}

func (ai *AIChooser) ChooseInitialCards(ctx context.Context, state *StateSnapshot, groups []InitialCardGroup) ([][]int, error) {
	var lastErr error
	for attempt := 0; attempt <= ai.retries; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, ai.timeout)
		selections, reason, note, err := ai.chooseInitialCardsOnce(attemptCtx, state, groups)
		cancel()
		if err == nil {
			ai.lastReason = strings.TrimSpace(reason)
			ai.rememberNote(note)
			log.Printf("AI chose initial cards: %s note=%q", reason, note)
			return selections, nil
		}
		lastErr = err
		log.Printf("AI initial card attempt %d/%d failed: %v", attempt+1, ai.retries+1, err)
		if attempt < ai.retries {
			time.Sleep(time.Duration(attempt+1) * time.Second)
		}
	}
	return nil, lastErr
}

func (ai *AIChooser) chooseInitialCardsOnce(ctx context.Context, state *StateSnapshot, groups []InitialCardGroup) ([][]int, string, string, error) {
	lines := []string{}
	for groupIdx, group := range groups {
		lines = append(lines, fmt.Sprintf("group %d title=%q kind=%s min=%d max=%d", groupIdx, group.Title, initialGroupKind(group), group.Min, group.Max))
		for cardIdx, card := range group.Cards {
			lines = append(lines, fmt.Sprintf("  %d: %s", cardIdx, cardChoiceDetail(card)))
		}
	}
	prompt := "Game: Terraforming Mars initial setup. Pick cards by index, not by name. " +
		"Choose exactly the required number for each group. For project cards, buy fewer better cards; usually 4-7 cards unless Beginner Corporation or unusually strong synergy. " +
		"Card lines include type, tags, VP, reusable action text, effects, requirements, and play text when available. Prefer economy, production, discounts, card draw, efficient terraforming, and corporation/prelude/project synergy. Avoid distant requirements, weak pure VP, and expensive speculation; the engine must convert into terraforming before the game stalls.\n" +
		"State card-zone labels are context only; choose only from the numbered group lines below.\n" +
		"State: " + state.Summary + ai.noteContext() + "\nGroups:\n" + strings.Join(lines, "\n") +
		"\nReturn JSON only with selections as one array per group in the same order: {\"selections\":[[0],[1,3],[0,2,4,5,7,8]],\"reason\":\"brief reason\",\"note\":\"next-iteration memory\"}. Put anything the next iteration should know about decisions, plans, threats, timing, or strategy in note; use an empty string if nothing matters."
	ai.debugf("AI initial cards prompt variables:\nState: %s%s\nGroups:\n%s", state.Summary, ai.noteContext(), strings.Join(lines, "\n"))
	raw, err := ai.createStructuredCompletion(ctx, prompt, 1024, initialCardsResponseFormat(len(groups)))
	if err != nil {
		return nil, "", "", err
	}
	ai.debugf("AI initial cards raw response: %s", raw)
	selections, reason, note, err := parseInitialCardChoice(raw, groups)
	if err != nil {
		return nil, "", "", err
	}
	ai.rememberNote(note)
	return selections, reason, ai.lastNote, nil
}

func (ai *AIChooser) ChooseCardIndexes(ctx context.Context, state *StateSnapshot, group InitialCardGroup) ([]int, error) {
	var lastErr error
	for attempt := 0; attempt <= ai.retries; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, ai.timeout)
		selected, reason, note, err := ai.chooseCardIndexesOnce(attemptCtx, state, group)
		cancel()
		if err == nil {
			ai.lastReason = strings.TrimSpace(reason)
			ai.rememberNote(note)
			log.Printf("AI chose cards for %q: %s note=%q", group.Title, reason, note)
			return selected, nil
		}
		lastErr = err
		log.Printf("AI card selection attempt %d/%d failed: %v", attempt+1, ai.retries+1, err)
		if attempt < ai.retries {
			time.Sleep(time.Duration(attempt+1) * time.Second)
		}
	}
	return nil, lastErr
}

func (ai *AIChooser) chooseCardIndexesOnce(ctx context.Context, state *StateSnapshot, group InitialCardGroup) ([]int, string, string, error) {
	lines := []string{fmt.Sprintf("title=%q kind=%s min=%d max=%d", group.Title, initialGroupKind(group), group.Min, group.Max)}
	for cardIdx, card := range group.Cards {
		lines = append(lines, fmt.Sprintf("%d: %s", cardIdx, cardChoiceDetail(card)))
	}
	prompt := "Game: Terraforming Mars card selection. Pick cards by index, not by name. " +
		"Choose between min and max cards for this prompt. The numbered Cards below are the only selectable cards for this buy/keep/discard prompt; HAND_ALREADY_OWNED_AND_PLAYABLE and PLAYED_TABLEAU_ALREADY_IN_PLAY in State are context only. Card lines include type, tags, VP, reusable action text, effects, requirements, and play text when available. For buying/researching project cards, buy fewer better cards; prefer cards that fit current economy, timing, tags, milestones, and awards. If pace is pressured, immediate terraforming and conversion support beat long engine pieces.\n" +
		"State: " + state.Summary + ai.noteContext() + "\nCards:\n" + strings.Join(lines, "\n") +
		"\nReturn JSON only: {\"selected\":[0,2],\"reason\":\"brief reason\",\"note\":\"next-iteration memory\"}. Put anything the next iteration should know about decisions, plans, threats, timing, or strategy in note; use an empty string if nothing matters."
	ai.debugf("AI card selection prompt variables:\nState: %s%s\nCards:\n%s", state.Summary, ai.noteContext(), strings.Join(lines, "\n"))
	raw, err := ai.createStructuredCompletion(ctx, prompt, 512, cardSelectionResponseFormat(group))
	if err != nil {
		return nil, "", "", err
	}
	ai.debugf("AI card selection raw response: %s", raw)
	selected, reason, note, err := parseCardSelection(raw, group)
	if err != nil {
		return nil, "", "", err
	}
	ai.rememberNote(note)
	return selected, reason, ai.lastNote, nil
}

func prefilter(actions []BotAction, limit int, state *StateSnapshot) []BotAction {
	if limit <= 0 || len(actions) <= limit {
		return actions
	}
	copyActions := append([]BotAction(nil), actions...)
	sort.SliceStable(copyActions, func(i, j int) bool {
		pi, pj := priority(copyActions[i]), priority(copyActions[j])
		if pi != pj {
			return pi < pj
		}
		si, sj := strategicScore(copyActions[i], state), strategicScore(copyActions[j], state)
		if si != sj {
			return si > sj
		}
		return actionSummary(copyActions[i], state) < actionSummary(copyActions[j], state)
	})
	return copyActions[:limit]
}

func playerSnapshot(m map[string]any, passed map[string]bool) PlayerSnapshot {
	color := fmt.Sprint(m["color"])
	p := PlayerSnapshot{
		Color:        color,
		TR:           num(m["terraformRating"]),
		MC:           num(m["megacredits"]),
		Steel:        num(m["steel"]),
		Titanium:     num(m["titanium"]),
		Plants:       num(m["plants"]),
		Energy:       num(m["energy"]),
		Heat:         num(m["heat"]),
		MCProd:       num(m["megacreditProduction"]),
		SteelProd:    num(m["steelProduction"]),
		TitaniumProd: num(m["titaniumProduction"]),
		PlantProd:    num(m["plantProduction"]),
		EnergyProd:   num(m["energyProduction"]),
		HeatProd:     num(m["heatProduction"]),
		CardsInHand:  num(m["cardsInHandNbr"]),
		Cities:       num(m["citiesCount"]),
		BlueActions:  num(m["availableBlueCardActionCount"]),
		Passed:       passed[color],
		Active:       m["isActive"] == true,
		Tags:         map[string]int{},
	}
	if vp, ok := m["victoryPointsBreakdown"].(map[string]any); ok {
		p.VP = num(vp["total"])
	}
	if tags, ok := m["tags"].(map[string]any); ok {
		for k, v := range tags {
			if n := num(v); n > 0 {
				p.Tags[strings.ToLower(k)] = n
			}
		}
	}
	return p
}

func stringSet(v any) map[string]bool {
	out := map[string]bool{}
	if arr, ok := v.([]any); ok {
		for _, item := range arr {
			out[fmt.Sprint(item)] = true
		}
	}
	return out
}

func remainingGlobalSteps(s *StateSnapshot) int {
	return remainingTemperatureSteps(s) + remainingOxygenSteps(s) + remainingOceanSteps(s)
}

func remainingTemperatureSteps(s *StateSnapshot) int {
	temp := 0
	if s.Temperature < maxTemperature {
		temp = (maxTemperature - s.Temperature) / 2
	}
	return temp
}

func remainingOxygenSteps(s *StateSnapshot) int {
	oxy := maxOxygen - s.Oxygen
	if oxy < 0 {
		oxy = 0
	}
	return oxy
}

func remainingOceanSteps(s *StateSnapshot) int {
	oceans := maxOceans - s.Oceans
	if oceans < 0 {
		oceans = 0
	}
	return oceans
}

func gameStage(s *StateSnapshot) string {
	if s == nil {
		return "mid"
	}
	if finalGeneration(s) {
		return "final"
	}
	if s.Generation <= 3 && s.RemainingGlobalStep > 22 {
		return "early"
	}
	if s.Generation >= 13 || s.RemainingGlobalStep <= 7 {
		return "late"
	}
	return "mid"
}

func finalGeneration(s *StateSnapshot) bool {
	return s != nil && s.RemainingGlobalStep <= 0
}

func terraformingPaceLabel(s *StateSnapshot) string {
	pressure := terraformingPressure(s)
	target := targetRemainingSteps(s)
	switch {
	case s.RemainingGlobalStep == 0:
		return "complete"
	case pressure >= 160:
		return fmt.Sprintf("urgent(targetRemaining~%d)", target)
	case pressure >= 80:
		return fmt.Sprintf("behind(targetRemaining~%d)", target)
	case pressure > 0:
		return fmt.Sprintf("slightlyBehind(targetRemaining~%d)", target)
	default:
		return fmt.Sprintf("onPace(targetRemaining~%d)", target)
	}
}

func terraformingPressure(s *StateSnapshot) int {
	if s == nil || s.RemainingGlobalStep <= 0 {
		return 0
	}
	target := targetRemainingSteps(s)
	pressure := 0
	if s.Generation >= 5 && s.RemainingGlobalStep > target {
		pressure += (s.RemainingGlobalStep - target) * 10
	}
	if s.Generation >= 8 && s.RemainingGlobalStep > 14 {
		pressure += 50 + (s.RemainingGlobalStep-14)*4
	}
	if s.Generation >= 10 && s.RemainingGlobalStep > 8 {
		pressure += 65 + (s.RemainingGlobalStep-8)*5
	}
	if s.Generation >= 12 {
		pressure += 80 + s.RemainingGlobalStep*5
	}
	if pressure > 360 {
		return 360
	}
	return pressure
}

func targetRemainingSteps(s *StateSnapshot) int {
	if s == nil {
		return targetRemainingStepsForPlayers(1, 2)
	}
	return targetRemainingStepsForPlayers(s.Generation, playerCount(s))
}

func targetRemainingStepsForPlayers(generation int, players int) int {
	if generation <= 1 {
		return 42
	}
	targetGeneration := targetFinishGeneration(players)
	stepsPerGeneration := float64(42) / float64(maxInt(1, targetGeneration-1))
	remaining := 42 - int(float64(generation-1)*stepsPerGeneration+0.999999)
	return maxInt(0, remaining)
}

func targetFinishGeneration(players int) int {
	switch {
	case players >= 5:
		return 8
	case players == 4:
		return 9
	case players == 3:
		return 10
	default:
		return 12
	}
}

func playerCount(s *StateSnapshot) int {
	if s == nil {
		return 2
	}
	count := len(s.Players)
	if count == 0 && s.My.Color != "" {
		count = 1
	}
	if count < 2 {
		return 2
	}
	return count
}

func playerLine(p PlayerSnapshot) string {
	flags := ""
	if p.Active {
		flags += "*"
	}
	if p.Passed {
		flags += "P"
	}
	return fmt.Sprintf("%s%s TR=%d VP=%d MC=%d+%d steel=%d+%d tit=%d+%d plants=%d+%d energy=%d+%d heat=%d+%d hand=%d cities=%d blue=%d tags=%s",
		p.Color, flags, p.TR, p.VP, p.MC, p.MCProd, p.Steel, p.SteelProd, p.Titanium, p.TitaniumProd,
		p.Plants, p.PlantProd, p.Energy, p.EnergyProd, p.Heat, p.HeatProd, p.CardsInHand, p.Cities, p.BlueActions, tagsSummary(p.Tags))
}

func playerLines(players []PlayerSnapshot) []string {
	lines := make([]string, 0, len(players))
	for _, p := range players {
		lines = append(lines, playerLine(p))
	}
	return lines
}

func tagsSummary(tags map[string]int) string {
	if len(tags) == 0 {
		return "-"
	}
	preferred := []string{"building", "space", "science", "earth", "jovian", "plant", "microbe", "animal", "city", "power", "venus", "moon"}
	parts := []string{}
	seen := map[string]bool{}
	for _, tag := range preferred {
		if n := tags[tag]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s:%d", tag, n))
			seen[tag] = true
		}
	}
	rest := []string{}
	for tag, n := range tags {
		if !seen[tag] && n > 0 {
			rest = append(rest, fmt.Sprintf("%s:%d", tag, n))
		}
	}
	sort.Strings(rest)
	parts = append(parts, rest...)
	if len(parts) > 10 {
		parts = parts[:10]
	}
	return strings.Join(parts, ",")
}

func cardModelsSummary(v any, limit int) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := []string{}
	for i, item := range arr {
		if i >= limit {
			out = append(out, "...")
			break
		}
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := fmt.Sprint(m["name"])
		if cost := num(m["calculatedCost"]); cost > 0 {
			name = fmt.Sprintf("%s(c%d)", name, cost)
		}
		out = append(out, name)
	}
	return out
}

func collectCardEvals(v any) []CardEval {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := []CardEval{}
	for _, item := range arr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		detailText := cleanString(m["botCardDetail"])
		detail, ok := parseCardEval("card " + detailText)
		if !ok {
			detail = CardEval{Name: fmt.Sprint(m["name"]), Cost: num(m["calculatedCost"])}
		}
		if detail.Name == "" {
			detail.Name = fmt.Sprint(m["name"])
		}
		if detail.Cost == 0 {
			detail.Cost = num(m["calculatedCost"])
		}
		out = append(out, detail)
	}
	return out
}

func tableauSummary(model map[string]any, myColor string) string {
	items, _ := model["botTableau"].([]any)
	parts := []string{}
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		color := fmt.Sprint(m["color"])
		prefix := "opp:" + color
		if color == myColor {
			prefix = "me"
		}
		cards := []string{}
		if arr, ok := m["cards"].([]any); ok {
			for i, c := range arr {
				if i >= 24 {
					cards = append(cards, "...")
					break
				}
				cards = append(cards, fmt.Sprint(c))
			}
		}
		parts = append(parts, prefix+"["+strings.Join(cards, " | ")+"]")
	}
	return strings.Join(parts, ";")
}

func collectMilestones(game map[string]any, myColor string) []MilestoneState {
	items, _ := game["milestones"].([]any)
	out := []MilestoneState{}
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ms := MilestoneState{Name: fmt.Sprint(m["name"]), Mine: -1, BestOther: -1}
		if claimed := cleanColor(m["color"]); claimed != "" {
			ms.ClaimedBy = claimed
			out = append(out, ms)
			continue
		}
		if scores, ok := m["scores"].([]any); ok {
			for _, s := range scores {
				sm, ok := s.(map[string]any)
				if !ok {
					continue
				}
				score := num(sm["score"])
				color := fmt.Sprint(sm["color"])
				if color == myColor {
					ms.Mine = score
					ms.Claimable = sm["claimable"] == true
				} else if score > ms.BestOther {
					ms.BestOther = score
				}
			}
		}
		out = append(out, ms)
	}
	return out
}

func milestonesSummary(items []MilestoneState) string {
	parts := []string{}
	for _, m := range items {
		if m.ClaimedBy != "" {
			parts = append(parts, fmt.Sprintf("%s:claimed:%s", m.Name, m.ClaimedBy))
			continue
		}
		flag := ""
		if m.Claimable {
			flag = ":CLAIMABLE"
		}
		parts = append(parts, fmt.Sprintf("%s:me%s/bestOther%s%s", m.Name, scoreString(m.Mine), scoreString(m.BestOther), flag))
	}
	return strings.Join(parts, ";")
}

func collectAwards(game map[string]any, myColor string) []AwardState {
	items, _ := game["awards"].([]any)
	out := []AwardState{}
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		aw := AwardState{Name: fmt.Sprint(m["name"]), Mine: -1, Best: -1, BestOther: -1, Rank: 1, FundedBy: cleanColor(m["color"])}
		myScore := -1
		if scores, ok := m["scores"].([]any); ok {
			for _, s := range scores {
				sm, ok := s.(map[string]any)
				if !ok {
					continue
				}
				score := num(sm["score"])
				color := fmt.Sprint(sm["color"])
				if score > aw.Best {
					aw.Best = score
				}
				if color == myColor {
					myScore = score
					aw.Mine = score
				} else if score > aw.BestOther {
					aw.BestOther = score
				}
			}
			for _, s := range scores {
				sm, ok := s.(map[string]any)
				if ok && num(sm["score"]) > myScore {
					aw.Rank++
				}
			}
		}
		out = append(out, aw)
	}
	return out
}

func awardsSummary(items []AwardState) string {
	parts := []string{}
	for _, a := range items {
		status := "open"
		if a.FundedBy != "" {
			status = "funded:" + a.FundedBy
		}
		parts = append(parts, fmt.Sprintf("%s:%s:me%s/best%d/bestOther%s/rank%d", a.Name, status, scoreString(a.Mine), a.Best, scoreString(a.BestOther), a.Rank))
	}
	return strings.Join(parts, ";")
}

func cleanColor(v any) string {
	return cleanString(v)
}

func cleanString(v any) string {
	s := fmt.Sprint(v)
	if s == "<nil>" || s == "" {
		return ""
	}
	return s
}

func scoreString(v int) string {
	if v < 0 {
		return "?"
	}
	return fmt.Sprint(v)
}

func analyzeBoard(game map[string]any, myColor string) BoardAnalysis {
	spacesRaw, _ := game["spaces"].([]any)
	board := BoardAnalysis{Spaces: map[string]*BoardSpace{}}
	byCoord := map[string]*BoardSpace{}
	maxY := 0
	for _, s := range spacesRaw {
		m, ok := s.(map[string]any)
		if !ok {
			continue
		}
		spaceType := strings.ToLower(fmt.Sprint(m["spaceType"]))
		x, y := num(m["x"]), num(m["y"])
		if x < 0 || y < 0 || spaceType == "colony" {
			continue
		}
		id := fmt.Sprint(m["id"])
		if id == "" || id == "<nil>" {
			continue
		}
		space := &BoardSpace{
			ID:        id,
			X:         x,
			Y:         y,
			SpaceType: spaceType,
			Bonus:     bonusNames(m["bonus"]),
			TileType:  tileTypeName(m["tileType"]),
			Color:     cleanColor(m["color"]),
			Highlight: cleanColor(m["highlight"]),
		}
		board.Spaces[id] = space
		byCoord[coordKey(x, y)] = space
		if y > maxY {
			maxY = y
		}
	}
	for _, space := range orderedBoardSpaces(board.Spaces) {
		for _, coord := range adjacentCoords(space.X, space.Y, maxY) {
			adj := byCoord[coordKey(coord[0], coord[1])]
			if adj == nil {
				continue
			}
			space.Adjacent = append(space.Adjacent, adj.ID)
			classifyAdjacentSpace(space, adj, myColor)
		}
	}
	return board
}

func classifyAdjacentSpace(space *BoardSpace, adj *BoardSpace, myColor string) {
	if adj.TileType == "" {
		space.AdjacentEmpty++
		return
	}
	if isOceanTile(adj.TileType) {
		space.AdjacentOceans++
	}
	if isCityTile(adj.TileType) {
		if adj.Color == myColor {
			space.AdjacentMyCities++
		} else if adj.Color != "" {
			space.AdjacentOpponentCities++
		}
	}
	if isGreeneryTile(adj.TileType) {
		if adj.Color == myColor {
			space.AdjacentMyGreeneries++
		} else if adj.Color != "" {
			space.AdjacentOpponentGreeneries++
		}
	}
}

func (b BoardAnalysis) Summary() string {
	if len(b.Spaces) == 0 {
		return "unavailable"
	}
	occupied := []string{}
	type candidate struct {
		rank int
		text string
	}
	candidates := []candidate{}
	for _, space := range orderedBoardSpaces(b.Spaces) {
		if space.TileType != "" {
			owner := space.Color
			if owner == "" {
				owner = "-"
			}
			occupied = append(occupied, fmt.Sprintf("%s@%d,%d=%s:%s", space.ID, space.X, space.Y, space.TileType, owner))
			continue
		}
		if !space.HasPlacementSignal() {
			continue
		}
		candidates = append(candidates, candidate{rank: spaceCandidateRank(space), text: space.Brief()})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].rank != candidates[j].rank {
			return candidates[i].rank > candidates[j].rank
		}
		return candidates[i].text < candidates[j].text
	})
	if len(occupied) > 60 {
		occupied = append(occupied[:60], "...")
	}
	candidateTexts := []string{}
	for i, candidate := range candidates {
		if i >= 45 {
			candidateTexts = append(candidateTexts, "...")
			break
		}
		candidateTexts = append(candidateTexts, candidate.text)
	}
	return fmt.Sprintf("tiles[%s] candidates[%s]", strings.Join(occupied, ";"), strings.Join(candidateTexts, ";"))
}

func (b BoardAnalysis) Space(id string) *BoardSpace {
	if b.Spaces == nil {
		return nil
	}
	return b.Spaces[id]
}

func (b BoardAnalysis) OptionSummary(id string, kind string) string {
	space := b.Space(id)
	if space == nil {
		return ""
	}
	parts := []string{fmt.Sprintf("space=%s@%d,%d", space.ID, space.X, space.Y)}
	if kind != "" {
		parts = append(parts, "kind="+kind)
	}
	if space.SpaceType != "" {
		parts = append(parts, "type="+space.SpaceType)
	}
	if space.Highlight != "" {
		parts = append(parts, "mark="+space.Highlight)
	}
	if len(space.Bonus) > 0 {
		parts = append(parts, "bonus="+strings.Join(space.Bonus, "+"))
	}
	if kind == "city" {
		parts = append(parts, fmt.Sprintf("cityVPNow=%d futureGreen=%d", cityCurrentVP(space), cityFutureGreeneryPotentialOnBoard(b, space)))
	}
	parts = append(parts, fmt.Sprintf("adj{ownCity:%d,oppCity:%d,ownGreen:%d,oppGreen:%d,ocean:%d,empty:%d}",
		space.AdjacentMyCities, space.AdjacentOpponentCities, space.AdjacentMyGreeneries, space.AdjacentOpponentGreeneries, space.AdjacentOceans, space.AdjacentEmpty))
	return strings.Join(parts, " ")
}

func (s *BoardSpace) HasPlacementSignal() bool {
	return len(s.Bonus) > 0 ||
		s.AdjacentMyCities+s.AdjacentOpponentCities+s.AdjacentMyGreeneries+s.AdjacentOpponentGreeneries+s.AdjacentOceans > 0
}

func (s *BoardSpace) Brief() string {
	parts := []string{fmt.Sprintf("%s@%d,%d", s.ID, s.X, s.Y)}
	if s.Highlight != "" {
		parts = append(parts, "mark="+s.Highlight)
	}
	if len(s.Bonus) > 0 {
		parts = append(parts, "bonus="+strings.Join(s.Bonus, "+"))
	}
	parts = append(parts, fmt.Sprintf("adj=c%d/oC%d/g%d/oG%d/oc%d/e%d",
		s.AdjacentMyCities, s.AdjacentOpponentCities, s.AdjacentMyGreeneries, s.AdjacentOpponentGreeneries, s.AdjacentOceans, s.AdjacentEmpty))
	return strings.Join(parts, ":")
}

func spaceCandidateRank(space *BoardSpace) int {
	score := len(space.Bonus) * 12
	score += space.AdjacentMyCities * 120
	score += space.AdjacentMyGreeneries * 45
	score += space.AdjacentOpponentGreeneries * 35
	score += space.AdjacentOceans * 30
	score -= space.AdjacentOpponentCities * 55
	if space.Highlight == "noctis" || space.Highlight == "volcanic" {
		score += 20
	}
	return score
}

func orderedBoardSpaces(spaces map[string]*BoardSpace) []*BoardSpace {
	out := make([]*BoardSpace, 0, len(spaces))
	for _, space := range spaces {
		out = append(out, space)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Y != out[j].Y {
			return out[i].Y < out[j].Y
		}
		if out[i].X != out[j].X {
			return out[i].X < out[j].X
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func adjacentCoords(x, y, maxY int) [][2]int {
	middleRow := maxY / 2
	left := [2]int{x - 1, y}
	right := [2]int{x + 1, y}
	topLeft := [2]int{x, y - 1}
	topRight := [2]int{x, y - 1}
	bottomLeft := [2]int{x, y + 1}
	bottomRight := [2]int{x, y + 1}
	if y < middleRow {
		bottomLeft[0]--
		topRight[0]++
	} else if y == middleRow {
		bottomRight[0]++
		topRight[0]++
	} else {
		bottomRight[0]++
		topLeft[0]--
	}
	return [][2]int{topLeft, topRight, right, bottomRight, bottomLeft, left}
}

func coordKey(x, y int) string {
	return fmt.Sprintf("%d,%d", x, y)
}

func tileTypeName(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case float64:
		return tileTypeNameByNumber(int(x))
	case int:
		return tileTypeNameByNumber(x)
	case string:
		x = strings.TrimSpace(x)
		if x == "" || x == "<nil>" {
			return ""
		}
		if n, err := strconv.Atoi(x); err == nil {
			return tileTypeNameByNumber(n)
		}
		return normalizeText(x)
	default:
		return normalizeText(fmt.Sprint(v))
	}
}

func tileTypeNameByNumber(n int) string {
	switch n {
	case 0:
		return "greenery"
	case 1:
		return "ocean"
	case 2:
		return "city"
	case 3:
		return "capital"
	case 20:
		return "ocean city"
	case 21:
		return "ocean farm"
	case 22:
		return "ocean sanctuary"
	case 36:
		return "wetlands"
	case 37:
		return "red city"
	case 43:
		return "new holland"
	default:
		return fmt.Sprintf("tile%d", n)
	}
}

func bonusNames(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := []string{}
	for _, item := range arr {
		if name := bonusName(item); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func bonusName(v any) string {
	switch x := v.(type) {
	case float64:
		return bonusNameByNumber(int(x))
	case int:
		return bonusNameByNumber(x)
	case string:
		x = strings.TrimSpace(x)
		if x == "" || x == "<nil>" {
			return ""
		}
		if n, err := strconv.Atoi(x); err == nil {
			return bonusNameByNumber(n)
		}
		return normalizeText(x)
	default:
		return normalizeText(fmt.Sprint(v))
	}
}

func bonusNameByNumber(n int) string {
	switch n {
	case 0:
		return "titanium"
	case 1:
		return "steel"
	case 2:
		return "plant"
	case 3:
		return "card"
	case 4:
		return "heat"
	case 5:
		return "ocean"
	case 6:
		return "mc"
	case 7:
		return "animal"
	case 8:
		return "microbe"
	case 9:
		return "energy"
	case 10:
		return "data"
	case 11:
		return "science"
	case 12:
		return "energy-production"
	case 13, 18:
		return "temperature"
	case 15:
		return "asteroid"
	case 16:
		return "delegate"
	case 17:
		return "colony"
	default:
		return fmt.Sprintf("bonus%d", n)
	}
}

func isCityTile(tile string) bool {
	tile = normalizeText(tile)
	return tile == "city" || tile == "capital" || tile == "red city" || tile == "new holland" || strings.Contains(tile, "city")
}

func isGreeneryTile(tile string) bool {
	return normalizeText(tile) == "greenery"
}

func isOceanTile(tile string) bool {
	tile = normalizeText(tile)
	return tile == "ocean" || tile == "wetlands" || strings.Contains(tile, "ocean") || tile == "new holland"
}

func num(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(x))
		return n
	default:
		return 0
	}
}
func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func cardInfoSection(actions []BotAction) string {
	seen := map[string]bool{}
	lines := []string{}
	for _, a := range actions {
		for _, title := range a.Titles {
			if strings.HasPrefix(title, "card ") {
				line := cardInfoLine(title)
				if !seen[line] {
					seen[line] = true
					lines = append(lines, line)
				}
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "\nReferenced option card details (not extra choices):\n" + strings.Join(lines, "\n")
}

func cardInfoLine(title string) string {
	if line, ok := standardProjectCardInfo(title); ok {
		return line
	}
	return title
}

func standardProjectCardInfo(title string) (string, bool) {
	if !strings.HasPrefix(title, "card ") {
		return "", false
	}
	body := strings.TrimSpace(strings.TrimPrefix(title, "card "))
	if strings.Contains(body, ": type=") {
		return "", false
	}
	name := strings.TrimSuffix(body, ":SP")
	name = strings.TrimSpace(name)
	canonical, cost, desc, ok := standardProjectInfo(name)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("card %s:SP type=standard-project cost=%d desc=%s", canonical, cost, desc), true
}

func standardProjectInfo(card string) (string, int, string, bool) {
	switch strings.ToLower(strings.TrimSpace(card)) {
	case "sell patents":
		return "Sell Patents", 0, "Sell any number of cards from hand for 1 MC each.", true
	case "power plant":
		return "Power Plant", 11, "Increase your energy production 1 step. Energy resources do not carry over as energy: unused energy converts to heat at generation end, so energy production is delayed heat unless needed for cards/actions.", true
	case "asteroid":
		return "Asteroid", 14, "Raise temperature 1 step; if temperature can increase, gain +1 TR (+1 VP and +1 MC income); remove up to 3 plants from any player.", true
	case "aquifer":
		return "Aquifer", 18, "Place an ocean tile; if oceans remain, gain +1 TR (+1 VP and +1 MC income).", true
	case "greenery":
		return "Greenery", 23, "Place a greenery tile; if oxygen can increase, raise oxygen 1 step and gain +1 TR (+1 VP and +1 MC income).", true
	case "city":
		return "City", 25, "Place a city tile; increase your MC production 1 step. At game end, each city scores 1 VP per adjacent greenery, including opponent greeneries.", true
	default:
		return "", 0, "", false
	}
}
func nonCardTitles(titles []string) []string {
	out := []string{}
	for _, title := range titles {
		if !strings.HasPrefix(title, "card ") {
			out = append(out, title)
		}
	}
	return out
}

func actionSummary(a BotAction, state *StateSnapshot) string {
	t := strings.Join(nonCardTitles(a.Titles), " > ")
	card := findString(a.Response, "card")
	cards := findCards(a.Response)
	spaceHint := ""
	if id := findString(a.Response, "spaceId"); id != "" {
		spaceHint = spaceActionHint(a, state, id)
	}
	details := cardDetailsByName(a.Titles)
	cityHint := ""
	if spaceHint == "" && actionPlacesCity(a, card, details) {
		cityHint = bestCitySiteSummary(state)
	}
	rulesHint := milestoneAwardHint(a, state)
	globalHint := globalTrackHint(a, state)
	if card != "" {
		return strings.TrimSpace(t + " card=" + card + paymentSummary(a.Response) + " " + spaceHint + " " + cityHint + " " + rulesHint + " " + globalHint)
	}
	if len(cards) > 0 {
		return strings.TrimSpace(t + " cards=" + strings.Join(cards, ",") + " " + spaceHint + " " + cityHint + " " + rulesHint + " " + globalHint)
	}
	if spaceHint != "" {
		t = strings.TrimSpace(t + " " + spaceHint)
	}
	if rulesHint != "" {
		t = strings.TrimSpace(t + " " + rulesHint)
	}
	if globalHint != "" {
		t = strings.TrimSpace(t + " " + globalHint)
	}
	return strings.TrimSpace(t + " " + truncate(pretty(stripZeroValues(a.Response)), 160))
}

func globalTrackHint(a BotAction, state *StateSnapshot) string {
	if state == nil {
		return ""
	}
	text := normalizeText(pretty(a.Response) + " " + strings.Join(a.Titles, " "))
	parts := []string{}
	if state.Oceans >= maxOceans && containsAny(text, "ocean tile", "place an ocean", "add ocean", "aquifer") {
		parts = append(parts, "WARNING:oceanTrackMaxed=9/9; ocean placement/TR from ocean is unavailable, avoid unless other VP/resources justify it")
	}
	if state.Temperature >= maxTemperature && containsAny(text, "raise temperature", "increase temperature", "temperature 1 step", "temperature 2 steps", "asteroid") {
		parts = append(parts, "WARNING:temperatureMaxed=8C; temperature TR is unavailable, avoid if that is the main value")
	}
	if state.Oxygen >= maxOxygen && containsAny(text, "raise oxygen", "increase oxygen", "oxygen 1 step", "place a greenery", "greenery tile") {
		parts = append(parts, "NOTE:oxygenMaxed=14%; greenery can still score/place tile but gives no oxygen TR")
	}
	return strings.Join(parts, " ")
}

func milestoneAwardHint(a BotAction, state *StateSnapshot) string {
	title := strings.Join(a.Titles, " ")
	milestone := findString(a.Response, "milestone")
	if milestone == "" && strings.Contains(normalizeText(title), "milestone") {
		milestone = trailingNameAfter(title, "milestone")
	}
	if milestone != "" {
		parts := []string{"milestoneVP=5", "milestoneCost=8MC"}
		if m, ok := findMilestone(state, milestone); ok {
			parts = append(parts, fmt.Sprintf("milestoneRace=me%s/bestOther%s", scoreString(m.Mine), scoreString(m.BestOther)))
			if m.Claimable {
				parts = append(parts, "CLAIMABLE")
			}
		}
		return strings.Join(parts, " ")
	}

	award := findString(a.Response, "award")
	if award == "" && strings.Contains(normalizeText(title), "award") {
		award = trailingNameAfter(title, "award")
	}
	if award != "" {
		parts := []string{
			fmt.Sprintf("awardCost=%dMC", awardFundingCost(state)),
			"awardScoresAtEnd=5VP/2VP",
			"fundingDoesNotGuaranteeVP",
		}
		if aw, ok := findAward(state, award); ok {
			parts = append(parts, fmt.Sprintf("awardRace=rank%d/me%s/bestOther%s", aw.Rank, scoreString(aw.Mine), scoreString(aw.BestOther)))
		}
		return strings.Join(parts, " ")
	}
	return ""
}

func trailingNameAfter(title string, marker string) string {
	fields := strings.Fields(title)
	for i, field := range fields {
		field = strings.Trim(strings.ToLower(field), ":> ")
		if field == marker && i+1 < len(fields) {
			return strings.Join(fields[i+1:], " ")
		}
	}
	return ""
}

func findMilestone(state *StateSnapshot, name string) (MilestoneState, bool) {
	if state == nil {
		return MilestoneState{}, false
	}
	needle := normalizeText(name)
	for _, m := range state.Milestones {
		milestone := normalizeText(m.Name)
		if milestone == needle || strings.Contains(needle, milestone) {
			return m, true
		}
	}
	return MilestoneState{}, false
}

func findAward(state *StateSnapshot, name string) (AwardState, bool) {
	if state == nil {
		return AwardState{}, false
	}
	needle := normalizeText(name)
	for _, a := range state.Awards {
		award := normalizeText(a.Name)
		if award == needle || strings.Contains(needle, award) {
			return a, true
		}
	}
	return AwardState{}, false
}

func awardFundingCost(state *StateSnapshot) int {
	funded := 0
	if state != nil {
		for _, a := range state.Awards {
			if a.FundedBy != "" {
				funded++
			}
		}
	}
	switch funded {
	case 0:
		return 8
	case 1:
		return 14
	default:
		return 20
	}
}

func spaceActionHint(a BotAction, state *StateSnapshot, id string) string {
	if state == nil {
		return "space=" + id
	}
	if summary := state.Board.OptionSummary(id, placementKind(a)); summary != "" {
		return summary
	}
	return "space=" + id
}

func placementKind(a BotAction) string {
	text := normalizeText(pretty(a.Response) + " " + strings.Join(a.Titles, " "))
	switch {
	case strings.Contains(text, "greenery"):
		return "greenery"
	case strings.Contains(text, "city") || strings.Contains(text, "capital"):
		return "city"
	case strings.Contains(text, "ocean") || strings.Contains(text, "aquifer"):
		return "ocean"
	case strings.Contains(text, "volcanic") || strings.Contains(text, "lava"):
		return "volcanic"
	default:
		return "tile"
	}
}

func paymentSummary(v any) string {
	p := findMap(v, "payment")
	if p == nil {
		return ""
	}
	parts := []string{}
	for _, key := range []string{"megacredits", "steel", "titanium", "heat", "plants", "microbes", "floaters", "seeds", "auroraiData", "graphene", "kuiperAsteroids", "lunaArchivesScience", "spireScience"} {
		if n := num(p[key]); n != 0 {
			parts = append(parts, fmt.Sprintf("%s:%d", key, n))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " payment={" + strings.Join(parts, ",") + "}"
}

func strategicScore(a BotAction, state *StateSnapshot) int {
	text := normalizeText(pretty(a.Response) + " " + strings.Join(a.Titles, " "))
	details := cardDetailsByName(a.Titles)
	if strings.Contains(text, "sell patents") {
		return sellPatentsScore(a, state, details)
	}
	if strings.Contains(text, `"type":"initialcards"`) {
		return cardSelectionScore(a, state, details, true)
	}
	if strings.Contains(text, `"type":"player"`) && !strings.Contains(text, `"type":"projectcard"`) && !strings.Contains(text, `"type":"card"`) {
		return playerTargetScore(a, state)
	}
	if strings.Contains(text, `"type":"card"`) && cardChoicePrompt(text) {
		if isDiscardPromptText(text) {
			return discardSelectionScore(a, state, details)
		}
		return cardSelectionScore(a, state, details, false)
	}
	if strings.Contains(text, "milestone") {
		return milestoneActionScore(text, state)
	}
	if strings.Contains(text, `"type":"projectcard"`) {
		card := findString(a.Response, "card")
		if isStandardProject(card) {
			return standardProjectScore(card, state) + paymentQualityScore(a, state, CardEval{Name: card})
		}
		detail := details[card]
		if detail.Name == "" {
			detail = CardEval{Name: card}
		}
		score := 500 + cardPlayValue(detail, state) + paymentQualityScore(a, state, detail) + terraformingActionBias(detail, state)
		if actionPlacesCity(a, card, details) {
			score += cityProjectPlacementScore(state)
		}
		return score
	}
	if isConvertHeatAction(text) {
		if state != nil && state.Temperature >= maxTemperature {
			return -6000
		}
		score := 900 + terraformingPressure(state)
		if state != nil && state.My.Heat >= 16 {
			score += 45
		}
		return score + milestoneProgressScore("raise temperature 1 step raise your tr 1 step", CardEval{Name: "Convert Heat"}, state, true)
	}
	if isConvertPlantsAction(text) {
		score := 940 + terraformingPressure(state)
		if state != nil && state.Oxygen >= maxOxygen {
			score -= 120
		}
		if strings.Contains(text, `"type":"space"`) {
			score += placementScore(a, state)
		}
		if state != nil && state.My.Cities > 0 {
			score += 40
		}
		score += milestoneProgressScore("place a greenery tile raise oxygen 1 step", CardEval{Name: "Convert Plants"}, state, true)
		return score
	}
	if strings.Contains(text, "action") {
		return 320 + blueActionScore(details, text, state)
	}
	if strings.Contains(text, "award") {
		return awardActionScore(text, state)
	}
	if strings.Contains(text, `"type":"space"`) {
		return placementScore(a, state)
	}
	if strings.Contains(text, "pass") {
		return passActionScore(state)
	}
	return cardSelectionScore(a, state, details, false)
}

func milestoneActionScore(text string, state *StateSnapshot) int {
	score := 850
	if state == nil {
		return score
	}
	if finalGeneration(state) {
		score += 220
	}
	for _, m := range state.Milestones {
		if strings.Contains(text, normalizeText(m.Name)) {
			if m.Claimable {
				score += 250
				if finalGeneration(state) {
					score += 260
				}
			}
			if m.BestOther >= 0 && m.Mine >= 0 && m.BestOther >= m.Mine-1 {
				score += 80
			}
			break
		}
	}
	return score
}

func awardActionScore(text string, state *StateSnapshot) int {
	if state == nil {
		return 220
	}
	stage := gameStage(state)
	if claimableMilestoneExists(state) && stage != "late" && stage != "final" {
		return 40
	}
	funded := 0
	for _, a := range state.Awards {
		if a.FundedBy != "" {
			funded++
		}
	}
	costPenalty := []int{40, 70, 100}
	if funded > 2 {
		funded = 2
	}
	for _, a := range state.Awards {
		if !strings.Contains(text, normalizeText(a.Name)) {
			continue
		}
		margin := a.Mine - a.BestOther
		score := 180 - costPenalty[funded]
		if a.Rank > 1 {
			return -9000
		}
		if finalGeneration(state) && a.Rank == 1 {
			if margin >= 1 {
				return 1120 + margin*70 - costPenalty[funded]
			}
			return 930 - costPenalty[funded]
		}
		if a.Rank == 1 && margin >= 1 {
			score = 560 + margin*25 - costPenalty[funded]
		} else if a.Rank == 1 {
			score = 430 - costPenalty[funded]
		} else if a.Rank == 2 && stage != "late" && a.Best-a.Mine <= 2 {
			score = 280 - costPenalty[funded]
		}
		if noMilestonesClaimed(state) && stage != "late" {
			score -= 420
			if a.Rank == 1 && margin >= 3 {
				score += 140
			}
		}
		if noMilestonesClaimed(state) && state.Generation < targetFinishGeneration(playerCount(state))-3 {
			score -= 900 + cardPaceStrictness(state)*12
			if a.Rank == 1 && margin >= 5 {
				score += 120
			}
		}
		if state.My.MC < 20 && stage != "late" {
			score -= 120
		}
		if stage == "late" && a.Rank == 1 {
			score += 120 + margin*20
		}
		return score
	}
	return 160
}

func claimableMilestoneExists(state *StateSnapshot) bool {
	if state == nil {
		return false
	}
	for _, m := range state.Milestones {
		if m.ClaimedBy == "" && m.Claimable {
			return true
		}
	}
	return false
}

func noMilestonesClaimed(state *StateSnapshot) bool {
	if state == nil {
		return false
	}
	for _, m := range state.Milestones {
		if m.ClaimedBy != "" {
			return false
		}
	}
	return len(state.Milestones) > 0
}

func passActionScore(state *StateSnapshot) int {
	if state == nil {
		return -700
	}
	score := -700
	if targetGenerationsLeft(state) <= 1 {
		score += 40
	}
	if state.My.CardsInHand == 0 {
		score += 25
	}
	if state.My.MC < reserveMC(state) {
		score += 45
	}
	return score
}

func playerTargetScore(a BotAction, state *StateSnapshot) int {
	targetColor := findString(a.Response, "player")
	if state == nil || targetColor == "" {
		return 0
	}
	target, ok := findPlayerByColor(state, targetColor)
	if !ok {
		return 0
	}
	text := normalizeText(pretty(a.Response) + " " + strings.Join(a.Titles, " "))
	self := strings.EqualFold(target.Color, state.My.Color)
	harmful := isHarmfulTargetPrompt(text)
	if !harmful {
		if self {
			return 260
		}
		return 40
	}
	if self {
		return -2400
	}
	score := 260
	if target.Passed {
		score -= 25
	}
	if containsAny(text, "plant production", "plants production") {
		score += target.PlantProd*70 + target.Plants*8
	}
	if containsAny(text, "energy production") {
		score += target.EnergyProd * 55
	}
	if containsAny(text, "heat production") {
		score += target.HeatProd * 45
	}
	if containsAny(text, "steel production") {
		score += target.SteelProd * 55
	}
	if containsAny(text, "titanium production") {
		score += target.TitaniumProd * 60
	}
	if containsAny(text, "mc production", "megacredit production", "credits production") {
		score += target.MCProd * 45
	}
	if containsAny(text, "plant", "plants") && !containsAny(text, "production") {
		score += target.Plants * 24
	}
	if containsAny(text, "heat") && !containsAny(text, "production") {
		score += target.Heat * 8
	}
	if containsAny(text, "steel") && !containsAny(text, "production") {
		score += target.Steel * 12
	}
	if containsAny(text, "titanium") && !containsAny(text, "production") {
		score += target.Titanium * 14
	}
	if containsAny(text, "mc", "megacredit", "credits") && !containsAny(text, "production") {
		score += target.MC * 4
	}
	return score
}

func isHarmfulTargetPrompt(text string) bool {
	return containsAny(text, "decrease", "remove", "steal", "lose", "lost", "attack")
}

func findPlayerByColor(state *StateSnapshot, color string) (PlayerSnapshot, bool) {
	if state == nil {
		return PlayerSnapshot{}, false
	}
	for _, p := range state.Players {
		if strings.EqualFold(p.Color, color) {
			return p, true
		}
	}
	if strings.EqualFold(state.My.Color, color) {
		return state.My, true
	}
	return PlayerSnapshot{}, false
}

func sellPatentsScore(a BotAction, state *StateSnapshot, details map[string]CardEval) int {
	selected := selectedCardNames(a)
	if len(selected) == 0 {
		return -9000
	}
	score := -250
	if state != nil {
		score += handSizePressure(state) * 55
		if state.My.CardsInHand >= 20 {
			score += 180
		}
		if state.My.CardsInHand >= 25 {
			score += 220
		}
	}
	for _, name := range selected {
		detail := details[name]
		if detail.Name == "" {
			detail = CardEval{Name: name}
		}
		score += sellCandidateScore(detail, state)
	}
	return score
}

func sellCandidateScore(card CardEval, state *StateSnapshot) int {
	value := cardKeepValue(card, state)
	score := 35 - value
	text := normalizeText(card.Name + " " + card.Type + " " + strings.Join(card.Tags, " ") + " " + card.Desc)
	if requirementImpossible(text, state) {
		score += 180
	} else if requirementPenalty(text, state) >= 100 {
		score += 70
	}
	if productionRestrictionPenalty(text, state) >= 100 {
		score += 80
	}
	if state != nil {
		if isPureVP(text, card) && gameStage(state) == "early" {
			score += 35
		}
		if hasEngineText(text) && !hasTerraformingText(text) && targetGenerationsLeft(state) <= 3 {
			score += 35 + cardPaceStrictness(state)*5
		}
		if state.My.CardsInHand >= 20 && value < weakCardThreshold(state) {
			score += 30
		}
	}
	if hasTerraformingText(text) && !requirementImpossible(text, state) {
		score -= 80
	}
	if bonus := productionEnablerBonus(card, state, nil); bonus > 0 {
		score -= 600
	}
	if card.Cost <= 10 && len(productionGains(text)) > 0 {
		score -= 60
	}
	if value >= 95 && !requirementImpossible(text, state) {
		score -= (value - 90) / 2
	}
	return score
}

func discardSelectionScore(a BotAction, state *StateSnapshot, details map[string]CardEval) int {
	selected := selectedCardNames(a)
	if len(selected) == 0 {
		return -9000
	}
	score := 0
	for _, name := range selected {
		detail := details[name]
		if detail.Name == "" {
			detail = CardEval{Name: name}
		}
		score += discardCandidateScore(detail, state)
	}
	if len(selected) > 1 {
		score -= (len(selected) - 1) * 20
	}
	return score
}

func discardCandidateScore(card CardEval, state *StateSnapshot) int {
	value := cardKeepValue(card, state)
	score := -value
	text := normalizeText(card.Name + " " + card.Type + " " + strings.Join(card.Tags, " ") + " " + card.Desc)
	if requirementImpossible(text, state) {
		score += 240
	} else if requirementPenalty(text, state) >= 120 {
		score += 90
	}
	if productionRestrictionPenalty(text, state) >= 100 {
		score += 90
	}
	if state != nil {
		if hasEngineText(text) && !hasTerraformingText(text) && targetGenerationsLeft(state) <= 2 {
			score += 45 + cardPaceStrictness(state)*5
		}
		if isPureVP(text, card) && gameStage(state) == "early" {
			score += 35
		}
	}
	if hasTerraformingText(text) && !requirementImpossible(text, state) {
		score -= 70
	}
	if productionEnablerBonus(card, state, nil) > 0 {
		score -= 500
	}
	return score
}

func cardSelectionScore(a BotAction, state *StateSnapshot, details map[string]CardEval, initial bool) int {
	selected := selectedCardNames(a)
	if len(selected) == 0 {
		return -200
	}
	score := 0
	projectCount := 0
	weakProjects := 0
	beginnerCorp := false
	for _, name := range selected {
		detail := details[name]
		if detail.Name == "" {
			detail = CardEval{Name: name}
		}
		value := cardKeepValue(detail, state)
		score += value
		if strings.EqualFold(name, "Beginner Corporation") {
			beginnerCorp = true
		}
		if isProjectCardType(detail.Type) || (detail.Type == "" && !strings.Contains(strings.ToLower(name), "corporation")) {
			projectCount++
			if value < weakCardThreshold(state) {
				weakProjects++
			}
		}
	}
	if initial {
		if !beginnerCorp {
			score -= projectCount * (14 + cardSelectionPaceStrictness(state)*2)
			if projectCount < 4 {
				score -= (4 - projectCount) * 35
			}
			maxOpening := openingProjectTarget(state) + 1
			if projectCount > maxOpening {
				score -= (projectCount - maxOpening) * (65 + cardSelectionPaceStrictness(state)*10)
			}
			score -= weakProjects * (30 + cardSelectionPaceStrictness(state)*6)
		} else {
			score += projectCount * 8
		}
	} else {
		score -= projectCount * (5 + handSizePressure(state)*3 + cardSelectionPaceStrictness(state))
		score -= weakProjects * (12 + handSizePressure(state)*8 + cardSelectionPaceStrictness(state)*4)
	}
	return score
}

func weakCardThreshold(state *StateSnapshot) int {
	return 35 + handSizePressure(state)*7 + cardSelectionPaceStrictness(state)*3
}

func cardKeepValue(card CardEval, state *StateSnapshot) int {
	stage := "mid"
	if state != nil {
		stage = gameStage(state)
	}
	text := normalizeText(card.Name + " " + card.Type + " " + strings.Join(card.Tags, " ") + " " + card.Desc)
	score := 20
	if card.Type == "corporation" {
		score = 110 + cardNameBonus(card.Name)
		score += keywordStrategyScore(text, stage, true)
		return score
	}
	if card.Type == "prelude" {
		score = 105 + keywordStrategyScore(text, stage, true) + cardNameBonus(card.Name)/2
		return score
	}
	score += keywordStrategyScore(text, stage, false)
	score += cardNameBonus(card.Name)
	if pressure := terraformingPressure(state); pressure > 0 {
		if hasTerraformingText(text) {
			score += 35 + pressure/2
		}
		if hasEngineText(text) && !hasTerraformingText(text) {
			enginePenalty := pressure / 3
			if card.VP > 0 || card.SpecialVP {
				enginePenalty /= 2
			}
			score -= enginePenalty
			if card.Cost >= 20 {
				costPenalty := pressure / 5
				if card.VP > 0 || card.SpecialVP {
					costPenalty /= 2
				}
				score -= costPenalty
			}
		}
	}
	score -= engineTimingPenalty(text, card, state)
	score += lateCashCardBonus(card, text, state)
	if card.Action {
		if stage == "late" {
			score += 12
		} else {
			score += 45
		}
	}
	if card.VP > 0 {
		switch stage {
		case "early":
			score += card.VP * 8
		case "late":
			score += card.VP * 28
		default:
			score += card.VP * 16
		}
	}
	if card.SpecialVP {
		if stage == "early" {
			score += 15
		} else {
			score += 45
		}
	}
	if len(card.Tags) > 0 {
		score += tagScore(card.Tags, stage)
		score += tagSynergyScore(card.Tags, state)
	}
	score += milestoneCardPressureScore(text, card, state)
	score += milestoneProgressScore(text, card, state, false)
	score -= handBloatPenalty(card, state)
	if card.Cost > 0 {
		switch stage {
		case "early":
			score -= card.Cost / 2
			if card.Cost >= 25 {
				score -= 25
			}
		case "late":
			score -= card.Cost / 4
		default:
			score -= card.Cost / 3
		}
	}
	if penalty := requirementPenalty(text, state); penalty > 0 {
		score -= penalty
	}
	if penalty := productionRestrictionPenalty(text, state); penalty > 0 {
		score -= penalty
	}
	if penalty := realisticPlayabilityPenalty(card, text, state); penalty > 0 {
		score -= penalty
	}
	if isPureVP(text, card) && stage == "early" {
		score -= 45
	}
	return score
}

func engineTimingPenalty(text string, card CardEval, state *StateSnapshot) int {
	if state == nil || !hasEngineText(text) || hasTerraformingText(text) {
		return 0
	}
	left := targetGenerationsLeft(state)
	strictness := engineTimingStrictness(state)
	penalty := 0
	if state.Generation >= 4 {
		penalty += strictness * 8
	}
	if left <= 4 {
		penalty += strictness * 10
	}
	if left <= 2 {
		penalty += 28 + strictness*8
	}
	if containsAny(text, "draw", "take 1 card", "take 2 cards", "card into your hand", "cards into your hand", "discount", "cards cost", "less to play") {
		penalty += strictness * 7
	}
	if card.Cost >= 18 {
		penalty += strictness * 5
	}
	if card.VP > 0 || card.SpecialVP {
		penalty /= 3
	}
	if penalty > 140 {
		penalty = 140
	}
	return penalty
}

func lateCashCardBonus(card CardEval, text string, state *StateSnapshot) int {
	if state == nil || gameStage(state) != "late" || state.My.MC < 40 {
		return 0
	}
	bonus := 0
	if card.VP > 0 {
		bonus += card.VP * 35
	}
	if card.SpecialVP {
		bonus += 45
	}
	if hasTerraformingText(text) {
		bonus += 45
	}
	if (card.VP > 0 || card.SpecialVP || hasTerraformingText(text)) && card.Cost <= state.My.MC/3 {
		bonus += 25
	}
	if state.My.CardsInHand <= 2 && (card.VP > 0 || card.SpecialVP || hasTerraformingText(text)) {
		bonus += 20
	}
	return bonus
}

func realisticPlayabilityPenalty(card CardEval, text string, state *StateSnapshot) int {
	if state == nil || card.Type == "corporation" || card.Type == "prelude" {
		return 0
	}
	left := targetGenerationsLeft(state)
	if left > 5 && cardPaceStrictness(state) == 0 {
		return 0
	}
	penalty := 0
	gap := affordableGap(card, state)
	if gap > 0 {
		if left <= 3 {
			penalty += gap * 4
		} else if left <= 5 {
			penalty += gap * 2
		}
	}
	if card.Cost >= 20 && left <= 4 {
		penalty += 20 + cardPaceStrictness(state)*4
	}
	if card.Cost >= 28 && left <= 5 {
		penalty += 20
	}
	if requirementPenalty(text, state) > 0 && left <= 4 {
		penalty += 20 + cardPaceStrictness(state)*5
	}
	if hasEngineText(text) && !hasTerraformingText(text) && left <= 3 {
		penalty += 20
	}
	return penalty
}

func affordableGap(card CardEval, state *StateSnapshot) int {
	if state == nil || card.Cost <= 0 {
		return 0
	}
	budget := state.My.MC
	if cardHasTag(card, "building") {
		budget += state.My.Steel * 2
	}
	if cardHasTag(card, "space") {
		budget += state.My.Titanium * 3
	}
	gap := card.Cost - budget
	if gap < 0 {
		return 0
	}
	return gap
}

func targetGenerationsLeft(state *StateSnapshot) int {
	if state == nil {
		return 10
	}
	return maxInt(0, targetFinishGeneration(playerCount(state))-state.Generation)
}

func handBloatPenalty(card CardEval, state *StateSnapshot) int {
	pressure := handSizePressure(state)
	if pressure <= 0 || card.Type == "corporation" || card.Type == "prelude" {
		return 0
	}
	penalty := pressure * 4
	text := normalizeText(card.Name + " " + card.Type + " " + strings.Join(card.Tags, " ") + " " + card.Desc)
	if hasTerraformingText(text) || card.Action || card.VP > 0 || card.SpecialVP {
		penalty /= 2
	}
	if card.Cost >= 20 {
		penalty += pressure * 3
	}
	return penalty
}

func cardPlayValue(card CardEval, state *StateSnapshot) int {
	value := cardKeepValue(card, state)
	if state == nil {
		return value
	}
	stage := gameStage(state)
	text := normalizeText(card.Name + " " + card.Type + " " + strings.Join(card.Tags, " ") + " " + card.Desc)
	if finalGeneration(state) {
		return finalCardPlayValue(card, text, state)
	}
	if pressure := terraformingPressure(state); pressure > 0 {
		if hasTerraformingText(text) {
			value += 70 + pressure
		}
		if hasEngineText(text) && !hasTerraformingText(text) {
			value -= 70 + pressure
			if pressure >= 160 {
				value -= pressure / 2
			}
		}
	}
	if stage == "late" && containsAny(text, "production", "draw", "discount", "cards cost") && !containsAny(text, "victory", "vp", "raise", "place a greenery", "ocean", "temperature", "oxygen") {
		value -= 80
	}
	if stage == "early" && isPureVP(text, card) {
		value -= 35
	}
	if containsAny(text, "remove", "opponent", "any player") && containsAny(text, "plants", "plant") && exposedOpponentPlants(state) {
		value += 85
	}
	value += milestoneProgressScore(text, card, state, true)
	return value
}

func finalCardPlayValue(card CardEval, text string, state *StateSnapshot) int {
	value := 0
	if card.VP > 0 {
		value += card.VP * 120
	}
	if card.VP < 0 {
		value += card.VP * 120
	}
	if card.SpecialVP {
		value += 90
	}
	if containsAny(text, "place a greenery", "greenery tile") {
		value += 130
		if state != nil && state.My.Cities > 0 {
			value += 65
		}
	}
	if strings.Contains(text, "city tile") {
		value += cityProjectPlacementScore(state)
	}
	if containsAny(text, "remove", "opponent", "any player") && containsAny(text, "plants", "plant") && exposedOpponentPlants(state) {
		value += 130
	}
	if containsAny(text, "raise your tr", "terraforming rating") && !containsAny(text, "temperature", "oxygen", "ocean") {
		value += 90
	}
	if containsAny(text, "production", "draw", "discount", "cards cost") && card.VP <= 0 && !card.SpecialVP &&
		!containsAny(text, "city tile", "greenery tile", "place a greenery", "remove") {
		value -= 220
	}
	if containsAny(text, "raise temperature", "increase temperature", "place an ocean", "ocean tile", "raise oxygen", "increase oxygen") &&
		!containsAny(text, "greenery tile", "place a greenery") {
		value -= 120
	}
	return value
}

func terraformingActionBias(card CardEval, state *StateSnapshot) int {
	if state == nil {
		return 0
	}
	pressure := terraformingPressure(state)
	if pressure < 80 {
		return 0
	}
	text := normalizeText(card.Name + " " + card.Type + " " + strings.Join(card.Tags, " ") + " " + card.Desc)
	if hasTerraformingText(text) {
		return 90 + pressure/2
	}
	if hasEngineText(text) {
		return -60 - pressure/2
	}
	return 0
}

func keywordStrategyScore(text string, stage string, free bool) int {
	score := 0
	economy := 70
	tempo := 55
	if stage == "late" {
		economy = 14
		tempo = 85
	}
	if containsAny(text, "mc production", "megacredit production", "credits production") {
		score += economy
	}
	if containsAny(text, "steel production", "titanium production") {
		score += economy + 10
	}
	if containsAny(text, "plant production", "heat production") {
		score += economy
		if stage != "late" {
			score += 15
		}
	}
	if strings.Contains(text, "energy production") {
		if stage == "late" {
			score += 8
		} else {
			score += 45
		}
	}
	if containsAny(text, "draw", "take 1 card", "take 2 cards", "card into your hand", "cards into your hand") && strings.Contains(text, "card") {
		if stage == "late" {
			score += 25
		} else {
			score += 85
		}
	}
	if containsAny(text, "discount", "decrease the cost", "cards cost", "less to play") {
		if stage == "late" {
			score += 20
		} else {
			score += 85
		}
	}
	if containsAny(text, "raise temperature", "increase temperature", "temperature 1 step", "temperature 2 steps") {
		score += tempo
	}
	if containsAny(text, "raise oxygen", "increase oxygen", "oxygen 1 step", "place a greenery", "greenery tile") {
		score += tempo + 15
	}
	if containsAny(text, "ocean tile", "place an ocean", "add ocean") {
		score += tempo + 10
	}
	if containsAny(text, "terraforming rating", "raise your tr", "tr 1 step") {
		score += tempo
	}
	if strings.Contains(text, "city tile") {
		if stage == "early" {
			score += 15
		} else {
			score += 35
		}
	}
	if containsAny(text, "add 1 animal", "add an animal", "add 1 microbe", "add a microbe", "add 1 floater", "add a floater") {
		if stage == "early" {
			score += 35
		} else {
			score += 55
		}
	}
	if containsAny(text, "remove", "opponent", "any player") && containsAny(text, "plants", "plant") {
		score += 35
	}
	if strings.Contains(text, "decrease your") && strings.Contains(text, "production") && !free {
		score -= 25
	}
	return score
}

func cardNameBonus(name string) int {
	switch strings.ToLower(name) {
	case "earth catapult", "anti-gravity technology":
		return 125
	case "ai central", "mars university", "development center", "inventors' guild", "business network":
		return 95
	case "research outpost", "mass converter", "quantum extractor", "shuttles":
		return 85
	case "sponsors", "acquired company", "cartel", "luna metropolis":
		return 70
	case "viral enhancers", "decomposers", "pets", "arctic algae":
		return 70
	case "search for life":
		return 35
	case "immigration shuttles", "ganymede colony", "terraforming ganymede":
		return 60
	}
	return 0
}

func tagScore(tags []string, stage string) int {
	score := 0
	for _, tag := range tags {
		switch strings.ToLower(strings.TrimSpace(tag)) {
		case "science":
			if stage == "late" {
				score += 10
			} else {
				score += 22
			}
		case "earth", "jovian":
			score += 16
		case "building", "space":
			score += 9
		case "plant", "microbe", "animal":
			score += 10
		case "power":
			score += 8
		}
	}
	return score
}

func tagSynergyScore(tags []string, state *StateSnapshot) int {
	if state == nil || len(state.My.Tags) == 0 {
		return 0
	}
	score := 0
	for _, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		count := state.My.Tags[tag]
		if count == 0 {
			continue
		}
		switch tag {
		case "science":
			score += minInt(count, 5) * 8
		case "earth", "jovian":
			score += minInt(count, 5) * 7
		case "building", "space":
			score += minInt(count, 4) * 5
		case "plant", "microbe", "animal":
			score += minInt(count, 4) * 4
		}
	}
	return score
}

func milestoneCardPressureScore(text string, card CardEval, state *StateSnapshot) int {
	if state == nil {
		return 0
	}
	score := 0
	for _, m := range state.Milestones {
		if m.ClaimedBy != "" || m.Mine < 0 {
			continue
		}
		need := milestoneLikelyThreshold(m.Name)
		if need <= 0 || m.Mine >= need {
			continue
		}
		if m.BestOther >= m.Mine-1 {
			switch strings.ToLower(m.Name) {
			case "builder":
				if cardHasTag(card, "building") {
					score += 45
				}
			case "planner":
				if containsAny(text, "draw", "card into your hand", "cards into your hand") {
					score += 35
				}
			case "gardener":
				if containsAny(text, "plant production", "place a greenery", "greenery tile") {
					score += 45
				}
			case "terraformer":
				if hasTerraformingText(text) {
					score += 35
				}
			case "mayor":
				if strings.Contains(text, "city tile") {
					score += 40
				}
			}
		}
	}
	return score
}

func milestoneProgressScore(text string, card CardEval, state *StateSnapshot, immediate bool) int {
	if state == nil {
		return 0
	}
	score := 0
	for _, m := range state.Milestones {
		if m.ClaimedBy != "" || m.Mine < 0 {
			continue
		}
		need := milestoneLikelyThreshold(m.Name)
		if need <= 0 || m.Mine >= need {
			continue
		}
		progress := milestoneProgressForAction(m.Name, text, card)
		if progress <= 0 {
			continue
		}
		gap := need - m.Mine
		if gap <= progress {
			score += 210
		} else if gap == progress+1 {
			score += 110
		} else if gap <= 3 && !immediate {
			score += 45
		}
		if m.BestOther >= 0 && m.BestOther >= m.Mine-1 {
			score += 70
		}
		if immediate {
			score += 35
		}
	}
	return score
}

func milestoneProgressForAction(name string, text string, card CardEval) int {
	switch strings.ToLower(name) {
	case "terraformer":
		if hasTerraformingText(text) {
			if containsAny(text, "2 step", "2 steps", "raise your tr 2", "terraforming rating 2") {
				return 2
			}
			return 1
		}
	case "mayor":
		if strings.Contains(text, "city tile") || strings.Contains(text, "capital tile") || strings.Contains(text, "place a city") {
			return 1
		}
	case "gardener":
		if containsAny(text, "place a greenery", "greenery tile") {
			return 1
		}
		if containsAny(text, "plant production") {
			return 1
		}
	case "builder":
		if cardHasTag(card, "building") {
			return 1
		}
	case "planner":
		if containsAny(text, "draw", "take 1 card", "take 2 cards", "card into your hand", "cards into your hand") {
			return 1
		}
	}
	return 0
}

func milestoneLikelyThreshold(name string) int {
	switch strings.ToLower(name) {
	case "terraformer":
		return 35
	case "mayor":
		return 3
	case "gardener":
		return 3
	case "builder":
		return 8
	case "planner":
		return 16
	default:
		return 0
	}
}

func standardProjectScore(card string, state *StateSnapshot) int {
	stage := "mid"
	pressure := 0
	tempLeft, oxyLeft, oceanLeft := 0, 0, 0
	if state != nil {
		stage = gameStage(state)
		pressure = terraformingPressure(state)
		tempLeft = remainingTemperatureSteps(state)
		oxyLeft = remainingOxygenSteps(state)
		oceanLeft = remainingOceanSteps(state)
	}
	switch strings.ToLower(card) {
	case "city", "city:sp":
		score := 70
		synthetic := CardEval{Name: "City", Desc: "Place a city tile."}
		site, hasSite := bestCitySite(state)
		if hasSite {
			score += site.Score
			if site.CurrentVP >= 2 {
				score += 35
			}
		} else if state != nil {
			score -= 180
		}
		if stage == "late" {
			score += 55
			if hasSite {
				score += site.CurrentVP * 25
			}
		}
		if stage == "final" {
			score += 160
			if hasSite {
				score += site.CurrentVP * 45
			}
		}
		if state != nil && state.RemainingGlobalStep > 0 {
			if !hasSite || (site.CurrentVP < 2 && stage != "late") {
				score -= pressure / 3
			} else if stage != "late" {
				score -= pressure / 8
			}
		}
		if state != nil && state.My.Cities == 0 && stage != "late" {
			score += 15
		}
		score += milestoneProgressScore("place a city tile", synthetic, state, true)
		return score
	case "greenery", "greenery:sp":
		score := 145
		synthetic := CardEval{Name: "Greenery", Desc: "Place a greenery tile. Raise oxygen 1 step."}
		if oxyLeft > 0 {
			score += globalStepTempoScore("oxygen", state) + oxyLeft*5
		}
		if state != nil && state.My.Cities > 0 {
			score += 35
		}
		if stage == "late" {
			score += 45
		}
		if stage == "final" {
			score += 150
			if state != nil && state.My.Cities > 0 {
				score += 80
			}
		}
		score += milestoneProgressScore("place a greenery tile raise oxygen 1 step", synthetic, state, true)
		return score
	case "aquifer", "aquifer:sp":
		score := 135
		synthetic := CardEval{Name: "Aquifer", Desc: "Place an ocean tile."}
		if state != nil && oceanLeft <= 0 {
			return -6000
		}
		if oceanLeft > 0 {
			score += globalStepTempoScore("ocean", state) + oceanLeft*12
		}
		if state != nil && state.Generation >= 6 && oceanLeft >= 4 {
			score += 35
		}
		score += milestoneProgressScore("place an ocean tile raise your tr 1 step", synthetic, state, true)
		return score
	case "asteroid:sp":
		score := 135
		synthetic := CardEval{Name: "Asteroid", Desc: "Raise temperature 1 step."}
		if state != nil && tempLeft <= 0 {
			return -6000
		}
		if tempLeft > 0 {
			score += globalStepTempoScore("temperature", state) + tempLeft*8
		}
		if exposedOpponentPlants(state) {
			score += 45
		}
		if state != nil && state.Generation >= 8 && state.My.HeatProd < 4 && tempLeft >= 6 {
			score += 35
		}
		score += milestoneProgressScore("raise temperature 1 step raise your tr 1 step", synthetic, state, true)
		return score
	case "power plant:sp":
		if stage == "final" {
			return -6000
		}
		score := 15
		if state != nil && state.My.EnergyProd <= 0 && stage != "late" {
			score += 20
		}
		score += productionEnablerBonus(CardEval{Name: "Power Plant", Desc: "Increase your energy production 1 step."}, state, nil) / 2
		return score
	}
	return 60
}

func globalStepTempoScore(track string, state *StateSnapshot) int {
	if state == nil {
		return 45
	}
	pressure := terraformingPressure(state)
	score := 90 + pressure
	switch track {
	case "temperature":
		if remainingTemperatureSteps(state) >= remainingOxygenSteps(state) && remainingTemperatureSteps(state) >= remainingOceanSteps(state) {
			score += 45
		}
		if state.Temperature == -2 || state.Temperature == 0 {
			score += 35
		}
	case "oxygen":
		if remainingOxygenSteps(state) >= remainingTemperatureSteps(state) && remainingOxygenSteps(state) >= remainingOceanSteps(state) {
			score += 35
		}
		if state.Oxygen == 7 {
			score += 35
		}
	case "ocean":
		if remainingOceanSteps(state) >= remainingTemperatureSteps(state) && remainingOceanSteps(state) >= remainingOxygenSteps(state) {
			score += 35
		}
	}
	if state.RemainingGlobalStep <= 6 {
		score += 90
	}
	return score
}

func exposedOpponentPlants(state *StateSnapshot) bool {
	if state == nil {
		return false
	}
	for _, p := range state.Players {
		if p.Color != state.My.Color && p.Plants >= 7 && !p.Passed {
			return true
		}
	}
	return false
}

func blueActionScore(details map[string]CardEval, text string, state *StateSnapshot) int {
	stage := "mid"
	if state != nil {
		stage = gameStage(state)
	}
	score := 45
	drawAction := false
	terraformingAction := false
	productionAction := false
	resourceScoringAction := false
	for _, d := range details {
		cardText := normalizeText(d.Name + " " + d.Desc)
		if containsAny(cardText, "draw", "card into your hand") {
			drawAction = true
			if stage == "late" {
				score += 20
			} else {
				score += 75
			}
		}
		if hasTerraformingText(cardText) {
			terraformingAction = true
			score += 55
		}
		if containsAny(cardText, "add 1 animal", "add an animal", "add 1 microbe", "add a microbe", "add 1 floater", "add a floater") {
			score += 70
			resourceScoringAction = true
		}
		if containsAny(cardText, "gain", "production", "raise", "ocean", "greenery", "temperature", "oxygen") {
			score += 35
		}
		if containsAny(cardText, "production") {
			productionAction = true
		}
	}
	if containsAny(text, "do nothing", "skip") {
		score -= 120
	}
	if pressure := terraformingPressure(state); pressure > 0 && drawAction && !terraformingAction {
		score -= pressure
		if pressure >= 160 {
			score -= pressure / 2
		}
	}
	if pressure := terraformingPressure(state); pressure >= 80 && terraformingAction {
		score += pressure / 2
	}
	if state != nil && productionAction && !terraformingAction && !resourceScoringAction && targetGenerationsLeft(state) <= 2 {
		score -= 260 + cardPaceStrictness(state)*12
	}
	return score
}

func paymentQualityScore(a BotAction, state *StateSnapshot, card CardEval) int {
	p := findMap(a.Response, "payment")
	if p == nil {
		return 0
	}
	score := 0
	mc := num(p["megacredits"])
	steel := num(p["steel"])
	titanium := num(p["titanium"])
	heat := num(p["heat"])
	plants := num(p["plants"])
	score -= mc
	score += steel * 3
	score += titanium * 4
	if state != nil {
		if mc > 0 && state.My.MC-mc < reserveMC(state) {
			score -= (reserveMC(state) - (state.My.MC - mc)) * 6
		}
		if plants > 0 && state.My.Plants >= 7 {
			score -= plants * 35
		} else {
			score += plants * 2
		}
		if heat > 0 && state.My.Heat >= 8 {
			score -= heat * 12
		} else {
			score += heat
		}
	}
	if cardHasTag(card, "building") {
		score += steel * 4
	} else if steel > 0 {
		score -= steel * 3
	}
	if cardHasTag(card, "space") {
		score += titanium * 5
	} else if titanium > 0 {
		score -= titanium * 4
	}
	return score
}

func reserveMC(state *StateSnapshot) int {
	if state == nil {
		return 0
	}
	stage := gameStage(state)
	reserve := 6
	if stage == "late" {
		reserve = 0
	}
	if claimableMilestoneExists(state) {
		reserve = 8
	}
	if closeMilestoneExists(state) {
		reserve = maxInt(reserve, 8)
	}
	if state.My.CardsInHand >= 5 {
		reserve += 3
	}
	return reserve
}

func closeMilestoneExists(state *StateSnapshot) bool {
	if state == nil {
		return false
	}
	for _, m := range state.Milestones {
		if m.ClaimedBy != "" || m.Mine < 0 {
			continue
		}
		need := milestoneLikelyThreshold(m.Name)
		if need <= 0 {
			continue
		}
		gap := need - m.Mine
		if gap >= 0 && gap <= 1 {
			return true
		}
		if gap == 2 && m.BestOther >= m.Mine-1 {
			return true
		}
	}
	return false
}

func placementScore(a BotAction, state *StateSnapshot) int {
	id := findString(a.Response, "spaceId")
	if id == "" || state == nil {
		return 0
	}
	space := state.Board.Space(id)
	if space == nil {
		return 0
	}
	kind := placementKind(a)
	score := 15
	if kind != "city" {
		score += spaceBonusScore(space, kind, state)
		score += space.AdjacentOceans * 18
	}
	switch kind {
	case "greenery":
		score += space.AdjacentMyCities * 150
		score += space.AdjacentMyGreeneries * 25
		score += space.AdjacentOceans * 12
		score -= space.AdjacentOpponentCities * 95
		if state.My.Cities == 0 {
			score -= 55
		}
		if space.AdjacentMyCities > 0 && state.My.Plants >= 6 {
			score += 25
		}
		if space.AdjacentMyCities == 0 && space.AdjacentOpponentCities > 0 {
			score -= 90
		}
	case "city":
		score += cityPlacementScore(space, state)
		if state.My.Cities == 0 {
			score += 45
		}
	case "ocean":
		score += space.AdjacentOceans * 22
		if space.AdjacentOceans >= 2 {
			score += 30
		}
		score += terraformingPressure(state) / 4
	case "volcanic":
		score += space.AdjacentOpponentGreeneries * 20
	default:
		score += space.AdjacentMyCities*70 + space.AdjacentMyGreeneries*35
		score -= space.AdjacentOpponentCities * 45
	}
	return score
}

func actionPlacesCity(a BotAction, card string, details map[string]CardEval) bool {
	cardLower := strings.TrimSuffix(strings.ToLower(card), ":sp")
	if cardLower == "city" {
		return true
	}
	detail := details[card]
	text := normalizeText(card + " " + detail.Name + " " + detail.Desc + " " + strings.Join(a.Titles, " ") + " " + pretty(a.Response))
	return strings.Contains(text, "city tile") || strings.Contains(text, "capital tile") || strings.Contains(text, "place a city")
}

func bestCitySiteSummary(state *StateSnapshot) string {
	site, ok := bestCitySite(state)
	if !ok {
		return "bestCitySite=none"
	}
	space := site.Space
	parts := []string{
		fmt.Sprintf("bestCitySite=%s@%d,%d", space.ID, space.X, space.Y),
		fmt.Sprintf("cityVPNow=%d", site.CurrentVP),
		fmt.Sprintf("futureGreen=%d", site.FutureGreenery),
		fmt.Sprintf("citySiteScore=%d", site.Score),
	}
	if len(space.Bonus) > 0 {
		parts = append(parts, "bonus="+strings.Join(space.Bonus, "+"))
	}
	return strings.Join(parts, " ")
}

func bestCitySite(state *StateSnapshot) (CitySiteEstimate, bool) {
	if state == nil || len(state.Board.Spaces) == 0 {
		return CitySiteEstimate{}, false
	}
	var best CitySiteEstimate
	found := false
	for _, space := range orderedBoardSpaces(state.Board.Spaces) {
		if !standardCityCandidate(space) {
			continue
		}
		estimate := CitySiteEstimate{
			Space:          space,
			Score:          cityPlacementScore(space, state),
			CurrentVP:      cityCurrentVP(space),
			FutureGreenery: cityFutureGreeneryPotentialOnBoard(state.Board, space),
		}
		if !found ||
			estimate.Score > best.Score ||
			(estimate.Score == best.Score && estimate.CurrentVP > best.CurrentVP) ||
			(estimate.Score == best.Score && estimate.CurrentVP == best.CurrentVP && estimate.FutureGreenery > best.FutureGreenery) {
			best = estimate
			found = true
		}
	}
	return best, found
}

func standardCityCandidate(space *BoardSpace) bool {
	if space == nil || space.TileType != "" {
		return false
	}
	if space.SpaceType != "" && space.SpaceType != "land" {
		return false
	}
	return space.AdjacentMyCities+space.AdjacentOpponentCities == 0
}

func cityCurrentVP(space *BoardSpace) int {
	if space == nil {
		return 0
	}
	return space.AdjacentMyGreeneries + space.AdjacentOpponentGreeneries
}

func cityFutureGreeneryPotential(space *BoardSpace) int {
	if space == nil {
		return 0
	}
	return maxInt(0, space.AdjacentEmpty)
}

func cityFutureGreeneryPotentialOnBoard(board BoardAnalysis, space *BoardSpace) int {
	if space == nil || len(space.Adjacent) == 0 {
		return cityFutureGreeneryPotential(space)
	}
	count := 0
	for _, id := range space.Adjacent {
		if standardGreeneryCandidate(board.Space(id)) {
			count++
		}
	}
	return count
}

func standardGreeneryCandidate(space *BoardSpace) bool {
	if space == nil || space.TileType != "" {
		return false
	}
	return space.SpaceType == "" || space.SpaceType == "land"
}

func cityPlacementScore(space *BoardSpace, state *StateSnapshot) int {
	if space == nil {
		return 0
	}
	stage := "mid"
	if state != nil {
		stage = gameStage(state)
	}
	currentVP := cityCurrentVP(space)
	futureGreenery := cityFutureGreeneryPotential(space)
	if state != nil {
		futureGreenery = cityFutureGreeneryPotentialOnBoard(state.Board, space)
	}
	futureWeight := 22
	if stage == "early" {
		futureWeight = 26
	} else if stage == "late" {
		futureWeight = 14
	}
	score := currentVP*90 + minInt(futureGreenery, 4)*futureWeight + space.AdjacentOceans*12 + spaceBonusScore(space, "city", state)
	if currentVP >= 2 {
		score += 35
	}
	if currentVP >= 3 {
		score += 30
	}
	if currentVP == 0 {
		score -= 35
	}
	return score
}

func cityProjectPlacementScore(state *StateSnapshot) int {
	site, ok := bestCitySite(state)
	if !ok {
		return -60
	}
	score := 25 + site.Score/2
	if gameStage(state) == "late" {
		score += site.CurrentVP * 20
	}
	return score
}

func spaceBonusScore(space *BoardSpace, kind string, state *StateSnapshot) int {
	score := 0
	for _, bonus := range space.Bonus {
		switch bonus {
		case "card":
			score += 42
		case "plant":
			score += 28
		case "steel":
			score += 18
		case "titanium":
			score += 24
		case "heat":
			score += 12
		case "mc":
			score += 10
		case "energy", "energy-production":
			if kind == "city" || (state != nil && state.My.EnergyProd <= 0) {
				score += 28
			} else {
				score += 12
			}
		case "ocean":
			if state != nil && remainingOceanSteps(state) > 0 {
				score += 75 + terraformingPressure(state)/3
			} else {
				score += 20
			}
		case "temperature", "asteroid":
			if state != nil && remainingTemperatureSteps(state) > 0 {
				score += 70 + terraformingPressure(state)/3
			} else {
				score += 18
			}
		case "animal", "microbe", "science", "data", "delegate", "colony":
			score += 14
		}
	}
	return score
}

func selectedCardNames(a BotAction) []string {
	seen := map[string]bool{}
	out := []string{}
	if card := findString(a.Response, "card"); card != "" {
		seen[card] = true
		out = append(out, card)
	}
	for _, card := range findCards(a.Response) {
		if !seen[card] {
			seen[card] = true
			out = append(out, card)
		}
	}
	return out
}

func cardDetailsByName(titles []string) map[string]CardEval {
	out := map[string]CardEval{}
	for _, title := range titles {
		if detail, ok := parseCardEval(title); ok {
			out[detail.Name] = detail
		}
	}
	return out
}

func parseCardEval(title string) (CardEval, bool) {
	if !strings.HasPrefix(title, "card ") {
		return CardEval{}, false
	}
	body := strings.TrimPrefix(title, "card ")
	idx := strings.Index(body, ": type=")
	if idx < 0 {
		name := strings.TrimSpace(body)
		return CardEval{Name: name}, name != ""
	}
	detail := CardEval{Name: strings.TrimSpace(body[:idx])}
	rest := body[idx+2:]
	detail.Type = strings.ToLower(fieldToken(rest, "type"))
	detail.Cost = atoiDefault(fieldToken(rest, "cost"), 0)
	if tags := fieldToken(rest, "tags"); tags != "" {
		detail.Tags = strings.Split(tags, ",")
	}
	vp := fieldToken(rest, "vp")
	if vp == "special" {
		detail.SpecialVP = true
	} else if vp != "" {
		n, err := strconv.Atoi(vp)
		if err != nil {
			detail.SpecialVP = true
		} else {
			detail.VP = n
		}
	}
	detail.Action = strings.Contains(rest, " action=yes")
	if descIdx := strings.Index(rest, " desc="); descIdx >= 0 {
		detail.Desc = rest[descIdx+len(" desc="):]
	}
	return detail, detail.Name != ""
}

func fieldToken(s string, key string) string {
	marker := key + "="
	idx := strings.Index(s, marker)
	if idx < 0 {
		return ""
	}
	start := idx + len(marker)
	end := strings.IndexByte(s[start:], ' ')
	if end < 0 {
		return s[start:]
	}
	return s[start : start+end]
}

func isProjectCardType(t string) bool {
	switch strings.ToLower(t) {
	case "active", "automated", "event":
		return true
	default:
		return false
	}
}

func isStandardProject(card string) bool {
	switch strings.ToLower(card) {
	case "city", "greenery", "aquifer", "city:sp", "greenery:sp", "aquifer:sp", "asteroid:sp", "power plant:sp", "sell patents:sp":
		return true
	default:
		return strings.HasSuffix(strings.ToLower(card), ":sp")
	}
}

func cardHasTag(card CardEval, tag string) bool {
	for _, t := range card.Tags {
		if strings.EqualFold(strings.TrimSpace(t), tag) {
			return true
		}
	}
	return false
}

func requirementPenalty(text string, state *StateSnapshot) int {
	if !strings.Contains(text, "requires") || state == nil {
		return 0
	}
	if requirementImpossible(text, state) {
		return 220
	}
	stage := gameStage(state)
	penalty := 0
	if req, ok := oxygenRequirement(text); ok {
		gap := req - state.Oxygen
		if gap > 0 {
			penalty += gap * 12
			if stage == "early" && gap >= 6 {
				penalty += 45
			}
		}
	}
	if req, ok := oceanRequirement(text); ok {
		gap := req - state.Oceans
		if gap > 0 {
			penalty += gap * 14
			if stage == "early" && gap >= 4 {
				penalty += 45
			}
		}
	}
	if req, ok := temperatureRequirement(text); ok {
		gap := (req - state.Temperature) / 2
		if req > state.Temperature && gap < 1 {
			gap = 1
		}
		if gap > 0 {
			penalty += gap * 12
			if stage == "early" && gap >= 5 {
				penalty += 45
			}
		}
	}
	if req, ok := tagRequirement(text, "science"); ok {
		gap := req - state.My.Tags["science"]
		if gap > 0 {
			penalty += gap * 30
		}
	}
	if req, ok := cityRequirement(text); ok {
		gap := req - cityRequirementCount(text, state)
		if gap > 0 {
			penalty += gap * 45
			if stage == "early" {
				penalty += 25
			}
		}
	}
	if stage == "late" && penalty > 0 {
		penalty += 45
	}
	return penalty
}

func requirementImpossible(text string, state *StateSnapshot) bool {
	if !strings.Contains(text, "requires") || state == nil {
		return false
	}
	if strings.Contains(text, "max") || strings.Contains(text, "at most") || strings.Contains(text, "or less") || strings.Contains(text, "or lower") {
		if req, ok := oxygenRequirement(text); ok && state.Oxygen > req {
			return true
		}
		if req, ok := oceanRequirement(text); ok && state.Oceans > req {
			return true
		}
		if req, ok := temperatureRequirement(text); ok && state.Temperature > req {
			return true
		}
	}
	if gameStage(state) == "late" && state.RemainingGlobalStep <= 3 {
		if req, ok := oxygenRequirement(text); ok && req-state.Oxygen > state.RemainingGlobalStep {
			return true
		}
		if req, ok := oceanRequirement(text); ok && req-state.Oceans > state.RemainingGlobalStep {
			return true
		}
		if req, ok := temperatureRequirement(text); ok && req > state.Temperature && (req-state.Temperature)/2 > state.RemainingGlobalStep {
			return true
		}
	}
	return false
}

func productionRestrictionPenalty(text string, state *StateSnapshot) int {
	if state == nil {
		return 0
	}
	costs := productionCosts(text)
	if len(costs) == 0 {
		return 0
	}
	stage := gameStage(state)
	penalty := 0
	for resource, cost := range costs {
		have := productionLevel(state, resource)
		if have < cost {
			penalty += (cost-have)*95 + 45
			if stage != "early" {
				penalty += 35
			}
			continue
		}
		if have == cost && stage != "late" {
			penalty += 25
		}
	}
	return penalty
}

func productionEnablerBonus(card CardEval, state *StateSnapshot, offered []InitialCard) int {
	if state == nil {
		return 0
	}
	gains := productionGains(normalizeText(card.Name + " " + card.Desc))
	if len(gains) == 0 {
		return 0
	}
	best := 0
	for _, detail := range productionEnablerCandidates(card, state, offered) {
		text := normalizeText(detail.Name + " " + detail.Desc)
		for resource, cost := range productionCosts(text) {
			shortfall := cost - productionLevel(state, resource)
			if shortfall <= 0 {
				continue
			}
			if gains[resource] >= shortfall {
				best = maxInt(best, 95+maxInt(0, cardKeepValue(detail, state))/4)
			} else if gains[resource] > 0 {
				best = maxInt(best, 35+gains[resource]*20)
			}
		}
	}
	return best
}

func productionEnablerCandidates(card CardEval, state *StateSnapshot, offered []InitialCard) []CardEval {
	candidates := []CardEval{}
	for _, offeredCard := range offered {
		if offeredCard.Name == card.Name {
			continue
		}
		detail, ok := parseCardEval("card " + offeredCard.Detail)
		if !ok {
			detail = CardEval{Name: offeredCard.Name, Cost: offeredCard.Cost}
		}
		candidates = append(candidates, detail)
	}
	if state != nil {
		for _, detail := range state.Hand {
			if detail.Name != card.Name {
				candidates = append(candidates, detail)
			}
		}
	}
	return candidates
}

func productionCosts(text string) map[string]int {
	out := map[string]int{}
	for _, resource := range []string{"mc", "steel", "titanium", "plant", "energy", "heat"} {
		if n, ok := productionCost(text, resource); ok {
			out[resource] = n
		}
	}
	return out
}

func productionGains(text string) map[string]int {
	out := map[string]int{}
	for _, resource := range []string{"mc", "steel", "titanium", "plant", "energy", "heat"} {
		if n, ok := productionGain(text, resource); ok {
			out[resource] = n
		}
	}
	return out
}

func productionCost(text string, resource string) (int, bool) {
	for _, prefix := range []string{
		"decrease your " + productionTextResource(resource) + " production",
		"decrease " + productionTextResource(resource) + " production",
		"lose " + productionTextResource(resource) + " production",
	} {
		if n, ok := numberAfter(text, prefix); ok {
			return maxInt(1, n), true
		}
		if strings.Contains(text, prefix) {
			return 1, true
		}
	}
	if n, ok := numberBefore(text, " "+productionTextResource(resource)+" production"); ok && containsAny(text, "requires", "require") {
		return maxInt(1, n), true
	}
	return 0, false
}

func productionGain(text string, resource string) (int, bool) {
	for _, prefix := range []string{
		"increase your " + productionTextResource(resource) + " production",
		"increase " + productionTextResource(resource) + " production",
		"raise your " + productionTextResource(resource) + " production",
		"raise " + productionTextResource(resource) + " production",
	} {
		if n, ok := numberAfter(text, prefix); ok {
			return maxInt(1, n), true
		}
		if strings.Contains(text, prefix) {
			return 1, true
		}
	}
	return 0, false
}

func productionTextResource(resource string) string {
	switch resource {
	case "mc":
		return "mc"
	case "plant":
		return "plant"
	default:
		return resource
	}
}

func productionLevel(state *StateSnapshot, resource string) int {
	if state == nil {
		return 0
	}
	switch resource {
	case "mc":
		return state.My.MCProd
	case "steel":
		return state.My.SteelProd
	case "titanium":
		return state.My.TitaniumProd
	case "plant":
		return state.My.PlantProd
	case "energy":
		return state.My.EnergyProd
	case "heat":
		return state.My.HeatProd
	default:
		return 0
	}
}

func oxygenRequirement(text string) (int, bool) {
	return numberBeforeAny(text, "% oxygen", " oxygen")
}

func oceanRequirement(text string) (int, bool) {
	return numberBeforeAny(text, " ocean", " oceans")
}

func temperatureRequirement(text string) (int, bool) {
	return numberBeforeAny(text, " c", " degrees", " temperature")
}

func tagRequirement(text string, tag string) (int, bool) {
	return numberBeforeAny(text, " "+tag)
}

func cityRequirement(text string) (int, bool) {
	if !strings.Contains(text, "cit") {
		return 0, false
	}
	if n, ok := numberBeforeAny(text, " city", " cities"); ok {
		return n, true
	}
	return 0, false
}

func cityRequirementCount(text string, state *StateSnapshot) int {
	if state == nil {
		return 0
	}
	if containsAny(text, "you have", "your city", "your cities") {
		return state.My.Cities
	}
	total := 0
	for _, p := range state.Players {
		total += p.Cities
	}
	if total == 0 {
		total = state.My.Cities
	}
	return total
}

func numberBeforeAny(text string, markers ...string) (int, bool) {
	for _, marker := range markers {
		if n, ok := numberBefore(text, marker); ok {
			return n, true
		}
	}
	return 0, false
}

func numberBefore(text string, marker string) (int, bool) {
	idx := strings.Index(text, marker)
	if idx < 0 {
		return 0, false
	}
	i := idx - 1
	for i >= 0 && text[i] == ' ' {
		i--
	}
	end := i + 1
	for i >= 0 && ((text[i] >= '0' && text[i] <= '9') || text[i] == '-') {
		i--
	}
	if end != i+1 {
		n, err := strconv.Atoi(text[i+1 : end])
		return n, err == nil
	}
	i = end - 1
	for i >= 0 && ((text[i] >= 'a' && text[i] <= 'z') || text[i] == '-') {
		i--
	}
	if end == i+1 {
		return 0, false
	}
	return wordNumber(text[i+1 : end])
}

func wordNumber(word string) (int, bool) {
	switch strings.TrimSpace(word) {
	case "one", "a", "an":
		return 1, true
	case "two":
		return 2, true
	case "three":
		return 3, true
	case "four":
		return 4, true
	case "five":
		return 5, true
	case "six":
		return 6, true
	case "seven":
		return 7, true
	case "eight":
		return 8, true
	case "nine":
		return 9, true
	case "ten":
		return 10, true
	default:
		return 0, false
	}
}

func numberAfter(text string, marker string) (int, bool) {
	idx := strings.Index(text, marker)
	if idx < 0 {
		return 0, false
	}
	i := idx + len(marker)
	for i < len(text) && (text[i] == ' ' || text[i] == ':' || text[i] == '.') {
		i++
	}
	start := i
	for i < len(text) && text[i] >= '0' && text[i] <= '9' {
		i++
	}
	if i == start {
		return 0, false
	}
	n, err := strconv.Atoi(text[start:i])
	return n, err == nil
}

func isPureVP(text string, card CardEval) bool {
	if card.VP <= 0 && !card.SpecialVP {
		return false
	}
	return !containsAny(text, "production", "raise", "increase temperature", "oxygen", "ocean", "greenery", "draw", "discount", "gain", "add 1")
}

func normalizeText(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "m\u20ac", "mc")
	s = strings.ReplaceAll(s, "\u20ac", "c")
	return s
}

func containsAny(s string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(s, needle) {
			return true
		}
	}
	return false
}

func hasTerraformingText(text string) bool {
	return containsAny(text,
		"raise temperature", "increase temperature", "temperature 1 step", "temperature 2 steps",
		"raise oxygen", "increase oxygen", "oxygen 1 step", "place a greenery", "greenery tile",
		"ocean tile", "place an ocean", "add ocean", "terraforming rating", "raise your tr", "tr 1 step")
}

func hasEngineText(text string) bool {
	return containsAny(text,
		"mc production", "megacredit production", "credits production", "steel production", "titanium production",
		"plant production", "heat production", "energy production", "draw", "card into your hand",
		"cards into your hand", "discount", "cards cost", "less to play")
}

func atoiDefault(s string, d int) int {
	if s == "" {
		return d
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return d
	}
	return n
}

func findMap(v any, key string) map[string]any {
	switch x := v.(type) {
	case map[string]any:
		if m, ok := x[key].(map[string]any); ok {
			return m
		}
		for _, child := range x {
			if m := findMap(child, key); m != nil {
				return m
			}
		}
	case []any:
		for _, child := range x {
			if m := findMap(child, key); m != nil {
				return m
			}
		}
	}
	return nil
}

func stripZeroValues(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, child := range x {
			if f, ok := child.(float64); ok && f == 0 {
				continue
			}
			if i, ok := child.(int); ok && i == 0 {
				continue
			}
			out[k] = stripZeroValues(child)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, child := range x {
			out[i] = stripZeroValues(child)
		}
		return out
	default:
		return v
	}
}

func priority(a BotAction) int {
	text := strings.ToLower(pretty(a.Response) + " " + strings.Join(a.Titles, " "))
	if strings.Contains(text, "sell patents") {
		return 900
	}
	if isConvertHeatAction(text) || isConvertPlantsAction(text) {
		return 24
	}
	if strings.Contains(text, `"type":"initialcards"`) {
		return 5
	}
	if strings.Contains(text, "milestone") {
		return 10
	}
	if strings.Contains(text, `"type":"card"`) && cardChoicePrompt(text) {
		return 15
	}
	if strings.Contains(text, `"type":"projectcard"`) {
		card := strings.ToLower(findString(a.Response, "card"))
		switch card {
		case "city":
			return 30
		case "greenery":
			return 31
		case "aquifer":
			return 32
		case "asteroid:sp":
			return 33
		case "power plant:sp":
			return 34
		}
		if !strings.HasSuffix(card, ":sp") && card != "aquifer" {
			return 20
		}
		return 39
	}
	if strings.Contains(text, "action") {
		return 40
	}
	if strings.Contains(text, "award") {
		return 50
	}
	if strings.Contains(text, "pass") {
		return 800
	}
	return 100
}

func cardChoicePrompt(text string) bool {
	for _, needle := range []string{
		"select corporation", "select prelude", "select project cards", "select project card",
		"draft", "research", "buy cards", "choose cards", "keep", "discard",
	} {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func findString(v any, key string) string {
	switch x := v.(type) {
	case map[string]any:
		if s, ok := x[key].(string); ok {
			return s
		}
		for _, child := range x {
			if s := findString(child, key); s != "" {
				return s
			}
		}
	case []any:
		for _, child := range x {
			if s := findString(child, key); s != "" {
				return s
			}
		}
	}
	return ""
}
func findCards(v any) []string {
	out := []string{}
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, child := range x {
				if k == "cards" {
					if arr, ok := child.([]any); ok {
						for _, c := range arr {
							out = append(out, fmt.Sprint(c))
						}
					}
				}
				walk(child)
			}
		case []any:
			for _, child := range x {
				walk(child)
			}
		}
	}
	walk(v)
	return out
}

func aiResponseJSON(s string) ([]byte, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil, fmt.Errorf("empty response")
	}
	if strings.HasPrefix(trimmed, "{") {
		return []byte(trimmed), nil
	}
	start := strings.IndexByte(trimmed, '{')
	end := strings.LastIndexByte(trimmed, '}')
	if start < 0 || end < start {
		return nil, fmt.Errorf("response does not contain a JSON object")
	}
	return []byte(trimmed[start : end+1]), nil
}
func parseChoice(s string) (int, string, string, error) {
	var obj struct {
		Choice int    `json:"choice"`
		Reason string `json:"reason"`
		Note   string `json:"note"`
	}
	body, err := aiResponseJSON(s)
	if err != nil {
		return 0, "", "", fmt.Errorf("choice response is not valid JSON: %w", err)
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		return 0, "", "", fmt.Errorf("choice response is not valid JSON: %w", err)
	}
	if strings.TrimSpace(obj.Reason) == "" {
		obj.Reason = "AI provided no reason."
	}
	return obj.Choice, obj.Reason, obj.Note, nil
}

func parseInitialCardChoice(s string, groups []InitialCardGroup) ([][]int, string, string, error) {
	var obj struct {
		Selections [][]int `json:"selections"`
		Reason     string  `json:"reason"`
		Note       string  `json:"note"`
	}
	body, err := aiResponseJSON(s)
	if err != nil {
		return nil, "", "", fmt.Errorf("initial card response is not valid JSON: %w", err)
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil, "", "", fmt.Errorf("initial card response is not valid JSON: %w", err)
	}
	if strings.TrimSpace(obj.Reason) == "" {
		obj.Reason = "AI provided no reason."
	}
	if len(obj.Selections) != len(groups) {
		return nil, "", "", fmt.Errorf("initial card response has %d groups, expected %d", len(obj.Selections), len(groups))
	}
	for groupIdx, selected := range obj.Selections {
		group := groups[groupIdx]
		if len(selected) < group.Min || len(selected) > group.Max {
			return nil, "", "", fmt.Errorf("group %d selected %d cards, expected %d-%d", groupIdx, len(selected), group.Min, group.Max)
		}
		seen := map[int]bool{}
		for _, idx := range selected {
			if idx < 0 || idx >= len(group.Cards) {
				return nil, "", "", fmt.Errorf("group %d selected card index %d out of range 0-%d", groupIdx, idx, len(group.Cards)-1)
			}
			if seen[idx] {
				return nil, "", "", fmt.Errorf("group %d selected card index %d more than once", groupIdx, idx)
			}
			seen[idx] = true
		}
	}
	return obj.Selections, obj.Reason, obj.Note, nil
}

func parseCardSelection(s string, group InitialCardGroup) ([]int, string, string, error) {
	var obj struct {
		Selected []int  `json:"selected"`
		Reason   string `json:"reason"`
		Note     string `json:"note"`
	}
	body, err := aiResponseJSON(s)
	if err != nil {
		return nil, "", "", fmt.Errorf("card selection response is not valid JSON: %w", err)
	}
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil, "", "", fmt.Errorf("card selection response is not valid JSON: %w", err)
	}
	if strings.TrimSpace(obj.Reason) == "" {
		obj.Reason = "AI provided no reason."
	}
	if len(obj.Selected) < group.Min || len(obj.Selected) > group.Max {
		return nil, "", "", fmt.Errorf("selected %d cards, expected %d-%d", len(obj.Selected), group.Min, group.Max)
	}
	seen := map[int]bool{}
	for _, idx := range obj.Selected {
		if idx < 0 || idx >= len(group.Cards) {
			return nil, "", "", fmt.Errorf("selected card index %d out of range 0-%d", idx, len(group.Cards)-1)
		}
		if seen[idx] {
			return nil, "", "", fmt.Errorf("selected card index %d more than once", idx)
		}
		seen[idx] = true
	}
	return obj.Selected, obj.Reason, obj.Note, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func containsInt(values []int, needle int) bool {
	for _, value := range values {
		if value == needle {
			return true
		}
	}
	return false
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
func getenv(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func (b *Bot) Post(resp map[string]any) error {
	body, _ := json.Marshal(resp)
	u := fmt.Sprintf("%s/player/input?id=%s", b.baseURL, url.QueryEscape(b.playerID))
	req, err := http.NewRequest(http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-TM-Bot-Decision", "1")
	if b.strategy == StrategyAI && b.ai != nil {
		setEncodedHeader(req, "X-TM-Bot-AI-Reason", b.ai.lastReason)
		setEncodedHeader(req, "X-TM-Bot-AI-Reasoning", b.ai.lastReasoning)
		setEncodedHeader(req, "X-TM-Bot-AI-Note", b.ai.lastNote)
	}
	res, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		body, _ := io.ReadAll(res.Body)
		return fmt.Errorf("POST %s: %s", res.Status, string(body))
	}
	return nil
}
func pretty(v any) string { b, _ := json.Marshal(v); return string(b) }

func setEncodedHeader(req *http.Request, key string, value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		return
	}
	req.Header.Set(key, base64.StdEncoding.EncodeToString([]byte(truncate(value, 900))))
}
