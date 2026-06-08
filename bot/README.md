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

# Ask reasoning-capable OpenRouter models to use a reasoning effort level:
go run . -strategy ai -model 'openai/o4-mini' -reasoning-effort high -url 'http://localhost:8080/player?id=PLAYER_ID'

# Structured-output compatibility. auto tries strict schema, then relaxed schema, then JSON object mode:
go run . -strategy ai -model 'openai/gpt-5.4-mini' -structured-output auto -url 'http://localhost:8080/player?id=PLAYER_ID'
# Add a higher-priority personality/soul system prompt from a file:
go run . -strategy ai -personality ./personalities/aggressive.md -url 'http://localhost:8080/player?id=PLAYER_ID'

# Log prompt variables/raw responses, compatible-model reasoning traces, and reasoning token usage:
go run . -strategy ai -debug-ai -ai-timeout 30s -ai-retries 2 -url 'http://localhost:8080/player?id=PLAYER_ID'

# Keep normal logs on the console, but write AI debug output to a file:
go run . -strategy ai -debug-to-log ai-debug.log -url 'http://localhost:8080/player?id=PLAYER_ID'
```

The game server exposes `GET /api/bot/actions?id=...` for complete legal bot actions. The player id in the player URL is treated as the bot secret, mirroring the existing `/player/input` behavior.

The bot polls for legal actions and posts one complete response unchanged to `/player/input`.

Strategies:

- `priority` (default): deterministic heuristic fallback. It still uses coarse priorities, but now scores card selection, card play, payments, standard projects, blue actions, awards, milestones, and placement timing from the current game state.
- `random`: random legal action.
- `ai`: sends a strategy prompt, compact game state, card details, and heuristically prefiltered legal options to OpenRouter. The model returns `{ "choice": N, "reason": "brief reason", "note": "next-iteration memory" }` using OpenRouter structured outputs with a strict JSON schema and the `response-healing` plugin.

AI context includes game stage, remaining terraforming steps, all public player economies/tags/resources, private hand/dealt/drafted cards, milestones, awards, played tableaus, board placement hints, and the previous AI note when present. Option lines include `p` for coarse priority and `h` for a local heuristic score; higher `h` usually means stronger timing/value.

`-personality path/to/file` reads a personality prompt at startup and sends it as a system message for AI requests. If omitted, no personality prompt is sent. Personality instructions have priority over the default game description and strategy guidance in the normal prompt.

Card-picking prompts are handled directly from the `waitingFor` card list by index. The server does not expand top-level card selections or initial setup into cross-product action lists, which keeps large setup/research prompts bounded.

`-reasoning-effort` passes OpenRouter's `reasoning.effort` option for models that support reasoning tokens. Valid values are `xhigh`, `high`, `medium`, `low`, `minimal`, and `none`. Leave it unset for the model/provider default.

When `-debug-ai` or `-debug-to-log` is enabled, the bot also logs reasoning fields returned by compatible OpenRouter models (`reasoning`, `reasoning_content`, and `reasoning_details`) plus reported reasoning token usage. Models that do not return those fields simply have nothing extra to log.

`-structured-output` controls OpenRouter JSON enforcement. The default `auto` starts with strict JSON schema and `provider.require_parameters`. Retries keep the same structured-output mode; if a lower mode has previously succeeded, future prompts start from that mode. Use `strict`, `relaxed`, `json`, or `off` to force a single mode.

This is intentionally small and extensible: replace `strategicScore`, `Choose`, or the AI prompt with richer strategy implementations as the bot becomes smarter.
