// Projects page: replaces the table body with /projects/rows every few
// seconds, so the counts stay current without a reload. A failed poll keeps
// the rows on screen and tries again.
(function () {
    'use strict';

    var INTERVAL = 5000;
    if (!document.getElementById('projects-rows')) return;

    function poll() {
        setTimeout(function () {
            fetch('/projects/rows').then(function (res) {
                if (!res.ok) throw new Error('HTTP ' + res.status);
                return res.text();
            }).then(function (html) {
                var cur = document.getElementById('projects-rows');
                if (cur) cur.outerHTML = html;
                poll();
            }).catch(poll);
        }, INTERVAL);
    }
    poll();
})();
