# 清关落地工作台 · Web（内置）

当前唯一的工作台前端：使用**原生 HTML/CSS/JS**，通过 `go:embed` 打进后端二进制，
运行时不需要 Node、npm、Vite 或 Nginx。

![工作台](docs/web-preview-dashboard.png)

![提单详情抽屉](docs/web-preview-drawer.png)

## 1. 入口与路由

| 地址 | 说明 |
| --- | --- |
| `GET /` | 工作台单页（hash 路由，深链可直接分享） |
| `GET /assets/*` | 页面自带的 JS/CSS（文件名不带 hash，统一 `no-cache`） |

局域网同事访问时，后端需监听 `0.0.0.0`（`start.bat` 已默认），
然后用 `http://<本机局域网IP>:8771/` 打开；页面与 `/api` 同源，不需要改 CORS。

页内路由：

- `#/dashboard` 工作台：KPI、搜索/筛选、跟踪列表、分页、右侧详情抽屉；
- `#/query` 实时查询：单票实时 / 多票批量轮询，结果可导出 Excel；
- `#/notify` 通知设置：webhook、通知记录、消息预览；
- `#/settings` 设置：令牌、后端状态、快捷键。

## 2. 文件结构

```
internal/webui/
├─ embed.go                 go:embed、静态路由、CSP/安全头、SPA 回退
├─ embed_test.go            嵌入资源/404/SPA/HEAD/越界测试
├─ tests/format.test.mjs    纯函数单测（node --test，不用 npm）
└─ static/
   ├─ index.html            外壳 + 内联 SVG 图标（无外部图标库）
   └─ assets/
      ├─ app.css            主题、布局、表格、抽屉、Toast、响应式
      ├─ app.js             启动/连接、hash 路由、侧栏/顶栏、快捷键、20 秒刷新
      ├─ core.js            状态、API 客户端、Toast/横幅/确认框/右键菜单
      ├─ dashboard.js       工作台页 + 详情抽屉 + 新增/导入
      ├─ query.js           实时查询页
      ├─ listview.js        工作台与实时查询共用的「提单列表」列与单元格渲染
      ├─ notify.js          通知设置页
      ├─ settings.js        设置页
      └─ format.js          纯展示/解析函数（可单测，含实时查询的按票汇总）
```

没有构建步骤：浏览器直接加载 ES Module，模块之间用原生 `import` 关联。

## 3. 设计与交互

- 视觉：深蓝侧栏 `#0b1424 → #0f1c31`、浅灰页面 `#f3f5fa`、白色 14px 圆角卡片、
  蓝色 `#2563eb` 主操作、600px 右侧抽屉。
- 交互：KPI 可点筛选、搜索/筛选重置页码、点行开抽屉、右键菜单、分页与每页条数、
  20 秒自动刷新、`Alt+1…4`（浏览器不允许网页占用 `Ctrl+1…4`）/ `Ctrl+F` / `Ctrl+R` / `F5` /
  `Ctrl+Shift+C` / `Esc`。
- 跟踪列表支持**按当前搜索/筛选条件导出 Excel**（`/api/workbench/shipments/export`，
  导出全部命中项而不是当前页，上限 10000 条，文件名与导出条件由后端给出）；
  表格里「最新落地」按「实际 > 预计 > 计划」给展示值，另有「实际落地 / 预计落地 / 计划落地」三列分口径。
- 实时查询页的「导出 Excel」导出的是**屏幕上这份查询结果**（`POST /api/export`）：
  后端不重新查航司，只把传过去的票渲染成 Excel；版式与工作台导出**完全相同**
  （同一个 `excel.BuildTrackingWorkbook`，21 列 + 两个 sheet），两份文件可以直接拼；
  已经在跟踪表里的票还会补上跟踪状态、备注、加入时间与下次查询。
- 工作台「跟踪提单」和实时查询「查询结果」用同一套列表：列、列序、口径都由
  `listview.js` 的 `LIST_COLUMNS` / `listCellsHtml` 定义（工作台多一列勾选），
  所以同一票在两处显示一致。航班号 / 起飞站 / 目的站 / 起飞时间四列两边都保留：
  实时查询直接用每票汇总的字段，工作台按批次汇总（`format.js` 的 `flightInfo`，
  口径同后端导出：航班按批次顺序去重、起飞站取第一趟、目的站取最后一趟），
  提单号悬停仍会列出每趟明细。
- 实时查询的结果按票汇总（`format.js` 的 `groupQueryRows`，口径同后端 `store.summarizeResults`）：
  状态取最后一条成功记录、最新落地按「实际 > 预计 > 计划」、件数为成功记录合计、
  有失败记录就是「异常」。页面表格和导出都用这份汇总，不会出现两处不一致。
- 落地时间显示口径：没有实际落地时间时显示预计（再没有显示计划），单元格带「预计 / 计划」小标签与
  tooltip 说明，详情抽屉顶部也会提示「实际落地时间未出」。所有航司统一按此规则。
- 分批提单的详情抽屉里有「清关邮件」按钮（列表右键菜单也有入口）：按批次数据生成中/英文邮件
  （首批件数与到达时间、剩余件数与预计到达），弹窗里可直接改，再分别复制主题和正文发给清关行；
  航司还没给出的字段用 `____` 占位。模板生成是纯前端函数（`format.js` 的 `splitMail`），可单测。
- 跟踪列表每行带勾选框（表头可全选本页），勾选后点「清除所选」批量删除跟踪，
  会二次确认；清除只影响跟踪列表与其通知记录。勾选只作用于当前页，
  切换分页、筛选、搜索或离开页面时自动清空。
- 数据：全部走 `/api/workbench/*` 和 `/api/query`、`/api/batch`。
- 托管：页面由后端同源托管，**不需要填后端地址**；只保留工作台令牌。
- 令牌保存在浏览器 `localStorage`。
- 设置页和登录页的工作台令牌明文显示、可一键复制：把同一个令牌发给同事，
  对方在登录页填入即可进入工作台。
- 首次打开若 `/api/workbench/*` 返回 401，会先显示令牌连接页，而不是工作台。

## 4. 状态与更新方式

- 所有页面共享 `core.js` 里的 `state`；接口调用集中在 `api`。
- 页面挂载时渲染一次，数据变化时只更新局部 DOM（表格、分页、KPI、抽屉），
  避免搜索框/输入框在轮询刷新时丢失焦点。
- 事件用 `data-action` 做全局委托；各页面在 `core.js` 的 `actions` 表里注册处理器。
- 确认框/大图/右键菜单都挂到 `document.body`，层级高于抽屉。
- 详情抽屉重新渲染时保留 `scrollTop`；切换提单会清掉上一票的数据，避免串号。

## 5. 安全

`embed.go` 设置了：

- `Content-Security-Policy`：只允许同源脚本/样式、同源 `connect-src`、`img-src 'self' data: blob:`；
- `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: same-origin`；
- 未知 `/api/*` 返回 JSON 404，不把首页当接口返回；
- 带扩展名但缺失的静态资源返回 404，不回退 `index.html`；
- 所有接口数据进入 DOM 前都经过 `esc()`，URL 只允许 http/https 或同源相对路径。

## 6. 开发与验证

修改 `static/` 后需要重新编译（`go:embed` 是编译期嵌入），没有前端热更新：

```powershell
go run ./cmd/arrival-tracker
go test ./internal/webui
node --test internal/webui/tests/format.test.mjs
```

浏览器冒烟（本机 Chrome/Edge，CDP，无 puppeteer）：

```powershell
# 旧版查询页的通用冒烟脚本也能验证新页面能渲染
node web/scripts/ui-smoke.mjs "http://127.0.0.1:8771/" --expect "跟踪提单"
```

离线自检后端（演示航司）：

```powershell
$env:AIRLINES_FILE = "config/airlines.demo.json"
$env:CAPTURE_ENABLED = "0"
$env:TRACKING_INTERVAL = "1"
go run ./cmd/arrival-tracker
# 打开 http://127.0.0.1:8771/，新增 888-12345678 / 777-87654321 观察列表与详情
```

## 7. 加一个页面

1. 新建 `static/assets/xxx.js`，导出 `mount(host)`，按需导出 `load/refresh/unmount/onKey`；
2. 在 `app.js` 的 `PAGES` 里登记标题、副标题和挂载函数，并在 `PAGE_IDS` 加路由名；
3. 在 `index.html` 的侧栏加一个 `data-action="nav" data-page="xxx"` 的按钮；
4. 需要接口时在 `core.js` 的 `api` 里加方法，数据字段与 [docs/工作台接口.md](../../docs/工作台接口.md) 保持一致。

## 8. 已知边界

- 浏览器端没有“关闭窗口即退出”的概念；轮询和通知都在后端，关掉页面不影响。
- 导出 Excel 在后端生成：单次最多 10000 条，超过会提示先缩小搜索/筛选条件；
  导出的是**当前条件命中的全部提单**（不是当前页），文件名与「导出说明」sheet 由后端给出。
- 实时查询的结果只在前端内存里：刷新/离开页面就没了，需要留档要先点「导出 Excel」
  （后端不保存这份结果，导出也只生成文件、不再查一次航司）。导出是**一票一行**，
  与工作台导出的列完全相同，直接和跟踪导出拼在一张表里也能读。
- 勾选清除只作用于当前页：切换分页/筛选/搜索或离开工作台会清空勾选，避免误删看不见的行。
- 旧版 React 查询页（原 `/classic/`）已移除，访问会明确返回 404；浏览器端的补充能力由 `extension/` 插件提供。
- 浏览器类航司查询仍依赖服务器上的 Chrome/Chromium，Web 端不参与抓取。
- 令牌输入后不会在多个浏览器间同步；换浏览器需要重新输入。
