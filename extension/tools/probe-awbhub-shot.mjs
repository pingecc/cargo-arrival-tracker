/**
 * 验证「AWBHub 截图兜底」这条链路：开 AWBHub 页 → 等航班表出现 → 截图 → 报告大小。
 * 用法：node tools/probe-awbhub-shot.mjs [--awb 235-99368544]
 */
import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { rm } from 'node:fs/promises';
import { join, resolve, dirname } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const extensionDir = resolve(here, '..');
const args = process.argv.slice(2);
const awbIndex = args.indexOf('--awb');
const awb = awbIndex >= 0 ? args[awbIndex + 1] : '235-99368544';

const CHROME = ['C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe'].find(existsSync);
const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const port = 9420 + Math.floor(Math.random() * 40);
const profile = join(tmpdir(), `at-hubshot-${port}`);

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

let browser;
let panel;
try {
  browser = spawn(CHROME, [
    '--headless=new', '--disable-gpu', '--no-sandbox', '--no-first-run',
    '--window-size=1280,900',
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
  await sleep(2500);

  const result = await panel.evaluate(`(async () => {
    const started = Date.now();
    const tab = await chrome.tabs.create({
      url: 'https://awbhub.com/zh-cn/track/${awb}', active: true,
    });
    const waitReady = async (timeoutMs) => {
      const deadline = Date.now() + timeoutMs;
      while (Date.now() < deadline) {
        try {
          const [r] = await chrome.scripting.executeScript({
            target: { tabId: tab.id },
            func: () => {
              const tables = [...document.querySelectorAll('table')];
              const hasFlights = tables.some((el) => /航班/.test(el.innerText || '') && /起飞时间/.test(el.innerText || ''));
              const text = (document.body?.innerText || '').slice(0, 4000);
              const empty = /未找到|没有找到|无此运单|暂无|无数据|not\\s*found/i.test(text);
              return { hasFlights, empty, sample: text.slice(0, 80) };
            },
          });
          if (r?.result?.hasFlights || r?.result?.empty) return { ...r.result, waited: Date.now() - started };
        } catch (e) { /* 导航中 */ }
        await new Promise((done) => setTimeout(done, 1200));
      }
      return { hasFlights: false, empty: false, waited: Date.now() - started, timeout: true };
    };
    const ready = await waitReady(25000);
    let shot = null;
    try {
      await chrome.debugger.attach({ tabId: tab.id }, '1.3');
      const data = await chrome.debugger.sendCommand({ tabId: tab.id }, 'Page.captureScreenshot', {
        format: 'jpeg', quality: 70, captureBeyondViewport: true, fromSurface: true,
      });
      await chrome.debugger.detach({ tabId: tab.id });
      shot = { ok: true, bytes: Math.round((data.data || '').length * 0.75) };
    } catch (error) {
      shot = { ok: false, error: String(error && error.message || error) };
    }
    await chrome.tabs.remove(tab.id).catch(() => {});
    return { ready, shot, totalMs: Date.now() - started };
  })()`);

  console.log(JSON.stringify(result, null, 2));
} finally {
  panel?.close();
  browser?.kill();
  await sleep(400);
  await rm(profile, { recursive: true, force: true }).catch(() => {});
}