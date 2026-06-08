package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"regexp"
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

type Bot struct {
	baseURL, playerID string
	client            *http.Client
	rng               *rand.Rand
	strategy          Strategy
	ai                *AIChooser
}

type BotAction struct {
	Response map[string]any `json:"response"`
	Titles   []string       `json:"titles"`
}
type ActionsModel struct {
	ID         string         `json:"id"`
	RunID      any            `json:"runId"`
	WaitingFor map[string]any `json:"waitingFor"`
	Actions    []BotAction    `json:"actions"`
}

type AIChooser struct {
	client     *openrouter.Client
	model      string
	maxOptions int
	debug      bool
	timeout    time.Duration
	retries    int
}

func main() {
	playerURL := flag.String("url", "", "Terraforming Mars player URL, e.g. http://localhost:8080/player?id=...")
	poll := flag.Duration("poll", 2*time.Second, "poll interval")
	seed := flag.Int64("seed", time.Now().UnixNano(), "random seed")
	strategy := flag.String("strategy", "priority", "strategy: priority, random, ai")
	model := flag.String("model", getenv("OPENROUTER_MODEL", "openai/gpt-4o-mini"), "OpenRouter model for -strategy ai")
	maxAIOptions := flag.Int("ai-options", 80, "maximum options sent to AI after priority prefiltering")
	debugAI := flag.Bool("debug-ai", false, "log OpenRouter prompts and raw responses")
	aiTimeout := flag.Duration("ai-timeout", 30*time.Second, "timeout per OpenRouter request")
	aiRetries := flag.Int("ai-retries", 2, "OpenRouter retries after the first failed attempt")
	flag.Parse()
	if *playerURL == "" {
		log.Fatal("missing -url")
	}
	bot, err := NewBot(*playerURL, *seed, Strategy(*strategy), *model, *maxAIOptions, *debugAI, *aiTimeout, *aiRetries)
	if err != nil {
		log.Fatal(err)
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
		}
		time.Sleep(*poll)
	}
}

func NewBot(playerURL string, seed int64, strategy Strategy, model string, maxAIOptions int, debugAI bool, aiTimeout time.Duration, aiRetries int) (*Bot, error) {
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
		bot.ai = &AIChooser{client: openrouter.NewClient(key, openrouter.WithXTitle("Terraforming Mars Bot")), model: model, maxOptions: maxAIOptions, debug: debugAI, timeout: aiTimeout, retries: aiRetries}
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

func (b *Bot) FetchStateSummary() string {
	u := fmt.Sprintf("%s/api/bot/player?id=%s", b.baseURL, url.QueryEscape(b.playerID))
	res, err := b.client.Get(u)
	if err != nil {
		return "state unavailable"
	}
	defer res.Body.Close()
	var d map[string]any
	if json.NewDecoder(res.Body).Decode(&d) != nil {
		return "state unavailable"
	}
	p, _ := d["thisPlayer"].(map[string]any)
	g, _ := d["game"].(map[string]any)
	cards := []string{}
	if hand, ok := d["cardsInHand"].([]any); ok {
		for i, c := range hand {
			if i >= 12 {
				break
			}
			if m, ok := c.(map[string]any); ok {
				cards = append(cards, fmt.Sprint(m["name"]))
			}
		}
	}
	color := fmt.Sprint(p["color"])
	return fmt.Sprintf("gen=%v phase=%v temp=%v oxy=%v oceans=%v player=%v TR=%v MC=%v steel=%v tit=%v plants=%v energy=%v heat=%v prod(MC/plants/heat)=%v/%v/%v hand=%v milestones=%v awards=%v played=%v board=%v",
		g["generation"], g["phase"], g["temperature"], g["oxygenLevel"], g["oceans"], color, p["terraformRating"], p["megacredits"], p["steel"], p["titanium"], p["plants"], p["energy"], p["heat"], p["megacreditProduction"], p["plantProduction"], p["heatProduction"], strings.Join(cards, ", "), milestonesSummary(g, color), awardsSummary(g, color), tableauSummary(d, color), boardSummary(g, color))
}

func (b *Bot) Choose(actions []BotAction) BotAction {
	switch b.strategy {
	case StrategyRandom:
		return actions[b.rng.Intn(len(actions))]
	case StrategyAI:
		if a, err := b.ai.Choose(context.Background(), b.FetchStateSummary(), actions); err == nil {
			return a
		}
		log.Printf("AI failed; falling back to priority")
	}
	return choosePriority(actions, b.rng)
}

func choosePriority(actions []BotAction, rng *rand.Rand) BotAction {
	best := 999
	short := make([]BotAction, 0, len(actions))
	for _, a := range actions {
		p := priority(a)
		if p < best {
			best, short = p, []BotAction{a}
		} else if p == best {
			short = append(short, a)
		}
	}
	return short[rng.Intn(len(short))]
}

func (ai *AIChooser) Choose(ctx context.Context, state string, actions []BotAction) (BotAction, error) {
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

func (ai *AIChooser) chooseOnce(ctx context.Context, state string, actions []BotAction) (BotAction, error) {
	candidates := prefilter(actions, ai.maxOptions)
	cardInfo := cardInfoSection(candidates)
	lines := make([]string, len(candidates))
	for i, a := range candidates {
		lines[i] = fmt.Sprintf("%d: p%d %s", i, priority(a), actionSummary(a))
	}
	prompt := "Game: Terraforming Mars. Score VP by raising global parameters, placing tiles, playing cards, milestones/awards. Milestones cost 8 MC for 5 VP; buy claimable milestones early before others. Awards cost MC and pay VP at game end; fund when you rank well or expect to. Prefer milestones, strong cards/engines, terraforming, then awards. Payment: prefer spending steel/titanium/heat/plants/card resources when legal instead of MC; preserve MC flexibility. Consider played cards: your tableau shows your engine/actions/tags; opponent tableau shows threats, milestones/award competition, and global effects. For placement: greeneries next to own cities; cities next to many greeneries and oceans; generally prefer adjacency to oceans and useful bonuses. Board hints use c=adjacent own cities, oC=opponent cities, g=own greeneries. Avoid Sell Patents unless no useful action. Choose exactly one legal option. Reply JSON only: {\"choice\":N,\"reason\":\"brief reason\"}. N is the option index shown below, 0-based.\nState: " + state + cardInfo + "\nOptions:\n" + strings.Join(lines, "\n")
	if ai.debug {
		log.Printf("AI prompt:\n%s", prompt)
	}
	resp, err := ai.client.CreateChatCompletion(ctx, openrouter.ChatCompletionRequest{
		Model:       ai.model,
		Temperature: 0.1,
		MaxTokens:   32,
		ResponseFormat: &openrouter.ChatCompletionResponseFormat{
			Type: openrouter.ChatCompletionResponseFormatTypeJSONObject,
		},
		Messages: []openrouter.ChatCompletionMessage{openrouter.UserMessage(prompt)},
	})
	if err != nil {
		return BotAction{}, err
	}
	raw := resp.Choices[0].Message.Content.Text
	if ai.debug {
		log.Printf("AI raw response: %s", raw)
	}
	idx, reason, err := parseChoice(raw)
	if err != nil {
		healCtx, cancel := context.WithTimeout(ctx, ai.timeout)
		defer cancel()
		idx, reason, err = ai.healChoice(healCtx, raw, len(candidates))
		if err != nil {
			return BotAction{}, err
		}
	}
	if idx < 0 || idx >= len(candidates) {
		return BotAction{}, fmt.Errorf("AI choice %d out of range", idx)
	}
	log.Printf("AI chose option %d/%d: %s", idx, len(candidates), reason)
	return candidates[idx], nil
}

func (ai *AIChooser) healChoice(ctx context.Context, raw string, optionCount int) (int, string, error) {
	prompt := fmt.Sprintf("Extract/fix the selected option index and reason from this model response. Return JSON only as {\"choice\":N,\"reason\":\"brief reason\"}, where N is an integer from 0 to %d. Response: %q", optionCount-1, raw)
	if ai.debug {
		log.Printf("AI healing prompt: %s", prompt)
	}
	resp, err := ai.client.CreateChatCompletion(ctx, openrouter.ChatCompletionRequest{
		Model:       ai.model,
		Temperature: 0,
		MaxTokens:   32,
		ResponseFormat: &openrouter.ChatCompletionResponseFormat{
			Type: openrouter.ChatCompletionResponseFormatTypeJSONObject,
		},
		Messages: []openrouter.ChatCompletionMessage{openrouter.UserMessage(prompt)},
	})
	if err != nil {
		return 0, "", err
	}
	raw2 := resp.Choices[0].Message.Content.Text
	if ai.debug {
		log.Printf("AI healing raw response: %s", raw2)
	}
	return parseChoice(raw2)
}

func prefilter(actions []BotAction, limit int) []BotAction {
	if limit <= 0 || len(actions) <= limit {
		return actions
	}
	copyActions := append([]BotAction(nil), actions...)
	sort.SliceStable(copyActions, func(i, j int) bool { return priority(copyActions[i]) < priority(copyActions[j]) })
	return copyActions[:limit]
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

func milestonesSummary(game map[string]any, myColor string) string {
	items, _ := game["milestones"].([]any)
	parts := []string{}
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := fmt.Sprint(m["name"])
		claimed := fmt.Sprint(m["color"])
		if claimed != "<nil>" && claimed != "" {
			parts = append(parts, fmt.Sprintf("%s:claimed:%s", name, claimed))
			continue
		}
		mine, bestOther := "?", "?"
		claimable := false
		if scores, ok := m["scores"].([]any); ok {
			best := -1
			for _, s := range scores {
				sm, ok := s.(map[string]any)
				if !ok {
					continue
				}
				score := int(num(sm["score"]))
				color := fmt.Sprint(sm["color"])
				if color == myColor {
					mine = fmt.Sprint(score)
					if sm["claimable"] == true {
						claimable = true
					}
				} else if score > best {
					best = score
					bestOther = fmt.Sprint(score)
				}
			}
		}
		flag := ""
		if claimable {
			flag = ":CLAIMABLE"
		}
		parts = append(parts, fmt.Sprintf("%s:me%s/bestOther%s%s", name, mine, bestOther, flag))
	}
	return strings.Join(parts, ";")
}

func awardsSummary(game map[string]any, myColor string) string {
	items, _ := game["awards"].([]any)
	parts := []string{}
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := fmt.Sprint(m["name"])
		funded := fmt.Sprint(m["color"])
		mine, best, rank := "?", -1, 1
		if scores, ok := m["scores"].([]any); ok {
			myScore := -1
			for _, s := range scores {
				sm, ok := s.(map[string]any)
				if !ok {
					continue
				}
				score := int(num(sm["score"]))
				if score > best {
					best = score
				}
				if fmt.Sprint(sm["color"]) == myColor {
					myScore = score
					mine = fmt.Sprint(score)
				}
			}
			for _, s := range scores {
				sm, ok := s.(map[string]any)
				if ok && int(num(sm["score"])) > myScore {
					rank++
				}
			}
		}
		status := "open"
		if funded != "<nil>" && funded != "" {
			status = "funded:" + funded
		}
		parts = append(parts, fmt.Sprintf("%s:%s:me%s/best%d/rank%d", name, status, mine, best, rank))
	}
	return strings.Join(parts, ";")
}

func boardSummary(game map[string]any, myColor string) string {
	spacesRaw, _ := game["spaces"].([]any)
	spaces := make([]map[string]any, 0, len(spacesRaw))
	for _, s := range spacesRaw {
		if m, ok := s.(map[string]any); ok && num(m["x"]) >= 0 {
			spaces = append(spaces, m)
		}
	}
	parts := []string{}
	for _, s := range spaces {
		if s["tileType"] != nil {
			continue
		}
		myCity, oppCity, myGreen, ocean := 0, 0, 0, 0
		for _, n := range spaces {
			if !adjacent(s, n) {
				continue
			}
			tile := strings.ToLower(fmt.Sprint(n["tileType"]))
			color := fmt.Sprint(n["color"])
			switch tile {
			case "city", "capital", "city/greenery":
				if color == myColor {
					myCity++
				} else if color != "<nil>" && color != "" {
					oppCity++
				}
			case "greenery":
				if color == myColor {
					myGreen++
				}
			case "ocean":
				ocean++
			}
		}
		if myCity+oppCity+myGreen+ocean > 0 {
			parts = append(parts, fmt.Sprintf("%v:c%d/oC%d/g%d/ocean%d/bonus%v", s["id"], myCity, oppCity, myGreen, ocean, s["bonus"]))
		}
	}
	if len(parts) > 70 {
		parts = parts[:70]
	}
	return strings.Join(parts, ";")
}

func adjacent(a, b map[string]any) bool {
	if fmt.Sprint(a["id"]) == fmt.Sprint(b["id"]) {
		return false
	}
	dx := abs(num(a["x"]) - num(b["x"]))
	dy := abs(num(a["y"]) - num(b["y"]))
	return (dy == 0 && dx == 1) || (dy == 1 && dx <= 1)
}

func num(v any) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return 0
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
			if strings.HasPrefix(title, "card ") && !seen[title] {
				seen[title] = true
				lines = append(lines, title)
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "\nCards:\n" + strings.Join(lines, "\n")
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

func actionSummary(a BotAction) string {
	t := strings.Join(nonCardTitles(a.Titles), " > ")
	card := findString(a.Response, "card")
	cards := findCards(a.Response)
	if card != "" {
		return strings.TrimSpace(t + " card=" + card + paymentSummary(a.Response))
	}
	if len(cards) > 0 {
		return strings.TrimSpace(t + " cards=" + strings.Join(cards, ","))
	}
	return strings.TrimSpace(t + " " + truncate(pretty(stripZeroValues(a.Response)), 160))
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
	if strings.Contains(text, "milestone") {
		return 10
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
func parseChoice(s string) (int, string, error) {
	var obj struct {
		Choice int    `json:"choice"`
		Reason string `json:"reason"`
	}
	if json.Unmarshal([]byte(s), &obj) == nil {
		return obj.Choice, obj.Reason, nil
	}
	re := regexp.MustCompile(`\d+`)
	m := re.FindString(s)
	if m == "" {
		return 0, "", fmt.Errorf("no choice in %q", s)
	}
	idx, err := strconv.Atoi(m)
	return idx, "parsed from non-JSON response", err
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
	res, err := b.client.Post(u, "application/json", bytes.NewReader(body))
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
