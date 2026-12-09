// 784 中国南方航空货运（China Southern Cargo）追踪适配器。
//
// 站点：https://tang.csair.com/EN/WebFace/Tang.WebFace.Cargo/AgentAwbBrower.aspx
//      （ASP.NET WebForms：填「前缀 + 序号」→ 滑块校验 → 回传结果页）
// 移植自：
//   internal/adapters/csair.go            —— 结果表解析、分批、落地口径
//   internal/adapters/capture_prepare_csair.go —— 页面内的填单 / 滑块 / 提交顺序
//
// 结果表固定 6 列：Local Time | City | FlightNo | Goods Status | Piece | Weight。
// 同一批货的每条事件都带同样的件数/重量，所以「件数」就是分批依据：
//   - 只有一个件数 → 整票一行（不谎报分批）；
//   - 件数等于其它批次之和、重量也对得上 → 那是「整票合计行」，并进第一批只当里程碑；
//   - 两个及以上件数 → 每批一行，批次号 1/2、2/2；
//   - 收货总数行（整票件数 > 已装运批次件数之和、且都是无航班号的收运事件）不是
//     一批：并回第一批当里程碑，剩余件数补一条「运输中」的待运批次
//     （784-69701575：整票 45 件，第一批 CZ329 只装 31 件，剩 14 件还没飞）。
// 每批起飞取该批「Flight has taken off / Departed」的第一条，落地只认该批在目的站的
// 到达节点（Goods Status = Flight has arrived / 到达 / RCF），没有到达节点时才退回目的站
// 第一条事件；落地口径按事件文案判（实际 > 预计 > 计划，见 milestone.go）。
//
// 关于交互（README §7 / §6）：
//   1. 在页面里填好单号；滑块可能页面一打开就在，也可能点了「查询」才弹出来；
//   2. 用真实鼠标/指针事件在滑轨上分 8 档拖动（参考 Go 的扫射位置思路，但最多 8 次，
//      不做无限制循环）；
//   3. 8 档都没过 → ctx.human.needed('请拖动滑块完成验证，插件会自动继续')，
//      由用户手动拖滑块，适配器继续等结果；
//   4. WebForms 的查询是整页 postback，直接让表单提交会把当前文档顶掉（run() 的
//      Promise 再也回不来）。所以做了两层保护：
//      a. 表单 target 指到同源隐藏 iframe：站点自己提交（或人工点「查询」）时结果
//         落在 iframe 里，本页存活，轮询 iframe 的 DOM；
//      b. 拿到 txtImgId（滑块已通过）时，直接用 fetch 按 WebForms 方式回传表单，
//         从响应 HTML 里解析——这条与 Go 版 csair.go 完全一致，不依赖 iframe 能否
//         承载站点响应。
//
// 不确定处（离线环境无法实测站点 DOM，均已在代码注释标出）：
//   - 滑轨/把手的 DOM 结构靠 class/id 关键字猜（slide/verify/captcha/drag/handle…），
//     换版后若自动拖动失效会自动落到人工，不影响取数；
//   - 滑块通过后由站点自己提交、还是插件代提交，两条路都做了兜底；
//   - 结果表控件 ID 沿用 WebForms 命名（ctl00_ContentPlaceHolder1_gvCargoState），
//     找不到时退化为「页面里任一含时间行的表格」。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const HOST = 'https://tang.csair.com';
  const PAGE = `${HOST}/EN/WebFace/Tang.WebFace.Cargo/AgentAwbBrower.aspx`;

  // WebForms 控件 ID（与 config/airlines.json 的 capture.wait_for 一致）。
  const P = 'ctl00_ContentPlaceHolder1_';
  const PREFIX_SEL = `#${P}txtPrefix`;
  const NO_SEL = `#${P}txtNo`;
  const IMGID_SEL = `#${P}txtImgId`;
  const INTER_SEL = `#${P}cbIsInter`;
  const SUBMIT_SEL = `#${P}btnBrow`;
  const TABLE_SEL = `#${P}gvCargoState`;

  const IFRAME_ID = '__at_csair_sink';
  const RESULT_TIMEOUT = 240000; // 与 catalog capture.timeout 一致
  const SLIDER_ATTEMPTS = 8;

  // 与 Go 版一致：时间行以 20xx-xx-xx hh:mm 开头，航班号两位代码 + 3~4 位数字。
  const ROW_TIME = /^20\d{2}[-/]\d{2}[-/]\d{2} \d{2}:\d{2}/;
  const FLIGHT_NO = /^[A-Z0-9]{2}\d{3,4}$/;
  const DIGITS = /^\d+$/;

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const asList = (value) => (Array.isArray(value) ? value : []);

  function cleanCell(value) {
    return String(value ?? '').replace(/\s+/g, ' ').trim();
  }

  // =========================================================================
  // 解析：行数组 -> 记录（单测直接调用 parse）
  // =========================================================================

  /** 件数：只认纯数字（与 Go 的 strconv.Atoi 一致，空/脏值算 0）。 */
  function intOf(value) {
    if (typeof value === 'number') return Number.isFinite(value) ? Math.trunc(value) : 0;
    const text = str(value);
    if (!DIGITS.test(text)) return 0;
    const parsed = Number(text);
    return Number.isFinite(parsed) ? parsed : 0;
  }

  /** 列数不足的旧版页面：在剩余列里挑航班号与状态文案（对应 csairScanFlightAndEvent）。 */
  function scanFlightAndEvent(cells) {
    let flight = '';
    let event = '';
    for (const cell of cells) {
      if (!flight && FLIGHT_NO.test(cell)) {
        flight = cell;
        continue;
      }
      if (!event && !DIGITS.test(cell)) event = cell;
    }
    return { flight, event };
  }

  /** 6 列单元格 -> 行（与 parseCSAIRMilestones 的列映射一致）。 */
  function rowFromCells(cells) {
    const at = (index) => (index >= 0 && index < cells.length ? str(cells[index]) : '');
    const time = at(0);
    const station = at(1);
    let flight = at(2);
    if (!FLIGHT_NO.test(flight)) flight = '';
    let event = at(3);
    if (!flight && event && !DIGITS.test(event)) {
      const scanned = scanFlightAndEvent(cells.slice(2).map(str));
      flight = scanned.flight;
      event = scanned.event;
    }
    if (!event) return null;
    return { time, station, flight, event, pieces: intOf(at(4)), weight: at(5), desc: '' };
  }

  /** 行对象 / 单元格数组都接受，统一成 {time, station, flight, event, pieces, weight, desc}。 */
  function normalizeRow(raw) {
    if (Array.isArray(raw)) return rowFromCells(raw);
    if (!raw || typeof raw !== 'object') return null;
    const time = str(raw.time ?? raw.when ?? raw.localTime);
    const station = str(raw.station ?? raw.city);
    let flight = str(raw.flight ?? raw.flight_no ?? raw.flightNo);
    if (flight && !FLIGHT_NO.test(flight)) flight = '';
    const event = str(raw.event ?? raw.goodsStatus ?? raw.status);
    if (!event) return null;
    return {
      time,
      station,
      flight,
      event,
      pieces: intOf(raw.pieces),
      weight: str(raw.weight),
      desc: str(raw.desc ?? raw.description),
    };
  }

  /** 过滤 + 去重 + 按时间升序（与 parseCSAIRMilestones 一致）。 */
  function normalizeRows(rows) {
    const items = [];
    const seen = new Set();
    for (const raw of asList(rows)) {
      const row = normalizeRow(raw);
      if (!row || !row.event) continue;
      if (!ROW_TIME.test(row.time)) continue;
      const key = [row.time, row.event, row.flight, row.pieces].join('|');
      if (seen.has(key)) continue;
      seen.add(key);
      items.push(row);
    }
    items.sort((left, right) => (left.time < right.time ? -1 : left.time > right.time ? 1 : 0));
    return items;
  }

  const allRows = (count) => Array.from({ length: Math.max(0, count) }, (_, index) => index);

  function firstRowWithPieces(pieces) {
    for (let index = 0; index < pieces.length; index += 1) {
      if (pieces[index] > 0) return index;
    }
    return 0;
  }

  function keyRow(pieces, key) {
    for (let index = 0; index < pieces.length; index += 1) {
      if (pieces[index] === key) return index;
    }
    return 0;
  }

  const weightAt = (weights, index) => (index >= 0 && index < weights.length ? str(weights[index]) : '');
  const flightAt = (flights, index) => (index >= 0 && index < flights.length ? str(flights[index]) : '');

  /**
   * 按件数把行分成批次（移植 milestone.go 的 groupRowsByBatch）。
   * @returns {{pieces:number, weight:string, rows:number[]}[]}
   */
  function groupRowsByBatch(pieces, weights, flights) {
    const order = [];
    const position = new Map();
    for (let index = 0; index < pieces.length; index += 1) {
      if (!(pieces[index] > 0)) continue;
      const key = pieces[index];
      if (position.has(key)) continue;
      position.set(key, order.length);
      order.push(key);
    }
    if (!order.length) return [{ pieces: 0, weight: '', rows: allRows(pieces.length) }];
    if (order.length === 1) {
      const row = firstRowWithPieces(pieces);
      return [{ pieces: pieces[row], weight: weightAt(weights, row), rows: allRows(pieces.length) }];
    }

    // 合计行：件数等于其它键之和，且重量能解析时也要对得上（±0.5）
    const isTotal = order.map(() => false);
    for (let index = 0; index < order.length; index += 1) {
      const key = order[index];
      let sumPieces = 0;
      let sumWeight = 0;
      let usable = true;
      for (let other = 0; other < order.length; other += 1) {
        if (other === index) continue;
        const candidate = order[other];
        sumPieces += candidate;
        const row = keyRow(pieces, candidate);
        const value = Number.parseFloat(str(weightAt(weights, row)));
        if (!Number.isFinite(value)) {
          usable = false;
          break;
        }
        sumWeight += value;
      }
      if (key !== sumPieces) continue;
      if (usable) {
        const row = keyRow(pieces, key);
        const value = Number.parseFloat(str(weightAt(weights, row)));
        if (Number.isFinite(value)) {
          const diff = value - sumWeight;
          if (diff >= 0.5 || diff <= -0.5) continue;
        }
      }
      isTotal[index] = true;
    }

    const groups = [];
    const batchOfKey = order.map(() => -1);
    for (let index = 0; index < order.length; index += 1) {
      if (isTotal[index]) {
        batchOfKey[index] = -1;
        continue;
      }
      batchOfKey[index] = groups.length;
      const row = keyRow(pieces, order[index]);
      groups.push({ pieces: order[index], weight: weightAt(weights, row), rows: [] });
    }
    if (groups.length < 2) {
      const row = firstRowWithPieces(pieces);
      return [{ pieces: pieces[row], weight: weightAt(weights, row), rows: allRows(pieces.length) }];
    }

    const assign = pieces.map(() => -1);
    for (let index = 0; index < pieces.length; index += 1) {
      if (!(pieces[index] > 0)) continue;
      let batch = batchOfKey[position.get(pieces[index])];
      if (batch < 0) batch = 0; // 整票合计行并到第一批，只作为里程碑保留
      assign[index] = batch;
    }

    // 没有件数的行：先按航班号找同批里的同一航班，找不到就跟随前后已归好的行
    for (let index = 0; index < pieces.length; index += 1) {
      if (assign[index] >= 0) continue;
      const flight = flightAt(flights, index);
      if (!flight) continue;
      let match = -1;
      for (let batchIndex = 0; batchIndex < groups.length; batchIndex += 1) {
        for (let row = 0; row < assign.length; row += 1) {
          if (assign[row] !== batchIndex || flightAt(flights, row) !== flight) continue;
          match = match >= 0 && match !== batchIndex ? -2 : batchIndex;
        }
        if (match === -2) break;
      }
      if (match >= 0) assign[index] = match;
    }
    let previous = -1;
    for (let index = 0; index < assign.length; index += 1) {
      if (assign[index] >= 0) {
        previous = assign[index];
        continue;
      }
      if (previous >= 0) assign[index] = previous;
    }
    let next = -1;
    for (let index = assign.length - 1; index >= 0; index -= 1) {
      if (assign[index] >= 0) {
        next = assign[index];
        continue;
      }
      if (next >= 0) assign[index] = next;
    }
    for (let index = 0; index < assign.length; index += 1) {
      const batch = assign[index];
      if (batch < 0 || batch >= groups.length) continue;
      groups[batch].rows.push(index);
    }
    return groups;
  }

  // ---- 节点类型判断（milestone.go 的中英文关键词，南航只用到英文那几种） ----

  function isActualDepartureEvent(event) {
    const lowered = str(event).toLowerCase();
    return lowered.includes('depart') || str(event).includes('出发') || str(event).includes('起飞');
  }

  function isCargoReceiptEvent(event) {
    const lowered = str(event).toLowerCase();
    return lowered.includes('received') || str(event).includes('收货') || str(event).includes('收运');
  }

  function isCargoArrivalEvent(event) {
    return str(event).includes('货物到达');
  }

  function isArrivalEvent(event) {
    const lowered = str(event).toLowerCase();
    return lowered.includes('arriv') || str(event).includes('到达') || lowered.includes('rcf');
  }

  function isDeliveredEvent(event) {
    const lowered = str(event).toLowerCase();
    return lowered.includes('picked up') || lowered.includes('delivered')
      || str(event).includes('提取') || str(event).includes('交付');
  }

  function commonStatus(items) {
    if (items.some((item) => isDeliveredEvent(item.event))) return '已交付';
    if (items.some((item) => isArrivalEvent(item.event))) return '已落地';
    if (items.length) return str(items[items.length - 1].event) || '运输中';
    return '';
  }

  /** 按节点文案判断落地口径（实际 > 预计 > 计划）。 */
  function arrivalKindFromEvent(text) {
    const lowered = str(text).toLowerCase();
    if (lowered.includes('预计') || lowered.includes('estimate')
      || lowered.includes('expected') || lowered.includes('eta')) return '预计';
    if (lowered.includes('计划') || lowered.includes('schedule')
      || lowered.includes('planned')) return '计划';
    return '实际';
  }

  function uniqueFlights(items) {
    const seen = new Set();
    const flights = [];
    for (const item of items) {
      const flight = str(item.flight);
      if (!flight || seen.has(flight)) continue;
      seen.add(flight);
      flights.push(flight);
    }
    return flights.join('/');
  }

  function milestoneMap(item) {
    const map = {
      time: item.time, station: item.station, flight: item.flight, event: item.event,
    };
    if (item.pieces > 0) map.pieces = item.pieces;
    if (item.desc) map.desc = item.desc;
    return map;
  }

  const milestoneMaps = (items) => items.map(milestoneMap);

  /** 整票一行（移植 milestone.go 的 milestoneRecord）。 */
  function summaryRecord(items) {
    let origin = items.length ? items[0].station : '';
    let departure = '';
    const firstDeparture = items.find((item) => isActualDepartureEvent(item.event));
    if (firstDeparture) {
      departure = firstDeparture.time;
      origin = firstDeparture.station || origin;
    } else {
      // 收货永远早于起飞，没有离港节点时才用收运时间近似
      const receipt = items.find((item) => isCargoReceiptEvent(item.event));
      if (receipt) {
        departure = receipt.time;
        origin = receipt.station || origin;
      }
    }
    if (!departure && items.length) departure = items[0].time;

    let arrival = '';
    let destination = '';
    let arrivalItem = null;
    for (let index = items.length - 1; index >= 0; index -= 1) {
      if (!isCargoArrivalEvent(items[index].event)) continue;
      arrival = items[index].time;
      destination = items[index].station;
      arrivalItem = items[index];
      break;
    }
    if (!arrivalItem) {
      for (let index = items.length - 1; index >= 0; index -= 1) {
        if (!isArrivalEvent(items[index].event)) continue;
        arrival = items[index].time;
        destination = items[index].station;
        arrivalItem = items[index];
        break;
      }
    }

    let kind = '';
    if (arrival) {
      // 与 arrivalEventText 一致：取与落地时间相同的最后一个到达类节点文案
      let text = '';
      for (let index = items.length - 1; index >= 0; index -= 1) {
        const item = items[index];
        if (str(item.time) !== str(arrival)) continue;
        if (!isArrivalEvent(item.event) && !isCargoArrivalEvent(item.event)) continue;
        text = `${item.event} ${item.desc || ''}`.trim();
        break;
      }
      kind = arrivalKindFromEvent(text);
    }

    return {
      flight_no: uniqueFlights(items),
      origin,
      destination,
      departure_time: departure,
      arrival_time: arrival,
      arrival_kind: kind,
      status: commonStatus(items),
      pieces: null,
      batch_label: '',
      milestones: milestoneMaps(items),
    };
  }

  /**
   * 一批货在目的站的落地时间与判定用的节点文案。
   *
   * 落地只认到达类节点（Goods Status 为 Flight has arrived / 到达 / RCF）：
   * 目的站更早出现的「Air Waybill has been received」「Cargo has been received」
   * 是单据/货站接收时间，可能早于飞机真正落地（784-69701612 用户反馈）。
   *
   * 查找顺序：
   *  1. 全票里「目的站 + 该批航班号」的到达节点（到达节点没有件数，按件数分批时
   *     可能被分到别的批，所以按航班号回查）；
   *  2. 本批里的到达节点（到达节点没写航班号时）；
   *  3. 本批目的站的第一条事件（老数据首批确实没有到达节点）。
   */
  function arrivalPoint(group, all, destination) {
    const city = str(destination).toUpperCase();
    if (!city) return { time: '', text: '' };
    const atDestination = (item) => str(item.station).toUpperCase() === city;
    const textOf = (item) => `${item.event} ${item.desc || ''}`.trim();
    const flights = new Set();
    for (const item of group) {
      const flight = str(item.flight).toUpperCase();
      if (flight) flights.add(flight);
    }
    for (const item of asList(all)) {
      if (!atDestination(item) || !isArrivalEvent(item.event)) continue;
      if (flights.has(str(item.flight).toUpperCase())) {
        return { time: str(item.time), text: textOf(item) };
      }
    }
    for (const item of group) {
      if (!atDestination(item) || !isArrivalEvent(item.event)) continue;
      return { time: str(item.time), text: textOf(item) };
    }
    // 兜底（取目的站第一条事件）只在该批确实「挪过地方」时生效：所有事件都还在
    // 同一个航站（尚未起飞，目的站只是从收货行推出来的）时，不能把收运时间当
    // 落地（784-69701575 第一批 CZ329 只装了 31 件、还没飞到 YVR）。
    const stations = new Set();
    for (const item of group) {
      const station = str(item.station).toUpperCase();
      if (station) stations.add(station);
    }
    if (stations.size < 2) return { time: '', text: '' };
    for (const item of group) {
      if (atDestination(item)) return { time: str(item.time), text: textOf(item) };
    }
    return { time: '', text: '' };
  }

  /** 一批一行（移植 csairBatchRecord）；all 是整票的全部行。 */
  function batchRecord(group, all, batchPieces, label) {
    let destination = '';
    for (let index = group.length - 1; index >= 0; index -= 1) {
      if (str(group[index].station)) {
        destination = str(group[index].station);
        break;
      }
    }

    let departure = '';
    for (const item of group) {
      if (!item.flight) continue;
      const lowered = str(item.event).toLowerCase();
      if (lowered.includes('taken off') || lowered.includes('departed')) {
        departure = item.time;
        break;
      }
    }
    let origin = '';
    for (const item of group) {
      if (item.time === departure && str(item.station)) {
        origin = str(item.station);
        break;
      }
    }
    if (!origin && group.length) origin = str(group[0].station);

    // 落地只认 Goods Status 里的到达节点（Flight has arrived / 到达 / RCF）；
    // 目的站更早的单据/货站接收记录不算落地。
    const point = arrivalPoint(group, all, destination);
    const arrival = point.time;
    const arrivalKind = arrival ? arrivalKindFromEvent(point.text) : '';

    let pieces = 0;
    for (const item of group) {
      if (item.pieces > 0 && item.pieces !== batchPieces) continue;
      if (item.pieces > 0) {
        pieces = item.pieces;
        break;
      }
    }
    if (!pieces) pieces = batchPieces;

    return {
      flight_no: uniqueFlights(group),
      origin,
      destination,
      departure_time: departure,
      arrival_time: arrival,
      arrival_kind: arrivalKind,
      status: commonStatus(group),
      pieces: pieces > 0 ? pieces : null,
      batch_label: label,
      milestones: milestoneMaps(group),
    };
  }

  /**
   * 找出被当成独立批次的「收货总数行」。
   *
   * 784-69701575 形态：整票 45 件在始发站收货（收货行带 45/888，无航班号），
   * 第一批只装 31 件（装载行带 31/648），剩下 14 件还没产生带件数的运输节点。
   * 此时「件数 = 其它批次之和」的合计判定不成立（45 ≠ 31），总数行会被误当成
   * 件数 45 的一批。识别条件：
   *   - 该组件数严格大于其余各组件数之和；
   *   - 组内全部是无航班号的收运类事件（Cargo/Air Waybill has been received）；
   *   - 其余各组里至少有一个带航班号（说明确实已分批运输）。
   *
   * @returns {{index:number, pending:number}} 找不到时 index = -1。
   */
  function receiptTotalGroup(groups, items) {
    let sum = 0;
    let hasFlightBatch = false;
    for (const group of groups) {
      sum += group.pieces;
      for (const row of group.rows) {
        if (str(items[row].flight)) hasFlightBatch = true;
      }
    }
    for (let index = 0; index < groups.length; index += 1) {
      const group = groups[index];
      if (group.pieces <= sum - group.pieces) continue;
      const ok = group.rows.length > 0 && group.rows.every((row) => {
        const item = items[row];
        return !str(item.flight) && isCargoReceiptEvent(item.event);
      });
      if (ok && hasFlightBatch) {
        return { index, pending: group.pieces - (sum - group.pieces) };
      }
    }
    return { index: -1, pending: 0 };
  }

  /** 该组首条带航班号事件的时间；没有航班行时 ok=false。 */
  function groupFlightTime(group, items) {
    for (const row of group.rows) {
      if (str(items[row].flight)) return { time: str(items[row].time), ok: true };
    }
    return { time: '', ok: false };
  }

  /** 尚未起运批次的占位记录（与后端 csairPendingRecord 口径一致）。 */
  function pendingRecord(batches, pieces, label) {
    const first = batches[0] || {};
    const last = batches[batches.length - 1] || {};
    return {
      flight_no: '',
      origin: str(first.origin),
      destination: str(last.destination),
      departure_time: '',
      arrival_time: '',
      arrival_kind: '',
      status: '运输中',
      pieces: pieces > 0 ? pieces : null,
      batch_label: label,
      milestones: [],
    };
  }

  /** 分批（< 2 批时返回空数组，调用方走整票一行）。 */
  function splitBatches(items) {
    if (items.length < 2) return [];
    const groups = groupRowsByBatch(
      items.map((item) => item.pieces),
      items.map((item) => item.weight),
      items.map((item) => item.flight),
    );
    if (groups.length <= 1) return [];

    // 收货总数行不是一批：并回第一批当里程碑，剩余件数补一条待运批次
    //（784-69701575：整票 45 件，第一批只装 31 件，剩 14 件还没飞）。
    let pending = 0;
    const hit = receiptTotalGroup(groups, items);
    if (hit.index >= 0) {
      pending = hit.pending > 0 ? hit.pending : 0;
      const totalRows = groups[hit.index].rows;
      groups.splice(hit.index, 1);
      for (const group of groups) {
        if (group.rows.length) {
          group.rows = [...totalRows, ...group.rows];
          break;
        }
      }
    }

    // 批次顺序：有航班的批在前（按首条航班事件的时间），没航班的组（如组合表
    // Cargo Assembly 行凑成的「待运」组）排最后——它们还没排班。
    const withTime = groups.map((group) => ({ group, flight: groupFlightTime(group, items) }));
    withTime.sort((left, right) => {
      if (left.flight.ok !== right.flight.ok) return left.flight.ok ? -1 : 1;
      if (left.flight.ok && right.flight.ok) {
        return left.flight.time < right.flight.time ? -1 : left.flight.time > right.flight.time ? 1 : 0;
      }
      return 0;
    });

    const batches = [];
    for (const { group } of withTime) {
      if (!group.rows.length) continue;
      batches.push({ pieces: group.pieces, items: group.rows.map((index) => items[index]) });
    }
    if (pending > 0) batches.push({ pieces: pending, items: [], pending: true });
    if (batches.length < 2) return [];
    return batches;
  }

  const batchLabel = (position, total) => (total <= 1 ? '' : `${position + 1}/${total}`);

  /**
   * 结果行（或单元格数组）-> 记录。
   * @param {object[]|string[][]} rows 结果表行（time/station/flight/event/pieces/weight）
   * @param {Date} [now]
   */
  function parse(rows, now = new Date()) {
    const items = normalizeRows(rows);
    if (!items.length) return [];
    const batches = splitBatches(items);
    if (!batches.length) return [AT.records.make(summaryRecord(items), now)];
    return batches.map((batch, index) => {
      const label = batchLabel(index, batches.length);
      if (batch.pending) return AT.records.make(pendingRecord(batches, batch.pieces, label), now);
      return AT.records.make(batchRecord(batch.items, items, batch.pieces, label), now);
    });
  }

  // =========================================================================
  // DOM：填单 / 滑块 / 结果回传（只在页面里用，单测不碰）
  // =========================================================================

  function pageForm() {
    return document.querySelector('#aspnetForm')
      || document.querySelector(PREFIX_SEL)?.form
      || null;
  }

  /** 隐藏的同源 iframe：让 WebForms 的整页 postback 落在这里，本页上下文不被顶掉。 */
  function ensureSink() {
    let frame = document.getElementById(IFRAME_ID);
    if (!frame) {
      frame = document.createElement('iframe');
      frame.id = IFRAME_ID;
      frame.name = IFRAME_ID;
      frame.title = 'arrivaltracker csair result sink';
      frame.style.cssText = [
        'position:fixed', 'left:-10000px', 'top:0', 'width:1100px', 'height:900px',
        'border:0', 'opacity:0', 'pointer-events:none',
      ].join(';');
      (document.body || document.documentElement).appendChild(frame);
    }
    const form = pageForm();
    if (form) {
      try {
        form.target = IFRAME_ID;
      } catch {
        /* 表单不存在时忽略 */
      }
    }
    return frame;
  }

  function sinkDocument() {
    const frame = document.getElementById(IFRAME_ID);
    try {
      return frame && frame.contentDocument ? frame.contentDocument : null;
    } catch {
      return null;
    }
  }

  function imgIdValue() {
    const field = document.querySelector(IMGID_SEL);
    return field ? str(field.value) : '';
  }

  /** 国际件必须勾（直接改状态，不派发 change，避免触发 AutoPostBack）。 */
  function ensureInter() {
    const box = document.querySelector(INTER_SEL);
    if (box && !box.checked) box.checked = true;
    return box ? Boolean(box.checked) : true;
  }

  /** 结果表里的数据行（时间开头的行）；找不到专用表格时退化为页面里任一表格。 */
  function extractRows(doc) {
    if (!doc) return [];
    const preferred = doc.querySelector(TABLE_SEL);
    const tables = preferred ? [preferred] : Array.from(doc.querySelectorAll('table'));
    const rows = [];
    for (const table of tables) {
      for (const tr of Array.from(table.querySelectorAll('tr'))) {
        const cells = Array.from(tr.querySelectorAll('td')).map((cell) => cleanCell(cell.textContent));
        if (cells.length < 3 || !ROW_TIME.test(cells[0])) continue;
        rows.push(cells);
      }
    }
    return rows;
  }

  function documentText(doc) {
    try {
      return String(doc?.body?.innerText || '');
    } catch {
      return '';
    }
  }

  function rejected(doc) {
    const text = documentText(doc);
    return text.includes('您需要通过验证') || text.includes('需要通过验证');
  }

  function noRecords(doc) {
    return /no records?\s*found|未查询到|没有查询到/i.test(documentText(doc));
  }

  /** 结果快照：任一文档出现数据行 / 被拒。 */
  function snapshot() {
    for (const doc of [document, sinkDocument()]) {
      if (!doc) continue;
      const rows = extractRows(doc);
      if (rows.length) return { doc, rows };
      if (rejected(doc)) return { doc, rejected: true };
    }
    return null;
  }

  function hasResultRows() {
    const hit = snapshot();
    return Boolean(hit && hit.rows && hit.rows.length);
  }

  const CROSS_ORIGIN_VERIFY = /verify|captcha|slide|geetest|yidun|aircargo/i;

  /** 验证码在跨域 iframe 里时页面内操作不到，直接交给人工。 */
  function crossOriginVerifyFrame() {
    for (const frame of Array.from(document.querySelectorAll('iframe'))) {
      if (frame.id === IFRAME_ID || !AT.dom.visible(frame)) continue;
      const src = frame.getAttribute('src') || '';
      if (!src) continue;
      try {
        const url = new URL(src, location.href);
        if (url.origin === location.origin) continue;
        if (CROSS_ORIGIN_VERIFY.test(`${url.hostname}${url.pathname}`)) return frame;
      } catch {
        /* 非法 URL 忽略 */
      }
    }
    return null;
  }

  const SLIDER_BOX_SELECTOR = [
    '[class*="slide" i]', '[id*="slide" i]', '[class*="verify" i]', '[id*="verify" i]',
    '[class*="captcha" i]', '[id*="captcha" i]', '[class*="drag" i]', '[id*="drag" i]',
  ].join(',');

  const SLIDER_HANDLE_SELECTOR = [
    '#nc_1_n1z', '[class*="slide-btn"]', '[class*="slider-btn"]', '[class*="drag-btn"]',
    '[class*="handle"]', '[class*="thumb"]', '[class*="block"]',
  ].join(',');

  /**
   * 找滑轨（必要时连把手）。
   * 不确定：站点滑块的具体 DOM 未知（离线环境无法实测），这里按「横向长条、
   * 宽度 120~900、高度 8~140、且带图/画布或把手」筛，尽量不误拖轮播图之类；
   * 换版后找不到会走人工，不影响取数。
   */
  function detectSlider() {
    for (const box of Array.from(document.querySelectorAll(SLIDER_BOX_SELECTOR))) {
      if (box.id === IFRAME_ID || box.closest(`#${IFRAME_ID}`)) continue;
      if (box.querySelector('input, textarea, select')) continue;
      if (!AT.dom.visible(box)) continue;
      const rect = box.getBoundingClientRect();
      if (rect.width < 120 || rect.width > 900) continue;
      if (rect.height < 8 || rect.height > 140) continue;
      if (rect.width / rect.height < 2.5) continue;
      const handle = Array.from(box.querySelectorAll(SLIDER_HANDLE_SELECTOR)).find((element) => {
        if (!AT.dom.visible(element)) return false;
        const handleRect = element.getBoundingClientRect();
        return handleRect.width >= 16 && handleRect.width <= 90
          && handleRect.height >= 16 && handleRect.height <= 90;
      }) || null;
      // 拼图滑块一定有图/画布，拖动条一定有把手；两者都没有的多半是轮播导航，跳过
      if (!handle && !box.querySelector('img, canvas, svg')) continue;
      return { track: box, handle };
    }
    return null;
  }

  function pointerEvent(type, x, y) {
    const options = {
      bubbles: true, cancelable: true, composed: true, view: window,
      clientX: x, clientY: y, button: 0, buttons: type === 'pointerup' ? 0 : 1,
      pointerId: 1, pointerType: 'mouse', isPrimary: true,
    };
    const Ctor = typeof PointerEvent === 'function' ? PointerEvent : MouseEvent;
    return new Ctor(type, options);
  }

  function mouseEvent(type, x, y) {
    return new MouseEvent(type, {
      bubbles: true, cancelable: true, composed: true, view: window,
      clientX: x, clientY: y, button: 0, buttons: type === 'mouseup' ? 0 : 1,
    });
  }

  /** 分档位置（0~1）：参考 Go 扫射覆盖 5..355，这里只取 8 档并带点抖动。 */
  function sliderFractions() {
    const base = [0.12, 0.24, 0.36, 0.48, 0.6, 0.72, 0.84, 0.95];
    // 每轮跑一次轻微打乱 + 抖动，避免每次都试同一组像素
    for (let index = base.length - 1; index > 0; index -= 1) {
      const swap = Math.floor(Math.random() * (index + 1));
      const tmp = base[index];
      base[index] = base[swap];
      base[swap] = tmp;
    }
    return base.map((value) => Math.min(0.98, Math.max(0.04, value + (Math.random() - 0.5) * 0.02)));
  }

  /** 用真实指针/鼠标事件把滑块从起点拖到 fraction 位置。 */
  async function dragSlider(target, fraction) {
    const trackRect = target.track.getBoundingClientRect();
    const handleRect = target.handle ? target.handle.getBoundingClientRect() : null;
    const y = handleRect ? handleRect.top + handleRect.height / 2 : trackRect.top + trackRect.height / 2;
    const startX = handleRect ? handleRect.left + handleRect.width / 2 : trackRect.left + 18;
    const endX = Math.min(trackRect.right - 2, trackRect.left + trackRect.width * fraction);
    const startElement = document.elementFromPoint(startX, y) || target.handle || target.track;

    startElement.dispatchEvent(pointerEvent('pointerdown', startX, y));
    startElement.dispatchEvent(mouseEvent('mousedown', startX, y));

    const steps = 14;
    for (let index = 1; index <= steps; index += 1) {
      const x = startX + ((endX - startX) * index) / steps;
      const element = document.elementFromPoint(x, y) || document.body || document;
      element.dispatchEvent(pointerEvent('pointermove', x, y));
      element.dispatchEvent(mouseEvent('mousemove', x, y));
      await AT.sleep(16 + Math.floor(Math.random() * 24));
    }

    (document.elementFromPoint(endX, y) || document).dispatchEvent(pointerEvent('pointerup', endX, y));
    (document.elementFromPoint(endX, y) || document).dispatchEvent(mouseEvent('mouseup', endX, y));
  }

  function sliderSettled() {
    return Boolean(snapshot()) || Boolean(imgIdValue()) || !detectSlider();
  }

  /** 等滑块出现（timeout 毫秒），找不到返回 null。 */
  async function waitSlider(timeout) {
    const started = Date.now();
    for (;;) {
      const target = detectSlider();
      if (target) return target;
      if (Date.now() - started >= timeout) return null;
      await AT.sleep(250);
    }
  }

  /**
   * 自动拖滑块：最多 SLIDER_ATTEMPTS 档。
   * @returns {Promise<{attempted:boolean, passed:boolean}>}
   */
  async function autoSlide(ctx, waitMs = 0) {
    if (crossOriginVerifyFrame()) {
      ctx.report('南航的验证码在跨域 iframe 里，无法自动拖动', 'warn');
      return { attempted: true, passed: false };
    }
    const target = await waitSlider(waitMs);
    if (!target) return { attempted: false, passed: false };

    const fractions = sliderFractions();
    for (let attempt = 0; attempt < SLIDER_ATTEMPTS; attempt += 1) {
      ctx.report(`自动拖动南航滑块（第 ${attempt + 1}/${SLIDER_ATTEMPTS} 档）`);
      await dragSlider(target, fractions[attempt]);
      await AT.sleep(700);
      if (sliderSettled()) return { attempted: true, passed: true };
    }
    return { attempted: true, passed: false };
  }

  /** 滑块通过后站点不自己提交时，插件代点一次「查询」（结果进 iframe）。 */
  function submitQuery() {
    const form = pageForm();
    const prefix = document.querySelector(PREFIX_SEL)?.value || '';
    const serial = document.querySelector(NO_SEL)?.value || '';
    const imageId = imgIdValue();
    if (form) {
      form.target = IFRAME_ID;
      if (imageId) {
        // 站点从 URL 的 imgid 读验证记录，缺了会被判「需要验证」
        try {
          form.action = `./AgentAwbBrower.aspx?AwbPrefix=${encodeURIComponent(str(prefix))}`
            + `&AwbNo=${encodeURIComponent(str(serial))}&menuID=1&imgid=${encodeURIComponent(imageId)}`;
        } catch {
          /* 只读 action 时忽略 */
        }
      }
    }
    ensureInter();
    const button = document.querySelector(SUBMIT_SEL);
    if (button) {
      AT.dom.click(button);
      return true;
    }
    if (form && typeof form.submit === 'function') {
      form.submit();
      return true;
    }
    return false;
  }

  /** 表单当前的全部字段（和浏览器提交时一样，含 __VIEWSTATE / __EVENTVALIDATION）。 */
  function formFields() {
    const params = new URLSearchParams();
    const form = pageForm();
    if (!form) return params;
    for (const element of Array.from(form.elements)) {
      const name = element.name || '';
      if (!name) continue;
      const tag = str(element.tagName).toUpperCase();
      const type = str(element.type).toLowerCase();
      if (tag === 'INPUT') {
        if (['submit', 'button', 'image', 'file', 'reset'].includes(type)) continue;
        if ((type === 'checkbox' || type === 'radio') && !element.checked) continue;
        params.set(name, element.value ?? '');
        continue;
      }
      if (tag === 'TEXTAREA' || tag === 'SELECT') params.set(name, element.value ?? '');
    }
    return params;
  }

  /**
   * 直接按 WebForms 回传的方式用 fetch 提交（与 Go 版 csair.go 的做法一致），
   * 结果直接从响应 HTML 里解析——不依赖 iframe 能不能承载站点响应。
   * 只在滑块已通过（imgid 有值）时调用。
   */
  async function postQueryViaHttp(ctx) {
    const imageId = imgIdValue();
    const params = formFields();
    params.set('__EVENTTARGET', `${P}btnBrow`);
    params.set('__EVENTARGUMENT', '');
    params.set(`${P}txtPrefix`, str(document.querySelector(PREFIX_SEL)?.value) || ctx.prefix);
    params.set(`${P}txtNo`, str(document.querySelector(NO_SEL)?.value) || ctx.serial);
    params.set(`${P}txtImgId`, imageId);
    // 国际件必勾，否则表头有数据行空
    params.set(`${P}cbIsInter`, 'on');

    const target = `${PAGE}?AwbPrefix=${encodeURIComponent(ctx.prefix)}`
      + `&AwbNo=${encodeURIComponent(ctx.serial)}&menuID=1&imgid=${encodeURIComponent(imageId)}`;
    const response = await ctx.http.request(target, {
      method: 'POST',
      body: params.toString(),
      headers: {
        'Content-Type': 'application/x-www-form-urlencoded',
        Accept: 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8',
      },
      timeout: 30000,
      retries: 1,
    });
    const raw = response.text || '';
    if (response.status >= 400) {
      throw new AT.ATError(`南航查询回传返回 HTTP ${response.status}`, {
        code: 'http', rawExcerpt: ctx.http.excerpt(raw),
      });
    }
    let doc = null;
    try {
      doc = new DOMParser().parseFromString(raw, 'text/html');
    } catch {
      doc = null;
    }
    if (doc) {
      const rows = extractRows(doc);
      if (rows.length) return { rows, doc, raw };
      if (rejected(doc)) return { rejected: true, doc, raw };
      // 回传页里运单号还是我们填的值，说明查询真的执行了（与 Go 版一致：
      // 没有数据行 = 查不到该运单）；还是空表单则是表单状态过期，值得重试一次。
      const prefixField = doc.querySelector(PREFIX_SEL);
      const ranQuery = prefixField ? str(prefixField.value) === str(ctx.prefix) : true;
      if (!ranQuery) return { unsubmitted: true, doc, raw };
      return { empty: true, doc, raw };
    }
    throw new AT.ATError('南航回传的页面无法解析', {
      code: 'bad-json', rawExcerpt: ctx.http.excerpt(raw),
    });
  }

  async function preparePage(ctx) {
    ctx.report('等待南航查询页加载');
    try {
      await ctx.dom.waitFor(PREFIX_SEL, { timeout: 45000 });
    } catch {
      throw new AT.ATError('南航追踪页没有加载出查询框（可能被风控或网络异常），稍后重试即可', { code: 'session' });
    }

    // 页面自带的 Cookie 提示（capture_prepare_csair.go 里的 #btnReadTy）
    const agree = ctx.dom.q('#btnReadTy');
    if (agree && ctx.dom.visible(agree)) {
      try {
        ctx.dom.click(agree);
      } catch {
        /* 点不到就算了 */
      }
    }

    ctx.dom.fill(PREFIX_SEL, ctx.prefix);
    ctx.dom.fill(NO_SEL, ctx.serial);
    ensureInter();
    if (!ctx.dom.q(IMGID_SEL)) ctx.report('南航页面没有隐含的 imgid 字段（站点可能已改版）', 'warn');
  }

  function throwExpired(cause) {
    throw new AT.ATError(
      '南航滑块验证时效窗口错过（站点要求重新验证），需要刷新页面后重试',
      { code: 'session', rawExcerpt: cause ? AT.excerpt(cause) : '' },
    );
  }

  /** 这一次回传是不是已经有结果页了（被拒的回传页不算，可以再提交一次）。 */
  function postbackHasResult() {
    const doc = sinkDocument();
    if (!doc) return false;
    try {
      if (!doc.URL || doc.URL === 'about:blank') return false;
    } catch {
      return false;
    }
    return !rejected(doc);
  }

  /** 轮询结果表：本页 + iframe 都看；顺手处理「滑块过了但页面没自动提交」。 */
  async function collectResult(ctx, deadline) {
    let submitted = 0;
    let lastSubmitAt = 0;
    let emptySince = 0;
    let sliderGoneSince = 0;
    let sliderSeen = false;
    let rejectedSince = 0;
    let postedImageId = '';
    let httpPosts = 0;
    let lastHttpPost = 0;
    let retryPostAt = 0;

    for (;;) {
      const now = Date.now();
      const imageId = imgIdValue();
      const slider = detectSlider();

      // 换了新的 imgid = 新的一次验证，拒绝计时重新开始
      if (!imageId) rejectedSince = 0;

      const hit = snapshot();
      if (hit && hit.rows && hit.rows.length) return hit.rows;
      if (hit && hit.rejected) {
        // 站点拒绝了这次回传（滑块没过）：不算最终失败，等滑块通过后重新提交；
        // 长时间一直挨拒才当「验证记录已失效」交给后台刷新页面重跑。
        if (!rejectedSince) rejectedSince = now;
        if (now - rejectedSince > 45000) throwExpired(documentText(hit.doc));
      }
      if (now > deadline) {
        throw new AT.ATError(
          '等待南航查询结果超时（滑块验证未通过或站点没有返回结果），稍后重试即可',
          { code: 'timeout' },
        );
      }

      const sink = sinkDocument();
      if (sink && sink.URL && sink.URL !== 'about:blank' && sink.readyState === 'complete' && !rejected(sink)) {
        if (noRecords(sink)) {
          throw new AT.ATError(
            `南航未查询到运单 ${ctx.prefix}-${ctx.serial} 的追踪信息（请核对单号，或稍后重试）`,
            { code: 'not-found', rawExcerpt: AT.excerpt(documentText(sink)) },
          );
        }
        if (sink.querySelector(TABLE_SEL) && !extractRows(sink).length) {
          if (!emptySince) emptySince = now;
          if (now - emptySince > 8000) {
            throw new AT.ATError(
              `南航结果表是空的（运单 ${ctx.prefix}-${ctx.serial} 可能还没有轨迹）`,
              { code: 'not-found', rawExcerpt: AT.excerpt(documentText(sink)) },
            );
          }
        } else {
          emptySince = 0;
        }
      } else {
        emptySince = 0;
      }

      if (slider) {
        sliderSeen = true;
        sliderGoneSince = 0;
      } else if (!sliderGoneSince) {
        sliderGoneSince = now;
      }
      const goneFor = sliderGoneSince ? now - sliderGoneSince : 0;

      // 1) 拿到 imgid（滑块已通过）→ 按 WebForms 回传，结果从响应 HTML 解析。
      //    与 Go 版一致：不依赖 iframe 能否承载站点响应。
      const canPost = Boolean(imageId)
        && (imageId !== postedImageId || (retryPostAt && now >= retryPostAt));
      if (canPost && httpPosts < 4 && !postbackHasResult() && now - lastHttpPost > 2000) {
        postedImageId = imageId;
        retryPostAt = 0;
        httpPosts += 1;
        lastHttpPost = now;
        ctx.report('南航滑块已通过，插件回传查询表单');
        const posted = await postQueryViaHttp(ctx);
        if (posted.rows && posted.rows.length) return posted.rows;
        if (posted.rejected) {
          if (!rejectedSince) rejectedSince = now;
          else if (now - rejectedSince > 45000) throwExpired(posted.raw);
        } else if (posted.empty) {
          // 查询确实执行了但没有数据行：与 Go 版一样判「查不到该运单」
          throw new AT.ATError(
            `南航未查询到运单 ${ctx.prefix}-${ctx.serial} 的追踪信息（请核对单号，或稍后重试）`,
            { code: 'not-found', rawExcerpt: ctx.http.excerpt(posted.raw || '') },
          );
        } else if (posted.unsubmitted) {
          if (httpPosts >= 2) {
            throw new AT.ATError('南航回传没有执行查询（表单状态可能已过期），需要刷新页面后重试', {
              code: 'session', rawExcerpt: ctx.http.excerpt(posted.raw || ''),
            });
          }
          ctx.report('南航回传没有执行查询（表单状态可能已过期），稍后重试一次', 'warn');
          retryPostAt = now + 8000;
        }
      }

      // 2) 滑块不见了但拿不到 imgid（站点换了验证方式）→ 点一次「查询」走 iframe
      if (!imageId && !slider && goneFor > (sliderSeen ? 2500 : 8000)
        && !postbackHasResult() && submitted < 2 && now - lastSubmitAt > 2500) {
        submitted += 1;
        lastSubmitAt = now;
        ctx.report('南航滑块已通过，插件代为提交查询');
        submitQuery();
      }

      await AT.sleep(500);
    }
  }

  globalThis.__AT_REGISTER({
    code: '784',
    name: '中国南方航空 China Southern Cargo',
    page: PAGE,
    timeout: 300000,
    parse,
    async run(ctx) {
      const started = Date.now();
      ctx.report(`提交南航查询：${ctx.prefix}-${ctx.serial}`);

      if (!/^\d{8}$/.test(str(ctx.serial))) {
        throw new AT.ATError(`南航运单号格式不合法：${ctx.awb}（应为 784-XXXXXXXX）`, { code: 'bad-awb' });
      }
      // Go 版默认做模 7 校验（前 7 位 mod 7 == 第 8 位）
      const head = Number(str(ctx.serial).slice(0, 7));
      const tail = Number(str(ctx.serial).slice(7));
      if (Number.isFinite(head) && Number.isFinite(tail) && head % 7 !== tail) {
        throw new AT.ATError(
          `南航提单号 ${ctx.prefix}-${ctx.serial} 模 7 校验不过（前 7 位 mod 7 ≠ 第 8 位），请核对单号`,
          { code: 'bad-awb' },
        );
      }

      await preparePage(ctx);
      ensureSink();

      // 滑块可能页面一打开就可见，也可能点了「查询」才弹出来
      let slide = await autoSlide(ctx, 2500);
      if (!slide.attempted && !hasResultRows()) {
        const button = ctx.dom.q(SUBMIT_SEL);
        if (button) {
          ctx.report('点击南航查询按钮');
          AT.dom.click(button);
        } else {
          ctx.report('南航页面没有查询按钮，等待滑块或结果出现', 'warn');
        }
        await AT.sleep(800);
        slide = await autoSlide(ctx, 3500);
      }

      if (slide.attempted && !slide.passed) {
        ctx.human.needed('请拖动滑块完成验证，插件会自动继续');
        ctx.report('已提示人工拖动滑块；通过后插件会自动提交并取结果');
      } else if (slide.passed) {
        ctx.report('南航滑块已通过');
      } else {
        ctx.report('没有检测到滑块，直接等待结果表');
      }

      const budget = Math.min(RESULT_TIMEOUT, Math.max(60000, (ctx.timeout || 300000) - 70000));
      const rows = await collectResult(ctx, started + budget);
      const records = parse(rows);
      if (!records.length) {
        throw new AT.ATError(
          `南航未查询到运单 ${ctx.prefix}-${ctx.serial} 的追踪信息（请核对单号，或稍后重试）`,
          { code: 'not-found' },
        );
      }
      ctx.report(`已解析 ${records.length} 条落地信息`);
      return { records, url: ctx.page.url };
    },
  });
})();