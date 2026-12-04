// 695 长荣航空货运 EVA Air Cargo 追踪适配器。
//
// 站点 https://www.brcargo.com/NEC_WEB/Tracking/QuickTracking/Index 是
// ASP.NET WebForms + jQuery 的老页面，数据接口：
//
//   POST /NEC_WEB/Tracking/QuickTracking/QuickTrackingGet
//   prefix=695&AWBNo=<8 位序号>&_isRobot=N&_verification_code=&_verification_id=...
//
// 接口不能凭空调：站点要先有会话（否则返回一段 HTML 而不是 JSON）。所以按 Go 版
// internal/adapters/eva.go 的顺序来：
//   GET 追踪页 → POST QuickTrackingPartialView（空表单）取会话 Cookie 和
//   QUTR00Verification_id → POST QuickTrackingGet。
// 浏览器里 fetch 默认 credentials:'include'，Cookie 自动带上；不要手写
// Origin / Referer / Cookie（浏览器会拒绝这些禁用头）。
//
// 落地口径与 Go 版一致：
//   - 时间字段形如 "04:17 (Actual)"，括号后缀决定口径（实际 > 预计 > 计划）；
//   - 同一票货多段都到达最终目的站时，每段一批（batch_label 1/2、2/2），
//     该批之前的中转段并进同一行；只有一段到达目的站时整票一行；
//   - flight_no 多程用 "/" 连接，卡车段的写作 "BR / T5"。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const BASE = 'https://www.brcargo.com';
  const PAGE = `${BASE}/NEC_WEB/Tracking/QuickTracking/Index`;
  const PARTIAL = `${BASE}/NEC_WEB/Tracking/QuickTracking/QuickTrackingPartialView`;
  const API = `${BASE}/NEC_WEB/Tracking/QuickTracking/QuickTrackingGet`;

  // 会话里下发的验证码 id（和 Go 版同一条正则）。
  const VERIFICATION_PATTERN = /id="QUTR00Verification_id"[^>]*value="([^"]+)"/;
  // 时间字段："04:17 (Actual)" / "17:18" / ""。
  const CLOCK_PATTERN = /^(\d{1,2}):(\d{2})/;
  const SUFFIX_PATTERN = /\(([^)]+)\)/;

  // 时间字段后缀 -> 口径。Go 版 evaTimeKinds。
  const TIME_KINDS = { actual: '实际', estimated: '预计', scheduled: '计划' };

  // 货运状态代码 -> 中文。Go 版 evaStatusLabels。
  const STATUS_LABELS = {
    RCS: '已收货',
    FOH: '货站待运',
    BKD: '已订舱',
    DEP: '运输中',
    MAN: '已装载',
    ARR: '已落地',
    RCF: '已到港',
    NFD: '已通知收货人',
    DLV: '已交付',
    TFD: '已转运',
  };

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);

  function pad2(value) {
    return String(value).padStart(2, '0');
  }

  function validDate(year, month, day) {
    if (![year, month, day].every(Number.isFinite)) return false;
    if (year < 1900 || year > 2200) return false;
    if (month < 1 || month > 12 || day < 1 || day > 31) return false;
    const date = new Date(year, month - 1, day);
    return date.getFullYear() === year && date.getMonth() === month - 1 && date.getDate() === day;
  }

  /**
   * 解析长荣的日期字段（Go 版 evaParseDate：只取前 10 个字符，按 layout 依次尝试）。
   *
   * 支持的写法：2026/11/14、2026-11-14、14/11/2026（日在前优先，与 Go 的 layout
   * 顺序一致）、11/14/2026（日在前解析不合法时退回月在前）、14Nov2026、14 Nov 2026、
   * 20261114。
   */
  function parseDate(value) {
    const raw = str(value);
    if (!raw) return null;
    const text = raw.slice(0, 10);

    // 年在前：2006/01/02、2006-01-02
    let match = /^(\d{4})[/-](\d{1,2})[/-](\d{1,2})$/.exec(text);
    if (match) {
      const year = Number(match[1]);
      const month = Number(match[2]);
      const day = Number(match[3]);
      return validDate(year, month, day) ? { year, month, day } : null;
    }

    // 日在前：02/01/2006（长荣页面默认写法）
    match = /^(\d{1,2})[/-](\d{1,2})[/-](\d{4})$/.exec(text);
    if (match) {
      const day = Number(match[1]);
      const month = Number(match[2]);
      const year = Number(match[3]);
      if (validDate(year, month, day)) return { year, month, day };
      // 退回月在前：01/02/2006
      if (validDate(year, day, month)) return { year, month: day, day: month };
      return null;
    }

    // 14Nov2026 / 14 Nov 2026
    match = /^(\d{1,2})[- ]?([A-Za-z]{3})[- ]?(\d{4})$/.exec(text);
    if (match) {
      const months = {
        jan: 1, feb: 2, mar: 3, apr: 4, may: 5, jun: 6,
        jul: 7, aug: 8, sep: 9, oct: 10, nov: 11, dec: 12,
      };
      const month = months[match[2].toLowerCase()] || 0;
      const day = Number(match[1]);
      const year = Number(match[3]);
      return validDate(year, month, day) ? { year, month, day } : null;
    }

    // 紧凑 20261114
    match = /^(\d{4})(\d{2})(\d{2})$/.exec(text);
    if (match) {
      const year = Number(match[1]);
      const month = Number(match[2]);
      const day = Number(match[3]);
      return validDate(year, month, day) ? { year, month, day } : null;
    }

    return null;
  }

  /** "04:17 (Actual)" -> { clock: '04:17', kind: '实际' }（Go 版 evaParseTimeField）。 */
  function parseTimeField(value) {
    const text = str(value);
    if (!text) return { clock: '', kind: '' };
    let clock = '';
    const clockMatch = CLOCK_PATTERN.exec(text);
    if (clockMatch) clock = `${pad2(Number(clockMatch[1]))}:${clockMatch[2]}`;
    let kind = '';
    const suffix = SUFFIX_PATTERN.exec(text);
    if (suffix) kind = TIME_KINDS[str(suffix[1]).toLowerCase()] || '';
    return { clock, kind };
  }

  /**
   * 取一段的起飞 / 到达时间，返回 { time, kind }。
   * 到达段没写 ArrivalDate 时退回 DepartureDate（跨零点航班）；
   * 只有钟面值没有日期时只返回钟面值，由 records.make 按「今天」补（与 Go 版一致）。
   */
  function legTime(leg, kind) {
    let dateText = leg.DepartureDate;
    let rawTime = leg.DepartureTime;
    if (kind !== 'dep') {
      dateText = leg.ArrivalDate;
      if (!str(dateText)) dateText = leg.DepartureDate;
      rawTime = leg.ArrivalTime;
    }

    const parsed = parseTimeField(rawTime);
    if (!parsed.clock) return { time: '', kind: parsed.kind };
    const date = parseDate(dateText);
    if (!date) return { time: parsed.clock, kind: parsed.kind };
    return {
      time: `${date.year}-${pad2(date.month)}-${pad2(date.day)} ${parsed.clock}`,
      kind: parsed.kind,
    };
  }

  /** 航班号归一：非空运段写成 "BR / T5"，纯数字补 BR 前缀（Go 版 evaFlightNo）。 */
  function flightNo(leg) {
    const raw = str(leg.FlightNo);
    if (!raw) return '';
    const vehicle = str(leg.Vehicle).toLowerCase();
    const isAir = !vehicle || vehicle === 'air' || vehicle === 'plane' || vehicle === 'flight';
    if (!isAir) {
      if (raw.toUpperCase().startsWith('BR')) return raw;
      return `BR / ${raw}`;
    }
    if (raw.toUpperCase().startsWith('BR')) return raw;
    if (/^\d+$/.test(raw)) return `BR${raw}`;
    return `BR ${raw}`;
  }

  /** 状态代码转中文；认不出的代码退回站方的 CurrentStatus 描述。 */
  function statusLabel(payload) {
    const code = str(payload.Status).toUpperCase();
    if (STATUS_LABELS[code]) return STATUS_LABELS[code];
    return str(payload.CurrentStatus);
  }

  function firstInt(...values) {
    for (const value of values) {
      const parsed = AT.records.toInt(value);
      if (parsed !== null) return parsed;
    }
    return null;
  }

  /** 本票的最终目的站：优先运单头的 To，缺字段时退最后一段的到达站。 */
  function destinationOf(payload, legs) {
    const value = str(payload.To);
    if (value) return value.toUpperCase();
    return str(legs[legs.length - 1].Arrival).toUpperCase();
  }

  function legArrival(leg) {
    return str(leg.Arrival).toUpperCase();
  }

  /** 一段行程（整票或一批）-> 一条记录：起飞取首段、落地取末段、件数取末段。 */
  function makeRecord(payload, legs, batchLabel, now) {
    const first = legs[0];
    const last = legs[legs.length - 1];
    const departure = legTime(first, 'dep');
    const arrival = legTime(last, 'arr');
    // 站点只给了口径没给钟面值时，不要留下「预计到达时间：空」这种矛盾组合。
    const arrivalKind = arrival.time ? arrival.kind : '';

    const flights = [];
    for (const leg of legs) {
      const number = flightNo(leg);
      if (number && !flights.includes(number)) flights.push(number);
    }

    return AT.records.make({
      flight_no: flights.join('/'),
      origin: (str(first.Departure) || str(payload.From)).toUpperCase(),
      destination: (str(last.Arrival) || str(payload.To)).toUpperCase(),
      pieces: firstInt(last.Pieces, payload.TotalPieces),
      departure_time: departure.time,
      arrival_time: arrival.time,
      arrival_kind: arrivalKind,
      status: statusLabel(payload),
      batch_label: batchLabel,
    }, now);
  }

  /**
   * QuickTrackingGet 的 JSON -> 记录数组（单测直接调用）。
   *
   * 分批依据（README §3）：同一票有多个航段都到达最终目的站，每段一批；
   * 每批该行的时间/件数取「到达目的站的那一段」，前面的中转段只贡献航班号与起飞时间。
   */
  function parse(payload, now = new Date()) {
    const source = asMap(payload);
    const legs = asList(source.FlightInfoList)
      .map(asMap)
      .filter((leg) => Object.keys(leg).length > 0);
    if (!legs.length) return [];

    const destination = destinationOf(source, legs);
    const arrivals = [];
    legs.forEach((leg, index) => {
      if (legArrival(leg) === destination) arrivals.push(index);
    });
    if (arrivals.length <= 1) return [makeRecord(source, legs, '', now)];

    return arrivals.map((index, position) => {
      // 前面到达目的站的段属于别的批次，不能并进这一批。
      const batch = legs.slice(0, index).filter((leg) => legArrival(leg) !== destination);
      batch.push(legs[index]);
      return makeRecord(source, batch, `${position + 1}/${arrivals.length}`, now);
    });
  }

  // ---------------------------------------------------------------------------
  // 页面流程
  // ---------------------------------------------------------------------------

  /** 建立站点会话：GET 追踪页 + POST 空表单，取 verification id。 */
  async function ensureSession(ctx) {
    ctx.report('建立长荣站点会话');
    await ctx.http.request(PAGE, { timeout: 20000, retries: 1 });
    const partial = await ctx.http.request(PARTIAL, {
      method: 'POST',
      form: {
        prefix: '',
        AWBNo: '',
        _isRobot: 'N',
        _verification_code: '',
        _verification_id: '',
      },
      headers: {
        Accept: 'text/html, */*; q=0.01',
        'X-Requested-With': 'XMLHttpRequest',
      },
      timeout: 20000,
      retries: 1,
    });
    if (partial.status >= 400) {
      throw new AT.ATError(`长荣站点会话建立失败（HTTP ${partial.status}），稍后重试即可`, {
        code: 'http',
        rawExcerpt: ctx.http.excerpt(partial.text),
      });
    }
    const match = VERIFICATION_PATTERN.exec(partial.text || '');
    // 个别情况下站点不给 verification id（老会话 / 灰度页面），空着也能查；
    // 这里不直接抛错，交给接口返回的 JSON 判断。
    return match ? match[1] : '';
  }

  /** 一次 QuickTrackingGet 请求，返回 { status, text }。 */
  async function queryTracking(ctx, prefix, serial, verificationId) {
    return ctx.http.request(API, {
      method: 'POST',
      form: {
        prefix,
        AWBNo: serial,
        _isRobot: 'N',
        _verification_code: '',
        _verification_id: verificationId,
      },
      headers: {
        Accept: 'application/json, text/javascript, */*; q=0.01',
        'Accept-Language': 'en-US,en;q=0.9',
        'X-Requested-With': 'XMLHttpRequest',
      },
      timeout: 25000,
      retries: 1,
    });
  }

  function parseJson(text) {
    try {
      const data = JSON.parse(String(text ?? '').trim());
      return data && typeof data === 'object' && !Array.isArray(data) ? data : null;
    } catch {
      return null;
    }
  }

  globalThis.__AT_REGISTER({
    code: '695',
    name: '长荣航空货运 EVA Air Cargo',
    page: PAGE,
    timeout: 60000,
    parse,
    async run(ctx) {
      const prefix = ctx.prefix;
      const serial = ctx.serial;
      ctx.report(`提交长荣航空查询：${prefix}-${serial}`);

      let verificationId = await ensureSession(ctx);
      let response = await queryTracking(ctx, prefix, serial, verificationId);
      if (response.status >= 400) {
        throw new AT.ATError(`长荣航空接口返回 HTTP ${response.status}，稍后重试即可`, {
          code: 'http',
          rawExcerpt: ctx.http.excerpt(response.text),
        });
      }

      let payload = parseJson(response.text);
      if (!payload) {
        // 会话缺失时站点返回一段 HTML：重建会话后重试一次（与 Go 版一致）。
        ctx.report('长荣接口返回非 JSON，重建会话后重试', 'warn');
        verificationId = await ensureSession(ctx);
        await AT.sleep(500);
        response = await queryTracking(ctx, prefix, serial, verificationId);
        if (response.status >= 400) {
          throw new AT.ATError(`长荣航空接口返回 HTTP ${response.status}，稍后重试即可`, {
            code: 'http',
            rawExcerpt: ctx.http.excerpt(response.text),
          });
        }
        payload = parseJson(response.text);
      }
      if (!payload) {
        // 仍然不是 JSON：多半被站点风控拦了。交给后台 reload 一次再试。
        // 未联调处：真实站点的风控页可能是验证码，届时需要人工介入。
        throw new AT.ATError('长荣航空接口返回了非 JSON 内容（可能被站点风控拦截），请稍后重试', {
          code: 'session',
          rawExcerpt: ctx.http.excerpt(response.text),
        });
      }

      const description = str(payload.DESCRIPTION);
      const flag = payload.RETURN_FLAG;
      if (flag === false || flag === 'false') {
        if (description) throw new AT.ATError(`长荣航空返回提示：${description}`, { code: 'api' });
      }
      if (!str(payload.AWBNo)) {
        throw new AT.ATError(
          `长荣航空未查询到运单 ${prefix}-${serial} 的追踪信息（可能运单号有误或该票尚未在长荣系统中建立）`,
          { code: 'not-found', rawExcerpt: description ? ctx.http.excerpt(description) : '' },
        );
      }

      const records = parse(payload);
      if (!records.length) {
        throw new AT.ATError(`长荣航空运单 ${prefix}-${serial} 暂无航班段数据`, { code: 'empty' });
      }
      ctx.report(`已解析 ${records.length} 条航班信息`);
      return { records, url: PAGE };
    },
  });
})();