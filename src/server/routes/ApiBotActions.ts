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
import {Payment, PaymentOptions} from '../../common/inputs/Payment';
import {CardModel} from '../../common/models/CardModel';
import {PlayerInputModel, SelectOptionModel} from '../../common/models/PlayerInputModel';
import {runId} from '../utils/server-ids';
import {Tag} from '../../common/cards/Tag';
import {Units} from '../../common/Units';
import {SpendableCardResource, SpendableResource} from '../../common/inputs/Spendable';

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

type BotCardModel = CardModel & {
  botCardDetail?: string;
};

const PAYMENT_KEYS: Array<keyof Payment> = [
  'auroraiData', 'floaters', 'heat', 'lunaArchivesScience', 'spireScience',
  'megacredits', 'microbes', 'seeds', 'steel', 'titanium', 'graphene',
  'kuiperAsteroids', 'plants',
];

const MAX_CARD_COMBINATIONS = 256;
const MAX_PAYMENT_CHOICES = 2048;
const MAX_PRODUCT_ACTIONS = 5000;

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
      const botWaitingForModel = waitingForModel === undefined ? undefined : enrichBotCardDetails(waitingForModel, waitingFor, player);
      const actions = waitingForModel === undefined || directBotResponse(waitingForModel) ? [] : enumerate(waitingForModel, player);
      responses.writeJson(res, ctx, {id: player.id, runId, waitingFor: botWaitingForModel, actions});
    } catch (err) {
      console.warn(`unable to find bot actions for player ${playerId}`, err);
      responses.notFound(req, res);
      return;
    }
  }
}

function directBotResponse(input: PlayerInputModel): boolean {
  return input.type === 'initialCards' || input.type === 'card';
}

function enrichBotCardDetails(input: PlayerInputModel, source: unknown, player: IPlayer): PlayerInputModel {
  switch (input.type) {
  case 'initialCards': {
    const sourceOptions = sourceOptionInputs(source);
    return {
      ...input,
      options: input.options.map((option, index) => enrichBotCardDetails(option, sourceOptions[index], player)),
    };
  }
  case 'or':
  case 'and': {
    const sourceOptions = sourceOptionInputs(source);
    return {
      ...input,
      options: input.options.map((option, index) => enrichBotCardDetails(option, sourceOptions[index], player)),
    };
  }
  case 'card': {
    const cards = sourceCards(source);
    return {
      ...input,
      cards: input.cards.map((card, index): BotCardModel => ({
        ...card,
        botCardDetail: compactCardDetailForModel(player, card, cards[index]),
      })),
    };
  }
  default:
    return input;
  }
}

function sourceOptionInputs(source: unknown): ReadonlyArray<unknown> {
  const options = (source as {options?: unknown} | undefined)?.options;
  return Array.isArray(options) ? options : [];
}

function sourceCards(source: unknown): ReadonlyArray<ICard> {
  const cards = (source as {cards?: unknown} | undefined)?.cards;
  return Array.isArray(cards) ? cards as ReadonlyArray<ICard> : [];
}

function compactCardDetailForModel(player: IPlayer, model: CardModel, sourceCard: ICard | undefined): string {
  if (sourceCard !== undefined && sourceCard.name === model.name) {
    return compactCardDetail(sourceCard);
  }
  const card = findKnownCard(player, model.name);
  if (card !== undefined) {
    return compactCardDetail(card);
  }
  return `card ${model.name}${model.calculatedCost === undefined ? '' : ` cost=${model.calculatedCost}`}`;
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
    return product(lists, MAX_PRODUCT_ACTIONS).map((actions) => ({response: {type: 'and', responses: actions.map((action) => action.response)} as InputResponse, titles: [title, ...actions.flatMap((action) => action.titles)]}));
  }
  case 'initialCards': {
    // Initial setup has multiple independent card pickers. Expanding them into
    // a cross-product can create millions of actions for variants with larger
    // setup hands. External bots should read waitingFor.options and construct
    // the initialCards response directly from card indexes/names.
    return [];
  }
  case 'option':
    return usefulSelectOption(input) ? [wrap({type: 'option'} as InputResponse)] : [];
  case 'card':
    return combinations(input.cards.map((card) => card.name), input.min, input.max, MAX_CARD_COMBINATIONS, title).map((cards) => wrap({type: 'card', cards} as InputResponse, cardDetails(player, cards)));
  case 'projectCard':
    return input.cards
      .filter((card) => card.isDisabled !== true)
      .filter((card) => usefulStandardProject(player, card.name))
      .flatMap((card) => paymentChoices(card.calculatedCost ?? 0, projectPaymentOptions(player, card, input.paymentOptions), player, card.reserveUnits)
        .map((p) => wrap({type: 'projectCard', card: card.name, payment: p} as InputResponse, cardDetails(player, [card.name]))));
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
    for (let amount = input.min; amount <= input.max; amount++) {
      rv.push(wrap({type: 'amount', amount} as InputResponse));
    }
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
    return combinations(input.tokens.map((_, idx) => idx), input.min, input.max, MAX_CARD_COMBINATIONS, title).map((selected) => wrap({type: 'claimedUndergroundToken', selected} as InputResponse));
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

function usefulSelectOption(input: SelectOptionModel): boolean {
  return !(input.buttonLabel === 'Convert heat' && input.warnings?.includes('maxtemp') === true);
}

function cardDetailsFromText(player: IPlayer, text: string): Array<string> {
  const lower = text.toLowerCase();
  return player.tableau
    .filter((card) => lower.includes(card.name.toLowerCase()))
    .map((card) => compactCardDetail(card));
}

function cardDetails(player: IPlayer, names: ReadonlyArray<string>): Array<string> {
  return names.map((name) => {
    const card = findKnownCard(player, name);
    if (card === undefined) {
      return `card ${name}`;
    }
    return compactCardDetail(card);
  });
}

function findKnownCard(player: IPlayer, name: string): ICard | undefined {
  const cards = [
    ...player.cardsInHand,
    ...player.draftedCards,
    ...player.dealtProjectCards,
    ...player.dealtCorporationCards,
    ...player.dealtPreludeCards,
    ...player.tableau,
  ] as Array<ICard>;
  return cards.find((card) => card.name === name);
}

function compactCardDetail(card: ICard): string {
  const cost = 'cost' in card ? (card as {cost?: number}).cost : undefined;
  const desc = compactCardRulesText(card);
  const vp = card.victoryPoints === undefined ? '' : ` vp=${card.victoryPoints}`;
  const action = isIActionCard(card) ? ' action=yes' : '';
  const tags = card.tags.length === 0 ? '' : ` tags=${card.tags.join(',')}`;
  return `card ${card.name}: type=${card.type}${cost === undefined ? '' : ` cost=${cost}`}${tags}${vp}${action}${desc === '' ? '' : ` desc=${truncate(desc, 260)}`}`;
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

function payment(megacredits: number): Payment {
  const p = emptyPayment();
  p.megacredits = megacredits;
  return p;
}

function emptyPayment(): Payment {
  const p = {} as Payment;
  for (const key of PAYMENT_KEYS) {
    p[key] = 0;
  }
  return p;
}

function projectPaymentOptions(player: IPlayer, card: CardModel, base: Partial<PaymentOptions>): Partial<PaymentOptions> {
  const sourceCard = findKnownCard(player, card.name);
  const tags = sourceCard?.tags ?? [];
  const standardProjectCanPayWith = card.standardProjectCanPayWith;
  return {
    ...base,
    steel: standardProjectCanPayWith?.steel === true ||
      player.lastCardPlayed === CardName.LAST_RESORT_INGENUITY ||
      tags.includes(Tag.BUILDING),
    titanium: standardProjectCanPayWith?.titanium === true ||
      player.lastCardPlayed === CardName.LAST_RESORT_INGENUITY ||
      tags.includes(Tag.SPACE),
    plants: tags.includes(Tag.BUILDING) && base.plants === true,
    microbes: tags.includes(Tag.PLANT),
    floaters: tags.includes(Tag.VENUS),
    lunaArchivesScience: tags.includes(Tag.MOON),
    spireScience: standardProjectCanPayWith !== undefined,
    seeds: standardProjectCanPayWith?.seeds === true ||
      tags.includes(Tag.PLANT) ||
      card.name === CardName.GREENERY_STANDARD_PROJECT,
    auroraiData: standardProjectCanPayWith !== undefined,
    graphene: tags.includes(Tag.CITY) || tags.includes(Tag.SPACE),
    kuiperAsteroids: standardProjectCanPayWith?.kuiperAsteroids === true ||
      card.name === CardName.AQUIFER_STANDARD_PROJECT ||
      card.name === CardName.ASTEROID_STANDARD_PROJECT,
  };
}

function paymentChoices(amount: number, options: Record<string, boolean | undefined>, player: IPlayer, reserveUnits: Readonly<Units> = Units.EMPTY): Array<Payment> {
  const megaCreditsMax = Math.max(0, player.megaCredits - reserveUnits.megacredits);
  const resources = PAYMENT_KEYS
    .filter((key): key is Exclude<keyof Payment, 'megacredits'> => key !== 'megacredits')
    .map((key) => ({key, max: paymentResourceMax(key, amount, options, player, reserveUnits)}))
    .filter((resource) => resource.max > 0);
  const choices: Array<Payment> = [];

  const visit = (index: number, nonMcPayment: Payment) => {
    if (choices.length >= MAX_PAYMENT_CHOICES) {
      return;
    }
    if (index === resources.length) {
      const paid = player.payingAmount(nonMcPayment, options);
      const megacredits = amount - paid;
      if (megacredits < 0 || megacredits > megaCreditsMax) {
        return;
      }
      const p = {...nonMcPayment, megacredits};
      if (player.canSpend(p, reserveUnits) && player.payingAmount(p, options) >= amount) {
        choices.push(p);
      }
      return;
    }

    const {key, max} = resources[index];
    for (let count = max; count >= 0; count--) {
      nonMcPayment[key] = count;
      if (player.payingAmount(nonMcPayment, options) <= amount) {
        visit(index + 1, nonMcPayment);
        if (choices.length >= MAX_PAYMENT_CHOICES) {
          return;
        }
      }
    }
    nonMcPayment[key] = 0;
  };

  visit(0, payment(0));

  const mcOnly = payment(amount);
  if (amount <= megaCreditsMax && !choices.some((choice) => samePayment(choice, mcOnly))) {
    choices.push(mcOnly);
  }
  // Prefer spending non-MC resources for card actions, but keep all legal options
  // available for bots with smarter future strategies.
  choices.sort((a, b) => a.megacredits - b.megacredits);
  return choices;
}

function paymentResourceMax(key: Exclude<keyof Payment, 'megacredits'>, amount: number, options: Record<string, boolean | undefined>, player: IPlayer, reserveUnits: Readonly<Units>): number {
  if (!canUsePaymentResource(key, options)) {
    return 0;
  }
  const value = paymentResourceValue(key, options, player);
  if (value <= 0) {
    return 0;
  }
  const available = paymentResourceAvailable(key, player, reserveUnits);
  return Math.min(available, Math.ceil(amount / value));
}

function canUsePaymentResource(key: Exclude<keyof Payment, 'megacredits'>, options: Record<string, boolean | undefined>): boolean {
  if (key === 'titanium') {
    return options.titanium === true || options.lunaTradeFederationTitanium === true;
  }
  return options[key] === true;
}

function paymentResourceValue(key: Exclude<keyof Payment, 'megacredits'>, options: Record<string, boolean | undefined>, player: IPlayer): number {
  const p = payment(0);
  p[key] = 1;
  return player.payingAmount(p, options);
}

function paymentResourceAvailable(key: Exclude<keyof Payment, 'megacredits'>, player: IPlayer, reserveUnits: Readonly<Units>): number {
  switch (key) {
  case 'steel':
    return Math.max(0, player.steel - reserveUnits.steel);
  case 'titanium':
    return Math.max(0, player.titanium - reserveUnits.titanium);
  case 'heat':
    return Math.max(0, player.availableHeat() - reserveUnits.heat);
  case 'plants':
    return Math.max(0, player.plants - reserveUnits.plants);
  default:
    return player.getSpendable(key as SpendableCardResource);
  }
}

function samePayment(a: Payment, b: Payment): boolean {
  return PAYMENT_KEYS.every((key: SpendableResource) => a[key] === b[key]);
}

function units() {
  return {megacredits: 0, steel: 0, titanium: 0, plants: 0, energy: 0, heat: 0};
}

function product<T>(lists: Array<Array<T>>, limit: number): Array<Array<T>> {
  if (lists.some((list) => list.length === 0)) {
    return [];
  }
  let rv: Array<Array<T>> = [[]];
  for (const list of lists) {
    const next: Array<Array<T>> = [];
    for (const prefix of rv) {
      for (const item of list) {
        next.push([...prefix, item]);
        if (next.length >= limit) {
          return next;
        }
      }
    }
    rv = next;
  }
  return rv;
}

function combinations<T>(items: ReadonlyArray<T>, min: number, max: number, limit: number, title: string): Array<Array<T>> {
  const cappedMax = Math.min(max, items.length);
  const rv: Array<Array<T>> = [];
  const counts = combinationCounts(min, cappedMax, title);
  function visit(start: number, chosen: Array<T>, target: number) {
    if (rv.length >= limit) {
      return;
    }
    if (chosen.length === target) {
      rv.push([...chosen]);
      return;
    }
    const remaining = target - chosen.length;
    const lastStart = items.length - remaining;
    for (let idx = start; idx <= lastStart; idx++) {
      chosen.push(items[idx]);
      visit(idx + 1, chosen, target);
      chosen.pop();
      if (rv.length >= limit) {
        return;
      }
    }
  }
  for (const count of counts) {
    visit(0, [], count);
    if (rv.length >= limit) {
      return rv;
    }
  }
  return rv;
}

function combinationCounts(min: number, max: number, title: string): Array<number> {
  const lower = Math.max(0, min);
  const upper = Math.max(lower, max);
  const lowerTitle = title.toLowerCase();
  if (lowerTitle.includes('select project cards')) {
    const target = Math.min(upper, Math.max(lower, 6));
    const counts: Array<number> = [];
    for (let distance = 0; distance <= Math.max(target - lower, upper - target); distance++) {
      const high = target + distance;
      if (high <= upper) {
        counts.push(high);
      }
      const low = target - distance;
      if (distance !== 0 && low >= lower) {
        counts.push(low);
      }
    }
    return counts;
  }
  const counts: Array<number> = [];
  for (let count = lower; count <= upper; count++) {
    counts.push(count);
  }
  return counts;
}
