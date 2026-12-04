/**
 * 真实站点联调（插件侧适配器）：只验证「后端查不到、由插件浏览器补查」的航司。
 *
 * 需要先有一个后端在跑（默认 http://127.0.0.1:8771），插件会把提单加入后端跟踪表，
 * 然后用本地适配器查询并回传，最后打印后端看到的结果。
 *
 * 用法：
 *   node tools/live-check.mjs 731-90271941 180-65710223 --token 你的令牌
 *   node tools/live-check.mjs 695-57162420 --backend http://192.168.10.220:8771 --headed
 *
 * 说明：提单会被加入后端跟踪表（如果原来不在）。
 */
import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { join, resolve, dirname } from 'node:path';
import { tmpdir } from 'node:os';
import { fileURLToPath } from 'node:url';
import { rm } from 'node:fs/promises';

const here = dirname(fileURLToPath(import.meta.url));
const extensionDir = resolve(here, '..');
const args = process.argv.slice(2);
const headed = args.includes('--headed');
const keep = args.includes('--keep');
const backendIndex = args.indexOf('--backend');
const backendUrl = (backendIndex >= 0 ? args[backendIndex + 1] : 'http://127.0.0.1:8771').replace(/\/$/, '');
const tokenIndex = args.indexOf('--token');
const token = tokenIndex >= 0 ? args[tokenIndex + 1] : '';
const awbs = args.filter((item) => /^\d{3}-?\d{8}$/.test(item));

if (!awbs.length) {
  console.error('用法：node tools/live-check.mjs <运单号>... [--backend URL] [--token TOKEN] [--headed]');
  process.exit(2);
}

const CHROME_CANDIDATES = [
  process.env.CHROME_PATH,
  'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe',
  'C:/Program Files/Google/Chrome/Application/chrome.exe',
].filter(Boolean);
const chromePath = CHROME_CANDIDATES.find((candidate) => existsSync(candidate));
if (!chromePath) {
  console.error('未找到可用浏览器');
  process.exit(2);
}

const sleep = (ms) => new Promise((done) => setTimeout(done, ms));
const port = 9600 + Math.floor(Math.random() * 200);
const profile = join(tmpdir(), `at-live-${port}`);
const child = spawn(chromePath, [
  ...(headed ? ['--window-position=-2400,-2400'] : ['--headless=new']),
  '--disable-gpu', '--no-sandbox', '--no-first-run', '--window-size=1400,1100',
  `--remote-debugging-port=${port}`, `--user-data-dir=${profile}`,
  `--disable-extensions-except=${extensionDir}`, `--load-extension=${extensionDir}`,
  '--disable-features=DisableLoadExtensionCommandLineSwitch', 'about:blank',
], { stdio: 'ignore' });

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
}

let panel = null;
try {
  // 后端必须在线
  const health = await fetch(`${backendUrl}/api/health`).then((response) => response.json()).catch(() => null);
  if (!health?.ok) {
    console.error(`后端不可用：${backendUrl}（先启动 Go 后端，或加 --backend/--token）`);
    process.exit(2);
  }
  console.log(`✓ 后端 ${backendUrl}（规则 ${health.airlines} 条）`);

  for (let attempt = 0; attempt < 60; attempt += 1) {
    try { if ((await fetch(`http://127.0.0.1:${port}/json/version`)).ok) break; } catch { /* */ }
    await sleep(200);
  }
  let extensionId = '';
  let workerTarget = null;
  for (let attempt = 0; attempt < 60; attempt += 1) {
    const targets = await (await fetch(`http://127.0.0.1:${port}/json/list`)).json();
    const worker = targets.find((target) => target.type === 'service_worker'
      && target.url.includes('/src/background/service-worker.js'));
    if (worker) {
      extensionId = new URL(worker.url).host;
      workerTarget = worker;
      break;
    }
    await sleep(250);
  }
  if (!extensionId) throw new Error('扩展没有加载');

  // 直接把后端配置写进扩展存储，省掉连接页
  const worker = await CDP.connect(workerTarget.webSocketDebuggerUrl);
  await worker.send('Runtime.enable');
  await worker.evaluate(`chrome.storage.local.set({ backendConfig: {
    baseUrl: ${JSON.stringify(backendUrl)},
    token: ${JSON.stringify(token)},
    localAirlines: ['112','160','784','932','999','014','235','086','695'],
    localConcurrency: 1,
    localIntervalMinutes: 15,
    localScreenshot: true,
  } })`);

  const pageTarget = await (await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: 'PUT' })).json();
  panel = await CDP.connect(pageTarget.webSocketDebuggerUrl);
  await panel.send('Page.enable');
  await panel.send('Runtime.enable');
  await panel.send('Page.navigate', { url: `chrome-extension://${extensionId}/panel.html` });
  await sleep(2500);

  const headers = token ? `{ 'Content-Type': 'application/json', Authorization: 'Bearer ${token}' }` : `{ 'Content-Type': 'application/json' }`;
  const results = [];
  for (const awb of awbs) {
    console.log(`\n查询 ${awb} …`);
    // 确保在后端跟踪表里（回传需要）
    const added = await panel.evaluate(`fetch(${JSON.stringify(`${backendUrl}/api/workbench/shipments`)}, {
      method: 'POST', headers: ${headers}, body: JSON.stringify({ awbs: [${JSON.stringify(awb)}], source: 'extension' }),
    }).then((response) => response.json()).catch((error) => ({ error: String(error) }))`);
    if (added?.error) {
      console.log(`  加入跟踪失败：${added.error}`);
    }

    const started = Date.now();
    const response = await panel.evaluate(`chrome.runtime.sendMessage({
      type: 'local/query', payload: { awb: ${JSON.stringify(awb)} },
    })`);
    const data = response?.data;
    const seconds = Math.round((Date.now() - started) / 1000);
    if (!data) {
      console.log(`  没有返回（${seconds}s）：${response?.error ?? '未知错误'}`);
      results.push({ awb, ok: false, error: response?.error ?? '没有返回' });
      continue;
    }
    console.log(`  ${data.ok ? '成功' : '失败'}（${seconds}s）`);
    if (data.error) console.log(`  错误：${data.error}`);
    for (const record of data.records ?? []) {
      console.log(`  - ${record.flight_no ?? '—'} ${record.origin ?? ''}→${record.destination ?? ''} ` +
        `起飞 ${record.departure_time ?? '—'} 落地 ${record.arrival_time ?? '—'} ${record.arrival_kind ?? ''} ` +
        `${record.status ?? ''}${record.pieces != null ? ` ${record.pieces}件` : ''}` +
        `${record.batch_label ? ` 批次 ${record.batch_label}` : ''}`);
    }
    if (data.outcome?.event) console.log(`  后端事件：${data.outcome.event}（入队通知 ${data.outcome.queued ?? 0} 条）`);
    results.push({ awb, ok: Boolean(data.ok), error: data.error ?? null, count: data.records?.length ?? 0 });
    await sleep(1200);
  }

  const passed = results.filter((item) => item.ok).length;
  console.log(`\n=== 汇总 ${passed}/${results.length} 成功 ===`);
  for (const item of results) {
    console.log(`${item.ok ? '✓' : '✗'} ${item.awb}${item.ok ? ` · ${item.count} 条` : ` · ${item.error}`}`);
  }
  process.exitCode = passed === results.length ? 0 : 1;
} catch (error) {
  console.error('联调失败：', error.message);
  process.exitCode = 1;
} finally {
  panel?.socket.close();
  if (!keep) {
    child.kill();
    await sleep(400);
    await rm(profile, { recursive: true, force: true }).catch(() => {});
  }
}