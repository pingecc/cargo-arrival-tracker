/**
 * 探针：awbhub.com 的追踪页
 *
 * 打开 https://awbhub.com/zh-cn/track/，看表单结构、提交后的网络请求与结果 DOM。
 *
 * 用法：node tools/probe-awbhub.mjs [--awb 235-99368544] [--headless]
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
const awb = awbIndex >= 0 ? args[awbIndex + 1] : '235-99368544';
const headless = args.includes('--headless');

const CHROME = ['C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe'].find(existsSync);
const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const port = 9350 + Math.floor(Math.random() * 60);
const profile = join(tmpdir(), `at-hub-${port}`);
const PAGE = 'https://awbhub.com/zh-cn/track/';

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
  static async connect(url) {
    const socket = new WebSocket(url);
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
const requests = [];
try {
  browser = spawn(CHROME, [
    ...(headless ? ['--headless=new'] : ['--window-position=-2200,-2200', '--window-size=1280,900']),
    '--disable-gpu', '--no-sandbox', '--no-first-run', '--no-default-browser-check',
    `--remote-debugging-port=${port}`, `--user-data-dir=${profile}`,
    'about:blank',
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
    const url = params.request.url;
    if (!/track|awb|shipment|api/i.test(url)) return;
    if (/\.(js|css|png|svg|woff2?|ico|jpg)(\?|$)/i.test(url)) return;
    requests.push({ requestId: params.requestId, method: params.request.method, url, postData: params.request.postData });
  });
  page.on('Network.responseReceived', (params) => {
    if (!/track|awb|shipment|api/i.test(params.response.url)) return;
    if (/\.(js|css|png|svg|woff2?|ico|jpg)(\?|$)/i.test(params.response.url)) return;
    console.log(`  ← ${params.response.status} ${params.response.url}`);
  });

  console.log('打开', PAGE);
  await page.send('Page.navigate', { url: PAGE });
  await sleep(12000);

  console.log('URL:', await page.evaluate('location.href'));
  console.log('标题:', await page.evaluate('document.title'));

  // 页面可能有「TRACK A SHIPMENT」入口，先点一下让表单出现
  await page.evaluate(`(() => {
    const candidates = [...document.querySelectorAll('button,a,[role=button],div,span')]
      .filter((el) => el.offsetParent !== null && (el.innerText || '').trim().length < 40);
    const target = candidates.find((el) => /track a shipment|开始查询|查询空运/i.test((el.innerText || '').trim()));
    if (target) target.click();
    return Boolean(target);
  })()`);
  await sleep(2500);

  const form = await page.evaluate(`(() => ({
    inputs: [...document.querySelectorAll('input,textarea,select,[role=textbox]')].map((el) => ({
      tag: el.tagName, type: el.type, name: el.name, id: el.id,
      placeholder: el.placeholder, aria: el.getAttribute('aria-label'),
    })).slice(0, 40),
    buttons: [...document.querySelectorAll('button,a,[role=button]')]
      .map((el) => (el.innerText || el.getAttribute('aria-label') || '').replace(/\\s+/g, ' ').trim())
      .filter(Boolean).slice(0, 50),
    html: (() => {
      const index = (document.body.innerHTML || '').indexOf('MAWB');
      return index >= 0 ? document.body.innerHTML.slice(Math.max(0, index - 400), index + 900) : '(未找到 MAWB)';
    })(),
  }))()`);
  console.log('\n表单:', JSON.stringify(form, null, 2));

  // 填单并提交：优先找 AWB/运单 相关输入框
  const acted = await page.evaluate(`(() => {
    const inputs = [...document.querySelectorAll('input,textarea')].filter((el) => el.type !== 'hidden');
    const hint = (el) => [el.name, el.id, el.placeholder, el.getAttribute('aria-label')].join(' ').toLowerCase();
    const target = inputs.find((el) => /awb|track|number|运单|提单/.test(hint(el))) || inputs[0];
    if (!target) return { filled: false };
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set;
    setter.call(target, ${JSON.stringify(awb)});
    target.dispatchEvent(new Event('input', { bubbles: true }));
    target.dispatchEvent(new Event('change', { bubbles: true }));
    const buttons = [...document.querySelectorAll('button,[type=submit],[role=button]')]
      .filter((el) => el.offsetParent !== null);
    const submit = buttons.find((el) => /track|查询|追踪|tracking|search/i.test((el.innerText || '').trim()))
      || buttons[0];
    if (submit) submit.click();
    return { filled: true, value: target.value, submit: submit ? (submit.innerText || '').trim() : null };
  })()`);
  console.log('\n提交:', JSON.stringify(acted));
  await sleep(12000);

  console.log('\n请求：');
  for (const item of requests.slice(-20)) {
    console.log(`  ${item.method} ${item.url}`);
    if (item.postData) console.log('    body:', String(item.postData).slice(0, 400));
  }

  // 打印最近几个 JSON 响应
  for (const item of requests.slice(-8)) {
    const body = await page.send('Network.getResponseBody', { requestId: item.requestId }).catch(() => null);
    if (!body) continue;
    const text = String(body.body || '');
    if (!/^[\[{]/.test(text.trim())) continue;
    console.log(`\n=== ${item.url}\n${text.slice(0, 2000)}`);
  }

  const after = await page.evaluate(`(() => ({
    url: location.href,
    text: (document.body.innerText || '').replace(/\\s+/g, ' ').slice(0, 1200),
    tables: [...document.querySelectorAll('table')].slice(0, 3).map((table) =>
      [...table.querySelectorAll('tr')].slice(0, 8).map((tr) =>
        [...tr.querySelectorAll('th,td')].map((td) => (td.innerText || '').replace(/\\s+/g, ' ').trim()))),
  }))()`);
  console.log('\n结果页:', JSON.stringify(after, null, 2));
} finally {
  page?.close();
  browser?.kill();
  await sleep(400);
  await rm(profile, { recursive: true, force: true }).catch(() => {});
}