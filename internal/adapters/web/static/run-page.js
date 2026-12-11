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
})();
