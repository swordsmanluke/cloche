// Run page: the Steps | Logs tab switcher and the static Logs view. The Logs
// tab reads the last 100 lines of GET /api/attempts/{id}/logs and shows them
// interleaved, system lines and step output, with a step sidebar to jump to a
// step. Scrolling within 300px of the top prefetches the previous 100 lines
// without moving the viewport, and a jump to a step older than the loaded
// lines loads every page back to that step's start index. Follow mode is a
// later slice.
(function () {
    var LIMIT = 100;
    var TAG_MAX = 12;
    var NEAR_TOP = 300;
    var panels = { steps: document.getElementById('panel-steps'), logs: document.getElementById('panel-logs') };
    var tabs = [].slice.call(document.querySelectorAll('[data-main-tab]'));
    if (!panels.steps || !panels.logs || !tabs.length) { return; }
    var well = panels.logs.querySelector('[data-well]');
    var stateBox = panels.logs.querySelector('[data-state]');
    var countEl = panels.logs.querySelector('[data-count]');
    var noteEl = panels.logs.querySelector('[data-jump-note]');
    var errBtn = panels.logs.querySelector('[data-errors]');
    var loaded = false;
    var loading = false;
    var startIdx = 0;      // index of the first loaded line in the whole log
    var firstKey = '';     // step key of the first loaded line
    var stepStartList = [];
    var paging = false;    // a page request is in flight
    var pageFailed = false;
    var edge = null;       // the row at the top of the well: loading, retry or start of log
    var emptyMsg = null;   // the "No failed lines" row

    function el(tag, cls, text) {
        var e = document.createElement(tag);
        if (cls) { e.className = cls; }
        if (text !== undefined) { e.textContent = text; }
        return e;
    }

    function currentTab() {
        return new URL(window.location.href).searchParams.get('tab') === 'logs' ? 'logs' : 'steps';
    }

    // show makes tab the selected one; it does not touch the address.
    function show(tab) {
        tabs.forEach(function (t) {
            var on = t.getAttribute('data-main-tab') === tab;
            t.setAttribute('aria-selected', on ? 'true' : 'false');
            t.setAttribute('tabindex', on ? '0' : '-1');
        });
        panels.steps.hidden = tab !== 'steps';
        panels.logs.hidden = tab !== 'logs';
        if (tab === 'logs' && !loaded && !loading) { load(); }
    }

    function select(tab, focus) {
        var u = new URL(window.location.href);
        if (tab === 'logs') { u.searchParams.set('tab', 'logs'); } else { u.searchParams.delete('tab'); }
        if (u.toString() !== window.location.href && window.history && history.pushState) {
            history.pushState(null, '', u.toString());
        }
        show(tab);
        if (focus) {
            var t = tabs.filter(function (x) { return x.getAttribute('data-main-tab') === tab; })[0];
            if (t && t.focus) { t.focus(); }
        }
    }

    tabs.forEach(function (t) {
        t.addEventListener('click', function () { select(t.getAttribute('data-main-tab'), false); });
        t.addEventListener('keydown', function (e) {
            var i = tabs.indexOf(t), n = -1;
            if (e.key === 'ArrowRight') { n = (i + 1) % tabs.length; }
            else if (e.key === 'ArrowLeft') { n = (i + tabs.length - 1) % tabs.length; }
            else if (e.key === 'Home') { n = 0; }
            else if (e.key === 'End') { n = tabs.length - 1; }
            if (n < 0) { return; }
            e.preventDefault();
            select(tabs[n].getAttribute('data-main-tab'), true);
        });
    });
    window.addEventListener('popstate', function () { show(currentTab()); });

    // ---- Logs view ----

    function setState(kind) {
        var box = stateBox;
        box.textContent = '';
        box.hidden = !kind;
        well.hidden = !!kind;
        if (kind === 'loading') {
            box.setAttribute('aria-busy', 'true');
            for (var i = 0; i < 12; i++) { box.appendChild(el('div', 'logs-skel')); }
            return;
        }
        box.removeAttribute('aria-busy');
        if (kind === 'empty') {
            box.setAttribute('role', 'status');
            box.appendChild(el('h3', '', 'No log lines yet'));
            box.appendChild(el('p', '', 'Lines appear here once the attempt starts.'));
        } else if (kind === 'error') {
            box.setAttribute('role', 'alert');
            box.appendChild(el('h3', '', 'Could not load the log'));
            box.appendChild(el('p', '', 'The log service did not answer.'));
            var b = el('button', 'btn', 'Try again');
            b.type = 'button';
            b.addEventListener('click', load);
            box.appendChild(b);
        }
    }

    function clock(ts) {
        var m = /T(\d\d:\d\d:\d\d)/.exec(ts || '');
        return m ? m[1] : (ts || '');
    }

    function tagText(name) {
        var chars = Array.from(name);
        return chars.length > TAG_MAX ? chars.slice(0, TAG_MAX).join('') + '\u2026' : name;
    }

    // The sidebar knows each step's hue and start time; nth is which run of
    // the step name (a step that retries appears several times).
    function sidebar() {
        return [].slice.call(panels.logs.querySelectorAll('[data-log-step]'));
    }
    function sideFor(name, nth) {
        var all = sidebar().filter(function (b) { return b.getAttribute('data-name') === name; });
        return all[nth - 1] || all[all.length - 1] || null;
    }
    function hueFor(name) {
        var b = sideFor(name, 1);
        if (b) { return b.getAttribute('data-hue'); }
        var h = 0;
        for (var i = 0; i < name.length; i++) { h = (h * 31 + name.charCodeAt(i)) % 6; }
        return String(h);
    }

    function systemText(l) {
        var c = l.content || '';
        var m = /^step_started: (.*)$/.exec(c);
        if (m) { return 'step ' + m[1] + ' started'; }
        return c;
    }

    function lineKey(l, idx) {
        var name = l.step_name || '';
        if (!name) { return ''; }
        var nth = Math.max(1, stepStartList.filter(function (s) { return s.name === name && s.index <= idx; }).length);
        return name + '\u0000' + nth;
    }

    // rows builds the divider and line rows for lines whose first has index
    // first. It returns the rows and the step key of the last line.
    function rows(lines, first) {
        var frag = document.createDocumentFragment();
        var prev = '';
        lines.forEach(function (l, i) {
            var name = l.step_name || '';
            var key = lineKey(l, first + i);
            if (name && key !== prev) {
                var nth = Number(key.split('\u0000')[1]);
                var side = sideFor(name, nth);
                var when = side && side.getAttribute('data-started') && side.getAttribute('data-started') !== '—'
                    ? side.getAttribute('data-started') : clock(l.timestamp);
                var d = el('div', 'log-divider hue-' + hueFor(name), name + ' · started ' + when);
                d.setAttribute('role', 'separator');
                d.setAttribute('data-step', name);
                d.setAttribute('data-nth', String(nth));
                frag.appendChild(d);
            }
            prev = key;
            var sys = l.type === 'status';
            var row = el('div', 'log-line ' + (sys ? 'log-sys' : 'hue-' + hueFor(name)));
            row.setAttribute('data-index', String(first + i));
            if (!sys && /fail|error|panic/i.test(l.content || '')) { row.classList.add('log-err'); }
            var t = el('time', 'log-ts', clock(l.timestamp));
            t.setAttribute('datetime', l.timestamp || '');
            var tagName = sys ? 'system' : (name || l.type || 'output');
            var src = el('span', 'log-src');
            var tag = el('span', 'log-tag');
            tag.title = tagName;
            var vis = el('span', 'log-tag-text', tagText(tagName));
            vis.setAttribute('aria-hidden', 'true');
            tag.appendChild(vis);
            tag.appendChild(el('span', 'sr-only', tagName));
            src.appendChild(tag);
            row.appendChild(t);
            row.appendChild(src);
            row.appendChild(el('span', 'log-text', sys ? systemText(l) : (l.content || '')));
            frag.appendChild(row);
        });
        return { frag: frag, lastKey: lines.length ? lineKey(lines[lines.length - 1], first + lines.length - 1) : '' };
    }

    function setCount(total, shown) {
        countEl.textContent = total.toLocaleString('en-US') + ' lines' + (total > shown ? ' · showing ' + (startIdx > 0 ? 'last ' : '') + shown : '');
    }

    var shownTotal = 0;
    var shownCount = 0;

    function render(data) {
        well.textContent = '';
        edge = null;
        emptyMsg = null;
        var lines = data.lines || [];
        stepStartList = data.step_starts || [];
        startIdx = data.start;
        var r = rows(lines, data.start);
        firstKey = lineKey(lines[0], data.start);
        well.appendChild(r.frag);
        shownTotal = data.total === undefined ? lines.length : data.total;
        shownCount = lines.length;
        setCount(shownTotal, shownCount);
        updateEdge('');
        applyErrorsOnly();
        well.scrollTop = well.scrollHeight;
    }

    // updateEdge keeps the row at the top of the well in step with the paging
    // state: 'loading', 'error', or '' for "Start of log" at line 0 and no row
    // otherwise.
    function updateEdge(kind) {
        if (edge && edge.parentNode) { edge.parentNode.removeChild(edge); }
        edge = null;
        if (kind === 'loading') {
            edge = el('div', 'log-edge', 'Loading earlier lines');
            edge.setAttribute('role', 'status');
        } else if (kind === 'error') {
            edge = el('div', 'log-edge log-edge-err');
            edge.setAttribute('role', 'alert');
            edge.appendChild(el('span', '', 'Could not load earlier lines'));
            var b = el('button', 'btn', 'Retry');
            b.type = 'button';
            b.setAttribute('data-retry', '');
            edge.appendChild(b);
        } else if (startIdx === 0) {
            edge = el('div', 'log-edge', 'Start of log');
        }
        if (edge) { well.insertBefore(edge, well.firstChild); }
    }

    // stable runs fn, which changes the rows at the top of the well, and keeps
    // the viewer's place: what was on screen stays on screen.
    function stable(fn) {
        var before = well.scrollHeight;
        var top = well.scrollTop;
        fn();
        well.scrollTop = top + (well.scrollHeight - before);
    }

    // fetchPage loads up to limit lines ending before end.
    function fetchPage(end, limit) {
        var url = panels.logs.getAttribute('data-api') + '?end=' + end + '&limit=' + limit;
        return fetch(url, { headers: { Accept: 'application/json' } }).then(function (r) {
            if (!r.ok) { throw new Error('status ' + r.status); }
            return r.json();
        });
    }

    // prepend puts a page above the loaded lines and keeps what the viewer was
    // looking at where it was: the well grows by the height added above, and
    // scrollTop grows with it.
    function prepend(data) {
        var before = well.scrollHeight;
        var top = well.scrollTop;
        var lines = data.lines || [];
        stepStartList = data.step_starts || stepStartList;
        var firstDiv = well.querySelector('.log-divider');
        var firstLine = well.querySelector('.log-line');
        if (edge && edge.parentNode) { edge.parentNode.removeChild(edge); }
        edge = null;
        var r = rows(lines, data.start);
        // A step that continues from the new page into the old first line
        // keeps one divider, at its start.
        if (lines.length && r.lastKey && r.lastKey === firstKey && firstDiv && firstLine && firstDiv.nextSibling === firstLine) {
            firstDiv.parentNode.removeChild(firstDiv);
        }
        well.insertBefore(r.frag, well.firstChild);
        startIdx = data.start;
        if (lines.length) { firstKey = lineKey(lines[0], data.start); }
        shownCount += lines.length;
        setCount(shownTotal, shownCount);
        updateEdge('');
        applyErrorsOnly();
        well.scrollTop = top + (well.scrollHeight - before);
    }

    // loadEarlier fetches the page before the loaded lines. until, when given,
    // is the index to stop at: pages are fetched until the loaded lines reach it.
    function loadEarlier(until) {
        if (paging || startIdx <= 0) { return Promise.resolve(true); }
        paging = true;
        pageFailed = false;
        stable(function () { updateEdge('loading'); });
        var step = function () {
            var limit = LIMIT;
            if (until !== undefined && startIdx - until < LIMIT) { limit = startIdx - until; }
            return fetchPage(startIdx, limit).then(function (data) {
                prepend(data);
                if (until !== undefined && startIdx > until && data.lines && data.lines.length) {
                    stable(function () { updateEdge('loading'); });
                    return step();
                }
                return true;
            });
        };
        return step().then(function (ok) {
            paging = false;
            return ok;
        }, function () {
            paging = false;
            pageFailed = true;
            stable(function () { updateEdge('error'); });
            return false;
        });
    }

    function onScroll() {
        if (loading || paging || pageFailed || startIdx <= 0 || well.hidden) { return; }
        if (well.scrollTop <= NEAR_TOP) { loadEarlier(); }
    }

    function applyErrorsOnly() {
        var only = errBtn && errBtn.getAttribute('aria-pressed') === 'true';
        var shown = 0;
        [].forEach.call(well.querySelectorAll('.log-line'), function (r) {
            r.hidden = only && !r.classList.contains('log-err');
            if (!r.hidden) { shown++; }
        });
        if (emptyMsg && emptyMsg.parentNode) { emptyMsg.parentNode.removeChild(emptyMsg); }
        emptyMsg = null;
        if (only && !shown && well.querySelector('.log-line')) {
            emptyMsg = el('div', 'log-empty', 'No failed lines');
            emptyMsg.setAttribute('role', 'status');
            well.appendChild(emptyMsg);
        }
    }

    function load() {
        loading = true;
        setState('loading');
        var url = panels.logs.getAttribute('data-api') + '?limit=' + LIMIT;
        fetch(url, { headers: { Accept: 'application/json' } }).then(function (r) {
            if (!r.ok) { throw new Error('status ' + r.status); }
            return r.json();
        }).then(function (data) {
            loading = false;
            loaded = true;
            if (!data.lines || !data.lines.length) {
                countEl.textContent = '0 lines';
                setState('empty');
                return;
            }
            setState('');
            paging = false;
            pageFailed = false;
            render(data);
            jumpFromHash();
        }).catch(function () {
            loading = false;
            countEl.textContent = '';
            setState('error');
        });
    }

    function note(text) {
        if (!noteEl) { return; }
        noteEl.textContent = text;
        noteEl.hidden = !text;
    }

    function dividerFor(btn) {
        return [].filter.call(well.querySelectorAll('.log-divider'), function (d) {
            return d.getAttribute('data-step') === btn.getAttribute('data-name') && d.getAttribute('data-nth') === btn.getAttribute('data-nth');
        })[0];
    }

    // startIndexOf is the index in the whole log of the first line of the
    // btn's try, from the logs response's step_starts; -1 when it has none.
    function startIndexOf(btn) {
        var nth = Number(btn.getAttribute('data-nth')) || 1;
        var same = stepStartList.filter(function (s) { return s.name === btn.getAttribute('data-name'); });
        return same[nth - 1] ? same[nth - 1].index : -1;
    }

    function land(btn, div, updateHash, id) {
        note('');
        sidebar().forEach(function (b) { b.removeAttribute('aria-current'); });
        btn.setAttribute('aria-current', 'true');
        if (div.scrollIntoView) { div.scrollIntoView({ block: 'start' }); }
        if (updateHash && window.history && history.replaceState) {
            var u = new URL(window.location.href);
            u.hash = 'step=' + encodeURIComponent(id);
            history.replaceState(null, '', u.toString());
        }
    }

    function jump(id, updateHash) {
        var btn = sidebar().filter(function (b) { return b.getAttribute('data-log-step') === id; })[0];
        if (!btn) { return false; }
        var div = dividerFor(btn);
        var at = startIndexOf(btn);
        // The first loaded line carries a divider even when its step began
        // earlier, so a step is only in the loaded lines when it started there.
        var older = at >= 0 && at < startIdx;
        if (div && !older) { land(btn, div, updateHash, id); return true; }
        if (!older || paging) {
            if (div) { land(btn, div, updateHash, id); return true; }
            note('Try ' + btn.getAttribute('data-nth') + ' of ' + btn.getAttribute('data-name') + ' is not in the loaded lines.');
            return false;
        }
        // The step is older than the loaded lines: load back to its first line.
        btn.setAttribute('aria-busy', 'true');
        var spin = el('span', 'logs-spin');
        spin.setAttribute('role', 'status');
        spin.setAttribute('aria-label', 'Loading');
        btn.appendChild(spin);
        loadEarlier(at).then(function (ok) {
            btn.removeAttribute('aria-busy');
            if (spin.parentNode) { spin.parentNode.removeChild(spin); }
            var d = ok ? dividerFor(btn) : null;
            if (d) { land(btn, d, updateHash, id); }
            else { note('Could not load the lines before ' + btn.getAttribute('data-name') + '.'); }
        });
        return true;
    }

    function jumpFromHash() {
        var m = /^#step=(.*)$/.exec(window.location.hash || '');
        if (!m) { return; }
        var id;
        try { id = decodeURIComponent(m[1]); } catch (e) { return; }
        jump(id, false);
    }

    panels.logs.addEventListener('click', function (e) {
        var t = e.target;
        if (!t.closest) { return; }
        var step = t.closest('[data-log-step]');
        if (step) { jump(step.getAttribute('data-log-step'), true); return; }
        if (t.closest('[data-retry]')) { loadEarlier(); return; }
        var tog = t.closest('[data-follow], [data-errors]');
        if (tog) {
            tog.setAttribute('aria-pressed', tog.getAttribute('aria-pressed') === 'true' ? 'false' : 'true');
            if (tog === errBtn) { applyErrorsOnly(); }
            return;
        }
        if (t.closest('[data-logcopy]')) {
            var u = new URL(window.location.href);
            u.searchParams.set('tab', 'logs');
            var url = u.toString();
            if (navigator.clipboard && navigator.clipboard.writeText) {
                navigator.clipboard.writeText(url).catch(function () { window.prompt('Copy this link', url); });
            } else {
                window.prompt('Copy this link', url);
            }
        }
    });

    well.addEventListener('scroll', onScroll);
    show(currentTab());
})();
