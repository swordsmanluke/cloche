// The project page's Workflows tab: kind toggle, workflow tabs, the graph
// (laid out by workflow-dag.js: left to right when it fits the panel, top to
// bottom when it would need sideways scrolling), the
// selected step's panel and the source viewer. Data is embedded in the page
// (project_workflows.go).
(function () {
    'use strict';

    var dataEl = document.getElementById('pw-data');
    if (!dataEl) return;
    var data = JSON.parse(dataEl.textContent);
    var workflows = data.workflows || [];
    var KINDS = ['container', 'host', 'module'];

    var TYPE_NAME = { agent: 'prompt step', script: 'script step', poll: 'poll step', workflow: 'workflow step' };
    var PREVIEW_LINES = 14; // longer sources start folded

    var kind = 'container';
    var wf = null;
    var selected = null; // step name
    var hovered = null;
    var orientation = null; // 'ltr' or 'ttb', as last drawn

    var tabs = document.getElementById('pw-tabs');
    var graph = document.getElementById('pw-graph');
    var wireList = document.getElementById('pw-wires');
    var details = document.getElementById('pw-details');
    var source = document.getElementById('pw-source');
    var panel = document.getElementById('pw-panel');
    var viewSource = document.getElementById('pw-view-source');
    var problem = document.getElementById('pw-problem');
    var legend = document.querySelector('.pw-legend');

    function el(tag, cls, text) {
        var e = document.createElement(tag);
        if (cls) e.className = cls;
        if (text != null) e.textContent = text;
        return e;
    }

    function ofKind() { return workflows.filter(function (w) { return w.kind === kind; }); }

    function showKind(next) {
        kind = next;
        Array.prototype.forEach.call(document.querySelectorAll('.pw-toggle [data-kind]'), function (b) {
            b.setAttribute('aria-pressed', String(b.getAttribute('data-kind') === kind));
        });
        tabs.textContent = '';
        ofKind().forEach(function (w, i) {
            var b = el('button', 'btn pw-tab');
            b.type = 'button';
            b.setAttribute('data-workflow', w.name);
            b.setAttribute('data-module', w.module || '');
            b.appendChild(el('span', 'pw-tab-name', w.name));
            b.setAttribute('data-index', String(i));
            if (w.module) b.appendChild(el('span', 'pw-tab-module', w.module));
            if (w.problem) b.appendChild(el('span', 'pw-tab-module', 'unreadable'));
            b.addEventListener('click', function () { showWorkflow(w); });
            tabs.appendChild(b);
        });
        showWorkflow(ofKind()[0] || null);
    }

    function fileAt(file, revision) {
        return revision ? file + ' @ ' + revision : file + ' (not committed)';
    }

    function showWorkflow(w) {
        wf = w;
        var drawn = !!w && !w.problem;
        selected = null; // nothing is selected until a step is clicked
        hovered = null;
        var index = w ? String(ofKind().indexOf(w)) : null;
        Array.prototype.forEach.call(tabs.children, function (b) {
            b.setAttribute('aria-pressed', String(b.getAttribute('data-index') === index));
        });
        document.getElementById('pw-path').textContent = w ? fileAt(w.file, w.revision) : '';
        viewSource.disabled = !w || !w.source;
        viewSource.setAttribute('aria-pressed', 'false');

        problem.textContent = '';
        problem.hidden = !w || !w.problem;
        graph.hidden = !!w && !drawn;
        legend.hidden = !!w && !drawn;
        renderGraph();
        if (drawn) {
            showStep(null);
            return;
        }
        details.textContent = '';
        source.textContent = '';
        panel.setAttribute('aria-label', 'Selected step');
        if (!w) {
            var none = kind === 'module' ? data.noModules || 'No installed module provides a workflow. Install one with `cloche module add`, then reload.'
                : 'There are no ' + kind + ' workflows. Choose another kind above.';
            details.appendChild(el('p', null, none));
            return;
        }
        problem.appendChild(el('p', null, w.problem));
        var reload = el('a', 'lnk', 'Reload');
        reload.href = '';
        problem.appendChild(reload);
        details.appendChild(el('h2', null, w.name));
        if (w.source) showSource(w.file, w.source);
    }

    // The drawing's orientation: left to right unless that is wider than the
    // panel (an unmeasured panel keeps left to right).
    function orientationFor(L) {
        var avail = graph.clientWidth;
        return avail > 0 && WorkflowDag.svg(L, { orientation: 'ltr' }).w > avail ? 'ttb' : 'ltr';
    }

    function renderGraph() {
        graph.textContent = '';
        wireList.textContent = '';
        graph.scrollLeft = 0;
        if (!wf || wf.problem) {
            graph.removeAttribute('aria-label');
            return;
        }
        var L = WorkflowDag.layout(wf);
        var drawing = WorkflowDag.svg(L, { orientation: orientationFor(L) });
        orientation = drawing.orientation;
        graph.setAttribute('data-orientation', orientation);
        graph.setAttribute('aria-label', 'Steps of ' + wf.name + (orientation === 'ttb' ? '. Top to bottom.' : '. Scrolls sideways.'));
        graph.innerHTML = drawing.svg;

        var start = graph.querySelector('[data-node="@start"] text');
        if (start) start.textContent = 'start';

        Array.prototype.forEach.call(graph.querySelectorAll('.dag-node'), function (node) {
            var step = findStep(node.getAttribute('data-step'));
            node.setAttribute('tabindex', '0');
            node.setAttribute('role', 'button');
            node.setAttribute('aria-label', step.name + ', ' + TYPE_NAME[step.type]);
        });
        Array.prototype.forEach.call(legend.querySelectorAll('[data-type]'), function (item) {
            item.hidden = !wf.steps.some(function (s) { return s.type === item.getAttribute('data-type'); });
        });

        wf.wires.forEach(function (w) {
            var join = w.join ? ' (after ' + w.join + ' of its inputs)' : '';
            var li = el('li', null, 'From ' + w.from + ', on ' + w.result + ', go to ' + w.to + join + '.');
            li.setAttribute('data-from', w.from);
            li.setAttribute('data-result', w.result);
            li.setAttribute('data-to', w.to);
            wireList.appendChild(li);
        });
    }

    function findStep(name) {
        return wf.steps.filter(function (s) { return s.name === name; })[0];
    }

    function markSelected() {
        // The selected step keeps its incoming and outgoing wires lit; hovering
        // another step previews its outgoing wires until the pointer leaves.
        if (hovered && hovered !== selected) WorkflowDag.highlight(graph, [hovered]);
        else WorkflowDag.highlight(graph, [selected], true);
        Array.prototype.forEach.call(graph.querySelectorAll('.dag-node'), function (node) {
            var on = node.getAttribute('data-step') === selected;
            node.classList.toggle('pw-selected', on);
            node.setAttribute('aria-pressed', String(on));
        });
        // A workflow step's back cards live in their own group before the
        // edges, outside .dag-node, so they follow the node's state here.
        Array.prototype.forEach.call(graph.querySelectorAll('.dag-stack'), function (stack) {
            var name = stack.getAttribute('data-stack');
            stack.classList.toggle('pw-selected', name === selected);
            stack.classList.toggle('dag-stack-hover', name === hovered);
        });
    }

    function fact(list, term, value, cls) {
        list.appendChild(el('dt', null, term));
        var dd = el('dd', cls, value);
        list.appendChild(dd);
        return dd;
    }

    function showStep(name) {
        selected = name;
        viewSource.setAttribute('aria-pressed', 'false');
        panel.setAttribute('aria-label', 'Selected step');
        markSelected();

        details.textContent = '';
        if (!name) {
            source.textContent = '';
            if (wf.description) details.appendChild(el('p', 'pw-desc', wf.description));
            details.appendChild(el('p', 'pw-empty', 'No step selected. Select a step in the graph to see its results, timeout and source.'));
            return;
        }
        var step = findStep(name);
        var head = el('div', 'pw-step-head');
        head.appendChild(el('h2', null, step.name));
        head.appendChild(el('span', 'pill pw-type pw-' + step.type, TYPE_NAME[step.type]));
        details.appendChild(head);
        if (step.description) details.appendChild(el('p', 'pw-desc', step.description));

        var list = el('dl');
        var results = wf.wires.filter(function (w) { return w.from === name; })
            .map(function (w) { return w.result + ' -> ' + w.to + (w.join ? ' (' + w.join + ')' : ''); });
        fact(list, 'Results', results.join(', ') || 'none', 'mono pw-results');
        fact(list, 'Timeout', step.timeout, 'mono pw-timeout');
        var what = { agent: 'Prompt', workflow: 'Runs' }[step.type] || 'Script';
        var inline = { agent: 'inline prompt', workflow: 'another workflow' }[step.type] || 'inline command';
        var file = !step.file ? inline : step.problem ? step.file : fileAt(step.file, step.revision);
        var dd = fact(list, what, file, 'mono pw-step-file');
        if (step.edited) dd.appendChild(el('span', 'pw-edited', 'last edited ' + step.edited));
        details.appendChild(list);

        var link = el('a', 'lnk', 'Results by revision');
        link.href = wf.trendsURL;
        details.appendChild(link);

        if (!step.problem) {
            showSource(step.file || step.name + (step.type === 'agent' ? ' prompt' : ' command'), step.source);
            return;
        }
        source.textContent = '';
        source.appendChild(el('p', 'pw-problem', step.problem));
    }

    // The source viewer: numbered lines, long files folded behind "N more lines".
    function showSource(title, text) {
        source.textContent = '';
        source.appendChild(el('p', 'mono pw-source-title', title));
        var code = el('ol', 'pw-code');
        code.setAttribute('tabindex', '0');
        code.setAttribute('aria-label', 'Source of ' + title);
        var lines = text.replace(/\n$/, '').split('\n');
        lines.forEach(function (line, i) {
            var li = el('li');
            var n = el('span', 'pw-ln', String(i + 1));
            n.setAttribute('aria-hidden', 'true');
            li.appendChild(n);
            li.appendChild(el('span', 'pw-lt', line));
            li.hidden = i >= PREVIEW_LINES;
            code.appendChild(li);
        });
        source.appendChild(code);
        var more = lines.length - PREVIEW_LINES;
        if (more <= 0) return;
        var button = el('button', 'lnk pw-more', more + ' more line' + (more === 1 ? '' : 's'));
        button.type = 'button';
        button.addEventListener('click', function () {
            Array.prototype.forEach.call(code.children, function (li) { li.hidden = false; });
            button.remove();
            code.focus();
        });
        source.appendChild(button);
    }

    // View source shows the workflow file in the same viewer; pressing it
    // again returns to the selected step.
    viewSource.addEventListener('click', function () {
        if (viewSource.getAttribute('aria-pressed') === 'true') {
            if (wf.problem) showWorkflow(wf);
            else showStep(selected);
            return;
        }
        viewSource.setAttribute('aria-pressed', 'true');
        panel.setAttribute('aria-label', 'Workflow source');
        details.textContent = '';
        details.appendChild(el('h2', null, wf.name));
        var list = el('dl');
        fact(list, 'Workflow file', fileAt(wf.file, wf.revision), 'mono');
        details.appendChild(list);
        showSource(wf.file, wf.source);
        if (panel.scrollIntoView) panel.scrollIntoView({ block: 'nearest' });
    });

    Array.prototype.forEach.call(document.querySelectorAll('.pw-toggle [data-kind]'), function (b) {
        b.addEventListener('click', function () { showKind(b.getAttribute('data-kind')); });
    });

    function nodeOf(e) { return e.target.closest ? e.target.closest('.dag-node') : null; }
    // Selecting the selected step again clears the selection.
    function toggleStep(node) {
        var name = node.getAttribute('data-step');
        showStep(name === selected ? null : name);
    }
    graph.addEventListener('click', function (e) {
        var node = nodeOf(e);
        if (node) toggleStep(node);
    });
    graph.addEventListener('keydown', function (e) {
        var node = nodeOf(e);
        if (!node || (e.key !== 'Enter' && e.key !== ' ')) return;
        e.preventDefault();
        toggleStep(node);
    });
    // Hovering a step lights up its outgoing wires.
    graph.addEventListener('mouseover', function (e) {
        var node = nodeOf(e);
        var name = node ? node.getAttribute('data-step') : null;
        if (name === hovered) return;
        hovered = name;
        markSelected();
    });
    graph.addEventListener('mouseleave', function () { hovered = null; markSelected(); });

    // The panel's width decides the orientation, so decide again when it changes.
    function redrawIfOrientationChanged() {
        if (!wf || wf.problem) return;
        var L = WorkflowDag.layout(wf);
        if (orientationFor(L) === orientation) return;
        renderGraph();
        if (selected) markSelected();
    }
    if (typeof ResizeObserver !== 'undefined') new ResizeObserver(redrawIfOrientationChanged).observe(graph);
    else window.addEventListener('resize', redrawIfOrientationChanged);

    // A link names a workflow, and a step in it. From the Modules tab it also
    // names the module (?module=&workflow=), which picks between modules that
    // export the same name. A link from Trends (?workflow=&step=) names no
    // module and can reach a workflow of any kind. Without a link, or when the
    // project has no such workflow or step, open on the first kind that has
    // anything.
    var query = new URLSearchParams(window.location.search);
    var linked = workflows.filter(function (w) {
        if (query.has('module')) return w.kind === 'module' && w.module === query.get('module') && w.name === query.get('workflow');
        return query.has('workflow') && w.name === query.get('workflow');
    })[0];
    if (linked) {
        showKind(linked.kind);
        showWorkflow(linked);
        if (query.get('step') && !linked.problem && findStep(query.get('step'))) showStep(query.get('step'));
    } else {
        showKind(KINDS.filter(function (k) { return workflows.some(function (w) { return w.kind === k; }); })[0] || kind);
    }
})();
