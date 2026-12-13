// DOM tests for static/run-logs.js: the Logs tab of the Run page. The page
// markup mirrors templates/run.html; fetch is a stub that answers like
// GET /api/attempts/{id}/logs (end, limit, from; lines, total, start, step_starts).
// Run with: node --test run-logs.test.js
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');

const script = fs.readFileSync(path.join(__dirname, 'static/run-logs.js'), 'utf8');
const wait = (ms = 30) => new Promise((r) => setTimeout(r, ms));

// seed builds the attempt's lines: per step a start line, n output lines and a
// result line, one second apart (as the logs API returns them).
function seed(steps) {
    const lines = [];
    const add = (step, type, content) => {
        const ts = new Date(Date.UTC(2026, 10, 19, 9, 0, lines.length)).toISOString().replace('.000', '');
        lines.push({ timestamp: ts, type, content, step_name: step });
    };
    for (const s of steps) {
        add(s.name, 'status', 'step_started: ' + s.name);
        for (let i = 0; i < s.n; i++) { add(s.name, 'script', s.name + ' output ' + i); }
        add(s.name, 'status', 'step_completed: ' + s.name + ' -> success');
    }
    return lines;
}

// api answers like the real endpoint over the full line list.
function api(all) {
    return (url) => {
        const q = new URL(url, 'http://localhost').searchParams;
        const total = all.length;
        let end = q.has('end') ? Number(q.get('end')) : total;
        const limit = q.has('limit') ? Number(q.get('limit')) : 1000;
        let start = Math.max(end - limit, 0);
        if (q.has('from')) { start = Math.min(Number(q.get('from')), end); }
        const step_starts = [];
        all.forEach((l, i) => {
            const m = /^step_started: (.*)$/.exec(l.content);
            if (l.type === 'status' && m) { step_starts.push({ name: m[1], index: i }); }
        });
        return { lines: all.slice(start, end), total, start, end, step_starts };
    };
}

// sidebar entries as the server renders them: one per step run, retries numbered.
function sidebarHTML(steps) {
    const count = {};
    return steps.map((s, i) => {
        count[s.name] = (count[s.name] || 0) + 1;
        const of = steps.filter((x) => x.name === s.name).length;
        const nth = count[s.name];
        const id = of > 1 ? s.name + '-' + nth : s.name;
        return `<button type="button" class="logs-step hue-${i}" data-log-step="${id}" data-name="${s.name}" data-nth="${nth}" data-hue="${i}" data-started="09:00:00">` +
            `<span class="logs-step-name">${s.name}</span><span class="logs-step-meta"><span class="pill p-ok">success</span> <span class="mono">1s</span></span></button>`;
    }).join('');
}

function open({ steps, lines, url = '/p/tasks/t/runs/r', fetch }) {
    const html = `<body>
<div role="tablist" data-tablist>
<button role="tab" id="tab-steps" data-main-tab="steps" aria-selected="true" tabindex="0">Steps</button>
<button role="tab" id="tab-logs" data-main-tab="logs" aria-selected="false" tabindex="-1">Logs</button></div>
<div role="tabpanel" id="panel-steps"></div>
<div role="tabpanel" id="panel-logs" class="logs-panel" data-logs data-api="/api/attempts/a/logs" hidden>
<nav class="logs-side">${sidebarHTML(steps || [])}</nav>
<span data-count></span><button data-follow aria-pressed="false">Follow tail</button><button data-errors aria-pressed="false">Errors only</button>
<div data-jump-note hidden></div><div data-state hidden></div><div data-banner hidden></div>
<div role="log" aria-live="off" tabindex="0" data-well></div><button data-newpill hidden></button>
</div></body>`;
    const dom = new JSDOM(html, { url: 'http://localhost' + url, runScripts: 'outside-only', pretendToBeVisual: true });
    const w = dom.window;
    const requests = [];
    const answer = lines && api(lines);
    w.fetch = fetch || ((u) => {
        requests.push(u);
        return Promise.resolve({ ok: true, json: () => Promise.resolve(answer(u)) });
    });
    const scrolled = [];
    w.Element.prototype.scrollIntoView = function () { scrolled.push([this.getAttribute('data-step'), this.getAttribute('data-nth'), this.textContent]); };
    w.eval(script);
    const $ = (s) => w.document.querySelector(s);
    const $$ = (s) => [...w.document.querySelectorAll(s)];
    return { w, $, $$, requests, scrolled };
}

const two = [{ name: 'implement', n: 3 }, { name: 'test', n: 3 }];

test('Logs tab has its own URL and Back returns to Steps', async () => {
    const p = open({ steps: two, lines: seed(two) });
    const state = () => ({
        tabs: p.$$('[role="tab"]').map((t) => t.getAttribute('aria-selected')),
        logsHidden: p.$('#panel-logs').hidden, stepsHidden: p.$('#panel-steps').hidden,
    });
    p.$('[data-main-tab="logs"]').click();
    await wait();
    assert.match(p.w.location.href, /\?tab=logs$/);
    assert.deepEqual(state(), { tabs: ['false', 'true'], logsHidden: false, stepsHidden: true });
    p.w.history.back();
    await wait();
    assert.deepEqual(state(), { tabs: ['true', 'false'], logsHidden: true, stepsHidden: false });
    assert.doesNotMatch(p.w.location.href, /tab=/);
});

test('arrow keys move between the tabs and select the target', () => {
    const p = open({ steps: two, lines: seed(two) });
    const key = (tab, k) => p.$(`[data-main-tab="${tab}"]`).dispatchEvent(new p.w.KeyboardEvent('keydown', { key: k, bubbles: true, cancelable: true }));
    key('steps', 'ArrowRight');
    assert.equal(p.$('[data-main-tab="logs"]').getAttribute('aria-selected'), 'true');
    assert.equal(p.$('[data-main-tab="logs"]').getAttribute('tabindex'), '0');
    assert.equal(p.$('[data-main-tab="steps"]').getAttribute('aria-selected'), 'false');
    key('logs', 'ArrowRight'); // wraps
    assert.equal(p.$('[data-main-tab="steps"]').getAttribute('aria-selected'), 'true');
});

test('a ?tab=logs link opens the Logs tab and loads the last 100 lines', async () => {
    const steps = [{ name: 'implement', n: 228 }, { name: 'test', n: 68 }]; // 300 lines
    const lines = seed(steps);
    assert.equal(lines.length, 300);
    const p = open({ steps, lines, url: '/p/tasks/t/runs/r?tab=logs' });
    await wait();
    assert.equal(p.$('#panel-logs').hidden, false);
    assert.match(p.requests[0], /limit=100/);
    assert.deepEqual(p.$$('.log-line').map((l) => l.querySelector('.log-text').textContent),
        lines.slice(200).map((l) => (/^step_started: (.*)$/.exec(l.content) ? 'step ' + l.step_name + ' started' : l.content)));
    assert.match(p.$('[data-count]').textContent, /^300 lines · showing last 100$/);
    // timestamps keep the order of the lines, each a <time> element
    const stamps = p.$$('.log-line time').map((t) => t.getAttribute('datetime'));
    assert.equal(stamps.length, 100);
    assert.deepEqual(stamps, [...stamps].sort());
    // each step with loaded lines has one divider, started at the sidebar's time
    assert.deepEqual(p.$$('.log-divider').map((d) => d.textContent), ['implement · started 09:00:00', 'test · started 09:00:00']);
});

test('system lines and step output carry their source tag and hue', async () => {
    const lines = seed(two);
    const p = open({ steps: two, lines, url: '/p/tasks/t/runs/r?tab=logs' });
    await wait();
    const rows = p.$$('.log-line');
    const sys = rows.filter((r) => r.classList.contains('log-sys'));
    assert.equal(sys.length, 4); // start and result line of both steps
    for (const r of sys) {
        assert.equal(r.querySelector('.log-tag-text').textContent, 'system');
        assert.equal(r.querySelector('.log-tag').title, 'system');
        assert.equal(r.className.includes('hue-'), false);
    }
    const hueOf = (step) => rows.filter((r) => r.querySelector('.log-tag-text').textContent === step)
        .map((r) => r.className.match(/hue-\d+/)[0]);
    for (const [step, side] of [['implement', 'hue-0'], ['test', 'hue-1']]) {
        assert.deepEqual([...new Set(hueOf(step))], [side], step);
        assert.equal(p.$(`[data-log-step="${step}"]`).classList.contains(side), true, 'sidebar carries the same hue');
    }
});

test('source tags longer than 12 characters are truncated with the full name kept', async () => {
    const steps = [{ name: 'run-integration-suite', n: 2 }];
    const p = open({ steps, lines: seed(steps), url: '/p/tasks/t/runs/r?tab=logs' });
    await wait();
    const tag = p.$$('.log-line:not(.log-sys) .log-tag')[0];
    assert.equal(tag.querySelector('.log-tag-text').textContent, 'run-integrat…');
    assert.equal(tag.title, 'run-integration-suite');
    assert.equal(tag.querySelector('.sr-only').textContent, 'run-integration-suite');
});

test('the step sidebar jumps to a loaded step, by click and by #step= link', async () => {
    const p = open({ steps: two, lines: seed(two), url: '/p/tasks/t/runs/r?tab=logs' });
    await wait();
    p.$('[data-log-step="test"]').click();
    assert.deepEqual(p.scrolled.at(-1), ['test', '1', 'test · started 09:00:00']);
    assert.deepEqual(p.$$('[data-log-step]').map((b) => b.getAttribute('aria-current')), [null, 'true']);
    assert.match(p.w.location.hash, /^#step=test$/);

    const q = open({ steps: two, lines: seed(two), url: '/p/tasks/t/runs/r?tab=logs#step=test' });
    await wait();
    assert.deepEqual(q.scrolled.at(-1), ['test', '1', 'test · started 09:00:00']);
});

test('the logs panel announces the empty, error and loading states', async () => {
    const empty = open({ steps: [], lines: [], url: '/p/tasks/t/runs/r?tab=logs' });
    await wait();
    const box = (p) => p.$('[data-state]');
    assert.equal(box(empty).hidden, false);
    assert.match(box(empty).textContent, /No log lines yet/);
    assert.match(box(empty).textContent, /Lines appear here once the attempt starts\./);

    const failed = open({ steps: [], url: '/p/tasks/t/runs/r?tab=logs', fetch: () => Promise.resolve({ ok: false, status: 500 }) });
    await wait();
    assert.match(box(failed).textContent, /Could not load the log/);
    assert.deepEqual([...box(failed).querySelectorAll('button')].map((b) => b.textContent), ['Try again']);

    const pending = open({ steps: [], url: '/p/tasks/t/runs/r?tab=logs', fetch: () => new Promise(() => {}) });
    await wait();
    assert.equal(box(pending).hidden, false);
    assert.equal(box(pending).querySelectorAll('.logs-skel').length, 12);
});

// Two tries of one step in a row, then another step.
const retries = [{ name: 'test', n: 2 }, { name: 'test', n: 2 }];

test('back-to-back tries of one step each get their own divider', async () => {
    const p = open({ steps: retries, lines: seed(retries), url: '/p/tasks/t/runs/r?tab=logs' });
    await wait();
    assert.deepEqual(p.$$('.log-divider').map((d) => [d.getAttribute('data-step'), d.getAttribute('data-nth')]), [['test', '1'], ['test', '2']]);
});

test('jumping to the second of two consecutive tries scrolls to its divider', async () => {
    const p = open({ steps: retries, lines: seed(retries), url: '/p/tasks/t/runs/r?tab=logs' });
    await wait();
    p.$$('[data-log-step]')[1].click();
    assert.deepEqual(p.scrolled.at(-1).slice(0, 2), ['test', '2']);
    assert.deepEqual(p.$$('[data-log-step]').map((b) => b.getAttribute('aria-current')), [null, 'true']);
});

test('a step link to the second try scrolls to its divider', async () => {
    const p = open({ steps: retries, lines: seed(retries), url: '/p/tasks/t/runs/r?tab=logs#step=test-2' });
    await wait();
    assert.deepEqual(p.scrolled.at(-1).slice(0, 2), ['test', '2']);
});

test('jumping to a try whose lines are not loaded loads them and lands on its divider', async () => {
    const steps = [{ name: 'test', n: 2 }, { name: 'test', n: 2 }, { name: 'fix', n: 150 }];
    const lines = seed(steps);
    const p = open({ steps, lines, url: '/p/tasks/t/runs/r?tab=logs' });
    await wait();
    assert.equal(p.$$('.log-divider').length, 1, 'only fix is in the last 100 lines');
    p.$$('[data-log-step]')[1].click();
    await wait(100);
    assert.deepEqual(p.scrolled.at(-1).slice(0, 2), ['test', '2']);
    assert.deepEqual(p.$$('.log-divider').map((d) => d.getAttribute('data-step') + d.getAttribute('data-nth')), ['test2', 'fix1']);
    assert.equal(p.$('[data-jump-note]').hidden, true);
});
