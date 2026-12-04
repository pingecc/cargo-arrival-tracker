import test from 'node:test';
import assert from 'node:assert/strict';

import {
  normalizeBaseUrl, originPatternOf, request, BackendError, DEFAULT_CONFIG,
} from '../src/shared/backend-client.js';

const config = { baseUrl: 'http://127.0.0.1:8771', token: 'secret' };

test('后端地址规范化', () => {
  assert.equal(normalizeBaseUrl('127.0.0.1:8771'), 'http://127.0.0.1:8771');
  assert.equal(normalizeBaseUrl('http://192.168.10.220:8771/'), 'http://192.168.10.220:8771');
  assert.equal(normalizeBaseUrl('https://example.com/base/'), 'https://example.com');
  assert.equal(normalizeBaseUrl(''), '');
  assert.equal(normalizeBaseUrl('ftp://example.com'), '');
  assert.equal(normalizeBaseUrl('不是地址'), '');
});

test('权限匹配串', () => {
  assert.equal(originPatternOf('127.0.0.1:8771'), 'http://127.0.0.1:8771/*');
  assert.equal(originPatternOf('https://cargo.example.com/app'), 'https://cargo.example.com/*');
  assert.equal(originPatternOf(''), '');
});

test('正常请求带令牌并解析 JSON', async () => {
  const seen = [];
  globalThis.fetch = async (url, options) => {
    seen.push({ url, options });
    return new Response(JSON.stringify({ ok: true }), { status: 200, headers: { 'Content-Type': 'application/json' } });
  };
  const result = await request(config, '/api/health');
  assert.deepEqual(result, { ok: true });
  assert.equal(seen[0].url, 'http://127.0.0.1:8771/api/health');
  assert.equal(seen[0].options.headers.Authorization, 'Bearer secret');
});

test('查询串拼装时跳过空值', async () => {
  let captured = '';
  globalThis.fetch = async (url) => {
    captured = url;
    return new Response('{"items":[]}', { status: 200 });
  };
  await request(config, '/api/workbench/shipments', { query: { q: '888', page: 2, filter: '' } });
  assert.match(captured, /q=888/);
  assert.match(captured, /page=2/);
  assert.doesNotMatch(captured, /filter=/);
});

test('401 映射成「需要令牌」', async () => {
  globalThis.fetch = async () => new Response(JSON.stringify({ detail: '未授权' }), { status: 401 });
  await assert.rejects(
    () => request(config, '/api/workbench/summary'),
    (error) => error instanceof BackendError && error.unauthorized && /令牌/.test(error.message),
  );
});

test('连不上后端标记为 offline', async () => {
  globalThis.fetch = async () => { throw new TypeError('Failed to fetch'); };
  await assert.rejects(
    () => request(config, '/api/health'),
    (error) => error instanceof BackendError && error.offline && /连不上后端/.test(error.message),
  );
});

test('后端返回非 JSON 时给出可读错误', async () => {
  globalThis.fetch = async () => new Response('<html>登录页</html>', { status: 200 });
  await assert.rejects(
    () => request(config, '/api/workbench/summary'),
    (error) => error instanceof BackendError && /非 JSON/.test(error.message),
  );
});

test('默认配置只保留连接信息（其余配置都在后端）', () => {
  assert.equal(DEFAULT_CONFIG.baseUrl, 'http://127.0.0.1:8771');
  assert.deepEqual(Object.keys(DEFAULT_CONFIG).sort(), ['baseUrl', 'token']);
  assert.equal(DEFAULT_CONFIG.localAirlines, undefined);
});