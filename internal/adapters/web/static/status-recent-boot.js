// Wires the Recent panel to the Recent runs API.
(function () {
    'use strict';
    var scoped = document.querySelector('[data-recent-project]');
    // Kept for project-tasks.js, which refreshes Recent as the page updates live.
    window.StatusRecentState = StatusRecent.init({
        project: scoped ? scoped.getAttribute('data-recent-project') : '',
        repo: scoped ? scoped.getAttribute('data-recent-repo') || '' : '',
        document: document,
        storage: window.localStorage,
        now: Date.now(),
        fetchJson: function (url) {
            return fetch(url, { headers: { Accept: 'application/json' } }).then(function (res) {
                if (!res.ok) throw new Error('HTTP ' + res.status);
                return res.json();
            });
        },
    });
})();
