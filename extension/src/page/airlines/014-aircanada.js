// 014 加拿大航空货运（Air Canada Cargo）追踪适配器。
//
// 站点：https://www.aircanada.com/cargo/tracking
// 页面是 Angular 应用，航班级数据在 Akamai Bot Manager 后面的网关里：
//   GET https://akamai-gw-cargo.digital.aircanada.com/cargo/flights/tracking/{awb}
//       ?bookinginfo=true&flightinfo=true
//
// 取数顺序：
//  1) 在当前标签页里直接复刻网关请求（真实 TLS 指纹 + 用户 Cookie，最接近官网
//     自己发出的请求）；
//  2) 网关不可用（403 / CORS / 风控挑战）时退回页面自动化：填 8 位序号 → 点查询
//     → waitStable 等 Angular 渲染 → 从 cargo-tracking 结果区提取行。
//
// 移植自：
//   internal/adapters/aircanada_gateway.go（解析口径：多段=分批、落地取最后一程、
//     实际 > 预计 > 计划）
//   internal/adapters/aircanada.go（页面流程、输入框只收 8 位序号、错误文案）
//   internal/adapters/aircanada_manual.go（网关域名 / 查询参数）
// 单测夹具：internal/adapters/testdata/aircanada_gateway_01424865153.json
//
// 与 Go 版的差异 / 不确定处（真实单号联调时重点核对）：
//  1. 网关的完整 URL 与请求头没有抓包留存：Go 注释只给了路径和
//     bookinginfo/flightinfo 两个 query 参数，这里按此拼装。若真实联调 403/404，
//     以浏览器 Network 面板里官网自己发出的请求为准。
//  2. 页面自动化部分（Angular 结果区 DOM）没有真实抓包：选择器基于
//     cargo-tracking 组件 + 表格/航班块文本做容错提取，需要用真实单号校准。
//  3. README 规定 milestones 只有 112/784 返回，这里不再回传（Go 版把事件放进
//     milestones 供证据图使用）。
//  4. status 沿用 Go 网关口径：最新事件的「代码 @站 时间」摘要（如
//     "FBW @YYZ 2026-11-22 15:53"），不做中文映射（Go 的英文状态映射只用于
//     通用字段扫描，不用于网关解析）。
//  5. Go 版在网关解析失败后还有 buildAirCanadaRecords 通用字段扫描兜底；插件拿到
//     的就是网关 JSON，这里不移植该扫描，结构变化时 parse 返回空数组、由 run()
//     报错。免登录站点接口 station-detail 也没有移植（manifest 未授权其域名）。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const PAGE = 'https://www.aircanada.com/cargo/tracking';
  const GATEWAY = 'https://akamai-gw-cargo.digital.aircanada.com/cargo/flights/tracking';
  const AWB_FIELD = 'input[formcontrolname="airwayNumber"]';
  const SUBMIT_BUTTON = '.loading-button-wrapper button';
  const TRACKING_SCOPE = 'cargo-tracking';
  const GENERIC_ERROR_TEXT = 'Sorry, something went wrong';

  const EVENT_PRECEDENCE = { FAR: 3, AWA: 2, NFD: 1 };

  const COLUMN_PATTERNS = [
    ['flight_no', /flight|航班/i],
    ['origin', /origin|\bfrom\b|始发|出发地/i],
    ['destination', /destination|\bto\b|目的|到达地/i],
    ['departure_time', /depart|出发|起飞/i],
    ['arrival_time', /arriv|到达|落地/i],
    ['status', /status|状态/i],
    ['pieces', /piece|pcs|件/i],
  ];

  const STATION_NOISE = new Set([
    'ETA', 'ETD', 'UTC', 'GMT', 'AWB', 'PCS', 'PKG', 'TBC', 'NVD', 'NCV',
    'THE', 'AND', 'CAR', 'GND', 'MAX', 'MIN', 'TBD', 'LOC', 'NOW',
  ]);

  const STATUS_PATTERN = /(arrived|delivered|in transit|departed|received|booked|pending|estimated|scheduled|已落地|已交付|运输中|已收货|已订舱|待起飞|预计)/i;

  const str = (value) => (value === null || value === undefined ? '' : String(value)).replace(/\s+/g, ' ').trim();
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);
  const firstValue = (...values) => values.find((value) => value !== undefined && value !== null);

  function toInt(value) {
    if (value === null || value === undefined) return 0;
    if (typeof value === 'number') return Number.isFinite(value) ? Math.trunc(value) : 0;
    const text = String(value).trim();
    if (!text) return 0;
    const parsed = Number(text.replace(/[^\d.-]/g, ''));
    return Number.isFinite(parsed) ? Math.trunc(parsed) : 0;
  }

  /** "AC114/20NOV26" -> "AC114"；空值原样（对齐 Go 的 acNormalizeFlight）。 */
  function normalizeFlight(raw) {
    let flight = str(raw).toUpperCase();
    const index = flight.indexOf('/');
    if (index > 0) flight = flight.slice(0, index);
    return flight;
  }

  const stationCode = (value) => str(value).toUpperCase();

  /** 日期 + 时间拼成 "YYYY-MM-DD HH:MM"（对齐 Go：两边都可能为空）。 */
  function joinTime(date, time) {
    return [str(date), str(time)].filter(Boolean).join(' ');
  }

  function timePoint(raw, kind) {
    const point = asMap(raw);
    return { date: str(point.date), time: str(point.time), kind };
  }

  /** 按优先级取第一个有值的时间点（实际 > 预计 > 计划）。 */
  function pointValue(...points) {
    for (const point of points) {
      const value = joinTime(point.date, point.time);
      if (value) return { value, kind: point.kind };
    }
    return { value: '', kind: '' };
  }

  // -------------------------------------------------------------------------
  // 网关解析（internal/adapters/aircanada_gateway.go 的移植）
  // -------------------------------------------------------------------------

  /** 事件 -> 紧凑对象；statusHistory 里没有 current 的条目跳过。 */
  function gatewayEvents(response) {
    const events = [];
    for (const raw of asList(response.statusHistory)) {
      const detail = asMap(asMap(raw).statusDetail);
      const code = str(detail.current).toUpperCase();
      if (!code) continue;
      events.push({
        code,
        date: str(detail.date),
        time: str(detail.time),
        station: stationCode(detail.stationCode),
        flight: normalizeFlight(detail.flight),
        pieces: toInt(detail.pieces),
      });
    }
    return events;
  }

  /** 用最新一条事件拼整票状态（对齐 Go 的 acLatestStatusText）。 */
  function latestStatus(events) {
    if (!events.length) return '';
    const last = events[events.length - 1];
    let text = last.code;
    if (last.station) text += ` @${last.station}`;
    const time = joinTime(last.date, last.time);
    if (time) text += ` ${time}`;
    return text;
  }

  /**
   * 网关 JSON -> 记录。
   * 分批：取到达目的站（routing.destination）的 FAR/AWA/NFD 事件，按实际承运航班
   * 分组，每个航班一条；件数取该事件件数，无事件件数用整票件数。
   * 落地：该批到达目的站的事件时间（实际）；在途票退到 flightinfo/bookingInfo 的
   * 预计/计划时间。完全解析不出返回 []。
   */
  function gatewayRecords(response, now) {
    const details = asMap(response.shipmentDetails);
    const routing = asMap(details.routing);
    const destination = stationCode(asMap(routing.destination).station);
    if (!destination) return [];
    const origin = stationCode(asMap(routing.origin).station);

    const events = gatewayEvents(response);

    // 首段起飞：起运站最早一条带航班的 DEP
    let firstDeparture = '';
    let firstFlight = '';
    for (const event of events) {
      if (event.code === 'DEP' && origin && event.station === origin && event.flight) {
        firstDeparture = joinTime(event.date, event.time);
        firstFlight = event.flight;
        break;
      }
    }

    // 到达目的站的事件 = 批次；同一航班按 FAR > AWA > NFD 取优先级最高的一条
    const best = new Map();
    for (const event of events) {
      if (event.station !== destination || !event.flight || event.pieces <= 0) continue;
      const rank = EVENT_PRECEDENCE[event.code] || 0;
      if (!rank) continue;
      const current = best.get(event.flight);
      if (!current || rank > current.rank) best.set(event.flight, { ...event, rank });
    }

    if (!best.size) {
      // 在途票：statusHistory 还没有到达目的站的事件，用 flightinfo / bookingInfo 兜底
      return upcomingRecords(response, origin, destination, events, now);
    }

    const flights = [...best.keys()].sort();
    const batches = flights
      .map((flight) => {
        const event = best.get(flight);
        return {
          flight,
          arrival_time: joinTime(event.date, event.time),
          pieces: event.pieces,
        };
      })
      .sort((left, right) => left.arrival_time.localeCompare(right.arrival_time));

    const packageDetails = asMap(asMap(details.awbInfo).packageDetails);
    const totalPieces = toInt(packageDetails.pieces);
    const status = latestStatus(events);

    // 部分到达 + 剩余在途（2026-12-25 用户反馈 014-24865842：整票 20 件，
    // 12 件已到 YYZ，剩余 8 件改配 AC7310 预计 12-28 到）。已到合计小于整票时，
    // 从 flightinfo / bookingInfo 找剩余件数的航班补一条在途批次。
    const arrivedSum = batches.reduce((sum, batch) => sum + batch.pieces, 0);
    if (totalPieces > 0 && arrivedSum > 0 && arrivedSum < totalPieces) {
      const arrivedFlights = new Set(batches.map((batch) => batch.flight));
      const remaining = remainingUpcoming(response, destination, arrivedFlights);
      if (remaining.arrival) {
        batches.push({
          flight: remaining.flight,
          arrival_time: remaining.arrival,
          arrival_kind: remaining.kind,
          pieces: totalPieces - arrivedSum,
        });
        batches.sort((left, right) => left.arrival_time.localeCompare(right.arrival_time));
      }
    }
    const total = batches.length;

    return batches.map((batch, index) => AT.records.make({
      flight_no: firstDeparture && firstFlight ? `${firstFlight}/${batch.flight}` : batch.flight,
      origin,
      destination,
      departure_time: firstDeparture,
      arrival_time: batch.arrival_time,
      arrival_kind: batch.arrival_kind || '实际',
      status,
      pieces: batch.pieces > 0 ? batch.pieces : totalPieces,
      batch_label: total > 1 ? `${index + 1}/${total}` : '',
    }, now));
  }

  /** 剩余在途件数的航班：先 flightinfo（预计/计划），再 bookingInfo（计划），
   *  排除已经实际到达的航班。 */
  function remainingUpcoming(response, destination, exclude) {
    const flightInfo = asMap(response.flightinfo);
    let best = { flight: '', arrival: '', kind: '' };
    for (const raw of asList(flightInfo.segments)) {
      const segment = asMap(raw);
      const flight = normalizeFlight(segment.flight);
      if (flight && exclude.has(flight)) continue;
      for (const rawLeg of asList(segment.legs)) {
        const destinationLeg = asMap(asMap(rawLeg).destination);
        if (stationCode(destinationLeg.station) !== destination) continue;
        const arrival = pointValue(
          timePoint(destinationLeg.onTime, '预计'),
          timePoint(destinationLeg.schedule, '计划'),
        );
        if (!arrival.value || arrival.value <= best.arrival) continue;
        best = { flight, arrival: arrival.value, kind: arrival.kind };
      }
    }
    if (best.arrival) return best;
    const booking = asMap(response.bookingInfo);
    for (const raw of asList(booking.segments)) {
      const segment = asMap(raw);
      if (stationCode(asMap(segment.destination).station) !== destination) continue;
      const info = asMap(segment.flightInfo);
      const flight = normalizeFlight(info.flight);
      if (flight && exclude.has(flight)) continue;
      const arrival = bookingArrival(info);
      if (!arrival || arrival <= best.arrival) continue;
      best = { flight, arrival, kind: '计划' };
    }
    return best;
  }

  /** 订舱段到达时间：flightInfo.date 是起飞日期，跨天到达（到达时刻早于起飞
   *  时刻，如 12-27 21:30 起飞、12-28 04:10 到达）加一天。 */
  function bookingArrival(info) {
    const date = str(info.date);
    const arrive = str(asMap(info.arrival).time);
    if (!date || !arrive) return '';
    const depart = str(asMap(info.departure).time);
    if (depart && arrive < depart) {
      const parsed = new Date(`${date}T00:00:00Z`);
      if (!Number.isNaN(parsed.getTime())) {
        parsed.setUTCDate(parsed.getUTCDate() + 1);
        return joinTime(parsed.toISOString().slice(0, 10), arrive);
      }
    }
    return joinTime(date, arrive);
  }

  /** 在途票兜底：flightinfo 的最终到港段，实际(inTime) > 预计(onTime) > 计划(schedule)。 */
  function upcomingFromFlightInfo(response, destination) {
    const flightInfo = asMap(response.flightinfo);
    let bestFlight = '';
    let bestArrival = '';
    let bestArrivalKind = '';
    let bestDeparture = '';
    let bestDepartureKind = '';
    let bestSchedule = '';

    for (const raw of asList(flightInfo.segments)) {
      const segment = asMap(raw);
      const flight = normalizeFlight(segment.flight);
      for (const rawLeg of asList(segment.legs)) {
        const leg = asMap(rawLeg);
        const destinationLeg = asMap(leg.destination);
        const station = stationCode(destinationLeg.station);
        if (!station || station !== destination) continue;

        const arrival = pointValue(
          timePoint(destinationLeg.inTime, '实际'),
          timePoint(destinationLeg.onTime, '预计'),
          timePoint(destinationLeg.schedule, '计划'),
        );
        if (!arrival.value) continue;

        const schedule = timePoint(destinationLeg.schedule, '计划');
        const scheduleText = joinTime(schedule.date, schedule.time);
        if (bestArrival && scheduleText && scheduleText < bestSchedule) continue;

        const originLeg = asMap(leg.origin);
        const departure = pointValue(
          timePoint(originLeg.offTime, '实际'),
          timePoint(originLeg.outTime, '预计'),
          timePoint(originLeg.schedule, '计划'),
        );
        bestFlight = flight;
        bestArrival = arrival.value;
        bestArrivalKind = arrival.kind;
        bestDeparture = departure.value;
        bestDepartureKind = departure.kind;
        bestSchedule = scheduleText;
      }
    }
    return {
      flight: bestFlight,
      arrival: bestArrival,
      arrivalKind: bestArrivalKind,
      departure: bestDeparture,
      departureKind: bestDepartureKind,
    };
  }

  /** 再退到订舱计划：bookingInfo.segments[].flightInfo（只有计划）。 */
  function upcomingFromBooking(response, destination) {
    const booking = asMap(response.bookingInfo);
    let bestFlight = '';
    let bestArrival = '';
    let bestDeparture = '';

    for (const raw of asList(booking.segments)) {
      const segment = asMap(raw);
      const arriveStation = stationCode(asMap(segment.destination).station);
      if (!arriveStation || arriveStation !== destination) continue;
      const info = asMap(segment.flightInfo);
      const date = str(info.date);
      const arrive = str(asMap(info.arrival).time);
      if (!arrive) continue;
      const arrival = joinTime(date, arrive);
      if (bestArrival && arrival <= bestArrival) continue;
      bestArrival = arrival;
      bestFlight = normalizeFlight(info.flight);
      bestDeparture = joinTime(date, asMap(info.departure).time);
    }
    return {
      flight: bestFlight,
      arrival: bestArrival,
      arrivalKind: bestArrival ? '计划' : '',
      departure: bestDeparture,
      departureKind: bestArrival ? '计划' : '',
    };
  }

  function upcomingRecords(response, origin, destination, events, now) {
    let upcoming = upcomingFromFlightInfo(response, destination);
    if (!upcoming.arrival) upcoming = upcomingFromBooking(response, destination);
    if (!upcoming.arrival) return [];

    let status = latestStatus(events);
    if (!status) {
      if (upcoming.departure && upcoming.departureKind === '实际') {
        status = `运输中（预计到达 ${destination}）`;
      } else if (upcoming.departure) {
        status = '已订舱（待起飞）';
      } else {
        status = '已订舱';
      }
    }

    return [AT.records.make({
      flight_no: upcoming.flight,
      origin,
      destination,
      departure_time: upcoming.departure,
      arrival_time: upcoming.arrival,
      arrival_kind: upcoming.arrivalKind,
      status,
      pieces: null,
      batch_label: '',
    }, now)];
  }

  /** 兼容三种输入：完整网关报文 / trackingResponse 本体 / 其它。 */
  function gatewayResponse(payload) {
    if (!payload || typeof payload !== 'object' || Array.isArray(payload)) return null;
    const wrapped = asMap(payload.trackingResponse);
    if (Object.keys(wrapped).length) return wrapped;
    if (payload.shipmentDetails || payload.statusHistory || payload.flightinfo || payload.bookingInfo) {
      return payload;
    }
    return null;
  }

  // -------------------------------------------------------------------------
  // 页面提取的行 / 文本 -> 记录
  // -------------------------------------------------------------------------

  /** 行数组 -> 记录。多行的目的站相同视为分批；目的站不同视为同一票的多段，合并。 */
  function recordsFromRows(rows, now) {
    const cleaned = [];
    for (const item of asList(rows)) {
      const row = asMap(item);
      const raw = {
        flight_no: str(firstValue(row.flight_no, row.flightNo, row.flight)),
        origin: str(firstValue(row.origin, row.from)),
        destination: str(firstValue(row.destination, row.to)),
        pieces: firstValue(row.pieces, row.pcs),
        departure_time: str(firstValue(row.departure_time, row.departureTime, row.departure)),
        arrival_time: str(firstValue(row.arrival_time, row.arrivalTime, row.arrival)),
        arrival_kind: str(firstValue(row.arrival_kind, row.arrivalKind)),
        status: str(row.status),
        batch_label: str(firstValue(row.batch_label, row.batchLabel)),
      };
      if (!raw.flight_no && !raw.arrival_time && !raw.departure_time) continue;
      cleaned.push(raw);
    }
    if (!cleaned.length) return [];
    if (cleaned.length === 1) return [AT.records.make(cleaned[0], now)];

    // 只有每一行都明确目的站、且目的站相同，才有依据判分批
    const destinations = new Set(cleaned.map((row) => row.destination.toUpperCase()));
    if (!destinations.has('') && destinations.size === 1) {
      const total = cleaned.length;
      return cleaned.map((row, index) => AT.records.make({
        ...row,
        batch_label: row.batch_label || `${index + 1}/${total}`,
      }, now));
    }

    // 多段：起飞取第一段、落地取最后一段，航班号用 / 连接（口径同 README §3）
    const flights = [];
    for (const row of cleaned) {
      if (row.flight_no && !flights.includes(row.flight_no)) flights.push(row.flight_no);
    }
    const last = cleaned[cleaned.length - 1];
    return [AT.records.make({
      flight_no: flights.join('/'),
      origin: cleaned[0].origin,
      destination: last.destination,
      pieces: firstValue(last.pieces, cleaned[0].pieces),
      departure_time: cleaned[0].departure_time,
      arrival_time: last.arrival_time,
      arrival_kind: last.arrival_kind,
      status: last.status,
    }, now)];
  }

  /** 从一段航班文本里抽一行（页面没有稳定结构时的兜底）。 */
  function rowFromBlock(block, flight) {
    const times = [];
    const timePattern = /(\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2})|(\d{1,2}\s+[A-Za-z]{3}\s+\d{4}\s+\d{1,2}:\d{2})|(\d{1,2}\s+[A-Za-z]{3}\s+\d{1,2}:\d{2})|(\d{1,2}:\d{2})/g;
    let match;
    while ((match = timePattern.exec(block))) times.push(str(match[0]));
    if (!times.length) return null;

    const stations = [];
    const stationPattern = /\b[A-Z]{3}\b/g;
    while ((match = stationPattern.exec(block))) {
      const code = match[0];
      if (STATION_NOISE.has(code) || stations.includes(code)) continue;
      stations.push(code);
    }

    const piecesMatch = /(\d+)\s*(?:PCS|PIECES?|件)/i.exec(block);
    const statusMatch = STATUS_PATTERN.exec(block);

    return {
      flight_no: flight,
      origin: stations.length ? stations[0] : '',
      destination: stations.length ? stations[stations.length - 1] : '',
      pieces: piecesMatch ? Number(piecesMatch[1]) : undefined,
      departure_time: times.length > 1 ? times[0] : '',
      arrival_time: times[times.length - 1],
      arrival_kind: '',
      status: statusMatch ? statusMatch[0] : '',
    };
  }

  /** 整段页面文本 -> 行数组：按航班号切块，每块一行。 */
  function rowsFromText(text) {
    const source = String(text ?? '');
    if (!source.trim()) return [];
    const flights = [];
    const flightPattern = /\b[A-Z]{2}\s?\d{2,4}\b/g;
    let match;
    while ((match = flightPattern.exec(source))) {
      flights.push({ index: match.index, flight: match[0].replace(/\s+/g, '').toUpperCase() });
    }
    if (!flights.length) return [];

    const rows = [];
    flights.forEach((item, index) => {
      const end = index + 1 < flights.length ? flights[index + 1].index : source.length;
      const row = rowFromBlock(source.slice(item.index, end), item.flight);
      if (row) rows.push(row);
    });
    return rows;
  }

  /**
   * 纯解析函数（单测直接调用）：
   *  - 网关 JSON（完整报文或 trackingResponse 本体）
   *  - 页面提取的行（对象数组，或带航班/时间的文本）
   * 输出经 AT.records.make 归一化的记录数组。
   */
  function parse(input, now = new Date()) {
    if (typeof input === 'string') {
      const text = input.trim();
      if (!text) return [];
      if (text.startsWith('{') || text.startsWith('[')) {
        try {
          return parse(JSON.parse(text), now);
        } catch {
          /* 不是 JSON，继续按页面文本处理 */
        }
      }
      return recordsFromRows(rowsFromText(text), now);
    }
    if (Array.isArray(input)) return recordsFromRows(input, now);
    const response = gatewayResponse(input);
    if (!response) return [];
    return gatewayRecords(response, now);
  }

  // -------------------------------------------------------------------------
  // 页面自动化（网关不可用时的退路）
  // -------------------------------------------------------------------------

  function gatewayURL(awb) {
    return `${GATEWAY}/${encodeURIComponent(awb)}?bookinginfo=true&flightinfo=true`;
  }

  function errorCode(text) {
    const match = /\((\d{3})\)/.exec(String(text ?? ''));
    return match ? `(${match[1]})` : '未知错误';
  }

  /** 页面自己展示的错误文案 -> ATError（找不到返回 null）。 */
  function pageFailure(text) {
    const value = str(text);
    if (!value) return null;
    if (value.includes(GENERIC_ERROR_TEXT)) {
      return new AT.ATError(
        `加拿大航空航班级接口被风控拒绝（页面提示 ${errorCode(value)}）。稍后重试通常可恢复；` +
        '若持续失败，请在页面里手动查询确认',
        { code: 'session', rawExcerpt: value.slice(0, 300) },
      );
    }
    if (/not found|no results|no shipment/i.test(value)) {
      return new AT.ATError('加拿大航空未查询到该运单的追踪信息', { code: 'not-found', rawExcerpt: value.slice(0, 300) });
    }
    return null;
  }

  async function fillNumber(ctx, serial) {
    let lastError = null;
    for (let attempt = 0; attempt < 3; attempt += 1) {
      try {
        const input = await ctx.dom.waitFor(AWB_FIELD, { timeout: 5000 });
        ctx.dom.fill(input, serial);
        await ctx.dom.waitStable({ quiet: 300, timeout: 3000 }).catch(() => {});
        // Angular 重渲染会替换节点，写完后重新查一次确认值还在
        const current = str(ctx.dom.q(AWB_FIELD)?.value).replace(/\s+/g, '');
        if (current.includes(serial)) return;
        lastError = new AT.ATError(`运单号未写入输入框（当前值：${current || '空'}）`, { code: 'dom' });
      } catch (error) {
        lastError = error;
      }
      await AT.sleep(300);
    }
    throw new AT.ATError(`加拿大航空运单号填写失败：${lastError?.message || '输入框不可用'}`, { code: 'dom' });
  }

  function submitQuery(ctx) {
    const button = ctx.dom.q(SUBMIT_BUTTON);
    if (button && ctx.dom.visible(button)) {
      try {
        ctx.dom.click(button);
        return;
      } catch {
        /* 按钮不可点时退回回车提交 */
      }
    }
    ctx.dom.press('Enter', ctx.dom.q(AWB_FIELD) || document.body);
  }

  function rowsFromTable(ctx, table) {
    let headers = ctx.dom.texts('thead th', table);
    if (!headers.length) headers = ctx.dom.texts('tr:first-child th', table);
    if (headers.length < 2) return [];

    const columns = {};
    headers.forEach((header, index) => {
      for (const [field, pattern] of COLUMN_PATTERNS) {
        if (columns[field] === undefined && pattern.test(header)) {
          columns[field] = index;
          break;
        }
      }
    });
    if (columns.flight_no === undefined && columns.arrival_time === undefined) return [];

    const rows = [];
    for (const tr of ctx.dom.qa('tbody tr', table)) {
      const cells = ctx.dom.texts('td', tr);
      if (cells.length < 2) continue;
      const row = {};
      for (const [field, index] of Object.entries(columns)) {
        if (index < cells.length) row[field] = cells[index];
      }
      if (row.flight_no || row.arrival_time) rows.push(row);
    }
    return rows;
  }

  /** 结果区 -> 行数组：先按表头找表格，再退回航班块文本。 */
  function extractPageRows(ctx) {
    const scope = ctx.dom.q(TRACKING_SCOPE) || ctx.dom.q('main') || document.body;
    const rows = [];
    for (const table of ctx.dom.qa('table', scope)) {
      rows.push(...rowsFromTable(ctx, table));
    }
    if (rows.length) return rows;
    return rowsFromText(ctx.dom.text(scope));
  }

  async function pageQuery(ctx, label) {
    ctx.report('等待加拿大航空追踪表单');
    try {
      await ctx.dom.waitFor(AWB_FIELD, { timeout: 20000 });
    } catch {
      throw new AT.ATError(
        '加拿大航空追踪页未加载出查询表单（可能被 Akamai 风控拦截），请稍后重试或换网络环境',
        { code: 'session' },
      );
    }
    await ctx.dom.waitStable({ quiet: 800, timeout: 10000 }).catch(() => {});

    const scope = () => ctx.dom.q(TRACKING_SCOPE) || document.body;
    const before = ctx.dom.text(scope());

    ctx.report(`填写运单号 ${label} 并提交页面查询`);
    await fillNumber(ctx, ctx.serial);
    submitQuery(ctx);

    let changed = true;
    try {
      await AT.waitFor(() => {
        const current = ctx.dom.text(scope());
        return current && current !== before ? current : null;
      }, { timeout: 30000, interval: 500, label: '加拿大航空页面查询结果' });
    } catch {
      changed = false;
    }
    await ctx.dom.waitStable({ quiet: 1200, timeout: 15000 }).catch(() => {});

    const snapshot = ctx.dom.text(scope());
    const failure = pageFailure(snapshot);
    if (failure) throw failure;

    let rows = extractPageRows(ctx);
    if (!rows.length) {
      try {
        rows = await AT.waitFor(() => {
          const found = extractPageRows(ctx);
          return found.length ? found : null;
        }, { timeout: 10000, interval: 600, label: '加拿大航空结果行' });
      } catch {
        rows = [];
      }
    }

    // 页面没有变化且抽不到行：多半是风控/加载失败（同一票重复查询时页面文本
    // 可能本来就没变化，所以先看有没有可解析的行，再判断超时）
    if (!rows.length && !changed) {
      throw new AT.ATError(
        '加拿大航空页面 30 秒内没有返回查询结果（可能被 Akamai 风控拦截），稍后重试',
        { code: 'session', rawExcerpt: ctx.http.excerpt(snapshot) },
      );
    }

    const records = parse(rows);
    if (!records.length) {
      throw new AT.ATError(
        `加拿大航空页面未解析出 ${label} 的航班落地信息（该运单可能暂无轨迹）`,
        { code: 'empty', rawExcerpt: ctx.http.excerpt(snapshot) },
      );
    }
    ctx.report(`已从页面解析 ${records.length} 条航班记录`);
    return records;
  }

  // -------------------------------------------------------------------------

  globalThis.__AT_REGISTER({
    code: '014',
    name: '加拿大航空货运 Air Canada Cargo',
    page: PAGE,
    timeout: 150000,
    parse,
    async run(ctx) {
      const serial = String(ctx.serial || '');
      const label = `${ctx.prefix}-${ctx.serial}`;
      // 页面输入框只收 8 位序号；014-24865153 直接查询时也只认 24865153
      if (!/^\d{8}$/.test(serial)) {
        throw new AT.ATError(`加拿大航空运单号缺少 8 位序号：${label}`, { code: 'bad-awb' });
      }
      ctx.report(`查询加拿大航空货运 ${label}`);

      let payload = null;
      let gatewayError = null;
      try {
        payload = await ctx.http.json(gatewayURL(`${ctx.prefix}${serial}`), {
          headers: {
            Accept: 'application/json, text/plain, */*',
            'Accept-Language': 'en-CA,en;q=0.9',
          },
          timeout: 20000,
          retries: 1,
        });
      } catch (error) {
        gatewayError = error;
        ctx.report(`加拿大航空网关接口不可用（${error.message}），改用页面查询`, 'warn');
      }

      if (payload) {
        const rawError = asMap(payload.error);
        if (Object.keys(rawError).length) {
          const message = str(rawError.message) || str(rawError.code) || '未知错误';
          throw new AT.ATError(`加拿大航空返回错误：${message}`, { code: 'api' });
        }
        if (!gatewayResponse(payload)) {
          // 200 但不是网关报文（登录页 / 风控页 / 结构变了）：交给页面自动化
          gatewayError = new AT.ATError('加拿大航空网关返回结构无法识别', { code: 'bad-json' });
          ctx.report('网关返回结构无法识别，改用页面查询', 'warn');
        } else {
          const records = parse(payload);
          if (records.length) {
            ctx.report(`网关返回 ${records.length} 条航班记录`);
            return { records, url: PAGE };
          }
          throw new AT.ATError(
            `加拿大航空网关返回中没有航班段（该运单可能暂无轨迹）：` +
            ctx.http.excerpt(JSON.stringify(payload), 300),
            { code: 'empty', rawExcerpt: ctx.http.excerpt(JSON.stringify(payload)) },
          );
        }
      }

      ctx.report(gatewayError ? `网关直连失败（${gatewayError.message}），改用页面自动化查询` : '改用页面自动化查询', 'warn');
      const records = await pageQuery(ctx, label);
      return { records, url: PAGE };
    },
  });
})();
