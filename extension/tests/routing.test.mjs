import test from 'node:test';
import assert from 'node:assert/strict';

import { renderAirlineUrl } from '../src/background/local-engine.js';
import { AIRLINES, airlineForAWB } from '../src/background/catalog.js';

test('带查询参数的页面按单号渲染（235 土耳其）', () => {
  const airline = airlineForAWB('235-99368544');
  const url = renderAirlineUrl(airline, '235-99368544');
  assert.equal(url, 'https://www.turkishcargo.com/en/cargo-tracking?awbPrefix=235&awbNumber=99368544');
});

test('hash 里带参数的页面也能渲染（932 维珍）', () => {
  const airline = airlineForAWB('932-12345678');
  const url = renderAirlineUrl(airline, '932-12345678');
  assert.equal(
    url,
    'https://myvs.virginatlanticcargo.com/app/offerandorder/#/shipments/list?type=D&values=93212345678',
  );
});

test('不带模板的页面原样返回', () => {
  const airline = airlineForAWB('160-19553936');
  assert.equal(renderAirlineUrl(airline, '160-19553936'), airline.page);
});

test('目录里所有页面模板都能被渲染干净', () => {
  for (const airline of AIRLINES) {
    const awb = `${airline.code}-12345678`;
    const url = renderAirlineUrl(airline, awb);
    assert.doesNotMatch(url, /\{|code\}|serial/, `${airline.code} 模板未渲染：${url}`);
    assert.ok(url.startsWith('https://') || url.startsWith('http://'), `${airline.code} 页面地址异常`);
  }
});