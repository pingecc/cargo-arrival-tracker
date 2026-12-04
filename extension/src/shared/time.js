// 时间文本归一化：把航司页面上的各种时间写法统一成 "YYYY-MM-DD HH:MM"。
//
// 与 Go 版 internal/timestr/timestr.go 的口径一致：
//   1) 只给时间（14:05）按「今天」补日期；
//   2) 中文年月日；
//   3) ISO / 带时区的写法——保留页面所示当地时间，不做时区换算；
//   4) 常见日期格式（日在前优先，失败再试月在前）；
//   5) 无年份写法补当前年，若早于半年前则视为明年；
//   6) 配置里的额外格式（Go layout 或 strptime）最后尝试；
//   7) 全都认不出时返回清洗后的原文（display 为原文，date 为 null）。
//
// 同样既是普通脚本也是 ES Module 副作用导入（见 awb.js 顶部说明）。
(function (root) {
  'use strict';

  const MONTHS = {
    jan: 1, feb: 2, mar: 3, apr: 4, may: 5, jun: 6,
    jul: 7, aug: 8, sep: 9, oct: 10, nov: 11, dec: 12,
  };

  /** 折叠空白（含全角空格）并去首尾空白。 */
  function cleanText(value) {
    return String(value ?? '').replace(/\s+/g, ' ').trim();
  }

  function pad2(value) {
    return String(value).padStart(2, '0');
  }

  function formatDate(date) {
    return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())} ` +
      `${pad2(date.getHours())}:${pad2(date.getMinutes())}`;
  }

  /** 构造并校验日期；非法（2 月 30 日这类）返回 null。 */
  function makeDate(year, month, day, hour = 0, minute = 0) {
    if (![year, month, day, hour, minute].every(Number.isFinite)) return null;
    if (year < 1900 || year > 2200) return null;
    if (month < 1 || month > 12 || day < 1 || day > 31) return null;
    if (hour < 0 || hour > 23 || minute < 0 || minute > 59) return null;
    const date = new Date(year, month - 1, day, hour, minute, 0, 0);
    if (date.getFullYear() !== year || date.getMonth() !== month - 1 || date.getDate() !== day) return null;
    return date;
  }

  /** 两位年份：与 Go 的 "06" 一致，00–68 -> 2000+，69–99 -> 1900+。 */
  function expandYear2(value) {
    const year = Number(value);
    return year <= 68 ? 2000 + year : 1900 + year;
  }

  function monthOf(name) {
    return MONTHS[String(name).slice(0, 3).toLowerCase()] ?? 0;
  }

  function applyYearless(date, now) {
    if (!date) return null;
    if (date.getTime() < now.getTime() - 180 * 86400000) {
      const shifted = makeDate(date.getFullYear() + 1, date.getMonth() + 1, date.getDate(),
        date.getHours(), date.getMinutes());
      if (shifted) return shifted;
    }
    return date;
  }

  const TIME_ONLY = /^(\d{1,2}):(\d{2})$/;
  const CHINESE = /(\d{4})\s*年\s*(\d{1,2})\s*月\s*(\d{1,2})\s*日\s*(\d{1,2})\s*[:：]\s*(\d{2})/;
  const ISO = /^(\d{4})-(\d{2})-(\d{2})[T ](\d{2}):(\d{2})(?::(\d{2}))?(?:[+-]\d{2}:?\d{2}|Z)?$/;
  const TRAILING_ZONE = /\s*(UTC|GMT|LOCAL|当地时间)\s*$/;

  /** 有年份的日期格式；按 Go 版顺序排列（日在前优先）。 */
  const DATED_PATTERNS = [
    // 年-月-日（含 T 分隔、可选秒）
    [/^(\d{4})[-/.](\d{1,2})[-/.](\d{1,2})[T ](\d{1,2}):(\d{2})(?::\d{2})?$/, (m) =>
      makeDate(+m[1], +m[2], +m[3], +m[4], +m[5])],
    // 日/月/年（日在前）
    [/^(\d{1,2})[/-](\d{1,2})[/-](\d{4})\s+(\d{1,2}):(\d{2})(?::\d{2})?$/, (m) =>
      makeDate(+m[3], +m[2], +m[1], +m[4], +m[5])],
    // 月/日/年（月在前，含 12 小时制）
    [/^(\d{1,2})\/(\d{1,2})\/(\d{4})\s+(\d{1,2}):(\d{2})(?::\d{2})?$/, (m) =>
      makeDate(+m[3], +m[1], +m[2], +m[4], +m[5])],
    [/^(\d{1,2})\/(\d{1,2})\/(\d{4})\s+(\d{1,2}):(\d{2})\s*(AM|PM)$/i, (m) => {
      let hour = +m[4] % 12;
      if (/pm/i.test(m[6])) hour += 12;
      return makeDate(+m[3], +m[1], +m[2], hour, +m[5]);
    }],
    // 日.月.年
    [/^(\d{1,2})\.(\d{1,2})\.(\d{4})\s+(\d{1,2}):(\d{2})(?::\d{2})?$/, (m) =>
      makeDate(+m[3], +m[2], +m[1], +m[4], +m[5])],
    // 日-Mon-年 / 日Mon年 / 日 Mon 年（可选秒）
    [/^(\d{1,2})[- ]?([A-Za-z]{3})[- ]?(\d{4})\s+(\d{1,2}):(\d{2})(?::\d{2})?$/, (m) =>
      makeDate(+m[3], monthOf(m[2]), +m[1], +m[4], +m[5])],
    // Mon 日, 年 时:分（逗号已在预处理里换成空格）
    [/^([A-Za-z]{3})[a-z]*\s+(\d{1,2})\s+(\d{4})\s+(\d{1,2}):(\d{2})$/, (m) =>
      makeDate(+m[3], monthOf(m[1]), +m[2], +m[4], +m[5])],
    // 紧凑写法 12NOV261100 / 12NOV20261100（无空格，常见于货站接口）
    [/^(\d{1,2})([A-Za-z]{3})(\d{2}|20\d{2})(\d{4})?$/, (m) => {
      const year = m[3].length === 2 ? expandYear2(m[3]) : Number(m[3]);
      const time = m[4] ?? '';
      return makeDate(year, monthOf(m[2]), +m[1],
        time ? +time.slice(0, 2) : 0, time ? +time.slice(2) : 0);
    }],
    // 紧凑 12 位 YYYYMMDDHHMM
    [/^(\d{4})(\d{2})(\d{2})(\d{2})(\d{2})$/, (m) =>
      makeDate(+m[1], +m[2], +m[3], +m[4], +m[5])],
  ];

  /** 无年份的写法：补当前年，再按「超过半年算明年」修正。 */
  const YEARLESS_PATTERNS = [
    // 日-Mon / 日Mon / 日 Mon
    [/^(\d{1,2})[- ]?([A-Za-z]{3})\s+(\d{1,2}):(\d{2})(?::\d{2})?$/, (m, now) =>
      makeDate(now.getFullYear(), monthOf(m[2]), +m[1], +m[3], +m[4])],
    // Mon 日 时:分
    [/^([A-Za-z]{3})[a-z]*\s+(\d{1,2})\s+(\d{1,2}):(\d{2})$/, (m, now) =>
      makeDate(now.getFullYear(), monthOf(m[1]), +m[2], +m[3], +m[4])],
  ];

  // -------------------------------------------------------------------------
  // 额外格式（配置 / 适配器传来的 Go layout 或 strptime 串）
  // -------------------------------------------------------------------------

  const LAYOUT_TOKENS = [
    ['2006', '(?<year>\\d{4})'],
    ['January', '(?<monthName>[A-Za-z]+)'],
    ['Jan', '(?<monthAbbr>[A-Za-z]{3})'],
    ['_2', '(?<day>\\d{1,2})'],
    ['06', '(?<year2>\\d{2})'],
    ['01', '(?<month>\\d{1,2})'],
    ['02', '(?<day>\\d{1,2})'],
    ['15', '(?<hour24>\\d{1,2})'],
    ['03', '(?<hour12>\\d{1,2})'],
    ['04', '(?<minute>\\d{1,2})'],
    ['05', '(?<second>\\d{2})'],
    ['PM', '(?<ampm>AM|PM)'],
  ];

  const STRPTIME_TO_LAYOUT = [
    [/%Y/g, '2006'], [/%y/g, '06'], [/%m/g, '01'], [/%d/g, '02'],
    [/%H/g, '15'], [/%I/g, '03'], [/%M/g, '04'], [/%S/g, '05'],
    [/%b/g, 'Jan'], [/%B/g, 'January'], [/%p/g, 'PM'], [/%e/g, '_2'],
  ];

  function toGoLayout(layout) {
    let text = String(layout ?? '').trim();
    if (!text) return '';
    if (!text.includes('%')) return text;
    for (const [token, replacement] of STRPTIME_TO_LAYOUT) text = text.replace(token, replacement);
    return text;
  }

  const compiledLayouts = new Map();

  function compileLayout(layout) {
    const source = toGoLayout(layout);
    if (!source) return null;
    if (compiledLayouts.has(source)) return compiledLayouts.get(source);

    let pattern = '';
    let index = 0;
    let hasYear = false;
    while (index < source.length) {
      const token = LAYOUT_TOKENS.find(([value]) => source.startsWith(value, index));
      if (token) {
        const [value, group] = token;
        pattern += group;
        if (value === '2006' || value === '06') hasYear = true;
        index += value.length;
        continue;
      }
      pattern += source[index].replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
      index += 1;
    }

    const compiled = { regex: new RegExp(`^${pattern}$`), hasYear };
    compiledLayouts.set(source, compiled);
    return compiled;
  }

  function parseWithLayout(text, compiled, now) {
    const match = compiled.regex.exec(text);
    if (!match) return null;
    const groups = match.groups ?? {};
    const month = groups.month ? Number(groups.month)
      : groups.monthAbbr ? monthOf(groups.monthAbbr)
        : groups.monthName ? monthOf(groups.monthName) : 0;
    let hour = groups.hour24 !== undefined ? Number(groups.hour24)
      : groups.hour12 !== undefined ? Number(groups.hour12) : 0;
    if (groups.ampm) {
      hour %= 12;
      if (/pm/i.test(groups.ampm)) hour += 12;
    }
    const year = groups.year ? Number(groups.year)
      : groups.year2 ? expandYear2(groups.year2)
        : now.getFullYear();
    const date = makeDate(year, month, Number(groups.day ?? 1), hour, Number(groups.minute ?? 0));
    if (!date) return null;
    return compiled.hasYear ? date : applyYearless(date, now);
  }

  // -------------------------------------------------------------------------

  /**
   * 把时间文本规范成 "YYYY-MM-DD HH:MM"。
   * @param {string} value 原始文本
   * @param {string[]} [extraLayouts] 额外格式（Go layout 或 strptime 串）
   * @param {Date} [now] 参照时间（测试用）
   * @returns {{display: string, date: Date|null}}
   */
  function normalizeTime(value, extraLayouts = [], now = new Date()) {
    const text = cleanText(value);
    if (!text) return { display: '', date: null };

    const timeOnly = TIME_ONLY.exec(text);
    if (timeOnly) {
      const date = makeDate(now.getFullYear(), now.getMonth() + 1, now.getDate(),
        Number(timeOnly[1]), Number(timeOnly[2]));
      if (date) return { display: formatDate(date), date };
    }

    const chinese = CHINESE.exec(text);
    if (chinese) {
      const date = makeDate(+chinese[1], +chinese[2], +chinese[3], +chinese[4], +chinese[5]);
      if (date) return { display: formatDate(date), date };
    }

    const candidate = text.toUpperCase()
      .replace(/[,，]/g, ' ')
      .replace(TRAILING_ZONE, '')
      .replace(/\s+/g, ' ')
      .trim();

    const iso = ISO.exec(candidate.replace(/ /, 'T'));
    if (iso) {
      const date = makeDate(+iso[1], +iso[2], +iso[3], +iso[4], +iso[5]);
      if (date) return { display: formatDate(date), date };
    }

    for (const [regex, build] of DATED_PATTERNS) {
      const match = regex.exec(candidate);
      if (!match) continue;
      const date = build(match);
      if (date) return { display: formatDate(date), date };
    }

    for (const [regex, build] of YEARLESS_PATTERNS) {
      const match = regex.exec(candidate);
      if (!match) continue;
      const date = applyYearless(build(match, now), now);
      if (date) return { display: formatDate(date), date };
    }

    for (const layout of extraLayouts ?? []) {
      const compiled = compileLayout(layout);
      if (!compiled) continue;
      const date = parseWithLayout(candidate, compiled, now);
      if (date) return { display: formatDate(date), date };
    }

    return { display: text, date: null };
  }

  /** 只要展示值；认不出时原样返回。 */
  function normalizeTimeText(value, extraLayouts = [], now = new Date()) {
    return normalizeTime(value, extraLayouts, now).display;
  }

  /** 比较两个 "YYYY-MM-DD HH:MM"（可直接按字符串比，这里显式说明意图）。 */
  function laterTime(a, b) {
    const left = cleanText(a);
    const right = cleanText(b);
    if (!left) return right;
    if (!right) return left;
    return left >= right ? left : right;
  }

  root.__AT_SHARED = root.__AT_SHARED || {};
  root.__AT_SHARED.time = {
    cleanText, normalizeTime, normalizeTimeText, laterTime, formatDate,
  };
})(typeof globalThis !== 'undefined' ? globalThis : self);