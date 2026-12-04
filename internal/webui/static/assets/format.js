// 纯展示/解析函数：不碰 DOM，便于用 node --test 单独验证。

/** 从多行/逗号分隔的输入里提取提单号，去重并转大写。 */
export function parseAWBs(text) {
  const fields = String(text ?? '').split(/[\s,，;；]+/u)
  const seen = new Set()
  const result = []
  for (const field of fields) {
    const value = field.trim().toUpperCase()
    if (!value || seen.has(value)) continue
    seen.add(value)
    result.push(value)
  }
  return result
}

/** 可空字符串；null/空串显示占位符。 */
export function text(value, fallback = '—') {
  if (value === null || value === undefined) return fallback
  const trimmed = String(value).trim()
  return trimmed || fallback
}

/** 件数文本。 */
export function pieces(value) {
  if (value === null || value === undefined) return '—'
  return `${value} 件`
}

/** 落地类型文本。 */
export function kind(value) {
  return text(value, '—')
}

/** 批次标题，如「第1批 · 1/2」。 */
export function batchTitle(label, index) {
  const value = text(label, '')
  return value ? `第${index + 1}批 · ${value}` : `第${index + 1}批`
}

/** 隐藏 webhook key，详情编辑仍可看完整值。 */
export function maskURL(raw) {
  const value = String(raw ?? '').trim()
  if (!value) return ''
  const index = value.indexOf('key=')
  if (index >= 0) {
    const prefix = value.slice(0, index + 4)
    let key = value.slice(index + 4)
    if (key.length > 6) key = `${key.slice(0, 3)}****${key.slice(-3)}`
    return prefix + key
  }
  if (value.length > 48) return `${value.slice(0, 45)}…`
  return value
}

const NOTIFICATION_STATUS = {
  sent: { text: '已发送', tone: 'green' },
  pending: { text: '待发送', tone: 'amber' },
  failed: { text: '失败', tone: 'red' },
  skipped: { text: '已跳过', tone: 'muted' },
}

export function notificationStatus(status) {
  return NOTIFICATION_STATUS[status] || { text: text(status, '—'), tone: 'muted' }
}

export function eventLabels(events) {
  const labels = []
  for (const event of events || []) {
    if (event === 'split') labels.push('分批通知')
    else if (event === 'landed') labels.push('全部落地')
    else labels.push(String(event))
  }
  return labels.length ? labels : ['分批通知']
}

/** 详情抽屉/通知记录里的一行通知摘要。 */
export function notificationLine(item) {
  const status = notificationStatus(item.status).text
  const event = item.event === 'landed' ? '落地' : '分批'
  return `${text(item.created_at, '')} · ${event} · ${text(item.webhook_name, 'webhook')} · ${status}`
}

export function pageCount(total, pageSize) {
  if (!total || !pageSize) return 1
  return Math.max(1, Math.ceil(total / pageSize))
}

export function clampPage(page, total, pageSize) {
  const pages = pageCount(total, pageSize)
  return Math.min(Math.max(1, Number(page) || 1), pages)
}

/** 底部分页摘要：第 a-b 条 · 共 N 条 · M 页。 */
export function pagerSummary(total, page, pageSize, rowCount) {
  if (!total) return '暂无数据'
  const from = (page - 1) * pageSize + 1
  const to = Math.min(from + Math.max(0, rowCount) - 1, total)
  return `第 ${from}-${to} 条 · 共 ${total} 条 · ${pageCount(total, pageSize)} 页`
}

/** 工作台筛选枚举与中文标签（列表、提示、导出说明共用）。 */
export const FILTERS = [
  ['all', '全部'],
  ['active', '在跟'],
  ['landed', '已落地'],
  ['split', '分批'],
  ['error', '异常'],
  ['paused', '已暂停'],
]

export function filterLabel(id) {
  const found = FILTERS.find(([key]) => key === id)
  return found ? found[1] : '全部'
}

/** 状态标签色调：落地/到达类绿色，异常类红色，其余蓝色。 */
export function statusTone(value) {
  const lower = String(value ?? '').toLowerCase()
  if (!lower) return 'blue'
  const green = ['落地', '到达', '抵达', '交付', '提取', 'arriv', 'deliver', 'complete']
  const red = ['延误', '取消', '异常', 'delay', 'cancel', 'fail']
  if (green.some((word) => lower.includes(word))) return 'green'
  if (red.some((word) => lower.includes(word))) return 'red'
  return 'blue'
}

/** 落地类型色调。 */
export function kindTone(value) {
  switch (String(value ?? '').trim()) {
    case '实际':
      return 'green'
    case '预计':
      return 'amber'
    case '计划':
      return 'blue'
    default:
      return 'muted'
  }
}

/** 可点击的页码：首尾 + 当前页附近，最多 5 个。 */
export function visiblePages(page, pages) {
  if (pages <= 5) return Array.from({ length: pages }, (_, index) => index + 1)
  let start = Math.max(1, page - 2)
  let end = start + 4
  if (end > pages) {
    end = pages
    start = end - 4
  }
  return Array.from({ length: end - start + 1 }, (_, index) => start + index)
}

export function formatBytes(value) {
  const size = Number(value) || 0
  if (size < 1024) return `${size} 字节`
  if (size < 1024 * 1024) return `${(size / 1024).toFixed(1)} KB`
  return `${(size / 1024 / 1024).toFixed(1)} MB`
}

export function timeNow(date = new Date()) {
  const pad = (value) => String(value).padStart(2, '0')
  return `${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

/** 文件名时间戳：20261202-1020 这种（本地时间）。 */
export function fileStamp(date = new Date()) {
  const pad = (value) => String(value).padStart(2, '0')
  return `${date.getFullYear()}${pad(date.getMonth() + 1)}${pad(date.getDate())}` +
    `-${pad(date.getHours())}${pad(date.getMinutes())}${pad(date.getSeconds())}`
}

/* ---------------------------------------------------------------- 清关邮件 */

/** 航司数据缺失时留在模板里的占位符，用户可在正文里直接补。 */
const MAIL_BLANK = '____'

function mailPositive(value) {
  const number = Number(value)
  return Number.isFinite(number) && number > 0 ? number : 0
}

function mailPieces(value, english) {
  const number = mailPositive(value)
  const unit = english ? (number === 1 ? 'piece' : 'pieces') : '件'
  return `${number || MAIL_BLANK} ${unit}`
}

/** 航司时间（2026-11-13 08:10）→ 邮件里的日期写法；没有时间就只写日期。 */
function mailWhen(value, english = false) {
  const raw = String(value ?? '').trim()
  const matched = /^(\d{4}-\d{2}-\d{2})(?:[ T](\d{2}:\d{2}))?/.exec(raw)
  if (!matched) return raw || MAIL_BLANK
  if (!matched[2]) return matched[1]
  return `${matched[1]}${english ? ' at ' : ' '}${matched[2]}`
}

/** 剩余件数：优先按剩余批次合计；缺件数时用整票减首批。 */
function mailRemaining(rest, total, firstPieces) {
  if (!rest.length) return 0
  const known = rest.map((batch) => mailPositive(batch?.pieces))
  if (known.every((value) => value > 0)) return known.reduce((sum, value) => sum + value, 0)
  if (total > 0 && firstPieces > 0 && total > firstPieces) return total - firstPieces
  return 0
}

function englishMailBody({ awb, first, rest, firstPieces, remaining, firstArrived }) {
  const lines = ['Dear Sir or Madam,', '']
  if (!first) {
    lines.push(`Please be informed that the shipment under AWB ${awb} has arrived in batches.`)
    lines.push('')
    lines.push(`The first batch has arrived successfully, and the remaining ${MAIL_BLANK} pieces are expected to arrive on ${MAIL_BLANK}.`)
  } else {
    lines.push(`Please be informed that the shipment under AWB ${awb} ${firstArrived ? 'has arrived' : 'is being shipped'} in batches.`)
    lines.push('')
    lines.push(firstArrived
      ? `The first batch of ${mailPieces(firstPieces, true)} has arrived successfully on ${mailWhen(first.arrival_time, true)}.`
      : `The first batch of ${mailPieces(firstPieces, true)} is expected to arrive on ${mailWhen(first.arrival_time, true)}.`)
    if (rest.length === 1) {
      lines.push(`The remaining ${mailPieces(remaining, true)} ${remaining === 1 ? 'is' : 'are'} expected to arrive on ${mailWhen(rest[0].arrival_time, true)}.`)
    } else if (rest.length > 1) {
      lines.push(`The remaining ${mailPieces(remaining, true)} will arrive in ${rest.length} batches:`)
      rest.forEach((batch, index) => {
        lines.push(`- Batch ${index + 2}: ${mailPieces(batch.pieces, true)}, expected on ${mailWhen(batch.arrival_time, true)}`)
      })
    } else {
      lines.push(`The remaining goods are expected to arrive on ${MAIL_BLANK}.`)
    }
  }
  lines.push('')
  lines.push('Please feel free to contact us if you have any questions. Thank you for your attention.')
  lines.push('')
  lines.push('Best regards,')
  return lines.join('\n')
}

function chineseMailBody({ awb, first, rest, firstPieces, remaining, firstArrived }) {
  const lines = ['您好：', '']
  if (!first) {
    lines.push(`提单 ${awb} 项下货物分批到达，现通知如下：`, '')
    lines.push(`首批货物已到达，剩余 ${MAIL_BLANK} 件，预计 ${MAIL_BLANK} 到达。`)
  } else {
    lines.push(`提单 ${awb} 项下货物分批到达，现通知如下：`, '')
    lines.push(firstArrived
      ? `首批 ${mailPieces(firstPieces, false)}已顺利到达（${mailWhen(first.arrival_time)}）。`
      : `首批 ${mailPieces(firstPieces, false)}预计 ${mailWhen(first.arrival_time)} 到达。`)
    if (rest.length === 1) {
      lines.push(`剩余 ${mailPieces(remaining, false)}预计 ${mailWhen(rest[0].arrival_time)} 到达。`)
    } else if (rest.length > 1) {
      lines.push(`剩余 ${mailPieces(remaining, false)}分 ${rest.length} 批到达：`)
      rest.forEach((batch, index) => {
        lines.push(`第${index + 2}批：${mailPieces(batch.pieces, false)}，预计 ${mailWhen(batch.arrival_time)} 到达；`)
      })
    } else {
      lines.push(`剩余货物预计 ${MAIL_BLANK} 到达。`)
    }
  }
  lines.push('')
  lines.push('请知悉，谢谢！')
  return lines.join('\n')
}

/**
 * 分批到货邮件（发给清关行）：按提单批次数据填好中/英文模板。
 * 首批取「实际落地」的那批（没有就取第一批），其余批次算剩余件数与预计到达时间；
 * 航司还没给出的字段用 ____ 占位，用户复制前可在正文里补。
 * @returns {{subject: string, body: string}}
 */
export function splitMail(shipment, lang = 'en') {
  const english = lang === 'en'
  const awb = text(shipment?.awb, MAIL_BLANK)
  const batches = (shipment?.batches || []).filter((batch) => batch && batch.ok !== false)
  const first = batches.find((batch) => batch.arrival_kind === '实际') || batches[0] || null
  const rest = first ? batches.filter((batch) => batch !== first) : []
  const total = mailPositive(shipment?.pieces)
  const firstPieces = mailPositive(first?.pieces)
  const remaining = mailRemaining(rest, total, firstPieces)
  const firstArrived = Boolean(first) && first.arrival_kind === '实际'
  const subject = english ? `Partial Arrival Notice – AWB ${awb}` : `分批到货通知 – 提单 ${awb}`
  const body = english
    ? englishMailBody({ awb, first, rest, firstPieces, remaining, firstArrived })
    : chineseMailBody({ awb, first, rest, firstPieces, remaining, firstArrived })
  return { subject, body }
}

/** 导出文件名：优先用后端 Content-Disposition 里的名字，取不到再本地兜底。 */
export function downloadFileName(header, stamp = fileStamp()) {
  const fallback = `跟踪提单-${stamp}.xlsx`
  if (!header) return fallback
  const encoded = /filename\*=UTF-8''([^;]+)/i.exec(header)
  if (encoded) {
    try {
      return decodeURIComponent(encoded[1])
    } catch {
      /* 编码异常时退回下面的普通文件名 */
    }
  }
  const plain = /filename="?([^";]+)"?/i.exec(header)
  return plain ? plain[1] : fallback
}