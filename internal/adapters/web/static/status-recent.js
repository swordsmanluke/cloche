// Status page "Recent" panel (docs/design/web-redesign.md, Status item 4).
//
// Pure helpers (splitRuns, summaryText, formatters) plus a small
// DOM renderer. Rows are built with textContent only, never innerHTML.
// The run source is injected as fetchJson; status-recent-boot.js passes the
// Recent runs API (GET /api/recent-runs, handler_recent_runs.go).
(function (root, factory) {
    if (typeof module === 'object' && module.exports) module.exports = factory();
    else root.StatusRecent = factory();
})(typeof self !== 'undefined' ? self : this, function () {
    'use strict';

    var STORAGE_KEY = 'cloche.status.lastVisit';
    var OUTCOMES = {
        passed: { label: 'Passed', cls: 'p-ok' },
        failed: { label: 'Failed', cls: 'p-bad' },
        cancelled: { label: 'Cancelled', cls: 'p-mute' },
    };

    function pad(n) { return (n < 10 ? '0' : '') + n; }

    function formatClock(ms) {
        var d = new Date(ms);
        return pad(d.getHours()) + ':' + pad(d.getMinutes());
    }

    // "HH:MM" for today, "Dec 8 09:14" for other days.
    function formatFinished(iso, nowMs) {
        var d = new Date(iso), n = new Date(nowMs);
        if (d.toDateString() === n.toDateString()) return formatClock(d.getTime());
        var months = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
        return months[d.getMonth()] + ' ' + d.getDate() + ' ' + formatClock(d.getTime());
    }

    function formatDuration(sec) {
        sec = Math.round(sec);
        if (sec < 60) return sec + 's';
        var m = Math.floor(sec / 60), s = sec % 60;
        if (m < 60) return m + 'm ' + pad(s) + 's';
        return Math.floor(m / 60) + 'h ' + pad(m % 60) + 'm';
    }

    function formatTokens(n) {
        if (!n) return '0';
        if (n < 1000) return String(n);
        return (n / 1000).toFixed(1) + 'k';
    }

    function isNew(run, lastVisitMs) { return Date.parse(run.finishedAt) > lastVisitMs; }

    // runs are newest first; new runs are those finished after the last visit.
    function splitRuns(runs, lastVisitMs) {
        return {
            fresh: runs.filter(function (r) { return isNew(r, lastVisitMs); }),
            earlier: runs.filter(function (r) { return !isNew(r, lastVisitMs); }),
        };
    }

    function summaryText(counts, lastVisitMs) {
        return counts.finished + ' finished since your last visit at ' + formatClock(lastVisitMs) + ' · ' + counts.failed + ' failed';
    }

    function readLastVisit(storage) {
        try {
            var v = Number(storage.getItem(STORAGE_KEY));
            return v > 0 ? v : null;
        } catch (e) { return null; }
    }

    function writeLastVisit(storage, ms) {
        try { storage.setItem(STORAGE_KEY, String(ms)); } catch (e) { /* private mode: no persistence */ }
    }

    function el(doc, tag, cls, text) {
        var e = doc.createElement(tag);
        if (cls) e.className = cls;
        if (text != null) e.textContent = text;
        return e;
    }

    function cell(doc, cls, text) { var c = el(doc, 'span', cls, text); c.setAttribute('role', 'cell'); return c; }

    // project: the slug of the project page the list is on, if any. Its rows
    // link to the Task page and do not repeat the project.
    function runRow(doc, run, isEarlier, nowMs, project) {
        var row = el(doc, 'div', 'row rd-recent-row');
        row.setAttribute('role', 'row');
        row.dataset.outcome = run.outcome;
        row.dataset.id = run.id;

        var task = cell(doc, 'rd-recent-task' + (isEarlier ? ' rd-recent-earlier' : ''));
        // The API sets id to the run ID when the run has no task; that is not
        // a task page. On a project page such a run links to its run page; on
        // the Status page it has nothing to link to.
        var slug = project || run.projectSlug;
        var noTask = run.runId && run.id === run.runId;
        if (slug && !noTask) {
            var title = el(doc, 'a', 'rd-recent-title', run.title);
            title.href = '/' + encodeURIComponent(slug) + '/tasks/' + encodeURIComponent(run.id);
            task.appendChild(title);
        } else if (project) {
            var runTitle = el(doc, 'a', 'rd-recent-title', run.title);
            runTitle.href = '/' + encodeURIComponent(project) + '/runs/' + encodeURIComponent(run.runId);
            task.appendChild(runTitle);
        } else {
            task.appendChild(el(doc, 'span', 'rd-recent-title', run.title));
        }
        var sub = el(doc, 'span', 'mono rd-recent-sub', project ? run.id : run.id + ' · ');
        if (project) {
            // the page is the project
        } else if (run.projectSlug) {
            var link = el(doc, 'a', 'proj-link', run.project);
            link.href = '/' + encodeURIComponent(run.projectSlug);
            sub.appendChild(link);
        } else {
            sub.appendChild(doc.createTextNode(run.project));
        }
        task.appendChild(sub);
        row.appendChild(task);

        row.appendChild(cell(doc, '', run.workflow));

        var o = OUTCOMES[run.outcome] || { label: run.outcome, cls: 'p-mute' };
        var out = cell(doc, 'rd-recent-outcome');
        out.appendChild(el(doc, 'span', 'pill ' + o.cls, o.label));
        if (run.note) out.appendChild(el(doc, 'span', 'rd-recent-note', run.note));
        row.appendChild(out);

        row.appendChild(cell(doc, 'num', String(run.attempts)));
        row.appendChild(cell(doc, 'num', formatDuration(run.durationSec)));
        row.appendChild(cell(doc, 'num', formatTokens(run.tokens)));
        row.appendChild(cell(doc, 'num', formatFinished(run.finishedAt, nowMs)));
        if (run.logsUrl) {
            var logs = el(doc, 'a', 'lnk task-logs-link', 'Logs');
            logs.href = run.logsUrl;
            logs.setAttribute('aria-label', 'Logs: ' + run.title);
            task.appendChild(logs);
        }
        return row;
    }

    function dividerRow(doc) {
        var d = el(doc, 'div', 'rd-recent-divider', 'Before your last visit');
        d.setAttribute('role', 'row');
        d.dataset.divider = 'true';
        return d;
    }

    var PAGE_SIZE = 25;

    // Renders the rows and header for state
    // {runs, counts, lastVisitMs, failedOnly, hasMore, status, empty, nowMs}
    // into the elements of the Status template (ids recent-*).
    function render(doc, state) {
        var runs = state.runs;
        var split = splitRuns(runs, state.lastVisitMs);
        var body = doc.getElementById('recent-rows');
        body.textContent = '';
        split.fresh.forEach(function (r) { body.appendChild(runRow(doc, r, false, state.nowMs, state.project)); });
        if (split.fresh.length && split.earlier.length) body.appendChild(dividerRow(doc));
        split.earlier.forEach(function (r) { body.appendChild(runRow(doc, r, true, state.nowMs, state.project)); });

        // The counts come from the server over every run, so neither the filter
        // nor the pages loaded so far change them.
        doc.getElementById('recent-summary').textContent =
            state.counts && state.lastVisitMs != null ? summaryText(state.counts, state.lastVisitMs) : '';
        doc.getElementById('recent-count').textContent = state.status === 'ready' ? String(runs.length) : '';
        var empty = doc.getElementById('recent-empty');
        empty.hidden = !(state.status === 'ready' && runs.length === 0);
        doc.getElementById('recent-empty-text').textContent = state.failedOnly
            ? 'No failed runs. Switch to All to see every finished run.'
            : 'No runs have finished yet. Start a run to see it here.';
        doc.getElementById('recent-start').hidden = state.failedOnly;
        doc.getElementById('recent-error').hidden = state.status !== 'error';
        doc.getElementById('recent-loading').hidden = state.status !== 'loading';
        doc.getElementById('recent-load-earlier').hidden = !(state.hasMore && state.status !== 'error');
        [['recent-filter-all', !state.failedOnly], ['recent-filter-failed', state.failedOnly]].forEach(function (p) {
            doc.getElementById(p[0]).setAttribute('aria-pressed', p[1] ? 'true' : 'false');
        });
    }

    function apiUrl(state, cursor) {
        var q = ['limit=' + PAGE_SIZE];
        if (state.failedOnly) q.push('failed=1');
        if (state.project) q.push('project=' + encodeURIComponent(state.project));
        if (state.project && state.repo) q.push('repo=' + encodeURIComponent(state.repo));
        if (cursor) q.push('before=' + encodeURIComponent(cursor));
        else if (state.lastVisitMs != null) q.push('since=' + encodeURIComponent(new Date(state.lastVisitMs).toISOString()));
        return '/api/recent-runs?' + q.join('&');
    }

    // opts: {document, storage, now (ms), fetchJson(url) -> Promise<object>,
    //        firstVisitMinutesAgo (optional; defaults to "no last visit yet")}
    // Returns the state; state.ready resolves after the first load settles.
    function init(opts) {
        var doc = opts.document, nowMs = opts.now;
        var lastVisit = readLastVisit(opts.storage);
        var state = { runs: [], counts: null, cursor: '', lastVisitMs: lastVisit, failedOnly: false,
            hasMore: false, project: opts.project || '', repo: opts.repo || '', status: 'loading', nowMs: nowMs, seq: 0, retry: null };
        var visitWritten = false;

        // Loads the first page (replace) or the next older page (append). A newer
        // request supersedes an older one still in flight.
        function load(append) {
            var seq = ++state.seq;
            state.status = 'loading';
            if (!append) { state.runs = []; state.hasMore = false; }
            render(doc, state);
            return opts.fetchJson(apiUrl(state, append ? state.cursor : '')).then(function (data) {
                if (seq !== state.seq) return;
                var seen = {};
                state.runs.forEach(function (r) { seen[r.runId || r.id] = true; });
                state.runs = state.runs.concat((data.runs || []).filter(function (r) { return !seen[r.runId || r.id]; }));
                state.cursor = data.cursor || '';
                state.hasMore = !!data.cursor;
                if (data.since) state.counts = { finished: data.since.finished, failed: data.since.failed };
                state.status = 'ready';
                render(doc, state);
                // After the first render, so the next visit splits at this one.
                if (!visitWritten) { visitWritten = true; writeLastVisit(opts.storage, nowMs); }
            }).catch(function () {
                if (seq !== state.seq) return;
                state.status = 'error';
                state.retry = function () { return load(append); };
                render(doc, state);
            });
        }

        function setFilter(failedOnly) {
            if (state.failedOnly === failedOnly) return;
            state.failedOnly = failedOnly;
            load(false);
        }
        doc.getElementById('recent-filter-all').addEventListener('click', function () { setFilter(false); });
        doc.getElementById('recent-filter-failed').addEventListener('click', function () { setFilter(true); });
        doc.getElementById('recent-load-earlier').addEventListener('click', function () { load(true); });
        doc.getElementById('recent-retry').addEventListener('click', function () { if (state.retry) state.retry(); });

        // Fetches the first page again without the loading state and folds it
        // in: finished runs are added on top, known ones updated in place.
        // Rows are redrawn only when something changed, so focus stays put.
        // Pages loaded with Load earlier are kept.
        state.refresh = function () {
            if (state.status !== 'ready') return Promise.resolve();
            var seq = state.seq;
            return opts.fetchJson(apiUrl(state, '')).then(function (data) {
                if (seq !== state.seq || state.status !== 'ready') return;
                var before = JSON.stringify([state.runs, state.counts]);
                var fetched = data.runs || [], byKey = {}, known = {};
                var key = function (r) { return r.runId || r.id; };
                fetched.forEach(function (r) { byKey[key(r)] = r; });
                var merged = state.runs.map(function (r) { known[key(r)] = true; return byKey[key(r)] || r; });
                state.runs = fetched.filter(function (r) { return !known[key(r)]; }).concat(merged);
                if (data.since) state.counts = { finished: data.since.finished, failed: data.since.failed };
                if (JSON.stringify([state.runs, state.counts]) === before) return;
                state.nowMs = Date.now();
                render(doc, state);
            }).catch(function () { /* the list stays as it was */ });
        };

        state.ready = load(false);
        // Only an empty list needs a place to go: the first project's console.
        state.ready.then(function () {
            if (state.status !== 'ready' || state.runs.length) return;
            return opts.fetchJson('/api/projects').then(function (projects) {
                var first = (projects || [])[0];
                if (first && first.slug) doc.getElementById('recent-start').setAttribute('href', '/' + encodeURIComponent(first.slug));
            }).catch(function () { /* the link keeps its default target */ });
        });
        return state;
    }

    return {
        STORAGE_KEY: STORAGE_KEY, splitRuns: splitRuns, summaryText: summaryText,
        formatDuration: formatDuration, formatTokens: formatTokens,
        formatFinished: formatFinished, readLastVisit: readLastVisit, render: render, init: init,
    };
});
