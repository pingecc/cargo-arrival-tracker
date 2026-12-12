import test from 'node:test';
import assert from 'node:assert/strict';

import { state, pluginNumber, pluginSetting } from '../src/panel/core.js';

test('后端配置读取带默认值', () => {
  state.pluginSettings = { settings: {}, skipPrefixes: [] };
  assert.equal(pluginNumber('panelRefreshSeconds', 15), 15);
  assert.equal(pluginSetting('missing', 'x'), 'x');

  state.pluginSettings = {
    settings: { panelRefreshSeconds: '30' },
    skipPrefixes: [],
  };
  assert.equal(pluginNumber('panelRefreshSeconds', 15), 30);
});
