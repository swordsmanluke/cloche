// Run page: the Steps | Logs tab switcher and the static Logs view. The Logs
// tab reads the last 100 lines of GET /api/attempts/{id}/logs and shows them
// interleaved, system lines and step output, with a step sidebar to jump to a
// step. Older-page loading and follow mode are later slices.
(function () {
    var LIMIT = 100;
    var TAG_MAX = 12;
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

    function render(data) {
        well.textContent = '';
        var lines = data.lines || [];
        var startList = data.step_starts || [];
        var prev = '';
        lines.forEach(function (l, i) {
            var name = l.step_name || '';
            // Which run of this step name this line belongs to: its starts up to here.
            var idx = data.start + i;
            var nth = name ? Math.max(1, startList.filter(function (s) { return s.name === name && s.index <= idx; }).length) : 0;
            var key = name + '\u0000' + nth;
            if (name && key !== prev) {
                var side = sideFor(name, nth);
                var when = side && side.getAttribute('data-started') && side.getAttribute('data-started') !== '\u2014'
                    ? side.getAttribute('data-started') : clock(l.timestamp);
                var d = el('div', 'log-divider hue-' + hueFor(name), name + ' \u00b7 started ' + when);
                d.setAttribute('role', 'separator');
                d.setAttribute('data-step', name);
                d.setAttribute('data-nth', String(nth));
                well.appendChild(d);
                prev = key;
            }
            var sys = l.type === 'status';
            var row = el('div', 'log-line ' + (sys ? 'log-sys' : 'hue-' + hueFor(name)));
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
            well.appendChild(row);
        });
        var total = data.total === undefined ? lines.length : data.total;
        countEl.textContent = total.toLocaleString('en-US') + ' lines' + (total > lines.length ? ' \u00b7 showing last ' + lines.length : '');
        applyErrorsOnly();
    }

    function applyErrorsOnly() {
        var only = errBtn && errBtn.getAttribute('aria-pressed') === 'true';
        [].forEach.call(well.querySelectorAll('.log-line'), function (r) {
            r.hidden = only && !r.classList.contains('log-err');
        });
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

    function jump(id, updateHash) {
        var btn = sidebar().filter(function (b) { return b.getAttribute('data-log-step') === id; })[0];
        if (!btn) { return false; }
        var div = [].filter.call(well.querySelectorAll('.log-divider'), function (d) {
            return d.getAttribute('data-step') === btn.getAttribute('data-name') && d.getAttribute('data-nth') === btn.getAttribute('data-nth');
        })[0];
        if (!div) {
            note('Try ' + btn.getAttribute('data-nth') + ' of ' + btn.getAttribute('data-name') + ' is not in the loaded lines.');
            return false;
        }
        note('');
        sidebar().forEach(function (b) { b.removeAttribute('aria-current'); });
        btn.setAttribute('aria-current', 'true');
        if (div.scrollIntoView) { div.scrollIntoView({ block: 'start' }); }
        if (updateHash && window.history && history.replaceState) {
            var u = new URL(window.location.href);
            u.hash = 'step=' + encodeURIComponent(id);
            history.replaceState(null, '', u.toString());
        }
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

    show(currentTab());
})();
