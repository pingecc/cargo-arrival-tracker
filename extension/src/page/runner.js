// 航司页面内的查询执行器：把「适配器 + 参数」变成一条可序列化的结果。
//
// 后台通过 chrome.scripting.executeScript 调用 __AT_RUN(params)，拿回纯数据，
// 所以这里不要返回函数 / DOM / 循环引用。
(function (root) {
  'use strict';

  const AT = root.__AT;
  if (!AT) throw new Error('页面运行时未注入（请先注入 runtime.js）');

  const registry = root.__AT_REGISTRY || {};

  function excerptDocument() {
    try {
      return AT.excerpt(document.body?.innerText || '', 500);
    } catch {
      return '';
    }
  }

  function buildContext(params, meta) {
    const awb = AT.awb.parseAWB ? AT.awb.parseAWB(params.awb) : { canonical: params.awb, prefix: '', serial: '' };
    return {
      awb: awb.canonical || params.awb,
      code: meta.code,
      prefix: awb.prefix,
      serial: awb.serial,
      airline: { code: meta.code, name: meta.name || '' },
      timeout: params.timeout || meta.timeout || 60000,
      // 先试一把、失败就换兜底站点时用：遇到验证码直接返回 session，不等人
      quick: params.quick === true,
      startedAt: Date.now(),
      report: (message, level) => {
        try {
          root.chrome?.runtime?.sendMessage?.({
            type: 'page/progress',
            payload: { awb: params.awb, message, level, url: location.href, at: Date.now() },
          });
        } catch {
          /* ignore */
        }
      },
      log: (...args) => AT.debug(...args),
      AT,
      http: AT.http,
      dom: AT.dom,
      time: AT.time,
      awbLib: AT.awb,
      records: AT.records,
      human: AT.human,
      page: {
        url: location.href,
        reload: () => location.reload(),
        navigate: (url) => { location.href = url; },
      },
    };
  }

  function normalizeOutput(output) {
    if (!output) return { records: [], url: location.href };
    if (Array.isArray(output)) return { records: output, url: location.href };
    const records = Array.isArray(output.records) ? output.records : [];
    return {
      records,
      url: output.url || location.href,
      sourceHtml: output.sourceHtml || '',
      allowEmpty: Boolean(output.allowEmpty),
    };
  }

  /**
   * @param {{awb: string, code: string, timeout?: number}} params
   */
  root.__AT_RUN = async function run(params) {
    const started = Date.now();
    const meta = registry[params?.code];
    if (!meta) {
      return {
        ok: false,
        error: `未找到航司 ${params?.code} 的查询脚本`,
        errorCode: 'no-adapter',
        durationMs: 0,
        records: [],
        url: location.href,
      };
    }

    const ctx = buildContext(params, meta);
    try {
      AT.report('开始查询', 'info');
      const output = normalizeOutput(await AT.withTimeout(
        Promise.resolve(meta.run(ctx)),
        ctx.timeout,
        meta.name ? `${meta.name} 查询` : '查询',
      ));
      const records = (output.records || []).filter(Boolean);
      if (records.length === 0 && !output.allowEmpty) {
        throw new AT.ATError('页面没有返回航班落地信息（可能还没有轨迹数据）', {
          code: 'empty', rawExcerpt: excerptDocument(),
        });
      }
      AT.human.done();
      return {
        ok: true,
        records,
        url: output.url,
        sourceHtml: output.sourceHtml ? String(output.sourceHtml).slice(0, 20000) : '',
        durationMs: Date.now() - started,
        error: null,
      };
    } catch (error) {
      AT.human.done();
      const isAT = error instanceof AT.ATError;
      const message = isAT ? error.message
        : (error?.name === 'TimeoutError' ? error.message
          : (error?.message ? String(error.message) : String(error)));
      return {
        ok: false,
        records: [],
        url: location.href,
        durationMs: Date.now() - started,
        error: message,
        errorCode: isAT ? error.code : (error?.name === 'TimeoutError' ? 'timeout' : 'error'),
        rawExcerpt: isAT ? error.rawExcerpt : excerptDocument(),
      };
    }
  };
})(typeof globalThis !== 'undefined' ? globalThis : self);