// Workflow graph layout + SVG rendering for the project page's Workflows tab.
// Pure (no DOM): layout(wf) places steps on a "happy path" spine with
// off-path steps (fix loops, abort) in lanes beside it; svg(layout) draws it
// left to right, or top to bottom when asked (large workflows). Loaded as a global
// (WorkflowDag) in the browser and as a CommonJS module under Node for tests.
(function (root, factory) {
    'use strict';
    if (typeof module !== 'undefined' && module.exports) {
        module.exports = factory();
    } else {
        root.WorkflowDag = factory();
    }
}(typeof self !== 'undefined' ? self : this, function () {
    'use strict';

    function isSuccess(r) { return r === 'success' || r === 'ok' || r === 'done' || r === 'pass'; }

    // fail, failed, error, env-error, timeout, give-up ...: never the happy path.
    function isFailure(r) { return /^(fail|error|env-error|timeout|give-up|token-limit)/.test(r); }

    function esc(s) {
        return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
    }

    // layout assigns every node a (col, lane): lane 0 is the happy path
    // (start, entry ... last, done); lanes 1+ hold steps reached off it.
    function layout(wf) {
        var stepBy = {};
        wf.steps.forEach(function (s) { stepBy[s.name] = s; });
        var wires = (wf.wires || []).filter(function (w) { return !w.implicit; });

        // One edge per (from, to); its label joins all results wired between them.
        var edges = [], edgeBy = {}, adj = {};
        wires.forEach(function (w) {
            if (w.from === w.to) return; // shortcut: self-loops are not drawn, add a loop arc if one is needed
            var key = w.from + '\u0000' + w.to;
            var e = edgeBy[key];
            if (!e) {
                e = edgeBy[key] = { key: key, from: w.from, to: w.to, results: [] };
                edges.push(e);
                (adj[w.from] = adj[w.from] || []).push(e);
            }
            if (e.results.indexOf(w.result) < 0) e.results.push(w.result);
        });

        var entry = stepBy[wf.entry_step] ? wf.entry_step : null;
        if (!entry) {
            var hasIn = {};
            edges.forEach(function (e) { hasIn[e.to] = true; });
            var roots = wf.steps.filter(function (s) { return !hasIn[s.name]; });
            entry = (roots[0] || wf.steps[0]).name;
        }

        // Back edges (retry loops) are found by DFS and ignored when choosing the spine.
        var seen = {}, back = {};
        function dfs(n) {
            seen[n] = 1;
            (adj[n] || []).forEach(function (e) {
                if (!stepBy[e.to]) return;
                if (seen[e.to] === 1) back[e.key] = true;
                else if (!seen[e.to]) dfs(e.to);
            });
            seen[n] = 2;
        }
        dfs(entry);
        wf.steps.forEach(function (s) { if (!seen[s.name]) dfs(s.name); });

        // reach(n): length of the longest forward path from n to a natural end
        // (done, or a step with no forward exits besides abort), or -1.
        var memo = {}, lenient = !edges.some(function (e) { return e.to === 'done'; });
        function reach(n) {
            if (memo[n] !== undefined) return memo[n];
            memo[n] = -1;
            var best = -1, exits = 0;
            (adj[n] || []).forEach(function (e) {
                if (back[e.key] || e.to === 'abort') return;
                exits++;
                var d = e.to === 'done' ? 1 : (stepBy[e.to] && reach(e.to) > 0 ? reach(e.to) + 1 : -1);
                if (d > best) best = d;
            });
            // No exits at all is a natural end; with a done in the graph, a step that
            // only loops back is not one (without a done, it is the best end we have).
            if (!exits && (lenient || !(adj[n] || []).some(function (e) { return back[e.key]; }))) best = 1;
            memo[n] = best;
            return best;
        }
        function score(e) { return e.to === 'done' ? 1 : reach(e.to) + 1; }

        var spine = [entry], onSpine = {};
        onSpine[entry] = true;
        for (var cur = entry; ;) {
            var cands = (adj[cur] || []).filter(function (e) {
                return !back[e.key] && !onSpine[e.to] && !e.results.every(isFailure);
            });
            var viable = cands.filter(function (e) { return e.to === 'done' || (stepBy[e.to] && reach(e.to) > 0); });
            var pick;
            if (viable.length) {
                pick = viable.slice().sort(function (a, b) {
                    var sa = a.results.some(isSuccess) ? 1 : 0, sb = b.results.some(isSuccess) ? 1 : 0;
                    return sb - sa || score(b) - score(a);
                })[0];
            } else {
                pick = cands.filter(function (e) { return stepBy[e.to] && e.results.some(isSuccess); })[0];
            }
            if (!pick || pick.to === 'done') break;
            spine.push(pick.to);
            onSpine[pick.to] = true;
            cur = pick.to;
        }

        var nodes = {}, order = [], occ = {};
        function place(id, col, lane, extra) {
            var n = { id: id, col: col, lane: lane, step: stepBy[id] || null };
            for (var k in extra) n[k] = extra[k];
            nodes[id] = n;
            order.push(id);
            occ[lane + ',' + col] = true;
            return n;
        }
        place('\u0000start', 0, 0, { pill: 'task' });
        spine.forEach(function (n, i) { place(n, i + 1, 0); });
        var wiresToDone = edges.some(function (e) { return e.to === 'done'; });
        if (wiresToDone) place('done', spine.length + 1, 0, { pill: 'done' });

        // Off-spine nodes hang beside their first predecessor: steps one lane
        // out in the same column, terminals (abort) one column back.
        var STEP_OFFS = [0, 1, -1], TERM_OFFS = [-1, 1];
        function slotFor(lane, anchor, isTerm) {
            var offs = isTerm ? TERM_OFFS : STEP_OFFS;
            for (var d = 0; ; d++) {
                for (var j = 0; j < offs.length; j++) {
                    var o = offs[j] === 0 ? 0 : offs[j] * d;
                    if (offs[j] !== 0 && d === 0) continue;
                    if (offs[j] === 0 && d > 0) continue;
                    if (!occ[lane + ',' + (anchor + o)]) return anchor + o;
                }
            }
        }
        var queue = order.slice();
        while (queue.length) {
            var p = nodes[queue.shift()];
            (adj[p.id] || []).forEach(function (e) {
                if (nodes[e.to]) return;
                var term = !stepBy[e.to];
                var lane = term ? Math.max(1, p.lane) : p.lane + 1;
                var col = slotFor(lane, p.col, term);
                place(e.to, col, lane, term ? { pill: e.to } : {});
                queue.push(e.to);
            });
        }
        wf.steps.forEach(function (s) {
            if (!nodes[s.name]) place(s.name, slotFor(1, 1, false), 1);
        });

        var all = [{ from: '\u0000start', to: entry, results: [] }].concat(edges);
        all = all.filter(function (e) { return nodes[e.from] && nodes[e.to]; });

        var minCol = Infinity, maxCol = -Infinity, maxLane = 0;
        order.forEach(function (id) {
            var n = nodes[id];
            if (n.col < minCol) minCol = n.col;
            if (n.col > maxCol) maxCol = n.col;
            if (n.lane > maxLane) maxLane = n.lane;
        });
        order.forEach(function (id) { nodes[id].col -= minCol; });

        return { nodes: nodes, order: order, edges: all, cols: maxCol - minCol + 1, lanes: maxLane + 1, wfName: wf.name };
    }

    // Traffic-light tone per pill name; unmapped terminals stay neutral.
    var PILL_TONES = { task: 'ok', done: 'ok', abort: 'bad' };
    function pillToneClass(name) {
        return Object.prototype.hasOwnProperty.call(PILL_TONES, name) ? ' dag-pill-' + PILL_TONES[name] : '';
    }

    // Stable DOM id for a node; the synthetic start pill can't collide with a step name.
    function domId(id) { return id === '\u0000start' ? '@start' : id; }

    var STEP_H = 54, PILL_W = 84, PILL_H = 34, PAD = 24;

    // svg draws a layout; returns { svg, w, h, orientation } (pixel size of the
    // drawing). opts.orientation is 'ltr' (default) or 'ttb': the flow then runs
    // down the page, with off-path lanes side by side to the right of the spine.
    function svg(L, opts) {
        var ttb = !!opts && opts.orientation === 'ttb';
        var maxName = 0;
        L.order.forEach(function (id) {
            var n = L.nodes[id];
            if (n.step && n.step.name.length > maxName) maxName = n.step.name.length;
        });
        var stepW = Math.max(120, maxName * 8 + 36);

        function label(e) { return e.results.join(', '); }
        var labelLen = 0;
        L.edges.forEach(function (e) {
            var a = L.nodes[e.from], b = L.nodes[e.to];
            if (!(a.lane === b.lane && Math.abs(a.col - b.col) === 1)) return;
            if (label(e).length > labelLen) labelLen = label(e).length;
        });
        var gap = Math.min(170, Math.max(72, labelLen * 6.6 + 24));
        if (ttb) {
            // Flow runs down: labels sit beside the edges, so only height is needed
            // between rows; lanes sit side by side and need room for labels.
            var allLen = 0;
            L.edges.forEach(function (e) { if (label(e).length > allLen) allLen = label(e).length; });
            gap = 72;
            var laneGap = Math.min(220, Math.max(72, allLen * 6.6 + 24));
        }

        // Abstract axes: m runs along the flow (x), c across it (y).
        var mPitch = ttb ? STEP_H + gap : stepW + gap;
        var cPitch = ttb ? stepW + laneGap : STEP_H + 64;
        var mHalf = ttb ? STEP_H / 2 : stepW / 2, cHalf = ttb ? stepW / 2 : STEP_H / 2;
        // Abstract (m, c) to page (x, y).
        function px(m, c) { return ttb ? c : m; }
        function py(m, c) { return ttb ? m : c; }

        var info = {};
        L.order.forEach(function (id) {
            var n = L.nodes[id];
            var w = n.pill ? PILL_W : stepW, h = n.pill ? PILL_H : STEP_H;
            info[id] = {
                n: n, w: w, h: h, vertical: ttb,
                m: PAD + n.col * mPitch + mHalf,
                c: PAD + n.lane * cPitch + cHalf,
                hm: ttb ? h / 2 : w / 2,
                hc: ttb ? w / 2 : h / 2
            };
            info[id].x = px(info[id].m, info[id].c);
            info[id].y = py(info[id].m, info[id].c);
        });

        var maxX = 0, maxY = 0;
        function grow(x, y) { if (x > maxX) maxX = x; if (y > maxY) maxY = y; }

        var has = {};
        L.edges.forEach(function (e) { has[e.from + '\u0000' + e.to] = true; });

        // Is another node in target's lane between source's column and target's
        // (the direct elbow would run behind it)?
        var cell = {};
        L.order.forEach(function (id) { cell[L.nodes[id].lane + ',' + L.nodes[id].col] = id; });
        function blocked(a, b) {
            var lo = Math.min(a.col, b.col), hi = Math.max(a.col, b.col);
            for (var c = lo; c <= hi; c++) if (c !== b.col && cell[b.lane + ',' + c]) return true;
            return false;
        }
        // Going back toward the spine: the direct elbow runs along the source's
        // own lane to the target's column, so a node there is in the way.
        function blockedUp(a, b) {
            var lo = Math.min(a.col, b.col), hi = Math.max(a.col, b.col);
            for (var c = lo; c <= hi; c++) if (c !== a.col && cell[a.lane + ',' + c]) return true;
            return false;
        }
        function columnBlocked(a, b) {
            for (var l = Math.min(a.lane, b.lane) + 1; l < Math.max(a.lane, b.lane); l++) if (cell[l + ',' + a.col]) return true;
            return false;
        }
        // Footprint of a node's silhouette: workflow steps stack back cards
        // CARD_OFF and 2*CARD_OFF right and down of the front box.
        function stackOff(i) { return !i.n.pill && i.n.step.type === 'workflow' ? CARD_OFF * 2 : 0; }
        var obstacles = L.order.map(function (id) {
            var i = info[id], o = stackOff(i);
            return [i.x - i.w / 2 - 2, i.y - i.h / 2 - 2, i.x + i.w / 2 + 2 + o, i.y + i.h / 2 + 2 + o];
        });
        // Back cards go under the edges so arrowheads and edge starts stay visible;
        // the front cards are painted after the edges.
        var back = '';
        L.order.forEach(function (id) {
            var i = info[id];
            if (!stackOff(i)) return;
            back += '<g class="dag-stack" data-stack="' + esc(i.n.step.name) + '">' + shape('workflow', i.x - i.w / 2, i.y - i.h / 2, i.w, i.h, true) + '</g>';
        });
        // A poll hexagon's points sit on the page's left and right, 14 px in from
        // its box; an edge attached off-centre by `o` along the box side meets the
        // outline that much further in.
        function inset(i, o) {
            return !i.n.pill && i.n.step && i.n.step.type === 'poll' ? 14 * Math.abs(o) / (STEP_H / 2) : 0;
        }
        var detours = 0, out = '';
        var routes = [];
        L.edges.forEach(function (e) {
            var a = info[e.from], b = info[e.to];
            var dl = b.n.lane - a.n.lane, dc = b.n.col - a.n.col;
            var paired = has[e.to + '\u0000' + e.from];
            var pts, sign = 0;
            if (dl === 0 && Math.abs(dc) === 1) {
                sign = paired ? (dc > 0 ? -1 : 1) : 0;
                var o = sign * 10, s = dc > 0 ? 1 : -1;
                pts = [[a.m + s * (a.hm - (ttb ? 0 : inset(a, o))), a.c + o], [b.m - s * (b.hm - (ttb ? 0 : inset(b, o))), b.c + o]];
            } else if (dl === 0) {
                var cd = a.c + a.hc + 18 + 10 * detours++;
                pts = [[a.m, a.c + a.hc], [a.m, cd], [b.m, cd], [b.m, b.c + b.hc]];
            } else if (dc === 0 && Math.abs(dl) > 1 && columnBlocked(a.n, b.n)) {
                // Stacked nodes between them: go round the right-hand side of the column.
                var gx = a.m + a.hm + 16;
                pts = [[a.m + a.hm, a.c], [gx, a.c], [gx, b.c], [b.m + b.hm, b.c]];
            } else if (dc === 0) {
                sign = paired ? (dl > 0 ? -1 : 1) : 0;
                var o2 = sign * 10, s2 = dl > 0 ? 1 : -1;
                pts = [[a.m + o2, a.c + s2 * (a.hc - (ttb ? inset(a, o2) : 0))], [b.m + o2, b.c - s2 * (b.hc - (ttb ? inset(b, o2) : 0))]];
            } else if (dl > 0 && blocked(a.n, b.n)) {
                // A node sits in the way: run along the empty gap between lanes
                // instead (shared by every edge taking this route) and drop in.
                var gc = a.c + a.hc + 20;
                pts = [[a.m, a.c + a.hc], [a.m, gc], [b.m, gc], [b.m, b.c - b.hc]];
            } else if (dl > 0) {
                pts = [[a.m, a.c + a.hc], [a.m, b.c], [b.m + (dc < 0 ? b.hm : -b.hm), b.c]];
            } else if (blockedUp(a.n, b.n)) {
                var gu = a.c - a.hc - 20;
                pts = [[a.m, a.c - a.hc], [a.m, gu], [b.m, gu], [b.m, b.c + b.hc]];
            } else {
                pts = [[a.m + (dc > 0 ? a.hm : -a.hm), a.c], [b.m, a.c], [b.m, b.c + b.hc]];
            }
            routes.push({ e: e, pts: pts, sign: sign });
        });
        spreadAttachments(routes, info);
        routes.forEach(function (rt) {
            var e = rt.e, sign = rt.sign;
            var pts = rt.pts.map(function (p) { return [px(p[0], p[1]), py(p[0], p[1])]; });
            pts.forEach(function (p) { grow(p[0], p[1]); });
            out += '<path class="dag-edge" data-from="' + esc(domId(e.from)) + '" data-to="' + esc(domId(e.to)) + '" marker-end="url(#dag-arrow)" d="' +
                pts.map(function (p, i) { return (i ? 'L' : 'M') + p[0] + ' ' + p[1]; }).join(' ') + '"/>';

            var text = label(e);
            if (!text) return;
            var tw = text.length * 6.6;
            // Candidate spots: every segment, both sides. Prefer the segment next
            // to the source (so edges sharing a trunk stay readable), then the
            // longest; take the first spot that hits no node or earlier label.
            var segLen = function (i) { return Math.abs(pts[i + 1][0] - pts[i][0]) + Math.abs(pts[i + 1][1] - pts[i][1]); };
            var idx = pts.slice(1).map(function (_, i) { return i; }).filter(function (i) { return segLen(i) >= 20; });
            idx.sort(function (x, y) {
                var fx = x === 0 && segLen(0) >= tw + 12 ? 1 : 0, fy = y === 0 && segLen(0) >= tw + 12 ? 1 : 0;
                return fy - fx || segLen(y) - segLen(x);
            });
            var spots = [];
            idx.forEach(function (i) {
                var p0 = pts[i], p1 = pts[i + 1];
                var mx = (p0[0] + p1[0]) / 2, my = (p0[1] + p1[1]) / 2;
                // default: above a horizontal line, right of a vertical one
                var horiz = p0[1] === p1[1];
                var sides = sign > 0 ? [1, -1] : (sign < 0 ? [-1, 1] : (horiz ? [-1, 1] : [1, -1]));
                sides.forEach(function (sd) {
                    if (p0[1] === p1[1]) {
                        var y = sd > 0 ? my + 16 : my - 6;
                        spots.push({ x: mx, y: y, anchor: 'middle', box: [mx - tw / 2, y - 11, mx + tw / 2, y + 3] });
                    } else {
                        var x = sd > 0 ? mx + 6 : mx - 6;
                        spots.push({ x: x, y: my + 4, anchor: sd > 0 ? 'start' : 'end', box: sd > 0 ? [x, my - 7, x + tw, my + 5] : [x - tw, my - 7, x, my + 5] });
                    }
                });
            });
            if (!spots.length) return;
            var hit = function (a, b) { return a[0] < b[2] && b[0] < a[2] && a[1] < b[3] && b[1] < a[3]; };
            var spot = spots.filter(function (c) {
                return c.box[0] >= 2 && c.box[1] >= 2 && !obstacles.some(function (o) { return hit(c.box, o); });
            })[0] || spots[0];
            obstacles.push(spot.box);
            grow(spot.box[2], spot.box[3]);
            out += '<text class="dag-edge-label" data-from="' + esc(domId(e.from)) + '" data-to="' + esc(domId(e.to)) + '" text-anchor="' + spot.anchor + '" x="' + spot.x + '" y="' + spot.y + '">' + esc(text) + '</text>';
        });

        L.order.forEach(function (id) {
            var i = info[id];
            var x = i.x - i.w / 2, y = i.y - i.h / 2;
            grow(x + i.w, y + i.h);
            grow(x + i.w + stackOff(i), y + i.h + stackOff(i));
            if (i.n.pill) {
                out += '<g class="dag-pill dag-pill-' + esc(i.n.pill) + pillToneClass(i.n.pill) + '" data-node="' + esc(domId(id)) + '"><rect class="dag-node-rect" rx="' + i.h / 2 + '" x="' + x + '" y="' + y + '" width="' + i.w + '" height="' + i.h + '"/>' +
                    '<text class="dag-node-text" text-anchor="middle" x="' + i.x + '" y="' + (i.y + 4) + '">' + esc(i.n.pill) + '</text></g>';
            } else {
                var s = i.n.step;
                out += '<g class="dag-node" data-node="' + esc(s.name) + '" data-workflow="' + esc(L.wfName) + '" data-step="' + esc(s.name) + '">' +
                    shape(s.type, x, y, i.w, i.h, false) +
                    '<text class="dag-node-text" text-anchor="middle" x="' + i.x + '" y="' + (i.y - 3) + '">' + esc(s.name) + '</text>' +
                    '<text class="dag-node-sub" text-anchor="middle" x="' + i.x + '" y="' + (i.y + 14) + '">' + esc(s.type) + '</text></g>';
            }
        });

        var w = maxX + PAD, h = maxY + PAD;
        var head = '<svg class="dag-svg" data-orientation="' + (ttb ? 'ttb' : 'ltr') + '" width="' + w + '" height="' + h + '"><defs>' +
            '<marker id="dag-arrow" markerWidth="8" markerHeight="6" refX="8" refY="3" orient="auto"><polygon class="dag-arrow" fill="context-stroke" points="0 0, 8 3, 0 6"/></marker></defs>';
        return { svg: head + back + out + '</svg>', w: w, h: h, orientation: ttb ? 'ttb' : 'ltr' };
    }


    // Attachment points. Every edge end that lands on the same side of a node is
    // ordered along that side by the direction the line heads in (toward lower
    // coordinates first, straight lines between, then higher), so a line that
    // turns left does not cross its neighbour on the way out. Of lines turning
    // the same way, the one that turns sooner sits on the inner side (nearest
    // the turn direction's start) so none of them cross. Points are spread
    // within the straight part of the side and, on pointed or round ends, move
    // inward to stay on the outline. Works on routes in abstract (m, c) space
    // and edits their points in place.
    var SPREAD = 20;
    function sideShape(i, nrm) {
        // nrm: axis (0 = m, 1 = c) the side faces; the spread runs along the other.
        var half = nrm === 0 ? i.hc : i.hm;
        var lr = i.vertical ? nrm === 1 : nrm === 0; // page-left/right side
        var type = i.n.pill ? 'pill' : i.n.step.type, r = i.h / 2;
        function none() { return 0; }
        if (type === 'pill') {
            if (!lr) return { span: Math.max(0, half - r), inset: none };
            return { span: r * 0.7, inset: function (d) { return r - Math.sqrt(r * r - d * d); } };
        }
        if (type === 'poll') {
            if (!lr) return { span: Math.max(0, half - POLL_TIP), inset: none };
            return { span: half * 0.7, inset: function (d) { return POLL_TIP * d / half; } };
        }
        return { span: half - (type === 'script' ? CHAMFER : CARD_R), inset: none };
    }
    function spreadAttachments(routes, info) {
        var sideOf = {}, ends = [];
        routes.forEach(function (rt, ri) {
            var pts = rt.pts, n = pts.length;
            [false, true].forEach(function (atEnd) {
                var i0 = atEnd ? n - 1 : 0, st = atEnd ? -1 : 1;
                var P = pts[i0], Q = pts[i0 + st];
                var nrm = P[0] === Q[0] ? 1 : 0, along = 1 - nrm;
                var dir = 0, stub = 0;
                for (var k = 1; k < n; k++) {
                    var R = pts[i0 + st * k];
                    if (R[along] !== P[along]) {
                        dir = R[along] > P[along] ? 1 : -1;
                        stub = Math.abs(pts[i0 + st * (k - 1)][nrm] - P[nrm]);
                        break;
                    }
                }
                var id = atEnd ? rt.e.to : rt.e.from, out = Q[nrm] > P[nrm] ? 1 : -1;
                var end = { rt: rt, ri: ri, atEnd: atEnd, i0: i0, st: st, id: id, nrm: nrm, along: along, out: out, dir: dir, stub: stub, base: P[along] };
                var key = id + '\u0000' + nrm + '\u0000' + out;
                (sideOf[key] = sideOf[key] || []).push(end);
                ends.push(end);
            });
        });
        Object.keys(sideOf).forEach(function (key) {
            var list = sideOf[key];
            if (list.length < 2) return;
            list.sort(function (x, y) {
                return x.dir - y.dir || (-x.dir * x.stub) - (-y.dir * y.stub) || x.base - y.base || x.ri - y.ri || (x.atEnd ? 1 : 0) - (y.atEnd ? 1 : 0);
            });
            var i = info[list[0].id];
            var g = sideShape(i, list[0].nrm);
            var sp = Math.min(SPREAD, 2 * g.span / (list.length - 1));
            var centre = list[0].along === 0 ? i.m : i.c;
            list.forEach(function (e, k) {
                var d = (k - (list.length - 1) / 2) * sp;
                e.along2 = centre + d;
                e.inset = g.inset(Math.abs(d));
            });
        });
        // Apply: the stub next to the node moves with the endpoint; a straight
        // two-point line between differently placed ends gets a jog mid-way.
        ends.forEach(function (e) {
            if (e.along2 === undefined) return;
            var pts = e.rt.pts, n = pts.length;
            if (n === 2) { e.rt.straight = e.rt.straight || {}; e.rt.straight[e.atEnd ? 'b' : 'a'] = e; return; }
            var P = pts[e.i0], Q = pts[e.i0 + e.st], old = P[e.along];
            P[e.along] = e.along2;
            if (Q[e.along] === old) Q[e.along] = e.along2;
            P[e.nrm] -= e.out * e.inset;
        });
        routes.forEach(function (rt) {
            if (!rt.straight) return;
            var A = rt.pts[0], B = rt.pts[1], s = rt.straight;
            var along = s.a ? s.a.along : s.b.along, nrm = 1 - along;
            var a2 = s.a ? s.a.along2 : A[along], b2 = s.b ? s.b.along2 : B[along];
            if (s.a) A[nrm] -= s.a.out * s.a.inset;
            if (s.b) B[nrm] -= s.b.out * s.b.inset;
            function pt(src, v) { var p = [0, 0]; p[nrm] = src[nrm]; p[along] = v; return p; }
            var A2 = pt(A, a2), B2 = pt(B, b2);
            if (a2 === b2) { rt.pts = [A2, B2]; return; }
            var mid = (A2[nrm] + B2[nrm]) / 2;
            rt.pts = [A2, pt([mid, mid], a2), pt([mid, mid], b2), B2];
        });
    }

    // shape draws a step's silhouette inside the box x,y,w,h: agent a rounded
    // rectangle, script a rectangle with chamfered corners, poll an elongated
    // hexagon (pointed left and right), workflow a stack of cards. The front
    // shape is always exactly the box, so edges attach to it; the workflow's two
    // back cards peek out CARD_OFF and 2*CARD_OFF below and to the right of it.
    var CHAMFER = 8, CARD_OFF = 4, POLL_TIP = 14, CARD_R = 8;
    function shape(type, x, y, w, h, backOnly) {
        var cls = 'dag-node-rect dag-type-' + esc(type);
        function poly(pts) {
            return '<polygon class="' + cls + '" points="' + pts.map(function (p) { return p[0] + ',' + p[1]; }).join(' ') + '"/>';
        }
        function card(dx) {
            return '<rect class="' + cls + '" rx="' + CARD_R + '" x="' + (x + dx) + '" y="' + (y + dx) + '" width="' + w + '" height="' + h + '"/>';
        }
        var r = x + w, b = y + h, c = CHAMFER, m = y + h / 2;
        if (type === 'script') {
            return poly([[x + c, y], [r - c, y], [r, y + c], [r, b - c], [r - c, b], [x + c, b], [x, b - c], [x, y + c]]);
        }
        if (type === 'poll') {
            return poly([[x + POLL_TIP, y], [r - POLL_TIP, y], [r, m], [r - POLL_TIP, b], [x + POLL_TIP, b], [x, m]]);
        }
        if (type === 'workflow') return backOnly ? card(CARD_OFF * 2) + card(CARD_OFF) : card(0);
        return card(0);
    }

    // highlight marks the edges leaving each named step (and the nodes they
    // reach) inside `root`, dimming the rest; an empty list clears it. With
    // `both`, the edges entering each named step are marked too (and the nodes
    // they come from).
    function highlight(root, names, both) {
        var on = {}, dest = {};
        names.forEach(function (n) { if (n) on[n] = true; });
        root.classList.toggle('dag-focus', Object.keys(on).length > 0);
        Array.prototype.forEach.call(root.querySelectorAll('[data-from]'), function (el) {
            var from = el.getAttribute('data-from'), to = el.getAttribute('data-to');
            var out = !!on[from], into = !!both && !!on[to];
            el.classList.toggle('dag-hot', out || into);
            if (out) dest[to] = true;
            if (into) dest[from] = true;
        });
        Array.prototype.forEach.call(root.querySelectorAll('[data-node],[data-stack]'), function (el) {
            var id = el.getAttribute('data-node') || el.getAttribute('data-stack');
            el.classList.toggle('dag-sel', !!on[id]);
            el.classList.toggle('dag-dest', !!dest[id] && !on[id]);
        });
    }

    return { layout: layout, svg: svg, shape: shape, highlight: highlight };
}));
