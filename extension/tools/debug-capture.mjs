/**
 * 调试：在扩展环境里验证 chrome.debugger / captureVisibleTab 截图是否可用。
 * 用法：node tools/debug-capture.mjs
 */
import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { rm } from 'node:fs/promises';
import { join, resolve, dirname } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const extensionDir = resolve(here, '..');
const CHROME = ['C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe'].find(existsSync);
const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const port = 9950 + Math.floor(Math.random() * 30);
const profile = join(tmpdir(), `at-shot-${port}`);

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
    const tab = await chrome.tabs.create({ url: 'https://example.com', active: true });
    await new Promise((resolve) => setTimeout(resolve, 2500));
    const out = { windowId: tab.windowId, tabId: tab.id };
    try {
      await chrome.debugger.attach({ tabId: tab.id }, '1.3');
      const shot = await chrome.debugger.sendCommand({ tabId: tab.id }, 'Page.captureScreenshot', { format: 'jpeg', quality: 60 });
      await chrome.debugger.detach({ tabId: tab.id });
      out.debugger = { ok: true, bytes: Math.round((shot.data || '').length * 0.75) };
    } catch (error) {
      out.debugger = { ok: false, error: String(error && error.message || error) };
      try {
        await chrome.tabs.update(tab.id, { active: true });
        const dataUrl = await chrome.tabs.captureVisibleTab(tab.windowId, { format: 'jpeg', quality: 60 });
        out.visible = { ok: true, bytes: dataUrl.length };
      } catch (visibleError) {
        out.visible = { ok: false, error: String(visibleError && visibleError.message || visibleError) };
      }
    }
    await chrome.tabs.remove(tab.id).catch(() => {});
    return out;
  })()`);
  console.log(JSON.stringify(result, null, 2));
} finally {
  panel?.close();
  browser?.kill();
  await sleep(400);
  await rm(profile, { recursive: true, force: true }).catch(() => {});
}