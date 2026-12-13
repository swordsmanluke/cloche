// The project page's Modules tab: selecting a module's workflow draws its
// graph (workflow-dag.js) directly below that module, one per module;
// selecting it again hides it. Data is embedded in the page (pm-data).
(function () {
    'use strict';

    var dataEl = document.getElementById('pm-data');
    if (!dataEl) return;
    var workflows = (JSON.parse(dataEl.textContent).workflows || []);
    var building = document.getElementById('pm-building');
    var failed = document.getElementById('pm-failed');

    function find(module, name) {
        return workflows.filter(function (w) { return w.module === module && w.name === name; })[0];
    }

    function orientationFor(graph, L) {
        var avail = graph.clientWidth;
        return avail > 0 && WorkflowDag.svg(L, { orientation: 'ltr' }).w > avail ? 'ttb' : 'ltr';
    }

    function message(group, text) {
        var note = group.querySelector('.pm-graph-note');
        note.textContent = text || '';
        note.hidden = !text;
    }

    function draw(group, module, name) {
        var row = group.querySelector('.pm-graph-row');
        var graph = group.querySelector('.pm-graph');
        var wf = find(module, name);
        graph.textContent = '';
        graph.removeAttribute('data-workflow');
        graph.hidden = true;
        row.hidden = false;
        if (building) return message(group, 'Building workflows... the graph appears here when it is done.');
        if (failed) return message(group, failed.textContent);
        if (!wf) return message(group, 'The graph of ' + name + ' is not available. Reload the page.');
        if (wf.problem) return message(group, wf.problem);
        message(group, '');
        var L = WorkflowDag.layout(wf);
        graph.hidden = false;
        var drawing = WorkflowDag.svg(L, { orientation: orientationFor(graph, L) });
        graph.setAttribute('data-workflow', name);
        graph.setAttribute('data-orientation', drawing.orientation);
        graph.setAttribute('aria-label', 'Steps of ' + name + (drawing.orientation === 'ttb' ? '. Top to bottom.' : '. Scrolls sideways.'));
        graph.innerHTML = drawing.svg;
        var start = graph.querySelector('[data-node="@start"] text');
        if (start) start.textContent = 'start';
    }

    function hide(group) {
        var row = group.querySelector('.pm-graph-row');
        row.hidden = true;
        group.querySelector('.pm-graph').textContent = '';
        message(group, '');
    }

    Array.prototype.forEach.call(document.querySelectorAll('.pm-group'), function (group) {
        var module = group.getAttribute('data-module');
        var chips = Array.prototype.slice.call(group.querySelectorAll('.pm-chip'));
        chips.forEach(function (chip) {
            chip.setAttribute('role', 'button');
            chip.setAttribute('aria-pressed', 'false');
            chip.addEventListener('click', function (e) {
                e.preventDefault(); // stay on this tab
                var on = chip.getAttribute('aria-pressed') !== 'true';
                chips.forEach(function (c) { c.setAttribute('aria-pressed', String(c === chip && on)); });
                if (on) draw(group, module, chip.getAttribute('data-workflow'));
                else hide(group);
            });
        });
    });

    // Redraw when the width changes the orientation.
    function redraw() {
        Array.prototype.forEach.call(document.querySelectorAll('.pm-group'), function (group) {
            var graph = group.querySelector('.pm-graph');
            var name = graph.getAttribute('data-workflow');
            if (!name) return;
            var wf = find(group.getAttribute('data-module'), name);
            if (wf && orientationFor(graph, WorkflowDag.layout(wf)) !== graph.getAttribute('data-orientation')) draw(group, group.getAttribute('data-module'), name);
        });
    }
    if (typeof ResizeObserver !== 'undefined') new ResizeObserver(redraw).observe(document.querySelector('[role="table"]'));
    else window.addEventListener('resize', redraw);

    // The first build of the workflows is still running: reload when done.
    if (building) {
        var url = building.getAttribute('data-status-url');
        (function poll() {
            fetch(url, { cache: 'no-store' }).then(function (r) { return r.json(); }).then(function (s) {
                if (s.state !== 'building') { location.reload(); return; }
                setTimeout(poll, 1000);
            }).catch(function () { setTimeout(poll, 3000); });
        })();
    }
})();
