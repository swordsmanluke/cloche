(function () {
    'use strict';

    var root = document.getElementById('console-app');
    if (!root) return;

    var GROUPS = [
        { key: 'needs_you', field: 'needs_you', label: 'Needs you' },
        { key: 'running', field: 'running', label: 'Running' },
        { key: 'queued', field: 'queued', label: 'Queued' },
        { key: 'done', field: 'done', label: 'Done' }
    ];

    var STACK_POLL_MS = 4000;
    var TICKER_POLL_MS = 5000;
    // Bounds on the live log stream buffer (detail.allLines) — see
    // enforceLineCap. Oldest lines are dropped once either cap is exceeded;
    // they stay fetchable via loadEarlierDetailLogs (backed by the on-disk
    // full.log), so nothing is permanently lost, just evicted from memory.
    var DEFAULT_LOG_LINE_CAP = 5000;
    var DEFAULT_LOG_BYTE_CAP = 8 * 1024 * 1024; // ~8MB of line content
    // A single rendered line's content past this length gets truncated with
    // a "show more" affordance (see buildLogLineEl) — one enormous
    // stream-JSON line otherwise dominates layout cost on its own.
    var MAX_LOG_LINE_CHARS = 4000;
    // How long a hidden tab keeps its detail EventSource open before
    // closing it outright (reopened with one fresh fetch on return — see
    // the visibilitychange handler).
    var DETAIL_STREAM_HIDDEN_CLOSE_MS = 5 * 60 * 1000;
    // requestAnimationFrame coalesces bursts of appended log lines into one
    // DOM flush per paint; jsdom (tests) and very old browsers don't have
    // it, so fall back to a ~1-frame timeout.
    var scheduleFrame = (typeof window.requestAnimationFrame === 'function')
        ? window.requestAnimationFrame.bind(window)
        : function (cb) { return window.setTimeout(cb, 16); };
    // How many recent activity entries the foot ticker packs into its one
    // ellipsised line (see renderTicker) — enough to read as a feed, not so
    // many the request/DOM cost is noticeable.
    var TICKER_ENTRY_LIMIT = 8;
    // How often the project list is refreshed in the background.
    var PROJECTS_POLL_MS = 15000;
    // Matches web.SystemProjectSlug, whose page lives at /_system. Unread here;
    // kept because the /_system scenario in features/ checks for it.
    var SYSTEM_PROJECT_SLUG = '_system';

    var state = {
        projects: [],
        projectsTimer: null,
        activeSlug: '',
        activeTaskId: '',
        // activeRepo is a RepositoryConfig.Name, or '' for "all repos" (the
        // default, and the only value a legacy/single-repo project ever
        // has) — see docs/design/console-repo-grouping-mock.html, option 1.
        activeRepo: '',
        stack: null,          // last first-page snapshot from the server
        stackEtag: null,
        extraDone: [],         // accumulated "earlier" pages fetched via cursor
        doneCursor: null,
        rowEls: {},            // key -> row element
        rowOrder: [],          // ordered list of keys, document order
        selectedIndex: -1,
        doneCollapsed: loadStoredDoneCollapsed(),
        stackTimer: null,
        tickerTimer: null,
        activity: {
            open: false,
            scope: 'project',   // 'project' | 'all'
            failuresOnly: false,
            entries: [],
            cursor: null
        }
    };

    // Active task-detail state (centre pane), or null when nothing is open.
    // See renderCentrePane / stopDetail.
    var detail = null;

    // ---------- routing ----------

    // parseLocation splits the path into a slug and up to two further
    // segments ("rest") — legacy /{project}/{task}, or multi-repo
    // /{project}[/{repo}]/{task}. Which interpretation applies depends on
    // the project's configured repo names, so disambiguating rest is left
    // to ConsoleTabs.resolveRepoAndTask (see docs/design/
    // console-repo-grouping-mock.html, option 1) rather than done here.
    function parseLocation() {
        var segments = location.pathname.replace(/^\/+|\/+$/g, '').split('/').filter(Boolean).map(decodeURIComponent);
        var params = new URLSearchParams(location.search);
        return {
            slug: segments[0] || '',
            rest: segments.slice(1),
            attempt: params.get('attempt') || '',
            step: params.get('step') || ''
        };
    }

    function pushLocation(slug, repo, taskId) {
        var path = '/' + encodeURIComponent(slug);
        if (repo) path += '/' + encodeURIComponent(repo);
        if (taskId) path += '/' + encodeURIComponent(taskId);
        if (path !== location.pathname) {
            history.pushState({ slug: slug, repo: repo, taskId: taskId }, '', path + location.search);
        }
    }

    function findProject(slug) {
        var match = null;
        state.projects.forEach(function (p) { if (p.slug === slug) match = p; });
        return match;
    }

    window.addEventListener('popstate', function () {
        var loc = parseLocation();
        var resolved = ConsoleTabs.resolveRepoAndTask(findProject(loc.slug), loc.rest);
        selectProject(loc.slug, { repo: resolved.repo, taskId: resolved.taskId, pushHistory: false });
    });

    // ---------- projects ----------

    // Fetches the project list, for the open project's repositories. Never
    // gates first paint.
    function loadProjects() {
        return fetch('/api/projects').then(function (r) {
            if (!r.ok) throw new Error('bad status ' + r.status);
            return r.json();
        }).then(function (projects) {
            state.projects = projects || [];
            // The sub-tab row (and each row's "all repos" repo tag) needs
            // .repositories from this same response, which can resolve
            // after the stack already painted without it — refresh both
            // once real project data is in, rather than waiting for the
            // next stack poll.
            renderSubtabs();
            if (state.stack) renderMergedStack(false);
        }).catch(function () { /* the next poll retries */ });
    }

    function startProjectsPolling() {
        stopProjectsPolling();
        state.projectsTimer = setInterval(loadProjects, PROJECTS_POLL_MS);
    }

    function stopProjectsPolling() {
        if (state.projectsTimer) {
            clearInterval(state.projectsTimer);
            state.projectsTimer = null;
        }
    }

    // ---------- density ----------

    // Persists the compact/comfortable choice across sessions (see
    // toggleDensity and the 'd' key binding below); every read and write is
    // wrapped since localStorage can throw (private browsing, disabled
    // storage) rather than just being absent. Falls back to 'comfortable'
    // whenever storage is unavailable or holds something unexpected.
    var DENSITY_STORAGE_KEY = 'cloche:density';

    function loadStoredDensity() {
        try {
            var v = localStorage.getItem(DENSITY_STORAGE_KEY);
            if (v === 'comfortable' || v === 'compact') return v;
        } catch (e) { /* storage unavailable (private mode, disabled, etc.) */ }
        return 'comfortable';
    }

    function saveDensity(value) {
        try {
            localStorage.setItem(DENSITY_STORAGE_KEY, value);
        } catch (e) { /* storage unavailable (private mode, disabled, etc.) */ }
    }

    // applyDensity only ever sets the data-density attribute and the
    // toggle button's own label/state — every visual difference between
    // the two modes lives in CSS tokens (see style.css), not here.
    function applyDensity(value) {
        root.setAttribute('data-density', value);
        var btn = document.getElementById('console-density-toggle');
        if (btn) {
            btn.textContent = value === 'compact' ? 'Compact' : 'Comfortable';
            btn.setAttribute('aria-pressed', String(value === 'compact'));
        }
    }

    function toggleDensity() {
        var next = root.getAttribute('data-density') === 'compact' ? 'comfortable' : 'compact';
        applyDensity(next);
        saveDensity(next);
    }

    applyDensity(loadStoredDensity());
    var densityToggleBtn = document.getElementById('console-density-toggle');
    if (densityToggleBtn) densityToggleBtn.addEventListener('click', toggleDensity);

    // ---------- done-group collapse ----------

    // Persists whether the Done stack group is collapsed, mirroring the
    // density storage pattern above (try/catch around every read and write,
    // since localStorage can throw). Defaults to expanded.
    var DONE_COLLAPSED_STORAGE_KEY = 'console.stack.done.collapsed';

    function loadStoredDoneCollapsed() {
        try {
            return localStorage.getItem(DONE_COLLAPSED_STORAGE_KEY) === '1';
        } catch (e) { /* storage unavailable (private mode, disabled, etc.) */ }
        return false;
    }

    function saveDoneCollapsed(value) {
        try {
            localStorage.setItem(DONE_COLLAPSED_STORAGE_KEY, value ? '1' : '0');
        } catch (e) { /* storage unavailable (private mode, disabled, etc.) */ }
    }

    // ---------- project selection ----------

    function selectProject(slug, opts) {
        opts = opts || {};
        if (!slug) return;

        state.activeSlug = slug;
        state.activeRepo = opts.repo || '';
        state.activeTaskId = opts.taskId || '';
        state.stack = null;
        state.stackEtag = null;
        state.extraDone = [];
        state.doneCursor = null;
        state.rowEls = {};
        state.rowOrder = [];
        state.selectedIndex = -1;

        stopStackPolling();
        stopTickerPolling();
        renderSubtabs();
        renderStackSkeleton();
        renderCentrePane(null, null);

        loadTicker();
        startTickerPolling();

        loadStack(true).then(function () {
            startStackPolling();
            renderSubtabs();
            if (state.activeTaskId) selectTaskById(state.activeTaskId);
        });

        if (state.activity.open && state.activity.scope === 'project') loadActivityStream(true);

        if (opts.pushHistory) pushLocation(slug, state.activeRepo, state.activeTaskId);
    }

    // ---------- repo sub-tabs (docs/design/console-repo-grouping-mock.html, option 1) ----------

    function currentProject() {
        return findProject(state.activeSlug);
    }

    // selectRepo scopes the stack to repo ('' = all repos), reloading it
    // from scratch (the previous scope's data can't be filtered client-side
    // — see the ?repo= server-side aggregation) while leaving the rest of
    // the project (the ticker) alone.
    function selectRepo(repo, opts) {
        opts = opts || {};
        if (repo === state.activeRepo) {
            if (opts.pushHistory) pushLocation(state.activeSlug, repo, state.activeTaskId);
            return;
        }
        state.activeRepo = repo;
        state.activeTaskId = opts.taskId || '';
        state.stack = null;
        state.stackEtag = null;
        state.extraDone = [];
        state.doneCursor = null;
        state.rowEls = {};
        state.rowOrder = [];
        state.selectedIndex = -1;

        renderSubtabs();
        renderStackSkeleton();
        renderCentrePane(null, null);

        loadStack(true).then(function () {
            renderSubtabs();
            if (state.activeTaskId) selectTaskById(state.activeTaskId);
        });

        if (opts.pushHistory) pushLocation(state.activeSlug, repo, state.activeTaskId);
    }

    // switchRepo cycles the repo sub-tabs ("all repos" plus every
    // configured repo, in that order); a no-op on a legacy project (no
    // sub-tab row) since ConsoleTabs.repoNamesForProject returns null.
    function switchRepo(delta) {
        var names = ConsoleTabs.repoNamesForProject(currentProject());
        if (!names) return;
        var order = [''].concat(names);
        var idx = order.indexOf(state.activeRepo);
        if (idx === -1) idx = 0;
        idx = (idx + delta + order.length) % order.length;
        selectRepo(order[idx], { pushHistory: true });
    }

    function renderSubtabs() {
        var row = document.getElementById('console-subtabs');
        if (!row) return;
        var names = ConsoleTabs.repoNamesForProject(currentProject());
        if (!names) {
            row.hidden = true;
            row.innerHTML = '';
            return;
        }
        row.hidden = false;
        row.innerHTML = '';

        var lbl = document.createElement('span');
        lbl.className = 'console-subtabs-label';
        lbl.textContent = 'repo';
        row.appendChild(lbl);

        var counts = (state.stack && state.stack.repo_counts) || {};

        function makeSubtab(repoName, label) {
            var btn = document.createElement('button');
            btn.type = 'button';
            btn.className = 'console-subtab' + (state.activeRepo === repoName ? ' console-subtab-active' : '');

            var text = document.createElement('span');
            text.textContent = label;
            btn.appendChild(text);

            var c = repoName === ''
                ? Object.keys(counts).reduce(function (acc, key) {
                    var rc = counts[key] || {};
                    acc.running += rc.running || 0;
                    acc.needs_you += rc.needs_you || 0;
                    return acc;
                }, { running: 0, needs_you: 0 })
                : (counts[repoName] || { running: 0, needs_you: 0 });

            if (c.running || c.needs_you) {
                var meta = document.createElement('span');
                meta.className = 'console-tab-meta';
                if (c.running) {
                    var count = document.createElement('span');
                    count.className = 'console-tab-count';
                    count.textContent = c.running + ' ▸';
                    meta.appendChild(count);
                }
                if (c.running && c.needs_you) meta.appendChild(document.createTextNode(' · '));
                if (c.needs_you) {
                    var flag = document.createElement('span');
                    flag.className = 'console-tab-flag';
                    flag.textContent = c.needs_you + ' ⚑';
                    meta.appendChild(flag);
                }
                btn.appendChild(meta);
            }

            // The "" bucket in repo_counts holds runs that resolved to no
            // repository at all (see domain.ResolveRunRepositories) — always
            // shown under "all repos" already, but called out by name here
            // so an attribution gap is visible instead of silently blending
            // into the merged total.
            if (repoName === '') {
                var uc = counts[''] || {};
                var unattributed = (uc.needs_you || 0) + (uc.running || 0) + (uc.queued || 0) + (uc.done || 0);
                if (unattributed) {
                    var unattributedMeta = document.createElement('span');
                    unattributedMeta.className = 'console-tab-meta console-tab-unattributed';
                    unattributedMeta.textContent = unattributed + ' unattributed';
                    btn.appendChild(unattributedMeta);
                }
            }

            btn.addEventListener('click', function () { selectRepo(repoName, { pushHistory: true }); });
            row.appendChild(btn);
        }

        makeSubtab('', 'all repos');
        names.forEach(function (name) { makeSubtab(name, name); });
    }

    // ---------- task stack ----------

    function loadStack(initial) {
        if (!state.activeSlug) return Promise.resolve();
        var url = '/api/projects/' + encodeURIComponent(state.activeSlug) + '/tasks/stack';
        if (state.activeRepo) url += '?repo=' + encodeURIComponent(state.activeRepo);
        var headers = {};
        if (!initial && state.stackEtag) headers['If-None-Match'] = state.stackEtag;
        return fetch(url, { headers: headers }).then(function (r) {
            if (!r.ok && r.status !== 304) throw new Error('bad status ' + r.status);
            if (r.status === 304) return null;
            state.stackEtag = r.headers.get('ETag');
            return r.json();
        }).then(function (stack) {
            if (!stack) return;
            state.stack = stack;
            state.doneCursor = stack.cursor || null;
            if (initial) state.extraDone = [];
            renderMergedStack(initial);
        }).catch(function () {
            // First load failed outright (as opposed to just being slow):
            // swap the "Loading…" skeleton for a retry message. Stack
            // polling (started by the caller regardless) will replace it
            // once a request succeeds.
            if (initial && !state.stack) renderStackError();
        });
    }

    function startStackPolling() {
        stopStackPolling();
        state.stackTimer = setInterval(function () { loadStack(false); }, STACK_POLL_MS);
    }

    function stopStackPolling() {
        if (state.stackTimer) {
            clearInterval(state.stackTimer);
            state.stackTimer = null;
        }
    }

    function loadEarlierDone() {
        if (!state.doneCursor || !state.activeSlug) return;
        var url = '/api/projects/' + encodeURIComponent(state.activeSlug) +
            '/tasks/stack?cursor=' + encodeURIComponent(state.doneCursor);
        if (state.activeRepo) url += '&repo=' + encodeURIComponent(state.activeRepo);
        fetch(url).then(function (r) { return r.json(); }).then(function (stack) {
            state.extraDone = state.extraDone.concat(stack.done || []);
            state.doneCursor = stack.cursor || null;
            renderMergedStack(false);
        }).catch(function () {});
    }

    // renderMergedStack combines the latest first page (state.stack, which
    // the 4s poll keeps refreshing so new completions show up promptly) with
    // every "earlier" page loaded so far (state.extraDone, which the poll
    // never discards) — so scrolling back through Done survives a poll
    // instead of resetting to page one each time.
    // The project page's Tasks tab counts what the stack lists.
    function renderTaskCount(stack) {
        var el = document.getElementById('pp-count-tasks');
        if (!el) return;
        el.textContent = String(GROUPS.reduce(function (n, g) { return n + (stack[g.field] || []).length; }, 0));
    }

    function renderMergedStack(initial) {
        if (!state.stack) return;
        var merged = {
            needs_you: state.stack.needs_you || [],
            running: state.stack.running || [],
            queued: state.stack.queued || [],
            done: (state.stack.done || []).concat(state.extraDone),
            cursor: state.doneCursor
        };
        renderStack(merged, initial);
        renderTaskCount(merged);
    }

    function rowKey(group, entry) {
        return group + ':' + (entry.task_id || entry.run_id || entry.title);
    }

    // Painted immediately on project selection, before /tasks/stack resolves,
    // so the frame never sits blank while the request is in flight.
    function renderStackSkeleton() {
        var container = document.getElementById('console-stack');
        container.innerHTML = '';
        GROUPS.forEach(function (g) {
            var section = document.createElement('section');
            section.className = 'console-stack-group';

            var h = document.createElement('h3');
            h.className = 'console-stack-group-title' + (g.key === 'needs_you' ? ' console-stack-group-title-warn' : '');
            h.appendChild(document.createTextNode(g.label + ' '));
            section.appendChild(h);

            var list = document.createElement('div');
            list.className = 'console-stack-list';
            var row = document.createElement('div');
            row.className = 'console-stack-empty console-stack-loading';
            row.textContent = 'Loading…';
            list.appendChild(row);
            section.appendChild(list);

            container.appendChild(section);
        });
    }

    function renderStackError() {
        var container = document.getElementById('console-stack');
        container.innerHTML = '';
        var msg = document.createElement('div');
        msg.className = 'console-stack-empty';
        msg.textContent = 'Could not load tasks — retrying…';
        container.appendChild(msg);
    }

    function renderStack(stack, initial) {
        var container = document.getElementById('console-stack');

        if (initial) {
            container.innerHTML = '';
            GROUPS.forEach(function (g) {
                var section = document.createElement('section');
                section.className = 'console-stack-group';

                var h = document.createElement('h3');
                h.className = 'console-stack-group-title' + (g.key === 'needs_you' ? ' console-stack-group-title-warn' : '');
                var titleWrap = document.createElement('span');
                titleWrap.appendChild(document.createTextNode(g.label));
                if (g.key === 'done') {
                    var caret = document.createElement('span');
                    caret.className = 'console-stack-group-caret';
                    caret.setAttribute('aria-hidden', 'true');
                    titleWrap.appendChild(caret);
                }
                h.appendChild(titleWrap);
                var count = document.createElement('span');
                count.className = 'console-stack-group-count';
                h.appendChild(count);
                section.appendChild(h);

                // Only Done collapses — Needs you / Running / Queued stay
                // plain headers (Needs you / Queued disappear entirely when
                // empty anyway; Running is the always-visible activity
                // signal and isn't meant to be hidden by the user).
                if (g.key === 'done') {
                    h.classList.add('console-stack-group-title-toggle');
                    h.setAttribute('role', 'button');
                    h.setAttribute('tabindex', '0');
                    h.addEventListener('click', toggleDoneCollapsed);
                    h.addEventListener('keydown', function (e) {
                        if (e.metaKey || e.ctrlKey || e.altKey) return;
                        if (e.key === 'Enter' || e.key === ' ') {
                            toggleDoneCollapsed();
                            e.preventDefault();
                        }
                    });
                }

                var list = document.createElement('div');
                list.className = 'console-stack-list';
                list.id = 'console-stack-list-' + g.key;
                section.appendChild(list);

                container.appendChild(section);
            });

            var earlierBtn = document.createElement('button');
            earlierBtn.type = 'button';
            earlierBtn.className = 'console-load-earlier';
            earlierBtn.id = 'console-load-earlier';
            earlierBtn.textContent = 'Load earlier';
            earlierBtn.hidden = true;
            earlierBtn.addEventListener('click', loadEarlierDone);
            container.appendChild(earlierBtn);
        }

        GROUPS.forEach(function (g) { diffGroup(g.key, stack[g.field] || []); });

        applyDoneCollapsedUI();

        renderSubtabs();
        rebuildFlatIndex();
        applySelectionHighlight();
    }

    // applyDoneCollapsedUI syncs the Done section's collapsed class, its
    // header's aria-expanded, and the "Load earlier" button's visibility
    // with state.doneCollapsed. Called on every render (poll included) —
    // it only ever toggles classes/attributes on the existing section, so
    // it never rebuilds the DOM and so never disturbs the collapsed state
    // a poll would otherwise stomp on.
    function applyDoneCollapsedUI() {
        var list = document.getElementById('console-stack-list-done');
        var section = list && list.parentElement;
        if (section) {
            section.classList.toggle('console-stack-group-collapsed', state.doneCollapsed);
            var header = section.querySelector('.console-stack-group-title');
            if (header) header.setAttribute('aria-expanded', String(!state.doneCollapsed));
        }
        var earlierBtn = document.getElementById('console-load-earlier');
        if (earlierBtn) earlierBtn.hidden = state.doneCollapsed || !state.doneCursor;
    }

    function setDoneCollapsed(collapsed) {
        if (state.doneCollapsed === collapsed) return;
        state.doneCollapsed = collapsed;
        saveDoneCollapsed(collapsed);
        applyDoneCollapsedUI();
        rebuildFlatIndex();
        applySelectionHighlight();
    }

    function toggleDoneCollapsed() {
        setDoneCollapsed(!state.doneCollapsed);
    }

    function diffGroup(groupKey, entries) {
        var list = document.getElementById('console-stack-list-' + groupKey);
        var section = list.parentElement;
        var countEl = section.querySelector('.console-stack-group-count');
        // Needs you / Queued disappear entirely when empty, so their count
        // never needs to read "0" — but Running and Done stay in the stack
        // even with no rows, and an empty header with a blank count would
        // read as broken rather than "genuinely zero".
        var alwaysShown = groupKey === 'running' || groupKey === 'done';
        countEl.textContent = entries.length ? String(entries.length) : (alwaysShown ? '0' : '');

        var seen = {};
        var prevKeys = Object.keys(state.rowEls).filter(function (k) {
            return k.indexOf(groupKey + ':') === 0;
        });

        entries.forEach(function (entry) {
            var key = rowKey(groupKey, entry);
            seen[key] = true;
            var el = state.rowEls[key];
            if (!el) {
                el = buildRow(groupKey, entry);
                state.rowEls[key] = el;
            } else {
                updateRow(el, groupKey, entry);
            }
            list.appendChild(el); // re-appending an existing node just reorders it
        });

        prevKeys.forEach(function (key) {
            if (!seen[key]) {
                var el = state.rowEls[key];
                if (el && el.parentElement) el.parentElement.removeChild(el);
                delete state.rowEls[key];
            }
        });

        // Needs you / Queued disappear entirely when empty, rather than
        // showing a header over a dash placeholder — they reappear on the
        // next poll (STACK_POLL_MS) as soon as they have rows. Running
        // always stays visible (dash and all) so an idle system reads as
        // "nothing running" rather than as a missing section; Done always
        // stays visible too, since it's the paginated group users expect
        // to keep finding in the same place.
        section.hidden = !alwaysShown && entries.length === 0;

        var empty = list.querySelector('.console-stack-empty');
        if (entries.length === 0 && alwaysShown) {
            if (!empty) {
                empty = document.createElement('div');
                empty.className = 'console-stack-empty';
                empty.textContent = '—';
                list.appendChild(empty);
            }
        } else if (empty) {
            empty.parentElement.removeChild(empty);
        }
    }

    function buildRow(groupKey, entry) {
        var row = document.createElement('button');
        row.type = 'button';
        row.className = 'console-stack-row';
        row.addEventListener('click', function () { openRow(row); });
        updateRow(row, groupKey, entry);
        return row;
    }

    function updateRow(row, groupKey, entry) {
        row.innerHTML = '';
        row.dataset.key = rowKey(groupKey, entry);
        row.__entry = entry;
        row.__group = groupKey;

        var dot = document.createElement('span');
        dot.className = 'console-stack-row-dot console-stack-row-dot-' + rowDotClass(groupKey, entry);
        if (groupKey === 'running') dot.classList.add('console-stack-row-dot-pulse');
        row.appendChild(dot);

        var content = document.createElement('div');
        content.className = 'console-stack-row-content';

        var line1 = document.createElement('div');
        line1.className = 'console-stack-row-line1';

        var id = document.createElement('span');
        id.className = 'console-stack-row-id';
        id.textContent = rowIdText(entry);
        // In the "all repos" view of a multi-repo project, a small repo tag
        // keeps the merged view legible (docs/design/
        // console-repo-grouping-mock.html's "problem today" frame) without
        // scoping away the interleaving the way a sub-tab does.
        if (!state.activeRepo && entry.repository && ConsoleTabs.repoNamesForProject(currentProject())) {
            var repoTag = document.createElement('span');
            repoTag.className = 'console-stack-row-repotag';
            repoTag.textContent = ' · ' + entry.repository;
            id.appendChild(repoTag);
        }
        line1.appendChild(id);

        var elapsed = document.createElement('span');
        elapsed.className = 'console-stack-row-elapsed' + rowElapsedModifierClass(groupKey, entry);
        elapsed.textContent = rowMetaText(groupKey, entry);
        line1.appendChild(elapsed);

        content.appendChild(line1);

        // The visible elapsed_seconds is scoped to the current retry/step
        // (see currentUnitStart on the server) so it reads as "time in this
        // attempt", not "time since this task first started" — but the
        // cumulative figure is still useful, so it survives as a tooltip on
        // the row rather than disappearing outright.
        if (groupKey === 'running' && entry.total_elapsed_seconds) {
            row.title = rowRunningTooltip(entry);
        }

        // The step line sits between line 1 (id + elapsed) and the title —
        // its own element rather than crowding into line1, since id/elapsed
        // must never lose space to it (see rowStepText). Done rows never
        // show it: the step is meaningless once a run has finished.
        var stepText = rowStepText(groupKey, entry);
        if (stepText) {
            var step = document.createElement('div');
            step.className = 'console-stack-row-step';
            step.textContent = stepText;
            content.appendChild(step);
        }

        // The id and title are frequently identical (user-* tasks default the
        // title to the task id) — in that case the title line would just
        // repeat line 1, so it's omitted entirely rather than left as a
        // blank gap.
        var idText = entry.task_id || entry.run_id || '';
        var titleText = entry.title || '';
        if (titleText && titleText !== idText) {
            var title = document.createElement('div');
            title.className = 'console-stack-row-title';
            title.textContent = titleText;
            content.appendChild(title);
        }

        row.appendChild(content);
    }

    // The status word ("succeeded" / "failed" / "cancelled") is redundant
    // for a succeeded Done row — the dot colour and the Done group heading
    // already say it — but stays for failed/cancelled/needs-you rows since
    // those need to be scannable at a glance, coloured with the matching
    // status token.
    function rowElapsedModifierClass(groupKey, entry) {
        if (groupKey === 'needs_you') return ' console-stack-row-elapsed-warn';
        if (groupKey === 'done' && entry.outcome === 'failed') return ' console-stack-row-elapsed-bad';
        return '';
    }

    // g = ok, y = warn/needs-you, r = failed, b = running, x = idle — mirrors
    // docs/design/console-restructured-mock.html's .m5 .d.* classes.
    function rowDotClass(groupKey, entry) {
        switch (groupKey) {
            case 'needs_you': return 'y';
            case 'running': return 'b';
            case 'queued': return 'x';
            case 'done':
                if (entry.outcome === 'succeeded') return 'g';
                if (entry.outcome === 'failed') return 'r';
                return 'x';
            default: return 'x';
        }
    }

    function rowIdText(entry) {
        var id = entry.task_id || entry.run_id || '';
        if (entry.attempt && entry.attempt > 1) id += ' · a' + entry.attempt;
        return id;
    }

    // rowRunningTooltip builds the Running row's title/tooltip, e.g.
    // "attempt 2 · 7m in implement · 41m total" — the per-retry elapsed
    // shown on the row itself, plus the cumulative time since the task's
    // very first attempt (total_elapsed_seconds), which the row's own text
    // no longer surfaces directly.
    function rowRunningTooltip(entry) {
        var stepPart = formatElapsed(entry.elapsed_seconds);
        if (entry.current_step) stepPart += ' in ' + entry.current_step;
        return 'attempt ' + (entry.attempt || 1) + ' · ' + stepPart + ' · ' + formatElapsed(entry.total_elapsed_seconds) + ' total';
    }

    function rowMetaText(groupKey, entry) {
        switch (groupKey) {
            case 'needs_you':
                return entry.reason || '';
            case 'running':
                return formatElapsed(entry.elapsed_seconds);
            case 'queued':
                return entry.reason || '';
            case 'done':
                var duration = formatDuration(entry.duration_seconds);
                if (entry.outcome === 'succeeded') return duration;
                return (entry.outcome || '') + ' · ' + duration;
            default:
                return '';
        }
    }

    // The step line (line 2) only ever shows for a task whose step is
    // actually known and still moving — Running always has one, and
    // Needs you / Queued render it too when a step happens to be known
    // (e.g. a needs-you row surfaced mid-step). Done never does: the step
    // is meaningless once a run has finished.
    function rowStepText(groupKey, entry) {
        if (groupKey === 'done') return '';
        return entry.current_step || '';
    }

    function rebuildFlatIndex() {
        var order = [];
        GROUPS.forEach(function (g) {
            // A collapsed Done group's rows stay in the DOM (so re-expanding
            // is instant) but drop out of the j/k navigation order.
            if (g.key === 'done' && state.doneCollapsed) return;
            var list = document.getElementById('console-stack-list-' + g.key);
            Array.prototype.forEach.call(list.children, function (el) {
                if (el.classList.contains('console-stack-row')) order.push(el.dataset.key);
            });
        });
        // Preserve the current selection's identity across a re-render. If
        // the selected row just dropped out of the order (e.g. its group
        // collapsed), move to the nearest remaining row instead of leaving
        // a stale index, or clear the selection if nothing is left.
        var selectedKey = state.rowOrder[state.selectedIndex];
        state.rowOrder = order;
        if (selectedKey) {
            var idx = order.indexOf(selectedKey);
            if (idx !== -1) {
                state.selectedIndex = idx;
            } else if (order.length) {
                state.selectedIndex = Math.min(state.selectedIndex, order.length - 1);
            } else {
                state.selectedIndex = -1;
            }
        }
    }

    // ---------- selection & keyboard ----------

    function setSelectedIndex(idx) {
        state.selectedIndex = idx;
        applySelectionHighlight();
    }

    function applySelectionHighlight() {
        Object.keys(state.rowEls).forEach(function (key) {
            state.rowEls[key].classList.remove('console-stack-row-selected');
        });
        var key = state.rowOrder[state.selectedIndex];
        if (key && state.rowEls[key]) {
            var el = state.rowEls[key];
            el.classList.add('console-stack-row-selected');
            el.scrollIntoView({ block: 'nearest' });
        }
    }

    function moveSelection(delta) {
        if (!state.rowOrder.length) return;
        var next = state.selectedIndex + delta;
        if (next < 0) next = 0;
        if (next > state.rowOrder.length - 1) next = state.rowOrder.length - 1;
        setSelectedIndex(next);
    }

    function openRow(rowEl) {
        var idx = state.rowOrder.indexOf(rowEl.dataset.key);
        setSelectedIndex(idx);
        activateSelected();
    }

    function activateSelected() {
        var key = state.rowOrder[state.selectedIndex];
        if (!key) return;
        var el = state.rowEls[key];
        if (!el) return;
        state.activeTaskId = el.__entry.task_id || '';
        renderCentrePane(el.__entry, el.__group);
        pushLocation(state.activeSlug, state.activeRepo, state.activeTaskId);
    }

    function deselect() {
        state.activeTaskId = '';
        renderCentrePane(null, null);
        pushLocation(state.activeSlug, state.activeRepo, '');
    }

    function selectTaskById(taskId) {
        var found = null;
        var foundGroup = null;
        GROUPS.forEach(function (g) {
            if (found) return;
            ((state.stack && state.stack[g.field]) || []).forEach(function (entry) {
                if (!found && entry.task_id === taskId) {
                    found = entry;
                    foundGroup = g.key;
                }
            });
        });
        if (found) {
            if (foundGroup === 'done' && state.doneCollapsed) setDoneCollapsed(false);
            var idx = state.rowOrder.indexOf(rowKey(foundGroup, found));
            setSelectedIndex(idx);
            renderCentrePane(found, foundGroup);
        } else {
            renderCentrePane({ task_id: taskId, title: taskId }, null);
        }
    }

    function isTypingTarget(el) {
        var tag = (el && el.tagName || '').toLowerCase();
        return tag === 'input' || tag === 'textarea' || (el && el.isContentEditable);
    }

    document.addEventListener('keydown', function (e) {
        if (isTypingTarget(e.target)) return;
        // Every shortcut below is a bare key (or Shift-modified, e.g.
        // Shift+[ / Shift+R). Any Cmd/Ctrl/Alt chord is left untouched so
        // the browser or OS handles it (copy, reload, address bar, ...)
        // instead of a shortcut whose letter happens to collide with it.
        if (e.metaKey || e.ctrlKey || e.altKey) return;
        // The project header's links and buttons, and its confirm dialog,
        // keep their own keys.
        if (document.querySelector('dialog[open]')) return;
        if (e.key === 'Enter' && e.target.closest && e.target.closest('.pp-top')) return;

        var overlay = document.getElementById('console-help-overlay');
        if (!overlay.hidden) {
            if (e.key === 'Escape' || e.key === '?') {
                toggleHelp(false);
                e.preventDefault();
            }
            return;
        }

        var activityOverlay = document.getElementById('console-activity-overlay');
        if (!activityOverlay.hidden) {
            if (e.key === 'Escape' || e.key === 'a') {
                toggleActivity(false);
                e.preventDefault();
            }
            return;
        }

        switch (e.key) {
            case 'j':
                moveSelection(1);
                e.preventDefault();
                break;
            case 'k':
                moveSelection(-1);
                e.preventDefault();
                break;
            case 'Enter':
                activateSelected();
                e.preventDefault();
                break;
            case 'Escape':
                deselect();
                e.preventDefault();
                break;
            case 'a':
                toggleActivity(true);
                e.preventDefault();
                break;
            case 'c':
                // Toggles a needs-you compare-eligible task between the
                // compare view and the single-attempt log.
                if (detail && detail.entry && isNeedsYouCompareKind(detail.entry.kind)) {
                    toggleCompareView();
                    e.preventDefault();
                }
                break;
            case 'd':
                toggleDensity();
                e.preventDefault();
                break;
            case '?':
                toggleHelp(true);
                e.preventDefault();
                break;
            case '[':
                if (detail) { switchStep(-1); e.preventDefault(); }
                break;
            case ']':
                if (detail) { switchStep(1); e.preventDefault(); }
                break;
            case '{':
                if (detail) { switchAttempt(-1); e.preventDefault(); }
                break;
            case '}':
                if (detail) { switchAttempt(1); e.preventDefault(); }
                break;
            case 'g':
                if (detail) { scrollLogTo('top'); e.preventDefault(); }
                break;
            case 'G':
                if (detail) { scrollLogTo('bottom'); e.preventDefault(); }
                break;
            case 'f':
                if (detail && !detail.compareMode) { toggleLogFollow(); e.preventDefault(); }
                break;
            case 'r':
                // 'r' releases a needs-you task's claim when one is open
                // (pre-existing binding); otherwise it cycles the repo
                // sub-tabs (no-op on a legacy project) — see
                // docs/design/console-repo-grouping-mock.html, option 1.
                if (detail && hasNeedsYouAction('release')) {
                    releaseTask();
                    e.preventDefault();
                } else if (ConsoleTabs.repoNamesForProject(currentProject())) {
                    switchRepo(1);
                    e.preventDefault();
                }
                break;
            case 'R':
                if (ConsoleTabs.repoNamesForProject(currentProject())) {
                    selectRepo('', { pushHistory: true });
                    e.preventDefault();
                }
                break;
            case 'x':
                if (detail && hasNeedsYouAction('close')) { closeTask(); e.preventDefault(); }
                break;
            default:
                break;
        }
    });

    function toggleHelp(show) {
        document.getElementById('console-help-overlay').hidden = !show;
        if (show) renderHelpPerf();
    }
    document.getElementById('console-help-close').addEventListener('click', function () { toggleHelp(false); });

    // renderHelpPerf snapshots a few cheap counters into the help overlay so
    // a slow/frozen tab can be diagnosed after the fact ("which one blew
    // up") without attaching devtools mid-incident: how many lines are
    // buffered vs actually in the DOM, how many times the stream has had to
    // reconnect, and how long the last coalesced render took (see
    // flushPendingAppend).
    function renderHelpPerf() {
        var el = document.getElementById('console-help-perf');
        if (!el) return;
        var pre = document.getElementById('console-log-content');
        el.textContent = [
            'stream lines: ' + (detail ? detail.allLines.length.toLocaleString() : 0),
            'DOM log lines: ' + (pre ? pre.children.length.toLocaleString() : 0),
            'reconnects: ' + (state.reconnectCount || 0),
            'last render: ' + (lastLogRenderMs != null ? lastLogRenderMs.toFixed(1) + 'ms' : '—')
        ].join(' · ');
    }

    // ---------- activity ticker & stream ----------

    function loadTicker() {
        var slug = state.activeSlug;
        var tickerEl = document.getElementById('console-ticker');
        if (!slug) {
            tickerEl.textContent = '—';
            return Promise.resolve();
        }
        return fetch('/api/activity?project=' + encodeURIComponent(slug) + '&limit=' + TICKER_ENTRY_LIMIT)
            .then(function (r) { return r.json(); })
            .then(function (resp) {
                if (slug !== state.activeSlug) return; // stale response from a since-abandoned project
                renderTicker(tickerEl, (resp && resp.entries) || []);
            })
            .catch(function () {});
    }

    // renderTicker packs the most recent activity entries (newest first,
    // matching /api/activity's order) into the single ellipsised foot line —
    // it is the widest thing in the foot because it is the only content, so
    // as many recent entries as fit are shown rather than just the latest
    // one. Failed entries are coloured --bad inline; everything else stays
    // --tx2 (inherited).
    function renderTicker(tickerEl, entries) {
        tickerEl.innerHTML = '';
        if (!entries.length) {
            tickerEl.textContent = '—';
            return;
        }
        entries.forEach(function (entry, i) {
            if (i > 0) tickerEl.appendChild(document.createTextNode(' · '));
            var frag = document.createElement('span');
            if (entry.failure) frag.className = 'console-ticker-frag-bad';
            frag.textContent = formatTickerTime(entry.ts) + ' ' + entry.text;
            tickerEl.appendChild(frag);
        });
    }

    function formatTickerTime(iso) {
        if (!iso) return '';
        var d = new Date(iso);
        if (isNaN(d.getTime())) return '';
        return d.toTimeString().slice(0, 8);
    }

    function startTickerPolling() {
        stopTickerPolling();
        state.tickerTimer = setInterval(loadTicker, TICKER_POLL_MS);
    }

    function stopTickerPolling() {
        if (state.tickerTimer) {
            clearInterval(state.tickerTimer);
            state.tickerTimer = null;
        }
    }

    document.getElementById('console-ticker').addEventListener('click', function () { toggleActivity(true); });

    function toggleActivity(show) {
        state.activity.open = show;
        document.getElementById('console-activity-overlay').hidden = !show;
        if (show) loadActivityStream(true);
    }
    document.getElementById('console-activity-close').addEventListener('click', function () { toggleActivity(false); });
    document.getElementById('console-activity-load-earlier').addEventListener('click', function () { loadActivityStream(false); });

    document.getElementById('console-activity-scope-project').addEventListener('change', function () {
        state.activity.scope = 'project';
        loadActivityStream(true);
    });
    document.getElementById('console-activity-scope-all').addEventListener('change', function () {
        state.activity.scope = 'all';
        loadActivityStream(true);
    });
    document.getElementById('console-activity-failures-only').addEventListener('change', function (e) {
        state.activity.failuresOnly = e.target.checked;
        loadActivityStream(true);
    });

    function activityStreamURL(cursor) {
        var params = new URLSearchParams();
        if (state.activity.scope === 'project' && state.activeSlug) params.set('project', state.activeSlug);
        if (state.activity.failuresOnly) params.set('failures_only', '1');
        if (cursor) params.set('before', cursor);
        return '/api/activity?' + params.toString();
    }

    function loadActivityStream(initial) {
        if (initial) {
            state.activity.entries = [];
            state.activity.cursor = null;
        }
        return fetch(activityStreamURL(initial ? null : state.activity.cursor))
            .then(function (r) { return r.json(); })
            .then(function (resp) {
                var entries = (resp && resp.entries) || [];
                state.activity.entries = state.activity.entries.concat(entries);
                state.activity.cursor = resp && resp.cursor;
                renderActivityStream();
            })
            .catch(function () {});
    }

    function renderActivityStream() {
        var list = document.getElementById('console-activity-list');
        list.innerHTML = '';

        if (!state.activity.entries.length) {
            var empty = document.createElement('div');
            empty.className = 'console-activity-empty';
            empty.textContent = 'No activity.';
            list.appendChild(empty);
        }

        state.activity.entries.forEach(function (entry) {
            var row = document.createElement('div');
            row.className = 'console-activity-row' + (entry.failure ? ' console-activity-row-failure' : '');

            var time = document.createElement('span');
            time.className = 'console-activity-row-time';
            time.textContent = formatTimestamp(entry.ts);
            row.appendChild(time);

            if (state.activity.scope === 'all' && entry.project_label) {
                var proj = document.createElement('span');
                proj.className = 'console-activity-row-project';
                proj.textContent = entry.project_label;
                row.appendChild(proj);
            }

            var text = document.createElement('span');
            text.className = 'console-activity-row-text';
            text.textContent = entry.text;
            row.appendChild(text);

            list.appendChild(row);
        });

        var earlierBtn = document.getElementById('console-activity-load-earlier');
        earlierBtn.hidden = !state.activity.cursor;
    }

    // ---------- centre pane: entry point ----------

    // renderCentrePane opens (or clears) the task-detail pane for a stack
    // row. entry/group come from the task stack (see rowKey); group is null
    // when the task was opened via a direct URL that isn't in the currently
    // loaded stack window.
    function renderCentrePane(entry, group) {
        stopDetail();

        var el = document.getElementById('console-centre');
        el.innerHTML = '';

        if (!entry) {
            var empty = document.createElement('div');
            empty.className = 'console-centre-empty';
            empty.textContent = 'Select a task from the stack.';
            el.appendChild(empty);
            renderFootKeys();
            return;
        }

        detail = {
            taskId: entry.task_id || '',
            title: entry.title || entry.task_id || entry.run_id || '(untitled)',
            entry: entry,
            group: group,
            attempts: [],
            attemptIndex: -1,
            run: null,
            scopedStep: null,
            scopeArchiveLines: [],   // backfill from /output when the stream has no history for the scope
            scopeArchiveState: 'none', // 'none' | 'loading' | 'done'
            allLines: [],
            allLinesBytes: 0,       // approximate byte size of allLines' content, for the byte cap (see enforceLineCap)
            linesTrimmed: 0,        // count of lines enforceLineCap has evicted this stream, for the earlier-button notice
            pendingAppend: [],      // lines queued for the next coalesced DOM flush (see appendLine/flushPendingAppend)
            flushScheduled: false,
            logKind: 'attempt', // 'attempt' | 'run' — which /api/{kind}s/{id}/stream to use
            logId: '',
            logStatus: 'live',
            logFollow: true,
            logWrap: false,
            logTypeFilter: 'all',
            logSkipped: 0,
            streamPausedForVisibility: false, // set when the detail EventSource was closed because the tab was hidden too long (see visibilitychange handling)
            eventSource: null,
            pollTimer: null,
            threadLoadedFor: '', // run id the thread panel was last loaded for, '' = not loaded
            // compareMode defaults on for a needs-you task whose attention
            // kind is stale-claim/repeat-failure (see isNeedsYouCompareKind);
            // 'c' toggles it off/on for the rest of this session.
            compareMode: group === 'needs_you' && isNeedsYouCompareKind(entry.kind)
        };

        renderDetailShell();
        renderWhyLine();
        renderFootKeys();

        if (!detail.taskId) {
            // Ad-hoc run (no task record) — there's exactly one implicit attempt.
            selectAdhocRun(entry.run_id);
            return;
        }

        loadAttempts();
    }

    function stopDetail() {
        stopDetailPoll();
        stopLogStream();
        detail = null;
    }

    // ---------- centre pane: shell + attempts ----------

    function renderDetailShell() {
        var el = document.getElementById('console-centre');
        el.innerHTML = '';

        var header = document.createElement('div');
        header.className = 'console-task-header';
        header.id = 'console-task-header';
        el.appendChild(header);

        var whyLine = document.createElement('div');
        whyLine.className = 'console-why-line';
        whyLine.id = 'console-why-line';
        whyLine.hidden = true;
        el.appendChild(whyLine);

        var actionPanel = document.createElement('div');
        actionPanel.className = 'console-action-panel';
        actionPanel.id = 'console-action-panel';
        actionPanel.hidden = true;
        el.appendChild(actionPanel);

        var facts = document.createElement('dl');
        facts.className = 'console-facts-row';
        facts.id = 'console-facts-block';
        el.appendChild(facts);

        var strip = document.createElement('div');
        strip.className = 'console-step-strip';
        strip.id = 'console-step-strip';
        el.appendChild(strip);

        var threadPanel = document.createElement('div');
        threadPanel.className = 'console-thread-panel';
        threadPanel.id = 'console-thread-panel';
        threadPanel.hidden = true;
        el.appendChild(threadPanel);

        var logPane = document.createElement('div');
        logPane.className = 'console-log-pane';
        logPane.id = 'console-log-pane';
        el.appendChild(logPane);
    }

    function loadAttempts() {
        var taskId = detail.taskId;
        fetch('/api/projects/' + encodeURIComponent(state.activeSlug) + '/tasks/' + encodeURIComponent(taskId) + '/attempts')
            .then(function (r) {
                if (!r.ok) throw new Error('task not found');
                return r.json();
            })
            .then(function (data) {
                if (!detail || detail.taskId !== taskId) return; // stale — user navigated away
                detail.attempts = data.attempts || [];
                detail.title = data.title || detail.title;
                if (!detail.attempts.length) {
                    renderNoAttempts();
                    return;
                }
                // Default to the attempt matching the entry's run_id (i.e. the
                // one the user actually clicked in the stack), else the latest.
                var startIndex = detail.attempts.length - 1;
                if (detail.entry && detail.entry.run_id) {
                    for (var i = 0; i < detail.attempts.length; i++) {
                        if (detail.attempts[i].run_id === detail.entry.run_id) { startIndex = i; break; }
                    }
                }
                selectAttempt(startIndex);
            })
            .catch(function () {
                if (!detail || detail.taskId !== taskId) return;
                renderTaskNotFound();
            });
    }

    function selectAttempt(index) {
        if (!detail) return;
        detail.attemptIndex = index;
        detail.scopedStep = null;
        detail.scopeArchiveLines = [];
        detail.scopeArchiveState = 'none';
        stopDetailPoll();

        var attempt = detail.attempts[index];
        renderLogArea();

        fetchRunDetail(attempt.run_id).then(function (run) {
            if (!detail || detail.attempts[detail.attemptIndex] !== attempt) return; // stale
            applyRunDetail(run);
        }).catch(function () {
            if (!detail || detail.attempts[detail.attemptIndex] !== attempt) return;
            renderRunLoadError();
        });
    }

    function switchAttempt(delta) {
        if (!detail || !detail.attempts.length) return;
        var next = detail.attemptIndex + delta;
        if (next < 0 || next >= detail.attempts.length) return;
        selectAttempt(next);
    }

    function selectAdhocRun(runId) {
        detail.attempts = [{ attempt_num: 1, attempt_id: '', run_id: runId, outcome: '', started_at: '', duration: '' }];
        detail.attemptIndex = 0;
        renderLogPaneShell();
        startDetailLogStream('run', runId);
        fetchRunDetail(runId).then(function (run) {
            if (!detail) return;
            detail.title = run.title || detail.title;
            applyRunDetail(run);
        }).catch(function () {
            renderRunLoadError();
        });
    }

    function fetchRunDetail(runId) {
        return fetch('/api/runs/' + encodeURIComponent(runId)).then(function (r) {
            if (!r.ok) throw new Error('run not found');
            return r.json();
        });
    }

    function applyRunDetail(run) {
        detail.run = run;
        renderHeader(run);
        renderFootKeys();
        renderFactsRow(run);
        renderStepStrip(run);
        if (computeHeaderState(run) === 'parked') {
            showThreadPanel(run);
        } else {
            hideThreadPanel();
        }
        // A poll can change what the current scope means — a workflow step
        // whose child run just appeared should start including its lines,
        // and a step that just finished with nothing in the stream flips
        // the placeholder from "waiting" to "no output" (see
        // scopePlaceholderText) — re-render so that doesn't wait on the
        // next streamed line.
        if (detail.scopedStep) renderLogLines();
        manageDetailPoll(run);
    }

    function manageDetailPoll(run) {
        stopDetailPoll();
        if (run.state === 'running' || run.state === 'pending' || run.state === 'waiting' || run.state === 'parked') {
            detail.pollTimer = setInterval(function () {
                var attempt = detail.attempts[detail.attemptIndex];
                if (!attempt) return;
                fetchRunDetail(attempt.run_id).then(function (fresh) {
                    if (!detail) return;
                    applyRunDetail(fresh);
                }).catch(function () {});
            }, 2000);
        }
    }

    function stopDetailPoll() {
        if (detail && detail.pollTimer) {
            clearInterval(detail.pollTimer);
            detail.pollTimer = null;
        }
    }

    function renderNoAttempts() {
        var el = document.getElementById('console-facts-block');
        if (!el) return;
        appendFactRow(el, 'status', 'No attempts recorded for this task.');
    }

    function renderTaskNotFound() {
        var el = document.getElementById('console-centre');
        el.innerHTML = '';
        var msg = document.createElement('div');
        msg.className = 'console-centre-empty';
        msg.textContent = 'Task not found.';
        el.appendChild(msg);
    }

    function renderRunLoadError() {
        var el = document.getElementById('console-facts-block');
        if (!el) return;
        appendFactRow(el, 'status', 'Failed to load run detail.');
    }

    // ---------- centre pane: header + actions ----------

    // computeHeaderState maps a run (plus the stack group the task was
    // opened from) onto one of the six states the header actions/pill key
    // off: needs_you, running, queued, done, parked, or the raw run state
    // as a fallback.
    function computeHeaderState(run) {
        if (detail.group === 'needs_you') return 'needs_you';
        if (!run) return 'loading';
        switch (run.state) {
            case 'running':
            case 'waiting':
                return 'running';
            case 'pending':
                return 'queued';
            case 'parked':
                return 'parked';
            case 'succeeded':
            case 'failed':
            case 'cancelled':
                return 'done';
            default:
                return run.state || 'unknown';
        }
    }

    // headerPillColorClass maps a header state onto one of the mock's four
    // pill colors (run/ok/bad/warn) plus a neutral fallback for states the
    // mock doesn't depict (queued, parked, cancelled/stopped).
    function headerPillColorClass(headerState, run) {
        switch (headerState) {
            case 'running': return 'console-task-pill-run';
            case 'needs_you': return 'console-task-pill-warn';
            case 'queued': return 'console-task-pill-warn';
            case 'done':
                if (run.state === 'succeeded') return 'console-task-pill-ok';
                if (run.state === 'failed') return 'console-task-pill-bad';
                return 'console-task-pill-neutral';
            default: return 'console-task-pill-neutral';
        }
    }

    function headerPillLabel(headerState, run) {
        if (headerState === 'done') return run.state;
        if (headerState === 'needs_you') return 'needs you';
        if (headerState === 'parked' && run.parked_seconds) return 'parked · ' + formatDuration(run.parked_seconds);
        if (headerState === 'running' && run.state === 'waiting') return 'waiting';
        return headerState;
    }

    function renderHeader(run) {
        var el = document.getElementById('console-task-header');
        if (!el) return;
        el.innerHTML = '';

        var id = document.createElement('span');
        id.className = 'console-task-id';
        id.textContent = detail.taskId || (run && run.id) || '';
        el.appendChild(id);

        var headerState = computeHeaderState(run);
        var pill = document.createElement('span');
        pill.className = 'console-task-pill ' + headerPillColorClass(headerState, run);
        pill.textContent = headerPillLabel(headerState, run);
        el.appendChild(pill);

        var title = document.createElement('span');
        title.className = 'console-task-title';
        title.textContent = detail.title;
        el.appendChild(title);

        var actions = document.createElement('div');
        actions.className = 'console-header-actions';

        if (headerState === 'running') {
            actions.appendChild(actionButton('Console', function () { showConsoleOutput(run); }));
            actions.appendChild(actionButton('Workflow', function () { showWorkflowInfo(run); }));
            actions.appendChild(actionButton('Cancel', function () { cancelRun(run); }, 'btn-danger'));
        } else if (headerState === 'queued') {
            actions.appendChild(actionButton('Cancel', function () { cancelRun(run); }, 'btn-danger'));
        } else if (headerState === 'parked') {
            actions.appendChild(actionButton('Cancel', function () { cancelRun(run); }, 'btn-danger'));
        } else if (headerState === 'done') {
            actions.appendChild(actionButton('Open branch', function () { showBranch(run); }));
            actions.appendChild(actionButton('Diff', function () { showDiff(run); }));
            if (run.container_state === 'available' || run.container_state === 'stopped') {
                actions.appendChild(actionButton('Delete container', function () { deleteContainerForRun(run); }, 'btn-danger'));
            }
        } else if (headerState === 'needs_you') {
            renderNeedsYouActions(actions);
        }
        el.appendChild(actions);
    }

    // isNeedsYouCompareKind reports whether an attention Kind gets the full
    // needs-you treatment (why-line + compare log view) — stale-claim and
    // repeat-failure both name a specific task with an attempt history to
    // compare; other kinds (parked, long-poll, builtin-failures) keep the
    // ordinary single-attempt view.
    function isNeedsYouCompareKind(kind) {
        return kind === 'stale-claim' || kind === 'repeat-failure';
    }

    // renderWhyLine shows the attention item's one-sentence Reason under the
    // header for compare-kind needs-you tasks. Independent of run/attempt
    // load, since it only depends on the stack entry that was clicked.
    function renderWhyLine() {
        var el = document.getElementById('console-why-line');
        if (!el || !detail) return;
        if (detail.group === 'needs_you' && isNeedsYouCompareKind(detail.entry.kind) && detail.entry.reason) {
            el.textContent = detail.entry.reason;
            el.hidden = false;
        } else {
            el.hidden = true;
        }
    }

    // renderNeedsYouActions renders whichever action buttons apply to the
    // open needs-you item, driven entirely by the attention item's own
    // Actions list (see internal/attention) — release/close/run-once for
    // stale-claim & repeat-failure, mute for builtin-failures. Parked and
    // long-poll items declare no button handled here, matching "Needs-you
    // ... show no actions yet" until their own tickets add them.
    function renderNeedsYouActions(actions) {
        var entry = detail.entry || {};

        if (hasNeedsYouAction('release')) {
            actions.appendChild(actionButton('Release claim', function () { releaseTask(); }));
        }
        if (hasNeedsYouAction('close')) {
            var closeBtn = actionButton('Close in tracker', function () { closeTask(); }, 'btn-danger');
            if (!entry.close_available) {
                closeBtn.disabled = true;
                closeBtn.title = 'Define a "close-task" or "cancel-task" host workflow to enable this.';
            }
            actions.appendChild(closeBtn);
        }
        if (hasNeedsYouAction('run-once')) {
            actions.appendChild(actionButton('Run once…', function () { openRunOncePanel(); }));
        }
        if (hasNeedsYouAction('mute')) {
            actions.appendChild(actionButton('Mute', function () { muteAttentionItem(); }));
        }
    }

    // hasNeedsYouAction reports whether the open needs-you item's own
    // Actions list (see internal/attention) offers the named action —
    // shared by renderNeedsYouActions (which buttons to draw), the 'r'/'x'
    // keyboard shortcuts, and the foot key hints (which hints are truthful).
    function hasNeedsYouAction(name) {
        var available = (detail && detail.entry && detail.entry.actions) || [];
        return available.indexOf(name) !== -1;
    }

    // ---------- foot key hints ----------

    // footKeySpec returns the short, contextual set of key hints for the
    // foot bar (see renderFootKeys) — it changes with the selected task's
    // state rather than always listing every shortcut, so it never
    // advertises an action that doesn't apply to what's open. g/G and the
    // log filter hint live in the log bar instead of here (log-pane
    // ticket); the full shortcut list stays behind '?'.
    function footKeySpec() {
        var headerState = detail ? computeHeaderState(detail.run) : null;

        if (headerState === 'needs_you') {
            var hints = [
                { keys: ['j', 'k'], label: 'task' },
                { keys: ['[', ']'], label: 'step' },
                { keys: ['⇧[', '⇧]'], label: 'attempt' }
            ];
            if (hasNeedsYouAction('release')) hints.push({ keys: ['r'], label: 'release' });
            if (hasNeedsYouAction('close')) hints.push({ keys: ['x'], label: 'close' });
            return hints;
        }

        if (headerState === 'running') {
            return [
                { keys: ['j', 'k'], label: 'task' },
                { keys: ['[', ']'], label: 'step' },
                { keys: ['⇧[', '⇧]'], label: 'attempt' },
                { keys: ['f'], label: 'follow' },
                { keys: ['a'], label: 'activity' }
            ];
        }

        if (detail) {
            return [
                { keys: ['j', 'k'], label: 'task' },
                { keys: ['[', ']'], label: 'step' },
                { keys: ['⇧[', '⇧]'], label: 'attempt' },
                { keys: ['a'], label: 'activity' }
            ];
        }

        var base = [
            { keys: ['j', 'k'], label: 'task' },
            { keys: ['enter'], label: 'open' },
            { keys: ['a'], label: 'activity' }
        ];
        if (ConsoleTabs.repoNamesForProject(currentProject())) base.push({ keys: ['r'], label: 'repo' });
        return base;
    }

    // The daemon version is static for the life of the page (baked into the
    // template at render time), so this only needs to run once at boot.
    function renderFooterVersion() {
        var el = document.getElementById('console-daemon-version');
        if (el) el.textContent = root.dataset.clocheVersion || '';
    }

    function renderFootKeys() {
        var el = document.getElementById('console-keys');
        if (!el) return;
        el.innerHTML = '';
        footKeySpec().forEach(function (hint) {
            var span = document.createElement('span');
            hint.keys.forEach(function (key, i) {
                if (i > 0) span.appendChild(document.createTextNode('/'));
                var kbd = document.createElement('kbd');
                kbd.textContent = key;
                span.appendChild(kbd);
            });
            span.appendChild(document.createTextNode(' ' + hint.label));
            el.appendChild(span);
        });
    }

    // afterNeedsYouAction refreshes the task stack in place (no page reload)
    // after release/close/run-once/mute, and reloads the open task's
    // attempts so the centre pane reflects the new state too.
    function afterNeedsYouAction() {
        loadStack(false); // incremental refresh — the ETag is now stale, so this still fetches fresh data
        if (detail && detail.taskId) loadAttempts();
    }

    function releaseTask() {
        if (!detail || !detail.taskId) return;
        fetch('/api/projects/' + encodeURIComponent(state.activeSlug) + '/tasks/' + encodeURIComponent(detail.taskId) + '/release', { method: 'POST' })
            .then(afterNeedsYouAction)
            .catch(function () {});
    }

    function closeTask() {
        if (!detail || !detail.taskId) return;
        fetch('/api/projects/' + encodeURIComponent(state.activeSlug) + '/tasks/' + encodeURIComponent(detail.taskId) + '/close', { method: 'POST' })
            .then(function (r) {
                return r.json().catch(function () { return {}; }).then(function (body) { return { ok: r.ok, body: body }; });
            })
            .then(function (result) {
                if (!result.ok) {
                    showActionPanel('Close in tracker', actionPre(result.body.hint || result.body.error || 'Failed to close task.'));
                    return;
                }
                afterNeedsYouAction();
            })
            .catch(function () {});
    }

    function muteAttentionItem() {
        if (!detail || !detail.entry || !detail.entry.key) return;
        fetch('/api/projects/' + encodeURIComponent(state.activeSlug) + '/attention/mute', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ key: detail.entry.key })
        }).then(afterNeedsYouAction).catch(function () {});
    }

    function openRunOncePanel() {
        if (!detail) return;
        var wrap = document.createElement('div');
        wrap.className = 'console-run-once-form';

        var wfLabel = document.createElement('label');
        wfLabel.textContent = 'Workflow';
        wrap.appendChild(wfLabel);
        var wfInput = document.createElement('input');
        wfInput.type = 'text';
        wfInput.placeholder = 'e.g. develop';
        wrap.appendChild(wfInput);

        var promptLabel = document.createElement('label');
        promptLabel.textContent = 'Prompt (optional)';
        wrap.appendChild(promptLabel);
        var promptInput = document.createElement('textarea');
        wrap.appendChild(promptInput);

        var status = document.createElement('p');
        status.className = 'console-facts-note';
        wrap.appendChild(status);

        var runBtn = document.createElement('button');
        runBtn.type = 'button';
        runBtn.className = 'btn btn-sm btn-primary';
        runBtn.textContent = 'Run once';
        runBtn.addEventListener('click', function () {
            var workflow = wfInput.value.trim();
            if (!workflow) return;
            runBtn.disabled = true;
            status.textContent = 'Dispatching…';
            fetch('/api/projects/' + encodeURIComponent(state.activeSlug) + '/tasks/' + encodeURIComponent(detail.taskId) + '/run-once', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ workflow: workflow, prompt: promptInput.value })
            }).then(function (r) { return r.json(); }).then(function (body) {
                runBtn.disabled = false;
                if (body.run_id) {
                    hideActionPanel();
                    afterNeedsYouAction();
                } else {
                    status.textContent = body.error || 'Failed to dispatch run.';
                }
            }).catch(function () {
                runBtn.disabled = false;
                status.textContent = 'Failed to dispatch run.';
            });
        });
        wrap.appendChild(runBtn);

        showActionPanel('Run once', wrap);
    }

    function actionButton(label, onClick, extraClass) {
        var btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'btn btn-sm ' + (extraClass || 'btn-secondary');
        btn.textContent = label;
        btn.addEventListener('click', onClick);
        return btn;
    }

    function showActionPanel(title, bodyNode) {
        var panel = document.getElementById('console-action-panel');
        if (!panel) return;
        panel.innerHTML = '';

        var headRow = document.createElement('div');
        headRow.className = 'console-action-panel-head';
        var h = document.createElement('h3');
        h.textContent = title;
        headRow.appendChild(h);
        var close = document.createElement('button');
        close.type = 'button';
        close.className = 'btn btn-sm btn-secondary';
        close.textContent = 'Close';
        close.addEventListener('click', hideActionPanel);
        headRow.appendChild(close);
        panel.appendChild(headRow);

        panel.appendChild(bodyNode);
        panel.hidden = false;
    }

    function hideActionPanel() {
        var panel = document.getElementById('console-action-panel');
        if (panel) panel.hidden = true;
    }

    function actionPre(loadingText) {
        var pre = document.createElement('pre');
        pre.className = 'console-action-pre';
        pre.textContent = loadingText;
        return pre;
    }

    function showConsoleOutput(run) {
        var pre = actionPre('Loading…');
        showActionPanel('Console (raw container output)', pre);
        fetch('/api/runs/' + encodeURIComponent(run.id) + '/console')
            .then(function (r) { return r.ok ? r.text() : Promise.reject(); })
            .then(function (text) { pre.textContent = text || '(empty)'; })
            .catch(function () { pre.textContent = 'No container output available.'; });
    }

    function showWorkflowInfo(run) {
        var pre = actionPre('Loading…');
        showActionPanel('Workflow: ' + run.workflow_name, pre);
        fetch('/api/projects/' + encodeURIComponent(state.activeSlug) + '/workflows')
            .then(function (r) { return r.json(); })
            .then(function (workflows) {
                var wf = null;
                (workflows || []).forEach(function (w) { if (w.name === run.workflow_name) wf = w; });
                if (!wf) { pre.textContent = 'Workflow definition not found.'; return; }
                var lines = ['Steps:'];
                (wf.steps || []).forEach(function (s) { lines.push('  ' + s.name + ' (' + s.type + ')'); });
                lines.push('', 'Wires:');
                (wf.wires || []).forEach(function (wr) { lines.push('  ' + wr.from + ' :' + wr.result + ' -> ' + wr.to); });
                pre.textContent = lines.join('\n');
            })
            .catch(function () { pre.textContent = 'Failed to load workflow.'; });
    }

    function showBranch(run) {
        var pre = actionPre('Loading…');
        showActionPanel('Result branch', pre);
        fetch('/api/runs/' + encodeURIComponent(run.id) + '/branch')
            .then(function (r) { return r.json(); })
            .then(function (data) {
                var branches = data.branches || [];
                if (!branches.length) { pre.textContent = 'No result branch recorded for this run.'; return; }
                pre.textContent = branches.map(function (b) {
                    return (b.repo ? b.repo + ': ' : '') + b.branch;
                }).join('\n');
            })
            .catch(function () { pre.textContent = 'Failed to load branch info.'; });
    }

    function showDiff(run) {
        var pre = actionPre('Loading…');
        pre.classList.add('console-action-diff');
        showActionPanel('Diff', pre);
        fetch('/api/runs/' + encodeURIComponent(run.id) + '/diff')
            .then(function (r) { return r.ok ? r.text() : Promise.reject(); })
            .then(function (text) { pre.textContent = text || '(no changes)'; })
            .catch(function () { pre.textContent = 'No diff available for this run.'; });
    }

    // showStepInput opens the action panel on the exact input a step ran
    // with — one block per execution attempt (a retried or resumed step
    // keeps its original prompt alongside the retry prompt). Served by
    // /api/runs/{id}/steps/{step}/input, deliberately separate from the
    // step's log output.
    function showStepInput(step) {
        var body = document.createElement('div');
        body.className = 'console-step-input';
        var pre = actionPre('Loading…');
        body.appendChild(pre);
        showActionPanel('Input · ' + step.step_name, body);
        fetch('/api/runs/' + encodeURIComponent(step.run_id) + '/steps/' + encodeURIComponent(step.step_name) + '/input')
            .then(function (r) { return r.ok ? r.json() : Promise.reject(); })
            .then(function (data) {
                var inputs = data.inputs || [];
                body.innerHTML = '';
                if (!inputs.length) {
                    body.appendChild(actionPre('No input recorded for this step.'));
                    return;
                }
                inputs.forEach(function (entry) {
                    var head = document.createElement('div');
                    head.className = 'console-step-input-head';
                    head.textContent = 'attempt ' + entry.attempt + ' · ' + entry.kind +
                        (entry.created_at ? ' · ' + entry.created_at : '');
                    body.appendChild(head);
                    var content = actionPre(entry.content || '(empty)');
                    content.classList.add('console-step-input-pre');
                    body.appendChild(content);
                });
            })
            .catch(function () { pre.textContent = 'Failed to load step input.'; });
    }

    function cancelRun(run) {
        fetch('/api/runs/' + encodeURIComponent(run.id) + '/stop', { method: 'POST' })
            .then(function () { return fetchRunDetail(run.id); })
            .then(function (fresh) { if (detail && detail.run && detail.run.id === run.id) applyRunDetail(fresh); })
            .catch(function () {});
    }

    function deleteContainerForRun(run) {
        fetch('/api/runs/' + encodeURIComponent(run.id) + '/container', { method: 'DELETE' })
            .then(function () { return fetchRunDetail(run.id); })
            .then(function (fresh) { if (detail && detail.run && detail.run.id === run.id) applyRunDetail(fresh); })
            .catch(function () {});
    }

    // ---------- centre pane: facts row + attempt chips ----------

    // renderFactsRow builds the merged key/value block: at most two dt/dd
    // rows (a leading "run"/"attempt" row with the core run facts, and a
    // "status" row folding in retry reason/error/timing), so the header
    // never grows past two rows before the step strip regardless of how
    // many facts a run has. Keys render in --mu (dt), values in --tx (dd,
    // the block's inherited text color) — see .console-facts-row.
    function renderFactsRow(run) {
        var container = document.getElementById('console-facts-block');
        if (!container) return;
        container.innerHTML = '';

        factRowsForRun(run).forEach(function (row) {
            appendFactRow(container, row.label, row.text, row.chips);
        });
    }

    // appendFactRow adds one dt/dd pair to a .console-facts-row container.
    // chips (when given) are interactive nodes (e.g. attempt tabs) prepended
    // to the value cell ahead of the plain-text fact summary.
    function appendFactRow(container, label, text, chips) {
        var dt = document.createElement('dt');
        dt.textContent = label;
        container.appendChild(dt);

        var dd = document.createElement('dd');
        if (chips) {
            dd.appendChild(chips);
            if (text) dd.appendChild(document.createTextNode(' · '));
        }
        if (text) dd.appendChild(document.createTextNode(text));
        container.appendChild(dd);
    }

    // renderAttemptChips renders the "1 s6hh 2 l0xa 3 vtmf" chip group —
    // bordered chips, current attempt amber-filled (.console-attempt-chip-on),
    // failed attempts red (.console-attempt-chip-bad). Chips stay clickable
    // for switching and the [ / ] keybinding still calls
    // selectAttempt/switchAttempt. Unchanged from the prior facts-row
    // rendering — just relocated into the merged block's lead row.
    function renderAttemptChips() {
        var chips = document.createElement('span');
        chips.className = 'console-attempt-chips';
        detail.attempts.forEach(function (a, i) {
            var chip = document.createElement('button');
            chip.type = 'button';
            chip.className = 'console-attempt-chip';
            if (i === detail.attemptIndex) chip.classList.add('console-attempt-chip-on');
            if (a.outcome === 'failed') chip.classList.add('console-attempt-chip-bad');
            chip.textContent = a.attempt_num + ' ' + shortId(a.run_id || '');
            chip.title = (a.run_id || '') + ' · ' + (a.outcome || '') + (a.duration ? ' · ' + a.duration : '');
            chip.addEventListener('click', function () { selectAttempt(i); });
            chips.appendChild(chip);
        });
        return chips;
    }

    // factRowsForRun collapses every run fact into the lead row and the
    // retry reason/error/timing into the status row — exactly two dt/dd
    // rows, no matter how many individual facts a run carries.
    function factRowsForRun(run) {
        if (!run) return [{ label: 'status', text: 'Loading…' }];

        var multiAttempt = detail.attempts.length > 1;
        var leadParts = [];
        if (!multiAttempt) leadParts.push(run.id);
        if (run.child_runs && run.child_runs.length) {
            leadParts.push('child ' + run.child_runs.map(function (c) { return c.id; }).join(', '));
        }
        // A run with no container ID never had one (host-only workflow, or a
        // host run before its first container step) — don't call it removed.
        leadParts.push(run.container_id
            ? 'container ' + shortId(run.container_id) + ' (' + (run.container_state || 'removed') + ')'
            : 'container —');
        if (run.token_usage && run.token_usage.length) {
            leadParts.push('tokens ' + run.token_usage.map(function (u) {
                return u.agent_name + ': ' + u.input_tokens + '/' + u.output_tokens;
            }).join(', '));
        }
        // "container start-up" section: one part per container start, phases
        // in order. Absent (no part at all) for runs without recorded timings.
        (run.container_starts || []).forEach(function (st) {
            leadParts.push('container start-up (' + st.kind + ', ' + st.total + '): ' +
                st.phases.map(function (p) { return p.name + ' ' + p.duration; }).join(', '));
        });
        if (run.prompt_file) {
            leadParts.push('prompt ' + run.prompt_file + (run.git_revision ? ' @ ' + run.git_revision : ''));
        }

        var rows = [{
            label: multiAttempt ? 'attempt' : 'run',
            chips: multiAttempt ? renderAttemptChips() : null,
            text: leadParts.join(' · ')
        }];

        var statusParts = [];
        var attempt = detail.attempts[detail.attemptIndex];
        if (attempt && attempt.retry_reason) {
            statusParts.push('retry reason: previous attempt failed at "' + attempt.retry_reason + '"');
        }
        if (run.error_message) {
            statusParts.push('error: ' + run.error_message);
        }
        statusParts.push('timing ' + (run.timing || '—'));
        rows.push({ label: 'status', text: statusParts.join(' · ') });

        return rows;
    }

    function shortId(id) {
        return id.length > 12 ? id.slice(0, 12) : id;
    }

    // ---------- centre pane: step strip ----------

    function renderStepStrip(run) {
        var container = document.getElementById('console-step-strip');
        if (!container) return;
        container.innerHTML = '';

        var steps = run.steps || [];
        if (!steps.length) {
            var empty = document.createElement('div');
            empty.className = 'console-centre-empty';
            empty.textContent = 'No steps recorded yet.';
            container.appendChild(empty);
            return;
        }

        var clusters = clusterSteps(steps);
        var focal = focalStep(clusters);

        clusters.forEach(function (cluster) {
            container.appendChild(renderStepSegment(cluster.step, false, cluster.children.length > 0, cluster.step === focal));
            cluster.children.forEach(function (child) {
                container.appendChild(renderStepSegment(child, true, false, child === focal));
            });
        });
    }

    // focalStep picks the one segment that gets a filled background and a
    // permanently visible duration: the running step if one is live
    // (parent or inlined child), else the first failed step in strip order.
    // Every other cell shows dot + name only, with its duration revealed on
    // hover/focus instead.
    function focalStep(clusters) {
        var flat = [];
        clusters.forEach(function (c) {
            flat.push(c.step);
            c.children.forEach(function (child) { flat.push(child); });
        });
        var running = flat.find(function (s) { return !s.result && !!s.started_at; });
        if (running) return running;
        return flat.find(function (s) { return s.result === 'fail' || s.result === 'error'; }) || null;
    }

    // clusterSteps groups the flattened step list (see flattenRun on the
    // server) into one cluster per depth-0 step, with any depth>0 steps from
    // a spawned child run collected as that cluster's children — steps
    // always arrive with a workflow step immediately followed by its
    // child-run steps, so a single sequential pass suffices.
    function clusterSteps(steps) {
        var clusters = [];
        var current = null;
        steps.forEach(function (s) {
            if (s.depth === 0) {
                current = { step: s, children: [] };
                clusters.push(current);
            } else if (current) {
                current.children.push(s);
            }
        });
        return clusters;
    }

    // renderStepSegment builds one step-strip cell. Only the focal cell (see
    // focalStep) keeps a permanently visible duration and a filled
    // background — every other cell shows just dot + name, with its
    // duration surfaced via the title attribute (native tooltip) and a
    // hover/focus style that reveals the same .console-step-segment-meta
    // text (see style.css), so nothing is truncated to make room for it.
    function renderStepSegment(step, isChild, hasChildren, isFocal) {
        var seg = document.createElement('button');
        seg.type = 'button';
        seg.className = 'console-step-segment' + (isChild ? ' console-step-segment-child' : '');

        var isScoped = detail.scopedStep && detail.scopedStep.run_id === step.run_id && detail.scopedStep.step_name === step.step_name;
        var isLive = !step.result && !!step.started_at;
        if (isScoped) seg.classList.add('console-step-segment-selected');
        if (isLive) seg.classList.add('console-step-segment-live');
        if (isFocal) {
            seg.classList.add('console-step-segment-focal');
            seg.classList.add(isLive ? 'console-step-segment-focal-running' : 'console-step-segment-focal-failed');
        }

        var name = document.createElement('span');
        name.className = 'console-step-segment-name';

        var dot = document.createElement('span');
        dot.className = 'run-dot ' + stepDotClass(step);
        name.appendChild(dot);

        var nameText = document.createElement('span');
        nameText.textContent = step.step_name + (hasChildren ? ' ↳' : '');
        name.appendChild(nameText);

        // Opens the step's recorded input (rendered prompt / script command
        // summary) in the action panel — kept apart from the log pane, which
        // the chip itself scopes. A span rather than a nested button, since
        // the segment is already a button; the click stops here so it
        // doesn't also toggle the log scope.
        var input = document.createElement('span');
        input.className = 'console-step-segment-input';
        input.setAttribute('role', 'button');
        input.setAttribute('tabindex', '0');
        input.setAttribute('aria-label', 'Show input for step ' + step.step_name);
        input.title = 'Show the input this step ran with';
        // Glyph comes from CSS (::before) so the span adds no text to the
        // chip name that focalStep/tests read via textContent.
        input.addEventListener('click', function (ev) { ev.stopPropagation(); showStepInput(step); });
        input.addEventListener('keydown', function (ev) {
            if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); ev.stopPropagation(); showStepInput(step); }
        });
        name.appendChild(input);

        seg.appendChild(name);

        var metaText = step.duration || (isLive ? 'running…' : '');
        if (step.poll_count) {
            metaText += (metaText ? ' · ' : '') + '⟳' + step.poll_count + ' · ' + step.last_poll_at;
        }
        var meta = document.createElement('span');
        meta.className = 'console-step-segment-meta';
        meta.textContent = metaText;
        seg.appendChild(meta);

        if (!isFocal && metaText) seg.title = metaText;

        seg.addEventListener('click', function () { toggleStepScope(step); });
        return seg;
    }

    function stepDotClass(step) {
        if (step.result === 'parked') return 'run-dot-parked';
        if (!step.result) return 'run-dot-running';
        if (step.result === 'fail' || step.result === 'error') return 'run-dot-failed';
        return 'run-dot-succeeded';
    }

    function toggleStepScope(step) {
        if (!detail) return;
        var key = step.run_id + ':' + step.step_name;
        var current = detail.scopedStep ? (detail.scopedStep.run_id + ':' + detail.scopedStep.step_name) : null;
        if (current === key) {
            clearStepScope();
            return;
        }
        scopeToStep(step);
    }

    function scopeToStep(step) {
        if (!detail) return;
        detail.scopedStep = { run_id: step.run_id, step_name: step.step_name };
        detail.scopeArchiveLines = [];
        detail.scopeArchiveState = 'none';
        if (detail.run) renderStepStrip(detail.run);
        updateLogScopeIndicator();
        renderLogLines();
        maybeFetchScopeArchive();
    }

    // switchStep moves the scoped step by delta through the flattened step
    // list (see flattenRun on the server), which is already in strip order —
    // a workflow step immediately followed by its child-run steps — so this
    // walks it directly rather than re-deriving strip order via
    // clusterSteps. Wraps at both ends; with nothing scoped yet, ']' starts
    // at the first step and '[' at the last, same as wrapping from an
    // implicit "before the start" position.
    function switchStep(delta) {
        if (!detail || !detail.run) return;
        var steps = detail.run.steps || [];
        if (!steps.length) return;
        var currentIndex = -1;
        if (detail.scopedStep) {
            for (var i = 0; i < steps.length; i++) {
                if (steps[i].run_id === detail.scopedStep.run_id && steps[i].step_name === detail.scopedStep.step_name) {
                    currentIndex = i;
                    break;
                }
            }
        }
        var next = ((currentIndex + delta) % steps.length + steps.length) % steps.length;
        scopeToStep(steps[next]);
    }

    function clearStepScope() {
        if (!detail) return;
        detail.scopedStep = null;
        detail.scopeArchiveLines = [];
        detail.scopeArchiveState = 'none';
        if (detail.run) renderStepStrip(detail.run);
        updateLogScopeIndicator();
        renderLogLines();
    }

    // scopeStepIndex finds the flat-step-list index (see flattenRun on the
    // server) of a (run_id, step_name) pair, or -1 if it isn't in the
    // current step strip yet.
    function scopeStepIndex(steps, runId, stepName) {
        for (var i = 0; i < steps.length; i++) {
            if (steps[i].run_id === runId && steps[i].step_name === stepName) return i;
        }
        return -1;
    }

    // scopeStepAt returns the step-strip entry a scope points at, or null.
    function scopeStepAt(scope) {
        var steps = (detail.run && detail.run.steps) || [];
        var idx = scopeStepIndex(steps, scope.run_id, scope.step_name);
        return idx === -1 ? null : steps[idx];
    }

    // scopeChildRunIDs returns the set of run ids spawned by the workflow
    // step at idx, keyed by run id. Descendant steps of a workflow step are
    // always contiguous immediately after it in the flattened list at
    // depth > its own depth (see flattenRun's doc comment on the server),
    // so a single forward scan suffices regardless of nesting depth.
    function scopeChildRunIDs(steps, idx) {
        var ids = {};
        if (idx === -1 || !steps[idx].is_workflow) return ids;
        var baseDepth = steps[idx].depth;
        for (var i = idx + 1; i < steps.length; i++) {
            if (steps[i].depth <= baseDepth) break;
            ids[steps[i].run_id] = true;
        }
        return ids;
    }

    // buildScopeFilter returns a predicate matching the lines that belong
    // to a scoped step: its own (run_id, step_name) exactly, plus — when
    // the step spawned a child run (a workflow step like "develop") —
    // every line published under that child run's id, regardless of which
    // of its steps (implement/verify/test/...) produced it. This is what
    // makes scoping a filter over the live stream rather than a fetch: see
    // scopedLines.
    function buildScopeFilter(scope) {
        var steps = (detail.run && detail.run.steps) || [];
        var idx = scopeStepIndex(steps, scope.run_id, scope.step_name);
        var childRunIDs = scopeChildRunIDs(steps, idx);
        return function (line) {
            if (line.run_id === scope.run_id && line.step_name === scope.step_name) return true;
            return !!childRunIDs[line.run_id];
        };
    }

    // isWorkflowScope reports whether the current scope points at a
    // workflow step (one that spawned/will spawn a child run), so callers
    // can decide whether multiple distinct step names may legitimately
    // appear together in the filtered output (see buildLogLineEl).
    function isWorkflowScope() {
        if (!detail.scopedStep) return false;
        var step = scopeStepAt(detail.scopedStep);
        return !!step && !!step.is_workflow;
    }

    // scopedLines returns the lines to render for the current scope: the
    // live stream (detail.allLines) filtered by buildScopeFilter, with any
    // archived backfill (see maybeFetchScopeArchive) merged ahead of it.
    // The archive is never a substitute for the stream — once fetched it
    // stays merged in while further matching lines keep appending live.
    function scopedLines() {
        if (!detail.scopedStep) return detail.allLines;
        var matched = (detail.allLines || []).filter(buildScopeFilter(detail.scopedStep));
        var archive = detail.scopeArchiveLines || [];
        return archive.length ? archive.concat(matched) : matched;
    }

    // maybeFetchScopeArchive backfills a scoped step's output from the
    // archived /output endpoint, but only when the live stream has no
    // lines for it yet — e.g. a completed step whose broadcast history was
    // already cleared, or a step reconnected to after a page reload. A
    // step that already has matching lines streaming in never triggers a
    // fetch. Safe to call repeatedly: it's a no-op once a fetch for the
    // current scope is in flight or has resolved (see scopeArchiveState).
    function maybeFetchScopeArchive() {
        if (!detail || !detail.scopedStep) return;
        var scope = detail.scopedStep;
        var matched = (detail.allLines || []).filter(buildScopeFilter(scope));
        if (matched.length > 0) return;
        if (detail.scopeArchiveState !== 'none') return;
        detail.scopeArchiveState = 'loading';

        var url = '/api/runs/' + encodeURIComponent(scope.run_id) + '/steps/' + encodeURIComponent(scope.step_name) + '/output';
        if (detail.logTypeFilter === 'llm' || detail.logTypeFilter === 'script') {
            url += '?type=' + detail.logTypeFilter;
        }
        var stillScoped = function () {
            return detail && detail.scopedStep && detail.scopedStep.run_id === scope.run_id && detail.scopedStep.step_name === scope.step_name;
        };
        fetch(url)
            .then(function (r) { return r.ok ? r.text() : Promise.reject(); })
            .then(function (text) {
                if (!stillScoped()) return;
                var lineType = detail.logTypeFilter === 'all' ? 'script' : detail.logTypeFilter;
                detail.scopeArchiveLines = text.split('\n').filter(function (l) { return l.length > 0; }).map(function (l) {
                    return { timestamp: '', type: lineType, run_id: scope.run_id, step_name: scope.step_name, content: l };
                });
                detail.scopeArchiveState = 'done';
                renderLogLines();
            })
            .catch(function () {
                if (!stillScoped()) return;
                detail.scopeArchiveState = 'done';
                renderLogLines();
            });
    }

    // scopePlaceholderText decides which message to show when a scope has
    // no lines at all yet (see renderLogLines): a running step just hasn't
    // produced output yet and will update live, while a finished step with
    // nothing in the stream or the archive genuinely has no output.
    function scopePlaceholderText() {
        if (detail.scopeArchiveState === 'loading') return 'Waiting for output…';
        var step = scopeStepAt(detail.scopedStep);
        var finished = !!(step && step.result);
        return finished ? 'No output available for this step.' : 'Waiting for output…';
    }

    // ---------- centre pane: parked thread panel ----------

    // showThreadPanel reveals the help-thread transcript + reply box in
    // place of the log pane, for a run parked awaiting a reply (see
    // computeHeaderState). Loads the transcript once per run id; the detail
    // poll (see manageDetailPoll) re-renders the header/facts/step-strip
    // around it as the parked run's state changes, but doesn't need to
    // reload the transcript on every tick.
    function showThreadPanel(run) {
        var panel = document.getElementById('console-thread-panel');
        var logPane = document.getElementById('console-log-pane');
        if (!panel || !logPane) return;
        logPane.hidden = true;
        panel.hidden = false;

        if (detail.threadLoadedFor === run.id) return;
        loadThreadPanel(run);
    }

    function hideThreadPanel() {
        var panel = document.getElementById('console-thread-panel');
        var logPane = document.getElementById('console-log-pane');
        if (panel) panel.hidden = true;
        if (logPane) logPane.hidden = false;
        if (detail) detail.threadLoadedFor = '';
    }

    function loadThreadPanel(run) {
        var panel = document.getElementById('console-thread-panel');
        panel.innerHTML = '';
        var loading = document.createElement('div');
        loading.className = 'console-centre-empty';
        loading.textContent = 'Loading thread…';
        panel.appendChild(loading);

        fetch('/api/runs/' + encodeURIComponent(run.id) + '/thread')
            .then(function (r) {
                if (!r.ok) throw new Error('thread not available');
                return r.json();
            })
            .then(function (thread) {
                if (!detail || !detail.run || detail.run.id !== run.id) return; // stale — user navigated away
                detail.threadLoadedFor = run.id;
                renderThreadPanel(thread, run);
            })
            .catch(function () {
                if (!detail || !detail.run || detail.run.id !== run.id) return;
                panel.innerHTML = '';
                var err = document.createElement('div');
                err.className = 'console-centre-empty';
                err.textContent = 'Failed to load the help thread for this run.';
                panel.appendChild(err);
            });
    }

    function renderThreadPanel(thread, run) {
        var panel = document.getElementById('console-thread-panel');
        panel.innerHTML = '';

        var head = document.createElement('div');
        head.className = 'console-thread-head';
        var title = document.createElement('h3');
        title.textContent = thread.title || 'Help thread';
        head.appendChild(title);
        var meta = document.createElement('span');
        meta.className = 'console-thread-meta';
        var metaBits = ['Parked ' + formatDuration(run.parked_seconds || 0)];
        if (thread.address) metaBits.push(thread.address);
        meta.textContent = metaBits.join(' · ');
        head.appendChild(meta);
        panel.appendChild(head);

        var transcript = document.createElement('div');
        transcript.className = 'console-thread-transcript';
        (thread.messages || []).forEach(function (m) {
            transcript.appendChild(renderThreadMessage(m));
        });
        panel.appendChild(transcript);

        panel.appendChild(renderThreadReplyBox(run));
    }

    function renderThreadMessage(m) {
        var row = document.createElement('div');
        row.className = 'console-thread-message console-thread-message-' + (m.author === 'user' ? 'user' : 'agent');

        var meta = document.createElement('div');
        meta.className = 'console-thread-message-meta';
        meta.textContent = (m.author === 'user' ? 'You' : 'Agent') + ' · ' + formatTimestamp(m.created_at);
        row.appendChild(meta);

        var body = document.createElement('div');
        body.className = 'console-thread-message-body';
        body.textContent = m.body;
        row.appendChild(body);

        if (m.options && m.options.length) {
            var opts = document.createElement('div');
            opts.className = 'console-thread-message-options';
            opts.textContent = 'Options: ' + m.options.join(', ');
            row.appendChild(opts);
        }

        return row;
    }

    // renderThreadReplyBox builds the reply form. Submitting posts through
    // /api/runs/{id}/thread/reply, which the daemon serves via the same
    // ReplyThread RPC `cloche threads reply` uses (see cmd/cloched wiring),
    // so the run resumes exactly as it would from the CLI. The detail poll
    // (still active while state === 'parked') picks up the resulting state
    // change on its next tick, no manual refresh needed here — a
    // best-effort immediate refresh just makes it feel instant.
    function renderThreadReplyBox(run) {
        var form = document.createElement('form');
        form.className = 'console-thread-reply';

        var textarea = document.createElement('textarea');
        textarea.className = 'console-thread-reply-input';
        textarea.rows = 3;
        textarea.placeholder = 'Reply to resume the run…';
        form.appendChild(textarea);

        var row = document.createElement('div');
        row.className = 'console-thread-reply-row';
        var err = document.createElement('span');
        err.className = 'console-thread-reply-error';
        row.appendChild(err);
        var send = document.createElement('button');
        send.type = 'submit';
        send.className = 'btn btn-sm btn-primary';
        send.textContent = 'Reply';
        row.appendChild(send);
        form.appendChild(row);

        form.addEventListener('submit', function (e) {
            e.preventDefault();
            var body = textarea.value.trim();
            if (!body || send.disabled) return;
            send.disabled = true;
            send.textContent = 'Sending…';
            err.textContent = '';
            fetch('/api/runs/' + encodeURIComponent(run.id) + '/thread/reply', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ body: body })
            }).then(function (r) {
                if (!r.ok) throw new Error('reply failed');
                textarea.value = '';
                send.disabled = false;
                send.textContent = 'Reply';
                return fetchRunDetail(run.id);
            }).then(function (fresh) {
                if (detail && detail.run && detail.run.id === run.id) applyRunDetail(fresh);
            }).catch(function () {
                send.disabled = false;
                send.textContent = 'Reply';
                err.textContent = 'Failed to send reply. Try again.';
            });
        });

        return form;
    }

    // ---------- centre pane: log pane ----------

    // renderLogArea renders whichever log view is currently active for the
    // selected attempt: the compare view (needs-you compare-kind tasks,
    // unless toggled off with 'c') or the ordinary single-attempt streaming
    // log. Always stops any live stream first, since switching modes (or
    // attempts) must not leave a stale EventSource running in the background.
    function renderLogArea() {
        stopLogStream();
        if (detail.compareMode) {
            renderCompareView();
            return;
        }
        renderLogPaneShell();
        var attempt = detail.attempts[detail.attemptIndex];
        if (!attempt) return;
        if (attempt.attempt_id) {
            startDetailLogStream('attempt', attempt.attempt_id);
        } else {
            startDetailLogStream('run', attempt.run_id);
        }
    }

    // toggleCompareView is bound to 'c': flips between the needs-you compare
    // view and the ordinary single-attempt log for the rest of this task's
    // session. No-op for tasks that never had a compare view to begin with.
    function toggleCompareView() {
        if (!detail || !detail.entry || !isNeedsYouCompareKind(detail.entry.kind)) return;
        detail.compareMode = !detail.compareMode;
        renderLogArea();
    }

    // renderCompareView renders one column per failed attempt (newest three,
    // oldest of the three first) inside the log-pane region, each showing
    // the failing step's log trimmed to start at its first failure-looking
    // line — see alignToFirstFailureLine. Falls back to the last up-to-three
    // attempts, failed or not, if none recorded a failing step (e.g. a
    // stale-claim task where the loop simply never came back to reclaim it).
    function renderCompareView() {
        var el = document.getElementById('console-log-pane');
        if (!el) return;
        el.innerHTML = '';

        var toolbar = document.createElement('div');
        toolbar.className = 'console-log-toolbar';
        var label = document.createElement('span');
        label.className = 'badge badge-failed';
        label.textContent = 'Compare view — press c for the single-attempt log';
        toolbar.appendChild(label);
        el.appendChild(toolbar);

        var columnsWrap = document.createElement('div');
        columnsWrap.className = 'console-compare-columns';
        el.appendChild(columnsWrap);

        var attempts = detail.attempts || [];
        var picked = [];
        for (var i = attempts.length - 1; i >= 0 && picked.length < 3; i--) {
            if (attempts[i].failed_step) picked.unshift(attempts[i]);
        }
        if (!picked.length) {
            picked = attempts.slice(Math.max(0, attempts.length - 3));
        }

        if (!picked.length) {
            var empty = document.createElement('div');
            empty.className = 'console-centre-empty';
            empty.textContent = 'No attempts to compare yet.';
            columnsWrap.appendChild(empty);
            return;
        }

        picked.forEach(function (attempt) { columnsWrap.appendChild(buildCompareColumn(attempt)); });
    }

    function buildCompareColumn(attempt) {
        var col = document.createElement('div');
        col.className = 'console-compare-column';

        var head = document.createElement('div');
        head.className = 'console-compare-column-head';
        var headText = '#' + attempt.attempt_num;
        if (attempt.failed_step) headText += ' · ' + attempt.failed_step;
        if (attempt.outcome) headText += ' · ' + attempt.outcome;
        head.textContent = headText;
        col.appendChild(head);

        var pre = document.createElement('pre');
        pre.className = 'console-compare-column-log';

        if (!attempt.failed_step) {
            pre.textContent = 'This attempt did not fail.';
        } else {
            pre.textContent = 'Loading…';
            fetch('/api/runs/' + encodeURIComponent(attempt.run_id) + '/steps/' + encodeURIComponent(attempt.failed_step) + '/output')
                .then(function (r) { return r.ok ? r.text() : Promise.reject(); })
                .then(function (text) { pre.textContent = alignToFirstFailureLine(text) || '(empty)'; })
                .catch(function () { pre.textContent = 'No output available for this step.'; });
        }

        col.appendChild(pre);
        return col;
    }

    // alignToFirstFailureLine trims a step's log to start at the first line
    // that looks like a failure indicator, so the compare columns line up on
    // their respective failures rather than on unrelated leading output.
    // Falls back to the full text when no such line is found.
    function alignToFirstFailureLine(text) {
        var lines = text.split('\n');
        var markerRe = /error|exception|panic|traceback|fail(ed|ure)?|fatal/i;
        for (var i = 0; i < lines.length; i++) {
            if (markerRe.test(lines[i])) return lines.slice(i).join('\n');
        }
        return text;
    }

    // renderLogPaneShell builds the flat log status band (scope, type
    // filter chips, live/follow indicator, and right-aligned meta) plus the
    // scrolling log viewer beneath it. See docs/design/console-restructured-
    // mock.html .m5 .logbar for the reference layout — a status band, not
    // form controls.
    function renderLogPaneShell() {
        var el = document.getElementById('console-log-pane');
        if (!el) return;
        el.innerHTML = '';

        var logbar = document.createElement('div');
        logbar.className = 'console-logbar';

        var scope = document.createElement('button');
        scope.type = 'button';
        scope.id = 'console-log-scope';
        scope.className = 'console-logbar-scope';
        scope.addEventListener('click', clearStepScope);
        logbar.appendChild(scope);

        var chips = document.createElement('span');
        chips.className = 'console-logbar-chips';
        ['all', 'llm', 'script', 'status'].forEach(function (t) {
            var chip = document.createElement('button');
            chip.type = 'button';
            chip.className = 'console-logbar-chip' + (detail.logTypeFilter === t ? ' is-active' : '');
            chip.textContent = t;
            chip.addEventListener('click', function () {
                detail.logTypeFilter = t;
                Array.prototype.forEach.call(chips.children, function (c) {
                    c.classList.toggle('is-active', c === chip);
                });
                if (detail.scopedStep) {
                    // The archive's line type depends on the ?type= query
                    // param it was fetched with, so a filter change needs a
                    // fresh backfill — see maybeFetchScopeArchive.
                    detail.scopeArchiveLines = [];
                    detail.scopeArchiveState = 'none';
                    renderLogLines();
                    maybeFetchScopeArchive();
                } else {
                    renderLogLines();
                }
            });
            chips.appendChild(chip);
        });
        logbar.appendChild(chips);

        var live = document.createElement('button');
        live.type = 'button';
        live.id = 'console-log-status';
        live.className = 'console-logbar-live';
        live.title = 'Toggle follow';
        live.addEventListener('click', toggleLogFollow);
        logbar.appendChild(live);

        var right = document.createElement('span');
        right.className = 'console-logbar-right';

        var count = document.createElement('span');
        count.id = 'console-log-count';
        right.appendChild(count);

        var wrapToggle = document.createElement('button');
        wrapToggle.type = 'button';
        wrapToggle.id = 'console-log-wrap-toggle';
        wrapToggle.className = 'console-logbar-action';
        wrapToggle.textContent = 'wrap: ' + (detail.logWrap ? 'on' : 'off');
        wrapToggle.addEventListener('click', function () {
            detail.logWrap = !detail.logWrap;
            wrapToggle.textContent = 'wrap: ' + (detail.logWrap ? 'on' : 'off');
            applyLogWrap();
        });
        right.appendChild(wrapToggle);

        var hints = document.createElement('span');
        hints.className = 'console-logbar-hints';
        var gKbd = document.createElement('kbd');
        gKbd.textContent = 'g';
        var bigGKbd = document.createElement('kbd');
        bigGKbd.textContent = 'G';
        hints.appendChild(gKbd);
        hints.appendChild(document.createTextNode(' top '));
        hints.appendChild(bigGKbd);
        hints.appendChild(document.createTextNode(' end'));
        right.appendChild(hints);

        logbar.appendChild(right);
        el.appendChild(logbar);

        var viewer = document.createElement('div');
        viewer.className = 'log-viewer console-log-viewer';
        viewer.id = 'console-log-viewer';

        var earlierBtn = document.createElement('button');
        earlierBtn.type = 'button';
        earlierBtn.id = 'console-log-earlier';
        earlierBtn.className = 'load-earlier-btn';
        earlierBtn.textContent = 'Load earlier';
        earlierBtn.hidden = true;
        earlierBtn.addEventListener('click', loadEarlierDetailLogs);
        viewer.appendChild(earlierBtn);

        var pre = document.createElement('pre');
        pre.id = 'console-log-content';
        viewer.appendChild(pre);

        el.appendChild(viewer);

        applyLogWrap();
        setLogStatus(detail.logStatus || 'live');
        updateLogScopeIndicator();
        updateLogCount();
    }

    function applyLogWrap() {
        var pre = document.getElementById('console-log-content');
        if (pre) pre.classList.toggle('console-log-wrap', !!detail.logWrap);
    }

    function updateLogScopeIndicator() {
        var el = document.getElementById('console-log-scope');
        if (el) {
            if (detail.scopedStep) {
                el.textContent = 'log · ' + detail.scopedStep.step_name + ' ✕';
                el.classList.add('is-scoped');
            } else {
                el.textContent = 'log';
                el.classList.remove('is-scoped');
            }
        }
        var earlierBtn = document.getElementById('console-log-earlier');
        if (!earlierBtn) return;
        earlierBtn.hidden = !!detail.scopedStep || !detail.logSkipped;
        // Don't clobber the "Loading…" label mid-fetch (see loadEarlierDetailLogs).
        if (!earlierBtn.hidden && !earlierBtn.disabled) {
            earlierBtn.textContent = detail.linesTrimmed
                ? detail.logSkipped.toLocaleString() + (detail.logSkipped === 1 ? ' earlier line trimmed · Load earlier' : ' earlier lines trimmed · Load earlier')
                : 'Load earlier';
        }
    }

    // setLogStatus updates the live/follow indicator in the log bar. Text
    // doubles as the control for toggleLogFollow (see the click handler in
    // renderLogPaneShell), so it always reflects both stream state and
    // whether new lines are being auto-scrolled into view.
    function setLogStatus(status) {
        if (detail) detail.logStatus = status;
        var el = document.getElementById('console-log-status');
        if (!el) return;
        if (status === 'live') {
            el.textContent = '● live' + (detail && detail.logFollow ? ' · following' : '');
            el.className = 'console-logbar-live';
        } else if (status === 'complete') {
            el.textContent = 'complete';
            el.className = 'console-logbar-live console-logbar-done';
        } else if (status === 'disconnected') {
            el.textContent = 'disconnected';
            el.className = 'console-logbar-live console-logbar-disconnected';
        }
    }

    function toggleLogFollow() {
        if (!detail) return;
        detail.logFollow = !detail.logFollow;
        setLogStatus(detail.logStatus);
        if (detail.logFollow) scrollLogTo('bottom');
    }

    // updateLogCount refreshes the right-aligned line count in the log bar
    // to match whatever is currently displayed (scoped step output, or the
    // full stream filtered by type).
    function updateLogCount() {
        var el = document.getElementById('console-log-count');
        if (!el || !detail) return;
        var lines = detail.scopedStep ? scopedLines() : detail.allLines;
        var filter = detail.logTypeFilter;
        var n = (lines || []).filter(function (l) { return filter === 'all' || l.type === filter; }).length;
        el.textContent = n.toLocaleString() + (n === 1 ? ' line' : ' lines');
    }

    // startDetailLogStream opens a fresh EventSource and resets all stream
    // state first — the client has no offset yet, so per the reconnect
    // protocol (see handler.go streamBroadcastLog) this is exactly the
    // "no Last-Event-ID" case: a full replay is expected next, and the
    // buffer/DOM must be clear before it arrives. A later automatic
    // reconnect of this same EventSource does NOT come back through here —
    // the browser resumes it with Last-Event-ID, and the server sends only
    // what's new (see the 'reset' listener below for the one case where the
    // server can't honor that and says so explicitly).
    function startDetailLogStream(kind, id) {
        stopLogStream();
        detail.logKind = kind;
        detail.logId = id;
        resetLogBuffer();
        detail.logSkipped = 0;
        renderLogLines();
        updateLogScopeIndicator();
        setLogStatus('live');

        var base = kind === 'attempt' ? '/api/attempts/' : '/api/runs/';
        var es = new EventSource(base + encodeURIComponent(id) + '/stream');
        detail.eventSource = es;

        es.onmessage = function (e) {
            setLogStatus('live');
            try {
                appendLine(JSON.parse(e.data));
            } catch (err) { /* ignore malformed event */ }
        };
        es.addEventListener('meta', function (e) {
            try {
                var meta = JSON.parse(e.data);
                detail.logSkipped = meta.skipped || 0;
                updateLogScopeIndicator();
            } catch (err) { /* ignore malformed event */ }
        });
        // The server sends this when a reconnect's Last-Event-ID has fallen
        // out of its retained history window (see logstream.DefaultHistoryCap)
        // and it can't resume gap-free — the replay that follows is a fresh
        // window, not a continuation, so the client must discard what it has
        // first rather than silently doubling up or showing a gap.
        es.addEventListener('reset', function () {
            resetLogBuffer();
            renderLogLines();
            console.warn('[cloche console] log stream resynced after reconnect (history window exceeded)');
        });
        es.addEventListener('done', function () {
            setLogStatus('complete');
            es.close();
        });
        // A dropped connection is not completion — the run may still be
        // going. Only an explicit "done" event means the stream is over.
        // The browser retries this same EventSource automatically, sending
        // Last-Event-ID so the server can resume instead of replaying.
        es.onerror = function () {
            setLogStatus('disconnected');
            state.reconnectCount = (state.reconnectCount || 0) + 1;
            console.warn('[cloche console] log stream disconnected; browser will retry (reconnect #' + state.reconnectCount + ')');
        };
    }

    // resetLogBuffer clears the in-memory stream buffer and its rendered
    // DOM, for the two moments a full replay is about to be consumed
    // rather than an incremental append: opening a brand new stream, and
    // the server-signalled 'reset' above.
    function resetLogBuffer() {
        if (!detail) return;
        detail.allLines = [];
        detail.allLinesBytes = 0;
        detail.linesTrimmed = 0;
        detail.pendingAppend = [];
        detail.flushScheduled = false;
        detail.scopeArchiveLines = [];
        detail.scopeArchiveState = 'none';
        var pre = document.getElementById('console-log-content');
        if (pre) {
            pre.innerHTML = '';
            delete pre.dataset.lastLogDate;
            delete pre.dataset.placeholder;
        }
    }

    function stopLogStream() {
        if (detail && detail.eventSource) {
            detail.eventSource.close();
            detail.eventSource = null;
        }
    }

    function loadEarlierDetailLogs() {
        if (!detail || !detail.logId || !detail.logSkipped) return;
        var btn = document.getElementById('console-log-earlier');
        if (btn) { btn.disabled = true; btn.textContent = 'Loading…'; }

        var base = detail.logKind === 'attempt' ? '/api/attempts/' : '/api/runs/';
        var end = detail.logSkipped;
        fetch(base + encodeURIComponent(detail.logId) + '/logs?end=' + end + '&limit=1000')
            .then(function (r) { return r.json(); })
            .then(function (data) {
                var lines = data.lines || [];
                var visible = lines.filter(function (l) { return detail.logTypeFilter === 'all' || l.type === detail.logTypeFilter; });
                detail.allLines = lines.concat(detail.allLines);
                detail.logSkipped = data.start || 0;

                var viewer = document.getElementById('console-log-viewer');
                var pre = document.getElementById('console-log-content');
                if (viewer && pre) {
                    var prevHeight = viewer.scrollHeight;
                    var frag = document.createDocumentFragment();
                    var lastDate = '';
                    visible.forEach(function (l) {
                        var t = logTimeParts(l.timestamp);
                        if (t && lastDate && t.date !== lastDate) {
                            frag.appendChild(buildDateDividerEl(t.date));
                        }
                        if (t) lastDate = t.date;
                        frag.appendChild(buildLogLineEl(l));
                    });
                    pre.insertBefore(frag, pre.firstChild);
                    viewer.scrollTop += viewer.scrollHeight - prevHeight;
                }
                if (btn) btn.disabled = false;
                updateLogScopeIndicator();
                updateLogCount();
            })
            .catch(function () {
                if (btn) { btn.disabled = false; updateLogScopeIndicator(); }
            });
    }

    // approxLineBytes estimates a LogLine's contribution to the byte cap
    // (see enforceLineCap) — content length plus a fixed overhead for the
    // timestamp/type/step_name fields, not an exact UTF-8/JSON byte count.
    function approxLineBytes(line) {
        return ((line && line.content) || '').length + 64;
    }

    // enforceLineCap bounds detail.allLines to DEFAULT_LOG_LINE_CAP lines
    // (or detail.logByteCap bytes of content), dropping the oldest first.
    // Trimming happens in a single splice once the buffer exceeds the cap
    // by a slack margin, rather than shifting one element on every push —
    // repeated Array#shift on a large array is itself O(n) per call, which
    // would reintroduce an O(n) cost per line (see the appendLine doc
    // comment on why that matters). Trimmed lines aren't lost: they're
    // still on disk and fetchable via loadEarlierDetailLogs, so this only
    // grows detail.logSkipped, the same counter that tracks the initial
    // tail-limited fetch.
    var LOG_CAP_SLACK = 200;
    function enforceLineCap() {
        if (!detail) return;
        var lines = detail.allLines;
        var lineCap = detail.logLineCap || DEFAULT_LOG_LINE_CAP;
        var byteCap = detail.logByteCap || DEFAULT_LOG_BYTE_CAP;
        if (lines.length <= lineCap + LOG_CAP_SLACK && detail.allLinesBytes <= byteCap) return;

        var drop = 0;
        var bytes = detail.allLinesBytes;
        while (drop < lines.length && (lines.length - drop > lineCap || bytes > byteCap)) {
            bytes -= approxLineBytes(lines[drop]);
            drop++;
        }
        if (drop <= 0) return;
        lines.splice(0, drop);
        detail.allLinesBytes = bytes;
        detail.logSkipped = (detail.logSkipped || 0) + drop;
        detail.linesTrimmed = (detail.linesTrimmed || 0) + drop;
        updateLogScopeIndicator();
    }

    // scheduleLogFlush coalesces a burst of appendLine calls into a single
    // DOM update per animation frame (see flushPendingAppend) — without
    // this, a flood of lines streaming in faster than the event loop drains
    // would otherwise force one layout per line.
    function scheduleLogFlush() {
        if (!detail || detail.flushScheduled) return;
        detail.flushScheduled = true;
        scheduleFrame(flushPendingAppend);
    }

    // flushPendingAppend appends every line queued since the last flush as
    // a single batch — one fragment build, one DOM insert, one scroll/count
    // update, regardless of how many lines arrived this frame. Clears a
    // scoped-view "waiting for output" placeholder on the first real line,
    // same as an unscoped view starting empty.
    function flushPendingAppend() {
        if (!detail) return;
        detail.flushScheduled = false;
        var queue = detail.pendingAppend;
        detail.pendingAppend = [];
        if (!queue.length) return;
        var pre = document.getElementById('console-log-content');
        if (!pre) return;

        var started = window.performance && window.performance.now ? window.performance.now() : Date.now();
        if (pre.dataset.placeholder) {
            pre.innerHTML = '';
            delete pre.dataset.placeholder;
            delete pre.dataset.lastLogDate;
        }
        queue.forEach(function (line) {
            appendLogLineEl(pre, line);
        });
        // Bound DOM growth the same way the buffer itself is bounded —
        // incremental appends never call renderLogLines() (which would
        // naturally shed evicted lines on rebuild), so trim the oldest
        // rendered elements here to match.
        var domCap = (detail.logLineCap || DEFAULT_LOG_LINE_CAP) + LOG_CAP_SLACK;
        while (pre.children.length > domCap) {
            pre.removeChild(pre.firstChild);
        }
        lastLogRenderMs = (window.performance && window.performance.now ? window.performance.now() : Date.now()) - started;
        updateLogCount();
        if (detail.logFollow) scrollLogTo('bottom');
    }

    // lastLogRenderMs is surfaced in the help overlay's perf readout (see
    // renderHelpPerf) — not part of detail so it survives a scope/attempt
    // switch for at-a-glance "how slow was the last flush" diagnostics.
    var lastLogRenderMs = null;

    // appendLine is the single entry point for a new line arriving, live or
    // scoped: it always appends exactly one element to the DOM (queued and
    // coalesced via scheduleLogFlush/flushPendingAppend), the same as the
    // unscoped path always did. A full renderLogLines() rebuild is reserved
    // for scope changes, filter changes, and archive backfill merges (see
    // scopeToStep/clearStepScope, the filter chip handler in
    // renderLogPaneShell, and maybeFetchScopeArchive) — those change which
    // lines are visible or their relative order, which a single append
    // can't express. Scoping to a running step during a long stream used to
    // mean an O(n) rebuild per line (O(n^2) over the run); this keeps it
    // O(1) amortized per line, same as the unscoped view.
    function appendLine(line) {
        if (!detail) return;
        detail.allLines.push(line);
        detail.allLinesBytes += approxLineBytes(line);
        enforceLineCap();

        var visible = detail.scopedStep
            ? buildScopeFilter(detail.scopedStep)(line) && (detail.logTypeFilter === 'all' || line.type === detail.logTypeFilter)
            : (detail.logTypeFilter === 'all' || line.type === detail.logTypeFilter);
        if (!visible) return;

        detail.pendingAppend.push(line);
        scheduleLogFlush();
    }

    // TOOL_LINE_RE matches the "--- Tool: <call> ---" marker that
    // logstream.ParseClaudeLine emits for a tool_use content block (see
    // internal/logstream/parse.go formatToolCall); group 1 is the call
    // summary, e.g. "Bash('go test ./...')".
    var TOOL_LINE_RE = /^-+\s*Tool:\s*(.*?)\s*-+$/;

    // classifyLogLine assigns a semantic class to a line's CONTENT (never
    // the whole line — see buildLogLineEl) based on the line's own type and,
    // for status lines, the step-transition result cloche itself writes
    // ("step_completed: <name> -> <result>", see internal/host/runner.go and
    // internal/adapters/grpc/server.go). Script output is classified by a
    // few common pass/fail/warning markers. Returns '' for plain content,
    // which keeps the default dimmed-content colour.
    function classifyLogLine(line) {
        var type = line.type || 'script';
        var content = (line.content || '').trim();
        if (type === 'llm') {
            return TOOL_LINE_RE.test(content) ? 'tool' : 'l';
        }
        if (type === 'status') {
            if (/->\s*success\b/i.test(content)) return 'g';
            if (/->\s*(fail|error)\b/i.test(content)) return 'w';
            return 'st';
        }
        if (/\b(FAIL|ERROR|panic:|traceback)\b/i.test(content)) return 'b';
        if (/^ok\s+\S/.test(content) || /\b(succeeded|passed)\b/i.test(content)) return 'g';
        if (/\bwarn(ing)?\b/i.test(content)) return 'w';
        return '';
    }

    // STEP_STARTED_RE matches the "step_started: <name>" status content
    // cloche itself writes at the top of every step (see
    // internal/host/runner.go / internal/adapters/grpc/server.go, same
    // family as the "step_completed: <name> -> <result>" line classifyLogLine
    // matches above). Lines matching it render as a section rule instead of
    // an ordinary line — see buildSectionRuleEl.
    var STEP_STARTED_RE = /^step_started\b:?\s*(.*)$/i;

    // logTimeParts splits a "2026-09-16T20:04:26Z"-shaped timestamp into its
    // date and time-of-day, without going through Date/toLocaleString —
    // those convert to the viewer's local timezone, which would make the
    // rendered time (and the date-divider boundary) depend on where the
    // browser happens to be rather than on the log's own clock. Returns null
    // for anything that doesn't look like that shape (empty scoped-step
    // timestamps, malformed data).
    function logTimeParts(iso) {
        var m = typeof iso === 'string' && /^(\d{4}-\d{2}-\d{2})T(\d{2}:\d{2}:\d{2})/.exec(iso);
        return m ? { date: m[1], time: m[2] } : null;
    }

    // buildDateDividerEl renders a one-line divider marking a date change
    // between consecutive log lines (see appendLogLineEl / renderLogLines).
    function buildDateDividerEl(dateStr) {
        var el = document.createElement('span');
        el.className = 'log-date-divider';
        el.textContent = dateStr;
        el.appendChild(document.createTextNode('\n'));
        return el;
    }

    // buildSectionRuleEl renders a "step_started" status line as a section
    // break — a hairline above and just the step name — rather than the
    // ordinary [time] [type] (step) content line, so a long run's log reads
    // as a sequence of step sections instead of one undifferentiated stream.
    function buildSectionRuleEl(line, content) {
        var span = document.createElement('span');
        span.className = 'log-line log-line-section log-type-status';
        var m = STEP_STARTED_RE.exec(content);
        span.textContent = line.step_name || (m && m[1]) || content;
        span.appendChild(document.createTextNode('\n'));
        return span;
    }

    // buildLogLineEl renders one log line as a dimmed prefix span (timestamp
    // + type + step) followed by a separately-classed content span — never
    // one whole-line colour (see classifyLogLine). step_started status lines
    // are the exception — see buildSectionRuleEl.
    function buildLogLineEl(line) {
        var content = (line.content || '').trim();
        if ((line.type || 'script') === 'status' && STEP_STARTED_RE.test(content)) {
            return buildSectionRuleEl(line, content);
        }

        var span = document.createElement('span');
        span.className = 'log-line log-type-' + (line.type || 'script');

        var t = logTimeParts(line.timestamp);
        var prefixParts = [];
        if (line.timestamp) prefixParts.push('[' + (t ? t.time : line.timestamp) + ']');
        prefixParts.push('[' + (line.type || '') + ']');
        // The step name is redundant when scoped to a single exact step
        // (every line shares it), but a workflow-step scope (e.g. "develop")
        // merges lines from multiple child-run steps (implement/verify/
        // test/...), so it needs to stay to tell them apart.
        if ((!detail.scopedStep || isWorkflowScope()) && line.step_name) prefixParts.push('(' + line.step_name + ')');
        var prefix = document.createElement('span');
        prefix.className = 'log-line-prefix';
        if (line.timestamp) prefix.title = line.timestamp;
        prefix.textContent = prefixParts.join(' ') + ' ';
        span.appendChild(prefix);

        var cls = classifyLogLine(line);
        var contentEl = document.createElement('span');
        if (cls === 'tool') {
            var m = TOOL_LINE_RE.exec(content);
            contentEl.className = 'log-line-content log-line-tool';
            contentEl.textContent = '⚙ ' + (m ? m[1] : content);
        } else {
            contentEl.className = 'log-line-content' + (cls ? ' log-line-' + cls : '');
            var full = line.content || '';
            if (full.length > MAX_LOG_LINE_CHARS) {
                contentEl.textContent = full.slice(0, MAX_LOG_LINE_CHARS) + '… ';
                var expand = document.createElement('button');
                expand.type = 'button';
                expand.className = 'log-line-expand';
                expand.textContent = '[show more]';
                expand.addEventListener('click', function (ev) {
                    ev.stopPropagation();
                    contentEl.textContent = full;
                });
                contentEl.appendChild(expand);
            } else {
                contentEl.textContent = full;
            }
        }
        span.appendChild(contentEl);
        span.appendChild(document.createTextNode('\n'));
        return span;
    }

    // appendLogLineEl appends one line to a live-rendered log <pre>,
    // inserting a date divider first when the line's date differs from the
    // last one rendered into this container (tracked via a dataset
    // attribute so it survives across separate appendLine calls).
    function appendLogLineEl(pre, line) {
        var t = logTimeParts(line.timestamp);
        if (t && pre.dataset.lastLogDate && t.date !== pre.dataset.lastLogDate) {
            pre.appendChild(buildDateDividerEl(t.date));
        }
        pre.appendChild(buildLogLineEl(line));
        if (t) pre.dataset.lastLogDate = t.date;
    }

    function renderLogLines() {
        var pre = document.getElementById('console-log-content');
        if (!pre || !detail) return;
        // A full rebuild supersedes anything queued for incremental append
        // (see appendLine/flushPendingAppend) — those lines are already
        // accounted for in detail.allLines, which this reads directly.
        detail.pendingAppend = [];
        detail.flushScheduled = false;
        pre.innerHTML = '';
        delete pre.dataset.lastLogDate;
        delete pre.dataset.placeholder;
        var lines = detail.scopedStep ? scopedLines() : detail.allLines;
        var filter = detail.logTypeFilter;
        var visible = (lines || []).filter(function (line) { return filter === 'all' || line.type === filter; });

        if (detail.scopedStep && !visible.length) {
            var placeholder = document.createElement('span');
            placeholder.className = 'log-line log-type-status';
            placeholder.textContent = scopePlaceholderText();
            placeholder.appendChild(document.createTextNode('\n'));
            pre.appendChild(placeholder);
            pre.dataset.placeholder = '1';
            updateLogCount();
            return;
        }

        var frag = document.createDocumentFragment();
        var lastDate = '';
        visible.forEach(function (line) {
            var t = logTimeParts(line.timestamp);
            if (t && lastDate && t.date !== lastDate) {
                frag.appendChild(buildDateDividerEl(t.date));
            }
            if (t) lastDate = t.date;
            frag.appendChild(buildLogLineEl(line));
        });
        pre.appendChild(frag);
        pre.dataset.lastLogDate = lastDate;
        updateLogCount();
        if (detail.logFollow) scrollLogTo('bottom');
    }

    function scrollLogTo(where) {
        var viewer = document.getElementById('console-log-viewer');
        if (!viewer) return;
        viewer.scrollTop = where === 'top' ? 0 : viewer.scrollHeight;
    }

    // ---------- formatting helpers ----------

    function formatElapsed(seconds) { return formatDuration(seconds); }

    // Rolls hours into days for long-running tasks (a poll task that's been
    // running for days would otherwise overflow to e.g. "2065h12m").
    function formatDuration(seconds) {
        seconds = seconds || 0;
        if (seconds < 60) return seconds + 's';
        var m = Math.floor(seconds / 60);
        if (m < 60) return m + 'm';
        var h = Math.floor(m / 60);
        m = m % 60;
        if (h < 24) return h + 'h ' + m + 'm';
        var d = Math.floor(h / 24);
        h = h % 24;
        if (d < 7) return d + 'd ' + h + 'h';
        return d + 'd';
    }

    function formatTimestamp(iso) {
        if (!iso) return '—';
        var d = new Date(iso);
        if (isNaN(d.getTime())) return iso;
        return d.toLocaleString();
    }

    // ---------- init ----------

    // reconcileRepoFromURL re-resolves the current URL's rest segments once
    // real project data (with .repositories) is available, upgrading the
    // optimistic legacy guess init() made before that data existed — see
    // ConsoleTabs.resolveRepoAndTask, which needs to know whether the
    // project is multi-repo to tell a repo segment from a task ID.
    function reconcileRepoFromURL() {
        var loc = parseLocation();
        if (loc.slug !== state.activeSlug) return; // navigated elsewhere before this resolved
        var resolved = ConsoleTabs.resolveRepoAndTask(currentProject(), loc.rest);
        if (resolved.repo !== state.activeRepo) {
            selectRepo(resolved.repo, { pushHistory: false, taskId: resolved.taskId || state.activeTaskId });
        } else {
            renderSubtabs();
        }
    }

    // ---------- background-tab throttling ----------
    //
    // A backgrounded console tab still ran every poll (stack/ticker/
    // projects/detail) and kept its log EventSource open
    // indefinitely — combined with the unbounded stream growth this fixed
    // above, that's most of how a quiet background tab turned into a frozen
    // one. Pause everything pollable while hidden, catch up with one
    // immediate refresh the moment the tab is shown again, and give up the
    // detail stream's connection entirely after a longer hidden stretch
    // (cheap to reopen now that reconnects resume rather than replay — see
    // startDetailLogStream/streamBroadcastLog).
    var hiddenStreamCloseTimer = null;

    function pauseBackgroundWork() {
        stopProjectsPolling();
        stopStackPolling();
        stopTickerPolling();
        stopDetailPoll();
        if (detail && detail.eventSource && !hiddenStreamCloseTimer) {
            hiddenStreamCloseTimer = window.setTimeout(function () {
                hiddenStreamCloseTimer = null;
                if (detail) {
                    stopLogStream();
                    detail.streamPausedForVisibility = true;
                }
            }, DETAIL_STREAM_HIDDEN_CLOSE_MS);
        }
    }

    function resumeBackgroundWork() {
        if (hiddenStreamCloseTimer) {
            window.clearTimeout(hiddenStreamCloseTimer);
            hiddenStreamCloseTimer = null;
        }
        if (state.activeSlug) {
            loadProjects();
            startProjectsPolling();
            loadStack(false);
            startStackPolling();
            loadTicker();
            startTickerPolling();
        }
        if (detail && detail.streamPausedForVisibility) {
            detail.streamPausedForVisibility = false;
            startDetailLogStream(detail.logKind, detail.logId);
        }
        var attempt = detail && detail.attempts && detail.attempts[detail.attemptIndex];
        if (attempt) {
            fetchRunDetail(attempt.run_id).then(function (fresh) {
                if (!detail) return;
                applyRunDetail(fresh); // also restarts detail.pollTimer, see manageDetailPoll
            }).catch(function () {});
        }
    }

    document.addEventListener('visibilitychange', function () {
        if (document.hidden) {
            pauseBackgroundWork();
        } else {
            resumeBackgroundWork();
        }
    });

    function init() {
        var loc = parseLocation();
        var initialSlug = loc.slug || '';
        // Optimistic legacy guess: the project list (and thus its
        // .repositories) hasn't loaded yet, so a single rest segment is
        // assumed to be a task ID until reconcileRepoFromURL can check it
        // against the real repo list below.
        var rest = loc.rest.length ? loc.rest : (root.dataset.taskId ? [root.dataset.taskId] : []);
        var initial = ConsoleTabs.resolveRepoAndTask(null, rest);

        // Nothing below gates on a network round trip.
        renderFooterVersion();

        var projectsPromise = loadProjects();
        startProjectsPolling();

        if (initialSlug) {
            selectProject(initialSlug, { repo: initial.repo, taskId: initial.taskId, pushHistory: false });
        } else {
            renderCentrePane(null, null);
        }

        projectsPromise.then(reconcileRepoFromURL);
    }

    init();
})();
