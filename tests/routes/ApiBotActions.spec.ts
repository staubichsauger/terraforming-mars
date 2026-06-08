import {expect} from 'chai';
import {Phase} from '../../src/common/Phase';
import {MAX_TEMPERATURE} from '../../src/common/constants';
import {CardName} from '../../src/common/cards/CardName';
import {Payment} from '../../src/common/inputs/Payment';
import {PartyName} from '../../src/common/turmoil/PartyName';
import {ApiBotActions, BotActionsModel} from '../../src/server/routes/ApiBotActions';
import {Mine} from '../../src/server/cards/base/Mine';
import {VestaShipyard} from '../../src/server/cards/base/VestaShipyard';
import {testGame} from '../TestGame';
import {setRulingParty, setTemperature} from '../TestingUtils';
import {MockResponse} from './HttpMocks';
import {RouteTestScaffolding} from './RouteTestScaffolding';

type ProjectCardResponse = {
  type: 'projectCard';
  card: CardName;
  payment: Payment;
};

function projectCardResponses(response: unknown): Array<ProjectCardResponse> {
  if (response === null || typeof response !== 'object') {
    return [];
  }
  const typed = response as {
    type?: string;
    response?: unknown;
    responses?: ReadonlyArray<unknown>;
  };
  if (typed.type === 'projectCard') {
    return [typed as ProjectCardResponse];
  }
  if (typed.type === 'or') {
    return projectCardResponses(typed.response);
  }
  if (typed.type === 'and' && Array.isArray(typed.responses)) {
    return typed.responses.flatMap(projectCardResponses);
  }
  return [];
}

describe('ApiBotActions', () => {
  let scaffolding: RouteTestScaffolding;
  let res: MockResponse;

  beforeEach(() => {
    scaffolding = new RouteTestScaffolding();
    res = new MockResponse();
  });

  async function fetchActions(playerId: string): Promise<BotActionsModel> {
    scaffolding.url = '/api/bot/actions?id=' + playerId;
    await scaffolding.get(ApiBotActions.INSTANCE, res);
    return JSON.parse(res.content);
  }

  it('includes convert heat before temperature is maxed out', async () => {
    const [game, player] = testGame(1);
    await scaffolding.ctx.gameLoader.add(game);

    player.heat = 8;
    game.phase = Phase.ACTION;
    player.takeAction();

    const response = await fetchActions(player.id);

    expect(response.actions.some((action) => action.titles.includes('Convert 8 heat into temperature'))).is.true;
  });

  it('includes project card payments using steel and titanium', async () => {
    const [game, player] = testGame(1);
    await scaffolding.ctx.gameLoader.add(game);

    player.cardsInHand.push(new Mine(), new VestaShipyard());
    player.megaCredits = 0;
    player.steel = 2;
    player.titanium = 5;
    game.phase = Phase.ACTION;
    player.takeAction();

    const response = await fetchActions(player.id);
    const projectCards = response.actions.flatMap((action) => projectCardResponses(action.response));

    expect(projectCards.some((response) =>
      response.card === CardName.MINE &&
      response.payment.steel === 2 &&
      response.payment.megacredits === 0)).is.true;
    expect(projectCards.some((response) =>
      response.card === CardName.VESTA_SHIPYARD &&
      response.payment.titanium === 5 &&
      response.payment.megacredits === 0)).is.true;
  });

  it('omits convert heat once temperature is maxed out', async () => {
    const [game, player] = testGame(1);
    await scaffolding.ctx.gameLoader.add(game);

    player.heat = 8;
    setTemperature(game, MAX_TEMPERATURE);
    game.phase = Phase.ACTION;
    player.takeAction();

    const response = await fetchActions(player.id);

    expect(response.actions.some((action) => action.titles.includes('Convert 8 heat into temperature'))).is.false;
  });

  it('omits Kelvinists convert heat once temperature is maxed out', async () => {
    const [game, player] = testGame(1, {turmoilExtension: true});
    await scaffolding.ctx.gameLoader.add(game);

    player.heat = 6;
    setTemperature(game, MAX_TEMPERATURE);
    setRulingParty(game, PartyName.KELVINISTS, 'kp03');
    player.takeAction();

    const response = await fetchActions(player.id);

    expect(response.actions.some((action) => action.titles.includes('Convert 6 heat into temperature (Turmoil Kelvinists)'))).is.false;
  });
});
