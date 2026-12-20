// Mail pages: replaces the list fragments (mailbox cards, message list, batch
// list) and the header's Mail count from /mail-live/... every few seconds, so
// new mail shows without a reload. Only these containers are swapped; the open
// message or batch, reply boxes and forms are never touched. A failed poll
// keeps what is on screen and tries again. Fetching a fragment reads only.
(function () {
    'use strict';

    var INTERVAL = 5000;

    var LISTS = ['mail-cards', 'mailbox-list', 'qa-list'];

    // The list containers on this page, each carrying its fragment URL in
    // data-live (and the open item in data-open, so the fragment marks it).
    // The header count is refreshed along with them, only on pages that have a
    // list: New mail and New mailbox pages make no request at all.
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
        var nav = document.getElementById('mail-nav-count');
        if (out.length && nav) out.push({ id: 'mail-nav-count', url: nav.getAttribute('data-live') });
        return out;
    }

    if (!targets().length) return;

    function swap(id, html) {
        var cur = document.getElementById(id);
        if (!cur) return;
        var top = cur.scrollTop;
        var active = document.activeElement;
        var focusHref = active && cur.contains(active) && active.getAttribute ? active.getAttribute('href') : null;
        cur.outerHTML = html;
        var next = document.getElementById(id);
        if (!next) return;
        next.scrollTop = top;
        if (focusHref) {
            var links = next.querySelectorAll('a');
            for (var i = 0; i < links.length; i++) {
                if (links[i].getAttribute('href') === focusHref) { links[i].focus(); break; }
            }
        }
    }

    function refresh(t) {
        return fetch(t.url).then(function (res) {
            if (!res.ok) throw new Error('HTTP ' + res.status);
            return res.text();
        }).then(function (html) { swap(t.id, html); });
    }

    function poll() {
        setTimeout(function () {
            Promise.all(targets().map(function (t) {
                return refresh(t).catch(function () {});
            })).then(poll, poll);
        }, INTERVAL);
    }
    poll();
})();
