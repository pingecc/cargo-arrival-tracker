// 489 Cargojet 货运航空追踪适配器。
//
// 站点 https://km.cargojet.com/ords/f?p=102:857:0::NO:::&tz=8:00 是 Oracle APEX
// 19.2 页面（Page 857「Cargojet AWB Tracking」）。查询不是普通表单 POST，而是
// 由 APEX 把页面项打包进 p_json：
//
//   POST /ords/wwv_flow.accept
//   p_json={"salt":"...","pageItems":{"itemsToSubmit":[...],"protected":"...",...}}
//   p_flow_id=102&p_flow_step_id=857&p_instance=...&p_page_submission_id=...
//   p_request=P857_TRACK&p_reload_on_submit=A
//
// salt / protected / p_instance 每次打开页面都会变，所以流程与 Go 版
// internal/adapters/cargojet.go 一致：先 GET 追踪页拿隐藏输入框，再提交 p_json，
// 结果是一整页 HTML，按表头文本定位列后解析。
//
// 口径：结果表可能多段（中转），起飞取第一段、落地取最后一段并标注口径
// （实际 > 预计 > 计划，按表头文字区分）。Cargojet 不按批次拆行（Go 版也一样），
// 整票一行、batch_label 留空。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const PAGE = 'https://km.cargojet.com/ords/f?p=102:857:0::NO:::&tz=8:00';
  const ACCEPT = 'https://km.cargojet.com/ords/wwv_flow.accept';

  // 表头里出现这些词就当作站点列，避免把 "Departure" 误判成起飞机场。
  const STATION_WORDS = ['station', 'airport', 'port', 'terminal', '站', '机场'];

  // 站方状态文字 -> 中文（Go 版不做映射，这里按插件要求统一成中文；
  // 认不出的原文照抄，方便单证员核对）。
  const STATUS_LABELS = {
    arrived: '已落地',
    arrival: '已落地',
    departed: '运输中',
    departure: '运输中',
    'in transit': '运输中',
    'in-transit': '运输中',
    transit: '运输中',
    booked: '已订舱',
    booking: '已订舱',
    manifested: '已配载',
    received: '已收货',
    delivered: '已交付',
    delayed: '延误',
    cancelled: '已取消',
    canceled: '已取消',
  };

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);
  const containsAny = (text, words) => words.some((word) => text.includes(word));

  function contains(text, word) {
    return text.includes(word);
  }

  /**
   * 表头文字 -> 字段名（Go 版 matchCargoJetField）。
   * 先判断是不是站点列，再按 arriv / depart 分流，最后才看航班/状态/起降站。
   */
  function matchField(label) {
    const text = str(label).toLowerCase();
    if (!text) return '';

    const isStation = STATION_WORDS.some((word) => text.includes(word));

    if (contains(text, 'arriv') && !isStation) {
      // 同一张表可能同时有「预计到达」「实际到达」，先按口径区分；
      // 分不出来时退回通用 arrival_time（口径留空）。
      if (containsAny(text, ['actual', 'ata', '实际'])) return 'arrival_actual';
      if (containsAny(text, ['estimated', 'estimate', 'eta', '预计'])) return 'arrival_estimated';
      if (containsAny(text, ['scheduled', 'schedule', 'planned', 'plan', 'sta', '计划'])) {
        return 'arrival_scheduled';
      }
      return 'arrival_time';
    }
    if (contains(text, 'depart') && !isStation) return 'departure_time';
    if (contains(text, '到达') || contains(text, '落地')) {
      if (contains(text, '实际')) return 'arrival_actual';
      if (contains(text, '预计')) return 'arrival_estimated';
      if (contains(text, '计划')) return 'arrival_scheduled';
      return 'arrival_time';
    }
    if (contains(text, '起飞')) return 'departure_time';
    if (contains(text, 'flight') || contains(text, '航班')) return 'flight_no';

    switch (text) {
      case 'origin':
      case 'from':
      case 'pol':
      case 'origin station':
      case 'departure station':
        return 'origin';
      case 'destination':
      case 'to':
      case 'pod':
      case 'dest':
      case 'arrival station':
        return 'destination';
      default:
        break;
    }
    if (contains(text, 'status') || contains(text, '状态')) return 'status';
    return '';
  }

  /** 状态文字转中文；认不出的保留原文。 */
  function statusLabel(raw) {
    const text = str(raw);
    if (!text) return '';
    return STATUS_LABELS[text.toLowerCase()] || text;
  }

  function normalizeTable(table) {
    const map = asMap(table);
    return {
      header: asList(map.header).map((cell) => str(cell)),
      rows: asList(map.rows).map((row) => asList(row).map((cell) => str(cell))),
    };
  }

  /** 默认取「行数最多的那张有到达列（或有航班+起飞站）的表」（Go 版同名逻辑）。 */
  function pickTable(tables) {
    let best = null;
    for (const table of tables) {
      if (!table.header.length || !table.rows.length) continue;
      const columns = {};
      table.header.forEach((label, index) => {
        const field = matchField(label);
        if (!field) return;
        if (columns[field] === undefined) columns[field] = index;
      });
      const hasArrival = columns.arrival_time !== undefined
        || columns.arrival_actual !== undefined
        || columns.arrival_estimated !== undefined
        || columns.arrival_scheduled !== undefined;
      const hasFlight = columns.flight_no !== undefined;
      const hasOrigin = columns.origin !== undefined;
      if (!hasArrival && !(hasFlight && hasOrigin)) continue;
      if (!best || table.rows.length > best.rows.length) {
        best = { columns, rows: table.rows };
      }
    }
    return best;
  }

  function cell(row, columns, field) {
    const index = columns[field];
    if (index === undefined || index >= row.length) return '';
    return str(row[index]);
  }

  /**
   * 结果页提取出来的数据 -> 记录数组（单测直接调用）。
   *
   * @param {{text?: string, tables?: Array<{header: string[], rows: string[][]}>}|Array} payload
   *   `text` 是整页文字（用于识别「运单号无效」提示），`tables`/数组是提取出来的表格：
   *   第一个元素是表头，其余是数据行。纯函数，不碰 DOM。
   */
  function parse(payload, now = new Date()) {
    const tables = (Array.isArray(payload) ? payload : asList(asMap(payload).tables))
      .map(normalizeTable);
    const pageText = str(Array.isArray(payload) ? '' : asMap(payload).text).toLowerCase();

    if (pageText.includes('not valid') || pageText.includes('can not be empty')) {
      throw new AT.ATError('Cargojet 认为运单号无效（AWB number is not valid），请核对运单号后重试', {
        code: 'not-found',
      });
    }

    const best = pickTable(tables);
    if (!best) return [];

    const first = best.rows[0];
    const last = best.rows[best.rows.length - 1];

    // 落地时间按「实际 > 预计 > 计划 > 未标注」取最后一行，并带出口径。
    let arrivalRaw = '';
    let arrivalKind = '';
    for (const candidate of [
      { field: 'arrival_actual', kind: '实际' },
      { field: 'arrival_estimated', kind: '预计' },
      { field: 'arrival_scheduled', kind: '计划' },
      { field: 'arrival_time', kind: '' },
    ]) {
      if (best.columns[candidate.field] === undefined) continue;
      const value = cell(last, best.columns, candidate.field);
      if (value) {
        arrivalRaw = value;
        arrivalKind = candidate.kind;
        break;
      }
    }

    const departureRaw = cell(first, best.columns, 'departure_time');

    const flights = [];
    for (const row of best.rows) {
      const value = cell(row, best.columns, 'flight_no');
      if (value && !flights.includes(value)) flights.push(value);
    }

    return [AT.records.make({
      flight_no: flights.join('/'),
      origin: cell(first, best.columns, 'origin').toUpperCase(),
      destination: cell(last, best.columns, 'destination').toUpperCase(),
      pieces: null,
      departure_time: departureRaw,
      arrival_time: arrivalRaw,
      arrival_kind: arrivalRaw ? arrivalKind : '',
      status: statusLabel(cell(last, best.columns, 'status')),
      batch_label: '',
    }, now)];
  }

  // ---------------------------------------------------------------------------
  // 页面流程
  // ---------------------------------------------------------------------------

  function textOf(element) {
    return str(element?.textContent).replace(/\s+/g, ' ').trim();
  }

  /** 从 APEX 页面里取出全部隐藏输入框（同时按 name 和 #id 建索引，与 Go 版一致）。 */
  function readFormFields(html) {
    const document_ = new DOMParser().parseFromString(String(html ?? ''), 'text/html');
    const fields = {};
    for (const input of document_.querySelectorAll('input')) {
      const name = str(input.getAttribute('name'));
      const id = str(input.getAttribute('id'));
      const value = input.getAttribute('value') || '';
      if (name) fields[name] = value;
      if (id) fields[`#${id}`] = value;
    }
    return fields;
  }

  /** 结果页 -> { text, tables }，交给纯解析函数 parse()。 */
  function extractPage(html) {
    const document_ = new DOMParser().parseFromString(String(html ?? ''), 'text/html');
    const text = textOf(document_.body);
    const tables = [];
    for (const table of document_.querySelectorAll('table')) {
      const rows = Array.from(table.querySelectorAll('tr'));
      if (rows.length < 2) continue;
      const cellsOf = (row) => Array.from(row.querySelectorAll('th, td')).map((cell_) => textOf(cell_));
      tables.push({ header: cellsOf(rows[0]), rows: rows.slice(1).map(cellsOf) });
    }
    return { text, tables };
  }

  async function loadForm(ctx) {
    ctx.report('打开 Cargojet 追踪页获取 APEX 会话');
    const response = await ctx.http.request(PAGE, {
      headers: { Accept: 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8' },
      timeout: 25000,
      retries: 1,
    });
    if (response.status >= 400) {
      throw new AT.ATError(`Cargojet 追踪页返回 HTTP ${response.status}，稍后重试即可`, {
        code: 'http',
        rawExcerpt: ctx.http.excerpt(response.text),
      });
    }
    const fields = readFormFields(response.text);
    if (!fields['#pSalt'] || !fields['#pPageItemsProtected']) {
      // 页面结构变了或者拿到的是登录/错误页：交给后台 reload 后重跑一次。
      throw new AT.ATError('Cargojet 页面结构异常：缺少 APEX 会话字段（pSalt / pPageItemsProtected）', {
        code: 'session',
        rawExcerpt: ctx.http.excerpt(response.text),
      });
    }
    return fields;
  }

  async function submit(ctx, form, prefix, serial) {
    const pJson = {
      salt: form['#pSalt'],
      pageItems: {
        itemsToSubmit: [
          { n: 'P857_AWBPRE', v: prefix },
          { n: 'P857_AWBNUM', v: serial },
          { n: 'P857_WTUNIT', v: '' },
          { n: 'P857_VUNIT', v: '' },
        ],
        protected: form['#pPageItemsProtected'],
        rowVersion: '',
        formRegionChecksums: [],
      },
    };

    return ctx.http.request(ACCEPT, {
      method: 'POST',
      form: {
        p_json: JSON.stringify(pJson),
        p_flow_id: form.p_flow_id || '102',
        p_flow_step_id: form.p_flow_step_id || '857',
        p_instance: form.p_instance || '',
        p_page_submission_id: form.p_page_submission_id || '',
        p_request: 'P857_TRACK',
        p_reload_on_submit: 'A',
      },
      headers: {
        Accept: 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8',
      },
      timeout: 30000,
    });
  }

  globalThis.__AT_REGISTER({
    code: '489',
    name: 'Cargojet 货运航空',
    page: PAGE,
    timeout: 60000,
    parse,
    async run(ctx) {
      const prefix = ctx.prefix;
      const serial = ctx.serial;
      ctx.report(`提交 Cargojet 查询：${prefix}-${serial}`);

      for (let attempt = 0; attempt < 2; attempt += 1) {
        // APEX 的 salt 会过期：查不到结果时重新取一次表单再试（与 Go 版一致）。
        const form = await loadForm(ctx);
        const response = await submit(ctx, form, prefix, serial);
        if (response.status >= 400) {
          throw new AT.ATError(`Cargojet 查询返回 HTTP ${response.status}，稍后重试即可`, {
            code: 'http',
            rawExcerpt: ctx.http.excerpt(response.text),
          });
        }
        // 未联调处：极少数情况下 APEX 会回 JSON（session 过期 / 重定向），
        // 这种情况 extractPage 得到空表，会按「无数据」重试一次后报错。
        const records = parse(extractPage(response.text));
        if (records.length) {
          ctx.report(`已解析 ${records.length} 条航班信息`);
          return { records, url: PAGE };
        }
        if (attempt === 0) await AT.sleep(1000);
      }

      throw new AT.ATError(
        `Cargojet 未查询到运单 ${prefix}-${serial} 的追踪信息（可能运单号有误或该票暂无轨迹）`,
        { code: 'not-found' },
      );
    },
  });
})();