// WorkflowDag.highlight unit tests (the project page's wiring of it is covered
// by project-workflows.test.js).
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { JSDOM } = require('jsdom');
const Dag = require('./static/workflow-dag.js');

const WF = {
    name: 'develop', file: 'develop.cloche', location: 'container', entry_step: 'implement',
    steps: [
        { name: 'implement', type: 'agent', results: ['success'] },
        { name: 'test', type: 'script', results: ['pass', 'fail'] },
        { name: 'review', type: 'poll', results: ['approved'] },
        { name: 'fix', type: 'agent', results: ['fixed', 'give-up'] }
    ],
    wires: [
        { from: 'implement', result: 'success', to: 'test' },
        { from: 'test', result: 'pass', to: 'review' },
        { from: 'test', result: 'fail', to: 'fix' },
        { from: 'fix', result: 'fixed', to: 'test' },
        { from: 'fix', result: 'give-up', to: 'abort' },
        { from: 'review', result: 'approved', to: 'done' }
    ]
};

const hotEdges = (doc) => [...doc.querySelectorAll('path.dag-hot')].map((e) => e.dataset.from + '>' + e.dataset.to).sort();
const lit = (doc, cls) => [...doc.querySelectorAll('.' + cls)].map((e) => e.dataset.node).sort();

test('highlight(): outgoing edges of a step are hot, its targets are marked, the rest dim', () => {
    const { window } = new JSDOM('<div id="r"></div>');
    const root = window.document.getElementById('r');
    root.innerHTML = Dag.svg(Dag.layout(WF)).svg;
    Dag.highlight(root, ['test']);
    assert.deepEqual(hotEdges(root), ['test>fix', 'test>review']);
    assert.deepEqual(lit(root, 'dag-sel'), ['test']);
    assert.deepEqual(lit(root, 'dag-dest'), ['fix', 'review']);
    assert.ok(root.classList.contains('dag-focus'));
    // labels follow their edge
    assert.deepEqual([...root.querySelectorAll('text.dag-hot')].map((t) => t.textContent).sort(), ['fail', 'pass']);
    // two steps at once (hover + selected)
    Dag.highlight(root, ['fix', 'implement']);
    assert.deepEqual(hotEdges(root), ['fix>@abort'.replace('@', ''), 'fix>test', 'implement>test'].sort());
    Dag.highlight(root, [null, null]);
    assert.deepEqual(hotEdges(root), []);
    assert.ok(!root.classList.contains('dag-focus'));
    assert.deepEqual(lit(root, 'dag-sel').concat(lit(root, 'dag-dest')), []);
});

test('arrowheads follow the edge colour (context-stroke)', () => {
    assert.match(Dag.svg(Dag.layout(WF)).svg, /<polygon class="dag-arrow" fill="context-stroke"/);
});
