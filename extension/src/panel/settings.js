// 设置页：后端连接 + 插件运行参数（存后端）。
//
// 插件不再配置「哪些航司由插件查」：查询由列表/详情里的「插件查询」按钮按条触发。

import {
  state, call, runBackend, backend, updateConfig, requestBackendPermission,
  icon, esc, toast, registerActions, emit, normalizeBaseUrl,
  savePluginSettings, pluginNumber, pluginBool, loadPluginSettings,
} from './core.js';

let host = null;
let health = null;

export function meta() {
  return {
    title: '设置',
    subtitle: '后端连接与插件运行参数；查询在列表里按条触发',
  };
}

export function actions() {
  return `<button class="btn btn-sm" type="button" data-action="close-worker">${icon('x')}<span>关闭查询窗口</span></button>`;
}

function backendPanel() {
  const config = state.config ?? {};
  return `
    <div class="panel">
      <h3>后端连接</h3>
      <p>跟踪数据与插件配置都在后端；这里只保存连接信息（换电脑需要重新填）。</p>
      <div class="form-row">
        <label for="setUrl">后端地址</label>
        <input class="input" id="setUrl" value="${esc(config.baseUrl || '')}" placeholder="http://127.0.0.1:8771">
      </div>
      <div class="form-row">
        <label for="setToken">工作台令牌（后端没设置就留空）</label>
        <input class="input" id="setToken" type="password" value="${esc(config.token || '')}" placeholder="WORKBENCH_TOKEN">
      </div>
      <div class="btn-row" style="display:flex;gap:8px;flex-wrap:wrap">
        <button class="btn btn-primary btn-sm" type="button" data-action="save-backend">保存并测试</button>
        <button class="btn btn-sm" type="button" data-action="test-backend">测试连接</button>
        <a class="btn btn-sm" href="${esc(config.baseUrl || '#')}" target="_blank" rel="noreferrer">
          ${icon('external')}打开 Web 工作台
        </a>
      </div>
      <div class="form-hint" style="margin-top:8px">
        ${health
          ? `后端正常 · 规则 ${health.health?.airlines ?? '?'} 条 · ${esc(health.health?.time ?? '')}`
          : '还没测试连接'}
      </div>
    </div>`;
}

function pluginPanel() {
  const screenshot = pluginBool('localScreenshot', true);
  const refresh = pluginNumber('panelRefreshSeconds', 15);
  return `
    <div class="panel">
      <h3>插件运行参数</h3>
      <p>保存在后端，换电脑/同事之间共用一份。</p>
      <div class="setting-row">
        <div class="setting-text"><strong>查询时截图</strong><span>「插件查询」时把航司页面截图一起回传后端</span></div>
        <label class="switch">
          <input type="checkbox" ${screenshot ? 'checked' : ''}
                 data-change-action="plugin-setting" data-key="localScreenshot">
          <span class="track"></span>
        </label>
      </div>
      <div class="setting-row">
        <div class="setting-text"><strong>面板自动刷新</strong><span>打开面板时的轮询间隔</span></div>
        <select class="select" data-change-action="plugin-setting" data-key="panelRefreshSeconds">
          ${[5, 10, 15, 30, 60].map((value) => `<option value="${value}" ${refresh === value ? 'selected' : ''}>${value} 秒</option>`).join('')}
        </select>
      </div>
      <div class="setting-row">
        <div class="setting-text"><strong>查询窗口</strong><span>关闭插件打开的航司标签页</span></div>
        <button class="btn btn-sm" type="button" data-action="close-worker">关闭</button>
      </div>
      <div class="form-hint" style="margin-top:10px">
        查询入口：工作台列表每行的
        <span class="mono">插件查询</span> 按钮（或详情抽屉里的同名按钮）。
        后端能查的优先用后端查询；后端查不到、需要验证码/滑块时用插件查询。
      </div>
    </div>`;
}

function aboutPanel() {
  const config = state.config ?? {};
  const engine = state.engine ?? {};
  return `
    <div class="panel">
      <h3>关于</h3>
      <p>插件只做「后端查不到时，用你的浏览器补查一次」；跟踪表、通知、截图、导出都在后端。</p>
      <div class="setting-row">
        <div class="setting-text"><strong>插件版本</strong><span>${esc(chrome.runtime.getManifest().version_name || chrome.runtime.getManifest().version)}</span></div>
      </div>
      <div class="setting-row">
        <div class="setting-text"><strong>进行中的插件查询</strong><span>${engine.running?.length ?? 0} 条</span></div>
      </div>
      <div class="setting-row">
        <div class="setting-text"><strong>面板地址</strong><span class="mono small">${esc(chrome.runtime.getURL('panel.html'))}</span></div>
      </div>
      <div class="form-hint" style="margin-top:10px">
        快捷键：<span class="mono">Ctrl/⌘ K</span> 聚焦搜索 · <span class="mono">Alt 1-4</span> 切换页面 · <span class="mono">Esc</span> 关闭弹层
      </div>
      <div class="form-hint" style="margin-top:6px">
        当前后端：${esc(config.baseUrl || '未配置')}
      </div>
    </div>`;
}

function render() {
  host.innerHTML = `<div class="settings-grid">
    ${backendPanel()}
    ${pluginPanel()}
    ${aboutPanel()}
  </div>`;
}

export async function mount(target) {
  host = target;
  if (!state.pluginSettings?.settings) {
    await loadPluginSettings().catch(() => null);
  }
  render();
}

export async function refresh() {
  if (!host) return;
  const active = document.activeElement;
  if (active && host.contains(active) && /^(INPUT|SELECT|TEXTAREA)$/.test(active.tagName)) return;
  const scroll = host.scrollTop;
  render();
  host.scrollTop = scroll;
}

async function saveBackend() {
  const url = normalizeBaseUrl(host.querySelector('#setUrl').value);
  const token = host.querySelector('#setToken').value.trim();
  if (!url) {
    toast('后端地址不合法，示例：http://127.0.0.1:8771', 'danger');
    return;
  }
  const permission = await requestBackendPermission(url);
  if (!permission.granted) {
    toast(permission.error
      ? `没有获得 ${permission.pattern} 的访问权限：${permission.error}`
      : `没有获得 ${permission.pattern} 的访问权限`, 'danger', 6000);
    return;
  }
  state.config = await updateConfig({ baseUrl: url, token });
  await testBackend();
  emit('backend-changed');
}

async function testBackend() {
  try {
    health = await runBackend((config) => backend.health(config));
    const summary = await runBackend((config) => backend.summary(config)).catch(() => null);
    health.summary = summary;
    await loadPluginSettings().catch(() => null);
    toast('后端连接正常', 'ok');
    render();
    emit('data-changed');
  } catch (error) {
    health = null;
    toast(error.message, 'danger');
    render();
  }
}

registerActions({
  'save-backend': async () => saveBackend(),
  'test-backend': async () => { await testBackend(); },

  'plugin-setting': async (element) => {
    const key = element.dataset.key;
    let value;
    if (element.type === 'checkbox') value = element.checked;
    else value = Number(element.value);
    if (element.type !== 'checkbox' && !Number.isFinite(value)) {
      toast('请输入有效数字', 'warn');
      return;
    }
    try {
      await savePluginSettings({ [key]: value });
      toast('已保存到后端', 'ok');
      emit('data-changed');
      render();
    } catch (error) {
      toast(error.message, 'danger');
      render();
    }
  },

  'close-worker': async () => {
    await call('local/closeTabs');
    toast('查询窗口已关闭', 'ok');
  },
});