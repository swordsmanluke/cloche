// Driver for features/status_recent_runs_test.go. Reads one JSON request on
// stdin, boots the real templates/status.html + static/status-recent.js in
// jsdom against a real server (baseUrl: the web handler over a seeded store),
// performs the actions, and prints the resulting DOM state as JSON. Not a
// test; the godog steps assert on its output.
//
// Request: {baseUrl, lastVisitMs|null, nowMs,
//           actions: [{do:"failed"|"all"|"load"|"retry"}|{do:"reload", nowMs}]}
'use strict';

const fs = require('node:fs');
const path = require('node:path');
const { JSDOM } = require('jsdom');
const SR = require('./static/status-recent.js');

const req = JSON.parse(fs.readFileSync(0, 'utf8'));
// The Recent section is shared with the project Tasks tab.
const html = (() => {
    const raw = fs.readFileSync(path.join(__dirname, 'templates/task_sections.html'), 'utf8');
    const start = raw.indexOf('{{define "recent-section"}}') + '{{define "recent-section"}}'.length;
    const end = raw.indexOf('{{end}}', raw.indexOf('</section>', start));
    return raw.slice(start, end).replace(/\{\{if \.Scoped\}\}.*?\{\{end\}\}/g, '');
})();

let dom, state;
const stored = new Map();
const storage = { getItem: (k) => (stored.has(k) ? stored.get(k) : null), setItem: (k, v) => stored.set(k, String(v)) };
if (req.lastVisitMs != null) stored.set(SR.STORAGE_KEY, String(req.lastVisitMs));

const fetchJson = async (url) => {
    const res = await fetch(req.baseUrl + url);
    if (!res.ok) throw new Error('HTTP ' + res.status);
    return res.json();
};
const settle = () => new Promise((r) => setTimeout(r, 20));

async function boot(now) {
    dom = new JSDOM('<body>' + html + '</body>');
    state = SR.init({ document: dom.window.document, storage, now, fetchJson, project: req.project || '' });
    await state.ready;
    await settle(); // the empty state's project lookup
}

(async () => {
    await boot(req.nowMs);
    for (const a of req.actions || []) {
        if (a.do === 'reload') { await boot(a.nowMs); continue; }
        const id = { failed: 'recent-filter-failed', all: 'recent-filter-all', load: 'recent-load-earlier', retry: 'recent-retry' }[a.do];
        dom.window.document.getElementById(id).click();
        await state.ready;
        await settle();
    }
    const doc = dom.window.document;
    process.stdout.write(JSON.stringify({
        summary: doc.getElementById('recent-summary').textContent,
        rows: [...doc.getElementById('recent-rows').children].map((r) => (r.dataset.divider
            ? { divider: r.textContent }
            : { id: r.dataset.id, outcome: r.dataset.outcome, earlier: !!r.querySelector('.rd-recent-earlier'),
                cells: [...r.querySelectorAll('[role="cell"]')].map((c) => c.textContent),
                href: r.querySelector('a.rd-recent-title')?.getAttribute('href') || '',
                logsHref: r.querySelector('a.task-logs-link')?.getAttribute('href') || '',
                pill: r.querySelector('.pill').textContent, note: (r.querySelector('.rd-recent-note') || {}).textContent || '' })),
        headers: [...doc.querySelectorAll('[role="columnheader"]')].map((h) => h.textContent),
        allPressed: doc.getElementById('recent-filter-all').getAttribute('aria-pressed'),
        failedPressed: doc.getElementById('recent-filter-failed').getAttribute('aria-pressed'),
        loadHidden: doc.getElementById('recent-load-earlier').hidden,
        stored: stored.get(SR.STORAGE_KEY) || null,
        emptyShown: !doc.getElementById('recent-empty').hidden,
        emptyText: doc.getElementById('recent-empty-text').textContent,
        startLink: doc.getElementById('recent-start').hidden ? '' : doc.getElementById('recent-start').textContent,
        errorShown: !doc.getElementById('recent-error').hidden,
        retryLabel: doc.getElementById('recent-retry').textContent,
    }));
})().catch((e) => { process.stderr.write(String(e.stack || e)); process.exit(1); });
