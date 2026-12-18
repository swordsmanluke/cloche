// System page. Without this script the idle toggle, the loop buttons and "Show
// N more" work as plain forms; deleting a container needs it, to confirm first.
(function () {
    'use strict';

    var toggle = document.getElementById('sys-idle-toggle');
    if (toggle) {
        toggle.closest('form').addEventListener('submit', function (e) {
            e.preventDefault();
            var open = toggle.getAttribute('aria-expanded') !== 'true';
            var n = toggle.getAttribute('data-idle-count');
            toggle.setAttribute('aria-expanded', open ? 'true' : 'false');
            toggle.textContent = (open ? 'Hide ' : 'Show ') + n + ' idle projects';
            document.querySelectorAll('.sys-project[data-idle="true"]').forEach(function (row) {
                row.hidden = !open;
            });
        });
    }

    // Retained containers. A delete redraws the whole section, so these
    // listen on the document.
    document.addEventListener('submit', function (e) {
        var more = e.target.querySelector('#retained-toggle');
        if (!more) return;
        e.preventDefault();
        var open = more.getAttribute('aria-expanded') !== 'true';
        more.setAttribute('aria-expanded', open ? 'true' : 'false');
        more.textContent = open ? 'Show fewer' : 'Show ' + more.getAttribute('data-more') + ' more';
        // The last data-more rows are the ones behind the button.
        var rows = document.querySelectorAll('.ret-row');
        var first = rows.length - Number(more.getAttribute('data-more'));
        rows.forEach(function (row, i) {
            row.hidden = !open && i >= first;
        });
    });

    // While the background scan has not reported, the section shows a spinner;
    // poll until it has, then swap the section in.
    (function pollRetained() {
        if (!document.getElementById('retained-loading')) return;
        setTimeout(function () {
            fetch('/system/retained').then(function (res) { return res.text(); }).then(function (html) {
                var cur = document.getElementById('retained');
                if (!cur || !document.getElementById('retained-loading')) return;
                cur.outerHTML = html;
                pollRetained();
            }).catch(function () { pollRetained(); });
        }, 1000);
    })();

    // Why a delete failed, as the three kinds the page tells apart: the
    // server refused it (its own message), the server answered with something
    // that is not a delete reply, or the page could not redraw the reply. Only
    // a request that never got an answer blames the connection.
    function ServerError(message, removed) {
        this.message = message;
        this.removed = removed;
    }
    function HttpError(status) { this.status = status; }
    function RedrawError(why) { this.why = why; }

    function describeFailure(err) {
        if (err instanceof ServerError) {
            var n = Number(err.removed);
            return n > 0 ? err.message + ' ' + n + ' removed.' : err.message;
        }
        if (err instanceof HttpError) {
            return 'The server answered the delete with status ' + err.status +
                ' and no explanation. Reload the page to see what is left.';
        }
        if (err instanceof RedrawError) {
            return 'The delete was sent, but this page could not show the result, so it may have succeeded. Reload the page.';
        }
        if ((err && err.name === 'TypeError')) {
            return 'Could not reach the daemon to delete. Check it with `cloche doctor`, then reload.';
        }
        return 'Delete failed: ' + (err && err.message ? err.message : String(err)) + '. Reload the page to see what is left.';
    }

    // The progress line of the Retained section (role=status); a redraw
    // replaces the section, so look it up each time.
    function setStatus(text) {
        var el = document.getElementById('retained-status');
        if (!el) {
            var err = document.getElementById('retained-error');
            if (!err) return;
            el = document.createElement('p');
            el.id = 'retained-status';
            el.className = 'sys-inline-status';
            el.setAttribute('role', 'status');
            err.parentNode.insertBefore(el, err.nextSibling);
        }
        el.textContent = text;
        el.hidden = !text;
    }

    // Refresh runs a scan now (the background one runs hourly) and swaps the
    // redrawn section in.
    document.addEventListener('click', function (e) {
        var button = e.target.closest('[data-refresh]');
        if (!button || button.disabled) return;
        var more = document.getElementById('retained-toggle');
        var url = button.getAttribute('data-url') +
            (more && more.getAttribute('aria-expanded') === 'true' ? '?more=1' : '');
        var buttons = document.querySelectorAll('#retained button[data-url]');
        function enable(on) {
            buttons.forEach(function (b) { b.disabled = !on; });
        }
        var box = document.getElementById('retained-error');
        if (box) box.hidden = true;
        button.setAttribute('aria-busy', 'true');
        setStatus('Refreshing\u2026 scanning Docker for the retained containers.');
        enable(false);
        function fail(message) {
            box = document.getElementById('retained-error') || box;
            if (box) {
                box.textContent = message;
                box.hidden = false;
            }
            setStatus('');
            button.removeAttribute('aria-busy');
            enable(true);
        }
        fetch(url, { method: 'POST' }).then(function (res) {
            if (!res.ok) throw new Error('The server answered with status ' + res.status);
            return res.text();
        }).then(function (html) {
            var cur = document.getElementById('retained');
            if (!cur || typeof html !== 'string' || html.indexOf('id="retained-h"') < 0 || html.indexOf('id="retained-error"') < 0) {
                throw new Error('The reply was not the retained containers section');
            }
            cur.outerHTML = html;
            document.getElementById('retained-h').focus();
        }).catch(function (err) {
            fail(err && err.name === 'TypeError'
                ? 'Could not refresh: the daemon is not reachable. Check it with `cloche doctor`, then reload.'
                : 'Could not refresh: ' + (err && err.message ? err.message : String(err)) + '. Reload the page.');
        });
    });

    document.addEventListener('click', function (e) {
        var button = e.target.closest('[data-delete], [data-delete-all]');
        if (!button || !window.confirm(button.getAttribute('data-confirm'))) return;
        var more = document.getElementById('retained-toggle');
        var url = button.getAttribute('data-url') +
            (more && more.getAttribute('aria-expanded') === 'true' ? '?more=1' : '');
        var buttons = document.querySelectorAll('#retained button[data-url]');
        function enable(on) {
            buttons.forEach(function (b) { b.disabled = !on; });
        }
        // The clicked button shows the delete is in flight: a spinner, a
        // "Deleting" label and aria-busy. idle() puts it back after a failure.
        var shown = { html: button.innerHTML, label: button.getAttribute('aria-label') };
        var spinner = document.createElement('span');
        spinner.className = 'sys-spinner';
        spinner.setAttribute('aria-hidden', 'true');
        button.textContent = 'Deleting\u2026';
        button.insertBefore(spinner, button.firstChild);
        button.setAttribute('aria-busy', 'true');
        if (shown.label) button.setAttribute('aria-label', shown.label.replace(/^Delete\b/, 'Deleting'));
        function idle() {
            button.innerHTML = shown.html;
            button.removeAttribute('aria-busy');
            if (shown.label) button.setAttribute('aria-label', shown.label);
        }
        var box = document.getElementById('retained-error');
        box.hidden = true;
        setStatus('Deleting\u2026 still in progress. It keeps going if this page is closed.');
        enable(false);
        function redraw(html) {
            var cur = document.getElementById('retained');
            if (!cur) throw new RedrawError('no #retained to redraw');
            // Check before replacing: a reply that is not the section must not
            // take the old one away.
            if (typeof html !== 'string' || html.indexOf('id="retained-h"') < 0 || html.indexOf('id="retained-error"') < 0) {
                throw new RedrawError('reply is not the retained section');
            }
            cur.outerHTML = html;
            document.getElementById('retained-h').focus();
        }
        fetch(url, { method: 'DELETE' }).then(function (res) {
            if (res.ok) {
                var n = res.headers && res.headers.get && res.headers.get('X-Removed-Count');
                return res.text().then(function (html) {
                    redraw(html);
                    setStatus(n === null || n === undefined || n === '' ? '' :
                        'Removed ' + n + ' container' + (Number(n) === 1 ? '' : 's') + '.');
                });
            }
            return res.json().then(function (body) { return body; }, function () { return null; }).then(function (body) {
                if (!body || typeof body.error !== 'string') throw new HttpError(res.status);
                // Some of a "Delete all" may have gone: show what is left.
                if (body.section) {
                    try { redraw(body.section); } catch (e) { /* the error below still shows */ }
                    box = document.getElementById('retained-error') || box;
                }
                throw new ServerError(body.error, body.removed);
            });
        }).catch(function (err) {
            box = document.getElementById('retained-error') || box;
            box.textContent = describeFailure(err);
            box.hidden = false;
            setStatus('');
            idle();
            enable(true);
        });
    });

    var errorBox = document.getElementById('sys-error');
    function showError(msg) {
        errorBox.textContent = msg;
        errorBox.hidden = !msg;
    }

    document.querySelectorAll('[data-loop-form]').forEach(function (form) {
        form.addEventListener('submit', function (e) {
            e.preventDefault();
            var row = form.closest('.sys-project');
            var button = form.querySelector('button');
            var action = form.elements.action.value;
            button.disabled = true;
            showError('');
            fetch(form.action, {
                method: 'POST',
                headers: { 'Accept': 'application/json', 'Content-Type': 'application/x-www-form-urlencoded' },
                body: new URLSearchParams({ action: action })
            }).then(function (res) {
                return res.json().then(function (body) {
                    if (!res.ok) throw new Error(body.error);
                    return body;
                });
            }).then(function (p) {
                var pill = row.querySelector('[data-loop-pill]');
                pill.textContent = p.running ? 'Running' : 'Stopped';
                pill.className = 'pill ' + (p.running ? 'p-ok' : 'p-warn');
                row.querySelector('[data-right-now]').textContent = p.rightNow;
                row.querySelector('[data-concurrency]').textContent = p.concurrency;
                form.elements.action.value = p.running ? 'stop' : 'start';
                form.querySelector('[data-loop-label]').textContent = p.running ? 'Stop loop' : 'Start loop';
                button.setAttribute('aria-label', (p.running ? 'Stop' : 'Start') + ' loop for ' + p.name);
                button.disabled = false;
            }).catch(function (err) {
                // fetch and JSON parse failures carry no advice of their own.
                showError(err.name === 'Error' ? err.message :
                    'Could not reach the daemon to ' + action + ' the loop. Check it with `cloche doctor`, then reload.');
                button.disabled = false;
            });
        });
    });
})();
