'use strict';
const test = require('node:test');
const assert = require('node:assert');
const { JSDOM } = require('jsdom');

function boot(html) {
    const dom = new JSDOM('<body>' + html + '</body>');
    return { dom, api: require('./static/project-tasks.js')(dom.window) };
}
const rows = (keys) => '<div id="r">' + keys.map((k) => '<div data-key="' + k + '"><a href="#">' + k + '</a><span>' + k + '</span></div>').join('') + '</div>';

test('formatTick matches the Recent duration format', () => {
    const { api } = boot('');
    assert.strictEqual(api.formatTick(45), '45s');
    assert.strictEqual(api.formatTick(125), '2m 05s');
    assert.strictEqual(api.formatTick(3900), '1h 05m');
});

test('morph keeps keyed nodes, and so focus, when rows are added and removed', () => {
    const { dom, api } = boot(rows(['a', 'b', 'c']));
    const doc = dom.window.document;
    const b = doc.querySelector('[data-key="b"] a');
    b.focus();
    const next = new dom.window.DOMParser().parseFromString(rows(['x', 'b', 'c2']).replace('>b</span>', '>B</span>'), 'text/html');
    api.morph(doc.getElementById('r'), next.getElementById('r'));
    assert.deepStrictEqual([...doc.querySelectorAll('#r > div')].map((d) => d.dataset.key), ['x', 'b', 'c2']);
    assert.strictEqual(doc.querySelector('[data-key="b"] a'), b);
    assert.strictEqual(doc.activeElement, b);
    assert.strictEqual(doc.querySelector('[data-key="b"] span').textContent, 'B');
});

test('morph leaves data-live-skip elements alone', () => {
    const { dom, api } = boot('<div id="r"><p data-live-skip hidden>keep</p></div>');
    const doc = dom.window.document;
    const next = new dom.window.DOMParser().parseFromString('<div id="r"><p data-live-skip>other</p></div>', 'text/html');
    api.morph(doc.getElementById('r'), next.getElementById('r'));
    assert.strictEqual(doc.querySelector('p').textContent, 'keep');
    assert.ok(doc.querySelector('p').hidden);
});
