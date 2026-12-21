// Shows an HTML attachment whole at any panel width: the frame is laid out at
// LAYOUT_WIDTH (or the column's own width when larger) and scaled down to fit.
// Without this script the frame keeps its plain full-width rule in style.css.
(function (root) {
    'use strict';
    var LAYOUT_WIDTH = 900;

    // scaleFor returns the factor that fits a layout of max(LAYOUT_WIDTH, column) into the column.
    function scaleFor(columnWidth) {
        if (!(columnWidth > 0)) return 1;
        return Math.min(1, columnWidth / Math.max(LAYOUT_WIDTH, columnWidth));
    }

    function layoutFor(columnWidth) {
        return Math.max(LAYOUT_WIDTH, columnWidth);
    }

    function apply(doc) {
        var boxes = doc.querySelectorAll('.qa-frame-box');
        for (var i = 0; i < boxes.length; i++) {
            var box = boxes[i];
            var frame = box.querySelector('.qa-frame');
            if (!frame) continue;
            var col = box.getBoundingClientRect().width;
            if (!(col > 0)) continue;
            var s = scaleFor(col);
            box.style.setProperty('--qa-scale', String(s));
            box.style.setProperty('--qa-layout', layoutFor(col) + 'px');
            box.classList.add('is-scaled');
        }
    }

    function bind(win) {
        var doc = win.document;
        apply(doc);
        win.addEventListener('resize', function () { apply(doc); });
        // The column can change width without a window resize (scrollbar, web fonts).
        if (typeof win.ResizeObserver === 'function') {
            var ro = new win.ResizeObserver(function () { apply(doc); });
            var boxes = doc.querySelectorAll('.qa-frame-box');
            for (var i = 0; i < boxes.length; i++) ro.observe(boxes[i]);
        }
    }

    if (typeof module !== 'undefined' && module.exports) module.exports = { scaleFor: scaleFor, layoutFor: layoutFor, apply: apply, bind: bind, LAYOUT_WIDTH: LAYOUT_WIDTH };
    if (root.document) bind(root);
})(typeof window !== 'undefined' ? window : this);
