// 079 菲律宾航空货运（Philippine Airlines Cargo）追踪适配器。
//
// track-trace.com/aircargo 把 079 路由到 https://cargo.pal.com.ph，站点追踪页是
// jQuery + Kendo，真正的数据来自一个匿名可用的 WCF 接口：
//
//   GET /Services/Shipment/AWBTrackingService.svc/GetAWBTrackingRecord
//       ?AWBNo=<8 位序号>&BasedOn=0&AccountSNo=0&flag=0
//       &CarrierCode=<3 位前缀>&AWBTrackingCaptchaCode=
//
// 接口不需要验证码（页面上的 AWBTrackingCaptchaCode 传空串即可），返回的是
// **二次编码的 JSON**（响应体是一段被引号包起来的 JSON 字符串），解两层后得到：
//
//   Table0 订舱/运单明细（每换一次状态一行，Origin/Destination 是订舱城市对）
//   Table1 参考号、Table2 汇总
//   Table3 全程节点（Action / Station / FlightNo / ETD / ETA /
//          ActualDepTime / ActualArrivalTime / Origin / Destination），每段航班多行
//   Table4 杂项
//
// 分段只能靠 Table3：Table0 的 Origin/Destination 是订舱口径（SEL→YTO），实际航段
// （ICN→MNL→YYZ）只出现在 Table3 里。落地时间取**最后一段航班**的目的站实际到达
// （ActualArrivalTime，缺省用 ETA），起飞取第一段的实际起飞。
//
// 字段口径与 Go 版 internal/adapters/pal.go 一致（一票一行，多程航班号用 / 连接，
// 节点动作按 palActionLabels 映射成中文）。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const BASE = 'https://cargo.pal.com.ph';
  const API = `${BASE}/Services/Shipment/AWBTrackingService.svc/GetAWBTrackingRecord`;
  const PAGE = `${BASE}/HtmlFiles/AWBTracking/AWBTracking.html`;

  // PAL 的时间写法：28 Oct 26 20:30 / 28 Oct 2026 / 20-Nov-2026 14:42 /
  // 20:30 28 Oct 26。前几种 normalizeTime 认不全，这里按 Go 版 palLayouts 补上。
  const TIME_LAYOUTS = [
    '02 Jan 06 15:04',
    '02 Jan 2006 15:04',
    '15:04 02 Jan 06',
    '15:04 02 Jan 2006',
    '02 Jan 06',
    '02 Jan 2006',
    '02-Jan-2006 15:04',
  ];

  // 节点动作码 -> 中文（页面原样是 3 字母 IATA 动作码）。
  const ACTION_LABELS = {
    BKD: '已订舱',
    EXE: '已执行订舱',
    RCS: '已收货',
    MAN: '已理货',
    PRE: '已预报',
    DEP: '已起飞',
    ARR: '已落地',
    RCF: '已到港',
    NFD: '未到港',
    DLV: '已交付',
    TDD: '已转运',
    TFD: '已转运',
  };
  const ARRIVAL_ACTIONS = ['ARR', 'RCF', 'DLV', 'NFD'];
  const DEPARTURE_ACTIONS = ['DEP', 'TDD', 'TFD'];

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);

  /** Table3 的行（丢掉非对象的脏数据）。 */
  function tableRows(payload, key) {
    return asList(asMap(payload)[key]).map(asMap).filter((row) => Object.keys(row).length);
  }

  // -------------------------------------------------------------------------
  // 二次编码的 JSON
  // -------------------------------------------------------------------------

  /**
   * 解开「二次编码」的 JSON：先看整段是不是被引号包起来的字符串。
   * 返回 null 表示站点明确说没有数据（响应体是 null / "null"）。
   */
  function decodePayload(body) {
    let text = str(body);
    if (!text) throw new AT.ATError('菲律宾航空接口返回空内容', { code: 'empty' });
    if (/^null$/i.test(text)) return null;

    if (text.startsWith('"')) {
      let inner;
      try {
        inner = JSON.parse(text);
      } catch {
        throw new AT.ATError('菲律宾航空接口返回格式异常（外层字符串解码失败）', {
          code: 'bad-json',
          rawExcerpt: AT.http.excerpt(text, 300),
        });
      }
      if (typeof inner !== 'string') {
        throw new AT.ATError('菲律宾航空接口返回格式异常（外层不是字符串）', {
          code: 'bad-json',
          rawExcerpt: AT.http.excerpt(text, 300),
        });
      }
      text = str(inner);
      if (!text || /^null$/i.test(text)) return null;
    }

    if (!text.startsWith('{')) {
      throw new AT.ATError(`菲律宾航空接口返回了非 JSON 内容：${AT.http.excerpt(text, 200)}`, {
        code: 'bad-json',
        rawExcerpt: AT.http.excerpt(text),
      });
    }
    try {
      return JSON.parse(text);
    } catch {
      throw new AT.ATError('菲律宾航空接口返回解析失败（内层 JSON 不合法）', {
        code: 'bad-json',
        rawExcerpt: AT.http.excerpt(text),
      });
    }
  }

  // -------------------------------------------------------------------------
  // 时间
  // -------------------------------------------------------------------------

  /** 规范成 "YYYY-MM-DD HH:MM"；认不出时返回清洗后的原文。 */
  function normalizeTime(value, now) {
    const text = AT.time.cleanText(value);
    if (!text) return '';
    return str(AT.time.normalizeTimeText(text, TIME_LAYOUTS, now));
  }

  /** 依次取第一个「带钟点」的时间（排除 28 Oct 26 这种只有日期的值）。 */
  function clockTime(values, now) {
    for (const value of values) {
      const normalized = normalizeTime(value, now);
      if (!normalized || normalized.endsWith(' 00:00')) continue;
      return normalized;
    }
    return '';
  }

  function actionLabel(action) {
    const code = str(action).toUpperCase();
    return ACTION_LABELS[code] !== undefined ? ACTION_LABELS[code] : code;
  }

  /**
   * 一条节点记录上的时间与类型（实际 / 预计 / 计划），Go 版 palEventTime。
   * @returns {{value: string, kind: string}}
   */
  function eventTime(row, now) {
    const action = str(row.Action).toUpperCase();
    if (ARRIVAL_ACTIONS.includes(action)) {
      const actual = clockTime([row.ActualArrivalTime], now);
      if (actual) return { value: actual, kind: '实际' };
      const planned = clockTime([row.ETA], now);
      if (planned) return { value: planned, kind: '预计' };
      return { value: '', kind: '' };
    }
    // 起飞动作与其它动作一样看 ActualDepTime / ETD（Go 版 default 分支同此）。
    const actual = clockTime([row.ActualDepTime], now);
    if (actual) return { value: actual, kind: '实际' };
    // ETD 是「计划起飞」，起飞动作与其它动作都是这个口径（Go 版两个分支一致）。
    const planned = clockTime([row.ETD], now);
    if (planned) return { value: planned, kind: '计划' };
    return { value: '', kind: '' };
  }

  // -------------------------------------------------------------------------
  // 航段与节点
  // -------------------------------------------------------------------------

  /** 按 Table3 的节点把运单拆成航段（Table0 是订舱口径，不能用来分段）。 */
  function buildLegs(payload, now) {
    const rows = tableRows(payload, 'Table3');
    const legs = [];
    const index = new Map();

    for (const row of rows) {
      // 航班号统一转大写保留（页面里是 PR-403 这种写法，不拆成 PR403）。
      const flightNo = str(row.FlightNo).toUpperCase();
      const origin = str(row.Origin).toUpperCase();
      const destination = str(row.Destination).toUpperCase();
      if (!flightNo || !origin || !destination) continue;

      const key = `${flightNo}|${origin}|${destination}`;
      let position = index.get(key);
      if (position === undefined) {
        position = legs.length;
        index.set(key, position);
        legs.push({
          flightNo, origin, destination,
          pieces: '', depTime: '', depKind: '', arrTime: '', arrKind: '', order: position,
        });
      }

      const leg = legs[position];
      const actualPieces = str(row.ActualPieces);
      if (actualPieces && !leg.pieces) leg.pieces = actualPieces;
      if (!leg.pieces) {
        const pieces = str(row.Pieces);
        if (pieces) leg.pieces = pieces;
      }

      const action = str(row.Action).toUpperCase();
      if (ARRIVAL_ACTIONS.includes(action)) {
        const actual = clockTime([row.ActualArrivalTime], now);
        if (actual) {
          leg.arrTime = actual;
          leg.arrKind = '实际';
        }
      } else if (DEPARTURE_ACTIONS.includes(action)) {
        const actual = clockTime([row.ActualDepTime], now);
        if (actual) {
          leg.depTime = actual;
          leg.depKind = '实际';
        }
      }
    }

    // 没有实际时刻的航段，退回同航段的 ETD / ETA。
    for (const leg of legs) {
      if (leg.depTime && leg.arrTime) continue;
      for (const row of rows) {
        if (str(row.FlightNo).toUpperCase() !== leg.flightNo) continue;
        if (str(row.Origin).toUpperCase() !== leg.origin) continue;
        if (str(row.Destination).toUpperCase() !== leg.destination) continue;
        if (!leg.depTime) {
          const planned = clockTime([row.ETD], now);
          if (planned) {
            leg.depTime = planned;
            leg.depKind = '计划';
          }
        }
        if (!leg.arrTime) {
          const planned = clockTime([row.ETA], now);
          if (planned) {
            leg.arrTime = planned;
            leg.arrKind = '预计';
          }
        }
      }
    }

    // 按起飞时间排程；没有起飞时间的航段按出现顺序排（Go 版同样退回 order）。
    legs.sort((left, right) => {
      if (!left.depTime || !right.depTime) return left.order - right.order;
      if (left.depTime === right.depTime) return 0;
      return left.depTime < right.depTime ? -1 : 1;
    });
    return legs;
  }

  /** 全程节点（按时间排序、去重）。 */
  function buildMilestones(payload, now) {
    const items = [];
    const seen = new Set();
    for (const row of tableRows(payload, 'Table3')) {
      const time = eventTime(row, now).value;
      if (!time) continue;
      const action = str(row.Action).toUpperCase();
      const item = {
        time,
        station: str(row.Station).toUpperCase(),
        flight: str(row.FlightNo).toUpperCase(),
        event: actionLabel(action),
        desc: `${str(row.Origin)}→${str(row.Destination)}`,
      };
      const key = `${item.time}|${item.station}|${item.flight}|${item.event}`;
      if (seen.has(key)) continue;
      seen.add(key);
      items.push(item);
    }
    items.sort((left, right) => {
      if (left.time === right.time) return 0;
      return left.time < right.time ? -1 : 1;
    });
    return items;
  }

  /** 件数：优先最后一段，其次第一段；非正整数忽略。 */
  function pickPieces(legs) {
    const last = legs[legs.length - 1];
    const first = legs[0];
    for (const leg of [last, first]) {
      const value = Number(str(leg.pieces));
      if (Number.isFinite(value) && value > 0) return Math.trunc(value);
    }
    return null;
  }

  /** 组装成统一记录（一票一行，多程航班号用 / 连接）。 */
  function buildRecords(payload, now) {
    if (!payload || typeof payload !== 'object' || Array.isArray(payload)) return [];
    const legs = buildLegs(payload, now);
    if (!legs.length) return [];

    const flights = legs.map((leg) => leg.flightNo).filter((flight) => flight);
    const first = legs[0];
    const last = legs[legs.length - 1];

    const milestones = buildMilestones(payload, now);
    const status = milestones.length ? milestones[milestones.length - 1].event : '';

    // 落地口径：最后一段航班的目的站到达；该段没有到达时间时退回它的起飞时间。
    let arrival = last.arrTime;
    let arrivalKind = last.arrKind;
    if (!arrival) {
      arrival = last.depTime;
      arrivalKind = last.depKind;
    }

    const record = {
      flight_no: flights.join('/'),
      origin: first.origin,
      destination: last.destination,
      departure_time: first.depTime,
      arrival_time: arrival,
      arrival_kind: arrivalKind,
      status,
      pieces: pickPieces(legs),
      batch_label: '',
    };
    // Go 版给 PAL 也带上了全程节点（README 说 112/784 之外不必返回，这里为了与
    // Go 版口径一致保留；面板不渲染时也不会影响落地字段）。
    if (milestones.length) record.milestones = milestones;
    return [AT.records.make(record, now)];
  }

  /**
   * 纯解析：输入接口返回（对象 / 二次编码的字符串），输出记录数组。
   *
   * @param {object|string} payload 接口原文或已解开的对象
   * @param {Date} [now] 参照时间（无年份的时间靠它补年份）
   */
  function parse(payload, now = new Date()) {
    const reference = now instanceof Date ? now : new Date();
    let decoded = payload;
    if (typeof payload === 'string') decoded = decodePayload(payload);
    else if (!payload || typeof payload !== 'object' || Array.isArray(payload)) return [];
    if (!decoded) return [];
    return buildRecords(decoded, reference);
  }

  globalThis.__AT_REGISTER({
    code: '079',
    name: '菲律宾航空货运 Philippine Airlines Cargo',
    page: PAGE,
    timeout: 45000,
    parse,
    async run(ctx) {
      const prefix = ctx.prefix;
      const serial = ctx.serial;
      if (!/^\d{8}$/.test(serial)) {
        throw new AT.ATError(`菲律宾航空提单号格式不合法：${ctx.awb}（应为 079-XXXXXXXX）`, {
          code: 'bad-awb',
        });
      }

      const number = `${prefix}-${serial}`;
      ctx.report(`提交菲律宾航空查询：${number}`);

      const query = new URLSearchParams({
        AWBNo: serial,
        BasedOn: '0',
        AccountSNo: '0',
        flag: '0',
        CarrierCode: prefix,
        AWBTrackingCaptchaCode: '',
      });
      query.set('_', String(Date.now()));

      // 站点偶发 DNS/连接抖动（WAF 前置的 Azure 网关），失败重试一次。
      const response = await ctx.http.request(`${API}?${query.toString()}`, {
        headers: {
          Accept: 'application/json, text/javascript, */*; q=0.01',
          'Accept-Language': 'en-US,en;q=0.9',
          'X-Requested-With': 'XMLHttpRequest',
        },
        timeout: 20000,
        retries: 1,
      });
      if (response.status >= 400) {
        throw new AT.ATError(
          `菲律宾航空接口返回 HTTP ${response.status}：${ctx.http.excerpt(response.text, 200)}`,
          { code: 'http', rawExcerpt: ctx.http.excerpt(response.text) },
        );
      }

      const payload = decodePayload(response.text);
      const records = payload ? buildRecords(payload, new Date()) : [];
      if (!records.length) {
        throw new AT.ATError(
          `菲律宾航空未查询到运单 ${number} 的轨迹（可能尚未收运或单号有误）`,
          { code: 'not-found' },
        );
      }
      ctx.report(`已解析 ${records.length} 条菲律宾航空记录`);
      return {
        records,
        url: `${PAGE}?AWBNo=${serial}&CarrierCode=${prefix}`,
      };
    },
  });
})();