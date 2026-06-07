import * as responses from '../server/responses';
import {isPlayerId} from '../../common/Types';
import {Server} from '../models/ServerModel';
import {Handler} from './Handler';
import {Context} from './IHandler';
import {Request} from '../Request';
import {Response} from '../Response';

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
      responses.writeJson(res, ctx, Server.getPlayerModel(player));
    } catch (err) {
      console.warn(`unable to find bot player ${playerId}`, err);
      responses.notFound(req, res);
      return;
    }
  }
}
