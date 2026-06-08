import * as responses from '../server/responses';
import {isPlayerId} from '../../common/Types';
import {Handler} from './Handler';
import {Context} from './IHandler';
import {Request} from '../Request';
import {Response} from '../Response';
import {IPlayer} from '../IPlayer';
import {InputResponse} from '../../common/inputs/InputResponse';
import {ICard, isIActionCard} from '../cards/ICard';
import {CardName} from '../../common/cards/CardName';
import {MAX_TEMPERATURE} from '../../common/constants';
import {Payment} from '../../common/inputs/Payment';
import {PlayerInputModel} from '../../common/models/PlayerInputModel';
import {runId} from '../utils/server-ids';

export type BotActionModel = {
  response: InputResponse;
  titles: Array<string>;
};

export type BotActionsModel = {
  id: string;
  runId: string | undefined;
  waitingFor: PlayerInputModel | undefined;
  actions: Array<BotActionModel>;
};

const PAYMENT_KEYS: Array<keyof Payment> = [
  'auroraiData', 'floaters', 'heat', 'lunaArchivesScience', 'spireScience',
  'megacredits', 'microbes', 'seeds', 'steel', 'titanium', 'graphene',
  'kuiperAsteroids', 'plants',
];

/**
 * Complete legal-ish bot actions for the current prompt.
 *
 * The human UI receives a structured prompt and may apply extra client-side
 * widget logic (notably payments). Bots should not duplicate that UI code, so
 * this endpoint turns the prompt into complete InputResponse objects that can
 * be posted unchanged to /player/input.
 */
export class ApiBotActions extends Handler {
  public static readonly INSTANCE = new ApiBotActions();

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
      const waitingFor = player.getWaitingFor();
      const waitingForModel = waitingFor?.toModel(player);
      const actions = waitingForModel === undefined ? [] : enumerate(waitingForModel, player);
      responses.writeJson(res, ctx, {id: player.id, runId, waitingFor: waitingForModel, actions});
    } catch (err) {
      console.warn(`unable to find bot actions for player ${playerId}`, err);
      responses.notFound(req, res);
      return;
    }
  }
}

function enumerate(input: PlayerInputModel, player: IPlayer): Array<BotActionModel> {
  const title = typeof input.title === 'string' ? input.title : JSON.stringify(input.title);
  const wrap = (response: InputResponse, extraTitles: Array<string> = []): BotActionModel => ({response, titles: [title, ...cardDetailsFromText(player, title), ...extraTitles]});
  const nest = (action: BotActionModel, response: InputResponse): BotActionModel => ({response, titles: [title, ...action.titles]});
  switch (input.type) {
  case 'or':
    return input.options.flatMap((option, index) => enumerate(option, player).map((action) => nest(action, {type: 'or', index, response: action.response} as InputResponse)));
  case 'and': {
    const lists = input.options.map((option) => enumerate(option, player));
    return product(lists).map((actions) => ({response: {type: 'and', responses: actions.map((action) => action.response)} as InputResponse, titles: [title, ...actions.flatMap((action) => action.titles)]}));
  }
  case 'initialCards': {
    const lists = input.options.map((option) => enumerate(option, player));
    return product(lists).map((actions) => ({response: {type: 'initialCards', responses: actions.map((action) => action.response)} as InputResponse, titles: [title, ...actions.flatMap((action) => action.titles)]}));
  }
  case 'option':
    return [wrap({type: 'option'} as InputResponse)];
  case 'card':
    return combinations(input.cards.map((card) => card.name), input.min, input.max).map((cards) => wrap({type: 'card', cards} as InputResponse, cardDetails(player, cards)));
  case 'projectCard':
    return input.cards
      .filter((card) => card.isDisabled !== true)
      .filter((card) => usefulStandardProject(player, card.name))
      .filter((card) => (card.calculatedCost ?? 0) <= player.megaCredits)
      .map((card) => wrap({type: 'projectCard', card: card.name, payment: payment(card.calculatedCost ?? 0)} as InputResponse, cardDetails(player, [card.name])));
  case 'space':
    return input.spaces.map((spaceId) => wrap({type: 'space', spaceId} as InputResponse));
  case 'player':
    return input.players.map((p) => wrap({type: 'player', player: p} as InputResponse));
  case 'delegate':
    return input.players.map((p) => wrap({type: 'delegate', player: p} as InputResponse));
  case 'party':
    return input.parties.map((partyName) => wrap({type: 'party', partyName} as InputResponse));
  case 'amount': {
    const rv: Array<BotActionModel> = [];
    for (let amount = input.min; amount <= input.max; amount++) rv.push(wrap({type: 'amount', amount} as InputResponse));
    return rv;
  }
  case 'payment':
    return paymentChoices(input.amount, input.paymentOptions, player).map((p) => wrap({type: 'payment', payment: p} as InputResponse));
  case 'colony':
    return input.coloniesModel.map((colony) => wrap({type: 'colony', colonyName: colony.name} as InputResponse));
  case 'globalEvent':
    return input.globalEventNames.map((globalEventName) => wrap({type: 'globalEvent', globalEventName} as InputResponse));
  case 'resource':
    return input.include.map((resource) => wrap({type: 'resource', resource} as InputResponse));
  case 'deltaProject':
    return input.validSteps.map((amount) => wrap({type: 'deltaProject', amount} as InputResponse));
  case 'resources':
    return [wrap({type: 'resources', units: units()} as InputResponse)];
  case 'productionToLose':
    return [wrap({type: 'productionToLose', units: units()} as InputResponse)];
  case 'claimedUndergroundToken':
    return combinations(input.tokens.map((_, idx) => idx), input.min, input.max).map((selected) => wrap({type: 'claimedUndergroundToken', selected} as InputResponse));
  case 'aresGlobalParameters':
    return [];
  }
}

function usefulStandardProject(player: IPlayer, name: string): boolean {
  switch (name) {
  case CardName.ASTEROID_STANDARD_PROJECT:
    return player.game.getTemperature() < MAX_TEMPERATURE;
  case CardName.AQUIFER_STANDARD_PROJECT:
    return player.game.canAddOcean();
  default:
    return true;
  }
}

function cardDetailsFromText(player: IPlayer, text: string): Array<string> {
  const lower = text.toLowerCase();
  return player.tableau
    .filter((card) => lower.includes(card.name.toLowerCase()))
    .map((card) => compactCardDetail(card));
}

function cardDetails(player: IPlayer, names: ReadonlyArray<string>): Array<string> {
  const cards = [
    ...player.cardsInHand,
    ...player.draftedCards,
    ...player.dealtProjectCards,
    ...player.dealtCorporationCards,
    ...player.dealtPreludeCards,
    ...player.tableau,
  ] as Array<ICard>;
  return names.map((name) => {
    const card = cards.find((c) => c.name === name);
    if (card === undefined) return `card ${name}`;
    return compactCardDetail(card);
  });
}

function compactCardDetail(card: ICard): string {
  const cost = 'cost' in card ? (card as {cost?: number}).cost : undefined;
  const desc = typeof card.metadata.description === 'string' ? card.metadata.description : '';
  const vp = card.victoryPoints === undefined ? '' : ` vp=${card.victoryPoints}`;
  const action = isIActionCard(card) ? ' action=yes' : '';
  const tags = card.tags.length === 0 ? '' : ` tags=${card.tags.join(',')}`;
  return `card ${card.name}: type=${card.type}${cost === undefined ? '' : ` cost=${cost}`}${tags}${vp}${action}${desc === '' ? '' : ` desc=${truncate(desc, 180)}`}`;
}

function truncate(s: string, max: number): string {
  return s.length <= max ? s : s.substring(0, max) + '...';
}

function payment(megacredits: number): Payment {
  const p = emptyPayment();
  p.megacredits = megacredits;
  return p;
}

function emptyPayment(): Payment {
  const p = {} as Payment;
  for (const key of PAYMENT_KEYS) p[key] = 0;
  return p;
}

function paymentChoices(amount: number, options: Record<string, boolean | undefined>, player: IPlayer): Array<Payment> {
  const steelMax = options.steel === true ? player.steel : 0;
  const titaniumMax = options.titanium === true ? player.titanium : 0;
  const heatMax = options.heat === true ? player.heat : 0;
  const plantMax = options.plants === true ? player.plants : 0;
  const choices: Array<Payment> = [];
  for (let steel = 0; steel <= steelMax; steel++) {
    for (let titanium = 0; titanium <= titaniumMax; titanium++) {
      for (let heat = 0; heat <= heatMax; heat++) {
        for (let plants = 0; plants <= plantMax; plants++) {
          const paid = steel * player.getSteelValue() + titanium * player.getTitaniumValue() + heat + plants;
          const megacredits = amount - paid;
          if (megacredits < 0 || megacredits > player.megaCredits) continue;
          const p = payment(megacredits);
          p.steel = steel;
          p.titanium = titanium;
          p.heat = heat;
          p.plants = plants;
          choices.push(p);
        }
      }
    }
  }
  // Prefer spending non-MC resources for card actions, but keep all legal options
  // available for bots with smarter future strategies.
  choices.sort((a, b) => a.megacredits - b.megacredits);
  return choices;
}

function units() {
  return {megacredits: 0, steel: 0, titanium: 0, plants: 0, energy: 0, heat: 0};
}

function product<T>(lists: Array<Array<T>>): Array<Array<T>> {
  if (lists.some((list) => list.length === 0)) return [];
  return lists.reduce<Array<Array<T>>>((acc, list) => acc.flatMap((prefix) => list.map((item) => [...prefix, item])), [[]]);
}

function combinations<T>(items: ReadonlyArray<T>, min: number, max: number): Array<Array<T>> {
  const cappedMax = Math.min(max, items.length);
  const rv: Array<Array<T>> = [];
  function visit(start: number, chosen: Array<T>) {
    if (chosen.length >= min) rv.push([...chosen]);
    if (chosen.length === cappedMax) return;
    for (let idx = start; idx < items.length; idx++) {
      chosen.push(items[idx]);
      visit(idx + 1, chosen);
      chosen.pop();
    }
  }
  visit(0, []);
  return rv;
}
