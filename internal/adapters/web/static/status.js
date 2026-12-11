// Status page: Cancel buttons confirm, naming the target, before acting.
(function () {
    'use strict';
    document.addEventListener('click', function (ev) {
        var btn = ev.target.closest && ev.target.closest('[data-cancel-target]');
        if (!btn) return;
        var target = btn.getAttribute('data-cancel-target');
        var kind = btn.getAttribute('data-queued') ? 'queued run' : 'run';
        if (!window.confirm('Cancel ' + kind + ' for ' + target + '?')) return;
        var url = btn.getAttribute('data-stop-url');
        // A row with nothing to cancel (no run id, no task id) does nothing.
        if (!url) return;
        btn.disabled = true;
        fetch(url, { method: 'POST' }).then(function (res) {
            if (!res.ok) throw new Error('HTTP ' + res.status);
            window.location.reload();
        }).catch(function (err) {
            btn.disabled = false;
            window.alert('Could not cancel ' + target + ': ' + err.message);
        });
    });
})();

// Status page: Needs attention row actions. Each button carries its endpoint
// (data-url) and behaviour (data-act); a failure is shown on the row itself.
(function () {
    'use strict';

    function rowOf(el) { return el.closest('.attn-row'); }

    function message(row, text, isError) {
        var box = row.querySelector('.attn-msg');
        box.textContent = text;
        box.classList.toggle('attn-msg-bad', !!isError);
        box.hidden = !text;
    }

    // describeFailure turns a failed response into the text shown on the row.
    // 501 means the backend has no such capability here, which is not an error
    // in the page, so it is worded as "not available".
    function describeFailure(res, text) {
        var detail = text;
        try {
            var body = JSON.parse(text);
            detail = body.hint ? (body.error ? body.error + ' (' + body.hint + ')' : body.hint) : (body.error || text);
        } catch (e) { /* plain-text body */ }
        detail = (detail || '').trim();
        if (res.status === 501) return 'Not available: ' + (detail || 'the daemon does not support this here.');
        return 'Failed (' + res.status + ')' + (detail ? ': ' + detail : '');
    }

    // send posts to the action's endpoint and reloads on success, so the panel
    // reflects the new state; on failure the row shows why and stays usable.
    function send(btn, payload) {
        var row = rowOf(btn);
        var buttons = row.querySelectorAll('.attn-actions button:not([data-note])');
        buttons.forEach(function (b) { b.disabled = true; });
        message(row, 'Working…', false);
        var opts = { method: 'POST' };
        if (payload) {
            opts.headers = { 'Content-Type': 'application/json' };
            opts.body = JSON.stringify(payload);
        }
        return fetch(btn.getAttribute('data-url'), opts).then(function (res) {
            return res.text().then(function (text) {
                if (!res.ok) throw new Error(describeFailure(res, text));
                window.location.reload();
            });
        }).catch(function (err) {
            buttons.forEach(function (b) { b.disabled = false; });
            message(row, err.message && err.message !== 'Failed to fetch' ? err.message : 'Could not reach the daemon.', true);
        });
    }

    // openForm shows a small inline form on the row (a text box and a submit
    // button) and returns nothing; submitting calls onSubmit(value).
    function openForm(btn, labelText, tag, placeholder, submitLabel, onSubmit) {
        var row = rowOf(btn);
        var holder = row.querySelector('.attn-form');
        if (!holder.hidden && holder.getAttribute('data-for') === btn.getAttribute('data-do')) {
            holder.hidden = true;
            holder.textContent = '';
            return;
        }
        holder.textContent = '';
        holder.setAttribute('data-for', btn.getAttribute('data-do'));
        var label = document.createElement('label');
        label.textContent = labelText;
        var input = document.createElement(tag);
        input.className = 'attn-input';
        input.placeholder = placeholder;
        if (tag === 'input') input.type = 'text';
        label.appendChild(input);
        var go = document.createElement('button');
        go.type = 'button';
        go.className = 'btn';
        go.textContent = submitLabel;
        go.addEventListener('click', function () {
            var value = input.value.trim();
            if (!value) { message(row, labelText + ' is required.', true); input.focus(); return; }
            onSubmit(value);
        });
        holder.appendChild(label);
        holder.appendChild(go);
        holder.hidden = false;
        message(row, '', false);
        input.focus();
    }

    document.addEventListener('click', function (ev) {
        var btn = ev.target.closest && ev.target.closest('.attn-actions button[data-act]');
        if (!btn || btn.disabled) return;
        var act = btn.getAttribute('data-act');
        if (btn.getAttribute('data-confirm') && !window.confirm(btn.getAttribute('data-confirm'))) return;
        switch (act) {
        case 'post':
            send(btn);
            break;
        case 'mute':
            send(btn, { key: btn.getAttribute('data-key') });
            break;
        case 'reply':
            openForm(btn, 'Reply', 'textarea', 'Your reply to the agent', 'Send reply', function (body) {
                send(btn, { body: body });
            });
            break;
        case 'run-once':
            openForm(btn, 'Workflow', 'input', 'e.g. develop', 'Run once', function (wf) {
                send(btn, { workflow: wf });
            });
            break;
        }
    });
})();
