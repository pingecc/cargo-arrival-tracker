// 航司页面内的运行时（注入到扩展的 isolated world）。
//
// 为什么要在页面里跑：查询用的是用户自己的浏览器——真实 Cookie、真实 TLS 指纹、
// 真实 JS 环境，站点拿到的请求和用户手点「查询」时一模一样。这也是插件能查
// 服务器版查不到的航司、并顺手截图的原因。
//
// 本文件是普通脚本（非 ES Module），依赖先注入的 shared/awb.js 与 shared/time.js
// （它们把纯函数挂在 globalThis.__AT_SHARED 上）。
(function (root) {
  'use strict';

  const SHARED = root.__AT_SHARED || {};
  const AWB = SHARED.awb || {};
  const TIME = SHARED.time || {};

  const VERSION = '1.0.0';

  // =========================================================================
  // 错误
  // =========================================================================

  class ATError extends Error {
    constructor(message, options = {}) {
      super(message);
      this.name = 'ATError';
      this.code = options.code || 'adapter-error';
      this.rawExcerpt = options.rawExcerpt || '';
      this.retryable = Boolean(options.retryable);
    }
  }

  class TimeoutError extends ATError {
    constructor(message) {
      super(message, { code: 'timeout' });
      this.name = 'TimeoutError';
    }
  }

  // =========================================================================
  // 基础
  // =========================================================================

  function sleep(ms) {
    return new Promise((resolve) => setTimeout(resolve, Math.max(0, ms)));
  }

  function withTimeout(promise, ms, label = '操作') {
    if (!ms || ms <= 0) return promise;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        reject(new TimeoutError(`等待${label}超时（${Math.round(ms / 1000)} 秒）`));
      }, ms);
      promise.then(
        (value) => { clearTimeout(timer); resolve(value); },
        (error) => { clearTimeout(timer); reject(error); },
      );
    });
  }

  /**
   * 轮询直到 fn 返回真值。
   * @param {() => any} fn
   * @param {{timeout?: number, interval?: number, label?: string}} [options]
   */
  async function waitFor(fn, options = {}) {
    const { timeout = 20000, interval = 250, label = '条件' } = options;
    const started = Date.now();
    for (;;) {
      let value;
      try {
        value = await fn();
      } catch (error) {
        value = null;
      }
      if (value) return value;
      if (Date.now() - started >= timeout) {
        throw new TimeoutError(`等待${label}超时（${Math.round(timeout / 1000)} 秒）`);
      }
      await sleep(interval);
    }
  }

  function report(message, level = 'info') {
    try {
      root.chrome?.runtime?.sendMessage?.({
        type: 'page/progress',
        payload: { message, level, url: location.href, at: Date.now() },
      });
    } catch {
      /* 页面被冻结或扩展上下文失效时忽略 */
    }
  }

  function debug(...args) {
    try {
      console.debug('[arrivaltracker]', ...args);
    } catch {
      /* ignore */
    }
  }

  // =========================================================================
  // HTTP：默认带上 Cookie，出错时给出可读原因
  // =========================================================================

  function buildBody(options) {
    const headers = { ...(options.headers || {}) };
    let body = options.body;
    if (options.json !== undefined) {
      body = JSON.stringify(options.json);
      if (!headers['Content-Type'] && !headers['content-type']) {
        headers['Content-Type'] = 'application/json';
      }
    } else if (options.form !== undefined) {
      const params = options.form instanceof URLSearchParams
        ? options.form
        : new URLSearchParams(Object.entries(options.form).map(([key, value]) => [key, String(value ?? '')]));
      body = params;
      if (!headers['Content-Type'] && !headers['content-type']) {
        headers['Content-Type'] = 'application/x-www-form-urlencoded';
      }
    }
    return { body, headers };
  }

  /**
   * 发一个请求。
   * @param {string} url
   * @param {object} [options] method/headers/json/form/body/timeout/credentials/retries
   * @returns {Promise<{status: number, ok: boolean, text: string, url: string, headers: Headers, kind: string}>}
   */
  /**
   * 后台代发请求：页面里的 fetch 受 CORS 限制（跨域接口常被拦），
   * 后台有 host 权限，不受页面 CORS 约束，用来兜底跨域接口。
   */
  async function requestViaBackground(url, options = {}) {
    const { method = 'GET', headers = {}, timeout = 30000 } = options;
    const { body } = buildBody(options);
    const response = await root.chrome?.runtime?.sendMessage?.({
      type: 'http/proxy',
      payload: {
        url,
        method,
        headers,
        body: typeof body === 'string' ? body : (body ? String(body) : null),
        timeout,
      },
    });
    if (!response?.ok) {
      throw new ATError(response?.error || '后台代发请求失败', { code: 'network' });
    }
    const data = response.data;
    const binary = atob(data.base64 || '');
    const bytes = new Uint8Array(binary.length);
    for (let index = 0; index < binary.length; index += 1) bytes[index] = binary.charCodeAt(index);
    const text = new TextDecoder('utf-8').decode(bytes);
    return {
      status: data.status,
      ok: data.status >= 200 && data.status < 300,
      text,
      buffer: bytes.buffer,
      url: data.url || url,
      headers: new Headers(),
      viaBackground: true,
    };
  }

  async function request(url, options = {}) {
    const {
      method = 'GET',
      timeout = 30000,
      credentials = 'include',
      retries = 0,
      retryDelay = 1200,
      kind = 'text',
      redirect = 'follow',
    } = options;
    const { body, headers } = buildBody(options);

    let lastError = null;
    for (let attempt = 0; attempt <= retries; attempt += 1) {
      const controller = new AbortController();
      const timer = setTimeout(() => controller.abort(), timeout);
      try {
        const response = await fetch(url, {
          method,
          headers,
          body,
          credentials,
          redirect,
          signal: controller.signal,
        });
        const buffer = kind === 'buffer' ? await response.arrayBuffer() : null;
        const text = kind === 'buffer' ? '' : await response.text();
        return {
          status: response.status,
          ok: response.ok,
          text,
          buffer,
          url: response.url || url,
          headers: response.headers,
          kind,
        };
      } catch (error) {
        lastError = error;
        // CORS / 网络层失败时换后台代发（服务器版能查的跨域接口就是靠这条通道）
        if (error?.name !== 'AbortError' && typeof root.chrome?.runtime?.sendMessage === 'function') {
          try {
            return await requestViaBackground(url, options);
          } catch {
            /* 后台也失败，保留原始错误 */
          }
        }
        if (attempt < retries) await sleep(retryDelay * (attempt + 1));
      } finally {
        clearTimeout(timer);
      }
    }
    const reason = lastError?.name === 'AbortError'
      ? `请求超时（${Math.round(timeout / 1000)} 秒）`
      : (lastError?.message || String(lastError));
    throw new ATError(`请求 ${url} 失败：${reason}`, { code: 'network', retryable: true });
  }

  function excerpt(text, limit = 500) {
    const value = String(text ?? '').replace(/\s+/g, ' ').trim();
    return value.length > limit ? `${value.slice(0, limit)}…` : value;
  }

  async function json(url, options = {}) {
    const response = await request(url, options);
    if (response.status === 404) {
      throw new ATError(`接口返回 404（未查询到记录）：${url}`, { code: 'not-found' });
    }
    if (response.status >= 400) {
      throw new ATError(`接口返回 HTTP ${response.status}：${excerpt(response.text, 300)}`, {
        code: 'http', rawExcerpt: excerpt(response.text),
      });
    }
    const text = response.text.trim();
    if (!text) throw new ATError('接口返回了空内容', { code: 'empty' });
    try {
      return JSON.parse(text);
    } catch {
      throw new ATError(`接口返回了非 JSON 内容：${excerpt(text, 300)}`, {
        code: 'bad-json', rawExcerpt: excerpt(text),
      });
    }
  }

  async function text(url, options = {}) {
    const response = await request(url, options);
    if (response.status >= 400) {
      throw new ATError(`页面返回 HTTP ${response.status}：${url}`, {
        code: 'http', rawExcerpt: excerpt(response.text),
      });
    }
    return response.text;
  }

  /** 按 GB18030 解码（东航等老站点的页面是 GBK）。 */
  async function gbText(url, options = {}) {
    const response = await request(url, { ...options, kind: 'buffer' });
    const bytes = new Uint8Array(response.buffer);
    let decoded;
    try {
      decoded = new TextDecoder('gb18030').decode(bytes);
    } catch {
      decoded = new TextDecoder('utf-8').decode(bytes);
    }
    return { text: decoded, status: response.status, url: response.url };
  }

  function cookies() {
    const result = {};
    for (const part of String(document.cookie || '').split(';')) {
      const index = part.indexOf('=');
      if (index < 0) continue;
      result[part.slice(0, index).trim()] = part.slice(index + 1).trim();
    }
    return result;
  }

  /**
   * 读 HttpOnly Cookie（document.cookie 读不到）。由后台用 chrome.cookies 代取。
   * @param {string} [url] 默认当前页面
   * @returns {Promise<Record<string,string>>}
   */
  async function getCookies(url = location.href) {
    try {
      const response = await root.chrome?.runtime?.sendMessage?.({ type: 'cookies/get', payload: { url } });
      return response?.data?.cookies || response?.cookies || {};
    } catch {
      return {};
    }
  }

  // =========================================================================
  // DOM
  // =========================================================================

  function q(selector, scope) {
    try {
      return (scope || document).querySelector(selector);
    } catch {
      return null;
    }
  }

  function qa(selector, scope) {
    try {
      return Array.from((scope || document).querySelectorAll(selector));
    } catch {
      return [];
    }
  }

  function textOf(target) {
    if (!target) return '';
    const element = typeof target === 'string' ? q(target) : target;
    if (!element) return '';
    const value = element.innerText ?? element.textContent ?? '';
    return String(value).replace(/\s+/g, ' ').trim();
  }

  function textsOf(selector, scope) {
    return qa(selector, scope).map((element) => textOf(element));
  }

  function isVisible(element) {
    if (!element) return false;
    if (!element.getClientRects().length) return false;
    const style = getComputedStyle(element);
    return style.visibility !== 'hidden' && style.display !== 'none' && Number(style.opacity || 1) > 0;
  }

  /** 原生 setter 写值 + 触发 input/change，兼容 React / Vue / 原生表单。 */
  function fill(target, value) {
    const element = typeof target === 'string' ? q(target) : target;
    if (!element) throw new ATError(`找不到输入框：${String(target)}`, { code: 'dom' });
    const text = String(value ?? '');
    const prototype = element instanceof HTMLTextAreaElement
      ? HTMLTextAreaElement.prototype
      : HTMLInputElement.prototype;
    const setter = Object.getOwnPropertyDescriptor(prototype, 'value')?.set;
    element.focus?.();
    if (setter) setter.call(element, text);
    else element.value = text;
    element.dispatchEvent(new Event('input', { bubbles: true }));
    element.dispatchEvent(new Event('change', { bubbles: true }));
    element.dispatchEvent(new KeyboardEvent('keyup', { bubbles: true, key: 'Unidentified' }));
    return element;
  }

  function type(target, value) {
    const element = typeof target === 'string' ? q(target) : target;
    if (!element) throw new ATError(`找不到输入框：${String(target)}`, { code: 'dom' });
    element.focus?.();
    fill(element, '');
    for (const char of String(value ?? '')) {
      element.dispatchEvent(new KeyboardEvent('keydown', { bubbles: true, key: char }));
      element.dispatchEvent(new KeyboardEvent('keypress', { bubbles: true, key: char }));
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set;
      if (setter) setter.call(element, `${element.value}${char}`);
      else element.value += char;
      element.dispatchEvent(new Event('input', { bubbles: true }));
      element.dispatchEvent(new KeyboardEvent('keyup', { bubbles: true, key: char }));
    }
    element.dispatchEvent(new Event('change', { bubbles: true }));
    return element;
  }

  function click(target) {
    const element = typeof target === 'string' ? q(target) : target;
    if (!element) throw new ATError(`找不到可点击元素：${String(target)}`, { code: 'dom' });
    const rect = element.getBoundingClientRect();
    const options = {
      bubbles: true, cancelable: true, view: window,
      clientX: rect.left + rect.width / 2, clientY: rect.top + rect.height / 2,
    };
    for (const type of ['pointerdown', 'mousedown', 'pointerup', 'mouseup', 'click']) {
      const Ctor = type.startsWith('pointer') && root.PointerEvent ? PointerEvent : MouseEvent;
      element.dispatchEvent(new Ctor(type, options));
    }
    return element;
  }

  /** 按文字点按钮（可限定容器与标签名，可排除含某些文字的项）。 */
  function clickText(text, options = {}) {
    const {
      root: scope = document, tag = 'button,a,input,[role=button],div,span,li',
      exact = false, avoid = '', index = 0,
    } = options;
    const wanted = String(text).toLowerCase();
    const avoidText = String(avoid).toLowerCase();
    const candidates = qa(tag, scope).filter((element) => {
      const value = textOf(element).toLowerCase();
      if (!value) return false;
      if (avoidText && value.includes(avoidText)) return false;
      return exact ? value === wanted : value.includes(wanted);
    });
    const target = candidates[index];
    if (!target) throw new ATError(`找不到文字为「${text}」的按钮`, { code: 'dom' });
    return click(target);
  }

  function press(key, target) {
    const element = typeof target === 'string' ? q(target) : (target || document.activeElement || document.body);
    if (!element) return;
    const keyCode = { Enter: 13, Tab: 9, Escape: 27, ArrowDown: 40, ArrowUp: 38, Space: 32 }[key] ?? 0;
    for (const type of ['keydown', 'keypress', 'keyup']) {
      element.dispatchEvent(new KeyboardEvent(type, { bubbles: true, cancelable: true, key, keyCode, which: keyCode }));
    }
    if (key === 'Enter') {
      // 有些老表单只监听 form 的 submit
      const form = element.closest?.('form');
      if (form) form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    }
  }

  function selectOption(target, value) {
    const element = typeof target === 'string' ? q(target) : target;
    if (!element) throw new ATError(`找不到下拉框：${String(target)}`, { code: 'dom' });
    element.value = String(value);
    element.dispatchEvent(new Event('input', { bubbles: true }));
    element.dispatchEvent(new Event('change', { bubbles: true }));
    return element;
  }

  function check(target, checked = true) {
    const element = typeof target === 'string' ? q(target) : target;
    if (!element) throw new ATError(`找不到勾选框：${String(target)}`, { code: 'dom' });
    if (element.checked !== checked) click(element);
    return element;
  }

  async function waitForSelector(selector, options = {}) {
    const { timeout = 20000, scope, visible = true } = options;
    return waitFor(() => {
      const element = q(selector, scope);
      return element && (!visible || isVisible(element)) ? element : null;
    }, { timeout, label: options.label || `元素 ${selector}` });
  }

  async function waitForText(text, options = {}) {
    const { timeout = 20000, scope = document, selector = 'body' } = options;
    return waitFor(() => {
      const element = q(selector, scope);
      return element && textOf(element).includes(text) ? element : null;
    }, { timeout, label: options.label || `文字「${text}」` });
  }

  async function waitForGone(selector, options = {}) {
    const { timeout = 20000, scope } = options;
    await waitFor(() => !q(selector, scope), { timeout, label: `元素消失 ${selector}` });
    return true;
  }

  /** 等 DOM 安静下来（连续 quiet 毫秒没有变化），比死等固定秒数稳。 */
  async function waitStable(options = {}) {
    const { timeout = 20000, quiet = 800 } = options;
    return new Promise((resolve) => {
      let timer = null;
      let finished = false;
      const finish = () => {
        if (finished) return;
        finished = true;
        observer.disconnect();
        resolve(true);
      };
      const observer = new MutationObserver(() => {
        clearTimeout(timer);
        timer = setTimeout(finish, quiet);
      });
      observer.observe(document.documentElement, { childList: true, subtree: true, characterData: true });
      timer = setTimeout(finish, quiet);
      setTimeout(() => {
        if (!finished) finish();
      }, timeout);
    });
  }

  // =========================================================================
  // 记录（落地信息的统一形态）
  // =========================================================================

  const ARRIVAL_KINDS = ['实际', '预计', '计划'];

  function inferKind(status) {
    const text = String(status ?? '').toLowerCase();
    if (!text) return '';
    if (/(预计|estimated|expected|eta)/.test(text)) return '预计';
    if (/(计划|schedule|scheduled|planned|plan)/.test(text)) return '计划';
    return '';
  }

  function toInt(value) {
    if (value === null || value === undefined || value === '') return null;
    if (typeof value === 'number') return Number.isFinite(value) ? Math.trunc(value) : null;
    const match = String(value).replace(/[^\d.-]/g, '');
    if (!match) return null;
    const parsed = Number(match);
    return Number.isFinite(parsed) ? Math.trunc(parsed) : null;
  }

  function cleanValue(value) {
    const text = String(value ?? '').replace(/\s+/g, ' ').trim();
    return text || null;
  }

  /**
   * 规整一条记录。空字段输出 null（与 Go 版 JSON 口径一致）。
   * @param {object} raw
   * @param {Date} [now]
   */
  function makeRecord(raw = {}, now = new Date()) {
    const extraLayouts = raw.dateFormats || [];
    const arrivalRaw = cleanValue(raw.arrival_time ?? raw.arrivalTime ?? raw.arrival);
    const departureRaw = cleanValue(raw.departure_time ?? raw.departureTime ?? raw.departure);
    let arrivalTime = null;
    if (arrivalRaw) {
      const normalized = TIME.normalizeTime ? TIME.normalizeTime(arrivalRaw, extraLayouts, now) : { display: arrivalRaw };
      arrivalTime = cleanValue(normalized.display);
    }
    let departureTime = null;
    if (departureRaw) {
      const normalized = TIME.normalizeTime ? TIME.normalizeTime(departureRaw, extraLayouts, now) : { display: departureRaw };
      departureTime = cleanValue(normalized.display);
    }
    const status = cleanValue(raw.status);
    let arrivalKind = cleanValue(raw.arrival_kind ?? raw.arrivalKind);
    if (arrivalKind && !ARRIVAL_KINDS.includes(arrivalKind)) arrivalKind = inferKind(arrivalKind) || arrivalKind;
    if (!arrivalKind) arrivalKind = inferKind(status) || null;
    return {
      flight_no: cleanValue(raw.flight_no ?? raw.flightNo ?? raw.flight),
      origin: cleanValue(raw.origin)?.toUpperCase() ?? null,
      destination: cleanValue(raw.destination)?.toUpperCase() ?? null,
      pieces: toInt(raw.pieces),
      departure_time: departureTime,
      arrival_time: arrivalTime,
      arrival_kind: arrivalKind,
      status,
      batch_label: cleanValue(raw.batch_label ?? raw.batchLabel),
      milestones: Array.isArray(raw.milestones) ? raw.milestones : undefined,
    };
  }

  function readCell(row, selector) {
    if (!selector) return '';
    if (typeof selector === 'function') return selector(row);
    if (selector.startsWith('@')) {
      const element = row.matches?.(selector.slice(1)) ? row : q(selector.slice(1), row);
      return element ? element.getAttribute('value') || element.getAttribute('href') || '' : '';
    }
    const element = row.querySelector?.(selector);
    return element ? textOf(element) : '';
  }

  /**
   * 从表格行里批量取记录。
   * @param {{rowSelector: string, columns: Record<string,string|Function>, take?: string,
   *          scope?: Element, post?: Function}} options
   */
  function table(options) {
    const { rowSelector, columns = {}, take = 'all', scope, post } = options;
    const rows = qa(rowSelector, scope);
    if (!rows.length) return [];
    let records = rows.map((row) => {
      const raw = {};
      for (const [field, selector] of Object.entries(columns)) raw[field] = readCell(row, selector);
      const record = makeRecord(raw);
      if (typeof post === 'function') Object.assign(record, post(record, row) || {});
      return record;
    }).filter((record) => record.arrival_time || record.flight_no || record.status);

    if (take === 'first') return records.slice(0, 1);
    if (take === 'last') return records.slice(-1);
    if (take === 'max_arrival') {
      const sorted = [...records].sort((left, right) =>
        String(left.arrival_time || '').localeCompare(String(right.arrival_time || '')));
      return sorted.slice(-1);
    }
    return records;
  }

  // =========================================================================
  // 人工介入（验证码 / 滑块）
  // =========================================================================

  const humanState = { active: false, message: '', badge: null };

  function showBadge(message) {
    try {
      let badge = document.getElementById('__at_human_badge');
      if (!badge) {
        badge = document.createElement('div');
        badge.id = '__at_human_badge';
        badge.style.cssText = [
          'position:fixed', 'z-index:2147483647', 'top:12px', 'left:50%', 'transform:translateX(-50%)',
          'background:#1d4ed8', 'color:#fff', 'padding:8px 14px', 'border-radius:8px',
          'font:13px/1.5 "Microsoft YaHei",sans-serif', 'box-shadow:0 8px 24px rgba(15,23,42,.35)',
          'pointer-events:none', 'max-width:70vw', 'white-space:pre-wrap',
        ].join(';');
        document.documentElement.appendChild(badge);
      }
      badge.textContent = message;
    } catch {
      /* ignore */
    }
  }

  function hideBadge() {
    try {
      document.getElementById('__at_human_badge')?.remove();
    } catch {
      /* ignore */
    }
  }

  /**
   * 告诉工作台与用户：这一步需要人工处理（输验证码 / 拖滑块）。
   * 只负责提示，真正的继续由适配器自己 waitFor 页面结果。
   */
  function humanNeeded(message) {
    humanState.active = true;
    humanState.message = message;
    showBadge(message);
    report(message, 'human');
  }

  function humanDone() {
    humanState.active = false;
    humanState.message = '';
    hideBadge();
  }

  // =========================================================================
  // 导出
  // =========================================================================

  const AT = {
    version: VERSION,
    shared: SHARED,
    ATError,
    TimeoutError,
    sleep,
    withTimeout,
    waitFor,
    report,
    debug,
    excerpt,
    http: { request, json, text, gbText, cookies, getCookies, excerpt },
    dom: {
      q, qa, text: textOf, texts: textsOf, visible: isVisible,
      fill, type, click, clickText, press, select: selectOption, check,
      waitFor: waitForSelector, waitForText, waitForGone, waitStable,
      scrollTo: (target) => (typeof target === 'string' ? q(target) : target)?.scrollIntoView?.({ block: 'center' }),
    },
    records: { make: makeRecord, table, inferKind, toInt },
    human: { needed: humanNeeded, done: humanDone, get active() { return humanState.active; } },
    time: TIME,
    awb: AWB,
  };

  root.__AT = AT;
  root.__AT_REGISTRY = root.__AT_REGISTRY || {};
  root.__AT_REGISTER = function register(meta) {
    if (!meta || !meta.code) throw new Error('适配器必须声明 code');
    for (const code of [meta.code, ...(meta.codes || [])]) {
      root.__AT_REGISTRY[code] = { ...meta, code };
    }
  };
})(typeof globalThis !== 'undefined' ? globalThis : self);