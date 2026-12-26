// Every page: replaces the header's Mail count, and on the Mail pages the list
// fragments (mailbox cards, message list, batch list), the open thread and the
// open batch's state line, from /mail-live/... as soon as mail changes, so
// new mail shows without a reload. The daemon says when: the page
// holds one event stream (/mail-live/events) and fetches its fragments on
// every "mail" event, and on "ready", which the stream sends each time it
// connects, so nothing sent while it was down is missed. The stream is closed
// while the tab is hidden and reopened (with a fetch) when it shows again.
// Without a stream (no EventSource, or the daemon refuses it) the page polls
// every few seconds instead, on the pages that have a list. Only these
// containers are swapped; reply boxes and answer forms are never touched, so
// what is typed in them stays. A container that carries data-rev is swapped
// only when the fetched one has another data-rev, so an unchanged thread keeps
// its playing media. A failed fetch keeps what is on screen. Fetching a
// fragment reads only.
(function () {
    'use strict';

    var INTERVAL = 5000;             // polling, when there is no stream
    var EVENTS = '/mail-live/events';

    var LISTS = ['mail-cards', 'mailbox-list', 'qa-list', 'mail-thread', 'qa-live-state'];

    // The list containers on this page, each carrying its fragment URL in
    // data-live (and the open item in data-open, so the fragment marks it).
    // The header count is refreshed along with them, and alone on every other
    // page.
    var hasLists = false;
    function targets() {
        var out = [];
        LISTS.forEach(function (id) {
            var el = document.getElementById(id);
            if (!el) return;
            var url = el.getAttribute('data-live');
            var open = el.getAttribute('data-open');
            if (open) url += '?open=' + encodeURIComponent(open);
            out.push({ id: id, url: url });
        });
        hasLists = out.length > 0;
        var nav = document.getElementById('mail-nav-count');
        if (nav) out.push({ id: 'mail-nav-count', url: nav.getAttribute('data-live') });
        return out;
    }

    if (!targets().length) return;

    function swap(id, html) {
        var cur = document.getElementById(id);
        if (!cur) return;
        var rev = cur.getAttribute('data-rev');
        if (rev !== null) {
            var m = /\sdata-rev="([^"]*)"/.exec(html);
            if (m && m[1] === rev) return;
        }
        var top = cur.scrollTop;
        var active = document.activeElement;
        var focusHref = active && cur.contains(active) && active.getAttribute ? active.getAttribute('href') : null;
        cur.outerHTML = html;
        var next = document.getElementById(id);
        if (!next) return;
        if (id === 'mail-thread') threadChanged(next);
        next.scrollTop = top;
        if (focusHref) {
            var links = next.querySelectorAll('a');
            for (var i = 0; i < links.length; i++) {
                if (links[i].getAttribute('href') === focusHref) { links[i].focus(); break; }
            }
        }
    }

    // A thread that gained a message: the reply box now answers the thread's
    // new last message, and says whether that one expects a reply. The box
    // itself, and the text in it, are not touched. Scripts that lay out the
    // thread's attachments run again on resize.
    function threadChanged(thread) {
        var form = document.querySelector('form.mail-reply');
        var action = thread.getAttribute('data-reply-action');
        if (form && action) form.setAttribute('action', action);
        var pill = document.getElementById('mail-reply-expects');
        if (pill) {
            var expects = thread.getAttribute('data-expects') === 'true';
            pill.hidden = !expects;
            pill.textContent = expects ? 'expects a reply' : '';
        }
        window.dispatchEvent(new window.Event('resize'));
    }

    function refresh(t) {
        return fetch(t.url).then(function (res) {
            if (!res.ok) throw new Error('HTTP ' + res.status);
            return res.text();
        }).then(function (html) { swap(t.id, html); });
    }

    // One refresh at a time. A change that arrives while one is running asks
    // for one more afterwards, so the last state always ends up on screen
    // without requests piling up.
    var running = false, again = false;
    function refreshAll() {
        if (running) { again = true; return Promise.resolve(); }
        running = true;
        return Promise.all(targets().map(function (t) {
            return refresh(t).catch(function () {});
        })).then(function () {
            running = false;
            if (again) { again = false; return refreshAll(); }
        });
    }

    var polling = false;
    function poll() {
        polling = true;
        setTimeout(function () { refreshAll().then(poll, poll); }, INTERVAL);
    }

    var es = null;
    function connect() {
        if (es || polling || document.hidden) return;
        es = new EventSource(EVENTS);
        es.addEventListener('ready', refreshAll);
        es.addEventListener('mail', refreshAll);
        es.onerror = function () {
            // CONNECTING: the browser is reconnecting by itself, and "ready"
            // follows. CLOSED: the daemon refused the stream; poll instead.
            if (es && es.readyState === 2) { es = null; if (hasLists) poll(); else polling = true; }
        };
    }

    // Without a stream only a page with a list polls: the header count alone
    // is not worth a request every few seconds on every page.
    if (typeof EventSource === 'undefined') { if (hasLists) poll(); return; }
    document.addEventListener('visibilitychange', function () {
        if (document.hidden) {
            if (es) { es.close(); es = null; }
        } else {
            connect();
        }
    });
    connect();
})();
