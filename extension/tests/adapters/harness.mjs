// 适配器单测夹具：加载与浏览器里完全相同的运行时，再加载航司脚本。
//
// 用法：
//   const { parse, run } = await loadAdapter('../../src/page/airlines/125-iag.js', '125');

import '../../src/shared/awb.js';
import '../../src/shared/time.js';
import '../../src/page/runtime.js';

const registry = globalThis.__AT_REGISTRY;

/**
 * @param {string} relativePath 相对本文件的适配器路径
 * @param {string} code 运单前缀（205/098 这类共用脚本取其一）
 */
export async function loadAdapter(relativePath, code) {
  await import(new URL(relativePath, import.meta.url));
  const meta = registry?.[code];
  if (!meta) {
    throw new Error(`适配器 ${relativePath} 没有注册 ${code}`);
  }
  if (typeof meta.parse !== 'function') {
    throw new Error(`适配器 ${code} 缺少 parse()（见 src/page/airlines/README.md §8）`);
  }
  return meta;
}

/** 造一个最小 ctx，供需要预处理的解析函数使用。 */
export function makeTestContext(code, awb = '000-00000000') {
  const AT = globalThis.__AT;
  return {
    awb,
    code,
    prefix: awb.slice(0, 3),
    serial: awb.slice(4),
    airline: { code, name: '' },
    timeout: 30000,
    report: () => {},
    log: () => {},
    AT,
    http: AT.http,
    dom: AT.dom,
    time: AT.time,
    awbLib: AT.awb,
    records: AT.records,
    human: AT.human,
    page: { url: 'about:blank' },
  };
}