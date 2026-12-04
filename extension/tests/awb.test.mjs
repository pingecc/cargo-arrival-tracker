import test from 'node:test';
import assert from 'node:assert/strict';

import '../src/shared/awb.js';

const { canonicalize, parseAWB, isValidAWB, normalizeAWBList, extractAWBs, airlineCodeOf } =
  globalThis.__AT_SHARED.awb;

// 与 Go 版 internal/awb/awb_test.go 对齐
test('canonicalize 常见写法', () => {
  const cases = [
    ['888-12345678', '888-12345678'],
    ['88812345678', '888-12345678'],
    [' 888 12345678 ', '888-12345678'],
    ['AWB: 888-12345678', '888-12345678'],
    ['运单号 888/12345678', '888-12345678'],
    ['888-12345678\r\n', '888-12345678'],
    ['８８８－１２３４５６７８', '888-12345678'],
    ['abc123', 'ABC123'],
    ['', ''],
    ['999-1234567', '9991234567'],
  ];
  for (const [raw, expected] of cases) {
    assert.equal(canonicalize(raw), expected, `canonicalize(${JSON.stringify(raw)})`);
  }
});

test('12 位连续数字不会被截成 11 位运单号', () => {
  assert.equal(canonicalize('123456789012'), '123456789012');
});

test('parseAWB 拆分前后缀', () => {
  const parsed = parseAWB('88812345678');
  assert.equal(parsed.canonical, '888-12345678');
  assert.equal(parsed.prefix, '888');
  assert.equal(parsed.serial, '12345678');
  assert.equal(isValidAWB(parsed.canonical), true);
});

test('非法运单号不报错但不拆分', () => {
  const parsed = parseAWB('hello');
  assert.equal(parsed.canonical, 'HELLO');
  assert.equal(parsed.prefix, '');
  assert.equal(parsed.serial, '');
  assert.equal(isValidAWB('888-1234567'), false);
  assert.equal(isValidAWB(''), false);
});

test('批量清洗保序去重并给出非法项', () => {
  const result = normalizeAWBList(['888-12345678', '88812345678', 'abc', '777-87654321']);
  assert.deepEqual(result.awbs, ['888-12345678', '777-87654321']);
  assert.equal(result.invalid.length, 1);
  assert.equal(result.invalid[0].raw, 'abc');
});

test('从自由文本里提取运单号', () => {
  const result = extractAWBs('888-12345678\n777 87654321，999-12345678;');
  assert.deepEqual(result.awbs, ['888-12345678', '777-87654321', '999-12345678']);
});

test('航司代码', () => {
  assert.equal(airlineCodeOf('160-19553936'), '160');
  assert.equal(airlineCodeOf('bad'), '');
});