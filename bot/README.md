# Terraforming Mars random bot

A rudimentary Go bot that plays from a player URL.

```bash
cd bot
go run . -url 'http://localhost:8080/player?id=PLAYER_ID'
```

The game server exposes `GET /api/bot/actions?id=...` for complete legal bot actions. The player id in the player URL is treated as the bot secret, mirroring the existing `/player/input` behavior.

The bot polls for legal actions, chooses the best action by a simple priority strategy, and posts that complete response unchanged to `/player/input`.

Current priorities: milestones, non-standard project cards, standard projects (City, Greenery, Aquifer, Asteroid, Power Plant), card actions, awards. Sell Patents is deliberately deprioritized.

This is intentionally small and extensible: replace `priority` / `Choose` with a richer strategy implementation as the bot becomes smarter.
