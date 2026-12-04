// 导入与新增：Excel/CSV 交给后端解析（和 Web 工作台同一套规则），手动粘贴在本地预览后提交。

import { state, call, runBackend, backend, icon, esc, toast, openModal, closeModal, emit } from './core.js';
import { mapAddResult } from './model.js';
import '../shared/awb.js';

const { extractAWBs } = globalThis.__AT_SHARED.awb;

/**
 * 后端跳过（TRACKING_SKIP_PREFIXES）的航司，新增后由插件自动接手查询，
 * 否则这些票会一直停在「等待查询」。
 */
async function autoQueryLocal(awbs) {
  const prefixes = state.pluginSettings?.skipPrefixes ?? [];
  if (!prefixes.length) return;
  const targets = (awbs ?? []).filter((awb) => prefixes.includes(String(awb).slice(0, 3)));
  if (!targets.length) return;
  toast(`${targets.length} 条由插件查询，正在自动发起…`, 'info', 3000);
  for (const awb of targets) {
    try {
      await call('local/query', { awb }, { timeout: 600000 });
    } catch {
      /* 单条失败不影响后续 */
    }
  }
  emit('data-changed');
}

// ---------------------------------------------------------------------------
// 手动新增
// ---------------------------------------------------------------------------

export function openAddDialog() {
  openModal({
    title: '新增提单',
    subtitle: '支持一次粘贴多条：换行、逗号、分号都可以；88812345678 会自动补横线',
    body: `
      <div class="form-row">
        <label for="addTextarea">提单号</label>
        <textarea class="textarea" id="addTextarea" placeholder="888-12345678&#10;777 87654321&#10;16019553936"></textarea>
        <span class="form-hint">运单号 = 3 位航司代码 + 8 位序号。识别出的条数会实时显示。</span>
      </div>
      <div class="form-row">
        <label for="addNote">备注（可选，整批共用）</label>
        <input class="input" id="addNote" placeholder="例：客户 ABC / 加急">
      </div>
      <div class="preview-stats" id="addStats"></div>
    `,
    footer: `
      <button class="btn" type="button" data-modal-cancel>取消</button>
      <button class="btn btn-primary" type="button" data-modal-confirm>添加</button>
    `,
    onMount: (body, root) => {
      const textarea = root.querySelector('#addTextarea');
      const stats = root.querySelector('#addStats');
      const confirm = root.querySelector('[data-modal-confirm]');

      const update = () => {
        const { awbs, invalid } = extractAWBs(textarea.value);
        stats.innerHTML = textarea.value.trim()
          ? `<span class="stat-pill is-ok">识别 ${awbs.length} 条</span>` +
            (invalid.length ? `<span class="stat-pill is-warn">忽略 ${invalid.length} 条</span>` : '')
          : '<span class="stat-pill">还没有输入</span>';
        confirm.disabled = awbs.length === 0;
      };

      textarea.addEventListener('input', update);
      textarea.addEventListener('keydown', (event) => {
        if ((event.ctrlKey || event.metaKey) && event.key === 'Enter') {
          event.preventDefault();
          void submit();
        }
      });
      root.querySelector('[data-modal-cancel]').addEventListener('click', () => closeModal());

      const submit = async () => {
        const { awbs } = extractAWBs(textarea.value);
        if (!awbs.length) return;
        confirm.disabled = true;
        confirm.textContent = '添加中…';
        try {
          const raw = await runBackend((config) => backend.add(config, {
            awbs,
            note: root.querySelector('#addNote').value.trim(),
            source: 'extension',
          }));
          const result = mapAddResult(raw);
          closeModal();
          emit('data-changed');
          const parts = [`新增 ${result.added.length} 条`];
          if (result.existing.length) parts.push(`已存在 ${result.existing.length} 条`);
          if (result.invalid.length) parts.push(`无效 ${result.invalid.length} 条`);
          toast(parts.join('，'), 'ok');
          void autoQueryLocal(result.added);
        } catch (error) {
          confirm.disabled = false;
          confirm.textContent = '添加';
          toast(error.message, 'danger');
        }
      };

      confirm.addEventListener('click', () => void submit());
      update();
      textarea.focus();
    },
  });
}

// ---------------------------------------------------------------------------
// Excel / CSV 导入（后端解析）
// ---------------------------------------------------------------------------

function previewListHtml(awbs) {
  const shown = awbs.slice(0, 60);
  const rows = shown.map((awb) => `
    <div class="preview-item"><span class="awb-code">${esc(awb)}</span></div>`).join('');
  const more = awbs.length > shown.length
    ? `<div class="preview-item faint">还有 ${awbs.length - shown.length} 条…</div>` : '';
  return `<div class="preview-list">${rows}${more}</div>`;
}

export function openImportDialog() {
  openModal({
    title: '导入 Excel / CSV',
    subtitle: '文件上传到后端解析（自动识别「提单号 / 运单号 / AWB」列）；支持 .xlsx / .xlsm / .csv / .txt',
    wide: true,
    body: `
      <div class="dropzone" id="dropzone">
        ${icon('upload')}
        <strong>把文件拖到这里，或点击选择</strong>
        <span class="small">由后端解析，规则与 Web 工作台完全一致</span>
        <input type="file" id="fileInput" accept=".xlsx,.xlsm,.csv,.txt" hidden>
      </div>
      <div id="importResult"></div>
    `,
    footer: `
      <button class="btn" type="button" data-modal-cancel>取消</button>
      <button class="btn btn-primary" type="button" data-modal-confirm disabled>开始导入</button>
    `,
    onMount: (body, root) => {
      const dropzone = root.querySelector('#dropzone');
      const fileInput = root.querySelector('#fileInput');
      const resultHost = root.querySelector('#importResult');
      const confirm = root.querySelector('[data-modal-confirm]');
      let parsed = null;

      root.querySelector('[data-modal-cancel]').addEventListener('click', () => closeModal());

      const handleFile = async (file) => {
        if (!file) return;
        resultHost.innerHTML = '<div class="boot"><span class="spinner"></span><p>正在让后端解析文件…</p></div>';
        confirm.disabled = true;
        try {
          const raw = await runBackend((config) => backend.importFile(config, file));
          parsed = {
            awbs: Array.isArray(raw?.awbs) ? raw.awbs : [],
            count: Number(raw?.count ?? 0),
            totalRows: Number(raw?.total_rows ?? 0),
            column: raw?.column ?? '未识别',
            skipped: Array.isArray(raw?.skipped) ? raw.skipped : [],
          };
          resultHost.innerHTML = `
            <div class="preview-stats">
              <span class="stat-pill is-ok">可导入 ${parsed.awbs.length} 条</span>
              ${parsed.skipped.length ? `<span class="stat-pill is-warn">忽略 ${parsed.skipped.length} 条</span>` : ''}
            </div>
            <p class="form-hint" style="margin:0 0 8px">
              文件：${esc(file.name)} · 共 ${parsed.totalRows} 行 · 识别列：${esc(parsed.column)}
              · 已在跟踪的会由后端自动跳过
            </p>
            ${previewListHtml(parsed.awbs)}
          `;
          confirm.disabled = parsed.awbs.length === 0;
        } catch (error) {
          parsed = null;
          resultHost.innerHTML = `<div class="detail-error">${esc(error.message)}</div>`;
          confirm.disabled = true;
        }
      };

      dropzone.addEventListener('click', () => fileInput.click());
      fileInput.addEventListener('change', () => void handleFile(fileInput.files?.[0]));
      for (const type of ['dragenter', 'dragover']) {
        dropzone.addEventListener(type, (event) => {
          event.preventDefault();
          dropzone.classList.add('is-over');
        });
      }
      for (const type of ['dragleave', 'drop']) {
        dropzone.addEventListener(type, (event) => {
          event.preventDefault();
          dropzone.classList.remove('is-over');
        });
      }
      dropzone.addEventListener('drop', (event) => {
        void handleFile(event.dataTransfer?.files?.[0]);
      });

      confirm.addEventListener('click', async () => {
        if (!parsed?.awbs.length) return;
        confirm.disabled = true;
        confirm.textContent = '导入中…';
        try {
          const raw = await runBackend((config) => backend.add(config, {
            awbs: parsed.awbs,
            source: 'excel',
          }));
          const result = mapAddResult(raw);
          closeModal();
          emit('data-changed');
          const parts = [`导入 ${result.added.length} 条`];
          if (result.existing.length) parts.push(`跳过已存在 ${result.existing.length} 条`);
          toast(parts.join('，'), 'ok');
          void autoQueryLocal(result.added);
        } catch (error) {
          confirm.disabled = false;
          confirm.textContent = '开始导入';
          toast(error.message, 'danger');
        }
      });
    },
  });
}