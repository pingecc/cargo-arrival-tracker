/**
 * 验证 235 土耳其的「人机验证」流程：真实有头浏览器 + 插件。
 *
 * 只验证到「弹出 PX 验证、插件提示用户」这一步（按住验证需要真人），
 * 然后打印当前状态并退出。
 *
 * 用法：node tools/probe-235.mjs [--awb 235-99368544]
 */
import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { rm } from 'node:fs/promises';
import { join, resolve, dirname } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const extensionDir = resolve(here, '..');
const repoDir = resolve(extensionDir, '..');
const args = process.argv.slice(2);
const awbIndex = args.indexOf('--awb');
const awb = awbIndex >= 0 ? args[awbIndex + 1] : '235-99368544';

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const port = 9500 + Math.floor(Math.random() * 60);
const backendPort = 8791;
const profile = join(tmpdir(), `at-tk3-${port}`);
const backendRoot = join(tmpdir(), `at-tk3-backend-${backendPort}-${Date.now()}`);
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

let backend;
let browser;
let panel;
try {
  await mkdirp(backendRoot);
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
    '--window-position=-2000,-2000', '--window-size=1280,900',
    '--disable-gpu', '--no-sandbox', '--no-first-run', '--no-default-browser-check',
    `--remote-debugging-port=${port}`, `--user-data-dir=${profile}`,
    `--disable-extensions-except=${extensionDir}`, `--load-extension=${extensionDir}`,
    `--disable-features=DisableLoadExtensionCommandLineSwitch`, 'about:blank',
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
  for (let i = 0; i < 40 && !(await panel.evaluate(`Boolean(document.querySelector('#setupUrl'))`).catch(() => false)); i += 1) {
    await sleep(300);
  }
  const hasSetup = await panel.evaluate(`Boolean(document.querySelector('#setupUrl'))`).catch(() => false);
  if (hasSetup) {
    await panel.evaluate(`(() => {
      document.querySelector('#setupUrl').value = 'http://127.0.0.1:${backendPort}';
      document.querySelector('#setupToken').value = 'probe';
      document.querySelector('[data-action="setup-connect"]').click();
    })()`);
  }
  for (let i = 0; i < 60 && !(await panel.evaluate(`Boolean(document.querySelector('#tableCard'))`).catch(() => false)); i += 1) {
    await sleep(300);
  }

  // 确保这一票在后端跟踪表里（回传需要）
  await panel.evaluate(`fetch('http://127.0.0.1:${backendPort}/api/workbench/shipments', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Authorization: 'Bearer probe' },
    body: JSON.stringify({ awbs: [${JSON.stringify(awb)}], source: 'extension' }),
  }).then((r) => r.json())`);

  console.log(`发起插件查询 ${awb}（不等待完成）…`);
  await panel.evaluate(`(() => {
    window.__events = [];
    chrome.runtime.onMessage.addListener((message) => {
      if (message && message.type === 'event') window.__events.push(message);
    });
    chrome.runtime.sendMessage({ type: 'local/query', payload: { awb: ${JSON.stringify(awb)} } });
    return true;
  })()`);

  const seen = new Set();
  const started = Date.now();
  let broke = false;
  for (let tick = 0; tick < 220; tick += 1) {
    await sleep(1000);
    const status = await panel.evaluate(`chrome.runtime.sendMessage({ type: 'local/status' })`);
    const progress = status?.data?.progress?.[awb];
    const targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
    const tab = targets.find((t) => t.type === 'page' && t.url.includes('turkishcargo.com'));
    const message = progress ? progress.message : '—';
    if (!seen.has(message)) {
      seen.add(message);
      console.log(`  ${Math.round((Date.now() - started) / 1000)}s · ${message}`);
    }

    if (/已解析\s*\d+\s*条轨迹/.test(message)) {
      broke = true;
      break;
    }
    const events = await panel.evaluate(`window.__events || []`).catch(() => []);
    const result = (events || []).find((item) => item.event === 'result' && item.payload?.awb === awb);
    if (result) {
      console.log('  结果事件：', JSON.stringify(result.payload));
      broke = true;
      break;
    }
    if (tab && /人机验证|按住/.test(message)) {
      const tabClient = await CDP.connect(tab.webSocketDebuggerUrl);
      await tabClient.send('Runtime.enable');
      const view = await tabClient.evaluate(`(() => ({
        url: location.href,
        captcha: Boolean(document.querySelector('#px-captcha-modal, [id*="px-captcha"], iframe[src*="captcha.px-cloud.net"]')),
        text: (document.body.innerText || '').replace(/\\s+/g, ' ').slice(0, 260),
      }))()`);
      console.log('  页面状态：', JSON.stringify(view, null, 2));
      tabClient.close();
      console.log('\n✓ 已弹出 PX 人机验证并提示用户：需要真人在页面上按住一次完成验证。');
      broke = true;
      break;
    }
  }
  if (!broke) console.log('  （轮询结束，未见成功/人工提示）');

  const detail = await panel.evaluate(`fetch('http://127.0.0.1:${backendPort}/api/workbench/shipments/${encodeURIComponent(awb)}', {
    headers: { Authorization: 'Bearer probe' },
  }).then((r) => r.json())`);
  console.log('\n后端结果：', JSON.stringify({
    lastError: detail.last_error,
    airline: detail.airline_name,
    arrival: detail.arrival_time,
    kind: detail.arrival_kind,
    status: detail.status,
    screenshots: (detail.screenshots ?? []).length,
    screenshotError: (detail.screenshots ?? []).map((item) => item.error).filter(Boolean),
    batches: (detail.batches ?? []).map((b) => ({
      label: b.batch_label, flight: b.flight_no, route: `${b.origin}→${b.destination}`,
      dep: b.departure_time, arr: b.arrival_time, kind: b.arrival_kind, status: b.status, pieces: b.pieces,
    })),
  }, null, 2));
} finally {
  panel?.close();
  browser?.kill();
  backend?.kill();
  await sleep(600);
  await rm(profile, { recursive: true, force: true }).catch(() => {});
  await rm(backendRoot, { recursive: true, force: true }).catch(() => {});
}

async function mkdirp(dir) {
  const { mkdir } = await import('node:fs/promises');
  await mkdir(dir, { recursive: true });
}