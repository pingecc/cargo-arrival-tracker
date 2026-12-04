import test from 'node:test';
import assert from 'node:assert/strict';

import { state, pluginNumber, pluginBool, pluginSetting } from '../src/panel/core.js';

test('后端配置读取带默认值', () => {
  state.pluginSettings = { settings: {}, skipPrefixes: [] };
  assert.equal(pluginNumber('panelRefreshSeconds', 15), 15);
  assert.equal(pluginBool('localScreenshot', true), true);
  assert.equal(pluginSetting('missing', 'x'), 'x');

  state.pluginSettings = {
    settings: { panelRefreshSeconds: '30', localScreenshot: 'false' },
    skipPrefixes: [],
  };
  assert.equal(pluginNumber('panelRefreshSeconds', 15), 30);
  assert.equal(pluginBool('localScreenshot', true), false);
});

test('布尔值兼容字符串与真布尔', () => {
  state.pluginSettings = { settings: { localScreenshot: true }, skipPrefixes: [] };
  assert.equal(pluginBool('localScreenshot', false), true);
  state.pluginSettings = { settings: { localScreenshot: 'true' }, skipPrefixes: [] };
  assert.equal(pluginBool('localScreenshot', false), true);
  state.pluginSettings = { settings: { localScreenshot: '1' }, skipPrefixes: [] };
  assert.equal(pluginBool('localScreenshot', false), true);
});