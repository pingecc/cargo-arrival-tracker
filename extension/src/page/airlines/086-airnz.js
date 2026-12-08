// 086 新西兰航空货运 Air New Zealand Cargo 追踪适配器。
//
// 站点：https://www.airnewzealandcargo.com/self-service/track-and-trace
// 站点前置 CloudFront + AWS WAF，且是**采样式封锁**：同一 URL 同一会话，有时直接渲染
// 结果，有时给 Human Verification 挑战页或 403。裸 HTTP 对页面自己发的
//   POST /self-service/api/cargoMultiTrack
// 一律 403（需要 x-csrf-token + AIRNZ-CorrelationID，且请求体结构未联调确认），
// 所以和 Go 版一样走**真页面 + 读 DOM**：
//
//   1) 页面已经在结果上（URL 带 awb，或用户手动查过）→ 直接读；
//   2) 否则填单（input[name=awb] 之类）→ 点 Track / 回车 → 等 Booking information；
//   3) Recorded history 默认只展开第一段航段，其余段要点「XXX-YYY」段标签才切换。
//      标签是 [role=tab] 的 button；CDP 真实鼠标点会被透明浮层挡住（2026-12-08
//      实测 elementFromPoint 落在 DIV 上、React 收不到），必须往**标签按钮**上派发
//      pointer/mouse 全套事件（ctx.dom.click 正是这么做的），点完确认 aria-selected
//      变了再读，切不动的段自动跳过。
//
// 为什么没有复刻 cargoMultiTrack 响应：Go 版也只**监听**页面自己发的这个请求
// （用 CDP Network 拿响应体），插件在页面里拿不到响应体，所以仍以 DOM 为准；
// 两端口径必须一致，任何一侧改口径都要同步另一侧。
//
// 落地口径与 internal/adapters/airnz.go 一致：
//   - 起飞 = 时间最早的 Departed；
//   - 落地只认**最终目的港**（Booking information 最后一行的 To）的
//     Arrived at Destination / Received；中转站（如 AKL）的到达、收货不算落地
//     （2026-12-08 用户反馈：086 显示第一段的落地时间，要显示第二段的）。
//     还没到最终目的港时用最后一段的计划到达兜底（口径「计划」）；
//   - 状态 = 目的港上最新的事件；目的港还没事件时取最深一段里最新的那条
//     （各站都是当地时间，不能跨段直接比字符串）；
//   - 件数取 Booking information 的 Pcs 列，没有就用汇总行「N pcs」；
//   - 整票一行（Go 版也不分批）。
//
// 时间写法：「14 Nov 2026•09:41」（• 是站方的分隔点），
// 统一交给 ctx.time.normalizeTimeText(text, ['02 Jan 2006 15:04'])。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const PAGE = 'https://www.airnewzealandcargo.com/self-service/track-and-trace';
  // Go 版先打开 widget 页预热会话；插件不能导航（会让脚本上下文失效），
  // 改成同源 GET 一次拿 Cookie / WAF token，失败无所谓。
  const WIDGET = 'https://www.airnewzealandcargo.com/self-service/widget?locale=en-NZ';

  // Go: timestr.Normalize(text, []string{"02 Jan 2006 15:04"})
  const TIME_LAYOUTS = ['02 Jan 2006 15:04'];

  // Go: airNZStatusLabels（英文 label -> 中文）。
  const STATUS_LABELS = {
    accepted: '已收货',
    'assigned to flight': '已配舱',
    departed: '已起飞',
    'arrived at destination': '已落地',
    'ready for collection': '已通知提货',
    collected: '已提货',
    delivered: '已交付',
    notified: '已通知提货',
    received: '已到港',
  };
  // 注意：Go 版映射表里没有 Customs / Delayed，遇到时保留英文原文，这里保持一致。

  // 页面状态特征（与 Go 的 airNZPageStateJS 一致）。
  const BLOCKED_RE = /could not be satisfied|Request blocked|Human Verification|verify that you're not a robot|enable JavaScript/i;
  const READY_RE = /Booking information/i;
  const READY_FORM_RE = /Enter your air waybill/i;
  const NOT_FOUND_RE = /no records? found|not found|invalid air waybill|does not exist/i;

  // 事件三行组：label -> 描述行 -> 站点时间行。
  const EVENT_LABEL_RE = /^(Accepted|Assigned to flight|Departed|Arrived at Destination|Ready for collection|Collected|Delivered|Notified|Received|Customs|Delayed)\b/;
  const EVENT_DESC_RE = /^(\d+)\s*Pcs\s+[\d.,]+\s+kg\s+Consignment\s+(.+?)(?:\s+on flight\s+([A-Z0-9]+))?(?:\s+at\s+([A-Z]{3}))?$/;
  const EVENT_TIME_RE = /^([A-Z]{3})[•·]?\s*(\d{1,2}\s+[A-Za-z]{3}\s+\d{4}[•·]?\s*\d{1,2}:\d{2})/;
  // 汇总行：HKG – YVR（注意是 en dash）/ 34 pcs / 734 kg
  const ROUTE_RE = /^([A-Z]{3})\s*[–-]\s*([A-Z]{3})$/;
  const PCS_RE = /^(\d+)\s*pcs$/;
  const DOT_RE = /[•·]/g;

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);

  function firstNonEmpty(...values) {
    for (const value of values) {
      const text = str(value);
      if (text) return text;
    }
    return '';
  }

  /** 「14 Nov 2026•09:41」->「2026-11-14 09:41」（• / · 先换成空格）。 */
  function normalizeAirNZTime(value, now) {
    const text = str(value).replace(DOT_RE, ' ').replace(/\s+/g, ' ').trim();
    if (!text) return '';
    return str(AT.time.normalizeTimeText(text, TIME_LAYOUTS, now));
  }

  function statusLabel(label) {
    const text = str(label);
    const zh = STATUS_LABELS[text.toLowerCase()];
    return zh || text;
  }

  /**
   * 从 body 行序列里扫事件（结构固定三行：label / 描述 / 站点时间）。
   * 描述行或站点时间行缺失时也要继续推进（有些事件没有描述行）。
   */
  function parseEvents(lines, now = new Date()) {
    const events = [];
    for (let index = 0; index < lines.length; index += 1) {
      const line = lines[index];
      if (!EVENT_LABEL_RE.test(line)) continue;
      const event = {
        label: str(line), status: '', time: '', station: '', flight: '', desc: '', atStation: '',
      };
      // label 与描述之间可能有一个孤立的 • 分隔行，先跳过
      if (index + 1 < lines.length && /^[•·\s]*$/.test(str(lines[index + 1]))) index += 1;
      if (index + 1 < lines.length) {
        const match = EVENT_DESC_RE.exec(lines[index + 1]);
        if (match) {
          event.desc = str(match[1]);
          event.flight = str(match[2]);
          event.atStation = str(match[3]);
          index += 1;
        }
      }
      if (index + 1 < lines.length) {
        const match = EVENT_TIME_RE.exec(lines[index + 1]);
        if (match) {
          event.station = match[1];
          event.time = normalizeAirNZTime(match[2], now);
          index += 1;
        }
      }
      event.status = statusLabel(event.label);
      if (!event.time && !event.label) continue;
      events.push(event);
    }
    return events;
  }

  /** 多段合并后会有重复事件：按 Go 的 key（label|time|station）去重。 */
  function dedupeEvents(events) {
    const seen = new Set();
    const unique = [];
    for (const event of events) {
      const key = `${event.label}|${event.time}|${event.station}`;
      if (seen.has(key)) continue;
      seen.add(key);
      unique.push(event);
    }
    return unique;
  }

  /**
   * Booking information + 全部段事件 -> 系统记录（单测直接调 parse）。
   * 纯函数：不碰 DOM、不发请求。
   *
   * events 带 segment（第几段 Recorded history，0 起），用于「状态取最深一段」，
   * 避免各站当地时间跨段比大小（AKL 22:14 起飞 vs YVR 13:57 落地）。
   */
  function buildRecords(bookings, events, lines, now = new Date()) {
    if (!bookings.length && !events.length) return [];

    const flights = [];
    const seenFlight = new Set();
    let origin = '';
    let destination = '';
    let piecesText = '';

    for (const row of bookings) {
      // From / To / Flight / Status / SchedDep / SchedArr / Pcs / Weight
      if (row.length < 8) continue;
      if (!origin) origin = str(row[0]).toUpperCase();
      // 最后一行就是最终目的港；中转站的到达事件不会覆盖它。
      const to = str(row[1]).toUpperCase();
      if (to) destination = to;
      const flight = str(row[2]).toUpperCase();
      if (flight && !seenFlight.has(flight)) {
        seenFlight.add(flight);
        flights.push(flight);
      }
      if (!piecesText) piecesText = str(row[6]);
    }

    // 汇总行兜底（HKG – YVR / 34 pcs）
    for (const line of lines) {
      if (!origin || !destination) {
        const match = ROUTE_RE.exec(line);
        if (match) {
          origin = origin || match[1];
          destination = destination || match[2];
        }
      }
      if (!piecesText) {
        const match = PCS_RE.exec(line.toLowerCase());
        if (match) piecesText = match[1];
      }
    }

    let lastArrival = '';
    let lastArrivalKind = '';
    let firstDeparture = '';
    let destinationStatus = '';
    let destinationStatusTime = '';
    let deepestSegment = -1;
    let deepestStatus = '';
    let deepestStatusTime = '';
    let lastEventStatus = '';
    for (const event of events) {
      const station = firstNonEmpty(event.station, event.atStation);
      if (event.time && event.status) lastEventStatus = event.status;
      switch (str(event.label).toLowerCase()) {
        case 'departed':
          // 起飞取时间最早的一条 Departed（Go 版另带 departure_kind，
          // 插件记录口径里没有该字段，make() 会忽略）。
          if (event.time && (!firstDeparture || event.time < firstDeparture)) {
            firstDeparture = event.time;
          }
          break;
        case 'arrived at destination':
        case 'received':
          if (!event.time) break;
          // 中转站的到达/收货只是过站，不算落地：只认最终目的港。
          if (destination && station && station !== destination) break;
          if (!lastArrival || event.time > lastArrival) {
            lastArrival = event.time;
            lastArrivalKind = '实际';
          }
          if (!destination && station) destination = station;
          break;
        case 'collected':
        case 'delivered':
          // 提货/交付站即最终目的站；站为空时保留已有目的站（不学 Go 那样清空）。
          if (!destination && station) destination = station;
          break;
        default:
          break;
      }
      if (!event.status || !event.time) continue;
      if (destination && station === destination) {
        if (!destinationStatusTime || event.time >= destinationStatusTime) {
          destinationStatus = event.status;
          destinationStatusTime = event.time;
        }
      }
      const segment = typeof event.segment === 'number' ? event.segment : 0;
      if (segment > deepestSegment) {
        deepestSegment = segment;
        deepestStatus = event.status;
        deepestStatusTime = event.time;
      } else if (segment === deepestSegment && (!deepestStatusTime || event.time >= deepestStatusTime)) {
        deepestStatus = event.status;
        deepestStatusTime = event.time;
      }
    }

    // booking 表里的计划到达时间兜底（最后一段 Scheduled Arrival）：
    // 还没到最终目的港时用「计划」，不拿中转站的到达冒充落地。
    if (!lastArrival && bookings.length) {
      const last = bookings[bookings.length - 1];
      if (last.length >= 6) {
        const planned = normalizeAirNZTime(last[5], now);
        if (planned) {
          lastArrival = planned;
          lastArrivalKind = '计划';
        }
      }
    }
    const status = destinationStatus || deepestStatus || lastEventStatus;

    let pieces = null;
    const value = Number.parseInt(str(piecesText), 10);
    if (Number.isFinite(value) && value > 0) pieces = value;

    return [AT.records.make({
      flight_no: flights.join('/'),
      origin,
      destination,
      pieces,
      departure_time: firstDeparture,
      arrival_time: lastArrival,
      arrival_kind: lastArrivalKind,
      status,
      batch_label: '',
    }, now)];
  }

  /**
   * payload -> 系统记录。支持两种写法：
   *   { bookings, lines }                      —— 单段 / 已合并的行序列
   *   { bookings, segments: [{label, lines}] } —— run() 逐段读到的行序列
   * 每个分组记一个 segment 序号（用于「状态取最深一段」），重复事件统一去重。
   */
  function parse(payload, now = new Date()) {
    const source = asMap(payload);
    const bookings = asList(source.bookings).map((row) => asList(row).map((value) => str(value)));
    const groups = [];
    for (const item of asList(source.segments)) {
      const groupLines = asList(asMap(item).lines).map((line) => str(line)).filter(Boolean);
      if (groupLines.length) groups.push(groupLines);
    }
    if (!groups.length) {
      const single = asList(source.lines).map((line) => str(line)).filter(Boolean);
      if (single.length) groups.push(single);
    }
    const events = [];
    const lines = [];
    groups.forEach((groupLines, index) => {
      lines.push(...groupLines);
      for (const event of parseEvents(groupLines, now)) {
        event.segment = index;
        events.push(event);
      }
    });
    return buildRecords(bookings, dedupeEvents(events), lines, now);
  }

  // =========================================================================
  // 页面操作（run 里用）
  // =========================================================================

  function pageText(scope) {
    try {
      const element = scope || (typeof document !== 'undefined' ? document.body : null);
      return String((element && element.innerText) || '');
    } catch {
      return '';
    }
  }

  function assertTrackingPage() {
    const href = String((typeof location !== 'undefined' && location.href) || '');
    if (!/airnewzealandcargo\.com/i.test(href)) {
      throw new AT.ATError('当前标签页不是新西兰航空货运追踪页，需要重新打开页面后再查', { code: 'session' });
    }
  }

  /** 剩余时间预算（毫秒）：留 30 秒给逐段展开与收尾，最多等 40 秒。 */
  function waitBudget(ctx) {
    const spent = Date.now() - (ctx.startedAt || Date.now());
    const total = ctx.timeout || 120000;
    return Math.min(40000, Math.max(10000, total - spent - 30000));
  }

  function pageState() {
    const text = pageText();
    const head = text.slice(0, 2000);
    return {
      blocked: BLOCKED_RE.test(head),
      ready: READY_RE.test(text) || (READY_FORM_RE.test(text) && /Track & trace/i.test(text)),
      notFound: NOT_FOUND_RE.test(text),
    };
  }

  function blockedError() {
    return new AT.ATError(
      '新西兰航空把这次查询挡在 AWS WAF 挑战页（采样式封锁）。插件会重新加载页面再试一次；'
      + '仍失败请稍后重试，或先在本机浏览器打开追踪页人工确认一次',
      { code: 'session' },
    );
  }

  function notFoundError(awb) {
    return new AT.ATError(
      `新西兰航空未查到该运单：${awb}（该前缀单据可能不存在或已过期）`,
      { code: 'not-found' },
    );
  }

  function rowsOf(ctx, table) {
    if (!table) return [];
    const rows = [];
    for (const tr of ctx.dom.qa('tbody tr', table)) {
      const cells = ctx.dom.qa('td', tr).map((td) => ctx.dom.text(td));
      if (cells.length >= 5) rows.push(cells);
    }
    return rows;
  }

  /** Booking information 表（Go 只读第一个 table，这里第一个没数据时再兜底找）。 */
  function readBookings(ctx) {
    const tables = ctx.dom.qa('table');
    for (const table of tables) {
      const rows = rowsOf(ctx, table);
      if (rows.length) return rows;
    }
    return [];
  }

  function hasBookingTable(ctx) {
    return readBookings(ctx).some((row) => row.length >= 8);
  }

  function readLines() {
    return pageText().split('\n').map((line) => line.trim()).filter(Boolean);
  }

  /** 航段标签（[role=tab] 的按钮），用于逐段切换 Recorded history。 */
  function readTabs(ctx) {
    const tabs = [];
    for (const element of ctx.dom.qa('[role=tab]')) {
      const label = str(element.innerText || element.textContent);
      if (!label) continue;
      const rect = element.getBoundingClientRect();
      if (rect.width <= 0 || rect.height <= 0) continue;
      tabs.push({ label, element });
    }
    return tabs;
  }

  /** 当前选中（aria-selected / data-state=active）的段标签文字。 */
  function activeTabLabel() {
    const tab = document.querySelector('[role=tab][aria-selected=true]')
      || document.querySelector('[role=tab][data-state=active]');
    return tab ? str(tab.innerText || tab.textContent) : '';
  }

  /**
   * 点击段标签切换 Recorded history，等它真正选中（最多 3 秒）。
   * 必须点 [role=tab] 的按钮本身：它的可点区域被透明浮层盖住，坐标点击会落在浮层上
   * （2026-12-08 实测），ctx.dom.click 直接往元素派发 pointer/mouse 全套事件才有效。
   */
  async function clickTab(ctx, tab) {
    try {
      ctx.dom.scrollTo(tab.element);
      await AT.sleep(200);
      ctx.dom.click(tab.element);
    } catch {
      return false;
    }
    const deadline = Date.now() + 3000;
    while (Date.now() < deadline) {
      if (activeTabLabel() === tab.label) {
        // 选中态和列表是同一次 React 提交，留一点余量再让调用方读行。
        await AT.sleep(300);
        return true;
      }
      await AT.sleep(200);
    }
    return false;
  }

  /** 读一次页面：Booking 表 + body 行。 */
  function readPayload(ctx) {
    return { bookings: readBookings(ctx), lines: readLines() };
  }

  const NUMBER_HINT = /awb|air\s*waybill|waybill|document/i;
  const PREFIX_HINT = /prefix|awb.?code|carrier.?code/i;

  function isUsableInput(ctx, input) {
    if (!input || input.disabled || input.readOnly) return false;
    if (String(input.type || '').toLowerCase() === 'hidden') return false;
    return ctx.dom.visible(input);
  }

  function findInput(ctx, hint) {
    const inputs = ctx.dom.qa('input').filter((input) => isUsableInput(ctx, input));
    return inputs.find((input) => {
      const haystack = [
        input.name, input.id, input.placeholder,
        input.getAttribute('aria-label'), input.getAttribute('data-testid'),
      ].join(' ');
      return hint.test(haystack);
    }) || null;
  }

  /** 对应 Go 的 widget 预热：同源先访问一次，拿站点 Cookie / WAF token（失败忽略）。 */
  async function warmUp(ctx) {
    try {
      await ctx.http.request(WIDGET, { timeout: 12000 });
    } catch {
      /* 预热失败不影响主流程 */
    }
  }

  /**
   * 填单并提交（Best-effort：站方表单选择器未在浏览器里联调确认）。
   * 站点展示的运单号带横线（086-60419166），这里按展示格式填。
   */
  async function startQuery(ctx, awb) {
    const input = findInput(ctx, NUMBER_HINT);
    if (!input) return false;
    const prefixInput = findInput(ctx, PREFIX_HINT);
    if (prefixInput && prefixInput !== input) {
      try {
        ctx.dom.fill(prefixInput, ctx.prefix);
      } catch {
        /* 有的站点是下拉框，保持默认 086 即可 */
      }
    }
    ctx.dom.fill(input, awb);

    const scope = input.closest?.('form') || document;
    const buttons = ctx.dom.qa('button,[type=submit],[role=button]', scope)
      .filter((element) => ctx.dom.visible(element));
    const button = buttons.find((element) => /^(track|track & trace|search|submit|go)$/i.test(ctx.dom.text(element)))
      || buttons.find((element) => /track|search/i.test(ctx.dom.text(element)));
    if (button) {
      ctx.dom.click(button);
    } else {
      ctx.dom.press('Enter', input);
    }
    return true;
  }

  /** 等结果区：Booking information / Recorded history 出现。 */
  async function waitForResults(ctx, awb) {
    const deadline = Date.now() + waitBudget(ctx);
    for (;;) {
      const state = pageState();
      if (state.blocked) throw blockedError();
      if (state.notFound) throw notFoundError(awb);
      if (hasBookingTable(ctx) || /Recorded history/i.test(pageText())) return true;
      if (Date.now() >= deadline) {
        const finalState = pageState();
        if (finalState.blocked) throw blockedError();
        if (finalState.notFound) throw notFoundError(awb);
        throw new AT.ATError(
          `新西兰航空结果区未渲染（运单 ${awb} 可能无记录，或被 AWS WAF 静默拦截）。请稍后重试`,
          { code: 'timeout', rawExcerpt: AT.excerpt(pageText(), 300) },
        );
      }
      await AT.sleep(900);
    }
  }

  globalThis.__AT_REGISTER({
    code: '086',
    name: '新西兰航空货运 Air New Zealand Cargo',
    page: PAGE,
    timeout: 120000,
    parse,
    async run(ctx) {
      assertTrackingPage();
      const awb = `${ctx.prefix}-${ctx.serial}`;
      ctx.report(`新西兰航空：查询 ${awb}`);

      // AWS WAF 的静默挑战会自己 reload 放行：见到挑战页先原地等一轮，
      // 还是挑战页才算本次失败（Go 版同样是「等 5 秒再看一次」）。
      if (pageState().blocked) {
        const graceDeadline = Date.now() + 10000;
        while (Date.now() < graceDeadline && pageState().blocked) await AT.sleep(1000);
        if (pageState().blocked) throw blockedError();
      }

      // 1) 已经在结果上（URL 带 awb / 用户手动查过）就直接读
      let initial = readPayload(ctx);
      let hasResults = initial.bookings.some((row) => row.length >= 8)
        || /Recorded history/i.test(pageText());

      if (!hasResults) {
        // 2) 预热 + 填单查询
        await warmUp(ctx);
        const submitted = await startQuery(ctx, awb);
        if (!submitted) {
          const state = pageState();
          if (state.blocked) throw blockedError();
          throw new AT.ATError('新西兰航空追踪页上没找到运单输入框，页面结构可能已改版，需要更新适配器', {
            code: 'dom',
            rawExcerpt: AT.excerpt(pageText(), 300),
          });
        }
        ctx.report('已提交，等待新西兰航空返回');
        await waitForResults(ctx, awb);
        initial = readPayload(ctx);
      }

      // 3) 逐段展开 Recorded history：默认只展开第一段，其余段点标签切换。
      const groups = [{ label: '', lines: initial.lines.slice() }];
      const tabs = readTabs(ctx);
      for (let index = 1; index < tabs.length; index += 1) {
        if (!(await clickTab(ctx, tabs[index]))) continue;
        groups.push({ label: tabs[index].label, lines: readLines() });
      }

      const records = parse({ bookings: initial.bookings, segments: groups });
      if (!records.length) {
        throw new AT.ATError(
          `新西兰航空结果区已渲染，但没解析出 ${awb} 的运输事件（可能单号不存在或页面结构变了）`,
          { code: 'empty', rawExcerpt: AT.excerpt(pageText(), 300) },
        );
      }
      ctx.report(`已解析 ${records.length} 条轨迹`);
      return { records, url: ctx.page.url };
    },
  });
})();