// 125 IAG Cargo（英航 / 伊比利亚货运）追踪适配器。
//
// 官网表单最终走公开 JSON 接口：
//   GET https://api.tracking.iagcargo.com/tracking/125-12345675
// 无需鉴权，AWB 必须带横线；查不到 404，格式错 400。
//
// 落地口径：最后一个 ARR 里程碑的 eventTime（实际到达）；只有计划条目时取
// arrivalTime 并标「计划」。逻辑与 Go 版 internal/adapters/iag.go 一致。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const API = 'https://api.tracking.iagcargo.com/tracking';
  const PAGE = 'https://ui.tracking.iagcargo.com/';

  const KIND_BY_STATUS = { A: '实际', E: '预计', S: '计划' };
  const MILESTONE_LABELS = {
    RCS: '已收货', DEP: '运输中', ARR: '已落地', RCT: '已清关',
    TFD: '已转运', TRM: '中转中', NFD: '已到货通知', DLV: '已交付',
  };
  const STATUS_ORDER = ['DLV', 'NFD', 'RCT', 'ARR', 'TFD', 'TRM', 'DEP', 'RCS'];

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);

  function kindOf(entry) {
    return KIND_BY_STATUS[str(entry.status).toUpperCase()] || '';
  }

  /** 展平 journeyStations 里的全部里程碑条目，附上所属航班与站点。 */
  function flattenEntries(payload) {
    const rows = [];
    for (const station of asList(payload.journeyStations)) {
      const item = asMap(station);
      const flight = str(item.flightNumber);
      const location = asMap(item.location);
      for (const rawMilestone of asList(item.milestones)) {
        const milestone = asMap(rawMilestone);
        const code = str(milestone.milestoneCode).toUpperCase();
        for (const rawEntry of asList(milestone.entries)) {
          rows.push({ ...asMap(rawEntry), milestoneCode: code, stationFlight: flight, stationLocation: location });
        }
      }
    }
    return rows;
  }

  function pickEntry(entries, code, last) {
    const matched = entries.filter((entry) => entry.milestoneCode === code);
    if (!matched.length) return null;
    return last ? matched[matched.length - 1] : matched[0];
  }

  /** 有 eventTime 用实际，否则用 arrivalTime 并视为计划。 */
  function entryTime(entry) {
    if (!entry) return { value: '', kind: '' };
    const eventTime = str(entry.eventTime);
    if (eventTime) return { value: eventTime, kind: kindOf(entry) };
    const planned = str(entry.arrivalTime);
    if (planned) return { value: planned, kind: kindOf(entry) || '计划' };
    return { value: '', kind: '' };
  }

  /** 接口 JSON -> 记录（单测直接调用）。 */
  function parse(payload, now = new Date()) {
    const airwayBill = asMap(payload?.awb);
    const stations = asList(payload?.journeyStations);
    if (!Object.keys(airwayBill).length && !stations.length) return [];

    const entries = flattenEntries(payload);
    const departure = entryTime(pickEntry(entries, 'DEP', false));

    let arrival = entryTime(pickEntry(entries, 'ARR', true));
    if (!arrival.value) {
      for (const code of ['DLV', 'NFD', 'RCT']) {
        arrival = entryTime(pickEntry(entries, code, true));
        if (arrival.value) break;
      }
    }

    const flights = [];
    for (const station of stations) {
      const flight = str(asMap(station).flightNumber);
      if (flight && !flights.includes(flight)) flights.push(flight);
    }

    const statusCode = STATUS_ORDER.find((code) => pickEntry(entries, code, false)) || '';

    return [AT.records.make({
      flight_no: flights.join('/'),
      origin: str(airwayBill.originCode).toUpperCase(),
      destination: str(airwayBill.destinationCode).toUpperCase(),
      pieces: airwayBill.totalPackages,
      departure_time: departure.value,
      arrival_time: arrival.value,
      arrival_kind: arrival.value ? arrival.kind : '',
      status: MILESTONE_LABELS[statusCode] || statusCode,
    }, now)];
  }

  globalThis.__AT_REGISTER({
    code: '125',
    name: 'IAG Cargo 英航货运',
    page: PAGE,
    timeout: 30000,
    parse,
    async run(ctx) {
      const number = `${ctx.prefix}-${ctx.serial}`;
      ctx.report(`提交 IAG Cargo 查询：${number}`);

      const payload = await ctx.http.json(`${API}/${encodeURIComponent(number)}`, {
        headers: {
          Accept: 'application/json, text/plain, */*',
          'Accept-Language': 'en-US,en;q=0.9',
        },
        timeout: 20000,
        retries: 1,
      });

      const records = parse(payload).map((record) => ctx.records.make(record));
      if (!records.length) {
        throw new AT.ATError(`IAG Cargo 未查询到运单 ${number} 的追踪信息`, { code: 'not-found' });
      }
      return {
        records,
        url: `${PAGE}?awb=${encodeURIComponent(number)}`,
      };
    },
  });
})();