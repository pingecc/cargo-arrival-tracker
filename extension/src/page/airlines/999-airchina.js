// 999 中国国际货运航空 Air China Cargo。
//
// 站点：https://www.airchinacargo.com/cargo_en/gzcx/hkyd/list/index_pc.html
//      Vue 2 单页应用，查询前要过图形验证码（Security Verification 遮罩），
//      站点前置瑞数（Riverse）WAF：纯 HTTP 请求容易拿到 412 挑战页，所以必须在
//      用户自己的浏览器里查。
//
// 取数：页面里填运单号 → 点 Search 让验证码遮罩出来 → 提示人工输入验证码并点 Confirm
//      → 页面自己校验、查询、渲染 Cargo Details → 等结果区出现 → 解析表格行。
//
// 为什么不用接口：接口 URL 的查询串被瑞数加密过（wIdRfeOA=…），页面内部 Vue 实例
// 在内容脚本的隔离世界里也读不到（document.querySelector('.waybill-main').__vue__
// 跨 world 不可见），所以插件版只能等页面把结果画出来再读 DOM。
//
// 口径（与 Go 版 internal/adapters/airchina.go 一致）：
//   - cargoDetails 每行带件数（number）/重量（weight），同一批货的每条事件相同，
//     一票分几趟飞时件数不同 → 按件数分组，每组一条记录（batch_label 1/2…）；
//   - linkedList 的 count 常是整票汇总（实测 999-96191351 的 RCF count=96，而
//     cargoDetails 是 48），不能拿来分批；
//   - 落地只认「目的地机场的 RCF/ARR」，且不早于起飞（国航数据里偶见早于起飞的到达流水）；
//   - 还没起飞时航班号退到订舱信息（bookingInfos）。
//   里程碑只有 112/784 需要（README §3），这里不返回（Go 版会带，插件版按 README 省略）。
//
// 联调待确认（没有联网跑真实查询）：
//   1. 真实号 999-96191351（CAN→PEK→YVR，48 件）先跑一票，确认点 Confirm 后
//      .waybill-result 里确实画出 Cargo Details 表格；
//   2. 结果区若用 div 网格而不是 <table> 渲染，rowsOf() 取不到行，需要按真实 DOM
//      补一个选择器映射（目前按表头认列：Status/Site/Pieces/Weight/Flight/Time）；
//   3. 前缀/运单号输入框的选择器是按 placeholder 与 maxlength 猜的（页面 Vue 实例在
//      内容脚本的隔离世界里读不到），若填不进去，用户可手填，后续只依赖结果区；
//   4. 结果区/无数据/验证码错误三个选择器（.waybill-result / .not-found-data /
//      .captcha-error）取自 Go 版 airChinaJSState，应仍有效。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const PAGE = 'https://www.airchinacargo.com/cargo_en/gzcx/hkyd/list/index_pc.html';

  // 查询结果节点名（data 下固定叫 task_8i3l1cv68nl）。
  const QUERY_KEY = 'task_8i3l1cv68nl';

  // 人工过验证码 + 等结果的预算（与 README §7 的 240000 一致）。
  const RESULT_TIMEOUT = 240000;
  // 点 Search 后等验证码遮罩出来的时间。
  const CAPTCHA_WAIT = 8000;

  // 操作代码 -> 中文状态（照 Go 版 airChinaStatusLabels）。
  const STATUS_LABELS = {
    RCS: '已收货',
    MAN: '已配载',
    DEP: '已起飞',
    RCF: '已落地',
    NFD: '已通知提货',
    DLV: '已交付',
    ARR: '已落地',
    TFD: '已转运',
    CCR: '已清关',
  };

  // 站方已知的操作代码（DOM 行解析时用来判断「这一格确实是状态」，避免把任意
  // 3 个字母当成代码；接口 JSON 路径不做这层限制，与 Go 版一致）。
  const KNOWN_CODES = new Set(['RCS', 'MAN', 'DEP', 'RCF', 'NFD', 'DLV', 'ARR', 'TFD', 'CCR']);

  // 页面上可能只给英文/中文标签而没有三字代码：按文案反查代码（仅供 DOM 行解析）。
  const LABEL_CODES = [
    [/received from shipper|已收货|收货/, 'RCS'],
    [/manifest|已配载|配载/, 'MAN'],
    [/depart|已起飞|起飞|离港/, 'DEP'],
    [/notified|已通知|通知/, 'NFD'],
    [/deliver|已交付|交付|提取/, 'DLV'],
    [/transferred|已转运|转运/, 'TFD'],
    [/cleared|已清关|清关/, 'CCR'],
    [/received|arriv|已落地|到达/, 'RCF'],
  ];

  const asList = (value) => (Array.isArray(value) ? value : []);
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const upper = (value) => str(value).toUpperCase();
  const cleanText = (value) => String(value ?? '').replace(/\s+/g, ' ').trim();

  const pad2 = (value) => String(value).padStart(2, '0');

  function firstNumber(value) {
    const match = String(value ?? '').replace(/,/g, '').match(/-?\d+(?:\.\d+)?/);
    return match ? match[0] : '';
  }

  function toInt(value) {
    if (typeof value === 'number') return Number.isFinite(value) ? Math.trunc(value) : 0;
    const text = str(value);
    if (!text) return 0;
    if (/^[+-]?\d+$/.test(text)) return Number.parseInt(text, 10);
    const parsed = Number.parseFloat(text);
    return Number.isFinite(parsed) ? Math.trunc(parsed) : 0;
  }

  function escapeRegExp(value) {
    return String(value).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
  }

  // -------------------------------------------------------------------------
  // 接口 JSON -> 运单对象（照 Go 版 airChinaShipments）
  // -------------------------------------------------------------------------

  function shipmentsOf(payload) {
    const map = asMap(payload);
    if (!Object.keys(map).length) return [];

    const nodes = [];
    const data = map.data;
    if (data && typeof data === 'object' && !Array.isArray(data) && Object.keys(data).length) {
      if (data[QUERY_KEY] !== undefined && data[QUERY_KEY] !== null) {
        nodes.push(data[QUERY_KEY]);
      } else {
        // 节点名以后若变了，退回按形状扫描（与 Go 版一致）。
        for (const key of Object.keys(data).sort()) nodes.push(data[key]);
      }
    } else if (data !== undefined && data !== null) {
      nodes.push(data);
    }

    for (const node of nodes) {
      for (const group of asList(node)) {
        const object = asMap(group);
        const items = asList(object.variableVal);
        if (!items.length) continue;
        const shipments = items.map(asMap).filter((item) => Object.keys(item).length);
        if (shipments.length) return shipments;
      }
    }
    return [];
  }

  // -------------------------------------------------------------------------
  // 接口 JSON -> 事件（照 Go 版 airChinaEvents / airChinaLinkedEvents）
  // -------------------------------------------------------------------------

  function splitStatus(text) {
    const value = str(text);
    for (const [open, close] of [['(', ')'], ['（', '）']]) {
      const index = value.indexOf(open);
      if (index < 0) continue;
      const code = value.slice(0, index).trim().toUpperCase();
      let label = value.slice(index + open.length).trim();
      if (label.endsWith(close)) label = label.slice(0, -close.length).trim();
      return { code, label };
    }
    return { code: value.toUpperCase(), label: '' };
  }

  function statusText(code, label) {
    const normalizedCode = str(code).toUpperCase();
    const normalizedLabel = str(label);
    if (!normalizedCode) return normalizedLabel;
    if (!normalizedLabel) return normalizedCode;
    return `${normalizedCode}(${normalizedLabel})`;
  }

  /** 页面行里的状态文案 -> 三字代码 + 英文名（没有代码时按标签反查）。 */
  function codeOfStatus(status) {
    const parsed = splitStatus(status);
    if (/^[A-Z]{3}$/.test(parsed.code)) return parsed;
    const text = `${str(status)} ${parsed.label}`;
    for (const [pattern, code] of LABEL_CODES) {
      if (pattern.test(text.toLowerCase())) return { code, label: parsed.label || parsed.code };
    }
    return { code: '', label: parsed.label };
  }

  /** 只认已知操作代码：DOM 行里 3 个字母不一定是状态（也用于「结果区是否画出来」的判断）。 */
  function knownCodeOf(status) {
    const parsed = codeOfStatus(status);
    return KNOWN_CODES.has(parsed.code) ? parsed : { code: '', label: parsed.label };
  }

  /** "CA1328/14Nov" -> "CA1328"（斜杠后是航班日期）。 */
  function flightNo(text) {
    let value = str(text);
    if (!value) return '';
    const slash = value.indexOf('/');
    if (slash >= 0) value = value.slice(0, slash);
    return value.replace(/\s+/g, '');
  }

  function normalizeTime(value, now) {
    const text = str(value);
    if (!text) return '';
    const normalized = AT.time && AT.time.normalizeTime
      ? AT.time.normalizeTime(text, [], now || new Date())
      : { display: text };
    return str(normalized.display) || text;
  }

  function isArrivalCode(code) {
    return code === 'RCF' || code === 'ARR';
  }

  /** 一条操作记录（对应 cargoDetails 的一行）。 */
  function eventFromDetail(raw, now) {
    const item = asMap(raw);
    const status = str(item.status);
    if (!status) return null;
    return {
      when: normalizeTime(str(item.time) || str(item.sortTime), now),
      code: splitStatus(status).code,
      status,
      site: upper(item.site),
      flight: flightNo(item.flight),
      sortKey: str(item.sortTime) || str(item.time),
      pieces: toInt(item.number),
      weight: str(item.weight),
    };
  }

  /** 只有里程碑图（linkedList）时的事件；节点不带 active 过滤（与 Go 版一致）。 */
  function linkedEvents(shipment, now) {
    const events = [];
    for (const raw of asList(shipment.linkedList)) {
      const node = asMap(raw);
      const code = upper(node.name);
      for (const rawChild of asList(node.children)) {
        const child = asMap(rawChild);
        const site = upper(child.airportName);
        const flight = flightNo(str(child.airpotName) || str(child.airportFlight));
        const when = normalizeTime(child.time, now);
        if (!site && !flight && !when) continue;
        events.push({
          when,
          code,
          status: statusText(code, child.labelName),
          site,
          flight,
          sortKey: when,
          pieces: toInt(child.count),
          weight: str(child.weight),
        });
      }
    }
    return events;
  }

  function eventsOf(shipment, now) {
    const events = [];
    for (const raw of asList(shipment.cargoDetails)) {
      const event = eventFromDetail(raw, now);
      if (event) events.push(event);
    }
    if (!events.length) return linkedEvents(shipment, now);
    // 与 Go 版一致：sortTime 升序，没有 sortTime 的行排到最后（原顺序不变）。
    events.sort((left, right) => {
      if (!left.sortKey) return 0;
      if (!right.sortKey) return -1;
      if (left.sortKey < right.sortKey) return -1;
      if (left.sortKey > right.sortKey) return 1;
      return 0;
    });
    return events;
  }

  // -------------------------------------------------------------------------
  // 分批判定（照 Go 版 milestone.go groupRowsByBatch，784/999 共用口径）
  // -------------------------------------------------------------------------

  function allRows(count) {
    const rows = [];
    for (let index = 0; index < count; index += 1) rows.push(index);
    return rows;
  }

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

  function weightAt(weights, index) {
    return index >= 0 && index < weights.length ? weights[index] : '';
  }

  function flightAt(flights, index) {
    return index >= 0 && index < flights.length ? str(flights[index]) : '';
  }

  function parseNumber(value) {
    const text = str(value);
    if (!text) return null;
    const parsed = Number.parseFloat(text);
    return Number.isFinite(parsed) ? parsed : null;
  }

  /**
   * 按件数把事件行分成批次（一组 = 一趟）。
   *
   * 规则（与 Go 版一一对应）：
   *   - 只有一种件数时返回一批（未分批）；
   *   - 没有件数的行先按航班号归到对应批次，对不上时跟随前/后一个已归好的行；
   *   - 件数恰好等于其它批次之和（且重量也对得上）的行是「整票合计行」，并入第一批，
   *     只作为里程碑保留、不参与该批件数。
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

    const isTotal = order.map(() => false);
    order.forEach((key, index) => {
      let sumPieces = 0;
      let sumWeight = 0;
      let usable = true;
      for (let other = 0; other < order.length; other += 1) {
        if (other === index) continue;
        sumPieces += order[other];
        const value = parseNumber(weightAt(weights, keyRow(pieces, order[other])));
        if (value === null) {
          usable = false;
          break; // 与 Go 版一致：重量解析不了就跳过重量校验（此时合计件数也是部分和）
        }
        sumWeight += value;
      }
      if (key !== sumPieces) return;
      if (usable) {
        const own = parseNumber(weightAt(weights, keyRow(pieces, key)));
        if (own !== null && Math.abs(own - sumWeight) >= 0.5) return;
      }
      isTotal[index] = true;
    });

    const groups = [];
    const batchOfKey = order.map(() => -1);
    order.forEach((key, index) => {
      if (isTotal[index]) return;
      batchOfKey[index] = groups.length;
      const row = keyRow(pieces, key);
      groups.push({ pieces: key, weight: weightAt(weights, row), rows: [] });
    });
    if (groups.length < 2) {
      const row = firstRowWithPieces(pieces);
      return [{ pieces: pieces[row], weight: weightAt(weights, row), rows: allRows(pieces.length) }];
    }

    const assign = pieces.map(() => -1);
    for (let index = 0; index < pieces.length; index += 1) {
      if (!(pieces[index] > 0)) continue;
      let batch = batchOfKey[position.get(pieces[index])];
      if (batch < 0) batch = 0; // 整票合计行并到第一批
      assign[index] = batch;
    }

    // 没有件数的行：先按航班号找同批次的同一航班；同一航班号出现在多批时放弃。
    for (let index = 0; index < pieces.length; index += 1) {
      if (assign[index] >= 0) continue;
      const flight = flightAt(flights, index);
      if (!flight) continue;
      let match = -1;
      for (let batchIndex = 0; batchIndex < groups.length; batchIndex += 1) {
        for (let row = 0; row < assign.length; row += 1) {
          if (assign[row] !== batchIndex || flightAt(flights, row) !== flight) continue;
          if (match >= 0 && match !== batchIndex) match = -2;
          else match = batchIndex;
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
    assign.forEach((batch, index) => {
      if (batch < 0 || batch >= groups.length) return;
      groups[batch].rows.push(index);
    });
    return groups;
  }

  function batchLabelOf(position, total) {
    return total <= 1 ? '' : `${position + 1}/${total}`;
  }

  // -------------------------------------------------------------------------
  // 事件 -> 记录（照 Go 版 airChinaRecordFromEvents）
  // -------------------------------------------------------------------------

  function arrivalTimeOf(events, destination, departure) {
    const latest = (match) => {
      for (let index = events.length - 1; index >= 0; index -= 1) {
        const event = events[index];
        if (!event.when || !isArrivalCode(event.code)) continue;
        if (match(event)) return event.when;
      }
      return '';
    };

    const hasSite = events.some((event) => event.site);
    if (destination && hasSite) {
      const fresh = latest((event) => event.site === destination &&
        (!departure || event.when >= departure));
      if (fresh) return fresh;
      const stale = latest((event) => event.site === destination);
      if (stale) return stale;
      return '';
    }

    const freshAny = latest((event) => !departure || event.when >= departure);
    if (freshAny) return freshAny;
    return latest(() => true);
  }

  /** 找出产生该落地时间的到达节点文案，用于判断口径（实际 / 预计 / 计划）。 */
  function arrivalEventText(events, arrivalTime) {
    for (let index = events.length - 1; index >= 0; index -= 1) {
      const event = events[index];
      if (event.when !== arrivalTime || !isArrivalCode(event.code)) continue;
      return str(event.status);
    }
    return '';
  }

  function arrivalKindFromEvent(text) {
    const lowered = str(text).toLowerCase();
    if (/预计|estimate|expected|eta/.test(lowered)) return '预计';
    if (/计划|schedule|planned/.test(lowered)) return '计划';
    return '实际';
  }

  function dedupe(values) {
    const seen = new Set();
    const out = [];
    for (const value of values) {
      const text = str(value);
      if (!text || seen.has(text)) continue;
      seen.add(text);
      out.push(text);
    }
    return out;
  }

  /**
   * 用给定的事件集合拼一条记录。
   * batchLabel 非空表示这是分批运单的一批；piecesOverride > 0 时件数用该批件数
   * （整票时用 baseInfo.number）。
   */
  function recordFromEvents(shipment, events, batchLabel, piecesOverride, now) {
    const base = asMap(shipment.baseInfo);
    let origin = upper(base.startAddress);
    const destination = upper(base.destination);
    if (!origin && !destination && !events.length) return null;

    let departureTime = '';
    for (const event of events) {
      if (event.code === 'DEP' && event.when) {
        departureTime = event.when;
        break;
      }
    }
    const arrivalTime = arrivalTimeOf(events, destination, departureTime);
    const arrivalKind = arrivalTime
      ? arrivalKindFromEvent(arrivalEventText(events, arrivalTime))
      : '';

    const flights = [];
    for (const event of events) {
      if (event.code === 'DEP' && event.flight) flights.push(event.flight);
    }
    if (!flights.length) {
      for (const event of events) {
        if (event.flight) flights.push(event.flight);
      }
    }
    if (!flights.length) {
      // 还没起飞时 cargoDetails 没有航班号，退到订舱信息。
      for (const raw of asList(shipment.bookingInfos)) {
        const flight = flightNo(asMap(raw).flight);
        if (flight) flights.push(flight);
      }
    }

    let pieces = null;
    if (piecesOverride > 0) pieces = piecesOverride;
    else if (toInt(base.number) > 0) pieces = toInt(base.number);

    if (!origin && events.length) origin = events[0].site;

    let status = '';
    if (events.length) {
      const last = events[events.length - 1];
      status = STATUS_LABELS[last.code] || last.status;
    }

    return {
      flight_no: dedupe(flights).join('/'),
      origin,
      destination,
      departure_time: departureTime,
      arrival_time: arrivalTime,
      arrival_kind: arrivalKind,
      status,
      pieces,
      batch_label: batchLabel,
      // 里程碑只有 112/784 需要（README §3），这里不返回。
    };
  }

  /** 一张运单 -> 一条或多条记录（cargoDetails 每行件数分组 = 分批）。 */
  function shipmentRecords(shipment, now) {
    const events = eventsOf(shipment, now);
    const details = asList(shipment.cargoDetails);

    if (!details.length) {
      const record = recordFromEvents(shipment, events, '', 0, now);
      return record ? [record] : [];
    }

    const groups = groupRowsByBatch(
      events.map((event) => event.pieces),
      events.map((event) => event.weight),
      events.map((event) => event.flight),
    );
    if (groups.length <= 1) {
      const record = recordFromEvents(shipment, events, '', 0, now);
      return record ? [record] : [];
    }

    const records = [];
    groups.forEach((group, index) => {
      if (!group.rows.length) return;
      const batchEvents = group.rows.map((row) => events[row]);
      const record = recordFromEvents(
        shipment, batchEvents, batchLabelOf(index, groups.length), group.pieces, now,
      );
      if (record) records.push(record);
    });
    // 分组结果少于两批时沿用整票一行（与 Go 版一致）。
    if (records.length < 2) {
      const record = recordFromEvents(shipment, events, '', 0, now);
      return record ? [record] : [];
    }
    return records;
  }

  // -------------------------------------------------------------------------
  // 页面表格行 -> 运单对象（DOM 路径；接口 JSON 路径见上面的 shipmentsOf）
  // -------------------------------------------------------------------------

  const pageCellsOf = (row) => (row && Array.isArray(row.cells) ? row.cells.map(cleanText) : []);
  const pageTextOf = (row) => (row && typeof row.text === 'string' ? cleanText(row.text) : '');

  // 表头 -> 列下标：靠关键字认列，适配国航页面可能调整列顺序/中英文混排。
  const HEADER_FIELDS = [
    ['status', /status|状态/i],
    ['site', /site|station|airport|location|航站|站点|站/i],
    ['pieces', /piece|pcs|number|qty|quantity|件数|件/i],
    ['weight', /weight|kgs?|重量/i],
    ['flight', /flight|航班/i],
    ['time', /time|date|日期|时间/i],
  ];

  function headerColumns(cells) {
    const columns = {};
    let hits = 0;
    cells.forEach((cell, index) => {
      for (const [field, pattern] of HEADER_FIELDS) {
        if (columns[field] !== undefined) continue;
        if (!pattern.test(cell)) continue;
        columns[field] = index;
        hits += 1;
        break;
      }
    });
    // 至少要认出状态列 + 另一个字段，才当表头（避免把数据行/标题行当表头）。
    return hits >= 2 && columns.status !== undefined ? columns : null;
  }

  function eventFromColumns(cells, columns) {
    const pick = (field) => (columns[field] === undefined ? '' : cleanText(cells[columns[field]]));
    const rawStatus = pick('status');
    if (!rawStatus) return null;
    const parsed = codeOfStatus(rawStatus);
    if (!parsed.code) return null;
    return {
      status: statusText(parsed.code, parsed.label),
      site: upper(pick('site')),
      number: firstNumber(pick('pieces')),
      weight: firstNumber(pick('weight')),
      flight: flightNo(pick('flight')),
      time: pick('time'),
    };
  }

  /** 没有表头时按固定语义顺序读：[状态, 航站, 航班号, 日期时间, 件数, 重量]。 */
  function eventFromSemanticCells(cells) {
    if (cells.length < 2) return null;
    const parsed = knownCodeOf(cells[0]);
    if (!parsed.code) return null;
    return {
      status: statusText(parsed.code, parsed.label),
      site: upper(cells[1]),
      flight: flightNo(cells[2] || ''),
      time: cleanText(cells[3] || ''),
      number: firstNumber(cells[4] || ''),
      weight: firstNumber(cells[5] || ''),
    };
  }

  function labelledValue(text, labels, pattern) {
    for (const label of labels) {
      // 标签后面必须有冒号或空白，避免 "original…" 里的 "ina" 被当成机场三字码。
      const regex = new RegExp(`${escapeRegExp(label)}\\s*(?:[:：]\\s*|\\s+)${pattern}`, 'i');
      const match = regex.exec(text);
      if (match) return match[1];
    }
    return '';
  }

  function baseInfoFromRows(rows, text) {
    const info = {};
    for (const row of asList(rows)) {
      const cells = pageCellsOf(row);
      // 汇总信息是「标签 + 值」的短行；事件行（6 列）不参与，免得把状态文案当标签。
      if (cells.length < 2 || cells.length > 3) continue;
      const label = cells[0].toLowerCase();
      const value = cells[1];
      if (/^(origin|start ?address|from|始发地?|起运港?|起点)/.test(label)) info.startAddress = upper((value.match(/[A-Za-z]{3}/) || [''])[0]);
      else if (/^(destination|to|目的港?|目的地|终点)/.test(label)) info.destination = upper((value.match(/[A-Za-z]{3}/) || [''])[0]);
      else if (/^(pieces?|total pieces|件数|总件数)/.test(label)) info.number = firstNumber(value);
      else if (/^(weight|total weight|重量)/.test(label)) info.weight = firstNumber(value);
    }

    const source = cleanText(text);
    if (source) {
      if (!info.startAddress) {
        info.startAddress = labelledValue(source, ['origin', 'start address', '始发地', '起运港'], '([A-Z]{3})\\b');
      }
      if (!info.destination) {
        info.destination = labelledValue(source, ['destination', '目的港', '目的地'], '([A-Z]{3})\\b');
      }
      if (!info.number) info.number = labelledValue(source, ['total pieces', 'pieces', '件数'], '([\\d,]+)');
      if (!info.weight) info.weight = labelledValue(source, ['total weight', 'weight', '重量'], '([\\d.,]+)');
    }
    return info;
  }

  /**
   * 页面行 -> 运单对象（结构同接口 variableVal[0]：baseInfo + cargoDetails）。
   *
   * 结果区里通常不止一张表（航程/汇总/Cargo Details…），这里按「连续的一段表格」
   * 分段：遇到表头就开始一段，行按该表头取列。最后只取一段最像 cargoDetails 的
   * （带件数列、事件最多的那段），避免把航程表的行也混进事件里。
   *
   * 表头缺失时按固定语义顺序兜底：[状态, 航站, 航班号, 日期时间, 件数, 重量]。
   * 汇总信息（起降站/整票件重）从带标签的短行或结果区文本里取，取不到时用事件行
   * 推断（首条事件的站为始发站、最后一个到达/交付事件的站为目的站），
   * 避免落地时间退到中转过站。
   */
  function shipmentFromRows(rows, text) {
    const list = asList(rows);
    const sections = [];
    let current = null;
    for (const row of list) {
      const cells = pageCellsOf(row);
      if (!cells.length) {
        if (pageTextOf(row)) continue; // 纯文本行不参与事件抽取
        continue;
      }
      const header = headerColumns(cells);
      if (header) {
        current = { columns: header, events: [] };
        sections.push(current);
        continue;
      }
      if (!current) {
        current = { columns: null, events: [] };
        sections.push(current);
      }
      const event = current.columns
        ? eventFromColumns(cells, current.columns)
        : eventFromSemanticCells(cells);
      if (event) current.events.push(event);
    }

    const usable = sections.filter((section) => section.events.length);
    const withPieces = usable.filter((section) =>
      section.columns && section.columns.pieces !== undefined);
    const pool = withPieces.length ? withPieces : usable;
    const best = pool.slice().sort((left, right) => right.events.length - left.events.length)[0] || null;

    const shipment = { baseInfo: baseInfoFromRows(list, text), cargoDetails: best ? best.events : [] };

    // 没有事件行（没画出 Cargo Details / 结构不认识）就当没解析到：
    // 只靠汇总站名拼一条没有时间的记录没有意义，交给 run() 报「结构可能变了」。
    if (!shipment.cargoDetails.length) return null;
    if (!shipment.baseInfo.startAddress) {
      shipment.baseInfo.startAddress = shipment.cargoDetails[0].site || '';
    }
    if (!shipment.baseInfo.destination) {
      for (let index = shipment.cargoDetails.length - 1; index >= 0; index -= 1) {
        const code = knownCodeOf(shipment.cargoDetails[index].status).code;
        if (code === 'RCF' || code === 'ARR' || code === 'DLV') {
          shipment.baseInfo.destination = shipment.cargoDetails[index].site || '';
          break;
        }
      }
    }
    return shipment;
  }

  /**
   * 解析（单测直接调用）。
   *
   * 输入三种形态：
   *   - 接口 JSON（Go 版测试夹具就是这个形状）：{"data":{"task_8i3l1cv68nl":[{"variableVal":[…]}]}}；
   *   - 页面行数组：[{cells: ['DEP(Departed)','CAN','48','983','CA1328/14Nov','2026-11-14 18:56']}, …]；
   *   - {rows, text}：rows 同上，text 是结果区文本（用来取始发/目的/整票件重）。
   *
   * 输出：经 AT.records.make 归一化的记录数组。
   */
  function parse(payload, now = new Date()) {
    if (!payload) return [];
    if (Array.isArray(payload)) {
      const shipment = shipmentFromRows(payload, '');
      return shipment ? recordsOf([shipment], now) : [];
    }
    if (Array.isArray(payload.rows)) {
      const shipment = shipmentFromRows(payload.rows, payload.text || '');
      return shipment ? recordsOf([shipment], now) : [];
    }
    return recordsOf(shipmentsOf(payload), now);
  }

  function recordsOf(shipments, now) {
    const records = [];
    for (const shipment of shipments) {
      for (const raw of shipmentRecords(shipment, now)) {
        records.push(AT.records.make(raw, now));
      }
    }
    return records;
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

  function findCaptchaInput() {
    const inputs = Array.from(document.querySelectorAll('input'));
    return inputs.find((input) => {
      const type = String(input.type || 'text').toLowerCase();
      if (type === 'hidden') return false;
      return /captcha/i.test(`${input.className || ''} ${input.name || ''} ${input.id || ''} ${input.placeholder || ''}`);
    }) || inputs.find((input) => /验证码/.test(input.placeholder || '')) || null;
  }

  function placeholderOf(input) {
    return str(input && (input.placeholder || input.getAttribute && input.getAttribute('aria-label')));
  }

  const SKIP_INPUT_TYPES = new Set(['hidden', 'submit', 'button', 'reset', 'checkbox', 'radio', 'file', 'image']);

  /** 查询区（Go 版 airChinaJSState 用的就是 .waybill-main）；没有就退回整个文档。 */
  function queryScope() {
    return document.querySelector('.waybill-main') || document;
  }

  function visibleTextInputs() {
    // 先只看查询区，避免把页头/页脚的搜索框当成运单号输入框。
    const roots = queryScope() === document ? [document] : [queryScope(), document];
    for (const root of roots) {
      const found = Array.from(root.querySelectorAll('input')).filter((input) => {
        const type = String(input.type || 'text').toLowerCase();
        return !SKIP_INPUT_TYPES.has(type) && isVisible(input) && !input.disabled && !input.readOnly;
      });
      if (found.length) return found;
    }
    return [];
  }

  /**
   * 把运单号填进页面。
   *
   * 站方页面的输入框没有稳定 id（Go 版是直接改 Vue 实例的 waybillPrefix/waybillContent），
   * 这里按 placeholder / maxlength 猜：前缀 3 位、运单号 8 位。填不进去时用户仍可手填，
   * 后面只依赖结果区。
   */
  function fillWaybill(ctx) {
    const captcha = findCaptchaInput();
    const candidates = visibleTextInputs().filter((input) => input !== captcha);
    if (!candidates.length) {
      ctx.report('没找到国航运单号输入框，请手动填写后点查询', 'warn');
      return;
    }
    // 前缀框：placeholder 带 prefix，或 maxlength=3。
    let prefixInput = candidates.find((input) => /prefix/i.test(placeholderOf(input))) ||
      candidates.find((input) => input.maxLength === 3);
    // 运单号框：placeholder 带 waybill/number，否则取另一个；两个都说不清时按顺序
    // （国航页面通常是左前缀、右运单号，见 Go 版 waybillPrefix/waybillContent 两个字段）。
    let serialInput = candidates.find((input) =>
      /(waybill|awb|number|bill|运单)/i.test(placeholderOf(input)));
    if (serialInput === prefixInput) serialInput = null;
    if (!serialInput) {
      if (prefixInput) {
        serialInput = candidates.find((input) => input !== prefixInput) || null;
      } else if (candidates.length >= 2) {
        prefixInput = candidates[0];
        serialInput = candidates[1];
      } else {
        serialInput = candidates[0];
      }
    }
    try {
      if (prefixInput) ctx.dom.fill(prefixInput, ctx.prefix);
    } catch {
      /* ignore */
    }
    try {
      if (serialInput) ctx.dom.fill(serialInput, ctx.serial);
    } catch {
      /* ignore */
    }
    // 前缀也有可能是下拉框（页面按航司列出前缀）。
    try {
      const select = Array.from(document.querySelectorAll('select'))
        .find((element) => Array.from(element.options).some((option) =>
          /^999$/.test(str(option.value)) || /999/.test(option.textContent || '')));
      if (select) {
        const option = Array.from(select.options)
          .find((item) => /^999$/.test(str(item.value)) || /999/.test(item.textContent || ''));
        if (option) ctx.dom.select(select, option.value);
      }
    } catch {
      /* ignore */
    }
  }

  /** 点 Search（让验证码遮罩出来）；找不到按钮时在运单号输入框里按回车。 */
  function clickSearch(ctx) {
    const selector = 'button,input[type=submit],input[type=button],a,[role=button]';
    // 先找查询区里的按钮，避免点到页头的站内搜索。
    const scopes = queryScope() === document ? [document] : [queryScope(), document];
    let button = null;
    for (const scope of scopes) {
      button = Array.from(scope.querySelectorAll(selector))
        .find((element) => /^(search|query|查询|搜索)/i.test(
          cleanText(element.textContent || element.value || ''),
        ));
      if (button) break;
    }
    if (button) {
      try {
        ctx.dom.click(button);
        return true;
      } catch {
        /* 退回回车 */
      }
    }
    const inputs = visibleTextInputs();
    if (inputs.length) {
      try {
        ctx.dom.press('Enter', inputs[inputs.length - 1]);
        return true;
      } catch {
        /* ignore */
      }
    }
    return false;
  }

  async function waitCaptchaInput(timeout) {
    try {
      return await AT.waitFor(() => findCaptchaInput(), {
        timeout, interval: 300, label: '国航验证码输入框',
      });
    } catch {
      return null;
    }
  }

  /** 页面行（结果区里所有表格行）。 */
  function rowsOf(scope) {
    const rows = [];
    for (const tr of Array.from(scope.querySelectorAll('tr'))) {
      const cells = Array.from(tr.querySelectorAll('th,td')).map((cell) =>
        cleanText(cell.innerText !== undefined ? cell.innerText : cell.textContent));
      if (cells.length) rows.push({ cells });
    }
    return rows;
  }

  /**
   * 等结果区出现（.waybill-result，见 Go 版 airChinaJSState 的选择器）。
   * 页面自己的验证码错误提示（.captcha-error）会出现/消失，这里顺手重新提示用户。
   */
  async function waitResult(ctx, timeout) {
    const state = { notFound: false, captchaError: false, promptedAt: 0 };
    try {
      const area = await AT.waitFor(() => {
        if (isVisible(document.querySelector('.not-found-data'))) {
          state.notFound = true;
          return null;
        }
        if (isVisible(document.querySelector('.captcha-error'))) {
          state.captchaError = true;
          if (Date.now() - state.promptedAt > 3000) {
            state.promptedAt = Date.now();
            const errorBox = document.querySelector('.captcha-error');
            const hint = cleanText((errorBox && (errorBox.innerText || errorBox.textContent)) || '') ||
              '验证码不正确';
            ctx.human.needed(`国航提示「${hint}」，请重新输入后点 Confirm，插件会自动继续`);
          }
          return null;
        }
        const result = document.querySelector('.waybill-result');
        if (!isVisible(result)) return null;
        const rows = rowsOf(result);
        const codes = /(?:^|[\s(])(DEP|RCF|DLV|RCS|MAN|NFD|ARR)\s*[\(\s]/.test(result.innerText || '');
        const hasEventRow = rows.some((row) =>
          row.cells.length >= 2 && Boolean(knownCodeOf(row.cells[0]).code));
        return codes || hasEventRow ? result : null;
      }, { timeout, interval: 500, label: '国航查询结果' });
      return { area, state, error: null };
    } catch (error) {
      return { area: null, state, error };
    }
  }

  /** 运单号模 7 校验（与 Go 版 checkAWBCheckDigit 一致）。 */
  function checkDigit(serial) {
    if (!/^\d{8}$/.test(serial)) return false;
    return Number(serial.slice(0, 7)) % 7 === Number(serial.slice(7));
  }

  globalThis.__AT_REGISTER({
    code: '999',
    name: '中国国际货运航空 Air China Cargo',
    page: PAGE,
    timeout: 300000,
    parse,
    async run(ctx) {
      const prefix = String(ctx.prefix || '');
      const serial = String(ctx.serial || '');
      if (!/^\d{8}$/.test(serial)) {
        throw new AT.ATError(`国航运单号格式不合法：${ctx.awb}（应为 999-XXXXXXXX）`, { code: 'invalid' });
      }
      // 页面提交前会本地做模 7 校验，不通过连验证码都不弹，这里先拦一道给出明确报错。
      if (!checkDigit(serial)) {
        throw new AT.ATError(
          `国航运单号 ${ctx.awb} 模7校验不过（前 7 位 mod 7 ≠ 第 8 位），请核对单号`,
          { code: 'invalid' },
        );
      }
      if (!/airchinacargo\.com$/i.test(location.hostname)) {
        throw new AT.ATError(
          `当前标签页不是国航货物跟踪页（${location.hostname}），需要重新打开查询页后重试`,
          { code: 'session' },
        );
      }

      ctx.report(`填写国航运单号：${prefix}-${serial}`);
      fillWaybill(ctx);
      clickSearch(ctx);

      const captcha = await waitCaptchaInput(CAPTCHA_WAIT);
      if (captcha) {
        ctx.human.needed('请在国航页面输入验证码并点 Confirm，插件会自动继续');
      } else {
        ctx.report('页面上没有检测到验证码输入框，若出现验证码请直接输入并点 Confirm', 'warn');
      }

      const { area, state, error } = await waitResult(ctx, RESULT_TIMEOUT);
      if (!area) {
        if (state.notFound) {
          throw new AT.ATError(
            `国航未查询到运单 ${prefix}-${serial} 的轨迹（页面提示无数据）`,
            { code: 'not-found' },
          );
        }
        const hint = state.captchaError ? '；页面提示验证码不正确' : '';
        throw new AT.ATError(
          `等待国航查询结果超时（${Math.round(RESULT_TIMEOUT / 1000)} 秒）：` +
          `请确认验证码已输入并点了 Confirm${hint}。原始信息：${error ? error.message : '无'}`,
          { code: 'timeout' },
        );
      }

      // 让结果把内容画完再读（Vue 是异步渲染）。
      try {
        await ctx.dom.waitStable({ quiet: 600, timeout: 5000 });
      } catch {
        /* ignore */
      }

      const records = parse({
        rows: rowsOf(area),
        text: cleanText(area.innerText || area.textContent || ''),
      });
      if (!records.length) {
        throw new AT.ATError(
          '国航页面有结果，但没有解析出货物明细（Cargo Details 表格结构可能变了）',
          { code: 'empty', rawExcerpt: ctx.http.excerpt(area.innerText || '') },
        );
      }
      ctx.report(`已解析 ${records.length} 条国航记录`);
      return { records, url: location.href };
    },
  });
})();