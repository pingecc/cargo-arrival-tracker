// 应用外壳：启动/连接、hash 路由、侧栏/顶栏、快捷键、20 秒自动刷新。
// 页面逻辑分别在 dashboard.js / query.js / notify.js / settings.js。

import {
  $, $$, action, actions, api, app, closeContextMenu, copyText, esc, icon, setBanner,
  setToken, state, toast,
} from './core.js'
import * as dashboard from './dashboard.js'
import * as query from './query.js'
import * as notify from './notify.js'
import * as settings from './settings.js'

const PAGE_IDS = ['dashboard', 'query', 'notify', 'settings']

const PAGES = {
  dashboard: {
    title: '工作台',
    subtitle() {
      return state.lastSync
        ? `数据更新于 ${state.lastSync} · 每 20 秒自动刷新`
        : '正在读取工作台…'
    },
    mount: dashboard.mount,
    unmount: dashboard.unmount,
    onEnter: () => dashboard.load(),
    refresh: () => dashboard.refresh(),
    reload: () => dashboard.refresh(),
    onKey: dashboard.onKey,
  },
  query: {
    title: '实时查询',
    subtitle: () => '单票实时查询 / 批量轮询进度',
    mount: query.mount,
    unmount: query.unmount,
    onEnter: () => {},
    refresh: () => {},
    reload: () => {},
    onKey: query.onKey,
  },
  notify: {
    title: '通知设置',
    subtitle: () => '企微群机器人 · 分批与落地通知',
    mount: notify.mount,
    unmount: notify.unmount,
    onEnter: () => notify.load(),
    refresh: () => notify.load(),
    reload: () => notify.load(),
    onKey: notify.onKey,
  },
  settings: {
    title: '设置',
    subtitle: () => '后端连接 · 工作台令牌 · 快捷键',
    mount: settings.mount,
    unmount: settings.unmount,
    onEnter: () => {},
    refresh: () => settings.refresh(),
    reload: () => settings.refresh(),
    onKey: settings.onKey,
  },
}

/* ------------------------------------------------------------------ 路由 */

function readHash() {
  const match = /^#\/(dashboard|query|notify|settings)$/.exec(window.location.hash)
  return match ? match[1] : 'dashboard'
}

function writeHash(page) {
  try {
    history.replaceState(null, '', `#/${page}`)
  } catch {
    /* 某些 file:// 场景不允许改历史记录，忽略 */
  }
}

function navigate(id, { initial = false } = {}) {
  if (!PAGES[id]) id = 'dashboard'
  if (!initial && state.page === id) {
    if (id === 'dashboard') dashboard.refresh()
    else if (id === 'notify') notify.load()
    else if (id === 'settings') settings.refresh()
    return
  }
  if (PAGES[state.page]?.unmount) PAGES[state.page].unmount()
  dashboard.closeDetail()
  closeContextMenu()
  state.page = id
  if (!initial) setBanner('', false)
  writeHash(id)
  renderChrome()
  renderPage()
  PAGES[id].onEnter?.()
}

function renderPage() {
  const host = $('#page-host')
  if (!host) return
  if (state.page !== 'settings' && !state.connected) {
    host.innerHTML = offlineHtml()
    return
  }
  PAGES[state.page].mount(host)
}

function renderChrome() {
  const page = PAGES[state.page] || PAGES.dashboard
  for (const item of $$('.nav-item')) {
    const active = item.dataset.page === state.page
    item.classList.toggle('active', active)
    item.setAttribute('aria-current', active ? 'page' : 'false')
  }

  const title = $('#page-title')
  if (title) title.textContent = page.title
  const subtitle = $('#page-subtitle')
  if (subtitle) subtitle.textContent = page.subtitle()

  const pill = $('#conn-pill')
  if (pill) {
    pill.classList.toggle('ok', state.connected)
    pill.innerHTML = `<span class="dot"></span>${state.connected ? '已连接' : '未连接'}`
  }

  const dot = $('#side-dot')
  if (dot) dot.classList.toggle('ok', state.connected)
  const sideState = $('#side-state')
  if (sideState) sideState.textContent = state.connected ? '后端已连接' : '后端未连接'
  const sideDetail = $('#side-detail')
  if (sideDetail) {
    if (!state.connected) {
      sideDetail.textContent = '请到设置检查地址与令牌'
    } else if (!state.summary.tracking.enabled) {
      sideDetail.textContent = '自动轮询已关闭'
    } else {
      sideDetail.textContent = `轮询每 ${state.summary.tracking.interval_minutes || 0} 分钟 · 队列 ${state.summary.tracking.queue || 0}`
    }
  }
  const updated = $('#side-updated')
  if (updated) updated.textContent = state.lastSync ? `更新于 ${state.lastSync}` : '尚未同步'

  const refresh = $('#refresh-button')
  if (refresh) {
    refresh.disabled = !state.connected || state.busy
    refresh.innerHTML = state.busy
      ? '<span class="spinner" role="status" aria-label="刷新中"></span><span>刷新中…</span>'
      : `${icon('refresh')}<span>刷新</span>`
  }

  if (state.page === 'settings') {
    const status = $('#status-lines')
    if (status) settings.refreshStatusOnly()
  }
}

/* ------------------------------------------------------------------ 离线/启动 */

function offlineHtml() {
  const message = state.bannerError && state.banner
    ? state.banner
    : '请检查后端地址、网络或工作台令牌。'
  return `<div class="offline-wrap"><div class="offline-card">
    <div class="offline-ico">${icon('wifi-off')}</div>
    <h2>未连接后端</h2>
    <p>${esc(message)}</p>
    <div class="offline-actions">
      <button type="button" class="btn btn-primary btn-sm" data-action="reconnect">${icon('refresh')}重新连接</button>
      <button type="button" class="btn btn-secondary btn-sm" data-action="open-settings">${icon('settings')}修改连接</button>
    </div>
  </div></div>`
}

function showBoot() {
  $('#boot').hidden = false
  $('#shell').hidden = true
  $('#setup').hidden = true
}

function showShell() {
  $('#boot').hidden = true
  $('#setup').hidden = true
  $('#shell').hidden = false
}

function setupHtml(message) {
  return `<aside class="setup-aside">
    <div class="setup-brand">
      <div class="logo">清</div>
      <div><h1>清关落地工作台</h1><p>OVERSEAS CHANNEL · ARRIVAL DESK</p></div>
    </div>
    <div class="setup-points">
      <div class="setup-point">输入提单号，自动匹配航司网站</div>
      <div class="setup-point">分批运单按趟次展示落地时间</div>
      <div class="setup-point">落地变化可推送到企微群</div>
      <div class="setup-point">数据保存在后端，页面只做展示</div>
    </div>
    <div class="setup-foot">海外渠道部 · 清关单证员</div>
  </aside>
  <div class="setup-main">
    <div class="setup-card">
      <h2>连接后端</h2>
      <p>当前页面由后端直接托管，填写工作台令牌即可进入。</p>
      <span class="field-label">后端地址</span>
      <div class="conn-address">${esc(window.location.origin)}</div>
      <span class="field-label">工作台令牌（WORKBENCH_TOKEN）</span>
      <div class="token-row">
        <input class="input mono" id="setup-token" type="text" autocomplete="off" autocapitalize="off" spellcheck="false"
          value="${esc(state.token)}" placeholder="未设置令牌时留空" aria-label="工作台令牌">
        <button type="button" class="btn btn-secondary" data-action="setup-copy-token" id="setup-copy-token"
          title="复制工作台令牌" aria-label="复制工作台令牌">${icon('copy')}复制</button>
      </div>
      <span class="setup-msg" id="setup-message">${esc(message)}</span>
      <button type="button" class="btn btn-primary" data-action="setup-connect" id="setup-connect">保存并连接</button>
      <span class="setup-hint">令牌明文显示，只保存在当前浏览器 localStorage；后端未设置 WORKBENCH_TOKEN 时留空即可。把令牌复制给同事，对方在登录页填入同一个令牌即可进入。</span>
    </div>
  </div>`
}

function showSetup(message = '') {
  $('#boot').hidden = true
  $('#shell').hidden = true
  const setup = $('#setup')
  setup.hidden = false
  setup.innerHTML = setupHtml(message)
  const input = $('#setup-token')
  if (input) {
    input.addEventListener('keydown', (event) => {
      if (event.key === 'Enter') {
        event.preventDefault()
        setupConnect()
      }
    })
    requestAnimationFrame(() => input.focus())
  }
}

async function setupConnect() {
  const input = $('#setup-token')
  const button = $('#setup-connect')
  const message = $('#setup-message')
  const token = input ? input.value.trim() : ''
  const previous = state.token
  if (button) {
    button.disabled = true
    button.innerHTML = '<span class="spinner" role="status" aria-label="连接中"></span>连接中…'
  }
  if (message) {
    message.textContent = '正在测试连接…'
    message.classList.remove('ok')
  }
  state.token = token
  try {
    const health = await api.health()
    const summary = await api.summary()
    setToken(token)
    state.health = health
    state.summary = summary
    state.connected = true
    state.banner = ''
    state.bannerError = false
    showShell()
    renderChrome()
    navigate(readHash(), { initial: true })
    toast({
      type: 'success',
      title: '已连接后端',
      desc: `${window.location.origin} · ${Number(health.airlines) || 0} 条航司规则`,
      duration: 2500,
    })
  } catch (error) {
    state.token = previous
    state.connected = false
    if (message) {
      message.textContent = error.status === 401
        ? '未授权：令牌不正确，请检查后端 WORKBENCH_TOKEN'
        : `连接失败：${error.message}`
      message.classList.remove('ok')
    }
  } finally {
    if (button) {
      button.disabled = false
      button.innerHTML = '保存并连接'
    }
  }
}

async function reconnect() {
  if (state.busy) return
  try {
    const health = await api.health()
    const summary = await api.summary()
    state.health = health
    state.summary = summary
    state.connected = true
    setBanner('已重新连接后端', false)
    renderChrome()
    renderPage()
    PAGES[state.page].onEnter?.()
    toast({
      type: 'success',
      title: '已连接后端',
      desc: `${window.location.origin} · ${Number(health.airlines) || 0} 条航司规则`,
      duration: 2500,
    })
  } catch (error) {
    state.connected = false
    if (error.status === 401) {
      showSetup('未授权：请检查工作台令牌')
      return
    }
    setBanner(`连接后端失败：${error.message}`, true)
    renderChrome()
    renderPage()
  }
}

async function boot() {
  showBoot()
  try {
    const health = await api.health()
    state.health = health
    const summary = await api.summary()
    state.summary = summary
    state.connected = true
    showShell()
    renderChrome()
    navigate(readHash(), { initial: true })
  } catch (error) {
    state.connected = false
    if (error.status === 401) {
      showSetup('连接后端需要工作台令牌（WORKBENCH_TOKEN）。')
      return
    }
    showShell()
    setBanner(`连接后端失败：${error.message}`, true)
    renderChrome()
    navigate('dashboard', { initial: true })
  }
}

/* ------------------------------------------------------------------ 注册 */

app.navigate = (page) => navigate(page)
app.openSettings = () => navigate('settings')
app.reconnect = () => reconnect()
app.renderShell = () => renderChrome()
app.reloadCurrent = () => {
  if (!state.connected) return reconnect()
  PAGES[state.page].reload?.()
}
app.afterConnect = () => {
  renderChrome()
  if (state.page !== 'settings') renderPage()
  dashboard.load({ silent: true })
}

action('reconnect', () => reconnect())
action('setup-connect', () => setupConnect())
action('setup-copy-token', async () => {
  const input = $('#setup-token')
  const token = input ? input.value.trim() : state.token
  if (!token) {
    toast({
      type: 'info',
      title: '还没有可复制的令牌',
      desc: '请先填写工作台令牌（后端未设置 WORKBENCH_TOKEN 时留空即可）',
      duration: 3000,
    })
    return
  }
  await copyText(token, '工作台令牌', '同事在登录页填入同一个令牌即可进入工作台')
})
action('refresh-current', () => app.reloadCurrent())

/* ------------------------------------------------------------------ 事件 */

document.addEventListener('click', async (event) => {
  const target = event.target.closest('[data-action]')
  if (!target) return
  if (target.disabled) return
  const handler = actions[target.dataset.action]
  if (!handler) return
  // 复选框靠浏览器自己切换 checked，处理函数读 element.checked；
  // 这里 preventDefault 会撤销勾选，所以只对非复选框阻止默认行为。
  if (!(target instanceof HTMLInputElement && target.type === 'checkbox')) event.preventDefault()
  try {
    await handler(target, event)
  } catch (error) {
    console.error('操作失败', error)
    setBanner(`操作失败：${error.message}`, true)
  }
})

document.addEventListener('keydown', (event) => {
  const mod = event.ctrlKey || event.metaKey
  const key = event.key

  if (key === 'Escape') {
    if (document.querySelector('.modal-layer, .ctx-menu')) return
    if (state.selected) {
      dashboard.closeDetail()
      event.preventDefault()
    }
    return
  }

  if ((event.altKey && !mod && ['1', '2', '3', '4'].includes(key)) ||
      (mod && ['1', '2', '3', '4'].includes(key))) {
    // 浏览器会把 Ctrl+1…8 留给标签页切换，所以 Web 版主推 Alt+1…4；
    // 同时保留 Ctrl+1…4 快捷键（浏览器允许时生效）。
    event.preventDefault()
    navigate(PAGE_IDS[Number(key) - 1])
    return
  }
  if (mod && key.toLowerCase() === 'f') {
    event.preventDefault()
    navigate('dashboard')
    setTimeout(() => {
      const search = $('#search-input')
      if (search) {
        search.focus()
        search.select()
      }
    }, 60)
    return
  }
  if ((mod && key.toLowerCase() === 'r') || key === 'F5') {
    event.preventDefault()
    app.reloadCurrent()
    return
  }
  if (mod && event.shiftKey && key.toLowerCase() === 'c') {
    event.preventDefault()
    if (state.selected) copyText(state.selected, '提单号')
    return
  }
  if (PAGES[state.page]?.onKey?.(event)) return
})

window.addEventListener('hashchange', () => {
  if ($('#shell').hidden) return
  const page = readHash()
  if (page !== state.page) navigate(page)
})

setInterval(() => {
  if (document.hidden) return
  if (!state.connected) return
  if (state.page !== 'dashboard') return
  dashboard.refresh()
}, 20000)

boot()
