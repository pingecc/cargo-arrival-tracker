// 205 全日空货运（ANA Cargo）/ 098 印度航空货运（Air India Cargo）共用适配器。
//
// 两家都是 iCargo Neo 门户（同一套 GraphQL 网关与查询语句），只是域名与鉴权不同：
//   205 全日空  ：https://prd.intcgo.ana.co.jp/portalgateway/graphql   （需要 Authorization: Bearer）
//   098 印度航空：https://aicargoportal.airindia.com/portalgateway/graphql（只要会话 Cookie）
// 门户页：{host}/icargoneoportal/app/。配置来源：config/airlines.json 的 request.gateway /
// request.portal / request.auth，与 Go 版 internal/adapters/icargo.go 的 ICargoAdapter 一致。
//
// 流程（纯 HTTP，移植自 Go 版 icargo.go）：
//   1. POST {gateway} operationName=loginAsAnonymousUser  —— 换匿名会话（Cookie + id_token）；
//   2. POST {gateway} operationName=GetShipmentsByAwbs    —— 追踪摘要；
//   3. POST {gateway} operationName=GetShipmentSplitsByAwb —— 分批明细。
// 查询语句逐字抄自 Go 版常量，不要自己改字段。
//
// 分批口径（与 Go 版 buildICargoRecords 一致）：站方 split_number + split_details/sub_splits
// 每批一行，batch_label 写 1/2；落地口径 实际 > 预计 > 计划；每批取不到时间时回退整票时间。
//
// 注意（不确定处，需联调）：仓库的 catalog.js 给 205 配的追踪页是
// https://www.anacargo.jp/en/int/，而网关在 prd.intcgo.ana.co.jp。两个域名不同源时，
// 匿名登录下发的会话 Cookie 属于跨站 Set-Cookie，可能被浏览器的 SameSite 策略拦掉；
// 若联调发现一直 notloggedIn，需要把 205 的追踪页改到
// https://prd.intcgo.ana.co.jp/icargoneoportal/app/（或让 098 独立成自己的条目）。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  // 按运单前缀选择站点（ctx.prefix 来自运单号本身；ctx.code 恒为注册的 205）。
  const SITES = {
    '205': {
      label: '全日空',
      gateway: 'https://prd.intcgo.ana.co.jp/portalgateway/graphql',
      portal: 'https://prd.intcgo.ana.co.jp/icargoneoportal/app/',
      bearer: true,
    },
    '098': {
      label: '印度航空',
      gateway: 'https://aicargoportal.airindia.com/portalgateway/graphql',
      portal: 'https://aicargoportal.airindia.com/icargoneoportal/app/',
      bearer: false,
    },
  };

  // ---------------------------------------------------------------------------
  // GraphQL 语句（internal/adapters/icargo.go 原文）
  // ---------------------------------------------------------------------------

  const LOGIN_MUTATION = `mutation loginAsAnonymousUser {
  loginAsAnonymousUser {
    security { id_token exp __typename }
    loginProfile { company_code language user_id __typename }
    __typename
  }
}`;

  const SHIPMENTS_QUERY = `fragment ShipmentFragment on TrackingItem {
  awb_number
  pieces
  stated_weight
  stated_volume
  special_handling_code
  product_name
  shipment_description
  origin_airport_code
  destination_airport_code
  milestones {
    milestone
    status
    __typename
  }
  departure_time
  departure_time_postfix
  arrival_time
  arrival_time_postfix
  transit_stations {
    number_of_flights
    stops
    __typename
  }
  units_of_measure {
    weight
    volume
    __typename
  }
  __typename
}

query GetShipmentsByAwbs($shipmentNumbers: [String]!) {
  GetShipmentsByAwbs(shipmentNumbers: $shipmentNumbers) {
    ...ShipmentFragment
    __typename
  }
}
`;

  const SPLITS_QUERY = `fragment ShipmentSplitsFragment on TrackingItemSplit {
  split_number
  pieces
  milestone_status
  transit_stations {
    number_of_flights
    stops
    __typename
  }
  split_details {
    item_id
    next_item_id
    origin_airport_code
    milestone_status
    milestone_time
    milestone_time_postfix
    pieces
    carrier_code
    flight_number
    actual_flight_data {
      carrier_code
      flight_number
      milestone_time
      __typename
    }
    sub_splits {
      item_id
      next_item_id
      origin_airport_code
      milestone_status
      milestone_time
      milestone_time_postfix
      pieces
      carrier_code
      flight_number
      actual_flight_data {
        carrier_code
        flight_number
        milestone_time
        __typename
      }
      sub_splits {
        item_id
        next_item_id
        origin_airport_code
        milestone_status
        milestone_time
        milestone_time_postfix
        pieces
        carrier_code
        flight_number
        actual_flight_data {
          carrier_code
          flight_number
          milestone_time
          __typename
        }
        __typename
      }
      __typename
    }
    __typename
  }
  __typename
}

query GetShipmentSplitsByAwb($shipmentNumber: String!) {
  GetShipmentSplitsByAwb(shipmentNumber: $shipmentNumber) {
    ...ShipmentSplitsFragment
    __typename
  }
}
`;

  // 时间后缀 -> 时间类型；里程碑 -> 中文货态（同 Go 版 icargoPostfixKind / icargoMilestoneLabels）。
  const POSTFIX_KIND = { A: '实际', E: '预计', S: '计划' };
  const MILESTONE_LABELS = {
    ACCEPTED: '已收货',
    DEPARTED: '运输中',
    ARRIVED: '已落地',
    DELIVERED: '已交付',
  };
  const MILESTONE_ORDER = ['DELIVERED', 'ARRIVED', 'DEPARTED', 'ACCEPTED'];
  const ARR_MILESTONES = ['ARR', 'ARRIVED', 'DLV', 'DELIVERED', 'RCF'];
  const DEP_MILESTONES = ['DEP', 'DEPARTED'];
  const POSTFIX_RANK = { A: 0, E: 1, S: 2 };

  const TOKEN_TTL_MS = 10 * 60 * 1000;

  // ---------------------------------------------------------------------------
  // 纯解析辅助
  // ---------------------------------------------------------------------------

  const str = (value) => (value === null || value === undefined ? '' : String(value)).trim();
  const asMap = (value) => (value && typeof value === 'object' && !Array.isArray(value) ? value : {});
  const asList = (value) => (Array.isArray(value) ? value : []);

  /** Go 的 icargoFormat：能认出来就统一成 YYYY-MM-DD HH:MM，认不出保留原文。 */
  function formatTime(value, now) {
    if (value === null || value === undefined) return '';
    const text = str(value);
    if (!text) return '';
    const normalized = AT.time.normalizeTime(text, [], now);
    return normalized && normalized.date ? normalized.display : text;
  }

  function hasValue(value) {
    if (value === null || value === undefined) return false;
    if (typeof value === 'string') return value.trim() !== '';
    return true;
  }

  /** 里程碑 -> 中文货态（Go 版 icargoShipmentStatus）。 */
  function shipmentStatus(milestones) {
    const items = asList(milestones);
    if (!items.length) return '';
    const done = new Set();
    for (const item of items) {
      const object = asMap(item);
      if (!isDone(object.status)) continue;
      done.add(str(object.milestone).toUpperCase());
    }
    for (const name of MILESTONE_ORDER) {
      if (done.has(name)) return MILESTONE_LABELS[name];
    }
    return '待运输';
  }

  /** Go 版 icargoIsDone：只有明确的「未开始」状态算没做。 */
  function isDone(status) {
    const text = str(status).toLowerCase();
    if (!text) return false;
    switch (text) {
      case 'to do':
      case 'todo':
      case 'pending':
      case 'not started':
      case 'n/a':
        return false;
      default:
        return true;
    }
  }

  /** 展平 split_details 的嵌套 sub_splits（前序，最多 5 层，同 Go 版）。 */
  function flattenSplitDetails(raw) {
    const flat = [];
    const walk = (items, depth) => {
      if (depth > 4) return;
      for (const item of items) {
        const object = asMap(item);
        if (!Object.keys(object).length) continue;
        flat.push(object);
        walk(asList(object.sub_splits), depth + 1);
      }
    };
    walk(asList(raw), 0);
    return flat;
  }

  /** 航段航班号：优先实际执飞（actual_flight_data），否则计划航班。 */
  function flightOf(leg) {
    const actual = asMap(leg.actual_flight_data);
    let carrier = str(actual.carrier_code) || str(leg.carrier_code);
    let number = str(actual.flight_number) || str(leg.flight_number);
    carrier = carrier.trim();
    number = number.trim();
    if (carrier && number) return carrier + number;
    if (number) return number;
    return carrier;
  }

  /**
   * 取该批的起飞/到达时间：实际 > 预计 > 计划（同 Go 版 pickLegTime）。
   * @param {object[]} legs 已展平的航段
   * @param {'dep'|'arr'} kind
   * @returns {{value: any, kind: string}}
   */
  function pickLegTime(legs, kind) {
    const allowed = kind === 'arr' ? ARR_MILESTONES : DEP_MILESTONES;
    let bestRank = 99;
    let bestValue = null;
    let bestPostfix = '';

    for (const leg of legs) {
      const milestone = str(leg.milestone_status).toUpperCase();
      if (!allowed.includes(milestone)) continue;

      const actual = asMap(leg.actual_flight_data);
      let value = actual.milestone_time;
      if (!hasValue(value)) value = leg.milestone_time;
      if (!hasValue(value)) continue;

      const postfix = str(leg.milestone_time_postfix).toUpperCase();
      const rank = Object.prototype.hasOwnProperty.call(POSTFIX_RANK, postfix) ? POSTFIX_RANK[postfix] : 9;
      if (rank < bestRank) {
        bestRank = rank;
        bestValue = value;
        bestPostfix = postfix;
      }
    }

    if (bestValue === null) return { value: '', kind: '' };
    return { value: bestValue, kind: POSTFIX_KIND[bestPostfix] || '' };
  }

  /** 去重保序（Go 版 dedupeStrings）。 */
  function dedupe(values) {
    const result = [];
    for (const value of values) {
      if (!value || result.includes(value)) continue;
      result.push(value);
    }
    return result;
  }

  /**
   * 把 GraphQL 响应归成 { shipments, splits }。
   *
   * 支持这些输入形态（单测与 run() 都用）：
   *   1. { data: { GetShipmentsByAwbs: [...], GetShipmentSplitsByAwb: [...] } }  // 两个响应合并
   *   2. { GetShipmentsByAwbs: [...], GetShipmentSplitsByAwb: [...] }            // 裸 data
   *   3. { shipments: [...], splits: [...] }                                      // 显式命名
   *   4. [...]                                                                    // 只给 shipments
   */
  function normalizePayload(payload) {
    if (Array.isArray(payload)) return { shipments: payload, splits: [] };
    const root = asMap(payload);
    const data = Object.keys(asMap(root.data)).length ? asMap(root.data) : root;
    return {
      shipments: firstList(
        data.GetShipmentsByAwbs, data.getShipmentsByAwbs,
        data.shipments, data.shipment, data.trackingItems,
      ),
      splits: firstList(
        data.GetShipmentSplitsByAwb, data.getShipmentSplitsByAwb,
        data.splits, data.splitDetails,
      ),
    };
  }

  /** 取第一个「列表或单对象」候选，统一成数组。 */
  function firstList(...candidates) {
    for (const candidate of candidates) {
      if (Array.isArray(candidate)) return candidate;
      if (candidate && typeof candidate === 'object') return [candidate];
    }
    return [];
  }

  // ---------------------------------------------------------------------------
  // 解析：GraphQL 响应 -> 记录数组（每批一行）
  // ---------------------------------------------------------------------------

  /**
   * @param {object|object[]} payload GraphQL 响应 JSON（见 normalizePayload 支持的形态）
   * @param {Date} [now] 参照时间（单测用）
   * @returns {object[]} 经 AT.records.make 归一化的记录
   */
  function parse(payload, now = new Date()) {
    const { shipments, splits } = normalizePayload(payload);
    if (!shipments.length) return [];

    const shipment = asMap(shipments[0]);
    if (!Object.keys(shipment).length) return [];

    const origin = str(shipment.origin_airport_code).toUpperCase();
    const destination = str(shipment.destination_airport_code).toUpperCase();
    const pieces = AT.records.toInt(shipment.pieces);
    const status = shipmentStatus(shipment.milestones);

    const departure = formatTime(shipment.departure_time, now);
    const arrival = formatTime(shipment.arrival_time, now);
    // 没有时间就不标类型：避免出现「落地时间空着却写计划」的误导（同 Go 版）
    const arrivalKind = arrival
      ? (POSTFIX_KIND[str(shipment.arrival_time_postfix).toUpperCase()] || '')
      : '';

    // 没有拆分明细 -> 整票一行
    if (!splits.length) {
      return [AT.records.make({
        flight_no: '',
        origin,
        destination,
        pieces,
        departure_time: departure,
        arrival_time: arrival,
        arrival_kind: arrivalKind,
        status,
        batch_label: '',
      }, now)];
    }

    const total = splits.length;
    const records = [];

    splits.forEach((rawSplit, index) => {
      const split = asMap(rawSplit);
      if (!Object.keys(split).length) return;

      const legs = flattenSplitDetails(split.split_details);
      const flights = dedupe(legs.map(flightOf)).join('/');

      const departureLeg = pickLegTime(legs, 'dep');
      const arrivalLeg = pickLegTime(legs, 'arr');

      let legOrigin = origin;
      const firstOrigin = legs.length ? str(legs[0].origin_airport_code) : '';
      if (firstOrigin) legOrigin = firstOrigin;

      const departureText = formatTime(departureLeg.value, now) || departure;
      const arrivalText = formatTime(arrivalLeg.value, now) || arrival;
      const kind = arrivalLeg.kind || arrivalKind;

      let splitPieces = AT.records.toInt(split.pieces);
      if (splitPieces === null) splitPieces = pieces;

      records.push(AT.records.make({
        flight_no: flights,
        origin: legOrigin,
        destination,
        pieces: splitPieces,
        departure_time: departureText,
        arrival_time: arrivalText,
        arrival_kind: kind,
        status,
        batch_label: total > 1 ? `${index + 1}/${total}` : '',
      }, now));
    });

    return records;
  }

  // ---------------------------------------------------------------------------
  // HTTP：匿名登录（必要时拿 bearer）+ 两个 GraphQL 查询
  // ---------------------------------------------------------------------------

  function tokenCache() {
    return (globalThis.__AT_ICARGO_TOKENS ||= {});
  }

  /** 站点选择：按运单前缀（098 与 205 共用本脚本）。 */
  function siteFor(ctx) {
    const prefix = str(ctx.prefix).toUpperCase();
    if (SITES[prefix]) return SITES[prefix];
    const code = str(ctx.code).toUpperCase();
    return SITES[code] || SITES['205'];
  }

  /**
   * 页面里已有的 id_token（iCargo 前端把匿名令牌放在 Web Storage）。
   * 具体键名未核实，属尽力而为：只认 JWT 形状（a.b.c）；取不到就走匿名登录。
   */
  function readPageToken() {
    const KEYS = ['id_token', 'idToken', 'access_token', 'accessToken'];
    for (const name of ['localStorage', 'sessionStorage']) {
      try {
        const area = globalThis[name];
        if (!area) continue;
        for (const key of KEYS) {
          const value = area.getItem(key);
          if (value && String(value).split('.').length === 3) return String(value);
        }
      } catch {
        /* 隐私模式 / 存储被禁用时忽略 */
      }
    }
    return '';
  }

  /**
   * 匿名登录换 id_token（10 分钟内复用）。
   * bearer 站点优先用页面自己的令牌，否则按 Go 版流程匿名登录。
   */
  async function login(ctx, site, force = false) {
    const tokens = tokenCache();
    const cached = tokens[site.gateway];
    if (!force && cached && Date.now() - cached.at < TOKEN_TTL_MS) return cached.token;

    if (!force && site.bearer) {
      const pageToken = readPageToken();
      if (pageToken) {
        tokens[site.gateway] = { token: pageToken, at: Date.now() };
        return pageToken;
      }
    }

    const data = await graphql(ctx, site, {
      operation: 'loginAsAnonymousUser',
      variables: {},
      query: LOGIN_MUTATION,
      token: '',
    });
    const anonymous = asMap(data.loginAsAnonymousUser);
    const token = str(asMap(anonymous.security).id_token);
    tokens[site.gateway] = { token, at: Date.now() };
    return token;
  }

  /**
   * 发一个 GraphQL 请求，返回 payload.data。
   * 错误口径与 Go 版 graphql() 对齐：401 / notloggedIn 归为 session（后台会重载重跑），
   * 其余 errors 归为 api。
   */
  async function graphql(ctx, site, options) {
    const { operation, variables, query, token } = options;
    const headers = {
      Accept: 'application/json',
      'Accept-Language': 'en-US,en;q=0.9',
      'Content-Type': 'application/json',
    };
    if (site.bearer && token) headers.Authorization = `Bearer ${token}`;

    const response = await ctx.http.request(site.gateway, {
      method: 'POST',
      json: { operationName: operation, variables: variables || {}, query },
      headers,
      timeout: 25000,
    });

    if (response.status === 401) {
      throw new AT.ATError(
        `${site.label} iCargo 会话已失效（HTTP 401），通常是匿名会话过期，重试即可`,
        { code: 'session' },
      );
    }
    if (response.status >= 400) {
      throw new AT.ATError(`${site.label} iCargo 接口返回 HTTP ${response.status}（${operation}）`, {
        code: 'http',
        rawExcerpt: ctx.http.excerpt(response.text),
      });
    }

    let payload;
    try {
      payload = JSON.parse(response.text);
    } catch {
      throw new AT.ATError(`${site.label} iCargo 接口返回了非 JSON 内容（${operation}）`, {
        code: 'bad-json',
        rawExcerpt: ctx.http.excerpt(response.text),
      });
    }

    const errors = asList(payload?.errors);
    if (errors.length) {
      const message = graphqlErrorMessage(errors);
      if (/not\s*logged\s*in|notloggedin|unauthor|invalid.?token|jwt/i.test(message)) {
        throw new AT.ATError(
          `${site.label} iCargo 匿名会话不可用（${message}），通常是查询过于频繁被站方限流，稍后重试即可`,
          { code: 'session' },
        );
      }
      throw new AT.ATError(`${site.label} iCargo 接口错误：${message}`, { code: 'api' });
    }

    return asMap(payload?.data);
  }

  function graphqlErrorMessage(errors) {
    const first = errors[0];
    if (first && typeof first === 'object') return str(first.message) || '未知错误';
    return str(first) || '未知错误';
  }

  /** 并发发两个查询；按 operation 认领结果（不能按到达顺序套，同 Go 版 pairICargoResults）。 */
  async function requestBoth(ctx, site, number, token) {
    const [shipmentData, splitData] = await Promise.all([
      graphql(ctx, site, {
        operation: 'GetShipmentsByAwbs',
        variables: { shipmentNumbers: [number] },
        query: SHIPMENTS_QUERY,
        token,
      }),
      graphql(ctx, site, {
        operation: 'GetShipmentSplitsByAwb',
        variables: { shipmentNumber: number },
        query: SPLITS_QUERY,
        token,
      }),
    ]);
    return {
      shipments: asList(shipmentData.GetShipmentsByAwbs),
      splits: asList(splitData.GetShipmentSplitsByAwb),
    };
  }

  // ---------------------------------------------------------------------------
  // 注册（205 全日空 + 098 印度航空共用）
  // ---------------------------------------------------------------------------

  globalThis.__AT_REGISTER({
    code: '205',
    codes: ['098'],
    name: '全日空货运 ANA Cargo',
    page: 'https://www.anacargo.jp/en/int/',
    timeout: 60000,
    parse,
    async run(ctx) {
      const site = siteFor(ctx);
      // 网关的运单号不带横线：205/098 + 8 位序号（同 Go 版 prefix+serial）
      const number = `${ctx.prefix}${ctx.serial}`;
      if (str(number).length < 11) {
        throw new AT.ATError(`运单号不完整（${ctx.awb || number}），无法提交${site.label}查询`, { code: 'awb' });
      }
      ctx.report(`提交${site.label} iCargo 查询：${number}`);

      let result = { shipments: [], splits: [] };
      for (let attempt = 0; attempt < 2; attempt += 1) {
        if (attempt > 0) {
          // 刚建立的匿名会话偶发返回空列表 / notloggedIn：清令牌重登再查一次（同 Go 版）
          await AT.sleep(1000);
        }
        try {
          const token = await login(ctx, site, attempt > 0);
          result = await requestBoth(ctx, site, number, token);
        } catch (error) {
          if (attempt === 0 && error && error.code === 'session') continue;
          throw error;
        }
        if (result.shipments.length) break;
      }

      if (!result.shipments.length) {
        throw new AT.ATError(
          `${site.label}未查询到运单 ${number} 的追踪信息（iCargo 返回空列表）`,
          { code: 'not-found' },
        );
      }

      ctx.report('已取回 iCargo 追踪数据，正在解析');
      const records = parse({ shipments: result.shipments, splits: result.splits });
      if (!records.length) {
        throw new AT.ATError(`${site.label}运单 ${number} 没有航班段数据`, { code: 'empty' });
      }
      ctx.report(`已解析 ${records.length} 条航班信息`);
      return { records, url: site.portal };
    },
  });
})();