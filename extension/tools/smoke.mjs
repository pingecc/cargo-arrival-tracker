/**
 * 冒烟检查：真后端 + 真插件。
 *
 * 默认会自己拉起一个「离线演示航司」的 Go 后端（config/airlines.demo.json，
 * 不联网），然后在 Edge/Chrome 里加载扩展，走完整链路：
 *
 *   连接后端 -> 渲染面板 -> 新增提单 -> 后端查询（演示航司）-> 命中落地时间
 *   -> 导入 Excel（后端解析）-> 搜索/抽屉/四个页面
 *
 * 用法：
 *   node tools/smoke.mjs [--backend http://127.0.0.1:8771 --token xxx]
 *                        [--shots 目录] [--keep] [--headed]
 *
 * 退出码：0 通过，1 失败，2 环境不满足。
 */
import { spawn } from 'node:child_process';
import { mkdir, rm, writeFile, readFile } from 'node:fs/promises';
import { existsSync, statSync, readdirSync } from 'node:fs';
import { join, resolve, dirname } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const extensionDir = resolve(here, '..');
const repoDir = resolve(extensionDir, '..');
const args = process.argv.slice(2);
const keep = args.includes('--keep');
const headed = args.includes('--headed');
const shotsIndex = args.indexOf('--shots');
const shotsDir = shotsIndex >= 0 ? resolve(args[shotsIndex + 1]) : null;
const importIndex = args.indexOf('--import');
const importFile = importIndex >= 0
  ? resolve(args[importIndex + 1])
  : resolve(repoDir, 'samples', '提单号导入示例.xlsx');
const backendIndex = args.indexOf('--backend');
const externalBackend = backendIndex >= 0 ? args[backendIndex + 1] : '';
const tokenIndex = args.indexOf('--token');
const externalToken = tokenIndex >= 0 ? args[tokenIndex + 1] : 'smoke-token';

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const errors = [];
let exitCode = 0;
let backendProcess = null;
let backendRoot = '';

class CDP {
  constructor(socket) {
    this.socket = socket;
    this.nextId = 1;
    this.pending = new Map();
    this.handlers = new Map();
    socket.onmessage = (event) => {
      const message = JSON.parse(event.data);
      if (message.id && this.pending.has(message.id)) {
        const { resolve: done, reject } = this.pending.get(message.id);
        this.pending.delete(message.id);
        if (message.error) reject(new Error(message.error.message));
        else done(message.result);
        return;
      }
      for (const handler of this.handlers.get(message.method) ?? []) handler(message.params);
    };
  }

  static async connect(wsUrl) {
    const socket = new WebSocket(wsUrl);
    await new Promise((done, fail) => {
      socket.onopen = done;
      socket.onerror = fail;
    });
    return new CDP(socket);
  }

  on(method, handler) {
    if (!this.handlers.has(method)) this.handlers.set(method, []);
    this.handlers.get(method).push(handler);
  }

  send(method, params = {}) {
    const id = this.nextId;
    this.nextId += 1;
    this.socket.send(JSON.stringify({ id, method, params }));
    return new Promise((done, reject) => this.pending.set(id, { resolve: done, reject }));
  }

  async evaluate(expression) {
    const result = await this.send('Runtime.evaluate', {
      expression, returnByValue: true, awaitPromise: true,
    });
    if (result.exceptionDetails) {
      throw new Error(result.exceptionDetails.exception?.description ?? result.exceptionDetails.text);
    }
    return result.result.value;
  }

  close() { this.socket.close(); }
}

function assert(condition, message) {
  if (condition) console.log(`✓ ${message}`);
  else {
    console.error(`✗ ${message}`);
    exitCode = 1;
  }
}

function watchErrors(cdp, label) {
  const push = (text) => {
    // 首次打开面板会先探测默认后端（127.0.0.1:8771），没有后端时这条是预期内的
    if (!text || /favicon|net::ERR_BLOCKED|net::ERR_CONNECTION_REFUSED|DevTools/i.test(text)) return;
    errors.push(`[${label}] ${text}`);
  };
  cdp.on('Runtime.exceptionThrown', (params) => {
    push(params.exceptionDetails.exception?.description ?? params.exceptionDetails.text);
  });
  cdp.on('Runtime.consoleAPICalled', (params) => {
    if (params.type !== 'error') return;
    push(params.args.map((item) => item.value ?? item.description ?? '').join(' '));
  });
  cdp.on('Log.entryAdded', (params) => {
    if (params.entry.level === 'error') push(params.entry.text);
  });
}

async function waitJSON(port, path, timeout = 30000) {
  const started = Date.now();
  for (;;) {
    try {
      const response = await fetch(`http://127.0.0.1:${port}${path}`);
      if (response.ok) return response.json();
    } catch {
      /* 还没起来 */
    }
    if (Date.now() - started > timeout) throw new Error(`等待 ${path} 超时`);
    await sleep(250);
  }
}

async function waitFor(panel, expression, { timeout = 30000, label = '条件' } = {}) {
  const started = Date.now();
  for (;;) {
    const value = await panel.evaluate(expression).catch(() => null);
    if (value) return value;
    if (Date.now() - started > timeout) throw new Error(`等待${label}超时`);
    await sleep(400);
  }
}

// ---------------------------------------------------------------------------
// 后端
// ---------------------------------------------------------------------------

async function buildBackend() {
  const binary = join(tmpdir(), 'arrival-tracker-smoke-bin');
  const exe = process.platform === 'win32' ? `${binary}.exe` : binary;
  const sources = [
    join(repoDir, 'cmd'), join(repoDir, 'internal'), join(repoDir, 'config'),
  ];
  const fresh = existsSync(exe) && sources.every((dir) =>
    latestMtime(dir) < statMtime(exe));
  if (fresh) return exe;

  console.log('· 编译后端（首次或源码有更新）…');
  await new Promise((done, reject) => {
    const build = spawn('go', ['build', '-o', exe, './cmd/arrival-tracker'], {
      cwd: repoDir, stdio: 'inherit',
    });
    build.on('exit', (code) => (code === 0 ? done() : reject(new Error(`go build 退出码 ${code}`))));
    build.on('error', reject);
  });
  return exe;
}

function statMtime(path) {
  try {
    return statSync(path).mtimeMs;
  } catch {
    return 0;
  }
}

function latestMtime(dir) {
  let latest = 0;
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) latest = Math.max(latest, latestMtime(full));
    else if (entry.name.endsWith('.go')) latest = Math.max(latest, statMtime(full));
  }
  return latest;
}

async function startBackend() {
  if (externalBackend) {
    const base = externalBackend.replace(/\/$/, '');
    const health = await (await fetch(`${base}/api/health`)).json();
    console.log(`✓ 使用已有后端 ${base}（规则 ${health.airlines} 条）`);
    return { baseUrl: base, token: externalToken };
  }

  const port = 8900 + Math.floor(Math.random() * 100);
  const exe = await buildBackend();
  backendRoot = join(tmpdir(), `at-smoke-backend-${port}`);
  await mkdir(backendRoot, { recursive: true });
  console.log(`· 启动后端 http://127.0.0.1:${port}（演示航司，离线）`);
  backendProcess = spawn(exe, [], {
    cwd: repoDir,
    env: {
      ...process.env,
      APP_HOST: '127.0.0.1',
      APP_PORT: String(port),
      AIRLINES_FILE: 'config/airlines.demo.json',
      DB_PATH: join(backendRoot, 'history.db'),
      BASE_DIR: repoDir,
      TRACKING_ENABLED: '0',
      CAPTURE_ENABLED: '0',
      WORKBENCH_TOKEN: externalToken,
      TRACKING_SKIP_PREFIXES: '',
    },
    stdio: 'ignore',
  });

  const started = Date.now();
  for (;;) {
    try {
      const response = await fetch(`http://127.0.0.1:${port}/api/health`);
      if (response.ok) {
        const health = await response.json();
        console.log(`✓ 后端就绪：规则 ${health.airlines} 条`);
        return { baseUrl: `http://127.0.0.1:${port}`, token: externalToken };
      }
    } catch {
      /* 继续等 */
    }
    if (Date.now() - started > 30000) throw new Error('后端启动超时');
    await sleep(300);
  }
}

// ---------------------------------------------------------------------------
// 浏览器
// ---------------------------------------------------------------------------

const CANDIDATES = [
  process.env.CHROME_PATH,
  'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files (x86)/Google/Chrome/Application/chrome.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe',
  join(process.env.LOCALAPPDATA ?? '', 'Google/Chrome/Application/chrome.exe'),
].filter(Boolean);

async function launchExtension(browserPath) {
  const port = 9500 + Math.floor(Math.random() * 300);
  const profile = join(tmpdir(), `arrival-tracker-ext-${port}`);
  const child = spawn(browserPath, [
    ...(headed ? ['--window-position=-2400,-2400'] : ['--headless=new']),
    '--disable-gpu',
    '--no-sandbox',
    '--no-first-run',
    '--no-default-browser-check',
    '--window-size=1500,1250',
    `--remote-debugging-port=${port}`,
    `--user-data-dir=${profile}`,
    `--disable-extensions-except=${extensionDir}`,
    `--load-extension=${extensionDir}`,
    '--disable-features=DisableLoadExtensionCommandLineSwitch',
    'about:blank',
  ], { stdio: 'ignore' });

  try {
    await waitJSON(port, '/json/version');
    for (let attempt = 0; attempt < 40; attempt += 1) {
      const targets = await waitJSON(port, '/json/list');
      const worker = targets.find((target) => target.type === 'service_worker'
        && target.url.includes('/src/background/service-worker.js'));
      if (worker) {
        return { child, port, profile, extensionId: new URL(worker.url).host, workerTarget: worker };
      }
      await sleep(250);
    }
  } catch {
    /* 换下一个浏览器 */
  }
  child.kill();
  await sleep(400);
  await rm(profile, { recursive: true, force: true }).catch(() => {});
  return null;
}

// ---------------------------------------------------------------------------

let backend = null;
let session = null;
let panel = null;
let worker = null;

try {
  backend = await startBackend();

  for (const candidate of CANDIDATES) {
    if (!existsSync(candidate)) continue;
    process.stdout.write(`· 用 ${candidate.split(/[\\/]/).at(-1)} 加载扩展… `);
    session = await launchExtension(candidate);
    if (session) {
      console.log('成功');
      break;
    }
    console.log('不支持 --load-extension');
  }
  if (!session) {
    console.error('没有可用浏览器能加载扩展（Chrome 137+ 稳定版禁用了 --load-extension，请用 Edge）');
    process.exit(2);
  }

  const { port, extensionId, workerTarget } = session;
  console.log(`✓ 扩展已加载：${extensionId}`);

  worker = await CDP.connect(workerTarget.webSocketDebuggerUrl);
  await worker.send('Runtime.enable');
  watchErrors(worker, 'sw');

  // 先塞一个连不上的后端地址，保证每次都能走到「连接后端」页面
  // （不受本机是否恰好有 8771 后端影响）
  await worker.evaluate(`chrome.storage.local.set({ backendConfig: { baseUrl: 'http://127.0.0.1:65533', token: '' } })`);

  const pageTarget = await (await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: 'PUT' })).json();
  panel = await CDP.connect(pageTarget.webSocketDebuggerUrl);
  await panel.send('Page.enable');
  await panel.send('Runtime.enable');
  await panel.send('Log.enable');
  await panel.send('Network.enable');
  panel.on('Network.responseReceived', (params) => {
    if (params.response.status >= 400) {
      errors.push(`[panel] HTTP ${params.response.status} ${params.response.url}`);
    }
  });
  watchErrors(panel, 'panel');

  await panel.send('Page.navigate', { url: `chrome-extension://${extensionId}/panel.html` });
  await sleep(2000);

  // 连接后端
  await waitFor(panel, `Boolean(document.querySelector('#setupUrl'))`, { label: '连接页' });
  if (shotsDir) await capture(panel, join(shotsDir, '00-setup.png'));
  await panel.evaluate(`(() => {
    const url = document.querySelector('#setupUrl');
    url.value = ${JSON.stringify(backend.baseUrl)};
    url.dispatchEvent(new Event('input', { bubbles: true }));
    const token = document.querySelector('#setupToken');
    token.value = ${JSON.stringify(backend.token)};
    token.dispatchEvent(new Event('input', { bubbles: true }));
    document.querySelector('[data-action="setup-connect"]').click();
  })()`);
  await waitFor(panel, `!document.querySelector('.app').hidden && Boolean(document.querySelector('#tableCard'))`, {
    timeout: 30000, label: '面板加载',
  });
  assert(true, `已连接后端 ${backend.baseUrl}`);

  const snapshot = await panel.evaluate(`(() => ({
    text: document.body.innerText || '',
    kpis: document.querySelectorAll('.kpi').length,
    docWidth: document.documentElement.scrollWidth,
    viewport: window.innerWidth,
  }))()`);
  assert(snapshot.kpis === 5, `KPI 卡片 5 个（${snapshot.kpis}）`);
  assert(snapshot.text.includes('后端跟踪表还是空的'), '空态文案正确（后端为空）');
  assert(snapshot.docWidth <= snapshot.viewport + 2, `无横向溢出（${snapshot.docWidth}/${snapshot.viewport}）`);

  // 新增提单
  await panel.evaluate(`document.querySelector('[data-action="open-add"]').click()`);
  await waitFor(panel, `Boolean(document.querySelector('#addTextarea'))`, { label: '新增弹层' });
  await panel.evaluate(`(() => {
    const area = document.querySelector('#addTextarea');
    area.value = '888-12345678\\n77787654321\\n999-12345678';
    area.dispatchEvent(new Event('input', { bubbles: true }));
  })()`);
  await sleep(250);
  const preview = await panel.evaluate(`document.querySelector('#addStats')?.innerText || ''`);
  assert(preview.includes('3'), `识别 3 条（${preview.replace(/\s+/g, ' ').trim()}）`);
  await panel.evaluate(`document.querySelector('[data-modal-confirm]').click()`);
  await sleep(1500);

  const listText = await panel.evaluate(`document.querySelector('#tableCard')?.innerText || ''`);
  assert(listText.includes('888-12345678'), '新增的提单出现在列表里');
  assert(listText.includes('777-87654321'), '第二个提单也出现（自动补横线）');

  // 后端查询（演示航司 888 离线返回航班）
  await panel.evaluate(`document.querySelector('tr[data-awb="888-12345678"] [data-action="refresh-one"]').click()`);
  try {
    await waitFor(panel, `(() => {
      const text = document.querySelector('#tableCard')?.innerText || '';
      return /\\d{4}-\\d{2}-\\d{2} \\d{2}:\\d{2}/.test(text);
    })()`, { timeout: 45000, label: '后端查询结果' });
    assert(true, '后端查询返回落地时间并刷新到列表');
  } catch (error) {
    assert(false, `后端查询结果：${error.message}`);
  }

  // 搜索
  await panel.evaluate(`(() => {
    const input = document.querySelector('#searchInput');
    input.value = '888';
    input.dispatchEvent(new Event('input', { bubbles: true }));
  })()`);
  await sleep(800);
  const searched = await panel.evaluate(`document.querySelector('#tableCard')?.innerText || ''`);
  assert(searched.includes('888-12345678'), '搜索按提单号过滤生效');
  await panel.evaluate(`document.querySelector('[data-action="reset-filter"]')?.click()`);
  await sleep(800);

  // 详情抽屉
  await panel.evaluate(`document.querySelector('tbody tr[data-awb="888-12345678"]')?.click()`);
  await waitFor(panel, `Boolean(document.querySelector('.drawer'))`, { label: '详情抽屉' });
  await sleep(600);
  const drawerText = await panel.evaluate(`document.querySelector('.drawer')?.innerText || ''`);
  assert(drawerText.includes('航班明细'), '详情抽屉显示航班明细');
  await panel.evaluate(`document.querySelector('[data-action="close-drawer"]')?.click()`);
  await sleep(300);

  // 列表操作栏有「插件查询」按钮
  const hasLocalButton = await panel.evaluate(
    `Boolean(document.querySelector('tbody tr[data-awb="888-12345678"] [data-action="local-query"]'))`,
  );
  assert(hasLocalButton, '列表操作栏有「插件查询」按钮');

  // Excel 导入（后端解析）
  if (importFile && existsSync(importFile)) {
    await panel.evaluate(`document.querySelector('[data-action="open-import"]').click()`);
    await waitFor(panel, `Boolean(document.querySelector('#fileInput'))`, { label: '导入弹层' });
    const base64 = (await readFile(importFile)).toString('base64');
    await panel.evaluate(`(async () => {
      const binary = atob(${JSON.stringify(base64)});
      const bytes = new Uint8Array(binary.length);
      for (let i = 0; i < binary.length; i += 1) bytes[i] = binary.charCodeAt(i);
      const file = new File([bytes], 'sample.xlsx');
      const input = document.querySelector('#fileInput');
      const transfer = new DataTransfer();
      transfer.items.add(file);
      input.files = transfer.files;
      input.dispatchEvent(new Event('change', { bubbles: true }));
    })()`);
    await waitFor(panel, `(document.querySelector('#importResult')?.innerText || '').includes('可导入')`, {
      timeout: 20000, label: '导入预览',
    });
    const importText = await panel.evaluate(`document.querySelector('#importResult')?.innerText || ''`);
    assert(/可导入\s*\d+\s*条/.test(importText), `后端解析出提单（${importText.replace(/\s+/g, ' ').slice(0, 80)}）`);
    await panel.evaluate(`document.querySelector('[data-modal-cancel]')?.click()`);
    await sleep(300);
  }

  // 其它页面
  for (const [page, marker] of [['query', '输入提单号开始查询'], ['notify', '群机器人'], ['settings', '后端连接']]) {
    await panel.evaluate(`document.querySelector('[data-page="${page}"]').click()`);
    await sleep(900);
    const text = await panel.evaluate(`document.querySelector('#content')?.innerText || ''`);
    assert(text.includes(marker), `「${page}」页面渲染正常（含「${marker}」）`);
  }

  // 设置页不再配置航司名单；查询由列表按钮触发
  const settingsText = await panel.evaluate(`document.querySelector('#content')?.innerText || ''`);
  assert(!settingsText.includes('由插件查询的航司'), '设置页不再配置接管航司名单');
  assert(settingsText.includes('插件运行参数'), '设置页展示后端保存的运行参数');
  assert(settingsText.includes(backend.baseUrl.replace(/^https?:\/\//, '')), '设置页显示后端地址');

  // 本地队列状态
  const engine = await panel.evaluate(`chrome.runtime.sendMessage({ type: 'local/status' })`);
  assert(engine?.ok === true, '本地查询引擎可用');

  if (shotsDir) {
    await panel.evaluate(`document.querySelector('[data-page="dashboard"]').click()`);
    await sleep(1200);
    await capture(panel, join(shotsDir, '01-dashboard.png'));
    await panel.evaluate(`document.querySelector('tbody tr[data-awb="888-12345678"]')?.click()`);
    await sleep(900);
    await capture(panel, join(shotsDir, '02-detail.png'));
    await panel.evaluate(`document.querySelector('[data-action="close-drawer"]')?.click()`);
    await sleep(300);
    await panel.evaluate(`document.querySelector('[data-action="open-add"]').click()`);
    await sleep(400);
    await capture(panel, join(shotsDir, '03-add.png'));
    await panel.evaluate(`document.querySelector('[data-modal-close]')?.click()`);
    await sleep(300);
    for (const [page, name] of [['query', '04-query'], ['notify', '05-notify'], ['settings', '06-settings']]) {
      await panel.evaluate(`document.querySelector('[data-page="${page}"]').click()`);
      await sleep(900);
      await capture(panel, join(shotsDir, `${name}.png`));
    }
    console.log(`✓ 页面截图已输出到 ${shotsDir}`);
  }
} catch (error) {
  console.error(`冒烟失败：${error.message}`);
  exitCode = 1;
} finally {
  if (errors.length) {
    console.error('\n控制台错误：');
    for (const message of errors) console.error(`  - ${message}`);
    exitCode = 1;
  } else {
    console.log('✓ 控制台无报错');
  }
  panel?.close();
  worker?.close();
  if (!keep) {
    session?.child.kill();
    backendProcess?.kill();
    await sleep(500);
    if (session) await rm(session.profile, { recursive: true, force: true }).catch(() => {});
    if (backendRoot) await rm(backendRoot, { recursive: true, force: true }).catch(() => {});
  } else {
    console.log(`\n浏览器与后端保持运行（后端 ${backend?.baseUrl}）`);
  }
}

async function capture(cdp, file) {
  const shot = await cdp.send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
  await mkdir(dirname(file), { recursive: true });
  await writeFile(file, Buffer.from(shot.data, 'base64'));
  console.log(`✓ 截图 ${file}`);
}

process.exit(exitCode);