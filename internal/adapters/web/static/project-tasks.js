// Live updates for the Status page and a project's Tasks tab (/{project}).
//
// One mechanism serves both pages. Every few seconds, while the tab is
// visible, the page asks the server for itself (the same HTML request the
// Tasks tab's loading state has always used) and morphs the Needs attention
// and Running sections in place: rows are matched by what names them (see
// keyOf), so nodes, focus and scroll position survive. Recent is refreshed
// through its own API by StatusRecentState.refresh(). In step and Elapsed
// keep counting between updates from the seconds in #live-ticks. A hidden tab
// stops both the polling and the ticking and catches up when shown again.
//
// The Tasks tab's other states are unchanged: while the server reports
// "loading" the page asks again until the data has arrived, then reloads;
// Try again does the same from the error state. When the tab moves between
// states after loading (for example "empty" to "ready") it reloads, since
// the sections it needs are not on the page. Without this script the
// states are plain links.
(function (root, factory) {
    if (typeof module === 'object' && module.exports) module.exports = factory;
    else factory(root);
})(typeof self !== 'undefined' ? self : this, function (win) {
    'use strict';

    var RETRY_MS = 2000;   // the loading state's retry
    var REFRESH_MS = 3000; // live refresh cadence
    var TICK_MS = 1000;

    var doc = win.document;

    // ---- elapsed ticking ----

    function pad(n) { return (n < 10 ? '0' : '') + n; }

    // "45s", "2m 05s", "1h 05m": the Recent table's duration format.
    function formatTick(sec) {
        sec = Math.max(0, Math.floor(sec));
        if (sec < 60) return sec + 's';
        var m = Math.floor(sec / 60);
        if (m < 60) return m + 'm ' + pad(sec % 60) + 's';
        return Math.floor(m / 60) + 'h ' + pad(m % 60) + 'm';
    }

    // The Running rows' In step and Elapsed cells (the fourth and fifth, in the
    // table header's order) count on from the seconds the server rendered into
    // #live-ticks, one <i> per row, matched by the task link.
    var RUNNING = 'section[aria-labelledby="running-title"]';
    var ticks = new WeakMap(); // cell -> {base, at}

    function rowHref(row) {
        var a = row.querySelector('a.status-title');
        return a ? a.getAttribute('href') : '';
    }

    function tickAll() {
        var now = win.Date.now(), secs = {};
        var marks = doc.querySelectorAll('#live-ticks i');
        // Rows sharing a link take the marks sharing it in order.
        for (var m = 0; m < marks.length; m++) {
            var h = marks[m].getAttribute('data-href');
            (secs[h] = secs[h] || []).push(marks[m]);
        }
        var seen = {};
        var rows = doc.querySelectorAll(RUNNING + ' .status-row:not(.status-head)');
        for (var i = 0; i < rows.length; i++) {
            var href = rowHref(rows[i]), n = seen[href] = (seen[href] || 0) + 1;
            var mark = (secs[href] || [])[n - 1];
            if (!mark) continue;
            [['data-in-step', 3], ['data-elapsed', 4]].forEach(function (spec) {
                var el = rows[i].children[spec[1]], base = Number(mark.getAttribute(spec[0]));
                if (!el || isNaN(base)) return;
                var rec = ticks.get(el);
                if (!rec || rec.base !== base) { rec = { base: base, at: now }; ticks.set(el, rec); }
                var text = formatTick(base + (now - rec.at) / 1000);
                if (el.textContent !== text) el.textContent = text;
            });
        }
    }

    // ---- in-place morph ----

    // A row is matched by what names it: a running row by its task link and
    // Cancel target (run id), a queued row by its Cancel target, a Needs
    // attention row by kind and title. data-key overrides. A row with nothing
    // to name it has no key, and keys that are not unique among their siblings
    // are dropped by morphChildren: such rows are matched by position.
    function keyOf(node) {
        if (node.nodeType !== 1) return null;
        var k = node.getAttribute('data-key');
        if (k) return k;
        var cl = node.classList, q;
        if (cl.contains('status-row') && !cl.contains('status-head')) {
            var href = rowHref(node), c = node.querySelector('[data-cancel-target]');
            var target = c ? c.getAttribute('data-cancel-target') : '';
            return href || target ? 'run:' + href + '|' + target : null;
        }
        if (cl.contains('status-queued') && (q = node.querySelector('[data-cancel-target]'))) return 'queued:' + q.getAttribute('data-cancel-target');
        if (cl.contains('attn-row') && (q = node.querySelector('.attn-title'))) return 'attn:' + node.getAttribute('data-kind') + ':' + q.textContent;
        return null;
    }

    function syncAttrs(o, n) {
        var i, a;
        // A button the page disabled while its request is in flight
        // (data-inflight, set by status.js) is not the server's to re-enable.
        var held = o.hasAttribute('data-inflight');
        function skip(name) { return held && (name === 'disabled' || name === 'data-inflight'); }
        for (i = o.attributes.length - 1; i >= 0; i--) {
            a = o.attributes[i];
            if (!n.hasAttribute(a.name) && !skip(a.name)) o.removeAttribute(a.name);
        }
        for (i = 0; i < n.attributes.length; i++) {
            a = n.attributes[i];
            if (skip(a.name)) continue;
            if (o.getAttribute(a.name) !== a.value) o.setAttribute(a.name, a.value);
        }
    }

    // morph makes o look like n, touching only what differs. The Needs
    // attention row's form and message hold client state (an open form, a
    // status message) and are left alone, as is anything marked data-live-skip.
    function morph(o, n) {
        if (o.nodeType !== n.nodeType || o.nodeName !== n.nodeName) {
            o.parentNode.replaceChild(doc.importNode(n, true), o);
            return;
        }
        if (o.nodeType !== 1) {
            if (o.nodeValue !== n.nodeValue) o.nodeValue = n.nodeValue;
            return;
        }
        if (o.hasAttribute('data-live-skip') || o.classList.contains('attn-form') || o.classList.contains('attn-msg')) return;
        syncAttrs(o, n);
        morphChildren(o, n);
    }

    function morphChildren(o, n) {
        var old = Array.prototype.slice.call(o.childNodes), keyed = {}, unkeyed = [], u = 0;
        var fresh = Array.prototype.slice.call(n.childNodes);
        // A key seen more than once on either side names nothing: those rows
        // are matched by position, like rows without a key.
        var oldCount = {}, newCount = {};
        function tally(count) { return function (c) { var k = keyOf(c); if (k) count[k] = (count[k] || 0) + 1; }; }
        old.forEach(tally(oldCount));
        fresh.forEach(tally(newCount));
        function uniqueKey(c) { var k = keyOf(c); return k && (oldCount[k] || 0) <= 1 && (newCount[k] || 0) <= 1 ? k : null; }
        old.forEach(function (c) {
            var k = uniqueKey(c);
            if (k) keyed[k] = c; else unkeyed.push(c);
        });
        // Rows that are gone leave first, so the rows that stay are not moved
        // (moving a node drops its focus).
        var wanted = {};
        fresh.forEach(function (nc) { var k = uniqueKey(nc); if (k) wanted[k] = true; });
        Object.keys(keyed).forEach(function (k) { if (!wanted[k]) { o.removeChild(keyed[k]); delete keyed[k]; } });
        fresh.forEach(function (nc, i) {
            var k = uniqueKey(nc), match = null;
            if (k) { match = keyed[k] || null; delete keyed[k]; }
            else { while (u < unkeyed.length && unkeyed[u].parentNode !== o) u++; match = unkeyed[u++] || null; }
            var ref = o.childNodes[i] || null;
            if (match) {
                if (match !== ref) o.insertBefore(match, ref);
                morph(match, nc);
            } else {
                o.insertBefore(doc.importNode(nc, true), ref);
            }
        });
        while (o.childNodes.length > fresh.length) o.removeChild(o.lastChild);
    }

    // ---- live refresh ----

    var REGIONS = {
        attention: 'section[aria-labelledby="attn-title"]',
        running: 'section[aria-labelledby="running-title"]',
    };

    function liveRegion(d, name) { return d.querySelector(REGIONS[name]); }

    // applyPage morphs the live sections of the freshly fetched page into
    // this one. Returns false when the page cannot be updated in place.
    function applyPage(next) {
        var area = doc.getElementById('tasks-live'), nextArea = next.getElementById('tasks-live');
        if (area) {
            if (!nextArea || nextArea.getAttribute('data-state') !== area.getAttribute('data-state')) return false;
            if (area.getAttribute('data-state') !== 'ready') return true;
        }
        var ticksNow = doc.getElementById('live-ticks'), ticksNext = next.getElementById('live-ticks');
        if (ticksNow && ticksNext) morph(ticksNow, ticksNext);
        ['attention', 'running'].forEach(function (name) {
            var o = liveRegion(doc, name), n = liveRegion(next, name);
            if (o && n) morph(o, n);
            else if (o) o.parentNode.removeChild(o);
            else if (n) {
                // Needs attention only has a section while it has rows; it sits above Running.
                var before = name === 'attention' ? liveRegion(doc, 'running') : null;
                if (before) before.parentNode.insertBefore(doc.importNode(n, true), before);
            }
        });
        return true;
    }

    var timer = null, tickTimer = null, inflight = false, controller = null, epoch = 0;

    function visible() { return doc.visibilityState !== 'hidden' && !doc.hidden; }

    function refreshRecent() {
        var r = win.StatusRecentState;
        if (r && typeof r.refresh === 'function') r.refresh();
    }

    function refresh() {
        if (inflight || !visible()) return Promise.resolve();
        inflight = true;
        var mine = epoch;
        controller = typeof win.AbortController === 'function' ? new win.AbortController() : null;
        var opts = { headers: { Accept: 'text/html' } };
        if (controller) opts.signal = controller.signal;
        return win.fetch(win.location.pathname + win.location.search, opts).then(function (res) {
            if (!res.ok) throw new Error('HTTP ' + res.status);
            return res.text();
        }).then(function (html) {
            if (mine !== epoch) return;
            var next = new win.DOMParser().parseFromString(html, 'text/html');
            if (!applyPage(next)) { win.location.reload(); return; }
            tickAll();
            refreshRecent();
        }).catch(function () { /* keep what is shown; the next cycle tries again */ }).then(function () {
            if (mine !== epoch) return; // stopped or restarted meanwhile: the new cycle owns the state
            inflight = false;
            controller = null;
            schedule();
        });
    }

    function schedule() {
        win.clearTimeout(timer);
        timer = visible() ? win.setTimeout(refresh, REFRESH_MS) : null;
    }

    function tickLoop() {
        win.clearTimeout(tickTimer);
        tickAll();
        tickTimer = visible() ? win.setTimeout(tickLoop, TICK_MS) : null;
    }

    function stop() {
        epoch++;
        win.clearTimeout(timer);
        win.clearTimeout(tickTimer);
        timer = tickTimer = null;
        if (controller) controller.abort();
        inflight = false;
    }

    function startLive() {
        tickLoop();
        schedule();
        doc.addEventListener('visibilitychange', function () {
            if (!visible()) { stop(); return; }
            // Shown again: fetch the current state now, then resume.
            stop();
            tickLoop();
            refresh();
        });
    }

    // ---- Tasks tab loading and error states ----

    var live = doc.getElementById('tasks-live');

    function showError() {
        live.setAttribute('data-state', 'error');
        live.textContent = '';
        var panel = doc.createElement('div');
        panel.className = 'panel status-empty';
        panel.setAttribute('role', 'alert');
        var p = doc.createElement('p');
        var b = doc.createElement('strong');
        b.textContent = 'Could not load tasks';
        p.appendChild(b);
        var q = doc.createElement('p');
        var a = doc.createElement('a');
        a.className = 'btn';
        a.id = 'tasks-retry';
        a.href = win.location.pathname;
        a.textContent = 'Try again';
        a.addEventListener('click', onRetry);
        q.appendChild(a);
        panel.appendChild(p);
        panel.appendChild(q);
        live.appendChild(panel);
    }

    // Fetches the page; reloads once its live area has left "loading".
    function poll() {
        win.fetch(win.location.pathname + win.location.search, { headers: { Accept: 'text/html' } }).then(function (res) {
            if (!res.ok) throw new Error('HTTP ' + res.status);
            return res.text();
        }).then(function (html) {
            var m = /id="tasks-live" data-state="(\w+)"/.exec(html);
            if (m && m[1] === 'loading') win.setTimeout(poll, RETRY_MS);
            else win.location.reload();
        }).catch(showError);
    }

    function onRetry(e) {
        e.preventDefault();
        poll();
    }

    var api = { morph: morph, formatTick: formatTick };
    if (live && live.getAttribute('data-state') === 'loading') {
        win.setTimeout(poll, RETRY_MS);
        return api;
    }
    var retry = doc.getElementById('tasks-retry');
    if (retry) retry.addEventListener('click', onRetry);
    if (live && live.getAttribute('data-state') === 'error') return api;
    if (doc.getElementById('live-ticks') || (live && live.getAttribute('data-state') === 'empty')) startLive();
    return api;
});
