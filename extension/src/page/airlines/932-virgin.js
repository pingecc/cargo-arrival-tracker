// 932 维珍大西洋货运（Virgin Atlantic Cargo）追踪适配器。
//
// 站点：https://myvs.virginatlanticcargo.com/app/offerandorder/#/shipments/list?type=D&values=93278904291
//      （Accelya「Offer And Order」Angular SPA）
// 移植自 internal/adapters/virgin.go（分批与落地口径一一对应）。
//
// 取数优先复刻页面自己调的三个接口（都是公开的访客接口，页面同源，带 Cookie 直接发）：
//   1. POST /api/uaa/guest/oauth/token?productName=offerandorder&_time=<毫秒>
//      form: tenant=VS&client_id=mercator&client_secret=
//      → {"access_token": "...", "expires_in": 1799}（访客令牌，可缓存复用）
//   2. POST /api/order/services/cargo/v1/orders/actions/search?view=summary
//      {"orderFilter":{"airCapacity":{"documentNumbers":["93278904291"],"includeItinerary":true}},
//       "pageRequest":{"page":1,"pageSize":10}}
//      → 订单 / 订舱号(JRN) / 航段；无记录时 404 + error_code=BOOKING_NOT_FOUND
//   3. GET /api/order/services/cargo/v1/orders/b<订舱号>
//      → 完整订单详情：offerItinerary（航段＋实际/预计/计划起降时间）与逐条里程碑
//   三个接口都必须带 app-id: OO002 与 x-tenant: VS（缺了会被网关判 500）。
//
// 接口复刻失败时（网关改版 / 风控）退化为解析 DOM 文本：先点「Tracking Details」
// 展开（对应 config/airlines.json 里 capture.steps 的 click_text），等 'Milestones'
// 出现，再把页面上的时间行拼成事件反推落地时间——这条兜底路径没有真实报文可验证，
// 解析规则写在注释里，联调时优先确认的是接口路径。
//
// 分批口径（与 Go 版一致）：
//   - 多段都到达最终目的站 = 每段一批（batch_label 1/2、2/2），前面的中转段并进该批；
//   - 只有一段到达目的站时聚合成一行：起点取第一程、终点取最深一段、起飞取第一程、
//     落地取该批到达目的站那一段的时刻（实际 > 预计 > 计划）。
//   - records.make 会丢掉 document_no/job_no/booking_no/order_no/cargo_type 这些
//     扩展字段（README §3 的记录口径里没有它们），这里只在解析内部使用。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const BASE = 'https://myvs.virginatlanticcargo.com';
  const PAGE = `${BASE}/app/offerandorder/#/shipments/list?type=D&values={code}{serial}`;
  const TOKEN_PATH = '/api/uaa/guest/oauth/token';
  const SEARCH_PATH = '/api/order/services/cargo/v1/orders/actions/search';
  const ORDER_PATH = '/api/order/services/cargo/v1/orders/';
  const APP_ID = 'OO002';
  const TENANT = 'VS';
  const TOKEN_SAFETY = 60000; // 令牌到期前 60 秒就换新的
  const DEFAULT_TTL = 25 * 60 * 1000;

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);
  const cleanText = (value) => String(value ?? '').replace(/\s+/g, ' ').trim();

  function intOf(value) {
    if (typeof value === 'number') return Number.isFinite(value) ? Math.trunc(value) : 0;
    const match = str(value).replace(/[^\d-]/g, '');
    if (!match) return 0;
    const parsed = Number(match);
    return Number.isFinite(parsed) ? Math.trunc(parsed) : 0;
  }

  function firstOf(...values) {
    for (const value of values) {
      if (value === null || value === undefined) continue;
      if (typeof value === 'string' && !value.trim()) continue;
      return value;
    }
    return '';
  }

  function dedupe(values) {
    const seen = new Set();
    const result = [];
    for (const value of values) {
      const text = str(value);
      if (!text || seen.has(text)) continue;
      seen.add(text);
      result.push(text);
    }
    return result;
  }

  const placeCode = (value) => str(value).toUpperCase();

  // =========================================================================
  // 时间
  // =========================================================================

  /** 统一成 "YYYY-MM-DD HH:MM"；空值与占位值（0000-00-00）视为没有。 */
  function displayTime(value, now) {
    const text = str(value);
    if (!text || text.startsWith('0000')) return '';
    const normalized = AT.time.normalizeTime(text, [], now);
    return normalized.date ? normalized.display : '';
  }

  /** 按「实际 > 预计 > 计划」取时间，并给出对应口径。 */
  function pickTime(times, now) {
    const map = asMap(times);
    const candidates = [['actual', '实际'], ['estimated', '预计'], ['schedule', '计划']];
    for (const [key, kind] of candidates) {
      const value = displayTime(map[key], now);
      if (value) return { value, kind };
    }
    return { value: '', kind: '' };
  }

  /** 同一时刻的三种口径里挑一个做排序键（与 Go 的 virginDateTimes.string() 一致）。 */
  function timesKey(times) {
    const map = asMap(times);
    return firstOf(str(map.actual), str(map.estimated), str(map.schedule));
  }

  function mergeTimes(current, incoming) {
    const left = asMap(current);
    const right = asMap(incoming);
    const pick = (a, b) => {
      const one = str(a);
      const two = str(b);
      if (!one) return two;
      if (!two) return one;
      return two < one ? two : one;
    };
    return {
      schedule: pick(left.schedule, right.schedule),
      estimated: pick(left.estimated, right.estimated),
      actual: pick(left.actual, right.actual),
    };
  }

  const compareText = (left, right) => (left < right ? -1 : left > right ? 1 : 0);

  // =========================================================================
  // 航段 / 事件
  // =========================================================================

  function flightNo(carrier, number) {
    const code = placeCode(carrier);
    const digits = str(number);
    if (!code) return digits;
    if (!digits) return code;
    return code + digits;
  }

  function legFlight(leg) {
    return flightNo(asMap(asMap(leg).transportInfo).carrier, asMap(asMap(leg).transportInfo).number);
  }

  /** 航段的到达站：优先 offPoint，其次 transportInfo.destination。 */
  function legOffPoint(leg) {
    const map = asMap(leg);
    return placeCode(asMap(map.offPoint).code) || placeCode(asMap(map.transportInfo).destination);
  }

  /** 里程碑里带了航段（字段未必齐全）时，按航班号合并后按起飞时间排序。 */
  function legsFromMilestones(milestones) {
    const order = [];
    const seen = new Map();
    for (const raw of asList(milestones)) {
      const entry = asMap(raw);
      const rawLeg = asMap(entry.statusData).itinerary;
      if (!rawLeg || typeof rawLeg !== 'object' || Array.isArray(rawLeg)) continue;
      const leg = asMap(rawLeg);
      const flight = legFlight(leg);
      if (!flight) continue;
      if (!seen.has(flight)) {
        // LegNumber 置 0：留给 orderLegs 按航段链排时序
        seen.set(flight, { ...leg, legNumber: 0 });
        order.push(flight);
        continue;
      }
      const existing = seen.get(flight);
      if (!placeCode(asMap(existing.boardPoint).code)) existing.boardPoint = leg.boardPoint;
      if (!placeCode(asMap(existing.offPoint).code)) existing.offPoint = leg.offPoint;
      existing.departureDateTimeLocal = mergeTimes(existing.departureDateTimeLocal, leg.departureDateTimeLocal);
      existing.arrivalDateTimeLocal = mergeTimes(existing.arrivalDateTimeLocal, leg.arrivalDateTimeLocal);
    }
    return order
      .map((flight) => seen.get(flight))
      .sort((left, right) => compareText(timesKey(left.departureDateTimeLocal), timesKey(right.departureDateTimeLocal)));
  }

  /** routes[] 只有航点与承运人，没有时间（最后的兜底）。 */
  function legsFromRoutes(routes) {
    const legs = [];
    for (const raw of asList(routes)) {
      const route = asMap(raw);
      if (str(route.apt1) && str(route.apt2)) {
        legs.push({
          boardPoint: { code: route.apt1 },
          offPoint: { code: route.apt2 },
          transportInfo: { carrier: route.carrier1 },
        });
      }
      if (str(route.apt2) && str(route.apt20)) {
        legs.push({
          boardPoint: { code: route.apt2 },
          offPoint: { code: route.apt20 },
          transportInfo: { carrier: route.carrier2 },
        });
      }
    }
    return legs;
  }

  /** 航段来源：offerItinerary > 里程碑自带航段 > routes。 */
  function legsOf(item) {
    const air = asMap(asMap(item.productInfo).airCapacity);
    const itinerary = asList(asMap(air.offerItinerary).itinerary).map(asMap);
    if (itinerary.length) return itinerary;
    const fromMilestones = legsFromMilestones(asList(asMap(asMap(item.fulfillmentInfo).serviceInfo).milestone));
    if (fromMilestones.length) return fromMilestones;
    return legsFromRoutes(asList(air.routes));
  }

  /**
   * 把航段排成「第一程 → 最深一段」：legNumber > 航段链（offPoint→boardPoint）> 起飞时间。
   * 排完后最后一段的终点就是本票目的地。
   */
  function orderLegs(legs) {
    if (legs.length <= 1) return legs.slice();
    const remaining = legs.slice();
    if (remaining.every((leg) => intOf(asMap(leg).legNumber) > 0)) {
      return remaining.sort((left, right) => intOf(asMap(left).legNumber) - intOf(asMap(right).legNumber));
    }

    let start = -1;
    for (let index = 0; index < remaining.length; index += 1) {
      const board = placeCode(asMap(remaining[index].boardPoint).code);
      let terminal = false;
      for (let other = 0; other < remaining.length; other += 1) {
        if (other === index || !board) continue;
        if (placeCode(asMap(remaining[other].offPoint).code) === board) {
          terminal = true;
          break;
        }
      }
      if (!terminal) {
        start = index;
        break;
      }
    }
    if (start >= 0) {
      const ordered = [];
      const used = remaining.map(() => false);
      let current = start;
      while (current >= 0) {
        used[current] = true;
        ordered.push(remaining[current]);
        const off = placeCode(asMap(remaining[current].offPoint).code);
        let next = -1;
        for (let index = 0; index < remaining.length; index += 1) {
          if (used[index] || !off) continue;
          if (placeCode(asMap(remaining[index].boardPoint).code) === off) {
            next = index;
            break;
          }
        }
        current = next;
      }
      remaining.forEach((leg, index) => {
        if (!used[index]) ordered.push(leg);
      });
      return ordered;
    }
    return remaining.sort((left, right) =>
      compareText(timesKey(asMap(left).departureDateTimeLocal), timesKey(asMap(right).departureDateTimeLocal)));
  }

  function isActualDepartureEvent(event) {
    const lowered = str(event).toLowerCase();
    return lowered.includes('depart') || str(event).includes('出发') || str(event).includes('起飞');
  }

  function isCargoReceiptEvent(event) {
    const lowered = str(event).toLowerCase();
    return lowered.includes('received') || str(event).includes('收货') || str(event).includes('收运');
  }

  function isArrivalEvent(event) {
    const lowered = str(event).toLowerCase();
    return lowered.includes('arriv') || str(event).includes('到达') || lowered.includes('rcf');
  }

  /** 接口里程碑 -> 统一事件（按时间升序，空时间排最后）。 */
  function milestonesOf(item, now) {
    const raw = asList(asMap(asMap(item.fulfillmentInfo).serviceInfo).milestone);
    const events = [];
    for (const entry of raw.map(asMap)) {
      const code = asMap(entry.code);
      let event = cleanText(code.description);
      if (!event) event = cleanText(code.code);
      if (!event) continue;
      let flight = '';
      const rawLeg = asMap(entry.statusData).itinerary;
      if (rawLeg && typeof rawLeg === 'object') flight = legFlight(rawLeg);
      const delay = asMap(entry.delayOntime);
      events.push({
        time: displayTime(asMap(entry.statusDate).achieved, now),
        station: placeCode(asMap(entry.station).code),
        flight,
        event,
        desc: cleanText(delay.description),
      });
    }
    return events.sort((left, right) => {
      if (!left.time && !right.time) return 0;
      if (!left.time) return 1; // 空时间排最后（与 Go 的 virginSortMilestones 一致）
      if (!right.time) return -1;
      return compareText(left.time, right.time);
    });
  }

  /** 页面状态：优先 latestMilestone，其次最新（数组首条）事件，最后订单状态。 */
  function shipmentStatus(item, orderStatus) {
    const raw = asList(asMap(asMap(item.fulfillmentInfo).serviceInfo).milestone).map(asMap);
    for (const entry of raw) {
      if (!entry.latestMilestone) continue;
      const text = cleanText(asMap(entry.code).description);
      if (text) return text;
    }
    for (const entry of raw) {
      const text = cleanText(asMap(entry.code).description);
      if (text) return text;
    }
    return cleanText(orderStatus);
  }

  /** 件数：先看 cargoInfo.quantityInfo，再看里程碑上的 statusData.quantity。 */
  function piecesOf(item) {
    const air = asMap(asMap(item.productInfo).airCapacity);
    for (const raw of asList(asMap(air.cargoInfo).quantityInfo).map(asMap)) {
      const piece = intOf(raw.piece);
      if (piece > 0) return piece;
    }
    for (const raw of asList(asMap(asMap(item.fulfillmentInfo).serviceInfo).milestone).map(asMap)) {
      const piece = intOf(asMap(asMap(raw).statusData).quantity?.piece);
      if (piece > 0) return piece;
    }
    return null;
  }

  // 备注：Go 版记录里还有 document_no / job_no / booking_no / order_no / cargo_type，
  // 但插件的记录口径（README §3）里没有这些字段，engine 归一化时也会丢掉，这里不再拼。

  // =========================================================================
  // 记录（parse 的纯逻辑，单测直接调用）
  // =========================================================================

  function pickOrder(orders) {
    for (const order of orders) {
      const items = asList(asMap(order.orderItems).orderItem).map(asMap);
      if (items.some((item) => !asMap(item.status).cancelled && !asMap(item.status).voided)) return order;
    }
    for (const order of orders) {
      if (asList(asMap(order.orderItems).orderItem).length) return order;
    }
    return null;
  }

  function pickItem(items) {
    const list = asList(items).map(asMap);
    if (!list.length) return null;
    for (const item of list) {
      if (!asMap(item.status).cancelled && !asMap(item.status).voided) return item;
    }
    return list[0];
  }

  /** 一批一行：中转段并进该批，落地与件数取该批到达目的站的那一段。 */
  function batchRecord(item, batch, status, position, total, now) {
    const first = batch[0];
    const last = batch[batch.length - 1];
    const air = asMap(asMap(item.productInfo).airCapacity);

    let origin = placeCode(asMap(first.boardPoint).code)
      || placeCode(asMap(asMap(first).transportInfo).origin)
      || placeCode(asMap(air.origin).code);
    let destination = legOffPoint(last) || placeCode(asMap(air.destination).code);

    let departure = pickTime(asMap(first.departureDateTimeLocal), now).value;
    if (!departure) {
      for (const leg of batch) {
        const value = pickTime(asMap(leg.departureDateTimeLocal), now).value;
        if (value) {
          departure = value;
          break;
        }
      }
    }
    const arrival = pickTime(asMap(last.arrivalDateTimeLocal), now);

    const flights = dedupe(batch.map((leg) => legFlight(leg)));
    let pieces = piecesOf(item);
    if (intOf(asMap(last.quantity).piece) > 0) pieces = intOf(asMap(last.quantity).piece);

    return AT.records.make({
      flight_no: flights.join('/'),
      origin,
      destination,
      departure_time: departure,
      arrival_time: arrival.value,
      arrival_kind: arrival.kind,
      status,
      pieces,
      batch_label: `${position + 1}/${total}`,
    }, now);
  }

  /** 没有航段时用事件拼一条记录（起降从事件推）。 */
  function eventOnlyRecord(item, events, status, pieces, now) {
    const air = asMap(asMap(item.productInfo).airCapacity);
    let origin = placeCode(asMap(air.origin).code);
    let destination = placeCode(asMap(air.destination).code);
    if (events.length) origin = origin || placeCode(events[0].station);

    let departure = '';
    // 先精确匹配 departed，再退回 Go 的宽口径（离港 ∪ 收运）
    const departed = events.find((event) => event.event.toLowerCase().includes('departed'))
      || events.find((event) => isActualDepartureEvent(event.event) || isCargoReceiptEvent(event.event));
    if (departed) departure = departed.time;

    let arrival = '';
    let kind = '';
    // 维珍的 NFD 文案含 "arrival"，用 "arrived" 精确匹配，避免把通知当成落地
    let arrivalEvent = null;
    for (let index = events.length - 1; index >= 0; index -= 1) {
      if (!events[index].event.toLowerCase().includes('arrived')) continue;
      arrivalEvent = events[index];
      break;
    }
    if (!arrivalEvent) {
      for (let index = events.length - 1; index >= 0; index -= 1) {
        if (!isArrivalEvent(events[index].event)) continue;
        arrivalEvent = events[index];
        break;
      }
    }
    if (arrivalEvent) {
      arrival = arrivalEvent.time;
      destination = placeCode(arrivalEvent.station) || destination;
      kind = '实际'; // 事件时间是「已发生」的
    }

    return AT.records.make({
      flight_no: dedupe(events.map((event) => event.flight)).join('/'),
      origin,
      destination,
      departure_time: departure,
      arrival_time: arrival,
      arrival_kind: kind,
      status,
      pieces,
      batch_label: '',
    }, now);
  }

  function buildRecords(item, orderNumber, orderStatus, now = new Date()) {
    if (!item || typeof item !== 'object') return [];
    const events = milestonesOf(item, now);
    const status = shipmentStatus(item, orderStatus);
    const pieces = piecesOf(item);
    const legs = orderLegs(legsOf(item));

    if (!legs.length) {
      if (!events.length) return [];
      return [eventOnlyRecord(item, events, status, pieces, now)];
    }

    const first = legs[0];
    const deepest = legs[legs.length - 1];
    const air = asMap(asMap(item.productInfo).airCapacity);

    const origin = placeCode(asMap(first.boardPoint).code)
      || placeCode(asMap(asMap(first).transportInfo).origin)
      || placeCode(asMap(air.origin).code);
    const destination = legOffPoint(deepest) || placeCode(asMap(air.destination).code);

    // 同一票有多段都到达最终目的站 = 分批：每段一趟，各自一行
    const arrivals = [];
    legs.forEach((leg, index) => {
      if (destination && legOffPoint(leg) === destination) arrivals.push(index);
    });
    if (arrivals.length > 1) {
      return arrivals.map((index, position) => {
        // 前面已经到过目的站的段属于别的批次，不能并进这一批
        const batch = legs.slice(0, index).filter((leg) => legOffPoint(leg) !== destination);
        batch.push(legs[index]);
        return batchRecord(item, batch, status, position, arrivals.length, now);
      });
    }

    let departure = pickTime(asMap(first.departureDateTimeLocal), now).value;
    if (!departure) {
      // 第一程没排时刻时，退到最早一个有时刻的航段
      for (const leg of legs) {
        const value = pickTime(asMap(leg.departureDateTimeLocal), now).value;
        if (value) {
          departure = value;
          break;
        }
      }
    }

    // 落地只取「终点就是本票目的地」的航段，避免把中转站的到达当成最终落地
    let arrival = { value: '', kind: '' };
    for (let index = legs.length - 1; index >= 0; index -= 1) {
      if (legOffPoint(legs[index]) !== destination) continue;
      const picked = pickTime(asMap(legs[index].arrivalDateTimeLocal), now);
      if (picked.value) {
        arrival = picked;
        break;
      }
    }

    let recordPieces = pieces;
    if (intOf(asMap(deepest.quantity).piece) > 0) recordPieces = intOf(asMap(deepest.quantity).piece);

    return [AT.records.make({
      flight_no: dedupe(legs.map((leg) => legFlight(leg))).join('/'),
      origin,
      destination,
      departure_time: departure,
      arrival_time: arrival.value,
      arrival_kind: arrival.kind,
      status,
      pieces: recordPieces,
      batch_label: '',
    }, now)];
  }

  /**
   * 维珍接口返回 -> 记录。接受三种输入（测试用 Go 夹具直接喂）：
   *   - 订单详情响应 {data:{orderItems:{orderItem:[…]}}}；
   *   - 订单检索响应 {data:{order:[…]}}；
   *   - 单个订单条目（orderItem）。
   * @param {object} payload
   * @param {Date} [now]
   */
  function parse(payload, now = new Date()) {
    const root = asMap(payload);
    const data = asMap(root.data);

    const directItems = asList(asMap(root.orderItems).orderItem);
    if (directItems.length) {
      const item = pickItem(directItems);
      if (!item) return [];
      return buildRecords(item, str(root.orderNumber), str(asMap(root.orderStatus).description), now);
    }
    if (root.productInfo) {
      // 直接给一个订单条目
      return buildRecords(root, '', '', now);
    }

    const detailItems = asList(asMap(data.orderItems).orderItem);
    if (detailItems.length) {
      const item = pickItem(detailItems);
      if (!item) return [];
      return buildRecords(item, str(data.orderNumber), str(asMap(data.orderStatus).description), now);
    }

    const orders = asList(data.order).map(asMap);
    if (orders.length) {
      const order = pickOrder(orders);
      if (!order) return [];
      const item = pickItem(asList(asMap(order.orderItems).orderItem));
      if (!item) return [];
      return buildRecords(item, str(order.orderNumber), str(asMap(order.orderStatus).description), now);
    }
    return [];
  }

  // =========================================================================
  // 页面接口（Go 版的三个公开接口，页面同源直接复刻）
  // =========================================================================

  function authHeaders(token) {
    return {
      Accept: 'application/json, text/plain, */*',
      'Accept-Language': 'en-US,en;q=0.9',
      Authorization: `Bearer ${token}`,
      'app-id': APP_ID,
      'x-tenant': TENANT,
    };
  }

  function tokenCache() {
    if (!globalThis.__AT_VIRGIN_TOKEN) globalThis.__AT_VIRGIN_TOKEN = { token: '', expiry: 0 };
    return globalThis.__AT_VIRGIN_TOKEN;
  }

  async function guestToken(ctx) {
    const cache = tokenCache();
    if (cache.token && Date.now() < cache.expiry) return cache.token;

    const url = `${BASE}${TOKEN_PATH}?productName=offerandorder&_time=${Date.now()}`;
    const response = await ctx.http.request(url, {
      method: 'POST',
      form: { tenant: TENANT, client_id: 'mercator', client_secret: '' },
      headers: { Accept: 'application/json, text/plain, */*', 'app-id': APP_ID, 'x-tenant': TENANT },
      timeout: 20000,
      retries: 1,
    });
    if (response.status >= 400) {
      throw new AT.ATError(`获取维珍访客令牌返回 HTTP ${response.status}`, {
        code: 'http', rawExcerpt: ctx.http.excerpt(response.text),
      });
    }
    let payload;
    try {
      payload = JSON.parse(response.text);
    } catch {
      throw new AT.ATError('维珍访客令牌返回无法解析', {
        code: 'bad-json', rawExcerpt: ctx.http.excerpt(response.text),
      });
    }
    const token = str(payload.access_token);
    if (!token) {
      throw new AT.ATError('维珍访客令牌为空', {
        code: 'http', rawExcerpt: ctx.http.excerpt(response.text),
      });
    }
    const expiresIn = Number(payload.expires_in);
    const ttl = Number.isFinite(expiresIn) && expiresIn > 0 ? expiresIn * 1000 : DEFAULT_TTL;
    cache.token = token;
    cache.expiry = Date.now() + ttl - TOKEN_SAFETY;
    return token;
  }

  function noRecordError(errors) {
    for (const error of asList(errors).map(asMap)) {
      const code = str(error.error_code).toUpperCase();
      if (code.includes('BOOKING_NOT_FOUND') || code.includes('NOT_FOUND')) return true;
      const text = str(error.display_message || error.error_message).toLowerCase();
      if (text.includes('no matching result')) return true;
    }
    return false;
  }

  function errorMessage(errors, raw) {
    for (const error of asList(errors).map(asMap)) {
      const text = firstOf(str(error.display_message), str(error.error_message), str(error.error_code));
      if (text) return text;
    }
    return AT.excerpt(raw, 200) || '未知错误';
  }

  async function searchOrder(ctx, token, documentNumberValue) {
    const url = `${BASE}${SEARCH_PATH}?view=summary`;
    const response = await ctx.http.request(url, {
      method: 'POST',
      json: {
        orderFilter: {
          airCapacity: { documentNumbers: [documentNumberValue], includeItinerary: true },
        },
        pageRequest: { page: 1, pageSize: 10 },
      },
      headers: authHeaders(token),
      timeout: 25000,
      retries: 1,
    });

    let payload = {};
    try {
      payload = JSON.parse(response.text);
    } catch {
      payload = {};
    }
    const errors = asList(asMap(payload).errors);

    if (response.status === 404 || noRecordError(errors)) {
      throw new AT.ATError('未查询到该运单的轨迹（维珍返回无记录）', {
        code: 'not-found', rawExcerpt: ctx.http.excerpt(response.text),
      });
    }
    if (response.status >= 400) {
      throw new AT.ATError(`维珍运单检索返回 HTTP ${response.status}：${errorMessage(errors, response.text)}`, {
        code: 'http', rawExcerpt: ctx.http.excerpt(response.text),
      });
    }
    if (!str(response.text)) {
      throw new AT.ATError('维珍运单检索返回了空内容', { code: 'empty' });
    }
    if (!payload || typeof payload !== 'object' || !payload.data) {
      throw new AT.ATError('维珍运单检索返回无法解析', {
        code: 'bad-json', rawExcerpt: ctx.http.excerpt(response.text),
      });
    }

    // 同一运单可能同时挂着「确认单」和「取消/作废单」，优先取有有效条目的
    const order = pickOrder(asList(asMap(payload.data).order).map(asMap));
    if (!order) {
      throw new AT.ATError('未查询到该运单的轨迹（维珍返回无记录）', { code: 'not-found' });
    }
    return order;
  }

  async function fetchOrderDetail(ctx, token, bookingReference) {
    const url = `${BASE}${ORDER_PATH}b${encodeURIComponent(bookingReference)}`;
    const response = await ctx.http.request(url, {
      headers: authHeaders(token),
      timeout: 25000,
    });
    if (response.status >= 400) {
      throw new AT.ATError(`维珍订单详情返回 HTTP ${response.status}`, { code: 'http' });
    }
    let payload;
    try {
      payload = JSON.parse(response.text);
    } catch {
      throw new AT.ATError('维珍订单详情无法解析', {
        code: 'bad-json', rawExcerpt: ctx.http.excerpt(response.text),
      });
    }
    const item = pickItem(asList(asMap(asMap(payload.data).orderItems).orderItem));
    if (!item) throw new AT.ATError('维珍订单详情为空', { code: 'empty' });
    return item;
  }

  async function fetchViaApi(ctx, documentNumberValue) {
    const token = await guestToken(ctx);
    const order = await searchOrder(ctx, token, documentNumberValue);
    const item = pickItem(asList(asMap(order.orderItems).orderItem));
    if (!item) throw new AT.ATError('维珍运单检索没有返回订单条目', { code: 'not-found' });

    // 详情接口才有逐条事件；只认 "b"+订舱号，失败就退回检索结果
    let detail = item;
    const booking = str(asMap(item.reference).bookingReferenceNumber);
    if (booking) {
      try {
        detail = await fetchOrderDetail(ctx, token, booking);
      } catch (error) {
        ctx.report(`维珍订单详情取不到（${error.message}），改用检索结果`, 'warn');
      }
    }
    return buildRecords(detail, str(order.orderNumber), str(asMap(order.orderStatus).description), new Date());
  }

  // =========================================================================
  // DOM 兜底（接口复刻失败时用；规则未经真实页面验证，联调优先确认接口路径）
  // =========================================================================

  const DOM_DATE = /(\d{1,2}\s+[A-Za-z]{3}\s+\d{2,4}(?:\s+\d{1,2}:\d{2}(?::\d{2})?)?|\d{4}-\d{2}-\d{2}(?:\s+\d{1,2}:\d{2}(?::\d{2})?)?)/;
  const DOM_DATE_ALL = new RegExp(DOM_DATE.source, 'g');
  const DOM_STATION = /\b[A-Z]{3}\b/;
  const DOM_FLIGHT = /\b([A-Z]{2})\s?-?(\d{3,4})\b/;

  /** 点「Tracking Details」展开明细（config capture.steps 的做法：找不到就跳过）。 */
  async function expandTrackingDetails(ctx) {
    const attempts = [
      { tag: 'button', avoid: 'cancelled' },
      { tag: 'a,[role=button]', avoid: 'cancelled' },
      { avoid: 'cancelled' },
    ];
    // Angular 首屏渲染慢：按钮可能晚一两秒才出来，多试几轮
    for (let round = 0; round < 3; round += 1) {
      for (const options of attempts) {
        try {
          ctx.dom.clickText('Tracking Details', options);
          ctx.report('已展开维珍 Tracking Details');
          await AT.sleep(800);
          return true;
        } catch {
          /* 换一种选择器再试 */
        }
      }
      if (round < 2) await AT.sleep(2000);
    }
    return false;
  }

  /** 页面上的时间行（表格行 / 里程碑列表项 / 退化为整页文本行）。 */
  function domRowTexts() {
    const rows = [];
    const selectors = [
      'table tr', '[role="row"]', '[class*="milestone" i] li', '[class*="timeline" i] li',
      '[class*="event" i] li', '[class*="milestone" i]',
    ];
    for (const element of AT.dom.qa(selectors.join(','))) {
      const text = AT.dom.text(element);
      if (!text || !DOM_DATE.test(text)) continue;
      // 只收「一行只有一个时间」的元素：容器会把整块里程碑拼成一个大字符串
      const dates = text.match(DOM_DATE_ALL) || [];
      if (dates.length !== 1) continue;
      rows.push(text);
    }
    if (rows.length) return rows;
    try {
      return String(document.body?.innerText || '')
        .split(/\n+/)
        .map(cleanText)
        .filter((text) => text && (text.match(DOM_DATE_ALL) || []).length === 1);
    } catch {
      return [];
    }
  }

  /** 从页面文本里拼事件（时间 / 站点 / 航班 / 事件文案），再按事件推落地。 */
  function domRecords(now = new Date()) {
    const events = [];
    const seen = new Set();
    for (const text of domRowTexts()) {
      const match = DOM_DATE.exec(text);
      if (!match) continue;
      const time = displayTime(match[0], now);
      if (!time) continue;
      const rest = cleanText(text.replace(match[0], ' '));
      if (!rest) continue;
      const stationMatch = DOM_STATION.exec(rest);
      const upper = rest.toUpperCase();
      const flightMatch = DOM_FLIGHT.exec(upper);
      const flight = flightMatch ? flightMatch[1] + flightMatch[2] : '';
      let event = cleanText(rest.replace(DOM_STATION, ' ').replace(DOM_FLIGHT, ' '));
      if (!event) event = rest;
      const key = `${time}|${event}`;
      if (seen.has(key)) continue;
      seen.add(key);
      events.push({ time, station: stationMatch ? stationMatch[0] : '', flight, event, desc: '' });
    }
    events.sort((left, right) => compareText(left.time, right.time));
    if (!events.length) return [];
    const status = events[events.length - 1].event;
    return [eventOnlyRecord({}, events, status, null, now)];
  }

  async function fetchViaDom(ctx) {
    // 等 Angular 首屏渲染稳定，再尝试展开 Tracking Details
    await AT.sleep(1200);
    await ctx.dom.waitStable({ quiet: 500, timeout: 10000 }).catch(() => {});
    const expanded = await expandTrackingDetails(ctx);
    if (!expanded) ctx.report('维珍页面上没有找到「Tracking Details」按钮，按当前页面解析', 'warn');

    // capture 里的 wait_for_text 'Milestones'
    try {
      await ctx.dom.waitForText('Milestones', { timeout: 30000 });
    } catch {
      ctx.report('维珍页面没有出现 Milestones 区块，按现有文本解析', 'warn');
    }
    await ctx.dom.waitStable({ quiet: 600, timeout: 8000 });

    const text = String(document.body?.innerText || '');
    if (/no matching result|no results? found|未查询到/i.test(text)) {
      throw new AT.ATError('未查询到该运单的轨迹（维珍页面显示无记录）', {
        code: 'not-found', rawExcerpt: AT.excerpt(text),
      });
    }
    return domRecords(new Date());
  }

  globalThis.__AT_REGISTER({
    code: '932',
    name: '维珍大西洋货运 Virgin Atlantic Cargo',
    page: PAGE,
    timeout: 180000,
    parse,
    async run(ctx) {
      const documentNo = `${ctx.prefix}${ctx.serial}`;
      ctx.report(`提交维珍查询：${ctx.prefix}-${ctx.serial}`);

      let apiError = null;
      try {
        const records = await fetchViaApi(ctx, documentNo);
        if (records.length) {
          ctx.report(`已解析 ${records.length} 条落地信息`);
          return { records, url: ctx.page.url };
        }
        apiError = new AT.ATError('维珍接口返回了订单，但没有航段数据', { code: 'empty' });
      } catch (error) {
        if (error instanceof AT.ATError && error.code === 'not-found') throw error;
        apiError = error;
        ctx.report(`维珍接口取数失败（${error?.message || error}），改为解析页面文本`, 'warn');
      }

      const records = await fetchViaDom(ctx);
      if (records.length) {
        ctx.report(`已从页面文本解析 ${records.length} 条落地信息`);
        return { records, url: ctx.page.url };
      }
      throw new AT.ATError(
        `维珍页面没有解析到轨迹${apiError ? `（接口错误：${apiError.message}）` : ''}，可稍后重试`,
        { code: 'empty', rawExcerpt: AT.excerpt(String(document.body?.innerText || '')) },
      );
    },
  });
})();