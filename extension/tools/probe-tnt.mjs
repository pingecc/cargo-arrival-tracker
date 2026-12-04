/**
 * 探针：trackandtrace.com/zh-tw 的航司跳转机制（重点看 014 加航）。
 *
 * 用法：node tools/probe-tnt.mjs [--airline "Air Canada"] [--awb 014-24865153]
 */
import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { rm } from 'node:fs/promises';
import { join, resolve, dirname } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const args = process.argv.slice(2);
const airlineIndex = args.indexOf('--airline');
const airline = airlineIndex >= 0 ? args[airlineIndex + 1] : 'Air Canada';
const awbIndex = args.indexOf('--awb');
const awb = awbIndex >= 0 ? args[awbIndex + 1] : '014-24865153';

const CHROME = ['C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe'].find(existsSync);
const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const port = 9850 + Math.floor(Math.random() * 50);
const profile = join(tmpdir(), `at-tnt-${port}`);
const HOME = 'https://trackandtrace.com/zh-tw/';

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
const navigations = [];
try {
  browser = spawn(CHROME, [
    '--window-position=-2200,-2200', '--window-size=1280,900',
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
  page.on('Page.frameNavigated', (params) => {
    if (params.frame.parentId) return;
    navigations.push(params.frame.url);
  });

  console.log('打开', HOME);
  await page.send('Page.navigate', { url: HOME });
  await sleep(8000);

  console.log('标题:', await page.evaluate('document.title'));
  console.log('输入框:', JSON.stringify(await page.evaluate(`[...document.querySelectorAll('input,select')].map((el) => ({
    tag: el.tagName, name: el.name, id: el.id, placeholder: el.placeholder, type: el.type,
  })).slice(0, 20)`)));

  // 找加航相关链接
  const links = await page.evaluate(`(() => {
    const result = [];
    for (const a of document.querySelectorAll('a[href]')) {
      const label = (a.innerText || '').replace(/\\s+/g, ' ').trim();
      if (!label) continue;
      if (/canada|014|air canada|加航|加拿大/i.test(label)) result.push({ label, href: a.href });
    }
    return result.slice(0, 20);
  })()`);
  console.log('加航相关链接:', JSON.stringify(links, null, 2));

  // 站点可能有搜索框：输入航司名
  const searched = await page.evaluate(`(() => {
    const input = [...document.querySelectorAll('input')].find((el) => el.type !== 'hidden' && /search|查找|航|airline/i.test([el.name, el.id, el.placeholder].join(' ')));
    if (!input) return null;
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set;
    setter.call(input, ${JSON.stringify(airline)});
    input.dispatchEvent(new Event('input', { bubbles: true }));
    return { name: input.name, id: input.id, placeholder: input.placeholder };
  })()`);
  console.log('搜索框:', JSON.stringify(searched));
  await sleep(3000);

  const afterSearch = await page.evaluate(`(() => ({
    url: location.href,
    text: (document.body.innerText || '').replace(/\\s+/g, ' ').slice(0, 800),
    links: [...document.querySelectorAll('a[href]')]
      .map((a) => ({ label: (a.innerText || '').replace(/\\s+/g, ' ').trim(), href: a.href }))
      .filter((item) => item.label && /canada|加航|加拿大/i.test(item.label))
      .slice(0, 15),
  }))()`);
  console.log('搜索后:', JSON.stringify(afterSearch, null, 2));

  console.log('导航记录:', JSON.stringify(navigations.slice(-10), null, 2));
} finally {
  page?.close();
  browser?.kill();
  await sleep(400);
  await rm(profile, { recursive: true, force: true }).catch(() => {});
}