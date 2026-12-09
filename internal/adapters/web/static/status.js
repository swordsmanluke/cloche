// Status page: Cancel buttons confirm, naming the target, before acting.
(function () {
    'use strict';
    document.addEventListener('click', function (ev) {
        var btn = ev.target.closest && ev.target.closest('[data-cancel-target]');
        if (!btn) return;
        var target = btn.getAttribute('data-cancel-target');
        var kind = btn.getAttribute('data-queued') ? 'queued run' : 'run';
        if (!window.confirm('Cancel ' + kind + ' for ' + target + '?')) return;
        var url = btn.getAttribute('data-stop-url');
        // A row with nothing to cancel (no run id, no task id) does nothing.
        if (!url) return;
        btn.disabled = true;
        fetch(url, { method: 'POST' }).then(function (res) {
            if (!res.ok) throw new Error('HTTP ' + res.status);
            window.location.reload();
        }).catch(function (err) {
            btn.disabled = false;
            window.alert('Could not cancel ' + target + ': ' + err.message);
        });
    });
})();
