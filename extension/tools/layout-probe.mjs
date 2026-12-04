/**
 * 布局探针：造一屏长列表，量各个滚动容器的高度，找出「下方一大片空白」的来源。
 *
 * 用法：node tools/layout-probe.mjs [--rows 30] [--shots 目录]
 */
import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { mkdir, writeFile, rm } from 'node:fs/promises';
import { join, resolve, dirname } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const extensionDir = resolve(here, '..');
const repoDir = resolve(extensionDir, '..');
const args = process.argv.slice(2);
const rowsIndex = args.indexOf('--rows');
const rows = rowsIndex >= 0 ? Number(args[rowsIndex + 1]) : 30;
const widthIndex = args.indexOf('--width');
const viewportWidth = widthIndex >= 0 ? Number(args[widthIndex + 1]) : 1440;
const shotsIndex = args.indexOf('--shots');
const shotsDir = shotsIndex >= 0 ? resolve(args[shotsIndex + 1]) : null;

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const port = 9700 + Math.floor(Math.random() * 100);
const backendPort = 8800 + Math.floor(Math.random() * 60);
const profile = join(tmpdir(), `at-layout-${port}`);
const backendRoot = join(tmpdir(), `at-layout-backend-${backendPort}`);

const CHROME = ['C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe'].find(existsSync);
const exe = join(repoDir, 'arrival-tracker.exe');
if (!existsSync(exe)) {
  console.error('先编译 arrival-tracker.exe');
  process.exit(2);
}

class CDP {
  constructor(socket) {
    this.socket = socket; this.id = 1; this.pending = new Map();
    socket.onmessage = (event) => {
      const message = JSON.parse(event.data);
      if (message.id && this.pending.has(message.id)) {
        const { resolve: done, reject } = this.pending.get(message.id);
        this.pending.delete(message.id);
        if (message.error) reject(new Error(message.error.message)); else done(message.result);
      }
    };
  }
  static async connect(url) {
    const socket = new WebSocket(url);
    await new Promise((done, fail) => { socket.onopen = done; socket.onerror = fail; });
    return new CDP(socket);
  }
  send(method, params = {}) {
    const id = this.id++; this.socket.send(JSON.stringify({ id, method, params }));
    return new Promise((done, reject) => this.pending.set(id, { resolve: done, reject }));
  }
  async evaluate(expression) {
    const result = await this.send('Runtime.evaluate', { expression, returnByValue: true, awaitPromise: true });
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description ?? result.exceptionDetails.text);
    return result.result.value;
  }
  close() { this.socket.close(); }
}

async function waitFor(panel, expression, timeout = 30000) {
  const started = Date.now();
  for (;;) {
    const value = await panel.evaluate(expression).catch(() => null);
    if (value) return value;
    if (Date.now() - started > timeout) throw new Error(`等待超时：${expression}`);
    await sleep(300);
  }
}

let backend;
let browser;
let panel;
try {
  await mkdir(backendRoot, { recursive: true });
  backend = spawn(exe, [], {
    cwd: repoDir,
    env: {
      ...process.env,
      APP_HOST: '127.0.0.1', APP_PORT: String(backendPort),
      AIRLINES_FILE: 'config/airlines.demo.json',
      DB_PATH: join(backendRoot, 'history.db'), BASE_DIR: repoDir,
      TRACKING_ENABLED: '0', CAPTURE_ENABLED: '0', WORKBENCH_TOKEN: 'probe',
    },
    stdio: 'ignore',
  });
  for (let i = 0; i < 60; i += 1) {
    try { if ((await fetch(`http://127.0.0.1:${backendPort}/api/health`)).ok) break; } catch { /* */ }
    await sleep(200);
  }

  browser = spawn(CHROME, [
    '--headless=new', '--disable-gpu', '--no-sandbox', '--no-first-run',
    `--window-size=${viewportWidth},900`,
    `--remote-debugging-port=${port}`, `--user-data-dir=${profile}`,
    `--disable-extensions-except=${extensionDir}`, `--load-extension=${extensionDir}`,
    '--disable-features=DisableLoadExtensionCommandLineSwitch', 'about:blank',
  ], { stdio: 'ignore' });

  for (let i = 0; i < 60; i += 1) {
    try { if ((await fetch(`http://127.0.0.1:${port}/json/version`)).ok) break; } catch { /* */ }
    await sleep(200);
  }
  let extensionId = '';
  for (let i = 0; i < 60; i += 1) {
    const targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
    const worker = targets.find((t) => t.type === 'service_worker' && t.url.includes('/src/background/service-worker.js'));
    if (worker) { extensionId = new URL(worker.url).host; break; }
    await sleep(250);
  }
  const target = await (await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: 'PUT' })).json();
  panel = await CDP.connect(target.webSocketDebuggerUrl);
  await panel.send('Page.enable');
  await panel.send('Runtime.enable');
  await panel.send('Page.navigate', { url: `chrome-extension://${extensionId}/panel.html` });
  await waitFor(panel, `Boolean(document.querySelector('#setupUrl'))`);
  await panel.evaluate(`(() => {
    document.querySelector('#setupUrl').value = 'http://127.0.0.1:${backendPort}';
    document.querySelector('#setupToken').value = 'probe';
    document.querySelector('[data-action="setup-connect"]').click();
  })()`);
  await waitFor(panel, `Boolean(document.querySelector('#tableCard'))`);

  const awbs = Array.from({ length: rows }, (_, i) => `888-12345${String(600 + i).padStart(3, '0')}`);
  await panel.evaluate(`chrome.runtime.sendMessage({ type: 'ping' }).then(() => fetch('http://127.0.0.1:${backendPort}/api/workbench/shipments', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Authorization: 'Bearer probe' },
    body: JSON.stringify({ awbs: ${JSON.stringify(awbs)}, source: 'probe' }),
  })).then((r) => r.json())`);
  await panel.evaluate(`location.reload()`);
  await sleep(2500);
  await waitFor(panel, `Boolean(document.querySelector('#tableCard'))`);

  const metrics = await panel.evaluate(`(() => {
    const pick = (sel) => {
      const el = document.querySelector(sel);
      if (!el) return null;
      const rect = el.getBoundingClientRect();
      const style = getComputedStyle(el);
      return {
        top: Math.round(rect.top), bottom: Math.round(rect.bottom), height: Math.round(rect.height),
        clientHeight: el.clientHeight, scrollHeight: el.scrollHeight,
        overflowY: style.overflowY, position: style.position,
        paddingBottom: style.paddingBottom, marginBottom: style.marginBottom,
      };
    };
    return {
      viewport: { w: innerWidth, h: innerHeight },
      body: { scrollHeight: document.body.scrollHeight, clientHeight: document.body.clientHeight },
      html: { scrollHeight: document.documentElement.scrollHeight, clientHeight: document.documentElement.clientHeight },
      app: pick('.app'),
      main: pick('.main'),
      content: pick('.content'),
      tableCard: pick('#tableCard'),
      tableFoot: pick('.table-foot'),
      lastRow: (() => {
        const row = document.querySelector('tbody tr:last-child');
        if (!row) return null;
        const rect = row.getBoundingClientRect();
        return { bottom: Math.round(rect.bottom), height: Math.round(rect.height) };
      })(),
      rowCount: document.querySelectorAll('tbody tr').length,
    };
  })()`);
  console.log(JSON.stringify(metrics, null, 2));

  // 顶栏/页头元素是否重叠、是否横向溢出
  const chromeMetrics = await panel.evaluate(`(() => {
    const rect = (sel) => {
      const el = document.querySelector(sel);
      if (!el) return null;
      const r = el.getBoundingClientRect();
      return { left: Math.round(r.left), right: Math.round(r.right), top: Math.round(r.top), bottom: Math.round(r.bottom) };
    };
    return {
      viewport: innerWidth,
      brand: rect('.brand'),
      nav: rect('.tabs'),
      engine: rect('.engine-pill'),
      actions: rect('.top-actions'),
      heading: rect('.page-heading'),
      docWidth: document.documentElement.scrollWidth,
      rows: document.querySelectorAll('tbody tr').length,
    };
  })()`);
  console.log('顶栏：', JSON.stringify(chromeMetrics, null, 2));

  // 滚到底再看一次
  await panel.evaluate(`document.querySelector('.content').scrollTop = 999999`);
  await sleep(500);
  const afterScroll = await panel.evaluate(`(() => ({
    contentScrollTop: Math.round(document.querySelector('.content').scrollTop),
    bodyScrollY: Math.round(scrollY),
    bottomGap: Math.round(innerHeight - document.querySelector('#tableCard').getBoundingClientRect().bottom),
    contentBottomGap: Math.round(document.querySelector('.content').getBoundingClientRect().bottom - document.querySelector('#tableCard').getBoundingClientRect().bottom),
    scrollbar: document.querySelector('.content').scrollHeight - document.querySelector('.content').clientHeight,
  }))()`);
  console.log('滚到底：', JSON.stringify(afterScroll, null, 2));

  if (shotsDir) {
    await mkdir(shotsDir, { recursive: true });
    for (const [name, expression] of [
      ['top', `document.querySelector('.content').scrollTop = 0`],
      ['bottom', `document.querySelector('.content').scrollTop = 999999`],
    ]) {
      await panel.evaluate(expression);
      await sleep(400);
      const shot = await panel.send('Page.captureScreenshot', { format: 'png' });
      await writeFile(join(shotsDir, `layout-${name}.png`), Buffer.from(shot.data, 'base64'));
    }
    console.log('截图：', shotsDir);
  }
} finally {
  panel?.close();
  browser?.kill();
  backend?.kill();
  await sleep(500);
  await rm(profile, { recursive: true, force: true }).catch(() => {});
  await rm(backendRoot, { recursive: true, force: true }).catch(() => {});
}