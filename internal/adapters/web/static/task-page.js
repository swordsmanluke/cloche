// Task page actions: Stop, Run once, Release claim and Close in tracker call the
// daemon's task API, then reload so the page shows the new state. Destructive
// actions ask first. A failure is shown with what to do next.
(function () {
    var script = document.currentScript;
    var base = '/api/projects/' + encodeURIComponent(script.dataset.project) +
        '/tasks/' + encodeURIComponent(script.dataset.task) + '/';
    var status = document.getElementById('task-action-status');

    var recovery = {
        'stop': 'The attempt may still be running. Reload the page to see its state, then try again.',
        'run-once': 'Nothing was started. Check that the workflow name exists in this project, then try again.',
        'release': 'The claim is unchanged. Reload the page to see the current state, then try again.',
        'close': 'The task is still open in the tracker. Close it in the tracker directly, or try again.'
    };

    function show(text) {
        status.textContent = text;
        status.hidden = false;
        status.focus && status.setAttribute('tabindex', '-1');
        status.focus();
    }

    function fail(key, label, detail) {
        show(label + ' did not work. ' + recovery[key] + (detail ? ' Detail: ' + detail : ''));
    }

    function send(btn) {
        var key = btn.dataset.action, label = btn.textContent;
        var opts = { method: 'POST' };
        if (key === 'run-once') {
            var wf = window.prompt('Workflow to run once for this task:', btn.dataset.workflow || '');
            if (!wf) return;
            opts.headers = { 'Content-Type': 'application/json' };
            opts.body = JSON.stringify({ workflow: wf });
        } else if (btn.dataset.confirm && !window.confirm(btn.dataset.confirm)) {
            return;
        }
        btn.disabled = true;
        fetch(btn.dataset.stopUrl || (base + key), opts).then(function (r) {
            return r.json().catch(function () { return {}; }).then(function (body) {
                if (!r.ok) { btn.disabled = false; fail(key, label, body.hint || body.error); return; }
                window.location.reload();
            });
        }).catch(function (e) {
            btn.disabled = false;
            fail(key, label, String(e));
        });
    }

    document.querySelectorAll('.task-actions [data-action]').forEach(function (btn) {
        btn.addEventListener('click', function () { if (!btn.disabled) send(btn); });
    });
})();
