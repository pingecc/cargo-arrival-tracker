// 运单号（提单号）清洗、校验与前缀拆分。
//
// 行为与 Go 版 internal/awb/awb.go 一一对应：
//   888-12345678 / 88812345678 / "AWB: 888 12345678" / 全角数字 都能清洗成规范值；
//   非 11 位数字串原样（去分隔符、转大写）保留，识别不出时返回空串。
//
// 本文件既可被面板当 ES Module 引入（副作用导入后取 __AT_SHARED.awb），
// 也可被原样注入到航司页面当普通脚本执行，因此不使用 import/export。
(function (root) {
  'use strict';

  /** 全角字符 -> 半角（从中文文档 / 聊天记录里复制时常见）。 */
  const FULLWIDTH = new Map([
    ['０', '0'], ['１', '1'], ['２', '2'], ['３', '3'], ['４', '4'],
    ['５', '5'], ['６', '6'], ['７', '7'], ['８', '8'], ['９', '9'],
    ['－', '-'], ['　', ' '],
  ]);

  /** 标准运单号：3 位航司代码 + 8 位序号，中间允许一个空格或横线。 */
  const AWB_PATTERN = /(?<!\d)(\d{3})[\s-]?(\d{8})(?!\d)/;
  const AWB_FULLMATCH = /^(\d{3})[\s-]?(\d{8})$/;

  function translateFullwidth(text) {
    let out = '';
    for (const char of String(text ?? '')) out += FULLWIDTH.get(char) ?? char;
    return out;
  }

  function compactAscii(text) {
    let out = '';
    for (const char of text) {
      if (char >= '0' && char <= '9') out += char;
      else if (char >= 'a' && char <= 'z') out += char.toUpperCase();
      else if (char >= 'A' && char <= 'Z') out += char;
    }
    return out;
  }

  function isAllDigits(text) {
    return text.length > 0 && /^\d+$/.test(text);
  }

  /**
   * 把用户输入 / Excel 单元格清洗成规范运单号。
   * 无法识别时返回压缩后的原文（可能不是标准运单号），空输入返回空串。
   */
  function canonicalize(raw) {
    const text = translateFullwidth(raw).trim();
    if (!text) return '';
    const match = AWB_PATTERN.exec(text);
    if (match) return `${match[1]}-${match[2]}`;
    const compact = compactAscii(text);
    if (compact.length === 11 && isAllDigits(compact)) return `${compact.slice(0, 3)}-${compact.slice(3)}`;
    return compact;
  }

  /** 拆分运单号；无法识别时 prefix / serial 为空串。 */
  function parseAWB(raw) {
    const canonical = canonicalize(raw);
    const match = AWB_FULLMATCH.exec(canonical);
    if (match) return { raw, canonical, prefix: match[1], serial: match[2] };
    return { raw, canonical, prefix: '', serial: '' };
  }

  /** 是否为标准 11 位运单号（含横线共 12 个字符）。 */
  function isValidAWB(canonical) {
    return AWB_FULLMATCH.test(String(canonical ?? '').trim());
  }

  /** 3 位航司代码。 */
  function airlineCodeOf(canonical) {
    return isValidAWB(canonical) ? canonical.slice(0, 3) : '';
  }

  /**
   * 一批原始输入 -> 清洗结果（保序去重）。
   * @returns {{awbs: string[], invalid: {raw: string, reason: string}[]}}
   */
  function normalizeAWBList(raws) {
    const awbs = [];
    const invalid = [];
    const seen = new Set();
    for (const raw of raws) {
      const value = canonicalize(raw);
      if (!value) continue;
      if (!isValidAWB(value)) {
        invalid.push({ raw: String(raw).trim(), reason: '不是 3 位航司代码 + 8 位序号的运单号' });
        continue;
      }
      if (seen.has(value)) continue;
      seen.add(value);
      awbs.push(value);
    }
    return { awbs, invalid };
  }

  /** 从一段自由文本（多行 / 逗号 / 分号分隔）里提取运单号。 */
  function extractAWBs(text) {
    // 不按空格切分：运单号本身可能写成「888 12345678」。
    const parts = String(text ?? '').split(/[\r\n,，;；、|]+/).map((item) => item.trim()).filter(Boolean);
    return normalizeAWBList(parts);
  }

  root.__AT_SHARED = root.__AT_SHARED || {};
  root.__AT_SHARED.awb = {
    canonicalize, parseAWB, isValidAWB, airlineCodeOf,
    normalizeAWBList, extractAWBs, translateFullwidth,
  };
})(typeof globalThis !== 'undefined' ? globalThis : self);