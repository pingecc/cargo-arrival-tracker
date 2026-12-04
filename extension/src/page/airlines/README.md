# 航司适配器开发规范

每一家航司一个脚本，放在本目录：`<3 位前缀>-<名字>.js`。
脚本会被注入到**该航司追踪页的真实标签页**里执行，用的是用户自己的浏览器环境
（Cookie、指纹、JS 运行时），所以它能查服务器版查不到的站点，也能顺手截图。

适配器是**普通脚本**（不是 ES Module）：不能 `import`、不能 `export`、不能 `eval`、
不能顶层 `await`。执行结果会通过 `chrome.scripting.executeScript` 结构化克隆回后台，
所以 `run()` 只能返回纯数据（不能返回 DOM、函数、循环引用）。

---

## 1. 文件骨架

```js
// 160 国泰货运 Cathay Cargo。
//
// 站点：https://www.cathaycargo.com/en-us/track-and-trace.html
// 取数：站内 tracking 接口 /tracking，页面先自动填单再读结果。
// 移植自 internal/adapters/cathay.go（保持同样的分批与落地口径）。
(function () {
  'use strict';

  const AT = globalThis.__AT;
  if (!AT) return;

  const PAGE = 'https://www.cathaycargo.com/en-us/track-and-trace.html';

  // 纯解析函数：输入接口 JSON / 提取出来的行，输出记录数组。
  // 必须能脱离 DOM 单独调用，测试会直接用它。
  function parse(payload, now = new Date()) {
    return [{
      flight_no: 'CX357/CX888',
      origin: 'NKG',
      destination: 'YVR',
      pieces: 41,
      departure_time: '2026-11-11 17:24',
      arrival_time: '2026-11-11 21:25',
      arrival_kind: '实际',
      status: '已交付',
      batch_label: '',          // 分批时写 "1/2"
    }];
  }

  globalThis.__AT_REGISTER({
    code: '160',
    name: '国泰货运 Cathay Cargo',
    page: PAGE,
    timeout: 120000,
    parse,                        // 供单测直接调用
    async run(ctx) {
      ctx.report('打开国泰查询页');
      // ... 在页面里填单 / 调接口 ...
      const records = parse(payload).map((record) => ctx.records.make(record));
      return { records, url: ctx.page.url };
    },
  });
})();
```

### 注册字段

| 字段 | 说明 |
| --- | --- |
| `code` / `codes` | 运单前缀；`codes` 用于共用脚本（如 205 全日空 + 098 印度航空） |
| `name` | 展示名（与 `src/background/catalog.js` 保持一致） |
| `page` | 追踪页地址（仅用于文档；实际地址由 catalog 决定） |
| `timeout` | 单票超时（毫秒），与 catalog 里的值一致 |
| `parse` | **必填**：纯解析函数，单测直接调用 |
| `run(ctx)` | 查询流程；成功返回 `{records, url}`，失败抛 `AT.ATError` |

---

## 2. 页面运行时（`ctx` 与 `AT`）

`ctx` 已经把常用能力铺平，等价于 `AT` 的别名：

```js
{
  awb,                 // 规范运单号 160-19553936
  code, prefix, serial,// '160' / '160' / '19553936'
  airline: { code, name },
  timeout, startedAt,
  report(message, level), // 面板与后台都能看到（level: info/warn/human）
  log(...args),
  http, dom, time, awbLib, records, human,
  page: { url, reload(), navigate(url) },  // 别随便 reload：见 §6
}
```

### 2.1 HTTP：`ctx.http`

```js
await ctx.http.request(url, {
  method: 'GET' | 'POST',
  headers: { ... },              // 不要手写 Origin / Referer，浏览器会处理
  json: {...},                   // 自动 JSON.stringify + Content-Type
  form: {...} | URLSearchParams, // 自动 urlencoded
  body: string | Blob,
  timeout: 20000,                // 毫秒
  credentials: 'include',        // 默认 include：带用户 Cookie
  retries: 1,                    // 失败重试次数（默认 0）
  kind: 'text' | 'buffer',
});
// -> { status, ok, text, buffer, url, headers }

await ctx.http.json(url, options);   // 非 2xx / 非 JSON 直接抛 ATError（带 rawExcerpt）
await ctx.http.text(url, options);
await ctx.http.gbText(url, options); // GBK/GB18030 页面 -> { text, status, url }
ctx.http.cookies();                  // document.cookie（拿不到 HttpOnly）
await ctx.http.getCookies(url);      // 后台代读 HttpOnly Cookie（见 §5）
ctx.http.excerpt(text, 500);         // 压缩空白 + 截断，用于错误摘要
```

> 跨域接口也能请求：manifest 里已经为该航司域名申请了 host 权限，浏览器会带上
> 用户 Cookie；但**不要手动设置 `Origin`、`Cookie`、`User-Agent` 这些禁用头**。

### 2.2 DOM：`ctx.dom`

```js
ctx.dom.q(sel, scope?)            // querySelector
ctx.dom.qa(sel, scope?)           // 数组
ctx.dom.text(elOrSel)             // innerText 压缩空白
ctx.dom.texts(sel, scope?)        // 字符串数组
ctx.dom.visible(el)
ctx.dom.fill(sel, value)          // 原生 setter + input/change 事件（React/Vue 可用）
ctx.dom.type(sel, value)          // 逐字输入（需要触发键盘事件的站点）
ctx.dom.click(sel)                // pointerdown/mousedown/pointerup/mouseup/click
ctx.dom.clickText('Tracking Details', { root?, tag?, exact?, avoid?, index? })
ctx.dom.press('Enter', target?)   // 同时触发 form submit
ctx.dom.select(sel, value)        // 下拉框
ctx.dom.check(sel, true)
ctx.dom.waitFor(sel, { timeout, visible })      // 等元素出现
ctx.dom.waitForText('Milestones', { timeout })  // 等文字出现
ctx.dom.waitForGone(sel, { timeout })
ctx.dom.waitStable({ quiet: 800, timeout })     // 等 DOM 安静，比死等秒数稳
ctx.dom.scrollTo(elOrSel)
```

### 2.3 记录：`ctx.records`

```js
ctx.records.make({
  flight_no, origin, destination, pieces,
  departure_time, arrival_time, arrival_kind, status, batch_label, milestones,
})  // 统一清洗：时间去格式化、站名大写、空值转 null、口径兜底推断

ctx.records.table({
  rowSelector: '#table tbody tr',
  columns: { flight_no: 'td:nth-child(1)', arrival_time: 'td:nth-child(5)' },
  take: 'all' | 'first' | 'last' | 'max_arrival',
  post: (record, row) => ({ ... }),   // 可选，补充/纠正字段
});
```

### 2.4 时间：`ctx.time`

```js
ctx.time.normalizeTime('13NOV2026 14:05')  // -> { display:'2026-11-13 14:05', date }
ctx.time.normalizeTimeText(text, ['02 Jan 2006 15:04'])  // 额外格式（Go layout 或 strptime）
```
**一律用 `make()` / `normalizeTime` 处理时间**，不要自己切片拼接；航司页面上的写法
五花八门（`13NOV2026 14:05`、`28 Oct 26 20:30`、`202611131405`、`14:05`）。

### 2.5 其它

```js
AT.ATError(message, { code, rawExcerpt, retryable })  // 业务错误
AT.withTimeout(promise, ms, '操作')                    // 额外超时保护
await AT.sleep(500)
ctx.airline.name
```

---

## 3. 记录口径（必须与 Go 版一致）

| 字段 | 规则 |
| --- | --- |
| `flight_no` | 多程用 `/` 连接，如 `KE8314/KE0077` |
| `origin` / `destination` | 三字码，大写 |
| `pieces` | 该批次件数（整数）或 `null` |
| `departure_time` | 该批**第一程**起飞时间，`YYYY-MM-DD HH:MM` |
| `arrival_time` | 该批**最后一程**到达时间，`YYYY-MM-DD HH:MM` |
| `arrival_kind` | `实际` / `预计` / `计划`；优先级 实际 > 预计 > 计划 |
| `status` | 航司页面上的中文状态（已落地 / 运输中 / 已交付…） |
| `batch_label` | 分批写 `1/2`、`2/2`；整票留空 |
| `milestones` | 仅东航 112 / 南航 784 需要（其余不要返回） |

**分批判定**（与 Go 版一一对应，见 `README.md` §3.2）：

| 航司 | 依据 |
| --- | --- |
| 160 国泰 | 同一航段多条 `bookingStatuses` |
| 180 大韩 | 多个 `routeNo`，或同一航段多条航班段 |
| 297 / 205 / 098 | 站方 `split_number` + `sub_splits` |
| 695 / 932 | 多段都到达最终目的站（每段一批） |
| 999 | `cargoDetails` 每行件数分组 |
| 784 | 结果表 Piece/Weight 列分组 |
| 112 | 详细状态表件数/重量分组；节点件数不足时补「待运」批 |
| 014 | 网关返回多段 |

**不要谎报分批**：没有依据就返回整票一行。

---

## 4. 错误约定

抛出 `AT.ATError(message, { code })`，`code` 会影响后台行为：

| code | 场景 | 后台行为 |
| --- | --- | --- |
| `session` | 会话失效 / 需要重新打开页面 | 自动重新加载页面并**再跑一次** |
| `not-found` | 站点明确说查不到该运单 | 直接记失败，不重试 |
| `empty` | 页面有结果但没有时间字段 | 直接记失败 |
| `timeout` | 自己判定的超时 | 直接记失败 |
| `http` / `bad-json` | 接口异常 | 直接记失败 |
| 其它 | 解析/未知异常 | 直接记失败 |

错误信息要写给单证员看：说明是哪家航司、什么原因、能不能重试。
例如：`大韩航空会话已失效（ESC401），通常是访问过于频繁被站方风控，稍后重试即可`。

---

## 5. 会话 / HttpOnly Cookie

大韩航空这类站点把游客令牌放在 **HttpOnly Cookie** 里，`document.cookie` 读不到：

```js
const cookies = await ctx.http.getCookies(location.href);
const token = cookies.Authorization;
if (!token) throw new AT.ATError('页面会话未就绪', { code: 'session' });
```

需要 `session_id` 这类页面内嵌配置时，从 HTML 里正则提取（见 `180-koreanair.js`）。

---

## 6. 不要自己刷新页面

`location.reload()` / `location.href = ...` 会让当前脚本上下文直接销毁，`run()` 的
Promise 永远不 resolve。需要换页面 / 刷新会话时，抛 `code: 'session'` 交给后台处理
（后台会 reload 标签页并重跑一次）。

---

## 7. 需要人工的站点（验证码 / 滑块）

东航 112、国航 999、南航 784 需要人工过验证：

```js
ctx.human.needed('请在东航页面输入验证码，插件会自动继续');
// 后台会把查询窗口切到前台并给你提示；接下来等结果出现：
const table = await ctx.dom.waitFor('#resultTable', { timeout: 240000 });
```

- 先在页面里把运单号填好、点查询，再调 `human.needed`；
- 用 `waitFor` 等结果表格出现，超时抛 `ATError`；
- 结束时（成功或失败）运行时会自动 `human.done()`；
- 千万不要在适配器里弹 alert / 打开新窗口。

---

## 8. 单测要求

每个适配器都要有 `extension/tests/adapters/<code>.test.mjs`：

```js
import test from 'node:test';
import assert from 'node:assert/strict';
import { loadAdapter } from './harness.mjs';

const { parse } = await loadAdapter('../../src/page/airlines/125-iag.js', '125');

test('IAG 解析里程碑', () => {
  const records = parse(fixture, new Date('2026-01-01T00:00:00'));
  assert.equal(records[0].arrival_time, '2026-11-13 14:05');
});
```

`harness.mjs` 会先加载 `src/shared/awb.js`、`src/shared/time.js`、`src/page/runtime.js`，
所以你拿到的是**和浏览器里完全一样的 `records.make` / `time.normalizeTime`**。

测试数据优先从 Go 版测试文件里抄真实报文片段（`internal/adapters/*_test.go` 里的大段
JSON 常量），保证口径与后端一致。

---

## 9. 参考实现

| 文件 | 说明 |
| --- | --- |
| `125-iag.js` | 最简单：单次 JSON 接口 + 里程碑解析 |
| `180-koreanair.js` | 会话型接口：读内嵌配置 + HttpOnly Cookie + 分批拆行 + 紧凑日期 |

## 10. 新增一家航司的完整步骤

1. 写 `src/page/airlines/<code>-<name>.js`（本规范）；
2. 在 `src/background/catalog.js` 加一行（code / name / page / script / timeout / interactive）；
3. 在 `manifest.json` 的 `host_permissions` 补上该航司的域名（含它调用的接口域名）；
4. 写 `tests/adapters/<code>.test.mjs`，`node --test` 必须通过；
5. 在面板「设置 → 航司支持」里确认开关出现；
6. 用真实运单在面板「实时查询」里跑一次，确认落地时间与来源页面一致。