// 838 西捷货运 WestJet Cargo 追踪适配器。
//
// 站点是 SmartKargo 平台上的 ASP.NET WebForms 页面，数据服务端直接渲染，
// 一条 GET 就能拿到全部轨迹（Go 版 internal/adapters/westjet.go 就是这么查的）：
//
//   GET https://westjet.smartkargo.com/FrmAWBTracking.aspx?AWBPrefix=838&AWBNo=30387674
//
// 结果页顶部标签给出运单号 / 起运站 / 目的站 / 件数，表格 gvBkAcInfo 由两段组成：
//   1. 计划段（Status=Booked），Flight# 单元格里带起降时刻；
//   2. 实际段（Milestone=Arrived），按 ULD 分行。
// 落地口径：取目的站实际到达中最晚的 Flight DateTime (LT)，标「实际」；
// 还没有实际到达时用计划段最后一段的到达时刻，标「计划」。
//
// 为什么不模拟「填单点查询」：本站是纯服务端渲染，提交表单会整页跳转，会把当前
// 注入的脚本上下文销毁（README §6）。所以直接用带参数的 GET 拿 HTML，和 Go 版
// 完全一致。如果将来站点改成必须回传 __VIEWSTATE / __EVENTVALIDATION 才能出结果，
// 再补一条「先 GET 取隐藏域、再 POST 回传」的路径（目前未联调到需要这样做的证据）。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const PAGE = 'https://westjet.smartkargo.com/FrmAWBTracking.aspx';
  const GRID_ID_SUFFIX = 'gvBkAcInfo';

  // "WS620 YYC 11/13/2026 00:05-YYZ 11/13/2026 05:00"
  const SEGMENT_PATTERN =
    /([A-Z0-9]{2}\d{1,4})\s+([A-Z]{3})\s+(\d{2}\/\d{2}\/\d{4}\s+\d{2}:\d{2})\s*-\s*([A-Z]{3})\s+(\d{2}\/\d{2}\/\d{4}\s+\d{2}:\d{2})/;
  const FLIGHT_PATTERN = /([A-Z0-9]{2}\d{1,4})/;
  const PIECES_PATTERN = /(\d+)/;

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);

  function piecesOf(raw) {
    const match = PIECES_PATTERN.exec(str(raw));
    if (!match) return null;
    const value = Number(match[1]);
    return Number.isFinite(value) ? value : null;
  }

  /**
   * 页面提取出来的数据 -> 记录数组（单测直接调用）。
   *
   * @param {{text?: string, hasGrid?: boolean, labels?: object, rows?: string[][]}} payload
   *   `text` 整页文字（识别 "No Records Found"），`hasGrid` 是否有 gvBkAcInfo 表格，
   *   `labels` 顶部标签（lblOrigin / lblDestination / lblPcs…），
   *   `rows` 表格里每一行的单元格文本（含表头行）。纯函数，不碰 DOM。
   */
  function parse(payload, now = new Date()) {
    const input = asMap(payload);
    const text = str(input.text);
    const noRecords = text.includes('No Records Found');
    const labels = asMap(input.labels);
    const rows = asList(input.rows);
    const hasGrid = Boolean(input.hasGrid);

    const origin = str(labels.lblOrigin).toUpperCase();
    const destination = str(labels.lblDestination).toUpperCase();
    const pieces = piecesOf(labels.lblPcs);

    if (!hasGrid) {
      if (noRecords) {
        throw new AT.ATError('WestJet 未查询到该运单（No Records Found）', { code: 'not-found' });
      }
      return [];
    }

    // 页面里「计划段」和「实际段」可能是两张表，也可能在同一张表里分段，
    // 这里按行顺序扫，遇到表头就切换模式（与 Go 版一致）。
    const booked = [];
    const arrivals = [];
    let mode = '';

    for (const rawRow of rows) {
      const cells = asList(rawRow).map((cell) => str(cell));
      if (!cells.length) continue;
      if (!cells.some((cell) => cell !== '')) continue;

      const head = cells[0].toLowerCase();
      if (cells.some((cell) => cell.toLowerCase() === 'milestone')) {
        mode = 'milestone';
        continue;
      }
      if (head === 'status' && cells.some((cell) => cell.toLowerCase().includes('flight'))) {
        mode = 'booked';
        continue;
      }

      if (mode === 'booked' && head === 'booked' && cells.length >= 6) {
        const flightCell = cells[5];
        const segment = SEGMENT_PATTERN.exec(flightCell);
        if (segment) {
          booked.push({
            flight: segment[1], from: segment[2], depart: segment[3],
            to: segment[4], arrive: segment[5],
          });
          continue;
        }
        const flight = FLIGHT_PATTERN.exec(flightCell);
        if (flight) {
          booked.push({ flight: flight[1], from: cells[1], depart: '', to: cells[2], arrive: '' });
        }
        continue;
      }

      if (mode === 'milestone' && cells.length >= 9 && head !== 'station') {
        if (!cells[1].toLowerCase().startsWith('arriv')) continue;
        arrivals.push({
          station: cells[0].toUpperCase(),
          flight: cells[4].toUpperCase(),
          flightDT: cells[5],
          eventDT: cells[6],
          origin: cells[7].toUpperCase(),
          destination: cells[8].toUpperCase(),
        });
      }
    }

    if (!booked.length && !arrivals.length) {
      if (noRecords) {
        throw new AT.ATError('WestJet 未查询到该运单（No Records Found）', { code: 'not-found' });
      }
      return [];
    }

    const flights = [];
    for (const segment of booked) {
      if (segment.flight && !flights.includes(segment.flight)) flights.push(segment.flight);
    }

    // 起飞取计划段第一段的起飞时刻，计划到达取最后一段的到达时刻。
    let departure = '';
    let plannedArrival = '';
    for (const segment of booked) {
      if (segment.depart && !departure) departure = segment.depart;
      if (segment.arrive) plannedArrival = segment.arrive;
    }

    // 目的站的实际到达（可能按 ULD 分多行，取最晚一条）。
    let actualArrival = '';
    for (const item of arrivals) {
      if (destination && item.destination !== destination) continue;
      const candidate = item.flightDT || item.eventDT;
      if (!candidate) continue;
      if (!actualArrival) {
        actualArrival = candidate;
        continue;
      }
      const current = AT.time.normalizeTime(actualArrival).date;
      const fresh = AT.time.normalizeTime(candidate).date;
      if (fresh && (!current || fresh > current)) actualArrival = candidate;
    }

    let arrival = '';
    let kind = '';
    if (actualArrival) {
      arrival = actualArrival;
      kind = '实际';
    } else if (plannedArrival) {
      arrival = plannedArrival;
      kind = '计划';
    }

    let status = '';
    if (actualArrival) status = '已落地';
    else if (arrivals.length) status = '运输中';
    else if (booked.length) status = '已预订';

    return [AT.records.make({
      flight_no: flights.join('/'),
      origin,
      destination,
      pieces,
      departure_time: departure,
      arrival_time: arrival,
      arrival_kind: arrival ? kind : '',
      status,
      batch_label: '',
    }, now)];
  }

  // ---------------------------------------------------------------------------
  // 页面流程
  // ---------------------------------------------------------------------------

  function textOf(element) {
    return str(element?.textContent).replace(/\s+/g, ' ').trim();
  }

  /** 按 id 后缀取顶部标签（Go 版 westjetLabel：找第一个 [id$=key]）。 */
  function labelText(document_, key) {
    const element = document_.querySelector(`[id$="${key}"]`);
    return element ? textOf(element) : '';
  }

  /** 结果页 HTML -> { text, hasGrid, labels, rows }，交给纯解析函数 parse()。 */
  function extractPage(html) {
    const document_ = new DOMParser().parseFromString(String(html ?? ''), 'text/html');
    const grid = document_.querySelector(`[id$="${GRID_ID_SUFFIX}"]`);
    const rows = [];
    if (grid) {
      for (const row of grid.querySelectorAll('tr')) {
        const cells = Array.from(row.querySelectorAll('th, td')).map((cell) => textOf(cell));
        if (cells.length) rows.push(cells);
      }
    }
    return {
      text: textOf(document_.body),
      hasGrid: Boolean(grid),
      labels: {
        lblAWBNo: labelText(document_, 'lblAWBNo'),
        lblOrigin: labelText(document_, 'lblOrigin'),
        lblDestination: labelText(document_, 'lblDestination'),
        lblPcs: labelText(document_, 'lblPcs'),
      },
      rows,
    };
  }

  globalThis.__AT_REGISTER({
    code: '838',
    name: '西捷货运 WestJet Cargo',
    page: PAGE,
    timeout: 60000,
    parse,
    async run(ctx) {
      const prefix = ctx.prefix || '838';
      const serial = ctx.serial;
      const number = `${prefix}-${serial}`;
      ctx.report(`提交 WestJet 查询：${number}`);

      const query = new URLSearchParams({
        AWBPrefix: prefix,
        AWBNo: serial,
        _: String(Date.now()),
      });
      const response = await ctx.http.request(`${PAGE}?${query.toString()}`, {
        headers: { Accept: 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8' },
        timeout: 30000,
        retries: 1,
      });
      if (response.status >= 400) {
        throw new AT.ATError(`WestJet 页面返回 HTTP ${response.status}，稍后重试即可`, {
          code: 'http',
          rawExcerpt: ctx.http.excerpt(response.text),
        });
      }

      const records = parse(extractPage(response.text));
      if (!records.length) {
        // 页面没有 gvBkAcInfo 也没有 "No Records Found"：多半是查询参数没送到
        // 或页面结构变了。按 'empty' 记失败，提示里写清楚便于人工复核。
        throw new AT.ATError(
          `WestJet 页面没有返回运单 ${number} 的轨迹表格（可能页面结构变化或查询未提交成功）`,
          { code: 'empty', rawExcerpt: ctx.http.excerpt(response.text) },
        );
      }
      ctx.report(`已解析 ${records.length} 条航班信息`);
      return { records, url: `${PAGE}?AWBPrefix=${prefix}&AWBNo=${serial}` };
    },
  });
})();