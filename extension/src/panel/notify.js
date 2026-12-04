// 通知推送页：webhook 与发送记录都在后端（和 Web 工作台共用一套），插件只做展示与操作。

import {
  state, runBackend, backend, icon, esc, toast, confirmDialog, openModal, closeModal, registerActions,
} from './core.js';
import * as F from './format.js';
import { mapWebhook, mapNotification } from './model.js';

let host = null;

export function meta() {
  return {
    title: '通知推送',
    subtitle: '分批落地 / 全部落地时由后端推送到企微群，附航司页面截图（插件补查的票用插件截图）',
  };
}

export function actions() {
  return `
    <button class="btn btn-sm" type="button" data-action="refresh-notifications">${icon('refresh')}<span>刷新</span></button>
    <button class="btn btn-primary btn-sm" type="button" data-action="add-webhook">${icon('plus')}<span>添加群机器人</span></button>
  `;
}

function webhookHtml(webhook) {
  const events = (webhook.events ?? []).map((event) =>
    `<span class="badge">${esc(F.notifyEventLabel(event))}</span>`).join('');
  return `
    <div class="webhook-card">
      <div class="webhook-top">
        <span class="webhook-name">${esc(webhook.name)}</span>
        <span class="status status-${webhook.enabled ? 'ok' : 'muted'}">${webhook.enabled ? '启用' : '停用'}</span>
        <span class="spacer"></span>
        <button class="btn btn-sm" type="button" data-action="test-webhook" data-id="${esc(webhook.id)}">发送测试</button>
        <button class="btn btn-sm" type="button" data-action="toggle-webhook" data-id="${esc(webhook.id)}">
          ${webhook.enabled ? '停用' : '启用'}
        </button>
        <button class="btn btn-sm btn-danger" type="button" data-action="delete-webhook" data-id="${esc(webhook.id)}">删除</button>
      </div>
      <div class="webhook-url" title="${esc(webhook.url)}">${esc(webhook.url)}</div>
      <div class="webhook-events">${events}
        <span class="faint small">· 最近发送 ${esc(F.relativeTime(webhook.lastSentAt))}</span>
        ${webhook.lastError ? `<span class="small" style="color:var(--danger)">· ${esc(webhook.lastError)}</span>` : ''}
      </div>
    </div>`;
}

function notificationHtml(item) {
  const tone = F.notificationTone(item.status);
  return `
    <div class="notify-item">
      <span class="status status-${tone}">${esc(F.notificationStatusLabel(item.status))}</span>
      <div class="notify-main">
        <div class="notify-title">
          <span class="mono">${esc(item.awb)}</span>
          <span class="badge">${esc(F.notifyEventLabel(item.event))}</span>
          <span class="faint small">${esc(item.webhookName || '未知群')}</span>
          ${item.attempts ? `<span class="faint small">第 ${item.attempts} 次</span>` : ''}
        </div>
        ${item.error ? `<div class="notify-sub" style="color:var(--danger)">${esc(item.error)}</div>` : ''}
        ${item.screenshotError ? `<div class="notify-sub">${esc(item.screenshotError)}</div>` : ''}
      </div>
      <span class="notify-time">${esc(F.relativeTime(item.sentAt || item.createdAt))}</span>
    </div>`;
}

async function load() {
  const [webhooksRaw, notificationsRaw] = await Promise.all([
    runBackend((config) => backend.webhooks(config)),
    runBackend((config) => backend.notifications(config, { limit: 100 })),
  ]);
  return {
    webhooks: (webhooksRaw?.items ?? []).map(mapWebhook),
    notifications: (notificationsRaw?.items ?? []).map(mapNotification),
  };
}

function render(data) {
  const { webhooks, notifications } = data;
  host.innerHTML = `
    <div class="settings-grid">
      <div class="panel">
        <h3>群机器人</h3>
        <p>在企微群里添加群机器人后把 Webhook 地址填到这里；只接受 qyapi.weixin.qq.com 的地址。</p>
        ${webhooks.length ? webhooks.map(webhookHtml).join('') : `
          <div class="empty" style="padding:26px 10px">
            <span class="empty-icon">${icon('bell')}</span>
            <h3>还没有配置群机器人</h3>
            <p>配好之后，分批落地和全部落地会自动推送，并附上航司页面截图。</p>
            <div class="btn-row"><button class="btn btn-primary btn-sm" type="button" data-action="add-webhook">添加群机器人</button></div>
          </div>`}
      </div>
      <div class="panel">
        <h3>发送记录</h3>
        <p>后端最近 100 条。发送失败会自动重试 3 次，超过后标记失败。</p>
        <div class="notify-list">
          ${notifications.length ? notifications.map(notificationHtml).join('') : '<p class="small muted">还没有发送记录。</p>'}
        </div>
      </div>
    </div>
  `;
}

export async function mount(target) {
  host = target;
  render(await load());
}

export async function refresh() {
  if (!host) return;
  render(await load());
}

function openWebhookDialog() {
  openModal({
    title: '添加群机器人',
    subtitle: '企微群 → 「…」→ 群机器人 → 添加 → 复制 Webhook 地址',
    body: `
      <div class="form-row">
        <label for="hookName">名称</label>
        <input class="input" id="hookName" placeholder="例：海外渠道部 · 落地通知">
      </div>
      <div class="form-row">
        <label for="hookUrl">Webhook 地址</label>
        <input class="input" id="hookUrl" placeholder="https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=…">
      </div>
      <div class="form-row">
        <label>推送时机</label>
        <label class="switch" style="margin-bottom:6px">
          <input type="checkbox" id="eventSplit" checked><span class="track"></span>分批落地
        </label>
        <label class="switch">
          <input type="checkbox" id="eventLanded" checked><span class="track"></span>全部落地
        </label>
      </div>
    `,
    footer: `
      <button class="btn" type="button" data-modal-cancel>取消</button>
      <button class="btn btn-primary" type="button" data-modal-confirm>保存</button>
    `,
    onMount: (_body, root) => {
      root.querySelector('[data-modal-cancel]').addEventListener('click', () => closeModal());
      root.querySelector('[data-modal-confirm]').addEventListener('click', async () => {
        const events = [];
        if (root.querySelector('#eventSplit').checked) events.push('split');
        if (root.querySelector('#eventLanded').checked) events.push('landed');
        try {
          await runBackend((config) => backend.createWebhook(config, {
            name: root.querySelector('#hookName').value.trim() || '企微群机器人',
            url: root.querySelector('#hookUrl').value.trim(),
            events,
          }));
          closeModal();
          toast('已保存，可以点「发送测试」验证', 'ok');
          await refresh();
        } catch (error) {
          toast(error.message, 'danger');
        }
      });
    },
  });
}

registerActions({
  'add-webhook': async () => openWebhookDialog(),

  'refresh-notifications': async () => {
    await refresh();
    toast('已刷新', 'ok');
  },

  'test-webhook': async (element) => {
    const id = element.dataset.id;
    element.disabled = true;
    try {
      await runBackend((config) => backend.testWebhook(config, id));
      toast('测试消息已发送，请查看群消息', 'ok');
    } catch (error) {
      toast(error.message, 'danger');
    } finally {
      element.disabled = false;
    }
    await refresh();
  },

  'toggle-webhook': async (element) => {
    const id = element.dataset.id;
    const raw = await runBackend((config) => backend.webhooks(config));
    const webhook = (raw?.items ?? []).map(mapWebhook).find((item) => item.id === id);
    if (!webhook) return;
    await runBackend((config) => backend.updateWebhook(config, id, { enabled: !webhook.enabled }));
    await refresh();
  },

  'delete-webhook': async (element) => {
    const id = element.dataset.id;
    const raw = await runBackend((config) => backend.webhooks(config));
    const webhook = (raw?.items ?? []).map(mapWebhook).find((item) => item.id === id);
    const confirmed = await confirmDialog({
      title: '删除群机器人',
      message: `确定删除「${webhook?.name ?? '该机器人'}」吗？删除后不会再推送。`,
      confirmText: '删除',
      danger: true,
    });
    if (!confirmed) return;
    await runBackend((config) => backend.deleteWebhook(config, id));
    toast('已删除', 'ok');
    await refresh();
  },
});