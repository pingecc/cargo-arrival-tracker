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
//   3) Recorded history 默认只展开第一段航段，其余段要点击「XXX-YYY」段标签才切换
//      （React 合成事件，Go 用 CDP 真实鼠标事件）。插件里用 ctx.dom.click（带
//      pointer/mouse 全套事件），**能否被 React 接收需联调确认**；点不动的段会
//      自动跳过，只用已读到的段。
//
// 为什么没有复刻 cargoMultiTrack 响应：Go 版并没有自己发这个请求（它是页面自己发、
// rod 只是监听网络），响应字段名没有真实报文可对；等联调抓到 JSON 再补接口路径，
// 现在以 DOM 为准（与 Go 的落地口径完全一致）。
//
// 落地口径与 internal/adapters/airnz.go 一致：
//   - 起飞 = 时间最早的 Departed；落地 = 时间最晚的 Arrived at Destination / Received；
//   - 没有落地事件时用 Booking information 最后一行的计划到达兜底（口径「计划」）；
//   - 状态 = 规范化时间最新的那个事件；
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
  const SEGMENT_LABEL_RE = /^[A-Z]{3}-[A-Z]{3}$/;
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
      if (row.length >= 8) {
        if (!origin) origin = str(row[0]).toUpperCase();
        destination = str(row[1]).toUpperCase();
        const flight = str(row[2]).toUpperCase();
        if (flight && !seenFlight.has(flight)) {
          seenFlight.add(flight);
          flights.push(flight);
        }
        if (!piecesText) piecesText = str(row[6]);
      }
    }

    // 汇总行兜底（HKG – YVR / 34 pcs）
    for (const line of lines) {
      if (!origin) {
        const match = ROUTE_RE.exec(line);
        if (match) {
          origin = match[1];
          destination = match[2];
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
    let status = '';
    let statusTime = '';
    // 页面 Recorded history 默认 Newest 排序，但多段合并后顺序不可靠：
    // 起飞取最早、落地取最晚、状态取时间最新，全部按规范化时间比较。
    let lastEventLabel = '';
    for (const event of events) {
      const station = firstNonEmpty(event.station, event.atStation);
      if (event.time) lastEventLabel = event.status;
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
          if (event.time && (!lastArrival || event.time > lastArrival)) {
            lastArrival = event.time;
            lastArrivalKind = '实际';
            if (station) destination = station;
          }
          break;
        case 'collected':
        case 'delivered':
          // 提货/交付站即最终目的站；站为空时保留已有目的站（不学 Go 那样清空）。
          if (event.time && station) destination = station;
          break;
        default:
          break;
      }
      if (event.status && event.time && event.time >= statusTime) {
        statusTime = event.time;
        status = event.status;
      }
    }

    // booking 表里的计划到达时间兜底（最后一段 Scheduled Arrival）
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
    if (!status && lastEventLabel) status = lastEventLabel;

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
   * DOM 抽取结果 { bookings, lines }（或只给 lines）-> 系统记录。
   * 多段 Recorded history 合并成 line 序列后，事件在这里统一去重。
   */
  function parse(payload, now = new Date()) {
    const source = asMap(payload);
    const bookings = asList(source.bookings).map((row) => asList(row).map((value) => str(value)));
    const lines = asList(source.lines).map((line) => str(line)).filter(Boolean);
    const events = dedupeEvents(parseEvents(lines, now));
    return buildRecords(bookings, events, lines, now);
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

  /** 航段标签（HKG-AKL 之类叶子节点），用于逐段切换 Recorded history。 */
  function readSegments(ctx) {
    const segments = [];
    const seen = new Set();
    for (const element of ctx.dom.qa('*')) {
      if (element.children.length !== 0) continue;
      const label = str(element.textContent);
      if (!SEGMENT_LABEL_RE.test(label)) continue;
      if (seen.has(label)) continue;
      // 与 Go 一致：用屏幕坐标排除隐藏节点（比 getComputedStyle 便宜）。
      const rect = element.getBoundingClientRect();
      if (rect.width <= 0 || rect.height <= 0) continue;
      seen.add(label);
      segments.push({ label, element });
    }
    return segments;
  }

  function findSegmentElement(label) {
    for (const element of document.querySelectorAll('*')) {
      if (element.children.length !== 0) continue;
      if (str(element.textContent) !== label) continue;
      const rect = element.getBoundingClientRect();
      if (rect.width > 0 && rect.height > 0) return element;
    }
    return null;
  }

  /**
   * 点击段标签切换 Recorded history。
   * 注意：Go 里 JS element.click() 点不动（React 合成事件），必须真实鼠标事件；
   * 插件用 ctx.dom.click 派发 pointer/mouse 全套事件，是否被接收需联调确认。
   */
  async function clickSegment(ctx, label) {
    const element = findSegmentElement(label);
    if (!element) return false;
    ctx.dom.scrollTo(element);
    await AT.sleep(250);
    ctx.dom.click(element);
    await AT.sleep(1200);
    return true;
  }

  /** 读一次页面：Booking 表 + body 行 + 段标签。 */
  function readPayload(ctx) {
    return { bookings: readBookings(ctx), lines: readLines(), segments: readSegments(ctx) };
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

      // 3) 逐段展开 Recorded history（其余段要点击段标签才切换）
      const lines = initial.lines.slice();
      for (const segment of initial.segments) {
        if (!(await clickSegment(ctx, segment.label))) continue;
        lines.push(...readLines());
      }

      const records = parse({ bookings: initial.bookings, lines });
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