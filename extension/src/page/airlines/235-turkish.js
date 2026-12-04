// 235 土耳其航空货运 Turkish Cargo 追踪适配器。
//
// 站点：https://www.turkishcargo.com/en/cargo-tracking
// 站点是 Next.js SPA + PerimeterX（Human）人机校验：裸 HTTP / curl 一律 403，
// 只有真浏览器里带着页面自己的 _px3 Cookie 才偶尔放行。所以插件里也必须
// 在**当前这个真实页面**上取数：
//
//   1) 先复刻页面自身发的接口（请求体见 docs/冷门前缀攻克记录-20261120.md）：
//        POST https://www.turkishcargo.com/api/proxy/onlineServices/shipmentTracking
//        {"trackingFilters":[{"shipmentPrefix":"235","masterDocumentNumber":"99368544"}]}
//      接口返回的 shipmentTrackings / trackingHistoryDetails 字段名**未联调确认**
//      （见 docs），因此这里用候选字段名容错映射；映射不出可用行就像接口失败一样
//      退回 DOM。
//   2) 接口被 PX 拦（403）/ 非 JSON / 结构不认识时，退回 DOM：
//      按 Go 版同样规则填单提交，等 .CargoStatusHistoryCard table 出现，
//      再按 turkishExtractJS 的同一套规则读 9 列「Status History」表
//      （Status / Description / Station / Flight no / Planned pcs+wgt /
//        Actual pcs+wgt / Actual time / ETA / ETD）。
//
// 落地口径与 internal/adapters/turkish.go 完全一致：
//   - 起飞 = 第一条 DEP 行的实际时间（无实际则用该行 ETD；Go 的 departure_kind
//     不在插件记录口径里，不输出）；
//   - 落地 = 最后一条 ARR/RCF 行的实际时间（无实际则 ETA，口径「预计」）；
//     一条到达行都没有（在途票）时，用最深一段航班自带的 ETA 兜底（「预计」）；
//   - 状态 = 最后一条能翻译出中文标签的行；件数取第一行「Actual pieces / weight」
//     的件数，没有就用概览里的「N piece(s)」；
//   - 整票一行：页面本身没有分批依据，不谎报分批（batch_label 留空）。
//
// 时间写法：站方是 "14.11.2026 22:01" 与 "15 Nov 2026 12:21" 两种，
// 统一交给 ctx.time.normalizeTimeText(text, ['02.01.2006 15:04', '02 Jan 2006 15:04'])。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const BASE = 'https://www.turkishcargo.com';
  const PAGE = `${BASE}/en/cargo-tracking`;
  const API = `${BASE}/api/proxy/onlineServices/shipmentTracking`;

  // Go: timestr.Normalize(text, []string{"02.01.2006 15:04", "02 Jan 2006 15:04"})
  const TIME_LAYOUTS = ['02.01.2006 15:04', '02 Jan 2006 15:04'];

  // Go: turkishStatusLabels（行首状态码 -> 中文）。
  const ACTION_LABELS = {
    BKD: '已订舱',
    RCS: '已收货',
    DEP: '已起飞',
    ARR: '已落地',
    RCF: '已到港',
    NFD: '已通知提货',
    DLV: '已交付',
  };

  // 页面没给状态码时，扫这几行文字就说明被 PX / WAF 挡了。
  const BLOCKED_RE = /access to this page has been denied|press\s*&\s*hold|px-block|human verification|verify (?:that )?you are (?:a )?human/i;
  const NOT_FOUND_RE = /not found|no record|no shipment|keine|bulunamad/i;

  // 接口响应的候选字段名（docs 只确认了 shipmentTrackings / trackingHistoryDetails
  // 两层，叶子字段名未确认；联调后再收敛成固定字段）。
  const HISTORY_KEYS = {
    action: ['statusCode', 'movementStatus', 'status', 'eventCode', 'activityCode', 'action'],
    description: ['statusDescription', 'description', 'eventDescription', 'statusText'],
    station: ['stationCode', 'station', 'locationCode', 'statusStation', 'location'],
    flight: ['flightNumber', 'flightNo', 'flight', 'flightCode'],
    actual: ['actualTime', 'actualDateTime', 'eventDateTime', 'eventTime', 'actualDate'],
    eta: ['eta', 'etaDateTime', 'estimatedArrivalTime', 'estimatedTime'],
    etd: ['etd', 'etdDateTime', 'estimatedDepartureTime', 'scheduledDepartureTime'],
    pieces: ['pieces', 'totalPieces', 'actualPieces', 'pieceCount', 'totalPieceCount'],
  };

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

  function cell(row, index) {
    const cells = asList(row);
    if (index < 0 || index >= cells.length) return '';
    return str(cells[index]);
  }

  /** Go: turkishNormalizeTime —— 站方的两种日期写法统一成 YYYY-MM-DD HH:MM。 */
  function normalizeTurkishTime(value, now) {
    const text = str(value);
    if (!text) return '';
    return str(AT.time.normalizeTimeText(text, TIME_LAYOUTS, now));
  }

  /** Go: turkishStatusFromDescription —— 英文描述转中文（顺序不能变）。 */
  function statusFromDescription(description) {
    const text = str(description).toLowerCase();
    if (text.includes('delivered')) return '已交付';
    if (text.includes('notified for delivery')) return '已通知提货';
    if (text.includes('arrived')) return '已落地';
    if (text.includes('received from flight')) return '已到港';
    if (text.includes('departed')) return '已起飞';
    if (text.includes('accepted')) return '已收货';
    if (text.includes('booked')) return '已订舱';
    return str(description);
  }

  function pickField(entry, keys) {
    for (const key of keys) {
      const value = entry[key];
      if (value === null || value === undefined) continue;
      if (typeof value === 'string' && value.trim() === '') continue;
      return value;
    }
    return '';
  }

  /**
   * 接口 trackingHistoryDetails 的一条 -> 页面同款 9 列（列序与 DOM 表一致）。
   * 字段名是候选映射（见 HISTORY_KEYS 注释）：认不出关键列时返回 null，
   * 交给调用方退回 DOM。
   */
  function historyRow(entry) {
    const item = asMap(entry);
    const action = str(pickField(item, HISTORY_KEYS.action)).toUpperCase();
    const description = str(pickField(item, HISTORY_KEYS.description));
    if (!action && !description) return null;
    return [
      action,
      description,
      str(pickField(item, HISTORY_KEYS.station)).toUpperCase(),
      str(pickField(item, HISTORY_KEYS.flight)).toUpperCase(),
      '', // Planned pieces/weight：口径里用不到
      '', // Actual pieces/weight：接口没给件数时留空
      str(pickField(item, HISTORY_KEYS.actual)),
      str(pickField(item, HISTORY_KEYS.eta)),
      str(pickField(item, HISTORY_KEYS.etd)),
    ];
  }

  /** 接口 JSON -> { rows, summary }（summary 只用到件数，与 Go 一致）。 */
  function fromShipmentTrackings(payload) {
    const rows = [];
    const trackings = asList(payload.shipmentTrackings);
    for (const tracking of trackings) {
      for (const entry of asList(asMap(tracking).trackingHistoryDetails)) {
        const row = historyRow(entry);
        if (row) rows.push(row);
      }
      for (const entry of asList(asMap(tracking).trackingDiagramDetails)) {
        const row = historyRow(entry);
        if (row) rows.push(row);
      }
    }
    const first = asMap(trackings[0]);
    return {
      rows,
      summary: { pieces: str(pickField(first, HISTORY_KEYS.pieces)) },
    };
  }

  /** 兼容两种输入：DOM 抽取结果 {summary, rows} 或接口 JSON。 */
  function readPayload(payload) {
    const source = asMap(payload);
    if (Array.isArray(source.rows)) {
      return { rows: source.rows, summary: asMap(source.summary) };
    }
    if (asList(source.shipmentTrackings).length) {
      return fromShipmentTrackings(source);
    }
    return { rows: [], summary: {} };
  }

  /**
   * 页面 9 列状态历史表 -> 系统记录（单测直接调 parse）。
   * 纯函数：不碰 DOM、不发请求。
   */
  function buildRecords(payload, now = new Date()) {
    const { rows, summary } = readPayload(payload);
    if (!rows.length) return [];

    const flights = [];
    const seenFlight = new Set();
    let piecesText = '';

    let origin = '';
    let destination = '';
    let firstDeparture = '';
    let lastArrival = '';
    let lastArrivalKind = '';
    let status = '';
    // 在途票没有 ARR/RCF 行时，用最深一段航班自带的 ETA 兜底
    // （订舱/起飞行同样带该段到达时刻）。
    let etaArrival = '';
    let etaStation = '';
    // 里程碑只用于口径判断（插件契约里不对外输出，见 README §3）。
    let eventCount = 0;
    let firstEventStation = '';
    let lastEventStation = '';
    let lastEventLabel = '';

    for (const row of rows) {
      const action = cell(row, 0).toUpperCase();
      const description = cell(row, 1);
      const station = cell(row, 2).toUpperCase();
      const flight = cell(row, 3).toUpperCase();
      const actualTime = normalizeTurkishTime(cell(row, 6), now);
      const eta = normalizeTurkishTime(cell(row, 7), now);
      const etd = normalizeTurkishTime(cell(row, 8), now);

      if (flight && eta) {
        etaArrival = eta;
        etaStation = station;
      }
      if (!piecesText) {
        // 「Actual pieces / weight」形如 6 / 171 kg（未收货时是 - / - kg）
        const actual = cell(row, 5);
        if (actual) {
          const head = actual.split('/')[0];
          const value = Number.parseInt(head.trim(), 10);
          if (Number.isFinite(value) && value > 0) piecesText = String(value);
        }
      }
      if (flight && !seenFlight.has(flight)) {
        seenFlight.add(flight);
        flights.push(flight);
      }

      const label = firstNonEmpty(ACTION_LABELS[action], statusFromDescription(description), action);

      const eventTime = actualTime || firstNonEmpty(eta, etd);
      if (eventTime) {
        eventCount += 1;
        // 第一条事件的站就是 Go 的 milestones[0].Station（可能为空）。
        if (eventCount === 1) firstEventStation = station;
        lastEventStation = station;
        lastEventLabel = label;
      }

      switch (action) {
        case 'RCS':
          if (!origin) origin = station;
          break;
        case 'DEP':
          if (!firstDeparture) {
            // 起飞口径：实际时间优先，没有就用该行的 ETD。
            // Go 版另带 departure_kind，插件记录口径里没有这个字段（make() 会忽略）。
            firstDeparture = firstNonEmpty(actualTime, etd);
          }
          break;
        case 'ARR':
        case 'RCF': {
          if (station) destination = station;
          const arrival = firstNonEmpty(actualTime, eta);
          if (arrival) {
            lastArrival = arrival;
            lastArrivalKind = '实际';
            if (!actualTime && eta) lastArrivalKind = '预计';
          }
          break;
        }
        case 'DLV':
          if (station) destination = station;
          break;
        default:
          break;
      }
      if (label) status = label;
    }

    if (!eventCount && !flights.length) return [];
    // 还没有任何到达记录（在途/已订舱）：用最深一段的 ETA 作为预计落地时间。
    if (!lastArrival && etaArrival) {
      lastArrival = etaArrival;
      lastArrivalKind = '预计';
      if (!destination) destination = etaStation;
    }
    if (!origin && eventCount) origin = firstEventStation;
    if (!destination && eventCount) destination = lastEventStation;
    if (!status && eventCount) status = lastEventLabel;

    // 件数：先看明细表的实际件数，再看概览里的「N piece(s)」。
    const summaryPieces = str(summary.pieces).toLowerCase().replace(/piece\(s\)$/, '');
    const piecesSource = firstNonEmpty(piecesText, summaryPieces);
    let pieces = null;
    const parsedPieces = Number.parseInt(piecesSource, 10);
    if (Number.isFinite(parsedPieces) && parsedPieces > 0) pieces = parsedPieces;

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

  // =========================================================================
  // 页面操作（run 里用）
  // =========================================================================

  function assertTrackingPage() {
    const href = String((typeof location !== 'undefined' && location.href) || '');
    if (!/turkishcargo\.com/i.test(href)) {
      throw new AT.ATError('当前标签页不是土耳其航空追踪页，需要重新打开页面后再查', { code: 'session' });
    }
  }

  function pageText(scope) {
    try {
      const element = scope || (typeof document !== 'undefined' ? document.body : null);
      return String((element && element.innerText) || '');
    } catch {
      return '';
    }
  }

  /** 剩余时间预算（毫秒）：给收尾留 15 秒，最多等 90 秒。 */
  function waitBudget(ctx) {
    const spent = Date.now() - (ctx.startedAt || Date.now());
    const total = ctx.timeout || 150000;
    return Math.min(90000, Math.max(12000, total - spent - 15000));
  }

  /** 调一次页面自己的接口；403 不在这里抛，交给调用方判断是不是 PX 拦截。 */
  async function requestTracking(ctx) {
    // 站方自己发的是数字类型的 shipmentPrefix（235），这里保持一致
    const prefixValue = /^\d+$/.test(ctx.prefix) ? Number(ctx.prefix) : ctx.prefix;
    return ctx.http.request(API, {
      method: 'POST',
      json: {
        trackingFilters: [{
          shipmentPrefix: prefixValue,
          masterDocumentNumber: ctx.serial,
        }],
      },
      headers: {
        Accept: 'application/json, text/plain, */*',
        'Accept-Language': 'en',
      },
      timeout: 20000,
    });
  }

  /** 被 PerimeterX 拦截：403，或返回了 PX 的 blockScript / 验证脚本。 */
  function pxBlocked(response) {
    if (!response) return false;
    if (response.status === 403) return true;
    return /blockScript|px-captcha|captcha\.px-cloud\.net/i.test(str(response.text));
  }

  /** 页面上是否正显示 PX 的「按住验证」浮层。 */
  function captchaVisible() {
    try {
      const nodes = document.querySelectorAll(
        '#px-captcha-modal, [id*="px-captcha"], iframe#px-captcha-modal, '
        + 'iframe[src*="captcha.px-cloud.net"], iframe[src*="/captcha/"]',
      );
      for (const node of nodes) {
        const style = window.getComputedStyle(node);
        if (style.display === 'none' || style.visibility === 'hidden') continue;
        // 需要真的占据画面：PX 验证结束后常会留下一个隐藏的同名节点
        if (node.getClientRects().length > 0) return true;
      }
      const text = (document.body?.innerText || '').slice(0, 3000);
      return /press\s*[&and]+\s*hold|verify (?:that )?you are (?:a )?human|are you a robot/i.test(text);
    } catch {
      return false;
    }
  }

  /** PX 验证通过后一般会下发 _px3 Cookie；有它就不用再等浮层消失。 */
  function pxCookiePresent() {
    try {
      return /(^|;\s*)_px3=/.test(document.cookie);
    } catch {
      return false;
    }
  }

  async function waitForCaptchaGone(ctx, timeoutMs) {
    const started = Date.now();
    while (Date.now() - started < timeoutMs) {
      if (pxCookiePresent() || !captchaVisible()) return true;
      await AT.sleep(1000);
    }
    return pxCookiePresent() || !captchaVisible();
  }

  async function waitForCaptchaAppear(ctx, timeoutMs) {
    const started = Date.now();
    while (Date.now() - started < timeoutMs) {
      if (captchaVisible()) return true;
      await AT.sleep(500);
    }
    return captchaVisible();
  }

  function parseJsonText(text) {
    try {
      return JSON.parse(str(text));
    } catch {
      return null;
    }
  }

  /** 点掉 Cookie 横幅 + 轻微滚动（PX 评分对真实交互敏感，只能尽力而为）。 */
  async function humanize(ctx) {
    try {
      const patterns = [/^accept all$/i, /^accept$/i, /^kabul et$/i, /^kabul$/i, /^alle akzeptieren$/i];
      const button = ctx.dom.qa('button,a').find((element) => {
        if (!ctx.dom.visible(element)) return false;
        const text = ctx.dom.text(element);
        return text && patterns.some((pattern) => pattern.test(text));
      });
      if (button) ctx.dom.click(button);
    } catch {
      /* 没有横幅或点击失败都不影响查询 */
    }
    try {
      window.scrollBy(0, 320);
      await AT.sleep(300);
      window.scrollBy(0, -180);
    } catch {
      /* ignore */
    }
  }

  const NUMBER_HINT = /awb|air\s*waybill|waybill|document|shipment|takip|kargo/i;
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

  /** 填单并提交（Best-effort：站方表单选择器未在浏览器里联调确认）。 */
  async function submitForm(ctx) {
    const numberInput = findInput(ctx, NUMBER_HINT);
    if (!numberInput) return false;

    const prefixInput = findInput(ctx, PREFIX_HINT);
    if (prefixInput && prefixInput !== numberInput) {
      try {
        ctx.dom.fill(prefixInput, ctx.prefix);
      } catch {
        /* 有的站点是下拉框，保持默认 235 即可 */
      }
    }
    ctx.dom.fill(numberInput, ctx.serial);

    const scope = numberInput.closest?.('form') || document;
    const candidates = ctx.dom.qa('button,[type=submit],[role=button],a', scope)
      .filter((element) => element !== numberInput && ctx.dom.visible(element));
    const button = candidates.find((element) => /^(track|search|query|sorgula|takip et|ara)$/i.test(ctx.dom.text(element)))
      || candidates.find((element) => /track|search|query|sorgula/i.test(ctx.dom.text(element)));
    if (button) {
      ctx.dom.click(button);
    } else {
      ctx.dom.press('Enter', numberInput);
    }
    return true;
  }

  /** 读结果卡片（规则与 Go 的 turkishExtractJS 一一对应）。 */
  function extractDom(ctx) {
    const rows = [];
    const table = ctx.dom.q('.CargoStatusHistoryCard table');
    if (table) {
      for (const tr of ctx.dom.qa('tbody tr', table)) {
        const cells = ctx.dom.qa('td', tr).map((td) => ctx.dom.text(td));
        if (cells.length) rows.push(cells);
      }
    }

    const card = ctx.dom.q('.CargoStatusHistoryCard');
    const scope = (card && card.parentElement) || (typeof document !== 'undefined' ? document.body : null);
    const lines = pageText(scope).split('\n').map((line) => line.trim()).filter(Boolean);
    const pick = (pattern) => lines.find((line) => pattern.test(line)) || '';
    const summary = {
      status: pick(/^(Delivered|In Transit|Arrived|Departed|Accepted|Booked|Notified)/i),
      statusTime: pick(/^\d{1,2}\s+[A-Z][a-z]{2}\s+\d{4}\s+\d{1,2}:\d{2}$/),
      from: '',
      to: '',
      pieces: pick(/^\d+\s*piece\(s\)$/i),
      weight: pick(/^[\d.]+\s*kg$/i),
      volume: pick(/^[\d.]+\s*m3$/i),
    };
    const fromIndex = lines.findIndex((line) => /^From$/i.test(line));
    const toIndex = lines.findIndex((line) => /^To$/i.test(line));
    if (fromIndex >= 0) summary.from = lines[fromIndex + 1] || '';
    if (toIndex >= 0) summary.to = lines[toIndex + 1] || '';

    const bodyText = pageText();
    return { summary, rows, notFound: NOT_FOUND_RE.test(bodyText) };
  }

  globalThis.__AT_REGISTER({
    code: '235',
    name: '土耳其航空货运 Turkish Cargo',
    page: PAGE,
    timeout: 150000,
    parse: buildRecords,
    async run(ctx) {
      assertTrackingPage();
      const awbNumber = `${ctx.prefix}-${ctx.serial}`;
      ctx.report(`土耳其航空：查询 ${awbNumber}（适配器 v3）`);

      // 1) 直接调页面自己的接口：浏览器里已有有效 _px3 Cookie 时最快
      let apiError = null;
      let blocked = false;
      try {
        const response = await requestTracking(ctx);
        const text = str(response.text);
        if (pxBlocked(response)) {
          blocked = true;
          apiError = new AT.ATError('接口被 PerimeterX 拦截（403 / blockScript）', { code: 'session' });
        } else if (response.status >= 400) {
          apiError = new AT.ATError(`接口返回 HTTP ${response.status}`, {
            code: 'http',
            rawExcerpt: ctx.http.excerpt(text),
          });
        } else {
          const data = parseJsonText(text);
          if (!data) {
            // PX 有时返回 200 但内容是验证页 / 空壳
            blocked = /px|captcha|blockScript|access to this page has been denied/i.test(text);
            apiError = new AT.ATError(`接口返回了非 JSON 内容：${AT.excerpt(text, 120)}`, {
              code: 'bad-json',
            });
          } else {
            const records = buildRecords(data);
            if (records.length) {
              ctx.report('已从土耳其航空接口取到轨迹');
              return { records, url: ctx.page.url };
            }
            apiError = new AT.ATError('接口返回里没有可识别的状态历史', { code: 'empty' });
          }
        }
      } catch (error) {
        apiError = error;
        ctx.report(`接口调用异常：${error?.message || error}`, 'warn');
        // PX 有时不是返回 403，而是让 fetch 直接失败；结合页面上的拦截特征判断
        const text = pageText().slice(0, 4000);
        if (captchaVisible() || BLOCKED_RE.test(text) || /blockScript|px-captcha/i.test(String(error?.message || ''))) {
          blocked = true;
        }
      }
      ctx.report(`接口暂不可用（${apiError.message}）`, 'warn');

      // 2) 被 PX 拦：先让页面自己发起查询（站方 XHR 会触发验证浮层），
      //    提示用户按住验证，过完再重试接口（结构化数据最准）。
      if (blocked) {
        // 快速模式：有人机验证就直接交出，让引擎先走 AWBHub 兜底；
        // 兜底也没结果时引擎会再回来，这次才把人机验证留给用户。
        if (ctx.quick) {
          throw new AT.ATError('土耳其航空需要人机验证（先用 AWBHub 兜底）', { code: 'session' });
        }
        ctx.report('正在用页面自身的查询触发人机验证', 'warn');
        await humanize(ctx);
        try {
          await submitForm(ctx);
        } catch {
          /* 填单失败不影响后面的等待与兜底 */
        }
        if (await waitForCaptchaAppear(ctx, 10000)) {
          ctx.human.needed('土耳其航空要求人机验证：请按住页面里的按钮直到出现对勾（每个浏览器只需过一次），完成后插件自动继续');
          const passed = await waitForCaptchaGone(ctx, Math.min(150000, waitBudget(ctx)));
          ctx.report(passed ? '人机验证已完成，重新提交查询' : '等待人机验证超时，继续尝试', passed ? 'info' : 'warn');
          if (passed) {
            // 验证通过后 PX 会放行站点自己的请求；再点一次搜索保证真的取数
            await AT.sleep(800);
            try {
              await submitForm(ctx);
            } catch {
              /* 站点可能已自动查询 */
            }
          }
        } else {
          ctx.report('没有检测到验证浮层，继续尝试接口', 'warn');
        }

        const retryDeadline = Date.now() + Math.min(60000, waitBudget(ctx));
        while (Date.now() < retryDeadline) {
          await AT.sleep(2000);
          try {
            const response = await requestTracking(ctx);
            if (pxBlocked(response)) {
              if (captchaVisible()) {
                ctx.human.needed('土耳其航空又弹出了人机验证，请在页面里再按住一次');
                await waitForCaptchaGone(ctx, Math.min(90000, waitBudget(ctx)));
              }
              continue;
            }
            if (response.status >= 400) continue;
            const records = buildRecords(parseJsonText(response.text) || {});
            if (records.length) {
              ctx.report('人机验证通过，已从接口取到轨迹');
              return { records, url: ctx.page.url };
            }
          } catch {
            /* 接口还没放行，继续重试 */
          }
        }
      }

      // 3) DOM 兜底：页面按 URL 参数已经查过一次，先等卡片；没有就点搜索
      ctx.report('改为读取页面结果', 'warn');
      await humanize(ctx);
      const budget = waitBudget(ctx);
      if (!ctx.dom.q('.CargoStatusHistoryCard table')) {
        const hasForm = await submitForm(ctx);
        if (!hasForm) ctx.report('页面上没找到运单输入框，直接等结果卡片', 'warn');
      }
      try {
        await ctx.dom.waitFor('.CargoStatusHistoryCard table', { timeout: budget });
      } catch {
        const text = pageText();
        if (BLOCKED_RE.test(text.slice(0, 4000))) {
          throw new AT.ATError(
            '土耳其航空拦截了本次查询（PerimeterX 人机校验 403）。稍后重试，'
            + '或先在本机浏览器打开追踪页人工确认一次再查',
            { code: 'session' },
          );
        }
        if (NOT_FOUND_RE.test(text)) {
          throw new AT.ATError(
            `土耳其航空未查询到运单 ${awbNumber} 的轨迹（可能尚未收运或单号有误）`,
            { code: 'not-found' },
          );
        }
        throw new AT.ATError(
          `土耳其航空页面没有返回 ${awbNumber} 的轨迹（等结果卡片超时）。请确认单号是否正确，或稍后重试`,
          { code: 'timeout', rawExcerpt: AT.excerpt(text, 300) },
        );
      }

      const payload = extractDom(ctx);
      const records = buildRecords(payload);
      if (!records.length) {
        if (payload.notFound) {
          throw new AT.ATError(
            `土耳其航空未查询到运单 ${awbNumber} 的轨迹（可能尚未收运或单号有误）`,
            { code: 'not-found' },
          );
        }
        throw new AT.ATError('土耳其航空返回了结果卡片，但没解析出状态历史行', {
          code: 'empty',
          rawExcerpt: AT.excerpt(pageText(), 300),
        });
      }
      ctx.report(`已解析 ${records.length} 条轨迹`);
      return { records, url: ctx.page.url };
    },
  });
})();