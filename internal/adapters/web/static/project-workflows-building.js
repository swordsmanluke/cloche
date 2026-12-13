// The Workflows tab's Building state: asks whether the build is over and
// reloads the page when it is, so the built workflows replace the spinner.
(function () {
    'use strict';
    var box = document.getElementById('pw-building');
    if (!box) return;
    var url = box.getAttribute('data-status-url');
    function poll() {
        fetch(url, { cache: 'no-store' }).then(function (r) { return r.json(); }).then(function (s) {
            if (s.state !== 'building') { location.reload(); return; }
            setTimeout(poll, 1000);
        }).catch(function () { setTimeout(poll, 3000); });
    }
    setTimeout(poll, 500);
})();
