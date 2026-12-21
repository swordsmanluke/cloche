'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { JSDOM } = require('jsdom');
const m = require('./mail-frame-scale.js');

test('scaleFor shrinks to the column, never enlarges', () => {
    assert.equal(m.scaleFor(300), 300 / 900);
    assert.equal(m.scaleFor(1400), 1);
    assert.equal(m.scaleFor(900), 1);
    assert.equal(m.scaleFor(0), 1);
});

test('layoutFor is at least 900 or the column when larger', () => {
    assert.equal(m.layoutFor(300), 900);
    assert.equal(m.layoutFor(1400), 1400);
});

function page(width) {
    const dom = new JSDOM('<div class="qa-frame-box"><iframe class="qa-frame"></iframe></div><div class="qa-frame-box"></div>');
    const boxes = dom.window.document.querySelectorAll('.qa-frame-box');
    boxes[0].getBoundingClientRect = () => ({ width });
    boxes[1].getBoundingClientRect = () => ({ width });
    return dom;
}

test('apply scales each box with a frame and leaves others alone', () => {
    const dom = page(300);
    m.apply(dom.window.document);
    const [a, b] = dom.window.document.querySelectorAll('.qa-frame-box');
    assert.ok(a.classList.contains('is-scaled'));
    assert.equal(a.style.getPropertyValue('--qa-layout'), '900px');
    assert.equal(Number(a.style.getPropertyValue('--qa-scale')), 1 / 3);
    assert.ok(!b.classList.contains('is-scaled'));
});

test('bind applies on load and again on resize', () => {
    const dom = page(1400);
    m.bind(dom.window);
    const a = dom.window.document.querySelector('.qa-frame-box');
    assert.equal(a.style.getPropertyValue('--qa-scale'), '1');
    a.getBoundingClientRect = () => ({ width: 400 });
    dom.window.dispatchEvent(new dom.window.Event('resize'));
    assert.equal(Number(a.style.getPropertyValue('--qa-scale')), 400 / 900);
    assert.equal(a.style.getPropertyValue('--qa-layout'), '900px');
});

test('bind rescales when a box width changes, without a window resize', () => {
    const dom = page(1400);
    const observed = [];
    let callback;
    dom.window.ResizeObserver = class {
        constructor(cb) { callback = cb; }
        observe(el) { observed.push(el); }
    };
    m.bind(dom.window);
    const boxes = dom.window.document.querySelectorAll('.qa-frame-box');
    assert.equal(observed.length, boxes.length);
    assert.deepEqual(observed, Array.from(boxes));
    boxes[0].getBoundingClientRect = () => ({ width: 400 });
    callback([]);
    assert.equal(Number(boxes[0].style.getPropertyValue('--qa-scale')), 400 / 900);
    assert.equal(boxes[0].style.getPropertyValue('--qa-layout'), '900px');
});
