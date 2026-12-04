/**
 * 探针：埃塞俄比亚航空货运 071 追踪页。
 *
 * 打开 https://cargo.ethiopianairlines.com/my-cargo/track-your-shipment?awbnumber=071-63166121
 * 抓页面自身请求、接口返回、结果 DOM。
 *
 * 用法：node tools/probe-ethiopian.mjs [--awb 071-63166121] [--headless]
 */
import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { rm } from 'node:fs/promises';
import { join, resolve, dirname } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const args = process.argv.slice(2);
const awbIndex = args.indexOf('--awb');
const awb = awbIndex >= 0 ? args[awbIndex + 1] : '071-63166121';
const headless = args.includes('--headless');

const CHROME = ['C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe'].find(existsSync);
const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const port = 9800 + Math.floor(Math.random() * 50);
const profile = join(tmpdir(), `at-et-${port}`);
const url = `https://cargo.ethiopianairlines.com/my-cargo/track-your-shipment?awbnumber=${awb}`;

class CDP {
  constructor(socket) {
    this.socket = socket; this.id = 1; this.pending = new Map(); this.handlers = new Map();
    socket.onmessage = (event) => {
      const message = JSON.parse(event.data);
      if (message.id && this.pending.has(message.id)) {
        const { resolve: done, reject } = this.pending.get(message.id);
        this.pending.delete(message.id);
        if (message.error) reject(new Error(message.error.message)); else done(message.result);
        return;
      }
      for (const handler of this.handlers.get(message.method) ?? []) handler(message.params);
    };
  }
  static async connect(targetUrl) {
    const socket = new WebSocket(targetUrl);
    await new Promise((done, fail) => { socket.onopen = done; socket.onerror = fail; });
    return new CDP(socket);
  }
  on(method, handler) {
    if (!this.handlers.has(method)) this.handlers.set(method, []);
    this.handlers.get(method).push(handler);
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
let page;
const captured = [];
try {
  browser = spawn(CHROME, [
    ...(headless ? ['--headless=new'] : ['--window-position=-2200,-2200', '--window-size=1280,900']),
    '--disable-gpu', '--no-sandbox', '--no-first-run', '--no-default-browser-check',
    `--remote-debugging-port=${port}`, `--user-data-dir=${profile}`, 'about:blank',
  ], { stdio: 'ignore' });

  for (let i = 0; i < 60; i += 1) {
    try { if ((await fetch(`http://127.0.0.1:${port}/json/version`)).ok) break; } catch { /* */ }
    await sleep(200);
  }
  const target = await (await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: 'PUT' })).json();
  page = await CDP.connect(target.webSocketDebuggerUrl);
  await page.send('Page.enable');
  await page.send('Runtime.enable');
  await page.send('Network.enable');
  page.on('Network.requestWillBeSent', (params) => {
    const requestUrl = params.request.url;
    if (!/track|shipment|awb|cargo|api/i.test(requestUrl)) return;
    if (/\.(js|css|png|svg|woff2?|ico|jpg|jpeg)(\?|$)/i.test(requestUrl)) return;
    captured.push({ requestId: params.requestId, method: params.request.method, url: requestUrl, postData: params.request.postData });
    console.log(`  → ${params.request.method} ${requestUrl}`);
  });
  page.on('Network.responseReceived', (params) => {
    if (captured.some((item) => item.requestId === params.requestId)) {
      console.log(`  ← ${params.response.status} ${params.response.url}`);
    }
  });

  console.log('打开', url);
  await page.send('Page.navigate', { url });
  await sleep(15000);

  console.log('\nURL:', await page.evaluate('location.href'));
  console.log('标题:', await page.evaluate('document.title'));
  console.log('文本:', await page.evaluate(`(document.body.innerText || '').replace(/\\s+/g, ' ').slice(0, 1200)`));
  console.log('输入框:', JSON.stringify(await page.evaluate(`[...document.querySelectorAll('input')].map((el) => ({
    name: el.name, id: el.id, placeholder: el.placeholder, type: el.type, value: el.value,
  })).slice(0, 15)`)));

  for (const item of captured.slice(-10)) {
    const body = await page.send('Network.getResponseBody', { requestId: item.requestId }).catch(() => null);
    if (!body) continue;
    const text = String(body.body || '');
    if (!/^[\[{]/.test(text.trim())) continue;
    console.log(`\n=== ${item.method} ${item.url}\n${text.slice(0, 2500)}`);
  }

  const tables = await page.evaluate(`(() => {
    const result = [];
    for (const table of document.querySelectorAll('table')) {
      const rows = [...table.querySelectorAll('tr')].slice(0, 6).map((tr) =>
        [...tr.querySelectorAll('th,td')].map((td) => (td.innerText || '').replace(/\\s+/g, ' ').trim()));
      if (rows.length) result.push(rows);
    }
    return result;
  })()`);
  console.log('\n表格:', JSON.stringify(tables).slice(0, 2500));
} finally {
  page?.close();
  browser?.kill();
  await sleep(400);
  await rm(profile, { recursive: true, force: true }).catch(() => {});
}