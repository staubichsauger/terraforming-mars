package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Bot struct {
	baseURL, playerID string
	client            *http.Client
	rng               *rand.Rand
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

func main() {
	playerURL := flag.String("url", "", "Terraforming Mars player URL, e.g. http://localhost:8080/player?id=...")
	poll := flag.Duration("poll", 2*time.Second, "poll interval")
	seed := flag.Int64("seed", time.Now().UnixNano(), "random seed")
	flag.Parse()
	if *playerURL == "" {
		log.Fatal("missing -url")
	}
	bot, err := NewBot(*playerURL, *seed)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("bot connected for player %s at %s", bot.playerID, bot.baseURL)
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
			log.Printf("playing priority %d of %d legal actions: %s titles=%v", priority(action), len(actions.Actions), pretty(resp), action.Titles)
			if err := bot.Post(resp); err != nil {
				log.Printf("post failed: %v", err)
			}
		}
		time.Sleep(*poll)
	}
}

func NewBot(playerURL string, seed int64) (*Bot, error) {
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
	return &Bot{baseURL: strings.TrimRight(base.String(), "/"), playerID: id, client: &http.Client{Timeout: 20 * time.Second}, rng: rand.New(rand.NewSource(seed))}, nil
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

func (b *Bot) Choose(actions []BotAction) BotAction {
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
	return short[b.rng.Intn(len(short))]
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
