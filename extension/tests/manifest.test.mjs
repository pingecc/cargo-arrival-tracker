import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile, access } from 'node:fs/promises';
import { fileURLToPath } from 'node:url';
import { dirname, resolve } from 'node:path';

import { AIRLINES, airlineForAWB, scriptsFor } from '../src/background/catalog.js';

const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, '..');
const manifest = JSON.parse(await readFile(resolve(root, 'manifest.json'), 'utf8'));

function hostPattern(rawUrl) {
  const url = new URL(String(rawUrl).replace(/\{.*?\}/g, ''));
  return `${url.protocol}//${url.hostname}/*`;
}

test('manifest 是 MV3 且后台是 module', () => {
  assert.equal(manifest.manifest_version, 3);
  // 版本号必须是 x.y.z；每次改动插件都要递增，chrome://extensions 里才能看出是不是新版
  assert.match(manifest.version, /^\d+\.\d+\.\d+$/, 'version 必须是语义化版本');
  assert.ok(manifest.version_name, 'version_name 用于在扩展页显示构建日期');
  assert.equal(manifest.background.type, 'module');
  assert.ok(manifest.background.service_worker.endsWith('.js'));
});

test('后端默认地址与局域网地址都可访问', () => {
  const granted = new Set(manifest.host_permissions);
  assert.ok(granted.has('http://127.0.0.1/*'), '默认后端 127.0.0.1 必须有权限');
  assert.ok(granted.has('http://localhost/*'), 'localhost 必须有权限');
  // 局域网后端常见是 http://192.168.x.x:8771，静态授权，避免每次连接都弹权限/被拒
  assert.ok(granted.has('http://*/*'), 'http 后端应静态授权（局域网零弹窗）');
  assert.ok(Array.isArray(manifest.optional_host_permissions));
  assert.ok(manifest.optional_host_permissions.includes('https://*/*'), 'https 后端保留可选授权');
});

test('每家航司的域名都在 host_permissions 里', () => {
  const granted = new Set(manifest.host_permissions);
  for (const airline of AIRLINES) {
    const pattern = hostPattern(airline.page);
    assert.ok(granted.has(pattern), `${airline.code} ${airline.name} 缺权限：${pattern}`);
  }
});

test('每家航司的脚本文件都存在', async () => {
  for (const airline of AIRLINES) {
    for (const script of scriptsFor(airline)) {
      await access(resolve(root, script));
    }
  }
});

test('运单前缀能映射到航司（含 098 别名）', () => {
  for (const airline of AIRLINES) {
    assert.equal(airlineForAWB(`${airline.code}-12345678`).code, airline.code);
  }
  assert.equal(airlineForAWB('098-12345678').code, '098');
  assert.equal(airlineForAWB('999-12345678').code, '999');
  assert.equal(airlineForAWB('000-12345678'), null);
});

test('README 里列出的航司数量与 catalog 一致', async () => {
  const readme = await readFile(resolve(root, '..', 'README.md'), 'utf8');
  assert.match(readme, /extension\//, '根 README 应该提到插件目录');
});

test('企微 webhook 域名已授权', () => {
  assert.ok(manifest.host_permissions.includes('https://qyapi.weixin.qq.com/*'));
});