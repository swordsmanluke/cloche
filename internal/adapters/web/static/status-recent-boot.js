// Wires the Recent panel to the Recent runs API.
(function () {
    'use strict';
    StatusRecent.init({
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
