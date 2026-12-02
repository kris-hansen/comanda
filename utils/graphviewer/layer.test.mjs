import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import test from 'node:test';
import {runInNewContext} from 'node:vm';

const html = readFileSync(new URL('./web/index.html', import.meta.url), 'utf8');
const sources = [
  html.match(/function resetKindFilters\(\).*\n/)[0],
  html.slice(html.indexOf('  const layerPicker='), html.indexOf('  async function focusSubgraph')),
].join('\n');

for (const scoped of ['database', 'guidance']) {
  test(scoped + ' to mixed shows all three layers', async () => {
    const layerKinds = {code: 'component', database: 'table', guidance: 'document'};
    const inputs = Object.values(layerKinds).map(value => ({value, checked: true}));
    const elements = {};
    const visible = [];
    let shown;
    const context = {
      layer: 'all', loadingKey: '', searchVersion: 0, details: {}, status: {},
      document: {
        querySelector: key => elements[key] ??= {},
        querySelectorAll: () => inputs,
      },
      json: async url => ({nodes: [{id: url, kind: layerKinds[url.split('scope=')[1]]}]}),
      graph: (nodes, edges, truncated) => ({nodes, edges, truncated}),
      setShown: graph => { shown = graph; },
      renderScene: () => visible.splice(0, visible.length, ...shown.nodes
        .filter(n => inputs.some(input => input.value === n.kind && input.checked))
        .map(n => n.kind)),
      queueSearch: () => {},
    };
    runInNewContext(sources, context);
    await context.architecture(scoped);
    assert.deepEqual(visible, [layerKinds[scoped]]);
    for (const input of inputs) input.checked = input.value === layerKinds[scoped];
    await context.architecture('all');
    assert.deepEqual(visible, Object.values(layerKinds));
    assert.equal(elements['#layer'].value, 'all');
  });
}
