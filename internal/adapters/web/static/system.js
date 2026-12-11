// System page: progressive enhancement of the Projects table. Without this
// script the idle toggle and the loop buttons work as plain form posts.
(function () {
    'use strict';

    var toggle = document.getElementById('sys-idle-toggle');
    if (toggle) {
        toggle.closest('form').addEventListener('submit', function (e) {
            e.preventDefault();
            var open = toggle.getAttribute('aria-expanded') !== 'true';
            var n = toggle.getAttribute('data-idle-count');
            toggle.setAttribute('aria-expanded', open ? 'true' : 'false');
            toggle.textContent = (open ? 'Hide ' : 'Show ') + n + ' idle projects';
            document.querySelectorAll('.sys-project[data-idle="true"]').forEach(function (row) {
                row.hidden = !open;
            });
        });
    }

    var errorBox = document.getElementById('sys-error');
    function showError(msg) {
        errorBox.textContent = msg;
        errorBox.hidden = !msg;
    }

    document.querySelectorAll('[data-loop-form]').forEach(function (form) {
        form.addEventListener('submit', function (e) {
            e.preventDefault();
            var row = form.closest('.sys-project');
            var button = form.querySelector('button');
            var action = form.elements.action.value;
            button.disabled = true;
            showError('');
            fetch(form.action, {
                method: 'POST',
                headers: { 'Accept': 'application/json', 'Content-Type': 'application/x-www-form-urlencoded' },
                body: new URLSearchParams({ action: action })
            }).then(function (res) {
                return res.json().then(function (body) {
                    if (!res.ok) throw new Error(body.error);
                    return body;
                });
            }).then(function (p) {
                var pill = row.querySelector('[data-loop-pill]');
                pill.textContent = p.running ? 'Running' : 'Stopped';
                pill.className = 'pill ' + (p.running ? 'p-ok' : 'p-warn');
                row.querySelector('[data-right-now]').textContent = p.rightNow;
                row.querySelector('[data-concurrency]').textContent = p.concurrency;
                form.elements.action.value = p.running ? 'stop' : 'start';
                form.querySelector('[data-loop-label]').textContent = p.running ? 'Stop loop' : 'Start loop';
                button.setAttribute('aria-label', (p.running ? 'Stop' : 'Start') + ' loop for ' + p.name);
                button.disabled = false;
            }).catch(function (err) {
                // fetch and JSON parse failures carry no advice of their own.
                showError(err.name === 'Error' ? err.message :
                    'Could not reach the daemon to ' + action + ' the loop. Check it with `cloche doctor`, then reload.');
                button.disabled = false;
            });
        });
    });
})();
