// 本地查询引擎：按需查询，由面板列表/详情里的「插件查询」按钮触发。
//
// 不维护「哪些航司归插件」的名单，也不跑定时任务：点哪一条查哪一条。
// 结果回传后端，由后端走正常的入库/分批/通知链路。

import { airlineForAWB, scriptsFor } from './catalog.js';
import * as tabs from './tabs.js';
import { backend, loadConfig } from '../shared/backend-client.js';

const progress = new Map(); // awb -> {message, level, at}
const running = new Map(); // code -> awb（同一航司串行，避免共用一个标签页时互相踩踏）
const chains = new Map(); // code -> Promise
let keepaliveTimer = null;

function broadcast(event, payload) {
  try {
    chrome.runtime.sendMessage({ type: 'event', event, payload }).catch(() => {});
  } catch {
    /* 没有打开的页面 */
  }
}

function keepalive(on) {
  if (on && !keepaliveTimer) {
    keepaliveTimer = setInterval(() => {
      chrome.runtime.getPlatformInfo().catch(() => {});
    }, 20000);
  } else if (!on && keepaliveTimer) {
    clearInterval(keepaliveTimer);
    keepaliveTimer = null;
  }
}

function withTimeout(promise, ms, label) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => {
      const error = new Error(`等待${label}超时（${Math.round(ms / 1000)} 秒）`);
      error.name = 'TimeoutError';
      reject(error);
    }, ms);
    promise.then(
      (value) => { clearTimeout(timer); resolve(value); },
      (error) => { clearTimeout(timer); reject(error); },
    );
  });
}

function normalizeRecords(raw) {
  if (!Array.isArray(raw)) return [];
  return raw
    .filter((record) => record && typeof record === 'object')
    .map((record) => ({
      flight_no: record.flight_no ?? record.flightNo ?? null,
      origin: record.origin ?? null,
      destination: record.destination ?? null,
      pieces: typeof record.pieces === 'number' ? record.pieces : null,
      departure_time: record.departure_time ?? record.departureTime ?? null,
      arrival_time: record.arrival_time ?? record.arrivalTime ?? null,
      arrival_kind: record.arrival_kind ?? record.arrivalKind ?? null,
      status: record.status ?? null,
      batch_label: record.batch_label ?? record.batchLabel ?? null,
      milestones: record.milestones,
    }));
}

/** 连接信息在本地；插件开关来自后端 plugin-settings。 */
async function loadEffectiveConfig() {
  const base = await loadConfig();
  let plugin = null;
  try {
    plugin = await backend.pluginSettings(base);
  } catch (error) {
    console.warn('[arrivaltracker] 读取后端插件配置失败', error.message);
  }
  return { ...base };
}

/** 把目录里的页面模板（{code}/{serial}/{awb}）渲染成本次查询的具体地址。 */
export function renderAirlineUrl(airline, awb) {
  const text = String(awb ?? '');
  const code = text.slice(0, 3);
  const serial = text.includes('-') ? text.slice(4) : text.slice(3);
  return String(airline.page || '')
    .replace(/\{code\}/g, code)
    .replace(/\{serial\}/g, serial)
    .replace(/\{awb\}/g, text);
}

/** 在真实标签页里跑一次适配器（含会话失效重试）。 */
async function execute(awb, airline, options = {}) {
  const started = Date.now();
  const visible = Boolean(airline.interactive);
  const targetUrl = renderAirlineUrl(airline, awb);
  let tabId = null;
  let lastError = null;
  keepalive(true);

  for (let attempt = 0; attempt < 2; attempt += 1) {
    try {
      const ensured = await tabs.ensureTab(airline, { visible, url: targetUrl });
      tabId = ensured.tabId;
      if (attempt > 0 || (!ensured.created && !ensured.navigated && airline.reloadEachRun)) {
        await tabs.reloadTab(tabId);
      }
      await tabs.injectScripts(tabId, scriptsFor(airline));
      const raw = await withTimeout(
        tabs.runAdapter(tabId, { awb, code: airline.code, timeout: airline.timeout, quick: Boolean(options.quick) }),
        airline.timeout + 20000,
        '航司页面查询',
      );
      if (raw?.ok === false && raw.errorCode === 'session' && attempt === 0) {
        broadcast('progress', { awb, message: '航司会话已过期，重新加载页面后重试…', level: 'warn' });
        continue;
      }
      return {
        ok: raw?.ok === true,
        records: normalizeRecords(raw?.records),
        error: raw?.ok === false ? (raw.error || '查询失败') : null,
        errorCode: raw?.errorCode ?? null,
        sourceUrl: raw?.url || airline.page,
        durationMs: raw?.durationMs ?? (Date.now() - started),
        tabId,
      };
    } catch (error) {
      lastError = error;
      if (attempt === 0 && /Frame|removed|closed|No tab|没有返回查询结果/i.test(String(error?.message))) {
        await tabs.closeTab(airline.code).catch(() => {});
        continue;
      }
    }
  }
  return {
    ok: false,
    records: [],
    error: lastError?.name === 'TimeoutError' ? lastError.message : (lastError?.message || '查询失败'),
    errorCode: lastError?.name === 'TimeoutError' ? 'timeout' : 'error',
    sourceUrl: airline.page,
    durationMs: Date.now() - started,
    tabId,
  };
}

async function reportFailure(config, awb, message) {
  try {
    await backend.report(config, awb, { ok: false, error: message, source: 'browser' });
  } catch {
    /* 忽略：面板会通过后端列表看到旧错误 */
  }
}

/**
 * 插件查询的公共站点：AWBHub 聚合追踪（服务端渲染、无需登录）。
 * 先查它，查不到再回落到航司自己的适配器。
 */
export const AWBHUB_AIRLINE = {
  code: 'AWBHUB',
  name: 'AWBHub',
  page: 'https://awbhub.com/zh-cn/track/{awb}',
  script: 'src/page/airlines/awbhub.js',
  timeout: 60000,
  reloadEachRun: false,
  // AWBHub 的结果依赖前端水合：后台标签页会被节流卡在「正在获取…」，
  // 所以这个兜底标签页必须放在可见窗口里（和需要人工验证的站点一样处理）。
  interactive: true,
};

/** 把一次查询结果回传后端，同时广播给面板。 */
async function finalize(awb, airline, outcome, config) {
  running.set(airline.code, awb);
  broadcast('checking', { awb, code: airline.code, name: airline.name });
  try {
    const report = {
      ok: outcome.ok,
      error: outcome.error ?? '',
      records: outcome.records,
      source_url: outcome.sourceUrl,
      source: 'browser',
      duration_ms: outcome.durationMs,
    };

    let applied = null;
    try {
      const response = await backend.report(config, awb, report);
      applied = response?.outcome ?? null;
    } catch (error) {
      outcome.error = `结果没写回后端：${error.message}`;
      outcome.ok = false;
    }

    broadcast('result', {
      awb,
      ok: outcome.ok,
      error: outcome.error,
      code: airline.code,
      name: airline.name,
      durationMs: outcome.durationMs,
      event: applied?.event ?? '',
    });
    return { ...outcome, airline: { code: airline.code, name: airline.name }, outcome: applied };
  } finally {
    running.delete(airline.code);
    if (!running.size) {
      // 查询结束后把查询窗口收掉，避免任务栏长期挂一个插件窗口
      setTimeout(() => {
        if (!running.size) void tabs.closeAllTabs().catch(() => {});
      }, 8000);
    }
  }
}

/** 先跑航司自己的适配器，失败再用 AWBHub 兜底；两者都失败时保留更具体的错误。 */
async function runOne(awb, config) {
  const dedicated = airlineForAWB(awb);
  if (dedicated) {
    // 先「快速」跑一遍：遇到验证码/拦截不等人，马上换 AWBHub
    const quick = await execute(awb, dedicated, { quick: true });
    if (quick.ok) return finalize(awb, dedicated, quick, config);

    const hubOutcome = await execute(awb, AWBHUB_AIRLINE);
    if (hubOutcome.ok) return finalize(awb, AWBHUB_AIRLINE, hubOutcome, config);
    noteProgress(awb, `AWBHub 兜底失败：${hubOutcome.error || '没有返回数据'}`, 'warn');

    // AWBHub 也没有：如果失败原因是要人机验证，再回到航司站点，这次允许用户处理验证
    if (quick.errorCode === 'session') {
      const patient = await execute(awb, dedicated, { quick: false });
      return finalize(awb, dedicated, patient, config);
    }
    return finalize(awb, dedicated, quick, config);
  }

  const hubOutcome = await execute(awb, AWBHUB_AIRLINE);
  return finalize(awb, AWBHUB_AIRLINE, hubOutcome, config);
}

/** 同一航司串行：共用查询标签页，避免两次查询互相覆盖。 */
async function doQuery(awb) {
  const config = await loadEffectiveConfig();
  const code = String(awb).slice(0, 3);
  const previous = chains.get(code) ?? Promise.resolve();
  const task = previous.catch(() => {}).then(() => runOne(awb, config));
  chains.set(code, task);
  try {
    return await task;
  } finally {
    if (chains.get(code) === task) chains.delete(code);
    if (!running.size) keepalive(false);
  }
}

/** 面板按钮入口：查一条并回传后端（先 AWBHub，再航司适配器）。 */
export async function queryOne(awb) {
  const result = await doQuery(awb);
  return { ...result, awb };
}

export function noteProgress(awb, message, level = 'info') {
  if (!awb) return;
  progress.set(awb, { message, level, at: Date.now() });
  broadcast('progress', { awb, message, level });
}

export function status() {
  return {
    running: [...running.values()],
    progress: Object.fromEntries(progress),
    ...tabs.tabStatus(),
  };
}