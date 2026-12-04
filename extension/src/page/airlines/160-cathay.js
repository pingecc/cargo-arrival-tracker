// 160 国泰货运（Cathay Cargo）追踪适配器 —— 浏览器插件的页面内脚本。
//
// 站点：https://www.cathaycargo.com/en-us/track-and-trace.html（AEM + React SPA）
// 接口：POST https://api.cathaypacific.com/cargo-shipments/v1/tracking
//
// 移植自 Go 版 internal/adapters/cathay.go（解析口径逐条对齐，见 cathay_test.go）：
//   - bookingInfo[].bookingStatuses[]：同一航段出现多条即「分批」，每批一行；
//   - 起飞取该批第一程、落地取该批最后一程；
//   - 落地口径：实际（ATD/ATA）> 预计（ETD/ETA）> 计划（STD/STA）；
//   - 状态沿用 Go 版 cathayStatusLabels 的英文->中文映射；
//   - 接口结构回退（递归扫描航班段）也照搬，用于站方改版后的容错。
//
// Go 版因为「接口只接受官网自己发出的请求（Bearer 票据 + 指纹头）+ Akamai 风控」，
// 用 rod 填单点查询、再从 CDP 网络事件里截获响应。插件这边跑在页面自己身上，
// 取数顺序改成：
//   1) 先就地复刻接口请求（同源 Cookie 已具备；只有从页面里找到 Bearer 票据才试，
//      否则 403 白等 12 秒）；
//   2) 接口拿不到 -> 在页面上自动填单点查询（fill / click / waitStable，SPA 不死等秒数）；
//      查询建好会话后再试一次接口，能拿到 JSON 就保住了分批口径；
//   3) 仍然拿不到 JSON -> 读页面渲染出的结果行，按 Go 版 extract.table(take=last)
//      的回退口径产出单条记录（不带分批、不带件数）。
//
// 环境里没有站点会话，以下三点是**按 Go 代码与页面结构推断**、需要用真实单号
// 160-19553936 联调确认的：
//   a) 接口请求体字段名：站方接口没有公开文档，这里按响应里的 airlineCodeNbr /
//      AWBNumber 猜了两种写法（失败会自动回退到页面查询，不会影响出数）；
//   b) Bearer 票据的存放位置：逐个扫 localStorage / sessionStorage / 页面内嵌 JSON，
//      找 authorization、access_token、id_token 这类键（找不到就跳过接口直连）；
//   c) 结果区 DOM 结构：用「表格行里同时出现航班号 + 三字码 + 时间」的通用特征识别，
//      认不出就直接报错，绝不猜落地时间。
//
// 失败文案面向单证员：说清是国泰、什么原因、能不能重试。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const PAGE = 'https://www.cathaycargo.com/en-us/track-and-trace.html';
  const API = 'https://api.cathaypacific.com/cargo-shipments/v1/tracking';

  // 与 config/airlines.json（code=160）capture 步骤一致的选择器。
  const AIRLINE_FIELD = 'input[id$="_airlineCodeField"]';
  const AWB_WRAPPER = '#cargo_multipillsinput--lumi .-warpper';
  const AWB_WRAPPER_ALT = '#cargo_multipillsinput--lumi .-wrapper';
  const AWB_INPUT = '#cargo_multipillsinput--lumi input[type="text"], ' +
    '#cargo_multipillsinput--lumi input:not([type="submit"]):not([type="hidden"]):not([id$="_airlineCodeField"])';
  const SUBMIT = 'input[type=submit].-searchbar-submit';

  // Go 版 cathayStatusLabels（键统一小写比较）。
  const STATUS_LABELS = {
    delivered: '已交付',
    'delivered to consignee/agent': '已交付收货人',
    arrived: '已落地',
    'in transit': '运输中',
    'in progress': '运输中',
    departed: '运输中',
    accepted: '已收货',
    'freight on hand': '货站待运',
    booked: '已订舱',
    confirmed: '已确认',
    'not yet departed': '待起飞',
  };

  // 实际 > 预计 > 计划（Go 版 cathayDepTimeKeys / cathayArrTimeKeys）。
  const DEP_KEYS = [{ key: 'ATD', kind: '实际' }, { key: 'ETD', kind: '预计' }, { key: 'STD', kind: '计划' }];
  const ARR_KEYS = [{ key: 'ATA', kind: '实际' }, { key: 'ETA', kind: '预计' }, { key: 'STA', kind: '计划' }];

  // Go 版 cathayLegKeys：结构回退时的字段别名（比较前统一小写去非字母数字）。
  const LEG_KEYS = {
    flight_no: ['fltno', 'flightno', 'flightnumber', 'fltnbr', 'carrierfltno', 'flight'],
    origin: ['origin', 'originairport', 'depairport', 'departureairport', 'pol', 'from', 'origarprt'],
    destination: ['destination', 'destinationairport', 'arrairport', 'arrivalairport', 'pod', 'to', 'destarprt'],
    departure: ['actualdeparture', 'departuredatetime', 'departuretime', 'dtime', 'atd', 'etd', 'std', 'depdate', 'departuredate'],
    arrival: ['actualarrival', 'arrivaldatetime', 'arrivaltime', 'atime', 'ata', 'eta', 'sta', 'arrdate', 'arrivaldate', 'arrvldate'],
    status: ['shipmentstatus', 'status', 'eventdescription', 'eventdesc', 'lateststatus'],
  };

  // 站方「查不到」提示（只在结果/提示容器里匹配，避免页脚里的 not found 误伤）。
  const NOTICE_PATTERNS = [
    /no\s+(?:record|data|shipment|result|tracking)s?\s+(?:found|available)/i,
    /not\s+found/i,
    /unable\s+to\s+(?:find|locate)/i,
    /invalid\s+(?:awb|air\s?waybill|shipment|airline)/i,
    /please\s+(?:enter|provide|check)\s+(?:a\s+)?(?:valid|correct)/i,
  ];

  const FLIGHT_RE = /\b([A-Z]{2})\s?(\d{2,4})\b/;
  const AIRPORT_RE = /^[A-Z]{3}$/;
  const TIME_RE = /(?:\d{4}[-/]\d{1,2}[-/]\d{1,2}(?:[ T]\d{1,2}:\d{2}(?::\d{2})?)?)|(?:\d{1,2}[ -][A-Za-z]{3}[ -]\d{2,4}\s+\d{1,2}:\d{2})|(?:\d{1,2}:\d{2})/;
  // 三字码位置上的非机场词（航司码、时间字段名、币种、单位…）。
  const NOT_AIRPORT = new Set([
    'AWB', 'STD', 'ETD', 'ATD', 'STA', 'ETA', 'ATA', 'UTC', 'GMT', 'PCS', 'KGS', 'KGM',
    'USD', 'HKD', 'CNY', 'EUR', 'CBM', 'TBD', 'THE', 'AND', 'FOR', 'N/A',
  ]);

  const TOKEN_KEY_RE = /(authorization|access[_-]?token|id[_-]?token|bearertoken|bearer|authtoken|jwt)/i;

  // ------------------------------------------------------------------------
  // 基础取值（对应 Go 的 anyval / cathayAsText / cathayNormKey）
  // ------------------------------------------------------------------------

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const isObject = (value) => Boolean(value) && typeof value === 'object' && !Array.isArray(value);
  const asMap = (value) => (isObject(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);
  const normKey = (key) => String(key).toLowerCase().replace(/[^a-z0-9]/g, '');

  /** 对应 anyval.AsString：数字/布尔按 JSON 习惯转字符串。 */
  function asString(value) {
    if (value === null || value === undefined) return '';
    if (typeof value === 'string') return value;
    if (typeof value === 'boolean') return value ? 'true' : 'false';
    if (typeof value === 'number') return Number.isFinite(value) ? String(value) : '';
    return '';
  }

  /** 对应 anyval.IntPtr：转不成整数返回 null。 */
  function toInt(value) {
    if (typeof value === 'number') return Number.isFinite(value) ? Math.trunc(value) : null;
    if (typeof value !== 'string') return null;
    const text = value.trim();
    if (!text) return null;
    if (/^[+-]?\d+$/.test(text)) return Number.parseInt(text, 10);
    const parsed = Number(text);
    return Number.isFinite(parsed) ? Math.trunc(parsed) : null;
  }

  /** 页面行里的件数常写成 "14 pcs"，比接口更松散，这里宽容一点。 */
  function toPieces(value) {
    const direct = toInt(value);
    if (direct !== null) return direct;
    if (typeof value !== 'string') return null;
    const match = /(\d{1,6})/.exec(value);
    return match ? Number(match[1]) : null;
  }

  /** 对应 Go 的 cathayAsText：对象取 iata / code / value / name / text。 */
  function asText(value) {
    if (value === null || value === undefined) return '';
    if (typeof value === 'string') return value.trim();
    if (typeof value === 'number') return String(value);
    if (isObject(value)) {
      for (const key of ['iata', 'code', 'value', 'name', 'text']) {
        const item = value[key];
        if (item === null || item === undefined || item === '' || item === 0) continue;
        const text = asText(item);
        if (text) return text;
      }
      return '';
    }
    return '';
  }

  /** 对应 Go 的 cathayGet：按别名（已归一化）取第一个非空值。 */
  function getAlias(node, aliases) {
    const map = asMap(node);
    const normalized = {};
    for (const [key, value] of Object.entries(map)) normalized[normKey(key)] = value;
    for (const alias of aliases) {
      if (!Object.prototype.hasOwnProperty.call(normalized, alias)) continue;
      const value = normalized[alias];
      if (value === null || value === undefined) continue;
      if (typeof value === 'string' && value === '') continue;
      if (Array.isArray(value) && value.length === 0) continue;
      if (isObject(value) && Object.keys(value).length === 0) continue;
      return value;
    }
    return null;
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

  /** 对应 Go 的 cathayLooksLikeDateTime。 */
  function looksLikeDateTime(value) {
    if (typeof value !== 'string') return false;
    if (value.length < 8) return false;
    let digits = 0;
    for (const char of value) {
      if (char >= '0' && char <= '9') digits += 1;
    }
    if (digits < 8) return false;
    return /[-/ ]/.test(value) || /[A-Za-z]/.test(value);
  }

  /** 对应 Go 的 cathayFormatDateTime：不像时间就留空，其余交给 time 归一化。 */
  function formatDateTime(value, now) {
    if (!looksLikeDateTime(value)) return '';
    return AT.time.normalizeTimeText(asText(value), [], now);
  }

  /** 对应 Go 的 cathayShipmentStatus 里的状态中文映射。 */
  function statusLabel(raw) {
    const text = str(raw);
    if (!text) return '';
    return STATUS_LABELS[text.toLowerCase()] || text;
  }

  // ------------------------------------------------------------------------
  // 主路径：bookingInfo / bookingStatuses（真实结构，分批依据）
  // ------------------------------------------------------------------------

  function pickTimeValue(status, keys) {
    const map = asMap(status);
    const lower = {};
    for (const [key, value] of Object.entries(map)) lower[String(key).toLowerCase()] = value;
    for (const item of keys) {
      let exists = false;
      let value = null;
      if (Object.prototype.hasOwnProperty.call(map, item.key)) {
        exists = true;
        value = map[item.key];
      } else if (Object.prototype.hasOwnProperty.call(lower, item.key.toLowerCase())) {
        exists = true;
        value = lower[item.key.toLowerCase()];
      }
      if (!exists || value === null || value === undefined) continue;
      const text = asString(value).trim();
      if (!text || text === '-') continue;
      return { value, kind: item.kind };
    }
    return { value: null, kind: '' };
  }

  /** 对应 Go 的 cathayFlightFromStatus：'CX357/11NOV' -> 'CX357'。 */
  function flightFromStatus(status) {
    let raw = asText(asMap(status).flight);
    const index = raw.indexOf('/');
    if (index >= 0) raw = raw.slice(0, index);
    return raw.trim();
  }

  /** 对应 Go 的 cathayShipmentStatus：latestStatus -> shipHistory -> 空。 */
  function shipmentStatus(payload) {
    const latest = asMap(payload.latestStatus);
    if (Object.keys(latest).length) {
      const direct = asText(latest.status);
      if (direct) return statusLabel(direct);
      const items = asList(latest.items);
      if (items.length) {
        const first = asMap(items[0]);
        const text = asText(first.statusMsgDisplay) || asText(first.statusMsg);
        if (text) return statusLabel(text);
      }
    }
    const history = asList(payload.shipHistory);
    if (history.length) {
      const first = asMap(history[0]);
      const text = asText(first.statusMsgDisplay) || asText(first.statusMsg);
      if (text) return statusLabel(text);
    }
    return '';
  }

  function recordsFromBookingInfo(bookingInfo, payload, now) {
    const legs = [];
    for (const item of bookingInfo) {
      if (!isObject(item)) continue;
      const statuses = asList(item.bookingStatuses).filter(isObject);
      const total = item.totalPcs === null || item.totalPcs === undefined ? item.pieces : item.totalPcs;
      legs.push({
        from: asText(item.from).toUpperCase(),
        to: asText(item.to).toUpperCase(),
        total,
        statuses,
      });
    }
    if (!legs.length) return [];

    // 同一航段多条 bookingStatuses = 分批；批次数取最长的那一段。
    let count = 1;
    for (const leg of legs) count = Math.max(count, leg.statuses.length);
    const status = shipmentStatus(payload);

    const records = [];
    for (let index = 0; index < count; index += 1) {
      const chosen = legs.map((leg) => {
        if (!leg.statuses.length) return {};
        return index < leg.statuses.length
          ? leg.statuses[index]
          : leg.statuses[leg.statuses.length - 1];
      });
      const first = chosen[0];
      const last = chosen[chosen.length - 1];
      const departure = pickTimeValue(first, DEP_KEYS);
      const arrival = pickTimeValue(last, ARR_KEYS);

      let pieces = toInt(asMap(last).pieces);
      if (pieces === null) pieces = toInt(legs[legs.length - 1].total);
      if (pieces === null) pieces = toInt(payload.pieces);

      const flights = chosen.map((entry) => flightFromStatus(entry));
      records.push(AT.records.make({
        flight_no: dedupe(flights).join('/'),
        origin: legs[0].from,
        destination: legs[legs.length - 1].to,
        departure_time: formatDateTime(departure.value, now),
        arrival_time: formatDateTime(arrival.value, now),
        arrival_kind: arrival.kind,
        status,
        pieces,
        batch_label: count > 1 ? `${index + 1}/${count}` : '',
      }, now));
    }
    return records;
  }

  // ------------------------------------------------------------------------
  // 结构回退：递归扫描航班段（Go 版 cathayRecordsByScanning）
  // ------------------------------------------------------------------------

  function flightNo(leg) {
    const raw = getAlias(leg, LEG_KEYS.flight_no);
    if (isObject(raw)) {
      const carrier = asText(raw.carCode) || asText(raw.carrier) || asText(raw.code);
      const number = asText(raw.fltNo) || asText(raw.number) || asText(raw.no);
      if (carrier && number) return `${carrier}${number}`;
      return number || carrier;
    }
    return asText(raw);
  }

  function arrivalKind(leg) {
    const keys = new Set(Object.keys(asMap(leg)).map(normKey));
    if (keys.has('actualarrival') || keys.has('ata')) return '实际';
    if (keys.has('eta') || keys.has('estimatedarrival')) return '预计';
    if (keys.has('sta') || keys.has('arrdate') || keys.has('arrivaldate') || keys.has('arrvldate')) return '计划';
    return '';
  }

  function collectLegs(node, accumulator, depth) {
    if (depth > 8) return;
    if (Array.isArray(node)) {
      for (const item of node) collectLegs(item, accumulator, depth + 1);
      return;
    }
    if (!isObject(node)) return;
    const hasFlight = getAlias(node, LEG_KEYS.flight_no) !== null;
    const hasRoute = getAlias(node, LEG_KEYS.origin) !== null && getAlias(node, LEG_KEYS.destination) !== null;
    const hasTime = looksLikeDateTime(getAlias(node, LEG_KEYS.departure))
      || looksLikeDateTime(getAlias(node, LEG_KEYS.arrival));
    if (hasTime && (hasFlight || hasRoute)) accumulator.push(node);
    for (const value of Object.values(node)) collectLegs(value, accumulator, depth + 1);
  }

  function collectShipments(node, accumulator, depth) {
    if (depth > 6) return;
    if (Array.isArray(node)) {
      for (const item of node) collectShipments(item, accumulator, depth + 1);
      return;
    }
    if (!isObject(node)) return;
    const keys = new Set(Object.keys(node).map(normKey));
    for (const wanted of ['awb', 'awbnumber', 'airlinecodenbr', 'airwaybillnumber']) {
      if (keys.has(wanted)) {
        accumulator.push(node);
        break;
      }
    }
    for (const value of Object.values(node)) collectShipments(value, accumulator, depth + 1);
  }

  function recordsByScanning(payload, now) {
    const shipments = [];
    collectShipments(payload, shipments, 0);

    const groups = [];
    if (shipments.length) {
      for (const shipment of shipments) {
        const legs = [];
        collectLegs(shipment, legs, 0);
        groups.push(legs);
      }
    } else {
      const legs = [];
      collectLegs(payload, legs, 0);
      groups.push(legs);
    }

    const records = [];
    const total = groups.length;
    groups.forEach((legs, index) => {
      if (!legs.length) return;
      const first = legs[0];
      const last = legs[legs.length - 1];
      records.push(AT.records.make({
        flight_no: dedupe(legs.map((leg) => flightNo(leg))).join('/'),
        origin: asText(getAlias(first, LEG_KEYS.origin)).toUpperCase(),
        destination: asText(getAlias(last, LEG_KEYS.destination)).toUpperCase(),
        departure_time: formatDateTime(getAlias(first, LEG_KEYS.departure), now),
        arrival_time: formatDateTime(getAlias(last, LEG_KEYS.arrival), now),
        arrival_kind: arrivalKind(last),
        status: asText(getAlias(last, LEG_KEYS.status)),
        pieces: null,
        batch_label: total > 1 ? `${index + 1}/${total}` : '',
      }, now));
    });
    return records;
  }

  // ------------------------------------------------------------------------
  // 页面回退：把渲染出来的结果行当成一条记录（Go 版 extract.table take=last）
  // ------------------------------------------------------------------------

  function rowKind(text) {
    const value = str(text).toLowerCase();
    if (!value) return '';
    if (/estimated|expected|eta\b|forecast/.test(value)) return '预计';
    if (/scheduled|planned|schedule|sta\b|std\b/.test(value)) return '计划';
    if (/actual|landed|arrived|delivered|ata\b/.test(value)) return '实际';
    return '';
  }

  function normalizeRow(row, now) {
    const object = asMap(row);
    const arrivalRaw = str(object.arrival_time) || str(object.arrivalTime) || str(object.arrival)
      || str(object.arr) || asString(getAlias(object, LEG_KEYS.arrival));
    const departureRaw = str(object.departure_time) || str(object.departureTime) || str(object.departure)
      || str(object.dep) || asString(getAlias(object, LEG_KEYS.departure));
    return {
      flight: str(object.flight_no) || str(object.flightNo) || str(object.flight) || flightNo(object),
      origin: (str(object.origin) || str(object.from)).toUpperCase().slice(0, 3),
      destination: (str(object.destination) || str(object.to)).toUpperCase().slice(0, 3),
      departure: formatDateTime(departureRaw, now),
      arrival: formatDateTime(arrivalRaw, now),
      status: str(object.status) || str(object.shipmentStatus),
      pieces: toPieces(object.pieces) ?? toPieces(object.pcs),
      kind: str(object.arrival_kind) || str(object.arrivalKind) || str(object.kind)
        || rowKind(`${str(object.text)} ${str(object.status)}`),
      text: str(object.text),
    };
  }

  /**
   * 页面行 -> 记录。
   * 相邻两行首尾相接（上一行到达站 = 下一行出发站）时视为同一票的多程，
   * 合成一条（起飞取首程、落地取末程）；否则按 Go 回退口径取最后一行。
   */
  function recordsFromRows(rows, now) {
    // 没有时间的行不产出记录：宁可报「没读到」，也不给单证员一个假落地时间
    const list = rows.map((row) => normalizeRow(row, now))
      .filter((row) => row.arrival || row.departure);
    if (!list.length) return [];

    let chained = list.length > 1;
    for (let index = 1; index < list.length; index += 1) {
      const previous = list[index - 1];
      const current = list[index];
      if (!current.origin || !previous.destination || current.origin !== previous.destination) {
        chained = false;
        break;
      }
    }
    const chosen = chained ? list : [list[list.length - 1]];
    const first = chosen[0];
    const last = chosen[chosen.length - 1];
    const status = statusLabel(last.status || first.status);

    return [AT.records.make({
      flight_no: dedupe(chosen.map((row) => row.flight)).join('/'),
      origin: first.origin || last.origin,
      destination: last.destination || first.destination,
      departure_time: first.departure,
      arrival_time: last.arrival,
      arrival_kind: last.kind || rowKind(status),
      status,
      pieces: first.pieces ?? last.pieces,
      batch_label: '',
    }, now)];
  }

  // ------------------------------------------------------------------------
  // 对外解析入口（单测直接调用）
  // ------------------------------------------------------------------------

  /**
   * @param {object|Array} payload 站内接口 JSON，或页面提取出来的行
   * @param {Date} [now]
   * @returns {Array<object>} 经 AT.records.make 归一化的记录
   */
  function parse(payload, now = new Date()) {
    if (Array.isArray(payload)) return recordsFromRows(payload, now);
    const object = asMap(payload);
    const rows = asList(object.rows);
    if (rows.length) return recordsFromRows(rows, now);
    const bookingInfo = asList(object.bookingInfo);
    if (bookingInfo.length) return recordsFromBookingInfo(bookingInfo, object, now);
    return recordsByScanning(object, now);
  }

  // ------------------------------------------------------------------------
  // 页面自动化（只用 ctx.dom 的 fill / click / press / waitFor / waitStable）
  // ------------------------------------------------------------------------

  /** 等查询表单就绪；等不到抛 session（后台会刷新页面重跑一次）。 */
  async function readyForm(ctx) {
    try {
      await ctx.dom.waitFor(AIRLINE_FIELD, { timeout: 25000 });
    } catch {
      throw new AT.ATError(
        '国泰追踪页没有加载出查询表单（常见于被站方风控拦截，或页面还没就绪）；已请求刷新页面后重试一次',
        { code: 'session' },
      );
    }
    // 表单出现后等 DOM 安静，避免 React 还没挂完事件就去填
    await ctx.dom.waitStable({ quiet: 600, timeout: 5000 });
  }

  async function fillPrefix(ctx) {
    for (let attempt = 0; attempt < 3; attempt += 1) {
      try {
        const input = ctx.dom.q(AIRLINE_FIELD);
        if (input) {
          ctx.dom.fill(input, ctx.prefix);
          if (str(input.value) === str(ctx.prefix)) return;
        }
      } catch {
        /* React 重渲染导致节点失效时重试 */
      }
      await AT.sleep(300);
    }
    throw new AT.ATError('国泰页面上的航司代码输入框填不进去（页面刚被重渲染），请刷新后重试', { code: 'dom' });
  }

  async function fillSerial(ctx) {
    let wrapper = null;
    for (const selector of [AWB_WRAPPER, AWB_WRAPPER_ALT]) {
      try {
        wrapper = await ctx.dom.waitFor(selector, { timeout: 6000 });
        break;
      } catch {
        wrapper = null;
      }
    }
    if (!wrapper) {
      throw new AT.ATError('国泰页面上找不到运单号输入区（页面结构与预期不符），请刷新后重试', { code: 'dom' });
    }

    let opened = false;
    for (let attempt = 0; attempt < 3; attempt += 1) {
      try {
        if (!opened) {
          // 点开 pill 后组件内部才会出现真正接收输入的 input（同 Go 版 click + InsertText）
          ctx.dom.click(wrapper);
          opened = true;
          await ctx.dom.waitFor(AWB_INPUT, { timeout: 5000 });
        }
        const input = ctx.dom.q(AWB_INPUT) || document.activeElement;
        if (input && typeof input.tagName === 'string' && /^input$/i.test(input.tagName)) {
          ctx.dom.fill(input, ctx.serial);
          if (str(input.value) === str(ctx.serial)) return;
        }
      } catch {
        /* 组件重渲染后重试 */
      }
      await AT.sleep(300);
    }
    throw new AT.ATError('国泰页面上的运单号输入框没能写入 8 位序号（组件被重渲染），请刷新后重试', { code: 'dom' });
  }

  function clickSubmit(ctx) {
    try {
      ctx.dom.click(SUBMIT);
      return;
    } catch {
      /* 换按文字找按钮 */
    }
    try {
      ctx.dom.clickText('Track', { tag: 'button,input', exact: false, avoid: 'trace' });
      return;
    } catch {
      /* 再退一步：回车提交 */
    }
    const input = ctx.dom.q(AWB_INPUT) || ctx.dom.q(AIRLINE_FIELD);
    if (input) {
      ctx.dom.press('Enter', input);
      return;
    }
    throw new AT.ATError('国泰页面上找不到查询按钮，查询没能提交（页面可能被风控替换），请刷新后重试', { code: 'dom' });
  }

  async function submitQuery(ctx) {
    ctx.report('在国泰页面上填写航司代码与运单号');
    await fillPrefix(ctx);
    await fillSerial(ctx);
    ctx.report('点击国泰查询按钮');
    clickSubmit(ctx);
  }

  // ------------------------------------------------------------------------
  // 读页面结果
  // ------------------------------------------------------------------------

  /** 在结果/提示容器里找「查不到 / 格式不对」这类提示（只看可见容器，避免旧结果残留）。 */
  function findNotice(ctx) {
    const scopes = ctx.dom.qa('[class*="result"],[class*="Result"],[class*="notice"],[class*="Notice"],' +
      '[class*="error"],[class*="Error"],[role="alert"]');
    for (const scope of scopes) {
      if (!ctx.dom.visible(scope)) continue;
      const text = ctx.dom.text(scope);
      if (!text || text.length > 400) continue;
      if (NOTICE_PATTERNS.some((pattern) => pattern.test(text))) return text;
    }
    return '';
  }

  function parseRowCells(cells) {
    const rowText = cells.join(' ');
    const flightMatch = FLIGHT_RE.exec(rowText);
    const flight = flightMatch ? `${flightMatch[1]}${flightMatch[2]}` : '';
    const times = [];
    const airports = [];
    let status = '';
    let pieces = null;

    for (const cell of cells) {
      if (cell.length <= 40 && TIME_RE.test(cell)) {
        times.push(cell);
        continue;
      }
      if (AIRPORT_RE.test(cell) && !NOT_AIRPORT.has(cell)) {
        airports.push(cell);
        continue;
      }
      const pieceMatch = /^(\d{1,3})$/.exec(cell) || /^(\d{1,4})\s*(?:pcs|pc|pieces)\b/i.exec(cell);
      if (pieceMatch) {
        pieces = Number(pieceMatch[1]);
        continue;
      }
      if (cell.length >= 3) status = cell;
    }

    if (!flight && !times.length) return null;
    return {
      flight,
      origin: airports[0] || '',
      destination: airports.length > 1 ? airports[airports.length - 1] : '',
      departure: times.length > 1 ? times[0] : '',
      arrival: times.length ? times[times.length - 1] : '',
      status,
      pieces,
      kind: rowKind(rowText),
      text: rowText,
    };
  }

  /** 从页面表格里收「航班号 + 三字码 + 时间」齐全的行（站点改版时这里最易失效）。 */
  function harvestRows(ctx) {
    // 优先读表头带 flight / origin / destination 的结果表，避免把航班时刻表当运单轨迹。
    const preferred = [];
    const fallback = [];
    for (const table of ctx.dom.qa('table')) {
      const header = ctx.dom.text(table).toLowerCase();
      const isResult = /flight/.test(header) && /(origin|destination|from|to)/.test(header);
      const target = isResult ? preferred : fallback;
      for (const row of ctx.dom.qa('tr', table)) {
        if (target.length >= 200) break;
        const cells = ctx.dom.qa('td,th', row).map((cell) => ctx.dom.text(cell)).filter(Boolean);
        if (cells.length < 3) continue;
        const parsed = parseRowCells(cells);
        if (parsed) target.push(parsed);
      }
    }
    return preferred.length ? preferred : fallback;
  }

  /** 等结果出来（先看结果行，再看错误提示）；超时不抛错，交给调用方决定文案。 */
  async function waitOutcome(ctx, timeout) {
    try {
      return await AT.waitFor(() => {
        const rows = harvestRows(ctx);
        if (rows.length) return { kind: 'rows', rows, text: '' };
        const notice = findNotice(ctx);
        if (notice) return { kind: 'notice', rows: [], text: notice };
        return null;
      }, { timeout, interval: 500, label: '国泰查询结果' });
    } catch {
      return { kind: 'timeout', rows: [], text: '' };
    }
  }

  // ------------------------------------------------------------------------
  // 站内接口直连（复刻页面自己的请求）
  // ------------------------------------------------------------------------

  function stripBearer(value) {
    return str(value).replace(/^Bearer\s+/i, '').trim();
  }

  function tokenFromJson(text) {
    const value = str(text);
    if (!value || (value[0] !== '{' && value[0] !== '[')) return '';
    const match = /"(?:access_token|accessToken|id_token|idToken|bearerToken|authorization|token)"\s*:\s*"([^"]{16,})"/i.exec(value);
    return match ? stripBearer(match[1]) : '';
  }

  /** 从页面存储/内嵌配置里找 Bearer 票据（HttpOnly Cookie 由浏览器自动带，不在这里）。 */
  function findBearerToken() {
    for (const name of ['localStorage', 'sessionStorage']) {
      let store = null;
      try {
        store = globalThis[name];
      } catch {
        store = null;
      }
      if (!store) continue;
      let length = 0;
      try {
        length = store.length;
      } catch {
        continue;
      }
      for (let index = 0; index < length; index += 1) {
        let key = '';
        let value = '';
        try {
          key = str(store.key(index));
          value = str(store.getItem(key));
        } catch {
          continue;
        }
        if (!value) continue;
        const fromJson = tokenFromJson(value);
        if (fromJson) return fromJson;
        if (TOKEN_KEY_RE.test(key) && value.length >= 16 && !/\s/.test(value)) return stripBearer(value);
      }
    }
    try {
      const html = document.documentElement?.innerHTML || '';
      const match = /"(?:access_token|accessToken|id_token|idToken|bearerToken|authorization)"\s*:\s*"([^"]{16,})"/i.exec(html);
      if (match) return stripBearer(match[1]);
    } catch {
      /* ignore */
    }
    return '';
  }

  /**
   * 试一次站内接口。拿不到可用数据返回 null（不抛错），由页面查询兜底。
   * 请求体字段名是推断值：站方接口无公开文档，用两种最可能的写法各试一次。
   */
  async function tryApi(ctx) {
    const token = findBearerToken();
    if (!token) {
      ctx.report('页面里没有可用的国泰接口令牌，转为页面自动填单查询');
      return null;
    }

    const bodies = [
      { airlineCodeNbr: ctx.prefix, AWBNumber: ctx.serial, language: 'en-us' },
      { awbPrefix: ctx.prefix, awbNumber: ctx.serial, language: 'en-us' },
    ];

    for (const body of bodies) {
      let response = null;
      try {
        response = await ctx.http.request(API, {
          method: 'POST',
          headers: {
            Accept: 'application/json, text/plain, */*',
            'Accept-Language': 'en-US,en;q=0.9',
            Authorization: `Bearer ${token}`,
          },
          json: body,
          timeout: 12000,
          credentials: 'include',
        });
      } catch (error) {
        ctx.report(`国泰接口直连失败（${AT.excerpt(error?.message || String(error), 120)}），转为页面查询`, 'warn');
        return null;
      }

      if (response.status === 401 || response.status === 403) {
        ctx.report(`国泰接口拒绝直连（HTTP ${response.status}，Akamai 风控），转为页面查询`, 'warn');
        return null;
      }
      if (!response.ok) continue;

      try {
        const payload = JSON.parse(response.text);
        // 站方业务错误（Go 版 Fetch 里同样先判 error 字段），不当作成功数据
        if (isObject(payload) && payload.error) {
          const detail = asMap(payload.error);
          ctx.report(`国泰接口返回错误：${asText(detail.message) || asText(detail.code) || '未知错误'}，转为页面查询`, 'warn');
          return null;
        }
        if (parse(payload).length) return payload;
      } catch {
        /* 非 JSON：试下一种请求体写法 */
      }
    }
    return null;
  }

  // ------------------------------------------------------------------------

  /** 只有带时间的记录才算拿到数据，避免把「已订舱但还没航班段」的空壳当成功。 */
  function usable(records) {
    return (records || []).filter((record) => record && (record.arrival_time || record.departure_time));
  }

  globalThis.__AT_REGISTER({
    code: '160',
    name: '国泰货运 Cathay Cargo',
    page: PAGE,
    timeout: 120000,
    parse,
    async run(ctx) {
      const number = `${ctx.prefix}-${ctx.serial}`;
      ctx.report(`提交国泰货运查询：${number}`);

      await readyForm(ctx);

      // 1) 先就地复刻接口请求（同源 Cookie 已具备）
      let payload = await tryApi(ctx);
      let records = usable(payload ? parse(payload) : []);
      let source = records.length ? '站内接口' : '';

      if (!records.length) {
        // 2) 页面自动填单点查询
        await submitQuery(ctx);
        const outcome = await waitOutcome(ctx, 24000);

        if (outcome.kind === 'notice') {
          throw new AT.ATError(
            `国泰货运查不到运单 ${number}：${AT.excerpt(outcome.text, 160)}（站点提示，请先核对运单号；确认无误可稍后重试）`,
            { code: 'not-found' },
          );
        }

        // 查询已经把会话跑起来了，再试一次接口：能拿到 JSON 就保住分批口径
        payload = await tryApi(ctx);
        records = usable(payload ? parse(payload) : []);
        if (records.length) source = '站内接口';

        if (!records.length) {
          if (outcome.kind === 'timeout') {
            throw new AT.ATError(
              '等待国泰查询结果超时（24 秒）：页面没有出现结果区，通常是被 Akamai 风控拦截或站点响应慢；稍后重试一般可恢复',
              { code: 'timeout' },
            );
          }
          // 3) 接口拿不到，读页面渲染出来的行（Go 版 extract.table take=last 口径）
          records = usable(recordsFromRows(outcome.rows.length ? outcome.rows : harvestRows(ctx)));
          if (records.length) {
            source = '页面结果';
            ctx.report('没有截获到国泰接口数据，已按页面显示的结果取数（分批与件数可能不准）', 'warn');
          }
        }
      }

      if (!records.length) {
        throw new AT.ATError(
          `国泰货运返回了运单 ${number} 的页面，但没有可用的航班落地信息（可能还没有轨迹，或结果区结构与预期不符）；` +
          '请人工到国泰追踪页核对一次，或稍后重试',
          { code: 'empty' },
        );
      }

      ctx.report(`已从${source || '页面'}解析 ${records.length} 条落地信息`);
      return { records, url: ctx.page?.url || PAGE };
    },
  });
})();