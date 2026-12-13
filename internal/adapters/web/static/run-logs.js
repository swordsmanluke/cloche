// Run page: the Steps | Logs tab switcher and the static Logs view. The Logs
// tab reads the last 100 lines of GET /api/attempts/{id}/logs and shows them
// interleaved, system lines and step output, with a step sidebar to jump to a
// step. Scrolling within 300px of the top prefetches the previous 100 lines
// without moving the viewport, and a jump to a step older than the loaded
// lines loads every page back to that step's start index.
//
// A running attempt opens in follow mode: the tail stays pinned while lines and
// steps arrive on GET /api/attempts/{id}/stream. Scrolling away turns Follow
// off and counts the lines that arrive in a "N new lines" pill. A dropped
// stream shows "Live updates paused" with Reconnect, which refetches the lines
// after the last one shown (?from=) and opens the stream again; the stream
// replays its history on every connection, so lines the page already shows are
// skipped by counting them (a line is its type and content). When the attempt
// ends the stream closes and a final row says how.
(function () {
    var LIMIT = 100;
    var TAG_MAX = 12;
    var NEAR_TOP = 300;
    var NEAR_END = 24;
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
    var pagePromise = null; // resolves (true/false) when the request in flight ends
    var pageEpoch = 0;     // bumped when load() resets paging; stale page responses are dropped
    var pageFailed = false;
    var edge = null;       // the row at the top of the well: loading, retry or start of log
    var emptyMsg = null;   // the "No failed lines" row
    var live = panels.logs.hasAttribute('data-live');
    var following = false;
    var es = null;         // the open EventSource
    var ended = false;     // the attempt finished; nothing more arrives
    var endIdx = 0;        // index after the last loaded line
    var tailKey = '';      // step key of the last loaded line
    var currentStep = '';  // the step lines arriving now belong to
    var newCount = 0;      // lines that arrived while Follow was off
    var followBtn = panels.logs.querySelector('[data-follow]');
    var pill = panels.logs.querySelector('[data-newpill]');
    var banner = panels.logs.querySelector('[data-banner]');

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
    function rows(lines, first, prevKey) {
        var frag = document.createDocumentFragment();
        var prev = prevKey || '';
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
        endIdx = data.start + lines.length;
        tailKey = r.lastKey;
        currentStep = stepStartList.length ? stepStartList[stepStartList.length - 1].name : '';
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
        var epoch = pageEpoch;
        stable(function () { updateEdge('loading'); });
        var step = function () {
            var limit = LIMIT;
            if (until !== undefined && startIdx - until < LIMIT) { limit = startIdx - until; }
            return fetchPage(startIdx, limit).then(function (data) {
                if (epoch !== pageEpoch) { return false; }
                prepend(data);
                if (until !== undefined && startIdx > until && data.lines && data.lines.length) {
                    stable(function () { updateEdge('loading'); });
                    return step();
                }
                return true;
            });
        };
        pagePromise = step().then(function (ok) {
            if (epoch === pageEpoch) { paging = false; }
            return ok;
        }, function () {
            if (epoch !== pageEpoch) { return false; }
            paging = false;
            pageFailed = true;
            stable(function () { updateEdge('error'); });
            return false;
        });
        return pagePromise;
    }

    function atEnd() { return well.scrollHeight - well.scrollTop - well.clientHeight <= NEAR_END; }

    function onScroll() {
        if (following && !atEnd()) { setFollow(false); }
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
                if (live) { connect(); }
                return;
            }
            setState('');
            paging = false;
            pageEpoch++;
            pageFailed = false;
            render(data);
            jumpFromHash();
            if (live) { setFollow(true); connect(); }
        }).catch(function () {
            loading = false;
            countEl.textContent = '';
            setState('error');
        });
    }


    // ---- Follow mode and the live stream ----

    function toEnd() { well.scrollTop = well.scrollHeight; }

    function showPill() {
        if (!pill) { return; }
        pill.hidden = !newCount;
        if (newCount) { pill.textContent = newCount + (newCount === 1 ? ' new line' : ' new lines') + ' ↓'; }
    }

    // setFollow turns pinning on or off; turning it on jumps to the last line
    // and clears the count of lines that arrived meanwhile.
    function setFollow(on) {
        following = on && !ended;
        if (followBtn) { followBtn.setAttribute('aria-pressed', following ? 'true' : 'false'); }
        if (following) {
            newCount = 0;
            showPill();
            toEnd();
        }
    }

    function showBanner(on) { if (banner) { banner.hidden = !on; } }

    function closeStream() {
        if (es) { var s = es; es = null; s.onerror = s.onmessage = null; s.close(); }
    }

    function connect() {
        closeStream();
        if (ended || !panels.logs.getAttribute('data-stream') || typeof EventSource === 'undefined') { return; }
        // pos is the visible-line index of the next replayed message, the
        // numbering the logs API uses. A replay of a long log is tail-limited:
        // its "meta" event says how many leading lines it skipped, so pos
        // starts there. Without a meta event the replay starts at line 0.
        var pos = 0;
        // After a "reset" the stream's window no longer lines up with the API's
        // numbering, so its messages only signal that there is something new
        // and the lines themselves come from the API.
        var aligned = true;
        var src = new EventSource(panels.logs.getAttribute('data-stream'));
        es = src;
        src.onmessage = function (e) {
            if (es !== src) { return; }
            var l;
            try { l = JSON.parse(e.data); } catch (x) { return; }
            if (!aligned) { sync(); return; }
            // Messages before endIdx are lines already shown.
            if (pos++ < endIdx) { return; }
            append([l]);
        };
        src.addEventListener('meta', function (e) {
            if (es !== src) { return; }
            try {
                var m = JSON.parse(e.data);
                if (m && typeof m.skipped === 'number') { pos = m.skipped; }
            } catch (x) { /* keep counting from where we are */ }
        });
        // "live" ends the replay. If it covered fewer lines than the API has
        // shown (the stream spans only the host run), its numbering cannot be
        // compared with the API's, so treat it like a reset: the stream only
        // signals new lines and the API supplies them.
        src.addEventListener('live', function () {
            if (es !== src || !aligned) { return; }
            if (pos < endIdx) { aligned = false; sync(); }
        });
        src.addEventListener('reset', function () {
            if (es !== src) { return; }
            aligned = false;
            sync();
        });
        src.addEventListener('done', function () { if (es === src) { finish(); } });
        src.onerror = function () {
            if (es !== src) { return; }
            closeStream();
            showBanner(true);
        };
    }

    // sync fetches the lines after the last shown one from the logs API and
    // appends them. Calls while a fetch is running are folded into one more.
    var syncing = false, syncAgain = false;
    function sync() {
        if (syncing) { syncAgain = true; return; }
        syncing = true;
        var from = endIdx;
        fetch(panels.logs.getAttribute('data-api') + '?from=' + from, { headers: { Accept: 'application/json' } }).then(function (r) {
            if (!r.ok) { throw new Error('status ' + r.status); }
            return r.json();
        }).then(function (data) {
            if (data.step_starts) { stepStartList = data.step_starts; }
            if (data.total !== undefined) { shownTotal = Math.max(shownTotal, data.total); }
            if (data.start === endIdx && data.lines && data.lines.length) { append(data.lines, true); }
        }).catch(function () { /* the next stream message tries again */ }).then(function () {
            syncing = false;
            if (syncAgain) { syncAgain = false; sync(); }
        });
    }

    // reconnect fetches what was written while the stream was down, from the
    // first index not shown yet, then opens the stream again.
    function reconnect() {
        var url = panels.logs.getAttribute('data-api') + '?from=' + endIdx;
        fetch(url, { headers: { Accept: 'application/json' } }).then(function (r) {
            if (!r.ok) { throw new Error('status ' + r.status); }
            return r.json();
        }).then(function (data) {
            if (data.step_starts) { stepStartList = data.step_starts; }
            if (data.total !== undefined) { shownTotal = Math.max(shownTotal, data.total); }
            if (data.start === endIdx && data.lines && data.lines.length) { append(data.lines, true); }
            showBanner(false);
            connect();
        }, function () { /* the banner stays; Reconnect can be tried again */ });
    }

    // append adds lines that arrived after the last loaded one. fetched lines
    // come with the step list already updated.
    function append(lines, fetched) {
        if (!lines.length || ended) { return; }
        if (well.hidden) { setState(''); countEl.textContent = ''; }
        var wasFollowing = following;
        var first = endIdx;
        lines.forEach(function (l, i) {
            var idx = first + i;
            if (l.type === 'status') {
                var m = /^step_started: (.*)$/.exec(l.content || '');
                if (m) {
                    currentStep = m[1];
                    l.step_name = currentStep;
                    if (!fetched) { stepStartList.push({ name: currentStep, index: idx }); }
                    stepStarted(currentStep, l.timestamp);
                }
                var c = /^step_completed: (.*?) -> (.*)$/.exec(l.content || '');
                if (c) { stepCompleted(c[1], c[2]); }
            }
            if (!l.step_name) { l.step_name = currentStep; }
        });
        var r = rows(lines, first, tailKey);
        tailKey = r.lastKey || tailKey;
        var end = well.querySelector('.log-end');
        well.insertBefore(r.frag, end);
        endIdx += lines.length;
        shownCount += lines.length;
        shownTotal += lines.length;
        setCount(shownTotal, shownCount);
        applyErrorsOnly();
        if (wasFollowing) { toEnd(); }
        else { newCount += lines.length; showPill(); }
    }

    function sideButton(name, nth) {
        return sidebar().filter(function (b) { return b.getAttribute('data-name') === name && b.getAttribute('data-nth') === String(nth); })[0];
    }

    function setPill(btn, text, cls) {
        var p = btn && btn.querySelector('.pill');
        if (!p) { return; }
        p.textContent = text;
        p.className = 'pill ' + cls;
    }

    // stepStarted adds the step to the sidebar, as the running one.
    function stepStarted(name, ts) {
        var nth = stepStartList.filter(function (s) { return s.name === name; }).length || 1;
        sidebar().forEach(function (b) {
            var p = b.querySelector('.pill');
            if (p && p.textContent === 'running' && !(b.getAttribute('data-name') === name && b.getAttribute('data-nth') === String(nth))) {
                setPill(b, 'done', 'p-mute');
            }
        });
        if (sideButton(name, nth)) { return; }
        var nav = panels.logs.querySelector('.logs-side');
        var names = [];
        sidebar().forEach(function (b) { if (names.indexOf(b.getAttribute('data-name')) < 0) { names.push(b.getAttribute('data-name')); } });
        var hue = names.indexOf(name) >= 0 ? hueFor(name) : String(names.length % 6);
        var of = stepStartList.filter(function (s) { return s.name === name; }).length;
        var btn = el('button', 'logs-step hue-' + hue);
        btn.type = 'button';
        btn.setAttribute('data-log-step', nth > 1 ? name + '-' + nth : name);
        btn.setAttribute('data-name', name);
        btn.setAttribute('data-nth', String(nth));
        btn.setAttribute('data-hue', hue);
        btn.setAttribute('data-started', clock(ts));
        btn.appendChild(el('span', 'logs-step-name', of > 1 ? name + ' · try ' + nth : name));
        var meta = el('span', 'logs-step-meta');
        meta.appendChild(el('span', 'pill p-info', 'running'));
        meta.appendChild(document.createTextNode(' '));
        meta.appendChild(el('span', 'mono', ''));
        btn.appendChild(meta);
        nav.appendChild(btn);
    }

    function stepCompleted(name, result) {
        var all = sidebar().filter(function (b) { return b.getAttribute('data-name') === name; });
        var cls = result === 'success' ? 'p-ok' : (result === 'fail' || result === 'error' ? 'p-bad' : (result === 'give-up' ? 'p-warn' : 'p-mute'));
        setPill(all[all.length - 1], result, cls);
    }

    // finish runs when the stream says the attempt is over: Follow turns off,
    // the page header and banner refresh (Stop goes), and a last row in the
    // well says how it ended.
    var FINISH_TRIES = 6, FINISH_RETRY_MS = 500;
    function finish() {
        var wasPinned = following || atEnd();
        closeStream();
        showBanner(false);
        ended = true;
        setFollow(false);
        // The run record may not be terminal yet when the stream says done, or
        // the refetch may fail: try again a few times, a short while apart,
        // until the fetched panel is no longer live and names an outcome.
        var tries = 0;
        function attempt() {
            tries++;
            var refreshed = window.clochRunRefresh ? window.clochRunRefresh() : Promise.reject(new Error('no refresh'));
            return refreshed.then(function (doc) {
                var p = doc.querySelector('[data-logs]');
                return p ? { live: p.hasAttribute('data-live'), word: p.getAttribute('data-end'), where: p.getAttribute('data-end-where'), at: p.getAttribute('data-end-at') } : {};
            }, function () { return {}; }).then(function (o) {
                if ((o.live || !o.word) && tries < FINISH_TRIES) {
                    return new Promise(function (r) { setTimeout(r, FINISH_RETRY_MS); }).then(attempt);
                }
                return o;
            });
        }
        attempt().then(function (o) {
            var text = 'Attempt ' + (o.word || 'ended') + (o.where ? ' at ' + o.where : '') + (o.at ? ' · ' + o.at : '');
            var row = el('div', 'log-end', text);
            row.setAttribute('role', 'status');
            if (well.hidden) { setState(''); }
            well.appendChild(row);
            if (wasPinned) { toEnd(); }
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
        if (older && paging && pagePromise) {
            // A page request is in flight: wait for it, then jump again.
            // A failed request shows its own error row with Retry.
            pagePromise.then(function (ok) { if (ok) { jump(id, updateHash); } });
            return true;
        }
        if (!older) {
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
        if (t.closest('[data-follow]')) { setFollow(!following); return; }
        if (t.closest('[data-newpill]')) { setFollow(true); return; }
        if (t.closest('[data-reconnect]')) { reconnect(); return; }
        var tog = t.closest('[data-errors]');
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
