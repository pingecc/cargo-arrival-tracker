// 设置页：连接/令牌、后端状态、快捷键说明。

import {
  $, action, api, app, bannerHtml, confirmDialog, esc, icon, setBanner, setToken, state, tag, toast,
} from './core.js'

function statusLine(label, value) {
  return `<div class="status-line"><span class="status-label">${esc(label)}</span>
    <span class="status-value">${esc(value)}</span></div>`
}

function enabledText(value) {
  return value ? '启用' : '关闭'
}

function statusHtml() {
  const health = state.health || {}
  const summary = state.summary || {}
  const tracking = summary.tracking || {}
  const capture = summary.capture || {}
  const webhooks = summary.webhooks || {}
  return [
    statusLine('连接', state.connected ? '已连接' : '未连接'),
    statusLine('后端地址', window.location.origin),
    statusLine('航司规则', `${Number(health.airlines) || 0} 条`),
    statusLine('后端时间', health.time || '—'),
    statusLine('轮询', `${enabledText(tracking.enabled)} · 每 ${Number(tracking.scan_seconds) || 0}s 扫描 · 默认 ${Number(tracking.interval_minutes) || 0} 分钟 · 队列 ${Number(tracking.queue) || 0}`),
    statusLine('轮询进行中', `${Number(tracking.in_flight) || 0} 条`),
    statusLine('截图能力', `${enabledText(capture.enabled)} · ${capture.browser_available ? '浏览器可用' : '浏览器不可用'}`),
    statusLine('webhook', `${Number(webhooks.total) || 0} 个 · 启用 ${Number(webhooks.enabled) || 0} 个`),
    statusLine('应用版本', '清关落地工作台 Web v0.1'),
  ].join('')
}

function renderStatus() {
  const host = $('#status-lines')
  if (host) host.innerHTML = statusHtml()
}

function setMessage(message, ok) {
  state.settingsMessage = message
  state.settingsOK = Boolean(ok)
  const node = $('#settings-message')
  if (node) {
    node.textContent = message
    node.classList.toggle('ok', Boolean(ok))
  }
}

function tokenInput() {
  const input = $('#settings-token')
  return input ? input.value.trim() : state.token
}

/* --------------------------------------------------------------- 轮询设置 */

// 可在设置页调整的轮询/通知参数；key 与后端 RuntimePolicy 的 JSON 字段一一对应。
const POLICY_FIELDS = [
  { key: 'scan_seconds', label: '扫描节拍（秒）', hint: '多久扫一次到期提单' },
  { key: 'interval_minutes', label: '默认轮询间隔（分钟）', hint: '新票和没单独设置过的票都按它排期' },
  { key: 'batch_limit', label: '每轮最多领取（条）', hint: '一轮最多取多少票' },
  { key: 'backoff_factor', label: '失败后间隔放大倍数', step: '0.1', hint: '失败一次就把间隔乘这个倍数；1 表示不放大' },
  { key: 'backoff_max_minutes', label: '最长轮询间隔（分钟）', hint: '连续失败把间隔拉长时，最多拉到这个值' },
  { key: 'backoff_max_failures', label: '最多放大几次', hint: '连续失败到几次后不再继续放大间隔' },
  { key: 'notify_max_attempts', label: '通知最多发送次数', hint: '含首次，用完标记失败' },
  { key: 'notify_retry_minutes', label: '通知重试间隔（分钟）', hint: '第 N 次重试等 N 倍' },
  { key: 'notify_interval_seconds', label: '通知派发节拍（秒）', hint: '多久扫一次待发通知' },
  { key: 'notify_batch_limit', label: '每轮派发条数', hint: '一轮最多发多少条通知' },
]

function setPolicyMessage(message, ok) {
  state.policyMessage = message
  state.policyOK = Boolean(ok)
  const node = $('#policy-message')
  if (!node) return
  node.textContent = message
  node.classList.toggle('ok', Boolean(ok))
}

function policySummary(policy) {
  if (!policy) return '—'
  const stateText = policy.enabled ? '轮询开启' : '轮询关闭'
  return `${stateText} · 每 ${policy.scan_seconds}s 扫描 · 默认 ${policy.interval_minutes} 分钟 · `
    + `每轮 ${policy.batch_limit} 票 · 通知 ${policy.notify_max_attempts} 次/每轮 ${policy.notify_batch_limit} 条`
}

function policyFieldHtml(field, policy, ranges) {
  const range = ranges[field.key] || []
  const min = range[0] ?? ''
  const max = range[1] ?? ''
  const value = policy[field.key] ?? ''
  return `<label class="policy-field">
    <span class="field-label">${esc(field.label)}</span>
    <input class="input" type="number" inputmode="decimal" data-policy-key="${esc(field.key)}"
      value="${esc(value)}" min="${esc(min)}" max="${esc(max)}" step="${esc(field.step || '1')}"
      aria-label="${esc(field.label)}">
    <span class="policy-hint">${esc(field.hint)} · ${esc(min)}–${esc(max)}</span>
  </label>`
}

function renderPolicy() {
  const host = $('#policy-card')
  if (!host) return
  const view = state.trackingPolicy
  if (!view || !view.policy) {
    host.innerHTML = `<div class="card-head">
      <div class="card-titles">
        <h2>轮询设置</h2>
        <p>${state.connected ? '正在读取后端设置…' : '未连接后端：连接成功后显示可配置项'}</p>
      </div>
    </div>`
    return
  }
  const policy = view.policy
  const ranges = view.ranges || {}
  host.innerHTML = `<div class="card-head">
    <div class="card-titles">
      <h2>轮询设置</h2>
      <p>保存后立即生效，不需要重启服务；环境变量只提供首次默认值</p>
    </div>
    <div class="card-actions">
      <span class="muted small">${view.updated_at ? `上次保存 ${esc(view.updated_at)}` : '尚未保存过'}</span>
    </div>
  </div>
  <div class="card-body">
    <label class="check policy-switch">
      <input type="checkbox" id="policy-enabled" ${policy.enabled ? 'checked' : ''}>启用定时轮询（关闭后仍可手动刷新与插件回传）
    </label>
    <div class="policy-grid">
      ${POLICY_FIELDS.map((field) => policyFieldHtml(field, policy, ranges)).join('')}
    </div>
    <div class="form-row">
      <button type="button" class="btn btn-primary btn-lg" data-action="policy-save" id="policy-save">${icon('check')}保存并生效</button>
      <button type="button" class="btn btn-secondary btn-lg" data-action="policy-apply-interval">${icon('refresh')}按此间隔重排全部提单</button>
      <button type="button" class="btn btn-ghost btn-lg" data-action="policy-reset">恢复默认</button>
      <span class="setup-msg" id="policy-message"></span>
    </div>
    <span class="settings-note">当前生效：${esc(policySummary(policy))}</span>
    <span class="settings-note">改了默认轮询间隔后，还在用旧默认值的提单会立即按新间隔重排下一次查询时间（单独设置过间隔的提单不动）。</span>
  </div>`
  setPolicyMessage(state.policyMessage, state.policyOK)
}

/* --------------------------------------------------- 截图能力与兜底规则 */

function renderCaptureCard() {
  const host = $('#capture-card')
  if (!host) return
  const info = state.captureInfo
  if (!info) {
    const hint = state.captureError || (state.connected ? '正在读取后端设置…' : '未连接后端：连接成功后显示')
    host.innerHTML = `<div class="card-head">
      <div class="card-titles">
        <h2>兜底与截图规则</h2>
        <p>${esc(hint)}</p>
      </div>
    </div>`
    return
  }
  const steps = (info.steps || []).map((step) => `<div class="status-line">
      <span class="status-label">第 ${Number(step.order) || 0} 步</span>
      <span class="status-value">${esc(step.label)} ${step.enabled ? tag('启用', 'green') : tag('关闭', 'muted')}
        <span class="policy-hint">${esc(step.detail)}</span></span>
    </div>`).join('')
  const checks = (info.checks || [])
    .map((text) => `<span class="settings-note">· ${esc(text)}</span>`).join('')
  const notes = (info.notes || [])
    .map((text) => `<span class="settings-note">— ${esc(text)}</span>`).join('')
  const heightText = Number(info.max_height) > 0 ? `只保留顶部 ${Number(info.max_height)}px` : '保留完整长图'
  host.innerHTML = `<div class="card-head">
    <div class="card-titles">
      <h2>兜底与截图规则</h2>
      <p>航司页面截图失败时依次尝试的兜底站点，以及什么算「截到了结果」</p>
    </div>
    <div class="card-actions">
      <span class="muted small">${info.enabled ? '截图已启用' : '截图未启用'} · ${heightText}${info.evidence_fallback ? ' · 允许生成数据快照' : ''}</span>
    </div>
  </div>
  <div class="card-body">
    <span class="section-label">兜底顺序</span>
    <div class="status-lines">${steps}</div>
    <span class="section-label">判定规则</span>
    ${checks}
    <span class="section-label">说明</span>
    ${notes}
  </div>`
}

async function loadCapture() {
  if (!state.connected) {
    renderCaptureCard()
    return
  }
  try {
    state.captureInfo = await api.captureSettings()
    state.captureError = ''
  } catch (error) {
    state.captureInfo = null
    state.captureError = `读取截图规则失败：${error.message}`
  }
  renderCaptureCard()
}

function readPolicyForm() {
  const numberAt = (key) => {
    const node = $(`[data-policy-key="${key}"]`)
    return node ? Number(node.value) : NaN
  }
  const policy = { enabled: Boolean($('#policy-enabled')?.checked) }
  for (const field of POLICY_FIELDS) policy[field.key] = numberAt(field.key)
  return policy
}

async function loadPolicy() {
  if (!state.connected) {
    renderPolicy()
    return
  }
  try {
    state.trackingPolicy = await api.trackingSettings()
    if (!state.policyMessage) {
      state.policyMessage = ''
      state.policyOK = false
    }
  } catch (error) {
    state.trackingPolicy = null
    state.policyMessage = `读取轮询设置失败：${error.message}`
    state.policyOK = false
  }
  renderPolicy()
}

async function savePolicy(button) {
  if (state.policyBusy) return
  const policy = readPolicyForm()
  const missing = POLICY_FIELDS.filter((field) => !Number.isFinite(policy[field.key]))
  if (missing.length) {
    setPolicyMessage(`请把参数填写完整：${missing.map((field) => field.label).join('、')}`, false)
    return
  }
  state.policyBusy = true
  const oldLabel = button ? button.innerHTML : ''
  if (button) {
    button.disabled = true
    button.innerHTML = '<span class="spinner" role="status" aria-label="保存中"></span>保存中…'
  }
  try {
    state.trackingPolicy = await api.saveTrackingSettings(policy)
    state.policyMessage = '已保存，轮询按下述参数立即生效'
    state.policyOK = true
    renderPolicy()
    toast({
      type: 'success',
      title: '轮询设置已生效',
      desc: `${state.trackingPolicy.policy.scan_seconds} 秒扫描 · 默认 ${state.trackingPolicy.policy.interval_minutes} 分钟`,
      duration: 2600,
    })
    await refresh()
  } catch (error) {
    setPolicyMessage(`保存失败：${error.message}`, false)
    toast({ type: 'error', title: '保存轮询设置失败', desc: error.message, duration: 4000 })
  } finally {
    state.policyBusy = false
    if (button) {
      button.disabled = false
      button.innerHTML = oldLabel
    }
  }
}

// applyIntervalToAll 按当前默认间隔重排全部提单（把历史上按旧间隔排的票收口）。
async function applyIntervalToAll() {
  if (state.policyBusy) return
  const policy = state.trackingPolicy?.policy || {}
  const confirmed = await confirmDialog({
    title: '按当前间隔重排全部提单',
    message: `所有启用中的提单都会改成每 ${Number(policy.interval_minutes) || 0} 分钟查询一次，`
      + '并按各自「最后一次查询时间」重新计算下一次查询时间。',
    confirm: '重排',
  })
  if (!confirmed) return
  state.policyBusy = true
  try {
    const payload = await api.applyTrackingInterval()
    if (payload.view) state.trackingPolicy = payload.view
    state.policyMessage = `已重排 ${Number(payload.changed) || 0} 票`
    state.policyOK = true
    renderPolicy()
    toast({
      type: 'success',
      title: '已重排下一次查询时间',
      desc: `${Number(payload.changed) || 0} 票按每 ${Number(policy.interval_minutes) || 0} 分钟排期`,
      duration: 2600,
    })
  } catch (error) {
    setPolicyMessage(`重排失败：${error.message}`, false)
    toast({ type: 'error', title: '重排失败', desc: error.message, duration: 4000 })
  } finally {
    state.policyBusy = false
  }
}

async function resetPolicy() {
  if (state.policyBusy) return
  const confirmed = await confirmDialog({
    title: '恢复默认轮询设置',
    message: '将把轮询/通知参数恢复为后端环境变量里的默认值，并立即生效。',
    confirm: '恢复默认',
  })
  if (!confirmed) return
  state.policyBusy = true
  try {
    state.trackingPolicy = await api.resetTrackingSettings()
    state.policyMessage = '已恢复为环境变量默认值'
    state.policyOK = true
    renderPolicy()
    toast({ type: 'success', title: '已恢复默认轮询设置', duration: 2400 })
    await refresh()
  } catch (error) {
    setPolicyMessage(`恢复默认失败：${error.message}`, false)
    toast({ type: 'error', title: '恢复默认失败', desc: error.message, duration: 4000 })
  } finally {
    state.policyBusy = false
  }
}

async function checkConnection(token) {
  const previous = state.token
  state.token = token
  try {
    const health = await api.health()
    const summary = await api.summary()
    return { health, summary }
  } finally {
    state.token = previous
  }
}

let connecting = false

async function applyConnection(token, button, busyLabel) {
  if (connecting) return
  connecting = true
  const oldLabel = button ? button.innerHTML : ''
  if (button) {
    button.disabled = true
    button.innerHTML = `<span class="spinner" role="status" aria-label="${esc(busyLabel)}"></span>${esc(busyLabel)}`
  }
  setMessage('正在测试连接…', false)
  try {
    const { health, summary } = await checkConnection(token)
    setToken(token)
    state.health = health
    state.summary = summary
    state.connected = true
    setBanner('', false)
    setMessage(`连接成功：${Number(health.airlines) || 0} 条航司规则，后端时间 ${health.time || '—'}`, true)
    toast({
      type: 'success',
      title: '连接成功',
      desc: `${window.location.origin} · ${Number(health.airlines) || 0} 条航司规则`,
      duration: 2500,
    })
    app.afterConnect()
    renderStatus()
  } catch (error) {
    // 测试失败时保留当前的连接状态和旧令牌，避免把正在工作的会话“测”断。
    setMessage(`连接失败：${error.message}`, false)
    setBanner(`连接后端失败：${error.message}`, true)
    app.renderShell()
    renderStatus()
  } finally {
    if (button) {
      button.disabled = false
      button.innerHTML = oldLabel
    }
    connecting = false
  }
}

export function mount(host) {
  host.innerHTML = `<div class="page page-scroll">
    <div class="banner-slot">${bannerHtml()}</div>

    <div class="settings-grid">
      <section class="card">
        <div class="card-head">
          <div class="card-titles">
            <h2>连接设置</h2>
            <p>页面由后端直接托管，地址固定；只需填写工作台令牌</p>
          </div>
        </div>
        <div class="card-body">
          <span class="field-label">后端地址</span>
          <div class="conn-address" title="${esc(window.location.origin)}">${esc(window.location.origin)}</div>
          <span class="settings-note">工作台页面和接口同源，不需要填写服务器地址。</span>
          <span class="field-label">工作台令牌（WORKBENCH_TOKEN）</span>
          <input class="input" id="settings-token" type="password" autocomplete="current-password"
            value="${esc(state.tokenDraft)}" placeholder="未设置时留空" aria-label="工作台令牌">
          <div class="form-row">
            <button type="button" class="btn btn-primary btn-lg" data-action="settings-save" id="settings-save">${icon('link')}保存并连接</button>
            <button type="button" class="btn btn-secondary btn-lg" data-action="settings-test" id="settings-test">${icon('wifi')}测试连接</button>
            <a class="btn btn-ghost btn-lg" href="/classic/" target="_blank" rel="noopener noreferrer"
              title="旧的 React 查询页，需要 web/dist 已构建">${icon('external')}打开经典查询页</a>
          </div>
          <span class="setup-msg" id="settings-message">${esc(state.settingsMessage)}</span>
        </div>
      </section>

      <section class="card">
        <div class="card-head">
          <div class="card-titles">
            <h2>后端状态</h2>
            <p>连接、轮询、截图与通知能力</p>
          </div>
        </div>
        <div class="card-body"><div class="status-lines" id="status-lines">${statusHtml()}</div></div>
      </section>
    </div>

    <section class="card" id="policy-card"></section>

    <section class="card" id="capture-card"></section>
  </div>`

  setMessage(state.settingsMessage, state.settingsOK)
  renderPolicy()
  renderCaptureCard()
  void loadPolicy()
  void loadCapture()
  const input = $('#settings-token')
  if (input) {
    input.addEventListener('input', () => { state.tokenDraft = input.value })
    input.addEventListener('keydown', (event) => {
      if (event.key === 'Enter') {
        event.preventDefault()
        saveSettings($('#settings-save'))
      }
    })
  }
  renderStatus()
}

function saveSettings(button) {
  return applyConnection(tokenInput(), button, '连接中…')
}

export function unmount() {}

export function refreshStatusOnly() {
  renderStatus()
}

export async function refresh() {
  if (!state.connected) return
  try {
    const [health, summary] = await Promise.all([api.health(), api.summary()])
    state.health = health
    state.summary = summary
    setBanner('', false)
    app.renderShell()
    renderStatus()
    setMessage('状态已刷新', true)
  } catch (error) {
    setMessage(`刷新失败：${error.message}`, false)
  }
  await loadPolicy()
  await loadCapture()
}

export function onKey() {
  return false
}

action('settings-save', (element) => saveSettings(element))
action('settings-test', (element) => applyConnection(tokenInput(), element, '测试中…'))
action('policy-save', (element) => savePolicy(element))
action('policy-apply-interval', () => applyIntervalToAll())
action('policy-reset', () => resetPolicy())