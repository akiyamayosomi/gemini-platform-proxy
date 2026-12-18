const assert = require('node:assert/strict');
const {test} = require('node:test');
const fs = require('node:fs');
const vm = require('node:vm');
const path = require('node:path');
const source = fs.readFileSync(path.join(__dirname, '../internal/infra/admin/assets/page-nodes-api.js'), 'utf8');

test('dedup reports the removed count after refreshing nodes', async () => {
  const events = [];
  const context = vm.createContext({
    API: {nodes: {dedup: async () => {events.push('dedup'); return {removed_count: 7};}}},
    loadNodes: async () => {events.push('refresh');},
    toast: message => events.push(message),
  });
  vm.runInContext(source, context);
  await context.dedupNodes();
  assert.deepEqual(events, ['dedup', 'refresh', '去重完成，移除 7 个']);
});

test('dedup failure is reported without a success message', async () => {
  const events = [];
  const context = vm.createContext({
    API: {nodes: {dedup: async () => {throw new Error('request failed');}}},
    loadNodes: async () => {events.push('refresh');},
    toast: message => events.push(message),
  });
  vm.runInContext(source, context);
  await context.dedupNodes();
  assert.deepEqual(events, ['去重失败: request failed']);
});
