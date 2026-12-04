// 369 云途物流（YunExpress / YunFreight）追踪适配器。
//
// 站点 https://track.yunfreight.com/ 是 Vue SPA，数据接口在 services.yunfreight.com：
//   POST https://services.yunfreight.com/api/Track/Get
//   Body: ["36912345675"]        （JSON 数组，一次可以查多个）
// 返回也是数组，每项对应一个运单。
//
// 落地口径与 Go 版 internal/adapters/yunfreight.go 一致：
//   1) 轨迹里明确表示「到达 / 已交付」的事件优先（取最晚的一条）-> 实际；
//   2) 没有实际到达时用 FlightDetail.ExpectArrivalTime            -> 预计；
//   3) 都没有就留空。
// 起点/终点取 FlightDetail 的 OriginAirport / DestAirport，件数取 Piece。
// 状态沿用站点自己的轨迹代码（ARR / DEP …），Go 版也是原样输出，不做中文映射。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const API = 'https://services.yunfreight.com/api/Track/Get';
  const PAGE = 'https://track.yunfreight.com/';

  // 「已到达目的地」的轨迹代码 / 文案（Go 版 yunFreightArrivalCodes / yunFreightArrivalWords）。
  const ARRIVAL_CODES = ['ARR', 'ARRIVED', 'RCF', 'DLV', 'DELIVERED', 'POD'];
  const ARRIVAL_WORDS = ['到达', '抵达', '落地', 'arriv', 'deliver', 'landed'];
  // 起飞侧的轨迹代码（FlightDetail 没有预计起飞时才看轨迹）。
  const DEPARTURE_CODES = ['DEP', 'DEPARTED', 'ATD'];

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);

  /** JSON 数字 / 数字串 -> 整数；取不到（或不是数字）返回 null。 */
  function asInt(value) {
    if (value === null || value === undefined || value === '') return null;
    if (typeof value === 'number') return Number.isFinite(value) ? Math.trunc(value) : null;
    const text = String(value).trim();
    if (!text) return null;
    const parsed = Number(text);
    return Number.isFinite(parsed) ? Math.trunc(parsed) : null;
  }

  /** 时间文本 -> "YYYY-MM-DD HH:MM"；认不出时原样返回（Go 版 yunFreightFormat）。 */
  function formatTime(value, now) {
    const text = str(value);
    if (!text) return '';
    const normalized = AT.time.normalizeTime(text, [], now);
    return normalized.date ? normalized.display : text;
  }

  function isArrivalEvent(event) {
    const code = str(event.TrackCode).toUpperCase();
    if (ARRIVAL_CODES.includes(code)) return true;
    const content = str(event.ProcessContent).toLowerCase();
    return ARRIVAL_WORDS.some((word) => content.includes(word));
  }

  /**
   * 一条接口结果 -> 记录（Go 版 buildYunFreightRecords）。
   * @returns {object|null} Status=0（站点说查不到）时返回 null
   */
  function buildRecord(item, now) {
    const row = asMap(item);
    // 站点的 Status 是字符串 "0" / "1"；"0" 表示没有这个运单。
    if (str(row.Status) === '0') return null;

    const flight = asMap(row.FlightDetail);
    const events = asList(row.TrackDetails).map(asMap).filter((event) => Object.keys(event).length);
    const latest = asMap(row.LatestEvent);

    // 实际到达：轨迹里最晚的一条「到达」事件。
    let actualTime = '';
    for (const event of events) {
      if (!isArrivalEvent(event)) continue;
      const moment = str(event.ProcessTime);
      if (!moment) continue;
      if (!actualTime) {
        actualTime = moment;
        continue;
      }
      const current = AT.time.normalizeTime(actualTime, [], now).date;
      const candidate = AT.time.normalizeTime(moment, [], now).date;
      if (candidate && (!current || candidate > current)) actualTime = moment;
    }

    const expected = str(flight.ExpectArrivalTime);
    let arrivalTime = '';
    let arrivalKind = '';
    if (actualTime) {
      arrivalTime = formatTime(actualTime, now);
      arrivalKind = '实际';
    } else if (expected) {
      arrivalTime = formatTime(expected, now);
      arrivalKind = '预计';
    }

    let departure = formatTime(flight.ExpectDepartTime, now);
    if (!departure) {
      for (const event of events) {
        if (DEPARTURE_CODES.includes(str(event.TrackCode).toUpperCase()) && str(event.ProcessTime)) {
          departure = formatTime(event.ProcessTime, now);
        }
        if (departure) break;
      }
    }

    let flightNo = str(flight.FlightNo);
    if (!flightNo) {
      for (const event of events) {
        if (str(event.FlightNo)) {
          flightNo = str(event.FlightNo);
          break;
        }
      }
    }

    let pieces = asInt(flight.Piece);
    if (pieces === null) {
      for (const event of events) {
        const value = asInt(event.Piece);
        if (value !== null && value !== 0) {
          pieces = value;
          break;
        }
      }
    }

    let status = str(latest.TrackCode);
    if (!status) status = str(latest.ProcessContent);
    if (!status && events.length) {
      const last = events[events.length - 1];
      status = str(last.TrackCode) || str(last.ProcessContent);
    }

    return AT.records.make({
      flight_no: flightNo,
      origin: str(flight.OriginAirport).toUpperCase(),
      destination: str(flight.DestAirport).toUpperCase(),
      departure_time: departure,
      arrival_time: arrivalTime,
      arrival_kind: arrivalKind,
      status,
      pieces,
      batch_label: '',
    }, now);
  }

  /** 在接口返回的数组里挑出这张运单（运单号去掉横线后比较），挑不到用第一条。 */
  function pickItem(payload, number) {
    const items = asList(payload).map(asMap).filter((item) => Object.keys(item).length);
    if (!items.length) return null;
    const wanted = str(number).replace(/-/g, '');
    if (wanted) {
      for (const item of items) {
        if (str(item.AirwayBillNumber).replace(/-/g, '') === wanted) return item;
      }
    }
    return items[0];
  }

  /**
   * 纯解析：输入接口返回（数组或单条），输出记录数组。
   *
   * @param {object|object[]} payload 接口返回
   * @param {object|Date} [options] { number, now } 或直接传 now
   */
  function parse(payload, options = {}) {
    const opts = options instanceof Date ? { now: options } : (options || {});
    const now = opts.now instanceof Date ? opts.now : new Date();
    if (!payload || typeof payload !== 'object') return [];
    const item = Array.isArray(payload) ? pickItem(payload, opts.number) : asMap(payload);
    if (!item || !Object.keys(item).length) return [];
    const record = buildRecord(item, now);
    return record ? [record] : [];
  }

  globalThis.__AT_REGISTER({
    code: '369',
    name: '云途物流 YunExpress',
    page: PAGE,
    timeout: 40000,
    parse,
    async run(ctx) {
      const number = `${ctx.prefix}${ctx.serial}`;
      ctx.report(`提交 YunExpress 查询：${number}`);

      // 跨域调用 services.yunfreight.com：manifest 已给该域名 host 权限。
      // 请求体是 JSON 数组，浏览器会先发 CORS 预检；若联调时被 WAF 拦，
      // 需要确认站点是否要求 Origin / Referer（适配器里不手动设置这两个头）。
      const response = await ctx.http.request(API, {
        method: 'POST',
        json: [number],
        headers: {
          Accept: 'application/json, text/plain, */*',
          'Accept-Language': 'zh-CN,zh;q=0.9,en;q=0.8',
          'Content-Type': 'application/json',
        },
        timeout: 20000,
        retries: 1,
      });

      if (response.status >= 400) {
        let detail = '';
        try {
          detail = str(JSON.parse(response.text).Display);
        } catch {
          detail = '';
        }
        if (!detail) detail = ctx.http.excerpt(response.text, 200);
        throw new AT.ATError(`YunExpress 接口返回 HTTP ${response.status}：${detail}`, {
          code: 'http',
          rawExcerpt: ctx.http.excerpt(response.text),
        });
      }

      let payload;
      try {
        payload = JSON.parse(response.text);
      } catch {
        throw new AT.ATError('YunExpress 接口返回了非 JSON 内容', {
          code: 'bad-json',
          rawExcerpt: ctx.http.excerpt(response.text),
        });
      }
      if (!Array.isArray(payload)) {
        throw new AT.ATError('YunExpress 接口返回格式异常（期望数组）', {
          code: 'bad-json',
          rawExcerpt: ctx.http.excerpt(response.text),
        });
      }

      const records = parse(payload, { number });
      if (!records.length) {
        throw new AT.ATError(`YunExpress 未查询到运单 ${number} 的追踪信息`, { code: 'not-found' });
      }
      ctx.report(`已解析 ${records.length} 条 YunExpress 轨迹`);
      return { records, url: PAGE };
    },
  });
})();