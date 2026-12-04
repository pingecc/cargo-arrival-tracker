// 731 厦门航空货运（Xiamen Air Cargo）追踪适配器。
//
// 站点 https://cargo.xiamenair.com/Cargo/DF/QuerySearch.html 是服务端页面 + jQuery，
// 查询走接口（GET）：
//   /SearchGoodsTrack/GetCargoBkCY?Ids=<11 位运单号>&depCity=XMN&arrCity=YVR&_=<ts>
// 城市对是服务端强校验的：不传、只传一个或传错一律 total=0，所以这里写死 XMN→YVR
// （与 config/airlines.json 里 request.dep_city / arr_city 一致）。
//
// 接口的 dt 是北京时间，落地时间要按目的站时区换算（arrival_tz，默认 UTC-8
// 温哥华冬令时固定偏移）。第二步用备注里的航班号 + 航班日期查 SearchDynamics
// 补起飞时间；还没落地时再用到达侧 ATA/ETA/STA 补一个落地时间。
//
// 记录口径与 Go 版 internal/adapters/xiamenair.go 一致：
//   * 只有「到达 / Arrival」节点才是落地时间，收运/配载节点的 dt 不是落地时间；
//   * 状态取节点中文名（到达→已落地），没有则退回 nodeENAME；
//   * 整票一行，不分批（batch_label 留空）。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const BASE = 'https://cargo.xiamenair.com';
  const API = `${BASE}/SearchGoodsTrack/GetCargoBkCY`;
  const DYNAMICS_API = `${BASE}/SearchGoodsTrack/SearchDynamics`;
  const PAGE = `${BASE}/Cargo/DF/QuerySearch.html`;

  // 站点强校验城市对，查错航线直接 total=0；值与 config/airlines.json 一致。
  const DEP_CITY = 'XMN';
  const ARR_CITY = 'YVR';
  // 业务约定：温哥华按冬令时（UTC-8）固定换算。需要夏令时改成 UTC-7 或
  // America/Vancouver（后一种按真实夏令时判断，代码已支持）。
  const DEFAULT_ARRIVAL_TZ = 'UTC-8';
  // 接口 dt 是北京时间。Asia/Shanghai 在 1991 年后固定 UTC+8、无夏令时，
  // 所以这里用固定偏移即可，不必依赖 Intl 的时区库（浏览器里也未必有完整 tzdata）。
  const SITE_OFFSET_MINUTES = 8 * 60;

  // 节点中文名映射（Go 版 xiamenAirNodeLabels 原样保留，包括 " departure" 这个
  // 带前导空格的键——站点确实下发过带空格的值，先照抄，联调时再确认）。
  const NODE_LABELS = { 到达: '已落地', ' departure': '运输中' };

  const FLIGHT_PATTERN = /配载航班[:：]\s*([A-Z]{2}\d{2,4})/i;
  const FLIGHT_DATE_PATTERN = /航班日期[:：]\s*(\d{4}-\d{1,2}-\d{1,2})/;
  const PIECES_PATTERN = /(\d+)\s*件/;
  const OFFSET_SPEC = /^UTC([+-])(\d{1,2})(?::(\d{2}))?$/i;
  const LOCAL_TIME_PATTERN = /^(\d{4})-(\d{2})-(\d{2}) (\d{2}):(\d{2})$/;

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);

  function pad2(value) {
    return String(value).padStart(2, '0');
  }

  /** JSON 里的数字或数字串 -> 整数；取不到返回 null。 */
  function asInt(value) {
    if (value === null || value === undefined) return null;
    if (typeof value === 'number') return Number.isFinite(value) ? Math.trunc(value) : null;
    const text = String(value).trim();
    if (!text) return null;
    const parsed = Number(text);
    return Number.isFinite(parsed) ? Math.trunc(parsed) : null;
  }

  // -------------------------------------------------------------------------
  // 时区换算：北京时间 -> 目的站当地时间
  // -------------------------------------------------------------------------

  /**
   * 解析时区描述："UTC-8" 这类固定偏移，否则按 IANA 时区名交给 Intl。
   * 认不出返回 null（与 Go 版 parseTimezone 一致，调用方原样返回文本）。
   */
  function parseTimezone(spec) {
    const text = str(spec);
    const match = OFFSET_SPEC.exec(text);
    if (match) {
      const sign = match[1] === '-' ? -1 : 1;
      const hours = Number(match[2]) || 0;
      const minutes = match[3] ? Number(match[3]) || 0 : 0;
      return { offsetMinutes: sign * (hours * 60 + minutes) };
    }
    if (!text) return null;
    try {
      // 先构造一次，IANA 名非法时它会抛 RangeError。
      const formatter = new Intl.DateTimeFormat('en-US', {
        timeZone: text,
        hourCycle: 'h23',
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
      });
      formatter.format(new Date(0));
      return { formatter };
    } catch {
      return null;
    }
  }

  /** 把 UTC 瞬时按 UTC 字段格式化成 "YYYY-MM-DD HH:MM"。 */
  function formatUtc(instant) {
    return `${instant.getUTCFullYear()}-${pad2(instant.getUTCMonth() + 1)}-${pad2(instant.getUTCDate())} ` +
      `${pad2(instant.getUTCHours())}:${pad2(instant.getUTCMinutes())}`;
  }

  /**
   * 站点返回的北京时间 -> 目的站当地时间。
   *
   * 与 Go 版 toLocalTime 一样：长度不足 16、格式不合法、时区认不出时都原样返回，
   * 宁可露出站点原文也不要把落地时间改错。
   */
  function toLocalTime(text, tzSpec) {
    const raw = str(text);
    if (raw.length < 16) return raw;
    const match = LOCAL_TIME_PATTERN.exec(raw.slice(0, 16));
    if (!match) return raw;
    const target = parseTimezone(tzSpec);
    if (!target) return raw;

    // 北京钟面值 -> UTC 瞬时（北京固定 UTC+8，所以直接减 8 小时）。
    const instant = Date.UTC(
      Number(match[1]), Number(match[2]) - 1, Number(match[3]),
      Number(match[4]), Number(match[5]),
    ) - SITE_OFFSET_MINUTES * 60000;

    if (target.offsetMinutes !== undefined) {
      return formatUtc(new Date(instant + target.offsetMinutes * 60000));
    }

    const parts = {};
    for (const part of target.formatter.formatToParts(new Date(instant))) parts[part.type] = part.value;
    if (!parts.year || !parts.month || !parts.day || !parts.hour || !parts.minute) return raw;
    return `${parts.year}-${parts.month}-${parts.day} ${parts.hour}:${parts.minute}`;
  }

  // -------------------------------------------------------------------------
  // 报文字段（Go 版 xiamenAir* 辅助函数的移植）
  // -------------------------------------------------------------------------

  /** 按节点文案判断落地口径：预计 > 计划 > 其余视为已发生（实际）。 */
  function arrivalKindFromEvent(text) {
    const lowered = str(text).toLowerCase();
    if (/预计|estimate|expected|eta/.test(lowered)) return '预计';
    if (/计划|schedule|planned/.test(lowered)) return '计划';
    return '实际';
  }

  /** 状态：优先节点中文名，没有就用 nodeENAME 原文。 */
  function nodeStatus(row) {
    const node = str(row.node);
    if (node) return NODE_LABELS[node] !== undefined ? NODE_LABELS[node] : node;
    return str(row.nodeENAME);
  }

  /** 航班号：备注里的「配载航班:MF805」优先，其次 FlightNo 字段。 */
  function flightFromDetail(row) {
    for (const source of [row.detail, row.Edetail]) {
      const match = FLIGHT_PATTERN.exec(str(source));
      if (match) return match[1].toUpperCase();
    }
    return str(row.FlightNo);
  }

  /** 件数：备注里的「58件」优先，其次 Piece / Pieces 字段。 */
  function piecesFromDetail(row) {
    const match = PIECES_PATTERN.exec(str(row.detail));
    if (match) {
      const value = Number(match[1]);
      if (Number.isFinite(value)) return value;
    }
    for (const key of ['Piece', 'Pieces']) {
      const value = asInt(row[key]);
      if (value !== null) return value;
    }
    return null;
  }

  /** 航班日期：备注里的「航班日期:2026-11-11」，补零成 YYYY-MM-DD。 */
  function flightDateFromDetail(row) {
    const match = FLIGHT_DATE_PATTERN.exec(str(row.detail));
    if (!match) return '';
    const parts = /^(\d{4})-(\d{1,2})-(\d{1,2})$/.exec(match[1]);
    if (!parts) return match[1];
    return `${parts[1]}-${pad2(parts[2])}-${pad2(parts[3])}`;
  }

  /** 该票第一条节点里的航班号 + 航班日期（第二步航班动态要用）。 */
  function firstFlightMeta(payload) {
    const row = asMap(asList(asMap(payload).data)[0]);
    return { flightNo: flightFromDetail(row), flightDate: flightDateFromDetail(row) };
  }

  // -------------------------------------------------------------------------
  // 航班动态（SearchDynamics）
  // -------------------------------------------------------------------------

  /** 在 SearchDynamics 的嵌套返回里按航班号找目标航班（Go 版 dynamicsFlight）。 */
  function dynamicsFlight(payload, flightNo) {
    const flight = asMap(payload);
    if (!Object.keys(flight).length) return null;

    const flights = [];
    const collect = (node) => {
      if (Array.isArray(node)) {
        for (const item of node) collect(item);
        return;
      }
      const map = asMap(node);
      if (!Object.keys(map).length) return;
      const inner = asList(map.ViewList);
      if (inner.length) {
        for (const item of inner) collect(item);
        return;
      }
      if (str(map.FlightNo)) flights.push(map);
    };
    collect(flight.ViewList);

    const wanted = str(flightNo).toUpperCase();
    for (const item of flights) {
      if (str(item.FlightNo).toUpperCase() === wanted) return item;
    }
    return null;
  }

  /** 该航班的日期：优先调用方传入的日期，其次 FlightDateString 的前 10 个字符。 */
  function dynamicsDate(flight, flightDate) {
    let base = str(flightDate);
    if (!base) {
      const raw = str(asMap(flight).FlightDateString);
      base = Array.from(raw).slice(0, 10).join('');
    }
    return str(base);
  }

  /** "15:04" 拼到日期上；无法解析返回空。 */
  function clockToTime(base, clock) {
    const match = /^(\d{1,2}):(\d{1,2})$/.exec(str(clock));
    if (!match) return '';
    const hour = Number(match[1]);
    const minute = Number(match[2]);
    if (!(hour >= 0 && hour < 24 && minute >= 0 && minute < 60)) return '';
    const formatted = `${pad2(hour)}:${pad2(minute)}`;
    const date = str(base);
    return date ? `${date} ${formatted}` : formatted;
  }

  /**
   * 起飞时间：实际 ATD > 预计 ETD > 计划 STD（都是北京时间的钟面值）。
   * @returns {{value: string, kind: string}}
   */
  function departureFromDynamics(payload, flightNo, flightDate) {
    const flight = dynamicsFlight(payload, flightNo);
    if (!flight) return { value: '', kind: '' };
    for (const item of [
      { key: 'ATDString', kind: '实际' },
      { key: 'ETDString', kind: '预计' },
      { key: 'STDString', kind: '计划' },
    ]) {
      const clock = str(flight[item.key]);
      if (!clock) continue;
      const value = clockToTime(dynamicsDate(flight, flightDate), clock);
      if (!value) continue;
      return { value, kind: item.kind };
    }
    return { value: '', kind: '' };
  }

  /**
   * 到达时间：实际 ATA > 预计 ETA > 计划 STA。
   *
   * 到达钟面值 <= 起飞钟面值视为次日（真实票 MF805：22:52 起飞、09:40 到达），
   * 拼出北京时间后再按目的站时区换算（Go 版 arrivalFromDynamics）。
   * @returns {{value: string, kind: string}}
   */
  function arrivalFromDynamics(payload, flightNo, flightDate, departureClock, arrivalTZ) {
    const flight = dynamicsFlight(payload, flightNo);
    if (!flight) return { value: '', kind: '' };
    for (const item of [
      { key: 'ATAString', kind: '实际' },
      { key: 'ETAString', kind: '预计' },
      { key: 'STAString', kind: '计划' },
    ]) {
      const clock = str(flight[item.key]);
      if (!clock) continue;
      let base = dynamicsDate(flight, flightDate);
      const departure = str(departureClock);
      if (base && departure && clock <= departure) {
        const date = /^(\d{4})-(\d{2})-(\d{2})$/.exec(base);
        if (date) {
          const next = new Date(Date.UTC(Number(date[1]), Number(date[2]) - 1, Number(date[3]) + 1));
          base = `${next.getUTCFullYear()}-${pad2(next.getUTCMonth() + 1)}-${pad2(next.getUTCDate())}`;
        }
      }
      const value = clockToTime(base, clock);
      if (!value) continue;
      return { value: toLocalTime(value, arrivalTZ), kind: item.kind };
    }
    return { value: '', kind: '' };
  }

  // -------------------------------------------------------------------------
  // 解析
  // -------------------------------------------------------------------------

  /** GetCargoBkCY 的返回 -> 原始记录数组（每个节点一行，整票不拆批）。 */
  function buildRecords(payload, arrivalTZ) {
    const body = asMap(payload);
    if (!Object.keys(body).length) return [];
    const total = asInt(body.total);
    if (total === 0) return [];

    const records = [];
    for (const raw of asList(body.data)) {
      const row = asMap(raw);
      if (!Object.keys(row).length) continue;

      // Go 版先取 nodeENAME、没有再取 node，一起转小写后判断是不是到达节点。
      const node = str(row.nodeENAME || row.node).toLowerCase();
      const isArrival = ['arriv', '到达', '落地'].some((word) => node.includes(word));
      const dt = str(row.dt);
      let arrivalTime = '';
      let arrivalKind = '';
      if (isArrival && dt) {
        arrivalTime = toLocalTime(dt, arrivalTZ);
        arrivalKind = arrivalKindFromEvent(node);
      }

      records.push({
        flight_no: flightFromDetail(row),
        origin: str(row.SAIRPORTEName || row.SAIRPORT1).toUpperCase(),
        destination: str(row.EAIRPORTEName || row.EAIRPORT1).toUpperCase(),
        departure_time: '',
        arrival_time: arrivalTime,
        arrival_kind: arrivalKind,
        status: nodeStatus(row),
        pieces: piecesFromDetail(row),
        batch_label: '',
      });
    }
    return records;
  }

  /** 用航班动态补起飞时间；还没落地时补落地时间（Go 版第二步）。 */
  function applyDynamics(record, dynamics, arrivalTZ, meta) {
    if (!record || !dynamics) return;
    const departure = departureFromDynamics(dynamics, meta.flightNo, meta.flightDate);
    if (departure.value) record.departure_time = departure.value;

    if (!str(record.arrival_time)) {
      const departureClock = departure.value.length >= 5 ? departure.value.slice(-5) : '';
      const arrival = arrivalFromDynamics(
        dynamics, meta.flightNo, meta.flightDate, departureClock, arrivalTZ,
      );
      if (arrival.value) {
        record.arrival_time = arrival.value;
        record.arrival_kind = arrival.kind;
      }
    }
  }

  /**
   * 纯解析：输入 GetCargoBkCY 的 JSON（可选带上 SearchDynamics 的返回），输出记录数组。
   *
   * @param {object} payload GetCargoBkCY 返回
   * @param {object|Date} [options] { dynamics, arrivalTZ, now } 或直接传 now
   */
  function parse(payload, options = {}) {
    const opts = options instanceof Date ? { now: options } : (options || {});
    const now = opts.now instanceof Date ? opts.now : new Date();
    const arrivalTZ = str(opts.arrivalTZ) || DEFAULT_ARRIVAL_TZ;

    const raw = buildRecords(payload, arrivalTZ);
    if (!raw.length) return [];

    if (opts.dynamics) {
      const meta = firstFlightMeta(payload);
      if (meta.flightNo) applyDynamics(raw[0], opts.dynamics, arrivalTZ, meta);
    }

    return raw.map((record) => AT.records.make(record, now));
  }

  // -------------------------------------------------------------------------
  // 查询
  // -------------------------------------------------------------------------

  async function getJson(ctx, url, params) {
    const query = new URLSearchParams(params);
    query.set('_', String(Date.now()));
    const response = await ctx.http.request(`${url}?${query.toString()}`, {
      headers: {
        Accept: 'application/json, text/javascript, */*; q=0.01',
        'Accept-Language': 'zh-CN,zh;q=0.9,en;q=0.8',
        'X-Requested-With': 'XMLHttpRequest',
      },
      timeout: 20000,
      retries: 1,
    });
    if (response.status >= 400) {
      throw new AT.ATError(`厦航接口返回 HTTP ${response.status}：${ctx.http.excerpt(response.text, 200)}`, {
        code: 'http',
        rawExcerpt: ctx.http.excerpt(response.text),
      });
    }
    try {
      return JSON.parse(response.text);
    } catch {
      throw new AT.ATError('厦航接口返回了非 JSON 内容', {
        code: 'bad-json',
        rawExcerpt: ctx.http.excerpt(response.text),
      });
    }
  }

  globalThis.__AT_REGISTER({
    code: '731',
    name: '厦门航空货运 Xiamen Air Cargo',
    page: PAGE,
    timeout: 45000,
    parse,
    async run(ctx) {
      const number = `${ctx.prefix}${ctx.serial}`;
      ctx.report(`提交厦航查询：${number}（${DEP_CITY}→${ARR_CITY}）`);

      const payload = await getJson(ctx, API, {
        Ids: number,
        depCity: DEP_CITY,
        arrCity: ARR_CITY,
      });

      // 第二步：用备注里的航班号 + 航班日期查航班动态，补起飞时间。
      // 这一步失败不影响落地结果（Go 版也是忽略错误的）。
      const meta = firstFlightMeta(payload);
      let dynamics = null;
      if (meta.flightNo) {
        ctx.report(`补查航班动态：${meta.flightNo} ${meta.flightDate}`.trim());
        try {
          dynamics = await getJson(ctx, DYNAMICS_API, {
            Departure: DEP_CITY,
            Arrival: ARR_CITY,
            FlightDate: meta.flightDate,
          });
        } catch (error) {
          ctx.report(`航班动态查询失败，起飞时间留空：${error.message}`, 'warn');
        }
      }

      const records = parse(payload, { dynamics, arrivalTZ: DEFAULT_ARRIVAL_TZ });
      if (!records.length) {
        throw new AT.ATError(
          `厦航未查询到运单 ${number} 的追踪信息（当前仅支持 ${DEP_CITY}→${ARR_CITY} 航线，` +
            '且城市对必须与运单一致；请核对运单号或航线）',
          { code: 'not-found' },
        );
      }
      ctx.report(`已解析 ${records.length} 条厦航节点`);
      return {
        records,
        url: `${PAGE}?status=1&Ids=${encodeURIComponent(number)}`,
      };
    },
  });
})();