// 埃塞俄比亚航空货运（071）追踪页适配器。
//
// 站点：https://cargo.ethiopianairlines.com/my-cargo/track-your-shipment?awbnumber=071-63166121
// 服务端渲染：页面源码里就有摘要、航班段和运输历史，打开带参数的地址即可，无需点表单。
//
// 页面结构：
//   摘要：<p>Origin</p><p class="strong">ICN</p> … Destination / Pieces / Weight
//   航班段：.flight-card 内 .route-text（"ICN → HKG"）、.flight-meta（"ET3673 • 2026-11-26"）、.status-badge
//   历史：.status-container 内 .status-font（事件名）、"from ADD to YYZ"、<strong>01-Dec-26 09:51:00</strong>

(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const PAGE = 'https://cargo.ethiopianairlines.com/my-cargo/track-your-shipment?awbnumber={awb}';
  const AIRPORT_RE = /\b[A-Z]{3}\b/g;
  const LEG_RE = /([A-Z0-9]{2,3}\s?\d{1,4})\s*[•·]\s*(\d{4}-\d{2}-\d{2})/;
  const ROUTE_RE = /from\s+([A-Z]{3})\s+to\s+([A-Z]{3})/i;
  const PIECES_RE = /(\d+)\s*Pcs/i;
  const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

  function text(node) {
    return (node?.textContent || '').replace(/\s+/g, ' ').trim();
  }

  function pageText() {
    return (document.body?.innerText || '').replace(/\s+/g, ' ');
  }

  function parseTime(raw) {
    const match = /^(\d{1,2})-([A-Za-z]{3})-(\d{2,4})\s+(\d{2}):(\d{2})(?::(\d{2}))?/.exec(String(raw).trim());
    if (!match) return '';
    const month = MONTHS.indexOf(match[2][0].toUpperCase() + match[2].slice(1).toLowerCase()) + 1;
    if (!month) return '';
    let year = Number(match[3]);
    if (year < 100) year += year >= 70 ? 1900 : 2000;
    return `${year}-${String(month).padStart(2, '0')}-${match[1].padStart(2, '0')} ${match[4]}:${match[5]}`;
  }

  function readSummary() {
    const values = {};
    for (const label of document.querySelectorAll('p')) {
      const name = text(label);
      if (!['Origin', 'Destination', 'Pieces', 'Weight'].includes(name)) continue;
      let next = label.nextElementSibling;
      while (next && next.tagName !== 'P') next = next.nextElementSibling;
      const value = text(next);
      if (name === 'Origin') values.origin = value.toUpperCase();
      if (name === 'Destination') values.destination = value.toUpperCase();
      if (name === 'Pieces') {
        const match = PIECES_RE.exec(value);
        if (match) values.pieces = Number(match[1]);
      }
    }
    return values;
  }

  function readLegs() {
    const legs = [];
    for (const card of document.querySelectorAll('.flight-card')) {
      const route = text(card.querySelector('.route-text'));
      const meta = text(card.querySelector('.flight-meta'));
      const match = LEG_RE.exec(meta);
      const airports = route.match(/\b[A-Z]{3}\b/g) || [];
      if (!match || !airports.length) continue;
      legs.push({
        flightNo: match[1].replace(/\s+/g, ''),
        origin: airports[0],
        destination: airports[airports.length - 1],
        date: match[2],
        status: text(card.querySelector('.status-badge')),
      });
    }
    return legs;
  }

  function readEvents() {
    const events = [];
    for (const node of document.querySelectorAll('.status-container')) {
      const name = text(node.querySelector('.status-font'));
      if (!name) continue;
      const body = text(node);
      const route = ROUTE_RE.exec(body);
      let at = '';
      for (const strong of node.querySelectorAll('strong')) {
        const parsed = parseTime(text(strong));
        if (parsed) at = parsed;
      }
      events.push({ name, from: route ? route[1] : '', to: route ? route[2] : '', at });
    }
    return events;
  }

  /** 纯解析：{summary, legs, events} -> 记录数组。 */
  function parse(data, now = new Date()) {
    const summary = data?.summary ?? {};
    const legs = Array.isArray(data?.legs) ? data.legs : [];
    const events = Array.isArray(data?.events) ? data.events : [];
    if (!legs.length && !events.length) return [];

    const origin = summary.origin || legs[0]?.origin || '';
    const destination = summary.destination || legs[legs.length - 1]?.destination || '';

    let departure = '';
    for (const event of events) {
      if (event.from === origin && /Departed/i.test(event.name) && event.at) {
        departure = event.at;
        break;
      }
    }
    let arrival = '';
    let arrivalKind = '';
    for (const event of events) {
      if (event.to === destination && /Received/i.test(event.name) && event.at) {
        arrival = event.at;
        arrivalKind = '实际';
        break;
      }
    }
    if (!arrival) {
      for (const event of events) {
        if (event.to === destination && /notified/i.test(event.name) && event.at) {
          arrival = event.at;
          arrivalKind = '实际';
          break;
        }
      }
    }
    if (!departure && legs.length) departure = legs[0].date || '';
    if (!arrival && legs.length) {
      arrival = legs[legs.length - 1].date || '';
      arrivalKind = arrival ? '计划' : '';
    }

    const delivered = legs.length > 0 && legs.every((leg) => /delivered/i.test(leg.status));
    const status = delivered ? '已交付' : (legs[legs.length - 1]?.status || '');

    return [AT.records.make({
      flight_no: legs.map((leg) => leg.flightNo).join('/'),
      origin,
      destination,
      pieces: typeof summary.pieces === 'number' ? summary.pieces : undefined,
      departure_time: departure,
      arrival_time: arrival,
      arrival_kind: arrival ? arrivalKind : '',
      status,
      batch_label: '',
    }, now)];
  }

  async function waitUntil(predicate, timeoutMs = 25000) {
    const started = Date.now();
    while (Date.now() - started < timeoutMs) {
      if (predicate()) return true;
      await AT.sleep(500);
    }
    return predicate();
  }

  globalThis.__AT_REGISTER({
    code: '071',
    name: '埃塞俄比亚航空货运 Ethiopian Cargo',
    page: PAGE,
    timeout: 60000,
    parse,
    async run(ctx) {
      ctx.report(`埃塞俄比亚航空：查询 ${ctx.awb}`);
      await waitUntil(() => {
        const body = pageText();
        return Boolean(document.querySelector('.flight-card'))
          || /Shipment History/i.test(body)
          || /no records|not found/i.test(body);
      }, 25000);

      const body = pageText();
      if (/no records|not found/i.test(body)) {
        throw new AT.ATError(`埃塞俄比亚航空没有 ${ctx.awb} 的追踪数据`, { code: 'not-found' });
      }
      const records = parse({ summary: readSummary(), legs: readLegs(), events: readEvents() });
      if (!records.length) {
        throw new AT.ATError('埃塞俄比亚航空页面没有解析到航班段', {
          code: 'empty',
          rawExcerpt: AT.excerpt(body, 300),
        });
      }
      ctx.report(`已解析 ${records.length} 条轨迹`);
      return { records, url: location.href };
    },
  });
})();