// 112 中国东方航空 China Eastern Cargo。
//
// 站点：http://cargo2.ceair.com/mu/Service/getawbinfo.aspx?strCul=zh-CN
//      GBK 老站点（ASP.NET WebForms），有图形验证码，必须人工过验证。
// 取数：页面里把运单号填好 → 提示人工输入验证码 → 用页面同会话 POST 表单
//      （字段表与 Go 版 internal/adapters/ceair.go 完全一致）→ 解析「详细状态表」。
//
// 为什么要用 ctx.http 代提交，而不是让用户点页面上的「查询」：
//   东航是 WebForms 整页回发（btnQry / __doPostBack），点下去会重建文档，注入脚本的
//   执行上下文随之销毁，run() 的 Promise 永远不会 resolve（见 README §6），后台只会
//   看到「页面没有返回查询结果」。所以这里在 capture 阶段拦下表单提交和「查询」点击，
//   改由适配器把同一份表单 POST 出去：用户只需要把验证码打进页面，输完（或按回车 /
//   点「查询」被我们拦下）后插件自动提交、解析。既有真人在环，又不会丢上下文。
//   联调时若发现站方改成 AJAX 局部刷新（结果表格直接出现在当前文档里），可以去掉拦截、
//   改为 waitFor 结果表格；当前实现按「整页回发」这一更保守的假设走。
//
// 分批口径（与 Go 版 buildCEAIRRecords 一致）：
//   详细状态表固定 8 列（状态名称|航站|航班号|日期|时间|状态描述|件数|重量），
//   运输节点带的是「本批件数」，收货/订舱确认带的是整票件数（不参与分批）。
//   按运输节点的件数分组，一组一批；运输节点件数合计小于整票件数时补一条「待运」批，
//   避免把分批票显示成整票。
//
// 联调待确认（没有联网跑真实查询，按 Go 版抓包推断）：
//   1. 真实号 112-95642621（重庆→多伦多 CK621）先跑一票，确认 POST 能拿到结果页；
//   2. 验证码输入框/图片的选择器是按名字猜的（strVCodeAWB / VerificationCodeAwb.aspx），
//      若站方改了 id，findCaptchaInput() 需要跟着调；
//   3. 「件数 / 重量 / 始发地 / 目的地」汇总表若改了表头文字，待运批会算不出来（与 Go 同）。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const PAGE = 'http://cargo2.ceair.com/mu/Service/getawbinfo.aspx?strCul=zh-CN';

  // 人工过验证码的等待上限（与 README §7 的 240000 一致）。
  const CAPTCHA_TIMEOUT = 240000;
  // 验证码最多提交几轮（每轮失败都会换图重来）。
  const MAX_CAPTCHA_ROUNDS = 5;
  // 单次表单 POST 的超时。
  const SUBMIT_TIMEOUT = 45000;

  // 东航页面上出现的节点名称（照 Go 版 ceairEvents）。
  const EVENTS = new Set([
    '出发', '到达', '货物到达', '货物提取', '理货完毕',
    '收货', '订舱确认', '接收电子信息', '货物转出', '退运',
    '货物交接', '货物出港', '进港到达', '货物订舱',
    '不正常登记', '货物拉下',
  ]);

  // 真正带「本批件数/重量」的运输节点；收货/订舱确认带的是整票件数，不能拿来分批。
  const MOVEMENT_EVENTS = new Set([
    '出发', '货物到达', '到达', '理货完毕',
    '货物提取', '货物转出', '货物交接', '货物出港',
    '进港到达', '不正常登记', '货物拉下',
  ]);

  // 事件名按长度倒序，纯文本行做前缀匹配时「货物到达」不会被「到达」抢走。
  const EVENT_NAMES = [...EVENTS].sort((left, right) => right.length - left.length);

  const DATE_PATTERN = /(20\d{2})[-/]?(\d{2})[-/]?(\d{2})/;
  const TIME_PATTERN = /(\d{1,2}):(\d{2})/;
  const HAN_PATTERN = /^[\p{Script=Han}]{2,5}$/u;
  const FLIGHT_PATTERN = /^(CK|MU|FM|9C|CA|CZ)?\d{3,4}$/;
  const DIGITS8_PATTERN = /^\d{8}$/;
  const TEXT_FLIGHT_PATTERN = /(?:CK|MU|FM|9C|CA|CZ)\d{3,4}/;

  const asList = (value) => (Array.isArray(value) ? value : []);
  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();

  /** 与 Go 版 stripCEAIRCell 同口径：去掉全部空白（页面日期写成 20261115，单元格里还有 &nbsp;）。 */
  const compact = (value) => String(value ?? '').replace(/\s+/g, '');

  /** 只折叠空白（不删空格），DOM 里 2026-11-14 18:56 这类时间要靠它。 */
  const cleanText = (value) => String(value ?? '').replace(/\s+/g, ' ').trim();

  const pad2 = (value) => String(value).padStart(2, '0');

  function truncate(text, limit) {
    const chars = Array.from(String(text ?? ''));
    return chars.length <= limit ? String(text ?? '') : chars.slice(0, limit).join('');
  }

  // -------------------------------------------------------------------------
  // 行 -> 里程碑
  // -------------------------------------------------------------------------

  /** 行里的单元格：{cells: string[]}（DOM 提取）或字符串数组；{text} 行没有单元格。 */
  function cellsOf(row) {
    if (!row) return [];
    if (Array.isArray(row.cells)) return row.cells.map(compact);
    if (Array.isArray(row)) return row.map(compact);
    return [];
  }

  function rowText(row) {
    if (!row || typeof row !== 'object') return '';
    return compact(row.text);
  }

  /**
   * 解析结果行（单测直接调用）。
   *
   * 输入可以是：
   *   - 行数组：[{cells: ['出发','重庆','CK621','20261129','17:29','货物已…','1','19']}, …]
   *     或 [{text: '出发 20261129 17:29 重庆 CK621'}]；
   *   - {rows, summary}：rows 同上，summary 为 {pieces, weight, origin, destination}
   *     （不传时从页面顶部的「件数/重量/始发地/目的地」表里自动找）。
   *
   * 输出：经 AT.records.make 归一化的记录数组（含 milestones）。
   */
  function parse(payload, now = new Date()) {
    const rows = Array.isArray(payload)
      ? payload
      : asList(payload && payload.rows);
    if (!rows.length) return [];

    const explicit = payload && !Array.isArray(payload) && payload.summary
      ? normalizeSummary(payload.summary)
      : null;
    const summary = explicit || summaryFromRows(rows);
    const milestones = milestonesFromRows(rows);
    if (!milestones.length) return [];
    return buildRecords(milestones, summary, now);
  }

  /** 结果页顶部的整票汇总表（件数 / 重量 / 始发地 / 目的地）。 */
  function summaryFromRows(rows) {
    const list = asList(rows);
    for (let index = 0; index < list.length; index += 1) {
      const cells = cellsOf(list[index]);
      if (cells.length < 2 || cells[0] !== '件数' || !cells[1].includes('重量')) continue;
      const data = cellsOf(list[index + 1]);
      if (data.length < 4) continue;
      return {
        pieces: leadingInt(data[0]),
        weight: str(data[1]),
        origin: str(data[2]),
        destination: str(data[3]),
      };
    }
    return { pieces: 0, weight: '', origin: '', destination: '' };
  }

  function normalizeSummary(raw) {
    return {
      pieces: leadingInt(raw && raw.pieces),
      weight: str(raw && raw.weight),
      origin: str(raw && raw.origin),
      destination: str(raw && raw.destination),
    };
  }

  /** 取文本开头的一串数字（"143" / "共143件" / "&nbsp;1"）。 */
  function leadingInt(text) {
    let digits = '';
    for (const char of String(text ?? '')) {
      if (char >= '0' && char <= '9') {
        digits += char;
        continue;
      }
      if (digits) break;
    }
    return digits ? Number.parseInt(digits, 10) : 0;
  }

  /** 纯文本行：按事件名前缀 + 日期/时间/站名/航班号兜底（没有件数/重量）。 */
  function milestoneFromText(text) {
    const event = EVENT_NAMES.find((name) => text.startsWith(name));
    if (!event) return null;
    const dateMatch = DATE_PATTERN.exec(text);
    const timeMatch = TIME_PATTERN.exec(text);
    if (!dateMatch || !timeMatch) return null;
    const rest = text.slice(event.length);
    const han = rest.match(/[\p{Script=Han}]{2,5}/u);
    const flightMatch = rest.match(TEXT_FLIGHT_PATTERN);
    return {
      time: `${dateMatch[1]}-${dateMatch[2]}-${dateMatch[3]} ` +
        `${pad2(Number(timeMatch[1]))}:${timeMatch[2]}`,
      event,
      station: han ? han[0] : '',
      flight: flightMatch ? flightMatch[0] : '',
      pieces: 0,
      weight: '',
      desc: truncate(text, 80),
    };
  }

  /**
   * 从结果行里取里程碑（时间升序）。
   *
   * 结果表固定 8 列：状态名称 | 航站 | 航班号 | 日期 | 时间 | 状态描述 | 件数 | 重量；
   * 旧页面/简化夹具只有 4 列（没有件数/重量），保持 Go 版的原行为。
   */
  function milestonesFromRows(rows) {
    const seen = new Set();
    const items = [];
    for (const row of asList(rows)) {
      let item = null;
      const cells = cellsOf(row);
      if (cells.length) {
        if (!EVENTS.has(cells[0])) continue;
        const joined = cells.join(' ');
        const dateMatch = DATE_PATTERN.exec(joined);
        const timeMatch = TIME_PATTERN.exec(joined);
        if (!dateMatch || !timeMatch) continue;

        let station = '';
        let flight = '';
        for (const cell of cells.slice(1, 5)) {
          if (!station && HAN_PATTERN.test(cell)) station = cell;
          if (!flight && FLIGHT_PATTERN.test(cell) && !DIGITS8_PATTERN.test(cell)) flight = cell;
        }

        let pieces = 0;
        let weight = '';
        if (cells.length >= 8) {
          pieces = leadingInt(cells[6]);
          weight = cells[7];
        }

        item = {
          time: `${dateMatch[1]}-${dateMatch[2]}-${dateMatch[3]} ` +
            `${pad2(Number(timeMatch[1]))}:${timeMatch[2]}`,
          event: cells[0],
          station,
          flight,
          pieces,
          weight,
          desc: truncate(joined, 80),
        };
      } else {
        const text = rowText(row);
        if (!text) continue;
        item = milestoneFromText(text);
        if (!item) continue;
      }

      // 同一时刻/同一航站的两次出发件数不同 = 两批，不能按「事件+时间+航站」去重掉。
      const key = `${item.event}\u0000${item.time}\u0000${item.station}\u0000${item.pieces}`;
      if (seen.has(key)) continue;
      seen.add(key);
      items.push(item);
    }
    // 与 Go 版一致：按时间字符串升序（格式已统一）。
    items.sort((left, right) => (left.time < right.time ? -1 : (left.time > right.time ? 1 : 0)));
    return items;
  }

  // -------------------------------------------------------------------------
  // 里程碑 -> 记录（照 Go 版 milestone.go）
  // -------------------------------------------------------------------------

  function isActualDeparture(event) {
    const text = String(event ?? '').toLowerCase();
    return text.includes('depart') || text.includes('出发') || text.includes('起飞');
  }

  function isCargoReceipt(event) {
    const text = String(event ?? '').toLowerCase();
    return text.includes('received') || text.includes('收货') || text.includes('收运');
  }

  function isCargoArrival(event) {
    return String(event ?? '').includes('货物到达');
  }

  function isArrival(event) {
    const text = String(event ?? '').toLowerCase();
    return text.includes('arriv') || text.includes('到达') || text.includes('rcf');
  }

  function isDelivered(event) {
    const text = String(event ?? '').toLowerCase();
    return text.includes('picked up') || text.includes('delivered') ||
      text.includes('提取') || text.includes('交付');
  }

  function lastWhere(items, predicate) {
    for (let index = items.length - 1; index >= 0; index -= 1) {
      if (predicate(items[index])) return items[index];
    }
    return null;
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

  function statusOf(items) {
    if (items.some((item) => isDelivered(item.event))) return '已交付';
    if (items.some((item) => isArrival(item.event))) return '已落地';
    if (items.length) return str(items[items.length - 1].event) || '运输中';
    return '';
  }

  /** 落地口径：含「预计/estimate/eta」→ 预计，含「计划/schedule/plan」→ 计划，其余按实际。 */
  function kindOfText(text) {
    const lowered = String(text ?? '').toLowerCase();
    if (/预计|estimate|expected|eta/.test(lowered)) return '预计';
    if (/计划|schedule|planned/.test(lowered)) return '计划';
    return '实际';
  }

  /** 拼出产生该落地时间的节点文案，用于判类（同 Go 版 arrivalEventText）。 */
  function arrivalEventText(items, arrivalTime) {
    for (let index = items.length - 1; index >= 0; index -= 1) {
      const item = items[index];
      if (str(item.time) !== str(arrivalTime)) continue;
      if (!isArrival(item.event) && !isCargoArrival(item.event)) continue;
      return str(`${item.event} ${item.desc || ''}`);
    }
    return '';
  }

  /** 里程碑 -> 一条记录（起飞取首程离港、落地优先取「货物到达」）。 */
  function milestoneRecord(items) {
    const list = asList(items);
    let departureTime = '';
    let origin = list.length ? str(list[0].station) : '';

    const firstDeparture = list.find((item) => isActualDeparture(item.event));
    if (firstDeparture) {
      departureTime = str(firstDeparture.time);
      origin = str(firstDeparture.station) || origin;
    } else {
      const receipt = list.find((item) => isCargoReceipt(item.event));
      if (receipt) {
        departureTime = str(receipt.time);
        origin = str(receipt.station) || origin;
      }
    }
    if (!departureTime && list.length) departureTime = str(list[0].time);

    let arrivalTime = '';
    let destination = '';
    const arrival = lastWhere(list, (item) => isCargoArrival(item.event)) ||
      lastWhere(list, (item) => isArrival(item.event));
    if (arrival) {
      arrivalTime = str(arrival.time);
      destination = str(arrival.station);
    }

    return {
      flight_no: uniqueFlights(list),
      origin: str(origin),
      destination: str(destination),
      departure_time: departureTime,
      arrival_time: arrivalTime,
      arrival_kind: arrivalTime ? kindOfText(arrivalEventText(list, arrivalTime)) : '',
      status: statusOf(list),
      pieces: null,
      batch_label: '',
      milestones: list.map(milestoneMap),
    };
  }

  /**
   * 里程碑的对外形态：time / station / flight / event / desc，东航另带 pieces / weight
   * （README §3；Go 版 asMap 只带 pieces，weight 是插件版补的，便于单证员核对分批）。
   */
  function milestoneMap(item) {
    const map = {
      time: str(item.time),
      station: str(item.station),
      flight: str(item.flight),
      event: str(item.event),
    };
    if (item.desc) map.desc = truncate(item.desc, 80);
    if (item.pieces > 0) map.pieces = item.pieces;
    if (item.weight) map.weight = str(item.weight);
    return map;
  }

  function fillEmpty(record, summary) {
    if (!record.origin) record.origin = summary.origin;
    if (!record.destination) record.destination = summary.destination;
  }

  /**
   * 里程碑 -> 「每批一条」记录。
   *
   * 收货/订舱确认带的是整票件数，不参与分批；运输节点按件数分组，一组一批。
   * 运输节点件数合计 < 整票件数时，补一条「待运」批（批次号连续编号）。
   */
  function buildRecords(milestones, summary, now = new Date()) {
    const groups = [];
    const indexByPieces = new Map();
    for (const item of milestones) {
      if (!(item.pieces > 0) || !MOVEMENT_EVENTS.has(item.event)) continue;
      let index = indexByPieces.get(item.pieces);
      if (index === undefined) {
        index = groups.length;
        indexByPieces.set(item.pieces, index);
        groups.push({ pieces: item.pieces, items: [] });
      }
      groups[index].items.push(item);
    }

    // 没有可用的批次件数：保持整票一行（件数用汇总表的整票件数）。
    if (!groups.length) {
      const record = milestoneRecord(milestones);
      if (summary.pieces > 0) record.pieces = summary.pieces;
      return [AT.records.make(record, now)];
    }

    const moved = groups.reduce((sum, group) => sum + group.pieces, 0);
    const pending = summary.pieces > moved ? summary.pieces - moved : 0;

    // 只有一批且件数等于整票：不是分批，不加批次号。
    if (groups.length === 1 && pending === 0) {
      const record = milestoneRecord(groups[0].items);
      record.pieces = groups[0].pieces;
      fillEmpty(record, summary);
      return [AT.records.make(record, now)];
    }

    const records = groups.map((group) => {
      const record = milestoneRecord(group.items);
      record.pieces = group.pieces;
      fillEmpty(record, summary);
      return record;
    });

    if (pending > 0) {
      // 还没产生运输节点的余量：没有航班/时间，标「运输中」并如实写件数。
      records.push({
        flight_no: '',
        origin: summary.origin,
        destination: summary.destination,
        departure_time: '',
        arrival_time: '',
        arrival_kind: '',
        status: '运输中',
        pieces: pending,
        batch_label: '',
        milestones: [],
      });
    }

    records.forEach((record, index) => {
      record.batch_label = `${index + 1}/${records.length}`;
    });
    return records.map((record) => AT.records.make(record, now));
  }

  // -------------------------------------------------------------------------
  // 结果页 HTML -> 行（run() 的输入；单测直接喂行数组）
  // -------------------------------------------------------------------------

  function htmlCellText(value) {
    return String(value ?? '')
      .replace(/<script[\s\S]*?<\/script>/gi, '')
      .replace(/<style[\s\S]*?<\/style>/gi, '')
      .replace(/<[^>]+>/g, '')
      .replace(/&nbsp;/gi, ' ')
      .replace(/&lt;/gi, '<')
      .replace(/&gt;/gi, '>')
      .replace(/&quot;/gi, '"')
      .replace(/&#39;/gi, "'")
      .replace(/&amp;/gi, '&');
  }

  /** 解析结果页 HTML（POST 回来的整页），取出全部表格行。 */
  function rowsFromHtml(html) {
    const text = String(html ?? '');
    if (!text) return [];
    if (typeof DOMParser !== 'undefined') {
      try {
        const doc = new DOMParser().parseFromString(text, 'text/html');
        const rows = [];
        for (const tr of Array.from(doc.querySelectorAll('tr'))) {
          const cells = Array.from(tr.querySelectorAll('td,th')).map((cell) => compact(cell.textContent));
          if (cells.length) rows.push({ cells });
        }
        return rows;
      } catch {
        /* 退回正则解析 */
      }
    }
    return rowsFromHtmlByRegex(text);
  }

  function rowsFromHtmlByRegex(html) {
    const rows = [];
    const rowPattern = /<tr[^>]*>([\s\S]*?)<\/tr>/gi;
    const cellPattern = /<t[dh][^>]*>([\s\S]*?)<\/t[dh]>/gi;
    let rowMatch;
    while ((rowMatch = rowPattern.exec(html))) {
      const cells = [];
      cellPattern.lastIndex = 0;
      let cellMatch;
      while ((cellMatch = cellPattern.exec(rowMatch[1]))) {
        cells.push(compact(htmlCellText(cellMatch[1])));
      }
      if (cells.length) rows.push({ cells });
    }
    return rows;
  }

  // -------------------------------------------------------------------------
  // 页面交互
  // -------------------------------------------------------------------------

  function isVisible(element) {
    if (!element) return false;
    if (!element.getClientRects || !element.getClientRects().length) return false;
    const style = getComputedStyle(element);
    return style.visibility !== 'hidden' && style.display !== 'none';
  }

  function findInput(patterns) {
    const inputs = Array.from(document.querySelectorAll('input')).filter((input) => {
      const type = String(input.type || 'text').toLowerCase();
      return type !== 'hidden' && !input.disabled;
    });
    for (const pattern of patterns) {
      const found = inputs.find((input) =>
        pattern.test(`${input.name || ''} ${input.id || ''} ${input.placeholder || ''}`));
      if (found) return found;
    }
    return null;
  }

  function findCaptchaInput() {
    return findInput([/strVCode/i, /vcode/i, /captcha/i, /验证码/i]);
  }

  function findCaptchaImage() {
    return Array.from(document.images || [])
      .find((image) => /verificationcode|captcha|vcode|验证码/i.test(image.src || '')) || null;
  }

  function inputValue(selectors) {
    for (const selector of selectors) {
      const element = document.querySelector(selector);
      if (element && typeof element.value === 'string' && element.value) return element.value;
    }
    return '';
  }

  /** 把单号填进页面（填失败不致命：提交时的字段是适配器自己拼的）。 */
  function fillAwb(ctx) {
    const prefixInput = findInput([/strAwbPfx/i, /awbPrefix/i, /prefix/i]);
    const serialInput = findInput([/strbum/i, /strAwbNo/i, /awbNumber/i, /awbContent/i]);
    const fill = (element, value) => {
      if (!element) return;
      try {
        ctx.dom.fill(element, value);
      } catch {
        /* 页面结构不符：忽略，提交仍按 Go 版字段表走 */
      }
    };
    fill(prefixInput, ctx.prefix);
    if (serialInput) {
      fill(serialInput, ctx.serial);
      return;
    }
    // 只有一个输入框的页面：填 8 位序号（前缀另有字段由 POST 带上）。
    const single = Array.from(document.querySelectorAll('input')).find((input) => {
      const type = String(input.type || 'text').toLowerCase();
      return type === 'text' && isVisible(input) && !input.readOnly;
    });
    fill(single, ctx.serial);
  }

  /** 拦截整页回发：submit 事件与「查询」点击都拦下，改为适配器自己 POST。 */
  function interceptSubmit() {
    const state = { submitted: false };
    const looksLikeQuery = (element) => {
      if (!element) return false;
      const signature = `${element.id || ''} ${element.name || ''} ${element.value || ''} ` +
        `${element.textContent || ''}`;
      return /btnQry|strQuery|查询/i.test(signature);
    };
    const onClick = (event) => {
      const element = event.target && event.target.closest
        ? event.target.closest('input,button,a')
        : null;
      if (!looksLikeQuery(element)) return;
      event.preventDefault();
      event.stopImmediatePropagation();
      state.submitted = true;
    };
    const onSubmit = (event) => {
      event.preventDefault();
      event.stopImmediatePropagation();
      state.submitted = true;
    };
    document.addEventListener('click', onClick, true);
    document.addEventListener('submit', onSubmit, true);
    return {
      state,
      reset() { state.submitted = false; },
      release() {
        document.removeEventListener('click', onClick, true);
        document.removeEventListener('submit', onSubmit, true);
      },
    };
  }

  /**
   * 等用户把验证码打进页面：
   *   - 用户按回车 / 点「查询」（被拦截）→ 立刻取当前值提交；
   *   - 否则输入稳定 1.5 秒且至少 4 位时自动提交（东航验证码一般是 4~5 位）。
   */
  async function waitCaptchaCode(guard, input, timeout) {
    let last = '';
    let stableSince = Date.now();
    return AT.waitFor(() => {
      const value = String((input && input.value) || '').replace(/\s+/g, '');
      if (value !== last) {
        last = value;
        stableSince = Date.now();
      }
      if (value.length >= 3 && guard && guard.state.submitted) return value;
      if (value.length >= 4 && Date.now() - stableSince >= 1500) return value;
      return null;
    }, { timeout, interval: 200, label: '东航验证码输入' });
  }

  function refreshCaptcha(image) {
    if (!image) return;
    const now = Date.now();
    if (/[?&]t=\d+/.test(image.src)) image.src = image.src.replace(/([?&])t=\d+/, `$1t=${now}`);
    else image.src = `${image.src}${image.src.includes('?') ? '&' : '?'}t=${now}`;
  }

  function clearInput(ctx, input) {
    if (!input) return;
    try {
      ctx.dom.fill(input, '');
    } catch {
      /* ignore */
    }
  }

  function isCaptchaError(html) {
    return /验证码输入错误|验证码错误|验证码不正确/.test(String(html ?? ''));
  }

  /**
   * 表单字段：先取页面表单里的隐藏域（__VIEWSTATE / __EVENTVALIDATION / 站方新增令牌），
   * 再用 Go 版抓包得到的字段表覆盖。
   *
   * 只复制隐藏域、不复制用户可填字段：可见字段的值由下面的固定表给（与 Go 版一致），
   * 免得把页面上的空值/下拉默认值带进 POST 影响查询条件。
   */
  function buildForm(ctx, code, form) {
    const params = new URLSearchParams();
    try {
      if (form && form.elements) {
        for (const element of Array.from(form.elements)) {
          if (!element || !element.name) continue;
          if (String(element.type || '').toLowerCase() !== 'hidden') continue;
          params.set(element.name, String(element.value ?? ''));
        }
      }
    } catch {
      /* 取不到表单就只用下面的固定字段 */
    }

    // 字段名与值严格对齐 Go 版（浏览器抓包口径）。
    params.set('__VIEWSTATE', inputValue(['#__VIEWSTATE', 'input[name="__VIEWSTATE"]']) ||
      params.get('__VIEWSTATE') || '');
    params.set('__EVENTVALIDATION', inputValue(['#__EVENTVALIDATION', 'input[name="__EVENTVALIDATION"]']) ||
      params.get('__EVENTVALIDATION') || '');
    params.set('rowid', '1');
    params.set('clientOffset', '+08:00');
    params.set('clientOffsetMinutes', '-480');
    params.set('txtstrAwbPfx0', ctx.prefix);
    params.set('txtstrbum0', ctx.serial);
    params.set('btnQry', '查询');
    params.set('txtMailAddr', '');
    params.set('txtStatusCode$__txtSelect', '选择跟踪状态');
    params.set('txtAwbs', `${ctx.prefix}-${ctx.serial},`);
    params.set('hidStatusCode', '');
    params.set('strVCodeAWB', code);
    return params;
  }

  function submitUrl(ctx) {
    const url = new URL(location.href);
    url.hash = '';
    if (!url.searchParams.has('strValue')) {
      url.searchParams.set('strValue', `${ctx.prefix}-${ctx.serial}`);
    }
    return url.toString();
  }

  /** 用页面同会话 POST 表单（与 Go 版 Fetch 完全同一套字段），返回结果页 HTML。 */
  async function submitQuery(ctx, code, form) {
    const params = buildForm(ctx, code, form);
    if (!params.get('__VIEWSTATE')) {
      throw new AT.ATError('东航页面表单状态已失效（__VIEWSTATE 为空），请刷新页面后重试', { code: 'session' });
    }
    const response = await ctx.http.gbText(submitUrl(ctx), {
      method: 'POST',
      form: params,
      timeout: SUBMIT_TIMEOUT,
    });
    if (response.status >= 400) {
      throw new AT.ATError(`东航查询页返回 HTTP ${response.status}，请稍后重试`, { code: 'http' });
    }
    return response.text;
  }

  /** 运单号模 7 校验（与 Go 版 checkAWBCheckDigit 一致）。 */
  function checkDigit(serial) {
    if (!/^\d{8}$/.test(serial)) return false;
    return Number(serial.slice(0, 7)) % 7 === Number(serial.slice(7));
  }

  globalThis.__AT_REGISTER({
    code: '112',
    name: '中国东方航空 China Eastern Cargo',
    page: PAGE,
    timeout: 300000,
    parse,
    async run(ctx) {
      const prefix = String(ctx.prefix || '');
      const serial = String(ctx.serial || '');
      if (!/^\d{8}$/.test(serial)) {
        throw new AT.ATError(`东航运单号格式不合法：${ctx.awb}（应为 112-XXXXXXXX）`, { code: 'invalid' });
      }
      if (!checkDigit(serial)) {
        throw new AT.ATError(
          `东航运单号 ${ctx.awb} 模7校验不过（前 7 位 mod 7 ≠ 第 8 位），请核对单号`,
          { code: 'invalid' },
        );
      }
      if (!/cargo2\.ceair\.com$/i.test(location.hostname)) {
        throw new AT.ATError(
          `当前标签页不是东航货物跟踪页（${location.hostname}），需要重新打开查询页后重试`,
          { code: 'session' },
        );
      }

      ctx.report(`填写东航运单号：${prefix}-${serial}`);
      fillAwb(ctx);

      // 整体预算：人工过验证码最多等 CAPTCHA_TIMEOUT，但必须给提交/解析留时间，
      // 否则会被 runtime 的 withTimeout 整体掐断（后台看到的是「查询超时」）。
      const budget = (Number(ctx.timeout) || 300000) - 60000;
      const deadline = Date.now() + Math.max(30000, Math.min(CAPTCHA_TIMEOUT, budget));
      const remaining = () => Math.max(5000, deadline - Date.now());

      const captchaInput = findCaptchaInput();
      const captchaImage = findCaptchaImage();
      const needsCaptcha = Boolean(captchaInput || captchaImage);
      if (needsCaptcha && !captchaInput) {
        throw new AT.ATError('东航页面上没找到验证码输入框，请刷新页面后重试', { code: 'dom' });
      }

      let guard = null;
      let code = '';
      let form = null;
      let html = '';
      let rounds = 0;
      try {
        if (needsCaptcha) {
          guard = interceptSubmit();
          // 看住「查询」按钮所在表单（字段要按这个表单的隐藏域拼）。
          form = captchaInput && captchaInput.form ? captchaInput.form : null;
          ctx.human.needed('请在东航页面输入验证码，插件会自动继续');
          ctx.report('验证码输完会自动提交；按回车或点「查询」也行（插件接管提交，不会刷新页面）', 'info');
          code = await waitCaptchaCode(guard, captchaInput, remaining());
          ctx.report(`已收到验证码（${code.length} 位），提交东航查询`);
        } else {
          ctx.report('页面上没有验证码（可能已通过校验），直接提交查询');
        }

        for (;;) {
          rounds += 1;
          html = await submitQuery(ctx, code, form);
          if (!isCaptchaError(html)) break;
          if (rounds >= MAX_CAPTCHA_ROUNDS) break;
          if (deadline - Date.now() < 15000) {
            throw new AT.ATError('东航验证码等待超时，请稍后重新查询（也可以刷新页面后再试）', { code: 'timeout' });
          }
          ctx.report(`验证码不正确（第 ${rounds} 次），已换一张，请重新输入`, 'warn');
          refreshCaptcha(captchaImage);
          clearInput(ctx, captchaInput);
          if (guard) guard.reset();
          ctx.human.needed('验证码不正确，请重新输入，插件会自动继续');
          code = await waitCaptchaCode(guard, captchaInput, remaining());
        }
      } finally {
        if (guard) guard.release();
      }

      if (isCaptchaError(html)) {
        throw new AT.ATError(
          `东航验证码连续 ${rounds} 次未通过，请刷新页面后重试（也可以稍后再查，避免被风控）`,
          { code: 'captcha' },
        );
      }

      const records = parse(rowsFromHtml(html));
      if (!records.length) {
        throw new AT.ATError(
          `东航未查询到运单 ${prefix}-${serial} 的追踪信息（请核对单号，或稍后重试）`,
          { code: 'not-found', rawExcerpt: ctx.http.excerpt(html) },
        );
      }
      ctx.report(`已解析 ${records.length} 条东航记录`);
      return { records, url: location.href };
    },
  });
})();