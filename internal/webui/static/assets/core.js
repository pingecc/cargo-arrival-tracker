// 共享内核：状态、接口调用、DOM 小工具、Toast/横幅/确认框/右键菜单。
// 页面模块只依赖这里，避免循环 import。

import {
  maskURL as maskURLText,
  notificationStatus,
  text,
} from './format.js'

export const TOKEN_KEY = 'workbench.token'

export const app = {
  navigate() {},
  reloadCurrent() {},
  openSettings() {},
  reconnect() {},
  afterConnect() {},
  renderShell() {},
}

export const actions = Object.create(null)

export function action(name, handler) {
  actions[name] = handler
}

export function defaultSummary() {
  return {
    counts: { total: 0, active: 0, landed: 0, split: 0, error: 0, no_data: 0, paused: 0, today_landed: 0 },
    tracking: {
      enabled: false,
      interval_minutes: 0,
      scan_seconds: 0,
      batch_limit: 0,
      running: false,
      last_tick_at: null,
      queue: 0,
      in_flight: 0,
    },
    capture: { enabled: false, headless: false, browser_available: false, error: null },
    webhooks: { total: 0, enabled: 0 },
  }
}

function readToken() {
  try {
    return localStorage.getItem(TOKEN_KEY) || ''
  } catch {
    return ''
  }
}

export const state = {
  token: readToken(),
  tokenDraft: readToken(),
  connected: false,
  busy: false,
  page: 'dashboard',
  banner: '',
  bannerError: false,
  lastSync: '',
  health: { ok: false, airlines: 0, time: '' },
  summary: defaultSummary(),

  shipments: [],
  total: 0,
  pageNo: 1,
  pageSize: 20,
  search: '',
  filter: 'all',
  sort: 'updated',
  /** 勾选待清除的提单号（只保留当前页存在的；分页/筛选变化时清空）。 */
  checked: new Set(),
  exportBusy: false,
  selected: '',
  detail: null,
  detailLoading: false,
  detailError: '',
  detailImage: '',
  detailImageError: '',
  detailImageLoading: false,
  detailSeq: 0,
  shotBusy: false,
  /** 「立即刷新」的进度：note 只属于 refreshAwb 这一票，轮询期间 refreshPolling=true。 */
  refreshAwb: '',
  refreshPolling: false,
  refreshNote: '',
  refreshError: false,

  showAdd: false,
  addText: '',
  addNote: '',
  addBusy: false,
  addInfo: '',
  importItems: [],
  importInfo: '',
  importBusy: false,

  queryInput: '',
  queryBusy: false,
  queryNotice: '',
  queryProgress: '',
  /** 后端返回的逐行结果（分批一票多行）。 */
  queryRows: [],
  /** 按提单汇总后的每票一行（列与工作台跟踪列表一致，页面和导出都用它）。 */
  queryTickets: [],
  querySeq: 0,

  webhooks: [],
  notifications: [],
  hookEditing: '',
  hookName: '',
  hookURL: '',
  hookSplit: true,
  hookLanded: false,
  hookBusy: false,
  hookInfo: '',
  testingHook: '',

  settingsMessage: '',
  settingsOK: false,
  previewAWB: '',
  previewText: '',

  // 轮询设置：后端返回的 {policy, defaults, ranges, updated_at}
  trackingPolicy: null,
  policyMessage: '',
  policyOK: false,
  policyBusy: false,

  // 截图兜底规则（只读）
  captureInfo: null,
  captureError: '',
}

let bannerTimer = null

export function setToken(token) {
  state.token = String(token || '').trim()
  state.tokenDraft = state.token
  try {
    if (state.token) localStorage.setItem(TOKEN_KEY, state.token)
    else localStorage.removeItem(TOKEN_KEY)
  } catch {
    /* 隐私模式下 localStorage 可能不可用，令牌只保留在本次会话 */
  }
}

/* ------------------------------------------------------------------ 接口 */

export class ApiError extends Error {
  constructor(message, status = 0) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

function detailOf(payload) {
  if (!payload || typeof payload !== 'object') return ''
  const detail = payload.detail
  if (typeof detail === 'string') return detail.trim()
  if (Array.isArray(detail)) {
    return detail
      .map((item) => {
        if (item && typeof item === 'object' && 'msg' in item) return String(item.msg)
        return JSON.stringify(item)
      })
      .join('；')
  }
  if (detail && typeof detail === 'object') return JSON.stringify(detail)
  return ''
}

async function request(path, options = {}) {
  const { method = 'GET', body, timeout = 20000, signal, raw = false } = options
  const controller = new AbortController()
  let timedOut = false
  const timer = setTimeout(() => {
    timedOut = true
    controller.abort()
  }, timeout)
  const forwardAbort = () => controller.abort()
  if (signal) {
    if (signal.aborted) controller.abort()
    else signal.addEventListener('abort', forwardAbort, { once: true })
  }

  try {
    const headers = { Accept: 'application/json' }
    if (state.token) headers.Authorization = `Bearer ${state.token}`
    let payload
    if (body instanceof FormData) {
      payload = body
    } else if (body !== undefined) {
      headers['Content-Type'] = 'application/json'
      payload = JSON.stringify(body)
    }

    const response = await fetch(path, {
      method,
      headers,
      body: payload,
      signal: controller.signal,
      credentials: 'same-origin',
    })

    if (raw) {
      if (!response.ok) {
        const data = await response.json().catch(() => null)
        throw new ApiError(detailOf(data) || `请求失败（HTTP ${response.status}）`, response.status)
      }
      return response
    }

    if (response.status === 204) return null
    const data = await response.json().catch(() => null)
    if (!response.ok) {
      throw new ApiError(detailOf(data) || `请求失败（HTTP ${response.status}）`, response.status)
    }
    return data
  } catch (error) {
    if (error instanceof ApiError) throw error
    if (signal?.aborted) throw new ApiError('请求已取消')
    if (timedOut) throw new ApiError('请求超时，请稍后重试')
    throw new ApiError('无法连接后端服务，请确认服务已启动且地址正确')
  } finally {
    clearTimeout(timer)
    if (signal) signal.removeEventListener('abort', forwardAbort)
  }
}

function queryString(values) {
  const params = new URLSearchParams()
  for (const [key, value] of Object.entries(values)) {
    if (value === undefined || value === null || value === '') continue
    params.set(key, String(value))
  }
  const encoded = params.toString()
  return encoded ? `?${encoded}` : ''
}

export const api = {
  health: () => request('/api/health', { timeout: 15000 }),
  summary: () => request('/api/workbench/summary'),

  listShipments: ({ q, filter, sort, page, pageSize } = {}) =>
    request(`/api/workbench/shipments${queryString({ q, filter, sort, page, page_size: pageSize })}`),

  addShipments: (awbs, note) =>
    request('/api/workbench/shipments', { method: 'POST', body: note ? { awbs, note } : { awbs }, timeout: 30000 }),

  /** 按当前搜索/筛选条件导出全部跟踪提单；返回原始 Response 以便下载附件。 */
  exportShipments: ({ q, filter, sort } = {}) =>
    request(`/api/workbench/shipments/export${queryString({ q, filter, sort })}`, {
      raw: true,
      timeout: 90000,
    }),

  /** 批量清除跟踪（勾选后一次删除）。 */
  deleteShipments: (awbs) =>
    request('/api/workbench/shipments/delete', { method: 'POST', body: { awbs }, timeout: 60000 }),

  getShipment: (awb) => request(`/api/workbench/shipments/${encodeURIComponent(awb)}`),
  updateShipment: (awb, patch) =>
    request(`/api/workbench/shipments/${encodeURIComponent(awb)}`, { method: 'PATCH', body: patch }),
  deleteShipment: (awb) =>
    request(`/api/workbench/shipments/${encodeURIComponent(awb)}`, { method: 'DELETE' }),
  refreshShipment: (awb) =>
    request(`/api/workbench/shipments/${encodeURIComponent(awb)}/refresh`, { method: 'POST' }),
  refreshAll: () => request('/api/workbench/refresh', { method: 'POST', body: {} }),
  screenshot: (awb) =>
    request(`/api/workbench/shipments/${encodeURIComponent(awb)}/screenshot`, { method: 'POST', timeout: 160000 }),
  screenshotBytes: (id) =>
    request(`/api/workbench/screenshots/${encodeURIComponent(id)}`, { timeout: 30000, raw: true }),
  // 手动（重新）发送企微通知；有最新截图会一起带上。
  notifyNow: (awb, event = 'split') =>
    request(`/api/workbench/shipments/${encodeURIComponent(awb)}/notify`, {
      method: 'POST',
      body: { event },
      timeout: 30000,
    }),

  preview: (awb, event = 'split') =>
    request(`/api/workbench/shipments/${encodeURIComponent(awb)}/preview`, { method: 'POST', body: { event } }),

  webhooks: async () => {
    const payload = await request('/api/workbench/webhooks')
    return payload.items || []
  },
  createWebhook: (name, url, events) =>
    request('/api/workbench/webhooks', { method: 'POST', body: { name, url, events, enabled: true } }),
  updateWebhook: (id, patch) =>
    request(`/api/workbench/webhooks/${encodeURIComponent(id)}`, { method: 'PATCH', body: patch }),
  deleteWebhook: (id) =>
    request(`/api/workbench/webhooks/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  testWebhook: (id) =>
    request(`/api/workbench/webhooks/${encodeURIComponent(id)}/test`, { method: 'POST', timeout: 25000 }),
  notifications: async (limit = 100) => {
    const payload = await request(`/api/workbench/notifications${queryString({ limit })}`)
    return payload.items || []
  },

  // 轮询/通知策略：设置页可改，保存后后端立即生效。
  trackingSettings: () => request('/api/workbench/tracking-settings'),
  saveTrackingSettings: (policy) =>
    request('/api/workbench/tracking-settings', { method: 'PUT', body: policy }),
  resetTrackingSettings: () =>
    request('/api/workbench/tracking-settings/reset', { method: 'POST', body: {} }),
  // 按当前默认间隔重排全部提单（历史数据收口）
  applyTrackingInterval: () =>
    request('/api/workbench/tracking-settings/apply-interval', { method: 'POST', body: {} }),

  // 截图能力与兜底规则（只读，设置页展示）
  captureSettings: () => request('/api/workbench/capture-settings'),

  query: (awb, signal) => request('/api/query', { method: 'POST', body: { awb }, signal, timeout: 360000 }),
  startBatch: (awbs, signal) =>
    request('/api/batch', { method: 'POST', body: { awbs }, signal, timeout: 60000 }),
  batchStatus: (jobId, signal) =>
    request(`/api/batch/${encodeURIComponent(jobId)}`, { signal, timeout: 20000 }),

  /**
   * 把页面上已有的结果（实时查询当前结果）导出成 xlsx。
   * 后端只按传过去的行生成文件，不再查库，导出内容与屏幕一致；
   * 版式与工作台跟踪列表导出相同（同一套列），两份文件可以直接拼。
   */
  exportResults: (results, { title, filename, filterLabel } = {}) =>
    request('/api/export', {
      method: 'POST',
      body: { results, title, filename, filter_label: filterLabel },
      raw: true,
      timeout: 120000,
    }),

  importFile: (file, signal) => {
    const body = new FormData()
    body.append('file', file)
    return request('/api/import', { method: 'POST', body, signal, timeout: 45000 })
  },
}

/* ------------------------------------------------------------------ DOM */

export const $ = (selector, root = document) => root.querySelector(selector)
export const $$ = (selector, root = document) => Array.from(root.querySelectorAll(selector))

const ESCAPES = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }
export function esc(value) {
  return String(value ?? '').replace(/[&<>"']/g, (char) => ESCAPES[char])
}

export function icon(name, className = '') {
  return `<svg class="ico ${className}" aria-hidden="true"><use href="#i-${name}"/></svg>`
}

export function tag(value, tone = 'blue') {
  return `<span class="tag tag-${tone}">${esc(value)}</span>`
}

export function spinner(label = '加载中') {
  return `<span class="spinner" role="status" aria-label="${esc(label)}"></span>`
}

export function setBusyButton(button, busy, busyLabel = '处理中…') {
  if (!button) return
  if (busy) {
    button.dataset.label = button.innerHTML
    button.disabled = true
    button.innerHTML = `${spinner('处理中')}<span>${esc(busyLabel)}</span>`
  } else {
    if (button.dataset.label !== undefined) button.innerHTML = button.dataset.label
    button.disabled = false
    delete button.dataset.label
  }
}

/* ------------------------------------------------------------------ 横幅 */

export function bannerHtml() {
  if (!state.banner) return ''
  return `<div class="banner${state.bannerError ? ' error' : ''}">
    <span>${esc(state.banner)}</span>
    <button type="button" class="icon-btn" data-action="close-banner" aria-label="关闭提示">${icon('x')}</button>
  </div>`
}

export function setBanner(message, isError = false, auto = !isError) {
  state.banner = String(message || '')
  state.bannerError = Boolean(isError)
  if (bannerTimer) {
    clearTimeout(bannerTimer)
    bannerTimer = null
  }
  updateBanner()
  if (state.banner && auto) {
    bannerTimer = setTimeout(() => {
      state.banner = ''
      updateBanner()
    }, 6000)
  }
}

export function updateBanner() {
  for (const slot of $$('.banner-slot')) slot.innerHTML = bannerHtml()
}

action('close-banner', () => setBanner('', false))

/* ------------------------------------------------------------------ Toast */

const TOAST_META = {
  success: { icon: 'check', className: 'toast-success' },
  error: { icon: 'alert', className: 'toast-error' },
  info: { icon: 'bell', className: 'toast-info' },
}

export function toast({ type = 'success', title = '', desc = '', duration = 2600 } = {}) {
  const root = $('#toast-root')
  if (!root) return
  const meta = TOAST_META[type] || TOAST_META.info
  const node = document.createElement('div')
  node.className = `toast ${meta.className}`
  node.innerHTML = `
    <span class="toast-mark">${icon(meta.icon)}</span>
    <span class="toast-content">
      <strong class="toast-title">${esc(title)}</strong>
      ${desc ? `<span class="toast-desc">${esc(desc)}</span>` : ''}
    </span>
    <button type="button" class="toast-close" aria-label="关闭提示">${icon('x')}</button>`
  const close = () => {
    if (!node.isConnected) return
    node.classList.add('leaving')
    setTimeout(() => node.remove(), 180)
  }
  node.querySelector('.toast-close').addEventListener('click', close)
  root.append(node)
  if (duration > 0) setTimeout(close, duration)
}

/* ------------------------------------------------------------------ 确认框 */

export function confirmDialog({
  title = '确认操作',
  message = '',
  confirm = '确定',
  cancel = '取消',
  danger = false,
} = {}) {
  return new Promise((resolve) => {
    const layer = document.createElement('div')
    layer.className = 'modal-layer'
    layer.innerHTML = `
      <div class="modal" role="dialog" aria-modal="true" aria-labelledby="confirm-title">
        <h3 id="confirm-title">${esc(title)}</h3>
        ${message ? `<p>${esc(message)}</p>` : ''}
        <div class="modal-actions">
          <button type="button" class="btn btn-ghost" data-cancel>${esc(cancel)}</button>
          <button type="button" class="btn ${danger ? 'btn-danger' : 'btn-primary'}" data-confirm>${esc(confirm)}</button>
        </div>
      </div>`
    const close = (value) => {
      document.removeEventListener('keydown', onKey, true)
      layer.remove()
      resolve(value)
    }
    const onKey = (event) => {
      if (event.key === 'Escape') {
        event.preventDefault()
        event.stopPropagation()
        close(false)
      }
    }
    layer.querySelector('[data-cancel]').addEventListener('click', () => close(false))
    layer.querySelector('[data-confirm]').addEventListener('click', () => close(true))
    layer.addEventListener('click', (event) => {
      if (event.target === layer) close(false)
    })
    document.addEventListener('keydown', onKey, true)
    document.body.append(layer)
    layer.querySelector('[data-confirm]').focus()
  })
}

/* ------------------------------------------------------------------ 大图 */

export function openImageModal(src, alt = '航司截图') {
  const layer = document.createElement('div')
  layer.className = 'modal-layer'
  layer.innerHTML = `
    <div class="modal image-modal" role="dialog" aria-modal="true" aria-label="${esc(alt)}">
      <img src="${esc(src)}" alt="${esc(alt)}">
      <div class="modal-actions">
        <button type="button" class="btn btn-secondary" data-close>关闭</button>
      </div>
    </div>`
  const close = () => {
    document.removeEventListener('keydown', onKey, true)
    layer.remove()
  }
  const onKey = (event) => {
    if (event.key === 'Escape') {
      event.preventDefault()
      event.stopPropagation()
      close()
    }
  }
  layer.querySelector('[data-close]').addEventListener('click', close)
  layer.addEventListener('click', (event) => {
    if (event.target === layer) close()
  })
  document.addEventListener('keydown', onKey, true)
  document.body.append(layer)
}

action('preview-image', (element) => {
  const src = element.dataset.src
  if (src) openImageModal(src)
})

/* ------------------------------------------------------------------ 右键菜单 */

let dismissContextMenu = null

export function closeContextMenu() {
  if (dismissContextMenu) {
    dismissContextMenu()
    dismissContextMenu = null
  }
}

export function contextMenu(items, x, y) {
  closeContextMenu()
  const menu = document.createElement('div')
  menu.className = 'ctx-menu'
  menu.setAttribute('role', 'menu')
  const entries = items.filter(Boolean)
  menu.innerHTML = entries
    .map((item, index) => {
      if (item.separator) return '<div class="ctx-sep" role="separator"></div>'
      return `<button type="button" class="ctx-item${item.danger ? ' danger' : ''}" role="menuitem"
        data-index="${index}"${item.disabled ? ' disabled' : ''}>${esc(item.label)}</button>`
    })
    .join('')
  for (const button of menu.querySelectorAll('.ctx-item')) {
    const item = entries[Number(button.dataset.index)]
    button.addEventListener('click', () => {
      close()
      item?.action?.()
    })
  }
  document.body.append(menu)
  const rect = menu.getBoundingClientRect()
  const left = Math.min(Math.max(8, x), window.innerWidth - rect.width - 8)
  const top = Math.min(Math.max(8, y), window.innerHeight - rect.height - 8)
  menu.style.left = `${left}px`
  menu.style.top = `${top}px`

  const close = () => {
    menu.remove()
    document.removeEventListener('pointerdown', onPointer, true)
    document.removeEventListener('keydown', onKey, true)
    window.removeEventListener('resize', close)
    window.removeEventListener('scroll', close, true)
    dismissContextMenu = null
  }
  const onPointer = (event) => {
    if (!menu.contains(event.target)) close()
  }
  const onKey = (event) => {
    if (event.key === 'Escape') close()
  }
  dismissContextMenu = close
  // 下一拍再挂监听，避免触发菜单的这次点击立刻把它关掉。
  setTimeout(() => {
    document.addEventListener('pointerdown', onPointer, true)
    document.addEventListener('keydown', onKey, true)
    window.addEventListener('resize', close)
    window.addEventListener('scroll', close, true)
  }, 0)
}

/* ------------------------------------------------------------------ 复制/外链 */

function fallbackCopy(value) {
  const area = document.createElement('textarea')
  area.value = value
  area.setAttribute('readonly', 'readonly')
  area.style.position = 'fixed'
  area.style.opacity = '0'
  document.body.append(area)
  area.select()
  try {
    document.execCommand('copy')
  } finally {
    area.remove()
  }
}

export async function copyText(value, label = '', desc = '') {
  const content = String(value ?? '').trim()
  if (!content) return
  try {
    await navigator.clipboard.writeText(content)
  } catch {
    fallbackCopy(content)
  }
  toast({ type: 'success', title: `已复制${label}`, desc: desc || content, duration: 2200 })
}

export function openExternal(raw) {
  const target = String(raw ?? '').trim()
  if (!target) return
  let url = target
  if (!/^https?:\/\//i.test(url)) {
    try {
      // 只允许同源相对路径；把所有前导斜杠收成一个，避免 //evil.com 这类协议相对地址。
      url = new URL(url.replace(/^\/+/, '/'), window.location.origin).href
    } catch {
      return
    }
  }
  window.open(url, '_blank', 'noopener,noreferrer')
}

/** 把接口返回的二进制（xlsx 等）下载到本地；工作台和实时查询共用。 */
export function saveBlob(blob, filename) {
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.rel = 'noopener'
  document.body.append(link)
  link.click()
  link.remove()
  // 下载是异步的，稍后再回收 blob，避免刚点就失效。
  setTimeout(() => URL.revokeObjectURL(url), 5000)
}

/* ------------------------------------------------------------------ 小工具 */

export function formatMaskedURL(raw) {
  return maskURLText(raw)
}

export function formatNotificationStatus(status) {
  return notificationStatus(status)
}

export function textOr(value, fallback) {
  return text(value, fallback)
}

export function isVisible(element) {
  return Boolean(element && element.isConnected && element.offsetParent !== null)
}