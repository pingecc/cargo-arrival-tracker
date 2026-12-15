// 通知设置页：企微 webhook 管理、通知记录、消息预览。

import {
  $, action, api, bannerHtml, confirmDialog, esc, formatMaskedURL, icon, setBanner, state, tag, toast,
} from './core.js'
import {
  eventLabels, notificationStatus, text,
} from './format.js'

let loading = false

function emptyState(message, actionHtml = '') {
  return `<div class="empty-box"><p>${esc(message)}</p>${actionHtml ? `<div class="empty-actions">${actionHtml}</div>` : ''}</div>`
}

function webhookItemHtml(hook) {
  const events = eventLabels(hook.events).join(' / ')
  const enabledTag = hook.enabled ? tag('启用', 'green') : tag('停用', 'muted')
  const testing = state.testingHook === hook.id
  return `<div class="webhook-item">
    <div class="hook-main">
      <div class="hook-name"><strong>${esc(hook.name || '未命名 webhook')}</strong>${enabledTag}</div>
      <span class="hook-url" title="${esc(formatMaskedURL(hook.url))}">${esc(formatMaskedURL(hook.url))}</span>
      <span class="hook-events">事件：${esc(events)}</span>
    </div>
    <div class="hook-actions">
      <button type="button" class="btn btn-secondary btn-sm" data-action="hook-test" data-id="${esc(hook.id)}"
        ${testing ? 'disabled' : ''}>${testing
          ? '<span class="spinner" role="status" aria-label="发送中"></span>发送中…'
          : `${icon('send')}测试`}</button>
      <button type="button" class="btn btn-ghost btn-sm" data-action="hook-edit" data-id="${esc(hook.id)}">编辑</button>
      <button type="button" class="btn btn-ghost btn-sm" data-action="hook-toggle" data-id="${esc(hook.id)}"
        data-enabled="${hook.enabled ? '1' : '0'}">${hook.enabled ? '停用' : '启用'}</button>
      <button type="button" class="btn btn-ghost btn-sm" data-action="hook-delete" data-id="${esc(hook.id)}">删除</button>
    </div>
  </div>`
}

function renderWebhookList() {
  const host = $('#webhook-list')
  if (!host) return
  if (!state.webhooks.length) {
    host.innerHTML = emptyState('还没有配置 webhook。填写下方地址后保存即可。')
    return
  }
  host.innerHTML = `<div class="webhook-list">${state.webhooks.map(webhookItemHtml).join('')}</div>`
}

function renderNotifications() {
  const host = $('#notification-list')
  if (!host) return
  if (!state.notifications.length) {
    host.innerHTML = emptyState('还没有通知记录。')
    return
  }
  const items = state.notifications.slice(0, 60).map((item) => {
    const status = notificationStatus(item.status)
    return `<div class="record-item">
      <span class="record-time">${esc(text(item.created_at, '—'))}</span>
      <div class="record-main">
        <div class="record-top">
          <span class="record-awb">${esc(item.awb)}</span>
          <span class="record-hook">${esc(text(item.webhook_name, '—'))}</span>
        </div>
        ${item.error ? `<span class="record-error" title="${esc(item.error)}">${esc(item.error)}</span>` : ''}
      </div>
      ${tag(status.text, status.tone)}
    </div>`
  }).join('')
  host.innerHTML = `<div class="record-list">${items}</div>`
}

function hookFormHtml() {
  const editing = state.hookEditing !== ''
  return `<div class="card-head">
    <div class="card-titles">
      <h2>${editing ? '编辑 webhook' : '新增 webhook'}</h2>
      <p>企微群机器人地址可以从群设置里复制；保存后可发送测试消息</p>
    </div>
  </div>
  <div class="card-body">
    <input class="input" id="hook-name" maxlength="100" value="${esc(state.hookName)}"
      placeholder="名称，例如：海外渠道部分批群" aria-label="webhook 名称">
    <input class="input" id="hook-url" value="${esc(state.hookURL)}"
      placeholder="https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…" aria-label="webhook 地址">
    <div class="form-row">
      <label class="check"><input type="checkbox" id="hook-split" ${state.hookSplit ? 'checked' : ''}>分批通知</label>
      <label class="check"><input type="checkbox" id="hook-landed" ${state.hookLanded ? 'checked' : ''}>全部实际落地</label>
    </div>
    <div class="form-row">
      <button type="button" class="btn btn-primary" data-action="hook-save" id="hook-save">${icon('check')}保存</button>
      <button type="button" class="btn btn-ghost" data-action="hook-reset">取消编辑</button>
      <span class="muted small" id="hook-info">${esc(state.hookInfo)}</span>
    </div>
  </div>`
}

function wireHookForm() {
  const name = $('#hook-name')
  if (name) name.addEventListener('input', () => { state.hookName = name.value })
  const url = $('#hook-url')
  if (url) url.addEventListener('input', () => { state.hookURL = url.value })
  const split = $('#hook-split')
  if (split) split.addEventListener('change', () => { state.hookSplit = split.checked })
  const landed = $('#hook-landed')
  if (landed) landed.addEventListener('change', () => { state.hookLanded = landed.checked })
}

function renderHookForm() {
  const host = $('#hook-form-card')
  if (!host) return
  host.innerHTML = hookFormHtml()
  wireHookForm()
}

function renderPreview() {
  const host = $('#preview-block')
  if (!host) return
  if (!state.previewText) {
    host.innerHTML = ''
    return
  }
  host.innerHTML = `<div class="message-box"><span class="message-line">${esc(state.previewText)}</span></div>`
}

export function mount(host) {
  host.innerHTML = `<div class="page page-scroll">
    <div class="banner-slot">${bannerHtml()}</div>

    <section class="card">
      <div class="card-head">
        <div class="card-titles">
          <h2>企微群机器人</h2>
          <p>默认规则：分批提单仅首次识别时推送一次，之后批次信息变化不再推送</p>
        </div>
        <div class="card-actions">
          <button type="button" class="btn btn-ghost" data-action="webhooks-refresh">${icon('refresh')}刷新</button>
        </div>
      </div>
      <div class="card-body" id="webhook-list"></div>
    </section>

    <section class="card hook-form-card" id="hook-form-card"></section>

    <section class="card">
      <div class="card-head">
        <div class="card-titles">
          <h2>通知记录</h2>
          <p>最近 100 条；失败会自动重试 3 次</p>
        </div>
      </div>
      <div class="card-body" id="notification-list"></div>
    </section>

    <section class="card">
      <div class="card-head">
        <div class="card-titles">
          <h2>消息预览</h2>
          <p>输入一个已跟踪的提单号，按当前数据生成企微消息</p>
        </div>
      </div>
      <div class="card-body">
        <div class="form-row">
          <input class="input" id="preview-awb" value="${esc(state.previewAWB)}"
            placeholder="160-19553936" aria-label="预览提单号" style="width:240px">
          <button type="button" class="btn btn-secondary btn-lg" data-action="preview-run">${icon('send')}生成预览</button>
        </div>
        <div id="preview-block"></div>
      </div>
    </section>
  </div>`

  renderWebhookList()
  renderNotifications()
  renderHookForm()
  renderPreview()

  const previewInput = $('#preview-awb')
  if (previewInput) {
    previewInput.addEventListener('input', () => { state.previewAWB = previewInput.value })
    previewInput.addEventListener('keydown', (event) => {
      if (event.key === 'Enter') {
        event.preventDefault()
        previewMessage()
      }
    })
  }
}

export async function load() {
  if (!state.connected || loading) return
  loading = true
  const refresh = $('[data-action="webhooks-refresh"]')
  if (refresh) refresh.disabled = true
  try {
    const [hooks, notifications] = await Promise.allSettled([api.webhooks(), api.notifications(100)])
    if (hooks.status === 'rejected') {
      setBanner(`读取 webhook 失败：${hooks.reason.message}`, true)
      return
    }
    state.webhooks = hooks.value || []
    if (notifications.status === 'fulfilled') state.notifications = notifications.value || []
    renderWebhookList()
    renderNotifications()
  } finally {
    loading = false
    if (refresh) refresh.disabled = false
  }
}

async function saveHook(button) {
  if (state.hookBusy) return
  const nameInput = $('#hook-name')
  const urlInput = $('#hook-url')
  const split = $('#hook-split')?.checked ?? false
  const landed = $('#hook-landed')?.checked ?? false
  state.hookName = nameInput ? nameInput.value : state.hookName
  state.hookURL = urlInput ? urlInput.value : state.hookURL
  state.hookSplit = split
  state.hookLanded = landed

  const rawURL = state.hookURL.trim()
  if (!rawURL) {
    state.hookInfo = '请填写 webhook 地址'
    const info = $('#hook-info')
    if (info) info.textContent = state.hookInfo
    return
  }
  const events = []
  if (split) events.push('split')
  if (landed) events.push('landed')
  if (!events.length) {
    state.hookInfo = '至少选择一个通知事件'
    const info = $('#hook-info')
    if (info) info.textContent = state.hookInfo
    return
  }
  const name = state.hookName.trim() || '企微群机器人'
  state.hookBusy = true
  state.hookInfo = '正在保存…'
  const info = $('#hook-info')
  if (info) info.textContent = state.hookInfo
  if (button) {
    button.disabled = true
    button.innerHTML = '<span class="spinner" role="status" aria-label="保存中"></span>保存中…'
  }
  try {
    if (state.hookEditing) {
      await api.updateWebhook(state.hookEditing, { name, url: rawURL, events, enabled: true })
    } else {
      await api.createWebhook(name, rawURL, events)
    }
    toast({ type: 'success', title: 'webhook 已保存', desc: name, duration: 2500 })
    state.hookEditing = ''
    state.hookName = ''
    state.hookURL = ''
    state.hookSplit = true
    state.hookLanded = false
    state.hookInfo = ''
    renderHookForm()
    await load()
  } catch (error) {
    state.hookInfo = `保存失败：${error.message}`
    const current = $('#hook-info')
    if (current) current.textContent = state.hookInfo
    toast({ type: 'error', title: '保存 webhook 失败', desc: error.message, duration: 4000 })
  } finally {
    state.hookBusy = false
  }
}

function editHook(id) {
  const hook = state.webhooks.find((item) => item.id === id)
  if (!hook) return
  state.hookEditing = hook.id
  state.hookName = hook.name || ''
  state.hookURL = hook.url || ''
  state.hookSplit = (hook.events || []).includes('split')
  state.hookLanded = (hook.events || []).includes('landed')
  state.hookInfo = `正在编辑：${hook.name || '未命名 webhook'}`
  renderHookForm()
  const name = $('#hook-name')
  if (name) name.focus()
}

function resetHookForm() {
  state.hookEditing = ''
  state.hookName = ''
  state.hookURL = ''
  state.hookSplit = true
  state.hookLanded = false
  state.hookInfo = ''
  renderHookForm()
}

async function toggleHook(id, enabled) {
  const hook = state.webhooks.find((item) => item.id === id)
  if (!hook) return
  try {
    await api.updateWebhook(id, { enabled })
    toast({
      type: enabled ? 'success' : 'info',
      title: enabled ? '已启用 webhook' : '已停用 webhook',
      desc: hook.name,
      duration: 2200,
    })
    await load()
  } catch (error) {
    setBanner(`修改 webhook 失败：${error.message}`, true)
  }
}

async function deleteHook(id) {
  const hook = state.webhooks.find((item) => item.id === id)
  if (!hook) return
  const confirmed = await confirmDialog({
    title: '删除 webhook',
    message: `确定删除「${hook.name || '未命名 webhook'}」？已发送记录会保留。`,
    confirm: '删除',
    danger: true,
  })
  if (!confirmed) return
  try {
    await api.deleteWebhook(id)
    if (state.hookEditing === id) resetHookForm()
    toast({ type: 'success', title: '已删除 webhook', desc: hook.name, duration: 2200 })
    await load()
  } catch (error) {
    setBanner(`删除 webhook 失败：${error.message}`, true)
  }
}

async function testHook(id) {
  if (state.testingHook) return
  const hook = state.webhooks.find((item) => item.id === id)
  if (!hook) return
  state.testingHook = id
  state.hookInfo = `正在向「${hook.name || 'webhook'}」发送测试消息…`
  renderWebhookList()
  const info = $('#hook-info')
  if (info) info.textContent = state.hookInfo
  try {
    await api.testWebhook(id)
    state.hookInfo = '测试消息已发送，请到群里确认'
    toast({
      type: 'success',
      title: '测试消息已发送',
      desc: `请到「${hook.name || 'webhook'}」群里确认`,
      duration: 3000,
    })
  } catch (error) {
    state.hookInfo = `测试失败：${error.message}`
    toast({ type: 'error', title: '测试消息发送失败', desc: error.message, duration: 4000 })
  } finally {
    state.testingHook = ''
    renderWebhookList()
    const current = $('#hook-info')
    if (current) current.textContent = state.hookInfo
  }
}

async function previewMessage() {
  const awb = (state.previewAWB || '').trim()
  if (!awb) {
    state.previewText = '请输入提单号'
    renderPreview()
    return
  }
  state.previewText = '正在生成…'
  renderPreview()
  try {
    const payload = await api.preview(awb, 'split')
    state.previewText = payload.message || ''
    renderPreview()
  } catch (error) {
    state.previewText = `生成失败：${error.message}`
    renderPreview()
  }
}

export function unmount() {}

export function onKey() {
  return false
}

action('webhooks-refresh', () => load())
action('hook-save', (element) => saveHook(element))
action('hook-reset', () => resetHookForm())
action('hook-edit', (element) => editHook(element.dataset.id))
action('hook-toggle', (element) => toggleHook(element.dataset.id, element.dataset.enabled !== '1'))
action('hook-delete', (element) => deleteHook(element.dataset.id))
action('hook-test', (element) => testHook(element.dataset.id))
action('preview-run', () => previewMessage())
