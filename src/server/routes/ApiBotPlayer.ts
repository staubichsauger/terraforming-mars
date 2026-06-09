import * as responses from '../server/responses';
import {isPlayerId} from '../../common/Types';
import {Server} from '../models/ServerModel';
import {Handler} from './Handler';
import {Context} from './IHandler';
import {Request} from '../Request';
import {Response} from '../Response';
import {ICard, isIActionCard} from '../cards/ICard';
import {CardModel} from '../../common/models/CardModel';

type BotCardModel = CardModel & {
  botCardDetail?: string;
};

/**
 * API endpoint intended for external bots.
 *
 * A player URL already contains the secret player id. This endpoint mirrors
 * /api/player but intentionally does not require the browser login/session that
 * protects the human UI endpoint.
 */
export class ApiBotPlayer extends Handler {
  public static readonly INSTANCE = new ApiBotPlayer();

  private constructor() {
    super();
  }

  public override async get(req: Request, res: Response, ctx: Context): Promise<void> {
    const playerId = ctx.url.searchParams.get('id');
    if (playerId === null) {
      responses.badRequest(req, res, 'missing id parameter');
      return;
    }
    if (!isPlayerId(playerId)) {
      responses.badRequest(req, res, 'invalid player id');
      return;
    }
    const game = await ctx.gameLoader.getGame(playerId);
    if (game === undefined) {
      responses.notFound(req, res);
      return;
    }
    try {
      const player = game.getPlayerById(playerId);
      ctx.ipTracker.addParticipant(playerId, ctx.ip);
      const model = Server.getPlayerModel(player) as ReturnType<typeof Server.getPlayerModel> & {botTableau?: Array<{color: string, cards: Array<string>}>, cardsInHand: ReadonlyArray<BotCardModel>};
      model.cardsInHand = model.cardsInHand.map((card, index): BotCardModel => {
        const sourceCard = player.cardsInHand[index];
        return {
          ...card,
          botCardDetail: sourceCard === undefined ? undefined : compactCardDetail(sourceCard),
        };
      });
      model.botTableau = game.playersInGenerationOrder.map((p) => ({
        color: p.color,
        cards: Array.from(p.tableau).map(compactCardDetail),
      }));
      responses.writeJson(res, ctx, model);
    } catch (err) {
      console.warn(`unable to find bot player ${playerId}`, err);
      responses.notFound(req, res);
      return;
    }
  }
}

function compactCardDetail(card: ICard): string {
  const cost = 'cost' in card ? (card as {cost?: number}).cost : undefined;
  const desc = compactCardRulesText(card);
  const vp = card.victoryPoints === undefined ? '' : ` vp=${card.victoryPoints}`;
  const action = isIActionCard(card) ? ' action=yes' : '';
  const tags = card.tags.length === 0 ? '' : ` tags=${card.tags.join(',')}`;
  return `${card.name}: type=${card.type}${cost === undefined ? '' : ` cost=${cost}`}${tags}${vp}${action}${desc === '' ? '' : ` desc=${truncate(desc, 260)}`}`;
}

function compactCardRulesText(card: ICard): string {
  const parts: Array<string> = [];
  if (typeof card.metadata.description === 'string') {
    parts.push(card.metadata.description);
  }
  for (const text of renderDescriptions(card.metadata.renderData)) {
    if (!parts.includes(text)) {
      parts.push(text);
    }
  }
  return parts.join(' ');
}

function renderDescriptions(value: unknown): Array<string> {
  const out: Array<string> = [];
  const walk = (item: unknown) => {
    if (typeof item === 'string') {
      const text = item.trim();
      if (text.startsWith('Action:') || text.startsWith('Effect:')) {
        out.push(text);
      }
      return;
    }
    if (Array.isArray(item)) {
      item.forEach(walk);
      return;
    }
    if (item !== null && typeof item === 'object') {
      const rows = (item as {rows?: unknown}).rows;
      if (rows !== undefined) {
        walk(rows);
      }
    }
  };
  walk(value);
  return Array.from(new Set(out));
}

function truncate(s: string, max: number): string {
  return s.length <= max ? s : s.substring(0, max) + '...';
}
