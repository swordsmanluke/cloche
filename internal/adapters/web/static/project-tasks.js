// Tasks tab states. While the server reports "loading" this page asks for
// itself again until the data has arrived, then reloads. Try again does the
// same from the error state, and a request that cannot reach the daemon shows
// the error in place. Without this script both are plain links.
(function () {
    'use strict';

    var live = document.getElementById('tasks-live');
    if (!live) return;
    var RETRY_MS = 2000;

    function showError() {
        live.setAttribute('data-state', 'error');
        live.textContent = '';
        var panel = document.createElement('div');
        panel.className = 'panel status-empty';
        panel.setAttribute('role', 'alert');
        var p = document.createElement('p');
        var b = document.createElement('strong');
        b.textContent = 'Could not load tasks';
        p.appendChild(b);
        var q = document.createElement('p');
        var a = document.createElement('a');
        a.className = 'btn';
        a.id = 'tasks-retry';
        a.href = window.location.pathname;
        a.textContent = 'Try again';
        a.addEventListener('click', onRetry);
        q.appendChild(a);
        panel.appendChild(p);
        panel.appendChild(q);
        live.appendChild(panel);
    }

    // Fetches the page; reloads once its live area has left "loading".
    function poll() {
        fetch(window.location.pathname, { headers: { Accept: 'text/html' } }).then(function (res) {
            if (!res.ok) throw new Error('HTTP ' + res.status);
            return res.text();
        }).then(function (html) {
            var m = /id="tasks-live" data-state="(\w+)"/.exec(html);
            if (m && m[1] === 'loading') window.setTimeout(poll, RETRY_MS);
            else window.location.reload();
        }).catch(showError);
    }

    function onRetry(e) {
        e.preventDefault();
        poll();
    }

    var retry = document.getElementById('tasks-retry');
    if (retry) retry.addEventListener('click', onRetry);
    if (live.getAttribute('data-state') === 'loading') window.setTimeout(poll, RETRY_MS);
})();
