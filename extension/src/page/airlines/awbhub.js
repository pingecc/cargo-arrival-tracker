// AWBHub（https://awbhub.com/zh-cn/track/{awb}）通用追踪适配器。
//
// 第三方聚合站，服务端渲染，不需要登录：一个页面同时有航段、航班、起降时间、
// 货量和状态。适合那些官网有验证码/滑块的航司（比如 235 土耳其）。
//
// 插件查询会先试这个站点；没有结果时再回落到航司自己的适配器。

(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const PAGE = 'https://awbhub.com/zh-cn/track/{awb}';

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();

  const STATUS_LABELS = [
    [/delivered|已到目的站/i, '已交付'],
    [/received at/i, '已到达'],
    [/departed/i, '运输中'],
    [/arrived/i, '已到达'],
    [/booked|planned/i, '计划'],
    [/cancelled|canceled/i, '已取消'],
  ];

  function statusLabel(raw) {
    const text = str(raw);
    if (!text) return '';
    for (const [pattern, label] of STATUS_LABELS) {
      if (pattern.test(text)) return label;
    }
    return text;
  }

  function pickTime(text, markers) {
    for (const marker of markers) {
      const pattern = new RegExp(
        `${marker}\\s*(?:(\\d{4})-(\\d{2})-(\\d{2})|(\\d{1,2})月(\\d{1,2})日)(?:\\s*[·\\u00b7]\\s*(\\d{2}:\\d{2}))?`,
      );
      const match = pattern.exec(text);
      if (!match) continue;
      let date;
      if (match[1]) {
        date = `${match[1]}-${match[2]}-${match[3]}`;
      } else {
        const month = Number(match[4]);
        const day = Number(match[5]);
        const now = new Date();
        let year = now.getFullYear();
        const candidate = new Date(year, month - 1, day);
        if (candidate.getTime() - now.getTime() > 180 * 24 * 3600 * 1000) year -= 1;
        date = `${year}-${String(month).padStart(2, '0')}-${String(day).padStart(2, '0')}`;
      }
      return match[6] ? `${date} ${match[6]}` : date;
    }
    return '';
  }

  function routeCodes(text) {
    return (str(text).match(/\b[A-Z]{3}\b/g) || []);
  }

  /** 从页面文本里取整票摘要（货量、总状态）。 */
  function readSummary() {
    const body = (document.body?.innerText || '').replace(/\s+/g, ' ');
    const pieces = /(\d+)\s*件\s*\/\s*([\d.]+)\s*kg/i.exec(body);
    let status = '';
    // 状态徽标通常紧跟在「已交付 / 运输中」这类词上，取页面里第一个命中的
    for (const [pattern, label] of STATUS_LABELS) {
      if (pattern.test(body.slice(0, 2500)) && !status) status = label;
    }
    return {
      pieces: pieces ? Number(pieces[1]) : null,
      weight: pieces ? Number(pieces[2]) : null,
      status,
    };
  }

  /** 读「航班运输」表：一行一个航段。 */
  function readFlights() {
    const tables = Array.from(document.querySelectorAll('table'));
    const table = tables.find((element) => {
      const head = (element.querySelector('thead')?.innerText || element.innerText || '');
      return /航班/.test(head) && /起飞时间/.test(head);
    });
    if (!table) return [];

    const flights = [];
    for (const row of table.querySelectorAll('tr')) {
      const cells = Array.from(row.querySelectorAll('td')).map((cell) =>
        (cell.innerText || '').replace(/\s+/g, ' ').trim());
      if (cells.length < 5) continue;
      const first = cells[0] || '';
      const flightMatch = /^([A-Z0-9]{2,3}\s?\d{1,4})\b/.exec(first);
      if (!flightMatch) continue;

      const route = routeCodes(cells[1]);
      const departure = pickTime(cells[2] || '', ['ATD', 'ETD', 'STD']);
      const departureKind = /ATD/.test(cells[2] || '') ? '实际' : (/ETD/.test(cells[2] || '') ? '预计' : '计划');
      const arrival = pickTime(cells[3] || '', ['ATA', 'ETA', 'STA']);
      const arrivalKind = /ATA/.test(cells[3] || '') ? '实际' : (/ETA/.test(cells[3] || '') ? '预计' : '计划');
      const statusText = cells[cells.length - 1] || '';
      const rowText = cells.join(' ');
      const pieceMatch = /(\d+)\s*件\s*\/\s*[\d.]+\s*kg/.exec(rowText)
        || /(\d+)\s*件/.exec(rowText);
      const batchMatch = /批次\s*(\d+)\s*\/\s*(\d+)/.exec(rowText);

      flights.push({
        flightNo: flightMatch[1].replace(/\s+/g, ''),
        origin: route[0] || '',
        destination: route[route.length - 1] || '',
        departure,
        departureKind,
        arrival,
        arrivalKind,
        status: statusLabel(statusText),
        pieces: pieceMatch ? Number(pieceMatch[1]) : null,
        batchLabel: batchMatch ? `${batchMatch[1]}/${batchMatch[2]}` : '',
      });
    }
    return flights;
  }

  function pageText() {
    return (document.body?.innerText || '').replace(/\s+/g, ' ');
  }

  function pageReady() {
    const text = pageText();
    if (!text) return false;
    if (/未找到|没有找到|无此运单|not found/i.test(text)) return true;
    const table = Array.from(document.querySelectorAll('table')).some((element) =>
      /航班/.test(element.innerText || ''));
    return table && /航空主运单|MAWB/.test(text);
  }

  function pageNotFound() {
    return /未找到|没有找到|无此运单|not found/i.test(pageText().slice(0, 4000));
  }

  /** 轮询等待条件成立（运行时没有 predicate 版 waitFor）。 */
  async function waitUntil(predicate, timeoutMs = 25000) {
    const started = Date.now();
    while (Date.now() - started < timeoutMs) {
      if (predicate()) return true;
      await AT.sleep(500);
    }
    return predicate();
  }

  /** 纯解析：{summary, flights} -> 记录数组（单票一批，落地取末段）。 */
  function parse(data, now = new Date()) {
    const summary = data?.summary ?? {};
    const flights = Array.isArray(data?.flights) ? data.flights.filter((item) => item && item.flightNo) : [];
    if (!flights.length) return [];

    const first = flights[0];
    // 分批票：AWBHub 用「批次 k/n」标注后段货量，一批一条记录
    const batches = flights.filter((item) => item.batchLabel);
    if (batches.length) {
      return batches.map((batch) => AT.records.make({
        flight_no: batch.flightNo && batch.flightNo !== first.flightNo
          ? `${first.flightNo}/${batch.flightNo}`
          : first.flightNo,
        origin: first.origin,
        destination: batch.destination,
        pieces: batch.pieces ?? undefined,
        departure_time: first.departure,
        arrival_time: batch.arrival,
        arrival_kind: batch.arrival ? batch.arrivalKind : '',
        status: summary.status || batch.status || first.status,
        batch_label: batch.batchLabel,
      }, now));
    }

    const last = flights[flights.length - 1];
    return [AT.records.make({
      flight_no: flights.map((item) => item.flightNo).join('/'),
      origin: first.origin,
      destination: last.destination,
      pieces: typeof summary.pieces === 'number' ? summary.pieces : last.pieces,
      departure_time: first.departure,
      arrival_time: last.arrival,
      arrival_kind: last.arrival ? last.arrivalKind : '',
      status: summary.status || last.status,
      batch_label: '',
    }, now)];
  }

  globalThis.__AT_REGISTER({
    code: 'AWBHUB',
    name: 'AWBHub（聚合追踪）',
    page: PAGE,
    timeout: 60000,
    parse,
    async run(ctx) {
      ctx.report(`AWBHub：查询 ${ctx.awb}`);
      await waitUntil(() => pageReady(), 25000);

      if (pageNotFound()) {
        throw new AT.ATError(`AWBHub 没有 ${ctx.awb} 的追踪数据`, { code: 'not-found' });
      }

      const flights = readFlights();
      if (!flights.length) {
        throw new AT.ATError('AWBHub 页面没有解析到航班段（可能仍在加载）', {
          code: 'empty',
          rawExcerpt: AT.excerpt(pageText(), 300),
        });
      }
      const summary = readSummary();
      const records = parse({ summary, flights });
      ctx.report(`AWBHub 解析到 ${flights.length} 个航段`);
      return { records, url: location.href };
    },
  });
})();