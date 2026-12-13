// Tests for the Status page Recent panel (static/status-recent.js) against the
// real templates/status.html markup in jsdom, with a fake server standing in
// for GET /api/recent-runs: last-visit split, server header counts, the
// divider, the Failed-only filter and Load earlier (both server round trips),
// the empty and error states, and the last-visit time written after render.
// The server's own behaviour is covered by handler_recent_runs_test.go.
//
// Run with: npm test (from internal/adapters/web/)
'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');
const SR = require('./static/status-recent.js');

const NOW = Date.parse('2026-12-09T12:00:00');
const MIN = 60000;

function page() {
    const html = (() => {
        const raw = fs.readFileSync(path.join(__dirname, 'templates/task_sections.html'), 'utf8');
        const start = raw.indexOf('{{define "recent-section"}}') + '{{define "recent-section"}}'.length;
        const end = raw.indexOf('{{end}}', raw.indexOf('</section>', start));
        return raw.slice(start, end).replace(/\{\{if \.Scoped\}\}.*?\{\{end\}\}/g, '');
    })();
    return new JSDOM('<body>' + html + '</body>', { url: 'http://localhost/' });
}

function run(id, outcome, minutesAgo, extra) {
    return Object.assign({
        id, runId: 'run-' + id, title: 'Task ' + id, project: 'cloche', workflow: 'develop', outcome,
        note: outcome === 'failed' ? 'at develop > test' : '', attempts: 1, durationSec: 600, tokens: 12000,
        finishedAt: new Date(NOW - minutesAgo * MIN).toISOString(),
    }, extra);
}

// A fake server over `all` (newest first): pages of `size`, failed=1, since=.
function fakeServer(all, size, calls) {
    return async (url) => {
        if (calls) calls.push(url);
        const u = new URL(url, 'http://localhost');
        if (u.pathname === '/api/projects') return [{ slug: 'cloche' }];
        if (u.pathname !== '/api/recent-runs') throw new Error('unexpected ' + url);
        let list = u.searchParams.get('failed') === '1' ? all.filter((r) => r.outcome === 'failed') : all;
        const before = u.searchParams.get('before');
        if (before) list = list.slice(list.findIndex((r) => r.runId === before) + 1);
        const out = { runs: list.slice(0, size) };
        if (list.length > size) out.cursor = out.runs[size - 1].runId;
        const since = u.searchParams.get('since');
        if (since) {
            const fresh = all.filter((r) => Date.parse(r.finishedAt) > Date.parse(since));
            out.since = { finished: fresh.length, failed: fresh.filter((r) => r.outcome === 'failed').length };
        }
        return out;
    };
}

// 12 runs, 6..360 minutes ago; every third is failed.
const RUNS = [6, 14, 22, 31, 44, 70, 95, 130, 185, 240, 300, 360]
    .map((m, i) => run('t' + i, i % 3 === 0 ? 'failed' : 'passed', m));

async function boot(storedLastVisit, fetchJson, project) {
    const dom = page();
    const storage = dom.window.localStorage;
    if (storedLastVisit != null) storage.setItem(SR.STORAGE_KEY, String(storedLastVisit));
    const state = SR.init({ document: dom.window.document, storage, now: NOW, fetchJson: fetchJson || fakeServer(RUNS, 8), project: project || '' });
    await state.ready;
    const doc = dom.window.document;
    return { doc, storage, state, click: async (id) => { doc.getElementById(id).click(); await state.ready; await settle(); } };
}

const settle = () => new Promise((r) => setTimeout(r, 0));
const ids = (doc) => [...doc.querySelectorAll('#recent-rows .rd-recent-row')].map((r) => r.dataset.id);
const summary = (doc) => doc.getElementById('recent-summary').textContent;
const clock = (ms) => SR.summaryText({ finished: 0, failed: 0 }, ms).match(/at (\d\d:\d\d)/)[1];

test('rows before the last visit are earlier, and the divider sits between the groups', async () => {
    const { doc } = await boot(NOW - 100 * MIN); // runs 6..95 min ago are new
    const rows = [...doc.getElementById('recent-rows').children];
    const dividerAt = rows.findIndex((r) => r.dataset.divider);
    assert.equal(dividerAt, 7);
    assert.equal(rows[dividerAt].textContent, 'Before your last visit');
    assert.equal(doc.querySelectorAll('.rd-recent-earlier').length, rows.length - 1 - dividerAt);
    assert.equal(doc.querySelectorAll('.rd-recent-task:not(.rd-recent-earlier)').length, dividerAt);
});

test('the header shows the server counts for the stored last visit and asks with since=', async () => {
    const calls = [];
    const { doc } = await boot(NOW - 100 * MIN, fakeServer(RUNS, 8, calls));
    assert.equal(summary(doc), `7 finished since your last visit at ${clock(NOW - 100 * MIN)} · 3 failed`);
    assert.ok(calls[0].includes('since=' + encodeURIComponent(new Date(NOW - 100 * MIN).toISOString())), calls[0]);
});

test('header counts cover runs beyond the loaded page', async () => {
    const { doc } = await boot(NOW - 400 * MIN, fakeServer(RUNS, 3));
    assert.equal(ids(doc).length, 3);
    assert.match(summary(doc), /^12 finished .* · 4 failed$/);
    assert.equal(doc.querySelector('[data-divider]'), null, 'no earlier runs, so no divider');
});

test('first visit has no counts, and the visit time is stored after render', async () => {
    const calls = [];
    const { doc, storage } = await boot(null, fakeServer(RUNS, 8, calls));
    assert.equal(summary(doc), '');
    assert.ok(!calls[0].includes('since='));
    assert.equal(doc.querySelector('[data-divider]'), null);
    assert.equal(storage.getItem(SR.STORAGE_KEY), String(NOW));
    assert.equal(SR.readLastVisit(storage), NOW);
});

test('Failed only asks the server for failed runs, sets aria-pressed, and All restores them', async () => {
    const calls = [];
    const { doc, click } = await boot(NOW - 100 * MIN, fakeServer(RUNS, 8, calls));
    const all = doc.getElementById('recent-filter-all'), failed = doc.getElementById('recent-filter-failed');
    assert.equal(all.getAttribute('aria-pressed'), 'true');
    const before = ids(doc).length;

    await click('recent-filter-failed');
    assert.ok(calls[calls.length - 1].includes('failed=1'));
    assert.equal(all.getAttribute('aria-pressed'), 'false');
    assert.equal(failed.getAttribute('aria-pressed'), 'true');
    const rows = [...doc.querySelectorAll('#recent-rows .rd-recent-row')];
    assert.equal(rows.length, 4);
    assert.ok(rows.every((r) => r.dataset.outcome === 'failed'));
    assert.equal(doc.getElementById('recent-count').textContent, '4');
    assert.match(summary(doc), /^7 finished .* · 3 failed$/, 'counts are not filtered');

    await click('recent-filter-all');
    assert.ok(!calls[calls.length - 1].includes('failed=1'));
    assert.equal(ids(doc).length, before);
    assert.equal(all.getAttribute('aria-pressed'), 'true');
});

test('Load earlier sends the cursor, appends without duplicates, then hides itself', async () => {
    const calls = [];
    const { doc, click } = await boot(NOW - 100 * MIN, fakeServer(RUNS, 8, calls));
    const btn = doc.getElementById('recent-load-earlier');
    assert.equal(btn.hidden, false);
    await click('recent-load-earlier');
    assert.ok(calls[calls.length - 1].includes('before=run-t7'));
    assert.ok(!calls[calls.length - 1].includes('since='), 'counts are not re-fetched');
    assert.deepEqual(ids(doc), RUNS.map((r) => r.id));
    assert.equal(btn.hidden, true);
    assert.match(summary(doc), /^7 finished/);
});

test('Failed only then Load earlier pages through failed runs only', async () => {
    const { doc, click } = await boot(NOW - 100 * MIN, fakeServer(RUNS, 2));
    await click('recent-filter-failed');
    assert.deepEqual(ids(doc), ['t0', 't3']);
    await click('recent-load-earlier');
    assert.deepEqual(ids(doc), ['t0', 't3', 't6', 't9']);
    assert.equal(doc.getElementById('recent-load-earlier').hidden, true);
});

test('empty state explains itself and links to the first project', async () => {
    const { doc } = await boot(NOW - MIN, fakeServer([], 8));
    await settle();
    assert.equal(doc.getElementById('recent-empty').hidden, false);
    assert.match(doc.getElementById('recent-empty-text').textContent, /No runs have finished yet/);
    const start = doc.getElementById('recent-start');
    assert.equal(start.hidden, false);
    assert.equal(start.getAttribute('href'), '/cloche');
    assert.equal(doc.getElementById('recent-error').hidden, true);
});

test('Failed only with no failures points back to All instead of offering to start a run', async () => {
    const passedOnly = [run('p', 'passed', 5)];
    const { doc, click } = await boot(NOW - MIN, fakeServer(passedOnly, 8));
    await click('recent-filter-failed');
    assert.equal(doc.getElementById('recent-empty').hidden, false);
    assert.match(doc.getElementById('recent-empty-text').textContent, /No failed runs/);
    assert.equal(doc.getElementById('recent-start').hidden, true);
});

test('a failed load shows an error with Try again, which reloads', async () => {
    let failing = true;
    const server = fakeServer(RUNS, 8);
    const { doc, storage, click } = await boot(null, async (url) => { if (failing) throw new Error('down'); return server(url); });
    assert.equal(doc.getElementById('recent-error').hidden, false);
    assert.equal(doc.getElementById('recent-empty').hidden, true);
    assert.equal(doc.getElementById('recent-load-earlier').hidden, true);
    assert.equal(storage.getItem(SR.STORAGE_KEY), null, 'a failed view does not count as a visit');

    failing = false;
    await click('recent-retry');
    assert.equal(doc.getElementById('recent-error').hidden, true);
    assert.equal(ids(doc).length, 8);
});

test('a failed Load earlier keeps the rows and retries the same page', async () => {
    const server = fakeServer(RUNS, 8);
    let failing = false;
    const { doc, click } = await boot(NOW - 100 * MIN, async (url) => { if (failing && url.includes('before=')) throw new Error('down'); return server(url); });
    failing = true;
    await click('recent-load-earlier');
    assert.equal(doc.getElementById('recent-error').hidden, false);
    assert.equal(ids(doc).length, 8);
    failing = false;
    await click('recent-retry');
    assert.equal(ids(doc).length, 12);
});

test('outcome cell shows a pill and its note; numbers are right-aligned cells', async () => {
    const rows = [run('a', 'passed', 5, { note: 'on the retry', attempts: 2 }), run('b', 'failed', 9)];
    const { doc } = await boot(NOW - 100 * MIN, fakeServer(rows, 8));
    const retry = doc.querySelector('[data-id="a"]');
    assert.equal(retry.querySelector('.pill').textContent, 'Passed');
    assert.equal(retry.querySelector('.rd-recent-note').textContent, 'on the retry');
    const failed = doc.querySelector('[data-id="b"]');
    assert.ok(failed.querySelector('.pill').classList.contains('p-bad'));
    assert.equal(failed.querySelector('.rd-recent-note').textContent, 'at develop > test');
    assert.equal(failed.querySelectorAll('.num').length, 4);
    assert.equal(doc.querySelectorAll('.rd-recent-colhead [role="columnheader"]').length, 7);
});

test('formatters', () => {
    assert.equal(SR.formatDuration(2320), '38m 40s');
    assert.equal(SR.formatDuration(45), '45s');
    assert.equal(SR.formatDuration(7500), '2h 05m');
    assert.equal(SR.formatTokens(268300), '268.3k');
    assert.equal(SR.formatTokens(0), '0');
});

test('the Load earlier button is at least 44px tall in the stylesheet', () => {
    const css = fs.readFileSync(path.join(__dirname, 'static/style.css'), 'utf8');
    assert.match(css, /\.rd-recent-foot \.btn \{ min-height: 44px; \}/);
});

test('scoped rows link task runs to the task page and task-less runs to the run page', async () => {
    const runs = [
        run('alpha-12', 'passed', 5),
        run('run-2', 'passed', 10, { runId: 'run-2' }), // no task: the API sets id to the run ID
    ];
    const { doc } = await boot(NOW - MIN, fakeServer(runs, 8), 'alpha');
    const href = (id) => doc.querySelector('[data-id="' + id + '"] a.rd-recent-title').getAttribute('href');
    assert.equal(href('alpha-12'), '/alpha/tasks/alpha-12');
    assert.equal(href('run-2'), '/alpha/runs/run-2');
});

test('on the Status page a task run links to the task page and a task-less run has no link', async () => {
    const runs = [
        run('alpha-12', 'passed', 5, { projectSlug: 'alpha' }),
        run('run-2', 'passed', 10, { runId: 'run-2', projectSlug: 'alpha' }),
    ];
    const { doc } = await boot(NOW - MIN, fakeServer(runs, 8));
    assert.equal(doc.querySelector('[data-id="alpha-12"] a.rd-recent-title').getAttribute('href'), '/alpha/tasks/alpha-12');
    assert.equal(doc.querySelector('[data-id="run-2"] a.rd-recent-title'), null);
});

test('on the Status page a row names its project and links to the project page', async () => {
    const { doc } = await boot(NOW - MIN, fakeServer([run('alpha-12', 'passed', 5, { project: 'cloche', projectSlug: 'cloche' })], 8));
    const link = doc.querySelector('[data-id="alpha-12"] a.proj-link');
    assert.equal(link.textContent, 'cloche');
    assert.equal(link.getAttribute('href'), '/cloche');
});
