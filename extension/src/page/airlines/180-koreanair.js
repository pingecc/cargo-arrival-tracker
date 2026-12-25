// 180 大韩航空货运（Korean Air Cargo）追踪适配器。
//
// 官网是 Drupal + React：查询走内部 JSON 接口
//   POST https://cargo.koreanair.com/cargoportal/services/trackawb
// 需要页面下发的游客令牌（Authorization Cookie，HttpOnly，只能由后台代读）
// 和页面内嵌 drupalSettings 里的 session_id / region / language / user_type。
//
// 一个运单可能分批走多趟航班：按航段数拆批，每批一行，起飞取该批第一程、
// 落地取该批最后一程（实际 > 预计 > 计划）。逻辑与 Go 版 koreanair.go 一致。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const PAGE = 'https://cargo.koreanair.com/en/tracking';
  const API = 'https://cargo.koreanair.com/cargoportal/services/trackawb';
  const MIN_INTERVAL_MS = 1200;

  const STATUS_LABELS = {
    'cargo delivered': '已交付',
    delivered: '已交付',
    'cargo arrived': '已落地',
    arrived: '已落地',
    'consignee notified': '已通知收货人',
    'in transit': '运输中',
    departed: '运输中',
    'received from shipper': '已收货',
    accepted: '已收货',
    booked: '已订舱',
    'not yet departed': '待起飞',
    'part shipment': '部分发运',
    manifested: '已装载',
  };

  const DEP_KEYS = ['actualDepDate', 'estimatedDepDate', 'depDate'];
  const ARR_KEYS = ['actualArrvlDate', 'estimatedArrvlDate', 'arrvlDate'];
  const ARRIVAL_KINDS = {
    actualArrvlDate: '实际',
    estimatedArrvlDate: '预计',
    arrvlDate: '计划',
  };

  const SETTINGS_PATTERN = /"(?:session_id|region|user_type|language)"\s*:\s*"[^"]*"/g;

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);

  function parseSettings(html) {
    const settings = {};
    const matches = String(html ?? '').match(SETTINGS_PATTERN) || [];
    for (const match of matches) {
      const index = match.indexOf(':');
      if (index < 0) continue;
      const key = match.slice(0, index).trim().replace(/^"|"$/g, '');
      const value = match.slice(index + 1).trim().replace(/^"|"$/g, '').replace(/,$/, '');
      settings[key] = value;
    }
    return settings;
  }

  function txnId() {
    const letters = 'abcdefghijklmnopqrstuvwxyz';
    let prefix = '';
    for (let index = 0; index < 8; index += 1) {
      prefix += letters[Math.floor(Math.random() * letters.length)];
    }
    return `${prefix}${Date.now()}`;
  }

  async function session(ctx) {
    const settings = parseSettings(document.documentElement?.innerHTML || '');
    const storage = readSessionStorage();
    const cookies = await ctx.http.getCookies(location.href);
    const sessionId = storage.sessionID || settings.session_id || '';
    if (!sessionId) {
      throw new AT.ATError('大韩航空页面会话未就绪，需要重新加载页面后重试', { code: 'session' });
    }
    if (!cookies.Authorization && !storage.token) {
      throw new AT.ATError('大韩航空页面未下发游客令牌（Authorization Cookie）', { code: 'session' });
    }
    return {
      sessionId,
      token: cookies.Authorization || storage.token || '',
      xsrf: storage['XSRF-TOKEN'] || storage.xsrfToken || '',
      settings,
      storage,
    };
  }

  /** 页面自己的会话参数放在 sessionStorage；读不到就返回空对象。 */
  function readSessionStorage() {
    const values = {};
    try {
      for (let index = 0; index < sessionStorage.length; index += 1) {
        const key = sessionStorage.key(index);
        values[key] = sessionStorage.getItem(key);
      }
    } catch {
      /* 隐私模式 / 被禁用 */
    }
    return values;
  }

  async function waitThrottle() {
    const cache = (globalThis.__AT_KE_LAST_CALL ||= { at: 0 });
    const gap = cache.at + MIN_INTERVAL_MS - Date.now();
    if (gap > 0) await AT.sleep(gap);
    cache.at = Date.now();
  }

  function pick(leg, kind) {
    const keys = kind === 'dep' ? DEP_KEYS : ARR_KEYS;
    for (const key of keys) {
      const value = leg[key];
      if (value === null || value === undefined) continue;
      if (typeof value === 'string' && value.trim() === '') continue;
      return value;
    }
    return null;
  }

  function pickArrival(leg) {
    for (const key of ARR_KEYS) {
      const value = leg[key];
      if (value === null || value === undefined) continue;
      if (typeof value === 'string' && value.trim() === '') continue;
      return { value, kind: ARRIVAL_KINDS[key] };
    }
    return { value: null, kind: '' };
  }

  function flightNo(leg) {
    const flight = asMap(leg.fltDetail);
    const carrier = str(flight.carCode);
    const number = str(flight.fltNo);
    if (carrier && number) return `${carrier}${number}`;
    return number || carrier;
  }

  function statusLabel(raw) {
    const text = str(raw);
    if (!text) return '';
    const label = STATUS_LABELS[text.toLowerCase()];
    return label || text;
  }

  function asInt(...values) {
    for (const value of values) {
      if (value === null || value === undefined) continue;
      if (typeof value === 'string' && value.trim() === '') continue;
      const parsed = ctxlessInt(value);
      if (parsed !== null) return parsed;
    }
    return null;
  }

  function ctxlessInt(value) {
    if (typeof value === 'number') return Number.isFinite(value) ? Math.trunc(value) : null;
    const match = String(value).replace(/[^\d.-]/g, '');
    if (!match) return null;
    const parsed = Number(match);
    return Number.isFinite(parsed) ? Math.trunc(parsed) : null;
  }

  /** 紧凑日期 DDMMYYHHMM…（站方前端按位置切片，这里做容错）。 */
  function dateTime(raw) {
    const text = str(raw);
    if (!text) return '';
    if (!/^\d+$/.test(text)) return AT.time.normalizeTimeText(text);
    if (text.length === 6) {
      const day = Number(text.slice(0, 2));
      const month = Number(text.slice(2, 4));
      const year = Number(text.slice(4, 6));
      if (!validDayMonth(day, month)) return text;
      return `20${pad2(year)}-${pad2(month)}-${pad2(day)}`;
    }
    if (text.length < 10) return text;
    const day = Number(text.slice(0, 2));
    const month = Number(text.slice(2, 4));
    const year = Number(text.slice(4, 6));
    if (!validDayMonth(day, month)) return text;

    let hour = -1;
    let minute = -1;
    for (const start of [12, 6, 10, 8, 14]) {
      if (start + 4 > text.length) continue;
      const candidate = text.slice(start, start + 4);
      if (!/^\d{4}$/.test(candidate)) continue;
      const candidateHour = Number(candidate.slice(0, 2));
      const candidateMinute = Number(candidate.slice(2));
      if (candidateHour >= 0 && candidateHour < 24 && candidateMinute >= 0 && candidateMinute < 60) {
        hour = candidateHour;
        minute = candidateMinute;
        break;
      }
    }
    const datePart = `20${pad2(year)}-${pad2(month)}-${pad2(day)}`;
    return hour < 0 ? datePart : `${datePart} ${pad2(hour)}:${pad2(minute)}`;
  }

  function pad2(value) {
    return String(value).padStart(2, '0');
  }

  function validDayMonth(day, month) {
    return day >= 1 && day <= 31 && month >= 1 && month <= 12;
  }

  function extractLegs(shipment) {
    for (const key of ['fltDetails', 'flightDetails', 'legs']) {
      const items = asList(shipment[key]);
      if (!items.length) continue;
      const candidates = items.map(asMap).filter((leg) =>
        truthy(leg.depDate) || truthy(leg.arrvlDate) || truthy(leg.estimatedArrvlDate) || truthy(leg.actualArrvlDate));
      if (candidates.length) return candidates;
    }
    return [];
  }

  function truthy(value) {
    if (value === null || value === undefined) return false;
    if (typeof value === 'string') return value.trim() !== '';
    if (typeof value === 'number') return value !== 0;
    return Boolean(value);
  }

  function splitBatches(legs) {
    const routeSet = new Set();
    for (const leg of legs) {
      const route = str(leg.routeNo);
      if (route) routeSet.add(route);
    }
    if (routeSet.size > 1) {
      const groups = new Map();
      for (const leg of legs) {
        const key = str(leg.routeNo);
        if (!groups.has(key)) groups.set(key, []);
        groups.get(key).push(leg);
      }
      return { batches: [...groups.keys()].sort().map((key) => groups.get(key)), splitIndex: -1 };
    }

    const order = [];
    const segments = new Map();
    for (const leg of legs) {
      const key = `${str(leg.origin).toUpperCase()}|${str(leg.destination).toUpperCase()}`;
      if (!segments.has(key)) {
        segments.set(key, []);
        order.push(key);
      }
      segments.get(key).push(leg);
    }
    if (!order.length) return { batches: [], splitIndex: -1 };
    const count = Math.max(...order.map((key) => segments.get(key).length));
    let splitIndex = 0;
    order.forEach((key, position) => {
      if (segments.get(key).length > segments.get(order[splitIndex]).length) splitIndex = position;
    });
    const batches = [];
    for (let index = 0; index < count; index += 1) {
      const batch = [];
      for (const key of order) {
        const group = segments.get(key);
        batch.push(index < group.length ? group[index] : group[group.length - 1]);
      }
      batches.push(batch);
    }
    return { batches, splitIndex };
  }

  function batchStatus(leg, shipment) {
    if (truthy(leg.actualArrvlDate)) {
      const label = statusLabel(shipment.shipmentStatus);
      return label || '已落地';
    }
    if (truthy(leg.actualDepDate)) return '运输中';
    if (truthy(leg.estimatedArrvlDate) || truthy(leg.arrvlDate)) return '预计到达';
    const operation = str(leg.operationStatus);
    return operation || '待起飞';
  }

  function buildRecords(shipment, now = new Date()) {
    const legs = extractLegs(shipment);
    if (!legs.length) return [];
    const { batches, splitIndex } = splitBatches(legs);
    const total = batches.length;
    return batches.map((batch, index) => {
      const first = batch[0];
      const last = batch[batch.length - 1];
      // 件数取「真正拆批的那一段」：头程分批、二程共用同一趟时（如 180-60538052），
      // 末段件数是整票合计，不能拿来当各批件数。
      const piecesLeg = splitIndex >= 0 && splitIndex < batch.length ? batch[splitIndex] : last;
      const arrival = pickArrival(last);
      const flights = [];
      for (const leg of batch) {
        const number = flightNo(leg);
        if (number && !flights.includes(number)) flights.push(number);
      }
      return AT.records.make({
        flight_no: flights.join('/'),
        origin: (str(first.origin) || str(shipment.origin)).toUpperCase(),
        destination: (str(last.destination) || str(shipment.destination)).toUpperCase(),
        pieces: asInt(piecesLeg.pieces, shipment.pieces),
        departure_time: dateTime(pick(first, 'dep')),
        arrival_time: dateTime(arrival.value),
        arrival_kind: arrival.kind,
        status: batchStatus(last, shipment),
        batch_label: total > 1 ? `${index + 1}/${total}` : '',
      }, now);
    });
  }

  globalThis.__AT_REGISTER({
    code: '180',
    name: '大韩航空货运 Korean Air Cargo',
    page: PAGE,
    timeout: 60000,
    parse: buildRecords,
    async run(ctx) {
      const prefix = ctx.prefix;
      const docNo = ctx.serial;
      ctx.report(`提交大韩航空查询：${prefix}-${docNo}`);

      const { sessionId, token, xsrf, settings, storage } = await session(ctx);
      await waitThrottle();

      const body = {
        payLoad: [{ awbPrefix: prefix, awbDocNo: docNo }],
        generalInfo: {
          sessionId,
          lang: settings.language || storage.lang || 'EN',
          time: new Date().toLocaleString('en-GB', {
            day: '2-digit', month: 'short', year: 'numeric', hour: '2-digit', minute: '2-digit', hour12: false,
          }).replace(',', ''),
          txnId: txnId(),
        },
        userInfo: {
          userId: storage.userId || '',
          agentCode: storage.agentCode || '',
          region: settings.region || storage.region || 'China',
          branch: storage.branch || '',
          userType: settings.user_type || storage.userType || 'GUEST',
        },
      };

      ctx.report('已提交，等待大韩航空返回');
      const headers = {
        Authorization: `Bearer ${token}`,
        'Content-Type': 'application/json;charset=UTF-8',
        Accept: 'application/json, text/plain, */*',
        'Accept-Language': 'en',
      };
      if (xsrf) headers['X-XSRF-TOKEN'] = xsrf;

      const payload = await ctx.http.request(API, {
        method: 'POST',
        json: body,
        headers,
        timeout: 25000,
      });

      const text = payload.text || '';
      const sessionExpired = payload.status === 401 || text.includes('ESC401') || text.includes('ESC504');
      if (payload.status >= 400 && !sessionExpired) {
        throw new AT.ATError(`大韩航空接口返回 HTTP ${payload.status}`, {
          code: 'http', rawExcerpt: ctx.http.excerpt(text),
        });
      }

      if (!sessionExpired) {
        const records = recordsFromPayload(ctx, text);
        if (records.length) {
          ctx.report(`已解析 ${records.length} 条航班信息`);
          return { records, url: PAGE };
        }
      }

      // 接口会话被站方拒绝（ESC401/504）时，退回「页面自己查」：填单点击，等结果渲染出来再读。
      // 页面上下文里的查询等价于用户亲手点，比复刻接口更不容易被风控拦。
      ctx.report('接口会话被拒绝，改用页面查询', 'warn');
      const fallback = await queryViaPage(ctx);
      if (fallback.length) {
        ctx.report(`页面查询解析到 ${fallback.length} 条航班信息`);
        return { records: fallback, url: PAGE };
      }

      throw new AT.ATError(
        '大韩航空拒绝接口会话（ESC401，多为站方风控或会话过期）。已尝试在页面上自动查询但没读到航班数据：'
        + '可以点「立即查询」重试一次，或直接在打开的航司页面里手动查询确认。',
        { code: 'session', rawExcerpt: ctx.http.excerpt(text) },
      );
    },
  });

  /** 接口 JSON -> 记录；非 JSON / 报错返回空数组。 */
  function recordsFromPayload(ctx, text) {
    let data;
    try {
      data = JSON.parse(text);
    } catch {
      return [];
    }
    for (const message of asList(data.messages)) {
      if (str(asMap(message).type).toUpperCase() === 'ERROR') return [];
    }
    const first = Array.isArray(data.payLoad) ? asMap(data.payLoad[0]) : asMap(data.payLoad);
    if (!Object.keys(first).length) return [];
    for (const message of asList(first.bookingMessages)) {
      if (str(asMap(message).type).toUpperCase() === 'ERROR') return [];
    }
    return buildRecords(first);
  }

  /**
   * 页面自动化兜底：填单 -> 点 Track -> 等结果行 -> 按「航班号 + 时间」特征读行。
   * 只接受同时出现航班号和时间的行，避免把页面其它文字当成数据。
   */
  async function queryViaPage(ctx) {
    try {
      ctx.dom.fill('#edit-airline-code--3', ctx.prefix);
      ctx.dom.fill('#edit-awb-number--3', ctx.serial);
      const submit = ctx.dom.q('#edit-submit--10')
        || ctx.dom.q('input[type=submit][value*="Track" i]')
        || ctx.dom.qa('input[type=submit]').at(-1);
      if (submit) ctx.dom.click(submit);
      await AT.waitFor(() => findResultRows().length > 0, { timeout: 25000, interval: 500, label: '大韩航空查询结果' })
        .catch(() => null);
    } catch {
      return [];
    }
    return parsePageRows(findResultRows(), new Date());
  }

  function findResultRows() {
    const flightPattern = /\b[A-Z]{2}\s?\d{2,4}\b/;
    const timePattern = /\d{4}[-/.]\d{1,2}[-/.]\d{1,2}|\d{1,2}[-/]\d{1,2}[-/]\d{4}|\d{1,2}:\d{2}/;
    return ctxlessElements('[role=row], table tr, li, .card, .result-row')
      .filter((element) => {
        const text = (element.innerText || '').replace(/\s+/g, ' ').trim();
        return text.length > 10
          && flightPattern.test(text)
          && timePattern.test(text)
          && !/search|tracking|login|menu/i.test(text.slice(0, 12));
      })
      .filter((element, index, list) => list.indexOf(element) === index)
      .slice(0, 20);
  }

  function ctxlessElements(selector) {
    try {
      return Array.from(document.querySelectorAll(selector));
    } catch {
      return [];
    }
  }

  /** 从结果行文本里提取航班段（保守：必须有航班号 + 落地时间）。 */
  function parsePageRows(elements, now = new Date()) {
    const records = [];
    for (const element of elements) {
      const text = (element.innerText || '').replace(/\s+/g, ' ').trim();
      const flight = /\b([A-Z]{2}\s?\d{2,4})\b/.exec(text);
      if (!flight) continue;
      const times = text.match(/\d{4}[-/.]\d{1,2}[-/.]\d{1,2}(?:[ T]\d{1,2}:\d{2})?|\d{1,2}[-/]\d{1,2}[-/]\d{4}(?:[ T]\d{1,2}:\d{2})?|\d{1,2}:\d{2}/g) ?? [];
      if (!times.length) continue;
      const stations = text.match(/\b[A-Z]{3}\b/g) ?? [];
      const record = AT.records.make({
        flight_no: flight[1].replace(/\s+/g, ''),
        origin: stations[0] || '',
        destination: stations[1] || stations[0] || '',
        departure_time: times[0],
        arrival_time: times.at(-1),
        arrival_kind: /actual|arrived|landed|已落地|实际/i.test(text) ? '实际' : '',
        status: /delivered|已交付/i.test(text) ? '已交付' : (/arrived|已落地|actual/i.test(text) ? '已落地' : ''),
      }, now);
      if (record.arrival_time) records.push(record);
    }
    if (records.length > 1) {
      return records.map((record, index) => ({ ...record, batch_label: `${index + 1}/${records.length}` }));
    }
    return records;
  }
})();
