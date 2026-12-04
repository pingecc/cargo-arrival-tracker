// 航司目录：后台、面板、权限列表的唯一事实来源。
//
// 每家航司一行：
//   code         运单号前缀（3 位）
//   page         查询时打开的追踪页（真实浏览器里跑，带用户 Cookie）
//   script       注入到该页面的适配器脚本
//   timeout      单票查询超时（毫秒）
//   interactive  需要人工处理（验证码 / 滑块），查询时会弹出窗口并提示
//   reloadEachRun 每次查询前是否重新加载页面（SPA 站点建议 true，接口型建议 false）
//
// 新增航司：在这里加一行 + 在 src/page/airlines/ 下加脚本 + 在 manifest.json
// 里补 host_permissions，然后在 panel 的「设置」里刷新即可。

export const AIRLINES = [
  {
    code: '160',
    name: '国泰货运 Cathay Cargo',
    page: 'https://www.cathaycargo.com/en-us/track-and-trace.html',
    script: 'src/page/airlines/160-cathay.js',
    timeout: 120000,
    reloadEachRun: true,
    notes: '页面自动填单 + 站内 tracking 接口',
  },
  {
    code: '180',
    name: '大韩航空货运 Korean Air Cargo',
    page: 'https://cargo.koreanair.com/en/tracking',
    script: 'src/page/airlines/180-koreanair.js',
    timeout: 60000,
    reloadEachRun: false,
    notes: 'Drupal 游客会话 + trackawb JSON 接口（站方有频控，串行查询）',
  },
  {
    code: '297',
    name: '中华航空货运 China Airlines Cargo',
    page: 'https://icargowebportal.china-airlines.com/icargoneoportal/app/#/app',
    script: 'src/page/airlines/297-chinaairlines.js',
    timeout: 60000,
    reloadEachRun: true,
    notes: 'iCargo GraphQL 门户',
  },
  {
    code: '695',
    name: '长荣航空货运 EVA Air Cargo',
    page: 'https://www.brcargo.com/NEC_WEB/Tracking/QuickTracking/Index',
    script: 'src/page/airlines/695-evaair.js',
    timeout: 60000,
    reloadEachRun: true,
    notes: 'ASP.NET 会话 + QuickTrackingGet',
  },
  {
    code: '205',
    name: '全日空货运 ANA Cargo',
    page: 'https://prd.intcgo.ana.co.jp/icargoneoportal/app/',
    script: 'src/page/airlines/205-icargo.js',
    timeout: 60000,
    reloadEachRun: true,
    notes: 'iCargo GraphQL 门户（与网关同源，Cookie 才拿得到）',
  },
  {
    code: '098',
    name: '印度航空货运 Air India Cargo',
    page: 'https://aicargoportal.airindia.com/icargoneoportal/app/main/',
    script: 'src/page/airlines/205-icargo.js',
    timeout: 60000,
    reloadEachRun: true,
    notes: 'iCargo GraphQL 门户（与 205 共用适配器）',
  },
  {
    code: '369',
    name: '云途物流 YunExpress',
    page: 'https://track.yunfreight.com/',
    script: 'src/page/airlines/369-yunfreight.js',
    timeout: 40000,
    reloadEachRun: false,
    notes: '公开 JSON 接口',
  },
  {
    code: '489',
    name: 'Cargojet 货运航空',
    page: 'https://km.cargojet.com/ords/f?p=102:857:0::NO:::&tz=8:00',
    script: 'src/page/airlines/489-cargojet.js',
    timeout: 60000,
    reloadEachRun: true,
    notes: 'Oracle APEX 表单（会话 + p_json）',
  },
  {
    code: '731',
    name: '厦门航空货运 Xiamen Air Cargo',
    page: 'https://cargo.xiamenair.com/Cargo/DF/QuerySearch.html',
    script: 'src/page/airlines/731-xiamenair.js',
    timeout: 45000,
    reloadEachRun: false,
    notes: 'JSON 接口 + 温哥华时间换算',
  },
  {
    code: '125',
    name: 'IAG Cargo 英航货运',
    page: 'https://ui.tracking.iagcargo.com/',
    script: 'src/page/airlines/125-iag.js',
    timeout: 30000,
    reloadEachRun: false,
    notes: '公开 JSON 接口（单次请求）',
  },
  {
    code: '838',
    name: '西捷货运 WestJet Cargo',
    page: 'https://westjet.smartkargo.com/FrmAWBTracking.aspx',
    script: 'src/page/airlines/838-westjet.js',
    timeout: 60000,
    reloadEachRun: true,
    notes: 'ASP.NET WebForms 服务端渲染',
  },
  {
    code: '112',
    name: '中国东方航空 China Eastern Cargo',
    page: 'http://cargo2.ceair.com/mu/Service/getawbinfo.aspx?strCul=zh-CN',
    script: 'src/page/airlines/112-ceair.js',
    timeout: 300000,
    interactive: true,
    reloadEachRun: true,
    notes: 'GBK 老站点 + 图形验证码：插件会弹出窗口，由你输入验证码后自动继续',
  },
  {
    code: '784',
    name: '中国南方航空 China Southern Cargo',
    page: 'https://tang.csair.com/EN/WebFace/Tang.WebFace.Cargo/AgentAwbBrower.aspx',
    script: 'src/page/airlines/784-csair.js',
    timeout: 300000,
    interactive: true,
    reloadEachRun: true,
    notes: '滑块校验 + WebForms 回传：插件先尝试自动拖动，失败时请你手动完成',
  },
  {
    code: '014',
    name: '加拿大航空货运 Air Canada Cargo',
    page: 'https://www.aircanada.com/cargo/tracking',
    script: 'src/page/airlines/014-aircanada.js',
    timeout: 150000,
    reloadEachRun: true,
    notes: 'Angular 页面 + 站内 tracking 网关',
  },
  {
    code: '071',
    name: '埃塞俄比亚航空货运 Ethiopian Cargo',
    page: 'https://cargo.ethiopianairlines.com/my-cargo/track-your-shipment?awbnumber={awb}',
    script: 'src/page/airlines/071-ethiopian.js',
    timeout: 60000,
    reloadEachRun: false,
    notes: '服务端渲染，打开带 ?awbnumber= 的地址即可',
  },
  {
    code: '079',
    name: '菲律宾航空货运 Philippine Airlines Cargo',
    page: 'https://cargo.pal.com.ph/HtmlFiles/AWBTracking/AWBTracking.html',
    script: 'src/page/airlines/079-pal.js',
    timeout: 45000,
    reloadEachRun: false,
    notes: 'WCF JSON 接口',
  },
  {
    code: '999',
    name: '中国国际货运航空 Air China Cargo',
    page: 'https://www.airchinacargo.com/cargo_en/gzcx/hkyd/list/index_pc.html',
    script: 'src/page/airlines/999-airchina.js',
    timeout: 300000,
    interactive: true,
    reloadEachRun: true,
    notes: '图形验证码：插件会弹出窗口，由你输入验证码后自动继续',
  },
  {
    code: '932',
    name: '维珍大西洋货运 Virgin Atlantic Cargo',
    page: 'https://myvs.virginatlanticcargo.com/app/offerandorder/#/shipments/list?type=D&values={code}{serial}',
    script: 'src/page/airlines/932-virgin.js',
    timeout: 180000,
    reloadEachRun: true,
    notes: 'Angular 单页应用，需要展开 Tracking Details',
  },
  {
    code: '235',
    name: '土耳其航空货运 Turkish Cargo',
    page: 'https://www.turkishcargo.com/en/cargo-tracking?awbPrefix={code}&awbNumber={serial}',
    script: 'src/page/airlines/235-turkish.js',
    timeout: 240000,
    interactive: true,
    reloadEachRun: false,
    notes: 'PerimeterX 人机校验：首次需要你在弹出的页面里按住验证，通过后同浏览器后续直连',
  },
  {
    code: '086',
    name: '新西兰航空货运 Air New Zealand Cargo',
    page: 'https://www.airnewzealandcargo.com/self-service/track-and-trace',
    script: 'src/page/airlines/086-airnz.js',
    timeout: 120000,
    reloadEachRun: true,
    notes: '自助追踪页',
  },
];

/** 展开 codes 别名后的前缀 -> 航司映射。 */
export const AIRLINE_BY_CODE = (() => {
  const map = new Map();
  for (const airline of AIRLINES) {
    map.set(airline.code, airline);
    for (const alias of airline.codes ?? []) map.set(alias, airline);
  }
  return map;
})();

export function airlineForAWB(awb) {
  const code = String(awb ?? '').slice(0, 3);
  return AIRLINE_BY_CODE.get(code) ?? null;
}

/** 航司脚本的加载清单（去重后按顺序注入）。 */
export function scriptsFor(airline) {
  if (!airline) return [];
  return [
    'src/shared/awb.js',
    'src/shared/time.js',
    'src/page/runtime.js',
    airline.script,
    'src/page/runner.js',
  ];
}

/** manifest.json 的 host_permissions 从这个列表生成（tools 里有一致的校验）。 */
export function hostPermissions() {
  const hosts = new Set();
  for (const airline of AIRLINES) {
    try {
      const url = new URL(airline.page.replace(/\{.*?\}/g, ''));
      hosts.add(`${url.protocol}//${url.hostname}/*`);
    } catch {
      /* 忽略解析失败 */
    }
  }
  hosts.add('https://qyapi.weixin.qq.com/*');
  return [...hosts].sort();
}

/** 面板里展示的「支持的航司」列表。 */
export function supportedAirlines() {
  return AIRLINES.map((airline) => ({
    code: airline.code,
    codes: [airline.code, ...(airline.codes ?? [])],
    name: airline.name,
    interactive: Boolean(airline.interactive),
    notes: airline.notes || '',
  }));
}