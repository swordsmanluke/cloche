// Q&A batch page: keeps the tick badges, the "N of M answered" pill and the
// bottom bar in step with the form as the person selects options and types
// notes. Progressive enhancement only: the form submits without it. The rule
// is the server's (handler_mail_qa.go qaQuestionDone): a question is answered
// when an option is selected or its note is not blank. The "Other" choice
// (the radio with an empty value) is not an option: with it, the question is
// answered once the note is written. Picking it moves to the note.
(function (root) {
    'use strict';

    function openText(open) {
        if (open.length === 0) return 'all answered';
        if (open.length === 1) return 'question ' + open[0] + ' is open';
        return 'questions ' + open.slice(0, -1).join(', ') + ' and ' + open[open.length - 1] + ' are open';
    }

    // compute([{selected: bool, note: string}, ...]) -> state of the batch.
    function compute(questions) {
        var done = [], open = [];
        questions.forEach(function (q, i) {
            var ok = !!q.selected || String(q.note || '').trim() !== '';
            done.push(ok);
            if (!ok) open.push(i + 1);
        });
        var n = done.filter(Boolean).length;
        return { done: done, open: open, count: n, total: done.length, countText: n + ' of ' + done.length + ' answered', openText: openText(open) };
    }

    function read(card) {
        var picked = card.querySelector('input[type=radio]:checked');
        var note = card.querySelector('textarea');
        return { selected: !!picked && picked.value !== '', note: note ? note.value : '' };
    }

    function bind(doc) {
        var cards = Array.prototype.slice.call(doc.querySelectorAll('[data-qa-card]'));
        if (!cards.length) return;
        function update() {
            var st = compute(cards.map(read));
            cards.forEach(function (card, i) {
                var badge = card.querySelector('.qa-num');
                card.classList.toggle('is-done', st.done[i]);
                if (badge) {
                    badge.classList.toggle('is-done', st.done[i]);
                    badge.textContent = st.done[i] ? '\u2713' : badge.getAttribute('data-n');
                }
                Array.prototype.forEach.call(card.querySelectorAll('.qa-option'), function (row) {
                    var input = row.querySelector('input[type=radio]');
                    row.classList.toggle('is-selected', !!(input && input.checked));
                });
            });
            var pill = doc.getElementById('qa-pill');
            if (pill) {
                pill.textContent = st.countText;
                pill.classList.toggle('p-ok', st.count === st.total);
                pill.classList.toggle('p-warn', st.count !== st.total);
            }
            var c = doc.getElementById('qa-count'), o = doc.getElementById('qa-open'), p = doc.getElementById('qa-progress');
            if (c) c.textContent = st.countText;
            if (o) o.textContent = st.openText;
            if (p) { p.max = st.total; p.value = st.count; }
        }
        var form = doc.getElementById('qa-form') || doc;
        form.addEventListener('input', update);
        form.addEventListener('change', function (e) {
            var t = e.target;
            if (t && t.type === 'radio' && t.checked && t.value === '') {
                var card = t.closest ? t.closest('[data-qa-card]') : null;
                var note = card && card.querySelector('textarea');
                if (note) note.focus();
            }
            update();
        });
        update();
    }

    if (typeof module !== 'undefined' && module.exports) module.exports = { compute: compute, openText: openText, bind: bind };
    if (root.document) bind(root.document);
})(typeof window !== 'undefined' ? window : this);
