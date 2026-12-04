/**
 * 探针：trackandtrace 的加航页面（猜测 014-air-canada）如何把 AWB 带到加航。
 *
 * 用法：node tools/probe-tnt2.mjs [--awb 014-24865153]
 */
import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { rm } from 'node:fs/promises';
import { join } from 'node:path';
import { tmpdir } from 'node:os';

const CHROME = ['C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe'].find(existsSync);
const args = process.argv.slice(2);
const awbIndex = args.indexOf('--awb');
const awb = awbIndex >= 0 ? args[awbIndex + 1] : '014-24865153';
const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const port = 9900 + Math.floor(Math.random() * 40);
const profile = join(tmpdir(), `at-tnt2-${port}`);
const PAGE = 'https://trackandtrace.com/zh-tw/air-cargo/014-air-canada/';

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
const navigations = [];
let newTargets = [];
try {
  browser = spawn(CHROME, [
    '--window-position=-2200,-2200', '--window-size=1280,900',
    '--disable-gpu', '--no-sandbox', '--no-first-run', `--remote-debugging-port=${port}`,
    `--user-data-dir=${profile}`, 'about:blank',
  ], { stdio: 'ignore' });
  for (let i = 0; i < 60; i += 1) {
    try { if ((await fetch(`http://127.0.0.1:${port}/json/version`)).ok) break; } catch { /* */ }
    await sleep(200);
  }
  const target = await (await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: 'PUT' })).json();
  page = await CDP.connect(target.webSocketDebuggerUrl);
  await page.send('Page.enable');
  await page.send('Runtime.enable');
  await page.send('Target.setDiscoverTargets', { discover: true });
  page.on('Page.frameNavigated', (params) => {
    if (!params.frame.parentId) navigations.push(params.frame.url);
  });
  page.on('Target.targetCreated', (params) => {
    if (params.targetInfo.type === 'page') newTargets.push(params.targetInfo.url);
  });

  console.log('打开', PAGE);
  await page.send('Page.navigate', { url: PAGE });
  await sleep(7000);

  console.log('标题:', await page.evaluate('document.title'));
  console.log('文本:', await page.evaluate(`(document.body.innerText || '').replace(/\\s+/g, ' ').slice(0, 900)`));
  console.log('链接:', JSON.stringify(await page.evaluate(`[...document.querySelectorAll('a[href]')]
    .map((a) => ({ label: (a.innerText || '').replace(/\\s+/g, ' ').trim(), href: a.href }))
    .filter((item) => /aircanada|加航|加拿大|官方/i.test(item.label + item.href)).slice(0, 15)`), null, 2));
  console.log('表单:', JSON.stringify(await page.evaluate(`[...document.querySelectorAll('input,select,form,button')].map((el) => ({
    tag: el.tagName, name: el.name, id: el.id, type: el.type, action: el.action, placeholder: el.placeholder,
  })).slice(0, 20)`)));

  // 填 AWB 并提交
  const submitted = await page.evaluate(`(() => {
    const input = document.querySelector('input#tracknum, input[name="track"], input[type=text]');
    if (!input) return null;
    const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set;
    setter.call(input, ${JSON.stringify(awb)});
    input.dispatchEvent(new Event('input', { bubbles: true }));
    input.dispatchEvent(new Event('change', { bubbles: true }));
    const form = input.closest('form');
    if (form) form.requestSubmit();
    return { form: form ? form.action : null };
  })()`);
  console.log('提交:', JSON.stringify(submitted));
  await sleep(10000);

  console.log('当前 URL:', await page.evaluate('location.href'));
  console.log('导航:', JSON.stringify(navigations.slice(-8), null, 2));
  console.log('新标签页:', JSON.stringify(newTargets.slice(-6), null, 2));
  console.log('文本框:', await page.evaluate(`(document.body.innerText || '').replace(/\\s+/g, ' ').slice(0, 600)`));
} finally {
  page?.close();
  browser?.kill();
  await sleep(400);
  await rm(profile, { recursive: true, force: true }).catch(() => {});
}