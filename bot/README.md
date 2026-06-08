# Terraforming Mars bot

A rudimentary Go bot that plays from a player URL.

```bash
cd bot
go run . -url 'http://localhost:8080/player?id=PLAYER_ID'
```

AI mode uses OpenRouter via `github.com/revrost/go-openrouter`:

```bash
export OPENROUTER_API_KEY='...'
go run . -strategy ai -model 'openai/gpt-4o-mini' -url 'http://localhost:8080/player?id=PLAYER_ID'

# Log prompts/raw responses, with request timeout/retries:
go run . -strategy ai -debug-ai -ai-timeout 30s -ai-retries 2 -url 'http://localhost:8080/player?id=PLAYER_ID'
```

The game server exposes `GET /api/bot/actions?id=...` for complete legal bot actions. The player id in the player URL is treated as the bot secret, mirroring the existing `/player/input` behavior.

The bot polls for legal actions and posts one complete response unchanged to `/player/input`.

Strategies:

- `priority` (default): milestones, non-standard project cards, standard projects (City, Greenery, Aquifer, Asteroid, Power Plant), card actions, awards. Sell Patents is deliberately deprioritized.
- `random`: random legal action.
- `ai`: sends a brief rules summary, compact game state, and prefiltered legal options to OpenRouter. The model returns `{ "choice": N, "reason": "brief reason" }`. JSON response format is requested, and malformed responses get one repair/healing call.

This is intentionally small and extensible: replace `priority`, `Choose`, or the AI prompt with richer strategy implementations as the bot becomes smarter.
