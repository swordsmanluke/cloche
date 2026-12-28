// jsdom test for static/mail-qa-progress.js: ticks, pill and bar follow the form.
'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { JSDOM } = require('jsdom');
const fs = require('node:fs');
const path = require('node:path');

const SCRIPT = fs.readFileSync(path.join(__dirname, 'static/mail-qa-progress.js'), 'utf8');

function card(n, withOptions) {
    return `<section class="qa-card" data-qa-card><span class="qa-num" data-n="${n}">${n}</span>` +
        (withOptions ? `<label class="qa-option"><input type="radio" name="sel-${n}" value="a"></label><label class="qa-option"><input type="radio" name="sel-${n}" value="b"></label>` : '') +
        `<textarea name="other-${n}"></textarea></section>`;
}
const PAGE = `<body><span id="qa-pill" class="pill p-warn">0 of 3 answered</span><form id="qa-form">${card(1, true)}${card(2, true)}${card(3, false)}` +
    `<span id="qa-count">0 of 3 answered</span><span id="qa-open">questions 1, 2 and 3 are open</span><progress id="qa-progress" max="3" value="0"></progress></form></body>`;

function load(html = PAGE) {
    const dom = new JSDOM(html, { runScripts: 'outside-only' });
    dom.window.eval(SCRIPT);
    return dom.window;
}
const fire = (w, el, type) => el.dispatchEvent(new w.Event(type, { bubbles: true }));
const text = (w, id) => w.document.getElementById(id).textContent;

test('compute follows the server rule: option or non-blank note', () => {
    const { compute } = require('./static/mail-qa-progress.js');
    const st = compute([{ selected: true, note: '' }, { selected: false, note: '  \n ' }, { selected: false, note: 'x' }, { selected: false, note: '' }]);
    assert.deepEqual(st.done, [true, false, true, false]);
    assert.equal(st.countText, '2 of 4 answered');
    assert.equal(st.openText, 'questions 2 and 4 are open');
    assert.equal(compute([{ selected: true }]).openText, 'all answered');
    assert.equal(compute([{}, { selected: true }]).openText, 'question 1 is open');
});

test('selecting an option ticks the badge, highlights the row and updates pill, bar and progress', () => {
    const w = load();
    const radio = w.document.querySelector('input[name="sel-1"]');
    radio.checked = true;
    fire(w, radio, 'change');
    const badge = w.document.querySelector('.qa-num');
    assert.equal(badge.textContent, '\u2713');
    assert.ok(badge.classList.contains('is-done'));
    assert.ok(radio.closest('.qa-option').classList.contains('is-selected'));
    assert.equal(text(w, 'qa-pill'), '1 of 3 answered');
    assert.equal(text(w, 'qa-count'), '1 of 3 answered');
    assert.equal(text(w, 'qa-open'), 'questions 2 and 3 are open');
    assert.equal(w.document.getElementById('qa-progress').value, 1);
});

test('typing a note ticks; clearing or whitespace does not', () => {
    const w = load();
    const ta = w.document.querySelector('textarea[name="other-3"]');
    const badge = w.document.querySelectorAll('.qa-num')[2];
    ta.value = '  ';
    fire(w, ta, 'input');
    assert.equal(badge.textContent, '3');
    ta.value = 'hello';
    fire(w, ta, 'input');
    assert.equal(badge.textContent, '\u2713');
    assert.equal(text(w, 'qa-pill'), '1 of 3 answered');
    ta.value = '';
    fire(w, ta, 'input');
    assert.equal(badge.textContent, '3');
    assert.equal(text(w, 'qa-pill'), '0 of 3 answered');
});

test('all answered turns the pill green; prefilled state is read on load', () => {
    const pre = PAGE.replace('<textarea name="other-3"></textarea>', '<textarea name="other-3">typed</textarea>');
    const w = load(pre);
    assert.equal(text(w, 'qa-pill'), '1 of 3 answered', 'a refresh or refused submit that refilled the form is counted');
    for (const n of [1, 2]) {
        const r = w.document.querySelector(`input[name="sel-${n}"]`);
        r.checked = true;
        fire(w, r, 'change');
    }
    const pill = w.document.getElementById('qa-pill');
    assert.equal(pill.textContent, '3 of 3 answered');
    assert.ok(pill.classList.contains('p-ok') && !pill.classList.contains('p-warn'));
    assert.equal(text(w, 'qa-open'), 'all answered');
});

test('Other is a choice, not an answer: it unselects the option, moves to the note and ticks once the note is written', () => {
    const w = load(PAGE.replace('<textarea name="other-1">',
        '<label class="qa-option"><input type="radio" name="sel-1" value="" data-qa-other></label><textarea name="other-1">'));
    const d = w.document;
    const option = d.querySelector('input[name="sel-1"][value="a"]');
    const other = d.querySelector('input[name="sel-1"][data-qa-other]');
    const note = d.querySelector('textarea[name="other-1"]');
    const badge = d.querySelector('.qa-num');
    option.checked = true;
    fire(w, option, 'change');
    assert.equal(badge.textContent, '\u2713');

    other.checked = true; // same radio group, so the option is no longer checked
    fire(w, other, 'change');
    assert.equal(option.checked, false);
    assert.equal(badge.textContent, '1', 'Other with an empty note is still open');
    assert.ok(other.closest('.qa-option').classList.contains('is-selected'));
    assert.ok(!option.closest('.qa-option').classList.contains('is-selected'));
    assert.equal(d.activeElement, note, 'picking Other moves to the note');
    assert.equal(text(w, 'qa-count'), '0 of 3 answered');

    note.value = 'something else';
    fire(w, note, 'input');
    assert.equal(badge.textContent, '\u2713');
    assert.equal(text(w, 'qa-count'), '1 of 3 answered');
});
