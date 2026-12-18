const assert = require('node:assert/strict');
const { test } = require('node:test');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');

const source = fs.readFileSync(path.join(__dirname, '../internal/infra/admin/assets/page-models.js'), 'utf8');

function harness(rows = []) {
  const elements = new Map();
  const putCalls = [];
  const toasts = [];
  elements.set('#modelPriceRows', { querySelectorAll: () => rows });
  elements.set('#modelPriceFXRefresh', { disabled: false });
  elements.set('#set_usd_to_cny', { value: '7' });
  elements.set('#set_exchange_rate_auto_update', { checked: true });
  elements.set('#modelPriceFXState', { textContent: '' });

  const windowObj = { hasUnsavedModels: false, addEventListener() {} };
  const context = vm.createContext({
    $: key => elements.get(key) || null,
    esc: String,
    window: windowObj,
    toast(msg, type) { toasts.push({ msg, type: type || 'info' }); },
    API: {
      exchange: {
        refresh: async () => ({
          usd_to_cny: 7.1,
          exchange_rate_date: '2026-10-30',
          exchange_rate_source: 'ECB',
          exchange_rate_updated_at: 1,
        }),
      },
      settings: {
        put: async (payload) => { putCalls.push(JSON.parse(JSON.stringify(payload))); return { ok: true }; },
      },
      raw: async () => ({
        usd_to_cny: 7.1,
        exchange_rate_date: '2026-10-30',
        exchange_rate_source: 'ECB',
        exchange_rate_updated_at: 1,
      }),
    },
  });
  vm.runInContext(source, context);
  return {
    run: code => vm.runInContext(code, context),
    elements,
    putCalls,
    toasts,
    windowObj,
  };
}

function row(values) {
  return {
    querySelector: selector => ({ value: values[selector.match(/"(.*?)"/)[1]] ?? '' }),
  };
}

test('price editor preserves blank, explicit free and decimal USD rates with single-column toggle layout', () => {
  const h = harness([row({ model: 'm', input_per_million: '0', output_per_million: '2.5', cached_input_per_million: '' })]);
  const result = JSON.parse(h.run('JSON.stringify(readModelPriceRows())'));
  assert.deepEqual(result, [{ model: 'm', input_per_million: 0, output_per_million: 2.5, cached_input_per_million: null }]);
  const html = h.run('renderModelPriceSettings({model_prices:[],usd_to_cny:7})');
  assert.ok(html.includes('USD / 百万 Token'));
  assert.ok(html.includes('1 USD = CNY'));
  assert.ok(html.includes('自动更新参考汇率'));
  assert.ok(html.includes('class="toggle-stack"'));
  assert.ok(!html.includes('id="btnSaveModelPrices"'), 'duplicate local save button must be consolidated into top-right save bar');
  assert.throws(() => harness([row({ model: 'm', input_per_million: '-1' })]).run('readModelPriceRows()'));
  assert.throws(() => harness([row({ model: 'dup' }), row({ model: 'dup' })]).run('readModelPriceRows()'));
});

test('one-click exchange update saves rate without replacing price editor or unsaved model state', async () => {
  const h = harness([row({ model: 'unsaved-model', output_per_million: '9' })]);
  h.run('markPricesDirty(true)');
  assert.equal(h.windowObj.hasUnsavedModels, true);

  await h.run('refreshModelPriceFX()');
  assert.equal(h.elements.get('#set_usd_to_cny').value, 7.1);
  assert.ok(h.elements.get('#modelPriceFXState').textContent.includes('2026-10-30'));
  assert.equal(h.run('readModelPriceRows()[0].model'), 'unsaved-model');
  assert.equal(h.windowObj.hasUnsavedModels, true);
  assert.equal(h.elements.get('#modelPriceFXRefresh').disabled, false);
});

test('saveModelPrices validates positive FX rate and persists pricing independently via API.settings.put', async () => {
  const h = harness([row({ model: 'gemini-4-argon', input_per_million: '1.25', output_per_million: '10', cached_input_per_million: '0.3' })]);
  h.run('onModelPriceFXInput()');
  h.elements.get('#set_usd_to_cny').value = '7.25';
  const ok = await h.run('saveModelPrices()');
  assert.equal(ok, true);
  assert.equal(h.putCalls.length, 1);
  assert.deepEqual(h.putCalls[0], {
    model_prices: [{ model: 'gemini-4-argon', input_per_million: 1.25, output_per_million: 10, cached_input_per_million: 0.3 }],
    exchange_rate_auto_update: true,
    usd_to_cny: 7.25,
  });
  assert.equal(h.windowObj.hasUnsavedModels, false);

  // Invalid non-positive manual FX rate must be blocked
  h.run('onModelPriceFXInput()');
  h.elements.get('#set_usd_to_cny').value = '-2';
  const bad = await h.run('saveModelPrices()');
  assert.equal(bad, false);
  assert.equal(h.putCalls.length, 1);
  assert.ok(h.toasts.some(t => t.type === 'err' && t.msg.includes('汇率')));
});
