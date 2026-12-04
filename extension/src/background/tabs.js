// 查询窗口与标签页管理。
//
// 所有航司查询都在「真实标签页」里执行：打开该航司的追踪页，注入适配器脚本，
// 让它用页面自己的 Cookie / 请求环境去查。这样才不需要服务器代理、也不会被
// 站点的反爬拦住；截图也直接从同一个页面取。

const state = {
  windowId: null,
  tabs: new Map(), // code -> tabId
  lastUsed: new Map(),
};

const TAB_TIMEOUT = 90000;

function withTimeout(promise, ms, label) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`等待${label}超时`)), ms);
    promise.then(
      (value) => { clearTimeout(timer); resolve(value); },
      (error) => { clearTimeout(timer); reject(error); },
    );
  });
}

/**
 * 等页面可交互。
 *
 * 航司站点常挂着广告/统计脚本导致 status 长期停在 loading，
 * 所以「complete 或者已经 interactive 且过了 8 秒」都算可以开始跑适配器，
 * 剩下的等待交给适配器自己的 waitFor 选择器。
 */
async function waitReady(tabId, timeout = TAB_TIMEOUT) {
  const started = Date.now();
  let lastProbe = 0;
  for (;;) {
    let tab;
    try {
      tab = await chrome.tabs.get(tabId);
    } catch {
      throw new Error('查询标签页已被关闭');
    }
    if (tab.status === 'complete') return tab;

    const now = Date.now();
    if (now - lastProbe > 3000) {
      lastProbe = now;
      try {
        const [result] = await chrome.scripting.executeScript({
          target: { tabId },
          func: () => document.readyState,
        });
        const state = result?.result;
        if (state && state !== 'loading' && now - started > 8000) return tab;
      } catch {
        /* 页面还在导航，下一轮再试 */
      }
    }
    if (now - started > timeout) {
      throw new Error(`页面加载超时（${Math.round(timeout / 1000)} 秒），站点可能较慢或被风控`);
    }
    await new Promise((resolve) => setTimeout(resolve, 300));
  }
}

async function windowAlive(windowId) {
  if (!windowId) return false;
  try {
    await chrome.windows.get(windowId);
    return true;
  } catch {
    return false;
  }
}

/** 拿到（必要时创建）承载查询标签页的窗口。 */
export async function ensureWindow({ visible = false } = {}) {
  if (await windowAlive(state.windowId)) {
    if (visible) {
      await chrome.windows.update(state.windowId, { focused: true, state: 'normal' }).catch(() => {});
    }
    return state.windowId;
  }
  const created = await chrome.windows.create({
    url: 'about:blank',
    type: 'popup',
    focused: visible,
  });
  state.windowId = created.id;
  if (!visible) await chrome.windows.update(created.id, { focused: false }).catch(() => {});
  return state.windowId;
}

async function tabAlive(tabId) {
  if (!tabId) return false;
  try {
    const tab = await chrome.tabs.get(tabId);
    return Boolean(tab);
  } catch {
    return false;
  }
}

async function waitComplete(tabId, timeout = TAB_TIMEOUT) {
  return waitReady(tabId, timeout);
}

/**
 * 等页面「稳定」：很多站点加载完会做一次前端跳转（语言/地区/登录态），
 * 跳转会让注入的脚本上下文直接销毁，所以注入前先确认 URL 连续两次没变。
 */
async function stabilize(tabId, { quiet = 1200, timeout = 8000 } = {}) {
  const started = Date.now();
  let lastUrl = '';
  let stableSince = 0;
  while (Date.now() - started < timeout) {
    let url = '';
    try {
      const tab = await chrome.tabs.get(tabId);
      url = tab.url || tab.pendingUrl || '';
    } catch {
      return;
    }
    if (url && url === lastUrl) {
      if (!stableSince) stableSince = Date.now();
      if (Date.now() - stableSince >= quiet) return;
    } else {
      lastUrl = url;
      stableSince = 0;
    }
    await new Promise((resolve) => setTimeout(resolve, 300));
  }
}

function samePage(current, wanted) {
  if (!current || !wanted) return false;
  try {
    const left = new URL(current);
    const right = new URL(wanted);
    return left.origin === right.origin && left.pathname === right.pathname
      && left.search === right.search && left.hash === right.hash;
  } catch {
    return current === wanted;
  }
}

/**
 * 确保某航司有一个可用的查询标签页，并停在期望的地址上。
 * @param {object} airline catalog 条目
 * @param {{url?: string, visible?: boolean}} options
 *        url 用于带查询参数的站点（如 235/932），每次换单号都要重新导航
 */
export async function ensureTab(airline, options = {}) {
  const { visible = false } = options;
  const wanted = options.url || airline.page;
  const windowId = await ensureWindow({ visible });

  let tabId = state.tabs.get(airline.code);
  if (tabId && !(await tabAlive(tabId))) {
    state.tabs.delete(airline.code);
    tabId = null;
  }

  if (!tabId) {
    const tab = await chrome.tabs.create({
      windowId,
      url: wanted,
      active: true,
    });
    tabId = tab.id;
    state.tabs.set(airline.code, tabId);
    // 建窗时 Chrome 会自带一个空白标签页：删掉它，避免任务栏图标点开是一片空白
    const siblings = await chrome.tabs.query({ windowId }).catch(() => []);
    for (const sibling of siblings) {
      if (!sibling.id || sibling.id === tabId) continue;
      const url = sibling.url || sibling.pendingUrl || '';
      if (url === '' || url === 'about:blank' || url.startsWith('chrome://newtab') || url === 'chrome://new-tab-page/') {
        await chrome.tabs.remove(sibling.id).catch(() => {});
      }
    }
    await waitComplete(tabId);
    await stabilize(tabId);
    return { tabId, windowId, created: true, navigated: true };
  }

  let navigated = false;
  const current = await chrome.tabs.get(tabId).catch(() => null);
  if (!current) {
    state.tabs.delete(airline.code);
    return ensureTab(airline, options);
  }
  if (!samePage(current.url, wanted)) {
    await chrome.tabs.update(tabId, { url: wanted });
    await waitComplete(tabId);
    await stabilize(tabId);
    navigated = true;
  }
  if (visible) {
    await chrome.tabs.update(tabId, { active: true }).catch(() => {});
    await chrome.windows.update(windowId, { focused: true, state: 'normal' }).catch(() => {});
  }
  return { tabId, windowId, created: false, navigated };
}

export async function reloadTab(tabId) {
  await chrome.tabs.reload(tabId, { bypassCache: false });
  await waitComplete(tabId);
}

export async function focusTab(tabId) {
  try {
    const tab = await chrome.tabs.get(tabId);
    await chrome.tabs.update(tabId, { active: true });
    await chrome.windows.update(tab.windowId, { focused: true, state: 'normal' });
  } catch {
    /* 标签页已关闭 */
  }
}

export async function closeTab(code) {
  const tabId = state.tabs.get(code);
  state.tabs.delete(code);
  if (!tabId) return;
  await chrome.tabs.remove(tabId).catch(() => {});
  // 窗口里没标签页了就一起关掉，别在任务栏留一个空白窗口
  if (state.windowId && (await windowAlive(state.windowId))) {
    const tabs = await chrome.tabs.query({ windowId: state.windowId }).catch(() => []);
    if (!tabs.length) {
      await chrome.windows.remove(state.windowId).catch(() => {});
      state.windowId = null;
    }
  }
}

/** 注入适配器依赖脚本（shared -> runtime -> 航司脚本 -> runner）。 */
export async function injectScripts(tabId, files) {
  await chrome.scripting.executeScript({ target: { tabId }, files });
}

/**
 * 在页面里执行一次查询。
 * @param {number} tabId
 * @param {{awb: string, code: string, timeout?: number}} params
 */
export async function runAdapter(tabId, params) {
  const results = await chrome.scripting.executeScript({
    target: { tabId },
    func: (input) => globalThis.__AT_RUN(input),
    args: [params],
  });
  const value = results?.[0]?.result;
  if (!value) throw new Error('页面没有返回查询结果（可能页面被刷新或关闭）');
  return value;
}

/** 等页面内人工操作完成（验证码/滑块）时用：轮询页面是否还能响应。 */
export async function ping(tabId) {
  try {
    const results = await chrome.scripting.executeScript({
      target: { tabId },
      func: () => ({ href: location.href, ready: document.readyState }),
    });
    return results?.[0]?.result ?? null;
  } catch {
    return null;
  }
}

function dataUrlToBlob(dataUrl) {
  const [header, payload] = String(dataUrl).split(',');
  const mime = /data:([^;]+)/.exec(header)?.[1] ?? 'image/jpeg';
  const binary = atob(payload);
  const bytes = new Uint8Array(binary.length);
  for (let index = 0; index < binary.length; index += 1) bytes[index] = binary.charCodeAt(index);
  return new Blob([bytes], { type: mime });
}

/**
 * 截图：优先用调试协议抓整页（后台标签页也能抓），失败再退回可见区域截图。
 * @param {number} tabId
 * @param {{fullPage?: boolean, quality?: number}} [options]
 * @returns {Promise<{blob: Blob, width: number, height: number, mode: string}>}
 */
export async function captureScreenshot(tabId, options = {}) {
  const { fullPage = true, quality = 70 } = options;
  const tab = await chrome.tabs.get(tabId).catch(() => null);
  if (!tab) throw new Error('截图失败：标签页已关闭');
  // 很多机器上 captureVisibleTab 要求窗口在前台，debugger 也更稳：先激活再截
  await chrome.windows.update(tab.windowId, { focused: true }).catch(() => {});
  await chrome.tabs.update(tabId, { active: true }).catch(() => {});
  await new Promise((done) => setTimeout(done, 350));

  let lastError = null;
  for (let attempt = 0; attempt < 2; attempt += 1) {
    try {
      await chrome.debugger.attach({ tabId }, '1.3');
      try {
        const metrics = await chrome.debugger.sendCommand({ tabId }, 'Page.getLayoutMetrics').catch(() => null);
        const shot = await chrome.debugger.sendCommand({ tabId }, 'Page.captureScreenshot', {
          format: 'jpeg',
          quality,
          captureBeyondViewport: fullPage,
          fromSurface: true,
        });
        if (!shot?.data) throw new Error('返回空图片');
        const blob = dataUrlToBlob(`data:image/jpeg;base64,${shot.data}`);
        const size = metrics?.cssContentSize ?? metrics?.contentSize ?? null;
        return { blob, width: Math.round(size?.width ?? 0), height: Math.round(size?.height ?? 0), mode: 'debugger' };
      } finally {
        await chrome.debugger.detach({ tabId }).catch(() => {});
      }
    } catch (error) {
      lastError = error;
    }

    try {
      const dataUrl = await withTimeout(
        chrome.tabs.captureVisibleTab(tab.windowId, { format: 'jpeg', quality }),
        15000,
        '截图',
      );
      if (!dataUrl) throw new Error('返回空图片');
      return { blob: dataUrlToBlob(dataUrl), width: 0, height: 0, mode: 'visible' };
    } catch (error) {
      lastError = error;
    }
    await new Promise((done) => setTimeout(done, 500));
  }
  throw new Error(`截图失败：${lastError?.message || '未知错误'}`);
}

/** 缩小 + 重新压缩，控制企微图片消息的体积。 */
export async function compressImage(blob, { maxWidth = 1280, quality = 0.72 } = {}) {
  try {
    const bitmap = await createImageBitmap(blob);
    const scale = Math.min(1, maxWidth / bitmap.width);
    const width = Math.max(1, Math.round(bitmap.width * scale));
    const height = Math.max(1, Math.round(bitmap.height * scale));
    const canvas = new OffscreenCanvas(width, height);
    const context = canvas.getContext('2d');
    context.drawImage(bitmap, 0, 0, width, height);
    const output = await canvas.convertToBlob({ type: 'image/jpeg', quality });
    bitmap.close?.();
    return { blob: output, width, height };
  } catch {
    return { blob, width: 0, height: 0 };
  }
}

/** 当前窗口/标签页状态（面板「设置」里展示）。 */
export function tabStatus() {
  return {
    windowId: state.windowId,
    tabs: [...state.tabs.entries()].map(([code, tabId]) => ({ code, tabId })),
  };
}

export async function closeAllTabs() {
  for (const code of [...state.tabs.keys()]) await closeTab(code);
  if (state.windowId && await windowAlive(state.windowId)) {
    await chrome.windows.remove(state.windowId).catch(() => {});
  }
  state.windowId = null;
}