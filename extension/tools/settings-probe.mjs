/**
 * 更贴近真实操作的复现：滚动到开关位置 -> 鼠标点击 -> 量布局/截图。
 * 用法：node tools/settings-probe2.mjs [--width 1920] [--height 1080] [--shots 目录]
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
const widthIndex = args.indexOf('--width');
const width = widthIndex >= 0 ? Number(args[widthIndex + 1]) : 1920;
const heightIndex = args.indexOf('--height');
const height = heightIndex >= 0 ? Number(args[heightIndex + 1]) : 1080;
const shotsIndex = args.indexOf('--shots');
const shotsDir = shotsIndex >= 0 ? resolve(args[shotsIndex + 1]) : null;

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const port = 9550 + Math.floor(Math.random() * 60);
const backendPort = 8900 + Math.floor(Math.random() * 50);
const profile = join(tmpdir(), `at-sp2-${port}`);
const backendRoot = join(tmpdir(), `at-sp2-backend-${backendPort}`);
const CHROME = ['C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe'].find(existsSync);
const exe = join(repoDir, 'arrival-tracker.exe');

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

const measure = `(() => {
  const rect = (sel) => {
    const el = document.querySelector(sel);
    if (!el) return null;
    const r = el.getBoundingClientRect();
    return { top: Math.round(r.top), bottom: Math.round(r.bottom), h: Math.round(r.height) };
  };
  const content = document.querySelector('#content');
  const grid = document.querySelector('.settings-grid');
  return {
    app: rect('.app'),
    content: {
      top: content.getBoundingClientRect().top,
      h: content.clientHeight, scrollH: content.scrollHeight,
      scrollTop: Math.round(content.scrollTop),
    },
    grid: rect('.settings-grid'),
    gridCols: grid ? getComputedStyle(grid).gridTemplateColumns : null,
    panels: document.querySelectorAll('.panel').length,
    docScrollY: Math.round(window.scrollY),
    viewportH: innerHeight,
    blankBelowContent: Math.round(innerHeight - content.getBoundingClientRect().bottom),
  };
})()`;

let backend;
let browser;
let panel;
const errors = [];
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
    `--window-size=${width},${height}`,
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
  await panel.send('Log.enable');
  panel.socket.addEventListener('message', (event) => {
    const message = JSON.parse(event.data);
    if (message.method === 'Runtime.exceptionThrown') {
      errors.push(message.params.exceptionDetails.exception?.description ?? message.params.exceptionDetails.text);
    }
    if (message.method === 'Runtime.consoleAPICalled' && message.params.type === 'error') {
      errors.push(message.params.args.map((a) => a.value ?? a.description ?? '').join(' '));
    }
  });
  await panel.send('Page.navigate', { url: `chrome-extension://${extensionId}/panel.html` });
  await waitFor(panel, `Boolean(document.querySelector('#setupUrl'))`);
  await panel.evaluate(`(() => {
    document.querySelector('#setupUrl').value = 'http://127.0.0.1:${backendPort}';
    document.querySelector('#setupToken').value = 'probe';
    document.querySelector('[data-action="setup-connect"]').click();
  })()`);
  await waitFor(panel, `Boolean(document.querySelector('#tableCard'))`);

  await panel.evaluate(`document.querySelector('[data-page="settings"]').click()`);
  await waitFor(panel, `Boolean(document.querySelector('#localAirlinePanel'))`);
  await sleep(500);
  console.log(`窗口 ${width}x${height}，点击前：`, JSON.stringify(await panel.evaluate(measure), null, 2));
  if (shotsDir) {
    await mkdir(shotsDir, { recursive: true });
    const shot = await panel.send('Page.captureScreenshot', { format: 'png' });
    await writeFile(join(shotsDir, 'before.png'), Buffer.from(shot.data, 'base64'));
  }

  for (const index of [0, 4, 8, 12]) {
    const point = await panel.evaluate(`(() => {
      const switches = document.querySelectorAll('[data-change-action="toggle-local-airline"]');
      const label = switches[${index}]?.closest('.switch');
      if (!label) return null;
      // 像用户那样先把它滚到可见位置（滚内容区，不碰文档）
      const content = document.querySelector('#content');
      const labelRect = label.getBoundingClientRect();
      const contentRect = content.getBoundingClientRect();
      if (labelRect.bottom > contentRect.bottom - 8) {
        content.scrollTop += Math.round(labelRect.bottom - contentRect.bottom + 40);
      } else if (labelRect.top < contentRect.top + 8) {
        content.scrollTop -= Math.round(contentRect.top - labelRect.top + 40);
      }
      const rect = label.getBoundingClientRect();
      return { x: Math.round(rect.left + rect.width / 2), y: Math.round(rect.top + rect.height / 2) };
    })()`);
    if (!point) {
      console.log(`开关 #${index} 不存在，跳过`);
      continue;
    }
    await sleep(300);
    for (const type of ['mousePressed', 'mouseReleased']) {
      await panel.send('Input.dispatchMouseEvent', { type, x: point.x, y: point.y, button: 'left', clickCount: 1 });
    }
    await sleep(1600);
    const after = await panel.evaluate(measure);
    const panelTitle = await panel.evaluate(`document.querySelector('#localAirlinePanel h3')?.textContent ?? ''`);
    const detail = await panel.evaluate(`(() => {
      const app = document.querySelector('.app');
      const content = document.querySelector('#content');
      return {
        appScrollTop: Math.round(app.scrollTop),
        appScrollH: app.scrollHeight,
        appClientH: app.clientHeight,
        appOverflow: getComputedStyle(app).overflowY,
        contentTop: Math.round(content.getBoundingClientRect().top),
        contentBottom: Math.round(content.getBoundingClientRect().bottom),
        airlineRows: document.querySelectorAll('.airline-row').length,
        panelHeights: [...document.querySelectorAll('.panel')].map((el) => Math.round(el.getBoundingClientRect().height)),
        airlinePanelH: Math.round(document.querySelector('#localAirlinePanel')?.getBoundingClientRect().height ?? 0),
        settingsGridH: Math.round(document.querySelector('.settings-grid')?.getBoundingClientRect().height ?? 0),
      };
    })()`);
    console.log(`点击 #${index} 后：`, JSON.stringify({
      appTop: after.app.top,
      contentScrollTop: after.content.scrollTop,
      contentScrollH: after.content.scrollH,
      docScrollY: after.docScrollY,
      panels: after.panels,
      gridCols: after.gridCols,
      gridBottom: after.grid?.bottom,
      blankBelowContent: after.blankBelowContent,
      title: panelTitle.trim(),
      ...detail,
    }));
    if (shotsDir) {
      const shot = await panel.send('Page.captureScreenshot', { format: 'png' });
      await writeFile(join(shotsDir, `after-${index}.png`), Buffer.from(shot.data, 'base64'));
    }
  }
  console.log('控制台错误：', errors.length ? errors : '无');
} finally {
  panel?.close();
  browser?.kill();
  backend?.kill();
  await sleep(500);
  await rm(profile, { recursive: true, force: true }).catch(() => {});
  await rm(backendRoot, { recursive: true, force: true }).catch(() => {});
}