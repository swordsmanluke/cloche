// Project header: the loop button and Remove project. Without this script the
// loop button works as a plain form; removing needs it, to confirm first.
(function () {
    'use strict';

    var errorBox = document.getElementById('pp-error');
    var unreachable = function (what) {
        return 'Could not reach the daemon to ' + what + '. Check it with `cloche doctor`, then reload.';
    };
    function showError(box, msg) {
        box.textContent = msg;
        box.hidden = !msg;
    }
    // Resolves with the JSON body; rejects with the server's own advice.
    function reply(res) {
        return res.json().then(function (body) {
            if (!res.ok) throw new Error(body.error);
            return body;
        });
    }
    // fetch and JSON parse failures carry no advice of their own.
    function message(err, what) { return err.name === 'Error' ? err.message : unreachable(what); }

    var form = document.getElementById('pp-loop-form');
    if (form) {
        form.addEventListener('submit', function (e) {
            e.preventDefault();
            var button = document.getElementById('pp-loop-button');
            var action = form.elements.namedItem('action').value;
            button.disabled = true;
            showError(errorBox, '');
            fetch(form.getAttribute('action'), {
                method: 'POST',
                headers: { 'Accept': 'application/json', 'Content-Type': 'application/x-www-form-urlencoded' },
                body: new URLSearchParams({ action: action })
            }).then(reply).then(function (p) {
                var pill = document.getElementById('pp-loop-pill');
                pill.lastChild.textContent = p.running ? 'Running' : 'Stopped';
                pill.className = 'pill ' + (p.running ? 'p-ok' : 'p-warn');
                form.elements.namedItem('action').value = p.running ? 'stop' : 'start';
                button.textContent = p.running ? 'Stop loop' : 'Start loop';
                button.disabled = false;
            }).catch(function (err) {
                showError(errorBox, message(err, action + ' the loop'));
                button.disabled = false;
            });
        });
    }

    var dialog = document.getElementById('pp-remove-dialog');
    if (!dialog) return;
    var confirmButton = document.getElementById('pp-remove-confirm');
    var removeError = document.getElementById('pp-remove-error');

    // The fallbacks are for environments without <dialog> support.
    function close() {
        if (dialog.close) dialog.close();
        else dialog.removeAttribute('open');
    }
    document.getElementById('pp-remove').addEventListener('click', function () {
        showError(removeError, '');
        confirmButton.disabled = false;
        if (dialog.showModal) dialog.showModal();
        else dialog.setAttribute('open', '');
    });
    document.getElementById('pp-remove-cancel').addEventListener('click', close);
    confirmButton.addEventListener('click', function () {
        confirmButton.disabled = true;
        showError(removeError, '');
        fetch(dialog.getAttribute('data-url'), { method: 'DELETE' }).then(reply).then(function () {
            window.location.assign('/system');
        }).catch(function (err) {
            showError(removeError, 'Could not remove the project: ' + message(err, 'remove it'));
            confirmButton.disabled = false;
        });
    });
})();

// "Domains requested": Copy puts a workflow's network_allow line on the
// clipboard. Nothing is written to any file.
(function () {
    'use strict';
    document.addEventListener('click', function (e) {
        var btn = e.target.closest && e.target.closest('[data-copy-line]');
        if (!btn) { return; }
        var line = btn.getAttribute('data-copy-line');
        var done = function () { btn.textContent = 'Copied'; };
        if (navigator.clipboard && navigator.clipboard.writeText) {
            navigator.clipboard.writeText(line).then(done, function () { window.prompt('Copy this line', line); });
        } else {
            window.prompt('Copy this line', line);
        }
    });
})();
