// Run page: selecting a step row switches the detail panel, the Input / Output /
// System log buttons toggle with aria-pressed, Jump to first failure scrolls to
// the first failed output line, Copy link copies a URL that selects the step.
(function () {
    function $all(root, sel) { return Array.prototype.slice.call(root.querySelectorAll(sel)); }

    function selectStep(id, push) {
        var found = false;
        $all(document, '.run-step[data-step]').forEach(function (row) {
            var on = row.getAttribute('data-step') === id;
            found = found || on;
            row.classList.toggle('row-sel', on);
            if (on) { row.setAttribute('aria-current', 'step'); } else { row.removeAttribute('aria-current'); }
        });
        if (!found) { return false; }
        var missing = document.getElementById('step-missing');
        if (missing) { missing.hidden = true; }
        $all(document, '.run-detail-pane').forEach(function (p) {
            p.hidden = p.getAttribute('data-step') !== id;
        });
        if (push && window.history && history.replaceState) {
            var u = new URL(window.location.href);
            u.searchParams.set('step', id);
            history.replaceState(null, '', u.toString());
        }
        return true;
    }

    function showTab(pane, name) {
        $all(pane, '[data-tab]').forEach(function (b) {
            b.setAttribute('aria-pressed', b.getAttribute('data-tab') === name ? 'true' : 'false');
        });
        $all(pane, '[data-pane]').forEach(function (p) { p.hidden = p.getAttribute('data-pane') !== name; });
    }

    document.addEventListener('click', function (e) {
        var t = e.target;
        if (!t.closest) { return; }
        var row = t.closest('.run-step[data-step]');
        if (row) {
            if (selectStep(row.getAttribute('data-step'), true)) { e.preventDefault(); }
            return;
        }
        var pane = t.closest('.run-detail-pane');
        if (!pane) { return; }
        var tab = t.closest('[data-tab]');
        if (tab) { showTab(pane, tab.getAttribute('data-tab')); return; }
        if (t.closest('[data-jump]')) {
            var first = pane.querySelector('[data-pane="output"] .run-line-fail');
            if (first && first.scrollIntoView) { first.scrollIntoView({ block: 'center' }); }
            return;
        }
        var copy = t.closest('[data-copy]');
        if (copy) {
            var url = new URL(pane.getAttribute('data-url'), window.location.href).toString();
            var done = function () { copy.textContent = 'Link copied'; };
            if (navigator.clipboard && navigator.clipboard.writeText) {
                navigator.clipboard.writeText(url).then(done, function () { window.prompt('Copy this link', url); });
            } else {
                window.prompt('Copy this link', url);
            }
        }
    });
    // Stop: asks first, POSTs to the run stop endpoint (the Task page's Stop
    // uses the same one), then refreshes the header, banner, facts and
    // Attempts table in place. A failure goes in the banner under the header.
    var stopStatus = document.getElementById('run-action-status');

    function showStopError(detail) {
        if (!stopStatus) { return; }
        stopStatus.textContent = 'Stop did not work. The attempt may still be running. Reload the page to see its state, then try again.' +
            (detail ? ' Detail: ' + detail : '');
        stopStatus.hidden = false;
        stopStatus.setAttribute('tabindex', '-1');
        stopStatus.focus();
    }

    function refreshInPlace() {
        return fetch(window.location.href).then(function (r) {
            if (!r.ok) { throw new Error('status ' + r.status); }
            return r.text();
        }).then(function (text) {
            var next = new DOMParser().parseFromString(text, 'text/html');
            ['.page-head .task-actions', '.task-banner[role="status"]', '.task-facts', 'section[aria-labelledby="att-title"] .panel'].forEach(function (sel) {
                var cur = document.querySelector(sel), fresh = next.querySelector(sel);
                if (cur && fresh) { cur.replaceWith(fresh); }
            });
            if (stopStatus) { stopStatus.hidden = true; stopStatus.textContent = ''; }
            return next;
        });
    }

    // The Logs tab calls this when its attempt ends, to drop Stop and show the
    // outcome; it gets the fresh page back.
    window.clochRunRefresh = refreshInPlace;

    function stop(btn) {
        if (btn.dataset.confirm && !window.confirm(btn.dataset.confirm)) { return; }
        btn.disabled = true;
        fetch(btn.dataset.stopUrl, { method: 'POST' }).then(function (r) {
            return r.json().catch(function () { return {}; }).then(function (body) {
                if (!r.ok) { btn.disabled = false; showStopError(body.hint || body.error); return; }
                return refreshInPlace().catch(function () { window.location.reload(); });
            });
        }).catch(function (e) {
            btn.disabled = false;
            showStopError(String(e));
        });
    }

    document.addEventListener('click', function (e) {
        var btn = e.target.closest && e.target.closest('.task-actions [data-action="stop"]');
        if (btn && !btn.disabled) { stop(btn); }
    });
})();
