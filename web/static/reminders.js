// 提醒：设、改、完成、推迟。首页、提醒页、客户详情和回信页共用。
(function () {
    var modal = document.getElementById('reminder-modal'), form = document.getElementById('reminder-form');
    if (!modal) return;
    var f = form.elements, box = form.querySelector('[data-error]'), target = '', editing = '';

    // 只换提醒那几块，页面上正在写的东西（回信、备注）不动。
    async function refresh() {
        var boxes = Array.from(document.querySelectorAll('[data-reminder-box]')), docs = {};
        try {
            for (var i = 0; i < boxes.length; i++) {
                var src = boxes[i].dataset.src || location.href;
                if (!docs[src]) {
                    var r = await fetch(src, { credentials: 'same-origin' });
                    if (!r.ok) throw new Error();
                    docs[src] = new DOMParser().parseFromString(await r.text(), 'text/html');
                }
                var now = docs[src].getElementById(boxes[i].id);
                if (now && boxes[i].isConnected) boxes[i].replaceWith(now);
            }
        } catch (e) { toast('已保存，但页面没刷新，请手动刷新', true); }
    }
    async function act(el, path, body, method) {
        el.disabled = true;
        try {
            var d = method === 'del' ? await api.del(path) : await api.post(path, body || {});
            toast(d.message);
            await refresh();
            return true;
        } catch (e) { toast(e.message, true); } finally { el.disabled = false; }
        return false;
    }

    function open(title, d) {
        form.reset(); box.hidden = true;
        document.getElementById('rem-title').textContent = title;
        document.getElementById('rem-store').textContent = d.store || '';
        var hint = document.getElementById('rem-hint');
        hint.textContent = d.hint || ''; hint.hidden = !d.hint;
        f.date.value = d.date || ''; f.time.value = d.time || ''; f.note.value = d.note || '';
        // 过期的提醒只改内容时，日期可以不动。
        f.date.min = editing && d.date < form.dataset.today ? d.date : form.dataset.today;
        form.querySelector('[data-rem-delete]').hidden = !editing;
        var who = f.user_id;
        if (who) {
            who.querySelectorAll('[data-extra]').forEach(function (o) { o.remove(); });
            var id = d.user || form.dataset.me;
            if (!Array.from(who.options).some(function (o) { return o.value === id; })) {
                var o = new Option((d.who || '没有人') + '（已停用）', id); o.dataset.extra = '1'; who.add(o);
            }
            who.value = id;
        }
        modal.showModal();
        (f.date.value ? f.note : f.date).focus();
    }

    document.addEventListener('click', async function (e) {
        var b = e.target.closest('[data-rem-new], [data-rem-edit], [data-rem-done], [data-rem-day], [data-rem-close], [data-rem-delete]');
        if (!b) return;
        var d = b.dataset;
        if (d.remNew) { target = '/api/customers/' + d.remNew + '/reminders'; editing = ''; open('设提醒', d); }
        else if (d.remEdit) { editing = d.remEdit; target = '/api/reminders/' + editing; open('改提醒', d); }
        else if (d.remDone) act(b, '/api/reminders/' + d.remDone + '/done');
        else if (d.remDay) f.date.value = d.remDay;
        else if ('remClose' in d) modal.close();
        else if (confirm('删除这条提醒？') && await act(b, target, null, 'del')) modal.close();
    });
    document.addEventListener('change', async function (e) {
        var s = e.target.closest('[data-rem-snooze]');
        if (!s || !s.value) return;
        if (!await act(s, '/api/reminders/' + s.dataset.remSnooze + '/snooze', { to: s.value })) s.value = '';
    });
    form.addEventListener('submit', async function (e) {
        e.preventDefault();
        var btn = form.querySelector('[type=submit]');
        if (btn.disabled) return;
        box.hidden = true; busy(btn, true, '保存中');
        try {
            var d = await api.post(target, { date: f.date.value, time: f.time.value, note: f.note.value, user_id: f.user_id ? +f.user_id.value : 0 });
            modal.close(); toast(d.message); await refresh();
        } catch (err) { box.textContent = err.message; box.hidden = false; }
        busy(btn, false);
    });
})();
